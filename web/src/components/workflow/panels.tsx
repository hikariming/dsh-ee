/** 编辑器右侧的管理面板：运行记录、版本、触发器、密钥、API 密钥、共享、对比测试、助手。 */
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { formatDateTime } from "../../lib/format";
import { useConfirm } from "../../lib/confirm";
import { useAction, useApi } from "../../lib/use-api";
import type { Scope } from "../../lib/api";
import { diffSpecs, isActive, stable, wfApi, type Catalog, type Change, type Json, type Layout, type ReportItem, type RunSummary, type SiteAccess, type Spec, type Trigger, type WfVersion, type Workflow } from "../../lib/workflow";
import { ErrorNote, LoadState } from "../api-ui";
import { Combobox } from "../pickers";
import { ScopeEditor } from "../scope-editor";
import { useScopeOptions } from "../scope-dialog";
import { Badge, Button, CopyBox, Notice, Segmented, Spinner, Toggle, cx, inputCls } from "../ui";
import { areaCls, Item, JsonInput, KeyValues, NumberInput, RemoveButton, Select } from "./inputs";
import { JsonBlock, RunView, StatusBadge } from "./run-view";

const rowCls = "flex items-center gap-2 border-t border-neutral-100 py-2.5 text-[13px] first:border-t-0";
const problem = (e: unknown) => (e instanceof Error ? e.message : String(e));

export function RunList({ runs, onOpen }: { runs: RunSummary[]; onOpen: (id: number) => void }) {
  const { t, i18n } = useTranslation();
  return (
    <ul>
      {runs.map((r) => {
        const source = `workflow.source_.${r.source}` as "workflow.source_.web";
        return (
          <li key={r.id} className="border-t border-neutral-100 first:border-t-0">
            <button type="button" onClick={() => onOpen(r.id)} className="flex w-full items-center gap-2 py-2.5 text-left text-[13px] hover:bg-neutral-50">
              <span className="kou-tabular w-14 shrink-0 text-neutral-500">#{r.id}</span>
              <StatusBadge status={r.status} />
              <span className="min-w-0 flex-1 truncate text-xs text-neutral-500">
                {i18n.exists(source) ? String(t(source)) : r.source}
                {r.version > 0 && ` · v${r.version}`}
                {r.error && ` · ${r.error}`}
              </span>
              <span className="shrink-0 text-xs text-neutral-500">{formatDateTime(r.created_at)}</span>
            </button>
          </li>
        );
      })}
    </ul>
  );
}

export function RunsPanel({ wf, layout, onOpen }: { wf: Workflow; layout: Layout; onOpen?: (id: number) => void }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState<number | null>(null);
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const [more, setMore] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const load = async (before?: number) => {
    try {
      const list = await wfApi.runs({ workflow: wf.id, before });
      setRuns((r) => (before ? [...r, ...list] : list));
      setMore(list.length === 30);
    } catch (e) {
      setError(problem(e));
    }
  };
  useEffect(() => void load(), [wf.id]);
  if (open !== null)
    return (
      <div className="space-y-3">
        <Button size="sm" variant="ghost" onClick={() => setOpen(null)}>
          ← {t("workflow.panel.runs")}
        </Button>
        <RunView id={open} layout={layout} />
      </div>
    );
  return (
    <div>
      {error && <ErrorNote>{error}</ErrorNote>}
      {!error && runs.length === 0 && <p className="text-[13px] text-neutral-500">{t("workflow.noRuns")}</p>}
      <RunList runs={runs} onOpen={onOpen ?? setOpen} />
      {more && (
        <Button size="sm" variant="ghost" onClick={() => void load(runs.at(-1)!.id)}>
          {t("workflow.more")}
        </Button>
      )}
    </div>
  );
}

export function Changes({ list, layout }: { list: Change[]; layout?: Layout }) {
  const { t } = useTranslation();
  if (list.length === 0) return <p className="text-[13px] text-neutral-500">{t("workflow.noChanges")}</p>;
  return (
    <ul className="space-y-1 text-[13px]">
      {list.map((c) => (
        <li key={c.id} className="flex items-center gap-2">
          <Badge tone={c.kind === "removed" ? "red" : c.kind === "added" ? "brand" : "amber"}>{t(`workflow.change.${c.kind}`)}</Badge>
          <span className="min-w-0 truncate">{layout?.[c.id]?.title || c.id}</span>
        </li>
      ))}
    </ul>
  );
}

