// Package admin 实现云栈·关的管理控制台（服务端渲染的网页，路径前缀 /admin）。
//
// 安全措施：
//   - 只允许 admin.allowed_cidrs 中的来源 IP 访问；
//   - 只有管理员账号能登录，支持 TOTP 二次验证，失败次数过多会锁定；
//   - 登录状态保存在 HttpOnly、SameSite=Strict 的 Cookie 中（签名令牌，有效期 admin_session_ttl）；
//   - 所有修改操作都要校验 CSRF 值，并写审计日志。
package admin

import (
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"yunway/gate/internal/core"
	"yunway/gate/internal/proxy"
	"yunway/gate/internal/store"
	"yunway/gate/internal/token"
)

//go:embed templates/*.html static/*
var assets embed.FS

const cookieName = "yw_admin"

// Handler 是管理控制台。
type Handler struct {
	c       *core.Core
	allowed []*net.IPNet
	pages   map[string]*template.Template
}

// New 创建管理控制台。
func New(c *core.Core) (*Handler, error) {
	h := &Handler{c: c, pages: map[string]*template.Template{}}
	for _, cidr := range c.Cfg.Admin.AllowedCIDRs {
		_, n, err := net.ParseCIDR(cidr)
		if err != nil {
			return nil, err
		}
		h.allowed = append(h.allowed, n)
	}
	names, err := fs.Glob(assets, "templates/*.html")
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		base := strings.TrimSuffix(strings.TrimPrefix(n, "templates/"), ".html")
		if base == "layout" || base == "partials" {
			continue
		}
		t, err := template.New("layout.html").Funcs(funcs).ParseFS(assets, "templates/layout.html", "templates/partials.html", n)
		if err != nil {
			return nil, fmt.Errorf("解析模板 %s: %w", n, err)
		}
		h.pages[base] = t
	}
	return h, nil
}

// Register 注册路由。
func (h *Handler) Register(mux *http.ServeMux) {
	static, _ := fs.Sub(assets, "static")
	mux.Handle("GET /admin/static/", h.ipOnly(http.StripPrefix("/admin/static/", http.FileServer(http.FS(static)))))
	mux.Handle("GET /admin/login", h.ipOnly(http.HandlerFunc(h.loginPage)))
	mux.Handle("POST /admin/login", h.ipOnly(http.HandlerFunc(h.loginSubmit)))
	mux.Handle("GET /admin", http.RedirectHandler("/admin/", http.StatusFound))

	get := func(pattern string, fn pageFunc) { mux.Handle("GET "+pattern, h.ipOnly(h.authed(fn, false))) }
	post := func(pattern string, fn pageFunc) { mux.Handle("POST "+pattern, h.ipOnly(h.authed(fn, true))) }

	get("/admin/{$}", h.dashboard)
	post("/admin/logout", h.logout)

	get("/admin/users", h.users)
	get("/admin/users/new", func(x *req) { x.page(h, "user-new", "创建用户", "users", nil) })
	post("/admin/users", h.userCreate)
	get("/admin/users/{id}", h.userDetail)
	post("/admin/users/{id}", h.userUpdate)
	post("/admin/users/{id}/password", h.userPassword)
	post("/admin/users/{id}/totp", h.userTOTP)
	post("/admin/users/{id}/totp/disable", h.userTOTPDisable)
	post("/admin/users/{id}/logout", h.userLogoutAll)
	post("/admin/users/{id}/grants", h.userGrants)
	post("/admin/users/{id}/delete", h.userDelete)
	get("/admin/grants", h.grants)

	get("/admin/servers", h.servers)
	get("/admin/servers/new", h.serverNew)
	post("/admin/servers", h.serverCreate)
	get("/admin/servers/{id}", h.serverDetail)
	post("/admin/servers/{id}", h.serverUpdate)
	post("/admin/servers/{id}/delete", h.serverDelete)
	post("/admin/servers/{id}/credentials", h.credentialSet)
	post("/admin/servers/{id}/credentials/{cid}/delete", h.credentialDelete)
	post("/admin/servers/{id}/credentials/{cid}/rotate", h.credentialRotate)
	post("/admin/servers/{id}/pubkey/reset", h.pubkeyReset)
	post("/admin/servers/{id}/agent-key", h.agentKey)
	post("/admin/servers/{id}/agent-key/delete", h.agentKeyDelete)

	get("/admin/sessions", h.sessions)
	post("/admin/sessions/{id}/kill", h.sessionKill)
	get("/admin/audit", h.audit)
}

// ---------- 中间件 ----------

func (h *Handler) ipAllowed(ip string) bool {
	if len(h.allowed) == 0 {
		return true
	}
	p := net.ParseIP(ip)
	if p == nil {
		return false
	}
	for _, n := range h.allowed {
		if n.Contains(p) {
			return true
		}
	}
	return false
}

func (h *Handler) ipOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.c.Cfg.Admin.Enabled || !h.ipAllowed(h.c.ClientIP(r)) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; form-action 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

// req 是一次已登录请求的上下文。
type req struct {
	sessionWarning string
	w              http.ResponseWriter
	r              *http.Request
	admin          *store.User
	claims         token.AccessClaims
	ip             string
}

type pageFunc func(x *req)

