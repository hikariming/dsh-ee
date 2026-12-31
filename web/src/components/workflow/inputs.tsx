/** 工作流表单的基础控件：能插入变量的输入框、任意值、键值表和 JSON。 */
import { createContext, useContext, useId, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { Braces, Plus, Trash2, Variable } from "lucide-react";
import { useTranslation } from "react-i18next";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuTrigger } from "@/components/shadcn/dropdown-menu";
import type { Json, RefGroup } from "../../lib/workflow";
import { cx, inputBase, inputCls } from "../ui";

/** 当前节点能引用的变量，由节点表单提供。 */
export const RefsContext = createContext<RefGroup[]>([]);

/** 表单的一行。不用 <label> 包住：里面常有不止一个控件，名字由各控件的 aria-label 给。 */
export function Item({ label, hint, aside, children }: { label: string; hint?: ReactNode; aside?: ReactNode; children: ReactNode }) {
  return (
    <div>
      <div className="mb-1.5 flex min-h-5 items-center justify-between gap-2 text-[13px] font-medium text-neutral-700">
        {label}
        {aside}
      </div>
      {children}
      {hint && <div className="mt-1.5 text-xs leading-5 text-neutral-500">{hint}</div>}
    </div>
  );
}

export const areaCls = "kou-input w-full resize-y px-3 py-2 text-[13px] leading-5 placeholder:text-neutral-500";
export const iconBtn = "flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-neutral-500 transition-colors hover:bg-neutral-100 hover:text-neutral-900 disabled:opacity-40";

