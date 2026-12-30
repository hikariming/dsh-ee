# 与 Dify 的功能对照

> 2026-12-30。Dify 一侧取自主仓库 1.21.1 前后的源码与 `graphon`。目标是让企业能停用 Dify，不是逐个复刻它的界面和内部实现。
> ✅ 已实现并有测试　🟡 部分　⬜ 未做　➖ 不打算做

## 1. 节点

| Dify | 这里 | 状态 | 差别 |
|---|---|---|---|
| start / end | `start` / `end` | 🟡 | 还没有输入表单定义和类型校验 |
| answer | — | ⬜ | 随对话应用一起做 |
| llm | `llm` | 🟡 | 缺对话记忆、图片输入、结构化输出、温度等参数、流式 |
| knowledge-retrieval | `knowledge` | 🟡 | 只有关键词检索；缺向量、重排、元数据过滤 |
| if-else | `if` / `switch` | ✅ | |
| question-classifier | `classify` | 🟡 | 缺记忆和图片 |
| parameter-extractor | `extract` | 🟡 | 缺记忆和图片；用 JSON 回复，不用 function call |
| code | `code` | ✅ | JavaScript 写法不同，导入时要转换 |
| template-transform | `template` | 🟡 | 缺 Jinja2 语法 |
| http-request | `http` | 🟡 | 缺文件上传下载、密钥字段；默认禁止内网 |
| variable-aggregator | `aggregate` | ✅ | |
| assigner | `loop` 的变量 | 🟡 | 会话变量的写入随对话应用做 |
| iteration | `iterate` | ✅ | |
| loop / loop-end | `loop` | ✅ | 提前退出用 `until` 表达 |
| list-operator | `list` | ✅ | |
| agent / agent-v2 | `agent` | 🟡 | 用 DSH；缺自选工具和流式过程 |
| document-extractor | — | ⬜ | 可复用知识库的文档转换 |
| tool | — | ⬜ | 接现有 MCP / OpenAPI 连接 |
| human-input v1 / v2 | — | ⬜ | 已有挂起与恢复机制，缺表单、通知和超时 |
| trigger-schedule / webhook / plugin | — | ⬜ | |
| datasource / knowledge-index | — | ⬜ | 随知识库流水线 |

## 2. 应用与平台

| 能力 | 状态 | 说明 |
|---|---|---|
| 断点续跑、旧实例隔离、崩溃后按副作用处理 | ✅ | Dify 触发的运行丢失后标记失败、拒绝重放 |
| 定义的草稿、发布、版本、回滚 | ⬜ | |
| 单节点调试、模拟、运行历史列表 | ⬜ | 节点输入输出已经在存 |
| 画布 | ⬜ | |
| 工作流应用：API 密钥、网页表单、嵌入、批量运行 | ⬜ | 登录、令牌、嵌入可复用 |
| 对话应用：会话、消息、记忆、会话变量、开场白、建议问题、反馈 | ⬜ | |
| 流式事件（SSE） | ⬜ | |
| 文件、图片、语音 | ⬜ | |
| 标注回复、敏感词 | ⬜ | |
| 发布成 MCP 工具、工作流当工具用 | ⬜ | |
| 统计、日志、用量 | 🟡 | 模型用量已计入；缺按工作流统计 |
| 向量知识库、分段策略、召回测试、外部知识库、网页抓取 | ⬜ | 现有知识库是关键词检索 |
| Dify 兼容 Service API | ⬜ | 约 127 处路由注册，先做运行、对话、文件、停止、查询 |
| Dify 导入（DSL 0.1.5–0.7.0）与迁移 Agent | ⬜ | |
| Dify Python 插件 | ⬜ | 官方清单 275 个；优先用 MCP / HTTP 替代 |
| 单点登录、权限、审计、模型网关、额度 | ✅ | dsh-ee 已有 |
| Dify 云计费、插件市场运营 | ➖ | 与私有化替代无关 |

## 3. 顺序

1. ✅ 逻辑节点、失败处理、HTTP、知识检索、迭代与循环
2. 定义管理：草稿、发布、版本、运行历史、输入表单、密钥
3. 画布：编辑、单节点调试、看运行过程
4. 触发与人工：定时、webhook、人工表单、工具节点
5. 对话：answer、会话与记忆、流式、文件
6. 兼容：Service API、DSL 导入、迁移 Agent 与新旧结果对比
7. 知识库：向量、重排、流水线

第 6 步完成时，关键词检索够用的企业就可以试着迁移；完整停用 Dify 要等第 7 步。
