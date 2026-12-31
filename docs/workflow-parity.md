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
| code | `code` | ✅ | JavaScript 写法不同，导入时转换 |
| template-transform | `template` | ✅ | 有 Jinja2 语法时转成 Python 代码节点；真实运行时镜像还没验证 |
| http-request | `http` | 🟡 | 缺文件上传下载；默认禁止内网 |
| variable-aggregator | `aggregate` | ✅ | |
| assigner | `assign` / `loop` 的变量 | ✅ | |
| iteration | `iterate` | ✅ | |
| loop / loop-end | `loop` | ✅ | 提前退出用 `until` 表达 |
| list-operator | `list` | ✅ | |
| agent / agent-v2 | `agent` | 🟡 | 用 DSH；缺自选工具和流式过程 |
| document-extractor | `document` | ✅ | |
| tool | `tool` | 🟡 | 接企业的 MCP / OpenAPI 连接；工具输出的文件还拿不到 |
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
| 导入 DSL | 🟡 | 45 个样例能转换 44 个；独立的 Agent 应用（`mode: agent`）不支持 |
| 助手改写、新旧结果对比 | 🟡 | 对比还不支持对话流程 |
| Dify Python 插件 | ⬜ | 用 MCP / HTTP 替代，或由助手改写 |
| 单点登录、权限、审计、模型网关、额度 | ✅ | dsh-ee 已有 |
| Dify 云计费、插件市场运营 | ➖ | 与私有化替代无关 |

## 3. 接下来

1. 真实环境验证：OpenSandbox 断网、DSH 完成任务、Python 运行时镜像、OceanBase。
2. 拿真实的企业流程试导入，按缺口补节点。
3. 公开网页与嵌入、工作流当工具用、HTTP 文件。
