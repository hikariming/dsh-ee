# AI 工作流引擎（workflow-engine）

> 状态：草案 v0.1，2026-12-30。最小引擎已在 `feat/workflow-engine` 分支实现，默认关闭（`DSH_EE_WORKFLOW=on` 打开）；验证情况见 §8。
> 路线图目前写着「不做工作流编排」（[roadmap.md](./roadmap.md) §1 第 5 条）。本分支不改路线图；验证通过后再决定是否改成 §9 的写法。

## 1. 要解决什么

企业想把固定的 AI 流程（取数 → 判断 → 让模型或 Agent 处理 → 汇总）放到服务端跑，并且：

- 进程被强杀、发布重启后，从断点继续，不从头再来；
- 每一步的输入、输出、尝试次数都查得到；
- 以后能导入 Dify 工作流，由迁移 Agent 协助改写（本期不做）。

复用 dsh-ee 已有的登录、模型网关、额度、审计和云端运行时，不另起一套。

**还没做**：画布、流程定义的保存与发布、定时与 webhook 触发、MCP 工具节点、对话与流式输出、文件、Dify 导入。与 Dify 的逐项对照和顺序见 [workflow-parity.md](./workflow-parity.md)。

## 2. 结构

```text
POST /api/workflow/runs
        │  校验 spec，连同输入一起存成快照
        ▼
 workflow_runs ──领取（租约 + epoch）──► Engine（server/internal/workflow）
 workflow_node_runs ◄──每步先记后做、做完再记──┤
 workflow_events                               ├─ start / if / end   引擎内置
                                               ├─ llm    → 进程内走 /v1/chat/completions
                                               ├─ code   → OpenSandbox 一次性沙箱，断网
                                               └─ agent  → runtime_tasks（DSH headless）
```

- `internal/workflow` 只认识节点、状态和执行器接口，不知道网关和沙箱怎么实现；真实执行器在 `internal/api/workflow_exec.go`。以后要拆成独立进程，边界就在这里。
- SQL 仍然只写在 `internal/store`。

## 3. 流程格式（IR v1）

```json
{
  "version": 1,
  "nodes": [
    {"id": "start", "type": "start"},
    {"id": "sum", "type": "llm", "config": {"model": "chat", "prompt": "总结：{{start.text}}"}, "retry": 2},
    {"id": "check", "type": "if", "config": {"match": "all", "conditions": [{"left": "{{start.amount}}", "op": "gt", "right": 1000}]}},
    {"id": "deep", "type": "agent", "config": {"prompt": "核查：{{sum.text}}"}},
    {"id": "calc", "type": "code", "config": {"source": "return {n: inputs.a * 2}", "inputs": {"a": "{{start.amount}}"}}},
    {"id": "end", "type": "end", "config": {"outputs": {"text": "{{deep.summary}}", "n": "{{calc.n}}"}}}
  ],
  "edges": [
    {"from": "start", "to": "sum"},
    {"from": "sum", "to": "check"},
    {"from": "check", "to": "deep", "when": "true"},
    {"from": "check", "to": "calc", "when": "false"},
    {"from": "deep", "to": "end"},
    {"from": "calc", "to": "end"}
  ]
}
```

规则：

- 恰好一个 `start`、一个 `end`；有向无环；每个节点都能从 `start` 到达。
- **汇合**：所有入边都有结论后才判断；至少一条走到就执行，全部没走到就跳过，并继续向下传播。
- **引用** `{{节点.字段}}` 只能指向上游节点。整个字符串就是一个引用时保留原类型，否则拼成文本。上游被跳过时取 `null`（拼文本时为空串）；字段不存在则报错。
- **分支出口**写在 `when`：`if` 是 `true` / `false`，`switch` 是分支 id 或 `else`，`classify` 是分类 id，设了 `"on_error": "branch"` 的节点是 `success` / `error`。其他节点不能写。
- **失败处理** `on_error`：不填时整个运行失败；`default` 改用 `default_output` 继续；`branch` 走错误分支，可引用 `{{节点.error_message}}`。先用完 `retry` 才算失败。
- **代码不做模板替换。** `code.source` 原样执行，数据只能从 `inputs` 进，避免上游内容被当成代码执行。
- 校验错误带节点和字段，例如 `{"node":"calc","field":"config.source","message":"不能为空"}`，供画布和迁移 Agent 使用。未知字段直接拒绝。

### 3.1 节点

