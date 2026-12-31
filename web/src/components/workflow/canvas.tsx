/** 画布：一次显示一层图，容器的循环体点进去看。数据以流程定义为准，这里只负责画和操作。 */
import { useCallback, useEffect, useMemo, useRef } from "react";
import { Background, Controls, Handle, MiniMap, Position, ReactFlow, ReactFlowProvider, useEdgesState, useNodesState, useReactFlow, type Connection, type Edge, type Node, type NodeProps } from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import { Bot, BotMessageSquare, Braces, CircleAlert, CirclePlay, CircleStop, Code, FileText, GitBranch, GitMerge, Globe, HelpCircle, Library, ListFilter, MessageSquareText, Pencil, Repeat, Repeat2, Route, SearchCheck, Sparkles, Tags, TextCursorInput, UserCheck, Workflow as WorkflowIcon, Wrench, type LucideIcon } from "lucide-react";
import { useTranslation } from "react-i18next";
import { edgeKey, exitsOf, isNodeType, NODE_W, positions, wouldCycle, type Catalog, type Graph, type Layout, type WfEdge, type WfNode } from "../../lib/workflow";
import { useDark } from "../kou-root";
import { cx } from "../ui";
import { STATUS_COLOR } from "./run-view";

export const NODE_ICONS: Record<string, LucideIcon> = {
  start: CirclePlay,
  end: CircleStop,
  llm: Sparkles,
  classify: Tags,
  extract: TextCursorInput,
  assistant: BotMessageSquare,
  agent: Bot,
  knowledge: Library,
  research: SearchCheck,
  document: FileText,
  http: Globe,
  tool: Wrench,
  workflow: WorkflowIcon,
  if: GitBranch,
  switch: Route,
  iterate: Repeat,
  loop: Repeat2,
  aggregate: GitMerge,
  template: Braces,
  code: Code,
  list: ListFilter,
  human: UserCheck,
  answer: MessageSquareText,
  assign: Pencil,
};

export function useNodeLabel() {
  const { t } = useTranslation();
  return useCallback((type: string) => (isNodeType(type) ? t(`workflow.node.${type}`) : type), [t]);
}

interface CardData extends Record<string, unknown> {
  n: WfNode;
  title?: string;
  status?: string;
  problems: number;
  summary: string;
}

const handleCls = "!h-2.5 !w-2.5 !border-2 !border-(--vp-bg) !bg-(--color-neutral-400)";

function NodeCard({ data, selected }: NodeProps<Node<CardData>>) {
  const { t } = useTranslation();
  const label = useNodeLabel();
  const { n, status, problems } = data;
  const Icon = NODE_ICONS[n.type] ?? HelpCircle;
  const exits = exitsOf(n);
  const names = new Map<string, string>([
    ["true", t("workflow.exitTrue")],
    ["false", t("workflow.exitFalse")],
    ["else", t("workflow.exitElse")],
    ["success", t("workflow.exitSuccess")],
    ["error", t("workflow.exitError")],
    ["timeout", t("workflow.exitTimeout")],
    ...[...(n.config?.classes ?? []), ...(n.config?.actions ?? [])].map((c: any) => [c.id, c.name || c.label || c.id] as [string, string]),
  ]);
  return (
    <div
      data-node={n.id}
      data-status={status}
      className={cx("rounded-lg border bg-card text-[13px] shadow-[0_1px_3px_rgba(0,0,0,0.06)]", selected ? "border-brand-500 ring-2 ring-brand-200" : "border-neutral-300")}
      style={{ width: NODE_W, ...(status && !selected ? { borderColor: STATUS_COLOR[status] } : {}) }}
    >
      {n.type !== "start" && <Handle type="target" position={Position.Left} className={handleCls} style={exits ? { top: 22 } : undefined} />}
      <div className="flex items-center gap-2 px-3 py-2.5">
        <Icon size={16} strokeWidth={1.7} className="shrink-0 text-brand-600" aria-hidden />
        <div className="min-w-0 flex-1">
          <div className="truncate leading-5 font-medium text-neutral-900">{data.title || label(n.type)}</div>
          {data.summary && <div className="truncate text-xs leading-4 text-neutral-500">{data.summary}</div>}
        </div>
        {problems > 0 && (
          <span title={t("workflow.problems", { count: problems })}>
            <CircleAlert size={15} className="shrink-0 text-red-600" aria-label={t("workflow.problems", { count: problems })} />
          </span>
        )}
        {status && <span role="img" aria-label={status} className={cx("h-2 w-2 shrink-0 rounded-full", status === "running" && "animate-pulse")} style={{ background: STATUS_COLOR[status] }} />}
      </div>
      {exits ? (
        <div className="border-t border-neutral-200 py-1">
          {exits.map((x) => (
            <div key={x} className="relative px-3 py-0.5 text-right text-xs leading-5 text-neutral-600">
              <span className="block truncate">{names.get(x) ?? x}</span>
              <Handle id={x} type="source" position={Position.Right} className={handleCls} />
            </div>
          ))}
        </div>
      ) : (
        n.type !== "end" && <Handle id="out" type="source" position={Position.Right} className={handleCls} />
      )}
    </div>
  );
}

