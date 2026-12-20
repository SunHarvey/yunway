package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"yunway/gate/internal/api"
	"yunway/gate/internal/core"
	"yunway/gate/internal/ids"
	"yunway/gate/internal/proxy"
	"yunway/gate/internal/store"
	"yunway/gate/internal/testutil"
	"yunway/gate/internal/totp"
)

type env struct {
	t   *testing.T
	c   *core.Core
	ts  *httptest.Server
	srv *store.Server
	usr *store.User
	win *testutil.FakeWindows
	// legacyClient 为 true 时不发送 api.SessionErrorsHeader，模拟 12-03 之前的客户端。
	legacyClient bool
}

func newEnv(t *testing.T) *env {
	c := testutil.NewCore(t)
	mux := http.NewServeMux()
	api.New(c).Register(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	u, _, err := c.CreateUser("alice", "Alice", "Alice-Pass-123", false)
	if err != nil {
		t.Fatal(err)
	}
	win := testutil.NewFakeWindows(t)
	s, err := c.CreateServer("web1", "生产", win.Addr, "")
	if err != nil {
		t.Fatal(err)
	}
	c.Store.Update(func(st *store.State) error {
		st.Grants = append(st.Grants, &store.Grant{ID: ids.New(), UserID: u.ID, ServerID: s.ID})
		return nil
	})
	if _, err := c.SetCredential(s.ID, "", "administrator", "Win-Pass-1"); err != nil {
		t.Fatal(err)
	}
	return &env{t: t, c: c, ts: ts, srv: s, usr: u, win: win}
}

func (e *env) do(method, path, tok string, body any, out any) int {
	e.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if !e.legacyClient {
		req.Header.Set(api.SessionErrorsHeader, "1")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func (e *env) login(user, pw, code string) (int, map[string]any) {
	var out map[string]any
	st := e.do("POST", "/api/v1/login", "", map[string]string{"username": user, "password": pw, "totp_code": code}, &out)
	return st, out
}

func TestClientFlow(t *testing.T) {
	e := newEnv(t)
	if st, out := e.login("alice", "wrong", ""); st != 401 || out["error"] != "invalid_credentials" {
		t.Fatalf("错误密码: %d %v", st, out)
	}
	st, out := e.login("alice", "Alice-Pass-123", "")
	if st != 200 {
		t.Fatalf("登录失败: %d %v", st, out)
	}
	tok := out["access_token"].(string)

	var list struct {
		Servers []struct {
			ID                string `json:"id"`
			HasCredential     bool   `json:"has_credential"`
			CredentialVersion int    `json:"credential_version"`
		} `json:"servers"`
	}
	if st := e.do("GET", "/api/v1/servers", tok, nil, &list); st != 200 || len(list.Servers) != 1 {
		t.Fatalf("服务器列表: %d %+v", st, list)
	}
	if !list.Servers[0].HasCredential || list.Servers[0].CredentialVersion != 1 {
		t.Fatalf("凭据信息不对: %+v", list.Servers[0])
	}

	var cred map[string]any
	if st := e.do("GET", "/api/v1/servers/"+e.srv.ID+"/credential", tok, nil, &cred); st != 200 ||
		cred["password"] != "Win-Pass-1" || cred["username"] != "administrator" {
		t.Fatalf("取凭据: %d %v", st, cred)
	}

	var conn map[string]any
	if st := e.do("POST", "/api/v1/servers/"+e.srv.ID+"/connect", tok, nil, &conn); st != 200 {
		t.Fatalf("领令牌: %d %v", st, conn)
	}
	if conn["host"] != "gate.test" || !strings.HasPrefix(conn["token"].(string), "yw1.") {
		t.Fatalf("领令牌结果不对: %v", conn)
	}
	if fp, _ := e.c.ProxyCert.Fingerprint(); conn["tls_sha256"] != fp || len(fp) != 64 {
		t.Fatalf("应返回代理证书指纹 %s: %v", fp, conn["tls_sha256"])
	}
	if _, err := e.c.Authorize(conn["token"].(string), "127.0.0.1"); err != nil {
		t.Fatalf("签发的令牌应能通过代理校验: %v", err)
	}

	// 没有权限的服务器
	other, _ := e.c.CreateServer("db1", "", "10.0.0.6", "")
	if st := e.do("GET", "/api/v1/servers/"+other.ID+"/credential", tok, nil, nil); st != 404 {
		t.Fatalf("无权限应返回 404, got %d", st)
	}
	if st := e.do("POST", "/api/v1/servers/"+other.ID+"/connect", tok, nil, nil); st != 404 {
		t.Fatalf("无权限应返回 404, got %d", st)
	}

	// 用户被禁用后令牌失效
	e.c.Store.Update(func(st *store.State) error {
		u := st.UserByID(e.usr.ID)
		u.Disabled = true
		u.TokenGen++
		return nil
	})
	if st := e.do("GET", "/api/v1/servers", tok, nil, nil); st != 401 {
		t.Fatalf("禁用后应返回 401, got %d", st)
	}
}

func TestCredentialUsesCurrentGrantAndBinding(t *testing.T) {
	e := newEnv(t)
	status, out := e.login("alice", "Alice-Pass-123", "")
	if status != http.StatusOK {
		t.Fatalf("login: %d", status)
	}
	bearer := out["access_token"].(string)
	path := "/api/v1/servers/" + e.srv.ID + "/credential"
	fetch := func(wantStatus int, wantPassword string) {
		t.Helper()
		var result struct{ Password string }
		if got := e.do("GET", path, bearer, nil, &result); got != wantStatus || result.Password != wantPassword {
			t.Fatalf("credential response: status %d, password matches expectation %t", got, result.Password == wantPassword)
		}
	}
	fetch(http.StatusOK, "Win-Pass-1")
	if _, err := e.c.SetCredential(e.srv.ID, e.usr.ID, "alice-win", "Alternate-Test-1"); err != nil {
		t.Fatal(err)
	}
	fetch(http.StatusOK, "Alternate-Test-1")
	if err := e.c.Store.Update(func(st *store.State) error {
		st.SetGrants(e.usr.ID, nil)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	fetch(http.StatusNotFound, "")
}

func TestServerListShowsConfiguredHost(t *testing.T) {
	e := newEnv(t)
	if _, err := e.c.CreateServer("ungranted", "", "10.24.0.99", ""); err != nil {
		t.Fatal(err)
	}
	status, login := e.login("alice", "Alice-Pass-123", "")
	if status != http.StatusOK {
		t.Fatalf("login: %d", status)
	}
	token := login["access_token"].(string)
	for _, tc := range []struct{ address, wantHost string }{
		{"10.24.0.18", "10.24.0.18"},
		{"[2001:db8::10]:3390", "2001:db8::10"},
		{"Win-01.example:3391", "Win-01.example"},
	} {
		if err := e.c.UpdateServer(e.srv.ID, e.srv.Name, e.srv.Group, tc.address, ""); err != nil {
			t.Fatal(err)
		}
		var list struct {
			Servers []struct{ ID, Host string }
		}
		if st := e.do("GET", "/api/v1/servers", token, nil, &list); st != http.StatusOK ||
			len(list.Servers) != 1 || list.Servers[0].ID != e.srv.ID || list.Servers[0].Host != tc.wantHost {
			t.Fatalf("configured %q: status %d, servers %+v", tc.address, st, list.Servers)
		}
	}
}

func TestTOTPLogin(t *testing.T) {
	e := newEnv(t)
	sec, _, err := e.c.EnableTOTP(e.usr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if st, out := e.login("alice", "Alice-Pass-123", ""); st != 401 || out["error"] != "totp_required" {
		t.Fatalf("应要求验证码: %d %v", st, out)
	}
	if st, out := e.login("alice", "Alice-Pass-123", "000000"); st != 401 || out["error"] != "totp_invalid" {
		t.Fatalf("错误验证码: %d %v", st, out)
	}
	code, _ := totp.Code(sec, time.Now())
	if st, out := e.login("alice", "Alice-Pass-123", code); st != 200 {
		t.Fatalf("正确验证码应登录成功: %d %v", st, out)
	}
	if st, _ := e.login("alice", "Alice-Pass-123", code); st != 401 {
		t.Fatalf("同一验证码不能重复使用, got %d", st)
	}
}

func TestConnectChecksServerIdentity(t *testing.T) {
	e := newEnv(t)
	_, out := e.login("alice", "Alice-Pass-123", "")
	tok := out["access_token"].(string)
	path := "/api/v1/servers/" + e.srv.ID + "/connect"
	var res map[string]any

	if st := e.do("POST", path, tok, nil, &res); st != 200 {
		t.Fatalf("首次连接应成功并记录指纹: %d %v", st, res)
	}
	if got := e.c.Store.Snapshot().ServerByID(e.srv.ID).PubKeyFingerprint; got != e.win.Fingerprint() {
		t.Fatalf("应记录 Windows 的证书公钥指纹: %q", got)
	}
	if st := e.do("POST", path, tok, nil, &res); st != 200 {
		t.Fatalf("指纹一致应成功: %d %v", st, res)
	}

	e.win.RotateCert(t)
	res = nil
	if st := e.do("POST", path, tok, nil, &res); st != 409 || res["error"] != "pubkey_mismatch" {
		t.Fatalf("证书变了应拒绝: %d %v", st, res)
	}
	if res["token"] != nil {
		t.Fatal("拒绝时不应返回令牌")
	}

	e.c.SetServerPubkey(e.srv.ID, "")
	e.win.SetNegotiation(true, false, proxy.ProtocolSSL)
	res = nil
	if st := e.do("POST", path, tok, nil, &res); st != 409 || res["error"] != "nla_required" {
		t.Fatalf("没有 NLA 应拒绝: %d %v", st, res)
	}

	e.c.UpdateServer(e.srv.ID, e.srv.Name, e.srv.Group, "127.0.0.1:1", "")
	res = nil
	if st := e.do("POST", path, tok, nil, &res); st != 502 || res["error"] != "server_unreachable" {
		t.Fatalf("连不上应返回 502: %d %v", st, res)
	}
	// 旧的客户端上报接口已经去掉
	if st := e.do("POST", "/api/v1/servers/"+e.srv.ID+"/pubkey", tok, map[string]string{"fingerprint": strings.Repeat("ab", 32)}, nil); st != 404 && st != 405 {
		t.Fatalf("客户端上报指纹的接口应已去掉, got %d", st)
	}
}

func TestAgentRotation(t *testing.T) {
	e := newEnv(t)
	key, err := e.c.GenerateAgentKey(e.srv.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	cred := e.c.Store.Snapshot().CredentialFor(e.srv.ID, "")
	if err := e.c.StartRotation(cred.ID, "test"); err != nil {
		t.Fatal(err)
	}
	agent := func(method, path string, body any, out any) int {
		var rd *bytes.Reader = bytes.NewReader(nil)
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, e.ts.URL+path, rd)
		req.Header.Set("Authorization", "Agent "+key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if out != nil {
			json.NewDecoder(resp.Body).Decode(out)
		}
		return resp.StatusCode
	}
	var tasks struct {
		Tasks []core.AgentTask `json:"tasks"`
	}
	if st := agent("GET", "/agent/v1/tasks", nil, &tasks); st != 200 || len(tasks.Tasks) != 1 {
		t.Fatalf("应有 1 个任务: %d %+v", st, tasks)
	}
	task := tasks.Tasks[0]
	if task.Username != "administrator" || task.Version != 2 || len(task.Password) != 20 {
		t.Fatalf("任务内容不对: %+v", task)
	}
	// 回报前客户端仍拿到旧密码
	if pw := currentPassword(t, e); pw != "Win-Pass-1" {
		t.Fatalf("回报前应仍是旧密码: %s", pw)
	}
	if st := agent("POST", "/agent/v1/tasks/"+task.CredentialID+"/result", map[string]any{"version": 2, "ok": true}, nil); st != 204 {
		t.Fatalf("回报结果: %d", st)
	}
	if pw := currentPassword(t, e); pw != task.Password {
		t.Fatal("回报成功后应使用新密码")
	}
	if agent("GET", "/agent/v1/tasks", nil, &tasks); len(tasks.Tasks) != 0 {
		t.Fatal("完成后不应再有任务")
	}
	// 错误的密钥
	req, _ := http.NewRequest("GET", e.ts.URL+"/agent/v1/tasks", nil)
	req.Header.Set("Authorization", "Agent "+e.srv.ID+".wrong")
	resp, _ := http.DefaultClient.Do(req)
	if resp.StatusCode != 401 {
		t.Fatalf("错误密钥应返回 401, got %d", resp.StatusCode)
	}
}

func currentPassword(t *testing.T, e *env) string {
	cr := e.c.Store.Snapshot().CredentialFor(e.srv.ID, "")
	pw, err := e.c.DecryptCredentialPassword(cr.ID, cr.PasswordEnc)
	if err != nil {
		t.Fatal(err)
	}
	return pw
}

func TestKickBlocksReconnect(t *testing.T) {
	e := newEnv(t)
	_, out := e.login("alice", "Alice-Pass-123", "")
	tok := out["access_token"].(string)
	e.c.BlockReconnect(e.usr.ID, e.srv.ID, 10*time.Minute)
	var res map[string]string
	if st := e.do("POST", "/api/v1/servers/"+e.srv.ID+"/connect", tok, nil, &res); st != 403 || res["error"] != "kicked" {
		t.Fatalf("被强制断开后应禁止重连: %d %v", st, res)
	}
}
