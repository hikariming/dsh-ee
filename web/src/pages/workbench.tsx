import { Link } from "react-router";
import { Copy } from "lucide-react";
import { kindOf } from "../lib/catalog";
import { LoadState } from "../components/api-ui";
import type { TFunction } from "i18next";
import { useStore } from "../lib/store";
import { useAuth } from "../lib/auth";
import { api, formatTokens, type MyOverview, type MyQuota } from "../lib/api";
import { useApi } from "../lib/use-api";
import { pluginPath } from "../components/plugin-card";
import { Badge, Button, Card, CardHeader, PluginIcon, Stat, StatStrip, buttonCls, cx } from "../components/ui";
import { HoverArrow } from "../components/landing-graphics";
import { BuildStateBadge } from "./build";
import { AccessRequestsCard } from "../components/access-requests";
import { DevCards } from "../components/dev-cards";
import { PageLink } from "../lib/menus";
import { useTranslation } from "react-i18next";
import { copyText } from "../lib/clipboard";
import { pluginAddCommand } from "../lib/install";

/** 指标值还没拿到（加载中 / 接口失败）时显示的内容。 */
const noValue = "—";

/** 本月 Token 用量下面那行：先把额度讲清楚，没拿到数据就说明当前状态。 */
function tokenHint(t: TFunction, quota: MyQuota | undefined, error: string | null) {
  if (!quota) return error ? t("workbench.unavailable") : t("workbench.reading");
  const limit = quota.monthly_token_limit;
  if (limit === null) return t("workbench.quotaUnlimited");
  if (limit === 0) return t("workbench.quotaUnassigned");
  return t("workbench.quotaOf", { value: formatTokens(limit) });
}

function installsHint(t: TFunction, o: MyOverview | null, error: string | null) {
  if (!o) return error ? t("workbench.unavailable") : t("workbench.reading");
  return o.updates > 0 ? t("workbench.updatesAvailable", { count: o.updates }) : t("workbench.installsAllLatest");
}

function keysHint(t: TFunction, quota: MyQuota | undefined, error: string | null) {
  if (quota) return t("workbench.keysOf", { max: quota.max_keys });
  return error ? t("workbench.unavailable") : t("workbench.reading");
}

