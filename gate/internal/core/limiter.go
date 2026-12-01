package core

import (
	"crypto/rand"
	"math/big"
	"sync"
	"time"
)

// loginLimiter 按账号和按 IP 分别统计连续登录失败次数，超过上限后锁定一段时间。
type loginLimiter struct {
	max     int
	lockout time.Duration

	mu      sync.Mutex
	entries map[string]*limitEntry
}

type limitEntry struct {
	fails     int
	lastFail  time.Time
	lockUntil time.Time
}

func newLoginLimiter(max int, lockout time.Duration) *loginLimiter {
	if max <= 0 {
		max = 5
	}
	if lockout <= 0 {
		lockout = 15 * time.Minute
	}
	return &loginLimiter{max: max, lockout: lockout, entries: map[string]*limitEntry{}}
}

// blocked 返回还需等待的时间；0 表示没有被锁定。
func (l *loginLimiter) blocked(now time.Time, keys ...string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	var wait time.Duration
	for _, k := range keys {
		if e := l.entries[k]; e != nil && now.Before(e.lockUntil) {
			if d := e.lockUntil.Sub(now); d > wait {
				wait = d
			}
		}
	}
	return wait
}

func (l *loginLimiter) fail(now time.Time, keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.entries) > 10000 {
		l.cleanup(now)
	}
	for _, k := range keys {
		e := l.entries[k]
		if e == nil {
			e = &limitEntry{}
			l.entries[k] = e
		}
		// 距上次失败超过锁定时长，重新计数。
		if now.Sub(e.lastFail) > l.lockout {
			e.fails = 0
		}
		e.fails++
		e.lastFail = now
		if e.fails >= l.max {
			e.lockUntil = now.Add(l.lockout)
			e.fails = 0
		}
	}
}

func (l *loginLimiter) success(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		delete(l.entries, k)
	}
}

func (l *loginLimiter) cleanup(now time.Time) {
	for k, e := range l.entries {
		if now.After(e.lockUntil) && now.Sub(e.lastFail) > l.lockout {
			delete(l.entries, k)
		}
	}
}

// 生成密码使用的字符集：去掉了容易混淆的字符（0 O o 1 l I），
// 符号只用在 PowerShell、cmd、RDP 中都不需要转义的几个。
const (
	pwLower   = "abcdefghijkmnpqrstuvwxyz"
	pwUpper   = "ABCDEFGHJKLMNPQRSTUVWXYZ"
	pwDigits  = "23456789"
	pwSymbols = "!#*+-=?@_"
)

func randIndex(n int) int {
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		panic(err)
	}
	return int(v.Int64())
}

// GeneratePassword 生成满足 Windows 复杂度要求的随机密码（至少包含大写、小写、数字、符号各一个）。
func GeneratePassword(n int) string {
	if n < 12 {
		n = 12
	}
	all := pwLower + pwUpper + pwDigits + pwSymbols
	b := make([]byte, n)
	b[0] = pwLower[randIndex(len(pwLower))]
	b[1] = pwUpper[randIndex(len(pwUpper))]
	b[2] = pwDigits[randIndex(len(pwDigits))]
	b[3] = pwSymbols[randIndex(len(pwSymbols))]
	for i := 4; i < n; i++ {
		b[i] = all[randIndex(len(all))]
	}
	// 打乱顺序
	for i := n - 1; i > 0; i-- {
		j := randIndex(i + 1)
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}
