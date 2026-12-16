package mfa

import (
	"bytes"
	"image/png"
	"strings"
	"testing"
	"time"
)

func TestEnrollAndValidate(t *testing.T) {
	e, err := Enroll("Acme", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if e.Secret == "" || !strings.HasPrefix(e.URL, "otpauth://totp/") || !strings.Contains(e.URL, "secret=") {
		t.Fatalf("bad enrollment: %+v", e)
	}
	if _, err := png.Decode(bytes.NewReader(e.QRPNG)); err != nil {
		t.Fatalf("QR 不是合法 PNG: %v", err)
	}
	at := time.Unix(1_700_000_000, 0).UTC()
	code, err := Code(e.Secret, at)
	if err != nil {
		t.Fatal(err)
	}
	step, ok := Validate(e.Secret, code, at)
	if !ok || step != at.Unix()/Period {
		t.Fatalf("当前验证码未通过：step=%d ok=%v", step, ok)
	}
	if _, ok := Validate(e.Secret, "000000", at); ok {
		t.Fatal("错误验证码不应通过")
	}
	if _, ok := Validate(e.Secret, "abc123", at); ok {
		t.Fatal("非数字验证码不应通过")
	}

	prev, err := Code(e.Secret, at.Add(-30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if step, ok := Validate(e.Secret, prev, at); !ok || step != at.Unix()/Period-1 {
		t.Fatalf("前后一个时间步应允许：step=%d ok=%v", step, ok)
	}
	older, err := Code(e.Secret, at.Add(-60*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := Validate(e.Secret, older, at); ok {
		t.Fatal("两个时间步之前不应通过")
	}
}
