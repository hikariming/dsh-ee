/** 与 server/ 对接的接口层。类型与 server/internal/store 的 JSON 字段一一对应。 */
import i18n from "../i18n";
import { resolveApiErrorText } from "./api-error-i18n";
import { formatDateTime, formatNumber } from "./format";
import type { DshClient, DshFleetResponse, DshPushMode, DshRelease, Plugin, PluginKind, PluginStatus, Settings } from "./types";

export interface RoleRef {
  id: number;
  code: string;
  name: string;
  is_super: boolean;
}

export interface User {
  id: number;
  username: string;
  display_name: string;
  department: string;
  roles: RoleRef[] | null;
  disabled: boolean;
  created_at: string;
  /** 用户级月度额度：null = 不限额，0 = 未分配，>0 = 每月 token 上限。 */
  monthly_token_limit: number | null;
  allowed_models: string[] | null;
  quota_expires_at: string | null;
  /** 本月（UTC）已用 token，管理端列表查询时填充。 */
  month_tokens: number;
  /** local：本地密码 / ldap：由企业目录认证 / oidc、saml：企业统一登录。 */
  auth_source: "local" | "ldap" | "oidc" | "saml";
  account_type: "human" | "bot";
  owner_id: number | null;
  email: string;
  external_dn?: string;
  last_login_at: string | null;
  /** 语言偏好（规范短码 zh/en/es/pt/hi）；空串表示跟随组织默认语言。 */
  language: string;
}

/** 当前登录用户：带有效权限。前端据此决定显示什么，后端每个接口仍会自行校验。 */
/** 公开演示站的账号与重置周期；正常部署为 null。 */
export interface DemoSite {
  username: string;
  password: string;
  reset?: string;
  /** 下次重置的时间点（RFC 3339）；服务端没配重置间隔时没有 */
  next_reset?: string;
  /** 登录页的场景卡片：以哪位示例员工的身份、打开哪个应用、问什么 */
  personas?: DemoPersona[];
  /** 服务端放了介绍视频文件的语言（zh / en）。首页已改用代码画的短片（components/product-film），不再读它 */
  videos?: string[];
}

export interface DemoPersona {
  /** 属于哪个示例场景（xinghe / factory / novel）；登录页按它分组 */
  scenario?: string;
  scenario_title?: string;
  username: string;
  display_name: string;
  department: string;
  title: string;
  app: string;
  app_title: string;
  try: string;
}

export interface Me extends User {
  is_super: boolean;
  permissions: string[];
  /** 当前账号是否启用了 TOTP 多因素认证。 */
  mfa_enabled: boolean;
  /** 从 DSH 直接打开的网页会话：只带员工权限，「我的令牌」和管理功能要输入密码登录 */
  limited?: boolean;
  /** 账号本身有管理权限，输入密码登录后可用 */
  reauth?: boolean;
  /** 跨站嵌入会话（ee_emb_）才有：绑定被嵌入的应用与宿主 origin */
  embed?: { app: string; host: string };
}

/** 密码登录成功后，启用了 MFA 的账号需要再用验证码完成第二步。 */
export interface MfaChallenge {
  mfa_required: true;
  mfa_token: string;
}

export interface MfaSetup {
  secret: string;
  otpauth_url: string;
  qr_png: string;
}

/** 管理端嵌入设置页：部署基线（只读）+ 有效值 + 数据库里保存的段。 */
export interface AdminEmbedSettings {
  env: { crossSite: boolean; allowedOrigins: string[]; sessionSeconds: number };
  effective: { crossSite: boolean; allowedOrigins: string[]; apps: string[]; sessionSeconds: number };
  settings: Settings["embed"];
}

/**
 * 管理端嵌入运行概览（GET /api/admin/embed/stats）：只有聚合数量，
 * 不含用户、IP、令牌与宿主 origin；top_apps 最多 10 个低基数应用标识。
 */
export interface AdminEmbedStats {
  generated_at: string;
  /** 统计口径的「今天零点」；界面按浏览器本地时区请求 */
  day_start: string;
  active_sessions: number;
  created_today: number;
  expired_today: number;
  revoked_today: number;
  denied_24h: number;
  top_apps: { app: string; sessions: number }[];
}

export interface Role {
  id: number;
  code: string;
  name: string;
  description: string;
  is_super: boolean;
  builtin: boolean;
  permissions: string[];
  user_count: number;
}

/** 访问评审：创建时的角色分配快照；全部决定后关闭。 */
export interface AccessReviewItem {
  id: number;
  review_id: number;
  user_id: number;
  role_id: number;
  username: string;
  display_name: string;
  department: string;
  auth_source: string;
  disabled: boolean;
  role_code: string;
  role_name: string;
  role_is_super: boolean;
  decision: "pending" | "keep" | "revoke";
  decided_by: number | null;
  decided_by_name: string;
  decided_at: string | null;
  created_at: string;
  review_status?: string;
}

export interface AccessReview {
  id: number;
  title: string;
  scope: "privileged" | "all";
  status: "open" | "closed";
  created_by: number | null;
  created_by_name: string;
  created_at: string;
  closed_by: number | null;
  closed_by_name: string;
  closed_at: string | null;
  item_count: number;
  pending_count: number;
  keep_count: number;
  revoke_count: number;
  items?: AccessReviewItem[];
}

export interface Permission {
  code: string;
  name: string;
  group: string;
  description: string;
  builtin: boolean;
}

export type MenuKind = "group" | "page" | "link";

/** 菜单即页面配置：前端只认 page_key 对应的组件，其余都可在线修改。 */
export interface Menu {
  id: number;
  parent_id: number | null;
  kind: MenuKind;
  title: string;
  path: string;
  page_key: string;
  icon: string;
  permission: string;
  sort: number;
  visible: boolean;
}

export type MenuInput = Omit<Menu, "id">;

/** 员工自己的额度视图，所有 key 共享。 */
export interface MyQuota {
  monthly_token_limit: number | null;
  month_tokens: number;
  allowed_models: string[] | null;
  expires_at: string | null;
  active_keys: number;
  max_keys: number;
}

export interface Provider {
  id: number;
  name: string;
  vendor: string;
  base_url: string;
  api_key_hint: string;
  /** 同一对外模型挂在多个上游时，数字小的先用。 */
  priority: number;
  /** 这个上游上启用中的对外模型名。 */
  models: string[];
  enabled: boolean;
  last_check_at: string | null;
  last_check_ok: boolean | null;
  last_check_msg: string;
  /** 派生字段（仅列表接口）：api_key_origin 为空但有 key 的历史记录，提示管理员重填一次 API Key。 */
  apiKeyOriginUnknown?: boolean;
  created_at: string;
  updated_at: string;
}

/** 对外模型：员工调用时写 name，转发给上游时换成 upstream_model。 */
export interface Model {
  id: number;
  provider_id: number;
  provider_name: string;
  name: string;
  upstream_model: string;
  display_name: string;
  enabled: boolean;
  /** 支持思考模式（thinking / reasoning_effort）；只用于 /v1/models 的能力声明，网关不据此校验。 */
  supports_reasoning: boolean;
  /** 可用的思考强度（对外原样值，如 low/high/max）；空表示按上游默认。 */
  reasoning_efforts: string[];
  /** 接受的请求输入模态（text/image/file，text 始终存在）；只用于能力公布与 dsh-connect 配置。 */
  input_modalities: string[];
  /** 模型价格，单位：元 / 百万 token；0 表示未定价。 */
  input_price: number;
  output_price: number;
  cached_input_price: number;
}

export interface GetStarted {
  code: string;
  expires_at: string;
  /** 贴进 DSH 的第一段话：装插件、引导登录。 */
  prompt: string;
  /** 登录（与管理模式）之后接着说的话。 */
  next_prompt: string;
  tarball_url: string;
  package: string;
  version: string;
  login_command: string;
}

export interface GetStartedStatus {
  stage: "waiting" | "pending" | "approved" | "connected" | "denied";
  expires_at: string;
  user_code?: string;
  client_name?: string;
  client_os?: string;
  client_ip?: string;
  token_id?: number;
  admin_live?: boolean;
}

export interface CheckResult {
  ok: boolean;
  status: number;
  latency_ms: number;
  message: string;
  /** 上游 /models 返回的模型 id。 */
  models: string[];
}

export interface ApiKey {
  id: number;
  user_id: number;
  username: string;
  name: string;
  prefix: string;
  monthly_token_limit: number | null;
  allowed_models: string[] | null;
  expires_at: string | null;
  revoked_at: string | null;
  last_used_at: string | null;
  created_by: number;
  created_at: string;
  month_tokens: number;
}

// ---- npm 源与能力 ----

export interface PackageSource {
  name: string;
  protocol: "conan" | "raw";
  mode: "hosted" | "proxy";
  upstream_url?: string;
}

export interface PackageArtifact {
  path: string;
  size: number;
  updated_at: string;
}

/** 自动检查的一项：key 与 params 交给 i18n 渲染（registry.scan.*）。 */
export interface ScanItem {
  key: string;
  level: "pass" | "warn" | "fail";
  params?: Record<string, string | number>;
}

/** 发布前预检的结果（POST /api/me/packages/check），不落库。 */
export interface PackageCheck {
  name: string;
  version: string;
  is_plugin: boolean;
  can_submit: boolean;
  will_publish: boolean;
  requires_review: boolean;
  scan: ScanItem[];
  conflicts: { key: string; params?: Record<string, string | number> }[];
}

/** 能力列表里的一项（server/internal/api/catalog.go 的 catalogItem）。 */
export interface CatalogPlugin {
  name: string;
  title: string;
  description: string;
  author: string;
  icon: string;
  homepage: string;
  repository: string;
  category: string;
  kind: string;
  featured: boolean;
  is_plugin: boolean;
  origin: "internal" | "upstream";
  stars: number | null;
  score: number | null;
  version: string;
  published_at: string | null;
  installs: number;
  dep_count: number | null;
  size: number;
  closure_size: number | null;
  offline_ready: boolean | null;
  has_install_script: boolean;
  status: PluginStatus;
  pending: number;
  owner: string;
  owner_name: string;
  department: string;
  updated_at: string;
}

export interface PackageVersion {
  name: string;
  version: string;
  integrity: string;
  shasum: string;
  size: number;
  is_plugin: boolean;
  has_install_script: boolean;
  status: PluginStatus;
  scan: ScanItem[] | null;
  publisher_id: number | null;
  publisher?: string;
  review_note: string;
  reviewed_by: number | null;
  reviewer?: string;
  reviewed_at: string | null;
  deprecated: string | null;
  created_at: string;
  published_at: string | null;
}

export interface PackageDetail extends CatalogPlugin {
  versions: PackageVersion[];
  dist_tags: Record<string, string>;
  scan: ScanItem[] | null;
  readme: string;
  engines: Record<string, string> | null;
  peer_dependencies: Record<string, string> | null;
  dependencies: Record<string, string> | null;
  deprecated: string | null;
}

export interface ReviewItem extends PackageVersion {
  package: CatalogPlugin;
  publisher: string;
  publisher_name: string;
  department: string;
  previous: string;
  engines: Record<string, string> | null;
  dependencies: Record<string, string> | null;
  peer_dependencies: Record<string, string> | null;
  scripts: Record<string, string> | null;
}

export type ReviewAction = "approve" | "reject" | "unpublish" | "restore";

export interface MyPackage extends CatalogPlugin {
  versions: PackageVersion[];
}

export interface NpmToken {
  id: number;
  user_id: number;
  username: string;
  name: string;
  prefix: string;
  access: "read" | "publish";
  last_used_at: string | null;
  created_at: string;
}

export interface RegistryOverview {
  stats: {
    hosted_packages: number;
    upstream_packages: number;
    upstream_plugins: number;
    versions: number;
    pending: number;
    storage_bytes: number;
    downloads_30d: number;
  };
  scopes: string[];
  upstream: string;
  proxying: boolean;
  registry_url: string;
  index_url: string;
}

export interface SyncJob {
  id: number;
  kind: "preload" | "request" | "update" | "import";
  status: "running" | "succeeded" | "partial" | "failed" | "interrupted";
  total: number;
  done: number;
  failed: number;
  bytes: number;
  log: string;
  created_at: string;
  finished_at: string | null;
}

export interface FeedPlugin {
  name: string;
  title?: string;
  description?: string;
  author?: string;
  icon?: string;
  homepage?: string;
  repository?: string;
  category?: string;
  featured?: boolean;
  stars?: number;
  score?: number;
  version?: string;
  published_at?: number;
  local_version: string;
  local_status: PluginStatus | "";
  dep_count: number | null;
  closure_size: number | null;
  offline_ready: boolean | null;
  /** 命中的 dshfind 屏蔽规则；没被屏蔽时没有 */
  blocked_by?: string;
  /** 来自哪个插件源 */
  source?: string;
}

