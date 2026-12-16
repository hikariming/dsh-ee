package api

import (
	"strings"
	"testing"
)

func TestSAMLUsername(t *testing.T) {
	if got := samlUsername("Alice@Example.COM", "sub-1"); got != "alice" {
		t.Fatalf("邮箱形式的 NameID 应取 @ 前部分，得到 %q", got)
	}
	if got := samlUsername("王小明", "sub-2"); !strings.HasPrefix(got, "saml-") {
		t.Fatalf("无法生成合法用户名时应回退摘要，得到 %q", got)
	}
	if got := samlUsername("", "same-subject"); got != samlUsername("", "same-subject") {
		t.Fatalf("同一个 NameID 的回退用户名应稳定，得到 %q", got)
	}
}
