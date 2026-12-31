// 业务工作台的界面：纯函数，createElement 作参数（照 status-view.ts），方便单测。
import { computeMarks, docView, parseBlocks } from "./kb-doc-render.js";
import { localeTag, t } from "./i18n/index.js";
import { chartSeries, checkForm, checklistItems, formatDelta, formatValue, getPath, parseDocLines, rowWriteOf, statusTone, tableRows, type Board, type Citation, type KBaseItem, type WorkbenchAction, type WorkbenchPane, type WorkbenchWidget, type WidgetWidth } from "./workbench.js";

type H = (...args: any[]) => any;

/** 一个组件的数据状态；没有数据源的组件不用。 */
export type WidgetState =
  | { status: "loading" }
  | { status: "ready"; value: any }
  | { status: "forbidden" }
  | { status: "error"; error: string };

export interface PanelHandlers {
  /** 正在发送的按钮键；发送返回前同一个按钮不能再点 */
  sending: Set<string>;
  send: (key: string, action: WorkbenchAction, data: { row?: any; form?: Record<string, any> }) => void;
  refresh: (index: number) => void;
  formValues: (index: number) => Record<string, any>;
  setFormValue: (index: number, name: string, value: any) => void;
  formError: (index: number) => string;
  setFormError: (index: number, error: string) => void;
  /** 「查哪些库」里勾选的知识库标识 */
  selectedKBs?: string[];
  toggleKB?: (kb: string) => void;
  /** 点看板上的引用：在「原文」窗格打开 */
  openCitation?: (citation: Citation) => void;
  citationHref?: (citation: Citation) => string | undefined;
  /** 清单：勾选了哪些条目、勾选 / 取消 */
  checked?: (index: number) => string[];
  toggleCheck?: (index: number, id: string) => void;
  /** 表格：展开了哪一行的详情卡 */
  expandedRow?: (index: number) => number | undefined;
  toggleRow?: (index: number, row: number) => void;
  /** 无权限时「去申请」的链接（dsh-ee 网页上这个连接的页面） */
  requestHref?: (connection: string) => string | undefined;
  /** 网页版：没有 AI，发给 AI 的按钮标成「↗」，点了到 DSH 里继续 */
  viaDSH?: boolean;
  /** 删除行的按钮点过一次、等待再点一次确认 */
  armed?: (key: string, row?: any) => boolean;
}

/** 按钮文字：网页版里发给 AI 的按钮后面加「↗」（提交到表的表单不算）。 */
function actionLabel(handlers: PanelHandlers, action: WorkbenchAction): string {
  return handlers.viaDSH && !action.table ? `${action.label} ↗` : action.label;
}

/** 按钮的样式：写表删除是红字，点过一次待确认时整个变红并改成「确认删除」。 */
function actionButton(h: H, handlers: PanelHandlers, key: string, action: WorkbenchAction, onClick: () => void, row?: any) {
  const write = rowWriteOf(action);
  const armed = write === "delete" && !!handlers.armed?.(key, row);
  return button(h, armed ? t("workbenchView.confirmDelete") : actionLabel(handlers, action), onClick, handlers.sending.has(key), key, armed ? "armed" : write === "delete" ? "danger" : "link");
}

// 视觉：kou_UI——用线分区、不套卡片；数字等宽；状态是细边小标，红色只给有问题的；图表用同一个强调色的深浅。
// 颜色是 kou 的那一套，亮暗跟着宿主的 color-scheme；宿主可以用 --ee-accent、--ee-accent-fg 换强调色。
// 这些变量用 @property 登记成颜色，在 .dshee-root 上算成具体颜色再往下传。
const mono = "ui-monospace, 'SF Mono', SFMono-Regular, Menlo, Consolas, monospace";
const muted = { color: "var(--ee-muted)", fontSize: 12 };
const section = { borderTop: "1px solid var(--ee-border-strong)", paddingTop: 12, boxSizing: "border-box" as const, minWidth: 0, height: "100%" };
const buttonStyle = { display: "inline-flex", alignItems: "center", gap: 6, border: "1px solid var(--ee-border-strong)", borderRadius: 6, background: "transparent", color: "inherit", cursor: "pointer", padding: "0 10px", height: 28, fontSize: 12, fontWeight: 500, lineHeight: 1, whiteSpace: "nowrap" as const, fontFamily: "inherit" };
const primaryButton = { ...buttonStyle, border: "1px solid var(--ee-a)", background: "var(--ee-a)", color: "var(--ee-a-fg)", height: 34, padding: "0 16px", fontSize: 13 };
/** 图表序列的颜色：第一个是强调色，互不相关的几组才用到后面的 */
export const seriesColors = ["var(--ee-a)", "#4a78d8", "#1f9684", "#9a6bb8"];
const widgetNames = (): Record<WorkbenchWidget["type"], string> => ({ metric: t("workbenchView.widgetMetric"), table: t("workbenchView.widgetTable"), chart: t("workbenchView.widgetChart"), checklist: t("workbenchView.widgetChecklist"), form: t("workbenchView.widgetForm"), actions: t("workbenchView.widgetActions"), markdown: t("workbenchView.widgetMarkdown"), heading: "", board: t("workbenchView.widgetBoard"), kb_scope: t("workbenchView.widgetKbScope") });
const isNumeric = (format?: string) => format === "money" || format === "number" || format === "compact" || format === "percent";

const colorProp = (name: string, initial: string) => `@property ${name}{syntax:"<color>";inherits:true;initial-value:${initial}}`;

/**
 * 面板的样式表：变量、12 栏网格与容器查询（窄于 600 像素时每个组件占满一行，指标两个一行）、悬停与焦点效果。
 * 内联样式写不了这些，所以放在面板里的一个 <style> 里，类名都带 dshee- 前缀。
 */
