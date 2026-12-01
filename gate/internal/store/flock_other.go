//go:build !unix

package store

import "os"

// 非 Unix 系统（例如在 Windows 上做开发测试）不加锁。生产环境请在 Linux 上运行。
func lockFile(f *os.File) error   { return nil }
func unlockFile(f *os.File) error { return nil }
