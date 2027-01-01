import type { DshContext } from "./dsh.js";
import type { HttpClient } from "./http.js";

// 装机统计（#379）：把本机已装的插件清单报给 dsh-ee，管理员在「插件管理」里看谁装了哪个插件、什么版本。
// 只报名字、版本、是否启用、是否 DSH 官方自带和来源类别；安装来源原文可能带本机路径或私有地址，不报。

export type SourceKind = "official" | "registry" | "git" | "path" | "url" | "other";

export interface InventoryEntry {
  name: string;
  version: string;
  enabled: boolean;
  official: boolean;
  source_kind: SourceKind;
}

/** 来源类别：DSH 官方自带的记 official，其余按 pnpm 能接受的安装来源写法粗分。 */
export function sourceKind(bundle: any): SourceKind {
  if (bundle?.official) return "official";
  const source = typeof bundle?.source === "string" ? bundle.source.trim() : "";
  if (bundle?.update === "git" || /^(git\+|git:|github:|gitlab:|bitbucket:)/i.test(source) || /\.git(#|$)/i.test(source)) return "git";
  if (/^(file:|link:|portal:|\/|\.{1,2}\/|~\/|[a-z]:[\\/])/i.test(source)) return "path";
  if (/^https?:\/\//i.test(source)) return "url";
  if (bundle?.update === "registry" || source === "" || /^(npm:)?(@[\w.-]+\/)?[\w.-]+(@.*)?$/.test(source)) return "registry";
  return "other";
}

/** 从 pluginManager.listBundles() 的结果里挑出本机装了或启用了的插件，按名字排序。 */
export function inventoryFromBundles(bundles: any[]): InventoryEntry[] {
  const out: InventoryEntry[] = [];
  const seen = new Set<string>();
  for (const b of bundles ?? []) {
    if (!b || typeof b.name !== "string" || !(b.installed || b.enabled) || seen.has(b.name)) continue;
    seen.add(b.name);
    out.push({
      name: b.name,
      version: typeof b.version === "string" ? b.version : "",
      enabled: !!b.enabled,
      official: !!b.official,
      source_kind: sourceKind(b),
    });
  }
  return out.sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
}

export interface InventoryReporterOptions {
  /** 清单没变时，隔多久再报一次（让服务端知道这台设备还在用），默认 6 小时 */
  refreshMs?: number;
  /** 两次读取本机清单的最短间隔，默认 5 分钟 */
  checkMs?: number;
  /** 有私装插件时多久重报一次（管理员可能刚把它上架），默认 30 分钟 */
  unmanagedRefreshMs?: number;
  /** 服务端不支持（旧版本 404/405）时，多久后再试，默认 24 小时 */
  unsupportedBackoffMs?: number;
  now?: () => number;
}

/**
 * 建一个上报器：反复调用 tick()（跟目录轮询走），它自己控制频率——
 * 清单变了马上报，没变每 refreshMs 报一次；失败下次 tick 重试；服务端没有这个接口就隔一天再试。
 */
export function createInventoryReporter(ctx: DshContext, http: HttpClient, opts: InventoryReporterOptions = {}) {
  const refreshMs = opts.refreshMs ?? 6 * 60 * 60 * 1000;
  const unmanagedRefreshMs = opts.unmanagedRefreshMs ?? 30 * 60 * 1000;
  const checkMs = opts.checkMs ?? 5 * 60 * 1000;
  const backoffMs = opts.unsupportedBackoffMs ?? 24 * 60 * 60 * 1000;
  const now = opts.now ?? Date.now;
  let lastSent = "";
  let lastSentAt = 0;
  let lastCheckAt = -Infinity;
  let pausedUntil = 0;
  let running = false;
  let unmanaged: string[] = [];

  const tick = async (force = false): Promise<"sent" | "skipped" | "failed"> => {
    if (running) return "skipped";
    const t = now();
    if (t < pausedUntil) return "skipped";
    if (!force && t - lastCheckAt < checkMs) return "skipped";
    const manager = ctx.get("pluginManager");
    if (!manager?.listBundles) return "skipped";
    running = true;
    lastCheckAt = t;
    try {
      const plugins = inventoryFromBundles(await manager.listBundles());
      const body = JSON.stringify({ plugins });
      if (body === lastSent && t - lastSentAt < (unmanaged.length ? Math.min(refreshMs, unmanagedRefreshMs) : refreshMs)) return "skipped";
      const response = await http.fetch("/api/dsh/plugin-inventory", { method: "POST", headers: { "Content-Type": "application/json" }, body }, 15_000);
      if (response.status === 404 || response.status === 405) {
        pausedUntil = t + backoffMs;
        return "failed";
      }
      if (!response.ok) return "failed";
      lastSent = body;
      lastSentAt = t;
      // 没有这一项（旧服务端，或服务端这次没查出来）时保留上次的结果
      const reply = await response.json().catch(() => undefined) as { unmanaged?: unknown } | undefined;
      if (Array.isArray(reply?.unmanaged)) unmanaged = reply.unmanaged.filter((name): name is string => typeof name === "string");
      return "sent";
    } catch {
      return "failed";
    } finally {
      running = false;
    }
  };
  return {
    tick,
    /** 最近一次上报时服务端认出的私装插件（不在企业插件源，也不是 DSH 官方自带） */
    unmanaged: () => unmanaged,
    /** 换了 dsh-ee 地址或账号：上次的结果作废，下次 tick 重新上报 */
    reset: () => {
      lastSent = "";
      pausedUntil = 0;
      unmanaged = [];
    },
  };
}
