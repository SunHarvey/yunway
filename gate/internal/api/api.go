// Package api 实现云栈客户端调用的 HTTPS 接口，以及 Windows 改密代理调用的接口。
//
// 客户端接口（需要登录的接口在请求头带 Authorization: Bearer ***）
//
//	POST /api/v1/login                     登录
//	GET  /api/v1/session                   当前客户端会话状态
//	POST /api/v1/session/reauth            复验当前会话
//	POST /api/v1/logout                    退出（客户端丢弃令牌即可，这里只记审计）
//	GET  /api/v1/me                        当前用户
//	GET  /api/v1/servers                   有权限的服务器列表
//	GET  /api/v1/servers/{id}/credential   取 Windows 账号密码
//	POST /api/v1/servers/{id}/connect      领连接令牌（Gate 先核对 Windows 的证书公钥）
//	GET  /api/v1/version                   客户端最新版本（不需要登录）
//
// 改密代理接口（请求头带 Authorization: Agent <改密代理密钥>）：
//
//	GET  /agent/v1/tasks                   待执行的改密任务
//	POST /agent/v1/tasks/{id}/result       回报执行结果
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"yunway/gate/internal/core"
	"yunway/gate/internal/proxy"
	"yunway/gate/internal/store"
	"yunway/gate/internal/token"
)

// API 是接口处理器。
type API struct {
	c           *core.Core
	agentErrors *failureLog
}

// New 创建 API。
func New(c *core.Core) *API {
	return &API{c: c, agentErrors: newFailureLog(5*time.Minute, 1000, func(ip, detail string) {
		c.Record(core.AuditEntry{Action: "agent.auth", IP: ip, Detail: detail})
	})}
}

// Register 注册路由。
func (a *API) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/login", a.login)
	mux.Handle("GET /api/v1/session", a.auth(a.session))
	mux.HandleFunc("POST /api/v1/session/reauth", a.reauth)
	mux.HandleFunc("GET /api/v1/version", a.version)
	mux.Handle("POST /api/v1/logout", a.auth(a.logout))
	mux.Handle("GET /api/v1/me", a.auth(a.me))
	mux.Handle("GET /api/v1/servers", a.auth(a.servers))
	mux.Handle("GET /api/v1/servers/{id}/credential", a.auth(a.credential))
	mux.HandleFunc("POST /api/v1/servers/{id}/connect", a.connect)

	mux.Handle("GET /agent/v1/tasks", a.agentAuth(a.agentTasks))
	mux.Handle("POST /agent/v1/tasks/{id}/result", a.agentAuth(a.agentResult))
}

// ---------- 通用 ----------

type apiError struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, apiError{Error: code, Message: msg})
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("请求格式错误: %w", err)
	}
	return nil
}

type ctxUser struct {
	state  *store.State
	user   *store.User
	ip     string
	claims token.AccessClaims
}

type authedHandler func(w http.ResponseWriter, r *http.Request, cu ctxUser)

func bearer(r *http.Request) string {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return strings.TrimSpace(tok)
}

// SessionErrorsHeader 由新版客户端发送，表示能识别 session_replaced、session_revoked、session_expired。
// 没有这个请求头的旧客户端只认 unauthorized，收到其他代码不会回到登录界面，所以对它们统一返回 unauthorized。
const SessionErrorsHeader = "X-Yunway-Session-Errors"

func writeSessionError(w http.ResponseWriter, r *http.Request, err error) {
	code := ""
	switch {
	case errors.Is(err, store.ErrSessionReplaced):
		code = "session_replaced"
	case errors.Is(err, store.ErrSessionRevoked):
		code = "session_revoked"
	case errors.Is(err, store.ErrSessionExpired):
		code = "session_expired"
	}
	if code != "" {
		if r.Header.Get(SessionErrorsHeader) != "1" {
			code = "unauthorized"
		}
		writeErr(w, http.StatusUnauthorized, code, err.Error())
		return
	}
	switch {
	default:
		writeErr(w, http.StatusInternalServerError, "internal", "Gate 暂时无法核对会话，请稍后重试")
	}
}

