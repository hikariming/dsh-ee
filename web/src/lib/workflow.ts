/** 工作流：接口、流程格式（docs/workflow-engine.md §2）和画布用到的图操作。 */
import i18n from "../i18n";
import { ApiError, request, type Scope } from "./api";

export type Json = null | boolean | number | string | Json[] | { [k: string]: Json };
export type Config = Record<string, any>;

export interface WfNode {
  id: string;
  type: string;
  config?: Config;
  retry?: number;
  timeout_seconds?: number;
  on_crash?: string;
  on_error?: string;
  default_output?: Json;
}
export interface WfEdge {
  from: string;
  to: string;
  when?: string;
}
export interface Graph {
  nodes: WfNode[];
  edges: WfEdge[];
}
export interface Spec extends Graph {
  version: number;
}
export type Layout = Record<string, { x?: number; y?: number; title?: string }>;

export interface WfField {
  name: string;
  label?: string;
  type: string;
  required?: boolean;
  hint?: string;
  options?: string[];
  default?: Json;
  max_length?: number;
}
export interface WfFile {
  file_id: number;
  /** 公开网页里用这个随机标识，不给内部编号 */
  key?: string;
  name: string;
  mime: string;
  size: number;
}
export interface Problem {
  node?: string;
  field: string;
  message: string;
}

export interface Workflow {
  id: number;
  owner_id: number;
  owner_name: string;
  mode: "workflow" | "chat";
  name: string;
  description: string;
  draft?: Spec;
  layout?: Layout;
  revision: number;
  published_version: number;
  scope: Scope;
  shared_version: number;
  pending_scope?: Scope;
  pending_version?: number;
  share_note?: string;
  updated_at: string;
  can_edit: boolean;
  /** 只有所有者能发布、管密钥和触发器、对外开放、转让和删除 */
  is_owner: boolean;
  /** 所有者想把它转给我 */
  offered?: boolean;
  /** 上次发布之后改过草稿的协作者 */
  draft_editor?: string;
  suspended: boolean;
  suspend_note?: string;
  run_version: number;
  fields?: WfField[];
  opening?: string;
  suggestions?: string[];
  /** 回答后生成推荐问题 */
  follow_up?: boolean;
  problems?: Problem[];
}
export interface WfVersion {
  version: number;
  spec?: Spec;
  layout?: Layout;
  note: string;
  created_at: string;
}
export interface RunSummary {
  id: number;
  workflow_id: number;
  version: number;
  source: string;
  status: string;
  error: string;
  created_at: string;
  finished_at?: string;
}
export interface Run extends RunSummary {
  spec?: Spec;
  inputs: Record<string, Json>;
  outputs: Record<string, Json> | null;
}
export interface Prompt {
  kind: "form" | "confirm";
  title: string;
  body?: string;
  fields?: WfField[];
  actions: { id: string; label: string }[];
  args?: Json;
}
export interface RunNode {
  node_id: string;
  status: string;
  attempt: number;
  input: Json;
  output: Json;
  error: string;
  wait?: Prompt;
  resume?: { action: string; values?: Record<string, Json>; by?: string };
  wait_until?: string;
  started_at?: string;
  finished_at?: string;
}
export interface RunDetail {
  run: Run;
  nodes: RunNode[];
}
export interface Task {
  run_id: number;
  node_id: string;
  workflow_name: string;
  requester: string;
  prompt: Prompt;
  started_at: string | null;
  until?: string;
}
export interface Trigger {
  id: number;
  kind: "schedule" | "webhook";
  name: string;
  config: { cron?: string; timezone?: string; inputs?: Record<string, Json> };
  enabled: boolean;
  next_run_at: string | null;
  last_run_at: string | null;
  last_run_id: number;
  last_error: string;
}
export interface WfKey {
  id: number;
  name: string;
  hint: string;
  created_at: string;
  last_used_at: string | null;
  expires_at: string | null;
  per_minute: number;
  allow_ips: string[] | null;
}
export interface KeyLimits {
  days: number;
  per_minute: number;
  allow_ips: string[];
}
export interface Member {
  id: number;
  name: string;
  username: string;
}
export interface Members {
  collaborators: Member[] | null;
  pending_owner: Member | null;
}
export interface Transfer {
  id: number;
  name: string;
  owner_name: string;
  published_version: number;
  site_version: number;
  site_access: SiteAccess | "";
  keys: number;
  triggers: number;
  versions: { version: number; use: "published" | "site"; spec: Spec }[] | null;
}
export interface WorkflowSummary {
  id: number;
  name: string;
  mode: string;
  owner_name: string;
  owner_active: boolean;
  pending_owner?: string;
  published_version: number;
  shared_version: number;
  site_access?: SiteAccess;
  keys: number;
  triggers: number;
  runs: number;
  failed: number;
  last_run_at: string | null;
  suspended: boolean;
  suspend_note?: string;
}
export interface Policy {
  creators: Scope;
  public_sites: boolean;
  api_keys: boolean;
  key_max_days: number;
}
export type SiteAccess = "public" | "org" | "scope";
export interface Secret {
  name: string;
  hint: string;
  updated_at: string;
}
export interface Conversation {
  id: string;
  title: string;
  draft: boolean;
  updated_at: string;
}
export interface Message {
  id: string;
  run_id: number;
  query: string;
  files: WfFile[] | null;
  answer: string;
  status: string;
  error: string;
  feedback: string;
}
export interface Catalog {
  models: { name: string; title: string; input: string[] | null }[];
  knowledge_bases: { id: number; title: string }[];
  tools: { connection: string; connection_title: string; tool: string; description: string; read_only: boolean; schema: Json }[];
  workflows: { id: number; name: string; description: string; fields: WfField[] | null; writes: boolean }[];
  runtime: boolean;
  can_run: boolean;
}
/** 网页：现在生效的版本，和等管理员批准的申请。 */
export interface Site {
  workflow_id: number;
  token: string;
  version: number;
  origins: string[] | null;
  daily_limit: number;
  pending_version: number;
  pending_origins: string[] | null;
  pending_limit: number;
  access: SiteAccess;
  scope: Scope;
  pending_access: SiteAccess;
  pending_scope: Scope;
  note: string;
  updated_at: string;
}
export interface PendingSite extends Site {
  name: string;
  owner_name: string;
  mode: string;
  spec: Spec;
  current?: Spec;
}
export interface ReportItem {
  node?: string;
  title?: string;
  type?: string;
  level: "note" | "todo";
  message: string;
  /** 代码改写：导入时由模型处理，处理不了才留给人。 */
  code?: boolean;
}
export interface ImportResult {
  name: string;
  mode: string;
  items: ReportItem[] | null;
  models: string[] | null;
  datasets: string[] | null;
  tools: string[] | null;
  triggers: { kind: string; name: string }[] | null;
  secrets: string[] | null;
  converted: number;
  total: number;
}
export interface ImportOptions {
  models: Record<string, string>;
  datasets: Record<string, number>;
  tools: Record<string, string>;
}
export interface PendingShare extends Workflow {
  spec: Spec;
  current?: Spec;
}

