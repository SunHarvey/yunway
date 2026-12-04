// Package proxy 实现云栈·关的 RDP 代理：读取第一个包里的令牌，校验后连接目标 Windows，之后原样双向转发。
//
// 云栈客户端到代理这一段外面再包一层 TLS（客户端按 HTTPS 接口给出的指纹校验 Gate 的证书），
// 代理解开这层 TLS 后读取令牌；里面远程桌面自己的 TLS/CredSSP 由客户端和 Windows 直接完成，代理不解密。
// 是否是外层 TLS 按第一个字节判断：0x16 是 TLS 握手，0x03 是普通 RDP（TPKT）。
package proxy

import (
	"bytes"
	"context"
	"crypto/tls"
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
	UserID        string
	Username      string
	ServerID      string
	ServerName    string
	Address       string // Windows 地址（同一 VPC 用内网 IP，否则用公网 IP）
	ClientSession uint64
	UserGen       uint32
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
	TLS        bool      `json:"tls"` // 客户端到 Gate 是否有外层 TLS
}

// Duration 返回会话时长。
func (r SessionRecord) Duration() time.Duration { return r.End.Sub(r.Start) }

// Options 是代理参数。
type Options struct {
	FirstPacketTimeout time.Duration
	DialTimeout        time.Duration
	// TLSConfig 是外层 TLS 的配置，为 nil 时不接受 TLS 连接。
	TLSConfig *tls.Config
	// AllowPlain 为 true 时也接受不加外层 TLS 的普通 RDP 连接。
	AllowPlain bool
	// RequireNLA 为 true 时，Windows 没有选用网络级身份验证（NLA）就断开连接。
	RequireNLA bool
	Logger     *slog.Logger
	Metrics    *ConnectionMetrics
	// OnSessionStart / OnSessionEnd / OnReject 是可选的回调（写审计、告警计数等）。
	OnSessionStart func(SessionInfo) error
	OnSessionEnd   func(SessionRecord)
	OnReject       func(clientIP, reason string)
	CheckSession   func(SessionInfo) error
	SessionEpochs  func() (map[string]uint64, error)
}

// SessionInfo 是在线会话的信息。
type SessionInfo struct {
	ID            string    `json:"id"`
	UserID        string    `json:"user_id"`
	Username      string    `json:"username"`
	ServerID      string    `json:"server_id"`
	ServerName    string    `json:"server_name"`
	ClientIP      string    `json:"client_ip"`
	Target        string    `json:"target"`
	Start         time.Time `json:"start"`
	TLS           bool      `json:"tls"`
	ClientSession uint64    `json:"-"`
	UserGen       uint32    `json:"-"`
}

type session struct {
	info        SessionInfo
	client      net.Conn
	cancel      context.CancelFunc
	transportMu sync.Mutex
	upstream    net.Conn
	closed      bool
	closeOnce   sync.Once
	reason      atomic.Value // string
}

