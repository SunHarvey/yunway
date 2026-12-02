// Package core 把配置、存储、密钥、令牌、日志组合在一起，提供服务进程和命令行工具共用的业务逻辑。
package core

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"yunway/gate/internal/alert"
	"yunway/gate/internal/config"
	"yunway/gate/internal/ids"
	"yunway/gate/internal/journal"
	"yunway/gate/internal/password"
	"yunway/gate/internal/proxy"
	"yunway/gate/internal/secret"
	"yunway/gate/internal/store"
	"yunway/gate/internal/token"
	"yunway/gate/internal/totp"
)

// Core 是云栈·关的核心对象。
type Core struct {
	Cfg      *config.Config
	Store    *store.Store
	Keys     *secret.Keyring
	Signer   *token.Signer
	Guard    *token.OnceGuard
	Audit    *journal.Journal
	Sessions *journal.Journal
	Alert    *alert.Monitor
	Log      *slog.Logger
	Now      func() time.Time

	// Proxy 由服务进程设置，用于查询在线会话和强制断开；命令行工具中为 nil。
	Proxy *proxy.Server
	// ProxyCert 是代理端口外层 TLS 的证书（没有配置时第一次使用自动生成）。
	ProxyCert *proxy.CertSource

	limiter   *loginLimiter
	totpMu    sync.Mutex
	totpSteps map[string]int64 // 用户最后一次使用的 TOTP 时间窗口，防止重放

	kickMu sync.Mutex
	kicks  map[string]time.Time // 管理员强制断开后，在这个时间之前不允许该用户重连该服务器
}

