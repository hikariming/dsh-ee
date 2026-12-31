/** 工作流编辑器：画布、节点设置、试运行和管理面板。改动自动保存成草稿，发布后才生效。 */
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useBeforeUnload, useLocation, useParams } from "react-router";
import { ArrowLeft, Copy, LayoutTemplate, Play, Plus, Redo2, Trash2, Undo2, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/shadcn/dropdown-menu";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/shadcn/dialog";
import { ErrorNote, LoadState } from "../components/api-ui";
import { Button, Field, Notice, buttonCls, cx, inputBase, inputCls } from "../components/ui";
import { Canvas, NODE_ICONS, useNodeLabel } from "../components/workflow/canvas";
import { ChatView } from "../components/workflow/chat-view";
import { FieldsForm, fieldDefaults, fieldsReady } from "../components/workflow/fields";
import { Report } from "../components/workflow/import-dialog";
import { Item, JsonInput, areaCls, iconBtn } from "../components/workflow/inputs";
import { NodeForm } from "../components/workflow/node-form";
import { AssistPanel, type AssistLate, type AssistStep, Changes, KeysPanel, RunsPanel, SecretsPanel, SharePanel, SitePanel, MembersPanel, TestsPanel, TriggersPanel, VersionsPanel } from "../components/workflow/panels";
import { RunView } from "../components/workflow/run-view";
import { useStore } from "../lib/store";
import { useAction, useApi } from "../lib/use-api";
import {
  diffSpecs,
  autoLayout,
  baseId,
  bodyOf,
  eachNode,
  edgeKey,
  exitsOf,
  freshId,
  graphAt,
  isConflict,
  newConfig,
  NODE_GROUPS,
  positions,
  putNode,
  refIds,
  refsFor,
  removeNodes,
  renameNode,
  updateGraph,
  wfApi,
  type Catalog,
  type Graph,
  type Json,
  type Layout,
  type Problem,
  type ReportItem,
  type RunDetail,
  type Spec,
  type WfNode,
  type Workflow,
} from "../lib/workflow";

interface Doc {
  spec: Spec;
  layout: Layout;
  name: string;
  description: string;
}

const PANELS = ["runs", "versions", "triggers", "secrets", "keys", "share", "site", "members", "tests"] as const;
/** 协作者能用的面板；其余的会以所有者的权限生效。 */
const EDITOR_PANELS: readonly string[] = ["runs", "versions", "tests"];
type Panel = "node" | "run" | "assist" | (typeof PANELS)[number] | null;

/** 离开编辑器时没存上的草稿，回来时接着改；存上了就删掉。 */
const unsaved = new Map<number, { doc: Doc; revision: number }>();

/** 草稿：撤销重做、自动保存。保存一个接一个，不会互相覆盖。 */
function useDraft(initial: Workflow, onLost: (name: string) => void) {
  const kept = unsaved.get(initial.id);
  const [wf, setWf] = useState(initial);
  const [doc, setDoc] = useState<Doc>(() => kept?.doc ?? ({ spec: initial.draft!, layout: initial.layout ?? {}, name: initial.name, description: initial.description }));
  const [state, setState] = useState<"saved" | "dirty" | "saving" | "failed" | "conflict">(kept ? "dirty" : "saved");
  const [error, setError] = useState("");
  const [steps, setSteps] = useState({ undo: 0, redo: 0 });
  /** 撤销或整体替换后加一，表单据此重建。 */
  const [epoch, setEpoch] = useState(0);
  const ref = useRef({ doc, revision: kept?.revision ?? initial.revision, dirty: !!kept, closed: false, conflict: false, timer: 0, saving: null as Promise<boolean> | null, past: [] as Doc[], future: [] as Doc[], group: "", at: 0 });

  const flush = useCallback((): Promise<boolean> => {
    const r = ref.current;
    clearTimeout(r.timer);
    // 没有要存的就直接返回：下面的函数体不经过 await 就结束时，finally 会先于赋值执行，saving 就再也清不掉了
    if (!r.saving && !r.dirty) return Promise.resolve(!r.conflict);
    r.saving ??= (async () => {
      try {
        while (r.dirty && !r.conflict) {
          r.dirty = false;
          setState("saving");
          const d = r.doc;
          const saved = await wfApi.save(initial.id, { name: d.name, description: d.description, draft: d.spec, layout: d.layout, revision: r.revision });
          r.revision = saved.revision;
          unsaved.delete(initial.id);
          setWf(saved);
          setError("");
        }
        setState(r.conflict ? "conflict" : "saved");
        return !r.conflict;
      } catch (e) {
        r.dirty = true;
        if (isConflict(e)) r.conflict = true;
        setState(r.conflict ? "conflict" : "failed");
        setError(e instanceof Error ? e.message : String(e));
        return false;
      } finally {
        r.saving = null;
      }
    })();
    return r.saving;
  }, [initial.id]);

  const put = useCallback(
    (d: Doc) => {
      const r = ref.current;
      r.doc = d;
      r.dirty = true;
      setDoc(d);
      setSteps({ undo: r.past.length, redo: r.future.length });
      if (r.conflict) return;
      setState("dirty");
      clearTimeout(r.timer);
      r.timer = window.setTimeout(() => void flush(), 1200);
    },
    [flush],
  );
  /** group 相同且间隔很短的改动（连续打字）合成一步撤销。 */
  const change = useCallback(
    (fn: (d: Doc) => Doc, group = "") => {
      const r = ref.current;
      if (r.closed) return;
      const next = fn(r.doc);
      if (next === r.doc) return;
      if (!group || group !== r.group || Date.now() - r.at > 1000) r.past = [...r.past.slice(-99), r.doc];
      r.future = [];
      r.group = group;
      r.at = Date.now();
      put(next);
    },
    [put],
  );
  const step = useCallback(
    (from: "past" | "future") => {
      const r = ref.current;
      const d = r[from].at(-1);
      if (!d) return;
      const to = from === "past" ? "future" : "past";
      r[from] = r[from].slice(0, -1);
      r[to] = [...r[to], r.doc];
      r.group = "";
      put(d);
      setEpoch((n) => n + 1);
    },
    [put],
  );
  const reload = useCallback(async () => {
    try {
      setWf(await wfApi.get(initial.id));
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }, [initial.id]);

  // 离开页面时把没存的存掉；存不上就留在内存里，回来还能继续
  const lost = useRef(onLost);
  lost.current = onLost;
  useEffect(() => {
    const r = ref.current;
    r.closed = false;
    if (r.dirty) void flush();
    return () => {
      r.closed = true;
      void flush().then((ok) => {
        if (ok || !r.closed) return;
        unsaved.set(initial.id, { doc: r.doc, revision: r.revision });
        lost.current(r.doc.name);
      });
    };
  }, [flush, initial.id]);
  useBeforeUnload((e) => {
    if (ref.current.dirty || ref.current.saving) e.preventDefault();
  });
  return { wf, doc, state, error, steps, epoch, change, flush, reload, latest: () => ref.current.doc.spec, undo: () => step("past"), redo: () => step("future"), bump: () => setEpoch((n) => n + 1) };
}

/** 单节点调试：给上游准备模拟结果，只跑这一个节点。 */
function DebugNode({ wf, node, spec, layout, last, flush }: { wf: Workflow; node: WfNode; spec: Spec; layout: Layout; last: RunDetail | null; flush: () => Promise<boolean> }) {
  const { t } = useTranslation();
  const needs = useMemo(() => (node.type === "start" ? [node.id] : refIds(node.config)), [node]);
  const start = spec.nodes.find((n) => n.type === "start")!;
  const sample = (id: string): Json => {
    const done = last?.nodes.find((n) => n.node_id === id || baseId(n.node_id) === id)?.output;
    if (done) return done;
    if (id === start.id) return { ...Object.fromEntries(((start.config?.fields ?? []) as { name: string }[]).map((f) => [f.name, ""])), ...fieldDefaults(start.config?.fields) };
    const used = [...JSON.stringify(node.config ?? {}).matchAll(new RegExp(`\\{\\{\\s*${id}\\.([\\w-]+)`, "g"))].map((m) => m[1]);
    return Object.fromEntries(used.map((k) => [k, ""]));
  };
  const [mocks, setMocks] = useState<Record<string, Json>>({});
  const [run, setRun] = useState<number | null>(null);
  const [error, setError] = useState<string | null>(null);
  const { busy, run: act } = useAction();
  return (
    <div className="space-y-4">
      {["tool", "http"].includes(node.type) && <Notice tone="warn">{t("workflow.debugReal")}</Notice>}
      {needs.length > 0 && <p className="text-xs text-neutral-500">{t("workflow.debugHint")}</p>}
      {needs.map((id) => (
        <Item key={id} label={layout[id]?.title || id}>
          <JsonInput object label={t("workflow.mock", { id })} value={mocks[id] ?? sample(id)} onChange={(v) => setMocks((m) => ({ ...m, [id]: v }))} />
        </Item>
      ))}
      <Button
        size="sm"
        variant="secondary"
        disabled={busy}
        onClick={async () => {
          setRun(null);
          const r = await act(async () => {
            if (!(await flush())) throw new Error(t("workflow.notSaved"));
            return wfApi.debug(wf.id, node.id, Object.fromEntries(needs.map((id) => [id, mocks[id] ?? sample(id)])));
          });
          setError(r.ok ? null : r.error);
          if (r.ok) setRun(r.value.id);
        }}
      >
        <Play size={13} /> {t("workflow.debugRun")}
      </Button>
      {error && <ErrorNote>{error}</ErrorNote>}
      {run !== null && <RunView key={run} id={run} layout={layout} only={node.id} />}
    </div>
  );
}

function NodePanel(p: { wf: Workflow; doc: Doc; path: string[]; node: WfNode; catalog: Catalog | null; secrets: string[]; problems: Problem[]; last: RunDetail | null; epoch: number; onChange: (n: WfNode) => void; onTitle: (v: string) => void; onRename: (id: string) => boolean; onCopy: () => void; onRemove: () => void; onOpen: () => void; flush: () => Promise<boolean> }) {
  const { t } = useTranslation();
  const label = useNodeLabel();
  const { node, doc, path, wf } = p;
  const [tab, setTab] = useState<"set" | "debug">("set");
  const [id, setId] = useState(node.id);
  const [badId, setBadId] = useState(false);
  const refs = useMemo(() => refsFor(doc.spec, doc.layout, path, node.id, wf.mode === "chat", p.secrets), [doc, path, node.id, wf.mode, p.secrets]);
  const box = path.length ? graphAt(doc.spec, path.slice(0, -1))?.nodes.find((n) => n.id === path.at(-1)) : null;
  const fixed = node.type === "start" || node.type === "end";
  return (
    <div className="space-y-4">
      <div className="flex items-center gap-1.5">
        <input aria-label={t("workflow.nodeTitle")} value={doc.layout[node.id]?.title ?? ""} placeholder={label(node.type)} onChange={(e) => p.onTitle(e.target.value)} className={cx(inputBase, "min-w-0 flex-1 font-medium")} />
        {!fixed && (
          <>
            <button type="button" aria-label={t("workflow.copyNode")} title={t("workflow.copyNode")} className={iconBtn} onClick={p.onCopy}>
              <Copy size={14} />
            </button>
            <button type="button" aria-label={t("workflow.removeNode")} title={t("workflow.removeNode")} className={iconBtn} onClick={p.onRemove}>
              <Trash2 size={14} />
            </button>
          </>
        )}
      </div>
      <div className="flex items-center gap-2 text-xs text-neutral-500">
        ID
        <input
          aria-label={t("workflow.nodeId")}
          value={id}
          aria-invalid={badId}
          onChange={(e) => setId(e.target.value)}
          onBlur={() => id !== node.id && setBadId(!p.onRename(id))}
          onKeyDown={(e) => e.key === "Enter" && e.currentTarget.blur()}
          className={cx(inputBase, "h-7 w-44 font-mono text-xs")}
        />
        {label(node.type)}
      </div>
      {badId && <ErrorNote>{t("workflow.badId")}</ErrorNote>}
      {p.problems.length > 0 && (
        <Notice tone="danger">
          <ul className="space-y-1">
            {p.problems.map((x, i) => (
              <li key={i} className="break-words">
                {x.field.replace(/^config\./, "")}：{x.message}
              </li>
            ))}
          </ul>
        </Notice>
      )}
      {node.type !== "end" && !bodyOf(node) && (
        <div className="flex gap-4 border-b border-neutral-200 text-[13px]" role="tablist">
          {(["set", "debug"] as const).map((k) => (
            <button key={k} type="button" role="tab" aria-selected={tab === k} onClick={() => setTab(k)} className={cx("-mb-px border-b-2 pb-2", tab === k ? "border-brand-500 font-medium text-neutral-900" : "border-transparent text-neutral-500")}>
              {t(k === "set" ? "workflow.settings" : "workflow.debug")}
            </button>
          ))}
        </div>
      )}
      {tab === "set" ? (
        <NodeForm key={`${node.id}/${p.epoch}`} node={node} onChange={p.onChange} refs={refs} catalog={p.catalog} chat={wf.mode === "chat"} nested={box?.type ?? null} onOpen={p.onOpen} />
      ) : (
        <DebugNode key={node.id} wf={wf} node={node} spec={doc.spec} layout={doc.layout} last={p.last} flush={p.flush} />
      )}
    </div>
  );
}

/** 协作者改过草稿时，所有者发布前先看清改动：发布后会用所有者的权限运行。 */
function EditedByOther({ wf, spec, layout }: { wf: Workflow; spec: Spec; layout: Layout }) {
  const { t } = useTranslation();
  const live = useApi(async () => (wf.published_version > 0 ? (await wfApi.version(wf.id, wf.published_version)).spec : undefined));
  return (
    <div className="space-y-2" data-edited-by>
      <Notice tone="warn">{t("workflow.editedBy", { name: wf.draft_editor })}</Notice>
      {live.error ? <ErrorNote>{live.error}</ErrorNote> : !live.loading && <div className="max-h-52 overflow-y-auto"><Changes list={diffSpecs(live.data ?? undefined, spec)} layout={layout} /></div>}
    </div>
  );
}

function PublishDialog({ wf, spec, layout, problems, flush, onClose, onDone }: { wf: Workflow; spec: Spec; layout: Layout; problems: Problem[]; flush: () => Promise<boolean>; onClose: () => void; onDone: (v: number) => void }) {
  const { t } = useTranslation();
  const [note, setNote] = useState("");
  const [error, setError] = useState<string | null>(null);
  const { busy, run } = useAction();
  return (
    <Dialog open onOpenChange={(v) => !v && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("workflow.publish")}</DialogTitle>
          <DialogDescription>{t("workflow.publishDesc")}</DialogDescription>
        </DialogHeader>
        {problems.length > 0 ? (
          <Notice tone="danger">
            <ul className="max-h-60 space-y-1 overflow-y-auto">
              {problems.map((p, i) => (
                <li key={i} className="break-words">
                  {[p.node, p.field].filter(Boolean).join(" · ")}：{p.message}
                </li>
              ))}
            </ul>
          </Notice>
        ) : (
          <Field label={t("workflow.versionNote")}>
            <textarea rows={3} value={note} onChange={(e) => setNote(e.target.value)} className={areaCls} />
          </Field>
        )}
        {wf.draft_editor && <EditedByOther wf={wf} spec={spec} layout={layout} />}
        {error && <ErrorNote>{error}</ErrorNote>}
        <DialogFooter>
          <Button variant="secondary" onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button
            disabled={busy || problems.length > 0}
            onClick={async () => {
              const r = await run(async () => {
                if (!(await flush())) throw new Error(t("workflow.notSaved"));
                return wfApi.publish(wf.id, wf.revision, note);
              });
              if (r.ok) onDone(r.value.version);
              else setError(r.error);
            }}
          >
            {t("workflow.publish")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** 整体设置：名称和说明。 */
function InfoForm({ doc, change }: { doc: Doc; change: (fn: (d: Doc) => Doc, group?: string) => void }) {
  const { t } = useTranslation();
  return (
    <div className="space-y-4">
      <Field label={t("workflow.name")}>
        <input value={doc.name} maxLength={128} onChange={(e) => change((d) => ({ ...d, name: e.target.value }), "name")} className={inputCls} />
      </Field>
      <Field label={t("workflow.description")}>
        <textarea rows={4} maxLength={1024} value={doc.description} onChange={(e) => change((d) => ({ ...d, description: e.target.value }), "description")} className={areaCls} />
      </Field>
    </div>
  );
}

function Editor({ initial, report }: { initial: Workflow; report: ReportItem[] }) {
  const { t } = useTranslation();
  const { notify } = useStore();
  const label = useNodeLabel();
  const { wf, doc, state, error, steps, epoch, change, flush, reload, latest, undo, redo, bump } = useDraft(initial, (name) => notify(t("workflow.draftKept", { name: name || t("workflow.unnamed") })));
  const catalog = useApi(wfApi.catalog);
  const secrets = useApi(() => wfApi.secrets(wf.id));
  const [path, setPath] = useState<string[]>([]);
  const [selected, setSelected] = useState<string | null>(null);
  const [panel, setPanel] = useState<Panel | "info">(report.length ? "assist" : null);
  const [assistSteps, setAssistSteps] = useState<AssistStep[]>([]);
  const [assistLate, setAssistLate] = useState<AssistLate | null>(null);
  const [palette, setPalette] = useState(false);
  const [publishing, setPublishing] = useState(false);
  const [view, setView] = useState(0);
  const [last, setLast] = useState<RunDetail | null>(null);
  const [run, setRun] = useState<number | null>(null);
  const [inputs, setInputs] = useState<Record<string, Json>>({});
  const [runError, setRunError] = useState<string | null>(null);
  const { busy, run: act } = useAction();
  const center = useRef<(() => { x: number; y: number }) | null>(null);
  const chat = wf.mode === "chat";

  // 撤销或替换后，正打开的循环体可能已经不在了
  const graph = graphAt(doc.spec, path);
  useEffect(() => {
    if (!graph) setPath([]);
  }, [graph]);
  const g: Graph = graph ?? doc.spec;
  const at = graph ? path : [];
  const node = g.nodes.find((n) => n.id === selected) ?? null;
  const problems = wf.problems ?? [];
  const counts = useMemo(() => {
    const m: Record<string, number> = {};
    for (const p of problems) if (p.node) m[p.node] = (m[p.node] ?? 0) + 1;
    // 循环体里的问题也标在容器上，不打开也看得到
    const roll = (x: Graph): number =>
      x.nodes.reduce((sum, n) => {
        const b = bodyOf(n);
        if (b) m[n.id] = (m[n.id] ?? 0) + roll(b);
        return sum + (m[n.id] ?? 0);
      }, 0);
    roll(doc.spec);
    return m;
  }, [problems, doc.spec]);
  const statuses = useMemo(() => {
    const rank = ["pending", "skipped", "succeeded", "canceled", "failed", "unknown", "waiting", "running"];
    const m: Record<string, string> = {};
    for (const n of last?.nodes ?? []) {
      const id = baseId(n.node_id);
      if (rank.indexOf(n.status) >= rank.indexOf(m[id] ?? "pending")) m[id] = n.status;
    }
    for (const [k, v] of Object.entries(m)) if (v === "pending") delete m[k];
    return m;
  }, [last]);

  const edit = (fn: (g: Graph) => Graph, group?: string) => change((d) => ({ ...d, spec: updateGraph(d.spec, at, fn) }), group);
  const select = (id: string | null) => {
    setSelected(id);
    if (id) setPanel("node");
    else if (panel === "node") setPanel(null);
  };
  const open = (id: string) => {
    const n = g.nodes.find((x) => x.id === id);
    if (n && bodyOf(n)) {
      setPath([...at, id]);
      select(null);
      setView((v) => v + 1);
    }
  };
  const add = (type: string, where?: { x: number; y: number }) => {
    const id = freshId(doc.spec, type);
    const n: WfNode = { id, type, config: newConfig(type, id, catalog.data?.models[0]?.name ?? "") };
    if (type === "human") n.config!.actions = [{ id: "approve", label: t("workflow.approve") }, { id: "reject", label: t("workflow.reject") }];
    const places = positions(g, doc.layout);
    // 点击添加：接在选中的节点后面；它原来接着别的节点时，插到中间
    const from = !where && node && node.type !== "end" ? node : null;
    const exits = from && exitsOf(from);
    const out = from ? g.edges.filter((e) => e.from === from.id) : [];
    const free = exits?.find((x) => !out.some((e) => e.when === x));
    const between = from && !exits && out.length === 1 && !["if", "switch", "classify", "human"].includes(type) ? out[0] : null;
    const pos = where ?? (from ? { x: places[from.id].x + 290, y: places[from.id].y + (between ? 0 : out.length * 110) } : center.current?.() ?? { x: 0, y: 0 });
    change((d) => {
      const spec = updateGraph(d.spec, at, (x) => ({
        nodes: [...x.nodes, n],
        edges: [
          ...x.edges.filter((e) => e !== between),
          ...(between ? [{ from: between.from, to: id }, { from: id, to: between.to }] : from && !exits ? [{ from: from.id, to: id }] : from && free ? [{ from: from.id, to: id, when: free }] : []),
        ],
      }));
      const layout = { ...d.layout, [id]: { x: Math.round(pos.x), y: Math.round(pos.y) } };
      // 其他节点的位置也定下来，免得加一个节点就整张图重排
      for (const [k, p] of Object.entries(places)) if (layout[k]?.x === undefined) layout[k] = { ...layout[k], ...p };
      if (between) for (const [k, p] of Object.entries(places)) if (p.x > places[from!.id].x + 10) layout[k] = { ...layout[k], x: p.x + 290, y: p.y };
      return { ...d, spec, layout };
    });
    select(id);
    setPalette(false);
  };
  const remove = (gone: string[], edges: string[] = []) => {
    const drop = new Set(edges);
    const nodes = gone.filter((id) => !["start", "end"].includes(g.nodes.find((n) => n.id === id)?.type ?? ""));
    if (!nodes.length && !drop.size) return;
    edit((x) => {
      const y = removeNodes(x, nodes);
      return { ...y, edges: y.edges.filter((e) => !drop.has(edgeKey(e))) };
    });
    if (selected && nodes.includes(selected)) select(null);
  };
  const copy = (n: WfNode) => {
    // 循环体里的节点也要换新 id
    let spec: Spec = { version: 1, nodes: [structuredClone(n)], edges: [] };
    let layout: Layout = {};
    eachNode({ nodes: [n], edges: [] }, (x) => {
      layout[x.id] = doc.layout[x.id] ?? {};
    });
    const inside: string[] = [];
    eachNode(spec, (x) => inside.push(x.id));
    const taken: Spec = { ...doc.spec, nodes: [...doc.spec.nodes] };
    for (const old of inside) {
      const type = n.id === old ? n.type : old.replace(/_\d+$/, "");
      const id = freshId(taken, type);
      taken.nodes.push({ id, type: "end" });
      ({ spec, layout } = renameNode(spec, layout, old, id));
    }
    const made = spec.nodes[0];
    const p = positions(g, doc.layout)[n.id];
    change((d) => ({ ...d, spec: updateGraph(d.spec, at, (x) => ({ ...x, nodes: [...x.nodes, made] })), layout: { ...d.layout, ...layout, [made.id]: { ...layout[made.id], x: p.x + 40, y: p.y + 100 } } }));
    select(made.id);
  };
  const rename = (from: string, to: string) => {
    const used = new Set<string>();
    eachNode(doc.spec, (n) => used.add(n.id));
    if (!/^[A-Za-z][A-Za-z0-9_-]{0,63}$/.test(to) || used.has(to) || ["iter", "loop", "secret", "sys", "conv"].includes(to)) return false;
    change((d) => ({ ...d, ...renameNode(d.spec, d.layout, from, to) }));
    setSelected(to);
    return true;
  };
  const replace = (spec: Spec, layout?: Layout) => {
    change((d) => ({ ...d, spec, layout: layout ?? d.layout }));
    setPath([]);
    select(null);
    bump();
    setView((v) => v + 1);
  };

  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement;
      if (!(e.metaKey || e.ctrlKey) || e.key.toLowerCase() !== "z" || el.closest("input, textarea, select, [role=dialog]")) return;
      e.preventDefault();
      if (e.shiftKey) redo();
      else undo();
    };
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  });

  const start = doc.spec.nodes.find((n) => n.type === "start");
  const fields = start?.config?.fields as Workflow["fields"];
  const values = { ...fieldDefaults(fields), ...Object.fromEntries(Object.entries(inputs).filter(([k]) => fields?.some((f) => f.name === k))) };
  const live: Workflow = { ...wf, fields, opening: start?.config?.opening, suggestions: start?.config?.suggestions };
  const saveLabel = { saved: t("workflow.saved"), dirty: t("workflow.unsaved"), saving: t("workflow.saving"), failed: t("workflow.saveFailed"), conflict: t("workflow.conflict") }[state];
  const loose = problems.filter((p) => !p.node);

  const title =
    panel === "node" && node ? label(node.type) : panel === "run" ? t(chat ? "workflow.previewChat" : "workflow.tryRun") : panel === "assist" ? t("workflow.assistant") : panel === "info" ? t("workflow.info") : panel && panel !== "node" ? t(`workflow.panel.${panel}`) : "";
  return (
    <div className="flex h-full flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-neutral-200 px-3 py-2">
        <Link to="/workflows" aria-label={t("pages.workflows")} className={iconBtn}>
          <ArrowLeft size={16} />
        </Link>
        <button type="button" onClick={() => setPanel("info")} className="max-w-56 min-w-0 truncate text-sm font-semibold text-neutral-900 hover:text-brand-600">
          {doc.name || t("workflow.unnamed")}
        </button>
        <span role="status" title={error} className={cx("text-xs", state === "failed" || state === "conflict" ? "text-red-600" : "text-neutral-500")}>
          {saveLabel}
        </span>
        {state === "failed" && (
          <Button size="sm" variant="ghost" onClick={() => void flush()}>
            {t("workflow.retrySave")}
          </Button>
        )}
        <span className="flex">
          <button type="button" aria-label={t("workflow.undo")} title={t("workflow.undo")} disabled={!steps.undo} onClick={undo} className={iconBtn}>
            <Undo2 size={15} />
          </button>
          <button type="button" aria-label={t("workflow.redo")} title={t("workflow.redo")} disabled={!steps.redo} onClick={redo} className={iconBtn}>
            <Redo2 size={15} />
          </button>
          <button
            type="button"
            aria-label={t("workflow.tidy")}
            title={t("workflow.tidy")}
            className={iconBtn}
            onClick={() => {
              const p = autoLayout(g);
              change((d) => ({ ...d, layout: { ...d.layout, ...Object.fromEntries(Object.entries(p).map(([k, v]) => [k, { ...d.layout[k], ...v }])) } }));
              setView((v) => v + 1);
            }}
          >
            <LayoutTemplate size={15} />
          </button>
        </span>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          <Button size="sm" variant="ghost" onClick={() => setPanel("assist")}>
            {t("workflow.assistant")}
          </Button>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button size="sm" variant="ghost">
                {t("workflow.manage")}
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              {PANELS.filter((k) => wf.is_owner || EDITOR_PANELS.includes(k)).map((k) => (
                <DropdownMenuItem key={k} onSelect={() => setPanel(k)}>
                  {t(`workflow.panel.${k}`)}
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>
          {wf.run_version > 0 && (
            <Link to={`/workflows/${wf.id}/use`} className={buttonCls("ghost", "sm")}>
              {t("workflow.openLive")}
            </Link>
          )}
          <Button size="sm" variant="secondary" onClick={() => setPanel("run")}>
            <Play size={13} /> {t(chat ? "workflow.previewChat" : "workflow.tryRun")}
          </Button>
          {wf.is_owner ? (
            <Button size="sm" onClick={() => void flush().then(() => setPublishing(true))}>
              {t("workflow.publish")}
            </Button>
          ) : (
            <span className="text-xs text-neutral-500">{t("workflow.ownerPublishes", { name: wf.owner_name })}</span>
          )}
        </div>
      </div>
      {wf.suspended && <div className="shrink-0 border-b border-red-500 px-4 py-2 text-[13px]">{t("workflow.suspendedHint", { note: wf.suspend_note || "—" })}</div>}
      {state === "conflict" && (
        <div className="flex shrink-0 flex-wrap items-center gap-3 border-b border-red-500 px-4 py-2 text-[13px]">
          {t("workflow.conflictHint")}
          <Button size="sm" variant="secondary" onClick={() => location.reload()}>
            {t("workflow.reloadPage")}
          </Button>
        </div>
      )}
      {loose.length > 0 && <div className="shrink-0 border-b border-neutral-200 px-4 py-1.5 text-xs text-red-600">{loose.map((p) => p.message).join("；")}</div>}

      <div className="relative flex min-h-0 flex-1">
        <div className={cx("w-44 shrink-0 overflow-y-auto border-r border-neutral-200 bg-card p-2 lg:static lg:block", palette ? "absolute inset-y-0 left-0 z-20" : "hidden")} aria-label={t("workflow.addNode")} role="group">
          {NODE_GROUPS.map((grp) => {
            const types = grp.types.filter((x) => chat || (x !== "answer" && x !== "assign"));
            return (
              <div key={grp.key} className="mb-2">
                <div className="px-2 py-1 text-xs text-neutral-500">{t(`workflow.group_.${grp.key}`)}</div>
                {types.map((type) => {
                  const Icon = NODE_ICONS[type];
                  return (
                    <button
                      key={type}
                      type="button"
                      draggable
                      data-add={type}
                      onDragStart={(e) => {
                        e.dataTransfer.setData("application/x-workflow-node", type);
                        e.dataTransfer.effectAllowed = "copy";
                      }}
                      onClick={() => add(type)}
                      className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[13px] text-neutral-800 hover:bg-neutral-100"
                    >
                      <Icon size={15} strokeWidth={1.7} className="shrink-0 text-brand-600" aria-hidden />
                      <span className="truncate">{label(type)}</span>
                    </button>
                  );
                })}
              </div>
            );
          })}
        </div>

        <div className="relative min-w-0 flex-1">
          <div className="absolute top-3 left-3 z-10 flex items-center gap-2">
            <Button size="sm" variant="secondary" className="bg-card lg:hidden" onClick={() => setPalette(!palette)}>
              <Plus size={14} /> {t("workflow.addNode")}
            </Button>
            {at.length > 0 && (
              <nav aria-label={t("workflow.path")} className="flex items-center gap-1 rounded-md border border-neutral-300 bg-card px-2.5 py-1 text-[13px]">
                {[null, ...at].map((id, i) => (
                  <span key={i} className="flex items-center gap-1">
                    {i > 0 && <span className="text-neutral-400">/</span>}
                    <button
                      type="button"
                      disabled={i === at.length}
                      className="text-brand-600 hover:underline disabled:text-neutral-900 disabled:no-underline"
                      onClick={() => {
                        setPath(at.slice(0, i));
                        select(null);
                        setView((v) => v + 1);
                      }}
                    >
                      {id ? doc.layout[id]?.title || id : t("workflow.root")}
                    </button>
                  </span>
                ))}
              </nav>
            )}
          </div>
          <Canvas
            graph={g}
            layout={doc.layout}
            view={`${at.join("/")}#${view}`}
            selected={selected}
            statuses={statuses}
            problems={counts}
            catalog={catalog.data}
            center={center}
            onSelect={select}
            onOpen={open}
            onMove={(moved) => change((d) => ({ ...d, layout: { ...d.layout, ...Object.fromEntries(Object.entries({ ...positions(g, d.layout), ...moved }).map(([k, v]) => [k, { ...d.layout[k], ...v }])) } }))}
            onConnect={(e) => edit((x) => (x.edges.some((o) => edgeKey(o) === edgeKey(e)) ? x : { ...x, edges: [...x.edges, e] }))}
            onDelete={remove}
            onDrop={add}
          />
        </div>

        {panel && (panel !== "node" || node) && (
          <aside aria-label={title} className="flex w-[26rem] max-w-full shrink-0 flex-col border-l border-neutral-200 bg-card max-lg:absolute max-lg:inset-y-0 max-lg:right-0 max-lg:z-20">
            <div className="flex shrink-0 items-center justify-between border-b border-neutral-200 px-4 py-2">
              <h2 className="text-[13px] font-semibold">{title}</h2>
              <button type="button" aria-label={t("workflow.close")} className={iconBtn} onClick={() => (panel === "node" ? select(null) : setPanel(null))}>
                <X size={15} />
              </button>
            </div>
            <div className="min-h-0 flex-1 overflow-y-auto p-4">
              {panel === "node" && node && (
                <NodePanel
                  key={node.id}
                  wf={wf}
                  doc={doc}
                  path={at}
                  node={node}
                  catalog={catalog.data}
                  secrets={(secrets.data ?? []).map((s) => s.name)}
                  problems={problems.filter((p) => p.node === node.id)}
                  last={last}
                  epoch={epoch}
                  flush={flush}
                  onChange={(n) => edit((x) => putNode(x, node.id, n), `node/${node.id}`)}
                  onTitle={(v) => change((d) => ({ ...d, layout: { ...d.layout, [node.id]: { ...d.layout[node.id], title: v || undefined } } }), `title/${node.id}`)}
                  onRename={(id) => rename(node.id, id)}
                  onCopy={() => copy(node)}
                  onRemove={() => remove([node.id])}
                  onOpen={() => open(node.id)}
                />
              )}
              {panel === "info" && <InfoForm doc={doc} change={change} />}
              {panel === "run" && catalog.data && !catalog.data.can_run && <Notice tone="warn" className="mb-4">{t("workflow.cannotRun")}</Notice>}
              {panel === "run" &&
                (chat ? (
                  <>
                    <ChatView
                      wf={live}
                      draft
                      beforeSend={async () => {
                        if (await flush()) return true;
                        throw new Error(t("workflow.notSaved"));
                      }}
                      onRun={setRun}
                    />
                    {run !== null && (
                      <details className="mt-4 border-t border-neutral-200 pt-3">
                        <summary className="mb-3 cursor-pointer text-[13px] font-medium">{t("workflow.runDetail")}</summary>
                        <RunView key={run} id={run} layout={doc.layout} onDetail={setLast} />
                      </details>
                    )}
                  </>
                ) : (
                  <div className="space-y-5">
                    {fields?.length ? <FieldsForm fields={fields} values={values} onChange={setInputs} /> : <p className="text-[13px] text-neutral-500">{t("workflow.noInputs")}</p>}
                    <Button
                      size="sm"
                      variant="secondary"
                      disabled={busy || !fieldsReady(fields, values)}
                      onClick={async () => {
                        const r = await act(async () => {
                          if (!(await flush())) throw new Error(t("workflow.notSaved"));
                          return wfApi.run(wf.id, values, true);
                        });
                        setRunError(r.ok ? null : r.error);
                        if (r.ok) {
                          setLast(null);
                          setRun(r.value.id);
                        }
                      }}
                    >
                      <Play size={13} /> {t("workflow.startRun")}
                    </Button>
                    {runError && <ErrorNote>{runError}</ErrorNote>}
                    {run !== null && <RunView key={run} id={run} layout={doc.layout} onDetail={setLast} />}
                  </div>
                ))}
              {panel === "runs" && <RunsPanel wf={wf} layout={doc.layout} />}
              {panel === "versions" && (
                <VersionsPanel
                  wf={wf}
                  spec={doc.spec}
                  layout={doc.layout}
                  onRestore={(v) => {
                    replace(v.spec!, v.layout);
                    notify(t("workflow.restored", { version: v.version }));
                  }}
                />
              )}
              {panel === "triggers" && <TriggersPanel wf={wf} />}
              {panel === "secrets" && <SecretsPanel wf={wf} onChanged={secrets.reload} />}
              {panel === "keys" && <KeysPanel wf={wf} />}
              {panel === "share" && <SharePanel key={`${wf.shared_version}/${wf.pending_version}`} wf={wf} onChanged={() => void reload()} />}
              {panel === "site" && <SitePanel wf={wf} />}
              {panel === "members" && <MembersPanel wf={wf} />}
              {panel === "tests" && <TestsPanel wf={wf} layout={doc.layout} beforeRun={flush} />}
              {panel === "assist" && (
                <div className="space-y-4">
                  {report.length > 0 && (
                    <Item label={t("workflow.report")}>
                      <Report items={report} />
                    </Item>
                  )}
                  <AssistPanel wf={wf} spec={doc.spec} layout={doc.layout} report={report} catalog={catalog.data} node={selected ?? undefined} steps={assistSteps} setSteps={setAssistSteps} late={assistLate} setLate={setAssistLate} latest={latest} onApply={(s) => replace(s)} />
                </div>
              )}
            </div>
          </aside>
        )}
      </div>
      {publishing && (
        <PublishDialog
          wf={wf}
          spec={doc.spec}
          layout={doc.layout}
          problems={problems}
          flush={flush}
          onClose={() => setPublishing(false)}
          onDone={(v) => {
            setPublishing(false);
            notify(t("workflow.published", { version: v }));
            void reload();
          }}
        />
      )}
    </div>
  );
}

export default function WorkflowEditor() {
  const { t } = useTranslation();
  const id = Number(useParams().id);
  const { state } = useLocation() as { state: { report?: ReportItem[] } | null };
  const wf = useApi(() => wfApi.get(id));
  return (
    <LoadState loading={wf.loading && !wf.data} error={wf.data ? null : wf.error} onRetry={wf.reload}>
      {wf.data &&
        (wf.data.can_edit ? (
          <Editor key={wf.data.id} initial={wf.data} report={state?.report ?? []} />
        ) : (
          <div className="p-6">
            <Notice>
              {t("workflow.notOwner")}{" "}
              <Link to={`/workflows/${id}/use`} className="font-medium text-brand-600 hover:underline">
                {t("workflow.openLive")}
              </Link>
            </Notice>
          </div>
        ))}
    </LoadState>
  );
}