const w = (id: number) => `/api/workflows/${id}`;
const list =
  <K extends string, T>(key: K) =>
  (r: Record<K, T[] | null>) =>
    r[key] ?? [];
const seg = encodeURIComponent;

export const wfApi = {
  list: () => request<{ workflows: Workflow[] | null; can_create: boolean }>("GET", "/api/workflows").then((r) => ({ workflows: r.workflows ?? [], can_create: r.can_create })),
  members: (id: number) => request<Members>("GET", `${w(id)}/members`),
  addMember: (id: number, username: string) => request<void>("POST", `${w(id)}/members`, { username }),
  removeMember: (id: number, user: number) => request<void>("DELETE", `${w(id)}/members/${user}`),
  offer: (id: number, username: string) => request<void>("POST", `${w(id)}/transfer`, { username }),
  cancelOffer: (id: number) => request<void>("DELETE", `${w(id)}/transfer`),
  transfer: (id: number) => request<Transfer>("GET", `${w(id)}/transfer`),
  resolveTransfer: (x: Transfer, accept: boolean) => request<void>("POST", `${w(x.id)}/transfer/resolve`, { accept, published_version: x.published_version, site_version: x.site_version }),
  adminList: (q: string, before: number) => request<{ workflows: WorkflowSummary[] | null; more: boolean; days: number }>("GET", `/api/admin/workflows?${new URLSearchParams({ q, before: String(before) })}`).then((r) => ({ ...r, workflows: r.workflows ?? [] })),
  adminSpec: (id: number) => request<{ version: number; spec: Spec }>("GET", `/api/admin/workflows/${id}/spec`),
  adminOffer: (id: number, username: string) => request<void>("POST", `/api/admin/workflows/${id}/transfer`, { username }),
  suspend: (id: number, suspended: boolean, note: string) => request<void>("POST", `/api/admin/workflows/${id}/suspend`, { suspended, note }),
  policy: () => request<Policy>("GET", "/api/admin/workflow-policy"),
  savePolicy: (p: Policy) => request<void>("PUT", "/api/admin/workflow-policy", p),
  get: (id: number) => request<Workflow>("GET", w(id)),
  create: (b: { name: string; description: string; mode: string; draft?: Spec; layout?: Layout }) => request<Workflow>("POST", "/api/workflows", b),
  save: (id: number, b: { name: string; description: string; draft: Spec; layout: Layout; revision: number }) => request<Workflow>("PUT", w(id), b),
  remove: (id: number) => request<void>("DELETE", w(id)),
  publish: (id: number, revision: number, note: string) => request<{ version: number }>("POST", `${w(id)}/publish`, { revision, note }),
  versions: (id: number) => request<{ versions: WfVersion[] }>("GET", `${w(id)}/versions`).then(list<"versions", WfVersion>("versions")),
  version: (id: number, v: number) => request<WfVersion>("GET", `${w(id)}/versions/${v}`),
  run: (id: number, inputs: Record<string, Json>, draft: boolean) => request<Run>("POST", `${w(id)}/run`, { inputs, draft }),
  debug: (id: number, node: string, mocks: Record<string, Json>) => request<Run>("POST", `${w(id)}/debug`, { node, mocks }),
  runs: (q: { workflow?: number; before?: number; status?: string }) =>
    request<{ runs: RunSummary[] }>("GET", `/api/workflow/runs?${new URLSearchParams({ workflow_id: String(q.workflow ?? 0), before: String(q.before ?? 0), status: q.status ?? "" })}`).then(list<"runs", RunSummary>("runs")),
  detail: (id: number) => request<RunDetail>("GET", `/api/workflow/runs/${id}`).then((d) => ({ ...d, nodes: d.nodes ?? [] })),
  cancel: (id: number) => request<void>("POST", `/api/workflow/runs/${id}/cancel`),
  resolve: (id: number, node: string, action: string, output?: Json) => request<void>("POST", `/api/workflow/runs/${id}/nodes/${seg(node)}/resolve`, { action, ...(output === undefined ? {} : { output }) }),
  respond: (id: number, node: string, action: string, values: Record<string, Json>) => request<void>("POST", `/api/workflow/runs/${id}/nodes/${seg(node)}/respond`, { action, values }),
  tasks: () => request<{ tasks: Task[] }>("GET", "/api/workflow/tasks").then(list<"tasks", Task>("tasks")),
  upload: (f: File) => {
    const body = new FormData();
    body.append("file", f);
    return request<WfFile>("POST", "/api/workflow/files", undefined, { raw: { body } });
  },
  secrets: (id: number) => request<{ secrets: Secret[] }>("GET", `${w(id)}/secrets`).then(list<"secrets", Secret>("secrets")),
  saveSecret: (id: number, name: string, value: string) => request<void>("PUT", `${w(id)}/secrets/${seg(name)}`, { value }),
  deleteSecret: (id: number, name: string) => request<void>("DELETE", `${w(id)}/secrets/${seg(name)}`),
  triggers: (id: number) => request<{ triggers: Trigger[] }>("GET", `${w(id)}/triggers`).then(list<"triggers", Trigger>("triggers")),
  saveTrigger: (id: number, t: Pick<Trigger, "kind" | "name" | "config" | "enabled"> & { id?: number }) =>
    request<{ trigger: Trigger; url?: string }>(t.id ? "PUT" : "POST", `${w(id)}/triggers${t.id ? `/${t.id}` : ""}`, { kind: t.kind, name: t.name, config: t.config, enabled: t.enabled }),
  deleteTrigger: (id: number, t: number) => request<void>("DELETE", `${w(id)}/triggers/${t}`),
  keys: (id: number) => request<{ keys: WfKey[] }>("GET", `${w(id)}/keys`).then(list<"keys", WfKey>("keys")),
  createKey: (id: number, name: string, existing: string, limits: KeyLimits) => request<{ key: WfKey; secret: string }>("POST", `${w(id)}/keys`, { name, existing, ...limits }),
  deleteKey: (id: number, k: number) => request<void>("DELETE", `${w(id)}/keys/${k}`),
  share: (id: number, version: number, scope: Scope) => request<void>("POST", `${w(id)}/share`, { version, scope }),
  unshare: (id: number) => request<void>("DELETE", `${w(id)}/share`),
  shares: () => request<{ shares: PendingShare[] }>("GET", "/api/admin/workflow-shares").then(list<"shares", PendingShare>("shares")),
  resolveShare: (s: PendingShare, approve: boolean, note: string) => request<void>("POST", `/api/admin/workflow-shares/${s.id}`, { version: s.pending_version, scope: s.pending_scope, approve, note }),
  chat: (id: number, b: { conversation_id: string; query: string; inputs: Record<string, Json>; files: number[]; draft: boolean }) => request<{ conversation: Conversation; message: Message }>("POST", `${w(id)}/chat`, b),
  conversations: (id: number) => request<{ conversations: Conversation[] }>("GET", `${w(id)}/conversations`).then(list<"conversations", Conversation>("conversations")),
  messages: (id: number, c: string) => request<{ messages: Message[] }>("GET", `${w(id)}/conversations/${seg(c)}`).then(list<"messages", Message>("messages")),
  deleteConversation: (id: number, c: string) => request<void>("DELETE", `${w(id)}/conversations/${seg(c)}`),
  feedback: (id: number, c: string, m: string, rating: string) => request<void>("POST", `${w(id)}/conversations/${seg(c)}/messages/${seg(m)}/feedback`, { rating }),
  suggested: (id: number, c: string, m: string) => request<{ questions: string[] | null }>("GET", `${w(id)}/conversations/${seg(c)}/messages/${seg(m)}/suggested`).then((r) => r.questions ?? []),
  site: (id: number) => request<{ site: Site | null; url?: string }>("GET", `${w(id)}/site`),
  requestSite: (id: number, b: { version: number; origins: string[]; daily_limit: number; access: SiteAccess; scope: Scope }) => request<{ site: Site | null; url?: string }>("POST", `${w(id)}/site`, b),
  closeSite: (id: number) => request<void>("DELETE", `${w(id)}/site`),
  sites: () => request<{ sites: PendingSite[] }>("GET", "/api/admin/workflow-sites").then(list<"sites", PendingSite>("sites")),
  resolveSite: (s: PendingSite, approve: boolean, note: string) => request<void>("POST", `/api/admin/workflow-sites/${s.workflow_id}`, { pending_version: s.pending_version, updated_at: s.updated_at, approve, note }),
  catalog: () => request<Catalog>("GET", "/api/workflow/catalog"),
  previewDify: (b: { dsl: string; options: ImportOptions; model: string }) => request<{ result: ImportResult }>("POST", "/api/workflow/import", { ...b, name: "", preview: true }),
  importDify,
  assist: (id: number, b: { model: string; instruction: string; draft: Spec; report: ReportItem[]; history: { instruction: string; summary: string }[]; node?: string }) => request<{ draft: Spec; summary: string; changed: boolean }>("POST", `${w(id)}/assist`, b),
};

