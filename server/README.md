# dsh-ee server

Go 写的 dsh-ee 服务端。目前实现：

- **用户登录**：本地账号（bcrypt），HttpOnly 会话 cookie，同一用户名连续失败 5 次锁定 15 分钟；管理员可建用户、禁用、重置密码（禁用 / 重置后立即踢下线）。本地账号和 LDAP 账号可在「账号」页启用 TOTP 多因素认证（密码后再输 6 位验证码）；管理员可在「用户」页重置 MFA，重置后该用户的会话立即失效。
- **账号月度额度**：管理员给账号分配每月 token 上限（`NULL` 不限额、`0` 未分配）、允许的模型与有效期；额度按账号共享，账号下所有 key 从同一份里扣，每月 1 日（UTC）重置。
- **企业 API key 二次分发**：管理员录入企业在上游开通的模型服务（OpenAI 兼容，如 DeepSeek），上游 key 用主密钥 AES-256-GCM 加密存库；`sk-ee-…` 个人 key 由管理员代发或员工自助创建，随时吊销。
- **OpenAI 兼容网关**：`/v1/chat/completions`（含流式）与 `/v1/models`。员工用个人 key 调用，dsh-ee 换成企业 key 转发，按账号校验额度与模型，并按次记录用量（即调用审计）。DeepSeek 的两个 beta 能力（FIM 补全 `/beta/completions`、Chat Prefix 续写 `/beta/chat/completions`）按原协议透传给一个 `vendor=deepseek` 的启用上游，复用同一套鉴权 / 额度 / 限流 / 用量记录，不做多厂商语义翻译。
- **Anthropic Messages 兼容端点**：`POST /v1/messages`（含流式 SSE；别名 `POST /anthropic/v1/messages`，兼容 DeepSeek 的 `/anthropic` base URL 习惯），Claude Code / Anthropic SDK 用 `x-api-key` 或 Bearer 带上同一枚统一令牌即可；复用模型权限、额度、限流与用量记账。优先线路 `vendor=deepseek` 时原生透传到 `<base>/anthropic/v1/messages`（响应逐字节转发，`anthropic-version`/`anthropic-beta` 透传），其它 provider 降级转成 OpenAI chat；故障转移只在同协议内进行。不做 `count_tokens` / Batches / Files / 服务端工具，详见 [../docs/dev/anthropic-api.md](../docs/dev/anthropic-api.md)。
- **上游共享文件（DeepSeek `file_id`）访问拦截**：请求里引用上游文件（`file` 块的 `file_id`、`document` / `image` 的 `source.file_id`）时，`/v1/chat/completions` 与 `/v1/messages` 在转发前检查：普通员工默认 403 `file_access_denied`（Anthropic 壳为 `permission_error` + `error.code`）且不请求上游；管理员（账号有任一管理权限）与 `account_type=bot` 机器人账号放行；`DSH_EE_DEEPSEEK_TOOLS_ALLOW_EMPLOYEE=true` 才对全体员工放行（默认 `false`，fail closed）。只做拦截，不做 Files 端点 / 审计，见 `server/internal/api/file_access.go`。
- **内置 npm 源**（`/npm/`）：企业作用域的托管与发布、逐版本审核、上游回源与镜像、上游预载（连同依赖闭包）、离线包导入导出，以及由已上架插件生成的 DSH 插件索引（`/index/dsh-index.json`）。详见下文「npm 源」。
- **LDAP / AD 登录**：员工用公司域账号登录网页与 `npm login`；首次登录自动开通，每次登录同步显示名、部门、邮箱与组映射的角色；每小时核对目录，离职（被删除或在 AD 里禁用）的账号自动禁用。详见下文「LDAP / AD」。
- **SAML 2.0 企业统一登录**：支持 SP 发起的 SAML 登录（HTTP-Redirect AuthnRequest、HTTP-POST Response、RSA-SHA256 签名、加密断言、IdP 签名校验），自动建号或预建账号首次绑定，属性映射到用户名 / 显示名 / 邮箱 / 部门。详见 [../docs/saml.md](../docs/saml.md)。
- **SCIM 2.0 用户与组开通/停用**：企业 IdP 用独立 Bearer 令牌调用 `/scim/v2/Users` 和 `/scim/v2/Groups` 预建/停用 OIDC 账号、同步组成员；管理员在「登录方式」生成/撤销令牌。组变更按 OIDC 组→角色映射同步角色；SCIM 预建账号首次用 OIDC 登录时绑定身份，本地与 LDAP 账号不受 SCIM 管理。详见 [../docs/scim.md](../docs/scim.md)。
- **运营统计与审计日志**：按本地日期统计能力安装、模型调用与 Token（含推理 / 缓存命中细项），按部门、能力、模型、终端（npm 客户端 User-Agent 里的系统与架构）汇总；登录、账号与权限、模型接入、设置、发布与审核等操作写入审计日志，并可通过 `DSH_EE_AUDIT_WEBHOOK_URL` 增量外发到 SIEM / webhook（见 [docs/operations.md](../docs/operations.md) §7.3）。
- **能力中心**：技能、提示词、微应用与企业连接的版本、审核、可用范围（部门 / 角色 / 指定人）与下发方式（自动生效 / 自己启用）；插件也可以设范围与「自动安装」。详见下文「能力中心与 DSH 接入」。
- **单文件部署**：前端在构建时嵌进二进制（`internal/webui`），同一个端口提供界面与全部接口。部署方式见 [../deploy](../deploy/README.md)。
- **OpenAI Responses API 兼容入口**：`POST /v1/responses`（v0，另有 DeepSeek 习惯的等价别名 `POST /responses`），Codex / OpenAI Agents SDK 等按 Responses 协议写的客户端可用同一枚企业令牌接入。`vendor=deepseek` 的上游走**原生透传**（只改 model 后转发 `<base>/responses`；响应/SSE 逐字节转发，保留 web_search、citations、refusal、title、image/file 等；dsh-ee 只做鉴权/额度/限流/用量记账），其它 vendor 走 **chat completions 转换层（降级）**：只支持 function 工具子集、流式为完整结果回放。故障转移只在同协议/厂商内进行，详见 [../docs/dev/responses-api.md](../docs/dev/responses-api.md)。

数据库走 MySQL 协议：**OceanBase（MySQL 模式）** 与 **TiDB** 通用。所有 SQL 都在 `internal/store`，以后接其它方言只改这一层。

## 权限（RBAC）

- **权限点**写在代码里（`internal/rbac`），每次启动同步进数据库；新权限点第一次出现时自动授予它声明的默认角色。管理员也可以建自定义权限点，给还没有后端的页面控制访问。
- **角色**存在数据库，可随时增删改；用户可以有多个角色，权限取并集。内置「超级管理员」自动拥有全部权限（包括以后新增的），内置「员工」是新用户的默认角色。
- **菜单 / 页面**存在 `menus` 表：标题、路由、图标、分组、排序、是否显示、访问所需权限都能在线改。前端只认 `page_key` 对应的组件，路由按菜单动态生成。
- 每个接口都在后端按权限点校验，菜单只决定显示。权限改动对已登录用户立即生效（每个请求现查）。
- 防提权：非超级管理员只能授予自己拥有的权限，不能修改或禁用权限比自己大的用户；最后一个启用中的超级管理员不能被取消或禁用。
- **字段与访问规则**：文档 / 知识库 / 用户可以加扩展字段，按等级、项目等规则收紧可见范围；字段可标记为敏感，非 `fields.manage` 用户只拿到空值和脱敏标记，不能改，审计里的值也脱敏。详见 [docs/access-control.md](../docs/access-control.md)。

## LDAP / AD

在「系统设置 → 登录与认证」里配置，服务账号密码用主密钥加密存库，接口不回显。

- **流程**：服务账号绑定 → 按用户过滤条件（`{username}` 按 RFC 4515 转义）找到唯一条目 → 读组（`memberOf` 属性，或在组的搜索起点下按过滤条件搜）→ 用用户 DN 与密码再绑定一次验证密码。空密码一律拒绝（目录会把空密码绑定当成「未认证绑定」并返回成功）；过滤条件匹配到多个条目也拒绝。
- **本地账号优先**：库里有同名本地账号时只用本地密码验证，即使开了 LDAP。管理员在目录故障时仍能登录，目录里同名的人也冒用不了本地账号。
- **组 → 角色**：映射里出现的角色由目录决定，每次登录和每次同步按所属组增删；其它角色保留管理员手动分配的。组可以写完整 DN 或只写组名（不区分大小写）。修改映射要有「管理角色与权限」权限，且只能映射自己能授予的角色。
- **账号**：首次登录自动开通（可关闭，关闭后只有在「用户」页预建的 LDAP 账号能登录）；新账号额度为 0，默认「员工」角色。LDAP 账号没有本地密码，不能在 dsh-ee 里改或重置。
- **目录同步**：每小时一次（也可以手动「立即同步」）。账号被删除或 AD 里 `userAccountControl` 带禁用位时，在本地禁用并踢下线，它的 API key 与 npm 令牌随之失效。连不上目录、搜索起点不存在、或超过一半的账号都找不到时整次放弃，不禁用任何人。
- **试连**：用页面上还没保存的配置连目录，可选地查一个账号的资料、所属组、映射到的角色，并验证密码。

## 能力中心与 DSH 接入

设计依据与取舍见 [docs/capability-hub.md](../docs/capability-hub.md)。