export interface FeedSourceResult {
  name: string;
  url: string;
  count: number;
  error?: string;
  fetched_at?: string;
}

// ---- 统计与审计 ----

export interface DailyStat {
  date: string;
  installs: number;
  install_users: number;
  downloads: number;
  calls: number;
  call_errors: number;
  call_users: number;
  tokens: number;
}

export interface Stats {
  from: string;
  daily: DailyStat[];
  totals: { installs: number; downloads: number; calls: number; call_errors: number; tokens: number; users: number; active_users: number; apps: number };
  top_plugins: { name: string; title: string; origin: "hosted" | "upstream"; installs: number; users: number }[];
  top_models: { model: string; calls: number; users: number; tokens: number }[];
  departments: { department: string; users: number; active_users: number; installs: number; calls: number; tokens: number }[];
  platforms: { os: string; arch: string; users: number; installs: number }[];
  storage: { origin: "hosted" | "upstream"; versions: number; bytes: number }[];
  token_stats?: { id: number; name: string; username: string; account_type: "human" | "bot"; tokens: number }[];
}

export type TokenScope = "models" | "registry:read" | "registry:publish" | "hub" | "connections" | "agent" | "config" | "admin";
export type TokenSource = "manual" | "device" | "issued" | "legacy";
/** 令牌签发给哪类客户端：dsh 只用于 DSH 接入；third_party 给其他 Harness/脚本（写操作始终人工确认）。 */
export type TokenClientKind = "dsh" | "third_party";

export interface TokenView {
  id: string;
  kind: "access" | "npm" | "key";
  user_id?: number;
  username?: string;
  department?: string;
  account_type?: "human" | "bot";
  name: string;
  prefix: string;
  source: TokenSource;
  /** 签发时确定的客户端类型：dsh / third_party（旧 npm/key 令牌按 dsh 兼容） */
  client_kind?: TokenClientKind;
  scopes: TokenScope[];
  client_name: string;
  client_os: string;
  monthly_token_limit: number | null;
  month_used: number;
  allowed_models: string[];
  expires_at: string | null;
  last_used_at: string | null;
  last_ip: string;
  revoked_at: string | null;
  created_at: string;
  /** 管理模式的到期时间；没开启或已到期时为空。 */
  admin_until?: string | null;
}

export interface ScimTokenView {
  id: number;
  name: string;
  created_at: string;
  last_used_at: string | null;
  revoked_at?: string;
}

export interface TokenInput {
  name: string;
  scopes: TokenScope[];
  /** 不填由后端按签发入口给默认值；网页表单默认 third_party */
  client_kind?: TokenClientKind;
  /** 可选的客户端名字，便于在列表里区分第三方接入方 */
  client_name?: string;
  monthly_token_limit?: number | null;
  allowed_models?: string[];
  expires_in_days?: number;
  user_id?: number;
}

export interface DeviceInfo {
  user_code: string;
  client_name: string;
  client_os: string;
  client_version: string;
  client_ip: string;
  scopes: TokenScope[];
  expires_at: string;
  replace_existing: boolean;
}

export interface DeviceCodeResponse {
  device_code: string;
  user_code: string;
  verification_uri: string;
  verification_uri_complete: string;
  interval: number;
  expires_in: number;
}

export interface MyOverview {
  installed: { name: string; version: string; installed_at: string; title: string; latest: string; has_update: boolean }[];
  updates: number;
  picks: { name: string; users: number; title: string; description: string; kind: string; category: string; origin: "internal" | "upstream" }[];
  /** department：同部门同事在用；company：部门里没有可推荐的，按全公司算。 */
  picks_scope: "department" | "company";
  contributions: { name: string; title: string; version: string; status: PluginStatus; pending: number; users: number }[];
  /** 装过我分享的任一能力的同事人数。 */
  reach: number;
}

export interface AuditLog {
  id: number;
  actor_id: number | null;
  actor_name: string;
  action: string;
  target: string;
  detail: Record<string, unknown> | null;
  ip: string;
  via: "web" | "token" | "agent" | "system" | "client_credentials";
  token_id: number | null;
  client: string;
  created_at: string;
  actor_display_name: string;
  actor_department: string;
}

export interface AuditQuery {
  before?: number;
  limit?: number;
  action?: string;
  q?: string;
  since?: string;
  until?: string;
  via?: string;
}

// ---- LDAP ----

export interface LdapConfig {
  enabled: boolean;
  url: string;
  startTls: boolean;
  insecureSkipVerify: boolean;
  caCert: string;
  bindDn: string;
  baseDn: string;
  userFilter: string;
  usernameAttr: string;
  displayNameAttr: string;
  departmentAttr: string;
  emailAttr: string;
  groupMode: "memberOf" | "search" | "none";
  groupBaseDn: string;
  groupFilter: string;
  groupNameAttr: string;
  roleMappings: { group: string; roleId: number }[];
  autoCreate: boolean;
  syncDisable: boolean;
  timeoutSeconds: number;
}

export interface LdapSyncResult {
  at: string;
  ok: boolean;
  error?: string;
  checked: number;
  updated: number;
  disabled: string[];
  missing: string[];
}

export interface LdapView extends LdapConfig {
  bindPasswordSet: boolean;
  lastSync: LdapSyncResult | null;
}

/** 提交时 bindPassword 不传表示沿用已存的，传空串表示清除。 */
export type LdapInput = LdapConfig & { bindPassword?: string };

export interface OidcConfig {
  enabled: boolean;
  preset: "keycloak" | "authing" | "azure" | "custom" | "feishu" | "dingtalk";
  name: string;
  issuer: string;
  clientId: string;
  scopes: string;
  usernameClaim: string;
  nameClaim: string;
  emailClaim: string;
  departmentClaim: string;
  groupsClaim: string;
  roleMappings: { group: string; roleId: number }[];
  autoCreate: boolean;
  /** 严格身份绑定：要求 IdP 声明邮箱已验证；预建账号填了邮箱时还要求邮箱一致 */
  requireEmailVerified: boolean;
  feishuApiBase?: string;
  feishuSync?: boolean;
  feishuSyncDisable?: boolean;
  feishuNotify?: boolean;
  feishuNotifyActions?: boolean;
  feishuBot?: boolean;
  /** 飞书开发者后台的 Verification Token；开卡片审批或机器人对话必须填。只写，不回显；不传沿用已存的，传空串清除 */
  feishuVerificationToken?: string;
  /** 飞书 Encrypt Key：只写，不回显；不传沿用已存的，传空串清除 */
  feishuEncryptKey?: string;
  feishuEncryptKeySet?: boolean;
  dingTalkCorpId?: string;
  dingTalkBot?: boolean;
  /** 钉钉组织同步：每小时自动同步；钉钉确认找不到的成员同步禁用 */
  dingTalkSync?: boolean;
  dingTalkSyncDisable?: boolean;
  /** 只在第二登录入口上有意义：按目录里核实过的手机号 / 企业邮箱自动关联飞书与钉钉身份 */
  linkByContact?: boolean;
}

/** 登录设置的两个位置：主登录方式，和只能是飞书 / 钉钉的第二登录入口。 */
export type OidcSlot = "primary" | "secondary";

/** 当前账号的一个飞书 / 钉钉身份。via：home 是账号的主身份，其余是关联身份的来历。 */
export interface IdentityBinding {
  provider: "feishu" | "dingtalk";
  name: string;
  bound: boolean;
  via?: "home" | "explicit" | "mobile" | "email";
  canBind: boolean;
  canUnlink: boolean;
}

export interface OidcView extends OidcConfig {
  clientSecretSet: boolean;
  /** 飞书 Verification Token 只告诉页面填没填，不回传 token 本身 */
  feishuVerificationTokenSet: boolean;
  redirectUri: string;
}

export type OidcInput = OidcConfig & { clientSecret?: string };

export interface SamlConfig {
  enabled: boolean;
  name: string;
  idpMetadataXml: string;
  /** 留空使用 NameID */
  usernameAttr: string;
  /** 留空使用用户名 */
  displayNameAttr: string;
  emailAttr: string;
  departmentAttr: string;
  autoCreate: boolean;
}

export interface SamlView extends SamlConfig {
  metadataUrl: string;
  acsUrl: string;
  entityId: string;
  idpEntityId: string;
  idpSsoUrl: string;
  spKeySet: boolean;
  spMetadataXml: string;
}

export interface FeishuSyncResult {
  at: string;
  ok: boolean;
  error?: string;
  remote: number;
  created: number;
  reconciled: number;
  disabled: string[];
  conflicts: string[];
  skipped: string[];
  /** 目录里没看到、但飞书没有明确说离职或冻结的账号：没有禁用 */
  kept?: string[];
  /** 关联在另一个来源建的账号上的成员数：不另外建号 */
  linked?: number;
  /** 来源确认人已不在、被解除关联的账号 */
  unlinked?: string[];
}

/** 钉钉组织同步的结果，字段与飞书一致。 */
export type DingTalkSyncResult = FeishuSyncResult;

export interface OidcTestResult {
  ok: boolean;
  error?: string;
  provider?: { issuer: string; authorization_endpoint: string; token_endpoint: string; jwks_uri: string; userinfo_endpoint: string };
  redirectUri?: string;
}

export interface ReportUsage {
  id: number;
  kind: string;
  slug: string;
  title: string;
  department: string;
  runs: number;
  users: number;
}

export interface MonthlyReport {
  month: string;
  org_name: string;
  report: {
    users: number;
    active_users: number;
    app_runs: number;
    app_users: number;
    skill_runs: number;
    tool_calls: number;
    tool_errors: number;
    kb_searches: number;
    kb_hits: number;
    model_calls: number;
    tokens: number;
    apps: ReportUsage[];
    capabilities: ReportUsage[];
    questions: { query: string; count: number; users: number; misses: number }[];
    departments: { department: string; users: number; active_users: number; app_runs: number; tokens: number; model_cost: number }[];
    days: { date: string; active_users: number; app_runs: number }[];
    /** 窗口内模型调用费用（元，按调用时价格快照累加）。 */
    model_cost: number;
  };
  previous: { users: number; active_users: number; app_runs: number; tool_calls: number; kb_searches: number; tokens: number; model_cost: number };
  params: ReportParams;
  estimate: { app_hours: number; tool_hours: number; kb_hours: number; hours: number; cost: number };
  satisfaction: number | null;
  generated_at: string;
}

export interface ReportParams {
  minutesPerAppRun: number;
  minutesPerToolCall: number;
  minutesPerKbHit: number;
  hourlyCost: number;
  monthlyModelBudget: number;
}

export interface LdapTestResult {
  ok: boolean;
  steps: { step: "connect" | "search" | "verify"; ok: boolean; error?: string }[];
  entry: { dn: string; username: string; display_name: string; department: string; email: string; groups: string[]; disabled: boolean } | null;
  roles: RoleRef[];
  username: string;
  /** local：与已有本地账号重名，不能用目录登录；invalid：用户名不符合规则。 */
  conflict: "" | "local" | "invalid";
}

// ---- 能力中心 ----

export type AssetKind = "skill" | "prompt" | "app" | "connection";
export type Delivery = "auto" | "optional";

export interface Scope {
  all: boolean;
  departments: string[];
  roles: number[];
  users: number[];
}

/** 资产版本的内容，按 kind 取用其中的字段（与 server/internal/api/hub.go 的 assetSpec 对应）。 */
// 微应用在 DSH 右侧栏里的业务工作台，结构见 docs/workbench-panels.md；服务端负责完整校验
export interface WorkbenchAction {
  label: string;
  prompt: string;
  /** 表单提交到应用自带的表：直接插入一行，不经过 AI */
  table?: string;
}

export interface WorkbenchWidget {
  type: "metric" | "table" | "chart" | "checklist" | "form" | "actions" | "markdown" | "heading" | "board" | "kb_scope";
  title?: string;
  text?: string;
  /** 写 table 是应用自带的表，和 connection / tool 二选一 */
  source?: { connection?: string; tool?: string; table?: string; dataset?: string; args?: Record<string, unknown> };
  field?: string;
  format?: string;
  delta_field?: string;
  rows?: string;
  columns?: { field: string; title: string; format?: string }[];
  row_actions?: WorkbenchAction[];
  detail?: { field: string; title: string; format?: string }[];
  chart?: "line" | "bar" | "pie";
  x?: string;
  y?: { field: string; title: string; format?: string }[];
  items?: { id: string; text: string }[];
  item_field?: string;
  id_field?: string;
  empty?: { text: string; action?: WorkbenchAction };
  fields?: { name: string; label: string; kind: string; required?: boolean; options?: string[] }[];
  submit?: WorkbenchAction;
  actions?: WorkbenchAction[];
}