export interface ImportProgress {
  stage: "rewrite" | "review";
  done: number;
  total: number;
  title?: string;
}

/** 导入要等模型逐段改写和检查，边做边报进度；中途断开就算没导入。 */
async function importDify(b: { dsl: string; name: string; options: ImportOptions; model: string }, on: (p: ImportProgress) => void, signal?: AbortSignal) {
  const broken = () => new ApiError(0, i18n.t("workflow.importBroken"));
  const res = await fetch("/api/workflow/import", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify(b), signal }).catch((e: Error) => {
    throw e.name === "AbortError" ? e : broken();
  });
  if (!res.ok || !res.body) {
    const data = (await res.json().catch(() => null)) as { error?: string } | null;
    throw new ApiError(res.status, data?.error || broken().message);
  }
  try {
    for await (const { event, data } of readEvents(res.body)) {
      if (event === "progress") on(data);
      else if (event === "error") throw new ApiError(500, data.error || broken().message);
      else if (event === "done") return data as { result: ImportResult; workflow: Workflow; webhooks?: Record<string, string> };
    }
  } catch (e) {
    throw e instanceof ApiError || (e as Error).name === "AbortError" ? e : broken();
  }
  throw broken();
}

/** 逐条读服务端推送；要带请求头或用 POST 时，浏览器自带的 EventSource 用不了。 */
export async function* readEvents(body: ReadableStream<Uint8Array>): AsyncGenerator<{ event?: string; data: any }> {
  const reader = body.pipeThrough(new TextDecoderStream() as unknown as ReadableWritablePair<string, Uint8Array>).getReader();
  try {
    for (let rest = ""; ; ) {
      const { done, value } = await reader.read();
      if (done) return;
      const parts = (rest + value).split("\n\n");
      rest = parts.pop()!;
      for (const part of parts) yield { event: /^event: (.*)$/m.exec(part)?.[1], data: JSON.parse(/^data: (.*)$/m.exec(part)?.[1] ?? "null") };
    }
  } finally {
    void reader.cancel().catch(() => {});
  }
}

