package proxy

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/asn1"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"time"
)

// ProbeResult 是 Gate 主动连一次 Windows 得到的结果。
type ProbeResult struct {
	Negotiation Negotiation
	// Fingerprint 是 Windows 远程桌面证书公钥的 SHA-256（小写十六进制），没有做 TLS 握手时为空。
	Fingerprint string
	// Subject 是证书主题，便于管理员核对。
	Subject  string
	NotAfter time.Time
}

// ErrUnreachable 表示连不上 Windows（地址错误、关机、防火墙、远程桌面没有开启等）。
var ErrUnreachable = errors.New("连不上 Windows")

// Probe 连接 Windows 的远程桌面端口，发送连接请求（请求 TLS + NLA），读取协商结果；
// withTLS 为 true 且服务器选用了 TLS 时，再做一次 TLS 握手取证书公钥，然后断开。
// 这个过程不涉及登录，不会在 Windows 上创建会话。
func Probe(ctx context.Context, addr string, timeout time.Duration, withTLS bool) (*ProbeResult, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	d := net.Dialer{Timeout: timeout}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer c.Close()
	deadline := time.Now().Add(2 * timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	c.SetDeadline(deadline)

	if _, err := c.Write(BuildConnectionRequest("", true)); err != nil {
		return nil, fmt.Errorf("%w: 发送连接请求失败: %v", ErrUnreachable, err)
	}
	pkt, err := ReadTPKT(c)
	if err != nil {
		return nil, fmt.Errorf("%w: 读取远程桌面答复失败（对方可能不是远程桌面服务）: %v", ErrUnreachable, err)
	}
	neg, err := ParseConnectionConfirm(pkt)
	if err != nil {
		return nil, err
	}
	res := &ProbeResult{Negotiation: neg}
	if !withTLS || !neg.TLS() {
		return res, nil
	}

	tc := tls.Client(c, &tls.Config{
		// 不按证书链校验：Windows 远程桌面一般用自签名证书，这里只取公钥做指纹比对。
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS10,
	})
	if err := tc.HandshakeContext(ctx); err != nil {
		return nil, fmt.Errorf("和 Windows 进行 TLS 握手失败: %w", err)
	}
	defer tc.Close()
	certs := tc.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return nil, errors.New("Windows 没有提供证书")
	}
	fp, err := PublicKeyFingerprint(certs[0])
	if err != nil {
		return nil, err
	}
	res.Fingerprint = fp
	res.Subject = certs[0].Subject.String()
	res.NotAfter = certs[0].NotAfter
	return res, nil
}

// PublicKeyFingerprint 计算证书公钥（SubjectPublicKeyInfo 里的 subjectPublicKey，也就是 CredSSP 绑定的那段）
// 的 SHA-256。Windows 自签名证书到期自动续期时通常沿用原来的密钥，所以用公钥而不是整张证书做指纹。
//
// 在 Windows 上可以用 PowerShell 算出同样的值：
//
//	[BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash($cert.PublicKey.EncodedKeyValue.RawData))
func PublicKeyFingerprint(cert *x509.Certificate) (string, error) {
	var spki struct {
		Algorithm asn1.RawValue
		PublicKey asn1.BitString
	}
	if _, err := asn1.Unmarshal(cert.RawSubjectPublicKeyInfo, &spki); err != nil {
		return "", fmt.Errorf("解析证书公钥失败: %w", err)
	}
	sum := sha256.Sum256(spki.PublicKey.Bytes)
	return hex.EncodeToString(sum[:]), nil
}