export interface WorkbenchPane {
  id: string;
  type: "panel" | "web" | "kb_doc";
  title: string;
  url?: string;
  widgets?: WorkbenchWidget[];
}

export interface AppWorkbench {
  panes: WorkbenchPane[];
}

/** 应用自带的数据表（M13）。own：各自填写；shared：共同维护；author：作者发布。 */
export interface AppTable {
  name: string;
  title: string;
  visibility?: "own" | "shared" | "author";
  fields: AppField[];
}

export interface AppField {
  name: string;
  title: string;
  kind: "text" | "number" | "money" | "date" | "select" | "bool" | "user";
  options?: string[];
  required?: boolean;
  /** 新增时没填就用它 */
  default?: string;
  hidden?: boolean;
}

/** GET /api/apps/{slug}/data 里的一张表。rows 只有作者和管理员能看到。 */
export interface AppTableInfo extends AppTable {
  can_insert: boolean;
  rows?: number;
}

/** 数据中台（M15）：上传生成的表。 */
export interface DataTable {
  name: string;
  title: string;
  description: string;
  columns: { name: string; type: "number" | "date" | "text" }[];
  row_count: number;
  updated_at: string;
}

export interface DataParam {
  name: string;
  title: string;
  default?: string;
  auto?: boolean;
}

/** 数据中台的数据集：带名字、可带参数的只读查询。 */
export interface DataSet {
  id: number;
  slug: string;
  title: string;
  description: string;
  sql: string;
  params: DataParam[];
  scope: Scope;
  updated_at: string;
}

export interface DataResult {
  columns: string[];
  items: Record<string, unknown>[];
  total: number;
  truncated?: boolean;
}

export interface DataOverview {
  enabled: boolean;
  error: string;
  database?: string;
  read_error?: string;
  tables: DataTable[];
  datasets: DataSet[];
  auto_params: Record<string, string>;
}

/** 网页版应用（M14）：GET /api/me/apps/{slug}/web。 */
export interface WebApp {
  slug: string;
  asset_id: number;
  title: string;
  description: string;
  icon?: string;
  starters: string[];
  highlights?: string[] | null;
  workbench?: AppWorkbench | null;
  tables: boolean;
  web: boolean;
  admin: boolean;
}

/** 表里的一行：字段值加上系统字段。 */
export type AppRow = Record<string, unknown> & { id: number; owner: string; mine: boolean; created_at: string; updated_at: string };

export interface AssetSpec {
  title: string;
  description: string;
  when_to_use?: string;
  body?: string;
  model_invocable?: boolean;
  persona?: string;
  starters?: string[];
  icon?: string;
  launch?: "new" | "resume";
  workbench?: AppWorkbench;
  /** 微应用：自带的数据表 */
  tables?: AppTable[];
  /** 微应用：开放网页版（/a/<标识>） */
  web?: boolean;
  /** 微应用：「它能帮你做什么」的要点，最多 3 条 */
  highlights?: string[];
  /** 微应用：样板，出现在「造 → 从样板复制」里（管理员设）。 */
  template?: boolean;
  /** 微应用的形态：空是普通微应用，expert 是专家（docs/expert-center.md） */
  form?: "" | "app" | "expert";
  /** 专家：擅长领域标签，最多 6 个 */
  expertise?: string[];
  /** 专家：工作方法（Markdown） */
  method?: string;
  /** 专家团队：成员专家的标识，最多 5 个 */
  members?: string[];
  knowledge?: string[];
  skills?: string[];
  connections?: string[];
  plugins?: string[];
  type?: "mcp" | "openapi" | "script";
  /** 连接：AI 现场写的脚本（docs/script-connectors.md） */
  script?: ConnScript;
  url?: string;
  auth?: { type: "none" | "bearer" | "header"; header?: string; shared_name?: string };
  /** 连接：员工身份，和共享凭据并存 */
  user_auth?: UserAuth;
  openapi?: string;
  instructions?: string;
  timeout_seconds?: number;
  /** 连接：从声明式扩展装进来的 */
  extension?: ConnExtension;
}

export interface ConnScript {
  /** 允许访问的主机 */
  hosts: string[];
  /** 要管理员填的密钥名 */
  secrets: string[] | null;
  tools: { name: string; description: string; input_schema: Record<string, any>; read_only: boolean; source: string }[];
}

export interface HubAsset {
  id: number;
  kind: AssetKind;
  slug: string;
  title: string;
  description: string;
  category: string;
  owner_id: number | null;
  scope: Scope;
  delivery: Delivery;
  status: "active" | "unpublished";
  secret_hint?: string;
  created_at: string;
  updated_at: string;
  live_version: number;
  pending: number;
  spec: AssetSpec;
  owner: string;
  owner_name: string;
  department: string;
  available: boolean;
  enabled: boolean;
  subscribed: boolean;
  uses: number;
  users: number;
  tools: number;
  tools_total: number;
  can_manage: boolean;
  /** 申请扩大到的范围，审核通过前不生效。 */
  pending_scope: Scope | null;
  scope_requested_at: string | null;
  /** 上一次范围申请被驳回的原因。 */
  scope_note: string;
  /** 受管分类；null 表示没归类 */
  category_id: number | null;
  /** 精选：DSH 面板里排在最前 */
  featured: boolean;
}

export type CategoryGroup = "app" | "skill" | "connection";

export interface Category {
  id: number;
  group: CategoryGroup;
  name: string;
  sort: number;
  scope: Scope;
  created_at: string;
  updated_at: string;
  /** 归在这个分类下的能力数 */
  assets: number;
}

export interface AssetBlock {
  id: number;
  scope: Scope;
  asset_ids: number[];
  note: string;
  updated_by: number | null;
  created_at: string;
  updated_at: string;
}

export interface EffectiveItem {
  id: number;
  kind: AssetKind;
  form?: string;
  slug: string;
  title: string;
  result: "enabled" | "available" | "hidden";
  reason?: "unpublished" | "not_live" | "out_of_scope" | "category" | "blocked";
  block_ids?: number[];
}

/** 由 kind 与 form 得出的展示类型：专家是 form=expert 的微应用。 */
export function isExpert(a: { kind: AssetKind; spec?: AssetSpec }): boolean {
  return a.kind === "app" && a.spec?.form === "expert";
}

export interface AssetVersion {
  asset_id: number;
  version: number;
  spec: AssetSpec;
  status: PluginStatus;
  review_note: string;
  created_by: number | null;
  reviewed_by: number | null;
  reviewed_at: string | null;
  created_at: string;
  publisher: string;
  reviewer: string;
}

export interface ConnectionTool {
  asset_id: number;
  name: string;
  description: string;
  input_schema: unknown;
  read_only: boolean;
  enabled: boolean;
  roles: number[] | null;
  updated_at: string;
  /** 上游工具定义在上次批准后发生变化；重新启用即确认。 */
  needs_review?: boolean;
}

export interface ConnectionCall {
  tool: string;
  username: string;
  ok: boolean;
  error: string;
  latency_ms: number;
  /** 这次调用带的员工身份：没有（只有共享凭据）/ ee_jwt / user_secret */
  auth_mode?: "ee_jwt" | "user_secret";
  /** 扩展装的连接：扩展的版本和清单摘要（作者/名字@版本#摘要前 12 位） */
  extension?: string;
  /** 这次用的是哪一份命名共享凭据；没有就是原连接默认的那一份 */
  shared_name?: string;
  created_at: string;
}

/** 连接来自声明式扩展：清单和接口文档一起定版，不能在连接页面上单独改。 */
export interface ConnExtension {
  id: string;
  version: string;
  digest: string;
  manifest: string;
  /** 管理员统一设置的参数值（fill: admin） */
  admin?: Record<string, unknown>;
}

export interface ExtDiagnostic {
  code: string;
  severity: "error" | "warning" | "info";
  where: string;
  message: string;
  fix?: string;
}

export interface ExtToolInfo {
  name: string;
  readOnly: boolean;
  method?: string;
  path?: string;
  listed: boolean;
  fixed?: { name: string; fill: "app" | "admin"; label?: string; default?: unknown }[];
  keep?: string[];
}

export interface ExtAdminParam {
  key: string;
  label: string;
  type?: string;
  enum?: unknown[];
  default?: unknown;
  tools: string[];
}

/** 安装前给管理员看的计划：检查结果、要设置的参数、新装还是升级、升级时变了什么。 */
export interface ExtPlan {
  check: {
    ok: boolean;
    identity?: string;
    kind?: string;
    digest?: string;
    servers?: string[];
    credential?: { mode: "shared" | "user_secret" | "ee_jwt" | "oauth"; header?: string; audience?: string; claims?: string[]; sharedHeader?: string };
    tools?: ExtToolInfo[];
    errors: number;
    warnings: number;
    results: ExtDiagnostic[];
  };
  name: string;
  description?: string;
  admin_params: ExtAdminParam[];
  slug: string;
  existing?: { id: number; slug: string; title: string; version: string; url?: string };
  changes: string[];
  sensitive: string[];
  admin?: Record<string, unknown>;
  /** declarative / service（docs/plugins.md §4） */
  kind?: "declarative" | "service";
  service_url?: string;
  /** 服务扩展：管理员要填的配置（清单 config） */
  config?: ExtConfigField[];
  /** 升级时原来填的配置；secret 类型不回显 */
  config_values?: Record<string, unknown>;
  capabilities?: string[];
  permissions?: Record<string, unknown>;
  /** 会交给扩展的凭据（§7.4），给管理员看 */
  handover?: string[];
  /** oauth 模式要管理员填 OAuth 客户端 */
  oauth_client?: boolean;
  oauth_client_id?: string;
  /** 扩展带进来的字段（access-control.md §6.0） */
  fields?: { object: string; key: string; label: unknown; type: string; options?: string[]; access?: boolean; sensitive?: boolean }[];
  /** 签名状态（docs/plugins.md §9.3）：没签名、验签有效、验签无效、签名者公钥已撤销；默认不阻断，配了强制签名才拦，撤销后一律拦新装。 */
  signature?: { status: "unsigned" | "valid" | "invalid" | "revoked"; key_id?: string; identity?: string; key_state?: "active" | "retired" | "revoked"; message?: string };
}

export type ExtText = string | { zh?: string; en?: string };

export interface ExtConfigField {
  key: string;
  type: "text" | "secret" | "url" | "select" | "boolean" | "kb" | "app";
  label: ExtText;
  help?: ExtText;
  required?: boolean;
  default?: unknown;
  /** 选项数组，或 "dynamic"（扩展的 options 接口给） */
  options?: (string | { value: string; label?: ExtText })[] | "dynamic";
}

/** 上传的扩展：zip 包（base64），或几个文件（相对路径 → 文本），或服务扩展的地址。 */
export type ExtPackage = { zip: string } | { files: Record<string, string> } | { service_url: string };

export interface ExtInstallReq {
  slug?: string;
  url?: string;
  auth?: { type: "none" | "bearer" | "header"; header?: string };
  secret?: string;
  admin?: Record<string, unknown>;
  confirm?: boolean;
  /** 服务扩展：清单 config 的值；secret 留空表示沿用原来的 */
  config?: Record<string, unknown>;
  oauth_client_id?: string;
  oauth_client_secret?: string;
}

/** 扩展签名的受信任公钥（docs/plugin-signing.md §7）：换下、撤销都保留记录，不删行。 */
export type SigningKeyState = "active" | "retired" | "revoked" | "pending";

export interface SigningKey {
  /** 公钥 sha256 前 16 位十六进制（extension.KeyID） */
  key_id: string;
  /** PEM：PUBLIC KEY 或 CERTIFICATE；私钥不入库、不回显 */
  public_key: string;
  /** 用途；现在只有 extension（扩展签名） */
  purpose: string;
  valid_from: string;
  retired_at?: string;
  revoked_at?: string;
  created_by?: number;
  note: string;
  created_at: string;
  /** 按时间算出来的状态：撤销 > 换下 > 未生效 > 正在使用 */
  state: SigningKeyState;
}

/** GET /api/admin/signing-keys：库里的信任根（含历史）+ 环境变量里的只读兼容来源。 */
export interface SigningKeysResp {
  keys: SigningKey[];
  count: number;
  /** 各状态的条数：active / retired / revoked / pending */
  states: Record<string, number>;
  /** DSH_EE_EXTENSION_TRUSTED_KEYS 里的公钥，只读；同一 key id 以库里的状态为准 */
  env_keys: { key_id: string; source: string }[];
  /** DSH_EE_EXTENSION_REQUIRE_SIGNATURE=1 时 fail closed */
  require_signature: boolean;
  purpose: string;
}