- **统一接入令牌**：`ee_at_…` 同时用于 npm 源、模型网关（`/v1`）、技能目录（`/api/dsh/*`）与企业连接（`/mcp`）。每次请求按账号 RBAC 与令牌 scope 求交集，可配置令牌级月度额度、模型范围和有效期；明文只显示一次，服务端只存 sha256。旧 `ee_npm_…`、`sk-ee-…` 保持原有权限与额度行为。
- **npm 源按需回源的并发与缓存上限**：`GET /npm/…` 触发的上游 tarball 按需回源有全局并发上限（`DSH_EE_NPM_FETCH_CONCURRENCY`，默认 16；名额满时排队等待，最多 `DSH_EE_NPM_FETCH_QUEUE_TIMEOUT`（默认 60s），超时或队列也满才返回 503 + `Retry-After`，npm 会自动退避重试），避免一个员工令牌循环请求不同大包/版本就同时拉起任意多个上游下载；已缓存 / 已上架的 tarball 直接读盘，不占名额。全部 tarball blob（本地 `blobs` 目录或对象存储 bucket 前缀）可设总量上限（`DSH_EE_NPM_CACHE_MAX_BYTES`，默认不限，按需开启；开启前确认上限高于当前用量）：达到上限后拒绝**新的写盘**——按需回源、同步预载、企业作用域发布与离线导入都会在写盘前返回 507（文案说明调整方式），已缓存 / 已上架 / 审核中的内容与审核动作照常工作、不会被删除；不做自动淘汰（缓存按内容寻址、无法安全判断旧 blob 是否还有版本引用，删错会导致已上架版本丢失内容），空间不足时由管理员调大上限或人工清理。用量按「启动扫描 + 写入累加」统计（本地扫目录，对象存储列出 bucket 前缀），写盘前距上次全量扫描超过 5 分钟会先重扫一次（多实例共享时把低估压到一个扫描周期内）。`/npm/*` 也可开启每令牌限流（`DSH_EE_NPM_RATE_LIMIT`，默认关闭，按需开启），与模型协议面分开计数、额度独立。
- **接入限流与请求 ID**：`/v1/*`、`/beta/*` 与 `/mcp` 按令牌做固定窗口限流（同一令牌共用一份额度），默认每分钟 60 次，可用 `DSH_EE_RATE_LIMIT` 调整，`0` 或 `off` 关闭。计数在数据库 `shared_rate_limits` 表里：多实例连同一个库时是**所有实例合计**的一份额度，不会按实例数量放大（窗口按分钟对齐，部署建议开 NTP）。数据库不可用时退回进程内限流（每实例一份额度）并写告警日志：仍然限流，不会 fail open，也不会因为限流存储故障把协议面整体打成 5xx。超限返回 429，带 `Retry-After` 与 `X-RateLimit-Limit/Remaining/Reset`；正常响应也带 `X-RateLimit-*`，便于客户端提前退避。所有响应带 `X-Request-Id`：请求里已有合法值时原样沿用（不覆盖），否则服务端生成；同一个 id 会写进访问日志，方便和客户端 / 反向代理对账。限流只影响错误头，不改 `/v1` 的 OpenAI 错误体与 `/mcp` 的 JSON-RPC 错误体形状。
- **链路追踪与慢请求日志**：设置 `DSH_EE_OTEL_ENDPOINT` 后通过 OTLP/HTTP 导出 OpenTelemetry traces；入口请求、模型/扩展/连接复用的 `upstream` 客户端、OIDC 与目录下载有 span，并转发 W3C `traceparent`。访问日志超过 `DSH_EE_SLOW_REQUEST_MS` 记 `WARN`；启用追踪时同一条日志带 `trace_id`。详见 [docs/operations.md](../docs/operations.md) §7、§7.2。
- **API 客户端（client_credentials）**：给第三方 Harness / CI 按集成方注册 `client_id` / `client_secret`（`POST /api/admin/clients`，需要 `keys.manage`），客户端用 `POST /api/auth/client-token` 换 1 小时有效的 `ee_at_`，不必把管理员令牌交给对方。scope 取注册范围 ∩ owner 账号当前权限（收权立即生效）；secret 只存 sha256、只在创建时显示一次；凭据失败统一 `invalid_client`，换 token 按 IP 限流。详见 [docs/token-lifecycle.md](../docs/token-lifecycle.md) §6。
- **设备登录**：`POST /api/device/code` 发起 RFC 8628 设备码流程，员工在 `/device` 登录并确认；设备令牌只能领取一次，默认滑动有效 90 天，同账号同设备再次登录会吊销旧令牌。机器人账号由管理员创建并指定负责人，不能会话登录。
- **技能、提示词、微应用**：存在 `assets` / `asset_versions`；员工提交的版本在白名单模式下要审核。DSH 通过 `GET /api/dsh/catalog`（带 ETag，没变化回 304）拿到自己此刻应有的目录，`GET /api/dsh/skills/{name}` 取正文。提示词与微应用以「只给人调用」的 skill 下发（DSH 里输入 `/名字`）。
- **企业连接（MCP 网关）**：`/mcp` 是一个 Streamable HTTP MCP 服务，聚合员工有权使用的全部连接，工具名 `<连接>__<工具>`。上游可以是 MCP 服务，也可以是导入的 OpenAPI 文档（每个操作一个工具，写操作默认关闭）。凭据用主密钥加密存在 dsh-ee，按员工逐次校验后带上凭据转发，调用记入 `connection_calls`。同一连接可有多份命名共享凭据，`spec.auth.shared_name` 选择实际使用的一份，空值继续用原来的默认凭据；最近调用记录所选名称。重新同步工具时，已批准工具的定义（描述、Schema、读写属性、OpenAPI 请求定义）发生变化会先停用，并在资源详情页标记 `needs_review`，管理员重新启用即确认。详见 [docs/named-shared-credentials.md](../docs/named-shared-credentials.md) 与 [docs/plugins.md](../docs/plugins.md) §9.4。GET `/mcp` 打开事件流，能力目录变化时推 `notifications/tools/list_changed`。
- **DSH 接入插件**：dsh-ee 按系统设置生成 `<主作用域>/dsh-connect`（远程技能来源、插件内 MCP 桥、可选模型提供方与插件索引、自动安装必装插件），内容变化时自动发布新版本。插件每次请求现取 DSH 凭据库中的 `DSHEE_TOKEN`，支持 `/ee-login`、`/ee-status`、`/ee-logout`，失效时清理旧凭据并同步 npm 配置。
- **一键接入**：macOS / Linux 执行 `curl -fsSL <dsh-ee>/setup.sh | sh`，Windows 执行 `irm <dsh-ee>/setup.ps1 | iex`。脚本走设备码登录，把 npm 源与令牌写进 DSH profile 目录的 `.npmrc`（`$DSH_HOME/profiles/<profile>/.npmrc`，DSH 跑 pnpm 时的工作目录；不改 `~/.npmrc`，`DSH_EE_GLOBAL_NPMRC=1` 时才额外写全局），以及权限为 0600 的 `$DSH_HOME/dsh-ee/token.pending`，插件首次启动将令牌导入凭据库后删除待导入文件。`setup.sh --token <令牌>` 或 `DSH_EE_TOKEN` 保留手动 / CI 流程，并继续写 `$DSH_HOME/.env`。服务地址由 `DSH_EE_PUBLIC_URL` 或请求地址决定。不想用终端的员工可以在 DSH 插件页「添加插件」里粘贴免登录地址 `<dsh-ee>/dl/connect/dsh-connect-<版本>.tgz`（接入指南页显示），接入插件登录后自己维护 profile 的 `.npmrc`。
- **升级与回滚**：升级数据库会自动新增令牌表和列，原主密钥必须保留。回滚到旧服务端后 `ee_at_` 不可用，需要改回旧 `ee_npm_` / `sk-ee-`；旧版会忽略新增表和列。
- 已知限制：镜像的上游包不带 npm 签名，经 dsh-ee 下载并校验签名的工具（如 corepack 自动下载 pnpm）会失败；请先装好 pnpm 再运行接入脚本。

## 飞书（v0.2 分批实现）

`docs/feishu.md` 记录当前飞书范围：OIDC 免登登录、部门与人员的完整分页同步、手动/定时同步、目录缺席/删除/冻结后的按配置禁用。管理员在「登录方式」选择飞书，填写 App ID / App Secret 与通讯录地址，secret 不回显；登录和组织同步复用它，但不把这一纵切视为通知、卡片审批或飞书工作台都已完成。

`GET /api/admin/auth/feishu/sync` 返回最近一次同步结果；`POST` 手动执行一次完整同步。后台只在 `preset=feishu` 且 `feishuSync` 开启时每小时执行。外部 subject 统一 `feishu:<open_id>`，不触及其它 IdP；目录失败或为空不批量禁用。

`feishuSync`（组织同步）之外还有 `feishuNotify`（普通通知）与 `feishuNotifyActions`（卡片审批）两个独立开关，默认均关闭。卡片批准用一次性随机 action ID、消息号匹配、当前 RBAC、过期/状态检查和原子状态机，不用按钮或网页 cookie 代替权限判断。

`POST /api/auth/feishu/card` 接收卡片回调；`/api/admin/auth/feishu/workspace-url?next=/a/<slug>` 生成飞书工作台可打开的 OIDC 入口，只允许 `/a/` 或 `/go`，目标应用继续沿用原 Scope，不要求飞书服务端跑 AI。详见 [../docs/feishu.md](../docs/feishu.md)。

## 大模型接入

