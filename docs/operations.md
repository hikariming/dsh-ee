# dsh-ee 运维手册

> 状态：按 `origin/main`（20aafbb，2026-11-12）核对代码与 `deploy/` 写成。**已实现**的按命令/配置写；**没有实现**的（备份工具、日志轮转、自动回滚等）标「设计」，见 §12。文中标「PR #N，合并后生效」的能力来自对应独立 PR（#118 微应用嵌入 v0/v1、#122 CLI、#123 Harness 发现、#127 CORS、#128 MCP 分页/写确认结构化），**均未合入基线**；能力以对应 PR 合入为准。多实例后台任务租约（§9.2）随多实例前置 PR 提供，合入后生效。
>
> 相关文档：[architecture.md](./architecture.md)（组件与数据）、[cli.md](./cli.md)（命令）、[troubleshooting.md](./troubleshooting.md)（错误码与修复）、[deploy/README.md](../deploy/README.md)（官方部署说明）。

## 1. 部署前检查

| 项 | 要求 | 依据 |
|---|---|---|
| 操作系统 | Linux（amd64 / arm64）；容器镜像基于 alpine，二进制静态链接 | `deploy/make-bundle.sh`、`Makefile release` |
| 数据库 | TiDB 或 OceanBase（MySQL 模式的租户）；库不存在且账号有建库权限时会自动创建 | `server/internal/config/config.go`、`deploy/README.md` |
| 数据目录 | 一个可写目录（容器里是 `/data` 卷），放 npm tarball 与缓存 | `DSH_EE_DATA_DIR` |
| 内存/CPU | 数据库另算；dsh-ee 本身很轻（演示站实测约 20 MB 常驻）。OceanBase 单机最低 2 核 8 GB | `deploy/README.md`、`deploy/demo/README.md` |
| 端口 | 默认 `127.0.0.1:8080`（容器里 `0.0.0.0:8080`），只应通过反向代理对外 | `DSH_EE_ADDR`、`Dockerfile` |
| HTTPS | dsh-ee 只提供 HTTP；TLS 在反向代理/负载均衡终止 | `deploy/README.md`「HTTPS 与访问地址」 |
| 外网 | 不必须。上游模型、npm 回源、DSH 分发、dshfind 目录都可能需要外网；隔离网用离线包导入 | `server/README.md`「npm 源」 |

### Conan 与 Raw 制品源

