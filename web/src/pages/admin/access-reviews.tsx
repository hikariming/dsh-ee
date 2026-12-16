import { useEffect, useState } from "react";
import { Check, ClipboardCheck, Plus, RefreshCw, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { api, formatTime, type AccessReview, type AccessReviewItem } from "../../lib/api";
import { useAction, useApi } from "../../lib/use-api";
import { useConfirm } from "../../lib/confirm";
import { useStore } from "../../lib/store";
import { Empty, Badge, Button, Card, CardHeader, Field, inputCls, Notice, PageHeader, cx } from "../../components/ui";
import { LoadState } from "../../components/api-ui";

/** 访问评审：定期检查管理类角色，创建时快照角色分配，逐项保留或撤销，全部决定后关闭。 */
export default function AdminAccessReviews() {
  const { t } = useTranslation();
  const list = useApi(api.accessReviews);
  const [selectedId, setSelectedId] = useState<number | null>(null);

  useEffect(() => {
    if (selectedId === null && list.data?.length) setSelectedId(list.data[0].id);
  }, [list.data, selectedId]);

  const select = (id: number) => setSelectedId(id);
  const refreshAll = () => list.reload();

  return (
    <div data-testid="access-reviews-page">
      <PageHeader title={t("accessReviews.title")} desc={t("accessReviews.desc")} />
      <div className="space-y-5">
        <CreateReview
          onCreated={(review) => {
            setSelectedId(review.id);
            list.reload();
          }}
        />
        <div className="grid items-start gap-5 lg:grid-cols-[22rem_minmax(0,1fr)]">
          <Card data-testid="access-review-list">
            <CardHeader
              title={t("accessReviews.listTitle")}
              aside={
                <Button variant="secondary" size="sm" disabled={list.loading} onClick={list.reload}>
                  <RefreshCw size={14} /> {t("accessReviews.refresh")}
                </Button>
              }
            />
            <LoadState loading={list.loading && !list.data} error={list.error} onRetry={list.reload}>
              {!list.data || list.data.length === 0 ? (
                <Empty icon={ClipboardCheck} title={t("accessReviews.empty")}>
                  {t("accessReviews.emptyHint")}
                </Empty>
              ) : (
                <div className="overflow-x-auto">
                  <table className="tbl w-full text-sm">
                    <thead>
                      <tr>
                        <th className="px-3 py-2">{t("accessReviews.colTitle")}</th>
                        <th className="px-3 py-2">{t("accessReviews.colStatus")}</th>
                        <th className="px-3 py-2">{t("accessReviews.colProgress")}</th>
                        <th className="px-3 py-2" />
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-neutral-100">
                      {list.data.map((r) => (
                        <tr key={r.id} className={cx(selectedId === r.id && "bg-brand-50/60")}>
                          <td className="max-w-40 px-3 py-2.5">
                            <div className="truncate font-medium text-neutral-900" title={r.title}>
                              {r.title}
                            </div>
                            <div className="mt-0.5 text-xs text-neutral-500">{r.created_by_name || "—"} · {formatTime(r.created_at)}</div>
                          </td>
                          <td className="px-3 py-2.5">
                            <Badge tone={r.status === "open" ? "amber" : "slate"}>
                              {t(r.status === "open" ? "accessReviews.statusOpen" : "accessReviews.statusClosed")}
                            </Badge>
                          </td>
                          <td className="px-3 py-2.5 text-xs text-neutral-600">
                            {t("accessReviews.progress", { done: r.item_count - r.pending_count, total: r.item_count })}
                          </td>
                          <td className="px-3 py-2.5 text-right">
                            <Button variant="ghost" size="sm" onClick={() => select(r.id)}>
                              {t("accessReviews.view")}
                            </Button>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </LoadState>
          </Card>
          {selectedId === null ? (
            <Card>
              <Empty icon={ClipboardCheck} title={t("accessReviews.empty")}>
                {t("accessReviews.selectHint")}
              </Empty>
            </Card>
          ) : (
            <ReviewDetail key={selectedId} id={selectedId} onChanged={refreshAll} />
          )}
        </div>
      </div>
    </div>
  );
}

function CreateReview({ onCreated }: { onCreated: (review: AccessReview) => void }) {
  const { t } = useTranslation();
  const { notify } = useStore();
  const { busy, run } = useAction();
  const [scope, setScope] = useState<"privileged" | "all">("privileged");
  const [title, setTitle] = useState(() => t("accessReviews.defaultTitle", { month: new Date().toISOString().slice(0, 7) }));
  const create = async () => {
    const r = await run(() => api.createAccessReview({ title: title.trim(), scope }));
    if (!r.ok) return notify(r.error);
    notify(t("accessReviews.created"));
    setTitle(t("accessReviews.defaultTitle", { month: new Date().toISOString().slice(0, 7) }));
    onCreated(r.value);
  };
  return (
    <Card>
      <CardHeader title={t("accessReviews.newTitle")} />
      <div className="grid gap-4 px-5 pb-5 sm:grid-cols-[minmax(0,1fr)_14rem_auto] sm:items-end">
        <Field label={t("accessReviews.titleLabel")}>
          <input
            className={inputCls}
            value={title}
            placeholder={t("accessReviews.titlePlaceholder")}
            onChange={(e) => setTitle(e.target.value)}
          />
        </Field>
        <Field label={t("accessReviews.scopeLabel")} hint={scope === "privileged" ? t("accessReviews.scopePrivilegedHint") : t("accessReviews.scopeAllHint")}>
          <select className={inputCls} value={scope} onChange={(e) => setScope(e.target.value as "privileged" | "all")}>
            <option value="privileged">{t("accessReviews.scopePrivileged")}</option>
            <option value="all">{t("accessReviews.scopeAll")}</option>
          </select>
        </Field>
        <Button disabled={busy || !title.trim()} onClick={() => void create()}>
          <Plus size={14} /> {t("accessReviews.create")}
        </Button>
      </div>
    </Card>
  );
}

function ReviewDetail({ id, onChanged }: { id: number; onChanged: () => void }) {
  const { t } = useTranslation();
  const { notify } = useStore();
  const { busy, run } = useAction();
  const confirm = useConfirm();
  const detail = useApi(() => api.accessReview(id));
  const review = detail.data;
  if (!review) {
    return (
      <Card>
        <LoadState loading={detail.loading} error={detail.error} onRetry={detail.reload}>
          {null}
        </LoadState>
      </Card>
    );
  }
  const decide = async (item: AccessReviewItem, decision: "keep" | "revoke") => {
    if (decision === "revoke") {
      const ok = await confirm({
        kind: "removeRole",
        description: t("accessReviews.revokeConfirm", { user: item.display_name || item.username, role: item.role_name }),
      });
      if (!ok) return;
    }
    const r = await run(() => api.decideAccessReviewItem(id, item.id, decision));
    if (!r.ok) return notify(r.error);
    notify(t(decision === "keep" ? "accessReviews.keptMsg" : "accessReviews.revokedMsg", { user: item.display_name || item.username, role: item.role_name }));
    detail.reload();
    onChanged();
  };
  const close = async () => {
    const r = await run(() => api.closeAccessReview(id));
    if (!r.ok) return notify(r.error);
    notify(t("accessReviews.closed"));
    detail.reload();
    onChanged();
  };
  const done = review.item_count - review.pending_count;
  return (
    <Card data-testid="access-review-detail">
      <CardHeader
        title={review.title}
        aside={
          <span className="flex flex-wrap items-center gap-2">
            <Badge tone="brand">{t(review.scope === "privileged" ? "accessReviews.scopePrivileged" : "accessReviews.scopeAll")}</Badge>
            <Badge tone={review.status === "open" ? "amber" : "slate"}>
              {t(review.status === "open" ? "accessReviews.statusOpen" : "accessReviews.statusClosed")}
            </Badge>
          </span>
        }
      />
      <div className="space-y-4 px-5 pb-5">
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-neutral-600">
          <span>{t("accessReviews.createdMeta", { name: review.created_by_name || "—", time: formatTime(review.created_at) })}</span>
          {review.status === "closed" && review.closed_at && (
            <span>{t("accessReviews.closedMeta", { name: review.closed_by_name || "—", time: formatTime(review.closed_at) })}</span>
          )}
          <span className="ml-auto font-medium text-neutral-900">
            {t("accessReviews.progress", { done, total: review.item_count })}
          </span>
          {review.status === "open" && (
            <Button variant="secondary" size="sm" disabled={busy || review.pending_count > 0} onClick={() => void close()}>
              {t("accessReviews.close")}
            </Button>
          )}
        </div>
        {review.status === "open" && review.pending_count > 0 && (
          <Notice>{t("accessReviews.pendingNotice", { count: review.pending_count })}</Notice>
        )}
        {review.status === "closed" && <Notice tone="info">{t("accessReviews.closedNotice")}</Notice>}
        {review.status === "open" && review.pending_count === 0 && <Notice tone="info">{t("accessReviews.closeHint")}</Notice>}
        <div>
          <div className="mb-2 flex flex-wrap items-baseline justify-between gap-2">
            <h3 className="text-sm font-semibold text-neutral-900">{t("accessReviews.itemsTitle")}</h3>
            <p className="text-xs text-neutral-500">{t("accessReviews.itemsDesc")}</p>
          </div>
          {!review.items || review.items.length === 0 ? (
            <Empty icon={ClipboardCheck} title={t("accessReviews.noItems")} compact />
          ) : (
            <div className="overflow-x-auto">
              <table className="tbl w-full text-sm">
                <thead>
                  <tr>
                    <th className="px-3 py-2">{t("accessReviews.colUser")}</th>
                    <th className="px-3 py-2">{t("accessReviews.colRole")}</th>
                    <th className="px-3 py-2">{t("accessReviews.colDecision")}</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-neutral-100">
                  {review.items.map((item) => (
                    <tr key={item.id} data-review-item={item.id}>
                      <td className="px-3 py-2.5">
                        <div className="font-medium text-neutral-900">
                          {item.display_name || item.username}{" "}
                          <span className="text-xs font-normal text-neutral-500">@{item.username}</span>
                        </div>
                        <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-neutral-500">
                          <span>{item.department || "—"}</span>
                          <span>·</span>
                          <span>{sourceLabel(item.auth_source)}</span>
                          {item.disabled && <Badge tone="slate">{t("accessReviews.disabledBadge")}</Badge>}
                        </div>
                      </td>
                      <td className="px-3 py-2.5">
                        <div className="font-medium text-neutral-900">{item.role_name}</div>
                        <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-neutral-500">
                          <span className="font-mono">{item.role_code}</span>
                          {item.role_is_super && <Badge tone="red">{t("accessReviews.superBadge")}</Badge>}
                        </div>
                      </td>
                      <td className="px-3 py-2.5">
                        {item.decision === "pending" ? (
                          <span className="flex flex-wrap items-center gap-1.5">
                            <Button variant="secondary" size="sm" disabled={busy || review.status !== "open"} onClick={() => void decide(item, "keep")}>
                              <Check size={14} /> {t("accessReviews.keep")}
                            </Button>
                            <Button variant="ghost" size="sm" disabled={busy || review.status !== "open"} onClick={() => void decide(item, "revoke")}>
                              <X size={14} /> {t("accessReviews.revoke")}
                            </Button>
                          </span>
                        ) : (
                          <>
                            <Badge tone={item.decision === "keep" ? "green" : "red"}>
                              {t(item.decision === "keep" ? "accessReviews.kept" : "accessReviews.revoked")}
                            </Badge>
                            <div className="mt-1 text-xs text-neutral-500">
                              {t("accessReviews.decidedBy", { name: item.decided_by_name || "—", time: formatTime(item.decided_at) })}
                            </div>
                          </>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </div>
    </Card>
  );

  function sourceLabel(source: string) {
    switch (source) {
      case "local":
        return t("accessReviews.sourceLocal");
      case "ldap":
        return t("accessReviews.sourceLdap");
      case "oidc":
        return t("accessReviews.sourceOidc");
      default:
        return source;
    }
  }
}
