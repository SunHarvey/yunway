// Package config 负责读取云栈·关的配置文件（JSON）。
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// Duration 支持在 JSON 里写 "60s"、"12h" 这样的时长，也支持直接写秒数。
type Duration struct{ time.Duration }

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		v, err := time.ParseDuration(s)
		if err != nil {
			return fmt.Errorf("无效的时长 %q: %w", s, err)
		}
		d.Duration = v
		return nil
	}
	var n float64
	if err := json.Unmarshal(b, &n); err != nil {
		return fmt.Errorf("时长必须是字符串（如 \"60s\"）或秒数")
	}
	d.Duration = time.Duration(n * float64(time.Second))
	return nil
}

func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(d.Duration.String())
}

// D 是构造 Duration 的简写。
func D(v time.Duration) Duration { return Duration{v} }

const defaultAuditRetentionDays = 30

// Config 是完整的配置。
type Config struct {
	// DataDir 存放状态文件、审计日志、会话记录、备份。
	DataDir string `json:"data_dir"`
	// MasterKeyFile 主密钥文件路径。主密钥用于加密 Windows 密码和签名令牌，务必离线备份。
	MasterKeyFile string `json:"master_key_file"`

	API      APIConfig      `json:"api"`
	Proxy    ProxyConfig    `json:"proxy"`
	Admin    AdminConfig    `json:"admin"`
	Security SecurityConfig `json:"security"`
	Alert    AlertConfig    `json:"alert"`
	Rotation RotationConfig `json:"rotation"`
	Client   ClientConfig   `json:"client"`
	Backup   BackupConfig   `json:"backup"`

	// ShutdownGrace 停止服务时，等待现有远程桌面会话结束的最长时间。
	ShutdownGrace Duration `json:"shutdown_grace"`
	// AuditRetentionDays 审计日志保留的自然日数，包含当天。
	AuditRetentionDays int `json:"audit_retention_days"`
	// LogRetentionDays 控制 RDP 会话历史的清理期限。
	LogRetentionDays int `json:"log_retention_days"`
	// LogLevel 可选 debug、info、warn、error。
	LogLevel string `json:"log_level"`
}

// APIConfig 是 HTTPS 监听（客户端接口 + 管理控制台 + 改密代理接口）的配置。
type APIConfig struct {
	Listen  string `json:"listen"`
	TLSCert string `json:"tls_cert"`
	TLSKey  string `json:"tls_key"`
	// TrustProxyHeader 只有在 Gate 前面还有反向代理时才打开，否则客户端可以伪造 IP。
	TrustProxyHeader bool `json:"trust_proxy_header"`
}

// ProxyConfig 是 RDP 代理的配置。
type ProxyConfig struct {
	Listen string `json:"listen"`
	// PublicHost / PublicPort 是返回给客户端的代理地址，一般是 Gate 的域名和端口。
	PublicHost string `json:"public_host"`
	PublicPort int    `json:"public_port"`

	FirstPacketTimeout Duration `json:"first_packet_timeout"`
	DialTimeout        Duration `json:"dial_timeout"`
	// SkipClientIPCheck 为 true 时不校验"领令牌的 IP"和"连接代理的 IP"是否一致。
	// 使用者经过多出口 NAT 时可能需要打开。
	SkipClientIPCheck bool `json:"skip_client_ip_check"`

	// TLSCert / TLSKey 是代理端口外层 TLS 用的证书。云栈客户端按 HTTPS 接口返回的指纹校验它，
	// 所以可以是自签名证书；不填时 Gate 首次启动自动生成一份，保存在 data_dir/proxy-tls.pem。
	TLSCert string `json:"tls_cert"`
	TLSKey  string `json:"tls_key"`
	// AllowPlainRDP 为 true 时代理端口也接受不加外层 TLS 的普通 RDP 连接（例如用 mstsc 打开 token issue 生成的 .rdp 测试）。
	// 明文连接的令牌和远程桌面握手在公网上没有保护，正式使用时应保持 false。
	AllowPlainRDP bool `json:"allow_plain_rdp"`
}

// AdminConfig 是管理控制台的配置。
type AdminConfig struct {
	Enabled bool `json:"enabled"`
	// AllowedCIDRs 允许访问控制台的来源网段，例如 ["203.0.113.10/32"]。为空表示不限制（不推荐）。
	AllowedCIDRs []string `json:"allowed_cidrs"`
}