func (h *Handler) authed(fn pageFunc, isPost bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ck, err := r.Cookie(cookieName)
		if err != nil {
			http.Redirect(w, r, "/admin/login", http.StatusFound)
			return
		}
		claims, err := h.c.Signer.ParseAccess(ck.Value, token.KindAdmin, h.c.Now())
		if err != nil {
			h.clearCookie(w, r)
			http.Redirect(w, r, "/admin/login?err="+url.QueryEscape("登录已过期，请重新登录"), http.StatusFound)
			return
		}
		st, err := h.c.Store.ReadCurrent()
		if err != nil {
			h.c.Log.Error("无法读取管理员权限", "err", err)
			http.Error(w, "暂时无法核对管理员权限，请稍后重试", http.StatusServiceUnavailable)
			return
		}
		u := st.UserByID(claims.UserID)
		if u == nil || u.Disabled || !u.IsAdmin || u.TokenGen != claims.Gen {
			h.clearCookie(w, r)
			http.Redirect(w, r, "/admin/login", http.StatusFound)
			return
		}
		x := &req{w: w, r: r, admin: u, claims: claims, ip: h.c.ClientIP(r)}
		if isPost {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			if err := r.ParseForm(); err != nil {
				http.Error(w, "请求格式错误", http.StatusBadRequest)
				return
			}
			if r.PostForm.Get("csrf") != h.c.Signer.CSRF(claims) {
				http.Error(w, "页面已过期，请刷新后重试", http.StatusForbidden)
				return
			}
		}
		fn(x)
	})
}

func (h *Handler) setCookie(w http.ResponseWriter, r *http.Request, value string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: value, Path: "/admin", MaxAge: int(ttl.Seconds()),
		HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode,
	})
}

func (h *Handler) clearCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/admin", MaxAge: -1,
		HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode})
}

// ---------- 渲染 ----------

type pageData struct {
	Title    string
	Nav      string
	Admin    *store.User
	CSRF     string
	Flash    string
	FlashErr string
	Data     any
}

func (h *Handler) render(w http.ResponseWriter, name string, d pageData) {
	t := h.pages[name]
	if t == nil {
		http.Error(w, "模板不存在: "+name, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.Execute(w, d); err != nil {
		h.c.Log.Error("渲染页面失败", "page", name, "err", err)
	}
}

func (x *req) page(h *Handler, name, title, nav string, data any) {
	q := x.r.URL.Query()
	h.render(x.w, name, pageData{
		Title: title, Nav: nav, Admin: x.admin, CSRF: h.c.Signer.CSRF(x.claims),
		Flash: q.Get("ok"), FlashErr: strings.TrimSpace(q.Get("err") + " " + x.sessionWarning), Data: data,
	})
}

// back 重定向回某个页面并带上提示信息。
func (x *req) back(path string, err error, okMsg string) {
	path, fragment, hasFragment := strings.Cut(path, "#")
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	if err != nil {
		path += sep + "err=" + url.QueryEscape(err.Error())
	} else if okMsg != "" {
		path += sep + "ok=" + url.QueryEscape(okMsg)
	}
	if hasFragment {
		path += "#" + fragment
	}
	http.Redirect(x.w, x.r, path, http.StatusSeeOther)
}

func (h *Handler) audit2(x *req, e core.AuditEntry) {
	e.Operator = x.admin.Username
	if e.IP == "" {
		e.IP = x.ip
	}
	e.OK = true
	h.c.Record(e)
}

// secretPage 显示只出现一次的敏感信息（初始密码、TOTP 密钥、改密代理密钥）。
type secretData struct {
	Heading string
	Items   []secretItem
	Note    string
	Back    string
	Grant   string
}

type secretItem struct {
	Label string
	Value string
	Pre   bool
}

func (x *req) secret(h *Handler, d secretData) {
	x.page(h, "secret", d.Heading, "", d)
}

var funcs = template.FuncMap{
	"fmtTime": func(t any) string {
		switch v := t.(type) {
		case time.Time:
			if v.IsZero() {
				return "-"
			}
			return v.Local().Format("2006-01-02 15:04:05")
		case *time.Time:
			if v == nil || v.IsZero() {
				return "-"
			}
			return v.Local().Format("2006-01-02 15:04:05")
		}
		return "-"
	},
	"since": func(t time.Time) string {
		d := time.Since(t).Round(time.Second)
		if d < time.Minute {
			return fmt.Sprintf("%d 秒", int(d.Seconds()))
		}
		if d < time.Hour {
			return fmt.Sprintf("%d 分钟", int(d.Minutes()))
		}
		return fmt.Sprintf("%d 小时 %d 分钟", int(d.Hours()), int(d.Minutes())%60)
	},
	"dur": func(a, b time.Time) string {
		d := b.Sub(a).Round(time.Second)
		if d < time.Minute {
			return fmt.Sprintf("%d 秒", int(d.Seconds()))
		}
		if d < time.Hour {
			return fmt.Sprintf("%d 分 %d 秒", int(d.Minutes()), int(d.Seconds())%60)
		}
		return fmt.Sprintf("%d 小时 %d 分", int(d.Hours()), int(d.Minutes())%60)
	},
	"bytes": func(n int64) string {
		switch {
		case n >= 1<<30:
			return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
		case n >= 1<<20:
			return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
		case n >= 1<<10:
			return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
		}
		return fmt.Sprintf("%d B", n)
	},
	"short": func(s string) string {
		if len(s) > 16 {
			return s[:16] + "…"
		}
		return s
	},
	"dict": func(kv ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			k, _ := kv[i].(string)
			m[k] = kv[i+1]
		}
		return m
	},
	"reason": func(r string) string {
		switch r {
		case "client_closed":
			return "客户端断开"
		case "server_closed":
			return "服务器断开"
		case "killed":
			return "管理员强制断开"
		case "shutdown":
			return "服务停止"
		case "user_disabled":
			return "用户被禁用"
		case "user_deleted":
			return "用户被删除"
		case "server_deleted":
			return "服务器被删除"
		}
		return r
	},
	"levelClass": func(level string) string {
		switch level {
		case core.CheckFail:
			return "bad"
		case core.CheckWarn:
			return "warn"
		}
		return "good"
	},
}

// ---------- 登录 ----------

type loginData struct {
	Username string
	NeedTOTP bool
}

func (h *Handler) loginPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	h.render(w, "login", pageData{Title: "登录", FlashErr: q.Get("err"), Data: loginData{}})
}

