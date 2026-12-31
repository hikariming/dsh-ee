/** 从 Dify 导入：选文件 → 看报告、对应模型 / 知识库 / 工具 → 保存成草稿。 */
import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/shadcn/dialog";
import { useAuth } from "../../lib/auth";
import { useAction, useApi } from "../../lib/use-api";
import { wfApi, type ImportOptions, type ImportProgress, type ImportResult, type ReportItem, type Workflow } from "../../lib/workflow";
import { ErrorNote } from "../api-ui";
import { Combobox, type ComboOption } from "../pickers";
import { Badge, Button, CopyBox, Notice, Spinner, inputCls } from "../ui";
import { Item } from "./inputs";

export function Report({ items, preview }: { items: ReportItem[]; preview?: boolean }) {
  const { t } = useTranslation();
  const sorted = [...items].sort((a, b) => Number(b.level === "todo") - Number(a.level === "todo"));
  return (
    <ul className="max-h-64 space-y-1.5 overflow-y-auto rounded-md border border-neutral-200 p-3 text-[13px] leading-5">
      {sorted.map((i, k) => (
        <li key={k} className="flex items-start gap-2">
          <Badge tone={i.level === "todo" && !(preview && i.code) ? "amber" : "slate"}>{t(preview && i.code ? "workflow.byModel" : i.level === "todo" ? "workflow.todo" : "workflow.note")}</Badge>
          <span className="min-w-0 break-words">
            {(i.title || i.node) && <span className="font-medium">{i.title || i.node}：</span>}
            {i.message}
          </span>
        </li>
      ))}
    </ul>
  );
}

function Mapping({ fallback, title, names, options, value, onChange }: { fallback?: "workflow.mapSame"; title: string; names: string[]; options: ComboOption[]; value: Record<string, string>; onChange: (v: Record<string, string>) => void }) {
  const { t } = useTranslation();
  if (names.length === 0) return null;
  return (
    <Item label={title}>
      <div className="space-y-2">
        {names.map((n) => (
          <div key={n} className="grid grid-cols-2 items-center gap-3">
            <span className="min-w-0 truncate font-mono text-xs" title={n}>
              {n}
            </span>
            <Combobox aria-label={t("workflow.mapTo", { name: n })} value={value[n] ?? ""} allowEmpty emptyLabel={t(fallback ?? "workflow.mapLater")} options={options} onChange={(v) => onChange({ ...value, [n]: v })} />
          </div>
        ))}
      </div>
    </Item>
  );
}

const filled = (v: Record<string, string>) => Object.fromEntries(Object.entries(v).filter(([, x]) => x));

