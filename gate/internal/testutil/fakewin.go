package testutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"io"
	"math/big"
	"net"
	"sync"
	"testing"
	"time"

	"yunway/gate/internal/proxy"
)

// FakeWindows 模拟一台 Windows 远程桌面服务：
// 收到连接请求后回复协商结果（默认选用 NLA），然后用自己的证书做 TLS 握手，握手后把收到的数据原样回显。
type FakeWindows struct {
	Addr string
	// FirstPackets 收到的连接请求（第一个包）。
	FirstPackets chan []byte

	mu       sync.Mutex
	selected uint32
	failure  bool
	hasNeg   bool
	cert     tls.Certificate
	fp       string
}

// NewFakeWindows 在 127.0.0.1 的随机端口上启动一个模拟 Windows，测试结束时自动关闭。
func NewFakeWindows(t testing.TB) *FakeWindows {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	f := &FakeWindows{
		Addr:         ln.Addr().String(),
		FirstPackets: make(chan []byte, 20),
		selected:     proxy.ProtocolHybrid,
		hasNeg:       true,
	}
	f.RotateCert(t)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

// SetNegotiation 设置回复的协商结果：hasNeg 为 false 表示只支持标准 RDP 安全层；failure 为 true 时 value 是失败代码。
func (f *FakeWindows) SetNegotiation(hasNeg, failure bool, value uint32) {
	f.mu.Lock()
	f.hasNeg, f.failure, f.selected = hasNeg, failure, value
	f.mu.Unlock()
}

// RotateCert 换一张新证书（新密钥），模拟服务器重装或被冒充。
func (f *FakeWindows) RotateCert(t testing.TB) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "FAKE-WIN"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(180 * 24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	fp, err := proxy.PublicKeyFingerprint(leaf)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.cert = tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
	f.fp = fp
	f.mu.Unlock()
}

// Fingerprint 返回当前证书公钥的指纹。
func (f *FakeWindows) Fingerprint() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fp
}

func (f *FakeWindows) serve(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	pkt, err := proxy.ReadFirstPacket(c)
	if err != nil {
		return
	}
	select {
	case f.FirstPackets <- pkt:
	default:
	}
	f.mu.Lock()
	hasNeg, failure, sel, cert := f.hasNeg, f.failure, f.selected, f.cert
	f.mu.Unlock()
	if _, err := c.Write(proxy.BuildConnectionConfirm(hasNeg, failure, sel)); err != nil {
		return
	}
	if failure {
		return
	}
	var rw io.ReadWriter = c
	if hasNeg && sel != proxy.ProtocolRDP {
		tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{cert}})
		if err := tc.Handshake(); err != nil {
			return
		}
		rw = tc
	}
	c.SetDeadline(time.Time{})
	io.Copy(rw, rw)
}

// DialRDP 模拟云栈客户端经代理连接：outerTLS 为 true 时先和代理做 TLS 握手，并要求证书指纹等于 proxyFP；
// 然后发送带令牌的连接请求、读取 Windows 的协商结果，服务器选用 TLS 时再和 Windows 做一次 TLS 握手。
// 返回的连接可以直接收发"远程桌面数据"（模拟 Windows 会原样回显）。
func DialRDP(addr, proxyFP, tok string, outerTLS bool) (net.Conn, proxy.Negotiation, error) {
	var neg proxy.Negotiation
	raw, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return nil, neg, err
	}
	raw.SetDeadline(time.Now().Add(5 * time.Second))
	var c net.Conn = raw
	if outerTLS {
		tc := tls.Client(raw, &tls.Config{
			ServerName:         "gate.test",
			InsecureSkipVerify: true,
			VerifyConnection: func(cs tls.ConnectionState) error {
				if got := ProxyCertSHA256(cs); got != proxyFP {
					return &FingerprintError{Got: got, Want: proxyFP}
				}
				return nil
			},
		})
		if err := tc.Handshake(); err != nil {
			raw.Close()
			return nil, neg, err
		}
		c = tc
	}
	if _, err := c.Write(proxy.BuildConnectionRequest(tok, true)); err != nil {
		c.Close()
		return nil, neg, err
	}
	cc, err := proxy.ReadTPKT(c)
	if err != nil {
		c.Close()
		return nil, neg, err
	}
	if neg, err = proxy.ParseConnectionConfirm(cc); err != nil {
		c.Close()
		return nil, neg, err
	}
	if !neg.TLS() {
		raw.SetDeadline(time.Time{})
		return c, neg, nil
	}
	inner := tls.Client(c, &tls.Config{InsecureSkipVerify: true})
	if err := inner.Handshake(); err != nil {
		c.Close()
		return nil, neg, err
	}
	raw.SetDeadline(time.Time{})
	return inner, neg, nil
}

// ProxyCertSHA256 计算对方证书 DER 的 SHA-256（和客户端校验代理证书的算法一致）。
func ProxyCertSHA256(cs tls.ConnectionState) string {
	if len(cs.PeerCertificates) == 0 {
		return ""
	}
	sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
	return hex.EncodeToString(sum[:])
}

// FingerprintError 表示代理证书指纹不符。
type FingerprintError struct{ Got, Want string }

func (e *FingerprintError) Error() string {
	return "代理证书指纹不符: " + e.Got + " != " + e.Want
}
