package proxy

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// CertSource 管理代理端口外层 TLS 用的证书。
//
// 云栈客户端不按证书链校验这张证书，而是比对 HTTPS 接口（领连接令牌时）返回的 SHA-256 指纹，
// 所以自签名证书就够用。文件被替换（例如续期）后，下一次握手或领令牌时自动重新加载。
type CertSource struct {
	certFile, keyFile string
	// autoHost 不为空表示文件不存在时自动生成自签名证书（证书和私钥写在同一个文件里）。
	autoHost string

	mu      sync.Mutex
	cert    *tls.Certificate
	fp      string
	modCert time.Time
	modKey  time.Time
	sizes   [2]int64
}

// NewCertSource 创建证书来源。autoHost 不为空时，certFile 不存在会自动生成（certFile 应等于 keyFile）。
func NewCertSource(certFile, keyFile, autoHost string) *CertSource {
	return &CertSource{certFile: certFile, keyFile: keyFile, autoHost: autoHost}
}

// Files 返回证书和私钥的路径。
func (s *CertSource) Files() (string, string) { return s.certFile, s.keyFile }

// Get 返回当前证书及其指纹（证书 DER 的 SHA-256，小写十六进制）。
func (s *CertSource) Get() (*tls.Certificate, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ci, err := os.Stat(s.certFile)
	if errors.Is(err, os.ErrNotExist) && s.autoHost != "" {
		if err := generateSelfSigned(s.certFile, s.autoHost); err != nil {
			return nil, "", fmt.Errorf("生成代理证书失败: %w", err)
		}
		ci, err = os.Stat(s.certFile)
	}
	if err != nil {
		return nil, "", fmt.Errorf("读取代理证书失败: %w", err)
	}
	ki, err := os.Stat(s.keyFile)
	if err != nil {
		return nil, "", fmt.Errorf("读取代理证书私钥失败: %w", err)
	}
	if s.cert != nil && ci.ModTime().Equal(s.modCert) && ki.ModTime().Equal(s.modKey) &&
		ci.Size() == s.sizes[0] && ki.Size() == s.sizes[1] {
		return s.cert, s.fp, nil
	}
	cert, err := tls.LoadX509KeyPair(s.certFile, s.keyFile)
	if err != nil {
		if s.cert != nil {
			// 续期时证书和私钥可能先后写入，短时间内不匹配；继续用旧证书，下次再试。
			return s.cert, s.fp, nil
		}
		return nil, "", fmt.Errorf("加载代理证书失败: %w", err)
	}
	sum := sha256.Sum256(cert.Certificate[0])
	s.cert, s.fp = &cert, hex.EncodeToString(sum[:])
	s.modCert, s.modKey = ci.ModTime(), ki.ModTime()
	s.sizes = [2]int64{ci.Size(), ki.Size()}
	return s.cert, s.fp, nil
}

// Fingerprint 返回当前证书的指纹。
func (s *CertSource) Fingerprint() (string, error) {
	_, fp, err := s.Get()
	return fp, err
}

// TLSConfig 返回代理端口使用的 TLS 配置。
func (s *CertSource) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			c, _, err := s.Get()
			return c, err
		},
	}
}

// generateSelfSigned 生成 ECDSA P-256 自签名证书，证书和私钥写进同一个 PEM 文件（权限 600）。
// 先写临时文件再改名，避免其他进程读到写了一半的文件。
func generateSelfSigned(path, host string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: host, Organization: []string{"Yunway Gate"}},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(20, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{host},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	kb, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	data = append(data, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb})...)

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".proxy-tls-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// 用硬链接而不是改名：如果另一个进程刚好也生成了，保留先写好的那份。
	if err := os.Link(tmp, path); err != nil && !errors.Is(err, os.ErrExist) {
		return os.Rename(tmp, path)
	}
	return nil
}
