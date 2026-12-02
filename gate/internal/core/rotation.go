package core

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"

	"yunway/gate/internal/secret"
	"yunway/gate/internal/store"
)

// 自动改密的流程（两阶段，保证 Gate 里保存的密码和 Windows 上的实际密码一致）：
//
//  1. Gate 生成新密码，写入凭据的 Pending（此时客户端仍然拿到旧密码）。
//  2. Windows 上的改密代理（计划任务，每几分钟运行一次）拉取待执行的任务，修改本机账号密码。
//  3. 改密代理回报成功后，Gate 才把新密码设为当前密码、版本号加一，客户端下次同步时拿到新密码。
//
// 如果改密代理改完密码但回报失败，下次运行会再次拿到同一个任务并重复设置同一个密码（幂等），
// 然后再回报，所以不会出现两边密码不一致且无法恢复的情况。

// ErrAgentAuth 表示改密代理身份校验失败。
var ErrAgentAuth = errors.New("改密代理身份校验失败")

// AgentTask 是下发给改密代理的一条任务。
type AgentTask struct {
	CredentialID string `json:"credential_id"`
	Username     string `json:"username"`
	Password     string `json:"password"`
	Version      int    `json:"version"`
}

// 首次上报计算机名前，无法判断限定名是否为本机账号的别名；等待代理确认后再改密。
func rotationNameKnown(st *store.State, srv *store.Server, cred *store.Credential) bool {
	if srv.ComputerName != "" {
		return true
	}
	leaf := func(name string) string {
		if _, user, ok := strings.Cut(name, `\`); ok {
			return user
		}
		return name
	}
	for _, other := range st.CredentialsOfServer(srv.ID) {
		if other.ID != cred.ID && leaf(srv.AccountName(other.Username)) == leaf(srv.AccountName(cred.Username)) {
			return false
		}
	}
	return true
}

// StartRotation 为一条凭据生成新密码，进入"等待改密代理执行"状态。
func (c *Core) StartRotation(credID, operator string) error {
	var cred *store.Credential
	var srvName string
	err := c.Store.Update(func(st *store.State) error {
		cred = st.CredentialByID(credID)
		if cred == nil {
			return store.ErrNotFound
		}
		srv := st.ServerByID(cred.ServerID)
		if srv == nil {
			return ErrServerUnknown
		}
		if srv.AgentKeyHash == "" {
			return fmt.Errorf("服务器 %s 还没有配置改密代理", srv.Name)
		}
		if !rotationNameKnown(st, srv, cred) {
			return errors.New("账号名称可能指向同一本机账号，请更新并运行 Windows 改密代理确认计算机名")
		}
		srvName = srv.Name
		if cred.Pending != nil {
			return nil // 已有进行中的改密，保持原任务（可能代理已经执行过）
		}
		pw := GeneratePassword(c.Cfg.Rotation.PasswordLength)
		enc, err := c.EncryptCredentialPassword(cred.ID, pw)
		if err != nil {
			return err
		}
		cred.Pending = &store.PendingRotation{PasswordEnc: enc, Version: cred.Version + 1, CreatedAt: c.Now()}
		return nil
	})
	if err != nil {
		return err
	}
	c.Record(AuditEntry{Action: "rotation.start", OK: true, ServerID: cred.ServerID, ServerName: srvName,
		Detail: "Windows 账号 " + cred.Username, Operator: operator})
	return nil
}

// ScheduleRotations 按配置的周期为到期的凭据发起自动改密。
func (c *Core) ScheduleRotations() {
	iv := c.Cfg.Rotation.Interval.Duration
	if iv <= 0 {
		return
	}
	now := c.Now()
	st := c.Store.Snapshot()
	for _, cred := range st.Credentials {
		srv := st.ServerByID(cred.ServerID)
		if srv == nil || srv.AgentKeyHash == "" || cred.Pending != nil {
			continue
		}
		last := cred.UpdatedAt
		if cred.RotatedAt != nil && cred.RotatedAt.After(last) {
			last = *cred.RotatedAt
		}
		if now.Sub(last) >= iv {
			if err := c.StartRotation(cred.ID, "scheduler"); err != nil {
				c.Log.Error("发起自动改密失败", "server", srv.Name, "err", err)
			}
		}
	}
}

// GenerateAgentKey 为服务器生成新的改密代理密钥（明文只返回这一次），旧密钥立即失效。
// 密钥格式：<服务器ID>.<随机串>
func (c *Core) GenerateAgentKey(serverID, operator string) (string, error) {
	key := serverID + "." + secret.RandomToken(24)
	var name string
	err := c.Store.Update(func(st *store.State) error {
		srv := st.ServerByID(serverID)
		if srv == nil {
			return ErrServerUnknown
		}
		srv.AgentKeyHash = secret.HashToken(key)
		srv.UpdatedAt = c.Now()
		name = srv.Name
		return nil
	})
	if err != nil {
		return "", err
	}
	c.Record(AuditEntry{Action: "agent.key", OK: true, ServerID: serverID, ServerName: name, Operator: operator})
	return key, nil
}

// AuthenticateAgent 校验改密代理密钥，返回对应的服务器。
func (c *Core) AuthenticateAgent(key string) (*store.Server, error) {
	i := strings.IndexByte(key, '.')
	if i <= 0 {
		return nil, ErrAgentAuth
	}
	srv := c.Store.Snapshot().ServerByID(key[:i])
	if srv == nil || srv.AgentKeyHash == "" {
		return nil, ErrAgentAuth
	}
	if subtle.ConstantTimeCompare([]byte(secret.HashToken(key)), []byte(srv.AgentKeyHash)) != 1 {
		return nil, ErrAgentAuth
	}
	return srv, nil
}

// AgentTasks 返回某台服务器待执行的改密任务。每次拉取计一次尝试，超过上限时告警（任务保留，继续重试）。
func (c *Core) AgentTasks(serverID, computerName string) ([]AgentTask, error) {
	var tasks []AgentTask
	var alerts []string
	now := c.Now()
	err := c.Store.Update(func(st *store.State) error {
		srv := st.ServerByID(serverID)
		if srv == nil {
			return ErrServerUnknown
		}
		if computerName != "" && !strings.EqualFold(srv.ComputerName, computerName) {
			srv.ComputerName = computerName
			if err := mergeAccounts(st, c.Keys); err != nil {
				return err
			}
		}
		srv.AgentLastSeen = &now
		for _, cred := range st.CredentialsOfServer(serverID) {
			p := cred.Pending
			if p == nil {
				continue
			}
			if !rotationNameKnown(st, srv, cred) {
				return errors.New("存在无法区分的本机账号，请更新 Windows 改密代理")
			}
			pw, err := c.DecryptCredentialPassword(cred.ID, p.PasswordEnc)
			if err != nil {
				return err
			}
			p.Attempts++
			if p.Attempts == c.Cfg.Rotation.MaxAttempts {
				alerts = append(alerts, fmt.Sprintf("【云栈告警】服务器 %s 的账号 %s 自动改密已尝试 %d 次仍未成功：%s",
					srv.Name, cred.Username, p.Attempts, p.LastError))
			}
			tasks = append(tasks, AgentTask{CredentialID: cred.ID, Username: cred.Username, Password: pw, Version: p.Version})
		}
		return nil
	})
	for _, a := range alerts {
		c.Alert.Send(a)
	}
	return tasks, err
}

// AgentResult 处理改密代理回报的执行结果。成功时新密码生效，版本号更新。
func (c *Core) AgentResult(serverID, credID string, version int, ok bool, errMsg string) error {
	var cred *store.Credential
	var srvName string
	applied := false
	err := c.Store.Update(func(st *store.State) error {
		cred = st.CredentialByID(credID)
		if cred == nil || cred.ServerID != serverID {
			return store.ErrNotFound
		}
		if srv := st.ServerByID(serverID); srv != nil {
			srvName = srv.Name
		}
		p := cred.Pending
		if p == nil || p.Version != version {
			return nil // 已处理过或已被管理员手动覆盖，忽略
		}
		if !ok {
			if len(errMsg) > 300 {
				errMsg = errMsg[:300]
			}
			p.LastError = errMsg
			return nil
		}
		now := c.Now()
		cred.PasswordEnc = p.PasswordEnc
		cred.Version = p.Version
		cred.Pending = nil
		cred.RotatedAt = &now
		cred.UpdatedAt = now
		applied = true
		return nil
	})
	if err != nil {
		return err
	}
	if cred != nil && (applied || !ok) {
		c.Record(AuditEntry{Action: "rotation.result", OK: ok, ServerID: serverID, ServerName: srvName,
			Detail: fmt.Sprintf("Windows 账号 %s 版本 %d %s", cred.Username, version, errMsg), Operator: "agent"})
	}
	return nil
}
