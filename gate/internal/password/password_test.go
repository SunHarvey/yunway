package password

import "testing"

func TestHashVerify(t *testing.T) {
	Iterations = 1000
	h, err := Hash("Correct-Horse-9")
	if err != nil {
		t.Fatal(err)
	}
	if !Verify("Correct-Horse-9", h) {
		t.Fatal("正确密码应通过")
	}
	if Verify("correct-horse-9", h) {
		t.Fatal("错误密码应失败")
	}
	if Verify("x", "garbage") {
		t.Fatal("格式错误应失败")
	}
	if CheckStrength("short") == nil || CheckStrength("alllowercaseletters") == nil {
		t.Fatal("弱密码应被拒绝")
	}
	if err := CheckStrength("Abcdefgh12"); err != nil {
		t.Fatal(err)
	}
}