func (h *Handler) loginSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "请求格式错误", http.StatusBadRequest)
		return
	}
	username := r.PostForm.Get("username")
	ip := h.c.ClientIP(r)
	u, err := h.c.Login(username, r.PostForm.Get("password"), r.PostForm.Get("totp"), ip, true, "admin")
	if err != nil {
		d := loginData{Username: username}
		msg := err.Error()
		if errors.Is(err, core.ErrTOTPRequired) {
			d.NeedTOTP = true
			msg = "请输入验证器 App 上的 6 位验证码"
		} else if errors.Is(err, core.ErrTOTPInvalid) {
			d.NeedTOTP = true
		} else if errors.Is(err, core.ErrNotAdmin) || errors.Is(err, core.ErrUserDisabled) {
			msg = core.ErrInvalidLogin.Error()
		}
		w.WriteHeader(http.StatusUnauthorized)
		h.render(w, "login", pageData{Title: "登录", FlashErr: msg, Data: d})
		return
	}
	ttl := h.c.Cfg.Security.AdminSessionTTL.Duration
	tok, _, err := h.c.Signer.IssueAccess(token.KindAdmin, u.ID, u.TokenGen, ttl, h.c.Now())
	if err != nil {
		http.Error(w, "签发令牌失败", http.StatusInternalServerError)
		return
	}
	h.setCookie(w, r, tok, ttl)
	http.Redirect(w, r, "/admin/", http.StatusSeeOther)
}

func (h *Handler) logout(x *req) {
	h.clearCookie(x.w, x.r)
	h.audit2(x, core.AuditEntry{Action: "admin.logout", UserID: x.admin.ID, Username: x.admin.Username})
	http.Redirect(x.w, x.r, "/admin/login", http.StatusSeeOther)
}

// ---------- 首页 ----------

type dashboardData struct {
	Users, Servers, Online int
	Checks                 []core.CheckResult
	Sessions               []sessionView
	Recent                 []core.AuditEntry
	Pending                []pendingView
	Version                string
}

type pendingView struct {
	Server   *store.Server
	Cred     *store.Credential
	Attempts int
	Error    string
}

func (h *Handler) onlineSessions(x *req) []sessionView {
	if h.c.Proxy == nil {
		return nil
	}
	list, err := h.c.Proxy.Sessions()
	if err != nil {
		h.c.Log.Error("查询在线会话失败", "err", err)
		x.sessionWarning = "部分 Gate 进程未响应，在线会话列表可能不完整"
	}
	return list
}

// 先记录禁连，再让拥有连接的进程断开，避免客户端在两个动作之间自动重连。
// block 为 0 时不禁连：用户已禁用或删除时，签发和使用令牌都会被拒绝，不需要再禁连
// （留下的禁连记录会让重新启用的用户仍然连不上）。
func (h *Handler) disconnectUser(id, reason string, block time.Duration) (int, error) {
	if h.c.Proxy == nil {
		return 0, nil
	}
	ofUser := func(s proxy.OwnedSession) bool { return s.UserID == id }
	sessions, err := h.c.Proxy.Sessions()
	if block > 0 {
		if err == nil && !slices.ContainsFunc(sessions, ofUser) {
			return 0, nil
		}
		if err := h.c.BlockReconnect(id, "", block); err != nil {
			return 0, err
		}
		// 把初次查询与禁连生效之间建立的会话也包括在内。
		sessions, err = h.c.Proxy.Sessions()
	}
	killed, kerr := h.killSessions(sessions, ofUser, reason)
	return killed, errors.Join(err, kerr)
}

// disconnectServer 断开某台服务器的全部在线会话。服务器要先从状态文件中删除：
// 正在建立的连接在登记为在线会话后还会再核对一次授权，不会漏掉。
func (h *Handler) disconnectServer(id, reason string) (int, error) {
	if h.c.Proxy == nil {
		return 0, nil
	}
	sessions, err := h.c.Proxy.Sessions()
	killed, kerr := h.killSessions(sessions, func(s proxy.OwnedSession) bool { return s.ServerID == id }, reason)
	return killed, errors.Join(err, kerr)
}

func (h *Handler) killSessions(sessions []proxy.OwnedSession, match func(proxy.OwnedSession) bool, reason string) (int, error) {
	var killed int
	var err error
	for _, s := range sessions {
		if !match(s) {
			continue
		}
		ok, e := h.c.Proxy.Kill(s, reason)
		err = errors.Join(err, e)
		if ok {
			killed++
		}
	}
	return killed, err
}

// 禁用、强制下线、删除用户或删除服务器时，改动已经保存；断开在线会话没有全部成功也要照常写审计，
// 再把情况告诉管理员（某个 Gate 进程未响应时，它上面的会话可能还在）。

// withDisconnectError 在审计详情后面附上断开会话时的错误。
func withDisconnectError(detail string, err error) string {
	if err == nil {
		return detail
	}
	if detail != "" {
		detail += "；"
	}
	return detail + "断开在线会话时出错：" + err.Error()
}

// disconnectFailed 返回给管理员看的提示；err 为 nil 时返回 nil。
func disconnectFailed(done string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s，但断开在线会话时出错，请到会话页面核对：%v", done, err)
}

func (h *Handler) dashboard(x *req) {
	st := h.c.Store.Snapshot()
	d := dashboardData{
		Users: len(st.Users), Servers: len(st.Servers),
		Checks: h.c.SecurityCheck(), Sessions: h.onlineSessions(x),
	}
	d.Online = len(d.Sessions)
	d.Recent = h.readAudit(2, 15, nil)
	for _, cr := range st.Credentials {
		if cr.Pending != nil {
			d.Pending = append(d.Pending, pendingView{Server: st.ServerByID(cr.ServerID), Cred: cr,
				Attempts: cr.Pending.Attempts, Error: cr.Pending.LastError})
		}
	}
	x.page(h, "dashboard", "概览", "dashboard", d)
}

