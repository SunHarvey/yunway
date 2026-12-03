package core

import (
	"crypto/rand"
	"math/big"
)

// 生成密码使用的字符集：去掉了容易混淆的字符（0 O o 1 l I），
// 符号只用在 PowerShell、cmd、RDP 中都不需要转义的几个。
const (
	pwLower   = "abcdefghijkmnpqrstuvwxyz"
	pwUpper   = "ABCDEFGHJKLMNPQRSTUVWXYZ"
	pwDigits  = "23456789"
	pwSymbols = "!#*+-=?@_"
)

func randIndex(n int) int {
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		panic(err)
	}
	return int(v.Int64())
}

// GeneratePassword 生成满足 Windows 复杂度要求的随机密码（至少包含大写、小写、数字、符号各一个）。
func GeneratePassword(n int) string {
	if n < 12 {
		n = 12
	}
	all := pwLower + pwUpper + pwDigits + pwSymbols
	b := make([]byte, n)
	b[0] = pwLower[randIndex(len(pwLower))]
	b[1] = pwUpper[randIndex(len(pwUpper))]
	b[2] = pwDigits[randIndex(len(pwDigits))]
	b[3] = pwSymbols[randIndex(len(pwSymbols))]
	for i := 4; i < n; i++ {
		b[i] = all[randIndex(len(all))]
	}
	// 打乱顺序
	for i := n - 1; i > 0; i-- {
		j := randIndex(i + 1)
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}
