package core

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"time"
)

// 检查结果级别。
const (
	CheckOK   = "通过"
	CheckWarn = "警告"
	CheckFail = "失败"
)

// CheckResult 是一项安全检查的结果。
type CheckResult struct {
	Level   string
	Item    string
	Message string
}

// SecurityCheck 检查常见的配置和安全问题（命令行 check 子命令和控制台首页使用）。
func (c *Core) SecurityCheck() []CheckResult {
	var out []CheckResult
	add := func(level, item, msg string, args ...any) {
		out = append(out, CheckResult{Level: level, Item: item, Message: fmt.Sprintf(msg, args...)})
	}
	cfg := c.Cfg

	// 主密钥与数据目录权限
	if fi, err := os.Stat(cfg.MasterKeyFile); err != nil {
		add(CheckFail, "主密钥", "无法读取 %s: %v", cfg.MasterKeyFile, err)
	} else if fi.Mode().Perm()&0o077 != 0 {
		add(CheckFail, "主密钥", "%s 权限为 %v，其他用户可读，应为 600", cfg.MasterKeyFile, fi.Mode().Perm())
	} else {
		add(CheckOK, "主密钥", "权限正确。请确认已离线备份，丢失后所有保存的 Windows 密码都无法解密")
	}
	if fi, err := os.Stat(cfg.DataDir); err == nil && fi.Mode().Perm()&0o077 != 0 {
		add(CheckWarn, "数据目录", "%s 权限为 %v，建议改为 700", cfg.DataDir, fi.Mode().Perm())
	}

	// TLS
	if !cfg.TLSEnabled() {
		add(CheckFail, "HTTPS", "没有配置证书，客户端登录信息和 Windows 密码会以明文传输")
	} else if exp, err := certExpiry(cfg.API.TLSCert); err != nil {
		add(CheckFail, "HTTPS", "读取证书失败: %v", err)
	} else if left := time.Until(exp); left < 0 {
		add(CheckFail, "HTTPS", "证书已于 %s 过期", exp.Format("2006-01-02"))
	} else if left < 21*24*time.Hour {
		add(CheckWarn, "HTTPS", "证书将于 %s 过期，请及时续期", exp.Format("2006-01-02"))
	} else {
		add(CheckOK, "HTTPS", "证书有效期至 %s", exp.Format("2006-01-02"))
	}

	// 控制台访问限制
	if !cfg.Admin.Enabled {
		add(CheckOK, "管理控制台", "已关闭")
	} else if len(cfg.Admin.AllowedCIDRs) == 0 {
		add(CheckWarn, "管理控制台", "没有限制来源 IP，建议在 admin.allowed_cidrs 中只填办公网络")
	} else {
		add(CheckOK, "管理控制台", "仅允许 %v 访问", cfg.Admin.AllowedCIDRs)
	}

	// 代理端口
	if _, port, err := net.SplitHostPort(cfg.Proxy.Listen); err == nil && port == "3389" {
		add(CheckWarn, "代理端口", "代理监听 3389，会收到大量扫描，建议换成不常见的端口")
	}
	if cfg.Proxy.SkipClientIPCheck {
		add(CheckWarn, "令牌 IP 校验", "已关闭，令牌被截获后可以在其他地址使用")
	}

	// 告警
	if cfg.Alert.WebhookURL == "" {
		add(CheckWarn, "告警", "没有配置 alert.webhook_url，异常情况只会写日志")
	}
	if cfg.Backup.KeepDays <= 0 {
		add(CheckWarn, "备份", "没有开启每日备份（backup.keep_days）")
	}

	// 账号
	st := c.Store.Snapshot()
	var admins, adminsNoTOTP, usersNoTOTP int
	for _, u := range st.Users {
		if u.Disabled {
			continue
		}
		if u.IsAdmin {
			admins++
			if u.TOTPSecretEnc == "" {
				adminsNoTOTP++
			}
		} else if u.TOTPSecretEnc == "" {
			usersNoTOTP++
		}
	}
	switch {
	case admins == 0:
		add(CheckFail, "管理员", "没有可用的管理员账号")
	case adminsNoTOTP > 0:
		add(CheckWarn, "管理员", "%d 个管理员没有开启二次验证", adminsNoTOTP)
	default:
		add(CheckOK, "管理员", "%d 个管理员均已开启二次验证", admins)
	}
	if usersNoTOTP > 0 {
		add(CheckWarn, "使用者", "%d 个使用者没有开启二次验证", usersNoTOTP)
	}

	// 服务器与凭据
	var noCred []string
	for _, s := range st.Servers {
		if st.CredentialFor(s.ID, "") == nil && len(st.CredentialsOfServer(s.ID)) == 0 {
			noCred = append(noCred, s.Name)
		}
	}
	if len(noCred) > 0 {
		add(CheckWarn, "服务器账号", "%d 台服务器没有配置 Windows 账号: %v", len(noCred), noCred)
	}
	if cfg.Rotation.Interval.Duration > 0 {
		var noAgent int
		for _, s := range st.Servers {
			if s.AgentKeyHash == "" {
				noAgent++
			}
		}
		if noAgent > 0 {
			add(CheckWarn, "自动改密", "%d 台服务器没有配置改密代理，不会自动改密", noAgent)
		}
	}
	var stuck int
	for _, cr := range st.Credentials {
		if cr.Pending != nil && cr.Pending.Attempts >= cfg.Rotation.MaxAttempts {
			stuck++
		}
	}
	if stuck > 0 {
		add(CheckWarn, "自动改密", "%d 个账号的自动改密多次失败，请在控制台查看", stuck)
	}
	return out
}

func certExpiry(path string) (time.Time, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, err
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return time.Time{}, fmt.Errorf("不是 PEM 格式")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return time.Time{}, err
	}
	return cert.NotAfter, nil
}
