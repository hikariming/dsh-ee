package api

import (
	"net/http"

	"github.com/hikariming/dsh-ee/server/internal/rbac"
)

// authKind 是一条路由的认证方式。
type authKind int

const (
	// authNone：公开接口，或自带认证（令牌、npm 协议、网关）。
	authNone authKind = iota
	// authUser：网页会话。
	authUser
	// authAgent：DSH 里的接入插件带 agent 范围的令牌，等价于代这位员工操作。
	authAgent
	// authConfig：网页会话，或带 config 范围的令牌（命令行 dsh-ee config …、Agent 改权限配置时用）
	authConfig
	// authUserToken：网页会话，或带任意范围的令牌（命令行 dsh-ee package check … 用）。
	// 令牌权限按账号权限与范围求交，再按路由权限点校验；没有 Authorization 时仍按网页会话处理。
	authUserToken
)

// route 是路由表的一行。网页接口与 Agent 工具同源：处理函数只有一份，
// 校验、审计、通知、额度等副作用在两边完全一致。
type route struct {
	pattern string
	h       http.HandlerFunc
	auth    authKind
	// 任一即可；空表示只需登录
	perms []string
	// 对应的 Agent 工具；nil 时必须出现在 agentExcluded 或 agentPending 里（有测试卡住）
	agent *agentSpec
}

// handler 是注册到 mux 的完整处理链（含认证）。
func (r route) handler(s *Server) http.Handler {
	switch r.auth {
	case authUser:
		return s.requireUser(r.inner(s))
	case authAgent:
		return s.requireAgent(r.inner(s))
	case authConfig:
		return s.requireConfig(r.inner(s))
	case authUserToken:
		return s.requireUserOrToken(r.inner(s))
	}
	return r.inner(s)
}

// inner 是认证之后的处理链：权限点校验、multipart 临时文件清理加处理函数。Agent 工具调用直接走这里。
func (r route) inner(s *Server) http.Handler {
	var h http.Handler
	switch {
	case s.opts.DemoSite != nil && demoSiteBlocked[r.pattern]:
		h = http.HandlerFunc(demoSiteRefuse)
	case len(r.perms) > 0:
		h = s.requirePerm(r.perms...)(r.h)
	default:
		h = r.h
	}
	// 认证中间件用 r.WithContext 造请求副本交给 handler，net/http 只清理原请求上的
	// multipart 临时文件；统一在 handler 之前收口清理副本上的（见 withMultipartCleanup）。
	return withMultipartCleanup(h)
}