// Open 根据配置打开核心对象。
func Open(cfg *config.Config, log *slog.Logger) (*Core, error) {
	if log == nil {
		log = slog.Default()
	}
	master, err := secret.LoadKeyFile(cfg.MasterKeyFile)
	if err != nil {
		return nil, err
	}
	keys, err := secret.NewKeyring(master)
	if err != nil {
		return nil, err
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	audit, err := journal.Open(filepath.Join(cfg.DataDir, "audit"))
	if err != nil {
		return nil, err
	}
	sessions, err := journal.Open(filepath.Join(cfg.DataDir, "sessions"))
	if err != nil {
		return nil, err
	}
	certFile, keyFile, auto := cfg.ProxyCertFiles()
	autoHost := ""
	if auto {
		autoHost = cfg.Proxy.PublicHost
	}
	c := &Core{
		ProxyCert: proxy.NewCertSource(certFile, keyFile, autoHost),
		Cfg:       cfg,
		Store:     st,
		Keys:      keys,
		Signer:    token.NewSigner(keys.SubKey("conn-token"), keys.SubKey("access-token"), keys.SubKey("csrf")),
		Guard:     token.NewOnceGuard(),
		Audit:     audit,
		Sessions:  sessions,
		Alert: alert.New(cfg.Alert.WebhookURL, cfg.Alert.Window.Duration,
			cfg.Alert.LoginFailureThreshold, cfg.Alert.TokenRejectThreshold, log),
		Log:       log,
		Now:       time.Now,
		limiter:   newLoginLimiter(cfg.Security.LoginMaxFailures, cfg.Security.LoginLockout.Duration),
		totpSteps: map[string]int64{},
		kicks:     map[string]time.Time{},
	}
	return c, nil
}

// Close 关闭日志文件。
func (c *Core) Close() {
	c.Audit.Close()
	c.Sessions.Close()
}

// ---------- 审计 ----------

// AuditEntry 是一条审计记录。
type AuditEntry struct {
	Time       time.Time `json:"time"`
	Action     string    `json:"action"`
	OK         bool      `json:"ok"`
	UserID     string    `json:"user_id,omitempty"`
	Username   string    `json:"username,omitempty"`
	ServerID   string    `json:"server_id,omitempty"`
	ServerName string    `json:"server_name,omitempty"`
	IP         string    `json:"ip,omitempty"`
	Detail     string    `json:"detail,omitempty"`
	// Operator 是执行操作的管理员（控制台操作时填写）。
	Operator string `json:"operator,omitempty"`
}

// Record 写入一条审计记录。
func (c *Core) Record(e AuditEntry) {
	if e.Time.IsZero() {
		e.Time = c.Now()
	}
	if err := c.Audit.Append(e); err != nil {
		c.Log.Error("写审计日志失败", "err", err)
	}
}

// ---------- 凭据加解密 ----------

func credAD(credID string) string { return "cred:" + credID }
func totpAD(userID string) string { return "totp:" + userID }

// EncryptCredentialPassword 加密 Windows 密码。
func (c *Core) EncryptCredentialPassword(credID, plain string) (string, error) {
	return c.Keys.Encrypt(plain, credAD(credID))
}

// DecryptCredentialPassword 解密 Windows 密码。
func (c *Core) DecryptCredentialPassword(credID, enc string) (string, error) {
	return c.Keys.Decrypt(enc, credAD(credID))
}

// EncryptTOTP 加密 TOTP 密钥。
func (c *Core) EncryptTOTP(userID, secretB32 string) (string, error) {
	return c.Keys.Encrypt(secretB32, totpAD(userID))
}

// DecryptTOTP 解密 TOTP 密钥。
func (c *Core) DecryptTOTP(userID, enc string) (string, error) {
	return c.Keys.Decrypt(enc, totpAD(userID))
}

// ---------- 登录 ----------

// 登录相关的错误。
var (
	ErrInvalidLogin  = errors.New("用户名或密码错误")
	ErrTOTPRequired  = errors.New("需要二次验证码")
	ErrTOTPInvalid   = errors.New("二次验证码错误")
	ErrLocked        = errors.New("失败次数过多，请稍后再试")
	ErrUserDisabled  = errors.New("账号已被禁用")
	ErrNotAdmin      = errors.New("不是管理员")
	ErrNotGranted    = errors.New("没有这台服务器的权限")
	ErrNoCredential  = errors.New("这台服务器还没有配置 Windows 账号")
	ErrServerUnknown = errors.New("服务器不存在")
)

// LockedError 带有剩余锁定时间。
type LockedError struct{ RetryAfter time.Duration }

func (e *LockedError) Error() string {
	return fmt.Sprintf("失败次数过多，请 %d 分钟后再试", int(e.RetryAfter.Minutes())+1)
}
func (e *LockedError) Is(target error) bool { return target == ErrLocked }

// Login 校验用户名、密码和（如已开启）TOTP 验证码。requireAdmin 为 true 时只允许管理员。
func (c *Core) Login(username, pw, code, ip string, requireAdmin bool, channel string) (*store.User, error) {
	now := c.Now()
	username = strings.TrimSpace(username)
	if wait := c.limiter.blocked(now, "u:"+strings.ToLower(username), "ip:"+ip); wait > 0 {
		c.Record(AuditEntry{Action: channel + ".login", Username: username, IP: ip, Detail: "locked"})
		return nil, &LockedError{RetryAfter: wait}
	}
	fail := func(err error, detail string) (*store.User, error) {
		c.limiter.fail(now, "u:"+strings.ToLower(username), "ip:"+ip)
		c.Alert.Record(alert.LoginFailure, fmt.Sprintf("%s 登录 %s 失败（%s）", ip, username, detail))
		c.Record(AuditEntry{Action: channel + ".login", Username: username, IP: ip, Detail: detail})
		return nil, err
	}

	u := c.Store.Snapshot().UserByName(username)
	if u == nil {
		password.VerifyDummy(pw)
		return fail(ErrInvalidLogin, "unknown_user")
	}
	if !password.Verify(pw, u.PasswordHash) {
		return fail(ErrInvalidLogin, "bad_password")
	}
	if u.Disabled {
		return fail(ErrUserDisabled, "disabled")
	}
	if requireAdmin && !u.IsAdmin {
		return fail(ErrNotAdmin, "not_admin")
	}
	if u.TOTPSecretEnc != "" {
		if strings.TrimSpace(code) == "" {
			// 密码正确但没填验证码：不计入失败次数，提示客户端补充验证码。
			return nil, ErrTOTPRequired
		}
		sec, err := c.DecryptTOTP(u.ID, u.TOTPSecretEnc)
		if err != nil {
			return fail(ErrTOTPInvalid, "totp_decrypt")
		}
		step, ok := totp.Verify(sec, code, now, 1)
		if !ok {
			return fail(ErrTOTPInvalid, "bad_totp")
		}
		c.totpMu.Lock()
		last := c.totpSteps[u.ID]
		if step <= last {
			c.totpMu.Unlock()
			return fail(ErrTOTPInvalid, "totp_replay")
		}
		c.totpSteps[u.ID] = step
		c.totpMu.Unlock()
	}
	c.limiter.success("u:"+strings.ToLower(username), "ip:"+ip)
	c.Record(AuditEntry{Action: channel + ".login", OK: true, UserID: u.ID, Username: u.Username, IP: ip})
	return u, nil
}

// ---------- 连接令牌 ----------

// IssueConnToken 为用户签发连接某台服务器的令牌（会检查权限）。
// clientIP 为空表示不绑定 IP；ttl 为 0 时使用配置的有效期。
func (c *Core) IssueConnToken(userID, serverID, clientIP string, ttl time.Duration) (string, error) {
	st := c.Store.Snapshot()
	u := st.UserByID(userID)
	if u == nil || u.Disabled {
		return "", ErrUserDisabled
	}
	srv := st.ServerByID(serverID)
	if srv == nil {
		return "", ErrServerUnknown
	}
	if !st.IsGranted(userID, serverID) {
		return "", ErrNotGranted
	}
	if ttl <= 0 {
		ttl = c.Cfg.Security.ConnTokenTTL.Duration
	}
	tok, _, err := c.Signer.IssueConn(userID, serverID, clientIP, ttl, c.Now())
	return tok, err
}

// Authorize 实现 proxy.Authorizer：校验令牌、一次性使用、用户和授权状态。
func (c *Core) Authorize(tok, clientIP string) (*proxy.Target, error) {
	now := c.Now()
	claims, err := c.Signer.ParseConn(tok, clientIP, !c.Cfg.Proxy.SkipClientIPCheck, now)
	if err != nil {
		c.Alert.Record(alert.TokenReject, fmt.Sprintf("%s：%v", clientIP, err))
		return nil, err
	}
	if !c.Guard.Use(claims.Nonce, claims.Expiry, now) {
		c.Alert.Record(alert.TokenReject, fmt.Sprintf("%s：令牌重复使用", clientIP))
		return nil, token.ErrReplayed
	}
	st := c.Store.Snapshot()
	u := st.UserByID(claims.UserID)
	if u == nil || u.Disabled {
		return nil, ErrUserDisabled
	}
	srv := st.ServerByID(claims.ServerID)
	if srv == nil {
		return nil, ErrServerUnknown
	}
	// 签发之后权限可能已被收回，这里再检查一次。
	if !st.IsGranted(u.ID, srv.ID) {
		return nil, ErrNotGranted
	}
	return &proxy.Target{
		UserID:     u.ID,
		Username:   u.Username,
		ServerID:   srv.ID,
		ServerName: srv.Name,
		Address:    srv.Address,
	}, nil
}

// BlockReconnect 在 d 时间内禁止用户重连服务器（管理员强制断开会话时使用，避免客户端自动重连回来）。
// serverID 为空表示该用户的所有服务器。
func (c *Core) BlockReconnect(userID, serverID string, d time.Duration) {
	c.kickMu.Lock()
	defer c.kickMu.Unlock()
	now := c.Now()
	for k, t := range c.kicks {
		if now.After(t) {
			delete(c.kicks, k)
		}
	}
	c.kicks[userID+"/"+serverID] = now.Add(d)
}

// ReconnectBlocked 返回剩余的禁止重连时间；0 表示没有限制。
func (c *Core) ReconnectBlocked(userID, serverID string) time.Duration {
	c.kickMu.Lock()
	defer c.kickMu.Unlock()
	now := c.Now()
	var left time.Duration
	for _, k := range []string{userID + "/" + serverID, userID + "/"} {
		if t, ok := c.kicks[k]; ok && t.After(now) && t.Sub(now) > left {
			left = t.Sub(now)
		}
	}
	return left
}

// OnSessionStart / OnSessionEnd 是代理回调：写审计和会话记录。
func (c *Core) OnSessionStart(info proxy.SessionInfo) {
	c.Record(AuditEntry{Action: "session.start", OK: true, UserID: info.UserID, Username: info.Username,
		ServerID: info.ServerID, ServerName: info.ServerName, IP: info.ClientIP, Detail: info.ID})
}

func (c *Core) OnSessionEnd(rec proxy.SessionRecord) {
	if err := c.Sessions.Append(rec); err != nil {
		c.Log.Error("写会话记录失败", "err", err)
	}
	c.Record(AuditEntry{Action: "session.end", OK: true, UserID: rec.UserID, Username: rec.Username,
		ServerID: rec.ServerID, ServerName: rec.ServerName, IP: rec.ClientIP,
		Detail: fmt.Sprintf("%s 时长 %s 原因 %s", rec.ID, rec.Duration().Round(time.Second), rec.EndReason)})
}

// ---------- 用户与凭据的常用操作（命令行和控制台共用） ----------

// CreateUser 创建用户。pw 为空时自动生成并返回。
func (c *Core) CreateUser(username, displayName, pw string, isAdmin bool) (*store.User, string, error) {
	username = strings.TrimSpace(username)
	if !validName(username) {
		return nil, "", errors.New("用户名只能包含字母、数字、点、下划线和减号，长度 2-64")
	}
	generated := ""
	if pw == "" {
		pw = GeneratePassword(16)
		generated = pw
	} else if err := password.CheckStrength(pw); err != nil {
		return nil, "", err
	}
	h, err := password.Hash(pw)
	if err != nil {
		return nil, "", err
	}
	now := c.Now()
	u := &store.User{
		ID: ids.New(), Username: username, DisplayName: strings.TrimSpace(displayName),
		PasswordHash: h, IsAdmin: isAdmin, CreatedAt: now, UpdatedAt: now,
	}
	if u.DisplayName == "" {
		u.DisplayName = username
	}
	err = c.Store.Update(func(st *store.State) error {
		if st.UserByName(username) != nil {
			return fmt.Errorf("用户 %q 已存在", username)
		}
		st.Users = append(st.Users, u)
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return u, generated, nil
}

// SetUserPassword 重置用户密码（会让该用户所有已登录的会话失效）。pw 为空时自动生成并返回。
func (c *Core) SetUserPassword(userID, pw string) (string, error) {
	generated := ""
	if pw == "" {
		pw = GeneratePassword(16)
		generated = pw
	} else if err := password.CheckStrength(pw); err != nil {
		return "", err
	}
	h, err := password.Hash(pw)
	if err != nil {
		return "", err
	}
	err = c.Store.Update(func(st *store.State) error {
		u := st.UserByID(userID)
		if u == nil {
			return store.ErrNotFound
		}
		u.PasswordHash = h
		u.TokenGen++
		u.UpdatedAt = c.Now()
		return nil
	})
	return generated, err
}

// EnableTOTP 为用户生成新的 TOTP 密钥并返回（明文只返回这一次）。
func (c *Core) EnableTOTP(userID string) (secretB32, uri string, err error) {
	secretB32 = totp.NewSecret()
	enc, err := c.EncryptTOTP(userID, secretB32)
	if err != nil {
		return "", "", err
	}
	var username string
	err = c.Store.Update(func(st *store.State) error {
		u := st.UserByID(userID)
		if u == nil {
			return store.ErrNotFound
		}
		u.TOTPSecretEnc = enc
		u.TokenGen++
		u.UpdatedAt = c.Now()
		username = u.Username
		return nil
	})
	if err != nil {
		return "", "", err
	}
	return secretB32, totp.URI("云栈", username, secretB32), nil
}

// SetCredential 设置（新增或修改）某台服务器的 Windows 账号。userID 为空表示默认账号。
// 修改密码时版本号加一，客户端据此重新同步。
func (c *Core) SetCredential(serverID, userID, winUser, winPass string) (*store.Credential, error) {
	winUser = strings.TrimSpace(winUser)
	if winUser == "" || winPass == "" {
		return nil, errors.New("Windows 用户名和密码都不能为空")
	}
	var out *store.Credential
	err := c.Store.Update(func(st *store.State) error {
		if st.ServerByID(serverID) == nil {
			return ErrServerUnknown
		}
		if userID != "" && st.UserByID(userID) == nil {
			return store.ErrNotFound
		}
		var cred *store.Credential
		for _, x := range st.Credentials {
			if x.ServerID == serverID && x.UserID == userID {
				cred = x
			}
		}
		now := c.Now()
		if cred == nil {
			cred = &store.Credential{ID: ids.New(), ServerID: serverID, UserID: userID}
			st.Credentials = append(st.Credentials, cred)
		}
		enc, err := c.EncryptCredentialPassword(cred.ID, winPass)
		if err != nil {
			return err
		}
		cred.Username = winUser
		cred.PasswordEnc = enc
		cred.Version++
		cred.Pending = nil
		cred.UpdatedAt = now
		out = cred
		return nil
	})
	return out, err
}

func validName(s string) bool {
	if len(s) < 2 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-'
		if !ok {
			return false
		}
	}
	return true
}
