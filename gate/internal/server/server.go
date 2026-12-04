// Package server 启动云栈·关服务进程：RDP 代理 + HTTPS（客户端接口、管理控制台、改密代理接口）+ 后台任务。
package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"yunway/gate/internal/config"
	"yunway/gate/internal/core"
	"yunway/gate/internal/netutil"
	"yunway/gate/internal/proxy"
)

// Version 是程序版本，编译时可用 -ldflags "-X yunway/gate/internal/server.Version=x.y.z" 覆盖。
var Version = "0.1.0"

// NewLogger 按配置的日志级别创建日志对象（输出到标准错误，由 systemd journal 收集）。
func NewLogger(level string) *slog.Logger {
	var lv slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lv}))
}

// Run 启动服务，直到收到 SIGINT/SIGTERM。
func Run(cfg *config.Config) error {
	log := NewLogger(cfg.LogLevel)
	c, err := core.Open(cfg, log)
	if err != nil {
		return err
	}
	defer c.Close()

	// RDP 代理。外层 TLS 证书启动时先加载一次（没有配置时自动生成），有问题直接退出。
	_, proxyFP, err := c.ProxyCert.Get()
	if err != nil {
		return err
	}
	certFile, _ := c.ProxyCert.Files()
	log.Info("代理外层 TLS 证书", "file", certFile, "sha256", proxyFP)
	if cfg.Proxy.AllowPlainRDP {
		log.Warn("代理端口允许不加外层 TLS 的普通 RDP 连接（proxy.allow_plain_rdp），只应在测试时打开")
	}
	if !cfg.Security.RequireNLA {
		log.Warn("没有要求网络级身份验证（security.require_nla 为 false）")
	}
	p := proxy.New(c, proxy.Options{
		FirstPacketTimeout: cfg.Proxy.FirstPacketTimeout.Duration,
		DialTimeout:        cfg.Proxy.DialTimeout.Duration,
		TLSConfig:          c.ProxyCert.TLSConfig(),
		AllowPlain:         cfg.Proxy.AllowPlainRDP,
		RequireNLA:         cfg.Security.RequireNLA,
		Logger:             log.With("component", "proxy"),
		Metrics:            &c.ConnectMetrics,
		OnSessionStart:     c.OnSessionStart,
		OnSessionEnd:       c.OnSessionEnd,
		CheckSession:       c.CheckProxySession,
		SessionEpochs:      c.ClientSessionEpochs,
	})
	c.Proxy, err = proxy.OpenPeers(cfg.DataDir, p)
	if err != nil {
		return fmt.Errorf("打开会话控制套接字失败: %w", err)
	}
	defer c.Proxy.Close()
	pln, err := netutil.Listen(cfg.Proxy.Listen)
	if err != nil {
		return fmt.Errorf("代理监听 %s 失败: %w", cfg.Proxy.Listen, err)
	}
	defer pln.Close()
	statsCtx, stopStats := context.WithCancel(context.Background())
	statsDone := make(chan struct{})
	go func() {
		defer close(statsDone)
		logPerformance(statsCtx, p)
	}()
	defer func() {
		stopStats()
		<-statsDone
	}()
	go p.Serve(pln)

	// HTTPS：启动前先检查证书能否加载，避免代理在运行而接口没起来
	if cfg.TLSEnabled() {
		if _, err := tls.LoadX509KeyPair(cfg.API.TLSCert, cfg.API.TLSKey); err != nil {
			return fmt.Errorf("加载 HTTPS 证书失败: %w", err)
		}
	}
	handler, err := NewHTTPHandler(c)
	if err != nil {
		return err
	}
	hs := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	hln, err := netutil.Listen(cfg.API.Listen)
	if err != nil {
		return fmt.Errorf("HTTPS 监听 %s 失败: %w", cfg.API.Listen, err)
	}
	go func() {
		var err error
		if cfg.TLSEnabled() {
			hs.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
			err = hs.ServeTLS(hln, cfg.API.TLSCert, cfg.API.TLSKey)
		} else {
			err = hs.Serve(hln)
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("HTTP 服务异常退出", "err", err)
		}
	}()

	scheme := "https"
	if !cfg.TLSEnabled() {
		scheme = "http"
		log.Warn("没有配置 TLS 证书，接口以明文 HTTP 运行，只能用于本地测试")
	}
	if cfg.Admin.Enabled && len(cfg.Admin.AllowedCIDRs) == 0 {
		log.Warn("管理控制台没有限制来源 IP（admin.allowed_cidrs 为空），建议只允许办公网络访问")
	}
	log.Info("云栈·关已启动", "version", Version,
		"proxy", pln.Addr().String(), "api", scheme+"://"+hln.Addr().String(),
		"data_dir", cfg.DataDir)

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go backgroundJobs(ctx, c)

	// 等待退出信号
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	s := <-sig
	log.Info("收到退出信号，开始平滑退出：不再接受新连接，等待现有会话结束", "signal", s.String(),
		"max_wait", cfg.ShutdownGrace.Duration.String())
	stop()

	go func() {
		<-sig
		log.Warn("再次收到退出信号，立即退出")
		os.Exit(1)
	}()

	hctx, hcancel := context.WithTimeout(context.Background(), 10*time.Second)
	hs.Shutdown(hctx)
	hcancel()

	pctx, pcancel := context.WithTimeout(context.Background(), cfg.ShutdownGrace.Duration)
	p.Shutdown(pctx)
	pcancel()
	log.Info("已退出")
	return nil
}

