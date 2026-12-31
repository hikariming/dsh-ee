/** 工作流的接手卡片，和管理员的全公司列表与规则。 */
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Scope } from "../../lib/api";
import { useConfirm } from "../../lib/confirm";
import { formatDateTime } from "../../lib/format";
import { useStore } from "../../lib/store";
import { useAction, useApi } from "../../lib/use-api";
import { diffSpecs, wfApi, type Policy, type WorkflowSummary } from "../../lib/workflow";
import { ErrorNote, LoadState } from "../api-ui";
import { ScopeEditor } from "../scope-editor";
import { useScopeOptions } from "../scope-dialog";
import { Badge, Button, Card, Empty, Notice, Segmented, inputCls } from "../ui";
import { Item, NumberInput } from "./inputs";
import { Changes } from "./panels";
import { JsonBlock } from "./run-view";

/** 别人想把工作流转给我：看清哪些内容会用我的权限运行，再决定。 */
export function OfferCard({ id, onDone }: { id: number; onDone: () => void }) {
  const { t } = useTranslation();
  const { notify } = useStore();
  const live = useApi(() => wfApi.transfer(id));
  const { busy, run } = useAction();
  const x = live.data;
  const decide = async (accept: boolean) => {
    const r = await run(() => wfApi.resolveTransfer(x!, accept));
    if (!r.ok) notify(r.error);
    live.reload();
    onDone();
  };
  return (
    <Card className="mb-4 space-y-4 p-5" data-offer={id}>
      <LoadState loading={live.loading && !x} error={x ? null : live.error} onRetry={live.reload}>
        {x && (
          <>
            <div className="font-medium">{t("workflow.offer", { name: x.owner_name, workflow: x.name })}</div>
            <Notice tone="warn">{t("workflow.offerHint")}</Notice>
            <div className="text-[13px] text-neutral-600">{[t("workflow.offerCounts", { triggers: x.triggers, keys: x.keys }), x.site_access && `${t("workflow.panel.site")}：${t(`workflow.access_.${x.site_access}`)}`].filter(Boolean).join(" · ")}</div>
            {(x.versions ?? []).map((v) => (
              <details key={v.use}>
                <summary className="cursor-pointer text-[13px] font-medium">{t(`workflow.offerUse_.${v.use}`, { version: v.version })}</summary>
                <div className="mt-2 space-y-2">
                  <Changes list={diffSpecs(undefined, v.spec)} />
                  <JsonBlock label="JSON" value={v.spec} />
                </div>
              </details>
            ))}
            <div className="flex gap-2">
              <Button size="sm" variant="secondary" disabled={busy} onClick={() => void decide(true)}>
                {t("workflow.acceptOffer")}
              </Button>
              <Button size="sm" variant="danger" disabled={busy} onClick={() => void decide(false)}>
                {t("workflow.reject")}
              </Button>
            </div>
          </>
        )}
      </LoadState>
    </Card>
  );
}