const nodeTypes = { wf: NodeCard };

function summary(n: WfNode, catalog: Catalog | null): string {
  const c = n.config ?? {};
  const model = c.model && c.model !== "todo" ? (catalog?.models.find((m) => m.name === c.model)?.title ?? c.model) : "";
  if (n.type === "tool") return c.connection && c.connection !== "todo" ? `${c.connection} / ${c.tool}` : "";
  if (n.type === "http") return `${c.method ?? ""} ${c.url ?? ""}`.trim();
  if (n.type === "code") return c.language === "python" ? "Python" : c.language === "jinja2" ? "Jinja2" : "JavaScript";
  if (n.type === "start") return (c.fields ?? []).map((f: any) => f.label || f.name).join("、");
  if (n.type === "human") return c.title ?? "";
  if (n.type === "iterate" || n.type === "loop") return c.body ? `${Math.max(0, c.body.nodes.length - 2)}` : "";
  return model || String(c.template ?? c.text ?? c.query ?? "").slice(0, 60);
}

export interface CanvasProps {
  graph: Graph;
  layout: Layout;
  /** 换一层图或整体替换时变化，画布据此重新适应窗口。 */
  view: string;
  selected: string | null;
  statuses: Record<string, string>;
  problems: Record<string, number>;
  catalog: Catalog | null;
  onSelect: (id: string | null) => void;
  onOpen: (id: string) => void;
  onMove: (moved: Record<string, { x: number; y: number }>) => void;
  onConnect: (e: WfEdge) => void;
  onDelete: (nodes: string[], edges: string[]) => void;
  onDrop: (type: string, at: { x: number; y: number }) => void;
  /** 供外部查询画布中心，用来放新节点。 */
  center: React.RefObject<(() => { x: number; y: number }) | null>;
  readOnly?: boolean;
}