// auth 校验访问令牌和当前客户端会话。
func (a *API) auth(h authedHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cu, ok := a.currentUser(w, r); ok {
			h(w, r, cu)
		}
	})
}

func (a *API) currentUser(w http.ResponseWriter, r *http.Request) (ctxUser, bool) {
	st, claims, err := a.c.AuthenticateClient(bearer(r), false)
	if err != nil {
		writeSessionError(w, r, err)
		return ctxUser{}, false
	}
	return ctxUser{state: st, user: st.UserByID(claims.UserID), ip: a.c.ClientIP(r), claims: claims}, true
}

// ---------- 登录 ----------

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
	TOTPCode string `json:"totp_code"`
}

type userInfo struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	TOTPEnabled bool   `json:"totp_enabled"`
}

type loginResp struct {
	AccessToken string    `json:"access_token"`
	ExpiresAt   time.Time `json:"expires_at"`
	User        userInfo  `json:"user"`
}

func toUserInfo(u *store.User) userInfo {
	return userInfo{ID: u.ID, Username: u.Username, DisplayName: u.DisplayName, TOTPEnabled: u.TOTPSecretEnc != ""}
}

func (a *API) login(w http.ResponseWriter, r *http.Request) {
	a.finishLogin(w, r, nil)
}

func (a *API) reauth(w http.ResponseWriter, r *http.Request) {
	_, claims, err := a.c.AuthenticateClient(bearer(r), true)
	if err != nil {
		writeSessionError(w, r, err)
		return
	}
	a.finishLogin(w, r, &claims)
}

func (a *API) session(w http.ResponseWriter, r *http.Request, cu ctxUser) {
	writeJSON(w, http.StatusOK, struct{}{})
}

func (a *API) finishLogin(w http.ResponseWriter, r *http.Request, prior *token.AccessClaims) {
	var req loginReq
	if err := readJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	ip := a.c.ClientIP(r)
	u, tok, claims, err := a.c.ClientLogin(req.Username, req.Password, req.TOTPCode, ip, prior)
	if err != nil {
		var le *core.LockedError
		switch {
		case errors.As(err, &le):
			w.Header().Set("Retry-After", fmt.Sprint(int(le.RetryAfter.Seconds())+1))
			writeErr(w, http.StatusTooManyRequests, "locked", err.Error())
		case errors.Is(err, core.ErrTOTPRequired):
			writeErr(w, http.StatusUnauthorized, "totp_required", err.Error())
		case errors.Is(err, core.ErrTOTPInvalid):
			writeErr(w, http.StatusUnauthorized, "totp_invalid", err.Error())
		case errors.Is(err, core.ErrUserDisabled):
			writeErr(w, http.StatusForbidden, "disabled", err.Error())
		case errors.Is(err, core.ErrInvalidLogin):
			writeErr(w, http.StatusUnauthorized, "invalid_credentials", core.ErrInvalidLogin.Error())
		default:
			writeSessionError(w, r, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, loginResp{AccessToken: tok, ExpiresAt: claims.Expiry, User: toUserInfo(u)})
}

func (a *API) logout(w http.ResponseWriter, r *http.Request, cu ctxUser) {
	a.c.Record(core.AuditEntry{Action: "client.logout", OK: true, UserID: cu.user.ID, Username: cu.user.Username, IP: cu.ip})
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) me(w http.ResponseWriter, r *http.Request, cu ctxUser) {
	writeJSON(w, http.StatusOK, toUserInfo(cu.user))
}

type versionResp struct {
	LatestVersion string `json:"latest_version"`
	DownloadURL   string `json:"download_url"`
}

func (a *API) version(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, versionResp{
		LatestVersion: a.c.Cfg.Client.LatestVersion,
		DownloadURL:   a.c.Cfg.Client.DownloadURL,
	})
}

// ---------- 服务器 ----------

type serverItem struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Host              string `json:"host"`
	Group             string `json:"group"`
	Description       string `json:"description"`
	HasCredential     bool   `json:"has_credential"`
	CredentialVersion int    `json:"credential_version"`
	// CredentialID 让客户端区分"版本号相同但换了一条凭据"的情况（例如从默认账号切换到专用账号）。
	CredentialID        string   `json:"credential_id"`
	OtherConnectedUsers []string `json:"other_connected_users"`
}