export const panelCss = [
  colorProp("--ee-a", "#b04c06"), colorProp("--ee-a-fg", "#fff"), colorProp("--ee-alert", "#c4124a"),
  colorProp("--ee-muted", "#565b66"), colorProp("--ee-border", "#e8e9eb"), colorProp("--ee-border-strong", "#d3d5d9"), colorProp("--ee-soft", "#f7f8f8"),
  "@keyframes dshee-in{from{opacity:.2}to{opacity:1}}",
  "@keyframes dshee-pulse{0%,100%{opacity:.45}50%{opacity:.9}}",
  // 亮暗跟宿主的 color-scheme 走（DSH 和网页都会设）
  ".dshee-root{container-type:inline-size;"
    + "--ee-a:var(--ee-accent,light-dark(#b04c06,#ee9550));--ee-a-fg:var(--ee-accent-fg,light-dark(#fff,#1a1c21));--ee-alert:light-dark(#c4124a,#f2587a);"
    + "--ee-muted:light-dark(#565b66,#a3a8b3);--ee-border:light-dark(rgba(15,23,42,.08),rgba(255,255,255,.08));--ee-border-strong:light-dark(rgba(15,23,42,.17),rgba(255,255,255,.17));--ee-soft:light-dark(rgba(15,23,42,.03),rgba(255,255,255,.045))}",
  ".dshee-grid{display:grid;grid-template-columns:repeat(12,minmax(0,1fr));gap:28px 20px;align-items:stretch}",
  ".dshee-grid>.dshee-w{grid-column:span 12;min-width:0}",
  ".dshee-grid>.dshee-w-metric{grid-column:span 6}",
  "@container (min-width:600px){.dshee-grid>.dshee-w-quarter{grid-column:span 3}.dshee-grid>.dshee-w-third{grid-column:span 4}.dshee-grid>.dshee-w-half{grid-column:span 6}.dshee-grid>.dshee-w-wide{grid-column:span 8}.dshee-grid>.dshee-w-full{grid-column:span 12}.dshee-grid{gap:32px}}",
  "@container (max-width:680px){.dshee-td,th.dshee-th{padding-left:7px!important;padding-right:7px!important}}",
  "@container (min-width:900px){.dshee-grid{gap:36px 40px}}",
  ".dshee-btn{transition:background .15s,border-color .15s}.dshee-btn:hover:not(:disabled){background:var(--ee-soft)!important;border-color:var(--ee-muted)}",
  ".dshee-btn:focus-visible,.dshee-link:focus-visible{outline:2px solid var(--ee-a);outline-offset:2px}",
  ".dshee-primary:hover:not(:disabled){background:color-mix(in srgb,var(--ee-a) 88%,currentColor)!important;border-color:transparent}",
  ".dshee-link{color:var(--ee-a)!important}.dshee-link:hover:not(:disabled){text-decoration:underline;text-underline-offset:3px}",
  ".dshee-danger{color:var(--ee-alert)!important}.dshee-armed{background:var(--ee-alert)!important;border-color:var(--ee-alert)!important;color:var(--ee-a-fg)!important}",
  ".dshee-row{transition:background .12s}.dshee-row:hover{background:var(--ee-soft)}",
  "tbody>tr:last-child>.dshee-td{border-bottom:0!important}",
  ".dshee-input{transition:border-color .15s,box-shadow .15s}.dshee-input:focus{outline:none;border-color:var(--ee-a)!important;box-shadow:0 0 0 3px color-mix(in srgb,var(--ee-a) 15%,transparent)}",
  ".dshee-refresh{opacity:0;transition:opacity .15s}.dshee-sec:hover .dshee-refresh,.dshee-refresh:focus-visible{opacity:1}@media (hover:none){.dshee-refresh{opacity:.7}}",
  ".dshee-bar{transition:opacity .15s}.dshee-plot:hover .dshee-bar{opacity:.45}.dshee-plot .dshee-slot:hover .dshee-bar{opacity:1}",
  "@media (prefers-reduced-motion:reduce){.dshee-root *{animation:none!important;transition:none!important}}",
].join("");

function button(h: H, label: any, onClick: () => void, disabled = false, key?: string, variant: "default" | "primary" | "danger" | "armed" | "link" = "default") {
  const plain = variant === "link" || variant === "danger";
  const style = variant === "primary" ? primaryButton : plain ? { ...buttonStyle, border: "1px solid transparent", padding: 0 } : buttonStyle;
  const extra = { default: "", primary: " dshee-primary", danger: " dshee-link dshee-danger", armed: " dshee-armed", link: " dshee-link" }[variant];
  return h("button", { key, type: "button", onClick, disabled, className: `${plain ? "" : "dshee-btn"}${extra}`.trim(), style: { ...style, opacity: disabled ? 0.5 : 1, cursor: disabled ? "default" : "pointer" } }, label);
}

/** 线条小图标：刷新、展开、向右。 */
function glyph(h: H, name: "refresh" | "chevron" | "arrow", size = 14, style: Record<string, any> = {}) {
  const d = { refresh: "M20 11a8 8 0 1 0-2.3 6.2M20 4.5V11h-6.5", chevron: "M9 6l6 6-6 6", arrow: "M5 12h14M13 6l6 6-6 6" }[name];
  return h("svg", { viewBox: "0 0 24 24", width: size, height: size, fill: "none", stroke: "currentColor", strokeWidth: 1.75, "aria-hidden": true, style: { display: "block", flex: "0 0 auto", ...style } }, h("path", { d }));
}

function refreshButton(h: H, refresh: () => void) {
  return h("button", { type: "button", onClick: refresh, "aria-label": t("common.refresh"), title: t("common.refresh"), className: "dshee-refresh", style: { border: 0, background: "transparent", padding: 3, color: "var(--ee-muted)", cursor: "pointer" } }, glyph(h, "refresh", 13));
}

