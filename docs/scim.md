# SCIM 2.0 用户开通与停用

> **状态：已实现（独立 PR）。** 当前只实现 SCIM 2.0 的 **Users**；Groups / 角色同步未实现。接口在 `server/internal/api/scim.go`，存储见 `server/internal/store/scim.go`，迁移见 `0068_scim.sql`。

## 1. 适用范围

- SCIM 管理的对象是 **经 SCIM 绑定、用于 OIDC 登录的员工账号**。
- 本地账号和 LDAP 账号不会被 SCIM 接管；给一个已存在的本地 / LDAP 同名账号创建 SCIM 用户会返回 `409 uniqueness`。
- 账号没有本地密码。首次用企业统一登录（OIDC）登录时，dsh-ee 按 OIDC 既有规则按用户名找到预建账号并绑定 `sub`；如果 OIDC 开启了「要求邮箱已验证」，预建账号的邮箱必须与 IdP 声明一致。
- SCIM 列表只返回绑定表中未删除的账号。已经用 OIDC 自动创建、但还没被 SCIM 接管过的账号不会出现在 `/scim/v2/Users` 列表里；IdP 提交 `POST /Users` 时会按用户名（邮箱前缀）认领它并建立绑定。
- 一个 IdP 可以生成多枚 SCIM 令牌，分别给不同租户或环境使用；令牌只在创建响应里显示一次。

## 2. 配置

1. 管理员进入「系统设置 → 登录方式」，找到 **SCIM 2.0**。
2. 页面显示 SCIM 基地址，例如 `https://dsh-ee.example.com/scim/v2`。
3. 生成令牌并立即复制到 IdP；请求头使用 `Authorization: Bearer scim_…`。
4. 在 IdP 的 SCIM 配置里：
   - Base URL：`<dsh-ee 地址>/scim/v2`
   - Authentication：Bearer Token
   - Content-Type：`application/scim+json`
   - 只启用 Users 同步；Groups 不需要配置。
5. 不需要同步时，在页面撤销对应令牌即可立即断开。

令牌只存 sha256；管理页显示最近使用时间和创建时间。系统审计日志记录 `scim.token_create` / `scim.token_revoke` 以及 SCIM 触发的 `user.create` / `user.update`（详情带 `source: scim`）。

## 3. 字段映射

| SCIM 字段 | dsh-ee 字段 / 行为 |
|---|---|
| `userName` | 存为 SCIM 绑定里的 `scim_username`（小写）。内部用户名取邮箱 `@` 前缀（例如 `alice@example.com` → `alice`），沿用 dsh-ee 的既有规则；不能映射时返回 400 |
| `externalId` | 存在 SCIM 绑定里，可按它过滤；全局唯一 |
| `displayName` / `name.formatted` | 用户显示名；都没有时用内部用户名 |
| `name.givenName` / `name.familyName` | 仅在完整创建 / PUT 时合成显示名；不做单独存储 |
| `emails` | 优先 `primary: true` 的邮箱，否则第一条；写入用户邮箱 |
| `active` | `false` 时停用账号并删除会话 / 连接凭据；`true` 时重新启用 |
| `id` | dsh-ee 数字用户 ID 的字符串形式；SCIM 客户端应使用它做后续 PATCH / PUT / DELETE |
| 其他核心属性 | 忽略；不会因为 IdP 发来未映射字段而失败 |

`displayName` / `emails` 在 PATCH 里可直接改；`name.givenName` / `name.familyName` 不支持单独更新。`userName` 即使改也要保持映射后的 dsh-ee 用户名不变，否则返回 400。

## 4. 接口

所有 `/scim/v2/*` 都需要 `Authorization: Bearer scim_…`，不要使用网页 cookie。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/ServiceProviderConfig` | 能力发现：支持 PATCH 和过滤，最多 200 条/页，不支持 bulk / sort / ETag |
| GET | `/ResourceTypes`、`/Schemas` | 只声明 User |
| GET | `/Users` | 列表。支持 `filter`：`userName eq "..."`、`externalId eq "..."`、`id eq "..."`、`active eq true/false`；`startIndex` 从 1 开始，`count` 默认 100、最多 200 |
| POST | `/Users` | 预建 OIDC 账号（或认领已有的同名 OIDC 账号）；重复且仍有效的绑定返回 409 |
| GET | `/Users/{id}` | 读取 |
| PUT | `/Users/{id}` | 整体替换核心字段；`userName` 仍须映射到同一个内部用户名 |
| PATCH | `/Users/{id}` | 支持 `replace` / `add` / 无 `path` 对象；支持 `active`、`displayName`、`name.formatted`、`emails`、`emails[...].value`、`externalId`、`userName`；未支持的属性忽略 |
| DELETE | `/Users/{id}` | 停用账号并软删除 SCIM 绑定，之后返回 204；再查返回 404；重新 `POST` 同 `userName` 会复用原账号 |

模式示例：

```bash
curl -sS \
  -H "Authorization: Bearer $SCIM_TOKEN" \
  -H 'Content-Type: application/scim+json' \
  -d '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"alice@example.com","displayName":"Alice","active":true}' \
  "$DSH_EE_URL/scim/v2/Users"
```

## 5. 尚未实现

- Groups / 角色同步；
- SAML 2.0（本 PR 不涉及）；
- SCIM bulk、排序、ETag / 条件请求；
- 通过 SCIM 修改密码或本地 / LDAP 账号。
