package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// 与业务备份分开保存。所有 Gate 都在同一把文件锁内检查并更新短期连接状态。
type connections struct {
	Used   map[string]time.Time
	Blocks map[string]time.Time
}

func (s *Store) connectionState(update bool, clock func() time.Time, fn func(*connections, time.Time) error) error {
	return s.withLock(func() error {
		path := filepath.Join(filepath.Dir(s.path), "connections.json")
		var state connections
		b, err := os.ReadFile(path)
		if err == nil {
			if err := json.Unmarshal(b, &state); err != nil {
				return err
			}
			if state.Used == nil || state.Blocks == nil {
				return errors.New("连接状态损坏")
			}
		} else if errors.Is(err, os.ErrNotExist) {
			state = connections{Used: make(map[string]time.Time), Blocks: make(map[string]time.Time)}
		} else {
			return err
		}
		now := clock()
		if update {
			for _, entries := range []map[string]time.Time{state.Used, state.Blocks} {
				for key, expiry := range entries {
					if !now.Before(expiry) {
						delete(entries, key)
					}
				}
			}
		}
		if err := fn(&state, now); err != nil {
			return err
		}
		if update {
			return writeJSON(path, &state)
		}
		return nil
	})
}

type ReconnectBlocked struct{ Remaining time.Duration }

func (e *ReconnectBlocked) Error() string { return "管理员已禁止重连" }

func (s *connections) check(user, server string, now time.Time) error {
	expiry := s.Blocks[user+"/"]
	if t := s.Blocks[user+"/"+server]; t.After(expiry) {
		expiry = t
	}
	if expiry.After(now) {
		return &ReconnectBlocked{Remaining: expiry.Sub(now)}
	}
	return nil
}

func (s *Store) CheckReconnect(user, server string, clock func() time.Time) error {
	return s.connectionState(false, clock, func(state *connections, now time.Time) error {
		return state.check(user, server, now)
	})
}

func (s *Store) CheckClientConnection(user, server string, session uint64, gen uint32, expiry time.Time, clock func() time.Time) error {
	return s.connectionState(false, clock, func(state *connections, now time.Time) error {
		if err := s.checkClientConnection(user, server, session, gen); err != nil {
			return err
		}
		if !expiry.IsZero() && !now.Before(expiry) {
			return ErrSessionExpired
		}
		return state.check(user, server, now)
	})
}

// Called with the shared state lock held; issue and consume against one current view.
func (s *Store) checkClientConnection(user, server string, session uint64, gen uint32) error {
	st, err := s.ReadCurrent()
	if err != nil {
		return err
	}
	if err := CheckClientSession(st.UserByID(user), session, gen); err != nil {
		return err
	}
	if !st.IsGranted(user, server) {
		return ErrConnectionNotGranted
	}
	return nil
}

func (s *Store) BlockReconnect(user, server string, until time.Time, clock func() time.Time) error {
	return s.connectionState(true, clock, func(state *connections, now time.Time) error {
		key := user + "/" + server
		if until.After(state.Blocks[key]) {
			state.Blocks[key] = until
		}
		return nil
	})
}

var ErrConnectionExpired = errors.New("连接令牌已过期")

var ErrAlreadyUsed = errors.New("连接令牌已使用")

var ErrConnectionNotGranted = errors.New("没有这台服务器的权限")

func (s *Store) ConsumeConnection(nonce, user, server string, session uint64, gen uint32, expiry time.Time, clock func() time.Time) error {
	return s.connectionState(true, clock, func(state *connections, now time.Time) error {
		if session != 0 {
			if err := s.checkClientConnection(user, server, session, gen); err != nil {
				return err
			}
		}
		if !now.Before(expiry) {
			return ErrConnectionExpired
		}
		if err := state.check(user, server, now); err != nil {
			return err
		}
		if _, ok := state.Used[nonce]; ok {
			return ErrAlreadyUsed
		}
		state.Used[nonce] = expiry
		return nil
	})
}
