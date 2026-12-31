package workflow

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
)

var containerRef = regexp.MustCompile(`\{\{\s*(iter|loop)\.`)

// DebugNode 从草稿里取出一个节点，配上模拟的上游结果，组成只跑这一个节点的流程。
// 草稿其余部分可以还没写完。返回的 mocks 要随运行一起保存，inputs 是开始节点的输入。
func DebugNode(draft json.RawMessage, id string, mocks map[string]json.RawMessage) (spec, inputs json.RawMessage, nodes map[string]json.RawMessage, err error) {
	var d Spec
	if err := json.Unmarshal(draft, &d); err != nil {
		return nil, nil, nil, ValidationError{{Field: "draft", Message: "草稿不是有效的 JSON"}}
	}
	var target *Node
	d.Each(func(n *Node) {
		if n.ID == id {
			target = n
		}
	})
	if target == nil {
		return nil, nil, nil, ValidationError{{Node: id, Field: "id", Message: "草稿里没有这个节点"}}
	}
	n := *target
	// 循环体里的节点单独跑时没有外层容器，把 iter / loop 换成普通的模拟节点。
	n.Config = containerRef.ReplaceAll(n.Config, []byte(`{{${1}_mock.`))
	start, end := "debug_start", "debug_end"
	for i := range d.Nodes {
		if d.Nodes[i].Type == TypeStart {
			start = d.Nodes[i].ID
		}
	}
	inputs, nodes = json.RawMessage(`{}`), map[string]json.RawMessage{}
	out := Spec{Version: SpecVersion, Nodes: []Node{{ID: start, Type: TypeStart}}}
	last := start
	for _, name := range slices.Sorted(maps.Keys(mocks)) {
		if err := CheckInputs(mocks[name]); err != nil {
			return nil, nil, nil, ValidationError{{Node: name, Field: "mocks", Message: "模拟结果必须是 JSON 对象，且不超过 1 MiB"}}
		}
		key := name
		switch name {
		case start:
			inputs = mocks[name]
			continue
		case id:
			continue
		case refIter, refLoop:
			key = name + "_mock"
		}
		out.Nodes = append(out.Nodes, Node{ID: key, Type: TypeTemplate, Config: json.RawMessage(`{"template":"模拟"}`)})
		out.Edges = append(out.Edges, Edge{From: last, To: key})
		nodes[key], last = mocks[name], key
	}
	switch n.Type {
	case TypeStart:
	case TypeEnd:
		end = n.ID
	default:
		out.Nodes = append(out.Nodes, n)
		out.Edges = append(out.Edges, Edge{From: last, To: n.ID})
	}
	finish := Node{ID: end, Type: TypeEnd}
	if n.Type == TypeEnd {
		finish = n
	}
	out.Nodes = append(out.Nodes, finish)
	exits := []string{""}
	if n.Type != TypeStart && n.Type != TypeEnd {
		last = n.ID
		if h := handles(&n); h != nil {
			exits = h
		}
	}
	for _, when := range exits {
		out.Edges = append(out.Edges, Edge{From: last, To: end, When: when})
	}
	if spec, err = json.Marshal(out); err != nil {
		return nil, nil, nil, fmt.Errorf("生成调试流程: %w", err)
	}
	_, err = Parse(spec)
	return spec, inputs, nodes, err
}
