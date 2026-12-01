// Package netutil 提供支持 SO_REUSEPORT 的监听，用于平滑升级：
// 新旧两个进程可以同时监听同一个端口，旧进程排空会话后退出。
package netutil

import (
	"context"
	"net"
	"syscall"
)

// Listen 监听 TCP 地址，在支持的系统上开启 SO_REUSEPORT。
func Listen(addr string) (net.Listener, error) {
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			var serr error
			err := c.Control(func(fd uintptr) { serr = setReusePort(fd) })
			if err != nil {
				return err
			}
			return serr
		},
	}
	return lc.Listen(context.Background(), "tcp", addr)
}
