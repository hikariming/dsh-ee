/** 工作流回答里的图表、网页片段、SVG 和表单。内容来自模型，一律当不可信：不执行其中的脚本。 */
import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useDark } from "../kou-root";
import { Button, inputCls } from "../ui";
import { areaCls } from "./inputs";

function Source({ text }: { text: string }) {
  return <pre className="my-3 max-w-full overflow-x-auto rounded-lg bg-neutral-100 p-3 font-mono text-xs leading-5">{text}</pre>;
}

/** 去掉 option 里会变成链接或 HTML 的部分；JSON 里不可能有函数。 */
function harmless(v: unknown): unknown {
  if (Array.isArray(v)) return v.map(harmless);
  if (!v || typeof v !== "object") return v;
  return Object.fromEntries(
    Object.entries(v)
      .filter(([k]) => !["link", "sublink", "extraCssText", "renderMode"].includes(k))
      .map(([k, x]) => [k, k === "tooltip" && x && typeof x === "object" && !Array.isArray(x) ? { ...(harmless(x) as object), renderMode: "richText" } : harmless(x)]),
  );
}

export function EChart({ text }: { text: string }) {
  const box = useRef<HTMLDivElement>(null);
  const [failed, setFailed] = useState(false);
  const dark = useDark();
  // 流式输出到一半时 JSON 还不完整，先显示原文
  const option = useMemo(() => {
    try {
      const o = harmless(JSON.parse(text)) as Record<string, unknown>;
      return o && typeof o === "object" && !Array.isArray(o) ? { ...o, tooltip: o.tooltip ?? { renderMode: "richText" } } : null;
    } catch {
      return null;
    }
  }, [text]);
  useEffect(() => {
    if (!option || !box.current) return;
    const el = box.current;
    let stop = () => {};
    let live = true;
    setFailed(false);
    import("echarts").then(
      (lib) => {
        if (!live) return;
        const chart = lib.init(el, dark ? "dark" : undefined);
        const watch = new ResizeObserver(() => chart.resize());
        watch.observe(el);
        stop = () => {
          watch.disconnect();
          chart.dispose();
        };
        try {
          chart.setOption({ backgroundColor: "transparent", ...option });
        } catch {
          setFailed(true);
        }
      },
      () => live && setFailed(true),
    );
    return () => {
      live = false;
      stop();
    };
  }, [option, dark]);
  if (!option || failed) return <Source text={text} />;
  return <div ref={box} data-chart className="my-3 h-80 w-full" />;
}

/** SVG 作为图片显示：图片里的脚本和外链都不会生效。 */
export function SvgImage({ text }: { text: string }) {
  const { t } = useTranslation();
  if (!/<\/svg>\s*$/.test(text)) return <Source text={text} />;
  const svg = /\sxmlns=/.test(text) ? text : text.replace("<svg", '<svg xmlns="http://www.w3.org/2000/svg"');
  return <img alt={t("workflow.svgImage")} src={`data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`} className="my-3 max-h-[32rem] max-w-full" />;
}

/** 网页片段放在完全隔离的框里，只看样子，不执行脚本。 */
export function HtmlPreview({ text }: { text: string }) {
  const { t } = useTranslation();
  const [show, setShow] = useState(false);
  return (
    <div className="my-3">
      <Button type="button" size="sm" variant="secondary" onClick={() => setShow(!show)}>
        {t(show ? "workflow.showSource" : "workflow.showPage")}
      </Button>
      {show ? <iframe title={t("workflow.showPage")} sandbox="" referrerPolicy="no-referrer" srcDoc={text} className="mt-2 h-96 w-full rounded-md border border-neutral-200 bg-white" /> : <Source text={text} />}
    </div>
  );
}

interface ChatField {
  tag: string;
  type: string;
  name: string;
  value: string;
  text: string;
  options: string[];
}

