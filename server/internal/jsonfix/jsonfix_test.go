package jsonfix

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestFix(t *testing.T) {
	for in, want := range map[string]string{
		`{"a": 1}`: `{"a": 1}`,
		`{'name': '小林', "age": 18, "tags": ["a", "b",}`:    `{"name": "小林", "age": 18, "tags": ["a", "b"]}`,
		"好的，结果如下：\n```json\n{\"a\": [1, 2,],}\n```\n希望有帮助": `{"a": [1, 2]}`,
		`{a: True, b: None, c: .5, d: +3, e: hello world}`: `{"a": true, "b": null, "c": 0.5, "d": 3, "e": "hello world"}`,
		`{"a": "没写完`:                         `{"a": "没写完"}`,
		`{"a": {"b": [1, 2`:                  `{"a": {"b": [1, 2]}}`,
		`{"a": 1 "b": 2}`:                    `{"a": 1, "b": 2}`,
		`{"a": "x" "b": 2}`:                  `{"a": "x", "b": 2}`,
		`{"a": "他说"好"了", "b": 1}`:            `{"a": "他说\"好\"了", "b": 1}`,
		"{\"a\": \"两\n行\", // 注释\n\"b\": 1}": `{"a": "两\n行", "b": 1}`,
		`{"a":,"b":}`:                        `{"a": null, "b": null}`,
		`{"u": "\u4e2d\ud83d\ude00\d"}`:      `{"u": "中😀\\d"}`,
		`参考 [1]：{"a": {"b": "c"},}`:          `{"a": {"b": "c"}}`,
		`{“键”: “值”}`:                         `{"键": "值"}`,
		`没有`:                                 ``,
		`{"a": "<b>&"}x`:                     `{"a": "<b>&"}`,
	} {
		got, ok := Fix(in)
		if got != want || ok != (want != "") {
			t.Errorf("%s\n得到 %s\n应为 %s", in, got, want)
		}
	}
}

// 任何输入都要很快结束，结果要么没有、要么是合法 JSON。
func TestFixAlwaysEnds(t *testing.T) {
	began := time.Now()
	for _, unit := range []string{"{", "[", `{"a":`, `"`, `{"a" `, "\\", "{'", "[{]", "}{", `{"a":"\u`, "/*", "{ \"  "} {
		if got, ok := Fix(strings.Repeat(unit, 100_000)); ok && !json.Valid([]byte(got)) {
			t.Errorf("%q 得到不合法的结果 %.80s", unit, got)
		}
	}
	if d := time.Since(began); d > 20*time.Second {
		t.Errorf("用了 %s", d)
	}
}

func FuzzFix(f *testing.F) {
	f.Add(`{'a': [1,}`)
	f.Fuzz(func(t *testing.T, s string) {
		if got, ok := Fix(s); ok && !json.Valid([]byte(got)) {
			t.Fatalf("不合法：%s", got)
		}
	})
}