// Keep sampling the old process while its sessions drain during a rolling restart.
func logPerformance(ctx context.Context, p *proxy.Server) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			p.LogPerformance(time.Since(last))
			return
		case <-ticker.C:
			now := time.Now()
			p.LogPerformance(now.Sub(last))
			last = now
		}
	}
}

// backgroundJobs 运行定时任务：清理过期日志、每日备份状态文件、自动改密调度。
func backgroundJobs(ctx context.Context, c *core.Core) {
	daily := func() {
		today := c.Now()
		if n, err := c.Audit.PruneBefore(today.AddDate(0, 0, 1-c.Cfg.AuditRetentionDays)); err != nil {
			c.Log.Error("清理审计日志失败", "err", err)
		} else if n > 0 {
			c.Log.Info("清理过期审计日志", "files", n)
		}
		if n, err := c.Sessions.PruneBefore(today.AddDate(0, 0, -c.Cfg.LogRetentionDays)); err != nil {
			c.Log.Error("清理会话记录失败", "err", err)
		} else if n > 0 {
			c.Log.Info("清理过期会话记录", "files", n)
		}
		if c.Cfg.Backup.KeepDays > 0 {
			if path, err := DailyBackup(c); err != nil {
				c.Log.Error("每日备份失败", "err", err)
			} else if path != "" {
				c.Log.Info("已备份状态文件", "path", path)
			}
		}
	}
	daily()
	rotationTick := time.NewTicker(10 * time.Minute)
	dailyTick := time.NewTicker(time.Hour)
	defer rotationTick.Stop()
	defer dailyTick.Stop()
	c.ScheduleRotations()
	for {
		select {
		case <-ctx.Done():
			return
		case <-dailyTick.C:
			daily()
		case <-rotationTick.C:
			c.ScheduleRotations()
		}
	}
}

// DailyBackup 每天把状态文件复制一份到 data_dir/backups，并删除超过保留天数的备份。
// 当天已经备份过时不重复备份，返回空路径。
func DailyBackup(c *core.Core) (string, error) {
	if c.Cfg.Backup.KeepDays <= 0 {
		return "", nil
	}
	dir := filepath.Join(c.Cfg.DataDir, "backups")
	const layout = "state-2006-01-02.json"
	today := c.Now()
	name := today.Format(layout)
	path := filepath.Join(dir, name)
	written, err := c.Store.EnsureBackup(path)
	if err != nil {
		return "", err
	}
	if !written {
		path = ""
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return path, err
	}
	cutoff := today.AddDate(0, 0, 1-c.Cfg.Backup.KeepDays).Format(layout)
	for _, e := range entries {
		if e.IsDir() || e.Name() >= cutoff {
			continue
		}
		if _, err := time.Parse(layout, e.Name()); err != nil {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !os.IsNotExist(err) {
			return path, err
		}
	}
	return path, nil
}
