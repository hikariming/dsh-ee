# AI 工作流引擎（workflow-engine）

> 状态：草案 v0.2，2026-12-30。引擎、画布、触发器、对话、Dify 导入与兼容接口已在 `feat/workflow-engine` 分支实现，默认关闭（`DSH_EE_WORKFLOW=on` 打开）；验证情况见 §13。
> 路线图目前写着「不做工作流编排」（[roadmap.md](./roadmap.md) §1 第 5 条）。本分支不改路线图；验证通过后再决定是否改成 §14 的写法。

## 1. 要解决什么

企业想把固定的 AI 流程（取数 → 判断 → 让模型或 Agent 处理 → 汇总）放到服务端跑，并且：

- 进程被强杀、发布重启后，从断点继续，不从头再来；
- 每一步的输入、输出、尝试次数都查得到；
- 能导入 Dify 工作流，由助手协助改写，并用旧结果对比验证。

复用 dsh-ee 已有的登录、模型网关、额度、审计和云端运行时，不另起一套。

与 Dify 的逐项对照和还缺的部分见 [workflow-parity.md](./workflow-parity.md)。

## 2. 结构

```text
POST /api/workflow/runs
        │  校验 spec，连同输入一起存成快照
        ▼
 workflow_runs ──领取（租约 + epoch）──► Engine（server/internal/workflow）
 workflow_node_runs ◄──每步先记后做、做完再记──┤
 workflow_events                               ├─ start / if / end   引擎内置
                                               ├─ llm    → 进程内走 /v1/chat/completions
                                               ├─ code   → 进程内 QuickJS 隔离环境，断网
                                               └─ agent  → runtime_tasks（DSH headless）
```

- `internal/workflow` 只认识节点、状态和执行器接口，不知道网关和沙箱怎么实现；真实执行器在 `internal/api/workflow_exec.go`。以后要拆成独立进程，边界就在这里。
- SQL 仍然只写在 `internal/store`。
- 界面在 `web/src/pages/workflow*.tsx` 与 `web/src/components/workflow/`。流程格式以服务端为准；节点的位置和标题放在 `layout`，不影响执行。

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
- **保留名字**：`iter`、`loop`、`secret`、`sys`、`conv` 不能当节点 id，分别引用迭代项、循环变量、密钥、系统变量和会话变量。
- **代码不做模板替换。** `code.source` 原样执行，数据只能从 `inputs` 进，避免上游内容被当成代码执行。
- 校验错误带节点和字段，例如 `{"node":"calc","field":"config.source","message":"不能为空"}`，供画布和迁移 Agent 使用。未知字段直接拒绝。

### 3.1 节点

| 类型 | 配置 | 输出 |
|---|---|---|
| `if` | `match`、`conditions` | `result` |
| `switch` | `cases[{id, match, conditions}]`，走第一个成立的 | `case` |
| `start` | `inputs`：输入表单，按类型校验；对话流程还有 `opening`、`suggestions` 和会话变量 | 每个输入一个字段 |
| `template` | `template`，只支持 `{{引用}}`；导入的 Jinja2 语法在导入时编译成 JavaScript 代码节点 | `text` |
| `aggregate` | `groups{名字: [候选值]}`，各取第一个非空的 | 每组一个字段 |
| `list` | `items`、`filter`、`sort`、`limit` | `items`、`count`（截断前）、`first`、`last` |
| `llm` | `model`、`system`、`prompt`、`memory`、`images`、`schema`、`max_tokens`、`temperature`、`top_p` | `text`、`json`（设了 `schema` 时）、`finish_reason`、`usage` |
| `classify` | `model`、`query`、`classes[{id, name}]`、`instruction` | `class_id`、`class_name` |
| `extract` | `model`、`query`、`parameters`、`instruction` | 每个参数一个字段，类型核对过 |
| `knowledge` | `query`、`kb_ids`、`mode`、`folder`、`limit` | `hits`、`text`、`count` |
| `http` | `method`、`url`、`headers`、`query`、`body` 或 `form` | `status`、`headers`、`body`、`json` |
| `code` | `language`、`source`、`inputs` | 返回的对象 |
| `assistant` | `model`、`prompt`、`system`、`memory`、`tools`、`kb_ids`、`max_steps`（最多 20）；模型自己调用只读工具，不需要云端运行时 | `text`、`steps`、`usage` |
| `agent` | `prompt` | `summary`、`task_id` |
| `research` | `model`、`question`、`instruction`、`kb_ids`、`max_steps`（最多 20） | `text`、`sources` |
| `document` | `files` | `text`、`documents` |
| `tool` | `connection`、`tool`、`args`、`read_only` | `text`、`json`、`files` |
| `human` | `title`、`body`、`fields`、`actions`、`assignees`、`expires_hours` | `action`、`values`、`by` |
| `answer` | `text`，只用于对话流程 | 说给用户的一段话 |
| `assign` | `set`、`append`，只用于对话流程 | 改会话变量 |
| `iterate` | `items`、`body`、`output`、`parallel`、`on_item_error` | `items`、`count`、`failed` |
| `loop` | `vars`、`max`、`until`、`body` | 各变量的终值、`count` |

