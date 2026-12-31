import { useEffect, useState } from "react";
import { Link, useLocation, useParams } from "react-router";
import { useTranslation } from "react-i18next";
import { ArrowLeft, Check, Lock } from "lucide-react";
import { api, type WebApp } from "../lib/api";
import { useApi } from "../lib/use-api";
import { useAuth } from "../lib/auth";
import { LoadState } from "../components/api-ui";
import { AppDataPanel } from "../components/app-data";
import { Card, Notice, Empty, cx, tabCls } from "../components/ui";
import { AppIcon } from "../components/app-icon";
import { DemoBar } from "../components/demo-site";
import { LivePane } from "../components/live-pane";
import { EmbedFailure, EmbedMobileNotice } from "../components/embed";
import { embedErrorForStatus, type EmbedOptions } from "../lib/embed";
import { useEmbedError, useEmbedMobile, useEmbedOptions } from "../lib/use-embed";
import type { WorkbenchPane } from "../lib/workbench-render";

/**
 * 网页版应用（M14）：和 DSH 右侧栏用同一份工作台配置、同一套渲染，没有 AI。
 * 表单提交到应用自带的表时直接保存；发给 AI 的按钮把那段话复制下来，到 DSH 里继续。
 * 版面是响应式的仪表盘：手机上一列，桌面上按组件的宽度并排（最宽 6xl）。
 *
 * ?embed=1 供宿主 iframe 嵌入：隐藏返回/管理/演示条/导出等会跳出宿主上下文的入口。
 * postMessage 握手（ready/connect/session/auth-required/error/theme/resize）在 EmbedProvider 里，
 * 协议见 docs/embedding.md；CSP 与来源校验见 server/internal/api/security_headers.go。
 *
 * fit=auto：页面改为内容驱动（去掉 min-h-screen，头部不再 sticky），useEmbedResize 上报内容高度，
 * 宿主按高度撑开 iframe；fill（默认）保持原来的整页布局。
 */
export default function AppWebPage() {
  const { slug = "" } = useParams();
  const { t } = useTranslation();
  const options = useEmbedOptions();
  const mobile = useEmbedMobile(options);
  const app = useApi(() => api.webApp(slug));
  // 加载失败 / 应用不存在 / 不在可用范围：把可判断的失败码发给宿主（未登录由 RequireAuth 处理）。
  const loadError = app.error ? embedErrorForStatus(app.errorStatus, app.error) : null;
  useEmbedError(options, loadError);
  if (options.embed && loadError) {
    return <EmbedFailure error={loadError} onRetry={app.reload} />;
  }
  if (!app.data && (app.errorStatus === 404 || app.errorStatus === 403)) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-(--vp-bg)">
        <Empty icon={Lock} title={t("appWeb.unavailable")} action={<Link to="/apps" className="text-[13px] text-brand-600 hover:underline dark:text-brand-300">{t("appWeb.back")}</Link>}>
          <span className="block">{app.error}</span>
          <span className="block">{t("appWeb.unavailableHint")}</span>
        </Empty>
      </div>
    );
  }
  const autoFit = options.embed && options.fit === "auto";
  return (
    <div className={autoFit ? "bg-(--vp-bg)" : "min-h-screen bg-(--vp-bg)"}>
      <LoadState loading={app.loading && !app.data} error={app.error} onRetry={app.reload}>
        {app.data && <AppWeb app={app.data} options={options} mobile={mobile} autoFit={autoFit} />}
      </LoadState>
    </div>
  );
}