- 上游一律走 OpenAI 兼容接口（DeepSeek、通义千问、智谱、豆包、Kimi、硅基流动、OpenAI、Ollama、vLLM 等都提供），网关按原始 JSON 透传，不经 SDK 二次序列化，厂商扩展字段（如 `reasoning_content`）原样保留。
- **DeepSeek Chatbot 能力（只透传）**：联网工具（`deepseek_web_search` / `deepseek_read_url`）、内容安全 `safety_check`、会话标题 `title`，以及响应里的 `title` / `annotations`（引用）/ `refusal` / `server_tool_calls` / `server_tool_event` 等块都原样转发，网关不执行、不解析、不改写这些字段。可用 `DSH_EE_SAFETY_CHECK=high` / `DSH_EE_CHAT_TITLE=on` 给 `vendor=deepseek` 的 Chat Completions 上游请求注入默认值（客户端已传则保留；非 DeepSeek 上游不注入；`/v1/messages` 原生透传只转发客户端自带字段、不注入）；能力在发现文档与 `/v1/capabilities` 的 `chatbot` 里声明。详见 [docs/dev/chatbot.md](../docs/dev/chatbot.md)。
- 模型单独成表：员工调用时写**对外名称**，转发时换成**上游模型名**。同一个对外名称可以挂在多个上游上，按上游优先级依次尝试，连不上、429、5xx 时自动切到下一条（开始向客户端写响应后不再切换）。
- 「检查连接」请求上游 `/models`；上游不提供该接口时，用一个已配置的模型发一次 `max_tokens=1` 的对话验证。结果会存下来显示在管理端。
- **DeepSeek 工具代理**：`/v1/files`、`/v1/tools/asr|tts|search|fetch|ocr` 与 Anthropic 兼容 `/anthropic/v1/files` 复用同一套 Bearer 鉴权（`models` scope + `llm.use`），按 `DSH_EE_DEEPSEEK_PROVIDER` 选一个上游（默认第一个启用且 `vendor=deepseek` 的线路），把 multipart / 查询串 / JSON 原样转发，不解析、不落盘、不缓存。Files/OCR/ASR/TTS/Search/Fetch 与 Anthropic 兼容 Files 都按上游工具计费，**不写 token 用量统计**、不占月度 token 额度；`file_id` 与所选上游绑定，Anthropic 兼容 Files 需带 `anthropic-beta: files-api-2025-04-14`。这些接口默认只允许管理员与机器人/服务账号（普通员工 403），普通员工在聊天里引用 `file_id` 也会被拦下；上传/删除/列文件写 `files.*` 审计（只记 `file_id`，不记文件名/内容）。详见 [../docs/dev/deepseek-tools.md](../docs/dev/deepseek-tools.md)。
- 用量细项：网关从上游响应的 `usage` 里解析 `prompt_tokens` / `completion_tokens` / `total_tokens`，并在上游提供时另存两项细项——OpenAI 兼容格式的 `completion_tokens_details.reasoning_tokens` 与 `prompt_tokens_details.cached_tokens`，以及 DeepSeek 顶层的 `prompt_cache_hit_tokens` / `prompt_cache_miss_tokens`（命中数优先取嵌套 `cached_tokens`，其次 `prompt_cache_hit_tokens`，只给未命中数时按 `prompt_tokens - miss` 推回）。流式请求看最后一块的 `usage`；上游没给细项、旧响应或客户端中途停止时两项细项按 0 记，估算兜底仍只估 prompt / completion。细项不改变 `total_tokens` 与额度口径，月报、运营统计、个人用量接口在原有字段之外多返回 `reasoning_tokens` / `cached_tokens`。
- **模型费用**：每个模型可配置输入 / 输出 / 缓存输入价格（单位：元 / 百万 token，0 表示未定价）；网关每次记账时按当时价格计算并写入 `usage_logs.cost`，修改价格不回算历史。缓存输入价未设置时按输入价计；推理 token 含在 completion 里，按输出价计。月度报告返回窗口内总费用、各部门费用和上月费用；报告参数可设置每月模型费用预算，用于页面上的预算对照，**不做强制拦截**。

## 员工 DSH 依赖镜像（Python / Java）

管理后台「npm 源」底部可设置 `mirrors.pypi`、`mirrors.maven`，每项含 `url`、可选 `username` 与只写 `secret`。例如 PyPI `https://nexus.corp/repository/pypi-group/simple`，Maven `https://nexus.corp/repository/maven-public/`。密码加密存库；设置响应只有 `hasSecret`，空密码保留旧值，清空 URL 则移除该项和凭据；URL 不允许内嵌账号密码。

服务端仅在已认证的 `/api/dsh/catalog` 下发配置及明文凭据，不代理或存储这些制品，不写入可下载的接入组合包。请使用只读仓库账号并部署 HTTPS。接入插件在 DSH profile 内写入私有配置，通过进程环境供 DSH 内的 pip / Maven 使用；移除镜像时删除文件并恢复原环境，插件卸载时也恢复环境，不覆盖员工自己的配置。Maven 需要 3.9+。详见 [运维手册](../docs/operations.md)。

## Conan 与 Raw 源

在 **管理后台 → 分发与源 → npm 源 → Conan 与 Raw 源** 创建源。每个源有独立地址；托管源不会回源，代理只读且不缓存。管理需要 `registry.manage`；客户端使用统一接入令牌 `ee_at_…`，下载需要 `registry:read`，上传需要 `registry:publish`。请通过 HTTPS 使用令牌，不要把它放在 URL 或命令历史里。

**Conan 2：**创建托管源后，将其地址添加为远程仓库。使用令牌作为 Conan 登录密码（用户名可填 `dsh-ee`）。下面示例假定已在当前目录执行过 `conan create .`。

```sh
conan remote add dsh-cpp https://dsh.example/conan/cpp
CONAN_PASSWORD="$DSH_EE_TOKEN" conan remote login dsh-cpp dsh-ee
conan upload 'my-package/1.0' -r dsh-cpp --confirm
conan install --requires=my-package/1.0 -r dsh-cpp
```

Conan 代理使用 ConanCenter（`https://center2.conan.io`），需另建一个只读源。不支持 Conan 1 或客户端远程删除。

**Raw：**将源地址和相对路径直接用于 curl、脚本或中间件；托管源支持 `PUT`、`GET`、`HEAD` 和 Range 下载。

```sh
raw=https://dsh.example/raw/team-artifacts
curl -f -H "Authorization: Bearer $DSH_EE_TOKEN" -T ./release.bin "$raw/releases/release.bin"
curl -f -H "Authorization: Bearer $DSH_EE_TOKEN" -O "$raw/releases/release.bin"
```

Raw 代理按相对路径访问指定的公网 HTTP(S) 基础地址，不接受客户端传入上游 URL，也不转发 dsh-ee 令牌。单个文件上限 512 MiB（Conan 清单 4 MiB）。托管文件上传后可在源页面刷新制品列表；备份时请同时备份数据库与数据目录。

## npm 源

### 企业制品仓库上游

通过 `PUT /api/admin/settings` 设置 `upstream.registry="custom"`、`customRegistry`、`repoKind` 及 `auth`。仓库类型只是界面提示标签，不改变 npm 协议；空值或 `npm` 表示通用 npm 仓库。仍然只有一个 npm 上游，第三方插件目录源不是独立的包下载仓库。

| 仓库 | `customRegistry` 示例 | 认证方式 |
| --- | --- | --- |
| Nexus | `https://nexus.corp/repository/npm-group/` | Bearer（启用 npm Bearer Token Realm）或 Basic（用户名 / 密码） |
| JFrog Artifactory | `https://corp.jfrog.io/artifactory/api/npm/npm-virtual/` | Bearer（访问令牌）或 Basic（用户名 / 访问令牌） |
| GitLab | `https://gitlab.corp/api/v4/projects/<id>/packages/npm/` 或 `https://gitlab.corp/api/v4/packages/npm/` | Bearer（有读取包权限的个人 / 部署 / CI 令牌，按部署策略授权） |
| GitHub Packages | `https://npm.pkg.github.com/` | Bearer（具有 `read:packages` 及对应组织 / 仓库权限的 PAT） |
| Verdaccio / 其他 npm 兼容仓库 | 企业提供的 npm registry 根地址 | 按仓库策略选择 none / bearer / basic |

例如：`{"upstream":{"registry":"custom","customRegistry":"https://nexus.corp/repository/npm-group/","repoKind":"nexus","auth":{"type":"basic","username":"npm-reader","secret":"<密码或令牌>"}}}`。
`repoKind` 可选 `npm`、`nexus`、`artifactory`、`gitlab`、`github`、`verdaccio`、`other`。认证类型为 `none`、`bearer`、`basic`；Bearer 必须有 secret，Basic 必须有 username 和 secret。地址中禁止嵌入账号密码，生产环境请使用 HTTPS。

凭据用 `DSH_EE_SECRET_KEY` 对应的 AES-256-GCM 主密钥加密存库。GET 和 PUT 响应只返回 `auth.hasSecret`，不返回 secret 或密文；PUT 不传 / 传空 secret 均沿用已存凭据，`type="none"` 清除凭据。审计只记录变更的设置段名。公共预设 npmjs / npmmirror 始终匿名，只有 custom 上游启用认证。
认证头仅发给所配置地址的同源请求（协议、主机、端口均相同），包括元数据、同源 tarball、连通检查；跨源 tarball、重定向目标和 dshfind / 第三方目录不携带凭据。跨源 tarball 需匿名可读；401/403 表示应检查凭据及仓库权限，不缓存为永久失败。

DSH 的 `dsh plugin add` 在 profile 目录里转发给 pnpm，所以「能力市场」的核心就是一个 npm registry。dsh-ee 自己实现了 npm 协议需要的那部分：

