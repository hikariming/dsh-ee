// 工作流：画布编辑 → 试运行 → 单节点调试 → 发布 → 使用；对话、人工处理、触发器、密钥、共享审批、导入 Dify。
import fs from "node:fs";
import http from "node:http";
import { ADMIN_PW, BASE, api, assert, assertEq, login, newPage, shot, step, tag } from "../lib.mjs";

/** 工作流默认关闭，这个测试单独打开。 */
export const serverEnv = { DSH_EE_WORKFLOW: "on" };

const reply = (messages) => {
  const last = String(messages.at(-1).content);
  const system = String(messages[0].content);
  if (/改写成行为完全相同的 JavaScript/.test(system)) {
    // 第一次故意写错，服务端要实际运行后发现，让模型再改
    const source = `return { result: inputs.text.trim() + "${messages.length > 2 ? "——客服" : ""}" }`;
    return JSON.stringify({ source, tests: [{ inputs: { text: " 好 " }, output: { result: "好——客服" } }, { inputs: { text: "" }, output: { result: "——客服" } }] });
  }
  if (/你检查一份从 Dify/.test(system)) return JSON.stringify({ findings: [{ node: "", level: "note", message: "检查过了" }], edits: {} });
  if (/工作流编辑助手/.test(system)) {
    if (/是做什么的/.test(last)) return JSON.stringify({ summary: "这个流程回复客户问题", edits: {} });
    // 只交回改动的节点
    const draft = JSON.parse(last.slice(last.indexOf("现在的草稿：\n") + 7));
    const nodes = draft.nodes.filter((n) => n.type === "llm").map((n) => ({ ...n, config: { ...n.config, prompt: "更礼貌地回复 {{start.question}}" } }));
    return JSON.stringify({ summary: "改了提示词", edits: { nodes } });
  }
  if (/猜用户接下来最可能问/.test(system)) return JSON.stringify({ questions: ["多久能到", "要带什么"] });
  if (/脚本连接器/.test(system)) {
    // 第一版访问了没列出的主机，服务端执行测试时会拦下；第三次是界面上让它修真实的报错
    const { host } = JSON.parse(last.startsWith("{") ? last : String(messages[1].content)).资料.match(/(?<host>127\.0\.0\.1:\d+)/).groups;
    const fixing = /报错|出错/.test(String(messages[1].content));
    const path = fixing ? "find" : "missing";
    const url = messages.length > 2 || fixing ? `http://${host}/${path}` : "http://other.example.com/";
    return JSON.stringify({
      title: "订单系统", description: "查订单", hosts: [host], secrets: ["API_KEY"], setup: "找订单系统管理员要密钥", notes: "",
      tools: [{ name: "find_order", description: "按编号查订单", read_only: true, input_schema: { type: "object", properties: { id: { type: "string" } }, required: ["id"] }, source: `const r = await fetch("${url}", { query: { id: inputs.id }, headers: { "X-Key": secrets.API_KEY } }); if (!r.ok) throw new Error("订单系统返回 " + r.status); return await r.json()` }],
      tests: [{ tool: "find_order", inputs: { id: "1" }, responses: [{ status: 200, body: { state: "已发货" } }], output: { state: "已发货" } }],
    });
  }
  return `答：${last}`;
};

/** 假的订单系统：密钥对了才给查。 */
const fakeOrders = () =>
  http.createServer((req, res) => {
    const u = new URL(req.url, "http://x");
    res.statusCode = u.pathname !== "/find" ? 404 : req.headers["x-key"] === "order-key-123" ? 200 : 401;
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify({ id: u.searchParams.get("id"), state: "已发货" }));
  });

function fakeModel() {
  return http.createServer((req, res) => {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", async () => {
      if (req.url.endsWith("/models")) return res.end(JSON.stringify({ data: [{ id: "fake-1" }] }));
      const { messages, stream } = JSON.parse(body);
      const text = reply(messages);
      const usage = { prompt_tokens: 3, completion_tokens: 3, total_tokens: 6 };
      if (!stream) {
        res.setHeader("Content-Type", "application/json");
        return res.end(JSON.stringify({ choices: [{ message: { role: "assistant", content: text }, finish_reason: "stop" }], usage }));
      }
      res.setHeader("Content-Type", "text/event-stream");
      for (const part of text.match(/[\s\S]{1,6}/g)) {
        res.write(`data: ${JSON.stringify({ choices: [{ delta: { content: part } }] })}\n\n`);
        await new Promise((r) => setTimeout(r, 40));
      }
      res.end(`data: ${JSON.stringify({ choices: [{ delta: {}, finish_reason: "stop" }], usage })}\n\ndata: [DONE]\n\n`);
    });
  });
}

