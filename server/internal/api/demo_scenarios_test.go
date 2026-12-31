package api_test

import (
	"context"
	"crypto/rand"
	"io"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/api"
	"github.com/hikariming/dsh-ee/server/internal/secret"
)

// 示例场景：先只导入小团队「山海工作室」，再导入示例公司；两边互相看不到对方的应用，清除时全删。
func TestDemoScenarios(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	if _, err := api.Bootstrap(ctx, st, "admin", "admin-password-123"); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, _ := secret.NewBox(key)
	ts := httptest.NewUnstartedServer(nil)
	srv := api.New(st, box, api.Options{DataDir: t.TempDir(), Addr: ts.Listener.Addr().String()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ts.Config.Handler = srv.Handler()
	ts.Start()
	defer ts.Close()

	admin := newClient(t, ts.URL)
	code, body := admin.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": "admin-password-123"}, nil)
	expect(t, "管理员登录", code, 200, body)

	type result struct {
		Scenario string
		Items    []struct {
			Kind, Slug, Result, Error string
		}
		Accounts []struct {
			Username, Password string
		}
		Guide []struct {
			Scenario, Username, App string
		}
	}
	type status struct {
		Imported, Present bool
		Scenarios         []struct {
			ID, Kind, Title   string
			Imported, Present bool
			People            int
		}
	}

	code, body = admin.do("POST", "/api/admin/demo?scenario=nope", nil, nil)
	expect(t, "没有的场景", code, 400, body)

	code, body = admin.do("GET", "/api/admin/demo", nil, nil)
	expect(t, "示例状态", code, 200, body)
	if s := decodeAs[status](t, body); len(s.Scenarios) != 3 || s.Scenarios[0].ID != "xinghe" || s.Scenarios[1].ID != "factory" || s.Scenarios[1].People != 10 || s.Scenarios[2].ID != "novel" || s.Scenarios[2].Kind != "team" || s.Imported {
		t.Fatalf("应列出三个还没导入的场景：%s", body)
	}

	// 只导入小团队
	code, body = admin.do("POST", "/api/admin/demo?scenario=novel", nil, nil)
	expect(t, "导入山海工作室", code, 200, body)
	novel := decodeAs[result](t, body)
	for _, it := range novel.Items {
		if it.Result != "created" {
			t.Fatalf("%s %s 没建成：%s %s", it.Kind, it.Slug, it.Result, it.Error)
		}
	}
	// 2 个库 + 5 项能力 + 4 个成员 + 1 个成员自己做的应用
	if novel.Scenario != "novel" || len(novel.Items) != 12 || len(novel.Accounts) != 4 || len(novel.Guide) != 2 || novel.Guide[0].Scenario != "novel" {
		t.Fatalf("山海工作室应建 12 项、4 个账号：%s", body)
	}
	code, body = admin.do("GET", "/api/admin/demo", nil, nil)
	expect(t, "示例状态", code, 200, body)
	if s := decodeAs[status](t, body); !s.Imported || s.Scenarios[0].Imported || !s.Scenarios[2].Imported {
		t.Fatalf("只有山海工作室算已导入：%s", body)
	}
	// 只有一个场景时不加隔离策略
	code, body = admin.do("GET", "/api/admin/hub/blocks", nil, nil)
	expect(t, "禁用策略", code, 200, body)
	if n := len(decodeAs[struct{ Blocks []any }](t, body).Blocks); n != 0 {
		t.Fatalf("只导入一个场景时不应有禁用策略：%s", body)
	}

	connect := func(username, password string) dshClient {
		c := newClient(t, ts.URL)
		code, body := c.do("POST", "/api/auth/login", map[string]string{"username": username, "password": password}, nil)
		expect(t, username+" 登录", code, 200, body)
		code, body = c.do("POST", "/api/me/npm-tokens", map[string]any{"name": "dsh", "access": "read"}, nil)
		expect(t, username+" 的接入令牌", code, 201, body)
		return dshClient{t: t, base: ts.URL, token: decodeAs[struct{ Token string }](t, body).Token}
	}
	appsOf := func(d dshClient) []string {
		var out []string
		for _, a := range d.catalog().Apps {
			out = append(out, a.Name)
			if len(a.Missing) > 0 {
				t.Fatalf("%s 缺能力：%v", a.Name, a.Missing)
			}
		}
		return out
	}

	// 主笔沈墨：设定问答、两位审稿专家、章节进度；审稿小组是自选的
	if novel.Accounts[0].Username != "demo.shen.mo" {
		t.Fatalf("账号顺序变了：%s", body)
	}
	shen := connect(novel.Accounts[0].Username, novel.Accounts[0].Password)
	apps := appsOf(shen)
	for _, want := range []string{"story-bible", "continuity-editor", "line-editor", "chapter-board"} {
		if !slices.Contains(apps, want) {
			t.Fatalf("沈墨的 DSH 里应有 %s：%v", want, apps)
		}
	}
	if slices.Contains(apps, "chapter-review") {
		t.Fatalf("自选的审稿小组没启用前不应下发：%v", apps)
	}
	if !slices.Contains(shen.catalog().skillNames(), "chapter-recap") {
		t.Fatalf("章节梗概技能应下发：%v", shen.catalog().skillNames())
	}
	// 设定集查得到引雾的规则；章节进度全员可见
	if _, isErr, text := shen.kbCall("search", map[string]any{"query": "引雾 三次"}); isErr || !strings.Contains(text, "世界观与引雾") {
		t.Fatalf("设定集里应查得到引雾的规则：%s", text)
	}
	if out, isErr, text := shen.appCall("rows", map[string]any{"app": "chapter-board", "table": "chapters"}); isErr || out["total"] != float64(8) || !strings.Contains(text, "返稿修改") {
		t.Fatalf("沈墨应看到全部 8 章的进度：%s", text)
	}
	if out, isErr, text := shen.appCall("rows", map[string]any{"app": "chapter-board", "table": "threads"}); isErr || out["total"] != float64(4) {
		t.Fatalf("伏笔清单全员可见：%s", text)
	}

	// 再导入示例公司：两个场景并存，互相看不到对方的应用
	code, body = admin.do("POST", "/api/admin/demo", nil, nil)
	expect(t, "导入示例公司", code, 200, body)
	company := decodeAs[result](t, body)
	for _, it := range company.Items {
		if it.Result != "created" {
			t.Fatalf("%s %s 没建成：%s %s", it.Kind, it.Slug, it.Result, it.Error)
		}
	}
	if company.Scenario != "xinghe" || len(company.Accounts) != 10 {
		t.Fatalf("示例公司应建 10 个账号：%s", body)
	}
	apps = appsOf(shen)
	for _, hidden := range []string{"travel-expense", "onboarding-buddy", "team-outing", "contract-reviewer"} {
		if slices.Contains(apps, hidden) {
			t.Fatalf("写小说的沈墨不应看到示例公司的 %s：%v", hidden, apps)
		}
	}
	if !slices.Contains(apps, "story-bible") || slices.Contains(shen.catalog().skillNames(), "meeting-minutes") {
		t.Fatalf("沈墨应仍有自己的应用，没有示例公司的技能：%v %v", apps, shen.catalog().skillNames())
	}
	// 销售部的周航看不到工作室的应用，自己的照常
	zhou := connect(company.Accounts[4].Username, company.Accounts[4].Password)
	apps = appsOf(zhou)
	for _, hidden := range []string{"story-bible", "continuity-editor", "chapter-board"} {
		if slices.Contains(apps, hidden) {
			t.Fatalf("示例公司的周航不应看到山海工作室的 %s：%v", hidden, apps)
		}
	}
	if !slices.Contains(apps, "customer-brief") || slices.Contains(zhou.catalog().skillNames(), "chapter-recap") {
		t.Fatalf("周航应仍有客户拜访简报，没有工作室的技能：%v", apps)
	}
	// 重复导入不重复建隔离策略：研发部那条 + 两个场景各一条
	code, body = admin.do("POST", "/api/admin/demo?scenario=novel", nil, nil)
	expect(t, "重复导入山海工作室", code, 200, body)
	for _, it := range decodeAs[result](t, body).Items {
		if it.Result != "exists" {
			t.Fatalf("重复导入时 %s 应跳过：%s", it.Slug, it.Result)
		}
	}
	code, body = admin.do("GET", "/api/admin/hub/blocks", nil, nil)
	expect(t, "禁用策略", code, 200, body)
	if n := len(decodeAs[struct{ Blocks []any }](t, body).Blocks); n != 3 {
		t.Fatalf("应有 3 条示例禁用策略：%s", body)
	}

	// 再导入零件加工厂：订单和库存全厂可见，报价只给总经办、业务和财务
	code, body = admin.do("POST", "/api/admin/demo?scenario=factory", nil, nil)
	expect(t, "导入恒工精密", code, 200, body)
	factory := decodeAs[result](t, body)
	for _, it := range factory.Items {
		if it.Result != "created" {
			t.Fatalf("%s %s 没建成：%s %s", it.Kind, it.Slug, it.Result, it.Error)
		}
	}
	if len(factory.Accounts) != 10 || len(factory.Guide) != 4 {
		t.Fatalf("恒工精密应建 10 个账号：%s", body)
	}
	jiang, qin := connect(factory.Accounts[1].Username, factory.Accounts[1].Password), connect(factory.Accounts[3].Username, factory.Accounts[3].Password)
	if apps := appsOf(jiang); !slices.Contains(apps, "quote-desk") || !slices.Contains(apps, "factory-board") || slices.Contains(apps, "story-bible") || slices.Contains(apps, "travel-expense") {
		t.Fatalf("业务应有报价和生产协同，看不到别的场景：%v", apps)
	}
	if apps := appsOf(qin); slices.Contains(apps, "quote-desk") || !slices.Contains(apps, "hg-shop-qa") {
		t.Fatalf("操作工不应看到报价：%v", apps)
	}
	if _, isErr, text := qin.appCall("rows", map[string]any{"app": "quote-desk", "table": "quotes"}); !isErr {
		t.Fatalf("操作工不应读到价格：%s", text)
	}
	if _, _, text := qin.kbCall("search", map[string]any{"query": "机时费 单价"}); strings.Contains(text, "材料与工时价表") {
		t.Fatalf("操作工不应查到价表：%s", text)
	}
	if _, isErr, text := jiang.kbCall("search", map[string]any{"query": "机时费 单价"}); isErr || !strings.Contains(text, "材料与工时价表") {
		t.Fatalf("业务应查到价表：%s", text)
	}
	// 合计、多选、日期比较
	open := []any{"待排产", "加工中", "待质检"}
	if out, isErr, text := qin.appCall("rows", map[string]any{"app": "factory-board", "table": "orders", "filter": map[string]any{"status": open, "due": map[string]any{"lt": "today"}}}); isErr || out["total"] != float64(1) || !strings.Contains(text, "HG-1203") {
		t.Fatalf("应只有一张超期订单：%s", text)
	}
	if out, isErr, text := jiang.appCall("rows", map[string]any{"app": "quote-desk", "table": "quotes", "sum": "amount", "filter": map[string]any{"status": "待回复"}, "limit": 1}); isErr || out["total"] != float64(2) || out["sum"] != float64(41545) {
		t.Fatalf("待回复金额应是 236.8×100 + 198.5×90 = 41545：%s", text)
	}
	if _, isErr, text := jiang.appCall("rows", map[string]any{"app": "quote-desk", "table": "quotes", "group_by": "customer", "sum": "amount"}); isErr || !strings.Contains(text, `"sum"`) {
		t.Fatalf("分组应带合计：%s", text)
	}
	if out, isErr, text := qin.appCall("rows", map[string]any{"app": "factory-board", "table": "reports", "sum": "good", "filter": map[string]any{"date": "today"}}); isErr || out["sum"] != float64(27) {
		t.Fatalf("date 等于 today 应查到今天的报工：%s", text)
	}
	if _, isErr, text := qin.appCall("rows", map[string]any{"app": "factory-board", "table": "reports", "filter": map[string]any{"date": "昨天"}}); !isErr {
		t.Fatalf("写错的日期应报错：%s", text)
	}
	if _, isErr, text := qin.appCall("rows", map[string]any{"app": "factory-board", "table": "orders", "sum": "part"}); !isErr {
		t.Fatalf("文字字段不能求和：%s", text)
	}
	if _, isErr, text := qin.appCall("rows", map[string]any{"app": "factory-board", "table": "orders", "filter": map[string]any{"part": map[string]any{"lt": "a"}}}); !isErr {
		t.Fatalf("文字字段不能比大小：%s", text)
	}
	// 报工不填日期就是今天
	if out, isErr, text := qin.appCall("write", map[string]any{"app": "factory-board", "table": "reports", "action": "insert", "rows": []any{map[string]any{"order_no": "HG-1206", "process": "铣", "good": 5, "hours": 1}}}); isErr || strings.Contains(text, `"date":"today"`) || !strings.Contains(text, `"date":"20`) {
		t.Fatalf("日期默认值应是今天：%v %s", out, text)
	}

	// 清除：几个场景一起删
	code, body = admin.do("DELETE", "/api/admin/demo", nil, nil)
	expect(t, "清除示例", code, 200, body)
	if c := decodeAs[struct{ Assets, KBases, Users int }](t, body); c.Assets != 28 || c.KBases != 11 || c.Users != 24 {
		t.Fatalf("应删 28 项能力、11 个库、24 个账号：%s", body)
	}
	code, body = admin.do("GET", "/api/admin/demo", nil, nil)
	expect(t, "清除后的状态", code, 200, body)
	if s := decodeAs[status](t, body); s.Present || s.Imported || s.Scenarios[2].Present {
		t.Fatalf("清除后不应还有示例：%s", body)
	}
	code, body = admin.do("GET", "/api/admin/hub/blocks", nil, nil)
	expect(t, "清除后的禁用策略", code, 200, body)
	if n := len(decodeAs[struct{ Blocks []any }](t, body).Blocks); n != 0 {
		t.Fatalf("清除后不应还有示例禁用策略：%s", body)
	}
}