type serversResp struct {
	Servers []serverItem `json:"servers"`
	Client  versionResp  `json:"client"`
}

func (a *API) servers(w http.ResponseWriter, r *http.Request, cu ctxUser) {
	var online []proxy.OwnedSession
	var known bool
	st := cu.state
	if a.c.Proxy != nil {
		var err error
		online, err = a.c.Proxy.Sessions()
		known = err == nil
		if err != nil {
			a.c.Log.Warn("读取在线连接失败", "err", err)
		}
		// 代理进程间查询可能需要等待，返回名单前重新核对当前会话与授权。
		st, err = a.c.CurrentClientState(cu.claims, false)
		if err != nil {
			writeSessionError(w, r, err)
			return
		}
	}
	granted := st.GrantedServers(cu.user.ID)
	var others map[string][]string
	if known {
		others = connectedColleagues(st, cu.user.ID, granted, online)
	}
	resp := serversResp{
		Servers: []serverItem{},
		Client:  versionResp{LatestVersion: a.c.Cfg.Client.LatestVersion, DownloadURL: a.c.Cfg.Client.DownloadURL},
	}
	credentials := st.CredentialsForServers(cu.user.ID, granted)
	for _, s := range granted {
		host, _, err := net.SplitHostPort(s.Address)
		if err != nil {
			host = s.Address
		}
		it := serverItem{ID: s.ID, Name: s.Name, Host: host, Group: s.Group, Description: s.Description, OtherConnectedUsers: others[s.ID]}
		if cr := credentials[s.ID]; cr != nil {
			it.HasCredential, it.CredentialVersion, it.CredentialID = true, cr.Version, cr.ID
		}
		resp.Servers = append(resp.Servers, it)
	}
	writeJSON(w, http.StatusOK, resp)
}

func connectedColleagues(st *store.State, viewer string, granted []*store.Server, online []proxy.OwnedSession) map[string][]string {
	names := make(map[string][]string, len(granted))
	for _, server := range granted {
		names[server.ID] = []string{}
	}
	if len(online) == 0 || len(granted) == 0 {
		return names
	}
	users := make(map[string]*store.User, len(st.Users))
	for _, user := range st.Users {
		users[user.ID] = user
	}
	seen := make(map[[2]string]bool)
	for _, session := range online {
		key := [2]string{session.ServerID, session.UserID}
		if _, allowed := names[session.ServerID]; !allowed || session.UserID == viewer || seen[key] {
			continue
		}
		seen[key] = true
		name := session.Username
		if user := users[session.UserID]; user != nil {
			name = user.Username
			if strings.TrimSpace(user.DisplayName) != "" {
				name = user.DisplayName
			}
		}
		names[session.ServerID] = append(names[session.ServerID], name)
	}
	for _, users := range names {
		sort.Strings(users)
	}
	return names
}

// grantedServer 取路径中的服务器，并确认当前用户有权限。
func (a *API) grantedServer(w http.ResponseWriter, r *http.Request, cu ctxUser) (*store.State, *store.Server, bool) {
	st := cu.state
	s := st.ServerByID(r.PathValue("id"))
	if s == nil || !st.IsGranted(cu.user.ID, s.ID) {
		// 没权限和不存在返回同样的结果，避免探测服务器 ID。
		writeErr(w, http.StatusNotFound, "not_found", "服务器不存在或没有权限")
		return nil, nil, false
	}
	return st, s, true
}