// ---------- 用户 ----------

type userRow struct {
	U       *store.User
	Visible int
}

func (h *Handler) users(x *req) {
	st := h.c.Store.Snapshot()
	d := struct {
		Rows       []userRow
		Authorized int
	}{}
	for _, u := range sortedUsers(st) {
		n := len(st.GrantedServers(u.ID))
		d.Rows = append(d.Rows, userRow{U: u, Visible: n})
		if n > 0 {
			d.Authorized++
		}
	}
	x.page(h, "users", "用户管理", "users", d)
}

func (h *Handler) userCreate(x *req) {
	f := x.r.PostForm
	u, gen, err := h.c.CreateUser(f.Get("username"), f.Get("display_name"), f.Get("password"), f.Get("is_admin") == "on")
	if err != nil {
		x.back("/admin/users/new", err, "")
		return
	}
	h.audit2(x, core.AuditEntry{Action: "admin.user.create", UserID: u.ID, Username: u.Username})
	if gen != "" {
		x.secret(h, secretData{
			Heading: "已创建用户 " + u.Username,
			Items:   []secretItem{{Label: "用户名", Value: u.Username}, {Label: "初始密码", Value: gen}},
			Note:    "密码只显示这一次，请通过安全的方式告诉使用者。",
			Back:    "/admin/users/" + u.ID,
			Grant:   grantPath(u.ID),
		})
		return
	}
	x.back("/admin/users/"+u.ID, nil, "已创建用户")
}

type groupGrantOption struct {
	Name    string
	Count   int
	Checked bool
}

type serverGrantOption struct {
	Server    *store.Server
	Checked   bool
	Inherited bool
}

type grantsData struct {
	Revision string
	Users    []*store.User
	User     *store.User
	Groups   []groupGrantOption
	Servers  []serverGrantOption
	Visible  int
}

func grantPath(id string) string {
	return "/admin/grants?user=" + url.QueryEscape(id)
}

// 按授权内容生成版本，CLI 和其他 Gate 进程写入的变动也能被检测到。
func grantRevision(st *store.State, userID string) string {
	var entries []string
	for _, g := range st.GrantsOfUser(userID) {
		entries = append(entries, fmt.Sprintf("%q %q", g.Group, g.ServerID))
	}
	sort.Strings(entries)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(entries, "\n"))))
}

func (h *Handler) grants(x *req) {
	st := h.c.Store.Snapshot()
	d := grantsData{Users: sortedUsers(st)}
	if id := x.r.URL.Query().Get("user"); id != "" {
		d.User = st.UserByID(id)
		if d.User == nil {
			http.NotFound(x.w, x.r)
			return
		}
	} else if len(d.Users) > 0 {
		d.User = d.Users[0]
	}
	if d.User != nil {
		d.Revision = grantRevision(st, d.User.ID)
		d.Visible = len(st.GrantedServers(d.User.ID))
		selectedGroups := map[string]bool{}
		selectedServers := map[string]bool{}
		for _, g := range st.GrantsOfUser(d.User.ID) {
			if g.Group != "" {
				selectedGroups[g.Group] = true
			}
			if g.ServerID != "" {
				selectedServers[g.ServerID] = true
			}
		}
		counts := map[string]int{}
		servers := slices.Clone(st.Servers)
		store.SortServers(servers)
		for _, s := range servers {
			counts[s.Group]++
			d.Servers = append(d.Servers, serverGrantOption{s, selectedServers[s.ID], selectedGroups[s.Group]})
		}
		for _, g := range st.Groups() {
			d.Groups = append(d.Groups, groupGrantOption{g, counts[g], selectedGroups[g]})
		}
		// A currently empty group may still carry a saved grant for future servers.
		for g := range selectedGroups {
			if counts[g] == 0 {
				d.Groups = append(d.Groups, groupGrantOption{g, 0, true})
			}
		}
		sort.Slice(d.Groups, func(i, j int) bool { return d.Groups[i].Name < d.Groups[j].Name })
	}
	x.page(h, "grants", "访问授权", "grants", d)
}

func sortedUsers(st *store.State) []*store.User {
	users := slices.Clone(st.Users)
	sort.Slice(users, func(i, j int) bool { return strings.ToLower(users[i].Username) < strings.ToLower(users[j].Username) })
	return users
}

type userCredView struct {
	Server *store.Server
	Cred   *store.Credential
}

type userDetailData struct {
	U           *store.User
	Self        bool
	Visible     int
	Credentials []userCredView
	Sessions    []sessionView
}

func (h *Handler) userDetail(x *req) {
	st := h.c.Store.Snapshot()
	u := st.UserByID(x.r.PathValue("id"))
	if u == nil {
		http.NotFound(x.w, x.r)
		return
	}
	d := userDetailData{U: u, Self: u.ID == x.admin.ID, Visible: len(st.GrantedServers(u.ID))}
	for _, cr := range st.Credentials {
		if slices.Contains(cr.Bindings, u.ID) {
			d.Credentials = append(d.Credentials, userCredView{Server: st.ServerByID(cr.ServerID), Cred: cr})
		}
	}
	for _, s := range h.onlineSessions(x) {
		if s.UserID == u.ID {
			d.Sessions = append(d.Sessions, s)
		}
	}
	x.page(h, "user", "用户 "+u.Username, "users", d)
}

