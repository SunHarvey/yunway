package admin_test

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"yunway/gate/internal/core"
	"yunway/gate/internal/proxy"
	"yunway/gate/internal/server"
	"yunway/gate/internal/testutil"
)

type env struct {
	t      *testing.T
	c      *core.Core
	ts     *httptest.Server
	client *http.Client
}

func newEnv(t *testing.T, cidrs ...string) *env {
	c := testutil.NewCore(t)
	c.Cfg.Admin.AllowedCIDRs = cidrs
	h, err := server.NewHTTPHandler(c)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	cl := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if _, _, err := c.CreateUser("boss", "老板", "Boss-Pass-123", true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.CreateUser("bob", "Bob", "Bob-Pass-1234", false); err != nil {
		t.Fatal(err)
	}
	return &env{t: t, c: c, ts: ts, client: cl}
}

func (e *env) get(path string) (int, string) {
	e.t.Helper()
	resp, err := e.client.Get(e.ts.URL + path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (e *env) post(path string, form url.Values) (int, string, string) {
	e.t.Helper()
	resp, err := e.client.PostForm(e.ts.URL+path, form)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Location"), string(b)
}

func TestGrantPageRequiresAdminSession(t *testing.T) {
	e := newEnv(t)
	if status, _ := e.get("/admin/grants"); status != http.StatusFound {
		t.Fatalf("unauthenticated grants status = %d, want 302", status)
	}
	e.login("boss", "Boss-Pass-123")
	if status, body := e.get("/admin/grants"); status != http.StatusOK || !strings.Contains(body, "授权用户") {
		t.Fatalf("grants page status = %d; missing user picker", status)
	}
	if status, _ := e.get("/admin/grants?user=missing"); status != http.StatusNotFound {
		t.Fatalf("unknown user status = %d, want 404", status)
	}
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func (e *env) login(user, pw string) string {
	e.t.Helper()
	st, loc, body := e.post("/admin/login", url.Values{"username": {user}, "password": {pw}})
	if st != http.StatusSeeOther || loc != "/admin/" {
		e.t.Fatalf("登录失败: %d %s %s", st, loc, body)
	}
	_, page := e.get("/admin/")
	m := csrfRe.FindStringSubmatch(page)
	if m == nil {
		e.t.Fatalf("页面中没有 CSRF 值: %s", page)
	}
	return m[1]
}

func TestAdminFlow(t *testing.T) {
	e := newEnv(t)

	if st, loc, _ := e.post("/admin/login", url.Values{"username": {"bob"}, "password": {"Bob-Pass-1234"}}); st == http.StatusSeeOther {
		t.Fatalf("非管理员不应能登录控制台: %s", loc)
	}
	if st, _ := e.get("/admin/users"); st != http.StatusFound {
		t.Fatalf("未登录应跳转登录页, got %d", st)
	}
	csrf := e.login("boss", "Boss-Pass-123")

	for _, p := range []string{"/admin/", "/admin/users", "/admin/servers", "/admin/sessions", "/admin/audit"} {
		if st, body := e.get(p); st != 200 || !strings.Contains(body, "云栈") {
			t.Fatalf("%s 渲染失败: %d", p, st)
		}
	}

	// 没有 CSRF 的修改请求应被拒绝
	if st, _, _ := e.post("/admin/servers", url.Values{"name": {"x"}, "address": {"10.0.0.1"}}); st != http.StatusForbidden {
		t.Fatalf("缺少 CSRF 应返回 403, got %d", st)
	}

	// 添加服务器
	st, loc, _ := e.post("/admin/servers", url.Values{"csrf": {csrf}, "name": {"web1"}, "group": {"生产"}, "address": {"10.0.0.5"}, "win_user": {"administrator"}, "win_password": {"Before-change"}})
	if st != http.StatusSeeOther || !strings.HasPrefix(loc, "/admin/servers/") {
		t.Fatalf("添加服务器失败: %d %s", st, loc)
	}
	srv := e.c.Store.Snapshot().ServerByName("web1")
	if srv == nil || srv.Address != "10.0.0.5:3389" {
		t.Fatalf("服务器未保存或地址未补端口: %+v", srv)
	}
	if st, body := e.get("/admin/servers/" + srv.ID); st != 200 || !strings.Contains(body, "web1") {
		t.Fatalf("服务器详情渲染失败: %d", st)
	}

	// 设置 Windows 账号
	if st, _, _ := e.post("/admin/servers/"+srv.ID+"/credentials", url.Values{"csrf": {csrf}, "win_user": {"administrator"}, "win_password": {"Win-1"}}); st != http.StatusSeeOther {
		t.Fatalf("保存账号失败: %d", st)
	}
	if cr := e.c.Store.Snapshot().CredentialFor(srv.ID, ""); cr == nil || cr.Username != "administrator" {
		t.Fatal("账号未保存")
	}

	// 给 bob 授权分组
	bob := e.c.Store.Snapshot().UserByName("bob")
	if st, _, _ := e.post("/admin/users/"+bob.ID+"/grants", url.Values{"csrf": {csrf}, "revision": {e.grantRevision(bob.ID)}, "group": {"生产"}}); st != http.StatusSeeOther {
		t.Fatalf("保存授权失败: %d", st)
	}
	if !e.c.Store.Snapshot().IsGranted(bob.ID, srv.ID) {
		t.Fatal("授权未生效")
	}
	if st, body := e.get("/admin/users/" + bob.ID); st != 200 || !strings.Contains(body, `/admin/grants?user=`+bob.ID) {
		t.Fatalf("用户详情渲染失败: %d", st)
	}

	// 开启 TOTP 显示一次性密钥
	_, _, body := e.post("/admin/users/"+bob.ID+"/totp", url.Values{"csrf": {csrf}})
	if !strings.Contains(body, "otpauth://totp/") {
		t.Fatalf("应显示 TOTP 链接: %s", body)
	}

	// 新建用户（自动生成密码）
	_, _, body = e.post("/admin/users", url.Values{"csrf": {csrf}, "username": {"carol"}})
	if !strings.Contains(body, "初始密码") {
		t.Fatal("应显示初始密码")
	}

	// 生成改密代理密钥
	_, _, body = e.post("/admin/servers/"+srv.ID+"/agent-key", url.Values{"csrf": {csrf}})
	if !strings.Contains(body, srv.ID+".") || !strings.Contains(body, "agent.json") {
		t.Fatal("应显示改密代理密钥")
	}

	// 不能禁用自己
	boss := e.c.Store.Snapshot().UserByName("boss")
	_, loc, _ = e.post("/admin/users/"+boss.ID, url.Values{"csrf": {csrf}, "is_admin": {"on"}, "disabled": {"on"}})
	if !strings.Contains(loc, "err=") {
		t.Fatal("禁用自己应报错")
	}

	// 审计日志里应有管理员操作
	if _, body := e.get("/admin/audit"); !strings.Contains(body, "admin.server.create") {
		t.Fatal("审计日志中应有添加服务器的记录")
	}

	// 退出后 Cookie 失效
	e.post("/admin/logout", url.Values{"csrf": {csrf}})
	if st, _ := e.get("/admin/"); st != http.StatusFound {
		t.Fatalf("退出后应跳转登录页, got %d", st)
	}
}

func TestAdminIPAllowlist(t *testing.T) {
	e := newEnv(t, "203.0.113.0/24")
	if st, _ := e.get("/admin/login"); st != http.StatusNotFound {
		t.Fatalf("不在允许网段的 IP 应看不到控制台, got %d", st)
	}
	e2 := newEnv(t, "127.0.0.0/8")
	if st, _ := e2.get("/admin/login"); st != 200 {
		t.Fatalf("允许网段的 IP 应能访问, got %d", st)
	}
}

func TestRemoveOneSharedAccountBinding(t *testing.T) {
	e := newEnv(t)
	csrf := e.login("boss", "Boss-Pass-123")
	srv, err := e.c.CreateServer("shared", "", "127.0.0.1:3389", "")
	if err != nil {
		t.Fatal(err)
	}
	path := "/admin/servers/" + srv.ID
	bob := e.c.Store.Snapshot().UserByName("bob")
	post := func(urlPath string, form url.Values) {
		t.Helper()
		form.Set("csrf", csrf)
		status, loc, _ := e.post(urlPath, form)
		if status != http.StatusSeeOther || strings.Contains(loc, "err=") {
			t.Fatalf("提交失败: %d %s", status, loc)
		}
	}
	post(path+"/credentials", url.Values{"win_user": {"shared"}, "win_password": {"test-password"}})
	post(path+"/credentials", url.Values{"win_user": {"SHARED"}, "user_id": {bob.ID}})
	status, html := e.get(path)
	if status != 200 || !strings.Contains(html, "value=\""+bob.ID+"\"") || strings.Contains(html, "test-password") {
		t.Fatal("账号分配页面不正确")
	}
	cred := e.c.Store.Snapshot().CredentialFor(srv.ID, bob.ID)
	post(path+"/credentials/"+cred.ID+"/delete", url.Values{"user_id": {bob.ID}})
	left := e.c.Store.Snapshot().CredentialFor(srv.ID, "")
	if left == nil || left.ID != cred.ID || len(left.Bindings) != 1 || left.Bindings[0] != "" {
		t.Fatal("应只移除指定用户的分配")
	}
}

// 有一个 Gate 进程不响应会话查询时，禁用用户、强制下线、删除用户本身已经生效，
// 仍要写审计，并提示管理员断开会话没有全部成功。
func TestUserChangesAuditedWhenPeerUnresponsive(t *testing.T) {
	e := newEnv(t)
	csrf := e.login("boss", "Boss-Pass-123")

	// 控制套接字放在路径较短的目录里，避免超过系统对套接字路径长度的限制。
	dir, err := os.MkdirTemp("", "yw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	peers, err := proxy.OpenPeers(dir, proxy.New(nil, proxy.Options{}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(peers.Close)
	e.c.Proxy = peers
	// 模拟一个卡住的 Gate 进程：接受连接后不回复就关闭
	ln, err := net.Listen("unix", filepath.Join(dir, "control", "stuck.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()

	bob := e.c.Store.Snapshot().UserByName("bob")
	steps := []struct {
		path, action, done string
		form               url.Values
	}{
		{"/admin/users/" + bob.ID, "admin.user.update", "已保存", url.Values{"disabled": {"on"}}},
		{"/admin/users/" + bob.ID + "/logout", "admin.user.logout_all", "已强制下线", url.Values{}},
		{"/admin/users/" + bob.ID + "/delete", "admin.user.delete", "已删除用户 bob", url.Values{}},
	}
	for _, s := range steps {
		s.form.Set("csrf", csrf)
		status, loc, _ := e.post(s.path, s.form)
		msg, _ := url.QueryUnescape(loc)
		if status != http.StatusSeeOther || !strings.Contains(msg, "err="+s.done) || !strings.Contains(msg, "断开在线会话时出错") {
			t.Fatalf("%s: 应提示操作已生效、但断开会话出错: %d %s", s.action, status, msg)
		}
		found := false
		e.c.Audit.ReadRecent(1, 100, func(raw []byte) bool {
			var a core.AuditEntry
			if json.Unmarshal(raw, &a) == nil && a.Action == s.action && a.UserID == bob.ID &&
				strings.Contains(a.Detail, "断开在线会话时出错") {
				found = true
				return false
			}
			return true
		})
		if !found {
			t.Fatalf("%s: 没有写审计", s.action)
		}
	}
	st := e.c.Store.Snapshot()
	if st.UserByID(bob.ID) != nil {
		t.Fatal("用户应已删除")
	}
}

func TestAdminRequiresReadableCurrentState(t *testing.T) {
	e := newEnv(t)
	csrf := e.login("boss", "Boss-Pass-123")
	path := e.c.Store.Path()
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if status, _ := e.get("/admin/users"); status != http.StatusServiceUnavailable {
		t.Fatalf("GET status = %d", status)
	}
	if status, _, _ := e.post("/admin/users", url.Values{"csrf": {csrf}}); status != http.StatusServiceUnavailable {
		t.Fatalf("POST status = %d", status)
	}
	data, err := os.ReadFile(path + ".saved")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, '!'), 0600); err != nil {
		t.Fatal(err)
	}
	if status, _ := e.get("/admin/users"); status != http.StatusServiceUnavailable {
		t.Fatalf("corrupt state status = %d", status)
	}
	if err := os.Rename(path+".saved", path); err != nil {
		t.Fatal(err)
	}
	if status, _ := e.get("/admin/users"); status != http.StatusOK {
		t.Fatalf("after recovery status = %d", status)
	}
}