type credentialResp struct {
	CredentialID string `json:"credential_id"`
	Username     string `json:"username"`
	Password     string `json:"password"`
	Version      int    `json:"version"`
}

func (a *API) credential(w http.ResponseWriter, r *http.Request, cu ctxUser) {
	st, s, ok := a.grantedServer(w, r, cu)
	if !ok {
		return
	}
	cr := st.CredentialFor(s.ID, cu.user.ID)
	if cr == nil {
		writeErr(w, http.StatusNotFound, "no_credential", core.ErrNoCredential.Error())
		return
	}
	pw, err := a.c.DecryptCredentialPassword(cr.ID, cr.PasswordEnc)
	if err != nil {
		a.c.Log.Error("解密 Windows 密码失败", "server", s.Name, "err", err)
		writeErr(w, http.StatusInternalServerError, "internal", "读取账号失败，请联系管理员")
		return
	}
	a.c.Record(core.AuditEntry{Action: "credential.fetch", OK: true, UserID: cu.user.ID, Username: cu.user.Username,
		ServerID: s.ID, ServerName: s.Name, IP: cu.ip, Detail: fmt.Sprintf("Windows 账号 %s 版本 %d", cr.Username, cr.Version)})
	writeJSON(w, http.StatusOK, credentialResp{CredentialID: cr.ID, Username: cr.Username, Password: pw, Version: cr.Version})
}

type connectResp struct {
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Token     string `json:"token"`
	ExpiresIn int    `json:"expires_in"`
	// TLSSHA256 是代理端口外层 TLS 证书的 SHA-256 指纹。客户端用 TLS 连代理，并且只接受这张证书。
	TLSSHA256 string `json:"tls_sha256"`
}

