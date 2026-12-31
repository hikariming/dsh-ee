package workflow

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestParseReportsEveryProblem(t *testing.T) {
	const valid = `{"version":1,"nodes":[{"id":"start","type":"start"},
		{"id":"check","type":"if","config":{"match":"all","conditions":[{"left":"{{start.n}}","op":"gt","right":1}]}},
		{"id":"calc","type":"code","config":{"source":"return {v: '{{not.a.ref}}'}","inputs":{"n":"{{start.n}}"}}},
		{"id":"end","type":"end","config":{"outputs":{"v":"{{calc.v}}"}}}],
		"edges":[{"from":"start","to":"check"},{"from":"check","to":"calc","when":"true"},{"from":"check","to":"end","when":"false"},{"from":"calc","to":"end"}]}`
	if _, err := Parse([]byte(valid)); err != nil {
		t.Fatalf("合法流程被拒绝：%v", err)
	}
	for _, tc := range []struct {
		name, old, new string
		want           []string // node.field
	}{
		{"空源码与错误运算符", `"source":"return {v: '{{not.a.ref}}'}"`, `"source":" "`, []string{"calc.config.source"}},
		{"运算符", `"op":"gt"`, `"op":">"`, []string{"check.config.conditions[0].op"}},
		{"未知字段", `"match":"all"`, `"match":"all","mode":1`, []string{"check.config"}},
		{"未知类型", `"type":"code"`, `"type":"nope"`, []string{"calc.type"}},
		{"缺 when", `"to":"calc","when":"true"`, `"to":"calc"`, []string{".edges[1].when"}},
		{"多余 when", `{"from":"calc","to":"end"}`, `{"from":"calc","to":"end","when":"true"}`, []string{".edges[3].when"}},
		{"节点不存在", `{"from":"calc","to":"end"}`, `{"from":"calc","to":"nope"}`, []string{".edges[3].to"}},
		{"环", `{"from":"calc","to":"end"}`, `{"from":"calc","to":"check"}`, []string{".edges"}},
		{"走不到", `{"from":"check","to":"calc","when":"true"},`, ``, []string{"calc.id", "calc.config"}},
		{"引用下游", `{{start.n}}","op"`, `{{calc.v}}","op"`, []string{"check.config"}},
		{"引用缺字段", `{{calc.v}}`, `{{calc}}`, []string{"end.config"}},
		{"两个 start", `{"id":"calc","type":"code"`, `{"id":"start2","type":"start"},{"id":"calc","type":"code"`, []string{".nodes"}},
		{"重复 id", `{"id":"calc","type":"code"`, `{"id":"end","type":"code"`, []string{"end.id", ".edges[1].to", ".edges[3].from", ".nodes"}},
		{"超时", `"type":"code",`, `"type":"code","timeout_seconds":9999,"retry":-1,"on_crash":"x",`, []string{"calc.timeout_seconds", "calc.retry", "calc.on_crash"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(valid, tc.old) {
				t.Fatalf("用例的替换目标不存在：%s", tc.old)
			}
			_, err := Parse([]byte(strings.Replace(valid, tc.old, tc.new, 1)))
			var problems ValidationError
			if !errors.As(err, &problems) {
				t.Fatalf("err = %v", err)
			}
			var got []string
			for _, p := range problems {
				got = append(got, p.Node+"."+p.Field)
			}
			for _, want := range tc.want {
				if !slices.Contains(got, want) {
					t.Errorf("缺少 %s，实际 %v", want, problems)
				}
			}
		})
	}
}

func TestResolveConfig(t *testing.T) {
	var up map[string]any
	if err := decodeStrict([]byte(`{"n":9007199254740993,"list":[{"k":"v"}],"evil":"{{a.n}} '; process.exit()"}`), &up); err != nil {
		t.Fatal(err)
	}
	outputs := map[string]any{"a": up, "skipped": nil}
	for _, tc := range []struct{ name, typ, config, want string }{
		{"整个引用保留类型和精度", TypeEnd, `{"outputs":{"x":"{{ a.n }}","y":"{{a.list.0}}"}}`, `{"outputs":{"x":9007199254740993,"y":{"k":"v"}}}`},
		{"拼进文本", TypeAgent, `{"prompt":"n={{a.n}} l={{a.list}} s={{skipped.any}}."}`, `{"prompt":"n=9007199254740993 l=[{\"k\":\"v\"}] s=."}`},
		{"跳过的节点是 null", TypeEnd, `{"outputs":{"x":"{{skipped.any}}"}}`, `{"outputs":{"x":null}}`},
		{"上游内容不会再次展开", TypeAgent, `{"prompt":"{{a.evil}}"}`, `{"prompt":"{{a.n}} '; process.exit()"}`},
		{"源码不替换", TypeCode, `{"source":"return '{{a.evil}}'","inputs":{"e":"{{a.evil}}"}}`, `{"source":"return '{{a.evil}}'","inputs":{"e":"{{a.n}} '; process.exit()"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveConfig(&Node{Type: tc.typ, Config: json.RawMessage(tc.config)}, outputs)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
	for _, bad := range []string{"{{a.missing}}", "x {{a.list.7}}", "{{unknown.x}}"} {
		if _, err := expand(bad, outputs); err == nil {
			t.Errorf("%s 应当报错", bad)
		}
	}
}

func TestConditions(t *testing.T) {
	for _, tc := range []struct {
		cond      string
		want, bad bool
	}{
		{`{"left":10,"op":"eq","right":10.0}`, true, false},
		{`{"left":9007199254740993,"op":"eq","right":9007199254740992}`, false, false},
		{`{"left":"10","op":"eq","right":10}`, false, false},
		{`{"left":"10","op":"gt","right":9}`, false, true},
		{`{"left":1e999999999,"op":"gt","right":9}`, false, true},
		{`{"left":3,"op":"lte","right":3}`, true, false},
		{`{"left":"退款申请","op":"contains","right":"退款"}`, true, false},
		{`{"left":[1,2],"op":"contains","right":2}`, true, false},
		{`{"left":null,"op":"contains","right":"x"}`, false, false},
		{`{"left":null,"op":"empty"}`, true, false},
		{`{"left":0,"op":"empty"}`, false, false},
		{`{"left":[],"op":"not_empty"}`, false, false},
	} {
		var c Condition
		if err := decodeStrict([]byte(tc.cond), &c); err != nil {
			t.Fatal(err)
		}
		got, err := evalCondition(c)
		if got != tc.want || (err != nil) != tc.bad {
			t.Errorf("%s = %v, %v", tc.cond, got, err)
		}
	}
	yes, no := Condition{Left: "a", Op: "eq", Right: "a"}, Condition{Left: "a", Op: "eq", Right: "b"}
	for _, tc := range []struct {
		match string
		conds []Condition
		want  bool
	}{
		{"all", []Condition{yes, yes}, true}, {"all", []Condition{yes, no}, false},
		{"any", []Condition{no, yes}, true}, {"any", []Condition{no, no}, false},
	} {
		if got, err := evalIf(IfConfig{Match: tc.match, Conditions: tc.conds}); err != nil || got != tc.want {
			t.Errorf("%s %v = %v, %v", tc.match, tc.conds, got, err)
		}
	}
}
