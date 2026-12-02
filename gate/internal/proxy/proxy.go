// Package proxy 实现云栈·关的 RDP 代理：读取第一个包里的令牌，校验后连接目标 Windows，之后原样双向转发。
//
// 代理不解密 RDP 流量，所以 CPU 和内存消耗都很低；
// 在 Linux 上两个 TCP 连接之间的 io.Copy 会自动使用 splice，在内核里直接搬运数据。
package proxy

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"yunway/gate/internal/ids"
)

// Target 是令牌校验通过后的连接目标。
type Target struct {
	UserID     string
	Username   string
	ServerID   string
	ServerName string
	Address    string // Windows 内网地址
}

// Authorizer 校验令牌并返回连接目标。
type Authorizer interface {
	Authorize(token, clientIP string) (*Target, error)
}

// SessionRecord 是一次会话结束后的记录。
type SessionRecord struct {
	ID         string    `json:"id"`
	UserID     string    `json:"user_id"`
	Username   string    `json:"username"`
	ServerID   string    `json:"server_id"`
	ServerName string    `json:"server_name"`
	ClientIP   string    `json:"client_ip"`
	Target     string    `json:"target"`
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
	BytesUp    int64     `json:"bytes_up"`   // 客户端 → Windows
	BytesDown  int64     `json:"bytes_down"` // Windows → 客户端
	EndReason  string    `json:"end_reason"`
}

// Duration 返回会话时长。
func (r SessionRecord) Duration() time.Duration { return r.End.Sub(r.Start) }

// Options 是代理参数。
type Options struct {
	FirstPacketTimeout time.Duration
	DialTimeout        time.Duration
	Logger             *slog.Logger
	// OnSessionStart / OnSessionEnd / OnReject 是可选的回调（写审计、告警计数等）。
	OnSessionStart func(SessionInfo) error
	OnSessionEnd   func(SessionRecord)
	OnReject       func(clientIP, reason string)
}

// SessionInfo 是在线会话的信息。
type SessionInfo struct {
	ID         string    `json:"id"`
	UserID     string    `json:"user_id"`
	Username   string    `json:"username"`
	ServerID   string    `json:"server_id"`
	ServerName string    `json:"server_name"`
	ClientIP   string    `json:"client_ip"`
	Target     string    `json:"target"`
	Start      time.Time `json:"start"`
}

type session struct {
	info      SessionInfo
	client    net.Conn
	upstream  net.Conn
	closeOnce sync.Once
	reason    atomic.Value // string
}

func (s *session) close(reason string) {
	s.closeOnce.Do(func() {
		s.reason.Store(reason)
		s.client.Close()
		s.upstream.Close()
	})
}

// Server 是 RDP 代理服务。
type Server struct {
	opts Options
	auth Authorizer
	log  *slog.Logger

	mu        sync.Mutex
	sessions  map[string]*session
	listeners []net.Listener
	pending   map[net.Conn]struct{} // 已接受但还在握手阶段的连接

	wg       sync.WaitGroup // 所有连接
	sessWG   sync.WaitGroup // 已建立的会话
	shutting atomic.Bool
}

// New 创建代理。
func New(auth Authorizer, opts Options) *Server {
	if opts.FirstPacketTimeout <= 0 {
		opts.FirstPacketTimeout = 10 * time.Second
	}
	if opts.DialTimeout <= 0 {
		opts.DialTimeout = 5 * time.Second
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Server{
		opts:     opts,
		auth:     auth,
		log:      opts.Logger,
		sessions: make(map[string]*session),
		pending:  make(map[net.Conn]struct{}),
	}
}

// Serve 在 ln 上接受连接，直到 ln 被关闭。
func (s *Server) Serve(ln net.Listener) error {
	s.mu.Lock()
	s.listeners = append(s.listeners, ln)
	s.mu.Unlock()
	var delay time.Duration
	for {
		c, err := ln.Accept()
		if err != nil {
			if s.shutting.Load() || errors.Is(err, net.ErrClosed) {
				return nil
			}
			// 临时错误（例如文件句柄耗尽）时退避重试，不退出。
			if delay == 0 {
				delay = 5 * time.Millisecond
			} else if delay < time.Second {
				delay *= 2
			}
			s.log.Warn("接受连接失败", "err", err)
			time.Sleep(delay)
			continue
		}
		delay = 0
		s.wg.Add(1)
		go s.handle(c)
	}
}

func hostOf(addr net.Addr) string {
	h, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String()
	}
	return h
}

func (s *Server) reject(c net.Conn, ip, reason string, err error) {
	c.Close()
	s.log.Info("拒绝连接", "client", ip, "reason", reason, "err", err)
	if s.opts.OnReject != nil {
		s.opts.OnReject(ip, reason)
	}
}

