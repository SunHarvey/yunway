// Package password 负责云栈登录密码的哈希与校验（PBKDF2-HMAC-SHA256）。
package password

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// Iterations 是 PBKDF2 迭代次数（OWASP 建议 SHA-256 不低于 600000）。测试里会临时调低。
var Iterations = 600_000

const (
	scheme  = "pbkdf2-sha256"
	saltLen = 16
	keyLen  = 32
)

// Hash 计算密码哈希，格式：pbkdf2-sha256$迭代次数$盐$哈希。
func Hash(pw string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk, err := pbkdf2.Key(sha256.New, pw, salt, Iterations, keyLen)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("%s$%d$%s$%s", scheme, Iterations, enc.EncodeToString(salt), enc.EncodeToString(dk)), nil
}

// Verify 校验密码是否与哈希匹配。
func Verify(pw, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != scheme {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1000 || iter > 10_000_000 {
		return false
	}
	enc := base64.RawStdEncoding
	salt, err1 := enc.DecodeString(parts[2])
	want, err2 := enc.DecodeString(parts[3])
	if err1 != nil || err2 != nil || len(want) != keyLen {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iter, keyLen)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// dummyHash 用于账号不存在时也做一次同样耗时的计算，避免通过响应时间判断账号是否存在。
// 登录请求是并发的，只生成一次。
var dummyHash = sync.OnceValue(func() string {
	h, _ := Hash("yunway-dummy-password")
	return h
})

// VerifyDummy 做一次与真实校验耗时相同的计算，结果总是 false。
func VerifyDummy(pw string) bool {
	Verify(pw, dummyHash())
	return false
}

// CheckStrength 检查新密码是否满足最低要求。
func CheckStrength(pw string) error {
	if len([]rune(pw)) < 10 {
		return fmt.Errorf("密码至少 10 位")
	}
	var classes int
	var hasLower, hasUpper, hasDigit, hasOther bool
	for _, r := range pw {
		switch {
		case r >= 'a' && r <= 'z':
			hasLower = true
		case r >= 'A' && r <= 'Z':
			hasUpper = true
		case r >= '0' && r <= '9':
			hasDigit = true
		default:
			hasOther = true
		}
	}
	for _, b := range []bool{hasLower, hasUpper, hasDigit, hasOther} {
		if b {
			classes++
		}
	}
	if classes < 3 {
		return fmt.Errorf("密码需包含大写字母、小写字母、数字、符号中的至少三类")
	}
	return nil
}
