// Package api 实现云栈客户端调用的 HTTPS 接口，以及 Windows 改密代理调用的接口。
//
// 客户端接口（需要登录的接口在请求头带 Authorization: Bearer <访问令牌>）：
//
//	POST /api/v1/login                     登录
//	POST /api/v1/logout                    退出（客户端丢弃令牌即可，这里只记审计）
//	GET  /api/v1/me                        当前用户
//	GET  /api/v1/servers                   有权限的服务器列表
//	GET  /api/v1/servers/{id}/credential   取 Windows 账号密码
//	POST /api/v1/servers/{id}/connect      领连接令牌
//	POST /api/v1/servers/{id}/pubkey       上报/比对服务器公钥指纹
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
	"net/http"
	"regexp"
	"strings"
	"time"

	"yunway/gate/internal/core"
	"yunway/gate/internal/store"
	"yunway/gate/internal/token"
)

// API 是接口处理器。
type API struct {
	c *core.Core
}

// New 创建 API。
func New(c *core.Core) *API { return &API{c: c} }

// Register 注册路由。
func (a *API) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/login", a.login)
	mux.HandleFunc("GET /api/v1/version", a.version)
	mux.Handle("POST /api/v1/logout", a.auth(a.logout))
	mux.Handle("GET /api/v1/me", a.auth(a.me))
	mux.Handle("GET /api/v1/servers", a.auth(a.servers))
	mux.Handle("GET /api/v1/servers/{id}/credential", a.auth(a.credential))
	mux.Handle("POST /api/v1/servers/{id}/connect", a.auth(a.connect))
	mux.Handle("POST /api/v1/servers/{id}/pubkey", a.auth(a.pubkey))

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
	user *store.User
	ip   string
}

type authedHandler func(w http.ResponseWriter, r *http.Request, cu ctxUser)

// auth 校验访问令牌，并确认用户存在、未禁用、令牌代次一致。
func (a *API) auth(h authedHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr := r.Header.Get("Authorization")
		tok, ok := strings.CutPrefix(hdr, "Bearer ")
		if !ok {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "请先登录")
			return
		}
		claims, err := a.c.Signer.ParseAccess(strings.TrimSpace(tok), token.KindClient, a.c.Now())
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "登录已过期，请重新登录")
			return
		}
		u := a.c.Store.Snapshot().UserByID(claims.UserID)
		if u == nil || u.Disabled || u.TokenGen != claims.Gen {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "登录已失效，请重新登录")
			return
		}
		h(w, r, ctxUser{user: u, ip: a.c.ClientIP(r)})
	})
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
	var req loginReq
	if err := readJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	ip := a.c.ClientIP(r)
	u, err := a.c.Login(req.Username, req.Password, req.TOTPCode, ip, false, "client")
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
		default:
			writeErr(w, http.StatusUnauthorized, "invalid_credentials", core.ErrInvalidLogin.Error())
		}
		return
	}
	tok, claims, err := a.c.Signer.IssueAccess(token.KindClient, u.ID, u.TokenGen,
		a.c.Cfg.Security.ClientSessionTTL.Duration, a.c.Now())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "签发令牌失败")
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
	Group             string `json:"group"`
	Description       string `json:"description"`
	HasCredential     bool   `json:"has_credential"`
	CredentialVersion int    `json:"credential_version"`
	// CredentialID 让客户端区分"版本号相同但换了一条凭据"的情况（例如从默认账号切换到专用账号）。
	CredentialID      string `json:"credential_id"`
	PubkeyFingerprint string `json:"pubkey_fingerprint"`
}

type serversResp struct {
	Servers      []serverItem `json:"servers"`
	PubkeyPolicy string       `json:"pubkey_policy"`
	Client       versionResp  `json:"client"`
}

func (a *API) servers(w http.ResponseWriter, r *http.Request, cu ctxUser) {
	st := a.c.Store.Snapshot()
	resp := serversResp{
		Servers:      []serverItem{},
		PubkeyPolicy: a.c.Cfg.Security.PubkeyPolicy,
		Client:       versionResp{LatestVersion: a.c.Cfg.Client.LatestVersion, DownloadURL: a.c.Cfg.Client.DownloadURL},
	}
	for _, s := range st.GrantedServers(cu.user.ID) {
		it := serverItem{ID: s.ID, Name: s.Name, Group: s.Group, Description: s.Description,
			PubkeyFingerprint: s.PubKeyFingerprint}
		if cr := st.CredentialFor(s.ID, cu.user.ID); cr != nil {
			it.HasCredential, it.CredentialVersion, it.CredentialID = true, cr.Version, cr.ID
		}
		resp.Servers = append(resp.Servers, it)
	}
	writeJSON(w, http.StatusOK, resp)
}

