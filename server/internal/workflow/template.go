package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

var refPattern = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*)\s*\}\}`)

func hasRef(s string) bool { return refPattern.MatchString(s) }

// templated 返回节点配置里允许使用引用的部分；code 的源码不在其中。
func templated(n *Node) (any, error) {
	if len(n.Config) == 0 {
		return map[string]any{}, nil
	}
	var v map[string]any
	if err := decodeStrict(n.Config, &v); err != nil {
		return nil, err
	}
	if n.Type == TypeCode {
		inputs, _ := v["inputs"].(map[string]any)
		return inputs, nil
	}
	if isContainer(n) { // 这两部分每一轮再解析
		delete(v, "body")
		delete(v, "until")
	}
	return v, nil
}

func configRefs(n *Node) []string {
	v, err := templated(n)
	if err != nil {
		return nil
	}
	return refsIn(v)
}

func untilRefs(n *Node) []string {
	var c struct {
		Until any `json:"until"`
	}
	_ = json.Unmarshal(n.Config, &c)
	return refsIn(c.Until)
}

func refsIn(v any) []string {
	var refs []string
	walkStrings(v, func(s string) (any, error) {
		for _, m := range refPattern.FindAllStringSubmatch(s, -1) {
			refs = append(refs, m[1])
		}
		return s, nil
	})
	return refs
}

func walkStrings(v any, fn func(string) (any, error)) (any, error) {
	switch v := v.(type) {
	case string:
		return fn(v)
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			next, err := walkStrings(item, fn)
			if err != nil {
				return nil, err
			}
			out[k] = next
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			next, err := walkStrings(item, fn)
			if err != nil {
				return nil, err
			}
			out[i] = next
		}
		return out, nil
	}
	return v, nil
}

// resolveConfig 把引用换成上游输出，得到节点实际执行用的配置。
// outputs 里值为 nil 的节点是被跳过的。只替换一遍：上游内容里的 {{…}} 不会再被展开。
func resolveConfig(n *Node, outputs map[string]any) (json.RawMessage, error) {
	v, err := templated(n)
	if err != nil {
		return nil, err
	}
	resolved, err := walkStrings(v, func(s string) (any, error) { return expand(s, outputs) })
	if err != nil {
		return nil, err
	}
	// 这些字段只能是文本。整段就是一个引用时会得到数组或数字，这里和拼在文字里的写法一样转成文本。
	if from, ok := v.(map[string]any); ok && n.Type != TypeCode {
		to := resolved.(map[string]any)
		for _, key := range textFields[n.Type] {
			if _, was := from[key].(string); was {
				if to[key], err = Text(to[key]); err != nil {
					return nil, err
				}
			}
		}
	}
	if n.Type == TypeCode {
		var c CodeConfig
		if err := decodeStrict(n.Config, &c); err != nil {
			return nil, err
		}
		c.Inputs, _ = resolved.(map[string]any)
		resolved = c
	}
	return json.Marshal(resolved)
}

var textFields = map[string][]string{
	TypeLLM: {"prompt", "system"}, TypeAssistant: {"prompt", "system"}, TypeAgent: {"prompt"}, TypeClassify: {"query", "instruction"}, TypeExtract: {"query", "instruction"},
	TypeKnowledge: {"query"}, TypeResearch: {"question", "instruction"}, TypeHTTP: {"url"}, TypeHuman: {"title", "body"},
}

func expand(s string, outputs map[string]any) (any, error) {
	if m := refPattern.FindStringSubmatchIndex(s); m != nil && m[0] == 0 && m[1] == len(s) {
		return lookup(s[m[2]:m[3]], outputs)
	}
	var failed error
	text := refPattern.ReplaceAllStringFunc(s, func(match string) string {
		v, err := lookup(refPattern.FindStringSubmatch(match)[1], outputs)
		if err != nil {
			failed = err
			return ""
		}
		s, err := Text(v)
		if err != nil {
			failed = err
		}
		return s
	})
	return text, failed
}

// Text 把值转成文本：空值是空串，文本原样，其余是 JSON。
func Text(v any) (string, error) {
	switch v := v.(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	}
	b, err := json.Marshal(v)
	return string(b), err
}

func lookup(ref string, outputs map[string]any) (any, error) {
	parts := strings.Split(ref, ".")
	v, ok := outputs[parts[0]]
	if !ok {
		return nil, fmt.Errorf("引用 {{%s}}：节点还没有结果", ref)
	}
	if v == nil {
		return nil, nil // 上游被跳过
	}
	for _, key := range parts[1:] {
		switch cur := v.(type) {
		case failedOutput:
			if v, ok = cur[key]; ok {
				continue
			}
			return nil, nil
		case map[string]any:
			if v, ok = cur[key]; ok {
				continue
			}
		case []any:
			if i, err := strconv.Atoi(key); err == nil && i >= 0 && i < len(cur) {
				v = cur[i]
				continue
			}
		}
		return nil, fmt.Errorf("引用 {{%s}}：字段 %q 不存在", ref, key)
	}
	return v, nil
}

var operators = []string{"eq", "ne", "gt", "gte", "lt", "lte", "contains", "not_contains", "starts_with", "ends_with", "in", "not_in", "empty", "not_empty"}

func evalIf(c IfConfig) (bool, error) {
	for i, cond := range c.Conditions {
		ok, err := evalCondition(cond)
		if err != nil {
			return false, fmt.Errorf("第 %d 个条件：%w", i+1, err)
		}
		if ok != (c.Match == "all") {
			return ok, nil // all 遇到 false、any 遇到 true，结论已定
		}
	}
	return c.Match == "all", nil
}

func evalCondition(c Condition) (bool, error) {
	switch c.Op {
	case "eq", "ne":
		equal := reflect.DeepEqual(c.Left, c.Right)
		if l, r, ok := numbers(c.Left, c.Right); ok {
			equal = l.Cmp(r) == 0
		}
		return equal == (c.Op == "eq"), nil
	case "gt", "gte", "lt", "lte":
		l, r, ok := numbers(c.Left, numeric(c.Right))
		if !ok {
			return false, errors.New("大小比较的两边都要是数字")
		}
		cmp := l.Cmp(r)
		switch c.Op {
		case "gt":
			return cmp > 0, nil
		case "gte":
			return cmp >= 0, nil
		case "lt":
			return cmp < 0, nil
		}
		return cmp <= 0, nil
	case "contains":
		switch l := c.Left.(type) {
		case nil:
			return false, nil
		case string:
			r, ok := c.Right.(string)
			if !ok {
				return false, errors.New("文本只能包含文本")
			}
			return strings.Contains(l, r), nil
		case []any:
			for _, item := range l {
				if ok, _ := evalCondition(Condition{Left: item, Op: "eq", Right: c.Right}); ok {
					return true, nil
				}
			}
			return false, nil
		}
		return false, errors.New("contains 的左边要是文本或数组")
	case "not_contains":
		ok, err := evalCondition(Condition{Left: c.Left, Op: "contains", Right: c.Right})
		return !ok, err
	case "in", "not_in":
		ok, err := evalCondition(Condition{Left: c.Right, Op: "contains", Right: c.Left})
		return ok == (c.Op == "in"), err
	case "starts_with", "ends_with":
		if c.Left == nil {
			return false, nil
		}
		l, ok1 := c.Left.(string)
		r, ok2 := c.Right.(string)
		if !ok1 || !ok2 {
			return false, fmt.Errorf("%s 的两边都要是文本", c.Op)
		}
		if c.Op == "starts_with" {
			return strings.HasPrefix(l, r), nil
		}
		return strings.HasSuffix(l, r), nil
	case "empty", "not_empty":
		empty := c.Left == nil
		switch l := c.Left.(type) {
		case string:
			empty = l == ""
		case []any:
			empty = len(l) == 0
		case map[string]any:
			empty = len(l) == 0
		}
		return empty == (c.Op == "empty"), nil
	}
	return false, fmt.Errorf("不支持的比较 %q", c.Op)
}

// numbers 精确比较数字，不经过浮点；只认 JSON 数字，"10" 这样的文本不自动转换。
// numeric 把条件右边写成文本的数字（"0"、" 3.5 "）当数字：它常常是手填的，Dify 也这样转换。左边是上游的值，不转。
func numeric(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	var n json.Number
	if json.Unmarshal([]byte(strings.TrimSpace(s)), &n) != nil || n == "" {
		return v
	}
	return n
}

func numbers(a, b any) (*big.Rat, *big.Rat, bool) {
	l, ok1 := number(a)
	r, ok2 := number(b)
	return l, r, ok1 && ok2
}

func number(v any) (*big.Rat, bool) {
	n, ok := v.(json.Number)
	// 指数过大的数（1e999999999）展开会耗尽内存，不当数字处理。
	if !ok || len(n) > 400 {
		return nil, false
	}
	if _, err := n.Float64(); err != nil {
		return nil, false
	}
	if i := strings.IndexAny(string(n), "eE"); i >= 0 {
		if exp, err := strconv.Atoi(string(n[i+1:])); err != nil || exp < -400 || exp > 400 {
			return nil, false
		}
	}
	return new(big.Rat).SetString(string(n))
}