function PolicyCard() {
  const { t } = useTranslation();
  const { notify } = useStore();
  const opts = useScopeOptions();
  const live = useApi(wfApi.policy);
  const [draft, setDraft] = useState<Policy | null>(null);
  const [error, setError] = useState<string | null>(null);
  const { busy, run } = useAction();
  const p = draft ?? live.data;
  const row = (key: "public_sites" | "api_keys") =>
    p && (
      <div role="group" aria-label={t(`workflow.policy_.${key}`)} className="space-y-1.5">
        <div className="text-[13px] font-medium">{t(`workflow.policy_.${key}`)}</div>
        <Segmented value={p[key] ? "on" : "off"} onChange={(v) => setDraft({ ...p, [key]: v === "on" })} options={[{ value: "on", label: t("workflow.allow") }, { value: "off", label: t("workflow.forbid") }]} />
        <p className="text-xs leading-5 text-neutral-500">{t(`workflow.policyHint_.${key}`)}</p>
      </div>
    );
  return (
    <Card className="p-5" data-policy>
      <LoadState loading={live.loading && !p} error={p ? null : live.error} onRetry={live.reload}>
        {p && (
          <div className="space-y-5">
            <h2 className="text-sm font-semibold">{t("workflow.policy")}</h2>
            <div role="group" aria-label={t("workflow.policy_.creators")} className="space-y-1.5">
              <div className="text-[13px] font-medium">{t("workflow.policy_.creators")}</div>
              <ScopeEditor value={p.creators} onChange={(creators: Scope) => setDraft({ ...p, creators })} roles={opts.roles} users={opts.users} departments={opts.departments} noneHint={t("workflow.policyNobody")} />
            </div>
            <div className="grid gap-5 sm:grid-cols-2">
              {row("public_sites")}
              {row("api_keys")}
            </div>
            <Item label={t("workflow.policy_.key_max_days")} hint={t("workflow.policyHint_.key_max_days")}>
              <NumberInput label={t("workflow.policy_.key_max_days")} min={0} max={3650} placeholder={t("workflow.unlimited")} value={p.key_max_days || undefined} onChange={(v) => setDraft({ ...p, key_max_days: v ?? 0 })} />
            </Item>
            {error && <ErrorNote>{error}</ErrorNote>}
            <Button
              size="sm"
              disabled={busy || !draft}
              onClick={async () => {
                const r = await run(() => wfApi.savePolicy(p));
                setError(r.ok ? null : r.error);
                if (!r.ok) return;
                notify(t("workflow.policySaved"));
                live.reload();
              }}
            >
              {t("common.save")}
            </Button>
          </div>
        )}
      </LoadState>
    </Card>
  );
}

function LiveSpec({ id }: { id: number }) {
  const live = useApi(() => wfApi.adminSpec(id));
  return (
    <LoadState loading={live.loading} error={live.error} onRetry={live.reload}>
      {live.data && <JsonBlock label={`v${live.data.version}`} value={live.data.spec} />}
    </LoadState>
  );
}

function AdminRow({ w, days, onDone }: { w: WorkflowSummary; days: number; onDone: () => void }) {
  const { t } = useTranslation();
  const confirm = useConfirm();
  const [open, setOpen] = useState<"suspend" | "transfer" | "spec" | null>(null);
  const [text, setText] = useState("");
  const [error, setError] = useState<string | null>(null);
  const { busy, run } = useAction();
  const act = async (fn: () => Promise<void>) => {
    const r = await run(fn);
    setError(r.ok ? null : r.error);
    if (!r.ok) return;
    setOpen(null);
    setText("");
    onDone();
  };
  const toggle = (k: "suspend" | "transfer" | "spec") => (setOpen(open === k ? null : k), setText(""), setError(null));
  const exposed = [
    w.shared_version > 0 && t("workflow.shared"),
    w.site_access && `${t("workflow.panel.site")}：${t(`workflow.access_.${w.site_access}`)}`,
    w.keys > 0 && t("workflow.keysCount", { count: w.keys }),
    w.triggers > 0 && t("workflow.triggersCount", { count: w.triggers }),
  ].filter(Boolean);
  return (
    <li className="space-y-3 border-t border-neutral-100 px-5 py-4 first:border-t-0" data-admin-workflow={w.id}>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
        <div className="min-w-0 flex-1 basis-60">
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-medium">{w.name}</span>
            {w.published_version > 0 ? <Badge tone="green">v{w.published_version}</Badge> : <Badge>{t("workflow.draft")}</Badge>}
            {w.suspended && <Badge tone="red">{t("workflow.suspended")}</Badge>}
            {!w.owner_active && <Badge tone="amber">{t("workflow.ownerGone")}</Badge>}
            {w.pending_owner && <Badge tone="amber">{t("workflow.transferPending", { name: w.pending_owner })}</Badge>}
          </div>
          <div className="mt-1 text-[13px] leading-5 text-neutral-600">
            {t("workflow.by", { name: w.owner_name })} · {t("workflow.usage", { days, runs: w.runs, failed: w.failed })}
            {w.last_run_at && ` · ${t("workflow.lastRun", { time: formatDateTime(w.last_run_at) })}`}
          </div>
          {exposed.length > 0 && <div className="text-xs leading-5 text-neutral-500">{exposed.join(" · ")}</div>}
          {w.suspended && w.suspend_note && <div className="text-xs leading-5 text-neutral-500">{w.suspend_note}</div>}
        </div>
        <div className="flex shrink-0 flex-wrap gap-2">
          {w.published_version > 0 && (
            <Button size="sm" variant="ghost" onClick={() => toggle("spec")}>
              {t("workflow.viewSpec")}
            </Button>
          )}
          <Button size="sm" variant="ghost" onClick={() => toggle("transfer")}>
            {t("workflow.transfer")}
          </Button>
          {w.suspended ? (
            <Button size="sm" variant="secondary" disabled={busy} onClick={() => void act(() => wfApi.suspend(w.id, false, ""))}>
              {t("workflow.resume")}
            </Button>
          ) : (
            <Button size="sm" variant="danger" onClick={() => toggle("suspend")}>
              {t("workflow.suspend")}
            </Button>
          )}
        </div>
      </div>
      {(open === "suspend" || open === "transfer") && (
        <form
          className="space-y-2"
          onSubmit={async (e) => {
            e.preventDefault();
            if (open === "transfer") return void act(() => wfApi.adminOffer(w.id, text));
            if (await confirm({ kind: "disable", description: t("workflow.suspendConfirm", { name: w.name }) })) void act(() => wfApi.suspend(w.id, true, text));
          }}
        >
          <p className="text-xs leading-5 text-neutral-500">{t(open === "suspend" ? "workflow.suspendConfirm" : "workflow.adminTransferHint", { name: w.name })}</p>
          <div className="flex gap-2">
            <input aria-label={t(open === "suspend" ? "workflow.suspendNote" : "workflow.nextOwner")} placeholder={t(open === "suspend" ? "workflow.suspendNote" : "workflow.nextOwner")} value={text} onChange={(e) => setText(e.target.value)} className={inputCls} />
            <Button size="sm" type="submit" variant={open === "suspend" ? "danger" : "secondary"} disabled={busy || (open === "transfer" && !text.trim())}>
              {t(open === "suspend" ? "workflow.confirmSuspend" : "workflow.offerTransfer")}
            </Button>
          </div>
        </form>
      )}
      {open === "spec" && <LiveSpec id={w.id} />}
      {error && <ErrorNote>{error}</ErrorNote>}
    </li>
  );
}