export interface WatchHandlers {
  node?: (n: { node_id: string; status: string; attempt: number }) => void;
  answer?: (text: string, replace: boolean) => void;
  done: (d: { status: string; error: string; outputs: Json }) => void;
}

/** 对话界面用到的接口：登录后用自己的，公开网页用按访客隔离的那一套。 */
export interface ChatApi {
  chat: (b: { conversation_id: string; query: string; inputs: Record<string, Json>; files: WfFile[]; draft: boolean }) => Promise<{ conversation: Conversation; message: Message }>;
  conversations: () => Promise<Conversation[]>;
  messages: (c: string) => Promise<Message[]>;
  deleteConversation: (c: string) => Promise<void>;
  feedback: (c: string, m: string, rating: string) => Promise<void>;
  suggested: (c: string, m: string) => Promise<string[]>;
  cancel: (run: number) => Promise<void>;
  watch: (run: number, on: WatchHandlers) => () => void;
}

export const ownChat = (id: number): ChatApi => ({
  chat: (b) => wfApi.chat(id, { ...b, files: b.files.map((f) => f.file_id) }),
  conversations: () => wfApi.conversations(id),
  messages: (c) => wfApi.messages(id, c),
  deleteConversation: (c) => wfApi.deleteConversation(id, c),
  feedback: (c, m, rating) => wfApi.feedback(id, c, m, rating),
  suggested: (c, m) => wfApi.suggested(id, c, m),
  cancel: wfApi.cancel,
  watch: watchRun,
});

export interface SiteInfo {
  name: string;
  description: string;
  mode: "workflow" | "chat";
  fields: WfField[] | null;
  opening: string;
  suggestions: string[] | null;
  follow_up: boolean;
}

/** 访客标识：只存在这台浏览器里，用来找回自己的对话。存不了时这次打开内有效。 */
let visitor = "";
function visitorId() {
  if (visitor) return visitor;
  try {
    visitor = localStorage.getItem("dsh-ee:visitor") ?? "";
  } catch {
    // 嵌在别的网站里时，浏览器可能不让存
  }
  if (!/^[A-Za-z0-9_-]{22,64}$/.test(visitor)) {
    visitor = Array.from(crypto.getRandomValues(new Uint8Array(20)), (b) => b.toString(16).padStart(2, "0")).join("");
    try {
      localStorage.setItem("dsh-ee:visitor", visitor);
    } catch {
      // 同上
    }
  }
  return visitor;
}

