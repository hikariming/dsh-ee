package workflow

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBadFields(t *testing.T) {
	flow := func(schema string) *Spec {
		s, err := Parse([]byte(`{"version":1,"nodes":[{"id":"start","type":"start"},{"id":"each","type":"iterate","config":{"items":"{{start.list}}","output":"r","body":{
			"nodes":[{"id":"s","type":"start"},{"id":"advice","type":"llm","config":{"model":"m","prompt":"x"` + schema + `}},{"id":"pack","type":"code","config":{"language":"javascript","source":"return {}","inputs":{"d":"{{advice.json}}","t":"{{advice.text}}"}}},{"id":"e","type":"end","config":{"outputs":{"r":"{{advice.text}}"}}}],
			"edges":[{"from":"s","to":"advice"},{"from":"advice","to":"pack"},{"from":"pack","to":"e"}]}}},{"id":"end","type":"end","config":{"outputs":{}}}],"edges":[{"from":"start","to":"each"},{"from":"each","to":"end"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if p := flow("").BadFields(); len(p) != 1 || p[0].Node != "pack" || !strings.Contains(p[0].Message, "advice") {
		t.Errorf("没有指出循环体里的引用：%v", p)
	}
	if p := flow(`,"schema":{"type":"object"}`).BadFields(); len(p) != 0 {
		t.Errorf("写了 schema 还报：%v", p)
	}
	http, err := Parse([]byte(`{"version":1,"nodes":[{"id":"start","type":"start"},{"id":"h","type":"http","on_error":"branch","config":{"method":"GET","url":"https://a.example"}},{"id":"t","type":"template","config":{"template":"{{h.error_message}}"}},{"id":"u","type":"template","config":{"template":"{{h.body}}{{h.text}}"}},{"id":"end","type":"end","config":{"outputs":{}}}],"edges":[{"from":"start","to":"h"},{"from":"h","to":"t","when":"error"},{"from":"h","to":"u","when":"success"},{"from":"t","to":"end"},{"from":"u","to":"end"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if p := http.BadFields(); len(p) != 1 || p[0].Node != "u" {
		t.Errorf("只该报 u 的 text：%v", p)
	}
}

func TestCompareNumericText(t *testing.T) {
	for right, want := range map[string]bool{"0": true, " 2.5 ": true, "3": false} {
		if got, err := evalCondition(Condition{Left: json.Number("3"), Op: "gt", Right: right}); err != nil || got != want {
			t.Errorf("3 > %q：%v %v", right, got, err)
		}
	}
	for _, right := range []any{"", "abc", "1e999999999", true} {
		if _, err := evalCondition(Condition{Left: json.Number("3"), Op: "gt", Right: right}); err == nil {
			t.Errorf("%v 不是数字，应该报错", right)
		}
	}
}