export default function Workbench() {
  const { t } = useTranslation();
  const { plugins, notify } = useStore();
  const { user, can } = useAuth();
  const { data: myKeys, error: keysError } = useApi(api.myKeys);
  const overview = useApi(api.myOverview);
  const hub = useApi(api.hub);
  const connect = useApi(api.connectInfo);
  const allApps = (hub.data?.assets ?? []).filter((a) => a.kind === "app" && (a.available || a.owner_id === user?.id));
  const myApps = allApps.filter((a) => a.enabled);
  // 我做的应用（真实数据）：自己用的、分享出去的、在审核的
  const built = allApps.filter((a) => a.owner_id === user?.id);
  const o = overview.data;
  const quota = myKeys?.quota;
  const byName = (n: string) => plugins.find((p) => p.name === n);
  // 空卡不占位：加载中 / 出错时照常显示（LoadState 负责状态）
  const showInstalled = o?.installed.length !== 0;
  const showPicks = o?.picks.length !== 0;

  const copyInstall = async (name: string) => {
    const profile = connect.data?.profile || "web";
    if (!(await copyText(pluginAddCommand(name, profile)))) return notify(t("common.copyFailed"));
    notify(t("workbench.copiedInstall", { name, profile }));
  };

  return (
    <div>
      <section className="mb-6">
        <div className="relative max-w-xl">
          <h1 className="text-xl leading-7 font-semibold text-neutral-900">{t("workbench.title")}</h1>
          <p className="mt-1 text-[13px] text-neutral-600">{[user?.display_name || user?.username, user?.department].filter(Boolean).join(" · ")}</p>
          <div className="mt-4 flex flex-wrap items-center gap-x-5 gap-y-3">
            <PageLink
              page="apps"
              className={buttonCls("primary")}
            >
              {t("workbench.browseAll", { count: allApps.length })}
              <HoverArrow />
            </PageLink>
            <PageLink page="app-new" className="inline-flex h-9 items-center text-[13px] font-medium text-brand-600 hover:text-neutral-900">
              {t("workbench.shareNew")}
              <HoverArrow />
            </PageLink>
          </div>
        </div>
      </section>

      {/* 值为 0 的指标不占位（本月用量总是显示：额度说明在它下面） */}
      <StatStrip cols={Math.max(2, 1 + Number(quota?.active_keys !== 0) + Number(o?.installed.length !== 0) + Number(!hub.data || built.length > 0)) as 2 | 3 | 4}>
        <Stat
          label={t("workbench.tokensThisMonth")}
          value={quota ? formatTokens(quota.month_tokens) : noValue}
          hint={tokenHint(t, quota, keysError)}
        />
        {quota?.active_keys !== 0 && (
          <Stat
            label={t("workbench.myKeys")}
            value={quota ? quota.active_keys : noValue}
            hint={keysHint(t, quota, keysError)}
          />
        )}
        {o?.installed.length !== 0 && <Stat label={t("workbench.myInstalls")} value={o ? o.installed.length : noValue} hint={installsHint(t, o, overview.error)} />}
        {(!hub.data || built.length > 0) && (
          <Stat
            label={t("workbench.myContributions")}
            value={hub.data ? built.length : noValue}
            hint={hub.data ? t("workbench.contributionsReach", { count: built.reduce((n, a) => n + a.users, 0) }) : hub.error ? t("workbench.unavailable") : t("workbench.reading")}
          />
        )}
      </StatStrip>

      <AccessRequestsCard className="mt-4" />

      {/* 开发双卡：文档与样例的发现入口（位置在权限申请卡之后） */}
      {(can("extensions.develop") || can("plugins.manage")) && <DevCards className="mt-4" />}

      <div className="mt-4 grid grid-cols-[minmax(0,1fr)] gap-4 lg:grid-cols-[minmax(0,1fr)_380px]">
        <Card>
          <CardHeader
            title={t("workbench.myApps")}
            aside={
              <PageLink page="apps" className="font-medium text-brand-600 hover:text-brand-700 dark:text-brand-300 dark:hover:text-brand-200">
                {t("workbench.browseAll", { count: allApps.length })}
              </PageLink>
            }
          />
          <ul className="px-5 pb-2">
            {hub.data && myApps.length === 0 && (
              <li className="py-2 text-sm text-neutral-600">
                {t("apps.emptyEnabled")}{" "}
                <PageLink page="apps" className="font-medium text-brand-600 hover:text-brand-700 dark:text-brand-300 dark:hover:text-brand-200">
                  {t("workbench.browseAll", { count: allApps.length })}
                </PageLink>
              </li>
            )}
            {myApps.map((m) => (
              <li key={m.id} className="flex items-center gap-4 border-t border-neutral-100 py-3.5 first:border-t-0 first:pt-1">
                <div className="min-w-0 flex-1">
                  <Link to={`/assets/${m.id}`} className="text-neutral-900 hover:underline">
                    {m.spec.title}
                  </Link>
                  <div className="truncate text-sm text-neutral-600">{m.spec.description}</div>
                </div>
                <span className="hidden shrink-0 text-sm text-neutral-600 sm:block">{t("hub.uses", { count: m.uses })}</span>
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={async () => {
                    if (!(await copyText(`/${m.slug}`))) return notify(t("common.copyFailed"));
                    notify(t("apps.copied", { slug: m.slug }));
                  }}
                >
                  <Copy size={14} /> /{m.slug}
                </Button>
              </li>
            ))}
          </ul>
        </Card>

        <Card className="flex flex-col">
          <CardHeader
            title={t("workbench.built")}
            aside={
              <PageLink page="build" className="font-medium text-brand-600 hover:text-brand-700 dark:text-brand-300 dark:hover:text-brand-200">
                {t("workbench.builtCount", { count: built.length })}
              </PageLink>
            }
          />
          <LoadState loading={hub.loading && !hub.data} error={hub.data ? null : hub.error} onRetry={hub.reload}>
            <ul className="flex-1 px-5 pb-3">
              {hub.data && built.length === 0 && <li className="py-2 text-sm text-neutral-600">{t("workbench.nothingBuilt")}</li>}
              {built.slice(0, 6).map((a) => (
                <li key={a.id} className="border-t border-neutral-100 py-2.5 first:border-t-0 first:pt-1">
                  <div className="flex items-center gap-2">
                    <Link to={`/assets/${a.id}`} className="truncate text-neutral-900 hover:underline">
                      {a.spec.title}
                    </Link>
                    <span className="ml-auto shrink-0">
                      <BuildStateBadge a={a} />
                    </span>
                  </div>
                  <div className="text-sm text-neutral-600 tabular-nums">{t("build.uses", { uses: a.uses, users: a.users })}</div>
                </li>
              ))}
            </ul>
            {(o?.contributions.length ?? 0) > 0 && (
              <div className="border-t border-neutral-100 px-5 pt-3 pb-3">
                <div className="mb-1 text-xs font-medium text-neutral-500">{t("workbench.myPlugins")}</div>
                <ul>
                  {o!.contributions.map((p) => (
                    <li key={p.name} className="flex items-center gap-2 py-1 text-sm">
                      <Link to={pluginPath(p.name)} className="truncate text-neutral-900 hover:underline">
                        {p.title}
                      </Link>
                      <span className="ml-auto text-xs text-neutral-600 tabular-nums">
                        {p.status === "published" ? t("workbench.colleaguesUsing", { count: p.users }) : t("workbench.awaitingReview")}
                      </span>
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </LoadState>
          <div className="mt-auto px-5 pb-5">
            <PageLink
              page="app-new"
              className={buttonCls("secondary", "md", "w-full")}
            >
              {t("workbench.shareNew")}
            </PageLink>
          </div>
        </Card>
      </div>

      {(showInstalled || showPicks) && (
      <div className={cx("mt-4 grid grid-cols-[minmax(0,1fr)] gap-4", showInstalled && showPicks && "lg:grid-cols-[minmax(0,1fr)_380px]")}>
        {showInstalled && (
        <Card>
          <CardHeader
            title={t("workbench.installed")}
            aside={
              o &&
              (o.updates > 0 ? t("workbench.updatesAvailable", { count: o.updates }) : t("workbench.allUpToDate", { count: o.installed.length }))
            }
          />
          <LoadState loading={overview.loading && !o} error={o ? null : overview.error} onRetry={overview.reload}>
            <ul className="px-5 pb-2">
              {o?.installed.length === 0 && <li className="py-2 text-sm text-neutral-600">{t("workbench.nothingInstalled")}</li>}
              {o?.installed.map((i) => {
                const p = byName(i.name);
                return (
                  <li key={i.name} className="flex items-center gap-3 border-t border-neutral-100 py-3 first:border-t-0 first:pt-1">
                    <PluginIcon name={i.name} icon={p?.icon ?? null} size={32} />
                    <div className="min-w-0 flex-1">
                      <Link to={pluginPath(i.name)} className="text-neutral-900 hover:underline">
                        {i.title}
                      </Link>
                      <div className="truncate text-sm text-neutral-600">
                        {p ? (p.origin === "internal" ? t(`kinds.${kindOf(p)}`) : t("workbench.communityPlugin")) : i.name} · v{i.version}
                      </div>
                    </div>
                    {i.has_update ? (
                      <Button variant="secondary" size="sm" onClick={() => copyInstall(`${i.name}@${i.latest}`)}>
                        {t("workbench.updateTo", { version: i.latest })}
                      </Button>
                    ) : i.latest ? (
                      <span className="text-sm text-neutral-600">{t("workbench.latest")}</span>
                    ) : (
                      <Badge tone="amber">{t("workbench.unavailableNow")}</Badge>
                    )}
                  </li>
                );
              })}
            </ul>
            {o && o.installed.length > 0 && <p className="px-5 pb-4 text-xs text-neutral-500">{t("workbench.installedNote")}</p>}
          </LoadState>
        </Card>
        )}

        {showPicks && (
        <Card>
          <CardHeader
            title={
              o?.picks_scope === "department" && user?.department ? t("workbench.teamUsing", { department: user.department }) : t("workbench.companyUsing")
            }
          />
          <LoadState loading={overview.loading && !o} error={o ? null : overview.error} onRetry={overview.reload}>
            <ul className="px-5 pb-3">
              {o?.picks.length === 0 && <li className="py-2 text-sm text-neutral-600">{t("workbench.noPicks")}</li>}
              {o?.picks.map((p) => {
                const plugin = byName(p.name);
                return (
                  <li key={p.name} className="border-t border-neutral-100 py-2.5 first:border-t-0 first:pt-1">
                    <div className="flex items-center gap-2">
                      <Link to={pluginPath(p.name)} className="truncate text-neutral-900 hover:underline">
                        {p.title}
                      </Link>
                      {p.origin === "internal" && plugin && <Badge tone="brand">{t(`kinds.${kindOf(plugin)}`)}</Badge>}
                      <button
                        type="button"
                        onClick={() => copyInstall(p.name)}
                        className="ml-auto shrink-0 text-sm font-medium text-brand-600 hover:text-brand-700 dark:text-brand-300 dark:hover:text-brand-200"
                      >
                        {t("workbench.install")}
                      </button>
                    </div>
                    <div className="line-clamp-2 text-sm text-neutral-600">{p.description}</div>
                    <div className="text-xs text-neutral-500 tabular-nums">{t("workbench.teamUsers", { count: p.users })}</div>
                  </li>
                );
              })}
            </ul>
          </LoadState>
        </Card>
        )}
      </div>
      )}
    </div>
  );
}