export function VersionsPanel({ wf, spec, layout, onRestore }: { wf: Workflow; spec: Spec; layout: Layout; onRestore: (v: WfVersion) => void }) {
  const { t } = useTranslation();
  const list = useApi(() => wfApi.versions(wf.id));
  const [open, setOpen] = useState<WfVersion | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => list.reload(), [wf.published_version]);
  return (
    <LoadState loading={list.loading && !list.data} error={list.data ? null : list.error} onRetry={list.reload}>
      {list.data?.length === 0 && <p className="text-[13px] text-neutral-500">{t("workflow.noVersions")}</p>}
      {error && <ErrorNote>{error}</ErrorNote>}
      <ul>
        {(list.data ?? []).map((v) => (
          <li key={v.version} className="border-t border-neutral-100 py-2.5 first:border-t-0">
            <button
              type="button"
              aria-expanded={open?.version === v.version}
              className="flex w-full items-center gap-2 text-left text-[13px]"
              onClick={() => (open?.version === v.version ? setOpen(null) : void wfApi.version(wf.id, v.version).then(setOpen, (e) => setError(problem(e))))}
            >
              <span className="font-medium text-neutral-900">v{v.version}</span>
              {v.version === wf.published_version && <Badge tone="green">{t("workflow.live")}</Badge>}
              {v.version === wf.shared_version && <Badge>{t("workflow.shared")}</Badge>}
              <span className="ml-auto text-xs text-neutral-500">{formatDateTime(v.created_at)}</span>
            </button>
            {v.note && <div className="mt-1 text-xs text-neutral-600">{v.note}</div>}
            {open?.version === v.version && open.spec && (
              <div className="mt-2 space-y-3 rounded-md bg-neutral-50 p-3">
                <div className="text-xs text-neutral-500">{t("workflow.sinceVersion")}</div>
                <Changes list={diffSpecs(open.spec, spec)} layout={{ ...open.layout, ...layout }} />
                <Button size="sm" variant="secondary" onClick={() => onRestore(open)}>
                  {t("workflow.restore")}
                </Button>
              </div>
            )}
          </li>
        ))}
      </ul>
    </LoadState>
  );
}

