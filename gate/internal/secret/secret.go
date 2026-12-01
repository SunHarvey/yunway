// Package secret 管理主密钥，提供加密（Windows 密码、TOTP 密钥）和派生签名密钥。
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	keySize   = 32
	encPrefix = "v1:"
)

// GenerateKeyFile 生成新的主密钥文件（权限 0600）。文件已存在时返回错误，避免误覆盖。
func GenerateKeyFile(path string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("主密钥文件 %s 已存在，不会覆盖", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	key := make([]byte, keySize)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	data := base64.StdEncoding.EncodeToString(key) + "\n"
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// LoadKeyFile 读取主密钥文件。
func LoadKeyFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取主密钥失败: %w", err)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil {
		return nil, fmt.Errorf("主密钥格式错误: %w", err)
	}
	if len(key) != keySize {
		return nil, fmt.Errorf("主密钥长度应为 %d 字节，实际 %d 字节", keySize, len(key))
	}
	return key, nil
}

// Keyring 持有由主密钥派生出的各个子密钥。
type Keyring struct {
	aead   cipher.AEAD
	master []byte
}

// NewKeyring 由主密钥创建 Keyring。
func NewKeyring(master []byte) (*Keyring, error) {
	if len(master) != keySize {
		return nil, errors.New("主密钥长度必须是 32 字节")
	}
	encKey, err := hkdf.Key(sha256.New, master, nil, "yunway/encryption/v1", keySize)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(encKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	m := make([]byte, len(master))
	copy(m, master)
	return &Keyring{aead: aead, master: m}, nil
}

// SubKey 为指定用途派生一个 32 字节的子密钥（用于 HMAC 签名等）。
func (k *Keyring) SubKey(purpose string) []byte {
	b, err := hkdf.Key(sha256.New, k.master, nil, "yunway/"+purpose+"/v1", keySize)
	if err != nil {
		panic(err) // 只有参数错误才会失败，这里参数是固定的
	}
	return b
}

// Encrypt 用 AES-256-GCM 加密。ad 是附加认证数据（比如凭据 ID），解密时必须一致。
func (k *Keyring) Encrypt(plain, ad string) (string, error) {
	nonce := make([]byte, k.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := k.aead.Seal(nonce, nonce, []byte(plain), []byte(ad))
	return encPrefix + base64.RawStdEncoding.EncodeToString(out), nil
}

// Decrypt 解密 Encrypt 的输出。
func (k *Keyring) Decrypt(enc, ad string) (string, error) {
	if !strings.HasPrefix(enc, encPrefix) {
		return "", errors.New("密文格式错误")
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(enc, encPrefix))
	if err != nil {
		return "", errors.New("密文格式错误")
	}
	ns := k.aead.NonceSize()
	if len(raw) < ns+k.aead.Overhead() {
		return "", errors.New("密文长度错误")
	}
	plain, err := k.aead.Open(nil, raw[:ns], raw[ns:], []byte(ad))
	if err != nil {
		return "", errors.New("解密失败（主密钥不对或数据被篡改）")
	}
	return string(plain), nil
}

// RandomToken 生成 n 字节随机数的 base64url 字符串，用于改密代理密钥等。
func RandomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// HashToken 计算令牌的 SHA-256（十六进制），只存哈希不存原文。
func HashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return fmt.Sprintf("%x", sum)
}
