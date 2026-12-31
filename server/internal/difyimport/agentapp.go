package difyimport

import (
	"errors"
	"regexp"
	"strings"

	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

// 新版的独立 Agent 应用（mode: agent）。配置在 agent_packages 里，没有画布，转成「智能体节点 → 回答」的对话流程。

// 提示词里用 [§tool:搜索/web_search§] 这样的标记提到工具、技能和知识库。
var mention = regexp.MustCompile(`\[§(\w+):([^§\]]*)§\]`)

func (c *converter) agentApp(pack dict) (*graph, dict, error) {
	soul := m(pack["soul"])
	if soul == nil {
		return nil, nil, errors.New("这个 Agent 应用没有配置内容")
	}
	c.res.Total, c.res.Converted = 1, 1
	features := m(soul["app_features"])
	if len(features) == 0 {
		features = m(soul["misc_legacy"])
	}
	start := dict{}
	c.features(features)
	c.followUp(start, features)
	start["opening"], start["suggestions"] = str(features["opening_statement"]), strs(features["suggested_questions"])

	fields, names := []any{}, map[string]bool{}
	for _, item := range list(soul["app_variables"]) {
		v := m(item)
		f := dict{"variable": v["name"], "label": v["name"], "type": v["type"], "required": v["required"], "default": v["default"]}
		if typ := str(v["type"]); typ == "string" || typ == "" {
			f["type"] = "paragraph"
		}
		names[str(v["name"])] = true
		fields = append(fields, c.startField("", f))
	}
	if len(fields) > 0 {
		start["fields"] = fields
	}

	system := mention.ReplaceAllString(str(m(soul["prompt"])["system_prompt"]), "$2")
	system = c.formText("", system, names)
	config := dict{"prompt": "{{sys.query}}", "memory": workflow.MaxMemory, "max_steps": 20, "model": "todo"}
	if strings.TrimSpace(system) != "" {
		config["system"] = system
	}
	if name := str(m(soul["model"])["model"]); name != "" {
		c.res.Models = append(c.res.Models, name)
		config["model"] = first(c.opts.Models[name], name)
	} else {
		c.report("", LevelTodo, "没有选模型")
	}

	tools := []any{}
	for _, item := range list(m(soul["tools"])["dify_tools"]) {
		v := m(item)
		if v["enabled"] != nil && !b(v["enabled"]) {
			continue
		}
		provider := first(str(v["provider_id"]), strings.Trim(str(v["plugin_id"])+"/"+str(v["provider"]), "/"))
		name := str(v["tool_name"])
		if strings.HasSuffix(provider, "time") {
			c.report("", LevelNote, "时间工具不用接：智能体节点本来就知道当前时间")
			continue
		}
		if name == "" {
			c.report("", LevelTodo, "智能体能用 %s 的全部工具：接成企业连接后，要在节点里逐个选上需要的", provider)
			continue
		}
		if t := c.agentTool("", provider, name); t != nil {
			tools = append(tools, t)
		}
	}
	if len(tools) > 0 {
		config["tools"] = tools
	}

	ids := []int64{}
	knowledge := m(soul["knowledge"])
	for _, set := range list(knowledge["sets"]) {
		for _, item := range list(m(set)["datasets"]) {
			id := str(m(item)["id"])
			if id == "" {
				continue
			}
			c.res.Datasets = append(c.res.Datasets, id)
			if kb := c.opts.Datasets[id]; kb > 0 {
				ids = append(ids, kb)
			} else {
				c.report("", LevelTodo, "知识库 %s（%s）还没有对应，要在智能体节点里选上", first(str(m(item)["name"]), str(m(set)["name"])), id)
			}
		}
	}
	if len(ids) > 0 {
		config["kb_ids"] = ids
	}

	// 剩下的能力依赖 Dify 自己的运行环境，逐项说清楚，不能悄悄丢掉。
	for _, x := range []struct {
		have bool
		text string
	}{
		{len(list(knowledge["spaces"])) > 0, "文件型知识空间没有导出内容，要把文件重新上传到知识库"},
		{len(list(m(soul["tools"])["cli_tools"])) > 0, "命令行工具没有导入：这类操作请改用「Agent」节点，在云端沙箱里执行"},
		{len(list(soul["config_skills"]))+len(list(pack["workspace_skills"])) > 0, "技能没有随文件导出，要把其中的说明写进系统提示词"},
		{len(list(soul["config_files"])) > 0, "附带的文件没有导出，要上传到知识库后选上"},
		{len(list(m(soul["human"])["contacts"]))+len(list(m(soul["human"])["tools"])) > 0, "找人协助的设置没有导入，要在流程里加「人工」节点"},
		{len(list(m(soul["env"])["variables"]))+len(list(m(soul["env"])["secret_refs"])) > 0, "环境变量和密钥没有导入；工具要用的凭据配在企业连接里"},
		{len(list(m(soul["memory"])["artifacts"])) > 0, "长期记忆的内容没有导入，这里只记得同一段对话"},
		{len(list(soul["call_agents"])) > 0, "调用其他 Agent 的设置没有导入：把对方也导入成流程后，用「工作流」节点调用"},
	} {
		if x.have {
			c.report("", LevelTodo, "%s", x.text)
		}
	}

	g := &graph{nodes: []workflow.Node{{ID: "start", Type: workflow.TypeStart}}}
	tail := "start"
	for _, n := range []struct {
		id, typ string
		config  dict
	}{{"assistant", workflow.TypeAssistant, config}, {"answer", workflow.TypeAnswer, dict{"text": "{{assistant.text}}"}}, {"end", workflow.TypeEnd, dict{"outputs": dict{}}}} {
		g.add(n.id, n.typ, n.config)
		g.edges = append(g.edges, workflow.Edge{From: tail, To: n.id})
		tail = n.id
		c.layout[n.id] = dict{"x": 300 * len(g.nodes), "y": 0}
	}
	return g, start, nil
}