- **packument / tarball**：`GET /npm/<包名>`（支持 `Accept: application/vnd.npm.install-v1+json` 精简文档）、`GET /npm/<包名>/-/<文件>.tgz`。tarball 按 sha512 内容寻址存在 `DSH_EE_DATA_DIR/blobs`，或配置 `DSH_EE_S3_*` 后存进 S3/MinIO。
- **发布**：`npm publish` / `pnpm publish`，或网页上传 `npm pack` 的 `.tgz`。只能发布到企业作用域（系统设置里的主作用域 + 其它内部作用域）；包的第一个发布者是负责人，之后只有他和有「管理能力与审核」权限的人能发新版本；同一版本号永远不能重发（被驳回、下架的也不行）。对外的清单以 **tarball 里的 package.json 为准**，与发布元数据不一致（name / version / 摘要）直接拒收，防 manifest confusion。
- **审核状态**（逐版本）：`pending` 待审核 → `published` 已上架 / `rejected` 已驳回；已上架可 `unpublished` 下架，下架与驳回可恢复。只有 `published` 的版本出现在 packument、能下载、进 DSH 索引；`latest` 指向未上架版本时自动回落到最高的已上架正式版。收录模式为「开放」时发布即上架（自动检查有失败项的仍进待审核）。npm CLI 或网页上传产生待审版本时，可按飞书设置发出审批卡，卡内通过/驳回复用同一个审核器，发布者收到结果通知；批量预载与导入的卡片另列后续批次。详见 [docs/feishu.md](../docs/feishu.md)。
- **自动检查**（发布、预载、导入时做，审核页展示）：`dsh.bundle` 与 `patch` 文件是否存在且路径安全、安装脚本、疑似密钥与敏感文件（`.env`、`.npmrc`、私钥、各家 token 格式）、License、`engines.dsh`、社区依赖、体积。
- **企业作用域永不回源**：作用域内的包名、以及曾经在本地托管过的包名，无论设置怎么改都只查本地，防依赖混淆。
- **回源**：「按需回源并缓存」时，作用域之外的包取上游 packument（磁盘缓存 5 分钟，带 ETag 重新验证，上游不可用时用旧缓存），tarball 第一次下载时拉取、校验 integrity 后存下；「只提供已预载的包」或离线模式下只用本地已有的版本。**声明了 `dsh.bundle` 的上游版本（即社区插件）在白名单模式下必须先在本地审核上架才可见**，普通依赖不需要审核。
- **上游预载**：从 dshfind 插件目录（DSH 索引 format 1）挑插件，镜像插件本身与依赖闭包（dependencies、optionalDependencies、必需的 peerDependencies，按 npm 的 semver 规则解析，含预发布版本的规则），记录闭包大小与是否离线可装。插件进入待审核（或勾选直接上架），依赖直接可用。每 6 小时按「新版本」设置检查已预载插件的新版本。员工也可以「申请引入」某个包，走同样的流程进入待审核。
- **第三方插件源**（系统设置 `upstream.sources`，上游预载页可增删、启停）：除内置的 dshfind（`upstream.dshfindFeed`）外，可再加最多 10 个与 dshfind 同一格式（DSH 索引 format 1）的目录地址。`GET /api/admin/upstream/feed` 并发取各源并合并，每条插件带 `source`，同名插件以排在前面的源为准；`sources` 里给出每个源的条数与错误，某个源失败不影响其它源。目录请求走与 npm 上游相同的出站校验。
- **插件屏蔽名单**（系统设置 `upstream.blocklist`，上游预载页可编辑）：对所有插件源生效，每条是包名、`@作用域/*` 或 `author:<目录登记的作者>`。命中的包在合并后的目录里标出 `blocked_by` 并默认隐藏，不能预载、申请引入、按需回源（packument 与 tarball 都返回 404），也不再检查新版本；作者规则按插件源目录登记的作者匹配。已在本地的版本不受影响，要下架请走审核页。
- **离线包**：能上网的实例导出 tar（`dsh-ee-bundle.json` 清单 + 按 sha512 命名的 tarball），拷进隔离网实例导入；导入时逐个重算 sha512，与文件名、清单 integrity 都一致才入库，插件版本进入待审核。
- **令牌**：统一 `ee_at_…` 令牌按 `registry:read` / `registry:publish` scope 控制 npm 权限；旧 `ee_npm_…` 只读 / 可发布令牌与 `npm login --auth-type=legacy` 继续支持。设置里「安装也需要令牌」关闭后匿名可装，发布总是要令牌。每次 tarball 下载记入 `npm_downloads`（安装审计与企业内热门）。
- **接入脚本**：`curl -fsSL <dsh-ee>/setup.sh | sh`（Windows：`irm <dsh-ee>/setup.ps1 | iex`）通过设备确认后用 `npm config` 写好 registry、作用域与令牌；无浏览器环境用 `sh -s -- --token <令牌>`。
- **DSH 插件索引**：`GET /index/dsh-index.json`，按 dshfind 的 `dsh-index.mjs` 同一口径生成并自检（读端任何一条违规就整份拒收）。只含已上架插件的元数据，**不需要令牌**（DSH 请求索引源时不一定能带认证头）；下载 tarball 仍然要令牌。
- **插件作者指南**：`package.json` / `dsh.bundle` / 发布前预检 / 常见失败见 [docs/plugin-authors.md](../docs/plugin-authors.md)。

不支持：`npm unpublish`（返回 405，请在网页下架）、npm 的 web 登录、组织与团队权限、漏洞审计（`/-/npm/v1/security/*` 返回空结果）、部门级可见范围（P1）。

## 本地开发

需要 Go 1.27+ 和一个 TiDB 或 OceanBase。

```bash
# 1. 起一个单机 TiDB（数据保存在 tag dsh-ee 下，下次同样命令会复用）
~/.tiup/bin/tiup playground v8.5.8 --tag dsh-ee --tiflash 0 --without-monitor --host 127.0.0.1

# 2. 配置：复制示例并填好密钥
cp .env.example .env.local
#   DSH_EE_SECRET_KEY 用 openssl rand -base64 32 生成；丢了它，已存的上游 key 就解不开了

# 3. 运行（首次启动会自动建库、建表、创建管理员）
set -a; . ./.env.local; set +a
go run ./cmd/dsh-ee

# 4. 测试（每次建随机库，跑完删除）
DSH_EE_TEST_DSN='root:@tcp(127.0.0.1:4000)/' go test ./...

# 5. 补演示数据（角色、员工、额度、上游模型与 key；可重复执行）
go run ./cmd/seed
```

`cmd/seed` 通过 HTTP 接口写入，需要管理员密码：默认读 `DSH_EE_BOOTSTRAP_ADMIN_PASSWORD`，也可以用
`DSH_EE_SEED_ADMIN_PASSWORD` 指定；员工初始密码用 `DSH_EE_SEED_USER_PASSWORD`（默认 `dsh-ee-demo-2026`）。
上游 key 默认是占位值，接真实上游时传 `DSH_EE_SEED_DEEPSEEK_KEY` / `DSH_EE_SEED_GATEWAY_KEY`。

前端开发时用 Vite（见仓库根目录 README）；要一个嵌好前端的单文件，在仓库根目录 `make build`，产物是 `dist/dsh-ee`。

### 命令行（CLI）

`dsh-ee` 二进制里也带写扩展、发布预检、只读诊断、离线备份/恢复等子命令（`dsh-ee help`；完整清单见 [docs/cli.md](../docs/cli.md)）。
输出语言可用 `--lang en` 或 `DSH_EE_LANG`/`LANG` 切换，默认中文。

### 接 OceanBase

用 OceanBase 社区版的 MySQL 模式租户，DSN 形如：

```
DSH_EE_DSN='user@tenant:password@tcp(ob-host:2881)/dsh_ee'
```

OceanBase 单机最低也要几 GB 内存，本地机器紧张时先用 TiDB 调试。在 OceanBase 上跑一遍完整测试（Go 集成测试 + 浏览器端到端测试）：找一台 2 核 8 GB 以上、装了 docker 的机器执行 `scripts/test-oceanbase.sh`，或在 GitHub Actions 里手动触发 `oceanbase` 工作流（每周日也会自动跑一次）。

## 配置

