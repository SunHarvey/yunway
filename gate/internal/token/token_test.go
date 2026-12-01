package token

import (
	"errors"
	"testing"
	"time"

	"yunway/gate/internal/ids"
)

func newSigner() *Signer {
	return NewSigner([]byte("conn-key-0123456789abcdef0123456"), []byte("access-key-0123456789abcdef01234"), []byte("csrf"))
}

func TestConnToken(t *testing.T) {
	s := newSigner()
	now := time.Unix(1_800_000_000, 0)
	uid, sid := ids.New(), ids.New()
	tok, _, err := s.IssueConn(uid, sid, "203.0.113.7", time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(tok) > 100 {
		t.Fatalf("令牌太长: %d", len(tok))
	}
	c, err := s.ParseConn(tok, "203.0.113.7", true, now.Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if c.UserID != uid || c.ServerID != sid || !c.IPBound {
		t.Fatalf("内容不一致: %+v", c)
	}
	if _, err := s.ParseConn(tok, "198.51.100.1", true, now); !errors.Is(err, ErrIP) {
		t.Fatalf("IP 不同应报错, err=%v", err)
	}
	if _, err := s.ParseConn(tok, "198.51.100.1", false, now); err != nil {
		t.Fatalf("关闭 IP 校验时应通过, err=%v", err)
	}
	if _, err := s.ParseConn(tok, "203.0.113.7", true, now.Add(time.Minute)); !errors.Is(err, ErrExpired) {
		t.Fatalf("过期应报错, err=%v", err)
	}
	// 篡改
	b := []byte(tok)
	b[10] ^= 1
	if _, err := s.ParseConn(string(b), "203.0.113.7", true, now); err == nil {
		t.Fatal("篡改后的令牌应被拒绝")
	}
	// 其他密钥签发的令牌
	other := NewSigner([]byte("another-conn-key-0123456789abcde"), nil, nil)
	tok2, _, _ := other.IssueConn(uid, sid, "", time.Minute, now)
	if _, err := s.ParseConn(tok2, "", true, now); !errors.Is(err, ErrSignature) {
		t.Fatalf("其他密钥签发的令牌应签名无效, err=%v", err)
	}
}

func TestAccessToken(t *testing.T) {
	s := newSigner()
	now := time.Now()
	uid := ids.New()
	tok, claims, err := s.IssueAccess(KindClient, uid, 7, time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.ParseAccess(tok, KindClient, now)
	if err != nil || c.UserID != uid || c.Gen != 7 {
		t.Fatalf("解析失败: %+v %v", c, err)
	}
	if _, err := s.ParseAccess(tok, KindAdmin, now); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("类别不同应报错, err=%v", err)
	}
	if s.CSRF(claims) != s.CSRF(c) {
		t.Fatal("同一令牌的 CSRF 值应一致")
	}
}

func TestOnceGuard(t *testing.T) {
	g := NewOnceGuard()
	now := time.Now()
	n := [8]byte{1, 2, 3}
	if !g.Use(n, now.Add(time.Minute), now) {
		t.Fatal("第一次应成功")
	}
	if g.Use(n, now.Add(time.Minute), now) {
		t.Fatal("第二次应失败")
	}
}
