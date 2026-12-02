package proxy

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"math/big"
	"testing"
	"time"
)

func TestExtractToken(t *testing.T) {
	tok := "yw1.AbCdEf-_0123456789"
	cases := []struct {
		name    string
		routing string
		neg     bool
		want    string
		wantErr error
	}{
		{"令牌加协商", tok, true, tok, nil},
		{"只有令牌", tok, false, tok, nil},
		{"控件补的尾部空格", tok + " ", true, tok, nil},
		{"带前缀", "tsv://" + tok, true, tok, nil},
		{"mstshash cookie", "Cookie: mstshash=admin", true, "", ErrNoToken},
		{"没有路由行", "", true, "", ErrNoToken},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pkt := BuildConnectionRequest(c.routing, c.neg)
			got, err := ReadFirstPacket(bytes.NewReader(pkt))
			if err != nil {
				t.Fatalf("ReadFirstPacket: %v", err)
			}
			if !bytes.Equal(got, pkt) {
				t.Fatalf("包内容不一致")
			}
			tk, err := ExtractToken(got)
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("err = %v, want %v", err, c.wantErr)
			}
			if tk != c.want {
				t.Fatalf("token = %q, want %q", tk, c.want)
			}
		})
	}
}

func TestReadFirstPacketRejectsGarbage(t *testing.T) {
	inputs := [][]byte{
		[]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"),
		{0x03, 0x00, 0x00, 0x05, 0x00},       // 太短
		{0x03, 0x00, 0x10, 0x00, 0, 0, 0, 0}, // 太长
	}
	for i, in := range inputs {
		if _, err := ReadFirstPacket(bytes.NewReader(in)); err == nil {
			t.Fatalf("输入 %d 应该被拒绝", i)
		}
	}
	// CR 代码不对
	pkt := BuildConnectionRequest("yw1.x", true)
	pkt[5] = 0xD0
	if _, err := ReadFirstPacket(bytes.NewReader(pkt)); !errors.Is(err, ErrBadPacket) {
		t.Fatalf("CR 代码错误应该被拒绝, err=%v", err)
	}
}

func TestRealWorldPacket(t *testing.T) {
	// mstsc 不带 loadbalanceinfo 时的典型首包：Cookie: mstshash=... + RDP_NEG_REQ
	pkt := []byte{0x03, 0x00, 0x00, 0x2b, 0x26, 0xe0, 0x00, 0x00, 0x00, 0x00, 0x00}
	pkt = append(pkt, []byte("Cookie: mstshash=hello\r\n")...)
	pkt = append(pkt, 0x01, 0x00, 0x08, 0x00, 0x0b, 0x00, 0x00, 0x00)
	if len(pkt) != 0x2b {
		t.Fatalf("测试数据长度 %d", len(pkt))
	}
	got, err := ReadFirstPacket(bytes.NewReader(pkt))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ExtractToken(got); !errors.Is(err, ErrNoToken) {
		t.Fatalf("应识别为没有令牌, err=%v", err)
	}
}

func TestParseConnectionConfirm(t *testing.T) {
	cases := []struct {
		name            string
		hasNeg, failure bool
		value           uint32
		nla, tls        bool
	}{
		{"NLA", true, false, ProtocolHybrid, true, true},
		{"NLA_EX", true, false, ProtocolHybridEx, true, true},
		{"仅 TLS", true, false, ProtocolSSL, false, true},
		{"标准 RDP 安全层", false, false, 0, false, false},
		{"协商失败", true, true, 2, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pkt := BuildConnectionConfirm(c.hasNeg, c.failure, c.value)
			got, err := ReadTPKT(bytes.NewReader(pkt))
			if err != nil {
				t.Fatal(err)
			}
			n, err := ParseConnectionConfirm(got)
			if err != nil {
				t.Fatal(err)
			}
			if n.NLA() != c.nla || n.TLS() != c.tls || n.Failed != c.failure {
				t.Fatalf("解析结果不对: %+v", n)
			}
			if c.failure && n.FailureCode != c.value {
				t.Fatalf("失败代码 = %d", n.FailureCode)
			}
			if n.String() == "" {
				t.Fatal("描述不应为空")
			}
		})
	}
	// 连接请求不是 Connection Confirm
	if _, err := ParseConnectionConfirm(BuildConnectionRequest("", true)); err == nil {
		t.Fatal("连接请求不应被当作 Connection Confirm")
	}
}

// 指纹算法要和 Windows 上 PowerShell 用 $cert.PublicKey.EncodedKeyValue.RawData 算出来的一致：
// 对 RSA 证书来说就是 PKCS#1 RSAPublicKey 的 SHA-256。
func TestPublicKeyFingerprintMatchesWindows(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "WIN"},
		NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	got, err := PublicKeyFingerprint(cert)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(x509.MarshalPKCS1PublicKey(&key.PublicKey))
	if want := hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("指纹 = %s, want %s", got, want)
	}
}