func (h *Handler) userUpdate(x *req) {
	id := x.r.PathValue("id")
	f := x.r.PostForm
	isAdmin, disabled := f.Get("is_admin") == "on", f.Get("disabled") == "on"
	if id == x.admin.ID && (!isAdmin || disabled) {
		x.back("/admin/users/"+id, errors.New("不能取消自己的管理员身份或禁用自己"), "")
		return
	}
	var name string
	err := h.c.Store.Update(func(st *store.State) error {
		u := st.UserByID(id)
		if u == nil {
			return store.ErrNotFound
		}
		u.DisplayName = strings.TrimSpace(f.Get("display_name"))
		if u.DisplayName == "" {
			u.DisplayName = u.Username
		}
		if u.IsAdmin != isAdmin || u.Disabled != disabled {
			u.TokenGen++
		}
		u.IsAdmin, u.Disabled = isAdmin, disabled
		u.UpdatedAt = h.c.Now()
		name = u.Username
		return nil
	})
	if err != nil {
		x.back("/admin/users/"+id, err, "")
		return
	}
	var derr error
	if disabled {
		_, derr = h.disconnectUser(id, "user_disabled", 0)
	}
	h.audit2(x, core.AuditEntry{Action: "admin.user.update", UserID: id, Username: name,
		Detail: withDisconnectError(fmt.Sprintf("管理员=%v 禁用=%v", isAdmin, disabled), derr)})
	x.back("/admin/users/"+id, disconnectFailed("已保存", derr), "已保存")
}

func (h *Handler) userPassword(x *req) {
	id := x.r.PathValue("id")
	u := h.c.Store.Snapshot().UserByID(id)
	if u == nil {
		http.NotFound(x.w, x.r)
		return
	}
	gen, err := h.c.SetUserPassword(id, x.r.PostForm.Get("password"))
	if err != nil {
		x.back("/admin/users/"+id, err, "")
		return
	}
	h.audit2(x, core.AuditEntry{Action: "admin.user.password", UserID: id, Username: u.Username})
	if id == x.admin.ID {
		// 改自己的密码后旧 Cookie 失效，需要重新登录
		h.clearCookie(x.w, x.r)
	}
	if gen != "" {
		x.secret(h, secretData{
			Heading: "已重置 " + u.Username + " 的密码",
			Items:   []secretItem{{Label: "新密码", Value: gen}},
			Note:    "密码只显示这一次。该用户已登录的客户端需要重新登录。",
			Back:    "/admin/users/" + id,
		})
		return
	}
	x.back("/admin/users/"+id, nil, "密码已修改，该用户已登录的客户端需要重新登录")
}

func (h *Handler) userTOTP(x *req) {
	id := x.r.PathValue("id")
	u := h.c.Store.Snapshot().UserByID(id)
	if u == nil {
		http.NotFound(x.w, x.r)
		return
	}
	sec, uri, err := h.c.EnableTOTP(id)
	if err != nil {
		x.back("/admin/users/"+id, err, "")
		return
	}
	h.audit2(x, core.AuditEntry{Action: "admin.user.totp", UserID: id, Username: u.Username})
	if id == x.admin.ID {
		h.clearCookie(x.w, x.r)
	}
	x.secret(h, secretData{
		Heading: "已为 " + u.Username + " 开启二次验证",
		Items: []secretItem{
			{Label: "密钥（在验证器 App 中选择\"手动输入\"）", Value: sec},
			{Label: "或把这个链接生成二维码扫描", Value: uri, Pre: true},
		},
		Note: "密钥只显示这一次。可以使用 Google Authenticator、Microsoft Authenticator、腾讯身份验证器等 App。" +
			"该用户已登录的客户端需要重新登录。",
		Back: "/admin/users/" + id,
	})
}

func (h *Handler) userTOTPDisable(x *req) {
	id := x.r.PathValue("id")
	var name string
	err := h.c.Store.Update(func(st *store.State) error {
		u := st.UserByID(id)
		if u == nil {
			return store.ErrNotFound
		}
		u.TOTPSecretEnc = ""
		u.TokenGen++
		u.UpdatedAt = h.c.Now()
		name = u.Username
		return nil
	})
	if err == nil {
		h.audit2(x, core.AuditEntry{Action: "admin.user.totp_off", UserID: id, Username: name})
		if id == x.admin.ID {
			h.clearCookie(x.w, x.r)
		}
	}
	x.back("/admin/users/"+id, err, "已关闭二次验证")
}

func (h *Handler) userLogoutAll(x *req) {
	id := x.r.PathValue("id")
	var name string
	err := h.c.Store.Update(func(st *store.State) error {
		u := st.UserByID(id)
		if u == nil {
			return store.ErrNotFound
		}
		u.TokenGen++
		name = u.Username
		return nil
	})
	if err != nil {
		x.back("/admin/users/"+id, err, "")
		return
	}
	killed, derr := h.disconnectUser(id, "killed", 10*time.Minute)
	h.audit2(x, core.AuditEntry{Action: "admin.user.logout_all", UserID: id, Username: name,
		Detail: withDisconnectError(fmt.Sprintf("断开会话 %d 个", killed), derr)})
	x.back("/admin/users/"+id, disconnectFailed(fmt.Sprintf("已强制下线，断开了 %d 个远程桌面会话", killed), derr),
		fmt.Sprintf("已强制下线，断开了 %d 个远程桌面会话（10 分钟内不能重连）", killed))
}