代码只支持 JavaScript。`source` 是函数体，参数是 `inputs`，要 `return` 一个对象。它在服务进程里的独立 WebAssembly 沙箱（QuickJS）中运行：没有网络、文件和环境变量，最多 64 MB 内存、30 秒，不需要 OpenSandbox。另有 `parseYAML`、`sha256`、`hmacSHA256`、`base64`、`unbase64` 几个函数。`language` 为 `python` / `jinja2` 的节点只会出现在导入的草稿里，改写前不能发布。

### 3.2 迭代与循环

`body` 是一张完整的子图，有自己的 `start` 和 `end`，能引用外层的上游节点。迭代体里用 `{{iter.item}}`、`{{iter.index}}`；循环体里用 `{{loop.变量名}}`、`{{loop.index}}`，`end` 输出里与变量同名的字段成为下一轮的值，`until` 在每轮结束后判断。

每一轮的每个节点都单独记录，名字形如 `each[2].grow[0].add`，所以崩溃后从所在的那一轮、那一步继续。容器设了 `retry` 时，重试只重跑失败的项。

## 4. 持久化与续跑

### 4.1 运行的三张表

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
| `code` | 重新执行 | 隔离环境断网且用完即毁，影响不到外部 |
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
- **code**：每次新建一个 QuickJS（WebAssembly）实例，没有网络和文件，用完丢弃；结果必须是 JSON 对象。
- **classify / extract**：同样走网关，让模型只回 JSON，再核对分类和类型；不合格算失败，可重试。
- **knowledge**：按运行者本人的权限做关键词检索，现有的字段级规则同样生效。检索词超过 200 字时截断。
- **research**：模型自己决定搜什么、读哪几篇，多轮后作答。这是替代向量检索的做法：不建向量索引，也不做重排。
- **tool**：走现有的企业连接（MCP / OpenAPI），用运行者现在的权限。企业要求写操作由本人确认时，先停下来给本人看参数，同意后才执行。
- **http**：默认只能访问公网。拨号时按真实 IP 检查，DNS 改解析也绕不过；内网主机要由管理员写进 `DSH_EE_WORKFLOW_HTTP_HOSTS`，云元数据地址始终不行。不走系统代理，不跟随跨源重定向，响应最大 900 KiB、只支持文本。长期凭据用 `{{secret.名字}}` 引用，加密保存，不进运行记录；直接写在请求头里的内容会存进数据库。
- **agent**：提交一条云任务并轮询到终态。最长 5 分钟、摘要最长 2400 字、每位员工最多 5 条排队任务，都是现有限制；队列满时等待，不算失败。

## 6. 权限

- 流程以运行者本人的身份执行，只能用他自己有权限的模型、知识库和连接。
- 触发器和 API 密钥没有登录的人，以工作流所有者的身份执行。
- 运行者须是普通员工且有网关权限。管理员账号能编辑，不能运行。
- 共享要管理员批准，并固定在批准的版本：流程内容由所有者决定，还能往外发请求，之后的改动不会自动生效。
- 只能看和取消自己的运行；被指派的人只看得到要他处理的那张表单。
- `code` / `agent` 需要已配置云端运行时，否则提交时就拒绝。
- 演示站全部关闭；不暴露给 Agent 工具。

## 7. 接口

| 接口 | 作用 |
|---|---|
| `POST /api/workflow/runs` | `{spec, inputs, idempotency_key?}`，返回 202 |
| `GET /api/workflow/runs/{id}` | 运行状态、各节点输入输出、事件 |
| `POST /api/workflow/runs/{id}/cancel` | 取消，同时取消它发起的云任务 |
| `GET /api/workflow/runs/{id}/events` | 实时事件（SSE）：`node`、`answer`、`done`、`error`；每次重连都从头发送回答 |
| `POST /api/workflow/runs/{id}/nodes/{node}/respond` | 提交人工处理的表单 |
| `POST /api/workflow/runs/{id}/nodes/{node}/resolve` | 处理结果未知的节点：`{action: retry\|complete\|fail, output?}` |

