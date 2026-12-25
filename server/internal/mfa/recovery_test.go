package mfa

import "testing"

func TestRecoveryCodes(t *testing.T) {
	codes, err := NewRecoveryCodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != RecoveryCodeCount {
		t.Fatalf("生成了 %d 个恢复码，期望 %d", len(codes), RecoveryCodeCount)
	}
	seen := map[string]bool{}
	for _, code := range codes {
		normalized := NormalizeRecoveryCode(code)
		if !ValidRecoveryCode(normalized) {
			t.Fatalf("恢复码格式无效：%q", code)
		}
		if seen[normalized] {
			t.Fatalf("恢复码重复：%q", code)
		}
		seen[normalized] = true
		if len(code) != RecoveryCodeLength+3 {
			t.Fatalf("显示形式不对：%q", code)
		}
		if len(RecoveryCodeHash(normalized)) != 32 {
			t.Fatal("哈希长度不是 32")
		}
	}
	if got := NormalizeRecoveryCode(" " + codes[0][:5] + "-" + codes[0][6:] + "\n"); got != NormalizeRecoveryCode(codes[0]) {
		t.Fatalf("规范化没有去掉空白/连字符：%q", got)
	}
	if ValidRecoveryCode("ZZZZZZZZZZZZZZZZZZZZ") {
		t.Fatal("非十六进制恢复码不应有效")
	}
	if ValidRecoveryCode("abc") {
		t.Fatal("长度不足的恢复码不应有效")
	}
}