/** 本机操作都很快，等久了就是坏了。 */
async function open(t, opts) {
  const page = await newPage(t, opts);
  page.setDefaultTimeout(10_000);
  return page;
}

export default async function (t) {
  const model = fakeModel();
  const orders = fakeOrders();
  await new Promise((r) => model.listen(0, "127.0.0.1", r));
  await new Promise((r) => orders.listen(0, "127.0.0.1", r));
  try {
    const page = await open(t);
    await login(page, "admin", ADMIN_PW);
    if ((await api(page, "GET", "/api/workflows")).status === 404) return step("跳过：服务端没有打开 DSH_EE_WORKFLOW");
    const provider = await api(page, "POST", "/api/admin/providers", { name: `wf-${tag}`, vendor: "custom", base_url: `http://127.0.0.1:${model.address().port}/v1`, api_key: "sk-fake" });
    assertEq(provider.status, 201, "建上游");
    const models = await api(page, "POST", "/api/admin/models", { provider_id: provider.data.id, items: [{ name: `fake-${tag}`, upstream_model: "fake-1", display_name: "测试模型" }] });
    assert(models.status < 300, `建模型：${JSON.stringify(models.data)}`);
    for (const username of ["maker", "user2"]) assertEq((await api(page, "POST", "/api/admin/users", { username: `${username}-${tag}`, display_name: username, password: "workflow-pass-1", department: "客服部", monthly_token_limit: 1000000 })).status, 201, "建员工");

    const me = await open(t);
    await login(me, `maker-${tag}`, "workflow-pass-1");
    await me.locator("aside").getByRole("link", { name: "工作流" }).click();
    await me.getByText("还没有工作流").waitFor();

    // ---- 画布 ----
    await me.getByRole("button", { name: "新建工作流" }).click();
    await me.getByLabel("名称").fill("客服回复");
    await me.getByRole("dialog").getByRole("button", { name: "新建工作流" }).click();
    await me.waitForURL(/\/workflows\/\d+$/);
    const id = Number(me.url().split("/").at(-1));
    const card = (n) => me.locator(`[data-node="${n}"]`);
    const panel = me.locator("aside").last();
    await card("start").click();
    await panel.getByRole("button", { name: "添加输入项" }).click();
    await panel.getByLabel("输入 名称 1").fill("question");
    await panel.getByLabel("输入 显示名称 1").fill("客户问题");
    await panel.getByLabel("必填").check();
    await me.locator('[data-add="llm"]').click(); // 选中开始节点时，插到它和结束之间
    await card("llm").waitFor();
    await panel.getByLabel("提示词", { exact: true }).last().click();
    await panel.locator("textarea[aria-label=提示词]").fill("回复 ");
    await panel.locator("div", { has: me.locator("> textarea[aria-label=提示词]") }).last().getByRole("button", { name: "插入变量" }).click();
    await me.getByRole("menuitem", { name: "question" }).click();
    assertEq(await panel.locator("textarea[aria-label=提示词]").inputValue(), "回复 {{start.question}}", "插入变量");
    await card("end").click();
    await panel.getByRole("button", { name: "添加输出" }).click();
    await panel.getByLabel("输出 名称 1").fill("reply");
    await panel.getByLabel("输出 值 1").fill("{{llm.text}}");
    await me.getByRole("status").filter({ hasText: "已保存" }).waitFor();
    const saved = (await api(me, "GET", `/api/workflows/${id}`)).data;
    assertEq(JSON.stringify(saved.draft.edges), JSON.stringify([{ from: "start", to: "llm" }, { from: "llm", to: "end" }]), "插到中间后的连线");
    assertEq(saved.problems, undefined, "草稿没有问题");
    step("在画布上加节点、插变量，自动保存");

    // 拖动、撤销、重做、改 id
    const box = await card("llm").boundingBox();
    await me.mouse.move(box.x + 60, box.y + 20);
    await me.mouse.down();
    await me.mouse.move(box.x + 60, box.y + 160, { steps: 8 });
    await me.mouse.up();
    await card("llm").click();
    await panel.getByLabel("节点 ID").fill("writer");
    await panel.getByLabel("节点 ID").press("Enter");
    await card("writer").waitFor();
    await card("end").click();
    assertEq(await panel.getByLabel("输出 值 1").inputValue(), "{{writer.text}}", "改 id 后引用跟着改");
    await me.getByRole("button", { name: "撤销" }).click();
    await card("llm").waitFor();
    await me.getByRole("button", { name: "重做" }).click();
    await card("writer").waitFor();
    step("拖动节点、改 ID、撤销重做");

    // 从面板拖出一个条件节点，手动连线，再删掉
    await me.locator('[data-add="if"]').dragTo(me.locator(".react-flow__pane"), { targetPosition: { x: 260, y: 520 } });
    await card("if_1").waitFor();
    await me.locator(".react-flow__controls-fitview").click();
    await me.waitForTimeout(500); // 等画布缩放停下
    const from = await card("start").locator(".react-flow__handle-right").boundingBox();
    const to = await card("if_1").locator(".react-flow__handle-left").boundingBox();
    await me.mouse.move(from.x + 4, from.y + 4);
    await me.mouse.down();
    await me.mouse.move(to.x + 4, to.y + 4, { steps: 10 });
    await me.mouse.up();
    await me.waitForFunction(() => document.querySelectorAll(".react-flow__edge").length === 3);
    await card("if_1").getByText("不满足").waitFor();
    await shot(me, "workflow-canvas");
    await card("if_1").click();
    await panel.getByRole("button", { name: "删除节点" }).click();
    await me.waitForFunction(() => document.querySelectorAll(".react-flow__edge").length === 2);
    step("从面板拖入节点、连线、删除");

    // ---- 试运行与调试 ----
    await me.getByRole("button", { name: "试运行" }).click();
    await panel.getByLabel("客户问题").fill("怎么退货");
    await panel.getByRole("button", { name: "开始", exact: true }).click();
    await panel.getByText("成功").first().waitFor();
    await panel.locator("pre", { hasText: "答：回复 怎么退货" }).first().waitFor();
    await me.locator('[data-node="writer"][data-status="succeeded"]').waitFor();
    await shot(me, "workflow-run");
    await card("writer").click();
    await panel.getByRole("tab", { name: "调试" }).click();
    assert((await panel.getByLabel("start 的模拟结果").inputValue()).includes("怎么退货"), "模拟结果取自最近的试运行");
    await panel.getByLabel("start 的模拟结果").fill('{"question":"单独调试"}');
    await panel.getByRole("button", { name: "运行这个节点" }).click();
    await panel.locator("pre", { hasText: "答：回复 单独调试" }).first().waitFor({ state: "attached" });
    step("试运行显示每个节点的结果，单节点调试");

    // ---- 助手 ----
    await me.getByRole("button", { name: "助手" }).click();
    await panel.getByLabel("要改什么").fill("语气礼貌一点");
    const prompt = async () => {
      await me.getByRole("status").filter({ hasText: "已保存" }).waitFor();
      return (await api(me, "GET", `/api/workflows/${id}`)).data.draft.nodes.find((n) => n.type === "llm").config.prompt;
    };
    const original = await prompt();
    await panel.getByRole("button", { name: "发送" }).click();
    await panel.getByText("改了提示词").waitFor();
    await me.waitForTimeout(1500); // 等自动保存开始
    assertEq(await prompt(), "更礼貌地回复 {{start.question}}", "助手的修改直接进草稿");
    await shot(me, "workflow-assist");
    await panel.getByLabel("要改什么").fill("这个流程是做什么的");
    await panel.getByLabel("要改什么").press("Enter");
    await panel.getByText("这个流程回复客户问题").waitFor();
    assertEq(await panel.locator("[data-assist-step]").count(), 2, "对话保留");
    await me.getByRole("button", { name: "撤销", exact: true }).click();
    await me.waitForTimeout(1500);
    assertEq(await prompt(), original, "能撤销助手的修改");
    step("用对话改流程：直接生效、能追问、能撤销");

    // ---- 发布与使用 ----
    const publish = async (note) => {
      await me.getByRole("button", { name: "发布", exact: true }).click();
      await me.getByRole("dialog").getByRole("textbox").fill(note);
      await me.getByRole("dialog").getByRole("button", { name: "发布", exact: true }).click();
    };
    await publish("第一版");
    await me.getByText("已发布 v1").first().waitFor();
    const manage = async (name) => {
      await me.getByRole("button", { name: "管理", exact: true }).click();
      await me.getByRole("menuitem", { name }).click();
    };
    await manage("版本");
    await panel.getByText("第一版").waitFor();

    await manage("触发器");
    await panel.getByRole("button", { name: "添加触发器" }).click();
    await panel.getByLabel("类型").selectOption("webhook");
    await panel.getByLabel("触发器名称").fill("外部系统");
    await panel.getByRole("button", { name: "保存" }).click();
    const hook = await panel.locator("pre").first().innerText();
    const hooked = await fetch(BASE + new URL(hook).pathname, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ question: "来自外部" }) });
    assertEq(hooked.status, 202, "webhook 触发");

    await manage("API 调用");
    await panel.getByLabel("用途").fill("客服系统");
    await panel.getByLabel("沿用的 Dify 密钥（可不填）").fill("app-oldkey1234567890abcdef");
    await panel.getByRole("button", { name: "创建密钥" }).click();
    await panel.getByText("客服系统").waitFor();
    const viaApi = await fetch(`${BASE}/v1/workflows/run`, { method: "POST", headers: { Authorization: "Bearer app-oldkey1234567890abcdef", "Content-Type": "application/json" }, body: JSON.stringify({ inputs: { question: "旧密钥" }, response_mode: "blocking", user: "u" }) });
    assertEq((await viaApi.json()).data.outputs.reply, "答：回复 旧密钥", "沿用 Dify 密钥调用");

    await manage("密钥");
    await panel.getByLabel("密钥名称").fill("token");
    await panel.getByLabel("密钥内容").fill("super-secret-value");
    await panel.getByRole("button", { name: "保存" }).click();
    await panel.getByText("token", { exact: true }).waitFor();
    assert(!(await me.content()).includes("super-secret-value"), "页面不显示密钥原文");

    await manage("对比测试");
    await panel.getByLabel("对比测试").fill(JSON.stringify([{ inputs: { question: "a" }, outputs: { reply: "答：回复 a" } }, { inputs: { question: "b" }, outputs: { reply: "旧答案" } }]));
    await panel.getByRole("button", { name: "开始对比" }).click();
    await panel.getByText("2 条里有 1 条通过").waitFor();
    await shot(me, "workflow-tests");
    step("版本、webhook、沿用 Dify 密钥、密钥管理、对比测试");

    // ---- 共享 ----
    await manage("共享");
    await panel.getByRole("button", { name: "申请共享 v1" }).click();
    await panel.getByText("v1 等待批准。").waitFor();
    await page.goto(`${BASE}/workflows?tab=shares`);
    await page.locator("[data-share]").getByRole("button", { name: "同意" }).click();
    await page.getByText("没有待批准的共享").waitFor();
    const other = await open(t);
    await login(other, `user2-${tag}`, "workflow-pass-1");
    await other.goto(`${BASE}/workflows`);
    await other.getByRole("link", { name: "客服回复" }).click();
    await other.getByLabel("客户问题").fill("同事来问");
    await other.getByRole("button", { name: "运行", exact: true }).click();
    await other.locator("pre", { hasText: "答：回复 同事来问" }).first().waitFor();
    await shot(other, "workflow-use");
    step("共享经管理员批准后，同事能运行");

    // ---- 对话 + 人工处理 ----
    const chat = await api(me, "POST", "/api/workflows", {
      name: "对话助手",
      mode: "chat",
      draft: {
        version: 1,
        nodes: [
          { id: "start", type: "start", config: { opening: "你好，有什么可以帮你？", suggestions: ["怎么开发票"] } },
          { id: "llm", type: "llm", config: { model: `fake-${tag}`, prompt: "{{sys.query}}", memory: 5 } },
          { id: "answer", type: "answer", config: { text: "{{llm.text}}" } },
          { id: "ask", type: "human", config: { title: "要转人工吗", fields: [{ name: "phone", label: "电话", type: "text", required: true }], actions: [{ id: "yes", label: "转人工" }, { id: "no", label: "不用" }] } },
          { id: "bye", type: "answer", config: { text: "会打给 {{ask.values.phone}}" } },
          { id: "end", type: "end", config: { outputs: {} } },
        ],
        edges: [{ from: "start", to: "llm" }, { from: "llm", to: "answer" }, { from: "answer", to: "ask" }, { from: "ask", to: "bye", when: "yes" }, { from: "ask", to: "end", when: "no" }, { from: "bye", to: "end" }],
      },
    });
    assertEq(chat.status, 201, "建对话流程");
    await me.goto(`${BASE}/workflows/${chat.data.id}`);
    await publish("");
    await me.getByText("已发布 v1").first().waitFor();
    await me.goto(`${BASE}/workflows/${chat.data.id}/use`);
    await me.getByText("你好，有什么可以帮你？").waitFor();
    await me.getByRole("button", { name: "怎么开发票" }).click();
    await me.getByText("答：怎么开发票").waitFor();
    await me.getByLabel("电话").fill("10086");
    await shot(me, "workflow-chat");
    await me.getByRole("button", { name: "转人工" }).click();
    await me.getByText("会打给 10086").waitFor();
    await me.locator('[data-message][data-status="succeeded"]').waitFor();
    await me.getByLabel("消息").fill("第二个问题");
    await me.getByLabel("消息").press("Enter");
    await me.getByText("答：第二个问题").waitFor();
    // 换到待办页处理
    await me.goto(`${BASE}/workflows?tab=tasks`);
    await me.locator('[data-task="ask"]').getByLabel("电话").fill("10010");
    await me.locator('[data-task="ask"]').getByRole("button", { name: "转人工" }).click();
    await me.getByText("没有等你处理的事").waitFor();
    step("对话流式回答、中途填表、待办页处理");

    // ---- 图表、SVG、表单 ----
    const rich = ["```echarts", '{"xAxis":{"data":["甲","乙"]},"yAxis":{},"series":[{"type":"bar","data":[1,2]}]}', "```", '<svg viewBox="0 0 10 10"><script>window.hacked=1</script><rect width="10" height="10"/></svg>', '<form data-format="json"><label for="city">城市</label><input type="text" name="city" /><button>提交</button></form>'].join("\n");
    const cards = await api(me, "POST", "/api/workflows", {
      name: "富文本",
      mode: "chat",
      draft: { version: 1, nodes: [{ id: "start", type: "start", config: { opening: rich } }, { id: "answer", type: "answer", config: { text: "收到 {{sys.query}}" } }, { id: "end", type: "end", config: { outputs: {} } }], edges: [{ from: "start", to: "answer" }, { from: "answer", to: "end" }] },
    });
    assertEq(cards.status, 201, "建富文本流程");
    await me.goto(`${BASE}/workflows/${cards.data.id}`);
    await publish("");
    await me.getByText("已发布 v1").first().waitFor();
    await me.goto(`${BASE}/workflows/${cards.data.id}/use`);
    await me.locator("[data-chart] canvas").waitFor();
    assert(await me.getByAltText("SVG 图片").evaluate((e) => e.decode().then(() => e.naturalWidth > 0)), "SVG 显示出来");
    await me.getByLabel("city").fill("杭州");
    await shot(me, "workflow-rich");
    await me.getByRole("button", { name: "提交" }).click();
    await me.getByText('收到 {"city":"杭州"}').waitFor();
    assertEq(await me.evaluate(() => window.hacked), undefined, "回答里的脚本不执行");
    step("回答里的图表、SVG 和表单");

    // ---- 循环体 ----
    await me.goto(`${BASE}/workflows/${id}`);
    await card("writer").click();
    await me.locator('[data-add="iterate"]').click();
    await card("iterate").dblclick();
    await card("iterate_start").click();
    await me.locator('[data-add="template"]').click();
    await panel.getByRole("button", { name: "插入变量" }).click();
    await me.getByRole("menuitem", { name: "item" }).click();
    await me.getByRole("navigation", { name: "当前位置" }).getByRole("button", { name: "主流程" }).click();
    await card("iterate").waitFor();
    await me.getByRole("status").filter({ hasText: "已保存" }).waitFor();
    const nested = (await api(me, "GET", `/api/workflows/${id}`)).data.draft.nodes.find((n) => n.id === "iterate").config.body;
    assertEq(nested.nodes.find((n) => n.id === "template").config.template, "{{iter.item}}", "循环体里能引用当前项");
    step("打开循环体编辑");

    // ---- 冲突 ----
    const again = (await api(me, "GET", `/api/workflows/${id}`)).data;
    await api(me, "PUT", `/api/workflows/${id}`, { name: again.name, description: "别处改的", draft: again.draft, layout: again.layout, revision: again.revision });
    await me.getByRole("button", { name: "自动整理" }).click();
    await me.getByText("草稿在别的窗口改过").waitFor();
    assertEq((await api(me, "GET", `/api/workflows/${id}`)).data.description, "别处改的", "冲突时不覆盖");
    step("别处改过时不覆盖");

    // ---- 导入 ----
    me.on("dialog", (d) => void d.accept());
    await me.goto(`${BASE}/workflows`);
    await me.getByRole("button", { name: "从 Dify 导入" }).click();
    await me.getByLabel("DSL 文件").setInputFiles({ name: "a.yml", mimeType: "text/yaml", buffer: fs.readFileSync(new URL("../fixtures/dify-workflow.yml", import.meta.url)) });
    await me.getByText("转换了 2 / 3 个节点，1 段代码由模型改写，0 处要处理").waitFor();
    await me.getByLabel("负责改写和检查的模型").waitFor();
    await me.getByLabel("gpt-4o 对应到").click();
    await me.getByRole("option", { name: /测试模型/ }).click();
    await shot(me, "workflow-import");
    await me.getByRole("dialog").getByRole("button", { name: "导入", exact: true }).click();
    await me.waitForURL(/\/workflows\/\d+$/);
    await me.getByText("写回复").first().waitFor();
    await me.getByRole("button", { name: "试运行" }).click();
    await panel.getByLabel("工单内容").fill("坏了");
    await panel.getByRole("button", { name: "开始", exact: true }).click();
    await panel.locator("pre", { hasText: "答：请回复：坏了——客服" }).first().waitFor();
    await shot(me, "workflow-imported");
    await me.emulateMedia({ colorScheme: "dark" });
    await me.waitForTimeout(600); // 等颜色过渡走完
    await shot(me, "workflow-dark");
    step("导入 Dify 流程：模型改写 Python 并核对，直接跑通");

    // ---- 调用其他工作流 ----
    const outer = await api(me, "POST", "/api/workflows", { name: "外层流程", mode: "workflow", draft: { version: 1, nodes: [{ id: "start", type: "start", config: { fields: [{ name: "q", label: "问题", type: "text" }] } }, { id: "end", type: "end", config: { outputs: {} } }], edges: [{ from: "start", to: "end" }] } });
    await me.goto(`${BASE}/workflows/${outer.data.id}`);
    await card("start").click();
    await me.locator('[data-add="workflow"]').click();
    await panel.getByRole("combobox", { name: "工作流" }).click();
    await me.getByRole("option", { name: /客服回复/ }).click();
    await panel.getByLabel("question", { exact: true }).fill("{{start.q}}");
    await card("end").click();
    await panel.getByRole("button", { name: "添加输出" }).click();
    await panel.getByLabel("输出 名称 1").fill("out");
    await panel.getByLabel("输出 值 1").fill("{{workflow.reply}}");
    await me.getByRole("status").filter({ hasText: "已保存" }).waitFor();
    await me.getByRole("button", { name: "试运行" }).click();
    await panel.getByLabel("问题", { exact: true }).fill("套娃");
    await panel.getByRole("button", { name: "开始", exact: true }).click();
    await panel.locator("pre", { hasText: "答：回复 套娃" }).first().waitFor();
    await shot(me, "workflow-sub");
    step("用工作流节点调用另一个工作流");

    // ---- 公开网页和追问 ----
    const open1 = await api(me, "POST", "/api/workflows", {
      name: "旅行问答", mode: "chat",
      draft: { version: 1, nodes: [{ id: "start", type: "start", config: { opening: "想去哪里？", follow_up: { model: `fake-${tag}` } } }, { id: "llm", type: "llm", config: { model: `fake-${tag}`, prompt: "{{sys.query}}" } }, { id: "answer", type: "answer", config: { text: "{{llm.text}}" } }, { id: "end", type: "end", config: { outputs: {} } }], edges: [{ from: "start", to: "llm" }, { from: "llm", to: "answer" }, { from: "answer", to: "end" }] },
    });
    await me.goto(`${BASE}/workflows/${open1.data.id}`);
    await publish("");
    await me.getByText("已发布 v1").first().waitFor();
    await manage("网页");
    await panel.getByRole("button", { name: "任何人（免登录）" }).click();
    await panel.getByLabel("允许嵌入的网站").fill("https://www.example.com");
    await panel.getByRole("button", { name: "申请发布版本 1" }).click();
    await panel.getByText("版本 1 的申请等管理员批准。").waitFor();
    const site = (await api(me, "GET", `/api/workflows/${open1.data.id}/site`)).data;
    const guest = await open(t);
    await guest.goto(site.url.replace(/^https?:\/\/[^/]+/, BASE));
    await guest.getByText("这个页面不存在，或已经关闭。").waitFor();
    await page.goto(`${BASE}/workflows?tab=shares`);
    await page.locator("[data-site]").getByRole("button", { name: "同意" }).click();
    await page.locator("[data-site]").waitFor({ state: "detached" });
    const csp = (await guest.reload()).headers()["content-security-policy"]; // 批准前打开过，不能沿用缓存里的旧响应头
    assert(/frame-ancestors[^;]*https:\/\/www\.example\.com/.test(csp ?? ""), `只对批准的网站放开嵌入：${csp}`);
    await guest.getByText("想去哪里？").waitFor();
    await guest.getByLabel("消息").fill("杭州");
    await guest.getByLabel("消息").press("Enter");
    await guest.getByText("答：杭州").waitFor();
    await guest.locator("[data-follow-up]").getByText("多久能到").click();
    await guest.getByText("答：多久能到").waitFor();
    await shot(guest, "workflow-site");
    await guest.reload();
    await guest.getByRole("button", { name: "杭州", exact: true }).click();
    await guest.getByText("答：杭州").waitFor(); // 同一个浏览器回来还看得到自己的对话
    step("公开网页：批准后免登录使用，推荐追问，刷新后对话还在");

    // ---- 协作、网页可见范围、转让、停用 ----
    const flow = `${BASE}/workflows/${open1.data.id}`;
    await manage("协作与转让");
    await panel.getByLabel("同事的用户名").fill(`user2-${tag}`);
    await panel.getByRole("button", { name: "添加", exact: true }).click();
    await panel.locator("[data-members]").getByText(`user2-${tag}`).waitFor();
    await other.goto(flow);
    await other.getByText("由 maker 发布").waitFor();
    assertEq(await other.getByRole("button", { name: "发布", exact: true }).count(), 0, "协作者没有发布按钮");
    await other.getByRole("button", { name: "管理", exact: true }).click();
    assertEq(await other.getByRole("menuitem").count(), 3, "协作者只有运行记录、版本和对比测试");
    await other.keyboard.press("Escape");
    await other.locator('[data-node="llm"]').click();
    await other.locator("aside").last().locator("textarea[aria-label=提示词]").fill("协作者改的 {{sys.query}}");
    await other.getByRole("status").filter({ hasText: "已保存" }).waitFor();
    await me.goto(flow);
    await me.getByRole("button", { name: "发布", exact: true }).click();
    await me.locator("[data-edited-by]").getByText("user2 改过这份草稿").waitFor();
    await me.locator("[data-edited-by]").getByText("修改", { exact: false }).last().waitFor();
    await shot(me, "workflow-edited-by");
    await me.getByRole("dialog").getByRole("button", { name: "发布", exact: true }).click();
    await me.getByText("已发布 v2").first().waitFor();
    step("协作者能改草稿，所有者看清改动后才发布");

    await manage("网页");
    await panel.getByRole("button", { name: "指定范围" }).click();
    await shot(me, "workflow-site-scope");
    await panel.getByRole("button", { name: "全体员工" }).click();
    assertEq(await panel.getByLabel("允许嵌入的网站").count(), 0, "要登录的网页不能嵌入");
    await panel.getByRole("button", { name: "申请发布版本 2" }).click();
    await panel.getByText("版本 2 的申请等管理员批准。").waitFor();
    await page.goto(`${BASE}/workflows?tab=shares`);
    await page.locator("[data-site]").getByText("全体员工").waitFor();
    await page.locator("[data-site]").getByRole("button", { name: "同意" }).click();
    await page.locator("[data-site]").waitFor({ state: "detached" });
    await guest.reload();
    await guest.getByText("这个页面只对公司员工开放").waitFor();
    await shot(guest, "workflow-site-login");
    await guest.getByRole("link", { name: "登录" }).click();
    await guest.waitForURL(/\/login\?next=/);
    await login(guest, `user2-${tag}`, "workflow-pass-1");
    await guest.goto(site.url.replace(/^https?:\/\/[^/]+/, BASE));
    await guest.getByText("想去哪里？").waitFor();
    assertEq(await guest.getByRole("button", { name: "杭州", exact: true }).count(), 0, "登录后看不到匿名访客的对话");
    await guest.getByLabel("消息").fill("苏州");
    await guest.getByLabel("消息").press("Enter");
    await guest.getByText("答：协作者改的 苏州").waitFor();
    step("网页改成全体员工：没登录的要先登录，对话按人分开");

    await manage("协作与转让");
    await panel.getByLabel("新所有者的用户名").fill(`user2-${tag}`);
    await panel.getByRole("button", { name: "转让", exact: true }).click();
    await me.getByRole("alertdialog").getByRole("button").last().click();
    await panel.getByText("等 user2 接受").waitFor();
    await other.goto(`${BASE}/workflows`);
    const offer = other.locator("[data-offer]");
    await offer.getByText("maker 想把「旅行问答」转给你").waitFor();
    await offer.getByText("正式版本 v2").click();
    await shot(other, "workflow-offer");
    await offer.getByRole("button", { name: "接受" }).click();
    await offer.waitFor({ state: "detached" });
    assertEq((await api(other, "GET", `/api/workflows/${open1.data.id}`)).data.is_owner, true, "接受后成为所有者");
    assertEq((await api(me, "GET", `/api/workflows/${open1.data.id}`)).status, 404, "原所有者不再能看");
    await guest.reload();
    await guest.getByRole("button", { name: "苏州", exact: true }).waitFor(); // 对话跟着转过去

    await page.goto(`${BASE}/workflows?tab=manage`);
    await page.getByLabel("搜索名称或所有者").fill("旅行");
    await page.getByRole("button", { name: "搜索", exact: true }).click();
    const row = page.locator(`[data-admin-workflow="${open1.data.id}"]`);
    await row.getByText("来自 user2").waitFor();
    await row.getByRole("button", { name: "停用", exact: true }).click();
    await row.getByLabel("停用原因，所有者看得到").fill("先核查");
    await row.getByRole("button", { name: "确认停用" }).click();
    await page.getByRole("alertdialog").getByRole("button").last().click();
    await row.getByText("先核查").waitFor();
    await shot(page, "workflow-admin");
    await guest.reload();
    await guest.getByText("这个页面已被管理员停用").waitFor();
    await other.goto(flow);
    await other.getByText("管理员停用了这个工作流").waitFor();
    await row.getByRole("button", { name: "恢复" }).click();
    await row.getByRole("button", { name: "停用", exact: true }).waitFor();

    const policy = page.locator("[data-policy]");
    await policy.getByRole("group", { name: "用 API 密钥调用" }).getByRole("button", { name: "禁止" }).click();
    await policy.getByRole("button", { name: "保存" }).click();
    await page.getByText("规则已保存").first().waitFor();
    assertEq((await api(page, "GET", "/api/admin/workflow-policy")).data.api_keys, false, "规则已生效");
    await policy.getByRole("group", { name: "用 API 密钥调用" }).getByRole("button", { name: "允许" }).click();
    await policy.getByRole("button", { name: "保存" }).click();
    for (let i = 0; !(await api(page, "GET", "/api/admin/workflow-policy")).data.api_keys; i++) assert(i < 50, "改回允许"), await page.waitForTimeout(100);
    step("转让要对方接受；管理员能停用、恢复和改全公司规则");

    // ---- 让 AI 写连接器 ----
    await page.goto(`${BASE}/assets/new?kind=connection&mode=script&need=orders`);
    const maker = page.locator("[data-conn-script]");
    assertEq(await maker.getByLabel("要接什么、做什么").inputValue(), "接入「orders」：", "带上要接的工具名");
    await maker.getByLabel("用哪个模型写").click();
    await page.getByRole("option", { name: /测试模型/ }).last().click();
    await maker.getByLabel("要接什么、做什么").fill("查订单");
    await maker.getByLabel("接口资料（可不填）").fill(`GET http://127.0.0.1:${orders.address().port}/find?id=`);
    await maker.getByRole("button", { name: "写连接器" }).click();
    await maker.getByText("写好了，1 组模拟测试都通过").waitFor();
    await maker.getByRole("textbox", { name: "API_KEY" }).fill("order-key-123");
    const tool = maker.locator('[data-script-tool="find_order"]');
    await tool.getByLabel("find_order 参数").fill('{"id":"A1"}');
    await tool.getByRole("button", { name: "试一次" }).click();
    await tool.getByText("订单系统返回 404").first().waitFor();
    await tool.getByRole("button", { name: "让 AI 按这个报错修" }).click();
    await maker.getByText("写好了，1 组模拟测试都通过").waitFor();
    await tool.getByRole("button", { name: "试一次" }).click();
    await tool.getByText("已发货").first().waitFor();
    await shot(page, "conn-script");
    await page.locator("input.font-mono").first().fill(`orders-${tag}`);
    await page.getByRole("button", { name: "提交" }).click();
    await page.waitForURL(/\/assets\/\d+/);
    await page.getByText("AI 写的连接器").first().waitFor();
    assert(!(await page.content()).includes("order-key-123"), "页面不显示密钥");
    await shot(page, "conn-script-detail");
    const made = (await api(page, "GET", "/api/workflow/catalog")).data.tools.find((x) => x.connection === `orders-${tag}`);
    assertEq(made?.tool, "find_order", "工作流里能选到新连接器");
    step("让 AI 写连接器：核对、填密钥、试出错后修好、保存");

    const small = await open(t, { viewport: { width: 390, height: 844 } });
    await login(small, `maker-${tag}`, "workflow-pass-1");
    await small.goto(`${BASE}/workflows/${id}`);
    await small.getByRole("button", { name: "添加节点" }).waitFor();
    await shot(small, "workflow-mobile");
  } finally {
    model.close();
    orders.close();
  }
}