function AppWeb({ app, options, mobile, autoFit }: { app: WebApp; options: EmbedOptions; mobile: boolean; autoFit: boolean }) {
  const { t } = useTranslation();
  const { user } = useAuth();
  const { search } = useLocation();
  const embed = options.embed;
  const demo = useApi(api.authMethods).data?.demo ?? null;
  const panes = (app.workbench?.panes ?? []).filter((p) => p.type === "panel");
  const tabs = [...panes.map((p) => ({ id: p.id, title: p.title })), ...(app.tables ? [{ id: "@data", title: t("appWeb.dataTab") }] : [])];
  const tabParam = new URLSearchParams(search).get("tab");
  const initialTab = tabParam && tabs.some((x) => x.id === tabParam) ? tabParam : (tabs[0]?.id ?? "@data");
  const [tab, setTab] = useState(initialTab);
  const pane = panes.find((p) => p.id === tab);

  // 深链（?tab= / v2 navigate / deeplink）：URL 变化时切到对应页签，不整页刷新。
  useEffect(() => {
    if (tabParam && tabs.some((x) => x.id === tabParam)) setTab(tabParam);
    // tabs 由 app 决定，app 变化时重新计算；这里只依赖 tabParam 与可用页签集合。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [tabParam, tabs.map((x) => x.id).join(",")]);

  useEffect(() => {
    document.title = `${app.title} · dsh-ee`;
  }, [app.title]);

  const first = tab === tabs[0]?.id;
  return (
    <>
      {mobile && <EmbedMobileNotice />}
      <header className={cx("border-b border-(--rule) bg-(--vp-bg)", !autoFit && "sticky top-0 z-10")}>
        <div className={cx("mx-auto flex max-w-6xl items-center gap-3 px-4 sm:px-6", tabs.length > 1 ? "pt-4 pb-2" : "py-4")}>
          {!embed && (
            <Link to="/apps" aria-label={t("appWeb.back")} className="kou-hit -ml-1 rounded-md p-1 text-(--ink-3) transition-colors hover:text-(--ink-1)">
              <ArrowLeft size={18} />
            </Link>
          )}
          <AppIcon icon={app.icon} title={app.title} size={36} />
          <h1 className="min-w-0 flex-1 truncate text-lg font-semibold tracking-tight text-(--ink-1)">{app.title}</h1>
          <span className="hidden shrink-0 text-xs text-(--ink-2) sm:block">{user?.display_name || user?.username}</span>
          {!embed && app.admin && <Link to={`/assets/${app.asset_id}`} className="shrink-0 text-xs font-medium text-brand-600 underline-offset-4 hover:underline dark:text-brand-300">{t("appWeb.manage")}</Link>}
        </div>
        {tabs.length > 1 && (
          <nav className="mx-auto flex max-w-6xl gap-6 overflow-x-auto px-4 sm:px-6">
            {tabs.map((x) => (
              <button
                key={x.id}
                type="button"
                onClick={() => setTab(x.id)}
                className={tabCls(tab === x.id)}
              >
                {x.title}
              </button>
            ))}
          </nav>
        )}
      </header>
      <main className="mx-auto max-w-6xl px-0 py-4 sm:px-2 sm:py-6">
        {!embed && demo && <DemoBar demo={demo} className="mx-4 mb-4" />}
        {!app.web && <Notice tone="warn" className="mx-4 mb-4">{t("appWeb.previewOnly")}</Notice>}
        {first && (app.description || (app.highlights?.length ?? 0) > 0) && (
          <section className="mx-4 mb-6">
            {app.description && <p className="max-w-3xl text-sm leading-relaxed text-(--ink-2)">{app.description}</p>}
            {(app.highlights?.length ?? 0) > 0 && (
              <ul className="mt-3 flex flex-wrap gap-x-6 gap-y-1.5 text-[13px] text-(--ink-2)">
                {app.highlights!.map((h) => (
                  <li key={h} className="flex items-center gap-2">
                    <Check size={14} className="shrink-0 text-brand-500" />
                    {h}
                  </li>
                ))}
              </ul>
            )}
          </section>
        )}
        {/* 网页的类型里 source.connection 是可选的（表数据源没有），接口返回的就是插件渲染认的那份配置 */}
        {pane ? <WebPane key={pane.id} app={app} pane={pane as unknown as WorkbenchPane} embed={embed} /> : tab === "@data" ? <div className="px-4"><AppDataPanel slug={app.slug} embed={embed} /></div> : <Card className="mx-4"><Empty>{t("appWeb.noPanel")}</Empty></Card>}
      </main>
    </>
  );
}

/** 一个业务面板：取数走 /api/me/apps/<标识>/source（服务端按配置执行，网页自己不能指定调哪个工具）。 */
function WebPane({ app, pane, embed }: { app: WebApp; pane: WorkbenchPane; embed: boolean }) {
  return (
    <LivePane
      slug={app.slug}
      pane={pane}
      mode="web"
      embed={embed}
      load={(paneId, index) => api.webAppSource(app.slug, paneId, index)}
      requestHref={(connection) => `/connections/${encodeURIComponent(connection)}?app=${encodeURIComponent(app.slug)}`}
    />
  );
}
