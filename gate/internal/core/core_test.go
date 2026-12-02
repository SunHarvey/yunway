package core_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"yunway/gate/internal/core"
	"yunway/gate/internal/ids"
	"yunway/gate/internal/proxy"
	"yunway/gate/internal/store"
	"yunway/gate/internal/testutil"
	"yunway/gate/internal/token"
)

// fakeWindows 模拟一台 Windows：记录收到的第一个包，然后把后续数据原样回显。
func fakeWindows(t *testing.T) (addr string, firstPacket chan []byte) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	firstPacket = make(chan []byte, 10)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				pkt, err := proxy.ReadFirstPacket(c)
				if err != nil {
					return
				}
				firstPacket <- pkt
				io.Copy(c, c)
			}(c)
		}
	}()
	return ln.Addr().String(), firstPacket
}

func setup(t *testing.T) (*core.Core, *store.User, *store.Server, chan []byte) {
	c := testutil.NewCore(t)
	addr, first := fakeWindows(t)
	u, _, err := c.CreateUser("alice", "Alice", "", false)
	if err != nil {
		t.Fatal(err)
	}
	srv := &store.Server{ID: ids.New(), Name: "web1", Group: "生产", Address: addr}
	if err := c.Store.Update(func(st *store.State) error {
		st.Servers = append(st.Servers, srv)
		st.Grants = append(st.Grants, &store.Grant{ID: ids.New(), UserID: u.ID, Group: "生产"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return c, u, srv, first
}

func startProxy(t *testing.T, c *core.Core) (*proxy.Server, string) {
	p := proxy.New(c, proxy.Options{
		FirstPacketTimeout: 2 * time.Second, Logger: c.Log,
		OnSessionStart: c.OnSessionStart, OnSessionEnd: c.OnSessionEnd,
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go p.Serve(ln)
	c.Proxy, err = proxy.OpenPeers(c.Cfg.DataDir, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Proxy.Close)
	t.Cleanup(func() { ln.Close() })
	return p, ln.Addr().String()
}

func dialWithToken(t *testing.T, addr, tok string) (net.Conn, []byte) {
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	pkt := proxy.BuildConnectionRequest(tok, true)
	if _, err := conn.Write(pkt); err != nil {
		t.Fatal(err)
	}
	return conn, pkt
}

func TestProxyEndToEnd(t *testing.T) {
	c, u, srv, first := setup(t)
	p, addr := startProxy(t, c)

	tok, err := c.IssueConnToken(u.ID, srv.ID, "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	conn, pkt := dialWithToken(t, addr, tok)
	defer conn.Close()

	select {
	case got := <-first:
		if !bytes.Equal(got, pkt) {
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
	if n := len(p.Sessions()); n != 1 {
		t.Fatalf("在线会话数 = %d", n)
	}

	// 同一个令牌再用一次应被拒绝
	conn2, _ := dialWithToken(t, addr, tok)
	conn2.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn2.Read(make([]byte, 1)); err == nil {
		t.Fatal("重复使用的令牌应被拒绝（连接被关闭）")
	}
	conn2.Close()

	// 强制断开
	id := p.Sessions()[0].ID
	if !p.Kill(id, "killed") {
		t.Fatal("Kill 失败")
	}
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("被强制断开后应读到 EOF")
	}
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
	if !bytes.Contains(recs[0], []byte(`"end_reason":"killed"`)) {
		t.Errorf("会话记录应包含断开原因: %s", recs[0])
	}
	if n := len(p.Sessions()); n != 0 {
		t.Fatalf("会话结束后在线会话数 = %d", n)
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
	c, u, srv, first := setup(t)
	p, addr := startProxy(t, c)
	tok, _ := c.IssueConnToken(u.ID, srv.ID, "127.0.0.1", 0)
	conn, _ := dialWithToken(t, addr, tok)
	<-first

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