function parseForm(html: string): { json: boolean; fields: ChatField[] } | null {
  // DOMParser 解析出来的文档不执行脚本，也不加载资源；这里只读文字和属性，不把节点放进页面。
  const form = new DOMParser().parseFromString(html, "text/html").querySelector("form");
  if (!form) return null;
  const fields = [...form.querySelectorAll("label, input, textarea, button, select")].map((e): ChatField => {
    let options: string[] = [];
    try {
      const v: unknown = JSON.parse(e.getAttribute("data-options") ?? "[]");
      if (Array.isArray(v)) options = v.map(String);
    } catch {
      // 选项写坏了就当没有
    }
    if (!options.length) options = [...e.querySelectorAll("option")].map((o) => o.getAttribute("value") ?? o.textContent ?? "");
    return { tag: e.tagName.toLowerCase(), type: e.getAttribute("type") ?? "text", name: e.getAttribute("name") ?? "", value: e.getAttribute("value") ?? "", text: e.textContent?.trim() ?? "", options };
  });
  return { json: form.getAttribute("data-format") === "json", fields };
}

/** Dify 的对话表单：填完作为下一条消息发出去，格式和 Dify 一样。 */
export function ChatForm({ html, onSend }: { html: string; onSend?: (text: string) => void }) {
  const { t } = useTranslation();
  const form = useMemo(() => parseForm(html), [html]);
  const [values, setValues] = useState<Record<string, string | boolean>>({});
  const [sent, setSent] = useState(false);
  if (!form) return <Source text={html} />;
  const inputs = form.fields.filter((f) => f.name && ["input", "textarea", "select"].includes(f.tag));
  const of = (f: ChatField) => values[f.name] ?? (f.type === "checkbox" ? f.value === "true" : f.type === "select" || f.tag === "select" ? f.value || f.options[0] || "" : f.value);
  const set = (f: ChatField, v: string | boolean) => setValues((x) => ({ ...x, [f.name]: v }));
  const off = sent || !onSend;
  const submit = () => {
    const out = Object.fromEntries(inputs.map((f) => [f.name, of(f)]));
    setSent(true);
    onSend?.(form.json ? JSON.stringify(out) : Object.entries(out).map(([k, v]) => `${k}: ${v}`).join("\n"));
  };
  return (
    <div data-chat-form className="my-3 space-y-2 rounded-md border border-neutral-200 p-3">
      {form.fields.map((f, i) => {
        if (f.tag === "label") return <div key={i} className="text-[13px] font-medium">{f.text}</div>;
        if (f.tag === "button")
          return (
            <Button key={i} type="button" size="sm" disabled={off} onClick={submit}>
              {f.text || t("workflow.send")}
            </Button>
          );
        if (!f.name || f.type === "hidden") return null;
        const v = of(f);
        if (f.type === "checkbox")
          return (
            <label key={i} className="flex items-center gap-2 text-[13px]">
              <input type="checkbox" disabled={off} checked={!!v} onChange={(e) => set(f, e.target.checked)} /> {f.name}
            </label>
          );
        if (f.tag === "select" || f.type === "select")
          return (
            <select key={i} aria-label={f.name} disabled={off} value={String(v)} onChange={(e) => set(f, e.target.value)} className={inputCls}>
              {f.options.map((o) => (
                <option key={o}>{o}</option>
              ))}
            </select>
          );
        if (f.tag === "textarea") return <textarea key={i} aria-label={f.name} rows={3} disabled={off} value={String(v)} onChange={(e) => set(f, e.target.value)} className={areaCls} />;
        const type = ["password", "number", "email", "date", "time", "tel"].includes(f.type) ? f.type : f.type === "datetime" ? "datetime-local" : "text";
        return <input key={i} aria-label={f.name} type={type} disabled={off} value={String(v)} onChange={(e) => set(f, e.target.value)} className={inputCls} />;
      })}
    </div>
  );
}

/** 把正文切成普通 Markdown、表单和直接写出来的 SVG；代码块里的不算。 */
export function splitRich(text: string): { kind: "text" | "form" | "svg"; text: string }[] {
  const out: { kind: "text" | "form" | "svg"; text: string }[] = [];
  const re = /```[\s\S]*?(?:```|$)|(<form[\s>][\s\S]*?<\/form>)|(<svg[\s>][\s\S]*?<\/svg>)/gi;
  let at = 0;
  for (const m of text.matchAll(re)) {
    if (!m[1] && !m[2]) continue;
    if (m.index > at) out.push({ kind: "text", text: text.slice(at, m.index) });
    out.push({ kind: m[1] ? "form" : "svg", text: m[0] });
    at = m.index + m[0].length;
  }
  if (at < text.length) out.push({ kind: "text", text: text.slice(at) });
  return out;
}