// routes 是全部 HTTP 路由。前端静态资源与 404 兜底不在表里，见 Handler。
func (s *Server) routes() []route {
	pub := func(pattern string, h http.HandlerFunc) route { return route{pattern: pattern, h: h} }
	// 登录即可；每个接口按权限点校验，菜单只是前端的展示配置
	usr := func(pattern string, h http.HandlerFunc) route { return route{pattern: pattern, h: h, auth: authUser} }
	prm := func(pattern string, h http.HandlerFunc, codes ...string) route {
		return route{pattern: pattern, h: h, auth: authUser, perms: codes}
	}
	cfg := func(pattern string, h http.HandlerFunc, codes ...string) route {
		return route{pattern: pattern, h: h, auth: authConfig, perms: codes}
	}
	agt := func(pattern string, h http.HandlerFunc, codes ...string) route {
		return route{pattern: pattern, h: h, auth: authAgent, perms: codes}
	}
	// 网页和命令行共用的接口：浏览器带会话，命令行带访问令牌（DSH_EE_TOKEN）
	prmt := func(pattern string, h http.HandlerFunc, codes ...string) route {
		return route{pattern: pattern, h: h, auth: authUserToken, perms: codes}
	}

	rs := []route{
		pub("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, 200, map[string]string{"status": "ok", "version": s.opts.Version})
		}),
		// 监控抓取用，默认关闭且只允许本机 / 内网来源，见 metrics.go
		pub("GET /metrics", s.handleMetrics),
		// 就绪探针：数据库、迁移、数据目录、主密钥；给负载均衡 / 编排系统判断能否接流量。
		pub("GET /readyz", s.handleReadyz),

		// 示例内容里的演示差旅系统，只认示例连接带的密钥
		pub("GET /demo/travel/summary", s.handleDemoSummary),
		pub("GET /demo/travel/claims", s.handleDemoClaims),
		pub("POST /demo/travel/claims", s.handleDemoCreateClaim),
		pub("GET /demo/travel/monthly", s.handleDemoMonthly),
		pub("GET /demo/crm/summary", s.handleDemoCRMSummary),
		pub("GET /demo/crm/customers", s.handleDemoCRMCustomers),
		pub("GET /demo/crm/customers/{id}", s.handleDemoCRMCustomer),
		pub("GET /demo/crm/renewals", s.handleDemoCRMRenewals),
		pub("POST /demo/crm/visits", s.handleDemoCRMVisit),
		pub("GET /demo/itsm/summary", s.handleDemoTicketSummary),
		pub("GET /demo/itsm/tickets", s.handleDemoTickets),
		pub("POST /demo/itsm/tickets", s.handleDemoCreateTicket),
		pub("GET /demo/itsm/categories", s.handleDemoTicketCategories),

		pub("GET /api/auth/methods", s.handleAuthMethods),
		pub("POST /api/auth/init-admin", s.handleInitAdmin),
		pub("GET /api/auth/oidc/start", s.handleOIDCStart),
		pub("GET /api/auth/oidc/callback", s.handleOIDCCallback),
		pub("GET /api/auth/saml/start", s.handleSAMLStart),
		pub("POST /api/auth/saml/acs", s.handleSAMLACS),
		pub("GET /api/auth/saml/metadata", s.handleSAMLMetadata),
		pub("POST /api/auth/feishu/card", s.handleFeishuCard),
		pub("POST /api/auth/feishu/event", s.handleFeishuChatEvent),
		prmt("GET /api/me/feishu-chat", s.handleFeishuChatStatus),
		agt("GET /api/me/feishu-chat/next", s.handleFeishuChatNext),
		agt("POST /api/me/feishu-chat/{id}/reply", s.handleFeishuChatReply),
		usr("GET /api/me/channels", s.handleMyChannels),
		usr("POST /api/me/channels/code", s.handleChannelCode),
		usr("DELETE /api/me/channels/{id}", s.handleChannelUnlink),
		usr("POST /api/me/channels/{id}/wechat", s.handleWeChatStart),
		usr("POST /api/me/channels/{id}/wechat/poll", s.handleWeChatPoll),
		usr("GET /api/me/identities", s.handleMyIdentities),
		usr("DELETE /api/me/identities/{provider}", s.handleUnlinkMyIdentity),
		prmt("GET /api/me/dingtalk-chat", s.handleDingTalkChatStatus),
		agt("GET /api/me/dingtalk-chat/next", s.handleDingTalkChatNext),
		agt("POST /api/me/dingtalk-chat/{id}/reply", s.handleDingTalkChatReply),
		usr("POST /api/runtime/tasks", s.handleRuntimeSubmit),
		usr("GET /api/runtime/tasks", s.handleRuntimeTasks),
		usr("GET /api/runtime/tasks/{id}", s.handleRuntimeTask),
		usr("GET /api/runtime/tasks/{id}/events", s.handleRuntimeEvents),
		usr("POST /api/runtime/tasks/{id}/cancel", s.handleRuntimeCancel),
		usr("GET /api/runtime/tasks/{id}/artifacts", s.handleRuntimeArtifacts),
		usr("GET /api/runtime/tasks/{id}/artifacts/{artifact}", s.handleRuntimeArtifacts),
		// 员工网页对话（runtime_chat.go）：只认网页会话里的员工本人
		usr("GET /api/runtime/chat/bots", s.handleRuntimeChatBots),
		usr("GET /api/runtime/chat/bots/{id}/profile", s.handleRuntimeChatBotProfile),
		// 所有者本人切换机器人的写操作审批模式（runtime_approval.go），需管理员允许
		usr("PUT /api/runtime/chat/bots/{id}/approval", s.handleRuntimeChatBotApproval),
		usr("GET /api/runtime/chat/conversations", s.handleRuntimeChatConversations),
		usr("POST /api/runtime/chat/conversations", s.handleRuntimeChatCreate),
		usr("GET /api/runtime/chat/conversations/{id}", s.handleRuntimeChatConversation),
		usr("POST /api/runtime/chat/conversations/{id}/messages", s.handleRuntimeChatMessage),
		usr("POST /api/runtime/chat/conversations/{id}/uploads", s.handleRuntimeChatUpload),
		usr("DELETE /api/runtime/chat/uploads/{id}", s.handleRuntimeChatUploadDelete),
		usr("PUT /api/runtime/chat/bots/{id}/share", s.handleRuntimeChatShare),
		usr("POST /api/runtime/chat/bots/{id}/computer/{action}", s.handleRuntimeChatComputer),
		// 云机器人 / 云电脑管理：settings.manage 是历史行为（这些接口原先只认它），
		// runtime.manage 是新拆出的专用权限点；两者任一即可，旧角色不受影响。
		// 只给 runtime.manage 的角色不再需要全局设置权限就能管云机器人、云电脑与运行记录。
		prm("GET /api/admin/channels", s.handleChannels, rbac.SettingsManage, rbac.RuntimeManage),
		prm("POST /api/admin/channels", s.handleSaveChannel, rbac.SettingsManage, rbac.RuntimeManage),
		prm("PUT /api/admin/channels/{id}", s.handleSaveChannel, rbac.SettingsManage, rbac.RuntimeManage),
		prm("DELETE /api/admin/channels/{id}", s.handleDeleteChannel, rbac.SettingsManage, rbac.RuntimeManage),
		prm("POST /api/admin/channels/{id}/test", s.handleTestChannel, rbac.SettingsManage, rbac.RuntimeManage),
		prm("PUT /api/admin/channel-groups/{id}", s.handleSaveChannelGroup, rbac.SettingsManage, rbac.RuntimeManage),
		prm("POST /api/admin/channel-outbox/{id}/retry", s.handleRetryChannelOut, rbac.SettingsManage, rbac.RuntimeManage),
		prm("POST /api/admin/bot-templates", s.handleSaveBotTemplate, rbac.SettingsManage, rbac.RuntimeManage),
		prm("PUT /api/admin/bot-templates/{id}", s.handleSaveBotTemplate, rbac.SettingsManage, rbac.RuntimeManage),
		prm("GET /api/admin/runtime/bots", s.handleRuntimeBots, rbac.SettingsManage, rbac.RuntimeManage),
		prm("POST /api/admin/runtime/bots", s.handleRuntimeSaveBot, rbac.SettingsManage, rbac.RuntimeManage),
		prm("PUT /api/admin/runtime/bots/{id}", s.handleRuntimeSaveBot, rbac.SettingsManage, rbac.RuntimeManage),
		prm("POST /api/admin/runtime/bots/{id}/run", s.handleRuntimeRunBot, rbac.SettingsManage, rbac.RuntimeManage),
		prm("PUT /api/admin/runtime/bots/{id}/share", s.handleRuntimeShareBot, rbac.SettingsManage, rbac.RuntimeManage),
		prm("GET /api/admin/runtime/computers", s.handleRuntimeComputers, rbac.SettingsManage, rbac.RuntimeManage),
		prm("POST /api/admin/runtime/computers/{id}/hibernate", s.handleRuntimeComputerAdmin, rbac.SettingsManage, rbac.RuntimeManage),
		prm("DELETE /api/admin/runtime/computers/{id}", s.handleRuntimeComputerAdmin, rbac.SettingsManage, rbac.RuntimeManage),
		pub("GET /api/auth/handoff", s.handleAuthHandoff),
		// 跨站嵌入 v1（embed.go）：宿主后端 mint 一次性 code；iframe 同源 exchange；注销嵌入会话
		pub("POST /api/embed/sessions", s.handleEmbedSessionCreate),
		pub("POST /api/auth/embed/exchange", s.handleEmbedExchange),
		usr("POST /api/auth/embed/logout", s.handleEmbedLogout),
		pub("POST /api/auth/login", s.handleLogin),
		pub("POST /api/auth/login/mfa", s.handleLoginMFA),
		// SCIM 2.0：独立 Bearer 令牌，身份提供方推送 OIDC 预建账号（见 scim.go）
		pub("GET /scim/v2/ServiceProviderConfig", s.handleSCIMServiceProviderConfig),
		pub("GET /scim/v2/ResourceTypes", s.handleSCIMResourceTypes),
		pub("GET /scim/v2/Schemas", s.handleSCIMSchemas),
		pub("GET /scim/v2/Users", s.handleSCIMUsers),
		pub("POST /scim/v2/Users", s.handleSCIMUsers),
		pub("GET /scim/v2/Users/{id}", s.handleSCIMUser),
		pub("PUT /scim/v2/Users/{id}", s.handleSCIMUser),
		pub("PATCH /scim/v2/Users/{id}", s.handleSCIMUser),
		pub("DELETE /scim/v2/Users/{id}", s.handleSCIMUser),
		// 令牌自省：Bearer 自身（第三方 Harness/SDK）或管理员网页会话查任意令牌
		pub("POST /api/auth/introspect", s.handleIntrospect),
		// API 客户端 client_credentials（docs/token-lifecycle.md）：第三方 Harness / CI 用自己的
		// client_id + client_secret 换 access token，不需要把管理员令牌交给对方。
		pub("POST /api/auth/client-token", s.handleClientToken),
		// 刷新令牌（docs/token-lifecycle.md §3）：默认关闭，关闭时处理函数返回 404。
		// 凭据在请求体里（refresh token），不需要 Bearer。
		pub("POST /api/auth/refresh", s.handleRefreshToken),
		pub("POST /api/auth/demo-login", s.handleDemoLogin),
		pub("GET /demo/intro/{lang}", s.handleDemoVideo),
		pub("POST /api/auth/logout", s.handleLogout),
		usr("GET /api/auth/me", s.handleMe),
		usr("POST /api/auth/password", s.handleChangePassword),
		usr("POST /api/me/mfa/setup", s.handleMFASetup),
		usr("POST /api/me/mfa/enable", s.handleMFAEnable),
		usr("POST /api/me/mfa/disable", s.handleMFADisable),
		// 个人界面偏好（语言）：员工本人在网页上切换，见 preferences.go
		usr("PUT /api/me/preferences", s.handlePutMyPreferences),
		pub("POST /api/device/code", s.handleDeviceCode),
		pub("POST /api/device/token", s.handleDeviceToken),
		usr("GET /api/device/{user_code}", s.handleDeviceInfo),
		usr("POST /api/device/{user_code}", s.handleDeviceApprove),
		pub("POST /api/dsh/logout", s.handleDshLogout),
		usr("GET /api/me/menus", s.handleMyMenus),

		// 员工：额度、查看并自助创建 / 吊销自己的 key
		prm("GET /api/me/keys", s.handleMyKeys, rbac.KeysSelf),
		prm("POST /api/me/keys", s.handleCreateMyKey, rbac.KeysSelf),
		prm("DELETE /api/me/keys/{id}", s.handleRevokeMyKey, rbac.KeysSelf),
		prm("GET /api/me/tokens", s.handleMyTokens, rbac.KeysSelf, rbac.RegistryUse),
		prm("POST /api/me/tokens", s.handleCreateMyToken, rbac.KeysSelf, rbac.RegistryUse),
		prm("DELETE /api/me/tokens/{id}", s.handleRevokeMyToken, rbac.KeysSelf, rbac.RegistryUse),
		usr("POST /api/me/tokens/{id}/elevate", s.handleElevate),
		usr("DELETE /api/me/tokens/{id}/elevate", s.handleEndElevate),
		usr("GET /api/me/admin-link", s.handleAdminLink),
		prm("GET /api/me/usage", s.handleMyUsage, rbac.PortalView),
		prm("GET /api/me/calls/model", s.handleMyModelCalls, rbac.LLMUse),
		prm("GET /api/me/calls/connection", s.handleMyConnectionCalls, rbac.PortalView),
		prm("GET /api/me/connections", s.handleMyConnections, rbac.PortalView),
		prm("PUT /api/me/connections/{id}/credential", s.handleSetMyCredential, rbac.PortalView),
		prm("DELETE /api/me/connections/{id}/credential", s.handleDeleteMyCredential, rbac.PortalView),
		prm("POST /api/me/connections/{id}/oauth/start", s.handleOAuthStart, rbac.PortalView),
		usr("GET /api/me/confirmations", s.handleMyConfirmations),
		usr("GET /api/me/confirmations/{id}", s.handleGetConfirmation),
		usr("POST /api/me/confirmations/{id}", s.handleDecideConfirmation),
		prm("GET /api/admin/write-confirm", s.handleGetWriteConfirm, rbac.SettingsManage),
		prm("PUT /api/admin/write-confirm", s.handlePutWriteConfirm, rbac.SettingsManage),
		usr("GET /api/oauth/callback", s.handleOAuthCallback),
		prm("POST /api/me/connection-requests", s.handleCreateConnectionRequest, rbac.PortalView),
		prm("GET /api/me/access-target", s.handleAccessTarget, rbac.PortalView),
		prm("GET /api/me/access-requests", s.handleMyAccessRequests, rbac.PortalView),
		prm("POST /api/me/access-requests", s.handleCreateAccessRequest, rbac.PortalView),
		prm("POST /api/me/access-requests/{id}", s.handleResolveAccessRequest, rbac.PortalView),
		prm("GET /api/me/doctor", s.handleMyDoctor, rbac.PortalView),
		prm("GET /api/me/dsh-clients", s.handleMyDshClients, rbac.PortalView),
		usr("GET /api/me/welcome", s.handleWelcome),
		usr("PUT /api/me/welcome", s.handlePutWelcome),
		usr("POST /api/me/get-started", s.handleCreateSetupCode),
		usr("GET /api/me/get-started/{code}", s.handleSetupCodeStatus),

		// 用户（分配额度、分发 key、分配角色的页面也需要列出用户）
		prm("GET /api/admin/demo", s.handleDemoStatus, rbac.SettingsManage),
		prm("POST /api/admin/demo", s.handleDemoImport, rbac.SettingsManage),
		prm("DELETE /api/admin/demo", s.handleDemoClear, rbac.SettingsManage),
		prm("GET /api/admin/users", s.handleListUsers, rbac.UsersView, rbac.UsersManage, rbac.QuotasManage, rbac.KeysManage, rbac.RolesManage),
		prm("POST /api/admin/users", s.handleCreateUser, rbac.UsersManage),
		prm("PATCH /api/admin/users/{id}", s.handleUpdateUser, rbac.UsersManage),
		prm("DELETE /api/admin/users/{id}/mfa", s.handleAdminResetMFA, rbac.UsersManage),
		prm("PUT /api/admin/users/{id}/roles", s.handleSetUserRoles, rbac.RolesManage),
		prm("PATCH /api/admin/users/{id}/quota", s.handleUpdateUserQuota, rbac.QuotasManage),

		// 角色与权限点
		prm("GET /api/admin/permissions", s.handleListPermissions, rbac.RolesManage, rbac.MenusManage),
		prm("POST /api/admin/permissions", s.handleCreatePermission, rbac.RolesManage),
		prm("DELETE /api/admin/permissions/{code}", s.handleDeletePermission, rbac.RolesManage),
		prm("GET /api/admin/roles", s.handleListRoles, rbac.RolesManage, rbac.UsersManage),
		prm("POST /api/admin/roles", s.handleCreateRole, rbac.RolesManage),
		prm("PATCH /api/admin/roles/{id}", s.handleUpdateRole, rbac.RolesManage),
		prm("DELETE /api/admin/roles/{id}", s.handleDeleteRole, rbac.RolesManage),
		prm("GET /api/admin/access-reviews", s.handleListAccessReviews, rbac.RolesManage),
		prm("POST /api/admin/access-reviews", s.handleCreateAccessReview, rbac.RolesManage),
		prm("GET /api/admin/access-reviews/{id}", s.handleAccessReview, rbac.RolesManage),
		prm("POST /api/admin/access-reviews/{id}/items/{itemID}", s.handleDecideAccessReviewItem, rbac.RolesManage),
		prm("POST /api/admin/access-reviews/{id}/close", s.handleCloseAccessReview, rbac.RolesManage),

		// 菜单与页面
		prm("GET /api/admin/menus", s.handleListMenus, rbac.MenusManage),
		prm("POST /api/admin/menus", s.handleCreateMenu, rbac.MenusManage),
		prm("PUT /api/admin/menus/order", s.handleReorderMenus, rbac.MenusManage),
		prm("POST /api/admin/menus/reset", s.handleResetMenus, rbac.MenusManage),
		prm("PATCH /api/admin/menus/{id}", s.handleUpdateMenu, rbac.MenusManage),
		prm("DELETE /api/admin/menus/{id}", s.handleDeleteMenu, rbac.MenusManage),

		// 模型接入与 key
		prm("GET /api/admin/providers", s.handleListProviders, rbac.ProvidersManage, rbac.QuotasManage, rbac.KeysManage),
		prm("POST /api/admin/providers", s.handleCreateProvider, rbac.ProvidersManage),
		prm("PATCH /api/admin/providers/{id}", s.handleUpdateProvider, rbac.ProvidersManage),
		prm("DELETE /api/admin/providers/{id}", s.handleDeleteProvider, rbac.ProvidersManage),
		prm("POST /api/admin/providers/{id}/check", s.handleCheckProvider, rbac.ProvidersManage),
		prm("GET /api/admin/models", s.handleListModels, rbac.ProvidersManage, rbac.QuotasManage, rbac.KeysManage),
		prm("POST /api/admin/models", s.handleCreateModels, rbac.ProvidersManage),
		prm("PATCH /api/admin/models/{id}", s.handleUpdateModel, rbac.ProvidersManage),
		prm("DELETE /api/admin/models/{id}", s.handleDeleteModel, rbac.ProvidersManage),
		prm("GET /api/admin/keys", s.handleListKeys, rbac.KeysManage),
		prm("POST /api/admin/keys", s.handleIssueKey, rbac.KeysManage),
		prm("DELETE /api/admin/keys/{id}", s.handleRevokeKey, rbac.KeysManage),
		usr("GET /api/admin/tokens", s.handleAdminTokens),
		// 签发令牌既可网页会话，也可用带 keys.manage（管理模式下的令牌）的 Bearer 调用，
		// 供 CI / 机器人等无人值守场景续发 ee_at_（docs/token-lifecycle.md §6）。
		prmt("POST /api/admin/tokens", s.handleIssueToken),
		usr("POST /api/admin/tokens/revoke", s.handleRevokeTokens),
		// API 客户端注册（docs/token-lifecycle.md）：管理员用网页会话（keys.manage）创建 / 查看 / 注销；
		// 换 token 走公开的 POST /api/auth/client-token，凭据只在创建响应里显示一次。
		prm("GET /api/admin/clients", s.handleListAPIClients, rbac.KeysManage),
		prm("POST /api/admin/clients", s.handleCreateAPIClient, rbac.KeysManage),
		prm("DELETE /api/admin/clients/{client_id}", s.handleDisableAPIClient, rbac.KeysManage),

		// 系统设置：登录即可读（前端要用组织名、作用域、评分开关），按段落校验写权限
		usr("GET /api/settings", s.handleGetSettings),
		prm("GET /api/admin/embed-settings", s.handleAdminEmbedSettings, rbac.SettingsManage),
		// 嵌入运行概览（embed_stats.go）：只聚合数量，给设置页的运行概览卡片用
		prm("GET /api/admin/embed/stats", s.handleAdminEmbedStats, rbac.SettingsManage),
		// 按段落再校验：这里放行所有可能改设置的页面权限，distribution 段在 sectionPerms 里单独授权。
		prm("PUT /api/admin/settings", s.handlePutSettings, rbac.SettingsManage, rbac.RegistryManage, rbac.UpstreamManage, rbac.DistributionManage),

		// LDAP / AD 登录：配置里有服务账号，单独存、单独授权
		prm("GET /api/admin/auth/ldap", s.handleGetLDAP, rbac.SettingsManage),
		prm("PUT /api/admin/auth/ldap", s.handlePutLDAP, rbac.SettingsManage),
		prm("POST /api/admin/auth/ldap/test", s.handleTestLDAP, rbac.SettingsManage),
		prm("POST /api/admin/auth/ldap/sync", s.handleSyncLDAP, rbac.SettingsManage),
		prm("GET /api/admin/report/monthly", s.handleMonthlyReport, rbac.DashboardView),
		prm("PUT /api/admin/report/params", s.handlePutReportParams, rbac.DashboardView),
		prm("GET /api/admin/auth/oidc", s.handleGetOIDC, rbac.SettingsManage),
		prm("PUT /api/admin/auth/oidc", s.handlePutOIDC, rbac.SettingsManage),
		prm("POST /api/admin/auth/oidc/test", s.handleTestOIDC, rbac.SettingsManage),
		prm("GET /api/admin/auth/saml", s.handleGetSAML, rbac.SettingsManage),
		prm("PUT /api/admin/auth/saml", s.handlePutSAML, rbac.SettingsManage),
		prm("GET /api/admin/scim/tokens", s.handleListSCIMTokens, rbac.SettingsManage),
		prm("POST /api/admin/scim/tokens", s.handleCreateSCIMToken, rbac.SettingsManage),
		prm("DELETE /api/admin/scim/tokens/{id}", s.handleRevokeSCIMToken, rbac.SettingsManage),
		prm("GET /api/admin/auth/feishu/sync", s.handleFeishuSyncStatus, rbac.SettingsManage),
		prm("POST /api/admin/auth/feishu/sync", s.handleSyncFeishu, rbac.SettingsManage),
		prm("GET /api/admin/auth/feishu/workspace-url", s.handleFeishuWorkspaceURL, rbac.SettingsManage),
		prm("GET /api/admin/auth/dingtalk/sync", s.handleDingTalkSyncStatus, rbac.SettingsManage),
		prm("POST /api/admin/auth/dingtalk/sync", s.handleSyncDingTalk, rbac.SettingsManage),

		// 能力中心：技能、提示词、微应用、企业连接，插件的可用范围与下发方式
		prm("GET /api/hub", s.handleHub, rbac.PortalView),
		prm("POST /api/hub", s.handleHubCreate, rbac.RegistryPublish, rbac.ConnectionsManage),
		prm("GET /api/hub/{id}", s.handleHubDetail, rbac.PortalView),
		prm("PATCH /api/hub/{id}", s.handleHubPatch, rbac.PortalView),
		prm("DELETE /api/hub/{id}", s.handleHubDelete, rbac.PluginsManage, rbac.ConnectionsManage),
		prm("POST /api/hub/{id}/versions", s.handleHubNewVersion, rbac.RegistryPublish, rbac.PluginsManage, rbac.ConnectionsManage),
		prm("GET /api/hub/{id}/export", s.handleAppFileExport, rbac.PortalView),
		prm("POST /api/hub/import", s.handleAppImport, rbac.RegistryPublish),
		prm("POST /api/hub/skill-package", s.handleSkillPackage, rbac.RegistryPublish),
		prm("POST /api/me/workbench-preview", s.handleWorkbenchPreview, rbac.PortalView),
		prm("POST /api/me/app-drafts", s.handleAppDraft, rbac.RegistryPublish),
		prm("POST /api/hub/{id}/subscription", s.handleHubSubscribe, rbac.PortalView),
		prm("DELETE /api/hub/{id}/subscription", s.handleHubSubscribe, rbac.PortalView),
		prm("GET /api/admin/hub/review", s.handleHubReviewQueue, rbac.PluginsManage),
		prm("POST /api/admin/hub/review", s.handleHubReview, rbac.PluginsManage),
		prm("POST /api/admin/hub/scope-review", s.handleHubScopeReview, rbac.PluginsManage),
		prm("GET /api/admin/hub/categories", s.handleListCategories, expertCenterPerms...),
		prm("POST /api/admin/hub/categories", s.handleCreateCategory, expertCenterPerms...),
		prm("PATCH /api/admin/hub/categories/{id}", s.handlePatchCategory, expertCenterPerms...),
		prm("DELETE /api/admin/hub/categories/{id}", s.handleDeleteCategory, expertCenterPerms...),
		prm("GET /api/admin/hub/blocks", s.handleListBlocks, expertCenterPerms...),
		prm("POST /api/admin/hub/blocks", s.handleCreateBlock, expertCenterPerms...),
		prm("PUT /api/admin/hub/blocks/{id}", s.handlePutBlock, expertCenterPerms...),
		prm("DELETE /api/admin/hub/blocks/{id}", s.handleDeleteBlock, expertCenterPerms...),
		prm("GET /api/admin/hub/effective", s.handleEffective, expertCenterPerms...),
		prm("PUT /api/admin/plugin-policies/{name...}", s.handlePutPluginPolicy, rbac.PluginsManage),
		prm("GET /api/admin/connections/{id}/shared-credentials", s.handleListSharedCredentials, rbac.ConnectionsManage),
		prm("PUT /api/admin/connections/{id}/shared-credentials/{name}", s.handlePutSharedCredential, rbac.ConnectionsManage),
		prm("DELETE /api/admin/connections/{id}/shared-credentials/{name}", s.handleDeleteSharedCredential, rbac.ConnectionsManage),
		prm("POST /api/admin/connections/test", s.handleConnTest, rbac.ConnectionsManage),
		prm("GET /api/admin/connections/draft", s.handleConnDraftModels, rbac.ConnectionsManage),
		prm("POST /api/admin/connections/draft", s.handleConnDraft, rbac.ConnectionsManage),
		prm("POST /api/admin/connections/try", s.handleConnTry, rbac.ConnectionsManage),
		prm("POST /api/admin/extensions/check", s.handleExtCheck, rbac.ConnectionsManage),
		prm("POST /api/admin/extensions/install", s.handleExtInstall, rbac.ConnectionsManage),
		// 扩展升级回滚（extensions_rollback.go）：历史来自 asset_versions，不另存凭据
		prm("GET /api/admin/extensions/{target}/history", s.handleExtHistory, rbac.ConnectionsManage),
		prm("POST /api/admin/extensions/{target}/rollback", s.handleExtRollback, rbac.ConnectionsManage),
		// 扩展签名的信任根（signing_keys.go）：换下 / 撤销都保留记录，历史签名还能核对
		prm("GET /api/admin/signing-keys", s.handleListSigningKeys, rbac.ConnectionsManage, rbac.SettingsManage),
		prm("POST /api/admin/signing-keys", s.handleAddSigningKey, rbac.ConnectionsManage, rbac.SettingsManage),
		prm("POST /api/admin/signing-keys/{key_id}/retire", s.handleRetireSigningKey, rbac.ConnectionsManage, rbac.SettingsManage),
		prm("POST /api/admin/signing-keys/{key_id}/revoke", s.handleRevokeSigningKey, rbac.ConnectionsManage, rbac.SettingsManage),
		// 企业目录 v1（directory.go）：验签 + 逐条校验后登记来源，只登记不安装
		prm("GET /api/admin/directory", s.handleListDirectory, rbac.ConnectionsManage, rbac.SettingsManage, rbac.PluginsManage),
		prm("POST /api/admin/directory/check", s.handleDirectoryCheck, rbac.ConnectionsManage, rbac.SettingsManage),
		prm("POST /api/admin/directory/apply", s.handleDirectoryApply, rbac.ConnectionsManage, rbac.SettingsManage),
		// 目录条目的安装 / 升级（directory_install.go）：只对已登记条目、管理员明确触发；
		// 权限按条目类型在处理器里校验（扩展 connections.manage、插件 plugins.manage），
		// 所以这里只要求登录，不能用一个静态权限点放宽另一类。
		usr("POST /api/admin/directory/entries/{id}/install", s.handleDirectoryEntryInstall),
		usr("POST /api/admin/directory/entries/{id}/upgrade", s.handleDirectoryEntryUpgrade),
		// 目录更新检查（directory_updates.go）：只读对比已装版本，不安装 / 不升级
		prm("GET /api/admin/directory/updates", s.handleDirectoryUpdates, rbac.ConnectionsManage, rbac.SettingsManage),
		prm("GET /api/admin/fields", s.handleListFields, rbac.FieldsManage, rbac.UsersView),
		prm("POST /api/admin/fields", s.handleCreateField, rbac.FieldsManage),
		prm("PATCH /api/admin/fields/{id}", s.handlePatchField, rbac.FieldsManage),
		prm("DELETE /api/admin/fields/{id}", s.handleDeleteField, rbac.FieldsManage),
		prm("POST /api/admin/access-rules", s.handleCreateRule, rbac.FieldsManage),
		prm("PUT /api/admin/access-rules/{id}", s.handleUpdateRule, rbac.FieldsManage),
		prm("DELETE /api/admin/access-rules/{id}", s.handleDeleteRule, rbac.FieldsManage),
		prm("GET /api/admin/field-sync", s.handleGetFieldSync, rbac.FieldsManage),
		prm("PUT /api/admin/field-sync", s.handlePutFieldSync, rbac.FieldsManage),
		prm("GET /api/fields/{object}/{oid}", s.handleObjectFields, rbac.PortalView),
		prm("PUT /api/fields/{object}/{oid}", s.handleSetObjectFields, rbac.PortalView),
		prm("GET /api/admin/policy", s.handleGetPolicy, rbac.RolesManage),
		prm("PUT /api/admin/policy", s.handlePutPolicy, rbac.RolesManage),
		prm("POST /api/admin/policy/preset", s.handleApplyPreset, rbac.RolesManage),
		cfg("GET /api/admin/config", s.handleConfigExport, rbac.FieldsManage, rbac.RolesManage),
		cfg("POST /api/admin/config/plan", s.handleConfigPlan, rbac.FieldsManage, rbac.RolesManage),
		cfg("POST /api/admin/config/test", s.handleConfigTest, rbac.FieldsManage, rbac.RolesManage),
		cfg("POST /api/admin/config/changes", s.handleConfigSubmit, rbac.FieldsManage, rbac.RolesManage),
		cfg("GET /api/admin/config/changes", s.handleConfigChanges, rbac.FieldsManage, rbac.RolesManage),
		prm("POST /api/admin/config/changes/{id}", s.handleConfigDecide, rbac.FieldsManage, rbac.RolesManage),
		prm("POST /api/admin/config/changes/{id}/rollback", s.handleConfigRollback, rbac.FieldsManage, rbac.RolesManage),
		cfg("POST /api/admin/access/explain", s.handleExplain, rbac.FieldsManage, rbac.RolesManage),
		cfg("POST /api/admin/access/simulate", s.handleSimulate, rbac.FieldsManage, rbac.RolesManage),
		prm("GET /api/admin/connections/{id}/extension", s.handleExtInfo, rbac.ConnectionsManage),
		prm("POST /api/admin/connections/{id}/extension/health", s.handleExtHealth, rbac.ConnectionsManage),
		prm("POST /api/admin/connections/{id}/extension/options", s.handleExtOptions, rbac.ConnectionsManage),
		prm("POST /api/admin/connections/{id}/sync", s.handleConnSync, rbac.ConnectionsManage),
		prm("PATCH /api/admin/connections/{id}/tools/{name}", s.handleConnTool, rbac.ConnectionsManage),
		// 按员工本人的身份调用（user_identity.go）：谁填了凭据、ee_jwt 的签名密钥和公钥
		prm("GET /api/admin/connections/{id}/credentials", s.handleConnCredentials, rbac.ConnectionsManage),
		prm("DELETE /api/admin/connections/{id}/credentials/{user}", s.handleRevokeConnCredential, rbac.ConnectionsManage),
		prm("GET /api/admin/ee-jwt", s.handleEEJWTInfo, rbac.ConnectionsManage),
		prm("POST /api/admin/ee-jwt/rotate", s.handleEEJWTRotate, rbac.ConnectionsManage),
		pub("GET /.well-known/jwks.json", s.handleJWKS),
		pub("/x/{token}/{rest...}", s.handleExtEndpoint),
		// 端侧扩展（local_ext.go）：本机 SDK 用员工的接入令牌，写操作前要确认、调用后回报
		pub("POST /api/local/confirm", s.requireToken(s.handleLocalConfirm)),
		pub("POST /api/local/audit", s.requireToken(s.handleLocalAudit)),

		// 知识库：建库、权限、文档、试搜与检索记录（员工在 DSH 里用 /mcp 的 kb__ 工具检索）
		prm("GET /api/kb", s.handleKBList, rbac.PortalView),
		prm("POST /api/kb", s.handleKBCreate, rbac.KnowledgeManage),
		prm("PUT /api/kb/settings", s.handleKBSettings, rbac.KnowledgeManage),
		prm("POST /api/kb/search", s.handleKBSearch, rbac.PortalView),
		prm("GET /api/kb/queries", s.handleKBQueries, rbac.PortalView),
		prm("GET /api/kb/{id}", s.handleKBDetail, rbac.PortalView),
		prm("PATCH /api/kb/{id}", s.handleKBPatch, rbac.PortalView),
		prm("DELETE /api/kb/{id}", s.handleKBDelete, rbac.KnowledgeManage),
		prm("POST /api/kb/{id}/docs", s.handleKBUpload, rbac.PortalView),
		prm("POST /api/kb/{id}/docs/check", s.handleKBUploadCheck, rbac.PortalView),
		prm("GET /api/kb/{id}/sources", s.handleKBSources, rbac.PortalView),
		prm("POST /api/kb/{id}/sources", s.handleKBSourceCreate, rbac.PortalView),
		prm("POST /api/kb/{id}/sources/browse", s.handleKBSourceBrowse, rbac.PortalView),
		prm("POST /api/kb/{id}/sources/{source}/sync", s.handleKBSourceSync, rbac.PortalView),
		prm("DELETE /api/kb/{id}/sources/{source}", s.handleKBSourceDelete, rbac.PortalView),
		prm("GET /api/kb/{id}/gaps", s.handleKBGaps, rbac.PortalView),
		prm("POST /api/kb/{id}/gaps/ignore", s.handleKBGapIgnore, rbac.PortalView),
		prm("GET /api/kb-docs/{id}", s.handleKDocDetail, rbac.PortalView),
		prm("PATCH /api/kb-docs/{id}", s.handleKDocPatch, rbac.PortalView),
		prm("DELETE /api/kb-docs/{id}", s.handleKDocDelete, rbac.PortalView),
		prm("POST /api/kb-docs/{id}/file", s.handleKDocReplace, rbac.PortalView),
		prm("POST /api/kb-docs/{id}/reconvert", s.handleKDocReconvert, rbac.PortalView),
		prm("GET /api/kb-docs/{id}/original", s.handleKDocOriginal, rbac.PortalView),

		// DSH 接入：接入插件的发布，以及员工本机 DSH 调用的目录与 MCP 网关（令牌认证）
		// 网页的接入指南用会话；接入插件「更新到最新版」只有设备令牌，拿到的是精简结果
		prmt("GET /api/connect", s.handleConnectInfo, rbac.PortalView),
		prm("GET /api/admin/connect", s.handleAdminConnect, rbac.SettingsManage),
		prm("POST /api/admin/connect/publish", s.handlePublishConnect, rbac.SettingsManage),
		pub("GET /api/dsh/whoami", s.handleDshWhoami),
		pub("POST /api/dsh/web-link", s.handleDshWebLink),
		pub("POST /api/dsh/feedback", s.handleDshFeedback),
		pub("POST /api/dsh/plugin-inventory", s.handleDshPluginInventory),

		// 应用自带数据（M13）：网页用；DSH 里的模型走 /mcp 上的 app__ 工具
		prm("GET /api/apps/{slug}/data", s.handleAppTables, rbac.PortalView),
		prm("GET /api/apps/{slug}/data/{table}", s.handleAppRows, rbac.PortalView),
		prm("POST /api/apps/{slug}/data/{table}", s.handleAppInsert, rbac.PortalView),
		prm("PATCH /api/apps/{slug}/data/{table}/{id}", s.handleAppUpdate, rbac.PortalView),
		prm("DELETE /api/apps/{slug}/data/{table}/{id}", s.handleAppDelete, rbac.PortalView),
		prm("GET /api/apps/{slug}/data/{table}/export", s.handleAppExport, rbac.PortalView),
		// 数据中台（M15）：管理沿用「管理企业连接」
		prm("GET /api/admin/data", s.handleDataOverview, rbac.ConnectionsManage),
		prm("POST /api/admin/data/tables", s.handleDataUpload, rbac.ConnectionsManage),
		prm("GET /api/admin/data/tables/{name}", s.handleDataTablePreview, rbac.ConnectionsManage),
		prm("DELETE /api/admin/data/tables/{name}", s.handleDataTableDelete, rbac.ConnectionsManage),
		prm("POST /api/admin/data/run", s.handleDataRun, rbac.ConnectionsManage),
		prm("POST /api/admin/data/datasets", s.handleDataSetSave, rbac.ConnectionsManage),
		prm("PUT /api/admin/data/datasets/{slug}", s.handleDataSetSave, rbac.ConnectionsManage),
		prm("DELETE /api/admin/data/datasets/{slug}", s.handleDataSetDelete, rbac.ConnectionsManage),
		prm("GET /api/data/datasets", s.handleMyDataSets, rbac.PortalView),
		// 网页版应用（M14）
		prm("GET /api/me/apps/{slug}/web", s.handleWebApp, rbac.PortalView),
		prm("POST /api/me/apps/{slug}/source", s.handleWebAppSource, rbac.PortalView),
		pub("GET /api/dsh/catalog", s.handleDshCatalog),
		pub("GET /api/dsh/brand/logo", s.handleBrandLogo),
		prm("PUT /api/admin/brand/logo", s.handleUploadBrandLogo, rbac.SettingsManage),
		pub("GET /api/dsh/skills/{name}", s.handleDshSkill),
		pub("POST /api/dsh/apps/{name}/subscription", s.handleDshAppSubscription),
		pub("DELETE /api/dsh/apps/{name}/subscription", s.handleDshAppSubscription),
		pub("POST /api/dsh/skills/{name}/subscription", s.handleDshSkillSubscription),
		pub("DELETE /api/dsh/skills/{name}/subscription", s.handleDshSkillSubscription),
		pub("POST /api/dsh/connections/{name}/subscription", s.handleDshConnectionSubscription),
		pub("DELETE /api/dsh/connections/{name}/subscription", s.handleDshConnectionSubscription),
		prm("GET /api/dsh/releases", s.handleDshReleases, rbac.PortalView),
		prmt("GET /dl/{target}/{file}", s.handleDownloadDshRelease, rbac.PortalView),
		pub("GET /dl/connect/{file}", s.handleConnectTarball),
		// DSH 分发页的操作权限：settings.manage 是旧行为，distribution.manage 是该页菜单对应的
		// 权限点；两者任一即可，只给「管理 DSH 分发」的角色不再看到页面却处处 403。
		prm("GET /api/admin/dsh-releases", s.handleAdminDshReleases, rbac.SettingsManage, rbac.DistributionManage),
		prmt("POST /api/admin/dsh-releases/import", s.handleImportDshRelease, rbac.SettingsManage, rbac.DistributionManage),
		prm("POST /api/admin/dsh-releases/check", s.handleCheckDshReleases, rbac.SettingsManage, rbac.DistributionManage),
		prm("POST /api/admin/dsh-releases/{id}/mirror", s.handleMirrorDshRelease, rbac.SettingsManage, rbac.DistributionManage),
		prm("POST /api/admin/dsh-releases/{id}/recommend", s.handleRecommendDshRelease, rbac.SettingsManage, rbac.DistributionManage),
		prm("PUT /api/admin/dsh-releases/push", s.handleUpdateDshReleasePush, rbac.SettingsManage, rbac.DistributionManage),
		prm("GET /api/admin/dsh-releases/clients", s.handleAdminDshReleaseClients, rbac.SettingsManage, rbac.DistributionManage),
		prm("DELETE /api/admin/dsh-releases/{id}", s.handleDeleteDshRelease, rbac.SettingsManage, rbac.DistributionManage),
		pub("/mcp", s.handleMCP),

		// 管理员向导：首次部署清单、日常巡检、审核时读内容、连接申请
		prm("GET /api/admin/setup-status", s.handleSetupStatus, rbac.SettingsManage),
		prm("GET /api/admin/attention", s.handleAttention, rbac.DashboardView, rbac.PluginsManage, rbac.ConnectionsManage, rbac.QuotasManage, rbac.UsersManage, rbac.UsersView, rbac.UpstreamManage, rbac.ProvidersManage),
		prm("GET /api/admin/review/inspect", s.handleInspectPackage, rbac.PluginsManage),
		prm("GET /api/admin/hub/inspect", s.handleInspectAsset, rbac.PluginsManage, rbac.ConnectionsManage),
		prm("GET /api/admin/connection-requests", s.handleListConnectionRequests, rbac.ConnectionsManage),
		prm("POST /api/admin/connection-requests/{id}", s.handleResolveConnectionRequest, rbac.ConnectionsManage),

		// 统计与审计
		prm("GET /api/admin/stats", s.handleStats, rbac.DashboardView),
		prm("GET /api/admin/audit", s.handleListAudit, rbac.AuditView),
		prm("GET /api/admin/audit/export", s.handleExportAudit, rbac.AuditView),
		prm("GET /api/me/overview", s.handleMyOverview, rbac.PortalView),

		// 能力市场与发布（员工）
		prm("GET /api/catalog", s.handleCatalog, rbac.PortalView),
		prm("GET /api/catalog/{name...}", s.handleCatalogDetail, rbac.PortalView),
		prm("GET /api/me/packages", s.handleMyPackages, rbac.RegistryPublish),
		prm("POST /api/me/packages", s.handleUploadPackage, rbac.RegistryPublish),
		prmt("POST /api/me/packages/check", s.handleCheckPackage, rbac.RegistryPublish),
		agt("POST /api/agent/packages", s.handleUploadPackage, rbac.RegistryPublish),
		prm("POST /api/me/import-requests", s.handleImportRequest, rbac.RegistryPublish),
		prm("GET /api/me/npm-tokens", s.handleMyNpmTokens, rbac.RegistryUse, rbac.RegistryPublish),
		prm("POST /api/me/npm-tokens", s.handleCreateMyNpmToken, rbac.RegistryUse, rbac.RegistryPublish),
		prm("DELETE /api/me/npm-tokens/{id}", s.handleRevokeMyNpmToken, rbac.RegistryUse, rbac.RegistryPublish),

		// 能力管理与审核
		prm("GET /api/admin/plugin-installs", s.handleAdminPluginInstalls, rbac.PluginsManage),
		prm("GET /api/admin/packages", s.handleAdminPackages, rbac.PluginsManage, rbac.RegistryManage, rbac.DashboardView),
		prm("GET /api/admin/packages/{name...}", s.handleAdminPackageDetail, rbac.PluginsManage, rbac.RegistryManage),
		prm("PATCH /api/admin/packages/{name...}", s.handlePatchPackage, rbac.PluginsManage),
		prm("GET /api/admin/review", s.handleReviewQueue, rbac.PluginsManage),
		prm("POST /api/admin/review", s.handleReview, rbac.PluginsManage),
		prm("GET /api/admin/tarball", s.handleAdminTarball, rbac.PluginsManage),

		// npm 源与上游预载
		prm("GET /api/admin/registry", s.handleRegistryOverview, rbac.RegistryManage, rbac.UpstreamManage, rbac.DashboardView),
		prm("POST /api/admin/registry/check", s.handleRegistryCheck, rbac.RegistryManage),
		prm("GET /api/admin/registry/sources", s.handleListPackageSources, rbac.RegistryManage),
		prm("POST /api/admin/registry/sources", s.handleCreatePackageSource, rbac.RegistryManage),
		prm("PATCH /api/admin/registry/sources/{protocol}/{source}", s.handleUpdatePackageSource, rbac.RegistryManage),
		prm("GET /api/admin/registry/sources/{protocol}/{source}/artifacts", s.handlePackageArtifacts, rbac.RegistryManage),
		prm("GET /api/admin/npm-tokens", s.handleAllNpmTokens, rbac.RegistryManage),
		prm("DELETE /api/admin/npm-tokens/{id}", s.handleRevokeNpmToken, rbac.RegistryManage),
		prm("GET /api/admin/upstream/feed", s.handleUpstreamFeed, rbac.UpstreamManage),
		prm("POST /api/admin/upstream/sync", s.handleUpstreamSync, rbac.UpstreamManage),
		prm("GET /api/admin/upstream/jobs", s.handleListJobs, rbac.UpstreamManage),
		prm("GET /api/admin/upstream/jobs/{id}", s.handleGetJob, rbac.UpstreamManage),
		prm("POST /api/admin/upstream/check-updates", s.handleCheckUpdates, rbac.UpstreamManage),
		prm("GET /api/admin/upstream/export", s.handleExportBundle, rbac.UpstreamManage),
		prm("POST /api/admin/upstream/import", s.handleImportBundle, rbac.UpstreamManage),

		// npm 协议与 DSH 插件索引
		pub("/npm/", s.handleNpm),
		pub("/conan/", s.handleConanSource),
		pub("/raw/", s.handleRawSource),
		pub("GET /index/dsh-index.json", s.handleDshIndex),
		pub("GET /setup.sh", s.handleSetupSh),
		pub("GET /setup.ps1", s.handleSetupPs1),

		// OpenAI 兼容网关，用个人 key 鉴权
		pub("GET /v1/models", s.handleModels),
		pub("POST /v1/chat/completions", s.handleChatCompletions),
		// OpenAI Responses API 兼容入口（responses.go）：请求转成 chat completions 调上游，
		// 鉴权/模型权限/额度/用量记账/上游故障转移与 chat 网关完全一致。
		pub("POST /v1/responses", s.handleResponses),
		// DeepSeek Responses API 习惯的别名：base_url 填 dsh-ee 根地址时客户端会请求 /responses，
		// 与 /v1/responses 同一个 handler。
		pub("POST /responses", s.handleResponses),
		// Anthropic Messages 兼容网关：Claude Code / Anthropic SDK 用 x-api-key 或 Bearer，
		// 请求转成 OpenAI chat 后复用上面的模型权限、额度与用量记账（见 anthropic.go）
		pub("POST /v1/messages", s.handleAnthropicMessages),
		// 同一个 handler 的别名：DeepSeek 等厂商的 Anthropic base URL 习惯是 <base>/anthropic，
		// 客户端拼出来就是 /anthropic/v1/messages；与 /v1/messages 行为完全一致。
		pub("POST /anthropic/v1/messages", s.handleAnthropicMessages),
		// count_tokens 不在 v0 范围内：给 Anthropic 客户端一个明确的错误壳，而不是落到 /v1/ 的 OpenAI 404
		pub("POST /v1/messages/count_tokens", s.handleAnthropicCountTokens),
		pub("POST /anthropic/v1/messages/count_tokens", s.handleAnthropicCountTokens),
		// DeepSeek beta 能力透传（FIM / Chat Prefix，见 beta_completions.go）：
		// 同一个 personal key，只转发给一个 vendor=deepseek 的启用上游，不做多厂商翻译
		pub("POST /beta/completions", s.handleBetaCompletions),
		pub("POST /beta/chat/completions", s.handleBetaChatCompletions),
		// DeepSeek 工具代理（deepseek_tools.go）：同一个 Bearer 令牌转发 Files / ASR / TTS
		// 到配置的 DeepSeek 上游；文件与音频不落盘、不缓存，也不计入 token 用量。
		pub("POST /v1/files", s.handleDeepSeekFilesUpload),
		pub("GET /v1/files", s.handleDeepSeekFilesList),
		pub("GET /v1/files/{id}", s.handleDeepSeekFilesGet),
		pub("DELETE /v1/files/{id}", s.handleDeepSeekFilesDelete),
		pub("POST /v1/tools/asr", s.handleDeepSeekASR),
		pub("POST /v1/tools/tts", s.handleDeepSeekTTS),
		pub("POST /v1/tools/search", s.handleDeepSeekSearch),
		pub("POST /v1/tools/fetch", s.handleDeepSeekFetch),
		pub("POST /v1/tools/ocr", s.handleDeepSeekOCR),
		// Anthropic 兼容 Files：base_url 为 <上游>/anthropic，必须带
		// anthropic-beta: files-api-2025-04-14（dsh-ee 只转发，不补也不校验）。
		pub("POST /anthropic/v1/files", s.handleDeepSeekAnthropicFilesUpload),
		pub("GET /anthropic/v1/files", s.handleDeepSeekAnthropicFilesList),
		pub("GET /anthropic/v1/files/{id}", s.handleDeepSeekAnthropicFilesGet),
		pub("DELETE /anthropic/v1/files/{id}", s.handleDeepSeekAnthropicFilesDelete),

		// 第三方 Harness 的中立 v1 契约（harness.go）：发现文档、能力摘要、只读微应用描述、机器可读契约
		pub("GET /.well-known/dsh-ee", s.handleHarnessDiscovery),
		pub("GET /v1/capabilities", s.handleHarnessCapabilities),
		pub("GET /v1/apps", s.handleHarnessApps),
		pub("GET /v1/apps/{name}", s.handleHarnessApp),
		pub("GET /v1/openapi.json", s.handleHarnessOpenAPI),
		// 第三方 Harness 的中立只读面（skills_api.go）：Bearer + hub 范围 + 工作台权限，
		// 数据与 /api/dsh 同源，只把形状归一
		pub("GET /v1/skills", s.handleNeutralSkills),
		pub("GET /v1/skills/{name}", s.handleNeutralSkill),
	}
	rs = append(rs, s.workflowRoutes()...)
	rs = append(rs, s.workflowPublicRoutes()...)
	rs = append(rs, s.workflowSiteRoutes()...)
	for i := range rs {
		rs[i].agent = agentSpecs[rs[i].pattern]
	}
	return rs
}
