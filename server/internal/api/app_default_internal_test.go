package api

import (
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// 状态这类字段不放进表单时，新增要落到初始状态，统计和标签才对得上。
func TestAppFieldDefault(t *testing.T) {
	withDefault := &appTable{Name: "t", Title: "t", Fields: []appField{{Name: "status", Title: "状态", Kind: "select", Options: []string{"借用中", "已归还"}, Required: true, Default: "借用中"}, {Name: "n", Title: "数量", Kind: "number", Default: "1"}}}
	if row, msg := cleanRow(withDefault, map[string]any{"status": ""}, true, &store.User{}); msg != "" || row["status"] != "借用中" || row["n"] != float64(1) {
		t.Fatalf("没填的字段要用默认值：%v %s", row, msg)
	}
	if row, msg := cleanRow(withDefault, map[string]any{"n": 5.0}, false, &store.User{}); msg != "" || len(row) != 1 {
		t.Fatalf("改一行时不能补默认值：%v %s", row, msg)
	}
	for _, f := range []appField{{Name: "s", Title: "状态", Kind: "select", Options: []string{"甲"}, Default: "乙"}, {Name: "n", Title: "数量", Kind: "number", Default: "多"}, {Name: "b", Title: "开关", Kind: "bool", Default: "也许"}} {
		if _, msg := f.defaultValue(); msg == "" {
			t.Fatalf("%s 的默认值不合法，应该拒绝", f.Name)
		}
	}
}
