// Package testutil 提供测试用的辅助函数（只在测试中使用）。
package testutil

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"yunway/gate/internal/config"
	"yunway/gate/internal/core"
	"yunway/gate/internal/password"
	"yunway/gate/internal/secret"
)

// NewCore 在临时目录中创建一个可用的 Core。opts 可以在打开前修改配置。
func NewCore(t testing.TB, opts ...func(*config.Config)) *core.Core {
	t.Helper()
	password.Iterations = 1000 // 测试中加快密码哈希
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(dir, "data")
	cfg.MasterKeyFile = filepath.Join(dir, "master.key")
	cfg.Proxy.PublicHost = "gate.test"
	cfg.Proxy.DialTimeout = config.D(2 * time.Second)
	for _, o := range opts {
		o(cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := secret.GenerateKeyFile(cfg.MasterKeyFile); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c, err := core.Open(cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}