| 类型 | 配置 | 输出 |
|---|---|---|
| `if` | `match`、`conditions` | `result` |
| `switch` | `cases[{id, match, conditions}]`，走第一个成立的 | `case` |
| `template` | `template`，只支持 `{{引用}}`，还不支持 Jinja2 的循环和过滤器 | `text` |
| `aggregate` | `groups{名字: [候选值]}`，各取第一个非空的 | 每组一个字段 |
| `list` | `items`、`filter`、`sort`、`limit` | `items`、`count`（截断前）、`first`、`last` |
| `llm` | `model`、`system`、`prompt`、`max_tokens` | `text`、`finish_reason`、`usage` |
| `classify` | `model`、`query`、`classes[{id, name}]`、`instruction` | `class_id`、`class_name` |
| `extract` | `model`、`query`、`parameters`、`instruction` | 每个参数一个字段，类型核对过 |
| `knowledge` | `query`、`kb_ids`、`mode`、`folder`、`limit` | `hits`、`text`、`count` |
| `http` | `method`、`url`、`headers`、`query`、`body` 或 `form` | `status`、`headers`、`body`、`json` |
| `code` | `language`、`source`、`inputs` | 返回的对象 |
| `agent` | `prompt` | `summary`、`task_id` |
| `iterate` | `items`、`body`、`output`、`parallel`、`on_item_error` | `items`、`count`、`failed` |
| `loop` | `vars`、`max`、`until`、`body` | 各变量的终值、`count` |

JavaScript 的 `source` 是函数体，参数是 `inputs`；Python 要定义 `main`，`inputs` 按关键字参数传入（与 Dify 的写法一致）。

### 3.2 迭代与循环

`body` 是一张完整的子图，有自己的 `start` 和 `end`，能引用外层的上游节点。迭代体里用 `{{iter.item}}`、`{{iter.index}}`；循环体里用 `{{loop.变量名}}`、`{{loop.index}}`，`end` 输出里与变量同名的字段成为下一轮的值，`until` 在每轮结束后判断。

每一轮的每个节点都单独记录，名字形如 `each[2].grow[0].add`，所以崩溃后从所在的那一轮、那一步继续。容器设了 `retry` 时，重试只重跑失败的项。

## 4. 持久化与续跑

### 4.1 三张表

| 表 | 内容 |
|---|---|
| `workflow_runs` | spec 与输入的快照、状态、租约到期时间、`epoch` |
| `workflow_node_runs` | 每个节点一行：状态、尝试次数、解析后的输入、输出、错误 |
| `workflow_events` | 只追加的状态变化，用于排查和以后的回放 |

运行期间改流程定义不影响已经开始的运行，因为执行的是快照。

### 4.2 谁在执行

实例领取一次运行时把 `epoch` 加一，并持有 30 秒租约，每 2 秒续一次。**所有写入都在事务里核对 `epoch`**：旧实例卡顿后醒来，写入会被拒绝，不会覆盖新实例的结果。正常停机会立即让出租约；被强杀则最多等 30 秒由其他实例接手。

### 4.3 崩溃时每种节点怎么办

节点执行前先记 `running`，执行后把输出和 `succeeded` 一起提交。接手时：

- `succeeded` / `skipped`：直接用存下的输出，不重复执行；
- `running`：说明上次停在这里，结果未必知道，按类型处理：

| 节点 | 处理 | 理由 |
|---|---|---|
| `start` / `end` / `if` / `switch` / `template` / `aggregate` / `list` | 重算 | 纯计算 |
| `knowledge`、`http` 的 GET / HEAD / OPTIONS | 重新请求 | 只读 |
| `http` 的其他方法 | **等人处理** | 可能已经写进外部系统，重发会重复 |
| `iterate` / `loop` | 接着跑 | 循环体的进度都在 |
| `llm` / `classify` / `extract` | 重新请求 | 没有业务副作用，代价是可能多计一次费用 |
| `code` | 重新执行 | 沙箱断网且用完即毁，影响不到外部 |
| `agent` | **接上原任务** | 用固定幂等键找回 `runtime_tasks` 里那一条，不会再建一个 |

**边界要说清楚：**引擎保证「结果已提交的节点不会重跑」，不保证外部动作恰好发生一次。节点可设 `"on_crash": "manual"`：崩溃后不自动重跑，节点记为 `unknown`，运行进入 `waiting`，由人选择重试、填结果或判失败。会写外部系统的节点默认就用这个策略；对方能自己去重时，可以设 `"on_crash": "rerun"` 允许重发。

Agent 任务本身由现有云端运行时调度，它的任务租约过期后会自己重跑（最多 2 次）。这类任务没有绑定机器人，按现有规则是只读的。

