//go:build !linux && !darwin

package netutil

func setReusePort(fd uintptr) error { return nil }
