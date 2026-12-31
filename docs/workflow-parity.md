# 与 Dify 的功能对照

> 2026-12-30。Dify 一侧取自主仓库 1.21.1 前后的源码与 `graphon`。目标是让企业能停用 Dify，不是逐个复刻它的界面和内部实现。
> ✅ 已实现并有测试　🟡 部分　⬜ 未做　➖ 不打算做
>
> 真实 OpenSandbox、真实 DSH、OceanBase 都还没验证，见 [workflow-engine.md](./workflow-engine.md) §16。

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
| http-request | `http` | ✅ | 能上传和下载文件，单个最大 20 MB；默认禁止内网 |
| variable-aggregator | `aggregate` | ✅ | |
| assigner | `assign` / `loop` 的变量 | ✅ | |
| iteration | `iterate` | ✅ | |
| loop / loop-end | `loop` | ✅ | 提前退出用 `until` 表达 |
| list-operator | `list` | ✅ | |
| agent / agent-v2 | `assistant` / `agent` | 🟡 | `assistant` 自选只读工具、直接调用模型；`agent` 用 DSH。都缺流式过程 |
| document-extractor | `document` | ✅ | |
| tool | `tool` | 🟡 | 接企业的 MCP / OpenAPI 连接，或让 AI 现场写的[脚本连接器](./script-connectors.md)；工具返回的图片和音频存成文件。常用的公开插件（Jina、Tavily、SearXNG、维基百科、网页抓取、翻译）导入时换成原生节点 |
| human-input | `human` | ✅ | 待办列表和对话里处理；还没有消息通知 |
| trigger-schedule / webhook | 触发器 | ✅ | |
| trigger-plugin | — | ⬜ | 用 webhook 代替 |
| datasource / knowledge-index | — | ➖ | 向量知识库流水线 |

## 2. 应用与平台

| 能力 | 状态 | 说明 |
|---|---|---|
| 断点续跑、旧实例隔离、崩溃后按副作用处理 | ✅ | Dify 触发的运行丢失后标记失败、拒绝重放 |
| 草稿、发布、版本、运行历史、密钥 | ✅ | |
| 画布、单节点调试、查看运行过程 | ✅ | 能请协作者、转让所有者；缺多人同时编辑 |
| 网页表单、API 密钥、共享给同事 | ✅ | 共享要管理员批准 |
| 免登录的公开网页、嵌入到别的网站 | ✅ | 每个版本都要管理员批准；没有自定义域名和样式 |
| 对话、记忆、会话变量、开场白、建议问题、反馈、流式 | ✅ | |
| 文件、图片 | ✅ | |
| 自动追问 | ✅ | |
| 语音、敏感词、标注回复 | ⬜ | |
| 工作流当工具用、发布成 MCP 工具 | ✅ | 见 [workflow-engine.md](./workflow-engine.md) §13 |
| 按工作流统计用量 | 🟡 | 模型用量已计入个人 |
| 向量知识库、召回测试 | ➖ | 改用关键词检索加 Agent 研究 |
| 兼容 Service API | 🟡 | 运行、对话、会话、文件、停止、查询；不含知识库管理、语音 |
| 导入 DSL | 🟡 | 必须先接入模型。实测见 §3；独立的 Agent 应用（`mode: agent`）转成对话流程，命令行工具、技能和长期记忆导不过来，会列入待办 |
| 用对话改流程 | ✅ | 直接改画布，可撤销 |
| 回答里的图表、SVG、表单、网页片段 | ✅ | ECharts 等，隔离显示，不执行其中的脚本；外部图片显示成链接 |
| 新旧结果对比 | 🟡 | 还不支持对话流程 |
| Dify Python 插件 | ➖ | 不运行 Python；用 MCP / HTTP 替代，或由助手改写 |
| 单点登录、权限、审计、模型网关、额度 | ✅ | dsh-ee 已有 |

### 企业版功能

Dify 一侧只取自[公开文档](https://enterprise-docs.dify.ai/en/3.12.x/use/publish/webapp/web-app-access)和 Apache 2.0 主仓库里的类型定义，没有读企业版源码（许可证限制商用）。

| 能力 | 状态 | 说明 |
|---|---|---|
| 网页可见范围：任何人、全体员工、指定部门 / 角色 / 人 | ✅ | 改范围要管理员批准 |
| 外部用户单点登录后访问 | ⬜ | 现有单点登录会自动建员工账号，不区分外部用户 |
| 全公司禁止免登录网页 | ✅ | 马上生效 |
| 单点登录（OIDC / SAML / LDAP）、SCIM、多因素、角色、审计、品牌 | ✅ | dsh-ee 已有 |
| 协作者、转让所有者 | ✅ | 转让要对方接受；协作者只有「编辑」一种，只使用的走共享 |
| 管理员看全部流程、停用 | ✅ | |
| API 密钥有效期、频率、来源 IP | ✅ | |
| 多工作区 | ➖ | 用部门、角色和可见范围代替 |
| 开发 / 测试 / 生产环境分开部署 | ⬜ | 目前靠草稿和版本 |
| 运行记录保留期限 | ⬜ | |
| Dify 云计费、插件市场运营 | ➖ | 与私有化替代无关 |

## 3. 用公开样例实测

样例是 [Awesome-Dify-Workflow](https://github.com/svcvit/Awesome-Dify-Workflow) 的 46 个文件（2026-12-30）。每个都走真实接口：导入 → 发布 → 运行，对话流程至少两轮。

**测试条件**：DeepSeek 真实模型（`deepseek-flash`）负责改写代码、检查流程和运行时作答。企业工具、知识库和外部网站仍是替身。通过指流程跑到结束，回答只抽看过，没有逐条评分。

结果：46 个都能转换，**45 个跑到结束**。dify_course_demo 用原来的输入要调用很多次模型，13 分钟还没跑完，所以改用很短的输入。File_read、matplotlib、jieba 改了做法，结果和原来不完全一样。

跑到结束不等于结果和原来一样：

| 流程 | 情况 | 要怎么做 |
|---|---|---|
| runLLMCode | 跑不通。让模型现写 Python，再调 Dify 自己的沙箱执行 | 改流程，或自备一个代码执行服务，用 `http` 节点调用 |
| 腾讯云SubtitleInfo | 能跑完，但取不到字幕：代码节点不能联网，也不能用密钥 | 让 AI 写一个腾讯云[脚本连接器](script-connectors.md)，再换掉这个节点。签名代码已写出并核对过，没有用真实密钥调用 |

导入报告里标成「待处理」的都要人看过再上线。AI 检查偶尔会误报，也不能代替用旧结果比对。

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

其中 Tavily、搜索、imgrender、支付和爬虫这类 HTTP 接口，可以由管理员让 AI 现场写成脚本连接器。数据库直连和 MCP 不行：数据库要先有 HTTP 接口，MCP 直接接成 MCP 连接。

## 4. 接下来

1. 真实环境验证：OpenSandbox 里 DSH 完成任务、OceanBase、用真实密钥调用脚本连接器。
2. 拿真实的企业流程试导入，用旧结果比对，按缺口补节点。