| 环境变量 | 说明 |
|---|---|
| `DSH_EE_DSN` | 必填。MySQL 协议 DSN；库不存在时会尝试创建 |
| `DSH_EE_SECRET_KEY` | 必填。32 字节 base64 主密钥，加密上游 key |
| `DSH_EE_ADDR` | 监听地址，默认 `127.0.0.1:8080` |
| `DSH_EE_BOOTSTRAP_ADMIN` / `_PASSWORD` | 用户表为空时创建的管理员，默认用户名 `admin` |
| `DSH_EE_COOKIE_SECURE` | 会话 cookie 是否加 `Secure`；不填时 `DSH_EE_PUBLIC_URL` 是 https 就自动开启，显式设置覆盖 |
| `DSH_EE_RESTRICT_LEGACY_TOKEN_SCOPES` | 设为 `true` 时收敛旧 `ee_npm_` / `sk-ee_` 令牌的 scope（npm 令牌只剩 registry、API key 只剩模型网关）；默认关闭，见 [docs/token-lifecycle.md](../docs/token-lifecycle.md) |
| `DSH_EE_DEEPSEEK_TOOLS_ALLOW_EMPLOYEE` | DeepSeek Files（上游账号级共享文件）的 `file_id` 访问拦截开关：**默认 `false`（fail closed）**，员工请求里引用 `file_id` / `document.source.file_id` 返回 403 `file_access_denied`（不请求上游）；管理员（账号有任一管理权限）与 `account_type=bot` 机器人账号始终放行；设为 `true` 才对全体员工放行。非法值启动失败。覆盖 `/v1/chat/completions` 与 `/v1/messages`（含别名），语义见 [docs/dev/anthropic-api.md](../docs/dev/anthropic-api.md) §2 |
| `DSH_EE_REFRESH_TOKENS` | 刷新令牌（OAuth 风格轮换 + 复用检测）总开关，**默认关闭**。开启后 `POST /api/auth/refresh` 可用，设备登录 / 手工 / 管理员签发的响应会额外带 `ee_rt_` refresh token；关闭时刷新端点返回 404、签发响应不变。见 [docs/token-lifecycle.md](../docs/token-lifecycle.md) §3 |
| `DSH_EE_REFRESH_ACCESS_TTL` | 刷新换出的 access token 有效期，默认 `1h`，允许 `1m`–`24h` |
| `DSH_EE_REFRESH_TOKEN_TTL` | 单枚 refresh token 的空闲有效期，默认 `720h`（30 天），允许 `1h`–`8760h`；轮换时重新计算 |
| `DSH_EE_REFRESH_FAMILY_TTL` | 令牌族绝对上限，默认 `4320h`（180 天），轮换继承、不会延长；不能小于 `DSH_EE_REFRESH_TOKEN_TTL` |
| `DSH_EE_REFRESH_GRACE` | 轮换宽限，默认 `0`（严格：旧 refresh 再次出现即按复用吊销整族）；允许 `0`–`5m`，>0 时宽限期内重试原样返回上次响应 |
| `DSH_EE_SESSION_TTL` | 会话有效期，默认 `168h` |
| `DSH_EE_DATA_DIR` | 数据目录（npm tarball、上游缓存），默认 `./data`；容器里是 `/data` |
| `DSH_EE_S3_ENDPOINT` / `DSH_EE_S3_BUCKET` / `DSH_EE_S3_REGION` / `DSH_EE_S3_PREFIX` / `DSH_EE_S3_ACCESS_KEY` / `DSH_EE_S3_SECRET_KEY` | S3/MinIO 对象存储后端。四个连接参数（endpoint、bucket、access key、secret key）要一起设置；设置后内容寻址 blob（npm tarball、知识库原件、包源文件等）写对象存储，`DSH_EE_DATA_DIR/blobs` 不再使用。bucket 必须已存在，默认 region `us-east-1`、前缀 `blobs/`。静态凭据，不是 IAM 角色；凭据至少需要 ListBucket、PutObject、GetObject（含 HeadObject），启动时会检查 bucket 并统计用量 |
| `DSH_EE_PUBLIC_URL` | 对外地址，如 `https://dsh.acme.internal`；npm 的 tarball 地址按它生成，不填时按请求的 Host / `X-Forwarded-*` 推断 |
| `DSH_EE_DB_WAIT` | 启动时等数据库就绪的最长时间，默认 `2m`（compose 里是 `15m`） |
| `DSH_EE_BACKGROUND_LEASE` | 多实例后台任务租约开关，默认 `true`：周期任务每轮先抢数据库 `background_leases` 表中的租约，只有 leader 实例执行；单实例也安全。设为 `false` 时每个实例都会执行周期任务，只应在确认单实例部署时关闭 |
| `DSH_EE_BACKGROUND_LEASE_TTL` | 后台任务租约有效期，默认 `90s`，允许 `1s`–`1h`；持租实例按 1/3 TTL 续约，进程被强杀后最多这么久其他实例才能接管 |
| `DSH_EE_LOGIN_IP_LIMIT` | 同一客户端 IP 在窗口内允许的登录失败次数，默认 `50`；设为 `0` / `off` 关闭 |
| `DSH_EE_LOGIN_IP_WINDOW` | 按 IP 统计登录失败的固定窗口，默认 `15m`，取值 `1m`～`24h` |
| `DSH_EE_METRICS` | 设为 `true` 时开放 `GET /metrics`（Prometheus 文本格式，只允许本机 / 内网抓取）；默认关闭 |
| `DSH_EE_SLOW_REQUEST_MS` | 访问日志里耗时达到该毫秒数的请求记 `WARN`；默认 `0` 关闭 |
| `DSH_EE_OTEL_ENDPOINT` | OpenTelemetry OTLP/HTTP traces 端点（完整 URL 或 base URL；只给 base 时补 `/v1/traces`）；默认空，关闭链路追踪 |
| `DSH_EE_OTEL_SERVICE_NAME` | 链路追踪的 `service.name`，默认 `dsh-ee` |
| `DSH_EE_OTEL_SAMPLE_RATIO` | 根 span 采样比例，`0`～`1`，默认 `1` |
| `DSH_EE_RATE_LIMIT` | `/v1/*`、`/beta/*` 与 `/mcp` 的每令牌限流，单位「次/分钟」，默认 `60`；`0` 或 `off` 关闭。计数在数据库 `shared_rate_limits` 里，多实例部署时是合计额度（窗口按分钟对齐，依赖各实例时钟同步）；数据库不可用时退回单实例内存限流 |
| `DSH_EE_NPM_RATE_LIMIT` | `/npm/*`（packument、tarball、publish 等）的每令牌限流，单位「次/分钟」，默认 `0` = 关闭，由运维按需开启（一次大项目安装可能上千请求，开启时建议 ≥3000）。与 `DSH_EE_RATE_LIMIT` 使用各自的 key、互不占用额度；同样落数据库共享计数，超限返回 429 + `Retry-After`/`X-RateLimit-*`，npm CLI 会自动退避重试 |
| `DSH_EE_NPM_CACHE_MAX_BYTES` | npm 缓存（全部 tarball blob；本地 `blobs` 目录或对象存储 bucket 前缀）的总字节上限，默认 `0` = 不限，按需开启；支持单位 `KiB/MiB/GiB/TiB`（也接受纯字节数），`0` 或 `off` 表示不限。超限后拒绝**新的写盘**（上游按需回源、同步预载、发布、离线导入）并返回 507、错误文案带调整方式；已缓存 / 已上架内容与审核动作不受影响，不删除已有内容、不做自动淘汰。**开启前先确认当前用量**（启动日志「npm 缓存用量」；本地也可 `du -sh blobs`），上限要留足余量，否则开启后新写盘立即 507。用量每 5 分钟由下一次写盘触发重扫（多实例共享时低估最多一个扫描周期） |
| `DSH_EE_NPM_FETCH_CONCURRENCY` | `GET /npm/…` 触发的上游按需回源 tarball 并发上限（每实例），默认 `16` |
| `DSH_EE_NPM_FETCH_QUEUE_TIMEOUT` | 回源名额满时排队等待的最长时间，默认 `60s`（`0`～`10m`）；超时或排队人数超过「并发 × 32」返回 503 + `Retry-After`。`0`/`off` 不排队、满员立即 503 |
| `DSH_EE_CLIENT_TOKEN_PER_MINUTE` | `POST /api/auth/client-token`（API 客户端 client_credentials）每 IP 每分钟最多换几次 token，默认 `120`；`0` 或 `off` 关闭。只防用错误 secret 撞库 / 刷库 |
| `DSH_EE_LLM_MAX_INFLIGHT_PER_USER` | 设了月度额度（账号 `MonthlyTokenLimit` 或令牌额度）的 LLM 请求（`/v1/chat/completions`、`/v1/messages`、`/v1/responses`、`/beta/*`），同一账号同时允许的在途数，默认 `8`；`0` 或 `off` 关闭。超出返回 429 `rate_limit_exceeded`。不限额的账号与令牌不受约束。计数在进程内，多实例时每实例各一份。它配合 max_tokens 预留收住并发超额，见 `server/internal/api/llm_inflight.go` |
| `DSH_EE_DEEPSEEK_PROVIDER` | DeepSeek Files / ASR / TTS / Search / Fetch / OCR 工具代理使用的模型上游：provider 的 `name` 或数字 `id`（Web「模型接入」里配的，BaseURL 填 `https://api.deepseek.com` 这类地址、不要带 `/v1`）。不设置时用第一个启用且 `vendor=deepseek` 的上游；找不到时接口返回 `503 deepseek_provider_unavailable`。见 [../docs/dev/deepseek-tools.md](../docs/dev/deepseek-tools.md)；DeepSeek beta 透传（`/beta/completions`、`/beta/chat/completions`）也用它，且必须是启用中的 `vendor=deepseek` 上游 |
| `DSH_EE_DEEPSEEK_TOOLS_ALLOW_EMPLOYEE` | 设为 `true` 才允许普通员工调用 DeepSeek 文件/工具接口（`/v1/files`、`/anthropic/v1/files`、`/v1/tools/*`）并在聊天里引用 `file_id`；默认 `false`：只有管理员与机器人/服务账号可用，普通员工 403 `deepseek_tools_forbidden`（聊天引用 `file_access_denied`）。文件属于上游共享账号、员工之间不隔离，打开前评估租户风险；非法值让启动失败 |
| `DSH_EE_SAFETY_CHECK` | `off`（默认）/ `high`。`high` 时向 `vendor=deepseek` 的 Chat Completions 上游请求注入 `safety_check:{"level":"high"}`；客户端已传 `safety_check` 时保留客户端值，非 DeepSeek 上游与 `/v1/messages` 原生透传不注入。见 [docs/dev/chatbot.md](../docs/dev/chatbot.md) |
| `DSH_EE_CHAT_TITLE` | `off`（默认）/ `on`。`on` 时向 `vendor=deepseek` 的上游请求注入 `title:{"enabled":true}`；客户端已传 `title` 时保留客户端值。建议只在会话第一轮打开（上游可能为等标题多等约 5 秒）。 |
| `DSH_EE_TRUSTED_PROXIES` | 可信反向代理的地址 / CIDR（逗号分隔）。只有来自这些对端的 `X-Forwarded-For`、`X-Forwarded-Host`、`X-Forwarded-Proto` 才会被采信；默认只有 `127.0.0.1/32` 与 `::1/128`。代理在别的机器、容器网络或云负载均衡后面时必须配置 |
| `DSH_EE_EMBED_ORIGINS` | 允许用 iframe 嵌入微应用网页（`/a/*`）的宿主来源，逗号分隔的完整 origin，如 `https://harness.acme.internal,http://localhost:5173`；只接受 https（`http://localhost` 等回环地址例外），非法值启动失败；不设时只允许同站嵌入（`frame-ancestors 'self'`）。接入方式、embed 参数与 postMessage 协议见 [docs/embedding.md](../docs/embedding.md) |
| `DSH_EE_EMBED_CROSS_SITE` | 跨站 iframe 嵌入 v1 总开关，默认关闭。开启后 `POST /api/embed/sessions`、`POST /api/auth/embed/exchange` 才可用，且必须同时设置 `DSH_EE_EMBED_ORIGINS`（否则启动失败）。管理端「系统设置 → 跨站嵌入」可显式覆盖（数据库值优先） |
| `DSH_EE_EMBED_SESSION_TTL` | `ee_emb_` 嵌入会话有效期，默认 `2h`，允许 `1m`–`8h`；过期后宿主重新 mint 即可，不提供 refresh。管理端设置（分钟）非 0 时覆盖 |
| `DSH_EE_EXTENSION_TRUSTED_KEYS` | 受信任的扩展签名公钥（PEM 文件，可以放多把；公钥、证书、私钥文件都认）。**这是启动时读的只读兼容来源**：主要的信任根在库里（表 `trusted_signing_keys`，管理员用 `/api/admin/signing-keys` 增 / 换下 / 撤销，撤销后新装拒绝，历史保留）；同一个 key id 以库里的状态为准。不配时签了名的扩展也显示「不受信任」。改这个变量要重启，改库里立即生效 |
| `DSH_EE_DIRECTORY_TARBALL_HOSTS` | 企业目录 tarball 来源的主机白名单，逗号分隔，支持 `*.example.com`。为空时目录里的 tarball 只接受公网 https 地址（拒绝 localhost / 内网 / 链路本地地址，防 SSRF）；企业自己的内网对象存储要显式列进来。目录只登记来源；管理员显式安装扩展条目时才按这个策略下载 tarball（不自动安装 / 升级）。见 [docs/plugin-signing.md](../docs/plugin-signing.md) §8 |
| `DSH_EE_EXTENSION_REQUIRE_SIGNATURE` | 设为 `1` 时，没签名或签名无效的扩展不让安装（fail closed）；库里或 `DSH_EE_EXTENSION_TRUSTED_KEYS` 至少要有受信任的公钥，一把都没有时启动只警告、所有扩展都装不了。撤销的签名在任何策略下都不让新装。默认只在安装计划里提示，不阻断。见 [docs/plugins.md](../docs/plugins.md) §9.3 |
| `DSH_EE_EMBED_MINT_PER_MINUTE` | `POST /api/embed/sessions` 的限流：每 IP 每分钟次数，默认 `30`，允许 1–100000。计数在数据库 `embed_rates` 表里，多实例部署时是合计额度 |
| `DSH_EE_EMBED_EXCHANGE_PER_MINUTE` | `POST /api/auth/embed/exchange` 的限流：每 IP 每分钟次数，默认 `60`，允许 1–100000。同样跨实例合计；超限返回 `429` + `Retry-After: 60` |
| `DSH_EE_CSP` | 内容安全策略模式：`enforce`（未设置时的默认值；下发内置基线策略 + `frame-ancestors` 嵌入收口）/ `report`（`Content-Security-Policy-Report-Only`，只报告不阻断）/ `off`（显式关闭：只加现有的 `frame-ancestors` 收口，即升级前行为，回滚用）。`script-src` 用 index.html 内联脚本的 sha256 哈希（启动时从嵌入的前端产物计算），`frame-ancestors` 与 `DSH_EE_EMBED_ORIGINS` 合并；非法值启动失败。见 [docs/operations.md](../docs/operations.md) §10.1 |
| `DSH_EE_CSP_REPORT_URI` | CSP 违规报告地址（可选，`http(s)://…`）。`DSH_EE_CSP` 不是 `off` 时写进策略的 `report-uri`；dsh-ee 不自带收集端点。非法地址启动失败 |

