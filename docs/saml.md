# SAML 2.0 企业统一登录

> 相关代码：`server/internal/api/saml.go`、`server/internal/api/saml_test.go`；前端配置页 `web/src/pages/admin/saml-settings.tsx`。

## 范围

dsh-ee 作为 SAML 2.0 Service Provider（SP），支持 SP 发起的登录：

- 浏览器访问 `GET /api/auth/saml/start` → 生成签名的 AuthnRequest（HTTP-Redirect）→ 跳转 IdP。
- IdP 通过 HTTP-POST 把 Response 发到 `POST /api/auth/saml/acs`；验证签名、Issuer、Audience、Destination、InResponseTo、时间条件，支持加密断言。
- 登录成功后按 NameID 和可配置属性创建 / 更新账号并建立网页会话。
- 登录失败写 `auth.login_failed` 审计，成功写 `auth.login`（`via=saml`）。

当前**不支持**：IdP 发起的登录、Single Logout（SLO）、SAML 组属性到角色映射、多个 SAML IdP、AuthnRequest 的 HTTP-POST 绑定、签名的 SP 元数据、网页上的 SP 密钥轮换。

## 配置步骤

1. 在「系统设置 → 登录与认证 → 企业统一登录（SAML 2.0）」填写 IdP 的 SAML 2.0 Metadata XML，保存。
   - 元数据必须包含 HTTP-Redirect 的 `SingleSignOnService` 和至少一张签名证书；服务端会在保存时校验。
   - 元数据按粘贴内容固定保存，不在运行时拉取；IdP 轮换签名证书或改 SSO 地址后，需要重新粘贴并保存。
   - 还没拿到 IdP 元数据时，可以先保持关闭、留空元数据保存一次，生成 SP 密钥和元数据；配置好 IdP 后再回来填 IdP 元数据并开启。
2. 把页面上的 SP Entity ID、ACS 地址或 SP 元数据 XML 导入 IdP：
   - Entity ID：`<对外地址>/api/auth/saml/metadata`
   - ACS：`<对外地址>/api/auth/saml/acs`，绑定 HTTP-POST
   - SP 元数据：`<对外地址>/api/auth/saml/metadata`
3. 开启 SAML 登录并保存。登录页出现「用{名称}登录」按钮，本地密码登录仍然可用。

`<对外地址>` 来自 `DSH_EE_PUBLIC_URL`，未设置时按请求的 Host / `X-Forwarded-*` 推断。**生产环境应显式设置稳定且 HTTPS 的 `DSH_EE_PUBLIC_URL`**：Entity ID 和 ACS 地址都由它生成，换域名会导致 IdP 里已登记的 SP 信息失配。

SAML ACS 是跨站 POST，登录状态 cookie 使用 `SameSite=None`，所以浏览器端必须走 HTTPS，并设置 `DSH_EE_COOKIE_SECURE=true`（`DSH_EE_PUBLIC_URL` 为 `https://...` 时默认开启）。纯 HTTP 部署下浏览器会丢弃这个 cookie，SAML 登录无法完成。

## 属性映射

配置项都是可选的，按 SAML Attribute 的 `Name` 或 `FriendlyName` 匹配，不区分大小写：

| 配置项 | 默认 / 留空行为 |
|---|---|
| 用户名属性 | 留空使用 NameID；邮箱形式的用户名取 `@` 前部分，其它值做小写和格式校验；仍不合法时使用 `saml-<NameID 摘要>` |
| 显示名属性 | 留空使用用户名 |
| 邮箱属性 | 默认 `mail`；留空不写 |
| 部门属性 | 默认 `department`；留空不写 |

NameID 是账号的身份主键（存放在 `users.external_dn`）。请让 IdP 使用稳定的 NameID（邮件地址或持久标识），不要使用 transient NameID，否则每次登录会被当成新用户。IdP 改了 NameID 后，已有账号需要管理员在用户管理里解除 SAML 身份绑定再重新绑定；管理员接口创建账号时可以用 `auth_source=saml` 预建账号（当前网页建号表单未列出 SAML）。

首次登录默认自动建号，新账号额度为 0、角色为「员工」；关闭自动建号后只有管理员预建的 SAML 账号能登录。同名本地 / LDAP / OIDC 账号不会被 SAML 认领。登录时会同步显示名、部门和邮箱，但不改变已有账号的用户名与角色。

## SP 密钥与安全

- 第一次保存配置时生成 RSA 2048 位 SP 密钥和自签名证书（有效期 10 年）；私钥用主密钥 AES-GCM 加密存库，接口不回显。
- AuthnRequest 使用 RSA-SHA256 签名；IdP 签名的断言 / 响应也必须使用 SHA-256（拒绝 SHA-1）。IdP 可按 SP 元数据里的加密证书加密断言，SP 用对应私钥解密。
- 登录请求的 state、AuthnRequest ID 存在 `ephemeral_states`（多实例共享），回调时校验 `RelayState` 和浏览器 cookie，再由 IdP 签名响应中的 `InResponseTo` 绑定这次请求。
- SP 密钥参与 IdP 信任，当前没有网页轮换入口。更换主密钥会导致库里的 SP 私钥无法解密，需要重新生成 SP 密钥并在 IdP 更新元数据。

## 测试

`TestSAMLLoginFlow` 用 `samlidp` 起一个测试 IdP，覆盖：

- 默认无 SP 密钥、配置校验、保存后生成 SP 元数据；
- 登录启动、IdP 签名的 Response、加密断言解密、首次建号、会话与 `/api/auth/me`；
- 关闭自动建号后拒绝未开通用户，以及管理员预建的 SAML 账号首次登录绑定 NameID；
- 篡改响应后签名校验拒绝登录。

运行：

```bash
cd server
DSH_EE_TEST_DSN='root:@tcp(127.0.0.1:4000)/' go test ./internal/api -run TestSAMLLoginFlow -count=1
```