/** 企业目录（docs/plugin-signing.md §8）：登记过的目录条目 + 安装状态，管理页用。 */
export interface DirectorySummary {
  directory_id: string;
  entries_count: number;
  document_digest: string;
  applied_by?: number;
  applied_at: string;
}

export interface DirectoryEntry {
  id: number;
  directory_id: string;
  kind: "extension" | "dsh-plugin";
  name: string;
  version: string;
  channel: string;
  /** 扩展：清单（声明式连同接口文档）的 sha256；插件：npm sha512 SRI */
  digest: string;
  source_type: "npm" | "tarball";
  source_registry?: string;
  source_url?: string;
  size?: number;
  publisher_user_id?: number;
  publisher_username?: string;
  publisher_department?: string;
  notes?: string;
  /** 条目里声明的签名者（只核对声明；安装时再验包本身） */
  signature_key_id?: string;
  signature_key_state?: string;
  document_digest: string;
  applied_by?: number;
  applied_at: string;
  created_at: string;
  updated_at: string;
  /** 已装版本：扩展是连接上生效的版本；插件是企业源里这个版本（或本地最新）的版本 */
  installed_version?: string;
  /** 插件：企业源里那个版本的状态（published / pending / rejected / unpublished） */
  installed_status?: string;
  /** 扩展：装成的连接标识 */
  installed_connection?: string;
  /** 目录登记的版本已经在企业里 */
  installed: boolean;
  /** 目录里的版本比企业里现有的新，可以升级 */
  upgrade_available: boolean;
}

export interface DirectoryListResp {
  directories: DirectorySummary[];
  entries: DirectoryEntry[];
  count: number;
  /** 当前 tarball 主机白名单；空表示只接受公网 https 地址 */
  tarball_hosts: string[];
}

export interface DirectoryIssue {
  severity: "error" | "warning";
  code: string;
  field: string;
  index: number;
  message: string;
}

export interface DirectoryEntrySource {
  type: "npm" | "tarball";
  registry?: string;
  url?: string;
}

export interface DirectoryCheckEntry {
  index: number;
  id: string;
  kind: "extension" | "dsh-plugin";
  name: string;
  version: string;
  channel: string;
  digest: string;
  source: DirectoryEntrySource;
  size?: number;
  publisher?: { user_id?: number; username?: string; department?: string };
  notes?: string;
  min_version?: string;
  signature?: { status: string; key_id?: string; key_state?: string; verified: boolean };
  issues: DirectoryIssue[];
}

export interface DirectoryDiff {
  created: number;
  updated: number;
  unchanged: number;
  removed: number;
  created_identities?: string[];
  updated_identities?: string[];
  removed_identities?: string[];
}

/** POST /api/admin/directory/check 的计划：目录整体签名 + 逐条校验 + 和已登记内容的差异。 */
export interface DirectoryPlan {
  ok: boolean;
  errors: number;
  warnings: number;
  document: {
    format: number;
    directory_id: string;
    title?: ExtText;
    generated_at?: string;
    issuer: { name: string; key_id: string };
    entries_count: number;
    document_digest: string;
    signature?: { status: "unsigned" | "valid" | "invalid" | "revoked"; key_id?: string; key_state?: string; digest?: string; message?: string };
  };
  entries: DirectoryCheckEntry[];
  issues: DirectoryIssue[];
  existing?: { entries_count: number; document_digest?: string; applied_at?: string; applied_by?: number };
  diff?: DirectoryDiff;
  /** 登记前要管理员确认的敏感变化（移除条目、同版本换内容、换来源） */
  sensitive: string[];
}

export interface DirectoryApplyResult {
  created: number;
  updated: number;
  unchanged: number;
  removed: number;
}

export interface DirectoryApplyResp {
  ok: boolean;
  directory_id: string;
  document_digest: string;
  signature?: DirectoryPlan["document"]["signature"];
  result: DirectoryApplyResult;
  confirmed: string[];
  entries: DirectoryEntry[];
}

/** 插件条目的安装计划：目标版本、企业源里现在是什么状态、要不要审核。 */
export interface DirectoryPluginPlan {
  name: string;
  version: string;
  channel: string;
  digest: string;
  source: "npm" | "tarball";
  registry?: string;
  existing_version?: string;
  existing_status?: string;
  sync_version?: string;
  review_required: boolean;
  message?: string;
}

/** 安装 / 升级的返回：计划 + 结果（失败在 ApiError.data.plan 里，形状相同）。 */
export interface DirectoryInstallPlan {
  ok: boolean;
  action: "install" | "upgrade";
  kind: "extension" | "dsh-plugin";
  directory_id: string;
  entry: DirectoryEntry;
  /** 扩展：完整的扩展安装计划（check / signature / sensitive / existing） */
  extension?: ExtPlan;
  /** 插件：同步 / 审核计划 */
  plugin?: DirectoryPluginPlan;
  sensitive?: string[];
  result?: {
    status?: string;
    already?: boolean;
    review_required?: boolean;
    job?: { id: number; status: string };
    identity?: string;
    digest?: string;
    tools?: number;
    sync_error?: string;
    upgraded_from?: string;
    asset?: { id: number; slug: string };
    [key: string]: unknown;
  };
  message?: string;
  plan_only?: boolean;
}

/** 安装 / 升级请求体：只出计划时带 plan_only，确认升级时带 confirm。 */
export interface DirectoryInstallReq {
  plan_only?: boolean;
  confirm?: boolean;
  slug?: string;
  url?: string;
  auth?: { type: "none" | "bearer" | "header"; header?: string; shared_name?: string };
  secret?: string;
  admin?: Record<string, unknown>;
  oauth_client_id?: string;
  oauth_client_secret?: string;
}

/** 连接上的员工身份设置：ee_jwt 由 dsh-ee 每次现签，user_secret 由员工自己填。 */
export interface UserAuth {
  mode: "ee_jwt" | "user_secret" | "oauth";
  header?: string;
  audience?: string;
  claims?: string[];
  hint?: string;
}

/** 员工在一个连接上看到的自己的凭据状态。 */
export interface MyCredential {
  /** oauth：filled 表示已经授权过 */
  mode: "ee_jwt" | "user_secret" | "oauth";
  hint?: string;
  filled: boolean;
  tail?: string;
  updated_at?: string;
}

export interface CredentialHolder {
  user_id: number;
  username: string;
  display_name: string;
  department: string;
  updated_at: string;
}

export interface EeJwtInfo {
  issuer: string;
  jwks_url: string;
  lifetime_seconds: number;
  claims: string[];
  rotate_delay_seconds: number;
  keys: { kid: string; created_at: string; active_at: string; state: "active" | "pending" | "retired" }[];
}

/** 应用依赖的一项与当前员工的状态（M7）。 */
export interface AppDep {
  kind: "skill" | "connection" | "knowledge" | "plugin";
  slug: string;
  title: string;
  id?: number;
  status: "ok" | "off" | "missing" | "partial" | "gone";
  tools?: number;
  tools_total?: number;
  request?: AccessRequest;
}

/** 一条权限申请：连接、技能或知识库。 */
export interface AccessRequest {
  id: number;
  kind: "connection" | "skill" | "knowledge";
  user_id: number;
  username: string;
  user_name: string;
  department: string;
  asset_id: number;
  slug: string;
  title: string;
  app_id: number;
  app_slug: string;
  app_title: string;
  reason: string;
  status: "pending" | "approved" | "rejected";
  note: string;
  handled_at: string | null;
  created_at: string;
}

export interface AccessTarget {
  kind: AccessRequest["kind"];
  slug: string;
  title: string;
  description: string;
  allowed: boolean;
  id?: number;
  request?: AccessRequest;
  app?: { slug: string; title: string };
}

/** 用到某项原料的应用（M5）。 */
export interface UsedByApp {
  id: number;
  slug: string;
  title: string;
  icon?: string;
}

/** 导入应用文件的报告：每项依赖是新建、沿用还是缺少。 */
export interface ImportReport {
  asset: { id: number; slug: string };
  report: { kind: string; slug: string; title?: string; result: "created" | "reused" | "missing" | "skipped"; note?: string }[];
  removed_widgets: number;
}

export interface AssetDetail {
  asset: HubAsset;
  deps?: AppDep[];
  used_by?: UsedByApp[];
  versions?: AssetVersion[];
  tools?: ConnectionTool[];
  calls?: ConnectionCall[];
  server_name?: string;
  my_credential?: MyCredential;
  feedback?: { up: number; down: number; up_30d: number };
  questions?: { id: number; signal: string; question: string; count: number; last_at: string }[];
}

export interface PluginPolicy {
  name: string;
  scope: Scope;
  delivery: Delivery;
  /** 乐观并发令牌：更新已有策略时原样带回；没有记录（第一次设置）时为空。 */
  updated_at?: string;
}

export interface AssetReviewItem {
  asset: HubAsset;
  version: number;
  spec: AssetSpec;
  previous: AssetSpec | null;
  previous_version: number;
  publisher: string;
  publisher_name: string;
  department: string;
  created_at: string;
}

export interface ScopeReviewItem {
  asset: HubAsset;
  spec: AssetSpec;
  scope: Scope;
  requested: Scope;
  publisher: string;
  publisher_name: string;
  department: string;
  created_at: string | null;
}

export interface AssetCreate {
  kind: AssetKind;
  slug: string;
  category?: string;
  category_id?: number;
  spec: AssetSpec;
  scope?: Scope;
  delivery?: Delivery;
  secret?: string;
}

export interface ConnTestResult {
  ok: boolean;
  error?: string;
  tools?: ConnectionTool[];
  instructions?: string;
  base_url?: string;
  latency_ms?: number;
}

export interface ConnectInfo {
  package: string;
  version: string;
  ready: boolean;
  enabled: boolean;
  token_env: string;
  profile: string;
  server_name: string;
  tarball_url?: string;
  /** 员工连回 dsh-ee 的地址（与插件里写的一致）。 */
  base_url?: string;
  /** false：系统设置和启动参数都没填，base_url 是按当前请求推断的。 */
  base_url_set: boolean;
  error?: string;
}

export interface ConnectState {
  package: string;
  version: string;
  hash: string;
  base_url: string;
  published_at: string;
  error?: string;
}

export interface SetupStep {
  id: string;
  title: string;
  done: boolean;
  optional?: boolean;
  detail?: string;
  detail_key?: string;
  detail_params?: Record<string, string | number>;
  how?: string;
}

/** 示例内容里的一项：created 这次新建 / exists 已经有了 / missing 还没有 / failed 没建成。 */
export interface DemoItem {
  kind: "kb" | "connection" | "skill" | "prompt" | "app" | "user";
  slug: string;
  title: string;
  result: "created" | "exists" | "missing" | "failed";
  error?: string;
}

export interface DemoGuideStep {
  scenario?: string;
  scenario_title?: string;
  username: string;
  display_name: string;
  department: string;
  title: string;
  app: string;
  app_title: string;
  try: string;
}

/** 一个示例场景：示例公司，或几个人的小团队。 */
export interface DemoScenario {
  id: string;
  kind: "company" | "team";
  title: string;
  summary: string;
  imported: boolean;
  present: boolean;
  people: number;
  kbases: number;
  assets: number;
  guide: DemoGuideStep[];
}

export interface DemoStatus {
  /** 可以导入的示例场景，以及各自导没导入 */
  scenarios?: DemoScenario[];
  items: DemoItem[];
  imported: boolean;
  /** 还有没有可清除的示例数据 */
  present: boolean;
  guide: DemoGuideStep[];
}

export interface DemoImport {
  items: DemoItem[];
  accounts: { username: string; display_name: string; department: string; title: string; password?: string }[];
  usage_rows: number;
  guide: DemoGuideStep[];
}

export interface SetupStatus {
  steps: SetupStep[];
  required_done: boolean;
  next: string;
  install_command?: string;
  onboarding?: string;
}

export interface ImportResult {
  packages: number;
  added: number;
  existing: number;
  pending: number;
  skipped: string[];
}

const kinds: PluginKind[] = ["skill", "connector", "knowledge", "plugin"];