function TriggerForm({ value, onSave, onCancel, busy }: { value: Partial<Trigger>; onSave: (t: Pick<Trigger, "kind" | "name" | "config" | "enabled"> & { id?: number }) => void; onCancel: () => void; busy: boolean }) {
  const { t } = useTranslation();
  const [kind, setKind] = useState<Trigger["kind"]>(value.kind ?? "schedule");
  const [name, setName] = useState(value.name ?? "");
  const [cron, setCron] = useState(value.config?.cron ?? "0 9 * * 1-5");
  const [zone, setZone] = useState(value.config?.timezone ?? (Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC"));
  const [inputs, setInputs] = useState<Record<string, Json>>(value.config?.inputs ?? {});
  return (
    <form
      className="space-y-4 rounded-md border border-neutral-200 p-3"
      onSubmit={(e) => {
        e.preventDefault();
        const extra = Object.keys(inputs).length ? { inputs } : {};
        onSave({ id: value.id, kind, name, enabled: value.enabled ?? true, config: kind === "schedule" ? { cron, timezone: zone, ...extra } : extra });
      }}
    >
      {!value.id && (
        <Item label={t("workflow.type")}>
          <Select label={t("workflow.type")} value={kind} onChange={(v) => setKind(v as Trigger["kind"])} options={[{ value: "schedule", label: t("workflow.schedule") }, { value: "webhook", label: "Webhook" }]} />
        </Item>
      )}
      <Item label={t("workflow.name")}>
        <input aria-label={t("workflow.triggerName")} value={name} onChange={(e) => setName(e.target.value)} className={inputCls} />
      </Item>
      {kind === "schedule" && (
        <>
          <Item label={t("workflow.cron")} hint={t("workflow.cronHint")}>
            <input aria-label={t("workflow.cron")} value={cron} onChange={(e) => setCron(e.target.value)} className={cx(inputCls, "font-mono")} />
          </Item>
          <Item label={t("workflow.timezone")}>
            <input aria-label={t("workflow.timezone")} value={zone} onChange={(e) => setZone(e.target.value)} className={inputCls} />
          </Item>
        </>
      )}
      <Item label={t("workflow.inputs")} hint={kind === "webhook" ? t("workflow.hookInputs", { body: "{{body.x}}", query: "{{query.x}}", headers: "{{headers.x}}" }) : undefined}>
        <KeyValues label={t("workflow.inputs")} add={t("workflow.addRow")} value={inputs} onChange={setInputs} />
      </Item>
      <div className="flex gap-2">
        <Button size="sm" type="submit" disabled={busy || !name.trim()}>
          {t("common.save")}
        </Button>
        <Button size="sm" type="button" variant="ghost" onClick={onCancel}>
          {t("common.cancel")}
        </Button>
      </div>
    </form>
  );
}

export function TriggersPanel({ wf }: { wf: Workflow }) {
  const { t } = useTranslation();
  const confirm = useConfirm();
  const list = useApi(() => wfApi.triggers(wf.id));
  const [edit, setEdit] = useState<Partial<Trigger> | null>(null);
  const [url, setUrl] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const { busy, run } = useAction();
  const save = async (v: Pick<Trigger, "kind" | "name" | "config" | "enabled"> & { id?: number }) => {
    const r = await run(() => wfApi.saveTrigger(wf.id, v));
    setError(r.ok ? null : r.error);
    if (!r.ok) return;
    if (r.value.url) setUrl(r.value.url);
    setEdit(null);
    list.reload();
  };
  return (
    <div className="space-y-4">
      {wf.published_version === 0 && <Notice tone="warn">{t("workflow.needPublish")}</Notice>}
      <p className="text-xs leading-5 text-neutral-500">{t("workflow.triggersHint")}</p>
      {url && (
        <Notice tone="success">
          <p className="mb-2">{t("workflow.hookOnce")}</p>
          <CopyBox wrap text={url} />
        </Notice>
      )}
      {error && <ErrorNote>{error}</ErrorNote>}
      {edit ? (
        <TriggerForm key={edit.id ?? 0} value={edit} busy={busy} onSave={(v) => void save(v)} onCancel={() => setEdit(null)} />
      ) : (
        <Button size="sm" variant="secondary" onClick={() => setEdit({})}>
          {t("workflow.addTrigger")}
        </Button>
      )}
      <LoadState loading={list.loading && !list.data} error={list.data ? null : list.error} onRetry={list.reload}>
        <ul>
          {(list.data ?? []).map((x) => (
            <li key={x.id} className={rowCls}>
              <button type="button" className="min-w-0 flex-1 text-left" onClick={() => setEdit(x)}>
                <span className="block truncate font-medium text-neutral-900">{x.name}</span>
                <span className="block truncate text-xs text-neutral-500">
                  {x.kind === "schedule" ? `${x.config.cron} · ${x.config.timezone || "UTC"}` : "Webhook"}
                  {x.enabled && x.next_run_at && ` · ${t("workflow.nextRun", { time: formatDateTime(x.next_run_at) })}`}
                </span>
                {x.last_error && <span className="block truncate text-xs text-red-600">{x.last_error}</span>}
              </button>
              <label className="flex items-center">
                <span className="sr-only">{t("workflow.enableTrigger", { name: x.name })}</span>
                <Toggle checked={x.enabled} disabled={busy} onChange={(enabled) => void save({ ...x, enabled })} />
              </label>
              <RemoveButton
                onClick={async () => {
                  if (!(await confirm({ kind: "delete", description: t("workflow.deleteTriggerHint", { name: x.name }) }))) return;
                  const r = await run(() => wfApi.deleteTrigger(wf.id, x.id));
                  setError(r.ok ? null : r.error);
                  list.reload();
                }}
              />
            </li>
          ))}
        </ul>
      </LoadState>
    </div>
  );
}

export function SecretsPanel({ wf, onChanged }: { wf: Workflow; onChanged: () => void }) {
  const { t } = useTranslation();
  const confirm = useConfirm();
  const list = useApi(() => wfApi.secrets(wf.id));
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const [error, setError] = useState<string | null>(null);
  const { busy, run } = useAction();
  const act = async (fn: () => Promise<void>) => {
    const r = await run(fn);
    setError(r.ok ? null : r.error);
    list.reload();
    onChanged();
    return r.ok;
  };
  return (
    <div className="space-y-4">
      <p className="text-xs leading-5 text-neutral-500">{t("workflow.secretsHint", { ref: "{{secret.NAME}}" })}</p>
      <form
        className="flex flex-wrap items-end gap-2"
        onSubmit={async (e) => {
          e.preventDefault();
          if (await act(() => wfApi.saveSecret(wf.id, name.trim(), value))) {
            setName("");
            setValue("");
          }
        }}
      >
        <input aria-label={t("workflow.secretName")} placeholder={t("workflow.secretName")} value={name} autoComplete="off" onChange={(e) => setName(e.target.value)} className={cx(inputCls, "font-mono")} />
        <input aria-label={t("workflow.secretValue")} placeholder={t("workflow.secretValue")} type="password" autoComplete="new-password" value={value} onChange={(e) => setValue(e.target.value)} className={inputCls} />
        <Button size="sm" type="submit" variant="secondary" disabled={busy || !name.trim() || !value}>
          {t("common.save")}
        </Button>
      </form>
      {error && <ErrorNote>{error}</ErrorNote>}
      <ul>
        {(list.data ?? []).map((s) => (
          <li key={s.name} className={rowCls}>
            <span className="min-w-0 flex-1 truncate font-mono">{s.name}</span>
            <span className="font-mono text-xs text-neutral-500">{s.hint}</span>
            <RemoveButton onClick={async () => (await confirm({ kind: "delete", description: t("workflow.deleteSecretHint", { name: s.name }) })) && void act(() => wfApi.deleteSecret(wf.id, s.name))} />
          </li>
        ))}
      </ul>
    </div>
  );
}

export function KeysPanel({ wf }: { wf: Workflow }) {
  const { t } = useTranslation();
  const confirm = useConfirm();
  const list = useApi(() => wfApi.keys(wf.id));
  const [name, setName] = useState("");
  const [existing, setExisting] = useState("");
  const [limits, setLimits] = useState<{ days?: number; rate?: number; ips: string }>({ ips: "" });
  const [secret, setSecret] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const { busy, run } = useAction();
  const base = `${location.origin}/v1`;
  const example =
    wf.mode === "chat"
      ? `curl ${base}/chat-messages \\\n  -H 'Authorization: Bearer app-…' -H 'Content-Type: application/json' \\\n  -d '{"query":"…","inputs":{},"response_mode":"streaming","user":"u1"}'`
      : `curl ${base}/workflows/run \\\n  -H 'Authorization: Bearer app-…' -H 'Content-Type: application/json' \\\n  -d '{"inputs":{},"response_mode":"blocking","user":"u1"}'`;
  return (
    <div className="space-y-4">
      {wf.published_version === 0 && <Notice tone="warn">{t("workflow.needPublish")}</Notice>}
      <p className="text-xs leading-5 text-neutral-500">{t("workflow.keysHint")}</p>
      <CopyBox text={example} />
      <form
        className="space-y-2"
        onSubmit={async (e) => {
          e.preventDefault();
          const r = await run(() => wfApi.createKey(wf.id, name, existing, { days: limits.days ?? 0, per_minute: limits.rate ?? 0, allow_ips: limits.ips.split(/[\s,，]+/).filter(Boolean) }));
          setError(r.ok ? null : r.error);
          if (!r.ok) return;
          setSecret(existing.trim() ? null : r.value.secret);
          setName("");
          setExisting("");
          list.reload();
        }}
      >
        <input aria-label={t("workflow.keyName")} placeholder={t("workflow.keyName")} value={name} onChange={(e) => setName(e.target.value)} className={inputCls} />
        <input aria-label={t("workflow.existingKey")} placeholder={t("workflow.existingKey")} type="password" autoComplete="new-password" value={existing} onChange={(e) => setExisting(e.target.value)} className={inputCls} />
        <div className="flex flex-wrap gap-3">
          <Item label={t("workflow.keyDays")}>
            <NumberInput label={t("workflow.keyDays")} min={0} max={3650} placeholder={t("workflow.unlimited")} value={limits.days} onChange={(days) => setLimits({ ...limits, days })} />
          </Item>
          <Item label={t("workflow.keyRate")}>
            <NumberInput label={t("workflow.keyRate")} min={0} max={100000} placeholder={t("workflow.unlimited")} value={limits.rate} onChange={(rate) => setLimits({ ...limits, rate })} />
          </Item>
        </div>
        <input aria-label={t("workflow.keyIps")} placeholder={t("workflow.keyIpsHint")} value={limits.ips} onChange={(e) => setLimits({ ...limits, ips: e.target.value })} className={inputCls} />
        <Button size="sm" type="submit" variant="secondary" disabled={busy || !name.trim()}>
          {t("workflow.createKey")}
        </Button>
      </form>
      {secret && (
        <Notice tone="success">
          <p className="mb-2">{t("workflow.keyOnce")}</p>
          <CopyBox wrap text={secret} />
        </Notice>
      )}
      {error && <ErrorNote>{error}</ErrorNote>}
      <ul>
        {(list.data ?? []).map((k) => (
          <li key={k.id} className={rowCls}>
            <span className="min-w-0 flex-1">
              <span className="block truncate">{k.name}</span>
              <span className="block text-xs break-all text-neutral-500">
                {[
                  k.expires_at && t(new Date(k.expires_at) > new Date() ? "workflow.keyUntil" : "workflow.keyExpired", { time: formatDateTime(k.expires_at) }),
                  k.per_minute > 0 && t("workflow.keyPerMinute", { n: k.per_minute }),
                  k.allow_ips?.join("、"),
                  k.last_used_at ? t("workflow.keyUsed", { time: formatDateTime(k.last_used_at) }) : t("workflow.keyUnused"),
                ].filter(Boolean).join(" · ")}
              </span>
            </span>
            <span className="font-mono text-xs text-neutral-500">{k.hint}</span>
            <RemoveButton
              onClick={async () => {
                if (!(await confirm({ kind: "revokeKey", description: t("workflow.deleteKeyHint", { name: k.name }) }))) return;
                const r = await run(() => wfApi.deleteKey(wf.id, k.id));
                setError(r.ok ? null : r.error);
                list.reload();
              }}
            />
          </li>
        ))}
      </ul>
    </div>
  );
}

export function SharePanel({ wf, onChanged }: { wf: Workflow; onChanged: () => void }) {
  const { t } = useTranslation();
  const opts = useScopeOptions();
  const [scope, setScope] = useState<Scope>(wf.pending_scope ?? (wf.shared_version > 0 ? wf.scope : { all: true, departments: [], roles: [], users: [] }));
  const [error, setError] = useState<string | null>(null);
  const { busy, run } = useAction();
  const act = async (fn: () => Promise<void>) => {
    const r = await run(fn);
    setError(r.ok ? null : r.error);
    if (r.ok) onChanged();
  };
  if (wf.published_version === 0) return <Notice tone="warn">{t("workflow.needPublish")}</Notice>;
  return (
    <div className="space-y-4">
      <p className="text-xs leading-5 text-neutral-500">{t("workflow.shareHint")}</p>
      {wf.shared_version > 0 && <Notice tone="success">{t("workflow.sharedNow", { version: wf.shared_version })}</Notice>}
      {!!wf.pending_version && <Notice>{t("workflow.sharePending", { version: wf.pending_version })}</Notice>}
      {!wf.pending_version && wf.share_note && <Notice tone="warn">{t("workflow.shareNote", { note: wf.share_note })}</Notice>}
      <ScopeEditor value={scope} onChange={setScope} roles={opts.roles} users={opts.users} departments={opts.departments} noneHint={t("workflow.shareNobody")} />
      {error && <ErrorNote>{error}</ErrorNote>}
      <div className="flex flex-wrap gap-2">
        <Button size="sm" variant="secondary" disabled={busy} onClick={() => void act(() => wfApi.share(wf.id, wf.published_version, scope))}>
          {t("workflow.requestShare", { version: wf.published_version })}
        </Button>
        {(wf.shared_version > 0 || !!wf.pending_version) && (
          <Button size="sm" variant="danger" disabled={busy} onClick={() => void act(() => wfApi.unshare(wf.id))}>
            {t("workflow.stopShare")}
          </Button>
        )}
      </div>
    </div>
  );
}

/** 协作者和转让。协作者能改草稿，发布仍由所有者决定。 */
export function MembersPanel({ wf }: { wf: Workflow }) {
  const { t } = useTranslation();
  const confirm = useConfirm();
  const live = useApi(() => wfApi.members(wf.id));
  const [who, setWho] = useState("");
  const [next, setNext] = useState("");
  const [error, setError] = useState<string | null>(null);
  const { busy, run } = useAction();
  const act = async (fn: () => Promise<unknown>, done?: () => void) => {
    const r = await run(fn);
    setError(r.ok ? null : r.error);
    if (r.ok) done?.();
    live.reload();
  };
  const pending = live.data?.pending_owner;
  return (
    <LoadState loading={live.loading && !live.data} error={live.data ? null : live.error} onRetry={live.reload}>
      <div className="space-y-6">
        <section className="space-y-3">
          <p className="text-xs leading-5 text-neutral-500">{t("workflow.membersHint")}</p>
          <ul data-members>
            {(live.data?.collaborators ?? []).map((m) => (
              <li key={m.id} className={rowCls}>
                <span className="min-w-0 flex-1 truncate">
                  {m.name} <span className="text-neutral-500">{m.username}</span>
                </span>
                <RemoveButton onClick={() => void act(() => wfApi.removeMember(wf.id, m.id))} />
              </li>
            ))}
          </ul>
          <form
            className="flex gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              void act(() => wfApi.addMember(wf.id, who), () => setWho(""));
            }}
          >
            <input aria-label={t("workflow.memberName")} placeholder={t("workflow.memberName")} value={who} onChange={(e) => setWho(e.target.value)} className={inputCls} />
            <Button size="sm" type="submit" variant="secondary" disabled={busy || !who.trim()}>
              {t("workflow.addMember")}
            </Button>
          </form>
        </section>
        <section className="space-y-3">
          <h3 className="text-[13px] font-medium">{t("workflow.transfer")}</h3>
          <p className="text-xs leading-5 text-neutral-500">{t("workflow.transferHint")}</p>
          {pending ? (
            <>
              <Notice>{t("workflow.transferPending", { name: pending.name })}</Notice>
              <Button size="sm" variant="secondary" disabled={busy} onClick={() => void act(() => wfApi.cancelOffer(wf.id))}>
                {t("workflow.cancelTransfer")}
              </Button>
            </>
          ) : (
            <form
              className="flex gap-2"
              onSubmit={async (e) => {
                e.preventDefault();
                if (await confirm({ kind: "run", description: t("workflow.transferConfirm", { name: next.trim() }) })) void act(() => wfApi.offer(wf.id, next), () => setNext(""));
              }}
            >
              <input aria-label={t("workflow.nextOwner")} placeholder={t("workflow.nextOwner")} value={next} onChange={(e) => setNext(e.target.value)} className={inputCls} />
              <Button size="sm" type="submit" variant="secondary" disabled={busy || !next.trim()}>
                {t("workflow.transfer")}
              </Button>
            </form>
          )}
        </section>
        {error && <ErrorNote>{error}</ErrorNote>}
      </div>
    </LoadState>
  );
}

