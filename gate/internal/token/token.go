// Package token 负责签发和校验云栈使用的两种签名令牌：
//
//   - 连接令牌（yw1.）：客户端连接代理时放在 RDP 的 loadbalanceinfo 里，一次性、短有效期。
//   - 访问令牌（ywa1.）：客户端/控制台登录后使用，有效期较长。
//
// 两种令牌都由主密钥派生的 HMAC 密钥签名，服务端不需要保存它们，
// 因此命令行工具也能签发令牌，多个 Gate 进程也能互相验证。
package token

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"time"

	"yunway/gate/internal/ids"
)

const (
	ConnPrefix   = "yw1."
	AccessPrefix = "ywa1."

	macLen = 16

	// 连接令牌：版本(1) 标志(1) 过期时间(4) 用户ID(8) 服务器ID(8) IP 标签(4) 随机数(8) = 34 字节 + MAC 16 字节
	connVersion  = 1
	connBodyLen  = 34
	flagIPBound  = 1 << 0
	accessBodyLn = 1 + 1 + 4 + 8 + 4 + 8 // 版本 类别 过期 用户ID 代次 随机数
)

// 访问令牌的类别。
const (
	KindClient byte = 1
	KindAdmin  byte = 2
)

var (
	ErrMalformed = errors.New("令牌格式错误")
	ErrSignature = errors.New("令牌签名无效")
	ErrExpired   = errors.New("令牌已过期")
	ErrWrongKind = errors.New("令牌类型不对")
	ErrIP        = errors.New("令牌与客户端 IP 不匹配")
	ErrReplayed  = errors.New("令牌已被使用")
)

var b64 = base64.RawURLEncoding

// Signer 用于签发和校验令牌。
type Signer struct {
	connKey   []byte
	accessKey []byte
	csrfKey   []byte
}

// NewSigner 用三个子密钥创建 Signer（由 secret.Keyring.SubKey 派生）。
func NewSigner(connKey, accessKey, csrfKey []byte) *Signer {
	return &Signer{connKey: connKey, accessKey: accessKey, csrfKey: csrfKey}
}

func mac(key, body []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(body)
	return m.Sum(nil)[:macLen]
}

func randomNonce() [8]byte {
	var n [8]byte
	if _, err := rand.Read(n[:]); err != nil {
		panic(err)
	}
	return n
}

// IPTag 计算客户端 IP 的 4 字节标签（只用于比对，不可逆）。
func IPTag(ip string) [4]byte {
	if p := net.ParseIP(strings.TrimSpace(ip)); p != nil {
		if v4 := p.To4(); v4 != nil {
			ip = v4.String()
		} else {
			ip = p.String()
		}
	}
	sum := sha256.Sum256([]byte("yunway-ip:" + ip))
	var t [4]byte
	copy(t[:], sum[:4])
	return t
}

// ConnClaims 是连接令牌里的内容。
type ConnClaims struct {
	UserID   string
	ServerID string
	Expiry   time.Time
	IPBound  bool
	IPTag    [4]byte
	Nonce    [8]byte
	Session  uint64 // zero for privileged CLI tickets
	Gen      uint32
}

// IssueConn 签发连接令牌。clientIP 为空表示不绑定 IP（命令行测试用）。
func (s *Signer) IssueConn(userID, serverID, clientIP string, ttl time.Duration, now time.Time) (string, ConnClaims, error) {
	return s.IssueSessionConn(userID, serverID, clientIP, 0, 0, ttl, now)
}

func (s *Signer) IssueSessionConn(userID, serverID, clientIP string, session uint64, gen uint32, ttl time.Duration, now time.Time) (string, ConnClaims, error) {
	uid, ok1 := ids.ToBytes(userID)
	sid, ok2 := ids.ToBytes(serverID)
	if !ok1 || !ok2 {
		return "", ConnClaims{}, errors.New("用户或服务器 ID 格式错误")
	}
	c := ConnClaims{
		UserID:   userID,
		ServerID: serverID,
		Expiry:   now.Add(ttl).Truncate(time.Second),
		Nonce:    randomNonce(),
		Session:  session,
		Gen:      gen,
	}
	body := make([]byte, connBodyLen)
	body[0] = connVersion
	if clientIP != "" {
		c.IPBound = true
		c.IPTag = IPTag(clientIP)
		body[1] |= flagIPBound
	}
	binary.BigEndian.PutUint32(body[2:6], uint32(c.Expiry.Unix()))
	copy(body[6:14], uid[:])
	copy(body[14:22], sid[:])
	copy(body[22:26], c.IPTag[:])
	copy(body[26:34], c.Nonce[:])
	if session != 0 {
		body[0] = 2
		body = binary.BigEndian.AppendUint64(body, session)
		body = binary.BigEndian.AppendUint32(body, gen)
	}
	full := append(body, mac(s.connKey, body)...)
	return ConnPrefix + b64.EncodeToString(full), c, nil
}