/** 管理员：全公司的工作流和规则。看不到草稿、运行内容和密钥。 */
export function WorkflowAdmin() {
  const { t } = useTranslation();
  const [search, setSearch] = useState("");
  const [query, setQuery] = useState("");
  return (
    <div className="space-y-4">
      <PolicyCard />
      <form
        className="flex max-w-md gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          setQuery(search.trim());
        }}
      >
        <input aria-label={t("workflow.searchAll")} placeholder={t("workflow.searchAll")} value={search} onChange={(e) => setSearch(e.target.value)} className={inputCls} />
        <Button size="sm" type="submit" variant="secondary">
          {t("workflow.search")}
        </Button>
      </form>
      <AdminList key={query} query={query} />
    </div>
  );
}

function AdminList({ query }: { query: string }) {
  const { t } = useTranslation();
  // 每一页从哪个编号往前翻；最后一个是当前页
  const [pages, setPages] = useState<number[]>([0]);
  const live = useApi(() => wfApi.adminList(query, pages[pages.length - 1]));
  const list = live.data?.workflows ?? [];
  const first = useRef(true);
  useEffect(() => {
    if (first.current) first.current = false;
    else live.reload();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pages]);
  return (
      <LoadState loading={live.loading && !live.data} error={live.data ? null : live.error} onRetry={live.reload}>
        <Card>
          {list.length === 0 ? (
            <Empty>{t("workflow.noMatch")}</Empty>
          ) : (
            <ul>
              {list.map((w) => (
                <AdminRow key={w.id} w={w} days={live.data!.days} onDone={live.reload} />
              ))}
            </ul>
          )}
        </Card>
        {(pages.length > 1 || live.data?.more) && (
          <div className="mt-3 flex gap-2">
            <Button size="sm" variant="secondary" disabled={pages.length === 1} onClick={() => setPages(pages.slice(0, -1))}>
              {t("workflow.prevPage")}
            </Button>
            <Button size="sm" variant="secondary" disabled={!live.data?.more} onClick={() => setPages([...pages, list[list.length - 1].id])}>
              {t("workflow.nextPage")}
            </Button>
          </div>
        )}
      </LoadState>
  );
}