func (s *session) close(reason string) {
	s.closeOnce.Do(func() {
		s.reason.Store(reason)
		s.cancel()
		s.transportMu.Lock()
		s.closed = true
		if s.upstream != nil {
			s.upstream.Close()
		}
		s.client.Close()
		s.transportMu.Unlock()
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
	pending   map[net.Conn]*session // 未授权时为 nil；授权后可按客户端会话断开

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
	if opts.Metrics == nil {
		opts.Metrics = new(ConnectionMetrics)
	}
	return &Server{
		opts:     opts,
		auth:     auth,
		log:      opts.Logger,
		sessions: make(map[string]*session),
		pending:  make(map[net.Conn]*session),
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
			s.opts.Metrics.Failure("proxy_accept")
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
	s.opts.Metrics.Failure("proxy_" + reason)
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
	s.pending[c] = nil
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending, c)
		s.mu.Unlock()
	}()

	// 外层 TLS 握手和第一个包都要在 FirstPacketTimeout 内完成。
	c.SetDeadline(time.Now().Add(s.opts.FirstPacketTimeout))
	first := make([]byte, 1)
	if _, err := io.ReadFull(c, first); err != nil {
		s.reject(c, ip, "bad_packet", err)
		return
	}
	var client net.Conn = c
	var pkt []byte
	var err error
	secure := false
	switch first[0] {
	case 0x16: // TLS 握手（ClientHello）
		if s.opts.TLSConfig == nil {
			s.reject(c, ip, "tls_unavailable", nil)
			return
		}
		tc := tls.Server(&prefixConn{Conn: c, prefix: first}, s.opts.TLSConfig)
		if err := tc.Handshake(); err != nil {
			s.reject(c, ip, "tls_handshake_failed", err)
			return
		}
		client, secure = tc, true
		pkt, err = ReadFirstPacket(tc)
	case tpktVersion:
		if !s.opts.AllowPlain {
			s.reject(c, ip, "plain_rdp_disabled", errors.New("没有外层 TLS 的普通 RDP 连接已关闭（proxy.allow_plain_rdp）"))
			return
		}
		pkt, err = ReadFirstPacket(io.MultiReader(bytes.NewReader(first), c))
	default:
		err = ErrBadPacket
	}
	if err != nil {
		s.reject(c, ip, "bad_packet", err)
		return
	}
	c.SetDeadline(time.Time{}) // 之后的拨号、等待 Windows 答复各有超时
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
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess := &session{
		info: SessionInfo{
			ID: ids.New(), UserID: target.UserID, Username: target.Username,
			ServerID: target.ServerID, ServerName: target.ServerName, ClientIP: ip,
			Target: target.Address, TLS: secure, ClientSession: target.ClientSession, UserGen: target.UserGen,
		},
		client: c, cancel: cancel,
	}
	s.mu.Lock()
	if s.shutting.Load() {
		s.mu.Unlock()
		s.reject(c, ip, "shutting_down", nil)
		return
	}
	s.pending[c] = sess
	s.mu.Unlock()
	// A takeover between Authorize and publication might have missed this socket.
	if s.opts.CheckSession != nil {
		if err := s.opts.CheckSession(sess.info); err != nil {
			s.reject(c, ip, "authorization_changed", err)
			return
		}
	}
	d := net.Dialer{Timeout: s.opts.DialTimeout, KeepAlive: 30 * time.Second}
	dialStart := time.Now()
	up, err := d.DialContext(ctx, "tcp", target.Address)
	dialMs := time.Since(dialStart).Milliseconds()
	if err != nil {
		s.log.Warn("连接 Windows 失败", "server", target.ServerName, "address", target.Address, "windows_dial_ms", dialMs, "err", err)
		s.reject(c, ip, "dial_failed", err)
		return
	}
	defer up.Close()
	sess.transportMu.Lock()
	if sess.closed {
		sess.transportMu.Unlock()
		return
	}
	sess.upstream = up
	sess.transportMu.Unlock()
	stopUpstream := context.AfterFunc(ctx, func() { up.Close() })
	defer stopUpstream()
	negotiationStart := time.Now()
	if _, err := up.Write(pkt); err != nil {
		up.Close()
		s.reject(c, ip, "upstream_write_failed", err)
		return
	}
	var negotiationMs int64
	var confirm []byte
	if s.opts.RequireNLA {
		// 先看 Windows 选了哪种安全协议：没有 NLA 时，密码会在没有和 Windows 公钥绑定的情况下发出，直接断开。
		up.SetReadDeadline(time.Now().Add(s.opts.FirstPacketTimeout))
		confirm, err = ReadTPKT(up)
		negotiationMs = time.Since(negotiationStart).Milliseconds()
		var neg Negotiation
		if err == nil {
			neg, err = ParseConnectionConfirm(confirm)
		}
		up.SetReadDeadline(time.Time{})
		if err != nil {
			up.Close()
			s.reject(c, ip, "bad_confirm", err)
			return
		}
		if neg.Failed {
			// 协商失败时 Windows 会自己断开，把原因转给客户端显示。
			client.Write(confirm)
			up.Close()
			s.reject(c, ip, "negotiation_failed", errors.New(neg.String()))
			return
		}
		if !neg.NLA() {
			up.Close()
			s.log.Warn("Windows 没有使用网络级身份验证（NLA），已断开", "server", target.ServerName,
				"address", target.Address, "negotiation", neg.String())
			s.reject(c, ip, "nla_required", errors.New(neg.String()))
			return
		}
		if _, err := client.Write(confirm); err != nil {
			up.Close()
			s.reject(c, ip, "client_write_failed", err)
			return
		}
	}
	s.mu.Lock()
	delete(s.pending, c)
	if s.shutting.Load() || ctx.Err() != nil {
		// 在锁内再检查一次，保证 Shutdown 开始等待之后不会再有新会话加入。
		s.mu.Unlock()
		up.Close()
		s.reject(c, ip, "shutting_down", nil)
		return
	}
	sess.info.Start = time.Now()
	s.sessions[sess.info.ID] = sess
	s.sessWG.Add(1)
	s.mu.Unlock()
	defer s.sessWG.Done()

	logger := s.log.With("windows_dial_ms", dialMs)
	if s.opts.RequireNLA {
		logger = logger.With("windows_negotiation_ms", negotiationMs)
	}
	logger.Info("会话开始", "session", sess.info.ID, "user", target.Username, "server", target.ServerName, "client", ip, "tls", secure)
	if s.opts.OnSessionStart != nil {
		if err := s.opts.OnSessionStart(sess.info); err != nil {
			s.opts.Metrics.Failure("proxy_authorization_changed")
			s.log.Info("会话建立期间授权已变化", "session", sess.info.ID, "err", err)
			sess.close("authorization_changed")
		}
	}

	upBytes := make(chan int64, 1)
	go func() {
		n, _ := io.Copy(countedWriter{up, &s.opts.Metrics.clientToWindows}, client) // 客户端 → Windows
		sess.close("client_closed")
		upBytes <- n
	}()
	down, _ := io.Copy(countedWriter{client, &s.opts.Metrics.windowsToClient}, up) // Windows → 客户端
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
		BytesDown:  down + int64(len(confirm)),
		EndReason:  reason,
		TLS:        secure,
	}
	s.log.Info("会话结束", "session", rec.ID, "user", rec.Username, "server", rec.ServerName,
		"duration", rec.Duration().Round(time.Second).String(), "reason", rec.EndReason)
	if s.opts.OnSessionEnd != nil {
		s.opts.OnSessionEnd(rec)
	}
}