## 健康检查

服务提供两个不用登录的探针，语义不同，部署时不要混用：

| 路径 | 语义 | 检查什么 | 返回 |
|---|---|---|---|
| `GET /healthz` | liveness（进程存活） | 只证明 HTTP 进程还能响应；不查数据库、不查磁盘 | 恒为 `200`，`{"status":"ok","version":"…"}` |
| `GET /readyz` | readiness（能否接流量） | 数据库 `Ping`、数据库迁移是否执行到当前二进制的最新版本、数据目录是否可写、主密钥是否已加载；整体超时 2 秒 | 全部通过 `200`，`{"status":"ok","version":"…","checks":{…}}`；任一失败 `503`，`{"status":"unready",…}` |

`/readyz` 的 `checks` 按依赖分项（`database`、`migrations`、`data_dir`、`secret_key`），每项只有 `status`（`ok` / `fail`）和失败时的固定 `message`；不含 DSN、地址、密钥或原始错误，原始错误只写服务端日志。响应带 `Cache-Control: no-store`。

- **liveness 用 `/healthz`**：数据库或数据目录出问题时进程本身没坏，不该重启；用 `/readyz` 做 liveness，依赖抖动会导致容器被反复重建。
- **readiness 用 `/readyz`**：实例从负载均衡 / Kubernetes Service 摘除，依赖恢复后再接回；滚动升级时也用它判断新实例是否可以接流量。
- systemd 没有内置的 readiness 探针：可以由外部监控 / 负载均衡调用 `/readyz`，或在启动后跑一次（见 [deploy/systemd/dsh-ee.service](../deploy/systemd/dsh-ee.service) 里的注释）。Kubernetes、Docker Compose 的探针示例见 [deploy/README.md](../deploy/README.md)。

```bash
curl -fsS http://127.0.0.1:8080/healthz   # 进程活着
curl -fsS http://127.0.0.1:8080/readyz    # 依赖就绪；-f 让 503 以非 0 退出
```

## 接口

