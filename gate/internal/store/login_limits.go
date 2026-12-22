package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LoginLimits is shared by Gate processes using the same data directory.
// Its lock is separate from the business state lock used when issuing a session.
type LoginLimits struct {
	path    string
	max     int // 同一账号
	maxIP   int // 同一来源 IP，办公室里多人共用出口 IP，要比账号宽松
	lockout time.Duration
}

type loginFailure struct {
	Count  int       `json:"count"`
	Until  time.Time `json:"until"`
	Locked bool      `json:"locked,omitempty"`
}

func NewLoginLimits(dir string, max, maxIP int, lockout time.Duration) *LoginLimits {
	if max <= 0 {
		max = 5
	}
	if maxIP <= 0 {
		maxIP = 30
	}
	if lockout <= 0 {
		lockout = 15 * time.Minute
	}
	return &LoginLimits{filepath.Join(dir, "login-limits.json"), max, maxIP, lockout}
}

type loginFailures map[string]loginFailure

func (l *LoginLimits) read() (loginFailures, error) {
	b, err := os.ReadFile(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return loginFailures{}, nil
	}
	if err != nil {
		return nil, err
	}
	var entries loginFailures
	if err := json.Unmarshal(b, &entries); err != nil {
		return nil, err
	}
	if entries == nil {
		return nil, errors.New("登录限制文件损坏")
	}
	for _, e := range entries {
		if e.Count < 1 || e.Until.IsZero() {
			return nil, errors.New("登录限制记录损坏")
		}
	}
	return entries, nil
}

// Hash keys so unusually long inputs do not increase the stored record size.
func loginKeys(username, ip string) [2]string {
	digest := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	return [2]string{"u:" + digest(strings.ToLower(username)), "ip:" + digest(ip)}
}

func (e loginFailures) wait(now time.Time, keys [2]string) time.Duration {
	var wait time.Duration
	for _, k := range keys {
		if f := e[k]; f.Locked && f.Until.Sub(now) > wait {
			wait = f.Until.Sub(now)
		}
	}
	return wait
}

// Check avoids hashing a password for an already locked account or IP.
// Atomic replacement allows this preliminary check to read without a lock.
func (l *LoginLimits) Check(now time.Time, username, ip string) (time.Duration, error) {
	entries, err := l.read()
	if err != nil {
		return 0, err
	}
	return entries.wait(now, loginKeys(username, ip)), nil
}

// Finish rechecks the limit under lock. A nil accept records a failed attempt.
// Password verification happens before taking the lock.
func (l *LoginLimits) Finish(clock func() time.Time, username, ip string, accept func() error) (time.Duration, error) {
	keys := loginKeys(username, ip)
	var wait time.Duration
	err := withFileLock(l.path+".lock", func() error {
		entries, err := l.read()
		if err != nil {
			return err
		}
		now := clock()
		wait = entries.wait(now, keys)
		if wait > 0 {
			return nil
		}
		if accept != nil {
			if err := accept(); err != nil {
				return err
			}
			_, userFailed := entries[keys[0]]
			_, ipFailed := entries[keys[1]]
			if !userFailed && !ipFailed {
				return nil
			}
			delete(entries, keys[0])
			delete(entries, keys[1])
		}
		for k, v := range entries {
			if !now.Before(v.Until) {
				delete(entries, k)
			}
		}
		if accept == nil {
			for i, limit := range [2]int{l.max, l.maxIP} {
				k := keys[i]
				count := entries[k].Count + 1
				entries[k] = loginFailure{Count: count, Until: now.Add(l.lockout), Locked: count >= limit}
			}
		}
		return writeJSON(l.path, entries)
	})
	return wait, err
}