func (h *Handler) userGrants(x *req) {
	id := x.r.PathValue("id")
	f := x.r.PostForm
	var name string
	var savedGroups []string
	var savedServers int
	err := h.c.Store.Update(func(st *store.State) error {
		u := st.UserByID(id)
		if u == nil {
			return store.ErrNotFound
		}
		name = u.Username
		var grants []*store.Grant
		if f.Get("revision") != grantRevision(st, id) {
			return errors.New("授权已变更或页面已过期，请核对最新授权后重新保存")
		}
		groups := map[string]bool{}
		for _, g := range st.Groups() {
			groups[g] = true
		}
		for _, g := range st.GrantsOfUser(id) {
			if g.Group != "" {
				groups[g.Group] = true
			}
		}
		for _, g := range f["group"] {
			if groups[g] {
				grants = append(grants, &store.Grant{ID: newID(), UserID: id, Group: g})
				delete(groups, g)
				savedGroups = append(savedGroups, g)
			}
		}
		seenServers := map[string]bool{}
		for _, sid := range f["server"] {
			if !seenServers[sid] && st.ServerByID(sid) != nil {
				grants = append(grants, &store.Grant{ID: newID(), UserID: id, ServerID: sid})
				seenServers[sid] = true
				savedServers++
			}
		}
		st.SetGrants(id, grants)
		return nil
	})
	if err == nil {
		h.audit2(x, core.AuditEntry{Action: "admin.user.grants", UserID: id, Username: name,
			Detail: fmt.Sprintf("分组 %v，单独授权服务器 %d 台", savedGroups, savedServers)})
	}
	path := grantPath(id)
	if errors.Is(err, store.ErrNotFound) {
		path = "/admin/grants"
	}
	x.back(path, err, "授权已保存。已收回的服务器会在客户端下次同步时移除；正在进行的连接可在在线会话中断开。")
}

func (h *Handler) userDelete(x *req) {
	id := x.r.PathValue("id")
	if id == x.admin.ID {
		x.back("/admin/users/"+id, errors.New("不能删除自己"), "")
		return
	}
	var name string
	err := h.c.Store.Update(func(st *store.State) error {
		u := st.UserByID(id)
		if u == nil {
			return store.ErrNotFound
		}
		name = u.Username
		users := st.Users[:0]
		for _, x := range st.Users {
			if x.ID != id {
				users = append(users, x)
			}
		}
		st.Users = users
		st.SetGrants(id, nil)
		for _, cr := range slices.Clone(st.Credentials) {
			st.Unbind(cr, id)
		}
		return nil
	})
	if err != nil {
		x.back("/admin/users/"+id, err, "")
		return
	}
	_, derr := h.disconnectUser(id, "user_deleted", 0)
	h.audit2(x, core.AuditEntry{Action: "admin.user.delete", UserID: id, Username: name, Detail: withDisconnectError("", derr)})
	x.back("/admin/users", disconnectFailed("已删除用户 "+name, derr), "已删除用户 "+name)
}

// ---------- 服务器 ----------

type serverRow struct {
	S     *store.Server
	Creds int
	Users int
}

func (h *Handler) servers(x *req) {
	st := h.c.Store.Snapshot()
	list := append([]*store.Server(nil), st.Servers...)
	store.SortServers(list)
	var rows []serverRow
	for _, s := range list {
		n := 0
		for _, u := range st.Users {
			if st.IsGranted(u.ID, s.ID) {
				n++
			}
		}
		rows = append(rows, serverRow{S: s, Creds: len(st.CredentialsOfServer(s.ID)), Users: n})
	}
	x.page(h, "servers", "Windows 服务器", "servers", struct {
		Rows   []serverRow
		Groups []string
	}{rows, st.Groups()})
}

func (h *Handler) serverNew(x *req) {
	st := h.c.Store.Snapshot()
	usersByGroup := map[string]map[string]bool{}
	for _, g := range st.Groups() {
		usersByGroup[g] = map[string]bool{}
	}
	for _, g := range st.Grants {
		if g.Group == "" || st.UserByID(g.UserID) == nil {
			continue
		}
		if usersByGroup[g.Group] == nil {
			usersByGroup[g.Group] = map[string]bool{}
		}
		usersByGroup[g.Group][g.UserID] = true
	}
	counts := map[string]int{}
	for group, users := range usersByGroup {
		counts[group] = len(users)
	}
	x.page(h, "server-new", "添加 Windows 服务器", "servers", counts)
}

func serverCreateAddress(f url.Values) (string, error) {
	host := strings.TrimSpace(f.Get("address"))
	if !f.Has("port") { // 老版控制台直接提交 address（可含端口）。
		return host, nil
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if strings.ContainsAny(host, ":[]") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() {
			return "", errors.New("地址应为 Gate 可达的主机名或 IP，请在 RDP 端口栏填写端口")
		}
	}
	return net.JoinHostPort(host, strings.TrimSpace(f.Get("port"))), nil
}

func (h *Handler) serverCreate(x *req) {
	f := x.r.PostForm
	address, err := serverCreateAddress(f)
	if err != nil {
		x.back("/admin/servers/new", err, "")
		return
	}
	s, cr, err := h.c.CreateServerWithCredential(f.Get("name"), f.Get("group"), address, f.Get("description"), f.Get("win_user"), f.Get("win_password"))
	if err != nil {
		x.back("/admin/servers/new", err, "")
		return
	}
	h.audit2(x, core.AuditEntry{Action: "admin.server.create", ServerID: s.ID, ServerName: s.Name, Detail: s.Address})
	h.audit2(x, core.AuditEntry{Action: "admin.credential.set", ServerID: s.ID, ServerName: s.Name,
		Detail: fmt.Sprintf("Windows 账号 %s 版本 %d", cr.Username, cr.Version)})
	x.back("/admin/servers/"+s.ID, nil, "已添加服务器并保存默认 Windows 凭据。")
}

type credView struct {
	C       *store.Credential
	ForUser *store.User
}

type serverDetailData struct {
	S           *store.Server
	Credentials []credView
	Users       []*store.User
	Granted     []*store.User
	Sessions    []sessionView
	Groups      []string
	Rotation    bool
}