/** 接口里的能力 → 页面组件用的 Plugin。 */
export function toPlugin(c: CatalogPlugin): Plugin {
  const t = c.published_at ?? c.updated_at;
  return {
    name: c.name,
    title: c.title || c.name,
    description: c.description,
    author: c.origin === "internal" ? c.owner_name || c.owner || c.author : c.author,
    icon: c.icon || null,
    homepage: c.homepage || null,
    repository: c.repository || null,
    category: c.category,
    kind: kinds.includes(c.kind as PluginKind) ? (c.kind as PluginKind) : undefined,
    featured: c.featured,
    stars: c.stars ?? 0,
    score: c.score,
    version: c.version,
    publishedAt: t ? Math.floor(new Date(t).getTime() / 1000) : 0,
    origin: c.origin,
    installs: c.installs,
    depCount: c.dep_count ?? 0,
    sizeKb: Math.round((c.closure_size ?? c.size) / 1024),
    offlineReady: c.offline_ready ?? !c.has_install_script,
    hasInstallScript: c.has_install_script,
    status: c.status,
    department: c.department || undefined,
    owner: c.owner || undefined,
    pending: c.pending,
  };
}

const encName = (name: string) => encodeURIComponent(name);

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
    /** 出错的响应体：409 / 400 里的 plan、issues 等结构化信息（目录安装、回滚预览） */
    public data: unknown = null,
  ) {
    super(message);
  }
}

/** 会话失效（401）时通知 AuthProvider 回到登录页。 */
let onUnauthorized: (() => void) | null = null;
export function setUnauthorizedHandler(fn: (() => void) | null) {
  onUnauthorized = fn;
}

// 跨站嵌入的 ee_emb_ 内存 Bearer：只放在这个模块变量里，不写 cookie / localStorage。
// 嵌入页加载后由握手（use-embed.ts）写入，401 时清空并通知宿主重新 mint。
let embedToken: string | null = null;
let onEmbedUnauthorized: (() => void) | null = null;

export function setEmbedToken(token: string | null) {
  embedToken = token;
}

export function setEmbedUnauthorizedHandler(fn: (() => void) | null) {
  onEmbedUnauthorized = fn;
}

