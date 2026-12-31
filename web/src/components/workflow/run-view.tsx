/** 一次运行：状态、每个节点的输入输出，以及需要人处理的地方。运行中会自动更新。 */
import { useCallback, useEffect, useRef, useState } from "react";
import { ChevronRight, Paperclip, RefreshCw, Square } from "lucide-react";
import { Link } from "react-router";
import { useTranslation } from "react-i18next";
import { formatBytes, formatDateTime } from "../../lib/format";
import { useAction } from "../../lib/use-api";
import { baseId, filesIn, isActive, watchRun, wfApi, type Json, type Layout, type Prompt, type RunDetail, type RunNode, type WfFile } from "../../lib/workflow";
import { ErrorNote } from "../api-ui";
import { ChatMarkdown } from "../chat-markdown";
import { Badge, Button, Spinner, cx, type Tone } from "../ui";
import { FieldsForm, fieldDefaults, fieldsReady } from "./fields";
import { JsonInput } from "./inputs";

export const STATUS_COLOR: Record<string, string> = {
  running: "var(--accent)",
  waiting: "var(--s4)",
  unknown: "var(--s4)",
  succeeded: "var(--s3)",
  failed: "var(--mark-alert)",
  canceled: "var(--ink-3)",
  skipped: "var(--color-neutral-300)",
};

const TONES: Record<string, Tone> = { waiting: "amber", unknown: "amber", failed: "red", succeeded: "green" };

export function StatusBadge({ status }: { status: string }) {
  const { t, i18n } = useTranslation();
  const key = `workflow.status.${status}` as "workflow.status.running";
  return <Badge tone={TONES[status] ?? "slate"}>{i18n.exists(key) ? String(t(key)) : status}</Badge>;
}

export const pretty = (v: unknown) => (typeof v === "string" ? v : JSON.stringify(v, null, 2));

export function JsonBlock({ label, value }: { label: string; value: unknown }) {
  if (value === undefined || value === null) return null;
  return (
    <div>
      <div className="mb-1 text-xs text-neutral-500">{label}</div>
      <pre className="max-h-72 overflow-auto rounded-md bg-neutral-50 p-2.5 font-mono text-xs leading-5 break-all whitespace-pre-wrap text-neutral-800 ring-1 ring-neutral-200 ring-inset">{pretty(value)}</pre>
    </div>
  );
}

/** 结果里的文件，点开下载。 */
export function FileLinks({ value, url = (f) => `/api/workflow/files/${f.file_id}` }: { value: unknown; url?: (f: WfFile) => string }) {
  const files = filesIn(value);
  if (!files.length) return null;
  return (
    <ul className="space-y-1">
      {files.map((f) => (
        <li key={f.key ?? f.file_id}>
          <a href={url(f)} download={f.name} className="inline-flex max-w-full items-center gap-1.5 text-[13px] font-medium text-brand-600 hover:underline">
            <Paperclip size={13} aria-hidden className="shrink-0" /> <span className="truncate">{f.name}</span> <span className="shrink-0 text-xs font-normal text-neutral-500">{formatBytes(f.size)}</span>
          </a>
        </li>
      ))}
    </ul>
  );
}

/** 等人处理的表单：填内容、选一个操作。 */
export function PromptForm({ prompt, onRespond, busy }: { prompt: Prompt; onRespond: (action: string, values: Record<string, Json>) => void; busy: boolean }) {
  const { t } = useTranslation();
  const [values, setValues] = useState(() => fieldDefaults(prompt.fields));
  const confirm = prompt.kind === "confirm";
  const label = (a: { id: string; label: string }) => (confirm && (a.id === "approve" || a.id === "reject") ? t(`workflow.confirm.${a.id}`) : a.label || a.id);
  return (
    <div className="space-y-3">
      <div>
        <div className="text-sm font-medium text-neutral-900">{prompt.title}</div>
        {prompt.body && <div className="mt-1 text-[13px] leading-5 break-words whitespace-pre-wrap text-neutral-600">{prompt.body}</div>}
      </div>
      {prompt.args !== undefined && <JsonBlock label={t("workflow.args")} value={prompt.args} />}
      {!!prompt.fields?.length && <FieldsForm fields={prompt.fields} values={values} onChange={setValues} />}
      <div className="flex flex-wrap gap-2">
        {prompt.actions.map((a, i) => (
          <Button key={a.id} size="sm" variant={i === 0 ? "primary" : "secondary"} disabled={busy || !fieldsReady(prompt.fields, values)} onClick={() => onRespond(a.id, values)}>
            {label(a)}
          </Button>
        ))}
      </div>
    </div>
  );
}

const seconds = (n: { started_at?: string; finished_at?: string; created_at?: string }) => {
  const from = n.started_at ?? n.created_at;
  if (!from || !n.finished_at) return "";
  const s = (Date.parse(n.finished_at) - Date.parse(from)) / 1000;
  return s < 60 ? `${Math.max(0, s).toFixed(1)}s` : `${Math.floor(s / 60)}m ${Math.round(s % 60)}s`;
};