上限：spec 256 KiB、100 个节点（含循环体）、嵌套 3 层、迭代 500 项、循环 100 轮、输入 1 MiB、单节点输出 1 MiB、单次运行并行 4 个节点、每个实例同时推进 32 次运行、每人最多 20 个未结束的运行，由定时、webhook 和 API 密钥发起的合计最多 500 个。等待 Agent 任务的运行也占名额。

## 8. 定义管理

草稿可以不完整，边改边存；发布时才完整校验，生成不可变的版本。保存带 `revision`，别处已经改过就返回 409，不覆盖。单节点调试用模拟的上游结果跑一个节点，默认取最近一次试运行的。密钥加密存放，界面只显示尾部提示。

## 9. 触发与人工处理

- **定时**：标准 cron 表达式加时区。幂等键由触发器和计划时间决定，多个实例同时检查也只触发一次。
- **webhook**：地址里的随机串就是凭据，只在新建时显示一次。请求内容用 `{{body.x}}`、`{{query.x}}`、`{{headers.x}}` 对应到输入。
- **人工处理**：运行停在 `waiting`，指派的人在「待我处理」或对话里填表。到期可走 `timeout` 出口，最长等 90 天。

## 10. 对话流程

**推荐追问**：`start` 里设 `follow_up {model, instruction?}` 后，每条回答最多给三个。有人看到时才生成，结果存下来，不会重复花钱；生成失败只是不显示，不影响对话。

一条消息就是一次运行，所以续跑、取消、排查都和普通流程一样。历史和会话变量在提交时定下来，运行结束后写回。流程停下来等人时，已经说出的部分照样能看到。

## 11. 兼容 Dify 的接口

密钥可以新建，也可以沿用 Dify 原来的，调用方只改地址。已兼容：运行与停止工作流、查询结果、对话、消息、会话、反馈、会话变量、文件上传、`parameters` / `info` / `meta` / `site`。流程开启推荐追问后，`/v1/messages/{id}/suggested` 返回生成的追问。

## 12. 从 Dify 导入

- **必须先接入模型。** 没有可用模型，或当前账号不能运行流程时，不能导入。文件内容会发给所选模型，看起来是密钥的值先遮住。
- 分三步，全部完成才保存草稿，中途断开就不保存：
  1. 程序转换结构，结果稳定，先给报告：转换了几个节点、模型和知识库对应到哪个。
  2. 模型把每段 Python 改写成 JavaScript 并写出测试；服务端实际运行测试，不通过就退回重写，最多三次。Jinja2 由程序直接编译，编译不了的才交给模型。测试由模型根据原代码推算，**没有运行原来的 Python**，所以不能保证完全等价。
  3. 模型对照原流程检查整份结果，修改同样要通过格式校验和测试，不许动已经改写好的代码。
- 仍做不到的保留原文并列入待办，这样的草稿不能发布。
- 导入的触发器一律先停用，避免和还在跑的 Dify 重复执行。Dify 导出文件里没有的凭据要重新填。
- 编辑器里可以用对话改流程：模型只返回增量修改，通过校验后直接应用到画布，列出差别，可以撤销。等待期间草稿又被手工改过时，由人决定是否覆盖。助手只能用现有的模型、工具和知识库，不能发布。引用了上游没有的字段会被退回重写；工具节点的 `read_only` 由服务端按工具清单填写，不看模型写了什么。
- 对比测试用旧系统的输入输出逐条运行草稿，由程序判断是否一致，助手说了不算。会真的调用模型和外部接口；对话流程还不支持。

## 13. 工作流当工具用

三种用法都会新建一条普通的运行，用的是运行者本人的权限：

- **`workflow` 节点**：调用另一个已发布的流程并等它结束，子流程的输出直接作为节点输出。子运行有自己的断点；上级崩溃后按幂等键接上原来那条，不会重跑。取消上级会一起取消子运行。最多嵌套 5 层，最长等 1 小时。
- **`assistant` 节点的工具**：只能选不写入外部数据的流程，判断时连同它再调用的流程一起算。
- **员工自己的 DSH**：`/mcp` 里有 `flow__list`、`flow__run`、`flow__result` 三个固定工具，流程多了也不会撑大工具清单。会写入数据的流程遵守现有的「写入前本人确认」设置。