管理与员工接口默认用会话 cookie；个别给命令行 / 自动化用的接口也接受 Bearer（见各行说明）。写操作必须 `Content-Type: application/json`（配合 SameSite=Lax 防 CSRF）。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/healthz` | 存活探针：只证明进程能响应，不查数据库 / 磁盘 |
| GET | `/readyz` | 就绪探针：数据库、迁移、数据目录、主密钥；未就绪返回 `503` |
| POST | `/api/auth/login` | `{username, password}` |
| POST | `/api/auth/login/mfa` | `{mfa_token, code}`：密码登录后的第二步；`mfa_token` 为 5 分钟内有效的短期挑战 |
| POST | `/api/auth/logout` | |
| POST | `/api/auth/refresh` | 刷新令牌轮换：`{refresh_token, client_kind?}` → 新 `{access_token, refresh_token, expires_in, refresh_expires_in, scopes, client_kind}`；需要开启 `DSH_EE_REFRESH_TOKENS`（关闭时 404）；旧 refresh 复用会吊销整族并返回 401 `invalid_grant` |
| POST | `/api/auth/introspect` | 令牌自省：Bearer 查自己，管理员用会话 + `{token}` 查任意令牌；只返回元数据（不返回明文 / 哈希） |
| GET | `/scim/v2/ServiceProviderConfig` | SCIM 2.0 发现接口；`Authorization: Bearer scim_…` |
| GET / POST | `/scim/v2/Users` | SCIM 用户列表（`filter=userName eq "…"` / `externalId eq "…"`，`startIndex` / `count`） / 预建 OIDC 用户；请求体用 `application/scim+json` |
| GET / PUT / PATCH / DELETE | `/scim/v2/Users/{id}` | 读取 / 整体替换 / 局部更新（含 `active`）/ 停用；`DELETE` 后从 SCIM 列表消失，账号保留并可被重新开通 |
| GET / POST | `/scim/v2/Groups` | SCIM 组列表（`filter=displayName eq "…"` / `externalId eq "…"` / `id eq "…"`）/ 创建组（成员只接受 SCIM 用户） |
| GET / PUT / PATCH / DELETE | `/scim/v2/Groups/{id}` | 读取 / 整体替换 / 局部更新（成员增删）/ 删除；组变更按主 OIDC 登录配置的组→角色映射同步角色 |
| GET / POST | `/api/admin/scim/tokens` | 管理员列出 / 生成 SCIM Bearer 令牌；明文只在创建响应返回一次；需要 `settings.manage` |
| DELETE | `/api/admin/scim/tokens/{id}` | 撤销 SCIM 令牌；立即生效；需要 `settings.manage` |
| POST | `/api/embed/sessions` | 宿主后端换一次性嵌入 code：`Authorization: Bearer ee_at_`（需 `agent` scope），`{app, host_origin, next?}`；需要开启 `DSH_EE_EMBED_CROSS_SITE`；60 秒一次性（sha256 落库，跨实例可用），绑定用户+应用+宿主 origin；每 IP 限流 |
| POST | `/api/auth/embed/exchange` | iframe 同源调用：`{code}` → `{token:"ee_emb_…", limited:true, expires_in}`；不 Set-Cookie；code 跨实例一次性，限流跨实例合计 |
| POST | `/api/auth/embed/logout` | `Authorization: Bearer ee_emb_…` 撤销本次嵌入会话（`revoked_at` 软删除，所有实例立即生效）；不影响网页会话 |
| GET | `/api/admin/embed-settings` | 管理端嵌入设置页：部署基线（env，只读）+ 有效值 + 数据库设置；需要 `settings.manage` |
| GET | `/api/admin/embed/stats?tz=` | 管理端嵌入运行概览：活跃会话、今日新建/过期/吊销、24h 拒绝（`embed.deny` 审计）、活跃应用 top 10；`tz` 是本地时区相对 UTC 的分钟数；只有聚合数量，不含用户/IP/令牌；需要 `settings.manage` |
| GET/PUT | `/api/settings`（embed 段） | `PUT /api/admin/settings` 的 `embed` 段：`crossSite`/`allowedOrigins`/`apps`/`sessionMinutes`；非管理员读不到该段 |
| GET | `/api/auth/me` | 当前用户、角色、有效权限点、是否超级管理员 |
| GET | `/api/me/menus` | 当前用户能访问的菜单（已按权限过滤，含隐藏页面） |
| POST | `/api/auth/password` | `{old_password, new_password}`，成功后所有会话失效 |
| POST | `/api/me/mfa/setup` | `{password}`：生成待确认的 TOTP 密钥、`otpauth_url` 与 PNG 二维码；重复调用会覆盖未确认的密钥 |
| POST | `/api/me/mfa/enable` | `{code}`：确认验证码后启用 TOTP |
| POST | `/api/me/mfa/disable` | `{password, code}`：关闭自己的 TOTP |
| DELETE | `/api/admin/users/{id}/mfa` | 管理员重置指定用户的 TOTP，并让该用户的会话失效；需要 `users.manage` |
| GET | `/api/me/keys` | 旧版 key、本月用量与额度 |
| POST | `/api/me/keys` | 自助创建旧版 key `{name, expires_at?}`，明文只返回这一次 |
| DELETE | `/api/me/keys/{id}` | 吊销自己的旧版 key |
| GET / POST | `/api/me/tokens` | 统一新旧令牌列表 / 创建 `ee_at_` `{name, scopes, monthly_token_limit?, allowed_models?, expires_in_days?}`；开启 `DSH_EE_REFRESH_TOKENS` 时创建响应额外带 `refresh_token` |
| DELETE | `/api/me/tokens/{id}` | 按 `at:` / `npm:` / `key:` 前缀吊销自己的令牌 |
| GET / POST | `/api/admin/users` | 用户列表（含角色） / 新建 `{username, password, display_name, department, role_ids?, monthly_token_limit?}`；机器人用 `account_type: bot` + `owner_id` 且不设密码；不传 `role_ids` 给默认的「员工」角色，不传额度默认 `0`（未分配） |
| PATCH | `/api/admin/users/{id}` | `{display_name, department, disabled, password}` 任选 |
| PUT | `/api/admin/users/{id}/roles` | `{role_ids}` 整体替换用户的角色 |
| GET / POST | `/api/admin/permissions` | 权限点列表 / 新建自定义权限点 `{code, name, group, description}` |
| DELETE | `/api/admin/permissions/{code}` | 删除自定义权限点（仍被菜单引用时拒绝） |
| GET / POST | `/api/admin/roles` | 角色列表（含权限与人数） / 新建 `{code, name, description, permissions[]}` |
| PATCH / DELETE | `/api/admin/roles/{id}` | 修改 `{name, description, permissions}` / 删除（内置角色不能删） |
| GET / POST | `/api/admin/access-reviews` | 访问评审列表 / 新建 `{title, scope?}`；`scope` 为 `privileged`（默认，管理类角色）或 `all`，创建时快照当前角色分配 |
| GET | `/api/admin/access-reviews/{id}` | 评审详情与角色分配条目 |
| POST | `/api/admin/access-reviews/{id}/items/{itemID}` | `{decision: "keep" \| "revoke"}`；撤销立即移除用户角色，复用角色分配的越权 / 不能改自己 / 互斥 / 最后超级管理员约束 |
| POST | `/api/admin/access-reviews/{id}/close` | 关闭评审；还有未决定条目时拒绝。关闭后决定不可再改 |
| GET / POST | `/api/admin/menus` | 全部菜单 / 新建 `{kind, title, path, page_key, icon, permission, parent_id, sort, visible}` |
| PATCH / DELETE | `/api/admin/menus/{id}` | 修改 / 删除（分组下有子项时拒绝） |
| PUT | `/api/admin/menus/order` | `{items: [{id, parent_id, sort}]}` 调整排序与分组 |
| POST | `/api/admin/menus/reset` | 恢复默认菜单 |
| PATCH | `/api/admin/users/{id}/quota` | `{monthly_token_limit, allowed_models, quota_expires_at}` 整份替换；显式 `null` 表示不限额 / 全部模型 / 永不过期 |
| GET / POST | `/api/admin/providers` | 上游列表 / 新建 `{name, vendor, base_url, api_key, priority, models?[]}`；不返回明文 key |
| PATCH / DELETE | `/api/admin/providers/{id}` | 修改 `{vendor, base_url, api_key, priority, enabled}` / 删除（连同模型） |
| POST | `/api/admin/providers/{id}/check` | 检查连接，返回上游提供的模型列表 |
| GET / POST | `/api/admin/models` | 全部模型 / 批量添加 `{provider_id, items: [{upstream_model, name?, display_name?}]}`，重名的跳过 |
| PATCH / DELETE | `/api/admin/models/{id}` | 修改 `{name, upstream_model, display_name, enabled}` / 删除 |
| GET / POST | `/api/admin/keys` | 旧版 key 列表 / 代发 `{user_id, name, expires_at?}`，明文只返回这一次 |
| DELETE | `/api/admin/keys/{id}` | 吊销旧版 key |
| GET / POST | `/api/admin/tokens` | 统一令牌筛选 / 给员工或机器人下发令牌。POST 也接受 Bearer：需 `keys.manage`（即开过管理模式的令牌），供 CI / 机器人程序化签发，审计 `token.issue` 记 `via=token`；字段 `{user_id, name, scopes?, client_kind?, client_name?, expires_in_days?, monthly_token_limit?, allowed_models?}`。见 [docs/token-lifecycle.md](../docs/token-lifecycle.md) §6 |
| POST | `/api/admin/tokens/revoke` | 按 id、用户、设备或部门批量吊销 |
| POST | `/api/auth/client-token` | API 客户端换令牌 `{client_id, client_secret}` → `{access_token, token_type, expires_in, scopes, client_id, client_name, client_kind, token_id}`；1 小时有效，无需会话；凭据错误统一 401 `invalid_client`，按 IP 限流 |
| GET / POST | `/api/admin/clients` | API 客户端列表（含禁用，带 owner 与最近使用）/ 注册 `{name, owner_user_id, scopes?}`；`client_secret` 只返回一次；需要 `keys.manage` |
| DELETE | `/api/admin/clients/{client_id}` | 注销 API 客户端（幂等）；已签出的令牌按自身有效期过期 |
| POST | `/api/device/code`、`/api/device/token` | 设备码发起与轮询领取（无需会话）；开启 `DSH_EE_REFRESH_TOKENS` 时领取响应额外带 `refresh_token` |
| GET / POST | `/api/device/{user_code}` | 查看设备信息 / 登录后批准或拒绝 |
| GET | `/api/settings` | 系统设置（登录即可读） |
| PUT | `/api/admin/settings` | 整份替换；按改动的段落校验权限（npm 源 / 上游段落也可由对应管理员修改） |
| GET | `/api/admin/directory/updates` | 企业目录更新检查（**只读**）：对比登记过的目录条目与已装扩展连接 / 企业 npm 源已上架插件版本，返回 `available / current / not_installed / unknown`，每条带 `current / target / channel / signature / installed_connection / auto_upgrade`；不下载、不安装、不升级。`auto_upgrade` 声明与设置 `directory.autoUpgrade`（默认 `false`）本期只展示、不执行。需 `connections.manage` 或 `settings.manage`。见 [docs/plugin-signing.md](../docs/plugin-signing.md) §8 |
| GET | `/api/catalog`、`/api/catalog/{包名}` | 能力市场：已上架的能力 / 详情（版本、检查结果、README） |
| GET / POST | `/api/me/packages` | 我发布的包与各版本状态 / 网页发布（请求体是 `.tgz`，`Content-Type: application/octet-stream`） |
| POST | `/api/me/packages/check` | 发布前预检：请求体同样是 `.tgz`，只解包并返回自动检查与发布冲突，不落库、不占用版本号 |
| POST | `/api/me/import-requests` | 申请引入社区包 `{name, version?, reason}` |
| GET / POST / DELETE | `/api/me/npm-tokens[/{id}]` | 我的 npm 令牌 / 新建 `{name, access: read\|publish}`（明文只返回一次）/ 吊销 |
| GET | `/api/admin/packages[/{包名}]` | 全部能力（含各种状态）/ 详情 |
| GET | `/api/admin/plugin-installs?days=&department=&name=` | 插件装机统计（需 `plugins.manage`）：员工 DSH 上报的已装插件按插件汇总（设备数、人数、启用数、低于企业源最新版的设备数、版本分布、来源类别），`managed` 表示企业 npm 源里有已上架版本；带 `name` 时附逐台设备明细。`days` 取 1–90，默认 30 |
| POST | `/api/dsh/plugin-inventory` | DSH 接入插件上报本机已装插件 `{plugins: [{name, version, enabled, official, source_kind}]}`，按设备（令牌族）整体替换；只收来源类别（`official/registry/git/path/url/other`），不收安装来源原文；最多 500 个，90 天未上报的记录自动清理 |
| PATCH | `/api/admin/packages/{包名}` | 修改展示信息 `{title, description, category, kind, icon, featured}` |
| GET / POST | `/api/admin/review` | 待审核版本 / 审核 `{name, version, action: approve\|reject\|unpublish\|restore, note}`；`version` 为空时下架或恢复整个包 |
| GET | `/api/admin/tarball?name=&version=` | 下载任意状态的 tarball（审核用） |
| GET | `/api/admin/registry` | npm 源统计与当前路由 |
| POST | `/api/admin/registry/check` | 检查上游 registry 连通性 |
| GET / DELETE | `/api/admin/npm-tokens[/{id}]` | 全部令牌 / 吊销 |
| GET | `/api/admin/upstream/feed` | 各插件源（dshfind 与第三方源）合并后的目录 + 本地镜像状态 |
| POST | `/api/admin/upstream/sync` | 预载 `{names, publish}`，返回任务 |
| GET | `/api/admin/upstream/jobs[/{id}]` | 预载 / 引入 / 导入任务与日志 |
| POST | `/api/admin/upstream/check-updates` | 立即检查已预载插件的新版本 |
| GET | `/api/admin/upstream/export?since=` | 导出离线包（tar） |
| POST | `/api/admin/upstream/import` | 导入离线包（请求体是 tar） |
| * | `/npm/…` | npm 协议：packument、tarball、publish、deprecate、dist-tag、whoami、`npm login` |
| GET | `/index/dsh-index.json` | DSH 插件索引（format 1，不需要令牌） |
| GET | `/setup.sh`、`/setup.ps1` | 员工电脑的一键接入脚本 |
| GET | `/v1/models` | `Authorization: Bearer sk-ee-…` |
| POST | `/v1/chat/completions` | 同上，OpenAI 格式，支持 `stream` |
| POST | `/beta/completions` | DeepSeek FIM beta 透传（`model`/`prompt`/`suffix`/`max_tokens`/`stream`），Bearer 同上；只转发给一个 `vendor=deepseek` 上游，不故障转移 |
| POST | `/beta/chat/completions` | DeepSeek Chat Prefix beta 透传，最后一条 `assistant` 消息要带 `prefix: true`；Bearer 同上 |
| POST / GET | `/v1/files` | DeepSeek Files 代理：multipart 上传（上限 100 MiB）/ 列表（查询串原样转发）；Bearer 令牌 + `models` scope |
| GET / DELETE | `/v1/files/{id}` | DeepSeek Files 代理：查 / 删单个文件；`file_id` 只允许字母、数字、`.`、`_`、`-` |
| POST | `/v1/tools/asr` | DeepSeek ASR 代理：multipart 音频（≤8 MiB）原样转发，返回转写 JSON |
| POST | `/v1/tools/tts` | DeepSeek TTS 代理：JSON（≤64 KiB）合成音频，音频流式回传 |
| POST | `/v1/tools/search` | DeepSeek Search 代理：JSON（≤64 KiB）搜索网页，结果数组原样返回 |
| POST | `/v1/tools/fetch` | DeepSeek Fetch 代理：JSON（≤64 KiB）抓取网页 Markdown |
| POST | `/v1/tools/ocr` | DeepSeek OCR 代理：multipart（≤100 MiB）识别文档/图片，换行保活后返回 JSON |
| POST / GET | `/anthropic/v1/files` | Anthropic 兼容 Files 代理：上传（≤100 MiB）/ 列表，需 `anthropic-beta: files-api-2025-04-14` |
| GET / DELETE | `/anthropic/v1/files/{id}` | Anthropic 兼容 Files 代理：查 / 删单个文件；鉴权可用 Bearer 或 `x-api-key` |
| POST | `/v1/responses`、`/responses` | OpenAI Responses API 兼容（v0）：`vendor=deepseek` 上游原生透传，其余 vendor 转 chat completions（降级）；`/responses` 是 DeepSeek 习惯的等价别名；见 [../docs/dev/responses-api.md](../docs/dev/responses-api.md) |
| GET | `/metrics` | 监控指标（Prometheus 文本格式）。需 `DSH_EE_METRICS=true`，且只允许本机 / 内网来源抓取；含按路由模板的 HTTP 请求数与耗时直方图、按上游/模型的模型调用数与耗时直方图、登录失败 / 限流计数、记账成功的推理 / 缓存命中 token 累计数（进程内累计，重启清零），以及嵌入指标 `dsh_ee_embed_sessions_active` / `dsh_ee_embed_denied_total` |

协议面（`/v1/*`、`/beta/*` 与 `/mcp`）的限流与 `X-Request-Id` 见上面「能力中心与 DSH 接入」；成功和 429 响应都带 `X-RateLimit-*`，429 另带 `Retry-After`。

### 走一遍

```bash
# 登录
curl -c ck -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"…"}' localhost:8080/api/auth/login

# 录入企业的 DeepSeek key
curl -b ck -H 'Content-Type: application/json' localhost:8080/api/admin/providers \
  -d '{"name":"deepseek","base_url":"https://api.deepseek.com","api_key":"sk-…","models":["deepseek-flash","deepseek-v4-pro"]}'

# 建员工，并给账号分配额度（每月 200 万 token，只允许两个模型）
curl -b ck -H 'Content-Type: application/json' localhost:8080/api/admin/users \
  -d '{"username":"zhang.wei","password":"至少十个字符的密码","department":"研发效能部"}'
curl -b ck -X PATCH -H 'Content-Type: application/json' localhost:8080/api/admin/users/2/quota \
  -d '{"monthly_token_limit":2000000,"allowed_models":["deepseek-chat","deepseek-reasoner"]}'

# 代发一个 key，或者让员工登录后自己 POST /api/me/keys 自助创建（额度共用账号的那一份）
curl -b ck -H 'Content-Type: application/json' localhost:8080/api/admin/keys \
  -d '{"user_id":2,"name":"zhang.wei 的 DSH"}'

# 员工用自己的 key 调用，任何 OpenAI 兼容客户端把 base_url 指向 http://<dsh-ee>/v1 即可
curl localhost:8080/v1/chat/completions -H 'Authorization: Bearer sk-ee-…' -H 'Content-Type: application/json' \
  -d '{"model":"deepseek-flash","messages":[{"role":"user","content":"你好"}]}'
```

## 已知限制

- 额度按 UTC 自然月重置，检查在请求前做，单次请求可能略微超出额度。
- 登录失败先按（用户名, IP）锁（15 分钟 5 次），再按客户端 IP 固定窗口限流（默认 15 分钟 50 次，只统计用户名或密码错误）；失败状态放在数据库表 `login_limits` 里，多实例共享同一份计数，只存 key 的 sha256。数据库不可用时退回实例内存计数，仍有限流，但多实例下额度会按实例数量放大。
- 按 IP 限流默认值取得比较宽，避免公司多人共用一个出口 IP 时把整个出口封死；如果出口 IP 背后人数很多，可以调大 `DSH_EE_LOGIN_IP_LIMIT`，或设成 `0` / `off` 关闭。`/metrics` 的登录计数也是进程内累计，重启清零、多实例各自独立。嵌入的 `dsh_ee_embed_denied_total` 同样是进程内计数；`dsh_ee_embed_sessions_active` 是数据库里的全库活跃会话数，多实例抓取到的是同一个值（Prometheus 用 `max()` 而不是 `sum()`），数据库不可用时这一行省略。
- 设备码发起 / 轮询与 API 客户端换令牌按 IP 的固定窗口计数在数据库表 `ip_rate_limits`（kind + IP 摘要），多实例共享同一份额度；窗口起点由第一次请求决定，依赖各实例时钟同步。数据库不可用时退回实例内存计数，仍然限流。
- `/v1/*`、`/beta/*` 与 `/mcp` 的每令牌限流计数在数据库（`shared_rate_limits`），多实例部署时是所有实例合计的额度；窗口按 wall clock 对齐，依赖各实例时钟同步（部署时开 NTP），边界有几秒偏差时额度最多多放出一小截，不会成倍放大。
- 共享限流在数据库不可用时退回单实例内存计数：仍然会 429，不会 fail open，也不会把 `/v1`、`/mcp` 整体打成 5xx；代价是多实例下额度暂时放大 N 倍，并会限频写告警日志。为避免无效令牌把限流表刷大，每个实例每个窗口最多为 1 万个 key 建行；其后的陌生 key 共用一个溢出 key（所有实例、所有陌生令牌合计不超过一次正常令牌额度），正常令牌数量远低于这个量级。
- 多实例部署：周期后台任务（LDAP/飞书/知识源同步、上游检查、接入插件发布、Desktop 版本同步、到期与清理）已用数据库租约选主（`background_leases`，默认开启，见 [docs/operations.md](../docs/operations.md) §9.2），同一任务不会重复执行；登录失败限流已用 `login_limits` 共享，设备码与 API 客户端 IP 限流已用 `ip_rate_limits` 共享。但上游 packument 的内存缓存、MCP 事件流等仍在单个进程里，多个实例同时启动时数据库迁移由 `migration_lock` 行锁串行化（同一时刻只有一个实例迁移，其余等待），tarball 默认存在本地磁盘，可配置 S3/MinIO 对象存储（见下），否则多实例需要共享存储（NFS 等）。启动时的 `FailRunningJobs` 已按实例（主机名+监听地址）做作业级归属（`sync_jobs.owner`）：管理员手动触发的镜像任务与离线包导入都记在创建它的实例名下，启动时只中断本实例与升级前无归属的 running 任务，不再误伤其它在线实例正在跑的任务；滚动升级期间旧版本实例创建的任务没有归属，仍可能被新实例启动时标中断。
- 离线包没有签名（导入时只校验每个 tarball 的 sha512）；dshfind 签名种子包对接后再加 ed25519 校验。
- 链路追踪只覆盖入口 HTTP、模型/扩展/连接复用 `upstream` 的请求、OIDC 和目录下载；npm 上游、DSH 发行包下载等使用独立 HTTP 客户端的请求暂未加 client span。OTLP 导出是异步批量，collector 不可用不影响业务请求。
- 对象存储模式只覆盖内容寻址 blob（npm tarball、知识库原件、包源文件等）；品牌图、Desktop 安装包、运行时产物仍在本地数据目录。`blob-gc` 不支持对象存储模式；bucket 清理需用生命周期或外部工具。只支持静态 S3 凭据，不支持 IAM 角色。
- 上游支持匿名、Bearer 令牌及 Basic 用户名密码认证的 npm 兼容端点；不提供 Maven、PyPI、OCI 等协议适配。配置方式见「企业制品仓库上游」。