export function ImportDialog({ onClose, onDone }: { onClose: () => void; onDone: (w: Workflow, report: ReportItem[]) => void }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const catalog = useApi(wfApi.catalog);
  const [dsl, setDsl] = useState("");
  const [name, setName] = useState("");
  const [result, setResult] = useState<ImportResult | null>(null);
  const [models, setModels] = useState<Record<string, string>>({});
  const [datasets, setDatasets] = useState<Record<string, string>>({});
  const [tools, setTools] = useState<Record<string, string>>({});
  const [done, setDone] = useState<{ workflow: Workflow; report: ReportItem[]; hooks: Record<string, string> } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [picked, setPicked] = useState("");
  const [progress, setProgress] = useState<ImportProgress | null>(null);
  const abort = useRef<AbortController | null>(null);
  useEffect(() => () => abort.current?.abort(), []);
  const { busy, run } = useAction();
  const c = catalog.data;
  const model = picked || c?.models[0]?.name || "";
  const blocked = !!c && (!c.models.length || !c.can_run);
  const options = useMemo<ImportOptions>(() => ({ models: filled(models), datasets: Object.fromEntries(Object.entries(filled(datasets)).map(([k, v]) => [k, Number(v)])), tools: filled(tools) }), [models, datasets, tools]);

  // 换了对应关系就重新预览；只认最后一次的结果
  useEffect(() => {
    if (!dsl || !model) return;
    let live = true;
    wfApi.previewDify({ dsl, options, model }).then(
      (r) => {
        if (!live) return;
        setResult(r.result);
        setName((n) => n || r.result.name);
        setError(null);
      },
      (e: Error) => {
        if (!live) return;
        setResult(null);
        setError(e.message);
      },
    );
    return () => {
      live = false;
    };
  }, [dsl, options, model]);

  const todo = (result?.items ?? []).filter((i) => i.level === "todo" && !i.code).length;
  const code = new Set((result?.items ?? []).filter((i) => i.code).map((i) => i.node)).size;
  return (
    <Dialog open onOpenChange={(v) => !v && (done ? onDone(done.workflow, done.report) : onClose())}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{t("workflow.importTitle")}</DialogTitle>
          <DialogDescription>{t("workflow.importDesc")}</DialogDescription>
        </DialogHeader>
        {done ? (
          <div className="space-y-4">
            <Notice tone="success">{t("workflow.imported")}</Notice>
            {Object.entries(done.hooks).map(([k, url]) => (
              <Item key={k} label={k} hint={t("workflow.hookOnce")}>
                <CopyBox wrap text={url} />
              </Item>
            ))}
          </div>
        ) : (
          <div className="space-y-4">
            {catalog.error && <ErrorNote>{catalog.error}</ErrorNote>}
            {blocked && <Notice tone="warn">{t("workflow.importNoModel")}</Notice>}
            {!!c && !blocked && (
              <Item label={t("workflow.importModel")} hint={t("workflow.importModelHint")}>
                <Combobox aria-label={t("workflow.importModel")} value={model} onChange={setPicked} options={c.models.map((m) => ({ value: m.name, label: m.title || m.name, hint: m.name }))} />
              </Item>
            )}
            <input
              disabled={!c || blocked || busy}
              type="file"
              accept=".yml,.yaml,.json"
              aria-label={t("workflow.dslFile")}
              className="block text-[13px]"
              onChange={async (e) => {
                const f = e.target.files?.[0];
                if (!f) return;
                setName("");
                setModels({});
                setDatasets({});
                setTools({});
                setResult(null);
                setDsl(await f.text());
              }}
            />
            {error && <ErrorNote>{error}</ErrorNote>}
            {result && (
              <>
                <div className="text-[13px]">{t("workflow.converted", { converted: result.converted, total: result.total, code, todo })}</div>
                <Item label={t("workflow.name")}>
                  <input aria-label={t("workflow.importName")} value={name} onChange={(e) => setName(e.target.value)} className={inputCls} />
                </Item>
                <Mapping fallback="workflow.mapSame" title={t("workflow.mapModels")} names={result.models ?? []} value={models} onChange={setModels} options={(c?.models ?? []).map((m) => ({ value: m.name, label: m.title || m.name, hint: m.name }))} />
                <Mapping title={t("workflow.mapKbs")} names={result.datasets ?? []} value={datasets} onChange={setDatasets} options={(c?.knowledge_bases ?? []).map((k) => ({ value: String(k.id), label: k.title }))} />
                <Mapping title={t("workflow.mapTools")} names={result.tools ?? []} value={tools} onChange={setTools} options={(c?.tools ?? []).map((x) => ({ value: `${x.connection}/${x.tool}`, label: x.tool, hint: x.description, group: x.connection_title })).concat((c?.workflows ?? []).map((x) => ({ value: `workflow:${x.id}`, label: x.name, hint: x.description, group: t("workflow.node.workflow") })))} />
                {!!result.tools?.some((n) => !tools[n]) &&
                  (can("connections.manage") ? (
                    <p className="text-xs leading-5 text-neutral-500">
                      {t("workflow.makeConnector")}{" "}
                      {result.tools.filter((n) => !tools[n]).map((n) => (
                        <a key={n} target="_blank" rel="noreferrer" href={`/assets/new?${new URLSearchParams({ kind: "connection", mode: "script", need: n })}`} className="mr-2 font-medium text-brand-600 hover:underline">
                          {n}
                        </a>
                      ))}
                      <button type="button" className="font-medium text-brand-600 hover:underline" onClick={catalog.reload}>
                        {t("workflow.reloadTools")}
                      </button>
                    </p>
                  ) : (
                    <p className="text-xs leading-5 text-neutral-500">{t("workflow.askConnector")}</p>
                  ))}
                {!!result.items?.length && (
                  <Item label={t("workflow.report")}>
                    <Report preview items={result.items} />
                  </Item>
                )}
                {!!result.triggers?.length && <Notice>{t("workflow.triggersOff", { count: result.triggers.length })}</Notice>}
              </>
            )}
            {busy && (
              <div role="status" className="flex items-center gap-2 text-[13px] text-neutral-600">
                <Spinner />
                {!progress ? t("workflow.importStarting") : progress.stage === "rewrite" ? t("workflow.importRewriting", { done: progress.done, total: progress.total, title: progress.title ?? "" }) : t("workflow.importReviewing")}
              </div>
            )}
          </div>
        )}
        <DialogFooter>
          {done ? (
            <Button onClick={() => onDone(done.workflow, done.report)}>{t("workflow.openEditor")}</Button>
          ) : (
            <>
              <Button variant="secondary" onClick={onClose}>
                {t("common.cancel")}
              </Button>
              <Button
                disabled={!result || busy || blocked || !name.trim()}
                onClick={async () => {
                  setError(null);
                  setProgress(null);
                  const stop = new AbortController();
                  abort.current = stop;
                  const r = await run(() => wfApi.importDify({ dsl, name, options, model }, setProgress, stop.signal));
                  if (stop.signal.aborted) return;
                  if (!r.ok) return setError(r.error);
                  const report = r.value.result.items ?? [];
                  const hooks = r.value.webhooks ?? {};
                  // 回调地址只给一次，有的话先停下来让人复制
                  if (Object.keys(hooks).length) setDone({ workflow: r.value.workflow, report, hooks });
                  else onDone(r.value.workflow, report);
                }}
              >
                {t("workflow.import")}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
