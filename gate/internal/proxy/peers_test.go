package proxy

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// shortDataDir 返回路径较短的临时目录，保证控制套接字的路径不超过系统限制（不走 /tmp 别名）。
func shortDataDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "yw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// 进程崩溃或被强制结束时来不及删除自己的套接字文件。其他进程查询会话时应识别出来并清理，而不是一直报"未响应"。
func TestPeersRemoveStaleSocket(t *testing.T) {
	dir := shortDataDir(t)
	p, err := OpenPeers(dir, New(nil, Options{}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)

	stale := filepath.Join(dir, "control", "crashed.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: stale, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false) // 模拟崩溃：关闭监听但留下文件
	ln.Close()
	if _, err := os.Lstat(stale); err != nil {
		t.Fatalf("模拟崩溃后应留下套接字文件: %v", err)
	}

	ss, err := p.Sessions()
	if err != nil {
		t.Fatalf("残留的套接字不应算作未响应: %v", err)
	}
	if len(ss) != 0 {
		t.Fatalf("不应有会话: %v", ss)
	}
	if _, err := os.Lstat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("残留的套接字文件应被删除: %v", err)
	}
	// 自己的套接字不受影响
	if _, err := p.Sessions(); err != nil {
		t.Fatal(err)
	}
}