对话流程和带人工节点的流程不能当工具用。

## 14. 网页

地址是 `/w/{token}`。申请时选谁能打开，和版本一起由管理员批准：

| 可见范围 | 谁能打开 | 能否嵌入 |
|---|---|---|
| `org` 全体员工（默认） | 登录的员工 | 否 |
| `scope` 指定范围 | 登录且在选中的部门、角色或人里；没选任何人等于谁都不能 | 否 |
| `public` 任何人 | 拿到网址的人 | 能，限批准的网站 |

每个请求都重新判断，调岗、停用账号后马上生效。要登录的网页按登录的人区分对话，不看浏览器带来的访客标识。

不管谁打开，花的都是所有者的额度，用的是所有者的权限，所以：

- 每个版本都要管理员批准，之后发布的新版本不会自动生效。带子流程的不能申请：子流程以后还会变，等于绕过批准。带人工节点的也不能。
- 频率：每个 IP 每分钟 20 次，每个网页每分钟 120 次；每日上限在申请时定，默认 500 次。
- 免登录时，访客标识由浏览器随机生成，只能看到自己的对话和运行。文件用随机标识存取，不接受内部编号。
- 访客看不到节点、模型和报错细节。
- 允许嵌入的网站随申请一起批准，只对这一个页面放开。

## 15. 协作、转让和管控

流程总是以某个人的权限运行，所以规则都围绕一件事：**谁也不能借流程用到别人的权限**。

**协作者**（最多 20 人）能改草稿、试运行、看版本，用的是自己的权限和额度。发布、密钥、触发器、API 密钥、共享、网页、转让和删除只有所有者能做。用到密钥的草稿只有所有者能试运行，否则协作者可以把密钥发到自己的地址。协作者改过草稿后，所有者发布时会看到是谁改的、改了什么。

**转让**要对方接受。接受后，正式版本、触发器、API 密钥和网页都用新所有者的权限运行，外部调用方的对话和密钥接着能用。接受时带着看到的版本号，期间有新发布就要重新看。所有者离职时由管理员提出，仍要新所有者接受。旧对话里的文件不会搬过去。

**管理员**（`plugins.manage`）能看全公司的工作流：所有者、对外开放方式、近 30 天运行和失败次数、正式版本的内容；看不到草稿、运行内容和密钥。可以：

- **停用**：取消正在进行的运行，拦住网页、API、webhook、定时、子流程和手动运行。检查放在创建运行的同一个事务里，不会漏掉某个入口。
- **定全公司规则**：谁能新建和导入、是否允许免登录网页、是否允许 API 密钥、新密钥最长有效天数。前三条马上生效，最后一条只管新密钥。

**API 密钥**可以限定有效期、每分钟次数和来源 IP。来源 IP 沿用服务端对反向代理的设置，部署在代理后面时要先配好可信代理。

## 16. 验收

1. 一条含 LLM、分支、代码、Agent 的流程跑通，走真实的网关处理链和 `runtime_tasks`。
2. 真实子进程用 `SIGKILL` 强杀，覆盖每个节点的三个时刻：执行中、执行完未提交、提交后。重启后都能完成，已提交的节点不重跑，Agent 任务只建一条。
3. 旧实例的写入被 `epoch` 拒绝；取消、重试、人工处理各有测试。
4. 关闭开关时，现有行为和测试不变。

前三条由 `internal/workflow` 与 `internal/api/workflow_internal_test.go` 覆盖：6 个节点 × 3 个时刻共 18 次真实 `SIGKILL`。

浏览器流程由 `e2e/tests/45-workflow.mjs` 覆盖：画布编辑、试运行、单节点调试、发布、触发器、兼容接口、共享审批、对话、人工处理、冲突、导入、子流程、公开网页、让 AI 写连接器。

**还没验证**：自动测试里的上游模型和 Agent 沙箱是替身，真实模型只手动跑过（见 [workflow-parity.md](./workflow-parity.md) §3）（代码节点在真正的隔离环境里运行；Agent 节点走真实的 `runtime_tasks`，但没有启动真实 DSH）。上线前要在真实 OpenSandbox 上确认 DSH 能完成任务，并在 OceanBase 上跑一遍测试。

## 17. 路线图

验证通过后，路线图第 5 条建议改为：

> 不和现有系统抢地盘：不做门户、不做 IdP，不替代 OA 审批流。只编排 AI 工作流，作为默认关闭的可选模块；发布后仍是微应用或工具，走同一套网关、授权和审计。
