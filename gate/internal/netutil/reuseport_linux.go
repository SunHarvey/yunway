//go:build linux

package netutil

import "syscall"

const soReusePort = 0xf // SO_REUSEPORT

func setReusePort(fd uintptr) error {
	return syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, soReusePort, 1)
}
