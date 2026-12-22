package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"yunway/gate/internal/config"
	"yunway/gate/internal/core"
	"yunway/gate/internal/ids"
	"yunway/gate/internal/proxy"
	"yunway/gate/internal/store"
	"yunway/gate/internal/testutil"
	"yunway/gate/internal/token"
)

func setup(t *testing.T, opts ...func(*config.Config)) (*core.Core, *store.User, *store.Server, *testutil.FakeWindows) {
	c := testutil.NewCore(t, opts...)
	win := testutil.NewFakeWindows(t)
	u, _, err := c.CreateUser("alice", "Alice", "", false)
	if err != nil {
		t.Fatal(err)
	}
	srv := &store.Server{ID: ids.New(), Name: "web1", Group: "生产", Address: win.Addr}
	if err := c.Store.Update(func(st *store.State) error {
		st.Servers = append(st.Servers, srv)
		st.Grants = append(st.Grants, &store.Grant{ID: ids.New(), UserID: u.ID, Group: "生产"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return c, u, srv, win
}

// startProxy 按服务进程的方式启动代理（外层 TLS 证书来自 Core，是否允许明文、是否要求 NLA 取自配置）。
func startProxy(t *testing.T, c *core.Core) (*proxy.Server, string) {
	p := proxy.New(c, proxy.Options{
		FirstPacketTimeout: 2 * time.Second, Logger: c.Log,
		TLSConfig:      c.ProxyCert.TLSConfig(),
		AllowPlain:     c.Cfg.Proxy.AllowPlainRDP,
		RequireNLA:     c.Cfg.Security.RequireNLA,
		OnSessionStart: c.OnSessionStart, OnSessionEnd: c.OnSessionEnd,
		CheckSession: c.CheckProxySession, SessionEpochs: c.ClientSessionEpochs,
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	c.Proxy, err = proxy.OpenPeers(c.Cfg.DataDir, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Proxy.Close)
	go p.Serve(ln)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		p.Shutdown(ctx)
	})
	return p, ln.Addr().String()
}

func proxyFP(t *testing.T, c *core.Core) string {
	fp, err := c.ProxyCert.Fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	return fp
}

// expectClosed 确认连接被对方关闭（读到 EOF 或错误，而不是超时）。
func expectClosed(t *testing.T, conn net.Conn, what string) {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err := conn.Read(make([]byte, 1))
	if err == nil {
		t.Fatalf("%s：连接应被关闭", what)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Fatalf("%s：连接应被关闭，而不是一直等待", what)
	}
}

func TestProxyEndToEnd(t *testing.T) {
	c, u, srv, win := setup(t)
	p, addr := startProxy(t, c)

	tok, err := c.IssueConnToken(u.ID, srv.ID, "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	conn, neg, err := testutil.DialRDP(addr, proxyFP(t, c), tok, true)
	if err != nil {
		t.Fatalf("经代理连接失败: %v", err)
	}
	defer conn.Close()
	if !neg.NLA() {
		t.Fatalf("应收到 Windows 选用 NLA 的答复: %v", neg)
	}

	select {
	case got := <-win.FirstPackets:
		if !bytes.Equal(got, proxy.BuildConnectionRequest(tok, true)) {
			t.Fatal("Windows 收到的第一个包应与客户端发送的完全一致")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Windows 没有收到连接")
	}
	msg := []byte("hello rdp")
	conn.Write(msg)
	buf := make([]byte, len(msg))
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(conn, buf); err != nil || !bytes.Equal(buf, msg) {
		t.Fatalf("双向转发失败: %q %v", buf, err)
	}
	if ss := p.Sessions(); len(ss) != 1 || !ss[0].TLS {
		t.Fatalf("在线会话应有 1 个且标记为 TLS: %+v", ss)
	}

	// 同一个令牌再用一次应被拒绝
	if c2, _, err := testutil.DialRDP(addr, proxyFP(t, c), tok, true); err == nil {
		c2.Close()
		t.Fatal("重复使用的令牌应被拒绝")
	}

	// 强制断开
	id := p.Sessions()[0].ID
	if !p.Kill(id, "killed") {
		t.Fatal("Kill 失败")
	}
	expectClosed(t, conn, "被强制断开后")
	// 等会话记录写入。代理先把会话移出在线列表、再写记录，所以要等记录本身出现，不能只等在线列表变空。
	var recs [][]byte
	deadline := time.Now().Add(2 * time.Second)
	for {
		recs = recs[:0]
		c.Sessions.ReadRecent(1, 10, func(raw []byte) bool {
			recs = append(recs, append([]byte(nil), raw...))
			return true
		})
		if len(recs) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(recs) != 1 {
		t.Fatalf("会话记录数 = %d", len(recs))
	}
	if !bytes.Contains(recs[0], []byte(`"end_reason":"killed"`)) || !bytes.Contains(recs[0], []byte(`"tls":true`)) {
		t.Errorf("会话记录应包含断开原因和 TLS 标记: %s", recs[0])
	}
	if n := len(p.Sessions()); n != 0 {
		t.Fatalf("会话结束后在线会话数 = %d", n)
	}
}

func TestProxyWrongCertRejectedByClient(t *testing.T) {
	c, u, srv, _ := setup(t)
	_, addr := startProxy(t, c)
	tok, _ := c.IssueConnToken(u.ID, srv.ID, "127.0.0.1", 0)
	_, _, err := testutil.DialRDP(addr, strings.Repeat("0", 64), tok, true)
	var fe *testutil.FingerprintError
	if !errors.As(err, &fe) {
		t.Fatalf("指纹不对时客户端应拒绝握手, err=%v", err)
	}
}

func TestProxyPlainRDP(t *testing.T) {
	// 默认不接受明文
	c, u, srv, _ := setup(t)
	_, addr := startProxy(t, c)
	tok, _ := c.IssueConnToken(u.ID, srv.ID, "127.0.0.1", 0)
	if conn, _, err := testutil.DialRDP(addr, "", tok, false); err == nil {
		conn.Close()
		t.Fatal("没有打开 allow_plain_rdp 时应拒绝明文连接")
	}
	// 拒绝明文时不应消耗令牌：同一个令牌改用 TLS 仍然可以连接
	conn, _, err := testutil.DialRDP(addr, proxyFP(t, c), tok, true)
	if err != nil {
		t.Fatalf("明文被拒后令牌应仍然可用: %v", err)
	}
	conn.Close()

	// 打开后可以明文连接
	c2, u2, srv2, _ := setup(t, func(cfg *config.Config) { cfg.Proxy.AllowPlainRDP = true })
	p2, addr2 := startProxy(t, c2)
	tok2, _ := c2.IssueConnToken(u2.ID, srv2.ID, "127.0.0.1", 0)
	conn2, neg, err := testutil.DialRDP(addr2, "", tok2, false)
	if err != nil || !neg.NLA() {
		t.Fatalf("allow_plain_rdp 打开后应能明文连接: %v %v", neg, err)
	}
	defer conn2.Close()
	if ss := p2.Sessions(); len(ss) != 1 || ss[0].TLS {
		t.Fatalf("明文会话不应标记为 TLS: %+v", ss)
	}
}

func TestProxyRequireNLA(t *testing.T) {
	c, u, srv, win := setup(t)
	p, addr := startProxy(t, c)
	fp := proxyFP(t, c)

	// Windows 只选 TLS、不用 NLA：代理不把答复转给客户端，直接断开
	win.SetNegotiation(true, false, proxy.ProtocolSSL)
	tok, _ := c.IssueConnToken(u.ID, srv.ID, "127.0.0.1", 0)
	if conn, neg, err := testutil.DialRDP(addr, fp, tok, true); err == nil {
		conn.Close()
		t.Fatalf("没有 NLA 时应断开, neg=%v", neg)
	}
	// 只有标准 RDP 安全层
	win.SetNegotiation(false, false, 0)
	tok, _ = c.IssueConnToken(u.ID, srv.ID, "127.0.0.1", 0)
	if conn, neg, err := testutil.DialRDP(addr, fp, tok, true); err == nil {
		conn.Close()
		t.Fatalf("标准 RDP 安全层应断开, neg=%v", neg)
	}
	// 协商失败：把失败原因转给客户端
	win.SetNegotiation(true, true, 5)
	tok, _ = c.IssueConnToken(u.ID, srv.ID, "127.0.0.1", 0)
	conn, neg, err := testutil.DialRDP(addr, fp, tok, true)
	if err != nil || !neg.Failed || neg.FailureCode != 5 {
		t.Fatalf("协商失败应把原因转给客户端: %v %v", neg, err)
	}
	expectClosed(t, conn, "协商失败后")
	conn.Close()
	// HYBRID_EX 也算 NLA
	win.SetNegotiation(true, false, proxy.ProtocolHybridEx)
	tok, _ = c.IssueConnToken(u.ID, srv.ID, "127.0.0.1", 0)
	conn, _, err = testutil.DialRDP(addr, fp, tok, true)
	if err != nil {
		t.Fatalf("HYBRID_EX 应放行: %v", err)
	}
	conn.Close()
	if n := len(p.Sessions()); n > 1 {
		t.Fatalf("被拒绝的连接不应成为会话: %d", n)
	}

	// 关闭 require_nla 后，只有 TLS 也放行
	c2, u2, srv2, win2 := setup(t, func(cfg *config.Config) { cfg.Security.RequireNLA = false })
	_, addr2 := startProxy(t, c2)
	win2.SetNegotiation(true, false, proxy.ProtocolSSL)
	tok2, _ := c2.IssueConnToken(u2.ID, srv2.ID, "127.0.0.1", 0)
	conn2, neg2, err := testutil.DialRDP(addr2, proxyFP(t, c2), tok2, true)
	if err != nil || neg2.Selected != proxy.ProtocolSSL {
		t.Fatalf("require_nla 关闭后应放行: %v %v", neg2, err)
	}
	conn2.Close()
}

func TestCheckServerIdentity(t *testing.T) {
	c, u, srv, win := setup(t)
	ctx := context.Background()
	who := core.AuditEntry{UserID: u.ID, Username: u.Username, IP: "203.0.113.7"}

	r, err := c.CheckServerIdentity(ctx, srv.ID, who)
	if err != nil || r.Status != "pinned" || r.Fingerprint != win.Fingerprint() {
		t.Fatalf("首次应记录指纹: %+v %v", r, err)
	}
	if got := c.Store.Snapshot().ServerByID(srv.ID); got.PubKeyFingerprint != win.Fingerprint() || got.PubKeyPinnedAt == nil {
		t.Fatalf("指纹没有保存: %+v", got)
	}
	if r, err := c.CheckServerIdentity(ctx, srv.ID, who); err != nil || r.Status != "match" {
		t.Fatalf("再次应一致: %+v %v", r, err)
	}

	// 换了证书（被冒充或重装）
	old := win.Fingerprint()
	win.RotateCert(t)
	if _, err := c.CheckServerIdentity(ctx, srv.ID, who); !errors.Is(err, core.ErrPubkeyMismatch) {
		t.Fatalf("证书变了应拒绝, err=%v", err)
	}
	if got := c.Store.Snapshot().ServerByID(srv.ID).PubKeyFingerprint; got != old {
		t.Fatalf("不一致时不应覆盖记录: %s", got)
	}
	if msgs := c.Alert.SentMessages(); len(msgs) != 1 || !strings.Contains(msgs[0], "web1") {
		t.Fatalf("应发出一条告警: %v", msgs)
	}
	c.CheckServerIdentity(ctx, srv.ID, who)
	if n := len(c.Alert.SentMessages()); n != 1 {
		t.Fatalf("同一台服务器短时间内不应重复告警: %d", n)
	}

	// 之前有证书、现在不用 TLS 了：按不一致处理（防止降级）
	win.SetNegotiation(false, false, 0)
	if _, err := c.CheckServerIdentity(ctx, srv.ID, who); !errors.Is(err, core.ErrPubkeyMismatch) {
		t.Fatalf("降级到没有 TLS 应按不一致处理, err=%v", err)
	}

	// 管理员重置后重新记录新证书
	if err := c.SetServerPubkey(srv.ID, ""); err != nil {
		t.Fatal(err)
	}
	win.SetNegotiation(true, false, proxy.ProtocolHybrid)
	if r, err := c.CheckServerIdentity(ctx, srv.ID, who); err != nil || r.Status != "pinned" || r.Fingerprint != win.Fingerprint() {
		t.Fatalf("重置后应重新记录: %+v %v", r, err)
	}

	// 只有 TLS、没有 NLA
	win.SetNegotiation(true, false, proxy.ProtocolSSL)
	if _, err := c.CheckServerIdentity(ctx, srv.ID, who); !errors.Is(err, core.ErrNLANotEnabled) {
		t.Fatalf("没有 NLA 应拒绝, err=%v", err)
	}

	// 连不上
	if err := c.UpdateServer(srv.ID, srv.Name, srv.Group, "127.0.0.1:1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CheckServerIdentity(ctx, srv.ID, who); !errors.Is(err, core.ErrServerUnreachable) {
		t.Fatalf("连不上应返回 ErrServerUnreachable, err=%v", err)
	}

	// 审计
	var actions []string
	c.Audit.ReadRecent(1, 100, func(raw []byte) bool {
		var e core.AuditEntry
		json.Unmarshal(raw, &e)
		actions = append(actions, e.Action)
		return true
	})
	joined := strings.Join(actions, ",")
	if strings.Count(joined, "pubkey.pin") != 2 || !strings.Contains(joined, "pubkey.mismatch") {
		t.Fatalf("审计记录不对: %v", actions)
	}
}

func TestCheckServerIdentityPolicy(t *testing.T) {
	// pubkey_policy 为 off 时不探测
	c, _, srv, _ := setup(t, func(cfg *config.Config) { cfg.Security.PubkeyPolicy = "off" })
	c.UpdateServer(srv.ID, srv.Name, srv.Group, "127.0.0.1:1", "")
	if r, err := c.CheckServerIdentity(context.Background(), srv.ID, core.AuditEntry{}); err != nil || r.Status != "skipped" {
		t.Fatalf("policy off 应跳过: %+v %v", r, err)
	}
	// require_nla 关闭、服务器没有 TLS 且没有记录：放行但不记录
	c2, _, srv2, win2 := setup(t, func(cfg *config.Config) { cfg.Security.RequireNLA = false })
	win2.SetNegotiation(false, false, 0)
	if r, err := c2.CheckServerIdentity(context.Background(), srv2.ID, core.AuditEntry{}); err != nil || r.Status != "no_tls" {
		t.Fatalf("没有 TLS 时应放行: %+v %v", r, err)
	}
}

func TestProxyCertSource(t *testing.T) {
	c, _, _, _ := setup(t)
	certFile, _ := c.ProxyCert.Files()
	fp1 := proxyFP(t, c)
	fi, err := os.Stat(certFile)
	if err != nil {
		t.Fatalf("应自动生成代理证书: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("代理证书文件权限应为 600: %v", fi.Mode().Perm())
	}
	if fp2 := proxyFP(t, c); fp2 != fp1 {
		t.Fatal("没有变化时指纹应保持不变")
	}
	// 文件被替换后自动重新加载
	os.Remove(certFile)
	fp3 := proxyFP(t, c)
	if fp3 == fp1 || len(fp3) != 64 {
		t.Fatalf("证书换了之后指纹应变化: %s", fp3)
	}
}

func TestAuthorizeChecks(t *testing.T) {
	c, u, srv, _ := setup(t)

	// IP 不一致
	tok, _ := c.IssueConnToken(u.ID, srv.ID, "198.51.100.9", 0)
	if _, err := c.Authorize(tok, "127.0.0.1"); !errors.Is(err, token.ErrIP) {
		t.Fatalf("IP 不一致应拒绝, err=%v", err)
	}

	// 权限被收回
	tok, _ = c.IssueConnToken(u.ID, srv.ID, "127.0.0.1", 0)
	c.Store.Update(func(st *store.State) error { st.SetGrants(u.ID, nil); return nil })
	if _, err := c.Authorize(tok, "127.0.0.1"); !errors.Is(err, core.ErrNotGranted) {
		t.Fatalf("权限收回后应拒绝, err=%v", err)
	}
	if _, err := c.IssueConnToken(u.ID, srv.ID, "127.0.0.1", 0); !errors.Is(err, core.ErrNotGranted) {
		t.Fatalf("没有权限时不应签发令牌, err=%v", err)
	}
}

func TestShutdownDrains(t *testing.T) {
	c, u, srv, _ := setup(t)
	p, addr := startProxy(t, c)
	tok, _ := c.IssueConnToken(u.ID, srv.ID, "127.0.0.1", 0)
	conn, _, err := testutil.DialRDP(addr, proxyFP(t, c), tok, true)
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		p.Shutdown(ctx)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("还有会话时 Shutdown 不应立即返回")
	case <-time.After(200 * time.Millisecond):
	}
	// 新连接应被拒绝
	if c2, err := net.Dial("tcp", addr); err == nil {
		c2.Close()
		t.Fatal("Shutdown 后不应再接受新连接")
	}
	conn.Close() // 用户断开后 Shutdown 返回
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("会话结束后 Shutdown 应返回")
	}
}

func TestLoginLockout(t *testing.T) {
	c, _, _, _ := setup(t)
	for i := 0; i < 5; i++ {
		if _, err := c.Login("alice", "wrong", "", "10.0.0.1", false, "client"); !errors.Is(err, core.ErrInvalidLogin) {
			t.Fatalf("第 %d 次应为密码错误, err=%v", i, err)
		}
	}
	if _, err := c.Login("alice", "wrong", "", "10.0.0.1", false, "client"); !errors.Is(err, core.ErrLocked) {
		t.Fatalf("应被锁定, err=%v", err)
	}
}

// 同一出口 IP 的几个人各输错一次，不影响其他人登录；IP 有自己的上限。
func TestLoginLockoutSharedIP(t *testing.T) {
	c := testutil.NewCore(t, func(cfg *config.Config) { cfg.Security.LoginMaxFailuresPerIP = 8 })
	const password, ip = "Local-Test-Password-321", "192.0.2.1"
	if _, _, err := c.CreateUser("alice", "", password, false); err != nil {
		t.Fatal(err)
	}
	fail := func(n int, prefix string) {
		t.Helper()
		for i := range n {
			if _, err := c.Login(fmt.Sprint(prefix, i), "wrong", "", ip, false, "client"); !errors.Is(err, core.ErrInvalidLogin) {
				t.Fatalf("%s%d: %v", prefix, i, err)
			}
		}
	}
	fail(7, "a")
	if _, err := c.Login("alice", password, "", ip, false, "client"); err != nil {
		t.Fatalf("未到 IP 上限时应能登录: %v", err)
	}
	fail(8, "b") // 登录成功后 IP 重新计数
	if _, err := c.Login("alice", password, "", ip, false, "client"); !errors.Is(err, core.ErrLocked) {
		t.Fatalf("达到 IP 上限应锁定: %v", err)
	}
	if _, err := c.Login("alice", password, "", "192.0.2.2", false, "client"); err != nil {
		t.Fatalf("其他 IP 不受影响: %v", err)
	}
}

func TestLoginLimitsAcrossGateRestart(t *testing.T) {
	c := testutil.NewCore(t, func(cfg *config.Config) {
		cfg.Security.LoginMaxFailures, cfg.Security.LoginMaxFailuresPerIP = 2, 2
	})
	const password = "Local-Test-Password-321"
	if _, _, err := c.CreateUser("alice", "", password, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.CreateUser("bob", "", password, false); err != nil {
		t.Fatal(err)
	}
	open := func() *core.Core {
		g, err := core.Open(c.Cfg, c.Log)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.Close)
		return g
	}
	other := open()
	var wg sync.WaitGroup
	for _, g := range []*core.Core{c, other} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := g.Login("alice", "wrong", "", "192.0.2.1", false, "client"); !errors.Is(err, core.ErrInvalidLogin) {
				t.Errorf("record failed attempt: %v", err)
			}
		}()
	}
	wg.Wait()
	restarted := open()
	login := func(user, ip string, want error) {
		t.Helper()
		if _, err := restarted.Login(user, password, "", ip, false, "client"); !errors.Is(err, want) {
			t.Fatalf("login %s %s: %v, want %v", user, ip, err, want)
		}
	}
	login("ALICE", "192.0.2.2", core.ErrLocked)
	login("bob", "192.0.2.1", core.ErrLocked)
	login("bob", "192.0.2.2", nil)
	now := time.Now().Add(c.Cfg.Security.LoginLockout.Duration + time.Minute)
	restarted.Now = func() time.Time { return now }
	login("alice", "192.0.2.1", nil)
	if err := os.WriteFile(filepath.Join(c.Cfg.DataDir, "login-limits.json"), []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.Login("alice", password, "", "192.0.2.1", false, "client"); err == nil {
		t.Fatal("login accepted with unreadable limit state")
	}
}
