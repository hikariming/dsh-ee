package difyimport

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/jsrun"
)

// 期望值由真正的 Jinja2 3.x 渲染得到。
func TestJinjaMatchesJinja2(t *testing.T) {
	vars := json.RawMessage(`{"s": "你好 <b>", "n": 3, "f": 1.0, "e": [], "z": null, "b": true, "l": [1, 2, 3], "o": [{"name": "甲", "v": 1}, {"name": "乙", "v": null}], "d": {"k": "值", "m": {"x": [5]}}, "num": "12", "long": "abcabcabc"}`)
	for _, c := range [][2]string{
		{"{% for x in l %}{{ loop.index }}:{{ x }}{% if not loop.last %}, {% endif %}{% endfor %}", "1:1, 2:2, 3:3"},
		{"{%- for x in l -%}\n  {{ x }}\n{%- endfor -%}\n end", "123end"},
		{"{% if n > 2 and s %}A{% elif n %}B{% else %}C{% endif %}", "A"},
		{"{% if not e or z is none %}Y{% endif %}{% if missing is defined %}D{% endif %}", "Y"},
		{"{{ l|first }}{{ l|last }}{{ l[0] }}{{ l[-1] }}", "1313"},
		{"{{ missing|default('无') }}{{ z|default('空', true) }}{{ e|default('空') }}", "无空[]"},
		{"{{ d.m.x[0] }} {{ d }} {{ l }} {{ o }}", "5 {'k': '值', 'm': {'x': [5]}} [1, 2, 3] [{'name': '甲', 'v': 1}, {'name': '乙', 'v': None}]"},
		{"{{ num|int + 1 }} {{ '1.5'|float }} {{ s|replace('b','i') }} {{ '  a '|trim }}", "13 1.5 你好 <i> a"},
		{"{{ 'a' if b else 'c' }} {{ 2 in l }} {{ 'k' in d }} {{ 5 not in l }}", "a True True True"},
		{"{{ d|tojson }} {{ s|tojson }}", "{\"k\": \"\\u503c\", \"m\": {\"x\": [5]}} \"\\u4f60\\u597d \\u003cb\\u003e\""},
		{"line1\n{% if b %}\nx\n{% endif %}\nend\n", "line1\n\nx\n\nend"},
	} {
		js, err := jinjaJS(c[0])
		if err != nil {
			t.Errorf("%q：%v", c[0], err)
			continue
		}
		out, err := jsrun.Run(context.Background(), js, vars, 5*time.Second)
		var got struct{ Text string }
		_ = json.Unmarshal(out, &got)
		if err != nil || got.Text != c[1] {
			t.Errorf("%q\n得到 %q %v\n应为 %q", c[0], got.Text, err, c[1])
		}
	}
	// 不会的要明说，留给模型改写，不能悄悄给出不同的结果。
	for _, s := range []string{"{% for i in range(3) %}{{ i }}{% endfor %}", "{% macro a() %}{% endmacro %}", "{{ s.split(' ') }}", "{% raw %}{{ x }}{% endraw %}", "{{ s", "{% if s %}"} {
		if js, err := jinjaJS(s); err == nil {
			t.Errorf("%q 应该报告不支持，却得到 %s", s, js)
		}
	}
}