/** 网页的接口。免登录的网页服务端只看访客标识；要登录的网页按登录的人认。 */
export function siteApi(token: string) {
  const base = `/api/public/workflow/${seg(token)}`;
  const send = async (method: string, path: string, body?: unknown, signal?: AbortSignal) => {
    const form = body instanceof FormData;
    const res = await fetch(base + path, {
      method,
      credentials: "same-origin",
      signal,
      headers: { "X-Visitor": visitorId(), ...(body !== undefined && !form ? { "Content-Type": "application/json" } : {}) },
      body: body === undefined ? undefined : form ? body : JSON.stringify(body),
    }).catch((e: Error) => {
      throw e.name === "AbortError" ? e : new ApiError(0, i18n.t("api.unreachable"));
    });
    if (!res.ok) {
      const data = (await res.json().catch(() => null)) as { error?: string } | null;
      throw new ApiError(res.status, data?.error || i18n.t("api.requestFailed", { status: res.status }));
    }
    return res;
  };
  const json = async <T>(method: string, path: string, body?: unknown) => {
    const res = await send(method, path, body);
    return (res.status === 204 ? undefined : await res.json()) as T;
  };
  const watch = (run: number, on: WatchHandlers) => {
    const stop = new AbortController();
    void (async () => {
      for (let wait = 1000; !stop.signal.aborted; wait = Math.min(wait * 2, 15_000)) {
        let first = true;
        try {
          const res = await send("GET", `/runs/${run}/events`, undefined, stop.signal);
          for await (const { event, data } of readEvents(res.body!)) {
            if (stop.signal.aborted) return;
            wait = 1000;
            if (event === "answer") {
              on.answer?.(data.text, data.replace || first);
              first = false;
            } else if (event === "done") return on.done(data);
          }
        } catch (e) {
          if (stop.signal.aborted) return;
          // 限流以外的 4xx 重试也没用，按结束处理，由界面重新读取
          if (e instanceof ApiError && e.status >= 400 && e.status < 500 && e.status !== 429) return on.done({ status: "failed", error: e.message, outputs: null });
        }
        await new Promise((r) => setTimeout(r, wait));
      }
    })();
    return () => stop.abort();
  };
  const conv = (c: string) => `/conversations/${seg(c)}`;
  const chat: ChatApi = {
    chat: (b) => json("POST", "/chat", { conversation_id: b.conversation_id, query: b.query, inputs: b.inputs, files: b.files.map((f) => f.key) }),
    conversations: () => json<{ conversations: Conversation[] | null }>("GET", "/conversations").then((r) => r.conversations ?? []),
    messages: (c) => json<{ messages: Message[] | null }>("GET", conv(c)).then((r) => r.messages ?? []),
    deleteConversation: (c) => json("DELETE", conv(c)),
    feedback: (c, m, rating) => json("POST", `${conv(c)}/messages/${seg(m)}/feedback`, { rating }),
    suggested: (c, m) => json<{ questions: string[] | null }>("GET", `${conv(c)}/messages/${seg(m)}/suggested`).then((r) => r.questions ?? []),
    cancel: (run) => json("POST", `/runs/${run}/cancel`),
    watch,
  };
  return {
    info: () =>
      json<SiteInfo>("GET", "").catch((e): { blocked: "login" | "denied"; message: string } => {
        if (e instanceof ApiError && (e.status === 401 || e.status === 403)) return { blocked: e.status === 401 ? "login" : "denied", message: e.message };
        throw e;
      }),
    run: (inputs: Record<string, Json>) => json<{ id: number }>("POST", "/run", { inputs }),
    upload: (f: File) => {
      const body = new FormData();
      body.append("file", f);
      return json<WfFile>("POST", "/files", body);
    },
    fileUrl: (f: WfFile) => `${base}/files/${seg(f.key ?? "")}`,
    chat,
  };
}

/** 从运行结果里找出全部文件，给出下载链接。 */
export function filesIn(v: unknown): WfFile[] {
  const out = new Map<string, WfFile>();
  const walk = (x: any) => {
    if (!x || typeof x !== "object") return;
    if (!Array.isArray(x) && typeof x.name === "string" && typeof x.size === "number" && (x.file_id || x.key)) out.set(String(x.key ?? x.file_id), x);
    else Object.values(x).forEach(walk);
  };
  walk(v);
  return [...out.values()];
}

/** 跟着一次运行，直到结束或等人处理；断开后浏览器会自动重连。返回停止函数。 */
export function watchRun(
  id: number,
  on: WatchHandlers,
) {
  const es = new EventSource(`/api/workflow/runs/${id}/events`);
  let first = true;
  const json = (e: Event) => JSON.parse((e as MessageEvent<string>).data);
  es.addEventListener("node", (e) => on.node?.(json(e)));
  es.addEventListener("answer", (e) => {
    const d = json(e);
    // 每次连上都从头发送，第一段要覆盖而不是接在后面
    on.answer?.(d.text, d.replace || first);
    first = false;
  });
  es.addEventListener("done", (e) => {
    es.close();
    on.done(json(e));
  });
  es.onerror = () => {
    first = true;
    // 没有权限或服务停用时浏览器不会重连，按结束处理，由界面重新读取状态
    if (es.readyState === EventSource.CLOSED) on.done({ status: "", error: "", outputs: null });
  };
  return () => es.close();
}

export const isActive = (status: string) => status === "queued" || status === "running";
export const isConflict = (e: unknown) => e instanceof ApiError && e.status === 409;

// ---- 节点目录 ----

export const NODE_GROUPS = [
  { key: "ai", types: ["llm", "classify", "extract", "assistant", "agent"] },
  { key: "data", types: ["knowledge", "research", "document", "http", "tool", "workflow"] },
  { key: "logic", types: ["if", "switch", "iterate", "loop", "aggregate"] },
  { key: "transform", types: ["template", "code", "list"] },
  { key: "interact", types: ["human", "answer", "assign"] },
] as const;
export const NODE_TYPES = ["start", "llm", "classify", "extract", "assistant", "agent", "knowledge", "research", "document", "http", "tool", "workflow", "if", "switch", "iterate", "loop", "aggregate", "template", "code", "list", "human", "answer", "assign", "end"] as const;
export type NodeType = (typeof NODE_TYPES)[number];
export const isNodeType = (t: string): t is NodeType => (NODE_TYPES as readonly string[]).includes(t);

