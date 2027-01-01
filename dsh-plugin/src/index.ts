import { normalizeConfig } from "./config.js";
import { TokenManager } from "./token.js";
import { HttpClient } from "./http.js";
import { BotChatRelay } from "./bot-chat.js";
import { registerCommands } from "./commands.js";
import { registerSkills } from "./skills.js";
import { McpBridge } from "./bridge.js";
import { registerApproval } from "./approval.js";
import { registerDoctor, runLocalDoctor } from "./doctor.js";
import { registerBrand } from "./brand.js";
import { overviewFailure, readEnterpriseOverview } from "./overview.js";
import { ServerSettingsService } from "./server-settings.js";
import { updateConnect } from "./connect-update.js";
import { uploadPackage } from "./upload.js";
import { AppBindings } from "./app-bindings.js";
import { setAppSubscription, setSubscription, type SubscriptionKind } from "./app-subscription.js";
import { exchangeWebLink } from "./web-link.js";
import { BoardStore, ChecklistStore, insertFormRow, writeTableRow, readKBDoc, readWidgetData, registerWorkbenchTool } from "./workbench-host.js";
import { registerVotes } from "./votes.js";
import { WriteLog } from "./write-log.js";
import { createLocalMcp, registerLocalMcpCommand } from "./local-mcp.js";
import type { DshContext, PluginConfig } from "./dsh.js";
import { initI18n, t } from "./i18n/index.js";
import { DependencyMirrors } from "./mirrors.js";
import { DesktopUpdateManager } from "./desktop-update.js";

export const name = "dsh-ee-connect";
export const inject = {
  skills: { required: true },
  tools: { required: true },
  credentials: { required: false },
  commands: { required: false },
  pluginManager: { required: false },
  // 不要在这里声明 mcpManager（DSH 0.2.2 才有的 @deepseek-ai/dsh-mcp-manager）：旧版 DSH 的加载器
  // 对 required: false 的依赖也会一直等它出现，整个插件停在 pending，登录、目录全部 404。
  // local-mcp.ts 在运行时用 ctx.get("mcpManager") 取，没有就退回配置片段。
};