// prefixConn 先返回已经读出的字节，再从底层连接读取。
type prefixConn struct {
	net.Conn
	prefix []byte
}

func (p *prefixConn) Read(b []byte) (int, error) {
	if len(p.prefix) > 0 {
		n := copy(b, p.prefix)
		p.prefix = p.prefix[n:]
		return n, nil
	}
	return p.Conn.Read(b)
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

func (s *Server) closeSuperseded(epochs map[string]uint64) {
	s.mu.Lock()
	var stale []*session
	collect := func(ss *session) {
		if ss != nil && ss.info.ClientSession != 0 && ss.info.ClientSession < epochs[ss.info.UserID] {
			stale = append(stale, ss)
		}
	}
	for _, ss := range s.sessions {
		collect(ss)
	}
	for _, ss := range s.pending {
		collect(ss)
	}
	s.mu.Unlock()
	for _, ss := range stale {
		ss.close("session_replaced")
	}
}

func (s *Server) reconcileSuperseded() {
	if s.opts.SessionEpochs == nil {
		return
	}
	s.mu.Lock()
	active := len(s.sessions) + len(s.pending)
	s.mu.Unlock()
	if active == 0 {
		return
	}
	epochs, err := s.opts.SessionEpochs()
	if err != nil {
		s.log.Warn("核对客户端会话失败", "err", err)
		return
	}
	s.closeSuperseded(epochs)
}

// Shutdown 停止接受新连接，并等待现有会话自然结束；ctx 到期后强制断开剩余会话。
func (s *Server) Shutdown(ctx context.Context) error {
	s.shutting.Store(true)
	s.mu.Lock()
	for _, ln := range s.listeners {
		ln.Close()
	}
	// 还在握手阶段的连接直接关闭
	for c, ss := range s.pending {
		if ss != nil {
			ss.close("shutdown")
		} else {
			c.Close()
		}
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