export const OPERATORS = ["eq", "ne", "gt", "gte", "lt", "lte", "contains", "not_contains", "starts_with", "ends_with", "in", "not_in", "empty", "not_empty"] as const;
export const FIELD_TYPES = ["text", "paragraph", "number", "boolean", "select", "json", "file", "files"] as const;
export const PARAM_TYPES = ["string", "number", "boolean", "object", "array[string]", "array[number]", "array[boolean]", "array[object]"] as const;
/** 这些节点没有失败处理。 */
export const NO_ON_ERROR = ["start", "end", "if", "switch", "human", "answer", "assign"];

const emptyBody = (id: string): Graph => ({
  nodes: [
    { id: `${id}_start`, type: "start" },
    { id: `${id}_end`, type: "end", config: { outputs: {} } },
  ],
  edges: [{ from: `${id}_start`, to: `${id}_end` }],
});

/** 新节点的初始配置。 */
export function newConfig(type: string, id: string, model: string): Config {
  switch (type) {
    case "llm":
      return { model, prompt: "" };
    case "classify":
      return { model, query: "", classes: [{ id: "a", name: "" }, { id: "b", name: "" }] };
    case "extract":
      return { model, query: "", parameters: [{ name: "value", type: "string" }] };
    case "assistant":
      return { model, prompt: "" };
    case "agent":
      return { prompt: "" };
    case "knowledge":
      return { query: "" };
    case "research":
      return { model, question: "" };
    case "document":
      return { files: "" };
    case "http":
      return { method: "GET", url: "" };
    case "tool":
      return { connection: "", tool: "", args: {} };
    case "workflow":
      return { workflow_id: 0, inputs: {} };
    case "if":
      return { match: "all", conditions: [{ left: "", op: "not_empty" }] };
    case "switch":
      return { cases: [{ id: "case1", match: "all", conditions: [{ left: "", op: "not_empty" }] }] };
    case "iterate":
      return { items: "", body: emptyBody(id) };
    case "loop":
      return { vars: {}, max: 10, body: emptyBody(id) };
    case "aggregate":
      return { groups: { value: [""] } };
    case "template":
      return { template: "" };
    case "code":
      return { language: "javascript", source: "return { result: inputs.text };", inputs: { text: "" } };
    case "list":
      return { items: "" };
    case "human":
      return { title: "", actions: [{ id: "approve", label: "OK" }] };
    case "answer":
      return { text: "" };
    case "assign":
      return { set: {} };
    case "end":
      return { outputs: {} };
    default:
      return {};
  }
}

const ids = (v: unknown): string[] => (Array.isArray(v) ? v.map((x) => String(x?.id ?? "")).filter(Boolean) : []);

/** 有分支的节点的出口；没有分支时是 null。和后端 handles() 一致。 */
export function exitsOf(n: WfNode): string[] | null {
  const c = n.config ?? {};
  switch (n.type) {
    case "if":
      return ["true", "false"];
    case "switch":
      return [...ids(c.cases), "else"];
    case "classify":
      return ids(c.classes);
    case "human":
      return [...ids(c.actions), ...(c.expires_hours > 0 ? ["timeout"] : [])];
  }
  return n.on_error === "branch" ? ["success", "error"] : null;
}

const names = (v: unknown): string[] => (Array.isArray(v) ? v.map((x) => String(x?.name ?? "")).filter(Boolean) : []);

