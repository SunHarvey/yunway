//go:build !unix && !windows

package store

import "os"

// 其他平台仅支持单进程开发测试。
func lockFile(f *os.File) error   { return nil }
func unlockFile(f *os.File) error { return nil }
