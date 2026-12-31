package workflow

import (
	"encoding/json"
	"strings"
	"testing"
)

const formSpec = `{"version":1,"nodes":[
	{"id":"start","type":"start","config":{"fields":[
		{"name":"city","type":"text","required":true,"max_length":4},
		{"name":"days","type":"number","default":3},
		{"name":"level","type":"select","options":["高","低"]}]}},
	{"id":"t","type":"template","config":{"template":"{{start.city}}{{start.level}}"}},
	{"id":"end","type":"end"}],
	"edges":[{"from":"start","to":"t"},{"from":"t","to":"end"}]}`

func TestPrepareInputs(t *testing.T) {
	spec, err := Parse([]byte(formSpec))
	if err != nil {
		t.Fatal(err)
	}
	got, err := spec.PrepareInputs(json.RawMessage(`{"city":"杭州"}`))
	if err != nil || string(got) != `{"city":"杭州","days":3,"level":null}` {
		t.Fatalf("%s %v", got, err)
	}
	for in, want := range map[string]string{
		`{}`:                         "inputs.city: 必填",
		`{"city":""}`:                "inputs.city: 必填",
		`{"city":"乌鲁木齐市"}`:           "最长 4 个字",
		`{"city":"杭州","days":"3"}`:   "要是数字",
		`{"city":"杭州","level":"中"}`:  "不在可选范围内",
		`{"city":"杭州","other":true}`: "没有声明这个输入",
	} {
		if _, err := spec.PrepareInputs(json.RawMessage(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s：%v，期望包含 %q", in, err, want)
		}
	}
	if _, err := Parse([]byte(strings.Replace(formSpec, "{{start.level}}", "{{start.nope}}", 1))); err == nil || !strings.Contains(err.Error(), "没有声明这个输入") {
		t.Errorf("引用未声明的输入：%v", err)
	}
}

func TestSecretPlacement(t *testing.T) {
	spec := func(node string) string {
		return `{"version":1,"nodes":[{"id":"start","type":"start"},` + node + `,{"id":"end","type":"end"}],"edges":[{"from":"start","to":"n"},{"from":"n","to":"end"}]}`
	}
	s, err := Parse([]byte(spec(`{"id":"n","type":"http","config":{"method":"GET","url":"https://a.test","headers":{"Authorization":"Bearer {{secret.key}}"}}}`)))
	if err != nil || len(s.Secrets()) != 1 || s.Secrets()[0] != "key" {
		t.Fatalf("%v %v", s, err)
	}
	for _, node := range []string{
		`{"id":"n","type":"llm","config":{"model":"m","prompt":"{{secret.key}}"}}`,
		`{"id":"n","type":"template","config":{"template":"{{secret.key}}"}}`,
		`{"id":"n","type":"http","config":{"method":"GET","url":"https://a.test/{{secret}}"}}`,
	} {
		if _, err := Parse([]byte(spec(node))); err == nil {
			t.Errorf("应拒绝 %s", node)
		}
	}
}

func TestDebugNode(t *testing.T) {
	// 草稿里有别的节点没写完，不影响单独调试这一个。
	draft := `{"version":1,"nodes":[{"id":"start","type":"start","config":{"fields":[{"name":"x","type":"text","required":true}]}},{"id":"broken","type":"llm"},
		{"id":"each","type":"iterate","config":{"items":"{{start.x}}","body":{"nodes":[{"id":"s","type":"start"},
			{"id":"pick","type":"if","config":{"match":"all","conditions":[{"left":"{{ iter.item }}","op":"eq","right":"{{broken.text}}"}]}},{"id":"e","type":"end"}],"edges":[]}}}],"edges":[]}`
	spec, inputs, mocks, err := DebugNode(json.RawMessage(draft), "pick", map[string]json.RawMessage{
		"start": json.RawMessage(`{"x":"1"}`), "iter": json.RawMessage(`{"item":"a"}`), "broken": json.RawMessage(`{"text":"a"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if string(inputs) != `{"x":"1"}` || len(mocks) != 2 || !strings.Contains(string(spec), "iter_mock.item") {
		t.Errorf("%s %s %v", spec, inputs, mocks)
	}
	if _, _, _, err := DebugNode(json.RawMessage(draft), "pick", nil); err == nil {
		t.Error("缺少上游的模拟结果时应报错")
	}
}
