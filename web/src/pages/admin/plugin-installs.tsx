import { Fragment, useEffect, useRef, useState } from "react";
import { ChevronDown, ChevronRight, MonitorSmartphone } from "lucide-react";
import { useTranslation } from "react-i18next";
import { LoadState } from "../../components/api-ui";
import { Badge, Card, CardHeader, cx, Empty, inputBase, Segmented, Stat, StatStrip } from "../../components/ui";
import { api, formatTime, type PluginInstallSourceKind, type PluginInstallSummary } from "../../lib/api";
import { useApi } from "../../lib/use-api";

const kinds: PluginInstallSourceKind[] = ["official", "registry", "git", "path", "url", "other"];
type View = "all" | "unmanaged" | "outdated";

/** 插件管理页下方的「装机情况」：员工 DSH 上报的已装插件汇总（#379）。 */
export default function PluginInstallsCard() {
  const { t } = useTranslation();
  const [days, setDays] = useState("30");
  const [department, setDepartment] = useState("");
  const [applied, setApplied] = useState("");
  const [view, setView] = useState<View>("all");
  const [open, setOpen] = useState<string | null>(null);
  const stats = useApi(() => api.pluginInstalls({ days: Number(days), department: applied }));
  const reload = stats.reload;
  // 筛选条件变了重新拉；首次加载由 useApi 自己做。
  const first = useRef(true);
  useEffect(() => {
    if (first.current) {
      first.current = false;
      return;
    }
    reload();
  }, [days, applied, reload]);

  const list = (stats.data?.plugins ?? []).filter((p) =>
    view === "unmanaged" ? !p.managed && !p.official : view === "outdated" ? p.outdated_devices > 0 : true,
  );

  return (
    <Card className="mt-6">
      <CardHeader
        title={t("pluginInstalls.title")}
        aside={
          <div className="flex flex-wrap items-center gap-2">
            <form
              onSubmit={(e) => {
                e.preventDefault();
                setApplied(department.trim());
                setOpen(null);
              }}
            >
              <input
                className={cx(inputBase, "h-8 w-44")}
                placeholder={t("pluginInstalls.department")}
                value={department}
                onChange={(e) => setDepartment(e.target.value)}
              />
            </form>
            <select
              className={cx(inputBase, "h-8 w-28")}
              value={days}
              onChange={(e) => {
                setDays(e.target.value);
                setOpen(null);
              }}
            >
              {["7", "30", "90"].map((d) => (
                <option key={d} value={d}>
                  {t("pluginInstalls.window", { days: d })}
                </option>
              ))}
            </select>
          </div>
        }
      />
      <div className="space-y-4 px-5 pb-5">
        <p className="text-sm text-neutral-600">{t("pluginInstalls.desc")}</p>
        <LoadState loading={stats.loading && !stats.data} error={stats.error} onRetry={reload}>
          {stats.data && (
            <>
              <StatStrip cols={4}>
                <Stat label={t("pluginInstalls.statDevices")} value={stats.data.summary.devices} />
                <Stat label={t("pluginInstalls.statUsers")} value={stats.data.summary.users} />
                <Stat label={t("pluginInstalls.statPlugins")} value={stats.data.summary.plugins} />
                <Stat label={t("pluginInstalls.statUnmanaged")} value={stats.data.summary.unmanaged_plugins} />
              </StatStrip>
              {stats.data.plugins.length === 0 ? (
                <Empty icon={MonitorSmartphone} title={t("pluginInstalls.emptyTitle")}>
                  {t("pluginInstalls.empty")}
                </Empty>
              ) : (
                <>
                  <Segmented
                    value={view}
                    onChange={setView}
                    options={[
                      { value: "all", label: t("pluginInstalls.viewAll") },
                      { value: "unmanaged", label: t("pluginInstalls.viewUnmanaged") },
                      { value: "outdated", label: t("pluginInstalls.viewOutdated") },
                    ]}
                  />
                  <div className="overflow-x-auto">
                    <table className="tbl max-sm:min-w-[44rem]">
                      <thead>
                        <tr>
                          <th className="w-8 px-2 py-2.5" />
                          <th className="px-4 py-2.5">{t("pluginInstalls.colPlugin")}</th>
                          <th className="px-4 py-2.5">{t("pluginInstalls.colSource")}</th>
                          <th className="px-4 py-2.5 text-right">{t("pluginInstalls.colDevices")}</th>
                          <th className="px-4 py-2.5 text-right">{t("pluginInstalls.colEnabled")}</th>
                          <th className="px-4 py-2.5 text-right">{t("pluginInstalls.colOutdated")}</th>
                          <th className="px-4 py-2.5">{t("pluginInstalls.colVersions")}</th>
                        </tr>
                      </thead>
                      <tbody>
                        {list.map((p) => (
                          <Fragment key={p.name}>
                            <tr className="cursor-pointer" onClick={() => setOpen(open === p.name ? null : p.name)}>
                              <td className="px-2 py-2.5 text-neutral-500">
                                {open === p.name ? <ChevronDown className="size-4" /> : <ChevronRight className="size-4" />}
                              </td>
                              <td className="px-4 py-2.5">
                                <div className="flex items-center gap-2">
                                  <span className="font-medium text-neutral-900">{p.name}</span>
                                  {p.delivery === "auto" && <Badge tone="brand">{t("pluginInstalls.auto")}</Badge>}
                                </div>
                                {p.latest_version && (
                                  <div className="text-xs text-neutral-500">{t("pluginInstalls.latest", { version: p.latest_version })}</div>
                                )}
                              </td>
                              <td className="px-4 py-2.5">
                                <SourceBadge p={p} />
                              </td>
                              <td className="px-4 py-2.5 text-right tabular-nums">
                                {p.devices}
                                <span className="ml-1 text-xs text-neutral-500">{t("pluginInstalls.usersCount", { count: p.users })}</span>
                              </td>
                              <td className="px-4 py-2.5 text-right tabular-nums">{p.enabled_devices}</td>
                              <td className={cx("px-4 py-2.5 text-right tabular-nums", p.outdated_devices > 0 && "text-amber-700")}>
                                {p.latest_version ? p.outdated_devices : "—"}
                              </td>
                              <td className="max-w-72 px-4 py-2.5 text-sm text-neutral-600">
                                {p.versions
                                  .slice(0, 4)
                                  .map((v) => `${v.version || t("pluginInstalls.unknownVersion")} × ${v.devices}`)
                                  .join(" · ")}
                                {p.versions.length > 4 && " …"}
                              </td>
                            </tr>
                            {open === p.name && (
                              <tr>
                                <td colSpan={7} className="bg-neutral-50 px-4 py-3 dark:bg-white/[0.03]">
                                  <InstallDetail name={p.name} days={Number(days)} department={applied} />
                                </td>
                              </tr>
                            )}
                          </Fragment>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </>
              )}
            </>
          )}
        </LoadState>
      </div>
    </Card>
  );
}

function SourceBadge({ p }: { p: PluginInstallSummary }) {
  const { t } = useTranslation();
  if (p.managed) return <Badge tone="green">{t("pluginInstalls.sourceManaged")}</Badge>;
  if (p.official) return <Badge tone="slate">{t("pluginInstalls.sourceOfficial")}</Badge>;
  return <Badge tone="amber">{t("pluginInstalls.sourceUnmanaged")}</Badge>;
}

function InstallDetail({ name, days, department }: { name: string; days: number; department: string }) {
  const { t } = useTranslation();
  const detail = useApi(() => api.pluginInstalls({ name, days, department }));
  const rows = detail.data?.installs ?? [];
  return (
    <LoadState loading={detail.loading && !detail.data} error={detail.error} onRetry={detail.reload}>
      <table className="w-full text-sm">
        <thead className="text-left text-xs text-neutral-500">
          <tr>
            <th className="py-1.5 pr-4 font-medium">{t("pluginInstalls.colUser")}</th>
            <th className="py-1.5 pr-4 font-medium">{t("pluginInstalls.colDepartment")}</th>
            <th className="py-1.5 pr-4 font-medium">{t("pluginInstalls.colVersion")}</th>
            <th className="py-1.5 pr-4 font-medium">{t("pluginInstalls.colKind")}</th>
            <th className="py-1.5 pr-4 font-medium">{t("pluginInstalls.colClient")}</th>
            <th className="py-1.5 font-medium">{t("pluginInstalls.colReported")}</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={`${r.user_id}:${r.client_name}:${r.reported_at}`} className="border-t border-neutral-200/70">
              <td className="py-1.5 pr-4 text-neutral-900">{r.username}</td>
              <td className="py-1.5 pr-4 text-neutral-600">{r.department || "—"}</td>
              <td className="py-1.5 pr-4 tabular-nums">
                <span className={cx(r.outdated && "text-amber-700")}>{r.version || t("pluginInstalls.unknownVersion")}</span>
                {r.outdated && <span className="ml-1 text-xs text-amber-700">{t("pluginInstalls.outdated")}</span>}
                {!r.enabled && <span className="ml-1 text-xs text-neutral-500">{t("pluginInstalls.disabled")}</span>}
              </td>
              <td className="py-1.5 pr-4 text-neutral-600">{kinds.includes(r.source_kind) ? t(`pluginInstalls.kind.${r.source_kind}`) : r.source_kind}</td>
              <td className="max-w-56 truncate py-1.5 pr-4 text-neutral-600" title={r.last_host}>
                {r.client_name || "—"}
              </td>
              <td className="py-1.5 text-neutral-600 tabular-nums">{formatTime(r.reported_at)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </LoadState>
  );
}
