package admin_test

import (
	"encoding/json"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"yunway/gate/internal/core"
	"yunway/gate/internal/ids"
	"yunway/gate/internal/proxy"
	"yunway/gate/internal/store"
	"yunway/gate/internal/testutil"
)

// onlineEnv 启动代理，并让 bob 连上一台服务器。
func onlineEnv(t *testing.T) (*env, *store.User, *store.Server) {
	t.Helper()
	e := newEnv(t)
	win := testutil.NewFakeWindows(t)
	bob := e.c.Store.Snapshot().UserByName("bob")
	srv := &store.Server{ID: ids.New(), Name: "web1", Address: win.Addr}
	if err := e.c.Store.Update(func(st *store.State) error {
		st.Servers = append(st.Servers, srv)
		st.Grants = append(st.Grants, &store.Grant{ID: ids.New(), UserID: bob.ID, ServerID: srv.ID})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p := proxy.New(e.c, proxy.Options{TLSConfig: e.c.ProxyCert.TLSConfig(), RequireNLA: true, Logger: e.c.Log,
		OnSessionStart: e.c.OnSessionStart, OnSessionEnd: e.c.OnSessionEnd, CheckSession: e.c.CheckProxySession})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	if e.c.Proxy, err = proxy.OpenPeers(e.c.Cfg.DataDir, p); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.c.Proxy.Close)
	go p.Serve(ln)

	tok, err := e.c.IssueConnToken(bob.ID, srv.ID, "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	fp, err := e.c.ProxyCert.Fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	conn, _, err := testutil.DialRDP(ln.Addr().String(), fp, tok, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	e.waitOnline(1)
	return e, bob, srv
}

func (e *env) waitOnline(want int) {
	e.t.Helper()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		list, err := e.c.Proxy.Sessions()
		if err != nil {
			e.t.Fatal(err)
		}
		if len(list) == want {
			return
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("在线会话 %d 个，应为 %d 个", len(list), want)
		}
	}
}

// 禁用会断开在线会话；重新启用后可以马上再连，不受禁连影响。
func TestReenabledUserCanConnectImmediately(t *testing.T) {
	e, bob, srv := onlineEnv(t)
	csrf := e.login("boss", "Boss-Pass-123")
	e.mutation(csrf, "/admin/users/"+bob.ID, url.Values{"disabled": {"on"}})
	e.waitOnline(0)
	if _, err := e.c.IssueConnToken(bob.ID, srv.ID, "127.0.0.1", 0); err == nil {
		t.Fatal("禁用后不应能领到连接令牌")
	}
	e.mutation(csrf, "/admin/users/"+bob.ID, url.Values{})
	if _, err := e.c.IssueConnToken(bob.ID, srv.ID, "127.0.0.1", 0); err != nil {
		t.Fatalf("重新启用后应能连接: %v", err)
	}
}

func TestServerDeletionDisconnectsSessions(t *testing.T) {
	e, _, srv := onlineEnv(t)
	csrf := e.login("boss", "Boss-Pass-123")
	loc := e.mutation(csrf, "/admin/servers/"+srv.ID+"/delete", url.Values{"confirm": {srv.Name}})
	if msg, _ := url.QueryUnescape(loc); !strings.Contains(msg, "断开了 1 个远程桌面会话") {
		t.Fatalf("提示应说明断开的会话数: %s", msg)
	}
	e.waitOnline(0)
	found := false
	for _, a := range e.audit() {
		found = found || a.Action == "admin.server.delete" && a.Detail == "断开会话 1 个"
	}
	if !found {
		t.Fatal("审计里没有断开的会话数")
	}
}

func (e *env) audit() (out []core.AuditEntry) {
	e.t.Helper()
	if err := e.c.Audit.ReadRecent(1, 100, func(raw []byte) bool {
		var a core.AuditEntry
		if err := json.Unmarshal(raw, &a); err != nil {
			e.t.Error(err)
			return false
		}
		out = append(out, a)
		return true
	}); err != nil {
		e.t.Fatal(err)
	}
	return out
}