// SecurityConfig 是安全相关的配置。
type SecurityConfig struct {
	// ConnTokenTTL 连接令牌有效期。
	ConnTokenTTL Duration `json:"conn_token_ttl"`
	// ClientSessionTTL 客户端登录后的有效期。
	ClientSessionTTL Duration `json:"client_session_ttl"`
	// AdminSessionTTL 控制台登录后的有效期。
	AdminSessionTTL Duration `json:"admin_session_ttl"`
	// LoginMaxFailures 同一账号连续失败多少次后锁定。
	LoginMaxFailures int `json:"login_max_failures"`
	// LoginMaxFailuresPerIP 同一来源 IP 失败多少次后锁定（各账号合计）。办公室里多人共用出口 IP，要比按账号的上限大。
	LoginMaxFailuresPerIP int `json:"login_max_failures_per_ip"`
	// LoginLockout 锁定时长。
	LoginLockout Duration `json:"login_lockout"`
	// PubkeyPolicy 服务器公钥指纹策略："tofu" 每次领连接令牌前 Gate 自己连一次 Windows 取证书公钥，
	// 第一次自动记录、之后比对，不一致时拒绝连接并告警；"off" 不比对。
	PubkeyPolicy string `json:"pubkey_policy"`
	// RequireNLA 为 true 时，Windows 没有选用网络级身份验证（NLA/CredSSP）的连接一律拒绝。
	// NLA 会把登录过程和 Windows 的证书公钥绑定，Gate 到 Windows 这一段被人冒充时密码不会泄露。
	RequireNLA bool `json:"require_nla"`
}

// AlertConfig 是告警配置。Webhook 兼容钉钉、企业微信群机器人的文本消息格式。
type AlertConfig struct {
	WebhookURL            string   `json:"webhook_url"`
	Window                Duration `json:"window"`
	LoginFailureThreshold int      `json:"login_failure_threshold"`
	TokenRejectThreshold  int      `json:"token_reject_threshold"`
}

// RotationConfig 是自动改密配置。
type RotationConfig struct {
	// Interval 自动改密周期，0 表示不自动改密（仍可在控制台手动触发）。
	Interval Duration `json:"interval"`
	// PasswordLength 自动生成的密码长度。
	PasswordLength int `json:"password_length"`
	// MaxAttempts 改密代理连续失败多少次后放弃本次改密并告警。
	MaxAttempts int `json:"max_attempts"`
}

// ClientConfig 是返回给客户端的版本信息。
type ClientConfig struct {
	LatestVersion string `json:"latest_version"`
	DownloadURL   string `json:"download_url"`
}

// BackupConfig 是状态文件备份配置。
type BackupConfig struct {
	// KeepDays 每日备份保留天数，0 表示不做每日备份。
	KeepDays int `json:"keep_days"`
}

// Default 返回带默认值的配置。
func Default() *Config {
	return &Config{
		DataDir:       "/var/lib/yunway",
		MasterKeyFile: "/etc/yunway/master.key",
		API: APIConfig{
			Listen: ":443",
		},
		Proxy: ProxyConfig{
			Listen:             ":13389",
			PublicPort:         13389,
			FirstPacketTimeout: D(10 * time.Second),
			DialTimeout:        D(5 * time.Second),
		},
		Admin: AdminConfig{Enabled: true},
		Security: SecurityConfig{
			ConnTokenTTL:          D(60 * time.Second),
			ClientSessionTTL:      D(12 * time.Hour),
			AdminSessionTTL:       D(2 * time.Hour),
			LoginMaxFailures:      5,
			LoginMaxFailuresPerIP: 30,
			LoginLockout:          D(15 * time.Minute),
			PubkeyPolicy:          "tofu",
			RequireNLA:            true,
		},
		Alert: AlertConfig{
			Window:                D(5 * time.Minute),
			LoginFailureThreshold: 20,
			TokenRejectThreshold:  50,
		},
		Rotation: RotationConfig{
			PasswordLength: 20,
			MaxAttempts:    5,
		},
		Backup:             BackupConfig{KeepDays: 30},
		ShutdownGrace:      D(30 * time.Minute),
		AuditRetentionDays: defaultAuditRetentionDays,
		LogRetentionDays:   180,
		LogLevel:           "info",
	}
}