export async function request<T>(
  method: string,
  path: string,
  body?: unknown,
  opts: { silent401?: boolean; raw?: { body: Blob | ArrayBuffer | FormData; type?: string } } = {},
): Promise<T> {
  const headers: Record<string, string> = {};
  if (opts.raw) {
    if (opts.raw.type) headers["Content-Type"] = opts.raw.type;
  } else if (body !== undefined) {
    headers["Content-Type"] = "application/json";
  }
  if (embedToken) headers.Authorization = `Bearer ${embedToken}`;
  let res: Response;
  try {
    res = await fetch(path, {
      method,
      credentials: "same-origin",
      headers: Object.keys(headers).length ? headers : undefined,
      body: opts.raw ? opts.raw.body : body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new ApiError(0, i18n.t("api.unreachable"));
  }
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  let data: unknown = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    // 代理到不了后端时 Vite 返回的是纯文本
  }
  if (!res.ok) {
    if (res.status === 401 && !opts.silent401) {
      // 嵌入会话过期：先通知握手清 token 并让宿主重新 mint，再让 AuthProvider 清用户
      if (embedToken) onEmbedUnauthorized?.();
      onUnauthorized?.();
    }
    // 老 /api/* 的稳定错误带 code：优先按 code 取多语言文案，没登记译文时回退服务端 error。
    const msg = resolveApiErrorText(data, res.status, {
      hasCode: (code) => i18n.exists(`apiErrors.${code}`),
      // 动态键：键路径由后端 code 决定，与 command-palette.tsx 里 i18n.exists 的写法一致。
      translateCode: (code, params) => i18n.t(`apiErrors.${code}` as never, params) as unknown as string,
      statusText: (status) => (status >= 500 ? i18n.t("api.serverError") : i18n.t("api.requestFailed", { status })),
    });
    throw new ApiError(res.status, msg, data);
  }
  return data as T;
}

/** 知识库：谁能查（可用范围）与谁来维护。 */
export interface KBMaintainers {
  users: number[];
  roles: number[];
}

export interface KBase {
  id: number;
  slug: string;
  title: string;
  description: string;
  scope: Scope;
  maintainers: KBMaintainers;
  revision: string;
  created_by: number | null;
  created_at: string;
  updated_at: string;
  docs: number;
  can_edit: boolean;
  can_manage: boolean;
  readable: boolean;
  /** 列表里才有：最近更新的几篇 */
  recent?: { id: number; title: string; updated_at: string }[];
  /** 维护者才有：待补文档有几条 */
  gaps?: number;
}

/** 待补文档：员工（经 AI）想查却没查到的检索词。 */
export interface KBGap {
  key: string;
  query: string;
  count: number;
  users: number;
  last_at: string;
}

export interface KBQASettings {
  qaEnabled: boolean;
  qaTitle: string;
  qaIcon: string;
  qaStarters: string[];
  qaExtra: string;
}

export interface KDoc {
  id: number;
  kb_id: number;
  title: string;
  folder: string;
  source_name: string;
  mime: string;
  size: number;
  version: number;
  lines: number;
  updated_by: number | null;
  updated_by_name?: string;
  created_at: string;
  updated_at: string;
  has_original: boolean;
  /** 转换体检；网页新建的文档没有 */
  convert_info?: KDocConvert;
}

/** 转换体检：跟员工能不能查到有关的事（服务端 kb.Info）。 */
export interface KDocConvert {
  format: "md" | "txt" | "docx" | "pdf" | "xlsx" | "csv" | "pptx" | string;
  pages?: number;
  skipped?: { page: number; reason: "scanned" | "garbled" | string }[];
  header_footer?: number;
  numbering?: number;
  tables?: number;
  sheets?: number;
  hidden_sheets?: number;
  rows?: number;
  header?: "first" | "letters" | "mixed";
  encoding?: string;
  notes?: number;
  /** 维护者选的表头设置：first / none，空表示自动判断 */
  header_option?: "" | "first" | "none";
  /** 正文在网页上改过 */
  edited?: boolean;
}

export interface KDocVersion {
  doc_id: number;
  version: number;
  note: string;
  created_by: number | null;
  created_by_name: string;
  created_at: string;
}

export interface KDocDetail {
  doc: KDoc;
  kb: KBase;
  version: number;
  markdown: string;
  outline: { level: number; title: string; line: number }[] | null;
  versions: KDocVersion[];
  /** 文档格式，阅读视图按它显示分页线、工作表、每页卡片 */
  format: string;
  /** 维护者才有：近 30 天被 AI 读过几次 */
  reads_30d?: number;
}

export interface KBHit {
  kb_id: number;
  doc: number;
  title: string;
  folder?: string;
  version: number;
  heading: string;
  from: number;
  to: number;
  line: number;
  snippet: string;
  matched: string[];
  score: number;
}

export interface KBSearchResult {
  hits: KBHit[];
  term_hits: Record<string, number>;
  total: number;
  truncated?: boolean;
  /** 标题对得上的文档 */
  docs?: { kb_id: number; doc: number; title: string; folder?: string; version: number; lines: number }[];
  note?: string;
}

export interface KBQuery {
  id: number;
  user_id: number;
  user: string;
  tool: "search" | "read" | "browse";
  query: string;
  kb_ids: number[];
  docs: number[];
  hits: number;
  created_at: string;
}

export interface KBUploadResult {
  file: string;
  doc?: KDoc;
  error?: string;
  /** 同目录下有同名文档，更新成了它的新版本 */
  updated?: boolean;
}

export interface NamedSharedCredential {
  asset_id: number;
  name: string;
  secret_hint: string;
  created_at?: string;
  updated_at?: string;
}
export interface SharedCredentialsResp {
  default_name: string;
  legacy_hint: string;
  credentials: NamedSharedCredential[];
  count: number;
}

export const api = {
  /** 演示站：一键以示例员工的身份登录 */
  demoLogin: (username: string) => request<Me>("POST", "/api/auth/demo-login", { username }),
  login: (username: string, password: string) =>
    request<User | MfaChallenge>("POST", "/api/auth/login", { username, password }, { silent401: true }),
  loginMfa: (mfa_token: string, code: string) =>
    request<User>("POST", "/api/auth/login/mfa", { mfa_token, code }, { silent401: true }),
  setupMfa: (password: string) => request<MfaSetup>("POST", "/api/me/mfa/setup", { password }),
  enableMfa: (code: string) => request<{ enabled: boolean }>("POST", "/api/me/mfa/enable", { code }),
  disableMfa: (password: string, code: string) => request<void>("POST", "/api/me/mfa/disable", { password, code }),
  /** 首次初始化：凭服务端日志里的初始化码创建第一个管理员，成功后直接登录。 */
  initAdmin: (code: string, username: string, password: string) =>
    request<Me>("POST", "/api/auth/init-admin", { code, username, password }, { silent401: true }),
  logout: () => request<void>("POST", "/api/auth/logout"),
  me: () => request<Me>("GET", "/api/auth/me", undefined, { silent401: true }),
  /** 保存个人界面偏好（目前只有语言）；language 空串表示跟随组织默认。 */
  updatePreferences: (input: { language: string }) => request<{ language: string }>("PUT", "/api/me/preferences", input),
  myMenus: () => request<{ menus: Menu[] }>("GET", "/api/me/menus").then((r) => r.menus),
  changePassword: (old_password: string, new_password: string) =>
    request<void>("POST", "/api/auth/password", { old_password, new_password }),
  createDeviceCode: (input: { client_name: string; client_os: string; client_version: string }) =>
    request<DeviceCodeResponse>("POST", "/api/device/code", input),
  pollDeviceToken: (device_code: string) => request<{ access_token: string; scopes: string[]; user: { username: string; department: string }; expires_at: string }>("POST", "/api/device/token", { device_code }),
  deviceInfo: (code: string) => request<DeviceInfo>("GET", `/api/device/${encodeURIComponent(code)}`),
  approveDevice: (code: string, approve: boolean) => request<{ status: string }>("POST", `/api/device/${encodeURIComponent(code)}`, { approve }),

  myKeys: () => request<{ keys: ApiKey[]; quota: MyQuota }>("GET", "/api/me/keys"),
  createMyKey: (k: { name: string; expires_at?: string }) =>
    request<{ key: string; api_key: ApiKey }>("POST", "/api/me/keys", k),
  revokeMyKey: (id: number) => request<void>("DELETE", `/api/me/keys/${id}`),
  myTokens: () => request<{ tokens: TokenView[] }>("GET", "/api/me/tokens").then((r) => r.tokens),
  createMyToken: (input: TokenInput) => request<{ token: string; info: TokenView }>("POST", "/api/me/tokens", input),
  revokeMyToken: (id: string) => request<void>("DELETE", `/api/me/tokens/${id}`),
  elevateToken: (id: string, password: string, hours: 1 | 8) => request<{ admin_until: string }>("POST", `/api/me/tokens/${id}/elevate`, { password, hours }),
  endElevation: (id: string) => request<void>("DELETE", `/api/me/tokens/${id}/elevate`),

  users: () => request<{ users: User[] }>("GET", "/api/admin/users").then((r) => r.users),
  /** role_ids 不传时给默认的「员工」角色；auth_source 为 ldap 时不设密码。 */
  createUser: (u: {
    username: string;
    password?: string;
    display_name: string;
    department: string;
    role_ids?: number[];
    auth_source?: "local" | "ldap" | "oidc" | "saml";
    account_type?: "human" | "bot";
    owner_id?: number;
  }) => request<User>("POST", "/api/admin/users", u),
  updateUser: (id: number, patch: Partial<{ display_name: string; department: string; disabled: boolean; password: string; unbind_identity: boolean }>) =>
    request<User>("PATCH", `/api/admin/users/${id}`, patch),
  setUserRoles: (id: number, role_ids: number[]) =>
    request<{ roles: RoleRef[] }>("PUT", `/api/admin/users/${id}/roles`, { role_ids }).then((r) => r.roles),
  resetUserMfa: (id: number) => request<void>("DELETE", `/api/admin/users/${id}/mfa`),

  permissions: () => request<{ permissions: Permission[] }>("GET", "/api/admin/permissions").then((r) => r.permissions),
  createPermission: (p: { code: string; name: string; group: string; description: string }) =>
    request<Permission>("POST", "/api/admin/permissions", p),
  deletePermission: (code: string) => request<void>("DELETE", `/api/admin/permissions/${encodeURIComponent(code)}`),
  roles: () => request<{ roles: Role[] }>("GET", "/api/admin/roles").then((r) => r.roles),
  createRole: (r: { code: string; name: string; description: string; permissions: string[] }) =>
    request<Role>("POST", "/api/admin/roles", r),
  updateRole: (id: number, patch: Partial<{ name: string; description: string; permissions: string[] }>) =>
    request<Role>("PATCH", `/api/admin/roles/${id}`, patch),
  deleteRole: (id: number) => request<void>("DELETE", `/api/admin/roles/${id}`),
  accessReviews: () => request<{ reviews: AccessReview[] }>("GET", "/api/admin/access-reviews").then((r) => r.reviews),
  accessReview: (id: number) => request<{ review: AccessReview }>("GET", `/api/admin/access-reviews/${id}`).then((r) => r.review),
  createAccessReview: (input: { title: string; scope: "privileged" | "all" }) =>
    request<{ review: AccessReview }>("POST", "/api/admin/access-reviews", input).then((r) => r.review),
  decideAccessReviewItem: (reviewId: number, itemId: number, decision: "keep" | "revoke") =>
    request<{ review: AccessReview }>("POST", `/api/admin/access-reviews/${reviewId}/items/${itemId}`, { decision }).then((r) => r.review),
  closeAccessReview: (id: number) => request<{ review: AccessReview }>("POST", `/api/admin/access-reviews/${id}/close`).then((r) => r.review),

  menus: () => request<{ menus: Menu[] }>("GET", "/api/admin/menus").then((r) => r.menus),
  createMenu: (m: MenuInput) => request<Menu>("POST", "/api/admin/menus", m),
  updateMenu: (id: number, m: MenuInput) => request<Menu>("PATCH", `/api/admin/menus/${id}`, m),
  deleteMenu: (id: number) => request<void>("DELETE", `/api/admin/menus/${id}`),
  reorderMenus: (items: { id: number; parent_id: number | null; sort: number }[]) =>
    request<void>("PUT", "/api/admin/menus/order", { items }),
  resetMenus: () => request<{ menus: Menu[] }>("POST", "/api/admin/menus/reset").then((r) => r.menus),
  /** 整份替换额度：显式 null 表示不限额 / 全部模型 / 永不过期。 */
  updateUserQuota: (
    id: number,
    patch: { monthly_token_limit?: number | null; allowed_models?: string[] | null; quota_expires_at?: string | null },
  ) => request<User>("PATCH", `/api/admin/users/${id}/quota`, patch),

  providers: () => request<{ providers: Provider[] }>("GET", "/api/admin/providers").then((r) => r.providers),
  createProvider: (p: { name: string; vendor: string; base_url: string; api_key: string; priority: number; models?: string[] }) =>
    request<Provider>("POST", "/api/admin/providers", p),
  updateProvider: (
    id: number,
    patch: Partial<{ vendor: string; base_url: string; api_key: string; priority: number; enabled: boolean }>,
  ) => request<Provider>("PATCH", `/api/admin/providers/${id}`, patch),
  deleteProvider: (id: number) => request<void>("DELETE", `/api/admin/providers/${id}`),
  checkProvider: (id: number) => request<CheckResult>("POST", `/api/admin/providers/${id}/check`),

  models: () => request<{ models: Model[] }>("GET", "/api/admin/models").then((r) => r.models),
  createModels: (
    provider_id: number,
    items: {
      upstream_model: string;
      name?: string;
      display_name?: string;
      supports_reasoning?: boolean;
      reasoning_efforts?: string[];
      input_modalities?: string[];
      input_price?: number;
      output_price?: number;
      cached_input_price?: number;
    }[],
  ) => request<{ created: Model[]; skipped: string[] }>("POST", "/api/admin/models", { provider_id, items }),
  updateModel: (
    id: number,
    patch: Partial<{
      name: string;
      upstream_model: string;
      display_name: string;
      enabled: boolean;
      supports_reasoning: boolean;
      reasoning_efforts: string[];
      input_modalities: string[];
      input_price: number;
      output_price: number;
      cached_input_price: number;
    }>,
  ) => request<Model>("PATCH", `/api/admin/models/${id}`, patch),
  deleteModel: (id: number) => request<void>("DELETE", `/api/admin/models/${id}`),

  keys: () => request<{ keys: ApiKey[] }>("GET", "/api/admin/keys").then((r) => r.keys),
  issueKey: (k: { user_id: number; name: string; expires_at?: string }) =>
    request<{ key: string; api_key: ApiKey }>("POST", "/api/admin/keys", k),
  revokeKey: (id: number) => request<void>("DELETE", `/api/admin/keys/${id}`),
  adminTokens: (query = "") => request<{ tokens: TokenView[] }>(`GET`, `/api/admin/tokens${query}`).then((r) => r.tokens),
  issueToken: (input: TokenInput) => request<{ token: string; info: TokenView }>("POST", "/api/admin/tokens", input),
  revokeTokens: (input: { ids?: string[]; user_id?: number; client_name?: string; department?: string }) =>
    request<{ revoked: number }>("POST", "/api/admin/tokens/revoke", input),

  authMethods: () => request<{ ldap: boolean; oidc: { name: string } | null; oidc_secondary?: { name: string; provider: "feishu" | "dingtalk" } | null; saml?: { name: string } | null; demo: DemoSite | null; init_admin?: boolean }>("GET", "/api/auth/methods", undefined, { silent401: true }),
  dingTalkChatStatus: () => request<{ available: boolean; enabled: boolean; bound: boolean; online: boolean }>("GET", "/api/me/dingtalk-chat"),
  oidc: (slot: OidcSlot = "primary") => request<OidcView>("GET", `/api/admin/auth/oidc?slot=${slot}`),
  saveOidc: (c: OidcInput, slot: OidcSlot = "primary") => request<OidcView>("PUT", `/api/admin/auth/oidc?slot=${slot}`, c),
  testOidc: (c: OidcInput, slot: OidcSlot = "primary") => request<OidcTestResult>("POST", `/api/admin/auth/oidc/test?slot=${slot}`, c),
  saml: () => request<SamlView>("GET", "/api/admin/auth/saml"),
  saveSaml: (c: SamlConfig) => request<SamlView>("PUT", "/api/admin/auth/saml", c),
  scimTokens: () => request<{ tokens: ScimTokenView[] }>("GET", "/api/admin/scim/tokens").then((r) => r.tokens),
  createScimToken: (name: string) => request<{ token: string; info: ScimTokenView }>("POST", "/api/admin/scim/tokens", { name }),
  revokeScimToken: (id: number) => request<void>("DELETE", `/api/admin/scim/tokens/${id}`),
  dingTalkSyncStatus: () => request<{ last: DingTalkSyncResult | null }>("GET", "/api/admin/auth/dingtalk/sync"),
  syncDingTalk: () => request<DingTalkSyncResult>("POST", "/api/admin/auth/dingtalk/sync"),
  myIdentities: () => request<{ identities: IdentityBinding[] }>("GET", "/api/me/identities"),
  unlinkIdentity: (provider: string) => request<{ ok: boolean }>("DELETE", `/api/me/identities/${encodeURIComponent(provider)}`),
  feishuSyncStatus: () => request<{ last: FeishuSyncResult | null }>("GET", "/api/admin/auth/feishu/sync"),
  syncFeishu: () => request<FeishuSyncResult>("POST", "/api/admin/auth/feishu/sync"),
  feishuWorkspaceURL: (next: string) => request<{ url: string; next: string }>("GET", `/api/admin/auth/feishu/workspace-url?next=${encodeURIComponent(next)}`),
  monthlyReport: (month: string) =>
    request<MonthlyReport>("GET", `/api/admin/report/monthly?month=${encodeURIComponent(month)}&tz=${-new Date().getTimezoneOffset()}`),
  saveReportParams: (p: ReportParams) => request<ReportParams>("PUT", "/api/admin/report/params", p),
  ldap: () => request<LdapView>("GET", "/api/admin/auth/ldap"),
  saveLdap: (c: LdapInput) => request<LdapView>("PUT", "/api/admin/auth/ldap", c),
  testLdap: (c: LdapInput & { testUsername?: string; testPassword?: string }) =>
    request<LdapTestResult>("POST", "/api/admin/auth/ldap/test", c),
  syncLdap: () => request<LdapSyncResult>("POST", "/api/admin/auth/ldap/sync"),

  /** tz 为本地时区相对 UTC 的分钟数（东八区 480），按本地日期分天。 */
  stats: (days: number, groupBy?: "token") => request<Stats>("GET", `/api/admin/stats?days=${days}&tz=${-new Date().getTimezoneOffset()}${groupBy ? `&group_by=${groupBy}` : ""}`),
  myOverview: () => request<MyOverview>("GET", "/api/me/overview"),
  audit: (q: AuditQuery = {}) => {
    const params = new URLSearchParams();
    for (const [k, v] of Object.entries(q)) if (v !== undefined && v !== "") params.set(k, String(v));
    return request<{ logs: AuditLog[] }>("GET", `/api/admin/audit?${params}`).then((r) => r.logs);
  },

  knowledge: () => request<{ items: KBase[]; can_manage: boolean; formats: string[]; qa: KBQASettings }>("GET", "/api/kb"),
  createKB: (b: { slug: string; title: string; description: string; scope?: Scope; maintainers?: KBMaintainers }) => request<KBase>("POST", "/api/kb", b),
  kb: (id: number) => request<{ kb: KBase; docs: KDoc[]; used_by?: UsedByApp[] }>("GET", `/api/kb/${id}`),
  patchKB: (id: number, p: Partial<{ title: string; description: string; scope: Scope; maintainers: KBMaintainers; updated_at: string }>) => request<KBase>("PATCH", `/api/kb/${id}`, p),
  deleteKB: (id: number) => request<void>("DELETE", `/api/kb/${id}`),
  saveKBSettings: (s: KBQASettings) => request<KBQASettings>("PUT", "/api/kb/settings", s),
  /** asNew：同名时另存为新文档的文件名；其它同名文件更新成新版本 */
  uploadKBDocs: (id: number, files: File[], folder: string, opts: { asNew?: string[]; header?: string } = {}) => {
    const form = new FormData();
    form.set("folder", folder);
    if (opts.header) form.set("header", opts.header);
    for (const n of opts.asNew ?? []) form.append("new", n);
    for (const f of files) form.append("file", f, f.name);
    return request<{ results: KBUploadResult[] }>("POST", `/api/kb/${id}/docs`, undefined, { raw: { body: form } });
  },
  kbGaps: (id: number) =>
    request<{ gaps: KBGap[]; popular: { doc: number; title: string; reads: number; users: number }[]; days: number }>("GET", `/api/kb/${id}/gaps`),
  ignoreKBGap: (id: number, key: string) => request<void>("POST", `/api/kb/${id}/gaps/ignore`, { key }),
  checkKBUpload: (id: number, folder: string, files: string[]) =>
    request<{ items: { file: string; doc: KDoc }[] }>("POST", `/api/kb/${id}/docs/check`, { folder, files }),
  reconvertKBDoc: (id: number, header: "" | "first" | "none") => request<KDoc>("POST", `/api/kb-docs/${id}/reconvert`, { header }),
  createKBDoc: (id: number, title: string, markdown: string, folder: string) => {
    const form = new FormData();
    form.set("folder", folder);
    form.set("title", title);
    form.set("markdown", markdown);
    return request<{ results: KBUploadResult[] }>("POST", `/api/kb/${id}/docs`, undefined, { raw: { body: form } });
  },
  kbDoc: (id: number, version?: number) => request<KDocDetail>("GET", `/api/kb-docs/${id}${version ? `?version=${version}` : ""}`),
  patchKBDoc: (id: number, p: Partial<{ title: string; folder: string; markdown: string; note: string }>) => request<KDoc>("PATCH", `/api/kb-docs/${id}`, p),
  replaceKBDoc: (id: number, file: File) => {
    const form = new FormData();
    form.set("file", file, file.name);
    return request<KDoc>("POST", `/api/kb-docs/${id}/file`, undefined, { raw: { body: form } });
  },
  deleteKBDoc: (id: number) => request<void>("DELETE", `/api/kb-docs/${id}`),
  kbOriginalURL: (id: number) => `/api/kb-docs/${id}/original`,
  searchKB: (q: { query: string; mode?: string; kb_ids?: number[]; folder?: string }) => request<KBSearchResult>("POST", "/api/kb/search", q),
  kbQueries: (q: { kb?: number; all?: boolean; tool?: string } = {}) => {
    const params = new URLSearchParams();
    if (q.kb) params.set("kb", String(q.kb));
    if (q.all) params.set("all", "1");
    if (q.tool) params.set("tool", q.tool);
    return request<{ items: KBQuery[] }>("GET", `/api/kb/queries?${params}`).then((r) => r.items);
  },

  hub: () => request<{ assets: HubAsset[]; plugin_policies: Record<string, PluginPolicy> }>("GET", "/api/hub"),
  hubAsset: (id: number) => request<AssetDetail>("GET", `/api/hub/${id}`),
  appTables: (slug: string) => request<{ tables: AppTableInfo[]; admin: boolean; row_limit: number }>("GET", `/api/apps/${encodeURIComponent(slug)}/data`),
  appRows: (slug: string, table: string, params: { q?: string; limit?: number; offset?: number } = {}) => {
    const q = new URLSearchParams();
    if (params.q) q.set("q", params.q);
    if (params.limit) q.set("limit", String(params.limit));
    if (params.offset) q.set("offset", String(params.offset));
    return request<{ total: number; items: AppRow[] }>("GET", `/api/apps/${encodeURIComponent(slug)}/data/${encodeURIComponent(table)}?${q}`);
  },
  appInsertRow: (slug: string, table: string, row: Record<string, unknown>) =>
    request<{ items: AppRow[] }>("POST", `/api/apps/${encodeURIComponent(slug)}/data/${encodeURIComponent(table)}`, { row }),
  appUpdateRow: (slug: string, table: string, id: number, row: Record<string, unknown>) =>
    request<{ item: AppRow }>("PATCH", `/api/apps/${encodeURIComponent(slug)}/data/${encodeURIComponent(table)}/${id}`, { row }),
  appDeleteRow: (slug: string, table: string, id: number) =>
    request<void>("DELETE", `/api/apps/${encodeURIComponent(slug)}/data/${encodeURIComponent(table)}/${id}`),
  dataOverview: () => request<DataOverview>("GET", "/api/admin/data"),
  dataUpload: (f: { file: File; name: string; title: string; description?: string; mode: "create" | "replace" | "append" }) => {
    const form = new FormData();
    form.set("file", f.file);
    form.set("name", f.name);
    form.set("title", f.title);
    form.set("description", f.description ?? "");
    form.set("mode", f.mode);
    return request<{ table: DataTable; added: number }>("POST", "/api/admin/data/tables", undefined, { raw: { body: form } });
  },
  dataTablePreview: (name: string) => request<{ table: DataTable; preview: DataResult }>("GET", `/api/admin/data/tables/${encodeURIComponent(name)}`),
  dataTableDelete: (name: string) => request<void>("DELETE", `/api/admin/data/tables/${encodeURIComponent(name)}`),
  dataRun: (sql: string, values: Record<string, unknown>, params: DataParam[]) =>
    request<{ result: DataResult; params: DataParam[] }>("POST", "/api/admin/data/run", { sql, values, params }),
  dataSetSave: (d: { slug: string; title: string; description: string; sql: string; params: DataParam[]; scope: Scope; updated_at?: string }, update: boolean) =>
    update
      ? request<DataSet>("PUT", `/api/admin/data/datasets/${encodeURIComponent(d.slug)}`, d)
      : request<DataSet>("POST", "/api/admin/data/datasets", d),
  dataSetDelete: (slug: string) => request<void>("DELETE", `/api/admin/data/datasets/${encodeURIComponent(slug)}`),
  myDataSets: () => request<{ items: { slug: string; title: string; description: string; params: DataParam[] }[] }>("GET", "/api/data/datasets"),
  webApp: (slug: string) => request<WebApp>("GET", `/api/me/apps/${encodeURIComponent(slug)}/web`),
  webAppSource: (slug: string, pane: string, widget: number) =>
    request<{ value?: unknown; forbidden?: boolean; error?: string }>("POST", `/api/me/apps/${encodeURIComponent(slug)}/source`, { pane, widget }),
  appExportUrl: (slug: string, table: string) => `/api/apps/${encodeURIComponent(slug)}/data/${encodeURIComponent(table)}/export`,
  createAsset: (a: AssetCreate) =>
    request<{ asset: HubAsset; status: PluginStatus; tools?: number; sync_error?: string }>("POST", "/api/hub", a),
  newAssetVersion: (id: number, spec: AssetSpec, secret?: string) =>
    request<{ version: number; status: PluginStatus; tools?: number; sync_error?: string }>("POST", `/api/hub/${id}/versions`, {
      spec,
      ...(secret !== undefined ? { secret } : {}),
    }),
  patchAsset: (id: number, p: Partial<{ category: string; category_id: number; featured: boolean; scope: Scope; delivery: Delivery; status: "active" | "unpublished"; note: string; updated_at: string }>) =>
    request<HubAsset>("PATCH", `/api/hub/${id}`, p),
  /** 解析技能包（.zip，含 SKILL.md），返回编辑器用的草稿；不写库 */
  parseSkillPackage: (filename: string, data: string) =>
    request<{ slug: string; spec: AssetSpec; included: string[]; skipped: { path: string; reason: "binary" | "too_large" | "over_limit" | "unsafe_path" }[] }>("POST", "/api/hub/skill-package", { filename, data }),
  categories: () => request<{ categories: Category[] }>("GET", "/api/admin/hub/categories").then((r) => r.categories),
  createCategory: (c: { group: CategoryGroup; name: string; sort?: number; scope?: Scope }) => request<Category>("POST", "/api/admin/hub/categories", c),
  patchCategory: (id: number, c: Partial<{ name: string; sort: number; scope: Scope }>) => request<Category>("PATCH", `/api/admin/hub/categories/${id}`, c),
  deleteCategory: (id: number) => request<void>("DELETE", `/api/admin/hub/categories/${id}`),
  blocks: () => request<{ blocks: AssetBlock[] }>("GET", "/api/admin/hub/blocks").then((r) => r.blocks),
  createBlock: (b: { scope: Scope; asset_ids: number[]; note: string }) => request<AssetBlock>("POST", "/api/admin/hub/blocks", b),
  putBlock: (id: number, b: { scope: Scope; asset_ids: number[]; note: string }) => request<AssetBlock>("PUT", `/api/admin/hub/blocks/${id}`, b),
  deleteBlock: (id: number) => request<void>("DELETE", `/api/admin/hub/blocks/${id}`),
  effective: (user: number) =>
    request<{ user: { id: number; username: string; display_name: string; department: string }; items: EffectiveItem[] }>("GET", `/api/admin/hub/effective?user=${user}`),
  deleteAsset: (id: number) => request<void>("DELETE", `/api/hub/${id}`),
  workbenchPreview: (app: string, source: unknown) =>
    request<{ value?: unknown; forbidden?: boolean; error?: string; note?: string }>("POST", "/api/me/workbench-preview", { app, source }),
  appDraft: (from: "knowledge" | "connection", slug: string) =>
    request<{ slug: string; spec: AssetSpec; notes: string[] }>("POST", "/api/me/app-drafts", { from, slug }),
  appFileUrl: (id: number, docs: boolean) => `/api/hub/${id}/export${docs ? "?docs=1" : ""}`,
  importApp: (file: unknown, slug?: string) => request<ImportReport>("POST", "/api/hub/import", { file, ...(slug ? { slug } : {}) }),
  accessTarget: (kind: string, slug: string, app?: string) =>
    request<AccessTarget>("GET", `/api/me/access-target?${new URLSearchParams({ kind, slug, ...(app ? { app } : {}) })}`),
  myAccessRequests: () => request<{ mine: AccessRequest[]; to_review: AccessRequest[] }>("GET", "/api/me/access-requests"),
  requestAccess: (r: { kind: string; slug: string; app?: string; reason?: string }) =>
    request<{ id: number; status: string; already_pending: boolean; title: string }>("POST", "/api/me/access-requests", r),
  resolveAccess: (id: number, decision: "approve" | "reject", note = "") =>
    request<{ status: string }>("POST", `/api/me/access-requests/${id}`, { decision, note }),
  subscribe: (id: number) => request<void>("POST", `/api/hub/${id}/subscription`),
  unsubscribe: (id: number) => request<void>("DELETE", `/api/hub/${id}/subscription`),
  hubReviewQueue: () => request<{ items: AssetReviewItem[] }>("GET", "/api/admin/hub/review").then((r) => r.items),
  hubReview: () => request<{ items: AssetReviewItem[]; scopes: ScopeReviewItem[] }>("GET", "/api/admin/hub/review"),
  /** scope_requested_at 是审核队列里那份申请的快照标识，原样带回；不传/传旧值都会被服务端拒绝，提示刷新。 */
  reviewScope: (r: { asset_id: number; scope_requested_at: string; action: "approve" | "reject"; note?: string }) => request<void>("POST", "/api/admin/hub/scope-review", { note: "", ...r }),
  reviewAsset: (r: { asset_id: number; version: number; action: "approve" | "reject"; note?: string }) =>
    request<void>("POST", "/api/admin/hub/review", { note: "", ...r }),
  setPluginPolicy: (name: string, p: { scope: Scope; delivery: Delivery; updated_at?: string }) =>
    request<PluginPolicy>("PUT", `/api/admin/plugin-policies/${encName(name)}`, p),
  sharedCredentials: (id: number) => request<SharedCredentialsResp>("GET", `/api/admin/connections/${id}/shared-credentials`),
  saveSharedCredential: (id: number, name: string, secret: string) =>
    request<NamedSharedCredential>("PUT", `/api/admin/connections/${id}/shared-credentials/${encodeURIComponent(name)}`, { secret }),
  deleteSharedCredential: (id: number, name: string) => request<void>("DELETE", `/api/admin/connections/${id}/shared-credentials/${encodeURIComponent(name)}`),
  testConnection: (spec: AssetSpec, secret?: string, id?: number, slug?: string) =>
    request<ConnTestResult>("POST", "/api/admin/connections/test", { spec, ...(secret !== undefined ? { secret } : {}), ...(id ? { id } : {}), ...(slug ? { slug } : {}) }),
  connectorModels: () => request<{ models: { name: string; title: string }[] }>("GET", "/api/admin/connections/draft"),
  draftConnector: (b: { model: string; request: string; docs: string; spec?: AssetSpec }) =>
    request<{ ok: boolean; error?: string; spec?: AssetSpec; setup?: string; notes?: string; tests?: number }>("POST", "/api/admin/connections/draft", b),
  tryConnector: (b: { id?: number; spec: AssetSpec; secrets: Record<string, string>; tool: string; args: unknown }) =>
    request<{ ok: boolean; error?: string; result?: string; latency_ms: number }>("POST", "/api/admin/connections/try", b),
  checkExtension: (pkg: ExtPackage) => request<ExtPlan>("POST", "/api/admin/extensions/check", pkg),
  installExtension: (pkg: ExtPackage, r: ExtInstallReq) =>
    request<{ asset: { id: number; slug: string }; identity: string; tools?: number; sync_error?: string; upgraded_from?: string }>("POST", "/api/admin/extensions/install", { ...pkg, ...r }),
  /** 企业目录（docs/plugin-signing.md §8）：登记来源 + 对单条显式安装 / 升级。 */
  directory: () => request<DirectoryListResp>("GET", "/api/admin/directory"),
  checkDirectory: (document: string) => request<DirectoryPlan>("POST", "/api/admin/directory/check", { document }),
  applyDirectory: (document: string, confirm = false) => request<DirectoryApplyResp>("POST", "/api/admin/directory/apply", { document, confirm }),
  /** 只出计划：扩展会下载并核对包，插件不启动同步。 */
  directoryEntryPlan: (id: number, action: "install" | "upgrade", req: DirectoryInstallReq = {}) =>
    request<DirectoryInstallPlan>("POST", `/api/admin/directory/entries/${id}/${action}`, { ...req, plan_only: true }),
  directoryEntryInstall: (id: number, action: "install" | "upgrade", req: DirectoryInstallReq = {}) =>
    request<DirectoryInstallPlan>("POST", `/api/admin/directory/entries/${id}/${action}`, req),
  /** 扩展签名的信任根：列表含换下 / 撤销的历史；私钥不入库，这里只收公钥 PEM。 */
  signingKeys: () => request<SigningKeysResp>("GET", "/api/admin/signing-keys"),
  addSigningKey: (input: { public_key: string; note?: string; purpose?: string }) => request<SigningKey>("POST", "/api/admin/signing-keys", input),
  retireSigningKey: (keyID: string) => request<SigningKey>("POST", `/api/admin/signing-keys/${encodeURIComponent(keyID)}/retire`),
  revokeSigningKey: (keyID: string) => request<SigningKey>("POST", `/api/admin/signing-keys/${encodeURIComponent(keyID)}/revoke`),
  syncConnection: (id: number) => request<{ ok: boolean; tools?: number; error?: string }>("POST", `/api/admin/connections/${id}/sync`),
  setConnectionTool: (id: number, name: string, p: { enabled: boolean; roles: number[] }) =>
    request<void>("PATCH", `/api/admin/connections/${id}/tools/${encodeURIComponent(name)}`, p),
  setMyCredential: (id: number, secret: string) => request<void>("PUT", `/api/me/connections/${id}/credential`, { secret }),
  deleteMyCredential: (id: number) => request<void>("DELETE", `/api/me/connections/${id}/credential`),
  connCredentials: (id: number) => request<{ holders: CredentialHolder[] }>("GET", `/api/admin/connections/${id}/credentials`).then((r) => r.holders),
  revokeConnCredential: (id: number, userId: number) => request<void>("DELETE", `/api/admin/connections/${id}/credentials/${userId}`),
  eeJwtInfo: () => request<EeJwtInfo>("GET", "/api/admin/ee-jwt"),
  rotateEeJwt: () => request<EeJwtInfo>("POST", "/api/admin/ee-jwt/rotate"),
  connectInfo: () => request<ConnectInfo>("GET", "/api/connect"),
  adminConnect: () => request<{ state: ConnectState; package?: string; stale?: boolean; patch?: string }>("GET", "/api/admin/connect"),
  publishConnect: (force = false) => request<ConnectState>("POST", "/api/admin/connect/publish", { force }),
  setupStatus: () => request<SetupStatus>("GET", "/api/admin/setup-status"),
  demoStatus: () => request<DemoStatus>("GET", "/api/admin/demo"),
  importDemo: (scenario?: string) => request<DemoImport>("POST", "/api/admin/demo" + (scenario ? `?scenario=${encodeURIComponent(scenario)}` : "")),
  clearDemo: () => request<{ assets: number; kbases: number; users: number }>("DELETE", "/api/admin/demo"),
  welcome: () => request<{ show: boolean; dismissed: boolean; connected: boolean }>("GET", "/api/me/welcome"),
  putWelcome: (dismissed: boolean) => request<{ dismissed: boolean }>("PUT", "/api/me/welcome", { dismissed }),
  getStarted: (admin: boolean) => request<GetStarted>("POST", "/api/me/get-started", { admin }),
  getStartedStatus: (code: string) => request<GetStartedStatus>("GET", `/api/me/get-started/${encodeURIComponent(code)}`),
  dshReleases: () => request<{ enabled: boolean; push_mode?: DshPushMode; push_note?: string; releases: DshRelease[] }>("GET", "/api/dsh/releases"),
  adminDshReleases: () => request<{ releases: DshRelease[] }>("GET", "/api/admin/dsh-releases").then((r) => r.releases),
  checkDshReleases: () => request<{ ok: boolean }>("POST", "/api/admin/dsh-releases/check"),
  mirrorDshRelease: (id: number) => request<{ ok: boolean }>("POST", `/api/admin/dsh-releases/${id}/mirror`),
  recommendDshRelease: (id: number) => request<{ ok: boolean }>("POST", `/api/admin/dsh-releases/${id}/recommend`),
  deleteDshRelease: (id: number) => request<void>("DELETE", `/api/admin/dsh-releases/${id}`),
  updateDshReleasePush: (body: { push_mode: DshPushMode; push_note: string }) => request<{ ok: boolean; push_mode: DshPushMode; push_note: string }>("PUT", "/api/admin/dsh-releases/push", body),
  adminDshReleaseClients: () => request<DshFleetResponse>("GET", "/api/admin/dsh-releases/clients"),
  dshClients: () => request<{ clients: DshClient[] }>("GET", "/api/me/dsh-clients").then((r) => r.clients),
  uploadBrandLogo: (file: File) => {
    const form = new FormData();
    form.append("file", file);
    return request<{ logo_rev: string }>("PUT", "/api/admin/brand/logo", undefined, { raw: { body: form } });
  },

  /** 系统设置：未登录时返回 401（静默），调用方保留默认值。 */
  settings: () => request<Settings>("GET", "/api/settings", undefined, { silent401: true }),
  saveSettings: (s: Partial<Settings>) => request<Settings>("PUT", "/api/admin/settings", s),
  adminEmbedSettings: () => request<AdminEmbedSettings>("GET", "/api/admin/embed-settings"),
  /** 嵌入运行概览：按浏览器本地时区算「今天」，只返回聚合数量。 */
  adminEmbedStats: () => request<AdminEmbedStats>("GET", `/api/admin/embed/stats?tz=${-new Date().getTimezoneOffset()}`),
  embedLogout: () => request<void>("POST", "/api/auth/embed/logout", {}),

  catalog: () => request<{ plugins: CatalogPlugin[] }>("GET", "/api/catalog").then((r) => r.plugins),
  catalogDetail: (name: string) => request<PackageDetail>("GET", `/api/catalog/${encName(name)}`),
  myPackages: () => request<{ packages: MyPackage[] }>("GET", "/api/me/packages").then((r) => r.packages),
  /** 发布前预检：请求体就是 npm pack 生成的 .tgz，只检查不发布。 */
  checkPackage: (file: Blob) =>
    request<PackageCheck>("POST", "/api/me/packages/check", undefined, {
      raw: { body: file, type: "application/octet-stream" },
    }),
  /** 网页发布：请求体就是 npm pack 生成的 .tgz。 */
  uploadPackage: (file: Blob, tag?: string) =>
    request<{ name: string; version: string; status: PluginStatus; created: boolean }>(
      "POST",
      `/api/me/packages${tag ? `?tag=${encodeURIComponent(tag)}` : ""}`,
      undefined,
      { raw: { body: file, type: "application/octet-stream" } },
    ),
  requestImport: (r: { name: string; version?: string; reason: string }) => request<SyncJob>("POST", "/api/me/import-requests", r),

  myNpmTokens: () => request<{ tokens: NpmToken[] }>("GET", "/api/me/npm-tokens").then((r) => r.tokens),
  createNpmToken: (t: { name: string; access: "read" | "publish" }) =>
    request<{ token: string; info: NpmToken }>("POST", "/api/me/npm-tokens", t),
  revokeMyNpmToken: (id: number) => request<void>("DELETE", `/api/me/npm-tokens/${id}`),
  allNpmTokens: () => request<{ tokens: NpmToken[] }>("GET", "/api/admin/npm-tokens").then((r) => r.tokens),
  revokeNpmToken: (id: number) => request<void>("DELETE", `/api/admin/npm-tokens/${id}`),

  adminPackages: () => request<{ plugins: CatalogPlugin[] }>("GET", "/api/admin/packages").then((r) => r.plugins),
  pluginInstalls: (q: { days?: number; department?: string; name?: string } = {}) => {
    const p = new URLSearchParams();
    if (q.days) p.set("days", String(q.days));
    if (q.department) p.set("department", q.department);
    if (q.name) p.set("name", q.name);
    const qs = p.toString();
    return request<PluginInstallStats>("GET", `/api/admin/plugin-installs${qs ? `?${qs}` : ""}`);
  },
  adminPackage: (name: string) => request<PackageDetail>("GET", `/api/admin/packages/${encName(name)}`),
  patchPackage: (name: string, p: Partial<{ title: string; description: string; category: string; kind: string; icon: string; featured: boolean }>) =>
    request<PackageDetail>("PATCH", `/api/admin/packages/${encName(name)}`, p),
  reviewQueue: () => request<{ items: ReviewItem[] }>("GET", "/api/admin/review").then((r) => r.items),
  review: (r: { name: string; version?: string; action: ReviewAction; note?: string }) =>
    request<{ changed: number }>("POST", "/api/admin/review", { version: "", note: "", ...r }),
  tarballUrl: (name: string, version: string) => `/api/admin/tarball?name=${encName(name)}&version=${encodeURIComponent(version)}`,

  registryOverview: () => request<RegistryOverview>("GET", "/api/admin/registry"),
  packageSources: () => request<PackageSource[]>("GET", "/api/admin/registry/sources"),
  createPackageSource: (source: PackageSource) => request<PackageSource>("POST", "/api/admin/registry/sources", source),
  updatePackageSource: (source: PackageSource, upstream_url: string) =>
    request<PackageSource>("PATCH", `/api/admin/registry/sources/${source.protocol}/${encodeURIComponent(source.name)}`, { upstream_url }),
  packageArtifacts: (source: PackageSource, after: string) =>
    request<{ items: PackageArtifact[]; next: string }>(
      "GET", `/api/admin/registry/sources/${source.protocol}/${encodeURIComponent(source.name)}/artifacts?after=${encodeURIComponent(after)}`,
    ),
  checkRegistry: () =>
    request<{ ok: boolean; latency_ms?: number; status?: number; message?: string; upstream?: string }>("POST", "/api/admin/registry/check"),

  upstreamFeed: (refresh = false) =>
    request<{ plugins: FeedPlugin[]; sources?: FeedSourceResult[]; fetched_at?: string; error?: string; disabled?: boolean }>(
      "GET",
      `/api/admin/upstream/feed${refresh ? "?refresh=1" : ""}`,
    ),
  syncUpstream: (names: string[], publish: boolean) => request<SyncJob>("POST", "/api/admin/upstream/sync", { names, publish }),
  jobs: () => request<{ jobs: SyncJob[] }>("GET", "/api/admin/upstream/jobs").then((r) => r.jobs),
  job: (id: number) => request<SyncJob>("GET", `/api/admin/upstream/jobs/${id}`),
  checkUpdates: () => request<{ job: SyncJob | null }>("POST", "/api/admin/upstream/check-updates").then((r) => r.job),
  exportUrl: (since?: string) => `/api/admin/upstream/export${since ? `?since=${encodeURIComponent(since)}` : ""}`,
  importBundle: (file: Blob) =>
    request<{ result?: ImportResult; error?: string; job: SyncJob }>("POST", "/api/admin/upstream/import", undefined, {
      raw: { body: file, type: "application/x-tar" },
    }),
};

// 统一格式化层在 lib/format.ts（按界面语言）；这里保留同名导出，历史 import 路径不用改。
export { formatBytes } from "./format";

export function keyState(k: ApiKey): "active" | "revoked" | "expired" {
  if (k.revoked_at) return "revoked";
  if (k.expires_at && new Date(k.expires_at) <= new Date()) return "expired";
  return "active";
}

/** token 数：K/M 仍是业务口径（单位符号不随语言变），数字分组/小数点跟界面语言。 */
export function formatTokens(n: number) {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(n % 1_000_000 === 0 ? 0 : 1)}M`;
  if (n >= 10_000) return `${(n / 1000).toFixed(0)}K`;
  return formatNumber(n);
}

/** 日期 + 时间，按界面语言渲染；null/非法值给 "—"。 */
export function formatTime(iso: string | null) {
  if (!iso) return "—";
  return formatDateTime(iso);
}

/**
 * 门户上「下载 DSH x.y.z」和插件详情里「企业推荐版本」用的那一个推荐版本。
 * 推荐是每个平台（mac-arm64 / mac-x64 / win-x64）各一个，各平台的版本号可能不同：
 * 优先取访问者自己系统的平台，认不出系统时取发布最晚的那个，不再随便取列表里第一个。
 */
export function recommendedDshRelease(releases: DshRelease[] | undefined): DshRelease | undefined {
  const recommended = (releases ?? []).filter((r) => r.recommended);
  const ua = typeof navigator === "undefined" ? "" : navigator.userAgent;
  const prefix = /Mac/i.test(ua) ? "mac-" : /Win/i.test(ua) ? "win-" : "";
  const own = prefix ? recommended.filter((r) => r.target.startsWith(prefix)) : [];
  return (own.length ? own : recommended).reduce<DshRelease | undefined>(
    (best, r) => (!best || Date.parse(r.released_at) > Date.parse(best.released_at) ? r : best),
    undefined,
  );
}

// 插件装机统计（#379）：员工 DSH 上报的已装插件汇总
export type PluginInstallSourceKind = "official" | "registry" | "git" | "path" | "url" | "other";

export interface PluginInstallSummary {
  name: string;
  /** 企业插件源里有已上架版本 */
  managed: boolean;
  official: boolean;
  latest_version: string;
  delivery: string;
  devices: number;
  users: number;
  enabled_devices: number;
  outdated_devices: number;
  source_kinds: Partial<Record<PluginInstallSourceKind, number>>;
  versions: { version: string; devices: number }[];
}

export interface PluginInstallRow {
  name: string;
  version: string;
  enabled: boolean;
  official: boolean;
  source_kind: PluginInstallSourceKind;
  user_id: number;
  username: string;
  department: string;
  client_name: string;
  last_host: string;
  reported_at: string;
  outdated: boolean;
}

export interface PluginInstallStats {
  days: number;
  summary: { devices: number; users: number; plugins: number; unmanaged_plugins: number };
  plugins: PluginInstallSummary[];
  installs?: PluginInstallRow[];
}
