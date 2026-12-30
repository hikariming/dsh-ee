package workflow

import (
	"context"
	"encoding/json"
	"strconv"
)

// 引擎内置的纯计算节点，崩溃后重算即可。

type startNode struct{}

func (startNode) Replay() Replay { return ReplayRerun }

func (startNode) Execute(_ context.Context, t Task) (any, error) { return t.Config, nil }

type endNode struct{}

func (endNode) Replay() Replay { return ReplayRerun }

func (endNode) Execute(_ context.Context, t Task) (any, error) {
	var c EndConfig
	if err := decodeStrict(t.Config, &c); err != nil {
		return nil, Permanent(err)
	}
	if c.Outputs == nil {
		c.Outputs = map[string]any{}
	}
	return c.Outputs, nil
}

type ifNode struct{}

func (ifNode) Replay() Replay { return ReplayRerun }

func (ifNode) Execute(_ context.Context, t Task) (any, error) {
	var c IfConfig
	if err := decodeStrict(t.Config, &c); err != nil {
		return nil, Permanent(err)
	}
	ok, err := evalIf(c)
	if err != nil {
		return nil, Permanent(err)
	}
	return map[string]bool{"result": ok}, nil
}

// branch 从 if 节点的输出取走了哪条出边。
func branch(output any) string {
	m, _ := output.(map[string]any)
	ok, _ := m["result"].(bool)
	return strconv.FormatBool(ok)
}

// CheckInputs 检查运行输入：必须是 JSON 对象且不超过上限。
func CheckInputs(raw json.RawMessage) error {
	var v map[string]any
	if len(raw) > MaxDataBytes {
		return ValidationError{{Field: "inputs", Message: "超过 1 MiB"}}
	}
	if err := decodeStrict(raw, &v); err != nil || v == nil {
		return ValidationError{{Field: "inputs", Message: "必须是 JSON 对象"}}
	}
	return nil
}
