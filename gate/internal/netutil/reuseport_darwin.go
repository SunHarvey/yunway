//go:build darwin

package netutil

import "syscall"

const soReusePort = 0x200 // SO_REUSEPORT

func setReusePort(fd uintptr) error {
	return syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, soReusePort, 1)
}
