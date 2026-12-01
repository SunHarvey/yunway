package totp

import (
	"encoding/base32"
	"testing"
	"time"
)

// RFC 6238 附录 B 的 SHA1 测试向量（取后 6 位）。
func TestRFC6238(t *testing.T) {
	secret := base32.StdEncoding.EncodeToString([]byte("12345678901234567890"))
	cases := map[int64]string{
		59:          "287082",
		1111111109:  "081804",
		1111111111:  "050471",
		1234567890:  "005924",
		2000000000:  "279037",
		20000000000: "353130",
	}
	for ts, want := range cases {
		got, err := Code(secret, time.Unix(ts, 0))
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("t=%d: got %s want %s", ts, got, want)
		}
	}
}

func TestVerifySkew(t *testing.T) {
	s := NewSecret()
	now := time.Now()
	code, _ := Code(s, now.Add(-30*time.Second))
	if _, ok := Verify(s, code, now, 1); !ok {
		t.Fatal("前一个时间窗口的验证码应通过")
	}
	if _, ok := Verify(s, code, now.Add(2*time.Minute), 1); ok {
		t.Fatal("过期太久的验证码应失败")
	}
}