function NodeRow({ n, title, run, expand, onChanged }: { n: RunNode; title: string; run: number; expand?: boolean; onChanged: () => void }) {
  const { t } = useTranslation();
  const attention = n.status === "waiting" || n.status === "unknown";
  const [open, setOpen] = useState(attention || !!expand);
  const [output, setOutput] = useState<Json>({});
  const [error, setError] = useState<string | null>(null);
  const { busy, run: act } = useAction();
  useEffect(() => {
    if (attention) setOpen(true);
  }, [attention]);
  const go = async (fn: () => Promise<void>) => {
    const r = await act(fn);
    setError(r.ok ? null : r.error);
    if (r.ok) onChanged();
  };
  const sub = Number((n.output as { run_id?: number } | null)?.run_id) || 0;
  const round = n.node_id.match(/\[(\d+)\]/g)?.map((x) => Number(x.slice(1, -1)) + 1).join(".");
  return (
    <li data-run-node={n.node_id} className={cx("border-t border-neutral-100 first:border-t-0", round && "pl-4")}>
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex w-full items-center gap-2 px-3 py-2 text-left text-[13px] hover:bg-neutral-50">
        <span role="img" aria-label={n.status} className={cx("h-2 w-2 shrink-0 rounded-full", n.status === "running" && "animate-pulse")} style={{ background: STATUS_COLOR[n.status] ?? "var(--color-neutral-300)" }} />
        <span className="min-w-0 flex-1 truncate text-neutral-900">
          {title}
          {round && <span className="ml-1.5 text-xs text-neutral-500">#{round}</span>}
        </span>
        {n.attempt > 1 && <span className="shrink-0 text-xs text-neutral-500">{t("workflow.attempt", { n: n.attempt })}</span>}
        <span className="kou-tabular shrink-0 text-xs text-neutral-500">{seconds(n)}</span>
        <ChevronRight size={14} aria-hidden className={cx("shrink-0 text-neutral-400 transition-transform", open && "rotate-90")} />
      </button>
      {open && (
        <div className="space-y-3 px-3 pb-3">
          {n.error && <div className="text-[13px] leading-5 break-words text-red-700">{n.error}</div>}
          {n.status === "waiting" && n.wait && (
            <div className="rounded-md border border-amber-300 bg-amber-50 p-3">
              <PromptForm prompt={n.wait} busy={busy} onRespond={(a, v) => void go(() => wfApi.respond(run, n.node_id, a, v))} />
              {n.wait_until && <div className="mt-2 text-xs text-neutral-600">{t("workflow.until_", { time: formatDateTime(n.wait_until) })}</div>}
            </div>
          )}
          {n.status === "unknown" && (
            <div className="space-y-2 rounded-md border border-amber-300 bg-amber-50 p-3 text-[13px]">
              <p>{t("workflow.unknownHint")}</p>
              <JsonInput object rows={2} label={t("workflow.output")} value={output} onChange={setOutput} />
              <div className="flex flex-wrap gap-2">
                <Button size="sm" variant="secondary" disabled={busy} onClick={() => void go(() => wfApi.resolve(run, n.node_id, "complete", output))}>
                  {t("workflow.resolveDone")}
                </Button>
                <Button size="sm" variant="secondary" disabled={busy} onClick={() => void go(() => wfApi.resolve(run, n.node_id, "retry"))}>
                  {t("workflow.resolveRetry")}
                </Button>
                <Button size="sm" variant="danger" disabled={busy} onClick={() => void go(() => wfApi.resolve(run, n.node_id, "fail"))}>
                  {t("workflow.resolveFail")}
                </Button>
              </div>
            </div>
          )}
          {error && <ErrorNote>{error}</ErrorNote>}
          {n.resume?.by && <div className="text-xs text-neutral-600">{t("workflow.handledBy", { name: n.resume.by })}</div>}
          <JsonBlock label={t("workflow.input")} value={n.input} />
          <JsonBlock label={t("workflow.output")} value={n.output} />
          <FileLinks value={n.output} />
          {!!sub && (
            <Link to={`/workflow-runs/${sub}`} className="text-[13px] font-medium text-brand-600 hover:underline">
              {t("workflow.openSub", { id: sub })}
            </Link>
          )}
        </div>
      )}
    </li>
  );
}

/** 读一次运行并跟着更新。 */
export function useRun(id: number | null) {
  const [detail, setDetail] = useState<RunDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [tick, setTick] = useState(0);
  const reload = useCallback(() => setTick((n) => n + 1), []);
  useEffect(() => {
    setDetail((d) => (d?.run.id === id ? d : null));
    setError(null);
    if (id === null) return;
    let live = true;
    let stop = () => {};
    let timer = 0;
    let loading = false;
    let again = false;
    const load = async (): Promise<RunDetail | null> => {
      if (loading) {
        again = true;
        return null;
      }
      loading = true;
      try {
        let d: RunDetail;
        do {
          again = false;
          d = await wfApi.detail(id);
          if (live) setDetail(d);
        } while (again && live);
        return d;
      } catch (e) {
        if (live) setError(e instanceof Error ? e.message : String(e));
        return null;
      } finally {
        loading = false;
      }
    };
    void load().then((d) => {
      if (!live || !d) return;
      if (isActive(d.run.status)) {
        stop = watchRun(id, {
          node: () => {
            clearTimeout(timer);
            timer = window.setTimeout(() => void load(), 150);
          },
          done: () => {
            clearTimeout(timer);
            // 等人处理时换成低频轮询，由下面的分支接手
            if (live) setTick((n) => n + 1);
          },
        });
      } else if (d.run.status === "waiting") {
        timer = window.setTimeout(reload, 10_000);
      }
    });
    return () => {
      live = false;
      stop();
      clearTimeout(timer);
    };
  }, [id, tick, reload]);
  return { detail, error, reload };
}

/** only 只看一个节点，用在单节点调试。 */
/** 运行结果：多行文字（日报、邮件）按正文排版，其余字段照旧用 JSON 显示。 */
function Outputs({ value }: { value: Record<string, Json> }) {
  const { t } = useTranslation();
  const texts = Object.entries(value).filter((e): e is [string, string] => typeof e[1] === "string" && e[1].trim().includes("\n"));
  const rest = Object.fromEntries(Object.entries(value).filter(([k]) => !texts.some(([x]) => x === k)));
  return (
    <>
      {texts.map(([k, v]) => (
        <section key={k} className="border-t border-(--rule-strong) pt-3">
          <h4 className="mb-2 text-xs text-neutral-500">{t("workflow.result")} · {k}</h4>
          <ChatMarkdown markdown={v} />
        </section>
      ))}
      {Object.keys(rest).length > 0 && <JsonBlock label={t("workflow.result")} value={rest} />}
    </>
  );
}

export function RunView({ id, layout, only, onDetail }: { id: number; layout?: Layout; only?: string; onDetail?: (d: RunDetail) => void }) {
  const { t } = useTranslation();
  const { detail, error, reload } = useRun(id);
  const { busy, run: act } = useAction();
  const [failed, setFailed] = useState<string | null>(null);
  const report = useRef(onDetail);
  report.current = onDetail;
  useEffect(() => {
    if (detail) report.current?.(detail);
  }, [detail]);
  if (!detail)
    return error ? (
      <ErrorNote>{error}</ErrorNote>
    ) : (
      <div className="flex items-center gap-2 py-6 text-[13px] text-neutral-500">
        <Spinner /> {t("common.loading")}
      </div>
    );
  const { run, nodes } = detail;
  const open = isActive(run.status) || run.status === "waiting";
  // 还没轮到的节点不列出来
  const shown = nodes.filter((n) => n.status !== "pending" && (!only || n.node_id === only)).sort((a, b) => (a.started_at ?? "9").localeCompare(b.started_at ?? "9"));
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-[13px] font-medium text-neutral-900">#{run.id}</span>
        <StatusBadge status={run.status} />
        <span className="text-xs text-neutral-500">{formatDateTime(run.created_at)}</span>
        <span className="kou-tabular text-xs text-neutral-500">{seconds(run)}</span>
        <span className="ml-auto flex gap-1">
          {run.status === "waiting" && (
            <Button size="sm" variant="ghost" onClick={reload} aria-label={t("workflow.refresh")}>
              <RefreshCw size={13} />
            </Button>
          )}
          {open && (
            <Button
              size="sm"
              variant="secondary"
              disabled={busy}
              onClick={async () => {
                const r = await act(() => wfApi.cancel(id));
                setFailed(r.ok ? null : r.error);
                reload();
              }}
            >
              <Square size={12} /> {t("workflow.cancelRun")}
            </Button>
          )}
        </span>
      </div>
      {failed && <ErrorNote>{failed}</ErrorNote>}
      {run.error && (!only || shown.length === 0) && <ErrorNote>{run.error}</ErrorNote>}
      {!only && run.outputs && Object.keys(run.outputs).length > 0 && <Outputs value={run.outputs} />}
      {!only && <FileLinks value={run.outputs} />}
      <ul className="overflow-hidden rounded-md border border-neutral-200">
        {shown.map((n) => (
          <NodeRow key={n.node_id} n={n} run={id} expand={!!only} title={layout?.[baseId(n.node_id)]?.title || (n.node_id === "start" || n.node_id === "end" ? String(t(`workflow.node.${n.node_id}`)) : baseId(n.node_id))} onChanged={reload} />
        ))}
      </ul>
      {!only && Object.keys(run.inputs ?? {}).length > 0 && <JsonBlock label={t("workflow.inputs")} value={run.inputs} />}
    </div>
  );
}
