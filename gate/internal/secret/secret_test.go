package secret

import (
	"path/filepath"
	"testing"
)

func TestKeyFileAndEncryption(t *testing.T) {
	p := filepath.Join(t.TempDir(), "k", "master.key")
	if err := GenerateKeyFile(p); err != nil {
		t.Fatal(err)
	}
	if err := GenerateKeyFile(p); err == nil {
		t.Fatal("不应覆盖已有主密钥")
	}
	key, err := LoadKeyFile(p)
	if err != nil {
		t.Fatal(err)
	}
	k, err := NewKeyring(key)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := k.Encrypt("P@ssw0rd!中文", "cred:1")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := k.Decrypt(enc, "cred:1"); err != nil || got != "P@ssw0rd!中文" {
		t.Fatalf("解密结果 %q %v", got, err)
	}
	if _, err := k.Decrypt(enc, "cred:2"); err == nil {
		t.Fatal("附加数据不同应解密失败")
	}
	if string(k.SubKey("a")) == string(k.SubKey("b")) {
		t.Fatal("不同用途的子密钥应不同")
	}
}
