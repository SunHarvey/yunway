// Package ids 生成和解析云栈内部使用的 ID。
//
// 所有 ID 都是 8 字节随机数的十六进制形式（16 个字符），
// 这样可以直接放进签名令牌里，长度固定。
package ids

import (
	"crypto/rand"
	"encoding/hex"
)

// New 生成一个新的 ID。
func New() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("ids: 读取随机数失败: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// ToBytes 把 ID 转换成 8 字节；格式不对时返回 false。
func ToBytes(id string) ([8]byte, bool) {
	var out [8]byte
	if len(id) != 16 {
		return out, false
	}
	if _, err := hex.Decode(out[:], []byte(id)); err != nil {
		return out, false
	}
	return out, true
}

// FromBytes 把 8 字节转换回 ID 字符串。
func FromBytes(b [8]byte) string {
	return hex.EncodeToString(b[:])
}

// Valid 判断字符串是不是合法的 ID。
func Valid(id string) bool {
	_, ok := ToBytes(id)
	return ok
}
