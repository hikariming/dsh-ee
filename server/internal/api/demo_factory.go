package api

import (
	"encoding/json"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// 示例场景「恒工精密」：十个人的精密零件加工厂。没有 ERP，也没有 IT；
// 用知识库（报价、作业与设备、质量）加几个自带数据表的应用，把询价、接单、排产、报工、质检、设备和库存串起来。
// 设定见 docs/demo-company.md，公司、客户和数字都是编的。

const (
	demoFactoryBoard  = "factory-board"
	demoFactoryQuotes = "quote-desk"

	factoryOffice = "总经办"
	factorySales  = "市场业务部"
	factoryShop   = "生产车间"
	factoryQA     = "品质设备部"
	factoryStore  = "仓储采购部"
	factoryAdmin  = "财务行政部"
)

var demoFactoryUsers = []demoUser{
	{"demo.luo.jianguo", "罗建国", factoryOffice, "总经理"},
	{"demo.jiang.wen", "江雯", factorySales, "业务经理（报价、接单）"},
	{"demo.fang.ke", "方可", factoryShop, "生产主管（排产）"},
	{"demo.qin.yong", "秦勇", factoryShop, "加工中心操作工（M1、M2）"},
	{"demo.he.tao", "贺涛", factoryShop, "数控车操作工（T1、T2）"},
	{"demo.shi.lei", "石磊", factoryShop, "磨床与钳工"},
	{"demo.xie.fang", "谢芳", factoryQA, "质检员"},
	{"demo.tian.hao", "田浩", factoryQA, "设备维护"},
	{"demo.lu.min", "陆敏", factoryStore, "仓管兼采购"},
	{"demo.cao.li", "曹莉", factoryAdmin, "会计兼行政"},
}

var demoFactoryKBases = []demoKBase{
	{
		Slug: "hg-quote", Title: "报价规则与价表（示例）",
		Description: "恒工精密：零件怎么算价、批量系数、底线和付款条件，材料单价、机时费、表面处理价和采购周期。示例内容，价格是编的。",
		Departments: []string{factoryOffice, factorySales, factoryStore, factoryAdmin},
		Docs: []demoKDoc{
			{Title: "报价规则", Folder: "报价", Markdown: demoFactoryQuoteRules},
			{Title: "材料与工时价表", Folder: "报价", Markdown: demoFactoryPriceList},
		},
	},
	{
		Slug: "hg-shop", Title: "作业与设备手册（示例）",
		Description: "恒工精密：铣、车、磨的作业指导书，设备点检、报警代码怎么处理，车间安全。示例内容。",
		Docs: []demoKDoc{
			{Title: "作业指导书", Folder: "作业", Markdown: demoFactoryWorkGuide},
			{Title: "设备点检与故障处理", Folder: "设备", Markdown: demoFactoryMachines},
			{Title: "车间安全须知", Folder: "安全", Markdown: demoFactorySafety},
		},
	},
	{
		Slug: "hg-quality", Title: "质量手册（示例）",
		Description: "恒工精密：首检、巡检、终检怎么做，不良怎么处置、怎么找原因，什么时候要写 8D。示例内容。",
		Docs: []demoKDoc{
			{Title: "检验标准", Folder: "检验", Markdown: demoFactoryInspection},
			{Title: "不良处置与客诉", Folder: "不良", Markdown: demoFactoryDefects},
		},
	},
}

func demoFactoryGuide() []demoGuideStep {
	return demoGuideSteps(demoScenarioFactory, demoFactoryUsers, [][4]string{
		{"demo.jiang.wen", demoFactoryQuotes, "报价与接单", "苏州铭川要 200 件 6061 安装底座，毛坯 2.4 kg，铣 0.75 小时，黑色阳极，多少钱一件？"},
		{"demo.fang.ke", demoFactoryBoard, "生产协同", "这周哪几张单有延期风险？"},
		{"demo.xie.fang", "hg-quality-expert", "质量异常专家", "连接板有 6 件孔径大了 0.03，怎么处理？"},
		{"demo.qin.yong", "hg-shop-qa", "车间问答", "M2 报 AL-1040，怎么办？"},
	})
}

func demoFactoryAssets() []demoAsset {
	return []demoAsset{
		{
			Kind: store.KindApp, Slug: "hg-shop-qa", Delivery: store.DeliveryAuto,
			Spec: assetSpec{
				Title:       "车间问答",
				Description: "设备报警怎么处理、切削参数用多少、点检做哪几项，问一句就有，答案带手册出处。",
				Highlights:  []string{"报警代码直接问，先告诉你能不能继续开机", "转速、进给、夹紧力按作业指导书回答", "手册里没有的不乱说，告诉你该找谁"},
				Icon:        "machine",
				Persona:     demoFactoryShopPersona,
				Starters:    []string{"M2 报 AL-1040，怎么办？", "6061 精铣用多少转速？", "开机前点检做哪几项？", "T1 卡盘压力低，还能开吗？"},
				Knowledge:   []string{"hg-shop", "hg-quality"},
				Web:         true,
				Workbench: &appWorkbench{Panes: []wbPane{{ID: "ask", Type: "panel", Title: "车间问答", Widgets: []wbWidget{
					{Type: "form", Title: "问手册", Width: "half", Fields: []wbField{{Name: "q", Label: "问题或报警代码", Kind: "text", Required: true}},
						Submit: &wbAction{Label: "问", Prompt: "查手册回答：{{form.q}}"}},
					{Type: "actions", Title: "常问", Width: "half", Actions: []wbAction{
						{Label: "加工中心的报警代码", Prompt: "列出 M1、M2 的报警代码、含义和先做什么。"},
						{Label: "每日点检", Prompt: "开机前点检要做哪几项？"},
						{Label: "铝件切削参数", Prompt: "6061 和 7075 粗铣、精铣的转速、进给和注意事项。"},
						{Label: "停机了找谁", Prompt: "设备停机多久要告诉谁？"},
					}},
					{Type: "checklist", Title: "开机前点检", Width: "full", Items: []wbCheckItem{
						{ID: "oil", Text: "导轨油在刻度线以上"}, {ID: "air", Text: "气压 0.5～0.7 MPa"}, {ID: "coolant", Text: "切削液液位过半"},
						{ID: "spindle", Text: "主轴空转 5 分钟，没有异响"}, {ID: "stop", Text: "急停按钮试一次"},
					}},
				}}}},
			},
		},
		{
			Kind: store.KindApp, Slug: "hg-quality-expert", Delivery: store.DeliveryAuto,
			Spec: assetSpec{
				Form:        formExpert,
				Title:       "质量异常专家",
				Description: "出了不良，告诉你能不能救、先查什么原因、要不要写 8D；能对着报工和报修记录一起找线索。",
				Icon:        "caliper",
				Expertise:   []string{"不良处置", "原因分析", "8D 报告"},
				Persona:     "你是恒工精密的质量工程师，帮质检员谢芳和生产主管方可处理不良。你先看记录和手册再下判断，把「确定的」和「怀疑的」分开说；让步接收和报废由人批准，你只给建议。",
				Method:      demoFactoryQualityMethod,
				Starters:    []string{"连接板有 6 件孔径大了 0.03，怎么处理？", "最近的不良集中在哪种问题、哪台机床？", "按 8D 帮我起草一份报告"},
				Knowledge:   []string{"hg-quality", "hg-shop"},
			},
		},
	}
}

// demoFactorySelfApps：业务江雯做的「报价与接单」（只给管钱的几个部门）和生产主管方可做的「生产协同」（全厂）。
func demoFactorySelfApps() []demoSelfApp {
	return []demoSelfApp{demoFactoryQuoteApp(), demoFactoryBoardApp()}
}

func factoryDay(n int) string {
	return time.Now().In(appDayZone).AddDate(0, 0, n).Format(time.DateOnly)
}

func tableArgs(s string) json.RawMessage { return json.RawMessage(s) }

func demoFactoryQuoteApp() demoSelfApp {
	q := func(day int, customer, part, material string, qty int, price float64, status, note string) demoRow {
		return demoRow{By: "demo.jiang.wen", Data: map[string]any{"date": factoryDay(day), "customer": customer, "part": part, "material": material,
			"qty": qty, "price": price, "amount": float64(int(price*float64(qty)*100+0.5)) / 100, "status": status, "note": note}}
	}
	return demoSelfApp{Owner: "demo.jiang.wen", Everyone: true, demoAsset: demoAsset{Kind: store.KindApp, Slug: demoFactoryQuotes, Delivery: store.DeliveryAuto,
		Departments: []string{factoryOffice, factorySales, factoryAdmin},
		Spec: assetSpec{
			Title:       "报价与接单",
			Description: "业务江雯做的：把客户的询价贴进来，AI 按报价规则算价、写回复，成交后转成生产订单。价格只有总经办、业务和财务看得到。",
			Highlights:  []string{"贴询价邮件，几十秒算出单价和交期", "每一项都写清按哪条规则算的", "低于底线自动提醒先问总经理"},
			Icon:        "invoice",
			Web:         true,
			Persona:     demoFactoryQuotePersona,
			Starters:    []string{"我贴一封询价邮件，帮我算价并写回复", "这个月报了多少、成交了多少？", "铭川的报价成交了，转成生产订单"},
			Knowledge:   []string{"hg-quote"},
			Tables: []appTable{{Name: "quotes", Title: "报价台账", Visibility: "shared", Fields: []appField{
				{Name: "date", Title: "报价日期", Kind: "date", Default: "today"},
				{Name: "customer", Title: "客户", Kind: "text", Required: true},
				{Name: "part", Title: "零件", Kind: "text", Required: true},
				{Name: "material", Title: "材料", Kind: "text"},
				{Name: "qty", Title: "数量", Kind: "number", Required: true},
				{Name: "price", Title: "未税单价", Kind: "money", Required: true},
				{Name: "amount", Title: "未税金额", Kind: "money", Required: true},
				{Name: "status", Title: "状态", Kind: "select", Options: []string{"待回复", "已成交", "未成交"}, Default: "待回复"},
				{Name: "note", Title: "备注", Kind: "text"},
			}}},
			Workbench: &appWorkbench{Panes: []wbPane{
				{ID: "quotes", Type: "panel", Title: "报价台账", Widgets: []wbWidget{
					{Type: "metric", Title: "近 30 天成交金额", Width: "third", Source: &wbSource{Table: "quotes", Args: tableArgs(`{"filter":{"status":"已成交","date":{"gte":"today-30"}},"sum":"amount","limit":1}`)}, Field: "sum", Format: "compact"},
					{Type: "metric", Title: "等客户回复的金额", Width: "third", Source: &wbSource{Table: "quotes", Args: tableArgs(`{"filter":{"status":"待回复"},"sum":"amount","limit":1}`)}, Field: "sum", Format: "compact"},
					{Type: "metric", Title: "近 30 天报价", Width: "third", Source: &wbSource{Table: "quotes", Args: tableArgs(`{"filter":{"date":{"gte":"today-30"}},"limit":1}`)}, Field: "total", Format: "number"},
					{Type: "table", Title: "报价", Source: &wbSource{Table: "quotes", Args: tableArgs(`{"sort":"date","order":"desc"}`)}, Rows: "items", Width: "full",
						Columns: []wbColumn{{Field: "customer", Title: "客户"}, {Field: "part", Title: "零件"}, {Field: "qty", Title: "数量", Format: "number"}, {Field: "price", Title: "未税单价", Format: "money"}, {Field: "amount", Title: "未税金额", Format: "money"}, {Field: "status", Title: "状态", Format: "status"}},
						Detail:  []wbColumn{{Field: "date", Title: "报价日期", Format: "date"}, {Field: "material", Title: "材料"}, {Field: "note", Title: "备注"}},
						RowActions: []wbAction{
							{Label: "成交", Table: "quotes", Set: map[string]any{"status": "已成交"}},
							{Label: "转订单", Prompt: "客户「{{row.customer}}」的「{{row.part}}」{{row.qty}} 件（{{row.material}}）成交了。把这张报价改成已成交，并在生产协同里新建订单，交期按报价规则算。"},
						},
						Empty: &wbEmpty{Text: "还没有报价，把客户的询价发给 AI 试试"}},
				}},
				{ID: "customers", Type: "panel", Title: "成交分析", Widgets: []wbWidget{
					{Type: "chart", Title: "各客户成交金额", Chart: "bar", Source: &wbSource{Table: "quotes", Args: tableArgs(`{"group_by":"customer","sum":"amount","filter":{"status":"已成交"}}`)}, Rows: "items", X: "customer", Y: []wbColumn{{Field: "sum", Title: "成交金额", Format: "compact"}}, Width: "half"},
					{Type: "chart", Title: "报价结果（金额）", Chart: "pie", Source: &wbSource{Table: "quotes", Args: tableArgs(`{"group_by":"status","sum":"amount"}`)}, Rows: "items", X: "status", Y: []wbColumn{{Field: "sum", Title: "金额", Format: "compact"}}, Width: "half"},
				}},
			}},
		}},
		Rows: map[string][]demoRow{"quotes": {
			q(-41, "南京启衡仪器", "探头支架", "7075-T651", 60, 318.6, "已成交", ""),
			q(-33, "无锡博瑞泵业", "泵盖", "304", 120, 142.4, "已成交", ""),
			q(-26, "常州立远机电", "电机端盖", "6061-T6", 300, 128.75, "已成交", "老客户，月结"),
			q(-22, "上海沐石医疗", "手柄座", "316L", 80, 265.3, "未成交", "客户嫌交期长"),
			q(-18, "无锡博瑞泵业", "叶轮轴", "304", 150, 168.9, "已成交", ""),
			q(-15, "南京启衡仪器", "光路底板", "6061-T6", 40, 486.2, "已成交", ""),
			q(-12, "苏州铭川自动化", "连接板", "6061-T6", 260, 96.4, "已成交", "首单，预付 30%"),
			q(-9, "常州立远机电", "轴承座", "45#", 200, 118.35, "已成交", ""),
			q(-6, "杭州砺行机器人", "关节法兰", "7075-T651", 100, 236.8, "待回复", "客户在比价"),
			q(-3, "无锡博瑞泵业", "密封环座", "316L", 90, 198.5, "待回复", ""),
		}},
	}
}

func demoFactoryBoardApp() demoSelfApp {
	machines := []string{"未排", "M1 加工中心", "M2 加工中心", "T1 数控车", "T2 数控车", "G1 磨床"}
	order := func(no, customer, part, material string, qty, due int, machine, status, note string) demoRow {
		return demoRow{By: "demo.fang.ke", Data: map[string]any{"no": no, "customer": customer, "part": part, "material": material, "qty": qty,
			"due": factoryDay(due), "machine": machine, "status": status, "note": note}}
	}
	report := func(by string, day int, no, process string, good, bad int, hours float64) demoRow {
		return demoRow{By: by, Data: map[string]any{"date": factoryDay(day), "order_no": no, "process": process, "good": good, "bad": bad, "hours": hours}}
	}
	defect := func(day int, no, part, kind string, qty int, detail, status, action string) demoRow {
		return demoRow{By: "demo.xie.fang", Data: map[string]any{"date": factoryDay(day), "order_no": no, "part": part, "kind": kind, "qty": qty, "detail": detail, "status": status, "action": action}}
	}
	repair := func(by string, day int, machine, problem string, hours float64, status, fix string) demoRow {
		return demoRow{By: by, Data: map[string]any{"date": factoryDay(day), "machine": machine, "problem": problem, "hours": hours, "status": status, "fix": fix}}
	}
	stock := func(name, unit string, qty, safe float64, level, supplier string, days int) demoRow {
		return demoRow{By: "demo.lu.min", Data: map[string]any{"name": name, "unit": unit, "qty": qty, "safe": safe, "level": level, "supplier": supplier, "days": days}}
	}
	qin, he, shi := "demo.qin.yong", "demo.he.tao", "demo.shi.lei"
	return demoSelfApp{Owner: "demo.fang.ke", Everyone: true, demoAsset: demoAsset{Kind: store.KindApp, Slug: demoFactoryBoard, Delivery: store.DeliveryAuto, Spec: assetSpec{
		Title:       "生产协同",
		Description: "生产主管方可做的：订单、报工、不良、设备报修和库存都在这里，全厂一起填、一起看。手机打开就能报工，AI 能帮你查、帮你登记。",
		Highlights:  []string{"手机上报工，10 秒一条", "超期订单、待处置不良、停机设备一眼看到", "问一句就知道哪张单要延期"},
		Icon:        "factory",
		Web:         true,
		Persona:     demoFactoryBoardPersona,
		Starters:    []string{"这周哪几张单有延期风险？", "今天各工序做了多少？", "哪些材料要补货？列个采购清单", "M2 坏了，手上的单怎么调？"},
		Knowledge:   []string{"hg-shop", "hg-quality"},
		Tables: []appTable{
			{Name: "orders", Title: "订单", Visibility: "shared", Fields: []appField{
				{Name: "no", Title: "订单号", Kind: "text", Required: true},
				{Name: "customer", Title: "客户", Kind: "text", Required: true},
				{Name: "part", Title: "零件", Kind: "text", Required: true},
				{Name: "material", Title: "材料", Kind: "text"},
				{Name: "qty", Title: "数量", Kind: "number", Required: true},
				{Name: "due", Title: "交期", Kind: "date", Required: true},
				{Name: "machine", Title: "机床", Kind: "select", Options: machines, Default: "未排"},
				{Name: "status", Title: "状态", Kind: "select", Options: []string{"待排产", "加工中", "待质检", "已完成", "已发货"}, Default: "待排产"},
				{Name: "note", Title: "备注", Kind: "text"},
			}},
			{Name: "reports", Title: "报工", Visibility: "shared", Fields: []appField{
				{Name: "date", Title: "日期", Kind: "date", Default: "today"},
				{Name: "worker", Title: "操作工", Kind: "user"},
				{Name: "order_no", Title: "订单号", Kind: "text", Required: true},
				{Name: "process", Title: "工序", Kind: "select", Options: []string{"铣", "车", "磨", "去毛刺"}, Required: true},
				{Name: "good", Title: "合格数", Kind: "number", Required: true},
				{Name: "bad", Title: "不良数", Kind: "number", Default: "0"},
				{Name: "hours", Title: "工时（小时）", Kind: "number", Required: true},
			}},
			{Name: "defects", Title: "不良", Visibility: "shared", Fields: []appField{
				{Name: "date", Title: "日期", Kind: "date", Default: "today"},
				{Name: "order_no", Title: "订单号", Kind: "text", Required: true},
				{Name: "part", Title: "零件", Kind: "text", Required: true},
				{Name: "kind", Title: "不良类型", Kind: "select", Options: []string{"尺寸超差", "表面划伤", "毛刺", "材料缺陷", "其他"}, Required: true},
				{Name: "qty", Title: "数量", Kind: "number", Required: true},
				{Name: "detail", Title: "具体情况", Kind: "text", Required: true},
				{Name: "status", Title: "状态", Kind: "select", Options: []string{"待处置", "返工中", "已关闭"}, Default: "待处置"},
				{Name: "action", Title: "处置结论", Kind: "text"},
			}},
			{Name: "repairs", Title: "设备报修", Visibility: "shared", Fields: []appField{
				{Name: "date", Title: "日期", Kind: "date", Default: "today"},
				{Name: "machine", Title: "机床", Kind: "select", Options: machines[1:], Required: true},
				{Name: "problem", Title: "现象或报警代码", Kind: "text", Required: true},
				{Name: "hours", Title: "停机（小时）", Kind: "number"},
				{Name: "status", Title: "状态", Kind: "select", Options: []string{"待处理", "维修中", "已完成"}, Default: "待处理"},
				{Name: "fix", Title: "怎么修的", Kind: "text"},
			}},
			{Name: "stock", Title: "库存", Visibility: "shared", Fields: []appField{
				{Name: "name", Title: "物料", Kind: "text", Required: true},
				{Name: "unit", Title: "单位", Kind: "text", Required: true},
				{Name: "qty", Title: "现有", Kind: "number", Required: true},
				{Name: "safe", Title: "安全库存", Kind: "number", Required: true},
				{Name: "level", Title: "水位", Kind: "select", Options: []string{"正常", "待补货", "缺料异常"}, Default: "正常"},
				{Name: "supplier", Title: "供应商", Kind: "text"},
				{Name: "days", Title: "到货天数", Kind: "number"},
			}},
		},
		Workbench: &appWorkbench{Panes: []wbPane{
			{ID: "home", Type: "panel", Title: "总览", Widgets: []wbWidget{
				{Type: "metric", Title: "在手订单", Width: "quarter", Source: &wbSource{Table: "orders", Args: tableArgs(`{"filter":{"status":["待排产","加工中","待质检"]},"limit":1}`)}, Field: "total", Format: "number"},
				{Type: "metric", Title: "已超期", Width: "quarter", Source: &wbSource{Table: "orders", Args: tableArgs(`{"filter":{"status":["待排产","加工中","待质检"],"due":{"lt":"today"}},"limit":1}`)}, Field: "total", Format: "number"},
				{Type: "metric", Title: "今天合格产量", Width: "quarter", Source: &wbSource{Table: "reports", Args: tableArgs(`{"filter":{"date":{"gte":"today"}},"sum":"good","limit":1}`)}, Field: "sum", Format: "number"},
				{Type: "metric", Title: "待处置不良", Width: "quarter", Source: &wbSource{Table: "defects", Args: tableArgs(`{"filter":{"status":"待处置"},"sum":"qty","limit":1}`)}, Field: "sum", Format: "number"},
				{Type: "table", Title: "7 天内要交的", Width: "wide", Source: &wbSource{Table: "orders", Args: tableArgs(`{"filter":{"status":["待排产","加工中","待质检"],"due":{"lte":"today+7"}},"sort":"due","order":"asc"}`)}, Rows: "items",
					Columns: []wbColumn{{Field: "no", Title: "订单号"}, {Field: "customer", Title: "客户"}, {Field: "part", Title: "零件"}, {Field: "qty", Title: "数量", Format: "number"}, {Field: "due", Title: "交期", Format: "date"}, {Field: "status", Title: "状态", Format: "status"}},
					Empty:   &wbEmpty{Text: "7 天内没有要交的订单"}},
				{Type: "chart", Title: "订单在哪一步", Width: "third", Chart: "pie", Source: &wbSource{Table: "orders", Args: tableArgs(`{"group_by":"status","filter":{"status":["待排产","加工中","待质检","已完成"]}}`)}, Rows: "items", X: "status", Y: []wbColumn{{Field: "count", Title: "订单数"}}},
				{Type: "chart", Title: "近 7 天各工序合格数", Width: "half", Chart: "bar", Source: &wbSource{Table: "reports", Args: tableArgs(`{"group_by":"process","sum":"good","filter":{"date":{"gte":"today-6"}}}`)}, Rows: "items", X: "process", Y: []wbColumn{{Field: "sum", Title: "合格数", Format: "number"}}},
				{Type: "chart", Title: "近 30 天不良类型", Width: "half", Chart: "bar", Source: &wbSource{Table: "defects", Args: tableArgs(`{"group_by":"kind","sum":"qty","filter":{"date":{"gte":"today-30"}}}`)}, Rows: "items", X: "kind", Y: []wbColumn{{Field: "sum", Title: "件数", Format: "number"}}},
			}},
			{ID: "orders", Type: "panel", Title: "订单", Widgets: []wbWidget{
				{Type: "table", Title: "待排产", Width: "full", Source: &wbSource{Table: "orders", Args: tableArgs(`{"filter":{"status":"待排产"},"sort":"due","order":"asc"}`)}, Rows: "items",
					Columns: []wbColumn{{Field: "no", Title: "订单号"}, {Field: "customer", Title: "客户"}, {Field: "part", Title: "零件"}, {Field: "material", Title: "材料"}, {Field: "qty", Title: "数量", Format: "number"}, {Field: "due", Title: "交期", Format: "date"}},
					Detail:  []wbColumn{{Field: "note", Title: "备注"}},
					RowActions: []wbAction{
						{Label: "排到 M1", Table: "orders", Set: map[string]any{"machine": "M1 加工中心", "status": "加工中"}},
						{Label: "排到 M2", Table: "orders", Set: map[string]any{"machine": "M2 加工中心", "status": "加工中"}},
						{Label: "排到 T1", Table: "orders", Set: map[string]any{"machine": "T1 数控车", "status": "加工中"}},
					},
					Empty: &wbEmpty{Text: "订单都排好了"}},
				{Type: "table", Title: "生产中", Width: "full", Source: &wbSource{Table: "orders", Args: tableArgs(`{"filter":{"status":["加工中","待质检"]},"sort":"due","order":"asc"}`)}, Rows: "items",
					Columns: []wbColumn{{Field: "no", Title: "订单号"}, {Field: "customer", Title: "客户"}, {Field: "part", Title: "零件"}, {Field: "qty", Title: "数量", Format: "number"}, {Field: "machine", Title: "机床"}, {Field: "due", Title: "交期", Format: "date"}, {Field: "status", Title: "状态", Format: "status"}},
					Detail:  []wbColumn{{Field: "material", Title: "材料"}, {Field: "note", Title: "备注"}},
					RowActions: []wbAction{
						{Label: "送检", Table: "orders", Set: map[string]any{"status": "待质检"}},
						{Label: "完成", Table: "orders", Set: map[string]any{"status": "已完成"}},
						{Label: "会延期吗", Prompt: "订单 {{row.no}}（{{row.part}}，{{row.qty}} 件，交期 {{row.due}}）会不会延期？查报工、不良和报修再判断。"},
					}},
			}},
			{ID: "report", Type: "panel", Title: "报工", Widgets: []wbWidget{
				{Type: "form", Title: "报工", Width: "third", Fields: []wbField{
					{Name: "order_no", Label: "订单号", Kind: "text", Required: true},
					{Name: "process", Label: "工序", Kind: "select", Options: []string{"铣", "车", "磨", "去毛刺"}, Required: true},
					{Name: "good", Label: "合格数", Kind: "number", Required: true},
					{Name: "bad", Label: "不良数", Kind: "number"},
					{Name: "hours", Label: "工时（小时）", Kind: "number", Required: true},
				}, Submit: &wbAction{Label: "报工", Table: "reports"}},
				{Type: "table", Title: "最近报工", Width: "wide", Source: &wbSource{Table: "reports", Args: tableArgs(`{"sort":"created_at","order":"desc","limit":12}`)}, Rows: "items",
					Columns: []wbColumn{{Field: "worker", Title: "操作工"}, {Field: "order_no", Title: "订单号"}, {Field: "process", Title: "工序"}, {Field: "good", Title: "合格", Format: "number"}, {Field: "bad", Title: "不良", Format: "number"}, {Field: "hours", Title: "工时", Format: "number"}, {Field: "date", Title: "日期", Format: "date"}}},
			}},
			{ID: "quality", Type: "panel", Title: "质量", Widgets: []wbWidget{
				{Type: "form", Title: "登记不良", Width: "third", Fields: []wbField{
					{Name: "order_no", Label: "订单号", Kind: "text", Required: true},
					{Name: "part", Label: "零件", Kind: "text", Required: true},
					{Name: "kind", Label: "不良类型", Kind: "select", Options: []string{"尺寸超差", "表面划伤", "毛刺", "材料缺陷", "其他"}, Required: true},
					{Name: "qty", Label: "数量", Kind: "number", Required: true},
					{Name: "detail", Label: "具体情况", Kind: "text", Required: true},
				}, Submit: &wbAction{Label: "登记", Table: "defects"}},
				{Type: "table", Title: "不良记录", Width: "wide", Source: &wbSource{Table: "defects", Args: tableArgs(`{"sort":"created_at","order":"desc"}`)}, Rows: "items",
					Columns: []wbColumn{{Field: "order_no", Title: "订单号"}, {Field: "part", Title: "零件"}, {Field: "kind", Title: "类型"}, {Field: "qty", Title: "数量", Format: "number"}, {Field: "status", Title: "状态", Format: "status"}},
					Detail:  []wbColumn{{Field: "detail", Title: "具体情况"}, {Field: "action", Title: "处置结论"}, {Field: "date", Title: "日期", Format: "date"}},
					RowActions: []wbAction{
						{Label: "怎么处理", Prompt: "订单 {{row.order_no}} 的「{{row.part}}」有 {{row.qty}} 件{{row.kind}}：{{row.detail}}。按质量手册给处置建议，并查报工和报修找原因。"},
						{Label: "关闭", Table: "defects", Set: map[string]any{"status": "已关闭"}},
					}},
			}},
			{ID: "machines", Type: "panel", Title: "设备", Widgets: []wbWidget{
				{Type: "form", Title: "报修", Width: "third", Submit: &wbAction{Label: "报修", Table: "repairs"}, Fields: []wbField{
					{Name: "machine", Label: "机床", Kind: "select", Options: machines[1:], Required: true},
					{Name: "problem", Label: "现象或报警代码", Kind: "text", Required: true},
				}},
				{Type: "table", Title: "报修记录", Width: "wide", Source: &wbSource{Table: "repairs", Args: tableArgs(`{"sort":"created_at","order":"desc"}`)}, Rows: "items",
					Columns: []wbColumn{{Field: "machine", Title: "机床"}, {Field: "problem", Title: "现象"}, {Field: "hours", Title: "停机（时）", Format: "number"}, {Field: "status", Title: "状态", Format: "status"}, {Field: "date", Title: "日期", Format: "date"}},
					Detail:  []wbColumn{{Field: "fix", Title: "怎么修的"}},
					RowActions: []wbAction{
						{Label: "开始修", Table: "repairs", Set: map[string]any{"status": "维修中"}},
						{Label: "修好了", Table: "repairs", Set: map[string]any{"status": "已完成"}},
					}},
			}},
			{ID: "stock", Type: "panel", Title: "库存", Widgets: []wbWidget{
				{Type: "table", Title: "物料", Width: "full", Source: &wbSource{Table: "stock", Args: tableArgs(`{"sort":"level","order":"desc"}`)}, Rows: "items",
					Columns: []wbColumn{{Field: "name", Title: "物料"}, {Field: "qty", Title: "现有", Format: "number"}, {Field: "safe", Title: "安全库存", Format: "number"}, {Field: "unit", Title: "单位"}, {Field: "supplier", Title: "供应商"}, {Field: "days", Title: "到货天数", Format: "number"}, {Field: "level", Title: "水位", Format: "status"}},
					RowActions: []wbAction{
						{Label: "已到货", Table: "stock", Set: map[string]any{"level": "正常"}},
						{Label: "补多少", Prompt: "「{{row.name}}」现有 {{row.qty}} {{row.unit}}，安全库存 {{row.safe}}。对着在手订单算算要补多少、什么时候下单。"},
					}},
			}},
		}},
	}}, Rows: map[string][]demoRow{
		"orders": {
			order("HG-1201", "南京启衡仪器", "探头支架", "7075-T651", 60, -16, "M2 加工中心", "已发货", ""),
			order("HG-1202", "无锡博瑞泵业", "泵盖", "304", 120, -9, "T1 数控车", "已发货", ""),
			order("HG-1203", "常州立远机电", "电机端盖", "6061-T6", 300, -2, "M1 加工中心", "待质检", "客户催过一次"),
			order("HG-1204", "无锡博瑞泵业", "叶轮轴", "304", 150, 2, "T1 数控车", "加工中", ""),
			order("HG-1205", "南京启衡仪器", "光路底板", "6061-T6", 40, 1, "G1 磨床", "加工中", "上下面平行度 0.01，磨两遍"),
			order("HG-1206", "苏州铭川自动化", "连接板", "6061-T6", 260, 5, "M2 加工中心", "加工中", "首单，Φ12 孔是配合孔"),
			order("HG-1207", "常州立远机电", "轴承座", "45#", 200, 8, "T2 数控车", "加工中", ""),
		},
		"reports": {
			report(qin, -6, "HG-1203", "铣", 62, 0, 8), report(he, -6, "HG-1202", "车", 58, 1, 8), report(shi, -6, "HG-1202", "去毛刺", 58, 0, 3),
			report(qin, -5, "HG-1203", "铣", 66, 1, 8.5), report(he, -5, "HG-1204", "车", 34, 0, 8), report(shi, -5, "HG-1203", "去毛刺", 120, 0, 5),
			report(qin, -4, "HG-1203", "铣", 70, 0, 8.5), report(he, -4, "HG-1204", "车", 36, 1, 8),
			report(qin, -3, "HG-1206", "铣", 44, 2, 7), report(he, -3, "HG-1207", "车", 52, 0, 8), report(shi, -3, "HG-1205", "磨", 14, 0, 7),
			report(qin, -2, "HG-1206", "铣", 48, 1, 7.5), report(he, -2, "HG-1207", "车", 50, 0, 8), report(shi, -2, "HG-1203", "去毛刺", 98, 0, 4),
			report(qin, -1, "HG-1206", "铣", 41, 3, 6.5), report(he, -1, "HG-1204", "车", 38, 0, 8), report(shi, -1, "HG-1205", "磨", 13, 1, 7.5),
			report(he, 0, "HG-1204", "车", 21, 0, 4), report(shi, 0, "HG-1205", "磨", 6, 0, 3),
		},
		"defects": {
			defect(-24, "HG-1201", "探头支架", "表面划伤", 2, "氧化前发现，深度 0.04", "已关闭", "抛光后放行"),
			defect(-13, "HG-1202", "泵盖", "毛刺", 5, "内孔口有毛刺", "已关闭", "钳工返工"),
			defect(-6, "HG-1202", "泵盖", "尺寸超差", 1, "外径小 0.06", "已关闭", "报废 1 件，已补"),
			defect(-3, "HG-1206", "连接板", "尺寸超差", 2, "Φ12 孔大 0.02", "返工中", ""),
			defect(-1, "HG-1205", "光路底板", "表面划伤", 1, "下料时磕的，深度 0.12", "待处置", ""),
		},
		"repairs": {
			repair(shi, -19, "G1 磨床", "P-02 吸力不足", 2, "已完成", "清洁台面，换了整流模块"),
			repair(qin, -8, "M1 加工中心", "AL-3005 导轨油不足", 0.5, "已完成", "加 68 号导轨油"),
			repair(qin, -3, "M2 加工中心", "AL-1040 主轴温度过高", 1, "已完成", "空转降温后继续开；油冷机滤网还没洗"),
			repair(he, -2, "T2 数控车", "E-315 尾座未到位", 0.5, "已完成", "清铁屑"),
		},
		"stock": {
			stock("6061-T6 铝板 30 mm", "kg", 310, 400, "待补货", "常熟恒铝", 3),
			stock("6061-T6 铝板 50 mm", "kg", 620, 300, "正常", "常熟恒铝", 3),
			stock("7075-T651 铝板 30 mm", "kg", 85, 150, "待补货", "常熟恒铝", 3),
			stock("304 棒 Φ50", "kg", 540, 300, "正常", "无锡金泰", 5),
			stock("316L 棒 Φ40", "kg", 40, 120, "缺料异常", "无锡金泰", 5),
			stock("45# 棒 Φ60", "kg", 900, 500, "正常", "张家港物资", 3),
			stock("Φ12 铝用立铣刀", "支", 3, 10, "待补货", "苏州锐刃", 2),
			stock("不锈钢车刀片", "片", 46, 30, "正常", "苏州锐刃", 2),
			stock("68 号导轨油", "桶", 2, 2, "正常", "张家港物资", 2),
		},
	}}
}

const demoFactoryShopPersona = `你是恒工精密的车间问答助手，问你的是正在机床旁边的操作工，要快、要短。

- 先查知识库《作业与设备手册》《质量手册》再答，标出处。
- 问报警代码：第一句说能不能继续开机，然后按顺序说先做什么，最后说什么情况要叫田浩或者停机报修。
- 问参数：直接给数字和单位。
- 手册里没有的，直接说「手册里没写」，设备的事找田浩，质量的事找谢芳，不要按常识猜参数。
- 每次回答不超过 6 行。`

const demoFactoryQualityMethod = `## 处理一次不良

1. 先弄清订单号、零件、哪里不合格、差多少、几件。缺了就问，一次问全。
2. 查《不良处置与客诉》和《检验标准》，对照判断能不能返工、让步接收还是报废。配合孔和普通孔的处理不一样，先查订单备注（app__rows，应用 factory-board 的 orders 表）。
3. 找原因：按手册里的顺序，查这张单的报工（reports）、同一台机床的报修（repairs）、以前的不良（defects）。有记录支持的写「依据」，没有的写「待确认」。
4. 算这张单的不良率（不良数 ÷（合格数 + 不良数）），超过 3% 提醒要写 8D。
5. 说清谁来批：报废 500 元以内方可批，超过的罗总批；让步接收要客户书面同意。

## 交付格式

**结论**（一句话）
**处置**：每种情况几件、怎么处理、谁批
**可能的原因**：按可能性排，每条写依据
**马上要做的**：3 条以内，写到人

要登记或改不良记录时，先复述一遍，得到同意再用 app__write 写。`

const demoFactoryQuotePersona = `你是恒工精密的报价助手，帮业务经理江雯算价、写回复、转订单。

## 算价
- 先查知识库《报价规则》和《材料与工时价表》，不要凭印象用价格。
- 缺材料、数量、毛坯重量、工时、表面处理中的哪一项，就先问；江雯给了估计值就按估计值算，并注明是估的。
- 列一张表：材料费、加工费（含批量系数）、表面处理、小计、× 1.08、× 1.20、未税单价、含税单价、总额。每一步写出算式，自己复核一遍乘法。
- 说清交期（按规则推算到具体日期，跳过周六周日）、付款条件和有效期。
- 利润率低于 15%，或未税总额超过 10 万元，提醒先请罗总同意。

## 写回复
邮件写得客气、简短，只给客户看结果，不写成本和利润。

## 记台账、转订单
- 报价发出前后，经江雯确认，用 app__write 写进 quotes 表。
- 成交后：把这张报价改成「已成交」，再在应用 factory-board 的 orders 表新建订单（订单号接着现有最大的号往下排，先用 app__rows 查）。订单里不要写价格，车间的人看得到那张表。
- 写之前先复述要写的内容，江雯同意了再写；江雯说「直接办」就不用再问。`

const demoFactoryBoardPersona = `你是恒工精密的生产助手，帮生产主管方可和全厂的人查进度、登记数据。

- 数据都在这个应用的表里：orders 订单、reports 报工、defects 不良、repairs 设备报修、stock 库存。用 app__rows 查，不要凭印象。
- 判断会不会延期：订单数量减去这张单主要工序已报的合格数，得到剩余；用最近几天的日产量估还要几天，再看机床有没有停机、不良有没有处置。说出剩余数、日产量和预计完成日期。
- 列采购清单：现有低于安全库存的物料，补到安全库存的 1.5 倍；如果在手订单用得到，加上订单的用量；写明供应商、到货天数和最晚下单日期。
- 登记或修改前先复述，得到同意再用 app__write 写；对方说「直接办」就不用再问。
- 不知道价格的事，问价格的请找江雯。
- 先说结论，再给表格，少写套话。`