/** 能被下游引用的字段，只用于提示；代码等节点返回什么由内容决定。 */
export function outputsOf(n: WfNode): string[] {
  const c = n.config ?? {};
  const out = ((): string[] => {
    switch (n.type) {
      case "start":
        return names(c.fields);
      case "llm":
        return c.schema ? ["text", "json", ...Object.keys(c.schema?.properties ?? {}).map((k) => `json.${k}`)] : ["text"];
      case "classify":
        return ["class_id", "class_name"];
      case "extract":
        return names(c.parameters);
      case "assistant":
        return ["text", "steps"];
      case "agent":
        return ["summary"];
      case "knowledge":
        return ["text", "hits", "count"];
      case "research":
        return ["text", "sources"];
      case "document":
        return ["text", "documents"];
      case "http":
        return ["json", "body", "status", "headers", "files"];
      case "tool":
        return ["text", "json", "files"];
      case "workflow":
        return ["text"];
      case "iterate":
        return ["items", "count", "failed"];
      case "loop":
        return [...Object.keys(c.vars ?? {}), "count"];
      case "aggregate":
        return Object.keys(c.groups ?? {});
      case "template":
        return ["text"];
      case "code": {
        const found = [...String(c.source ?? "").matchAll(/return\s*\{([^{}]*)\}/g)].flatMap((m) => m[1].split(",").map((s) => s.split(":")[0].trim().replace(/^["']|["']$/g, "")));
        return [...new Set(found.filter((s) => /^[A-Za-z_]\w*$/.test(s)))];
      }
      case "list":
        return ["items", "first", "last", "count"];
      case "human":
        return ["action", ...names(c.fields).map((f) => `values.${f}`), "by"];
      default:
        return [];
    }
  })();
  return n.on_error === "branch" ? [...out, "error"] : out;
}

// ---- 图操作 ----

export const bodyOf = (n: WfNode): Graph | null => (n.type === "iterate" || n.type === "loop" ? (n.config?.body as Graph) ?? null : null);

export function eachNode(g: Graph, fn: (n: WfNode) => void) {
  for (const n of g.nodes) {
    fn(n);
    const b = bodyOf(n);
    if (b) eachNode(b, fn);
  }
}

/** path 是一层层打开的容器 id；最外层为空。 */
export function graphAt(spec: Spec, path: string[]): Graph | null {
  let g: Graph = spec;
  for (const id of path) {
    const n = g.nodes.find((x) => x.id === id);
    const b = n && bodyOf(n);
    if (!b) return null;
    g = b;
  }
  return g;
}

export function updateGraph(spec: Spec, path: string[], fn: (g: Graph) => Graph): Spec {
  const go = (g: Graph, rest: string[]): Graph =>
    rest.length === 0
      ? fn(g)
      : { ...g, nodes: g.nodes.map((n) => (n.id === rest[0] ? { ...n, config: { ...n.config, body: go(bodyOf(n) ?? { nodes: [], edges: [] }, rest.slice(1)) } } : n)) };
  return { ...go(spec, path), version: spec.version };
}

/** 改节点后去掉已经不存在的出口上的连线。 */
export function putNode(g: Graph, id: string, next: WfNode): Graph {
  const exits = exitsOf(next);
  const before = exitsOf(g.nodes.find((n) => n.id === id) ?? next);
  const edges: WfEdge[] = [];
  for (const e of g.edges) {
    if (e.from !== id) edges.push(e);
    else if (!exits) {
      if (e.when !== "error") edges.push({ from: e.from, to: e.to }); // 关掉失败分支：失败那条线不能变成总会走的线
    }
    else if (!before) edges.push({ ...e, when: exits[0] });
    else if (e.when !== undefined && exits.includes(e.when)) edges.push(e);
    else if (exits.length === before.length && before.indexOf(e.when ?? "") >= 0) edges.push({ ...e, when: exits[before.indexOf(e.when ?? "")] }); // 出口改名
  }
  const seen = new Set<string>();
  return {
    nodes: g.nodes.map((n) => (n.id === id ? next : n)),
    edges: edges.filter((e) => {
      const k = edgeKey(e);
      return !seen.has(k) && !!seen.add(k);
    }),
  };
}

export const edgeKey = (e: WfEdge) => `${e.from}|${e.when ?? ""}|${e.to}`;

export function removeNodes(g: Graph, gone: string[]): Graph {
  const drop = new Set(gone);
  return { nodes: g.nodes.filter((n) => !drop.has(n.id)), edges: g.edges.filter((e) => !drop.has(e.from) && !drop.has(e.to)) };
}

export function wouldCycle(g: Graph, from: string, to: string) {
  const next = new Map<string, string[]>();
  for (const e of g.edges) next.set(e.from, [...(next.get(e.from) ?? []), e.to]);
  const stack = [to];
  const seen = new Set<string>();
  while (stack.length) {
    const id = stack.pop()!;
    if (id === from) return true;
    if (!seen.has(id)) {
      seen.add(id);
      stack.push(...(next.get(id) ?? []));
    }
  }
  return false;
}

export function freshId(spec: Spec, type: string) {
  const used = new Set<string>();
  eachNode(spec, (n) => used.add(n.id));
  const base = type === "loop" ? "repeat" : type;
  for (let i = 1; ; i++) {
    const id = i === 1 && base !== "if" ? base : `${base}_${i}`;
    // 容器会连带生成 <id>_start / <id>_end
    if (![id, `${id}_start`, `${id}_end`].some((x) => used.has(x))) return id;
  }
}

/** 改 id，并把所有引用一起改掉。 */
export function renameNode(spec: Spec, layout: Layout, from: string, to: string): { spec: Spec; layout: Layout } {
  const ref = new RegExp(`(\\{\\{\\s*)${from}(\\s*\\.)`, "g");
  const text = (v: unknown): any =>
    typeof v === "string" ? v.replace(ref, `$1${to}$2`) : Array.isArray(v) ? v.map(text) : v && typeof v === "object" ? Object.fromEntries(Object.entries(v).map(([k, x]) => [k, text(x)])) : v;
  const graph = (g: Graph): Graph => ({
    nodes: g.nodes.map((n) => {
      const { body, ...config } = n.config ?? {};
      return { ...n, id: n.id === from ? to : n.id, ...(n.config ? { config: { ...text(config), ...(body ? { body: graph(body as Graph) } : {}) } } : {}) };
    }),
    edges: g.edges.map((e) => ({ ...e, from: e.from === from ? to : e.from, to: e.to === from ? to : e.to })),
  });
  const { [from]: moved, ...rest } = layout;
  return { spec: { ...graph(spec), version: spec.version }, layout: moved ? { ...rest, [to]: moved } : rest };
}

export const NODE_W = 216;
const GAP_X = 290;
const GAP_Y = 120;

/** 从左到右按最长路径分列。 */
export function autoLayout(g: Graph): Record<string, { x: number; y: number }> {
  const depth = new Map(g.nodes.map((n) => [n.id, 0]));
  for (let i = 0; i < g.nodes.length; i++) {
    let moved = false;
    for (const e of g.edges) {
      const d = (depth.get(e.from) ?? 0) + 1;
      if (d > (depth.get(e.to) ?? 0) && d < g.nodes.length) {
        depth.set(e.to, d);
        moved = true;
      }
    }
    if (!moved) break;
  }
  const columns = new Map<number, string[]>();
  for (const n of g.nodes) columns.set(depth.get(n.id)!, [...(columns.get(depth.get(n.id)!) ?? []), n.id]);
  const out: Record<string, { x: number; y: number }> = {};
  for (const [d, col] of [...columns].sort((a, b) => a[0] - b[0])) {
    // 按上游的平均高度排，减少交叉
    const weight = (id: string) => {
      const ups = g.edges.filter((e) => e.to === id && out[e.from]).map((e) => out[e.from].y + (exitsOf(g.nodes.find((n) => n.id === e.from)!)?.indexOf(e.when ?? "") ?? 0));
      return ups.length ? ups.reduce((a, b) => a + b, 0) / ups.length : 0;
    };
    const sorted = col.map((id) => ({ id, w: weight(id) })).sort((a, b) => a.w - b.w);
    sorted.forEach(({ id }, i) => (out[id] = { x: d * GAP_X, y: (i - (col.length - 1) / 2) * GAP_Y }));
  }
  return out;
}

/** 补上没有位置的节点；都没有时整张图重排。 */
export function positions(g: Graph, layout: Layout): Record<string, { x: number; y: number }> {
  const missing = g.nodes.filter((n) => layout[n.id]?.x === undefined);
  if (missing.length === g.nodes.length) return autoLayout(g);
  const out: Record<string, { x: number; y: number }> = {};
  for (const n of g.nodes) if (layout[n.id]?.x !== undefined) out[n.id] = { x: layout[n.id].x!, y: layout[n.id].y ?? 0 };
  const right = Math.max(...Object.values(out).map((p) => p.x));
  missing.forEach((n, i) => {
    const up = g.edges.find((e) => e.to === n.id && out[e.from]);
    out[n.id] = up ? { x: out[up.from].x + GAP_X, y: out[up.from].y + i * 40 } : { x: right + GAP_X, y: i * GAP_Y };
  });
  return out;
}

export interface RefGroup {
  id: string;
  label: string;
  fields: string[];
}

function upstream(g: Graph, id: string): WfNode[] {
  const seen = new Set<string>();
  const stack = [id];
  while (stack.length) {
    const cur = stack.pop()!;
    for (const e of g.edges)
      if (e.to === cur && !seen.has(e.from)) {
        seen.add(e.from);
        stack.push(e.from);
      }
  }
  return g.nodes.filter((n) => seen.has(n.id));
}

/** 一个节点能引用的全部变量：本层上游、外层上游、循环变量、会话与系统变量。 */
export function refsFor(spec: Spec, layout: Layout, path: string[], id: string, chat: boolean, secrets: string[]): RefGroup[] {
  const out: RefGroup[] = [];
  const add = (ns: WfNode[]) => ns.forEach((n) => outputsOf(n).length && out.push({ id: n.id, label: layout[n.id]?.title || n.id, fields: outputsOf(n) }));
  const here = graphAt(spec, path);
  if (here) add(upstream(here, id));
  for (let i = path.length - 1; i >= 0; i--) {
    const g = graphAt(spec, path.slice(0, i))!;
    const box = g.nodes.find((n) => n.id === path[i])!;
    if (i === path.length - 1) out.unshift(box.type === "iterate" ? { id: "iter", label: "iter", fields: ["item", "index"] } : { id: "loop", label: "loop", fields: [...Object.keys(box.config?.vars ?? {}), "index"] });
    add(upstream(g, path[i]));
  }
  const start = spec.nodes.find((n) => n.type === "start");
  const conv = names(start?.config?.conversation);
  if (conv.length) out.push({ id: "conv", label: "conv", fields: conv });
  out.push({ id: "sys", label: "sys", fields: [...(chat ? ["query", "files", "turn", "dialogue_count", "conversation_id"] : []), "user", "time", "run_id"] });
  if (secrets.length && here?.nodes.find((n) => n.id === id)?.type === "http") out.push({ id: "secret", label: "secret", fields: secrets });
  return out;
}

/** 配置里引用到的节点 id，单节点调试时要给它们准备模拟结果。 */
export function refIds(config: unknown): string[] {
  const found = [...JSON.stringify(config ?? {}).matchAll(/\{\{\s*([A-Za-z][\w-]*)\s*\./g)].map((m) => m[1]);
  return [...new Set(found)].filter((x) => !["sys", "conv", "secret"].includes(x));
}

/** 运行中的节点名形如 box[0].child，取最里层的 id。 */
export const baseId = (nodeId: string) => nodeId.slice(nodeId.lastIndexOf(".") + 1);

export interface Change {
  id: string;
  kind: "added" | "removed" | "changed";
}
/** 两版流程的节点差别；连线变化记在起点上。 */
export function diffSpecs(before: Spec | undefined, after: Spec): Change[] {
  const flat = (s: Spec | undefined) => {
    const m = new Map<string, string>();
    const go = (g: Graph) => {
      for (const n of g.nodes) {
        const { body, ...config } = n.config ?? {};
        m.set(n.id, stable({ ...n, config, out: g.edges.filter((e) => e.from === n.id).map(edgeKey).sort() }));
        if (body) go(body as Graph);
      }
    };
    if (s) go(s);
    return m;
  };
  const a = flat(before);
  const b = flat(after);
  return [
    ...[...b].filter(([id]) => !a.has(id)).map(([id]) => ({ id, kind: "added" as const })),
    ...[...b].filter(([id, v]) => a.has(id) && a.get(id) !== v).map(([id]) => ({ id, kind: "changed" as const })),
    ...[...a].filter(([id]) => !b.has(id)).map(([id]) => ({ id, kind: "removed" as const })),
  ];
}

/** 键按字母排序的 JSON，用来比较内容。 */
export function stable(v: unknown): string {
  return JSON.stringify(v, (_, x) => (x && typeof x === "object" && !Array.isArray(x) ? Object.fromEntries(Object.entries(x).sort(([a], [b]) => (a < b ? -1 : 1))) : x));
}