function Inner(p: CanvasProps) {
  const dark = useDark();
  const flow = useReactFlow();
  const box = useRef<HTMLDivElement>(null);
  const [nodes, setNodes, onNodesChange] = useNodesState<Node<CardData>>([]);
  const [edges, setEdges, onEdgesChange] = useEdgesState<Edge>([]);
  const places = useMemo(() => positions(p.graph, p.layout), [p.graph, p.layout]);

  useEffect(() => {
    setNodes((old) => {
      const before = new Map(old.map((n) => [n.id, n]));
      return p.graph.nodes.map((n) => ({
        ...before.get(n.id), // 留住量好的尺寸，避免闪一下
        id: n.id,
        type: "wf",
        position: places[n.id],
        selected: n.id === p.selected,
        deletable: n.type !== "start" && n.type !== "end",
        data: { n, title: p.layout[n.id]?.title, status: p.statuses[n.id], problems: p.problems[n.id] ?? 0, summary: summary(n, p.catalog) },
      }));
    });
  }, [p.graph, p.layout, places, p.selected, p.statuses, p.problems, p.catalog, setNodes]);
  useEffect(() => {
    setEdges((old) => {
      const chosen = new Set(old.filter((e) => e.selected).map((e) => e.id));
      return p.graph.edges.map((e) => ({ id: edgeKey(e), source: e.from, target: e.to, sourceHandle: e.when || "out", selected: chosen.has(edgeKey(e)), animated: p.statuses[e.from] === "succeeded" && p.statuses[e.to] === "running" }));
    });
  }, [p.graph.edges, p.statuses, setEdges]);

  useEffect(() => {
    const id = setTimeout(() => void flow.fitView({ padding: 0.2, maxZoom: 1 }), 60);
    return () => clearTimeout(id);
  }, [p.view, flow]);

  // 右侧面板打开后画布变窄，选中的节点被挡住时移回来
  const selected = useRef(p.selected);
  selected.current = p.selected;
  const reveal = useCallback(() => {
    const el = box.current;
    const n = selected.current ? flow.getInternalNode(selected.current) : undefined;
    if (!el || !n || n.dragging) return;
    const r = el.getBoundingClientRect();
    const at = flow.flowToScreenPosition(n.internals.positionAbsolute);
    const zoom = flow.getZoom();
    const out = Math.min(0, r.right - 24 - (at.x + NODE_W * zoom)) || Math.max(0, r.left + 24 - at.x);
    if (out) {
      const v = flow.getViewport();
      void flow.setViewport({ ...v, x: v.x + out }, { duration: 150 });
    }
  }, [flow]);
  useEffect(() => {
    const ro = new ResizeObserver(reveal);
    ro.observe(box.current!);
    return () => ro.disconnect();
  }, [reveal]);
  // 新加的节点要等画布放好才有位置
  useEffect(() => {
    const timer = setTimeout(reveal, 60);
    return () => clearTimeout(timer);
  }, [p.selected, reveal]);

  p.center.current = () => {
    const r = box.current?.getBoundingClientRect();
    return r ? flow.screenToFlowPosition({ x: r.left + r.width / 2, y: r.top + r.height / 2 }) : { x: 0, y: 0 };
  };

  const valid = (c: Connection | Edge) => !!c.source && !!c.target && c.source !== c.target && !wouldCycle(p.graph, c.source, c.target);

  return (
    <div
      ref={box}
      className="h-full w-full"
      onDragOver={(e) => e.preventDefault()}
      onDrop={(e) => {
        const type = e.dataTransfer.getData("application/x-workflow-node");
        if (type) p.onDrop(type, flow.screenToFlowPosition({ x: e.clientX, y: e.clientY }));
      }}
    >
      <ReactFlow
        nodes={nodes}
        edges={edges}
        nodeTypes={nodeTypes}
        onNodesChange={onNodesChange}
        onEdgesChange={onEdgesChange}
        onNodeClick={(_, n) => p.onSelect(n.id)}
        onNodeDoubleClick={(_, n) => p.onOpen(n.id)}
        onPaneClick={() => p.onSelect(null)}
        onNodeDragStop={(_, __, moved) => p.onMove(Object.fromEntries(moved.map((n) => [n.id, { x: Math.round(n.position.x), y: Math.round(n.position.y) }])))}
        onConnect={(c) => valid(c) && p.onConnect({ from: c.source, to: c.target, ...(c.sourceHandle && c.sourceHandle !== "out" ? { when: c.sourceHandle } : {}) })}
        isValidConnection={valid}
        onDelete={(d) => p.onDelete(d.nodes.map((n) => n.id), d.edges.map((e) => e.id))}
        deleteKeyCode={p.readOnly ? null : ["Delete", "Backspace"]}
        nodesDraggable={!p.readOnly}
        nodesConnectable={!p.readOnly}
        minZoom={0.15}
        fitView
        fitViewOptions={{ padding: 0.2, maxZoom: 1 }}
        style={{ colorScheme: dark ? "dark" : "light", "--xy-background-color": "var(--vp-well)", "--xy-edge-stroke": "var(--color-neutral-400)", "--xy-edge-stroke-selected": "var(--accent)" } as React.CSSProperties}
      >
        <Background gap={18} color="var(--color-neutral-300)" />
        <Controls showInteractive={false} position="bottom-left" />
        {p.graph.nodes.length > 12 && <MiniMap pannable className="max-md:!hidden" nodeColor="var(--color-neutral-300)" maskColor="color-mix(in srgb, var(--vp-well) 70%, transparent)" />}
      </ReactFlow>
    </div>
  );
}

export function Canvas(p: CanvasProps) {
  return (
    <ReactFlowProvider>
      <Inner {...p} />
    </ReactFlowProvider>
  );
}