func (s *Server) handle(c net.Conn) {
	defer s.wg.Done()
	ip := hostOf(c.RemoteAddr())

	s.mu.Lock()
	s.pending[c] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending, c)
		s.mu.Unlock()
	}()

	c.SetReadDeadline(time.Now().Add(s.opts.FirstPacketTimeout))
	pkt, err := ReadFirstPacket(c)
	if err != nil {
		s.reject(c, ip, "bad_packet", err)
		return
	}
	tok, err := ExtractToken(pkt)
	if err != nil {
		s.reject(c, ip, "no_token", err)
		return
	}
	target, err := s.auth.Authorize(tok, ip)
	if err != nil {
		s.reject(c, ip, "unauthorized", err)
		return
	}
	if s.shutting.Load() {
		s.reject(c, ip, "shutting_down", nil)
		return
	}

	d := net.Dialer{Timeout: s.opts.DialTimeout, KeepAlive: 30 * time.Second}
	up, err := d.Dial("tcp", target.Address)
	if err != nil {
		s.log.Warn("连接 Windows 失败", "server", target.ServerName, "address", target.Address, "err", err)
		s.reject(c, ip, "dial_failed", err)
		return
	}
	c.SetReadDeadline(time.Time{})
	if _, err := up.Write(pkt); err != nil {
		up.Close()
		s.reject(c, ip, "upstream_write_failed", err)
		return
	}

	sess := &session{
		info: SessionInfo{
			ID:         ids.New(),
			UserID:     target.UserID,
			Username:   target.Username,
			ServerID:   target.ServerID,
			ServerName: target.ServerName,
			ClientIP:   ip,
			Target:     target.Address,
			Start:      time.Now(),
		},
		client:   c,
		upstream: up,
	}
	s.mu.Lock()
	delete(s.pending, c)
	if s.shutting.Load() {
		// 在锁内再检查一次，保证 Shutdown 开始等待之后不会再有新会话加入。
		s.mu.Unlock()
		up.Close()
		s.reject(c, ip, "shutting_down", nil)
		return
	}
	s.sessions[sess.info.ID] = sess
	s.sessWG.Add(1)
	s.mu.Unlock()
	defer s.sessWG.Done()

	s.log.Info("会话开始", "session", sess.info.ID, "user", target.Username, "server", target.ServerName, "client", ip)
	if s.opts.OnSessionStart != nil {
		if err := s.opts.OnSessionStart(sess.info); err != nil {
			s.log.Info("会话建立期间授权已变化", "session", sess.info.ID, "err", err)
			sess.close("authorization_changed")
		}
	}

	upBytes := make(chan int64, 1)
	go func() {
		n, _ := io.Copy(up, c) // 客户端 → Windows
		sess.close("client_closed")
		upBytes <- n
	}()
	down, _ := io.Copy(c, up) // Windows → 客户端
	sess.close("server_closed")
	upN := <-upBytes

	s.mu.Lock()
	delete(s.sessions, sess.info.ID)
	s.mu.Unlock()

	reason, _ := sess.reason.Load().(string)
	rec := SessionRecord{
		ID:         sess.info.ID,
		UserID:     sess.info.UserID,
		Username:   sess.info.Username,
		ServerID:   sess.info.ServerID,
		ServerName: sess.info.ServerName,
		ClientIP:   ip,
		Target:     sess.info.Target,
		Start:      sess.info.Start,
		End:        time.Now(),
		BytesUp:    upN + int64(len(pkt)),
		BytesDown:  down,
		EndReason:  reason,
	}
	s.log.Info("会话结束", "session", rec.ID, "user", rec.Username, "server", rec.ServerName,
		"duration", rec.Duration().Round(time.Second).String(), "reason", rec.EndReason)
	if s.opts.OnSessionEnd != nil {
		s.opts.OnSessionEnd(rec)
	}
}

// Sessions 返回当前在线会话（按开始时间倒序）。
func (s *Server) Sessions() []SessionInfo {
	s.mu.Lock()
	out := make([]SessionInfo, 0, len(s.sessions))
	for _, ss := range s.sessions {
		out = append(out, ss.info)
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Start.After(out[j].Start) })
	return out
}

// Kill 强制断开一个会话。
func (s *Server) Kill(id, reason string) bool {
	s.mu.Lock()
	ss := s.sessions[id]
	s.mu.Unlock()
	if ss == nil {
		return false
	}
	ss.close(reason)
	return true
}

// KillUser 强制断开某个用户的全部会话，返回断开的数量。
func (s *Server) KillUser(userID, reason string) int {
	s.mu.Lock()
	var list []*session
	for _, ss := range s.sessions {
		if ss.info.UserID == userID {
			list = append(list, ss)
		}
	}
	s.mu.Unlock()
	for _, ss := range list {
		ss.close(reason)
	}
	return len(list)
}

// Shutdown 停止接受新连接，并等待现有会话自然结束；ctx 到期后强制断开剩余会话。
func (s *Server) Shutdown(ctx context.Context) error {
	s.shutting.Store(true)
	s.mu.Lock()
	for _, ln := range s.listeners {
		ln.Close()
	}
	// 还在握手阶段的连接直接关闭
	for c := range s.pending {
		c.Close()
	}
	n := len(s.sessions)
	s.mu.Unlock()
	if n > 0 {
		s.log.Info("等待现有会话结束", "sessions", n)
	}

	done := make(chan struct{})
	go func() {
		s.sessWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		s.mu.Lock()
		for _, ss := range s.sessions {
			ss.close("shutdown")
		}
		s.mu.Unlock()
		<-done
	}
	s.wg.Wait()
	return nil
}