func (h *Handler) serverDetail(x *req) {
	st := h.c.Store.Snapshot()
	s := st.ServerByID(x.r.PathValue("id"))
	if s == nil {
		http.NotFound(x.w, x.r)
		return
	}
	d := serverDetailData{S: s, Groups: st.Groups(), Rotation: h.c.Cfg.Rotation.Interval.Duration > 0}
	for _, cr := range st.CredentialsOfServer(s.ID) {
		for _, id := range cr.Bindings {
			d.Credentials = append(d.Credentials, credView{C: cr, ForUser: st.UserByID(id)})
		}
	}
	sort.Slice(d.Credentials, func(i, j int) bool { return d.Credentials[i].ForUser == nil && d.Credentials[j].ForUser != nil })
	for _, u := range st.Users {
		d.Users = append(d.Users, u)
		if st.IsGranted(u.ID, s.ID) {
			d.Granted = append(d.Granted, u)
		}
	}
	for _, ss := range h.onlineSessions(x) {
		if ss.ServerID == s.ID {
			d.Sessions = append(d.Sessions, ss)
		}
	}
	x.page(h, "server", "服务器 "+s.Name, "servers", d)
}

func (h *Handler) serverUpdate(x *req) {
	id := x.r.PathValue("id")
	f := x.r.PostForm
	err := h.c.UpdateServer(id, f.Get("name"), f.Get("group"), f.Get("address"), f.Get("description"))
	if err == nil {
		h.audit2(x, core.AuditEntry{Action: "admin.server.update", ServerID: id, ServerName: f.Get("name"), Detail: f.Get("address")})
	}
	x.back("/admin/servers/"+id, err, "已保存")
}

func (h *Handler) serverDelete(x *req) {
	id := x.r.PathValue("id")
	s := h.c.Store.Snapshot().ServerByID(id)
	if s == nil {
		http.NotFound(x.w, x.r)
		return
	}
	if x.r.PostForm.Get("confirm") != s.Name {
		x.back("/admin/servers/"+id, errors.New("请输入服务器名称确认删除"), "")
		return
	}
	err := h.c.Store.Update(func(st *store.State) error {
		st.RemoveServer(id)
		return nil
	})
	if err != nil {
		x.back("/admin/servers/"+id, err, "")
		return
	}
	killed, derr := h.disconnectServer(id, "server_deleted")
	done := fmt.Sprintf("已删除服务器 %s，断开了 %d 个远程桌面会话", s.Name, killed)
	h.audit2(x, core.AuditEntry{Action: "admin.server.delete", ServerID: id, ServerName: s.Name,
		Detail: withDisconnectError(fmt.Sprintf("断开会话 %d 个", killed), derr)})
	x.back("/admin/servers", disconnectFailed(done, derr), done)
}

func (h *Handler) credentialSet(x *req) {
	id := x.r.PathValue("id")
	f := x.r.PostForm
	srv := h.c.Store.Snapshot().ServerByID(id)
	if srv == nil {
		http.NotFound(x.w, x.r)
		return
	}
	cr, err := h.c.SetCredential(id, f.Get("user_id"), f.Get("win_user"), f.Get("win_password"))
	if err != nil {
		x.back("/admin/servers/"+id, err, "")
		return
	}
	h.audit2(x, core.AuditEntry{Action: "admin.credential.set", ServerID: id, ServerName: srv.Name,
		Detail: fmt.Sprintf("Windows 账号 %s 版本 %d", cr.Username, cr.Version)})
	x.back("/admin/servers/"+id, nil, "Windows 账号已保存，客户端下次同步时使用新密码")
}

func (h *Handler) credentialDelete(x *req) {
	id, cid := x.r.PathValue("id"), x.r.PathValue("cid")
	var name, user string
	err := h.c.Store.Update(func(st *store.State) error {
		cr := st.CredentialByID(cid)
		if cr == nil || cr.ServerID != id {
			return store.ErrNotFound
		}
		user = cr.Username
		if s := st.ServerByID(id); s != nil {
			name = s.Name
		}
		if !st.Unbind(cr, x.r.PostForm.Get("user_id")) {
			return store.ErrNotFound
		}
		return nil
	})
	if err == nil {
		h.audit2(x, core.AuditEntry{Action: "admin.credential.delete", ServerID: id, ServerName: name, Detail: "Windows 账号 " + user})
	}
	x.back("/admin/servers/"+id, err, "已删除")
}

func (h *Handler) credentialRotate(x *req) {
	id, cid := x.r.PathValue("id"), x.r.PathValue("cid")
	err := h.c.StartRotation(cid, x.admin.Username)
	x.back("/admin/servers/"+id, err, "已发起改密，Windows 上的改密代理下次运行时执行（通常几分钟内）")
}

func (h *Handler) pubkeyReset(x *req) {
	id := x.r.PathValue("id")
	var name string
	err := h.c.Store.Update(func(st *store.State) error {
		s := st.ServerByID(id)
		if s == nil {
			return store.ErrNotFound
		}
		s.PubKeyFingerprint, s.PubKeyPinnedAt = "", nil
		name = s.Name
		return nil
	})
	if err == nil {
		h.audit2(x, core.AuditEntry{Action: "admin.pubkey.reset", ServerID: id, ServerName: name})
	}
	x.back("/admin/servers/"+id, err, "已重置公钥指纹，下一次连接时会重新记录")
}

