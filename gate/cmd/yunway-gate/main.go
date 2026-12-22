// yunway-gate 是云栈·关（服务端）的程序入口：服务进程 + 命令行管理工具。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"yunway/gate/internal/config"
	"yunway/gate/internal/core"
	"yunway/gate/internal/ids"
	"yunway/gate/internal/proxy"
	"yunway/gate/internal/secret"
	"yunway/gate/internal/server"
	"yunway/gate/internal/store"
)

const usage = `云栈·关（Yunway Gate）

用法: yunway-gate <命令> [参数]

服务:
  serve           启动服务（RDP 代理 + HTTPS 接口 + 管理控制台）
  init            初始化：生成配置示例、主密钥，创建第一个管理员
  check           安全检查
  backup          备份状态文件
  migrate         将旧版账号迁移为共享账号（先用旧版备份并停止服务）
  version         显示版本

管理（直接修改状态文件，服务运行时也可以使用）:
  user   add|list|passwd|totp|totp-off|disable|enable|logout
  server add|list|edit|del|probe
  cred   set|list|del
  grant  add|list|del
  token  issue    签发连接令牌（测试用）
  agent-key       为服务器生成改密代理密钥

工具:
  sniff           打印 RDP 客户端发来的第一个包（M0 验证令牌格式用）
  config-example  输出示例配置

配置文件默认为 /etc/yunway/config.json，可以用 -config 参数或环境变量 YUNWAY_CONFIG 指定。
每个命令加 -h 查看参数说明。
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "serve":
		err = cmdServe(args)
	case "init":
		err = cmdInit(args)
	case "check":
		err = cmdCheck(args)
	case "migrate":
		err = cmdMigrate(args)
	case "backup":
		err = cmdBackup(args)
	case "version", "-v", "--version":
		fmt.Println("yunway-gate", server.Version)
	case "user":
		err = cmdUser(args)
	case "server":
		err = cmdServer(args)
	case "cred":
		err = cmdCred(args)
	case "grant":
		err = cmdGrant(args)
	case "token":
		err = cmdToken(args)
	case "agent-key":
		err = cmdAgentKey(args)
	case "sniff":
		err = cmdSniff(args)
	case "config-example":
		err = printJSON(config.Example())
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		err = fmt.Errorf("未知命令 %q，运行 yunway-gate help 查看帮助", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

// ---------- 公共辅助 ----------

func defaultConfigPath() string {
	if p := os.Getenv("YUNWAY_CONFIG"); p != "" {
		return p
	}
	return "/etc/yunway/config.json"
}

type cmdEnv struct {
	fs      *flag.FlagSet
	cfgPath *string
}

func newFlags(name, help string) *cmdEnv {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	e := &cmdEnv{fs: fs, cfgPath: fs.String("config", defaultConfigPath(), "配置文件路径")}
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "用法: yunway-gate %s [参数]\n", name)
		if help != "" {
			fmt.Fprintln(os.Stderr, help)
		}
		fs.PrintDefaults()
	}
	return e
}

func (e *cmdEnv) open() (*core.Core, error) {
	cfg, err := config.Load(*e.cfgPath)
	if err != nil {
		return nil, err
	}
	// 命令行工具只把警告以上的日志输出到屏幕。
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	return core.Open(cfg, log)
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func table() *tabwriter.Writer { return tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0) }

func requireFlag(name, v string) error {
	if strings.TrimSpace(v) == "" {
		return fmt.Errorf("缺少参数 -%s", name)
	}
	return nil
}

// readSecret 支持 "-" 表示从标准输入读取（避免密码留在 shell 历史里）。
func readSecret(v string) (string, error) {
	if v != "-" {
		return v, nil
	}
	b, err := io.ReadAll(io.LimitReader(os.Stdin, 4096))
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}

func fmtTime(t *time.Time) string {
	if t == nil || t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04")
}

// ---------- serve / init / check / backup ----------

func cmdServe(args []string) error {
	e := newFlags("serve", "启动服务。收到 SIGTERM 后停止接受新连接，等待现有会话结束（最长 shutdown_grace）后退出。")
	e.fs.Parse(args)
	cfg, err := config.Load(*e.cfgPath)
	if err != nil {
		return err
	}
	return server.Run(cfg)
}

func cmdInit(args []string) error {
	e := newFlags("init", "初始化。配置文件不存在时生成一份示例配置；主密钥不存在时生成；没有任何用户时创建第一个管理员。")
	host := e.fs.String("public-host", "", "Gate 的域名（生成示例配置时使用）")
	admin := e.fs.String("admin", "admin", "第一个管理员的用户名")
	e.fs.Parse(args)

	if _, err := os.Stat(*e.cfgPath); errors.Is(err, os.ErrNotExist) {
		if *host == "" {
			return errors.New("配置文件不存在，请用 -public-host 指定 Gate 的域名以生成示例配置")
		}
		cfg := config.Example()
		cfg.Proxy.PublicHost = *host
		cfg.Admin.AllowedCIDRs = nil
		if err := os.MkdirAll(filepath.Dir(*e.cfgPath), 0o755); err != nil {
			return err
		}
		b, _ := json.MarshalIndent(cfg, "", "  ")
		if err := os.WriteFile(*e.cfgPath, append(b, '\n'), 0o600); err != nil {
			return err
		}
		fmt.Printf("已生成配置文件 %s，请检查证书路径（api.tls_cert / api.tls_key）和 admin.allowed_cidrs。\n", *e.cfgPath)
	}
	cfg, err := config.Load(*e.cfgPath)
	if err != nil {
		return err
	}
	if _, err := os.Stat(cfg.MasterKeyFile); errors.Is(err, os.ErrNotExist) {
		if err := secret.GenerateKeyFile(cfg.MasterKeyFile); err != nil {
			return err
		}
		fmt.Printf("已生成主密钥 %s\n", cfg.MasterKeyFile)
		fmt.Println("！！！请立即把主密钥离线备份。主密钥丢失后，所有保存的 Windows 密码都无法解密。")
	}
	c, err := e.open()
	if err != nil {
		return err
	}
	defer c.Close()
	if len(c.Store.Snapshot().Users) == 0 {
		u, pw, err := c.CreateUser(*admin, "管理员", "", true)
		if err != nil {
			return err
		}
		fmt.Printf("已创建管理员 %s，初始密码: %s\n", u.Username, pw)
		fmt.Println("请登录控制台后立即修改密码并开启二次验证。")
	}
	fmt.Println("初始化完成。运行 yunway-gate check 检查配置。")
	return nil
}

func cmdCheck(args []string) error {
	e := newFlags("check", "检查常见的配置和安全问题。")
	e.fs.Parse(args)
	c, err := e.open()
	if err != nil {
		return err
	}
	defer c.Close()
	fails := 0
	for _, r := range c.SecurityCheck() {
		fmt.Printf("[%s] %s：%s\n", r.Level, r.Item, r.Message)
		if r.Level == core.CheckFail {
			fails++
		}
	}
	if fails > 0 {
		return fmt.Errorf("有 %d 项检查未通过", fails)
	}
	return nil
}

func cmdMigrate(args []string) error {
	e := newFlags("migrate", "旧 Gate 停止且已备份后执行。冲突时保留旧状态文件。")
	e.fs.Parse(args)
	cfg, err := config.Load(*e.cfgPath)
	if err != nil {
		return err
	}
	if err := core.MigrateAccounts(cfg); err != nil {
		return err
	}
	fmt.Println("共享账号数据已就绪。")
	return nil
}

func cmdBackup(args []string) error {
	e := newFlags("backup", "把状态文件复制到指定位置。注意：备份里的 Windows 密码是加密的，恢复时需要同一个主密钥。")
	out := e.fs.String("out", "", "备份文件路径（默认为当前目录下的 yunway-state-日期时间.json）")
	e.fs.Parse(args)
	c, err := e.open()
	if err != nil {
		return err
	}
	defer c.Close()
	path := *out
	if path == "" {
		path = "yunway-state-" + time.Now().Format("20060102-150405") + ".json"
	}
	if err := c.Store.CopyTo(path); err != nil {
		return err
	}
	fmt.Println("已备份到", path)
	return nil
}

// ---------- user ----------

func cmdUser(args []string) error {
	if len(args) == 0 {
		return errors.New("用法: yunway-gate user add|list|passwd|totp|totp-off|disable|enable|logout [参数]")
	}
	sub, args := args[0], args[1:]
	e := newFlags("user "+sub, "")
	name := e.fs.String("username", "", "用户名")
	display := e.fs.String("display", "", "显示名称")
	pw := e.fs.String("password", "", "密码（不填则自动生成；填 - 表示从标准输入读取）")
	isAdmin := e.fs.Bool("admin", false, "设为管理员")
	e.fs.Parse(args)

	c, err := e.open()
	if err != nil {
		return err
	}
	defer c.Close()

	if sub == "list" {
		t := table()
		fmt.Fprintln(t, "ID\t用户名\t显示名\t管理员\t二次验证\t状态\t授权数")
		st := c.Store.Snapshot()
		for _, u := range st.Users {
			status := "正常"
			if u.Disabled {
				status = "已禁用"
			}
			fmt.Fprintf(t, "%s\t%s\t%s\t%v\t%v\t%s\t%d\n", u.ID, u.Username, u.DisplayName,
				u.IsAdmin, u.TOTPSecretEnc != "", status, len(st.GrantsOfUser(u.ID)))
		}
		return t.Flush()
	}
	if err := requireFlag("username", *name); err != nil {
		return err
	}
	pass, err := readSecret(*pw)
	if err != nil {
		return err
	}
	if sub == "add" {
		u, gen, err := c.CreateUser(*name, *display, pass, *isAdmin)
		if err != nil {
			return err
		}
		c.Record(core.AuditEntry{Action: "user.create", OK: true, UserID: u.ID, Username: u.Username, Operator: "cli"})
		fmt.Printf("已创建用户 %s（ID %s）\n", u.Username, u.ID)
		if gen != "" {
			fmt.Printf("初始密码: %s\n", gen)
		}
		return nil
	}
	u := c.Store.Snapshot().UserByName(*name)
	if u == nil {
		return fmt.Errorf("用户 %q 不存在", *name)
	}
	switch sub {
	case "passwd":
		gen, err := c.SetUserPassword(u.ID, pass)
		if err != nil {
			return err
		}
		c.Record(core.AuditEntry{Action: "user.password", OK: true, UserID: u.ID, Username: u.Username, Operator: "cli"})
		fmt.Println("密码已修改，该用户已登录的客户端需要重新登录。")
		if gen != "" {
			fmt.Printf("新密码: %s\n", gen)
		}
	case "totp":
		sec, uri, err := c.EnableTOTP(u.ID)
		if err != nil {
			return err
		}
		c.Record(core.AuditEntry{Action: "user.totp", OK: true, UserID: u.ID, Username: u.Username, Operator: "cli"})
		fmt.Printf("已开启二次验证。密钥: %s\n在验证器 App 中手动添加，或把下面的链接生成二维码扫描:\n%s\n", sec, uri)
	case "totp-off", "disable", "enable", "logout":
		err := c.Store.Update(func(st *store.State) error {
			x := st.UserByID(u.ID)
			switch sub {
			case "totp-off":
				x.TOTPSecretEnc = ""
			case "disable":
				x.Disabled = true
			case "enable":
				x.Disabled = false
			}
			x.TokenGen++
			x.UpdatedAt = time.Now()
			return nil
		})
		if err != nil {
			return err
		}
		c.Record(core.AuditEntry{Action: "user." + sub, OK: true, UserID: u.ID, Username: u.Username, Operator: "cli"})
		fmt.Println("已完成。该用户已登录的客户端需要重新登录（正在进行的远程桌面会话可在控制台强制断开）。")
	default:
		return fmt.Errorf("未知的子命令 user %s", sub)
	}
	return nil
}

// ---------- server ----------

func cmdServer(args []string) error {
	if len(args) == 0 {
		return errors.New("用法: yunway-gate server add|list|edit|del|probe [参数]")
	}
	sub, args := args[0], args[1:]
	e := newFlags("server "+sub, "")
	name := e.fs.String("name", "", "服务器名称（edit/del 时也可以填 ID）")
	newName := e.fs.String("rename", "", "新名称（edit 时使用）")
	addr := e.fs.String("address", "", "Windows 的地址：和 Gate 在同一 VPC 时填内网 IP，否则填公网 IP，例如 172.16.0.10:3389（不写端口时默认 3389）")
	group := e.fs.String("group", "", "分组")
	desc := e.fs.String("desc", "", "说明")
	pubkey := e.fs.String("pubkey", "", "edit 时手动设置证书公钥指纹（64 位十六进制，可从 server probe 得到）；填 reset 表示清除、下次连接时重新记录")
	e.fs.Parse(args)

	c, err := e.open()
	if err != nil {
		return err
	}
	defer c.Close()

	switch sub {
	case "list":
		t := table()
		fmt.Fprintln(t, "ID\t名称\t分组\t地址\t账号数\t公钥指纹\t改密代理")
		st := c.Store.Snapshot()
		list := append([]*store.Server(nil), st.Servers...)
		store.SortServers(list)
		for _, s := range list {
			fp := "-"
			if s.PubKeyFingerprint != "" {
				fp = s.PubKeyFingerprint[:min(16, len(s.PubKeyFingerprint))] + "…"
			}
			agent := "-"
			if s.AgentKeyHash != "" {
				agent = "已配置（最近 " + fmtTime(s.AgentLastSeen) + "）"
			}
			fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n", s.ID, s.Name, s.Group, s.Address,
				len(st.CredentialsOfServer(s.ID)), fp, agent)
		}
		return t.Flush()
	case "add":
		if err := requireFlag("name", *name); err != nil {
			return err
		}
		if err := requireFlag("address", *addr); err != nil {
			return err
		}
		s, err := c.CreateServer(*name, *group, *addr, *desc)
		if err != nil {
			return err
		}
		c.Record(core.AuditEntry{Action: "server.create", OK: true, ServerID: s.ID, ServerName: s.Name, Operator: "cli"})
		fmt.Printf("已添加服务器 %s（ID %s，地址 %s）\n", s.Name, s.ID, s.Address)
	case "edit":
		if err := requireFlag("name", *name); err != nil {
			return err
		}
		s := c.Store.Snapshot().ServerByIDOrName(*name)
		if s == nil {
			return fmt.Errorf("服务器 %q 不存在", *name)
		}
		set := map[string]bool{}
		e.fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
		n, g, a, d := s.Name, s.Group, s.Address, s.Description
		if set["rename"] {
			n = *newName
		}
		if set["group"] {
			g = *group
		}
		if set["address"] {
			a = *addr
		}
		if set["desc"] {
			d = *desc
		}
		if set["rename"] || set["group"] || set["address"] || set["desc"] {
			if err := c.UpdateServer(s.ID, n, g, a, d); err != nil {
				return err
			}
			c.Record(core.AuditEntry{Action: "server.update", OK: true, ServerID: s.ID, ServerName: n, Operator: "cli"})
		}
		if set["pubkey"] {
			fp := strings.TrimSpace(*pubkey)
			if strings.EqualFold(fp, "reset") {
				fp = ""
			}
			if err := c.SetServerPubkey(s.ID, fp); err != nil {
				return err
			}
			detail := "清除证书公钥指纹"
			if fp != "" {
				detail = "手动设置证书公钥指纹 " + strings.ToLower(fp)
			}
			c.Record(core.AuditEntry{Action: "server.pubkey", OK: true, ServerID: s.ID, ServerName: n, Operator: "cli", Detail: detail})
		}
		fmt.Println("已修改。")
	case "probe":
		if err := requireFlag("name", *name); err != nil {
			return err
		}
		s := c.Store.Snapshot().ServerByIDOrName(*name)
		if s == nil {
			return fmt.Errorf("服务器 %q 不存在", *name)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		r, err := proxy.Probe(ctx, s.Address, c.Cfg.Proxy.DialTimeout.Duration, true)
		if err != nil {
			return fmt.Errorf("探测 %s（%s）失败: %w", s.Name, s.Address, err)
		}
		fmt.Printf("服务器:     %s（%s）\n", s.Name, s.Address)
		fmt.Printf("安全协议:   %s\n", r.Negotiation)
		if r.Fingerprint == "" {
			fmt.Println("证书:       没有（服务器没有使用 TLS）")
		} else {
			fmt.Printf("证书主题:   %s（有效期至 %s）\n", r.Subject, r.NotAfter.Local().Format("2006-01-02"))
			fmt.Printf("公钥指纹:   %s\n", r.Fingerprint)
		}
		switch {
		case s.PubKeyFingerprint == "":
			fmt.Println("记录的指纹: 尚未记录（下次有人连接时自动记录，也可以用 server edit -pubkey 手动设置）")
		case s.PubKeyFingerprint == r.Fingerprint:
			fmt.Println("记录的指纹: 一致")
		default:
			fmt.Printf("记录的指纹: %s\n            ！！！不一致：Gate 会拒绝连接。确认服务器确实换了证书后，用 server edit -pubkey 更新。\n", s.PubKeyFingerprint)
		}
		if c.Cfg.Security.RequireNLA && !r.Negotiation.NLA() {
			fmt.Println("！！！这台服务器没有使用网络级身份验证（NLA），在 security.require_nla 为 true 时无法连接。")
		}
	case "del":
		if err := requireFlag("name", *name); err != nil {
			return err
		}
		s := c.Store.Snapshot().ServerByIDOrName(*name)
		if s == nil {
			return fmt.Errorf("服务器 %q 不存在", *name)
		}
		if err := c.Store.Update(func(st *store.State) error {
			st.RemoveServer(s.ID)
			return nil
		}); err != nil {
			return err
		}
		c.Record(core.AuditEntry{Action: "server.delete", OK: true, ServerID: s.ID, ServerName: s.Name, Operator: "cli"})
		fmt.Printf("已删除服务器 %s 及其账号和授权（正在进行的远程桌面会话可在控制台强制断开）。\n", s.Name)
	default:
		return fmt.Errorf("未知的子命令 server %s", sub)
	}
	return nil
}

// ---------- cred ----------

func cmdCred(args []string) error {
	if len(args) == 0 {
		return errors.New("用法: yunway-gate cred set|list|del [参数]")
	}
	sub, args := args[0], args[1:]
	e := newFlags("cred "+sub, "")
	srvName := e.fs.String("server", "", "服务器名称或 ID")
	forUser := e.fs.String("user", "", "云栈用户名（不填表示这台服务器的默认账号）")
	winUser := e.fs.String("win-user", "", "Windows 用户名")
	winPass := e.fs.String("win-password", "", "Windows 密码（已有账号留空复用；填 - 从标准输入读取）")
	e.fs.Parse(args)

	c, err := e.open()
	if err != nil {
		return err
	}
	defer c.Close()
	if err := requireFlag("server", *srvName); err != nil {
		return err
	}
	st := c.Store.Snapshot()
	srv := st.ServerByIDOrName(*srvName)
	if srv == nil {
		return fmt.Errorf("服务器 %q 不存在", *srvName)
	}
	userID := ""
	if *forUser != "" {
		u := st.UserByName(*forUser)
		if u == nil {
			return fmt.Errorf("用户 %q 不存在", *forUser)
		}
		userID = u.ID
	}

	switch sub {
	case "list":
		t := table()
		fmt.Fprintln(t, "ID\t适用于\tWindows 用户名\t版本\t更新时间\t自动改密")
		for _, cr := range st.CredentialsOfServer(srv.ID) {
			var users []string
			for _, id := range cr.Bindings {
				if id == "" {
					users = append(users, "默认")
				} else if u := st.UserByID(id); u != nil {
					users = append(users, u.Username)
				}
			}
			who := strings.Join(users, ", ")
			rot := "-"
			if cr.Pending != nil {
				rot = fmt.Sprintf("进行中（已尝试 %d 次）", cr.Pending.Attempts)
			} else if cr.RotatedAt != nil {
				rot = "上次 " + fmtTime(cr.RotatedAt)
			}
			fmt.Fprintf(t, "%s\t%s\t%s\t%d\t%s\t%s\n", cr.ID, who, cr.Username, cr.Version, fmtTime(&cr.UpdatedAt), rot)
		}
		return t.Flush()
	case "set":
		if err := requireFlag("win-user", *winUser); err != nil {
			return err
		}
		pass, err := readSecret(*winPass)
		if err != nil {
			return err
		}
		cr, err := c.SetCredential(srv.ID, userID, *winUser, pass)
		if err != nil {
			return err
		}
		c.Record(core.AuditEntry{Action: "credential.set", OK: true, ServerID: srv.ID, ServerName: srv.Name,
			Detail: "Windows 账号 " + cr.Username, Operator: "cli"})
		fmt.Printf("已保存（版本 %d）。\n", cr.Version)
	case "del":
		var cr *store.Credential
		if err := c.Store.Update(func(st *store.State) error {
			cr = st.CredentialFor(srv.ID, userID)
			if cr == nil || !st.Unbind(cr, userID) {
				return errors.New("没有找到对应的账号分配")
			}
			return nil
		}); err != nil {
			return err
		}
		c.Record(core.AuditEntry{Action: "credential.delete", OK: true, ServerID: srv.ID, ServerName: srv.Name,
			Detail: "Windows 账号 " + cr.Username, Operator: "cli"})
		fmt.Println("已删除。")
	default:
		return fmt.Errorf("未知的子命令 cred %s", sub)
	}
	return nil
}

// ---------- grant ----------

func cmdGrant(args []string) error {
	if len(args) == 0 {
		return errors.New("用法: yunway-gate grant add|list|del [参数]")
	}
	sub, args := args[0], args[1:]
	e := newFlags("grant "+sub, "")
	userName := e.fs.String("user", "", "云栈用户名")
	srvName := e.fs.String("server", "", "服务器名称或 ID（与 -group 二选一）")
	group := e.fs.String("group", "", "服务器分组（与 -server 二选一）")
	e.fs.Parse(args)

	c, err := e.open()
	if err != nil {
		return err
	}
	defer c.Close()
	st := c.Store.Snapshot()

	if sub == "list" {
		t := table()
		fmt.Fprintln(t, "ID\t用户\t服务器/分组")
		for _, g := range st.Grants {
			u := st.UserByID(g.UserID)
			if u == nil || (*userName != "" && !strings.EqualFold(u.Username, *userName)) {
				continue
			}
			target := "分组: " + g.Group
			if g.ServerID != "" {
				if s := st.ServerByID(g.ServerID); s != nil {
					target = "服务器: " + s.Name
				}
			}
			fmt.Fprintf(t, "%s\t%s\t%s\n", g.ID, u.Username, target)
		}
		return t.Flush()
	}
	if err := requireFlag("user", *userName); err != nil {
		return err
	}
	u := st.UserByName(*userName)
	if u == nil {
		return fmt.Errorf("用户 %q 不存在", *userName)
	}
	if (*srvName == "") == (*group == "") {
		return errors.New("-server 和 -group 必须且只能填一个")
	}
	g := &store.Grant{ID: ids.New(), UserID: u.ID, Group: *group}
	if *srvName != "" {
		s := st.ServerByIDOrName(*srvName)
		if s == nil {
			return fmt.Errorf("服务器 %q 不存在", *srvName)
		}
		g.ServerID, g.Group = s.ID, ""
	}
	same := func(x *store.Grant) bool {
		return x.UserID == g.UserID && x.ServerID == g.ServerID && x.Group == g.Group
	}
	switch sub {
	case "add":
		err = c.Store.Update(func(st *store.State) error {
			for _, x := range st.Grants {
				if same(x) {
					return errors.New("这条授权已经存在")
				}
			}
			st.Grants = append(st.Grants, g)
			return nil
		})
	case "del":
		err = c.Store.Update(func(st *store.State) error {
			out := st.Grants[:0]
			found := false
			for _, x := range st.Grants {
				if same(x) {
					found = true
					continue
				}
				out = append(out, x)
			}
			if !found {
				return errors.New("没有找到这条授权")
			}
			st.Grants = out
			return nil
		})
	default:
		return fmt.Errorf("未知的子命令 grant %s", sub)
	}
	if err != nil {
		return err
	}
	c.Record(core.AuditEntry{Action: "grant." + sub, OK: true, UserID: u.ID, Username: u.Username,
		ServerID: g.ServerID, Detail: g.Group, Operator: "cli"})
	fmt.Println("已完成。")
	return nil
}

// ---------- token / agent-key ----------

func cmdToken(args []string) error {
	if len(args) == 0 || args[0] != "issue" {
		return errors.New("用法: yunway-gate token issue -user 用户名 -server 服务器 [-ip 客户端IP] [-ttl 60s]")
	}
	e := newFlags("token issue", "签发连接令牌，并输出可以直接用 mstsc 打开的 .rdp 内容（测试用）。")
	userName := e.fs.String("user", "", "云栈用户名")
	srvName := e.fs.String("server", "", "服务器名称或 ID")
	ip := e.fs.String("ip", "", "绑定的客户端公网 IP（不填则不绑定）")
	ttl := e.fs.Duration("ttl", 0, "有效期（不填使用配置值，最长 10m）")
	e.fs.Parse(args[1:])

	if err := requireFlag("user", *userName); err != nil {
		return err
	}
	if err := requireFlag("server", *srvName); err != nil {
		return err
	}
	if *ttl > 10*time.Minute {
		return errors.New("-ttl 最长 10m")
	}
	c, err := e.open()
	if err != nil {
		return err
	}
	defer c.Close()
	st := c.Store.Snapshot()
	u := st.UserByName(*userName)
	if u == nil {
		return fmt.Errorf("用户 %q 不存在", *userName)
	}
	s := st.ServerByIDOrName(*srvName)
	if s == nil {
		return fmt.Errorf("服务器 %q 不存在", *srvName)
	}
	tok, err := c.IssueConnToken(u.ID, s.ID, *ip, *ttl)
	if err != nil {
		return err
	}
	c.Record(core.AuditEntry{Action: "token.issue", OK: true, UserID: u.ID, Username: u.Username,
		ServerID: s.ID, ServerName: s.Name, Operator: "cli"})
	d := *ttl
	if d == 0 {
		d = c.Cfg.Security.ConnTokenTTL.Duration
	}
	fmt.Printf("令牌（%s 内有效，只能使用一次）:\n%s\n\n", d, tok)
	if !c.Cfg.Proxy.AllowPlainRDP {
		fmt.Println("注意：mstsc 不会加外层 TLS，需要先在配置里打开 proxy.allow_plain_rdp 并重启 Gate，测试完再关掉。")
	}
	fmt.Println("把下面几行保存为 test.rdp，用 mstsc 打开即可经代理连接（需要手动输入 Windows 密码）:")
	fmt.Printf("full address:s:%s:%d\n", c.Cfg.Proxy.PublicHost, c.Cfg.Proxy.PublicPort)
	fmt.Printf("loadbalanceinfo:s:%s\n", tok)
	fmt.Println("enablecredsspsupport:i:1")
	return nil
}

func cmdAgentKey(args []string) error {
	e := newFlags("agent-key", "为服务器生成改密代理密钥（旧密钥立即失效）。密钥只显示这一次，填入 Windows 上的 agent.json。")
	srvName := e.fs.String("server", "", "服务器名称或 ID")
	e.fs.Parse(args)
	if err := requireFlag("server", *srvName); err != nil {
		return err
	}
	c, err := e.open()
	if err != nil {
		return err
	}
	defer c.Close()
	s := c.Store.Snapshot().ServerByIDOrName(*srvName)
	if s == nil {
		return fmt.Errorf("服务器 %q 不存在", *srvName)
	}
	key, err := c.GenerateAgentKey(s.ID, "cli")
	if err != nil {
		return err
	}
	fmt.Printf("服务器 %s 的改密代理密钥（只显示这一次）:\n%s\n", s.Name, key)
	return nil
}
