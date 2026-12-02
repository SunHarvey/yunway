package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	"yunway/gate/internal/core"
	"yunway/gate/internal/ids"
	"yunway/gate/internal/store"
	"yunway/gate/internal/testutil"
	"yunway/gate/internal/token"
)

func reopen(t *testing.T, c *core.Core) *core.Core {
	t.Helper()
	peer, err := core.Open(c.Cfg, c.Log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(peer.Close)
	return peer
}

func TestSharedAccountRotation(t *testing.T) {
	c, u, srv, _ := setup(t)
	account, err := c.SetCredential(srv.ID, "", "operator", "first")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.GenerateAgentKey(srv.ID, "test"); err != nil {
		t.Fatal(err)
	}
	if err := c.StartRotation(account.ID, "test"); err != nil {
		t.Fatal(err)
	}
	assigned, err := c.SetCredential(srv.ID, u.ID, ".\\OPERATOR", "")
	if err != nil || assigned.ID != account.ID {
		t.Fatalf("分配共享账号: %v", err)
	}
	if _, err := c.SetCredential(srv.ID, u.ID, "operator", "other"); err == nil {
		t.Fatal("进行中的改密被覆盖")
	}
	tasks, err := c.AgentTasks(srv.ID, "TEST-PC")
	if err != nil || len(tasks) != 1 {
		t.Fatalf("应只有一个改密任务: %v", err)
	}
	task := tasks[0]
	if err := c.AgentResult(srv.ID, account.ID, task.Version, true, ""); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", u.ID} {
		got := c.Store.Snapshot().CredentialFor(srv.ID, id)
		pw, err := c.DecryptCredentialPassword(got.ID, got.PasswordEnc)
		if err != nil || got.ID != account.ID || pw != task.Password || got.Version != task.Version {
			t.Fatal("共享账号未同步")
		}
	}
	if _, err := c.SetCredential(srv.ID, u.ID, "another", "new"); err != nil {
		t.Fatal(err)
	}
	if c.Store.Snapshot().CredentialFor(srv.ID, "").ID != account.ID {
		t.Fatal("重新分配破坏了默认账号")
	}
}

func TestMigrateDuplicateAccounts(t *testing.T) {
	for _, conflict := range []bool{true, false} {
		c := testutil.NewCore(t)
		cr1 := &store.Credential{ID: ids.New(), ServerID: "s", Username: "operator", Version: 2}
		cr2 := &store.Credential{ID: ids.New(), ServerID: "s", Username: ".\\Operator", LegacyUserID: "user", Version: 1}
		pw := "same"
		if conflict {
			pw = "different"
		}
		var err error
		cr1.PasswordEnc, err = c.EncryptCredentialPassword(cr1.ID, "same")
		if err != nil {
			t.Fatal(err)
		}
		cr2.PasswordEnc, err = c.EncryptCredentialPassword(cr2.ID, pw)
		if err != nil {
			t.Fatal(err)
		}
		legacy, err := json.Marshal(&store.State{Version: 1, Credentials: []*store.Credential{cr1, cr2}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(c.Store.Path(), legacy, 0600); err != nil {
			t.Fatal(err)
		}
		if unexpected, err := core.Open(c.Cfg, c.Log); err == nil {
			unexpected.Close()
			t.Fatal("旧数据应由管理员显式迁移")
		}
		err = core.MigrateAccounts(c.Cfg)
		if conflict {
			after, readErr := os.ReadFile(c.Store.Path())
			if err == nil || readErr != nil || !bytes.Equal(after, legacy) {
				t.Fatal("冲突时应原样保留旧文件")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := core.MigrateAccounts(c.Cfg); err != nil {
			t.Fatal(err)
		}
		st := reopen(t, c).Store.Snapshot()
		if st.Version != 2 || len(st.Credentials) != 1 || st.CredentialFor("s", "user") != st.CredentialFor("s", "") || st.Credentials[0].ID != cr1.ID {
			t.Fatal("旧绑定、账号或密码版本丢失")
		}
	}
}

func TestSharedConnectionState(t *testing.T) {
	a, user, srv, _ := setup(t)
	b := reopen(t, a)
	tok, err := a.IssueConnToken(user.ID, srv.ID, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, gate := range []*core.Core{a, b} {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := gate.Authorize(tok, ""); results <- err }()
	}
	wg.Wait()
	close(results)
	accepted, alreadyUsed := 0, 0
	for err := range results {
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, token.ErrReplayed):
			alreadyUsed++
		default:
			t.Fatal(err)
		}
	}
	if accepted != 1 || alreadyUsed != 1 {
		t.Fatal("同一连接授权必须只消费一次")
	}
	fresh, err := a.IssueConnToken(user.ID, srv.ID, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.BlockReconnect(user.ID, srv.ID, time.Minute); err != nil {
		t.Fatal(err)
	}
	restarted := reopen(t, b)
	var blocked *store.ReconnectBlocked
	if _, err := restarted.Authorize(fresh, ""); !errors.As(err, &blocked) {
		t.Fatal("恢复后应拒绝禁连前已经签发的令牌")
	}
	if _, err := a.IssueConnToken(user.ID, srv.ID, "", 0); !errors.As(err, &blocked) {
		t.Fatal("另一实例应执行禁连")
	}
}

func TestControlDrainingPeer(t *testing.T) {
	old, user, srv, _ := setup(t)
	p, addr := startProxy(t, old)
	tok, err := old.IssueConnToken(user.ID, srv.ID, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	conn, negotiation, err := testutil.DialRDP(addr, proxyFP(t, old), tok, true)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if !negotiation.NLA() {
		t.Fatal("交接测试的会话应使用 NLA")
	}
	// 回显后会话已完成注册。
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	next := reopen(t, old)
	startProxy(t, next)
	drained := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { drained <- p.Shutdown(ctx) }()
	ss, err := next.Proxy.Sessions()
	if err != nil || len(ss) != 1 || ss[0].UserID != user.ID || !ss[0].TLS {
		t.Fatalf("新 Gate 读取旧会话失败: %v", err)
	}
	ok, err := next.Proxy.Kill(ss[0], "killed")
	if err != nil || !ok {
		t.Fatalf("跨进程断开失败: %v", err)
	}
	if err := <-drained; err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("已断开会话仍可读取")
	}
	ss, err = next.Proxy.Sessions()
	if err != nil || len(ss) != 0 {
		t.Fatalf("会话清理失败: %v", err)
	}
}

func TestLocalComputerAlias(t *testing.T) {
	c, user, srv, _ := setup(t)
	if _, err := c.GenerateAgentKey(srv.ID, "test"); err != nil {
		t.Fatal(err)
	}
	account, err := c.SetCredential(srv.ID, "", "operator", "initial")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetCredential(srv.ID, user.ID, "WIN01\\OPERATOR", "initial"); err != nil {
		t.Fatal(err)
	}
	if err := c.StartRotation(account.ID, "test"); err == nil {
		t.Fatal("同名账号在确认计算机名前不应独立改密")
	}
	if _, err := c.AgentTasks(srv.ID, "win01"); err != nil {
		t.Fatal(err)
	}
	st := c.Store.Snapshot()
	if len(st.CredentialsOfServer(srv.ID)) != 1 || st.CredentialFor(srv.ID, user.ID).ID != account.ID {
		t.Fatal("应当合并本机账号别名")
	}
	domain, err := c.SetCredential(srv.ID, user.ID, "DOMAIN\\operator", "domain password")
	if err != nil || domain.ID == account.ID {
		t.Fatal("域账号应当独立")
	}
}