func (a *API) connect(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	metrics := &a.c.ConnectMetrics
	cu, ok := a.currentUser(w, r)
	if !ok {
		metrics.Failure("api_auth")
		return
	}
	_, s, ok := a.grantedServer(w, r, cu)
	if !ok {
		metrics.Failure("api_grant")
		return
	}
	// 已禁连的用户无需探测 Windows。签发和消费令牌时仍会检查最新的共享状态。
	if err := a.c.Store.CheckReconnect(cu.user.ID, s.ID, a.c.Now); err != nil {
		metrics.Failure("api_reconnect_check")
		writeConnectError(w, r, s.Name, err)
		return
	}
	tlsFP, err := a.c.ProxyCert.Fingerprint()
	if err != nil {
		metrics.Failure("api_proxy_cert")
		a.c.Log.Error("读取代理证书失败", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal", "Gate 的代理证书不可用，请联系管理员")
		return
	}
	who := core.AuditEntry{UserID: cu.user.ID, Username: cu.user.Username, IP: cu.ip}
	if _, err := a.c.CheckServerIdentity(r.Context(), s.ID, who); err != nil {
		metrics.Failure("api_windows_identity")
		switch {
		case errors.Is(err, core.ErrServerUnreachable):
			writeErr(w, http.StatusBadGateway, "server_unreachable", fmt.Sprintf(
				"Gate 连不上服务器 %s（可能关机、网络不通或远程桌面没有开启），请稍后再试或联系管理员。", s.Name))
		case errors.Is(err, core.ErrServerIdentityChanged):
			writeErr(w, http.StatusConflict, "server_changed", err.Error())
		case errors.Is(err, core.ErrNLANotEnabled):
			writeErr(w, http.StatusConflict, "nla_required", fmt.Sprintf(
				"服务器 %s 没有开启网络级身份验证（NLA），为了安全已拒绝连接。请联系管理员在这台 Windows 上开启 NLA。", s.Name))
		case errors.Is(err, core.ErrPubkeyMismatch):
			writeErr(w, http.StatusConflict, "pubkey_mismatch", fmt.Sprintf(
				"服务器 %s 的证书和以前记录的不一致，可能有人冒充这台服务器，已拒绝连接并通知管理员。"+
					"如果这台服务器刚重装过系统或换了证书，请联系管理员核对后重置指纹。", s.Name))
		default:
			a.c.Log.Error("核对服务器身份失败", "server", s.Name, "err", err)
			writeErr(w, http.StatusInternalServerError, "internal", "核对服务器身份失败，请联系管理员")
		}
		return
	}
	bindIP := cu.ip
	if a.c.Cfg.Proxy.SkipClientIPCheck {
		bindIP = ""
	}
	tok, err := a.c.IssueClientConnToken(cu.claims, s.ID, bindIP)
	if err != nil {
		metrics.Failure("api_token_issue")
		writeConnectError(w, r, s.Name, err)
		return
	}
	metrics.TokenIssued(time.Since(start))
	a.c.Record(core.AuditEntry{Action: "connect.token", OK: true, UserID: cu.user.ID, Username: cu.user.Username,
		ServerID: s.ID, ServerName: s.Name, IP: cu.ip})
	writeJSON(w, http.StatusOK, connectResp{
		Host:      a.c.Cfg.Proxy.PublicHost,
		Port:      a.c.Cfg.Proxy.PublicPort,
		Token:     tok,
		ExpiresIn: int(a.c.Cfg.Security.ConnTokenTTL.Duration.Seconds()),
		TLSSHA256: tlsFP,
	})
}

func writeConnectError(w http.ResponseWriter, r *http.Request, serverName string, err error) {
	var blocked *store.ReconnectBlocked
	switch {
	case errors.As(err, &blocked):
		minutes := (blocked.Remaining + time.Minute - 1) / time.Minute
		writeErr(w, http.StatusForbidden, "kicked", fmt.Sprintf("管理员已断开你与 %s 的连接，请 %d 分钟后再试", serverName, minutes))
	case errors.Is(err, store.ErrSessionReplaced), errors.Is(err, store.ErrSessionExpired), errors.Is(err, store.ErrSessionRevoked):
		writeSessionError(w, r, err)
	case errors.Is(err, core.ErrUserDisabled), errors.Is(err, core.ErrNotGranted), errors.Is(err, core.ErrServerUnknown), errors.Is(err, store.ErrConnectionNotGranted):
		writeErr(w, http.StatusForbidden, "forbidden", err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, "internal", "Gate 暂时无法核对连接授权，请稍后重试")
	}
}

// ---------- 改密代理 ----------

type agentHandler func(w http.ResponseWriter, r *http.Request, srv *store.Server)

func (a *API) agentAuth(h agentHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Agent ")
		ip := a.c.ClientIP(r)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "缺少改密代理密钥")
			return
		}
		srv, err := a.c.AuthenticateAgent(strings.TrimSpace(key))
		if err != nil {
			a.agentErrors.add(ip)
			writeErr(w, http.StatusUnauthorized, "unauthorized", "改密代理密钥无效")
			return
		}
		h(w, r, srv)
	})
}

type agentTasksResp struct {
	Tasks []core.AgentTask `json:"tasks"`
}

func (a *API) agentTasks(w http.ResponseWriter, r *http.Request, srv *store.Server) {
	tasks, err := a.c.AgentTasks(srv.ID, strings.TrimSpace(r.Header.Get("X-Yunway-Computer")))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if tasks == nil {
		tasks = []core.AgentTask{}
	}
	writeJSON(w, http.StatusOK, agentTasksResp{Tasks: tasks})
}

type agentResultReq struct {
	Version int    `json:"version"`
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
}

func (a *API) agentResult(w http.ResponseWriter, r *http.Request, srv *store.Server) {
	var req agentResultReq
	if err := readJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := a.c.AgentResult(srv.ID, r.PathValue("id"), req.Version, req.OK, req.Error); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "not_found", "任务不存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