function header(h: H, widget: WorkbenchWidget, refresh?: () => void, aside?: any) {
  return h("div", { style: { display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8, marginBottom: 12, minHeight: 20 } },
    h("strong", { style: { fontSize: 13, fontWeight: 600, minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" } }, widget.title || widgetNames()[widget.type]),
    h("span", { style: { display: "flex", alignItems: "center", gap: 6, flex: "0 0 auto" } },
      refresh ? refreshButton(h, refresh) : null,
      aside ?? null));
}

const chip = { display: "inline-flex", alignItems: "center", gap: 5, padding: "0 7px", height: 20, borderRadius: 4, border: "1px solid var(--ee-border-strong)", fontSize: 12, lineHeight: 1, whiteSpace: "nowrap" as const, boxSizing: "border-box" as const };

/** 状态标签：细边小标。有问题的带红点，要留意的用强调色，其余是普通文字。 */
export function statusPill(h: H, value: unknown, text: string) {
  const tone = statusTone(value);
  return h("span", { "data-status": tone, style: { ...chip, color: tone === "bad" ? "var(--ee-alert)" : tone === "warn" ? "var(--ee-a)" : "var(--ee-muted)" } },
    tone === "bad" ? h("span", { "aria-hidden": true, style: { width: 6, height: 6, borderRadius: "50%", background: "var(--ee-alert)" } }) : null,
    text);
}

/** 单元格：status 格式显示成标签，其余按格式出文字。 */
function cell(h: H, value: unknown, format?: string) {
  const text = formatValue(value, format === "status" ? undefined : format);
  return format === "status" && text !== "—" ? statusPill(h, value, text) : text;
}

/** 骨架屏：几条呼吸的灰条，按组件的样子排。 */
export function skeleton(h: H, shape: "metric" | "rows" | "chart" = "rows") {
  const bar = (key: number, width: string, height = 10) => h("div", { key, style: { width, height, borderRadius: 3, background: "color-mix(in srgb, currentColor 9%, transparent)", animation: "dshee-pulse 1.4s ease-in-out infinite" } });
  const bars = shape === "metric" ? [bar(0, "55%", 26)]
    : shape === "chart" ? [bar(0, "100%", 150)]
    : [bar(0, "90%"), bar(1, "75%"), bar(2, "82%")];
  return h("div", { "data-state": "loading", "aria-busy": "true", style: { display: "grid", gap: 9, padding: "4px 0" } },
    ...bars,
    h("span", { style: { position: "absolute", width: 1, height: 1, overflow: "hidden", clip: "rect(0 0 0 0)" } }, t("common.loading")));
}

/** 加载中、出错、无权限三种状态；返回 null 表示数据已就绪。原文窗格等简单场景用。 */
export function stateNote(h: H, state: WidgetState | undefined) {
  if (!state || state.status === "loading") return skeleton(h);
  if (state.status === "forbidden") return h("div", { "data-state": "forbidden", style: muted }, t("workbenchView.forbidden"));
  if (state.status === "error") return h("div", { "data-state": "error", style: { ...muted, color: "var(--ee-alert, #c4124a)", overflowWrap: "anywhere" } }, t("workbenchView.fetchFailed", { error: state.error }));
  return null;
}

/**
 * 有数据源的组件的四种状态：加载中（骨架屏）、无权限（缺什么、去申请）、出错（原因 + 重试）；
 * 数据就绪返回 null，空数据由各组件调 emptyView。
 */
export function stateView(h: H, index: number, widget: WorkbenchWidget, state: WidgetState | undefined, handlers: PanelHandlers, shape: "metric" | "rows" | "chart" = "rows") {
  if (!state || state.status === "loading") return skeleton(h, shape);
  if (state.status === "forbidden") {
    const connection = widget.source?.connection ?? "";
    const href = connection ? handlers.requestHref?.(connection) : undefined;
    return h("div", { "data-state": "forbidden", style: { ...muted, lineHeight: 1.6, display: "grid", gap: 4 } },
      h("span", null, t("workbenchView.forbiddenDetail", { connection: connection || t("workbenchView.thisDataSource"), tool: widget.source?.tool ?? "" })),
      href ? h("a", { href, target: "_blank", rel: "noopener noreferrer", className: "dshee-link", style: { fontWeight: 500, width: "fit-content", textDecoration: "none" } }, t("workbenchView.requestAccess")) : h("span", null, t("workbenchView.contactAdmin")));
  }
  if (state.status === "error") {
    return h("div", { "data-state": "error", role: "alert", style: { fontSize: 12, lineHeight: 1.6, display: "grid", gap: 8, justifyItems: "start" } },
      h("span", { style: { color: "var(--ee-alert)", overflowWrap: "anywhere" } }, t("workbenchView.fetchFailed", { error: state.error })),
      button(h, t("common.retry"), () => handlers.refresh(index), false, "retry"));
  }
  return null;
}

/** 空状态：一句说明 + 一个建议操作（配置里没写时给默认说明）。 */
export function emptyView(h: H, index: number, widget: WorkbenchWidget, handlers: PanelHandlers, fallback = t("common.noData")) {
  const action = widget.empty?.action;
  const key = `${index}:empty`;
  return h("div", { "data-state": "empty", style: { display: "grid", gap: 10, justifyItems: "start", fontSize: 13, padding: "6px 0 10px" } },
    h("span", { style: { color: "var(--ee-muted)", lineHeight: 1.6, maxWidth: 420 } }, widget.empty?.text || fallback),
    action ? button(h, actionLabel(handlers, action), () => handlers.send(key, action, {}), handlers.sending.has(key), key) : null);
}

export function metricView(h: H, widget: WorkbenchWidget, state: WidgetState | undefined, refresh: () => void, handlers?: PanelHandlers, index = 0) {
  const note = handlers ? stateView(h, index, widget, state, handlers, "metric") : stateNote(h, state);
  let body = note;
  if (!note) {
    const value = getPath((state as any).value, widget.field);
    const text = formatValue(value, widget.format);
    const delta = widget.delta_field ? formatDelta(getPath((state as any).value, widget.delta_field)) : undefined;
    body = h("div", { style: { display: "flex", alignItems: "baseline", gap: 10, flexWrap: "wrap" } },
      // key 跟着值走：值变了重新挂载，播一次淡入
      h("span", { key: text, "data-value": text, style: { fontFamily: mono, fontSize: 30, lineHeight: 1.1, fontWeight: 500, letterSpacing: "-0.04em", fontVariantNumeric: "tabular-nums", animation: "dshee-in .2s ease-out" } }, text),
      // 涨跌不等于好坏，不用红绿
      delta ? h("span", { style: { fontFamily: mono, fontSize: 12, letterSpacing: "-0.02em", color: "var(--ee-muted)" } }, delta.text) : null);
  }
  return h("section", { className: "dshee-sec", style: section },
    h("div", { style: { display: "flex", alignItems: "center", justifyContent: "space-between", gap: 6, marginBottom: 8, minHeight: 19 } },
      h("span", { style: { ...muted, minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" } }, widget.title || widgetNames().metric),
      refreshButton(h, refresh)),
    body);
}

const th = { textAlign: "left" as const, padding: "0 12px", height: 36, whiteSpace: "nowrap" as const, fontWeight: 500, fontSize: 12, color: "var(--ee-muted)", background: "var(--ee-soft)" };
const td = { padding: "6px 12px", height: 42, boxSizing: "border-box" as const, borderBottom: "1px solid var(--ee-border)", whiteSpace: "nowrap" as const, maxWidth: 280, overflow: "hidden", textOverflow: "ellipsis", verticalAlign: "middle" as const };
const numberCell = { fontFamily: mono, letterSpacing: "-0.02em", fontVariantNumeric: "tabular-nums" as const };

export function tableView(h: H, index: number, widget: WorkbenchWidget, state: WidgetState | undefined, handlers: PanelHandlers) {
  const note = stateView(h, index, widget, state, handlers);
  const columns = widget.columns ?? [];
  const actions = widget.row_actions ?? [];
  const detail = widget.detail ?? [];
  const open = handlers.expandedRow?.(index);
  let body: any = note;
  let count: any = null;
  if (!note) {
    const { rows, total } = tableRows((state as any).value, widget.rows);
    const span = columns.length + (actions.length ? 1 : 0) + (detail.length ? 1 : 0);
    if (rows.length) count = h("span", { style: muted }, t("workbenchView.countRows", { total }));
    body = rows.length === 0 ? emptyView(h, index, widget, handlers) : h("div", { style: { overflowX: "auto" } },
      h("table", { style: { width: "100%", borderCollapse: "collapse", fontSize: 13 } },
        h("thead", null, h("tr", null,
          detail.length ? h("th", { key: "toggle", style: { ...th, width: 14, paddingRight: 0 } }) : null,
          ...columns.map((column, c) => h("th", { key: c, className: "dshee-th", style: { ...th, textAlign: isNumeric(column.format) ? "right" : "left" } }, column.title)),
          actions.length ? h("th", { key: "actions", style: th }) : null)),
        h("tbody", null, ...rows.flatMap((row, r) => {
          const expanded = open === r;
          const line = h("tr", { key: r, className: "dshee-row", style: { cursor: detail.length ? "pointer" : "default", background: expanded ? "var(--ee-soft)" : undefined }, onClick: detail.length ? () => handlers.toggleRow?.(index, r) : undefined },
            detail.length ? h("td", { key: "toggle", className: "dshee-td", style: { ...td, paddingRight: 0, color: "var(--ee-muted)" } }, h("button", { type: "button", "aria-expanded": expanded, "aria-label": expanded ? t("workbenchView.collapseDetail") : t("workbenchView.expandDetail"), onClick: (event: any) => { event?.stopPropagation?.(); handlers.toggleRow?.(index, r); }, style: { border: 0, background: "transparent", padding: 0, color: "inherit", cursor: "pointer", display: "block" } }, glyph(h, "chevron", 13, { transform: expanded ? "rotate(90deg)" : "none", transition: "transform .15s" }))) : null,
            ...columns.map((column, c) => {
              const value = getPath(row, column.field);
              const numeric = isNumeric(column.format);
              return h("td", { key: c, className: "dshee-td", style: { ...td, ...(numeric || column.format === "date" ? numberCell : {}), fontWeight: c === 0 ? 500 : 400, textAlign: numeric ? "right" : "left" }, title: String(formatValue(value, column.format === "status" ? undefined : column.format) ?? "") }, cell(h, value, column.format));
            }),
            actions.length ? h("td", { key: "actions", className: "dshee-td", style: { ...td, textAlign: "right", maxWidth: "none" }, onClick: (event: any) => event?.stopPropagation?.() },
              h("span", { style: { display: "inline-flex", gap: 12 } },
                // 点了也不会变的「改状态」按钮不显示：已经是「已完成」的行，没必要再放一个「完成」
                ...actions.map((action, a) => {
                  if (rowWriteOf(action) === "set" && !action.prompt && Object.entries(action.set!).every(([field, value]) => String(getPath(row, field) ?? "") === String(value ?? ""))) return null;
                  const key = `${index}:row:${r}:${a}`;
                  return actionButton(h, handlers, key, action, () => handlers.send(key, action, { row }), row);
                }))) : null);
          if (!expanded) return [line];
          return [line, h("tr", { key: `${r}:detail` }, h("td", { colSpan: span, className: "dshee-td", style: { padding: "12px 16px 16px 38px", borderBottom: "1px solid var(--ee-border)", background: "var(--ee-soft)" } },
            h("dl", { "data-detail": r, style: { margin: 0, display: "grid", gridTemplateColumns: "max-content minmax(0, 1fr)", gap: "8px 20px", fontSize: 13, lineHeight: 1.6, animation: "dshee-in .2s ease-out" } },
              ...detail.flatMap((field, f) => [
                h("dt", { key: `t${f}`, style: { color: "var(--ee-muted)" } }, field.title),
                h("dd", { key: `d${f}`, style: { margin: 0, overflowWrap: "anywhere" } }, cell(h, getPath(row, field.field), field.format)),
              ]))))];
        }))),
      total > rows.length ? h("div", { style: { ...muted, padding: "8px 12px 0" } }, t("workbenchView.truncatedRows", { total, shown: rows.length })) : null);
  }
  return h("section", { className: "dshee-sec", style: section }, header(h, widget, () => handlers.refresh(index), count), body);
}

/** 图表：自己画（折线、柱状、饼图），不引入图表库。文字都是 HTML，图拉宽了字号不变。 */
export function chartView(h: H, index: number, widget: WorkbenchWidget, state: WidgetState | undefined, handlers: PanelHandlers) {
  const note = stateView(h, index, widget, state, handlers, "chart");
  let body: any = note;
  if (!note) {
    const data = chartSeries((state as any).value, widget);
    body = data.labels.length === 0 ? emptyView(h, index, widget, handlers) : widget.chart === "pie" ? pieChart(h, data) : xyChart(h, widget.chart === "bar" ? "bar" : "line", data);
  }
  return h("section", { className: "dshee-sec", style: section }, header(h, widget, () => handlers.refresh(index)), body);
}

type ChartData = ReturnType<typeof chartSeries>;

const swatch = (h: H, color: string) => h("span", { "aria-hidden": true, style: { width: 8, height: 8, borderRadius: 2, background: color, display: "inline-block", flex: "0 0 auto" } });

function legend(h: H, items: { label: string; color: string }[]) {
  return h("div", { style: { ...muted, display: "flex", flexWrap: "wrap", gap: "4px 16px", marginTop: 10 } },
    ...items.map((item, i) => h("span", { key: i, style: { display: "inline-flex", alignItems: "center", gap: 6 } }, swatch(h, item.color), item.label)));
}

function niceMax(max: number) {
  if (max <= 0) return 1;
  const step = 10 ** Math.floor(Math.log10(max));
  const units = max / step;
  return (units <= 1 ? 1 : units <= 1.5 ? 1.5 : units <= 2 ? 2 : units <= 3 ? 3 : units <= 4 ? 4 : units <= 6 ? 6 : units <= 8 ? 8 : 10) * step;
}

function xyChart(h: H, kind: "line" | "bar", data: ChartData) {
  const height = 180;
  const max = niceMax(Math.max(0, ...data.series.flatMap((s) => s.values)));
  const n = data.labels.length;
  const pct = (v: number) => (Math.max(0, v) / max) * 100;
  const xMid = (i: number) => ((i + 0.5) / n) * 100;
  const fmt = (v: number) => formatValue(v, data.series[0]?.format === "money" || data.series[0]?.format === "compact" ? "compact" : "number");
  const tip = (i: number) => data.series.map((s) => t("workbenchView.pointTip", { label: data.labels[i], series: s.title, value: formatValue(s.values[i], s.format) })).join("\n");
  const axis = { position: "absolute" as const, fontFamily: mono, fontSize: 12, letterSpacing: "-0.02em", lineHeight: 1, color: "var(--ee-muted)", whiteSpace: "nowrap" as const };
  const grid = [0, 0.5, 1].flatMap((f) => [
    h("div", { key: `g${f}`, style: { position: "absolute", left: 0, right: 0, bottom: `${f * 100}%`, borderTop: `1px solid var(--ee-border${f === 0 ? "-strong" : ""})` } }),
    h("span", { key: `t${f}`, style: { ...axis, right: "calc(100% + 8px)", bottom: `calc(${f * 100}% - 6px)` } }, fmt(max * f)),
  ]);
  const single = data.series.length === 1;
  // 柱子不多时直接把数标在柱子上，不用对着刻度读
  const labelled = kind === "bar" && single && n <= 12;
  const slots = data.labels.map((_, i) => h("div", { key: `s${i}`, className: "dshee-slot", title: tip(i), style: { position: "relative", flex: "1 1 0", minWidth: 0, height: "100%", display: "flex", alignItems: "flex-end", justifyContent: "center", gap: 2 } },
    ...(kind === "bar" ? data.series.map((s, si) => h("span", { key: si, className: "dshee-bar", "data-bar": s.values[i], style: { flex: "0 1 auto", width: `${60 / data.series.length}%`, maxWidth: 40, height: `${pct(s.values[i])}%`, minHeight: s.values[i] > 0 ? 2 : 0, borderRadius: "2px 2px 0 0", background: seriesColors[si % seriesColors.length] } })) : []),
    labelled ? h("span", { key: "v", style: { ...axis, color: "inherit", left: "50%", transform: "translateX(-50%)", bottom: `calc(${pct(data.series[0].values[i])}% + 5px)` } }, fmt(data.series[0].values[i])) : null));
  const lines = kind === "line" ? h("svg", { viewBox: "0 0 100 100", preserveAspectRatio: "none", "aria-hidden": true, style: { position: "absolute", inset: 0, width: "100%", height: "100%", overflow: "visible" } },
    ...data.series.map((s, si) => h("polyline", { key: si, points: s.values.map((v, i) => `${xMid(i).toFixed(2)},${(100 - pct(v)).toFixed(2)}`).join(" "), fill: "none", stroke: seriesColors[si % seriesColors.length], strokeWidth: 1.75, strokeLinejoin: "round", vectorEffect: "non-scaling-stroke" }))) : null;
  const dots = kind === "line" ? data.series.flatMap((s, si) => s.values.map((v, i) => n > 24 && i < n - 1 ? null : h("span", { key: `d${si}-${i}`, style: { position: "absolute", left: `${xMid(i)}%`, bottom: `${pct(v)}%`, width: 5, height: 5, margin: "0 0 -2.5px -2.5px", borderRadius: "50%", background: seriesColors[si % seriesColors.length] } }))) : [];
  const ticks = new Set(n <= 8 ? data.labels.map((_, i) => i) : [0, Math.floor((n - 1) / 2), n - 1]);
  return h("div", null,
    h("div", { role: "img", "aria-label": data.series.map((s) => s.title).join(t("common.listSeparator")), className: "dshee-plot", style: { position: "relative", height, margin: `${labelled ? 18 : 8}px 0 0 44px` } },
      ...grid, lines, ...dots, h("div", { style: { position: "absolute", inset: 0, display: "flex" } }, ...slots)),
    h("div", { style: { display: "flex", margin: "8px 0 0 44px" } }, ...data.labels.map((label, i) => h("span", { key: i, title: label, style: { flex: "1 1 0", minWidth: 0, textAlign: "center", fontSize: 12, lineHeight: 1.3, color: "var(--ee-muted)", whiteSpace: "nowrap", overflow: n <= 8 ? "hidden" : "visible", textOverflow: "ellipsis", display: "flex", justifyContent: "center" } }, ticks.has(i) ? h("span", { style: { overflow: n <= 8 ? "hidden" : "visible", textOverflow: "ellipsis" } }, label) : null))),
    single ? null : legend(h, data.series.map((s, i) => ({ label: s.title, color: seriesColors[i % seriesColors.length] }))));
}

/** 占比：细圆环 + 一列对齐的数字。同一件事的各部分，用同一个颜色的深浅。 */
function pieChart(h: H, data: ChartData) {
  const series = data.series[0];
  const values = series?.values.map((v) => Math.max(0, v)) ?? [];
  const total = values.reduce((a, b) => a + b, 0);
  if (!total) return h("div", { "data-state": "empty", style: muted }, t("common.noData"));
  const R = 50, C = 60;
  const shade = (i: number) => `color-mix(in srgb, var(--ee-a) ${[100, 68, 46, 30, 20][i] ?? 12}%, var(--ee-ring-bg, Canvas))`;
  const gap = values.filter((v) => v > 0).length > 1 ? 0.05 : 0;
  let angle = -Math.PI / 2;
  const slices = values.map((v, i) => {
    const sweep = (v / total) * Math.PI * 2;
    const a0 = angle + gap / 2;
    angle += sweep;
    const a1 = Math.max(a0 + 0.01, angle - gap / 2);
    if (!v) return null;
    const tip = t("workbenchView.pieTip", { label: data.labels[i], value: formatValue(v, series.format), percent: Math.round((v / total) * 100) });
    const line = { key: i, fill: "none", stroke: shade(i), strokeWidth: 14 };
    if (sweep >= Math.PI * 2 - 1e-6) return h("circle", { ...line, cx: C, cy: C, r: R }, h("title", null, tip));
    const p = (a: number) => `${(C + R * Math.cos(a)).toFixed(2)} ${(C + R * Math.sin(a)).toFixed(2)}`;
    return h("path", { ...line, d: `M ${p(a0)} A ${R} ${R} 0 ${a1 - a0 > Math.PI ? 1 : 0} 1 ${p(a1)}` }, h("title", null, tip));
  });
  return h("div", { style: { display: "flex", alignItems: "center", gap: 28, flexWrap: "wrap" } },
    h("div", { style: { position: "relative", width: 132, height: 132, flex: "0 0 auto" } },
      h("svg", { viewBox: "0 0 120 120", width: 132, height: 132, role: "img", "aria-label": series.title, style: { display: "block" } }, ...slices),
      h("span", { style: { position: "absolute", inset: 0, display: "flex", alignItems: "center", justifyContent: "center", fontFamily: mono, fontSize: 18, fontWeight: 500, letterSpacing: "-0.04em" } }, formatValue(total, series.format === "money" || series.format === "compact" ? "compact" : "number"))),
    h("div", { style: { flex: "1 1 150px", minWidth: 0, display: "grid", fontSize: 13 } },
      ...data.labels.map((label, i) => h("div", { key: i, style: { display: "flex", alignItems: "center", gap: 8, minHeight: 28, borderTop: i ? "1px solid var(--ee-border)" : 0 } },
        swatch(h, shade(i)),
        h("span", { style: { flex: 1, minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" } }, label),
        h("span", { style: { ...numberCell } }, formatValue(values[i], series.format)),
        h("span", { style: { ...numberCell, fontSize: 12, color: "var(--ee-muted)", width: 36, textAlign: "right" } }, `${Math.round((values[i] / total) * 100)}%`)))));
}

/** 清单：员工可以勾选；AI 也能用 ee_workbench 更新。勾选状态按会话保存在本机。 */
export function checklistView(h: H, index: number, widget: WorkbenchWidget, state: WidgetState | undefined, handlers: PanelHandlers) {
  const fromSource = !!widget.source && !widget.items?.length;
  const note = fromSource ? stateView(h, index, widget, state, handlers) : null;
  const items = note ? [] : checklistItems(widget, (state as any)?.value);
  const checked = handlers.checked?.(index) ?? [];
  const done = items.filter((item) => checked.includes(item.id)).length;
  let body: any = note;
  if (!note) {
    body = items.length === 0 ? emptyView(h, index, widget, handlers) : h("div", null,
      h("div", { style: { height: 2, marginBottom: 4, background: "var(--ee-border)" } },
        h("div", { style: { width: `${(done / items.length) * 100}%`, height: "100%", background: "var(--ee-a)", transition: "width .2s ease-out" } })),
      h("ul", { style: { listStyle: "none", margin: 0, padding: 0 } },
        ...items.map((item, i) => {
          const on = checked.includes(item.id);
          return h("li", { key: item.id, style: { borderTop: i ? "1px solid var(--ee-border)" : 0 } },
            h("label", { className: "dshee-row", style: { display: "flex", alignItems: "flex-start", gap: 10, fontSize: 13, lineHeight: 1.5, cursor: "pointer", padding: "8px 4px" } },
              h("input", { type: "checkbox", checked: on, onChange: () => handlers.toggleCheck?.(index, item.id), style: { margin: "3px 0 0", accentColor: "var(--ee-a)" } }),
              h("span", { style: { color: on ? "var(--ee-muted)" : "inherit", textDecoration: on ? "line-through" : "none" } }, item.text)));
        })));
  }
  const progress = items.length ? h("span", { style: { ...numberCell, fontSize: 12, color: "var(--ee-muted)" } }, `${done}/${items.length}`) : null;
  return h("section", { className: "dshee-sec", style: section }, header(h, widget, fromSource ? () => handlers.refresh(index) : undefined, progress), body);
}

/** 分组标题：把后面几个组件归到一组。 */
export function headingView(h: H, widget: WorkbenchWidget) {
  return h("h3", { style: { margin: "4px 0 -12px", fontSize: 16, fontWeight: 600, letterSpacing: "-0.01em" } }, widget.title);
}

const inputStyle = { width: "100%", boxSizing: "border-box" as const, height: 34, padding: "0 10px", borderRadius: 6, border: "1px solid var(--ee-border-strong)", background: "transparent", color: "inherit", fontSize: 13, fontFamily: "inherit" };

export function formView(h: H, index: number, widget: WorkbenchWidget, handlers: PanelHandlers) {
  const values = handlers.formValues(index);
  const fields = widget.fields ?? [];
  const key = `${index}:form`;
  // 提交中（写表或发给 AI）：表单只读、再点提交不动，免得双击插两行或改了一半的值被清掉
  const busy = handlers.sending.has(key);
  const submit = () => {
    if (busy) return;
    const error = checkForm(fields, values);
    handlers.setFormError(index, error);
    if (!error && widget.submit) handlers.send(key, widget.submit, { form: values });
  };
  const input = (field: (typeof fields)[number]) => {
    const common = {
      "aria-label": field.label,
      value: values[field.name] ?? "",
      className: "dshee-input",
      onChange: (event: any) => handlers.setFormValue(index, field.name, event.target.value),
      style: field.kind === "number" || field.kind === "date" ? { ...inputStyle, ...numberCell } : inputStyle,
    };
    if (field.kind === "select") {
      return h("select", { ...common, disabled: busy }, h("option", { value: "" }, t("workbenchView.selectPlaceholder")), ...(field.options ?? []).map((option) => h("option", { key: option, value: option }, option)));
    }
    return h("input", { ...common, readOnly: busy, type: field.kind === "number" ? "number" : field.kind === "date" ? "date" : "text" });
  };
  return h("section", { className: "dshee-sec", style: section },
    header(h, widget),
    h("div", { style: { display: "grid", gridTemplateColumns: "repeat(auto-fill, minmax(min(100%, 180px), 1fr))", gap: "14px 20px" } },
      ...fields.map((field) => h("label", { key: field.name, style: { display: "grid", gap: 6, fontSize: 12, alignContent: "start" } },
        h("span", { style: { color: "var(--ee-muted)" } }, field.label, field.required ? h("span", { style: { color: "var(--ee-alert)" } }, " *") : null),
        input(field)))),
    handlers.formError(index) ? h("div", { role: "alert", style: { color: "var(--ee-alert)", fontSize: 12, marginTop: 10 } }, handlers.formError(index)) : null,
    h("div", { style: { marginTop: 16 } }, button(h, widget.submit ? actionLabel(handlers, widget.submit) || t("common.submit") : t("common.submit"), submit, busy, undefined, "primary")));
}

export function actionsView(h: H, index: number, widget: WorkbenchWidget, handlers: PanelHandlers) {
  return h("section", { className: "dshee-sec", style: section },
    header(h, widget),
    h("div", { style: { display: "grid", gridTemplateColumns: "repeat(auto-fill, minmax(min(100%, 200px), 1fr))", gap: "0 24px" } },
      ...(widget.actions ?? []).map((action, a) => {
        const key = `${index}:action:${a}`;
        const disabled = handlers.sending.has(key);
        return h("button", {
          key, type: "button", disabled, className: "dshee-row dshee-tile", onClick: () => handlers.send(key, action, {}),
          style: { display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8, minHeight: 40, padding: "8px 4px", border: 0, borderBottom: "1px solid var(--ee-border)", background: "transparent", color: "inherit", cursor: disabled ? "default" : "pointer", opacity: disabled ? 0.5 : 1, fontSize: 13, fontFamily: "inherit", textAlign: "left" },
        }, actionLabel(handlers, action), glyph(h, "arrow", 14, { color: "var(--ee-a)" }));
      })));
}

/** 说明文字里的一行：只认 **加粗**，其余按纯文字显示，不解析 HTML。 */
function inline(h: H, text: string) {
  const parts = text.split(/(\*\*[^*]+\*\*)/g).filter(Boolean);
  return parts.map((part, i) => (part.startsWith("**") && part.endsWith("**") && part.length > 4 ? h("strong", { key: i, style: { fontWeight: 600 } }, part.slice(2, -2)) : part));
}

/** 说明文字：段落、「- 」列表和 **加粗**，其余按纯文字显示（不解析 HTML）。 */
export function markdownView(h: H, widget: WorkbenchWidget) {
  const blocks: any[] = [];
  let list: string[] = [];
  const flush = () => {
    if (!list.length) return;
    blocks.push(h("ul", { key: `l${blocks.length}`, style: { margin: 0, paddingLeft: 18, display: "grid", gap: 3 } }, ...list.map((item, i) => h("li", { key: i }, ...inline(h, item)))));
    list = [];
  };
  for (const line of (widget.text ?? "").split("\n")) {
    const item = /^\s*[-*]\s+(.*)$/.exec(line);
    if (item) {
      list.push(item[1]);
      continue;
    }
    flush();
    if (line.trim()) blocks.push(h("p", { key: `p${blocks.length}`, style: { margin: 0 } }, ...inline(h, line)));
  }
  flush();
  return h("section", { className: "dshee-sec", style: section }, widget.title ? header(h, widget) : null, h("div", { style: { display: "grid", gap: 6, fontSize: 13, lineHeight: 1.7, maxWidth: 680 } }, ...blocks));
}

const citationBadge = (status: Citation["status"]): { text: string; color: string } => {
  switch (status) {
    case "ok": return { text: t("workbenchView.citationOk"), color: "var(--ee-muted)" };
    case "stale": return { text: t("workbenchView.citationStale"), color: "var(--ee-a)" };
    case "mismatch": return { text: t("workbenchView.citationMismatch"), color: "var(--ee-alert)" };
    case "missing": return { text: t("workbenchView.citationMissing"), color: "var(--ee-alert)" };
    default: return { text: t("workbenchView.citationUnchecked"), color: "var(--ee-muted)" };
  }
};

/** 引用编号的小标签：红色是对不上，其余是普通的细边。 */
function citationChip(h: H, n: number, status: Citation["status"]) {
  const color = status === "mismatch" || status === "missing" ? "var(--ee-alert)" : "var(--ee-muted)";
  return h("span", {
    "aria-hidden": true,
    style: { display: "inline-flex", alignItems: "center", justifyContent: "center", minWidth: 18, height: 18, padding: "0 4px", borderRadius: 4, ...numberCell, fontSize: 12, color, border: "1px solid var(--ee-border-strong)", boxSizing: "border-box" },
  }, String(n));
}

/** 看板上的引用：编号、文档、行号与核对结果；点了在「原文」窗格打开。鼠标移上去能看到摘句。 */
export function citationsView(h: H, items: Citation[], key: number, open?: (citation: Citation) => void, hrefOf?: (citation: Citation) => string | undefined) {
  return h("ol", { key, style: { margin: 0, padding: 0, listStyle: "none", fontSize: 12, display: "grid", gap: 8 } },
    ...items.map((item, i) => {
      const badge = citationBadge(item.status);
      const range = item.from === item.to ? `${item.from}` : `${item.from}–${item.to}`;
      const where = t("workbenchView.citationWhere", { title: item.title || t("workbenchClient.docLabel", { doc: item.doc }), range });
      const tip = t("workbenchView.citationTip", { where, quote: item.quote });
      return h("li", { key: i, "data-citation": i + 1, style: { display: "grid", gridTemplateColumns: "auto 1fr", gap: "2px 8px", alignItems: "start" } },
        citationChip(h, i + 1, item.status),
        h("div", { style: { minWidth: 0 } },
          h("div", { style: { display: "flex", flexWrap: "wrap", alignItems: "center", gap: 6 } },
            open ? h("button", { type: "button", onClick: () => open(item), title: tip, "aria-label": t("workbenchView.viewSource", { where }), className: "dshee-link", style: { border: 0, background: "transparent", padding: 0, font: "inherit", fontWeight: 500, cursor: "pointer", textAlign: "left" } }, where)
              : hrefOf?.(item) ? h("a", { href: hrefOf(item), target: "_blank", rel: "noopener noreferrer", title: t("workbenchView.webSourceTip", { tip }), className: "dshee-link", style: { fontWeight: 500, textDecoration: "none" } }, `${where} ↗`)
              : h("span", { title: tip }, where),
            h("span", { style: { color: badge.color, fontSize: 12 } }, badge.text),
            item.near_skipped ? h("span", { title: t("workbenchView.nearSkippedTip"), style: { fontSize: 12, color: "var(--ee-a)" } }, t("workbenchView.nearSkipped", { page: item.near_skipped })) : null),
          h("div", { style: { ...muted, marginTop: 2, whiteSpace: "pre-wrap" } }, t("workbenchView.quoteText", { quote: item.quote }))));
    }));
}

/** 「查哪些库」：勾选要查的知识库；不勾就是全部。 */
export function kbScopeView(h: H, widget: WorkbenchWidget, state: WidgetState | undefined, handlers: PanelHandlers, index = 0) {
  const note = stateView(h, index, widget, state, handlers);
  const bases: KBaseItem[] = note ? [] : (getPath((state as any).value, "items") ?? []);
  const selected = handlers.selectedKBs ?? [];
  const body = note ?? (bases.length === 0 ? h("div", { style: muted }, t("workbenchView.noKbs")) : h("div", { style: { display: "flex", flexWrap: "wrap", gap: "8px 18px" } },
    ...bases.map((item) => h("label", { key: item.kb, style: { display: "flex", alignItems: "center", gap: 6, fontSize: 13, cursor: "pointer" } },
      h("input", { type: "checkbox", checked: selected.includes(item.kb), onChange: () => handlers.toggleKB?.(item.kb), style: { margin: 0, accentColor: "var(--ee-a)" } }),
      item.title,
      item.docs !== undefined ? h("span", { style: muted }, t("workbenchView.kbDocs", { count: item.docs })) : null))));
  return h("section", { className: "dshee-sec", style: section },
    header(h, widget),
    body,
    bases.length > 0 ? h("div", { style: { ...muted, marginTop: 6 } }, selected.length ? t("workbenchView.scopeOnly", { count: selected.length }) : t("workbenchView.scopeAllHint")) : null);
}

/** AI 看板：内容只当文字显示。 */
export function boardView(h: H, widget: WorkbenchWidget, board: Board | null | undefined, openCitation?: (citation: Citation) => void, citationHref?: (citation: Citation) => string | undefined) {
  let body: any;
  if (!board?.blocks?.length) {
    body = h("div", { style: { ...muted, fontSize: 13, lineHeight: 1.6, maxWidth: 480 } }, t("workbenchView.boardEmpty"));
  } else {
    body = h("div", { style: { display: "grid", gap: 10 } },
      ...board.blocks.map((block, b) => {
        if (block.type === "text") return h("div", { key: b, style: { whiteSpace: "pre-wrap", fontSize: 13, lineHeight: 1.7 } }, block.text);
        if (block.type === "list") return h("ul", { key: b, style: { margin: 0, paddingLeft: 18, fontSize: 13, lineHeight: 1.7 } }, ...block.items.map((item, i) => h("li", { key: i }, item)));
        if (block.type === "citations") return citationsView(h, block.items, b, openCitation, citationHref);
        return h("div", { key: b, style: { overflowX: "auto" } },
          h("table", { style: { width: "100%", borderCollapse: "collapse", fontSize: 13 } },
            h("thead", null, h("tr", null, ...block.columns.map((column, c) => h("th", { key: c, style: th }, column)))),
            h("tbody", null, ...block.rows.map((row, r) => h("tr", { key: r, className: "dshee-row" }, ...row.map((value, c) => h("td", { key: c, className: "dshee-td", style: { ...td, whiteSpace: "normal", maxWidth: "none" } }, value)))))));
      }),
      h("div", { style: muted }, t("workbenchView.updatedAt", { time: new Date(board.updatedAt).toLocaleString(localeTag()) })));
  }
  const badge = h("span", { style: { ...chip, color: "var(--ee-a)" } }, "AI");
  return h("section", { className: "dshee-sec", style: section }, header(h, widget, undefined, badge), body);
}

export interface PanelState {
  data: Record<number, WidgetState>;
  board?: Board | null;
  notice?: string;
}

/** 没写宽度时按类型排：连续的几个指标平分一行（最多 4 个一行），其余占满。 */
export function widgetWidths(widgets: WorkbenchWidget[]): WidgetWidth[] {
  const out: WidgetWidth[] = widgets.map((w) => w.width ?? "full");
  for (let i = 0; i < widgets.length;) {
    if (widgets[i].type !== "metric" || widgets[i].width) { i++; continue; }
    let j = i;
    while (j < widgets.length && widgets[j].type === "metric" && !widgets[j].width) j++;
    const run = j - i;
    for (let k = i; k < j; k++) {
      const left = run - Math.floor((k - i) / 4) * 4;
      const n = Math.min(left, 4);
      out[k] = n >= 4 ? "quarter" : n === 3 ? "third" : n === 2 ? "half" : "full";
    }
    i = j;
  }
  return out;
}

/** 一个业务面板窗格：12 栏网格的仪表盘，宽面板上按 width 并排，窄面板上叠成一列。 */
export function panelView(h: H, pane: WorkbenchPane, state: PanelState, handlers: PanelHandlers) {
  const widgets = pane.widgets ?? [];
  const widths = widgetWidths(widgets);
  const render = (widget: WorkbenchWidget, index: number) => {
    switch (widget.type) {
      case "metric": return metricView(h, widget, state.data[index], () => handlers.refresh(index), handlers, index);
      case "table": return tableView(h, index, widget, state.data[index], handlers);
      case "chart": return chartView(h, index, widget, state.data[index], handlers);
      case "checklist": return checklistView(h, index, widget, state.data[index], handlers);
      case "form": return formView(h, index, widget, handlers);
      case "actions": return actionsView(h, index, widget, handlers);
      case "markdown": return markdownView(h, widget);
      case "heading": return headingView(h, widget);
      case "board": return boardView(h, widget, state.board, handlers.openCitation, handlers.citationHref);
      case "kb_scope": return kbScopeView(h, widget, state.data[index], handlers, index);
      default: return null;
    }
  };
  return h("div", { "data-dsh-ee-ui": "workbench", className: "dshee-root", style: { padding: 16, fontSize: 13, overflowY: "auto", height: "100%", boxSizing: "border-box" } },
    h("style", { key: "css" }, panelCss),
    state.notice ? h("p", { role: "status", style: { margin: "0 0 20px", fontSize: 13, lineHeight: 1.6, padding: "8px 12px", borderRadius: 6, background: "var(--ee-soft)", overflowWrap: "anywhere" } }, state.notice) : null,
    h("div", { className: "dshee-grid" },
      ...widgets.map((widget, index) => {
        const width = widget.type === "heading" ? "full" : widths[index];
        // 窄面板里指标默认两个一行；明确写了 full 的指标照样占满
        const narrow = widget.type === "metric" && width !== "full" ? " dshee-w-metric" : "";
        return h("div", { key: `w${index}`, className: `dshee-w dshee-w-${width}${narrow}`, "data-widget": widget.type }, render(widget, index));
      })));
}

/** 地址对应的应用或窗格已经不在目录里（被停用、改了配置）。 */
export function missingPaneView(h: H) {
  return h("div", { style: { padding: 16, fontSize: 13, opacity: 0.7 } }, t("workbenchView.unavailable"));
}

/** 「原文」窗格要看的那条引用。 */
export interface DocTarget {
  doc: number;
  version?: number;
  from: number;
  to: number;
  quote?: string;
  title?: string;
}

export interface DocPaneHandlers {
  /** 往前、往后翻一页（-1 / 1） */
  page: (delta: number) => void;
  ask: () => void;
  asking: boolean;
  /** 看「原文」（带行号的 Markdown）还是「阅读」视图；不传就只有阅读视图 */
  raw?: boolean;
  toggleRaw?: () => void;
}

/** 原文视图：等宽字体、左边是行号，引用的几行底色高亮。 */
function rawDocLines(h: H, lines: { n: number; text: string }[], target: DocTarget) {
  let marked = false;
  return h("div", { style: { fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace", fontSize: 12, lineHeight: 1.6 } },
    ...lines.map((line) => {
      const hit = line.n >= target.from && line.n <= target.to;
      const first = hit && !marked;
      if (first) marked = true;
      return h("div", { key: line.n, "data-kb-hit": first ? "1" : undefined, style: { display: "grid", gridTemplateColumns: "3.5em 1fr", gap: 8, background: hit ? "color-mix(in srgb, var(--ee-a) 16%, transparent)" : "transparent", borderRadius: 3 } },
        h("span", { style: { textAlign: "right", opacity: 0.45, userSelect: "none" } }, String(line.n)),
        h("span", { style: { whiteSpace: "pre-wrap", overflowWrap: "anywhere" } }, line.text || " "));
    }));
}

/**
 * 知识库原文：默认是阅读视图（标题、表格正常排版，引用的段落左边一条竖线、摘句精确标出来），可以切到带行号的原文。
 * data-kb-hit 标在第一处高亮上，方便滚过去。
 */
export function kbDocView(h: H, target: DocTarget | undefined, state: WidgetState | undefined, handlers: DocPaneHandlers) {
  const wrap = (...children: any[]) => h("div", { "data-dsh-ee-ui": "kb-doc", className: "dshee-root", style: { display: "grid", gridTemplateColumns: "minmax(0, 1fr)", gap: 10, padding: 12, fontSize: 13, overflowY: "auto", height: "100%", boxSizing: "border-box", alignContent: "start" } }, h("style", { key: "css" }, panelCss), ...children);
  if (!target) return wrap(h("div", { style: muted }, t("workbenchView.openCitationHint")));
  const note = stateNote(h, state);
  if (note) return wrap(h("strong", null, target.title || t("workbenchClient.docLabel", { doc: target.doc })), note);
  const value = (state as any).value ?? {};
  const lines = parseDocLines(value.text);
  const total = Number(value.total_lines) || 0;
  const from = Number(value.from) || 1;
  const to = Number(value.to) || from;
  const highlight = { from: target.from, to: target.to, quote: target.quote };
  let body: any;
  let quoteFound = true;
  if (handlers.raw) {
    body = rawDocLines(h, lines, target);
  } else {
    const blocks = parseBlocks(lines);
    const marks = computeMarks(blocks, highlight);
    quoteFound = !target.quote || [...marks.values()].some((m) => m.ranges.length > 0);
    body = docView(h, blocks, marks, { format: value.format, highlight });
  }
  return wrap(
    h("div", { style: { display: "flex", alignItems: "baseline", justifyContent: "space-between", gap: 8 } },
      h("strong", { style: { fontSize: 14 } }, value.title || target.title || t("workbenchClient.docLabel", { doc: target.doc })),
      h("span", { style: { ...muted, whiteSpace: "nowrap" } }, t("workbenchView.versionLine", { version: value.version ?? "?", from, to, total }))),
    value.stale ? h("div", { role: "status", style: { fontSize: 12, color: "var(--ee-a)" } }, t("workbenchView.staleNotice", { stale: value.stale })) : null,
    h("div", { style: { display: "flex", gap: 6, flexWrap: "wrap" } },
      button(h, t("workbenchView.prevPage"), () => handlers.page(-1), from <= 1, "prev"),
      button(h, t("workbenchView.nextPage"), () => handlers.page(1), total > 0 && to >= total, "next"),
      button(h, t("workbenchClient.ask"), handlers.ask, handlers.asking, "ask"),
      handlers.toggleRaw ? button(h, handlers.raw ? t("workbenchView.readView") : t("workbenchView.rawView"), handlers.toggleRaw, false, "raw") : null),
    body,
    target.quote && (handlers.raw || !quoteFound) ? h("div", { style: muted }, t("workbenchView.quotedSource", { quote: target.quote })) : null);
}