/** 网页：选谁能打开。免登录的还能嵌进别的网站。要管理员批准，固定用批准的那个版本。 */
export function SitePanel({ wf }: { wf: Workflow }) {
  const { t } = useTranslation();
  const confirm = useConfirm();
  const live = useApi(() => wfApi.site(wf.id));
  const opts = useScopeOptions();
  const [draft, setDraft] = useState<{ origins: string; limit?: number; access: SiteAccess; scope: Scope } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const { busy, run } = useAction();
  const site = live.data?.site;
  const url = live.data?.url ?? "";
  const form = draft ?? { origins: ((site?.pending_version ? site.pending_origins : site?.origins) ?? []).join("\n"), limit: (site?.pending_version ? site.pending_limit : site?.daily_limit) || 500,
    access: (site?.pending_version ? site.pending_access : site?.access) ?? "org",
    scope: (site?.pending_version ? site.pending_scope : site?.scope) ?? { all: false, departments: [], roles: [], users: [] },
  };
  const act = async (fn: () => Promise<unknown>) => {
    const r = await run(fn);
    setError(r.ok ? null : r.error);
    if (r.ok) {
      setDraft(null);
      live.reload();
    }
  };
  if (wf.published_version === 0) return <Notice tone="warn">{t("workflow.needPublish")}</Notice>;
  return (
    <LoadState loading={live.loading && !live.data} error={live.data ? null : live.error} onRetry={live.reload}>
      <div className="space-y-4">
        <p className="text-xs leading-5 text-neutral-500">{t("workflow.siteHint")}</p>
        {!!site?.version && (
          <>
            <Notice tone="success">
              {t("workflow.siteLive", { version: site.version, limit: site.daily_limit })} {t(`workflow.access_.${site.access}`)}
            </Notice>
            <Item label={t("workflow.siteUrl")}>
              <CopyBox wrap text={url} />
            </Item>
            {!!site.origins?.length && (
              <Item label={t("workflow.siteEmbed")} hint={site.origins.join("、")}>
                <CopyBox wrap text={`<iframe src="${url}" title="${wf.name.replace(/[&"<>]/g, (c) => `&#${c.charCodeAt(0)};`)}" style="width:100%;height:640px;border:0"></iframe>`} />
              </Item>
            )}
          </>
        )}
        {!!site?.pending_version && <Notice>{t("workflow.sitePending", { version: site.pending_version })}</Notice>}
        {!!site && !site.pending_version && site.note && <Notice tone="warn">{t("workflow.shareNote", { note: site.note })}</Notice>}
        <div role="group" aria-label={t("workflow.access")} className="space-y-2">
          <div className="text-[13px] font-medium">{t("workflow.access")}</div>
          <Segmented value={form.access} onChange={(access) => setDraft({ ...form, access })} options={(["org", "scope", "public"] as const).map((value) => ({ value, label: t(`workflow.access_.${value}`) }))} />
          <p className="text-xs leading-5 text-neutral-500">{t(`workflow.accessHint_.${form.access}`)}</p>
          {form.access === "scope" && <ScopeEditor value={form.scope} onChange={(scope) => setDraft(scope.all ? { ...form, access: "org" } : { ...form, scope })} roles={opts.roles} users={opts.users} departments={opts.departments} noneHint={t("workflow.accessNobody")} />}
        </div>
        {form.access === "public" && <Item label={t("workflow.siteOrigins")} hint={t("workflow.siteOriginsHint")}>
          <textarea aria-label={t("workflow.siteOrigins")} rows={3} placeholder="https://www.example.com" value={form.origins} onChange={(e) => setDraft({ ...form, origins: e.target.value })} className={areaCls} />
        </Item>}
        <Item label={t("workflow.siteLimit")} hint={t("workflow.siteLimitHint")}>
          <NumberInput label={t("workflow.siteLimit")} min={1} max={100000} value={form.limit} onChange={(limit) => setDraft({ ...form, limit })} />
        </Item>
        {error && <ErrorNote>{error}</ErrorNote>}
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="secondary" disabled={busy || !form.limit} onClick={() => void act(() => wfApi.requestSite(wf.id, { version: wf.published_version, origins: form.access === "public" ? form.origins.split("\n").map((x) => x.trim()).filter(Boolean) : [], daily_limit: form.limit!, access: form.access, scope: form.scope }))}>
            {t("workflow.requestSite", { version: wf.published_version })}
          </Button>
          {site && (
            <Button
              size="sm"
              variant="danger"
              disabled={busy}
              onClick={async () => {
                if (await confirm({ kind: "disable", description: t("workflow.closeSiteHint") })) void act(() => wfApi.closeSite(wf.id));
              }}
            >
              {t("workflow.closeSite")}
            </Button>
          )}
        </div>
      </div>
    </LoadState>
  );
}

interface Case {
  inputs: Record<string, Json>;
  outputs?: Json;
}
interface CaseResult {
  run: number;
  status: string;
  outputs: Json;
  error: string;
}

/** 等一次运行结束，最多等 10 分钟；停下来等人处理也算结束。 */
async function settled(id: number, stopped: () => boolean): Promise<CaseResult> {
  for (const until = Date.now() + 600_000; Date.now() < until && !stopped(); await new Promise((r) => setTimeout(r, 700))) {
    const { run } = await wfApi.detail(id);
    if (!isActive(run.status)) return { run: id, status: run.status, outputs: run.outputs as Json, error: run.error };
  }
  return { run: id, status: "running", outputs: null, error: "" };
}

/** 对比测试：拿旧系统的输入和输出，逐条跑草稿，看结果差在哪。 */
export function TestsPanel({ wf, layout, beforeRun }: { wf: Workflow; layout: Layout; beforeRun: () => Promise<boolean> }) {
  const { t } = useTranslation();
  const [cases, setCases] = useState<Case[]>([{ inputs: {}, outputs: {} }]);
  const [results, setResults] = useState<(CaseResult | null)[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [open, setOpen] = useState<number | null>(null);
  const [stop] = useState({ on: false });
  useEffect(() => {
    stop.on = false; // 严格模式下会先卸载再挂上
    return () => {
      stop.on = true;
    };
  }, [stop]);
  if (wf.mode === "chat") return <Notice>{t("workflow.testsChat")}</Notice>;
  const valid = Array.isArray(cases) && cases.length > 0 && cases.length <= 50 && cases.every((c) => c && typeof c.inputs === "object" && c.inputs !== null);
  const same = (i: number) => cases[i]?.outputs === undefined || stable(results[i]?.outputs) === stable(cases[i].outputs);
  const start = async () => {
    setBusy(true);
    setError(null);
    setResults([]);
    setOpen(null);
    try {
      if (await beforeRun())
        for (let i = 0; i < cases.length && !stop.on; i++) {
          const run = await wfApi.run(wf.id, cases[i].inputs, true);
          const r = await settled(run.id, () => stop.on);
          setResults((old) => [...old, r]);
        }
    } catch (e) {
      setError(problem(e));
    }
    setBusy(false);
  };
  const passed = results.filter((r, i) => r?.status === "succeeded" && same(i)).length;
  return (
    <div className="space-y-4">
      <p className="text-xs leading-5 text-neutral-500">{t("workflow.testsHint")}</p>
      <Notice tone="warn">{t("workflow.testsReal")}</Notice>
      <JsonInput
        rows={9}
        label={t("workflow.panel.tests")}
        value={cases as unknown as Json}
        onChange={(v) => {
          setCases(v);
          setResults([]);
        }}
      />
      <Button size="sm" variant="secondary" disabled={busy || !valid} onClick={() => void start()}>
        {busy ? t("workflow.testing", { done: results.length, total: cases.length }) : t("workflow.startTests")}
      </Button>
      {error && <ErrorNote>{error}</ErrorNote>}
      {results.length > 0 && <div className="text-[13px] font-medium">{t("workflow.testsPassed", { passed, total: results.length })}</div>}
      <ul>
        {results.map((r, i) =>
          r ? (
            <li key={r.run} className="border-t border-neutral-100 py-2.5 first:border-t-0">
              <button type="button" aria-expanded={open === i} className="flex w-full items-center gap-2 text-left text-[13px]" onClick={() => setOpen(open === i ? null : i)}>
                <span className="text-neutral-500">{i + 1}</span>
                <StatusBadge status={r.status} />
                {r.status === "succeeded" && <Badge tone={same(i) ? "green" : "red"}>{t(same(i) ? "workflow.same" : "workflow.different")}</Badge>}
              </button>
              {open === i && (
                <div className="mt-2 space-y-3">
                  {!same(i) && <JsonBlock label={t("workflow.expected")} value={cases[i].outputs} />}
                  <RunView id={r.run} layout={layout} />
                </div>
              )}
            </li>
          ) : null,
        )}
      </ul>
    </div>
  );
}

/** 助手：按要求改草稿，看过差别再应用。 */
export interface AssistStep {
  instruction: string;
  summary: string;
  /** 没改动时为空。 */
  before?: Spec;
  after?: Spec;
}

/** 等模型期间草稿被改过，留给人决定的改动。 */
export interface AssistLate {
  step: AssistStep;
  after: Spec;
}

/** 用对话改流程：改动直接上画布，每一步都能撤销。对话保存在编辑器里，关掉面板不丢。 */
export function AssistPanel({
  wf,
  spec,
  layout,
  report,
  catalog,
  node,
  steps,
  setSteps,
  late,
  setLate,
  latest,
  onApply,
}: {
  wf: Workflow;
  spec: Spec;
  layout: Layout;
  report: ReportItem[];
  catalog: Catalog | null;
  node?: string;
  steps: AssistStep[];
  setSteps: (fn: (s: AssistStep[]) => AssistStep[]) => void;
  /** 等人决定的改动。由编辑器保管，面板关掉再打开还在。 */
  late: AssistLate | null;
  setLate: (v: AssistLate | null) => void;
  /** 编辑器里此刻的草稿；面板关掉后 spec 不再更新。 */
  latest: () => Spec;
  onApply: (s: Spec) => void;
}) {
  const { t } = useTranslation();
  const [model, setModel] = useState("");
  const [text, setText] = useState(steps.length === 0 && report.some((r) => r.level === "todo") ? t("workflow.assistMigrate") : "");
  const [asking, setAsking] = useState("");
  const [error, setError] = useState<string | null>(null);
  const { busy, run } = useAction();
  const chosen = model || catalog?.models[0]?.name || "";
  if (catalog && (!catalog.models.length || !catalog.can_run)) return <Notice tone="warn">{t("workflow.assistNoModel")}</Notice>;
  const send = async () => {
    const instruction = text.trim();
    if (busy || !instruction || !chosen) return;
    const before = spec;
    setAsking(instruction);
    setText("");
    setError(null);
    setLate(null);
    const history = steps.slice(-20).map((s) => ({ instruction: s.instruction, summary: s.summary }));
    const r = await run(() => wfApi.assist(wf.id, { model: chosen, instruction, draft: before, report: steps.length ? [] : report, history, node }));
    setAsking("");
    if (!r.ok) {
      setText(instruction);
      return setError(r.error);
    }
    const step: AssistStep = { instruction, summary: r.value.summary };
    if (!r.value.changed) return setSteps((s) => [...s, step]);
    // 等模型的时候又手工改过：不能悄悄盖掉，让人决定
    if (latest() !== before) return setLate({ step, after: r.value.draft });
    onApply(r.value.draft);
    setSteps((s) => [...s, { ...step, before, after: r.value.draft }]);
  };
  const last = steps.at(-1);
  return (
    <div className="space-y-4">
      <p className="text-xs leading-5 text-neutral-500">{t("workflow.assistHint")}</p>
      {steps.map((s, i) => (
        <div key={i} data-assist-step className="space-y-2">
          <div className="ml-auto w-fit max-w-[90%] rounded-lg bg-neutral-100 px-3 py-2 text-[13px] leading-5 break-words whitespace-pre-wrap">{s.instruction}</div>
          <p className="text-[13px] leading-5 whitespace-pre-wrap">{s.summary}</p>
          {s.before && s.after && <Changes list={diffSpecs(s.before, s.after)} layout={layout} />}
          {s === last && s.before && s.after === spec && (
            <Button
              size="sm"
              variant="secondary"
              onClick={() => {
                onApply(s.before!);
                setSteps((x) => x.slice(0, -1));
                setText(s.instruction);
              }}
            >
              {t("workflow.assistUndo")}
            </Button>
          )}
        </div>
      ))}
      {asking && (
        <div className="space-y-2">
          <div className="ml-auto w-fit max-w-[90%] rounded-lg bg-neutral-100 px-3 py-2 text-[13px] leading-5 break-words whitespace-pre-wrap">{asking}</div>
          <div role="status" className="flex items-center gap-2 text-[13px] text-neutral-500">
            <Spinner /> {t("workflow.assisting")}
          </div>
        </div>
      )}
      {late && (
        <div className="space-y-3 rounded-md border border-neutral-200 p-3">
          <p className="text-[13px] leading-5 whitespace-pre-wrap">{late.step.summary}</p>
          <Notice tone="warn">{t("workflow.assistStale")}</Notice>
          <Changes list={diffSpecs(spec, late.after)} layout={layout} />
          <div className="flex gap-2">
            <Button
              size="sm"
              variant="secondary"
              onClick={() => {
                onApply(late.after);
                setSteps((s) => [...s, { ...late.step, before: spec, after: late.after }]);
                setLate(null);
              }}
            >
              {t("workflow.apply")}
            </Button>
            <Button size="sm" variant="ghost" onClick={() => setLate(null)}>
              {t("workflow.discard")}
            </Button>
          </div>
        </div>
      )}
      {error && <ErrorNote>{error}</ErrorNote>}
      <Item label={t("workflow.assistAsk")} hint={node ? t("workflow.assistNode", { name: layout[node]?.title || node }) : undefined}>
        <textarea
          aria-label={t("workflow.assistAsk")}
          rows={4}
          value={text}
          placeholder={t("workflow.assistExample")}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
              e.preventDefault();
              void send();
            }
          }}
          className={areaCls}
        />
      </Item>
      <Item label={t("workflow.model")}>
        <Combobox aria-label={t("workflow.assistModel")} value={chosen} onChange={setModel} options={(catalog?.models ?? []).map((m) => ({ value: m.name, label: m.title || m.name, hint: m.name }))} />
      </Item>
      <Button size="sm" disabled={busy || !text.trim() || !chosen} onClick={() => void send()}>
        {t("workflow.assistGo")}
      </Button>
    </div>
  );
}
