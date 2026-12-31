package workflow

import (
	"encoding/json"
	"fmt"
	"reflect"
)

// CheckSchema 按 JSON Schema 的常用部分核对模型的回答：type、properties、required、items、enum。
// 不认识的关键字忽略。
func CheckSchema(schema, value any, path string) error {
	s, _ := schema.(map[string]any)
	if s == nil {
		return nil
	}
	if options, ok := s["enum"].([]any); ok {
		found := false
		for _, o := range options {
			found = found || reflect.DeepEqual(o, value)
		}
		if !found {
			return fmt.Errorf("%s 不在可选范围内", path)
		}
	}
	types := []any{s["type"]}
	if list, ok := s["type"].([]any); ok {
		types = list
	}
	match := s["type"] == nil
	for _, t := range types {
		name, _ := t.(string)
		switch name {
		case "null":
			match = match || value == nil
		case "integer":
			n, ok := value.(json.Number)
			_, err := n.Int64()
			match = match || ok && err == nil
		case "array":
			_, ok := value.([]any)
			match = match || ok
		default:
			match = match || hasType(value, name)
		}
	}
	if !match {
		return fmt.Errorf("%s 的类型不对", path)
	}
	switch v := value.(type) {
	case map[string]any:
		required, _ := s["required"].([]any)
		for _, r := range required {
			if name, _ := r.(string); name != "" {
				if _, ok := v[name]; !ok {
					return fmt.Errorf("缺少 %s.%s", path, name)
				}
			}
		}
		props, _ := s["properties"].(map[string]any)
		for name, p := range props {
			if item, ok := v[name]; ok {
				if err := CheckSchema(p, item, path+"."+name); err != nil {
					return err
				}
			}
		}
	case []any:
		for i, item := range v {
			if err := CheckSchema(s["items"], item, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}