反复把进程弄崩的节点有上限：尝试次数超过 `retry + 3` 就判失败，不会无限拖垮服务。

### 4.4 状态

```text
运行：queued → running → succeeded | failed | canceled
                  └→ waiting（有节点结果未知）→ 人工处理 → queued
节点：pending → running → succeeded | failed | canceled
                   └→ unknown        另有 skipped
```

一个节点最终失败，整个运行失败，其他在跑的节点被取消。

## 5. 执行器

- **llm**：签一张只能用这个模型的短期令牌，在进程内走完整的 `/v1/chat/completions` 处理链，模型权限、额度、故障转移和用量统计与员工自己调用一致。429 和 5xx 可重试，其他 4xx 不重试。
- **code**：新建一次性沙箱，出站白名单为空，源码和输入写成文件，结果从文件读回，必须是 JSON 对象。
- **classify / extract**：同样走网关，让模型只回 JSON，再核对分类和类型；不合格算失败，可重试。
- **knowledge**：按提交者本人的权限检索，现有的字段级规则同样生效。目前是关键词检索，没有向量召回和重排。检索词超过 200 字时截断。
- **http**：默认只能访问公网。拨号时按真实 IP 检查，DNS 改解析也绕不过；内网主机要由管理员写进 `DSH_EE_WORKFLOW_HTTP_HOSTS`，云元数据地址始终不行。不走系统代理，不跟随跨源重定向，响应最大 900 KiB、只支持文本。**请求头会随节点输入存进数据库，目前没有专门的密钥字段，不要写长期凭据。**
- **agent**：提交一条云任务并轮询到终态。最长 5 分钟、摘要最长 2400 字、每位员工最多 5 条排队任务，都是现有限制；队列满时等待，不算失败。

## 6. 权限

- 流程以提交者本人的身份运行，只能用他自己有权限的模型和连接，不能指定别人。
- 提交者须满足云任务对运行身份的要求（普通员工、有网关权限）。
- 只能看、取消和处理自己的运行。节点输入输出可能含业务数据，本期管理员也看不到内容。
- `code` / `agent` 需要已配置云端运行时，否则提交时就拒绝。
- 演示站全部关闭；不暴露给 Agent 工具。

## 7. 接口

| 接口 | 作用 |
|---|---|
| `POST /api/workflow/runs` | `{spec, inputs, idempotency_key?}`，返回 202 |
| `GET /api/workflow/runs/{id}` | 运行状态、各节点输入输出、事件 |
| `POST /api/workflow/runs/{id}/cancel` | 取消，同时取消它发起的云任务 |
| `POST /api/workflow/runs/{id}/nodes/{node}/resolve` | 处理结果未知的节点：`{action: retry\|complete\|fail, output?}` |

上限：spec 256 KiB、100 个节点（含循环体）、嵌套 3 层、迭代 500 项、循环 100 轮、输入 1 MiB、单节点输出 1 MiB、单次运行并行 4 个节点、每个实例同时推进 8 次运行、每人最多 20 个未结束的运行。等待 Agent 任务的运行也占名额。

## 8. 验收

1. 一条含 LLM、分支、代码、Agent 的流程跑通，走真实的网关处理链和 `runtime_tasks`。
2. 真实子进程用 `SIGKILL` 强杀，覆盖每个节点的三个时刻：执行中、执行完未提交、提交后。重启后都能完成，已提交的节点不重跑，Agent 任务只建一条。
3. 旧实例的写入被 `epoch` 拒绝；取消、重试、人工处理各有测试。
4. 关闭开关时，现有行为和测试不变。

前三条由 `internal/workflow` 与 `internal/api/workflow_internal_test.go` 覆盖：6 个节点 × 3 个时刻共 18 次真实 `SIGKILL`。

**还没验证**：测试里的上游模型和沙箱是替身（代码节点真的跑 Node.js，但没有隔离；Agent 节点走真实的 `runtime_tasks`，但没有启动真实 DSH）。上线前要在真实 OpenSandbox 上确认代码节点断网、真实 DSH 能完成任务，并在 OceanBase 上跑一遍测试。

## 9. 之后

顺序：定义保存与版本 → 发布成微应用或工具 → 触发器 → MCP 工具节点（写操作走审批）→ 循环 → 画布 → Dify 导入器与迁移 Agent。画布和迁移等有真实用户要用再做。

验证通过后，路线图第 5 条建议改为：

> 不和现有系统抢地盘：不做门户、不做 IdP，不替代 OA 审批流。只编排 AI 工作流，作为默认关闭的可选模块；发布后仍是微应用或工具，走同一套网关、授权和审计。