// ParseConn 校验连接令牌的签名和有效期，并在绑定了 IP 时校验客户端 IP。
// 一次性使用由调用方在共享连接状态中原子记录。
func (s *Signer) ParseConn(tok, clientIP string, checkIP bool, now time.Time) (ConnClaims, error) {
	var c ConnClaims
	if !strings.HasPrefix(tok, ConnPrefix) {
		return c, ErrMalformed
	}
	raw, err := b64.DecodeString(strings.TrimPrefix(tok, ConnPrefix))
	if err != nil || len(raw) < connBodyLen+macLen {
		return c, ErrMalformed
	}
	body, sig := raw[:len(raw)-macLen], raw[len(raw)-macLen:]
	if !((body[0] == connVersion && len(body) == connBodyLen) || (body[0] == 2 && len(body) == connBodyLen+12)) {
		return c, ErrMalformed
	}
	if !hmac.Equal(sig, mac(s.connKey, body)) {
		return c, ErrSignature
	}
	var uid, sid [8]byte
	copy(uid[:], body[6:14])
	copy(sid[:], body[14:22])
	c.UserID = ids.FromBytes(uid)
	c.ServerID = ids.FromBytes(sid)
	c.Expiry = time.Unix(int64(binary.BigEndian.Uint32(body[2:6])), 0)
	c.IPBound = body[1]&flagIPBound != 0
	copy(c.IPTag[:], body[22:26])
	copy(c.Nonce[:], body[26:34])
	if body[0] == 2 {
		c.Session = binary.BigEndian.Uint64(body[34:42])
		c.Gen = binary.BigEndian.Uint32(body[42:46])
		if c.Session == 0 {
			return c, ErrMalformed
		}
	}
	if !now.Before(c.Expiry) {
		return c, ErrExpired
	}
	if checkIP && c.IPBound && IPTag(clientIP) != c.IPTag {
		return c, ErrIP
	}
	return c, nil
}

// AccessClaims 是访问令牌里的内容。
type AccessClaims struct {
	Kind   byte
	UserID string
	// Gen 是用户的令牌代次。用户改密码、被禁用或管理员"强制下线"时代次加一，旧令牌全部失效。
	Gen     uint32
	Expiry  time.Time
	Nonce   [8]byte
	Session uint64 // signed client session identifier; zero for legacy/admin bearers
}

// IssueAccess 签发访问令牌。
func (s *Signer) IssueAccess(kind byte, userID string, gen uint32, ttl time.Duration, now time.Time) (string, AccessClaims, error) {
	return s.issueAccess(kind, userID, gen, 0, ttl, now)
}

func (s *Signer) IssueClientAccess(userID string, gen uint32, session uint64, ttl time.Duration, now time.Time) (string, AccessClaims, error) {
	return s.issueAccess(KindClient, userID, gen, session, ttl, now)
}

func (s *Signer) issueAccess(kind byte, userID string, gen uint32, session uint64, ttl time.Duration, now time.Time) (string, AccessClaims, error) {
	uid, ok := ids.ToBytes(userID)
	if !ok {
		return "", AccessClaims{}, errors.New("用户 ID 格式错误")
	}
	c := AccessClaims{Kind: kind, UserID: userID, Gen: gen, Expiry: now.Add(ttl).Truncate(time.Second), Nonce: randomNonce(), Session: session}
	body := make([]byte, accessBodyLn)
	body[0] = 1
	body[1] = kind
	binary.BigEndian.PutUint32(body[2:6], uint32(c.Expiry.Unix()))
	copy(body[6:14], uid[:])
	binary.BigEndian.PutUint32(body[14:18], gen)
	copy(body[18:26], c.Nonce[:])
	if session != 0 {
		body[0] = 2
		body = binary.BigEndian.AppendUint64(body, session)
	}
	full := append(body, mac(s.accessKey, body)...)
	return AccessPrefix + b64.EncodeToString(full), c, nil
}

// ParseAccess 校验访问令牌的签名、类别和有效期。代次由调用方与用户记录比对。
func (s *Signer) ParseAccess(tok string, kind byte, now time.Time) (AccessClaims, error) {
	var c AccessClaims
	if !strings.HasPrefix(tok, AccessPrefix) {
		return c, ErrMalformed
	}
	raw, err := b64.DecodeString(strings.TrimPrefix(tok, AccessPrefix))
	if err != nil || len(raw) < accessBodyLn+macLen {
		return c, ErrMalformed
	}
	body, sig := raw[:len(raw)-macLen], raw[len(raw)-macLen:]
	if !((body[0] == 1 && len(body) == accessBodyLn) || (body[0] == 2 && len(body) == accessBodyLn+8 && body[1] == KindClient)) {
		return c, ErrMalformed
	}
	if !hmac.Equal(sig, mac(s.accessKey, body)) {
		return c, ErrSignature
	}
	c.Kind = body[1]
	if c.Kind != kind {
		return c, ErrWrongKind
	}
	c.Expiry = time.Unix(int64(binary.BigEndian.Uint32(body[2:6])), 0)
	var uid [8]byte
	copy(uid[:], body[6:14])
	c.UserID = ids.FromBytes(uid)
	c.Gen = binary.BigEndian.Uint32(body[14:18])
	copy(c.Nonce[:], body[18:26])
	if body[0] == 2 {
		c.Session = binary.BigEndian.Uint64(body[26:34])
		if c.Session == 0 {
			return c, ErrMalformed
		}
	}
	// ErrExpired still returns authenticated claims. Reauth checks the current session separately.
	if !now.Before(c.Expiry) {
		return c, ErrExpired
	}
	return c, nil
}

// CSRF 由访问令牌的随机数派生控制台表单使用的 CSRF 值。
func (s *Signer) CSRF(c AccessClaims) string {
	m := hmac.New(sha256.New, s.csrfKey)
	m.Write(c.Nonce[:])
	m.Write([]byte(c.UserID))
	return b64.EncodeToString(m.Sum(nil)[:18])
}
