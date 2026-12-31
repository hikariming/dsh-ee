package workflow

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// 运行输入的声明与校验，以及密钥引用。

const (
	refSecret  = "secret" // {{secret.名称}}，只能用在会发出请求的节点里
	secretMask = "••••••"

	maxFields = 50
)

// reservedIDs 不能当节点 id：它们在引用里另有含义。
var reservedIDs = []string{refIter, refLoop, refSecret, refSys, refConv}

// Field 是一个输入项，前端按它生成表单。
type Field struct {
	Name     string   `json:"name"`
	Label    string   `json:"label,omitempty"`
	Type     string   `json:"type"`
	Required bool     `json:"required,omitempty"`
	Hint     string   `json:"hint,omitempty"`
	Options  []string `json:"options,omitempty"`
	Default  any      `json:"default,omitempty"`
	// MaxLength 只对文本有效，0 表示不限。
	MaxLength int `json:"max_length,omitempty"`
}

var fieldTypes = []string{"text", "paragraph", "number", "boolean", "select", "json", "file", "files"}

// Fields 返回流程声明的输入。
func (s *Spec) Fields() []Field {
	for i := range s.Nodes {
		if s.Nodes[i].Type == TypeStart {
			var c StartConfig
			_ = json.Unmarshal(s.Nodes[i].Config, &c)
			return c.Fields
		}
	}
	return nil
}

func (v *validator) start() string {
	for _, n := range v.spec.Nodes {
		if n.Type == TypeStart {
			return n.ID
		}
	}
	return ""
}

func (v *validator) declared(ref string) bool {
	parts := strings.Split(ref, ".")
	return slices.ContainsFunc(v.inputs, func(f Field) bool { return f.Name == parts[1] })
}

func (v *validator) fields(node, path string, fields []Field, depth int) {
	if depth > 0 && len(fields) > 0 {
		v.add(node, path, "循环体的开始节点不能声明输入")
	}
	if len(fields) > maxFields {
		v.add(node, path, "最多 %d 个", maxFields)
	}
	seen := map[string]bool{}
	for i, f := range fields {
		at := fmt.Sprintf("%s[%d]", path, i)
		if !handleID.MatchString(f.Name) || seen[f.Name] {
			v.add(node, at+".name", "要唯一，只含字母、数字、下划线和连字符，最长 64")
		}
		seen[f.Name] = true
		if !slices.Contains(fieldTypes, f.Type) {
			v.add(node, at+".type", "只能是 %s", strings.Join(fieldTypes, " / "))
			continue
		}
		if f.Type == "select" && len(f.Options) == 0 {
			v.add(node, at+".options", "下拉选项不能为空")
		}
		if f.MaxLength < 0 {
			v.add(node, at+".max_length", "不能为负数")
		}
		if f.Default != nil {
			if err := f.check(f.Default); err != nil {
				v.add(node, at+".default", "%s", err)
			}
		}
	}
}

func (f *Field) check(value any) error {
	switch f.Type {
	case "number":
		if _, ok := value.(json.Number); !ok {
			if _, ok := value.(float64); !ok {
				return fmt.Errorf("要是数字")
			}
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("要是 true 或 false")
		}
	case "json":
	case "file":
		if !isFile(value) {
			return fmt.Errorf("要是已上传的文件")
		}
	case "files":
		list, ok := value.([]any)
		if !ok || slices.ContainsFunc(list, func(v any) bool { return !isFile(v) }) {
			return fmt.Errorf("要是已上传文件的数组")
		}
	default:
		s, ok := value.(string)
		if !ok {
			return fmt.Errorf("要是文本")
		}
		if f.Type == "select" && !slices.Contains(f.Options, s) {
			return fmt.Errorf("不在可选范围内")
		}
		if f.MaxLength > 0 && len([]rune(s)) > f.MaxLength {
			return fmt.Errorf("最长 %d 个字", f.MaxLength)
		}
	}
	return nil
}

// PrepareInputs 按声明校验输入并补上默认值；没填的可选项是 null，引用它不会报错。
func (s *Spec) PrepareInputs(raw json.RawMessage) (json.RawMessage, error) {
	if err := CheckInputs(raw); err != nil {
		return nil, err
	}
	fields := s.Fields()
	if len(fields) == 0 {
		return raw, nil
	}
	return prepareFields(fields, raw)
}

func prepareFields(fields []Field, raw json.RawMessage) (json.RawMessage, error) {
	var in map[string]any
	if err := decodeStrict(raw, &in); err != nil {
		return nil, err
	}
	var problems ValidationError
	out := map[string]any{}
	for _, f := range fields {
		value := in[f.Name]
		delete(in, f.Name)
		if value == nil || value == "" && f.Type != "json" {
			value = f.Default
		}
		out[f.Name] = value
		if value == nil {
			if f.Required {
				problems = append(problems, Problem{Field: "inputs." + f.Name, Message: "必填"})
			}
		} else if err := f.check(value); err != nil {
			problems = append(problems, Problem{Field: "inputs." + f.Name, Message: err.Error()})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(in)) {
		problems = append(problems, Problem{Field: "inputs." + name, Message: "流程没有声明这个输入"})
	}
	if problems != nil {
		return nil, problems
	}
	return json.Marshal(out)
}

// secretRefs 检查密钥引用用对了地方，返回其余的引用。
func (v *validator) secretRefs(n *Node, refs []string) []string {
	rest := []string{}
	for _, ref := range refs {
		name, ok := secretName(ref)
		switch {
		case !ok:
			rest = append(rest, ref)
		case n.Type != TypeHTTP:
			v.add(n.ID, "config", "密钥 {{%s}} 只能用在 HTTP 节点里", ref)
		case name == "":
			v.add(n.ID, "config", "密钥引用 {{%s}} 要写成 {{secret.名称}}", ref)
		}
	}
	return rest
}

func secretName(ref string) (string, bool) {
	id, name, _ := strings.Cut(ref, ".")
	if id != refSecret {
		return "", false
	}
	if strings.Contains(name, ".") {
		name = ""
	}
	return name, true
}

// Secrets 返回流程用到的全部密钥名。
func (s *Spec) Secrets() []string {
	seen := map[string]bool{}
	s.Each(func(n *Node) {
		for _, ref := range configRefs(n) {
			if name, ok := secretName(ref); ok && name != "" {
				seen[name] = true
			}
		}
	})
	return slices.Sorted(maps.Keys(seen))
}

func usesSecret(n *Node) bool {
	return slices.ContainsFunc(configRefs(n), func(ref string) bool { _, ok := secretName(ref); return ok })
}

const minRedact = 6

// redact 去掉文本里回显出来的密钥。太短的不处理，否则会把正常内容也抹掉。
func redact(s string, secrets map[string]any) string {
	for _, v := range secrets {
		if text, _ := v.(string); len(text) >= minRedact {
			s = strings.ReplaceAll(s, text, secretMask)
		}
	}
	return s
}