// grantedServer 取路径中的服务器，并确认当前用户有权限。
func (a *API) grantedServer(w http.ResponseWriter, r *http.Request, cu ctxUser) (*store.State, *store.Server, bool) {
	st := a.c.Store.Snapshot()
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
}

func (a *API) connect(w http.ResponseWriter, r *http.Request, cu ctxUser) {
	_, s, ok := a.grantedServer(w, r, cu)
	if !ok {
		return
	}
	bindIP := cu.ip
	if a.c.Cfg.Proxy.SkipClientIPCheck {
		bindIP = ""
	}
	tok, err := a.c.IssueConnToken(cu.user.ID, s.ID, bindIP, 0)
	var blocked *store.ReconnectBlocked
	if errors.As(err, &blocked) {
		writeErr(w, http.StatusForbidden, "kicked", fmt.Sprintf("管理员已断开你与 %s 的连接，请 %d 分钟后再试", s.Name, int((blocked.Remaining+time.Minute-1)/time.Minute)))
		return
	}
	if err != nil {
		writeErr(w, http.StatusForbidden, "forbidden", err.Error())
		return
	}
	a.c.Record(core.AuditEntry{Action: "connect.token", OK: true, UserID: cu.user.ID, Username: cu.user.Username,
		ServerID: s.ID, ServerName: s.Name, IP: cu.ip})
	writeJSON(w, http.StatusOK, connectResp{
		Host:      a.c.Cfg.Proxy.PublicHost,
		Port:      a.c.Cfg.Proxy.PublicPort,
		Token:     tok,
		ExpiresIn: int(a.c.Cfg.Security.ConnTokenTTL.Duration.Seconds()),
	})
}

type pubkeyReq struct {
	Fingerprint string `json:"fingerprint"`
}

type pubkeyResp struct {
	// Status: pinned 首次记录；match 一致；mismatch 不一致（客户端应中断连接）；disabled 未开启比对。
	Status   string `json:"status"`
	Expected string `json:"expected,omitempty"`
}

var fpRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (a *API) pubkey(w http.ResponseWriter, r *http.Request, cu ctxUser) {
	_, s, ok := a.grantedServer(w, r, cu)
	if !ok {
		return
	}
	var req pubkeyReq
	if err := readJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	fp := strings.ToLower(strings.TrimSpace(req.Fingerprint))
	if !fpRe.MatchString(fp) {
		writeErr(w, http.StatusBadRequest, "bad_request", "指纹应为 64 位十六进制 SHA-256")
		return
	}
	if a.c.Cfg.Security.PubkeyPolicy != "tofu" {
		writeJSON(w, http.StatusOK, pubkeyResp{Status: "disabled"})
		return
	}
	status := ""
	expected := ""
	err := a.c.Store.Update(func(st *store.State) error {
		srv := st.ServerByID(s.ID)
		if srv == nil {
			return core.ErrServerUnknown
		}
		switch {
		case srv.PubKeyFingerprint == "":
			now := a.c.Now()
			srv.PubKeyFingerprint, srv.PubKeyPinnedAt = fp, &now
			status = "pinned"
		case srv.PubKeyFingerprint == fp:
			status = "match"
			return errUnchanged
		default:
			status, expected = "mismatch", srv.PubKeyFingerprint
			return errUnchanged
		}
		return nil
	})
	if err != nil && !errors.Is(err, errUnchanged) {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	switch status {
	case "pinned":
		a.c.Record(core.AuditEntry{Action: "pubkey.pin", OK: true, UserID: cu.user.ID, Username: cu.user.Username,
			ServerID: s.ID, ServerName: s.Name, IP: cu.ip, Detail: fp})
	case "mismatch":
		a.c.Record(core.AuditEntry{Action: "pubkey.mismatch", UserID: cu.user.ID, Username: cu.user.Username,
			ServerID: s.ID, ServerName: s.Name, IP: cu.ip, Detail: "收到 " + fp + "，应为 " + expected})
		a.c.Alert.Send(fmt.Sprintf("【云栈告警】服务器 %s 的公钥指纹与记录不一致（用户 %s，IP %s）。"+
			"如果这台服务器重装过系统或更换了证书，请在控制台重置指纹；否则可能存在中间人攻击。",
			s.Name, cu.user.Username, cu.ip))
	}
	writeJSON(w, http.StatusOK, pubkeyResp{Status: status, Expected: expected})
}

// errUnchanged 用于在 Store.Update 中表示"不需要保存"。
var errUnchanged = errors.New("unchanged")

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
			a.c.Record(core.AuditEntry{Action: "agent.auth", IP: ip, Detail: "密钥无效"})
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