function VarMenu({ onPick }: { onPick: (ref: string) => void }) {
  const { t } = useTranslation();
  const refs = useContext(RefsContext);
  if (refs.length === 0) return null;
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button type="button" aria-label={t("workflow.insertVar")} title={t("workflow.insertVar")} className={iconBtn}>
          <Variable size={15} />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="max-h-80 w-64 overflow-y-auto">
        {refs.map((g) => (
          <div key={g.id}>
            <DropdownMenuLabel className="truncate text-xs text-neutral-500">{g.label === g.id ? g.id : `${g.label} · ${g.id}`}</DropdownMenuLabel>
            {g.fields.map((f) => (
              <DropdownMenuItem key={f} onSelect={() => onPick(`{{${g.id}.${f}}}`)} className="font-mono text-xs">
                {f}
              </DropdownMenuItem>
            ))}
          </div>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** 文本，可在光标处插入变量。 */
export function VarInput({ value, onChange, label, rows, placeholder, aside }: { value: string; onChange: (v: string) => void; label: string; rows?: number; placeholder?: string; aside?: ReactNode }) {
  const ref = useRef<HTMLInputElement & HTMLTextAreaElement>(null);
  const insert = (text: string) => {
    const el = ref.current;
    const [a, b] = el ? [el.selectionStart ?? value.length, el.selectionEnd ?? value.length] : [value.length, value.length];
    onChange(value.slice(0, a) + text + value.slice(b));
    // 等菜单关闭、值写回后再放回光标
    setTimeout(() => {
      el?.focus();
      el?.setSelectionRange(a + text.length, a + text.length);
    }, 0);
  };
  const props = { ref, value, placeholder, "aria-label": label, onChange: (e: { target: { value: string } }) => onChange(e.target.value) };
  return (
    <div className={cx("flex gap-1", rows ? "items-start" : "items-center")}>
      {rows ? <textarea {...props} rows={rows} className={areaCls} /> : <input {...props} className={cx(inputCls, "min-w-0 flex-1")} />}
      <VarMenu onPick={insert} />
      {aside}
    </div>
  );
}

const show = (v: unknown) => (v === undefined ? "" : JSON.stringify(v, null, 2));

/** JSON 文本；写对了才提交，写错时保留原文并提示。 */
export function JsonInput({ value, onChange, onValid, label, rows = 4, object, optional }: { value: Json | undefined; onChange: (v: any) => void; onValid?: (ok: boolean) => void; label: string; rows?: number; object?: boolean; optional?: boolean }) {
  const { t } = useTranslation();
  const [text, setText] = useState(() => show(value));
  const [bad, mark] = useState(false);
  const setBad = (v: boolean) => {
    mark(v);
    onValid?.(!v);
  };
  const id = useId();
  const edit = (s: string) => {
    setText(s);
    if (optional && !s.trim()) {
      setBad(false);
      return onChange(undefined);
    }
    try {
      const v = JSON.parse(s);
      if (object && (v === null || typeof v !== "object" || Array.isArray(v))) throw new Error();
      setBad(false);
      onChange(v);
    } catch {
      setBad(true);
    }
  };
  return (
    <div className="min-w-0 flex-1">
      <textarea value={text} rows={rows} spellCheck={false} aria-label={label} aria-invalid={bad} aria-describedby={bad ? id : undefined} onChange={(e) => edit(e.target.value)} className={cx(areaCls, "font-mono text-xs")} />
      {bad && (
        <div id={id} className="mt-1 text-xs text-red-600">
          {t(object ? "workflow.badObject" : "workflow.badJson")}
        </div>
      )}
    </div>
  );
}

/** 任意值：默认按文本填（可带变量），也能切到 JSON。 */
export function ValueInput({ value, onChange, label, json, placeholder }: { value: Json | undefined; onChange: (v: Json) => void; label: string; json?: boolean; placeholder?: string }) {
  const { t } = useTranslation();
  const [raw, setRaw] = useState(value === undefined ? !!json : typeof value !== "string");
  const toggle = (
    <button
      type="button"
      aria-pressed={raw}
      aria-label={t("workflow.asJson")}
      title={t("workflow.asJson")}
      className={cx(iconBtn, raw && "bg-neutral-100 text-brand-600")}
      onClick={() => {
        if (raw) onChange(value === undefined || value === null ? "" : typeof value === "string" ? value : JSON.stringify(value));
        else {
          // 文字恰好是 JSON（如 3、true、[1]）就转成对应的值
          try {
            onChange(JSON.parse(String(value)));
          } catch {
            onChange(value ?? "");
          }
        }
        setRaw(!raw);
      }}
    >
      <Braces size={14} />
    </button>
  );
  if (raw)
    return (
      <div className="flex min-w-0 flex-1 items-start gap-1">
        <JsonInput value={value} onChange={onChange} label={label} rows={2} />
        {toggle}
      </div>
    );
  return (
    <div className="min-w-0 flex-1">
      <VarInput value={typeof value === "string" ? value : ""} onChange={onChange} label={label} placeholder={placeholder} aside={toggle} />
    </div>
  );
}

export function AddButton({ children, onClick }: { children: ReactNode; onClick: () => void }) {
  return (
    <button type="button" onClick={onClick} className="mt-2 inline-flex items-center gap-1 text-[13px] font-medium text-brand-600 hover:underline">
      <Plus size={14} /> {children}
    </button>
  );
}

export function RemoveButton({ onClick, label }: { onClick: () => void; label?: string }) {
  const { t } = useTranslation();
  return (
    <button type="button" aria-label={label ?? t("workflow.remove")} onClick={onClick} className={iconBtn}>
      <Trash2 size={14} />
    </button>
  );
}

/** 键值表。编辑中的空名和重名只留在界面上，不写进配置。 */
export function KeyValues({ value, onChange, label, add, json }: { value: Record<string, Json> | undefined; onChange: (v: Record<string, Json>) => void; label: string; add: string; json?: boolean }) {
  const { t } = useTranslation();
  const next = useRef(0);
  const [rows, setRows] = useState(() => Object.entries(value ?? {}).map(([k, v]) => ({ key: next.current++, k, v })));
  const commit = (list: typeof rows) => {
    setRows(list);
    onChange(Object.fromEntries(list.filter((r) => r.k.trim()).map((r) => [r.k.trim(), r.v ?? ""])));
  };
  return (
    <div>
      <div className="space-y-2">
        {rows.map((r, i) => {
          const patch = (p: Partial<typeof r>) => commit(rows.map((x) => (x === r ? { ...x, ...p } : x)));
          const twice = !!r.k && rows.findIndex((x) => x.k.trim() === r.k.trim()) !== i;
          return (
            <div key={r.key}>
              <div className="flex items-start gap-1.5">
                <input value={r.k} aria-label={`${label} ${t("workflow.name")} ${i + 1}`} placeholder={t("workflow.name")} aria-invalid={twice} onChange={(e) => patch({ k: e.target.value })} className={cx(inputBase, "w-28 shrink-0")} />
                <ValueInput value={r.v} json={json} label={`${label} ${t("workflow.value")} ${i + 1}`} placeholder={t("workflow.value")} onChange={(v) => patch({ v })} />
                <RemoveButton onClick={() => commit(rows.filter((x) => x !== r))} />
              </div>
              {twice && <div className="mt-1 text-xs text-red-600">{t("workflow.duplicate")}</div>}
            </div>
          );
        })}
      </div>
      <AddButton onClick={() => setRows([...rows, { key: next.current++, k: "", v: json ? null : "" }])}>{add}</AddButton>
    </div>
  );
}

export function NumberInput({ value, onChange, label, min, max, step, placeholder }: { value: number | undefined; onChange: (v: number | undefined) => void; label: string; min?: number; max?: number; step?: number; placeholder?: string }) {
  return (
    <input
      type="number"
      value={value ?? ""}
      min={min}
      max={max}
      step={step ?? 1}
      aria-label={label}
      placeholder={placeholder}
      onChange={(e) => onChange(e.target.value === "" || Number.isNaN(e.target.valueAsNumber) ? undefined : e.target.valueAsNumber)}
      className={cx(inputBase, "w-28")}
    />
  );
}

export function Select({ value, onChange, options, label, className }: { value: string; onChange: (v: string) => void; options: { value: string; label: string }[]; label: string; className?: string }) {
  return (
    <select value={value} aria-label={label} onChange={(e) => onChange(e.target.value)} className={cx(inputBase, className ?? "w-full")}>
      {!options.some((o) => o.value === value) && <option value={value}>{value}</option>}
      {options.map((o) => (
        <option key={o.value} value={o.value}>
          {o.label}
        </option>
      ))}
    </select>
  );
}

/** 代码：Tab 缩进，Esc 之后再按 Tab 能离开输入框。 */
export function CodeInput({ value, onChange, label }: { value: string; onChange: (v: string) => void; label: string }) {
  const leave = useRef(false);
  const key = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === "Escape") {
      leave.current = true;
      return e.stopPropagation();
    }
    if (e.key === "Tab" && !e.shiftKey && !leave.current) {
      e.preventDefault();
      const el = e.currentTarget;
      const at = el.selectionStart;
      onChange(value.slice(0, at) + "  " + value.slice(el.selectionEnd));
      setTimeout(() => el.setSelectionRange(at + 2, at + 2), 0);
    }
    leave.current = false;
  };
  return <textarea value={value} rows={12} spellCheck={false} aria-label={label} onKeyDown={key} onChange={(e) => onChange(e.target.value)} className={cx(areaCls, "font-mono text-xs")} />;
}