func (h *Handler) agentKey(x *req) {
	id := x.r.PathValue("id")
	s := h.c.Store.Snapshot().ServerByID(id)
	if s == nil {
		http.NotFound(x.w, x.r)
		return
	}
	key, err := h.c.GenerateAgentKey(id, x.admin.Username)
	if err != nil {
		x.back("/admin/servers/"+id, err, "")
		return
	}
	gateURL := "https://" + h.c.Cfg.Proxy.PublicHost
	if !h.c.Cfg.TLSEnabled() {
		gateURL = "http://" + h.c.Cfg.Proxy.PublicHost
	}
	if _, port, err := net.SplitHostPort(h.c.Cfg.API.Listen); err == nil && port != "443" && port != "80" {
		gateURL += ":" + port
	}
	conf := fmt.Sprintf("{\n  \"gate_url\": %q,\n  \"agent_key\": %q\n}", gateURL, key)
	x.secret(h, secretData{
		Heading: "服务器 " + s.Name + " 的改密代理密钥",
		Items: []secretItem{
			{Label: "改密代理密钥", Value: key},
			{Label: "保存为 Windows 上的 C:\\ProgramData\\Yunway\\agent.json", Value: conf, Pre: true},
		},
		Note: "密钥只显示这一次，旧密钥已失效。安装方法见 docs/rotation.md。",
		Back: "/admin/servers/" + id,
	})
}

func (h *Handler) agentKeyDelete(x *req) {
	id := x.r.PathValue("id")
	var name string
	err := h.c.Store.Update(func(st *store.State) error {
		s := st.ServerByID(id)
		if s == nil {
			return store.ErrNotFound
		}
		s.AgentKeyHash, s.AgentLastSeen = "", nil
		name = s.Name
		for _, cr := range st.CredentialsOfServer(id) {
			cr.Pending = nil
		}
		return nil
	})
	if err == nil {
		h.audit2(x, core.AuditEntry{Action: "admin.agent.delete", ServerID: id, ServerName: name})
	}
	x.back("/admin/servers/"+id, err, "已移除改密代理，进行中的改密已取消")
}

// ---------- 会话 ----------

type sessionView = proxy.OwnedSession

type sessionsData struct {
	Online  []sessionView
	History []proxy.SessionRecord
	Query   string
}

func (h *Handler) sessions(x *req) {
	q := strings.TrimSpace(x.r.URL.Query().Get("q"))
	d := sessionsData{Online: h.onlineSessions(x), Query: q}
	h.c.Sessions.ReadRecent(31, 300, func(raw []byte) bool {
		var r proxy.SessionRecord
		if err := jsonUnmarshal(raw, &r); err != nil {
			return false
		}
		if q != "" && !strings.Contains(strings.ToLower(r.Username+" "+r.ServerName+" "+r.ClientIP), strings.ToLower(q)) {
			return false
		}
		d.History = append(d.History, r)
		return true
	})
	x.page(h, "sessions", "会话", "sessions", d)
}

func (h *Handler) sessionKill(x *req) {
	id := x.r.PathValue("id")
	var target *sessionView
	for _, s := range h.onlineSessions(x) {
		if s.ID == id {
			s := s
			target = &s
		}
	}
	if target == nil || h.c.Proxy == nil {
		if x.sessionWarning != "" {
			x.back("/admin/sessions", errors.New(x.sessionWarning), "")
			return
		}
		x.back("/admin/sessions", errors.New("会话已经结束"), "")
		return
	}
	minutes := 10
	if x.r.PostForm.Get("block") == "0" {
		minutes = 0
	}
	if minutes > 0 {
		if err := h.c.BlockReconnect(target.UserID, target.ServerID, time.Duration(minutes)*time.Minute); err != nil {
			x.back("/admin/sessions", err, "")
			return
		}
	}
	killed, err := h.c.Proxy.Kill(*target, "killed")
	if err != nil || !killed {
		if err == nil {
			err = errors.New("会话已经结束")
		}
		x.back("/admin/sessions", err, "")
		return
	}
	h.audit2(x, core.AuditEntry{Action: "admin.session.kill", UserID: target.UserID, Username: target.Username,
		ServerID: target.ServerID, ServerName: target.ServerName, Detail: fmt.Sprintf("会话 %s，禁止重连 %d 分钟", id, minutes)})
	back := x.r.PostForm.Get("back")
	if !strings.HasPrefix(back, "/admin/") {
		back = "/admin/sessions"
	}
	x.back(back, nil, "已断开 "+target.Username+" 与 "+target.ServerName+" 的会话")
}

// ---------- 审计 ----------

type auditData struct {
	Days    []string
	Day     string
	Query   string
	Entries []core.AuditEntry
}

func (h *Handler) readAudit(days, limit int, filter func(core.AuditEntry) bool) []core.AuditEntry {
	var out []core.AuditEntry
	h.c.Audit.ReadRecent(days, limit, func(raw []byte) bool {
		var e core.AuditEntry
		if jsonUnmarshal(raw, &e) != nil {
			return false
		}
		if filter != nil && !filter(e) {
			return false
		}
		out = append(out, e)
		return true
	})
	return out
}

func (h *Handler) audit(x *req) {
	q := x.r.URL.Query()
	d := auditData{Day: q.Get("day"), Query: strings.TrimSpace(q.Get("q"))}
	d.Days, _ = h.c.Audit.Days()
	if len(d.Days) > 60 {
		d.Days = d.Days[:60]
	}
	if d.Day == "" && len(d.Days) > 0 {
		d.Day = d.Days[0]
	}
	lq := strings.ToLower(d.Query)
	if d.Day != "" {
		err := h.c.Audit.ReadDay(d.Day, func(raw []byte) bool {
			var e core.AuditEntry
			if jsonUnmarshal(raw, &e) != nil {
				return true
			}
			if lq != "" && !strings.Contains(strings.ToLower(e.Action+" "+e.Username+" "+e.ServerName+" "+e.IP+" "+e.Detail+" "+e.Operator), lq) {
				return true
			}
			d.Entries = append(d.Entries, e)
			return len(d.Entries) < 2000
		})
		if err != nil {
			x.page(h, "audit", "审计日志", "audit", d)
			return
		}
	}
	x.page(h, "audit", "审计日志", "audit", d)
}