// Load 读取配置文件，没写的字段使用默认值。
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %w", err)
	}
	cfg := Default()
	if err := json.Unmarshal(b, cfg); err != nil {
		return nil, fmt.Errorf("解析配置文件失败: %w", err)
	}
	// 相对路径按配置文件所在目录解析，方便本地测试。
	base := filepath.Dir(path)
	cfg.DataDir = resolve(base, cfg.DataDir)
	cfg.MasterKeyFile = resolve(base, cfg.MasterKeyFile)
	cfg.API.TLSCert = resolve(base, cfg.API.TLSCert)
	cfg.API.TLSKey = resolve(base, cfg.API.TLSKey)
	cfg.Proxy.TLSCert = resolve(base, cfg.Proxy.TLSCert)
	cfg.Proxy.TLSKey = resolve(base, cfg.Proxy.TLSKey)
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func resolve(base, p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(base, p)
}

// Validate 检查配置是否合理。
func (c *Config) Validate() error {
	var errs []error
	if c.DataDir == "" {
		errs = append(errs, errors.New("data_dir 不能为空"))
	}
	if c.MasterKeyFile == "" {
		errs = append(errs, errors.New("master_key_file 不能为空"))
	}
	if c.API.Listen == "" {
		errs = append(errs, errors.New("api.listen 不能为空"))
	}
	if (c.API.TLSCert == "") != (c.API.TLSKey == "") {
		errs = append(errs, errors.New("api.tls_cert 和 api.tls_key 必须同时填写"))
	}
	if (c.Proxy.TLSCert == "") != (c.Proxy.TLSKey == "") {
		errs = append(errs, errors.New("proxy.tls_cert 和 proxy.tls_key 必须同时填写（都不填时自动生成）"))
	}
	if c.Proxy.Listen == "" {
		errs = append(errs, errors.New("proxy.listen 不能为空"))
	}
	if c.Proxy.PublicHost == "" {
		errs = append(errs, errors.New("proxy.public_host 不能为空（返回给客户端的代理地址，一般是 Gate 的域名）"))
	}
	if c.Proxy.PublicPort <= 0 || c.Proxy.PublicPort > 65535 {
		errs = append(errs, errors.New("proxy.public_port 必须在 1-65535 之间"))
	}
	if c.Security.ConnTokenTTL.Duration < 5*time.Second || c.Security.ConnTokenTTL.Duration > 10*time.Minute {
		errs = append(errs, errors.New("security.conn_token_ttl 应在 5s 到 10m 之间"))
	}
	if c.Security.ClientSessionTTL.Duration <= 0 || c.Security.AdminSessionTTL.Duration <= 0 {
		errs = append(errs, errors.New("会话有效期必须大于 0"))
	}
	switch c.Security.PubkeyPolicy {
	case "tofu", "off":
	default:
		errs = append(errs, errors.New(`security.pubkey_policy 只能是 "tofu" 或 "off"`))
	}
	for _, cidr := range c.Admin.AllowedCIDRs {
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			errs = append(errs, fmt.Errorf("admin.allowed_cidrs 中的 %q 不是合法网段", cidr))
		}
	}
	if c.Rotation.PasswordLength < 14 {
		errs = append(errs, errors.New("rotation.password_length 至少 14 位"))
	}
	if c.Rotation.MaxAttempts <= 0 {
		c.Rotation.MaxAttempts = 5
	}
	if c.AuditRetentionDays <= 0 {
		c.AuditRetentionDays = defaultAuditRetentionDays
	}
	if c.LogRetentionDays <= 0 {
		c.LogRetentionDays = 180
	}
	return errors.Join(errs...)
}

// TLSEnabled 表示是否配置了 HTTPS 证书。
func (c *Config) TLSEnabled() bool {
	return c.API.TLSCert != "" && c.API.TLSKey != ""
}

// ProxyCertFiles 返回代理外层 TLS 证书和私钥的文件路径。auto 为 true 表示没有配置、使用自动生成的证书
// （证书和私钥在同一个文件里）。
func (c *Config) ProxyCertFiles() (cert, key string, auto bool) {
	if c.Proxy.TLSCert != "" {
		return c.Proxy.TLSCert, c.Proxy.TLSKey, false
	}
	p := filepath.Join(c.DataDir, "proxy-tls.pem")
	return p, p, true
}

// Example 返回一份带注释说明的示例配置（JSON 不支持注释，说明见 docs）。
func Example() *Config {
	c := Default()
	c.Proxy.PublicHost = "gate.example.com"
	c.API.TLSCert = "/etc/yunway/tls/fullchain.pem"
	c.API.TLSKey = "/etc/yunway/tls/privkey.pem"
	c.Admin.AllowedCIDRs = []string{"203.0.113.10/32"}
	c.Client.LatestVersion = "0.1.7"
	return c
}