管理后台「分发与源 → npm 源」可配置独立的 Conan 2 和 Raw 托管源与只读代理；部署的反向代理需将 `/conan/` 和 `/raw/` 转发到 dsh-ee，并按需要调整请求体大小和超时。Raw 代理只连接公网 HTTP(S) 上游，Conan 代理指向 ConanCenter；均不会持久化代理制品。托管制品保存在数据库对应的数据目录中，备份和多实例共享存储时与 npm tarball 一起处理。命令和令牌权限见 [服务端 README](../server/README.md#conan-与-raw-源)。

### 员工 DSH 依赖镜像（Python / Java）

在管理后台「npm 源」底部配置 PyPI / Maven 镜像地址，例如 `https://nexus.corp/repository/pypi-group/simple`、`https://nexus.corp/repository/maven-public/`，按需填写用户名和密码 / 令牌，再显式保存。密码加密存库，设置接口不回显；留空保持原密码，清空地址并保存会移除该项和凭据。

dsh-ee 只通过已认证的 `/api/dsh/catalog` 下发地址和凭据，不代理或存储 Python / Java 包，也不把凭据写进可下载的接入组合包。**请使用只读账号，并通过 HTTPS 部署：员工机器会收到明文凭据。** 镜像变化会更新目录 revision / ETag，供接入插件轮询同步。

接入插件把 `pip.conf` 和 `settings.xml` 写入 DSH profile 的 `dsh-ee/` 目录（没有 profile 信息时退回 `$DSH_HOME/dsh-ee/`）；目录权限 0700、文件 0600。通过 DSH 进程环境中的 `PIP_CONFIG_FILE`、`MAVEN_ARGS` 供 shell 子进程使用，不修改员工自己的 `~/.pip` 或 `~/.m2`；Maven 需要 3.9+。启用 PyPI 时暂存并移除原有 `PIP_INDEX_URL` / `PIP_EXTRA_INDEX_URL`，移除镜像或卸载插件时恢复原环境；原 Maven 参数保留在镜像参数之后。旧服务端没有 `mirrors` 字段时不改变当前配置，返回空对象时清除镜像文件并恢复环境。该配置是便利设置，不是强制访问控制。

## 2. 部署

### 2.1 离线安装包（推荐给试点）

安装包 `dsh-ee-<版本>-linux-<amd64|arm64>.tar.gz` 里带镜像、compose 文件、`install.sh`、静态二进制和 systemd 单元，目标机器只需要 docker 与 docker compose v2。

```bash
tar xzf dsh-ee-v0.1.0-linux-amd64.tar.gz && cd dsh-ee-v0.1.0-linux-amd64
sha256sum -c SHA256SUMS

./install.sh tidb        # dsh-ee + 单机 TiDB（PD + TiKV + TiDB）
./install.sh oceanbase   # dsh-ee + 单机 OceanBase（宿主机至少 2 核 8 GB）
./install.sh external    # 只起 dsh-ee，连已有数据库：先在 .env 里填 DSH_EE_DSN
```

`install.sh` 第一次执行会生成 `.env`（`DSH_EE_SECRET_KEY`、`DSH_EE_BOOTSTRAP_ADMIN_PASSWORD` 等）并打印管理员密码；之后重复执行就是升级。启动后会轮询 `http://127.0.0.1:<端口>/healthz` 等就绪（最长约 16 分钟，OceanBase 首次启动慢）。

**一台主机只应有一个 dsh-ee 实例/数据卷**：compose 项目名固定 `dsh-ee`、数据卷固定 `dsh-ee-data`，在别的目录重跑安装（或误删 `.env`）会接管旧容器/数据卷、却生成新的 `DSH_EE_SECRET_KEY`，已加密的上游 key / 连接凭据随之解不开。`install.sh` 在没有 `.env` 且检测到主机上已有 dsh-ee 容器/数据卷时会直接退出；换目录、重装、恢复前先确认旧实例已停用、`.env` 已迁移/备份，确需继续时设 `DSH_EE_FORCE_INSTALL=1`。

企业 npm 上游可接 Nexus、Artifactory、GitLab / GitHub Packages、Verdaccio 等 npm 兼容端点，并使用 Bearer 或 Basic 认证。URL 示例、`upstream.auth` 设置与凭据保留 / 清除规则见 [服务端说明「企业制品仓库上游」](../server/README.md#企业制品仓库上游)。公共预设始终匿名；凭据不发给跨源 tarball 或插件目录源。

**`.env` 必须和数据库一起备份**：`DSH_EE_SECRET_KEY` 丢了，已存的上游模型 key、npm 仓库凭据、连接凭据就解不开了。

### 2.2 不用安装包：docker compose

```bash
cd deploy
cp ../server/.env.example .env      # OceanBase 还要 OB_TENANT_PASSWORD / OB_SYS_PASSWORD
docker build -t dsh-ee:latest ..    # 或 docker build --build-arg VERSION=… -t dsh-ee:…
docker compose -f compose.yml -f compose.tidb.yml up -d
```

- `compose.yml` 只起 dsh-ee；叠加 `compose.tidb.yml` 或 `compose.oceanbase.yml` 时数据库一起起。
- 数据卷：`dsh-ee-data`（容器内 `/data`）；TiDB 是 `tidb-data`，OceanBase 是 `ob-data` / `obd-cluster`。
- compose 里 `DSH_EE_DB_WAIT` 默认 `15m`，给数据库容器首次启动留时间。
- 数据库端口不对外暴露；生产请用独立部署的集群 + `./install.sh external`。

### 2.3 不用 docker：二进制 + systemd

```bash
install -m 755 dsh-ee /usr/local/bin/dsh-ee
useradd --system --home /var/lib/dsh-ee --create-home dsh-ee
install -d -m 700 /etc/dsh-ee
install -m 600 systemd/dsh-ee.env.example /etc/dsh-ee/dsh-ee.env   # 编辑 DSN、主密钥、管理员密码
cp systemd/dsh-ee.service /etc/systemd/system/
systemctl enable --now dsh-ee
```

systemd 单元（`deploy/systemd/dsh-ee.service`）已启用 `NoNewPrivileges`、`ProtectSystem=strict`、`ProtectHome`、`ReadWritePaths=/var/lib/dsh-ee`，并从 `/etc/dsh-ee/dsh-ee.env` 读配置。数据目录要落在 `ReadWritePaths` 里并归 `dsh-ee` 用户所有。

### 2.4 本地开发

```bash
# 起单机 TiDB（tiup 或 docker compose；项目里也有 deploy/compose.dev.yml 的 tidb）
~/.tiup/bin/tiup playground v8.5.8 --tag dsh-ee --tiflash 0 --without-monitor --host 127.0.0.1

cd server
cp .env.example .env.local         # 填 DSH_EE_SECRET_KEY：openssl rand -base64 32
set -a; . ./.env.local; set +a
go run ./cmd/dsh-ee                # 或 ../scripts/dev-backend.sh

DSH_EE_TEST_DSN='root:@tcp(127.0.0.1:4000)/' go test ./...   # 每次建随机库，跑完删除
go run ./cmd/seed                  # 可选：演示数据（角色、员工、额度、上游模型）
```

前端开发见根 README「Development」；要单文件产物在仓库根执行 `make build`。

### 2.5 反向代理与对外地址

代理后至少配置：

- `DSH_EE_PUBLIC_URL=https://<对外域名>`（npm tarball 下载地址、接入脚本、插件索引里的地址都按它生成；为空时按请求 Host/`X-Forwarded-*` 推断，生产不要依赖推断）；
- `DSH_EE_COOKIE_SECURE=true`；
- 或让代理传 `X-Forwarded-Proto`、`X-Forwarded-Host`、`X-Forwarded-For`；
- 请求体上限至少 200 MB（npm publish、离线包导入），或对 `/api/admin/upstream/import` 单独放开；
- 流式响应（`/v1/chat/completions` 的流式回答、`GET /mcp` 的事件流）要关闭代理缓冲，例如 nginx 的 `proxy_buffering off; proxy_read_timeout 600s;`（示例见 `deploy/demo/README.md`）。

## 3. 配置

全部配置来自环境变量（`server/internal/config/config.go`）。`server/.env.example`、`deploy/systemd/dsh-ee.env.example`、`deploy/install.sh` 生成的 `.env` 是三个起点模板。

| 环境变量 | 默认 | 必填 | 说明 |
|---|---|---|---|
| `DSH_EE_DSN` | — | 是 | MySQL 协议 DSN，如 `user@tenant:password@tcp(ob-host:2881)/dsh_ee` 或 `root:@tcp(127.0.0.1:4000)/dsh_ee`。库不存在且账号有权限时会尝试创建 |
| `DSH_EE_SECRET_KEY` | — | 是 | 32 字节 base64 主密钥，`openssl rand -base64 32`。用于 AES-256-GCM 加密存库的上游 key 与连接凭据；**丢了不可恢复** |
| `DSH_EE_ADDR` | `127.0.0.1:8080` | 否 | 监听地址；容器里固定 `0.0.0.0:8080` |
| `DSH_EE_BOOTSTRAP_ADMIN` | `admin` | 否 | 用户表为空时创建的管理员用户名 |
| `DSH_EE_BOOTSTRAP_ADMIN_PASSWORD` | 空 | 首次 | 初始管理员密码；用户表非空后不再使用 |
| `DSH_EE_COOKIE_SECURE` | `false` | HTTPS 时是 | 会话 cookie 加 `Secure`；走 HTTPS 必须设 `true` |
| `DSH_EE_SESSION_TTL` | `168h` | 否 | 网页会话有效期 |
| `DSH_EE_PUBLIC_URL` | 空 | 生产建议 | 对外地址，如 `https://ee.example.com`；生成 tarball/脚本/索引里的外部地址 |
| `DSH_EE_DATA_DIR` | `./data` | 否 | 数据目录；容器里 `/data` |
| `DSH_EE_DB_WAIT` | `2m` | 否 | 启动时等数据库就绪的最长时间，超时启动失败 |
| `DSH_EE_BACKGROUND_LEASE` | `true` | 否 | 多实例后台任务租约开关（§9.2）：周期任务每轮先抢数据库里的一条租约，只有 leader 实例执行。默认开启，单实例也安全；设为 `false` 时每个实例都会执行周期任务，只应在确认单实例部署时关闭 |
| `DSH_EE_BACKGROUND_LEASE_TTL` | `90s` | 否 | 后台任务租约有效期，`1s`–`1h`；持租实例按 1/3 TTL 续约。进程被强杀后最多这么久其他实例才能接管 |
| `DSH_EE_DATA_DSN` | 主库名 + `_data` | 否 | 数据中台库（可写账号）；设 `off` 关闭数据中台 |
| `DSH_EE_DATA_READ_DSN` | 自动创建只读账号 | 否 | 数据中台只读账号；账号没权限建用户时由 DBA 提供 |
| `DSH_EE_ADMIN_MODE_UNIT` | `1h` | 否 | **只给自动化测试**调整「管理模式 1/8 小时」里「1 小时」的长度，生产不要设 |
| `DSH_EE_RATE_LIMIT` | `60` | 否 | `/v1/*` 与 `/mcp` 的每令牌限流，单位「次/分钟」；计数在数据库 `shared_rate_limits` 里，多实例部署时是所有实例合计的一份额度，`0` 或 `off` 关闭 |
| `DSH_EE_NPM_RATE_LIMIT` | 关闭（`0`） | 否 | `/npm/*` 的每令牌限流，单位「次/分钟」；默认关闭，由运维按需开启。与 `DSH_EE_RATE_LIMIT` 分开计数、额度独立。一个依赖多的项目一次 `npm install` 可能上千请求，开启时请给足额度（建议 ≥3000），否则安装会被 429 拉长甚至失败 |
| `DSH_EE_NPM_CACHE_MAX_BYTES` | 不限（`0`） | 否 | npm 缓存（`blobs` 目录全部 tarball）总量上限，支持 `KiB/MiB/GiB/TiB` 或纯字节数；默认不限，按需开启。达到上限后拒绝新的写盘：上游按需回源、同步预载、发布、离线导入都返回 507，已缓存/已上架内容照常可读、不删除；不做自动淘汰。**开启前先看当前用量**（`du -sh $DSH_EE_DATA_DIR/blobs`，或启动日志「npm 缓存用量」），上限要高于当前用量并留足余量，否则一开启所有新写盘立即 507。用量启动时扫盘 + 写入累加，写盘前距上次全量扫描超过 5 分钟会重扫一次（多实例共享盘时低估最多一个周期） |
| `DSH_EE_NPM_FETCH_CONCURRENCY` | `16` | 否 | `GET /npm/…` 触发的上游按需回源 tarball 的并发上限（每实例一份）；已缓存 / 已上架的 tarball 直接读盘、不占名额 |
| `DSH_EE_NPM_FETCH_QUEUE_TIMEOUT` | `60s` | 否 | 回源名额满时请求排队等待的最长时间（`0`～`10m`）；等待超时或排队人数超过「并发上限 × 32」时返回 503 + `Retry-After`，npm CLI 会自动重试。`0`/`off` 表示不排队、满员立即 503 |
| `DSH_EE_AUDIT_WEBHOOK_URL` | 空 | 否 | 审计日志增量外发目标（完整 `http(s)://` 地址）；为空关闭。见 §7.2 |
| `DSH_EE_AUDIT_WEBHOOK_SECRET` | 空 | 否 | 审计 webhook 的 HMAC-SHA256 共享密钥；签名在 `X-DshEE-Signature: sha256=…` |
| `DSH_EE_AUDIT_WEBHOOK_BACKFILL` | `false` | 否 | 首次启用且游标不存在时是否从最早审计日志补发；已有游标时忽略 |
| `DSH_EE_DEMO_MODE` 等 `DSH_EE_DEMO_*` | 关闭 | 否 | 仅公开演示站使用（登录页显示初始账号、限制访问本机等）；`server/internal/config/config.go` 有完整列表 |
| `DSH_EE_CSP` | `enforce` | 否 | 内容安全策略：`off` / `report` / `enforce`。不设置时默认 `enforce`（下发内置基线策略，见 §10.1）；`off` 显式关闭完整策略、只保留 `frame-ancestors` 嵌入收口（升级前行为，回滚用）；`report` 用 `Content-Security-Policy-Report-Only` 只报告。非法值启动失败 |
| `DSH_EE_CSP_REPORT_URI` | 空 | 否 | CSP 违规报告地址（`http(s)://…`，可选）。`DSH_EE_CSP` 不是 `off` 时写进策略的 `report-uri`；非法地址启动失败 |

说明：

- **没有**从配置文件读取的设置（除 systemd/compose 的 env 文件）。大多数业务设置（npm 源、审核模式、登录方式、LDAP/OIDC/飞书、品牌、写确认方式、连接范围等）存在数据库里，在网页「系统设置」等页面改。
- **尚未合入基线的配置项**（合并后生效；当前设置不生效）：`DSH_EE_EMBED_ORIGINS`（微应用嵌入的宿主来源）、`DSH_EE_EMBED_CROSS_SITE`（跨站嵌入 v1 总开关，默认关闭，开启时必须同时配 origins）、`DSH_EE_EMBED_SESSION_TTL`（嵌入会话 TTL，默认 `2h`，允许 `1m`–`8h`）——以上见 PR #118；`DSH_EE_CORS_ORIGINS`（浏览器内第三方 Harness 的 CORS 白名单，默认关闭，见 PR #127）。合入后嵌入接线见 [troubleshooting.md](./troubleshooting.md) §6、[embedding.md](./embedding.md) 与 [cross-site-embedding.md](./cross-site-embedding.md)，CORS 见 §4.2。
- 数据库账号需要建库/建用户权限（数据中台会自动建 `<主库名>_data` 和只读账号）；若 DBA 不给，按 §3 的 `DSH_EE_DATA_*` 显式配置。

## 4. 首次启动与初始化

1. 确认数据库可达、`DSH_EE_DSN`/`DSH_EE_SECRET_KEY` 已设置。
2. 启动服务：首次会自动建库（如权限允许）、建表、按顺序执行迁移（`schema_migrations` 记录版本）。
3. 用户表为空且设置了 `DSH_EE_BOOTSTRAP_ADMIN_PASSWORD` 时创建初始管理员；没设置则日志告警「还没有任何用户」，此时应先补密码再重启。
4. 打开 `https://<域名>/login` 用初始管理员登录，改密码，按需要建角色/用户/模型接入/审核模式。
5. 验证：

```bash
curl -fsS https://<域名>/healthz          # {"status":"ok","version":"…"}
dsh-ee version                             # 二进制版本（容器里 docker compose exec dsh-ee dsh-ee version）
```

## 5. 升级

### 5.1 升级前

1. 读新版本发布说明与 `docs/` 里与本次升级相关的变更。
2. **备份**：数据库 + `DSH_EE_DATA_DIR` + `.env`（至少主密钥；见 §6）。
3. 只保留一个实例在跑：多实例同时启动时数据库迁移已用行锁串行化（见 §9.2），但升级不是滚动升级（§5.4），仍建议先升级一个实例、确认它迁移完成并启动成功后再升级其余实例。
4. 记下当前版本（`dsh-ee version`）和当前 `.env` 备份位置。

### 5.2 离线安装包升级

```bash
tar xzf dsh-ee-<新版本>-linux-amd64.tar.gz && cd dsh-ee-<新版本>-linux-amd64
cp /path/to/旧目录/.env .        # 保留主密钥、DSN、管理员密码
sha256sum -c SHA256SUMS
./install.sh                     # 载入新镜像、更新 .env 里的 DSH_EE_IMAGE、重建容器
curl -fsS https://<域名>/healthz
```

`install.sh` 的升级分支只改 `.env` 里的 `DSH_EE_IMAGE`，然后 `docker compose up -d`；数据在 compose 卷里不受影响。

升级时务必带上旧目录的 `.env`：把安装包解压到新目录直接跑、或在没有 `.env` 的目录重装，会被当成首次安装生成新的主密钥（`install.sh` 检测到主机上已有 dsh-ee 容器/数据卷会拒绝，见 §2.1）。

### 5.3 二进制 + systemd 升级

```bash
install -m 755 dsh-ee /usr/local/bin/dsh-ee.new && mv /usr/local/bin/dsh-ee.new /usr/local/bin/dsh-ee
systemctl restart dsh-ee
journalctl -u dsh-ee -n 100 --no-pager
```

### 5.4 升级过程中的数据库迁移

- 服务启动时自动执行未应用的迁移。迁移历史上有新增表/列，也有删列、改菜单等变更（例如 `0003_rbac.sql`、`0013_build.sql`），**不是纯新增**；升级前按 §6 备份，并读本版本发布说明。
- 迁移失败会直接启动失败，日志里带错误；先修复数据库权限/连接再重启，**不要**手工改 `schema_migrations`。
- 迁移执行期间服务不可用；大表加列/建索引的耗时取决于数据量，建议在维护窗口升级，并在升级前按 §6 备份。
- **升级后检查 `api_key_origin` 为空的历史上游**：本版本给 `providers` 加了 `api_key_origin`（写入 API Key 时绑定的上游 origin），迁移会把升级前已有上游的该字段写成空串。这些 key 在「改址必须重填 key」守卫上线之前可能已被发往改过的地址，而空串无法判定，所以**不阻断使用**，但会：
  - 启动时日志打一条 `WARN`，带上数量与上游名称（不含 key 与密文）；
  - 管理端「模型接入 → 上游」列表在这些上游上标出「API Key 待重新绑定」徽标（接口字段 `apiKeyOriginUnknown`）。
  处理方式：为这些上游**重填一次企业 API Key**（地址不变也要重填），保存后写入绑定 origin 并完成校验，告警与徽标随即消失；未重填前记录仍可用，这是可接受的残余窗口。

### 5.5 回滚

回滚 = 重新部署上一版二进制/镜像 + 保留原 `.env`（主密钥、DSN 不变）：

```bash
# 安装包方式
cd dsh-ee-<旧版本>-linux-amd64
cp /path/to/当前目录/.env .
./install.sh
# 或二进制方式：把旧 dsh-ee 换回去，systemctl restart dsh-ee
```

回滚前必须知道：

- 旧版通常忽略新版本新增的表和列（`server/README.md` 的升级说明），但迁移不保证只增；跨版本回滚前用备份与发布说明确认没有不兼容变更。
- **回滚后不要用旧二进制执行 `dsh-ee blob-gc --delete`**：回滚后数据库可能已经应用了更高版本的迁移。如果新版本新增了 blob 引用表，旧二进制的引用表清单（`server/internal/store/blobs.go`）不认识新表，会把新表引用的 blob 当成孤儿删掉。带 schema 闸门的版本会在 `--delete` 前比较 `schema_migrations` 与二进制内置迁移，数据库更新时拒绝执行并提示改用与服务端同版本的二进制；只有显式 `--force` 才继续。旧版本没有这个闸门，只能人工确认数据库里没有比二进制更新的迁移。
- **回滚后 `ee_at_` 统一令牌可能不可用**（`server/README.md`「升级与回滚」）：需要临时改回旧 `ee_npm_` / `sk-ee_` 令牌，或前滚回新版本。
- **没有自动回滚/降级迁移**；仓库没有保留上一版本的安装包，需自行存档。
- 数据库本身不做降级。跨大版本回滚建议直接用升级前的备份恢复到新库，而不是回滚二进制。

## 6. 备份与恢复（运维流程，不是内置功能）

> dsh-ee **没有内置备份/恢复命令**，也没有备份任务调度（[roadmap.md](./roadmap.md) 阶段 C 列了「备份与恢复说明并演练一次」，仍是待办）。下面是基于外部数据库工具的运维流程，工具名随数据库部署方式不同而变。

### 6.1 要备份什么

| 对象 | 内容 | 丢失后果 |
|---|---|---|
| 数据库 | 全部业务表（账号、令牌、npm 版本、连接、审计、用量…） | 灾难性；只能恢复到备份时间点 |
| `DSH_EE_DATA_DIR` | `blobs/`（已发布 tarball）、`brand/`、`dsh-releases/` 等 | 数据库里记录的已发布版本无法下载；品牌图丢失 |
| `.env` / 环境配置 | `DSH_EE_SECRET_KEY`、`DSH_EE_DSN`、管理员密码等 | 主密钥丢失 = 已存的上游 key、连接凭据永久解不开 |

### 6.2 建议流程

1. **数据库**：用数据库自己的备份工具做一致性备份（示例：TiDB 用 BR 或 Dumpling；OceanBase 用 OBDUMPER 或 OBS 备份；具体命令以对应版本官方文档为准）。至少要能恢复出一个与备份时刻一致的库。
2. **数据目录**：`rsync -a --delete` 或存储快照。建议在数据库备份完成后的短窗口内做，减少「库里有版本、blobs 里没有」的不一致。
3. **环境配置**：`.env`（或 systemd 的 env 文件）单独加密保存，和数据库备份分开存放；至少确认主密钥可读。
4. **记录版本**：`dsh-ee version` 与安装包版本一起记入备份说明。
5. **演练**：在测试环境按 §6.3 恢复一次，确认能登录、能下载已发布 tarball、能调用模型。

### 6.3 恢复到新实例

1. 准备新机器/新数据库；把备份恢复到数据库。
2. 把 `blobs/` 等内容放回 `DSH_EE_DATA_DIR`（目录属主要能被运行用户读写）。
3. 用**同一份** `DSH_EE_SECRET_KEY` 配置 `.env`，其余变量按新环境改（`DSH_EE_DSN`、`DSH_EE_PUBLIC_URL`、`DSH_EE_COOKIE_SECURE`）。
4. 启动服务并验证：
   - `GET /healthz` 返回 ok（进程活着）；`GET /readyz` 返回 200（数据库、迁移、数据目录、主密钥都就绪）；
   - 管理员能登录；「我的令牌」列表存在；
   - 从 npm 源下载一个已发布版本的 tarball（例如 `curl -f https://<域名>/npm/@<作用域>/<包名>/-/<包名>-<版本>.tgz`，带作用域；按是否要求令牌加 `Authorization`）；
   - `/v1/models` 用有效令牌能返回模型；
   - `/admin/audit` 能看到历史审计。

### 6.4 注意事项

- **不一致的窗口**：数据库备份晚于 blobs 备份 → 恢复后可能出现「版本记录在、tarball 不在」；反之只是多了孤儿文件（可清理）。出现前者时，重新发布或从离线包导入。
- **主密钥不能换**：换 `DSH_EE_SECRET_KEY` 等于让所有已加密凭据失效；换之前要重新录入上游 key / 连接凭据。
- **审计/用量表会持续增长**：备份体积和恢复时间随之增长；保留期设置尚未实现（设计）。

### 6.5 离线清理未引用文件

覆盖 Raw 文件后，旧内容可能仍存放在共享的 `blobs/` 目录。维护窗口内，先停止所有使用该数据库或数据目录的 dsh-ee 副本和导入、同步等写入进程，并备份数据库和数据目录。

这个命令会真正删文件，而且「数据库指错、数据目录对」时会把全部 tarball 当成未引用删光，所以按「先预览、核对、再删」的顺序来：

1. **先看预览目标。** 把 `DSH_EE_DSN` 和 `DSH_EE_DATA_DIR` 显式设置为这套实例配对的数据库和数据目录；`DSH_EE_DATA_DIR` 必须是**绝对路径**（相对路径会被拒绝，除非加 `--force`）。先不加 `--delete` 跑一次：

   ```sh
   dsh-ee blob-gc   # 默认只列出未引用文件的 SHA-512 和字节数，不删除
   ```

   输出开头会打印本次操作的目标与计数：`目标目录`（`DSH_EE_DATA_DIR/blobs` 的绝对路径）、数据库里引用的 blob 数、扫描到的 blob 文件数、未引用候选数，以及因「太新」跳过多少。核对这几个数字与这套实例的预期一致后，再看列出的每个候选（SHA-512 与字节数）。

2. **错配会被拒绝。** 加 `--delete` 时会先过两道配对闸门（只拦删除；预览只提示）：

   - 数据库里一条 blob 引用都没有、目录里却有候选：典型的「空库/新库 + 正确的数据目录」；
   - 均匀抽样最多 20 个数据库引用 key，其中 ≥90% 在数据目录里不存在：典型的「别的库 + 正确的数据目录」。

   任一闸门命中都会 **exit 1**、提示 `--force`，并且一个文件都不删。只有确认 `DSH_EE_DSN` 与 `DSH_EE_DATA_DIR` 确实属于同一套实例时，才用 `--force` 越过闸门。

3. **删除并看汇总。** 核对无误后：

   ```sh
   dsh-ee blob-gc --delete   # 先完整扫描、检查闸门，再逐项删除
   ```

   单个文件失败（权限、路径异常）不会中止整趟：其余候选继续删，失败项逐条打印，最后给出「成功 / 失败 / 跳过」汇总。退出码：0 全部成功；1 闸门拒绝或运行错误；2 用法/配置错误；3 有文件删除失败。

4. **`--min-age`（默认 24h）**：写入是「blob 先落盘、数据库行后提交」，刚上传、还没提交数据库行的文件在扫描时看起来就是未引用。默认跳过 24 小时内修改过的文件（计入「跳过」），避免误删这类文件；确认停机足够久、目录里没有正在写入的文件时，才考虑 `--min-age 0` 关闭宽限。它只是缓解，不是隔离保证——最稳妥的仍是整个清理期间保持所有写入进程停止。

清理会保留 npm 版本（包括已下架版本）、Conan/Raw 制品（包括未发布的 Conan 文件）和知识库原件引用的文件。临时上传和其他目录不在清理范围内。两个命令运行期间都不要恢复写入；正在上传的文件可能先落盘、后写入数据库。

`--delete` 前会先只读检查数据库 `schema_migrations` 是否比当前二进制新（回滚后旧二进制连上新库的典型形态）：数据库更新时拒绝删除，提示改用与服务端同版本的二进制，只有 `--force` 能覆盖这个检查；旧版本二进制没有这个检查，回滚后不要用它执行 `--delete`（见 §5.5）。

## 7. 日志

| 运行方式 | 看日志 |
|---|---|
| docker compose / 离线包 | `docker compose logs -f dsh-ee`（数据库容器同理） |
| systemd | `journalctl -u dsh-ee -f`、`journalctl -u dsh-ee --since '1 hour ago'` |
| 直接跑二进制 | stderr（slog TextHandler），可 `2>&1` 重定向到文件 |

日志格式与字段（`server/cmd/dsh-ee/main.go`、`server/internal/api/server.go`）：

- 每个请求一行：`msg=http method=GET path=/api/… status=200 ms=…`（不记 query、不记请求体/令牌）。
- 启动/关闭：`dsh-ee 已启动 addr=… version=…`、`正在关闭`；启动失败 `启动失败 err=…` 后进程退出。
- 数据库未就绪：`数据库还没就绪，3 秒后重试`；超过 `DSH_EE_DB_WAIT` 后失败。
- 后台任务/告警：清理过期会话失败、写审计日志失败、上游请求失败/切换、数据中台没开起来、镜像任务失败等。

**没有实现的**：日志级别开关、文件轮转、进程日志的 syslog/webhook 外发、慢请求日志（设计）。需要长期保留时用容器日志驱动或 journald 的轮转配置在外部处理。**审计日志在数据库里，不在进程日志里**，见 [architecture.md](./architecture.md) §6；审计日志可选 webhook 增量外发见 §7.2。

### 7.1 监控指标（`GET /metrics`）

`DSH_EE_METRICS=true` 时开放 Prometheus 文本格式的 `GET /metrics`，只允许本机 / 内网来源抓取（公网直连返回 404）。指标刻意保持低基数，不含账号、IP、模型或请求内容：

| 指标 | 类型 | 说明 |
|---|---|---|
| `dsh_ee_uptime_seconds` | gauge | 进程已运行秒数 |
| `dsh_ee_goroutines` | gauge | 当前 goroutine 数 |
| `dsh_ee_build_info{version="…"}` | gauge | 构建版本，值固定为 1 |
| `dsh_ee_login_failures_total` | counter | 用户名或密码错误的登录次数（含 npm login） |
| `dsh_ee_login_ip_limited_total` | counter | 因同一 IP 失败次数过多被 429 的登录请求数 |
| `dsh_ee_login_username_limited_total` | counter | 因用户名锁定被 429 的登录请求数 |
| `dsh_ee_usage_reasoning_tokens_total` | counter | 记账成功的推理（思考）token 累计数 |
| `dsh_ee_usage_cached_tokens_total` | counter | 记账成功的命中缓存 prompt token 累计数 |

- 计数都在进程内累计：重启清零，多实例各自独立；看长期趋势请用 Prometheus 的 `rate` / `increase`，不要直接拿 counter 当累计总量。
- 用量细项计数只在网关记账成功后累加，和 `usage_logs` 的口径一致；没有按用户 / 模型拆分标签，避免高基数。
- 指标接口不带登录鉴权，只靠来源限制；抓取端应直连服务，服务端不采信 `X-Forwarded-For`。

### 7.2 审计日志 webhook 外发

设置 `DSH_EE_AUDIT_WEBHOOK_URL` 后，服务按 `audit_logs.id` 游标把新审计事件批量投递到企业 webhook / SIEM。后台任务租约名是 `audit.webhook`，多实例部署时只有一个实例发送；投递失败的批次不推进游标，下一轮重试（至少一次）。游标存于 `audit_forward_state`，默认首次启用时从当前最大 id 之后开始。

建议使用 `https://` 目标并设置 `DSH_EE_AUDIT_WEBHOOK_SECRET`；未设置密钥时服务仍会投递，但会启动告警且请求不带签名。

| 环境变量 | 说明 |
|---|---|
| `DSH_EE_AUDIT_WEBHOOK_URL` | `http(s)://` 完整地址；为空关闭。启动时校验，不接受 URL 里的用户名密码 |
| `DSH_EE_AUDIT_WEBHOOK_SECRET` | 可选。设置后用 HMAC-SHA256 对**请求体原文**签名，放在 `X-DshEE-Signature: sha256=<hex>` |
| `DSH_EE_AUDIT_WEBHOOK_BACKFILL` | 默认 `false`。设为 `true` 且游标还不存在时，从最早审计日志开始补发；已有游标时不会重发 |

请求体（`POST`，`Content-Type: application/json`）：

```json
{
  "type": "dsh-ee.audit.batch",
  "version": 1,
  "sent_at": "2026-12-16T12:00:00Z",
  "events": [
    {
      "id": 100,
      "actor_id": 1,
      "actor_name": "admin",
      "action": "user.create",
      "target": "alice",
      "detail": {},
      "ip": "192.0.2.10",
      "via": "web",
      "token_id": null,
      "client": "",
      "created_at": "2026-12-16T11:59:59.999Z",
      "actor_display_name": "管理员",
      "actor_department": "运维部"
    }
  ]
}
```

每批最多 200 条，按 `id` 升序；`events` 字段与 `/api/admin/audit` 返回对象一致。收到 2xx 后游标才前进，非 2xx、超时和跳转都视为失败。webhook 客户端不跟随 3xx，避免把审计内容与签名送到其他主机。调整或重新开始补发前，先停用外发并删除对应游标：`DELETE FROM audit_forward_state WHERE name = 'webhook'`。

## 8. 健康检查

| 端点 | 说明 |
|---|---|
| `GET /healthz` | 公开，返回 `{"status":"ok","version":"<版本>"}`；Docker `HEALTHCHECK` 与 `install.sh` 都用它判断进程已启动 |
| `GET /readyz` | 公开，逐项检查 `database`（数据库 ping）、`migrations`（迁移是否到当前二进制的最新版本）、`data_dir`（数据目录可写）、`secret_key`（主密钥已加载）；全部通过 200 `{"status":"ok","checks":{…}}`，任一失败 503 `{"status":"unready",…}`；总超时 2 秒，响应 `Cache-Control: no-store` |

- **`/healthz` 只证明 HTTP 进程活着，不检查数据库**。数据库断了 `/healthz` 仍然 200，但登录/接口会报错。
- **要判断实例能不能接业务流量，用 `/readyz`**：它检查上面四项依赖，失败项的 `message` 是固定文案，不含 DSN、地址、密钥或原始错误（原始错误只写服务端日志）。
- 负载均衡 / Kubernetes 建议：**liveness 用 `/healthz`**（依赖抖动不该触发重启），**readiness 用 `/readyz`**（不健康时摘流量，恢复后自动接回）；滚动升级时也用它等新实例迁移完成。探针示例见 [../server/README.md](../server/README.md#健康检查) 与 [../deploy/README.md](../deploy/README.md)。
- `/readyz` 是单实例视角的依赖检查，不做多实例选主/协调；多实例同时首次启动的迁移串行化（行锁）见 §9.2。

## 9. 容量与扩展

### 9.1 会增长的东西

| 位置 | 增长来源 | 观察方式 |
|---|---|---|
| 数据库 | `usage_logs`（每次模型调用，含推理 / 缓存命中细项两列）、`audit_logs`（每个操作）、`npm_downloads`（每次下载）、`connection_calls`、知识库正文、应用数据行；`shared_rate_limits`（每实例每窗口最多约 1 万个 key，后台按窗口清理） | 数据库监控；`SELECT COUNT(*)` / 表大小 |
| `DSH_EE_DATA_DIR` | 每个已发布/镜像版本的 tarball、上游缓存、DSH 安装包镜像 | `du -sh <data dir>`、`du -sh <data dir>/blobs` |
| 进程内存 | 上游 packument 缓存、知识库索引、流式连接、MCP 事件流 | 容器/进程 RSS |

### 9.2 多实例部署前置（后台任务租约）

多实例部署时，周期后台任务在数据库表 `background_leases` 里**选主**：每轮先抢一条租约，只有抢到的实例执行；执行期间按 TTL/3 续约，任务结束释放，进程崩溃时 TTL 到期后其他实例接管。覆盖的任务：

| 租约名 | 任务 |
|---|---|
| `ldap.sync` | LDAP 目录同步（`sync_disable` 时禁用离岗账号） |
| `feishu.sync` | 飞书组织同步 |
| `extension.health` | 服务扩展清单健康检查 |
| `kb.source-sync` | 知识源定时同步 |
| `admin.elevation-expiry` | 管理模式到期：清 `admin_until`、写审计、通知 DSH 刷新工具 |
| `admin.recovery-expiry` | 停用到期的恢复账号 |
| `app.row-purge` | 清理已删除超过 30 天的应用数据行 |
| `runtime.chat-upload-gc` | 网页聊天附件回收：过期待发附件删行删文件；已结束轮次的原件/正文只删文件、保留历史元数据（启动先跑，之后每小时） |
| `dsh.releases` | Desktop 安装包同步/下载与启动恢复 |
| `connect.publish` | DSH 接入插件发布检查（启动、触发与每小时兜底） |
| `registry.check-updates` | 上游新版本检查（启动 1 分钟后、之后每 6 小时） |
| `audit.webhook` | 审计日志增量 webhook 外发（每 5 秒；失败退避重试，见 §7.2） |
| `sessions.sweep` | 过期会话/嵌入会话/确认码/设备码/写确认记录清理（每小时） |
| `embed.sweep` | 一次性 embed code 与限流窗口清理 |

- **数据库不可用时该轮跳过并记日志**，不会退化成「每个实例都跑」：这些任务本来就要读写数据库，库不可用时执行也做不成事；宁可晚一轮也不重复执行。单实例部署同样走这套逻辑，行为不变（只是多一条租约记录）。
- **优雅停机**释放租约，其他实例立刻可以接管；进程被强杀（kill -9 / OOM）时靠 `DSH_EE_BACKGROUND_LEASE_TTL` 到期，期间该任务暂停，不会双跑。
- **开关**：`DSH_EE_BACKGROUND_LEASE`（默认 `true`，单实例也安全）；只有确认是单实例部署时才可以设 `false`（例如回滚到旧版本期间不想多写这张表）。
- **多个实例同时启动时迁移已串行化**：启动迁移用 `migration_lock` 行锁选出一个实例执行 DDL，其它实例等待（最多 60s，超时启动失败、重启重试）；持有实例崩溃后 5 分钟陈旧锁可接管，不再要求先起一个再扩容（见 [architecture.md](./architecture.md) §4.1）。
- **共享存储**：`DSH_EE_DATA_DIR` 里的 npm tarball、品牌图、Desktop 安装包镜像都是本地磁盘；多实例要么挂同一份共享存储（NFS 等），要么在负载均衡上做粘性，否则下载/发布请求会落到没有文件的实例。对象存储仍是设计，没有实现。
- **进程内状态仍按实例独立**：登录失败限流、上游 packument 内存缓存、知识库关键词索引、MCP 事件流与「能力目录变化」通知（hub）都在各自进程里。后台任务只在 leader 实例写库/审计；管理模式到期的刷新通知由每个实例各自推给连到自己的 DSH 长连接（审计只写一份）。
- **触发型任务**（`connect.publish`、`dsh.releases`）：kick 只在收到请求的实例内存里，非 leader 收到后不会跨实例转发；靠 leader 的周期兜底补跑（connect 每小时、Desktop 版本 6 小时）。管理员在非 leader 实例点「立即发布/下载」由该实例直接处理（不是周期任务），多实例下同一资源的并发写仍按原有幂等/锁逻辑。
- **一次性状态已多实例安全**：从 DSH 打开网页的 handoff code、开始使用接入码、OIDC state/PKCE 存在数据库表 `ephemeral_states`，多个实例共享：A 实例生成，B 实例打开链接、收回调或轮询接入进度都能用。一次性由 `UPDATE … SET consumed_at=now() WHERE consumed_at IS NULL AND expires_at>now()` 的 affected rows 保证；过期状态由 `sweepEmbed` 每分钟清理一次（清理只回收空间，有效性判断不依赖它）。要求所有实例连同一个数据库、使用同一个 `DSH_EE_SECRET_KEY`（OIDC state 的 nonce/PKCE verifier 加密后落库）、系统时钟同步（TTL 按应用时间判断）。数据库不可用时这些功能直接失败（fail closed），**不会**回退到进程内存。
- **作业级归属按实例（主机名+监听地址）**：同步任务（管理员手动触发的镜像任务、离线包导入）创建时把实例标识（主机名+监听地址，即实例的 `DSH_EE_ADDR`）写进 `sync_jobs.owner`；启动时 `FailRunningJobs` 只把本实例与升级前无归属（`owner=''`）的 running 任务标成中断，不再打断其它在线实例上正在跑的任务。滚动升级期间旧版本实例创建的任务没有归属，仍可能被新实例启动时标中断——需要更强一致性时，先全部升到新版本再逐个重启，或暂停同步。Desktop 安装包的启动恢复已走租约。
- **每令牌限流已多实例共享**：`/v1/*` 与 `/mcp` 的每令牌限流已放到数据库共享固定窗口（`shared_rate_limits`）：所有实例合计一份额度，不会因为多实例部署按实例数量放大。窗口按分钟对齐，依赖各实例时钟同步（部署开 NTP）；上一窗口的行由后台每分钟清理（多实例重复执行幂等），判定本身不依赖清理任务。共享限流在数据库不可用时退回进程内计数（每实例一份额度）并限频写告警日志：仍然限流，不会 fail open，也不会因为限流存储故障把协议面整体打成 5xx。

此外仍属单实例边界：登录失败限流仍在进程内存里按实例各自计数；没有独立的队列/worker 进程。启动迁移用数据库行锁串行化（同一时刻只有一个实例执行 DDL，其它实例等待，最多 60s 后报错重试；持有实例崩溃后 5 分钟陈旧锁可接管），不再要求先起一个再扩容。

### 9.3 扩容与容量规划建议

- 先扩容数据库（TiDB/OceanBase 按各自最佳实践加节点），dsh-ee 进程本身不是瓶颈。
- 给 `DSH_EE_DATA_DIR` 留足空间：至少按「已发布版本数 × 平均 tarball 体积 × 2」估，另外留上游缓存与离线包余量。
- 审计/用量表按合规要求制定清理策略（保留期功能未实现，设计）；清理前先确认没有报表依赖。
- 大流量前检查反向代理的请求体上限、超时和缓冲设置（§2.5）。

## 10. 安全运维

| 任务 | 做法 |
|---|---|
| 保护主密钥 | `.env` 权限 600、和数据库备份分开加密保存；不要提交到仓库；轮换主密钥会让已加密凭据失效，必须重新录入 |
| 初始管理员 | 首次登录立即改密码；不要长期用 `.env` 里的初始密码 |
| 令牌 | 在 `/tokens`（员工）或 `/admin/tokens`（管理员）查看、吊销；按部门/设备批量吊销；旧 `ee_npm_`/`sk-ee_` 令牌权限较宽，新集成用 `ee_at_` |
| 员工禁用 | `/admin/users` 禁用后立即踢下线，API key 与 npm 令牌失效 |
| 管理权限 | 用角色分配最小权限；紧急情况用管理模式（1/8 小时）而不是长期给 admin scope；防提权规则见 [architecture.md](./architecture.md) §5.3 |
| 把自己锁在外面 | 在能连数据库的服务器上执行 `dsh-ee admin recover`（读与服务和相同的环境变量），生成 1 小时有效的恢复账号；用完改好角色即弃用 |
| 写确认 | `/admin/settings` 或 `PUT /api/admin/write-confirm`：`non_dsh`（默认）/ `always` / `off`；第三方自动化写操作前评估 |
| 反向代理 | 正确设置 XFF；限制来源；审计里的 IP 依赖直连对端是回环/内网时的 XFF 最后一跳 |
| 数据中台 | 只读账号由 dsh-ee 自动创建并加密保存；DBA 接手时用 `DSH_EE_DATA_READ_DSN` 显式提供 |
| 恢复账号 | `dsh-ee admin recover` 每次生成新的 `recover-*` 用户，审计记 `admin.recover`（`via=cli`），到期自动停用 |

`dsh-ee admin recover` 的输出示例：

```text
已生成恢复账号（2026-11-12 14:05 前有效，到期自动停用）：
  用户名：recover-1a2b3c4d
  密码：  …
用它登录网页，把管理角色重新分好后就不要再用。
```

### 10.1 内容安全策略（CSP）

默认 `DSH_EE_CSP=enforce`：HTML 出口在「微应用嵌入」那套 `frame-ancestors` 收口之上，再下发一份内置基线策略；`frame-ancestors` 与嵌入配置**合并**，不会因为开 CSP 把嵌入收口覆盖掉。旧版本默认 `off`（只加 `frame-ancestors`）：升级后如果某个部署依赖旧行为，显式设 `DSH_EE_CSP=off` 重启即可回滚。

| `DSH_EE_CSP` | 响应头 | 效果 |
|---|---|---|
| `enforce`（默认，不设置时） | `Content-Security-Policy: <完整策略，含合并后的 frame-ancestors>` | 阻断违规请求 |
| `report` | `Content-Security-Policy-Report-Only: <完整策略>` + 仍带 `Content-Security-Policy: frame-ancestors …` | 不阻断页面；浏览器控制台与 `report-uri` 收集违规。嵌入边界仍强制执行 |
| `off` | `Content-Security-Policy: frame-ancestors …` | 显式关闭完整策略（升级前行为，回滚用） |

完整策略（`enforce` / `report` 相同）：

```text
default-src 'self'; script-src 'self' 'sha256-<index.html 内联脚本哈希>'; style-src 'self' 'unsafe-inline';
img-src 'self' data: blob: https:; font-src 'self' data:; connect-src 'self'; base-uri 'self';
object-src 'none'; form-action 'self'; frame-src 'self';
frame-ancestors 'self' <仅 /a/*：DSH_EE_EMBED_ORIGINS 与设置里追加的来源>
```

- `script-src` 的哈希在启动时从**实际嵌入、实际下发的那份** `index.html` 计算（首屏主题 + 语言/标题的内联脚本），构建产物变了哈希跟着变，不需要手工维护；不会用 `'unsafe-inline'` 兜底，也不开 `'unsafe-eval'`。没有嵌入前端（HTML 不由本进程提供）时 `script-src` 只有 `'self'`。
- `style-src 'unsafe-inline'` 是必要的：Tailwind 产物走同源 `/assets/*.css`，但 React 的 `style={{…}}` 内联 style 属性只能由 `'unsafe-inline'` 放行（哈希和 nonce 管不到 style 属性）。
- `img-src` 放行 `data:` / `blob:` / `https:`：品牌 logo 走同源接口；品牌设置里本地图片裁剪用 `blob:` 预览；插件市场图标可能是外部 https 图片。
- `object-src 'none'`、`base-uri 'self'`、`frame-src 'self'`、`form-action 'self'`、`connect-src 'self'`：前端不用 `<object>`、跨站 `<base>`/子框架/表单/API，按最小权限收紧。
- `DSH_EE_CSP_REPORT_URI`（可选）：写进策略的 `report-uri`，浏览器把违规 POST 过去（`Content-Type: application/csp-report`）。dsh-ee 不自带收集端点，用现有日志/网关或反向代理接；建议先设 `report` 模式观察。
- 只作用于本进程下发的 `text/html`：JSON、静态资源、3xx 重定向、SSE 流不受影响。前端单独部署（HTML 由 nginx 等提供）时，本进程不会给那些 HTML 加 CSP，要在实际提供 HTML 的那层配置。
- 上线顺序：升级后默认就是 `enforce`；要观察可临时设 `report`（看浏览器控制台或报告端点），确认无违规再切回 `enforce`。切换需要重启；回滚把变量设成 `off` 重启即可。
- 已知边界（`enforce` 下按当前策略可能被拦，先看 `report` 再决定是否放开）：外部字体/CDN 不在 `font-src` / `connect-src` 放行之列；内联事件属性与 `javascript:` URL 不能靠哈希放行（当前前端没有）。
- 反代不要再写第二份 `Content-Security-Policy`（多份会按交集执行，可能让这里的配置静默失效）；也不要加 `X-Frame-Options`。验收：`curl -sI https://ee.example.com/login | grep -i 'content-security-policy'`，默认（`enforce`）应看到以 `default-src 'self';` 开头、以 `frame-ancestors 'self'` 结尾的完整策略；`DSH_EE_CSP=off` 时只看到 `frame-ancestors 'self'`；`report` 模式下同时能看到 `content-security-policy-report-only`。

## 11. 常见运维任务速查

| 我要… | 做什么 |
|---|---|
| 看版本 | `dsh-ee version`；容器里 `docker compose exec dsh-ee dsh-ee version` |
| 重启 | `docker compose restart dsh-ee`；systemd `systemctl restart dsh-ee` |
| 看日志 | §7 |
| 判断进程是否活 | `curl -fsS http://127.0.0.1:8080/healthz` |
| 判断依赖是否就绪 | `curl -fsS http://127.0.0.1:8080/readyz`（失败返回 503，`checks` 里能看到是哪一项） |
| 看数据库连不上 | 日志里的 `连接数据库: …`；检查 DSN、网络、库权限；`DSH_EE_DB_WAIT` 内会重试 |
| 升级 | §5；升级前备份 §6 |
| 回滚 | §5.5；注意 `ee_at_` 令牌与新增表 |
| 备份/恢复 | §6（外部工具流程，非内置） |
| 解锁管理员 | `dsh-ee admin recover` |
| 吊销某个人的令牌 | `/admin/tokens`；或员工自己在 `/tokens` 吊销 |
| 关掉/打开数据中台 | `DSH_EE_DATA_DSN=off` 重启；开不起来只影响这一块 |
| 检查插件发布链路（PR #122，合并后生效） | `dsh-ee doctor`、`dsh-ee package check <tgz>`（见 [cli.md](./cli.md)；能力以 #122 合入为准） |
| 排查报错 | [troubleshooting.md](./troubleshooting.md) |

## 12. 明确没有实现（设计）

有独立 PR、尚未合入基线的能力：微应用嵌入 v0/v1（#118）、`package check`/`doctor`（#122）、Harness 发现（#123）、浏览器内 CORS 白名单（#127）、MCP `tools/list` 分页与写确认 `_meta`（#128）；能力以对应 PR 合入为准。下表是真正没有实现、也没有对应 PR 的部分。

| 能力 | 现状 |
|---|---|
| 内置备份/恢复命令、定时备份、演练脚本 | 没有；按 §6 用外部工具 |
| 自动升级、降级迁移、版本回滚工具 | 没有；手工换二进制/安装包 |
| 链路追踪、慢请求日志 | 没有；只有文本日志、最小 `/metrics`（§7.1）与 `/healthz` |
| 日志级别/轮转/syslog/Webhook | 没有；在外部日志设施处理 |
| 审计导出、保留期、外发 | 审计 webhook 增量外发已实现（§7.2）；导出与保留期设置尚未实现，只有 `/admin/audit` 页面查询 |
| 多实例完整水平扩展 | 周期后台任务已用 `background_leases` 租约选主、一次性状态已入数据库 `ephemeral_states`、同步任务已按实例（主机名+监听地址）做作业级归属（§9.2）；每令牌/嵌入限流已用数据库共享（`shared_rate_limits`/`embed_rates`），登录限流、缓存、预载任务、MCP 事件流仍在进程内存，tarball 在本地磁盘，启动迁移已用数据库行锁串行化（`migration_lock`）；共享存储/对象存储没有 |
| 零停机升级、滚动升级 | 没有；升级期间服务不可用 |
| 容量/限流面板 | 没有；限流头、`Retry-After` 与共享计数语义见 [architecture.md](./architecture.md) §7 与 §9.2 |
| 备份一致性编排（数据库 + blobs 同一快照） | 没有；靠运维窗口与流程约束 |
