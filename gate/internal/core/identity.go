package core

import (
	"context"
	"errors"
	"fmt"

	"yunway/gate/internal/proxy"
	"yunway/gate/internal/store"
)

// 服务器身份校验的错误。
var (
	ErrServerUnreachable     = errors.New("连不上服务器")
	ErrNLANotEnabled         = errors.New("服务器没有开启网络级身份验证（NLA）")
	ErrServerIdentityChanged = errors.New("探测期间服务器配置已改变，请重新连接")
	ErrPubkeyMismatch        = errors.New("服务器证书公钥与记录不一致")
)

// IdentityResult 是一次服务器身份校验的结果。
type IdentityResult struct {
	// Status: pinned 首次记录；match 一致；skipped 没有开启比对（pubkey_policy 为 off）；
	// no_tls 服务器没有 TLS、无法比对（只在 require_nla 关闭且之前没有记录时放行）。
	Status      string
	Fingerprint string
	Probe       *proxy.ProbeResult
}

// CheckServerIdentity 在签发连接令牌前核对 Windows 的身份：Gate 自己连一次 Windows，取远程桌面证书的公钥指纹，
// 第一次自动记录（TOFU），之后不一致就拒绝并告警；同时确认 Windows 会使用网络级身份验证（NLA）。
//
// who 提供审计记录里的使用者信息（UserID、Username、IP）。
func (c *Core) CheckServerIdentity(ctx context.Context, serverID string, who AuditEntry) (*IdentityResult, error) {
	if c.Cfg.Security.PubkeyPolicy != "tofu" {
		return &IdentityResult{Status: "skipped"}, nil
	}
	srv := c.Store.Snapshot().ServerByID(serverID)
	if srv == nil {
		return nil, ErrServerUnknown
	}
	who.ServerID, who.ServerName = srv.ID, srv.Name

	pr, err := proxy.Probe(ctx, srv.Address, c.Cfg.Proxy.DialTimeout.Duration, true)
	if err != nil {
		c.Log.Warn("探测 Windows 失败", "server", srv.Name, "address", srv.Address, "err", err)
		return nil, fmt.Errorf("%w：%v", ErrServerUnreachable, err)
	}
	return c.verifyProbe(srv, pr, who)
}

// verifyProbe only takes the shared write lock for a first-use pin. A successful
// probe of a previous address must never pin or authorize the replacement address.
func (c *Core) verifyProbe(probed *store.Server, pr *proxy.ProbeResult, who AuditEntry) (*IdentityResult, error) {
	current, err := c.Store.ReadCurrent()
	if err != nil {
		return nil, err
	}
	srv := current.ServerByID(probed.ID)
	checkTarget := func(s *store.Server) error {
		if s == nil {
			return ErrServerUnknown
		}
		if s.Address != probed.Address || (probed.PubKeyFingerprint != "" && s.PubKeyFingerprint == "") {
			return ErrServerIdentityChanged
		}
		return nil
	}
	if err := checkTarget(srv); err != nil {
		return nil, err
	}
	neg := pr.Negotiation
	res := &IdentityResult{Probe: pr, Fingerprint: pr.Fingerprint}

	if pr.Fingerprint == "" {
		// 服务器没有 TLS（只有标准 RDP 安全层）或拒绝了 TLS。
		if srv.PubKeyFingerprint != "" {
			// 之前记录过证书，现在却不用 TLS 了：可能是有人冒充服务器并故意降级，按不一致处理。
			return nil, c.pubkeyMismatch(srv, who, "（没有 TLS："+neg.String()+"）")
		}
		if c.Cfg.Security.RequireNLA {
			return nil, fmt.Errorf("%w：%s", ErrNLANotEnabled, neg.String())
		}
		res.Status = "no_tls"
		return res, nil
	}
	if c.Cfg.Security.RequireNLA && !neg.NLA() {
		return nil, fmt.Errorf("%w：%s", ErrNLANotEnabled, neg.String())
	}

	fp := pr.Fingerprint
	if srv.PubKeyFingerprint != "" {
		if srv.PubKeyFingerprint != fp {
			return nil, c.pubkeyMismatch(srv, who, fp)
		}
		res.Status = "match"
		return res, nil
	}
	// Two first connections can both observe an empty pin. Recheck inside
	// the transaction and let only one of them persist and audit the new pin.
	err = c.Store.Update(func(st *store.State) error {
		srv = st.ServerByID(probed.ID)
		if err := checkTarget(srv); err != nil {
			return err
		}
		switch srv.PubKeyFingerprint {
		case "":
			now := c.Now()
			srv.PubKeyFingerprint, srv.PubKeyPinnedAt = fp, &now
			res.Status = "pinned"
			return nil
		case fp:
			res.Status = "match"
			return errUnchanged
		default:
			return ErrPubkeyMismatch
		}
	})
	if errors.Is(err, ErrPubkeyMismatch) {
		return nil, c.pubkeyMismatch(srv, who, fp)
	}
	if err != nil && !errors.Is(err, errUnchanged) {
		return nil, err
	}
	if res.Status == "pinned" {
		e := who
		e.Action, e.OK = "pubkey.pin", true
		e.Detail = fmt.Sprintf("首次记录服务器证书公钥指纹 %s（%s，证书主题 %s）", fp, neg.String(), pr.Subject)
		c.Record(e)
		c.Log.Info("已记录服务器证书公钥指纹", "server", srv.Name, "fingerprint", fp)
	}
	return res, nil
}

func (c *Core) pubkeyMismatch(srv *store.Server, who AuditEntry, got string) error {
	e := who
	e.Action = "pubkey.mismatch"
	e.Detail = "Gate 连接 " + srv.Address + " 得到 " + got + "，记录的是 " + srv.PubKeyFingerprint
	c.Record(e)
	c.Alert.SendThrottled("pubkey:"+srv.ID, fmt.Sprintf(
		"【云栈告警】服务器 %s（%s）的远程桌面证书公钥与记录不一致，已拒绝连接（触发用户 %s，IP %s）。"+
			"如果这台服务器重装过系统或更换了证书，请核对后在控制台重置指纹；否则可能有人冒充这台服务器。",
		srv.Name, srv.Address, who.Username, who.IP))
	return fmt.Errorf("%w（服务器 %s）", ErrPubkeyMismatch, srv.Name)
}

// errUnchanged 用于在 Store.Update 中表示"不需要保存"。
var errUnchanged = errors.New("unchanged")