export function apply(ctx: DshContext, input: Partial<PluginConfig>): void {
  initI18n(ctx);
  const config = normalizeConfig(input);
  const mirrors = new DependencyMirrors(ctx);
  ctx.effect(() => () => mirrors.dispose());
  const tokens = new TokenManager(ctx, config);
  const http = new HttpClient(tokens);
  const desktopUpdate = new DesktopUpdateManager(config, http);
  const bridge = new McpBridge(ctx, config, http);
  const localMcp = createLocalMcp(ctx, config);
  const writes = new WriteLog();
  bridge.onWrite = (sessionId, record) => writes.record(sessionId, record);
  let refreshSkills: (() => Promise<void>) | undefined;
  // 员工在 DSH 设置里改过地址的话，从这里开始就用改过的地址
  const server = new ServerSettingsService(config, tokens, async () => {
    const current = await tokens.resolve();
    if (current?.value) await tokens.syncNpmrc(current.value).catch(() => false);
    await bridge.restart();
    // 本机扩展注册项里的 DSH_EE_URL 跟着新地址走（令牌走凭据模板，不用重建）
    await localMcp.refresh().catch(() => undefined);
    await refreshSkills?.().catch(() => undefined);
  });
  bridge.registerLocal("ee_plugins.upload", (args) => uploadPackage(http, args));
  registerApproval(ctx, bridge);
  const feishuChat = new BotChatRelay(ctx, config, tokens, http, "feishu");
  const dingTalkChat = new BotChatRelay(ctx, config, tokens, http, "dingtalk");

  ctx.effect(async () => {
    await tokens.importPending().catch(() => undefined);
    // 每次启动都把令牌同步进 profile 的 .npmrc：覆盖从 tarball 地址安装、令牌轮换等情况
    const current = await tokens.resolve();
    if (current?.value) await tokens.syncNpmrc(current.value).catch(() => false);
    let skills: Awaited<ReturnType<typeof registerSkills>> | undefined;
    const commands = registerCommands(ctx, config, tokens, async () => {
      bridge.wake();
      await Promise.all([bridge.sync().catch(() => undefined), skills?.refreshNow()]);
    });
    // 本机扩展（docs/plugins.md §8）：员工确认过的端侧扩展注册成本机 MCP 服务，只写这台电脑
    registerLocalMcpCommand(ctx, localMcp);
    const appBindings = new AppBindings();
    const boards = new BoardStore();
    const checklists = new ChecklistStore();
    registerDoctor(ctx, config, tokens, http, bridge, appBindings, mirrors, desktopUpdate);
    const skillsReady = registerSkills(ctx, config, http, mirrors, desktopUpdate).then((loaded) => {
      refreshSkills = loaded.refreshNow;
      return (skills = loaded);
    });
    registerBrand(ctx, {
      readBrand: async () => (await skillsReady).readBrand(),
      readApps: async () => (await skillsReady).readApps(),
      readAvailableApps: async () => (await skillsReady).readAvailableApps(),
      setAppSubscription: async (name, enabled) => {
        const result = await setAppSubscription(http, name, enabled);
        if (result.ok) await skills?.refreshNow();
        return result;
      },
      readCenter: async () => (await skillsReady).readCenter(),
      setSubscription: async (request) => {
        const kind = String(request?.kind ?? "") as SubscriptionKind;
        const result = await setSubscription(http, kind, String(request?.name ?? ""), !!request?.enabled);
        if (result.ok) {
          await skills?.refreshNow();
          // 连接启用、停用后工具清单变了：服务端也会推 tools/list_changed，这里再主动同步一次
          if (kind === "connections") {
            bridge.wake();
            await bridge.sync().catch(() => undefined);
          }
        }
        return result;
      },
      readAppBindings: async () => appBindings.list(),
      bindApp: async (name, sessionId) => {
        if (!(await (await skillsReady).readApps()).some((app) => app.name === name)) throw new Error(t("serverIndex.microAppNotFound"));
        return appBindings.bind(name, sessionId);
      },
      unbindApp: async (name) => appBindings.unbind(name),
      workbenchData: async (request) => readWidgetData(await (await skillsReady).readApps(), bridge, request),
      insertFormRow: async (request) => insertFormRow(await (await skillsReady).readApps(), bridge, request),
      writeTableRow: async (request) => writeTableRow(await (await skillsReady).readApps(), bridge, request),
      vote: async (request) => {
        const token = await tokens.resolve();
        if (!token) throw new Error(t("serverIndex.notLoggedIn"));
        const r = await fetch(`${config.base}/api/dsh/feedback`, {
          method: "POST",
          headers: { "content-type": "application/json", Authorization: `Bearer ${token.value}` },
          body: JSON.stringify(request),
          signal: AbortSignal.timeout(15_000),
        });
        if (!r.ok) throw new Error(t("serverIndex.feedbackFailed", { status: r.status }));
      },
      readBoard: async (request) => boards.read(String(request?.app ?? ""), String(request?.sessionId ?? "")) ?? null,
      readChecklists: async (request) => checklists.read(String(request?.app ?? ""), String(request?.sessionId ?? ""))?.lists ?? {},
      setChecklist: async (request) => {
        const app = String(request?.app ?? "");
        const id = String(request?.id ?? "").trim();
        if (!id || id.length > 80) throw new Error(t("serverIndex.invalidEntryId"));
        if (!(await (await skillsReady).readApps()).some((item) => item.name === app)) throw new Error(t("serverIndex.microAppNotFound"));
        return checklists.update(app, String(request?.sessionId ?? ""), String(request?.key ?? ""), request?.done ? [id] : [], request?.done ? [] : [id]);
      },
      readKBDoc: (request) => readKBDoc(bridge, request),
      turnWrites: async (request) => ({
        base: config.base,
        writes: writes.between(String(request?.sessionId ?? ""), Number(request?.from), request?.to == null ? undefined : Number(request.to)),
      }),
      readOverview: () => readEnterpriseOverview(config, http, bridge, desktopUpdate, skills?.unmanagedPlugins()).catch((error) => ({ failure: overviewFailure(config, error) })),
      login: () => commands.login(),
      doctor: () => runLocalDoctor(ctx, config, tokens, http, bridge, appBindings, mirrors, desktopUpdate),
      serverSettings: async () => server.read(),
      testServer: (request) => server.test(request?.base),
      saveServer: (request) => server.save(request?.base),
      updatePlugin: () => updateConnect(ctx, config, http),
      desktopUpdate: async () => desktopUpdate.status(),
      downloadDesktopUpdate: () => desktopUpdate.download(),
      openDesktopUpdate: () => desktopUpdate.openInstaller(),
      webLink: (request) => exchangeWebLink(config.base, http, String(request?.url ?? "")),
    });
    const disposeWorkbenchTool = registerWorkbenchTool(ctx, {
      boards,
      checklists,
      readApps: () => skills!.readApps(),
      boundSession: (app) => appBindings.list()[app]?.sessionId,
      tools: bridge,
    });
    await skillsReady;
    await bridge.start();
    feishuChat.start();
    dingTalkChat.start();
    // 按员工确认过的记录恢复本机扩展的 MCP 注册；mcpManager 冷启动时可能还没就绪，start 返回空后
    // 由运行时 ctx.inject 等它出现再补注册（旧 DSH 没有这个服务则什么也不做）
    await localMcp.start().catch(() => undefined);
    return () => {
      void feishuChat.stop();
      void dingTalkChat.stop();
      localMcp.stop();
      disposeWorkbenchTool();
      bridge.stop();
    };
  });
}
