# 与 Dify 的功能对照

> 2026-12-30。Dify 一侧取自主仓库 1.21.1 前后的源码与 `graphon`。目标是让企业能停用 Dify，不是逐个复刻它的界面和内部实现。
> ✅ 已实现并有测试　🟡 部分　⬜ 未做　➖ 不打算做
>
> 测试里的模型和沙箱是替身。真实 OpenSandbox、真实 DSH、OceanBase 都还没验证，见 [workflow-engine.md](./workflow-engine.md) §13。

## 1. 节点

| Dify | 这里 | 状态 | 差别 |
|---|---|---|---|
| start / end / answer | `start` / `end` / `answer` | ✅ | |
| llm | `llm` | 🟡 | 缺单独输出思考过程 |
| knowledge-retrieval | `knowledge` / `research` | ✅ | 关键词检索，或让模型自己搜和读；不做向量 |
| if-else | `if` / `switch` | ✅ | |
| question-classifier | `classify` | 🟡 | 缺记忆和图片 |
| parameter-extractor | `extract` | 🟡 | 缺记忆和图片；用 JSON 回复，不用 function call |
| code | `code` | ✅ | 只支持 JavaScript，在服务进程内隔离运行；Python 导入时由模型改写并实际运行测试 |
| template-transform | `template` | ✅ | 有 Jinja2 语法时编译成 JavaScript 代码节点，常用语法已和真正的 Jinja2 逐条比对；不支持的语法交给模型改写。浮点整数 `1.0` 会显示成 `1` |
| http-request | `http` | 🟡 | 缺文件上传下载；默认禁止内网 |
| variable-aggregator | `aggregate` | ✅ | |
| assigner | `assign` / `loop` 的变量 | ✅ | |
| iteration | `iterate` | ✅ | |
| loop / loop-end | `loop` | ✅ | 提前退出用 `until` 表达 |
| list-operator | `list` | ✅ | |
| agent / agent-v2 | `assistant` / `agent` | 🟡 | `assistant` 自选只读工具、直接调用模型；`agent` 用 DSH。都缺流式过程 |
| document-extractor | `document` | ✅ | |
| tool | `tool` | 🟡 | 接企业的 MCP / OpenAPI 连接；工具返回的图片和音频存成文件。常用的公开插件（Jina、Tavily、SearXNG、维基百科、网页抓取、翻译）导入时换成原生节点 |
| human-input | `human` | ✅ | 待办列表和对话里处理；还没有消息通知 |
| trigger-schedule / webhook | 触发器 | ✅ | |
| trigger-plugin | — | ⬜ | 用 webhook 代替 |
| datasource / knowledge-index | — | ➖ | 向量知识库流水线 |

## 2. 应用与平台

| 能力 | 状态 | 说明 |
|---|---|---|
| 断点续跑、旧实例隔离、崩溃后按副作用处理 | ✅ | Dify 触发的运行丢失后标记失败、拒绝重放 |
| 草稿、发布、版本、运行历史、密钥 | ✅ | |
| 画布、单节点调试、查看运行过程 | ✅ | 缺多人同时编辑、转让所有者 |
| 网页表单、API 密钥、共享给同事 | ✅ | 共享要管理员批准 |
| 免登录的公开网页、嵌入到别的网站 | ⬜ | |
| 对话、记忆、会话变量、开场白、建议问题、反馈、流式 | ✅ | |
| 文件、图片 | ✅ | |
| 语音、敏感词、标注回复、自动追问 | ⬜ | |
| 工作流当工具用、发布成 MCP 工具 | ⬜ | |
| 按工作流统计用量 | 🟡 | 模型用量已计入个人 |
| 向量知识库、召回测试 | ➖ | 改用关键词检索加 Agent 研究 |
| 兼容 Service API | 🟡 | 运行、对话、会话、文件、停止、查询；不含知识库管理、语音 |
| 导入 DSL | 🟡 | 必须先接入模型。实测见 §3；独立的 Agent 应用（`mode: agent`）不支持 |
| 用对话改流程 | ✅ | 直接改画布，可撤销 |
| 回答里的图表、SVG、表单、网页片段 | ✅ | ECharts 等，隔离显示，不执行其中的脚本；外部图片显示成链接 |
| 新旧结果对比 | 🟡 | 还不支持对话流程 |
| Dify Python 插件 | ➖ | 不运行 Python；用 MCP / HTTP 替代，或由助手改写 |
| 单点登录、权限、审计、模型网关、额度 | ✅ | dsh-ee 已有 |
| Dify 云计费、插件市场运营 | ➖ | 与私有化替代无关 |

## 3. 用公开样例实测

样例是 [Awesome-Dify-Workflow](https://github.com/svcvit/Awesome-Dify-Workflow) 的 46 个文件（2026-12-30）。每个都走真实接口：导入 → 发布 → 运行，对话流程至少两轮。

**测试条件**：模型、企业工具、知识库和外部网站都是替身。Python 的改写答案是预先写好的，不是真实模型写的；其中 53 段可以等价改写的，用 459 组输入和真正的 Python 比对，结果一致。所以这里验证的是平台装得下、跑得通，**没有验证真实模型的改写质量和回答质量**。

结果：46 个都能转换，44 个跑到结束，其中 3 个（File_read、matplotlib、jieba）改了做法，结果和原来不完全一样。跑不通的 2 个：

| 流程 | 原因 | 要怎么做 |
|---|---|---|
| runLLMCode | 让模型现写 Python，再调 Dify 自己的沙箱执行 | 改流程，或自备一个代码执行服务，用 `http` 节点调用 |
| 腾讯云SubtitleInfo | 代码里签名并联网，密钥不能进代码节点 | 管理员把腾讯云接口建成企业连接 |

跑通的里面，真正使用前还要补这些条件：

| 条件 | 流程 |
|---|---|
| 对应的知识库 | Deep Researcher On Dify、Document_chat_template、思考助手、根据用户的意图进行回复、图文知识库 |
| Tavily 密钥 | Jina Reader Jinja、simple-kimi |
| SearXNG 地址 | 搜索大师 |
| 选一个搜索类企业工具 | Agent工具调用、旅行Demo |
| MCP 连接 | MCP、MCP-amap（高德密钥） |
| imgrender 密钥 | Dify 运营一条龙、Text to Card Iteration |
| 数据库连接（原流程读 Dify 自己的库） | 完蛋！我被LLM包围了！（战绩排行版） |
| 支付接口 | 小支付-DEMO |
| 爬虫和搜图工具（原来是另外两个工作流） | 文章仿写 |
| 能看图的模型 | 处理图片的流程 |

## 4. 接下来

1. 真实环境验证：真实模型的改写和回答、OpenSandbox 里 DSH 完成任务、OceanBase。
2. 拿真实的企业流程试导入，按缺口补节点。
3. 公开网页与嵌入、工作流当工具用、HTTP 文件。
