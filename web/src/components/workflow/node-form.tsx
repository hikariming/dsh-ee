/** 节点设置：每种节点一份表单，另有一个 JSON 视图可以改到所有字段。 */
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { FolderInput } from "lucide-react";
import {
  bodyOf,
  NO_ON_ERROR,
  OPERATORS,
  PARAM_TYPES,
  type Catalog,
  type Config,
  type Json,
  type RefGroup,
  type WfNode,
} from "../../lib/workflow";
import { Combobox } from "../pickers";
import { Button, Notice, ToggleRow, cx, inputBase, inputCls } from "../ui";
import { FieldsEditor } from "./fields";
import { AddButton, areaCls, CodeInput, Item, JsonInput, KeyValues, NumberInput, RefsContext, RemoveButton, Select, ValueInput, VarInput } from "./inputs";

/** 去掉空值，配置里不留没意义的字段。 */
const tidy = (c: Config): Config => Object.fromEntries(Object.entries(c).filter(([, v]) => v !== undefined));

function MatchSelect({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const { t } = useTranslation();
  return <Select className="w-auto" label={t("workflow.match")} value={value || "all"} onChange={onChange} options={[{ value: "all", label: t("workflow.matchAll") }, { value: "any", label: t("workflow.matchAny") }]} />;
}

/** 条件列表；keyed 时左边是数组元素里的字段名。 */
function Conditions({ value, onChange, keyed }: { value: Config[] | undefined; onChange: (v: Config[]) => void; keyed?: boolean }) {
  const { t } = useTranslation();
  const list = value ?? [];
  return (
    <div>
      <div className="space-y-2">
        {list.map((c, i) => {
          const patch = (p: Config) => onChange(list.map((x, j) => (j === i ? tidy({ ...x, ...p }) : x)));
          const alone = c.op === "empty" || c.op === "not_empty";
          return (
            <div key={i} className="space-y-1.5 rounded-md border border-neutral-200 p-2">
              {keyed ? (
                <input aria-label={`${t("workflow.itemKey")} ${i + 1}`} placeholder={t("workflow.itemKeyHint")} value={c.key ?? ""} onChange={(e) => patch({ key: e.target.value || undefined })} className={inputCls} />
              ) : (
                <ValueInput label={`${t("workflow.left")} ${i + 1}`} value={c.left} onChange={(left) => patch({ left })} placeholder={t("workflow.left")} />
              )}
              <div className="flex items-start gap-1.5">
                <Select className="w-32 shrink-0" label={`${t("workflow.operator")} ${i + 1}`} value={c.op} onChange={(op) => patch({ op, ...(op.endsWith("empty") ? { right: undefined } : {}) })} options={OPERATORS.map((o) => ({ value: o, label: t(`workflow.op.${o}`) }))} />
                {alone ? <span className="flex-1" /> : <ValueInput label={`${t("workflow.right")} ${i + 1}`} value={c.right} onChange={(right) => patch({ right })} placeholder={t("workflow.right")} />}
                <RemoveButton onClick={() => onChange(list.filter((_, j) => j !== i))} />
              </div>
            </div>
          );
        })}
      </div>
      <AddButton onClick={() => onChange([...list, keyed ? { op: "eq", right: "" } : { left: "", op: "eq", right: "" }])}>{t("workflow.addCondition")}</AddButton>
    </div>
  );
}

/** 带 id 和名称的条目：分类、人工操作。id 决定出口，界面上直接给出来，外部系统可能要用。 */
function Named({ value, onChange, label, field, add, prefix }: { value: Config[] | undefined; onChange: (v: Config[]) => void; label: string; field: "name" | "label"; add: string; prefix: string }) {
  const { t } = useTranslation();
  const list = value ?? [];
  return (
    <div>
      <div className="space-y-2">
        {list.map((c, i) => (
          <div key={i} className="flex items-center gap-1.5">
            <input aria-label={`${label} ID ${i + 1}`} value={c.id ?? ""} placeholder="ID" onChange={(e) => onChange(list.map((x, j) => (j === i ? { ...x, id: e.target.value.trim() } : x)))} className={cx(inputBase, "w-24 shrink-0 font-mono")} />
            <input aria-label={`${label} ${i + 1}`} value={c[field] ?? ""} placeholder={t("workflow.name")} onChange={(e) => onChange(list.map((x, j) => (j === i ? { ...x, [field]: e.target.value } : x)))} className={cx(inputBase, "min-w-0 flex-1")} />
            <RemoveButton onClick={() => onChange(list.filter((_, j) => j !== i))} />
          </div>
        ))}
      </div>
      <AddButton
        onClick={() => {
          let n = list.length + 1;
          while (list.some((x) => x.id === `${prefix}${n}`)) n++;
          onChange([...list, { id: `${prefix}${n}`, [field]: "" }]);
        }}
      >
        {add}
      </AddButton>
    </div>
  );
}

function KbPicker({ value, onChange, catalog }: { value: number[] | undefined; onChange: (v: number[] | undefined) => void; catalog: Catalog | null }) {
  const { t } = useTranslation();
  const ids = value ?? [];
  const all = catalog?.knowledge_bases ?? [];
  const missing = ids.filter((id) => !all.some((k) => k.id === id));
  const toggle = (id: number, on: boolean) => {
    const next = on ? [...ids, id] : ids.filter((x) => x !== id);
    onChange(next.length ? next : undefined);
  };
  return (
    <div className="max-h-40 space-y-1 overflow-y-auto rounded-md border border-neutral-200 p-2">
      {all.length + missing.length === 0 && <div className="text-xs text-neutral-500">{t("workflow.noKb")}</div>}
      {[...all, ...missing.map((id) => ({ id, title: t("workflow.goneKb", { id }) }))].map((k) => (
        <label key={k.id} className="flex items-center gap-2 text-[13px]">
          <input type="checkbox" checked={ids.includes(k.id)} onChange={(e) => toggle(k.id, e.target.checked)} /> <span className="min-w-0 truncate">{k.title}</span>
        </label>
      ))}
    </div>
  );
}

interface PickedTool {
  connection?: string;
  tool?: string;
  workflow_id?: number;
}

/** 只列只读的工具和工作流：模型自己决定何时调用，不能让它改外部系统。 */
function ToolPicker({ value, onChange, catalog }: { value: PickedTool[] | undefined; onChange: (v: PickedTool[] | undefined) => void; catalog: Catalog | null }) {
  const { t } = useTranslation();
  const list = value ?? [];
  const same = (a: PickedTool, b: PickedTool) => (a.workflow_id ?? 0) === (b.workflow_id ?? 0) && a.connection === b.connection && a.tool === b.tool;
  const all = [
    ...(catalog?.tools ?? []).filter((x) => x.read_only).map((x) => ({ connection: x.connection, tool: x.tool, description: x.description, label: `${x.connection_title} / ${x.tool}` })),
    ...(catalog?.workflows ?? []).filter((x) => !x.writes && !x.fields?.some((f) => f.required && f.type.startsWith("file"))).map((x) => ({ workflow_id: x.id, description: x.description, label: `${t("workflow.node.workflow")} / ${x.name}` })),
  ] as (PickedTool & { description: string; label: string })[];
  const missing = list.filter((x) => !all.some((y) => same(x, y)));
  const toggle = (x: PickedTool, on: boolean) => {
    const next = on ? [...list, x.workflow_id ? { workflow_id: x.workflow_id } : { connection: x.connection, tool: x.tool }] : list.filter((y) => !same(x, y));
    onChange(next.length ? next : undefined);
  };
  return (
    <div className="max-h-48 space-y-1 overflow-y-auto rounded-md border border-neutral-200 p-2">
      {all.length + missing.length === 0 && <div className="text-xs text-neutral-500">{t("workflow.noTools")}</div>}
      {[...all, ...missing.map((x) => ({ ...x, description: "", label: `${x.workflow_id ? `${t("workflow.node.workflow")} / #${x.workflow_id}` : `${x.connection} / ${x.tool}`}（${t("workflow.unavailable")}）` }))].map((x) => (
        <label key={x.workflow_id ?? `${x.connection}/${x.tool}`} className="flex items-center gap-2 text-[13px]" title={x.description}>
          <input type="checkbox" checked={list.some((y) => same(x, y))} onChange={(e) => toggle(x, e.target.checked)} /> <span className="min-w-0 truncate">{x.label}</span>
        </label>
      ))}
    </div>
  );
}

interface FormProps {
  n: WfNode;
  set: (p: Config) => void;
  catalog: Catalog | null;
  chat: boolean;
  nested: string | null;
  onOpen: () => void;
}

function ModelField({ n, set, catalog }: FormProps) {
  const { t } = useTranslation();
  const v = n.config?.model ?? "";
  const options = (catalog?.models ?? []).map((m) => ({ value: m.name, label: m.title || m.name, hint: m.name }));
  if (v && v !== "todo" && !options.some((o) => o.value === v)) options.push({ value: v, label: v, hint: t("workflow.unavailable") });
  return (
    <Item label={t("workflow.model")}>
      <Combobox aria-label={t("workflow.model")} value={v === "todo" ? "" : v} onChange={(model) => set({ model })} options={options} />
    </Item>
  );
}

function ToolForm({ n, set, catalog }: FormProps) {
  const { t } = useTranslation();
  const c = n.config ?? {};
  const id = `${c.connection}/${c.tool}`;
  const tools = catalog?.tools ?? [];
  const tool = tools.find((x) => `${x.connection}/${x.tool}` === id);
  const picked = !!c.connection && c.connection !== "todo";
  const options = tools.map((x) => ({ value: `${x.connection}/${x.tool}`, label: x.tool, hint: x.description, group: x.connection_title }));
  if (picked && !tool) options.push({ value: id, label: c.tool, hint: t("workflow.unavailable"), group: c.connection });
  const schema = tool?.schema as Config | undefined;
  const props = Object.entries((schema?.properties ?? {}) as Record<string, Config>);
  const args = (c.args ?? {}) as Record<string, Json>;
  const extra = Object.keys(args).filter((k) => !props.some(([p]) => p === k));
  return (
    <>
      <Item label={t("workflow.tool")} hint={tool?.description}>
        <Combobox
          aria-label={t("workflow.tool")}
          value={picked ? id : ""}
          options={options}
          onChange={(v) => {
            const x = tools.find((o) => `${o.connection}/${o.tool}` === v);
            if (x) set({ connection: x.connection, tool: x.tool, read_only: x.read_only || undefined });
          }}
        />
      </Item>
      {tool && !tool.read_only && <Notice>{t("workflow.toolConfirm")}</Notice>}
      {props.map(([name, p]) => (
        <Item key={`${id}.${name}`} label={(schema?.required ?? []).includes(name) ? `${name} *` : name} hint={p.description}>
          <ValueInput
            label={name}
            value={args[name]}
            json={!!p.type && p.type !== "string"}
            onChange={(v) => {
              const { [name]: _, ...rest } = args;
              set({ args: v === "" ? rest : { ...rest, [name]: v } });
            }}
          />
        </Item>
      ))}
      {(props.length === 0 || extra.length > 0) && (
        <Item label={t("workflow.args")} hint={extra.length > 0 && props.length > 0 ? t("workflow.extraArgs", { names: extra.join(", ") }) : undefined}>
          <JsonInput key={id} object label={t("workflow.args")} value={args} onChange={(v) => set({ args: v })} />
        </Item>
      )}
    </>
  );
}

function SubForm({ n, set, catalog }: FormProps) {
  const { t } = useTranslation();
  const c = n.config ?? {};
  const flows = catalog?.workflows ?? [];
  const flow = flows.find((x) => x.id === c.workflow_id);
  const options = flows.map((x) => ({ value: String(x.id), label: x.name, hint: x.description }));
  if (c.workflow_id && !flow) options.push({ value: String(c.workflow_id), label: `#${c.workflow_id}`, hint: t("workflow.unavailable") });
  const inputs = (c.inputs ?? {}) as Record<string, Json>;
  const fields = flow?.fields ?? [];
  const extra = Object.keys(inputs).filter((k) => !fields.some((f) => f.name === k));
  return (
    <>
      <Item label={t("workflow.node.workflow")} hint={flow?.description || t("workflow.subHint")}>
        <Combobox aria-label={t("workflow.node.workflow")} value={c.workflow_id ? String(c.workflow_id) : ""} options={options} onChange={(v) => set({ workflow_id: Number(v), inputs: {} })} />
      </Item>
      {flow?.writes && <Notice>{t("workflow.subWrites")}</Notice>}
      {fields.map((f) => (
        <Item key={`${flow!.id}.${f.name}`} label={f.required ? `${f.label || f.name} *` : f.label || f.name} hint={f.hint}>
          <ValueInput
            label={f.name}
            value={inputs[f.name]}
            json={["number", "boolean", "json"].includes(f.type)}
            onChange={(v) => {
              const { [f.name]: _, ...rest } = inputs;
              set({ inputs: v === "" ? rest : { ...rest, [f.name]: v } });
            }}
          />
        </Item>
      ))}
      {(!flow || extra.length > 0) && !!c.workflow_id && (
        <Item label={t("workflow.args")}>
          <JsonInput object label={t("workflow.args")} value={inputs} onChange={(v) => set({ inputs: v })} />
        </Item>
      )}
    </>
  );
}

/** 表单里的每一项是文字或文件。 */
function Parts({ value, onChange }: { value: Config[] | undefined; onChange: (v: Config[]) => void }) {
  const { t } = useTranslation();
  const list = value ?? [];
  return (
    <div>
      <div className="space-y-2">
        {list.map((p, i) => {
          const file = p.file !== undefined;
          const put = (x: Config) => onChange(list.map((o, j) => (j === i ? x : o)));
          return (
            <div key={i} className="space-y-1.5 rounded-md border border-neutral-200 p-2">
              <div className="flex items-center gap-1.5">
                <input aria-label={`${t("workflow.body")} ${t("workflow.name")} ${i + 1}`} value={p.name ?? ""} placeholder={t("workflow.name")} onChange={(e) => put({ ...p, name: e.target.value })} className={cx(inputBase, "min-w-0 flex-1 font-mono")} />
                <Select className="w-24" label={`${t("workflow.body")} ${t("workflow.type")} ${i + 1}`} value={file ? "file" : "text"} onChange={(v) => put(v === "file" ? { name: p.name, file: "" } : { name: p.name, value: "" })} options={[{ value: "text", label: t("workflow.fieldType.text") }, { value: "file", label: t("workflow.fieldType.file") }]} />
                <RemoveButton onClick={() => onChange(list.filter((_, j) => j !== i))} />
              </div>
              <ValueInput label={`${t("workflow.body")} ${t("workflow.value")} ${i + 1}`} value={file ? p.file : p.value} onChange={(v) => put(file ? { name: p.name, file: v } : { name: p.name, value: v })} />
            </div>
          );
        })}
      </div>
      <AddButton onClick={() => onChange([...list, { name: "", value: "" }])}>{t("workflow.addRow")}</AddButton>
    </div>
  );
}

const BODIES = ["none", "body", "form", "multipart", "body_file"] as const;

function HttpForm({ n, set }: FormProps) {
  const { t } = useTranslation();
  const c = n.config ?? {};
  const [body, setBody] = useState<(typeof BODIES)[number]>(BODIES.find((k) => k !== "none" && c[k] !== undefined) ?? "none");
  return (
    <>
      <Item label={t("workflow.request")} hint={t("workflow.httpHint", { ref: "{{secret.NAME}}" })}>
        <div className="flex gap-1.5">
          <Select className="w-24 shrink-0" label={t("workflow.method")} value={c.method} onChange={(method) => set({ method })} options={["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"].map((m) => ({ value: m, label: m }))} />
          <div className="min-w-0 flex-1">
            <VarInput label="URL" value={c.url ?? ""} placeholder="https://" onChange={(url) => set({ url })} />
          </div>
        </div>
      </Item>
      <Item label={t("workflow.query")}>
        <KeyValues label={t("workflow.query")} add={t("workflow.addRow")} value={c.query} onChange={(query) => set({ query: Object.keys(query).length ? query : undefined })} />
      </Item>
      <Item label={t("workflow.headers")}>
        <KeyValues label={t("workflow.headers")} add={t("workflow.addRow")} value={c.headers} onChange={(headers) => set({ headers: Object.keys(headers).length ? headers : undefined })} />
      </Item>
      <Item
        label={t("workflow.body")}
        aside={
          <Select
            className="w-auto"
            label={t("workflow.bodyType")}
            value={body}
            options={BODIES.map((k) => ({ value: k, label: t(`workflow.bodyType_.${k}`) }))}
            onChange={(v) => {
              setBody(v as (typeof BODIES)[number]);
              set({ body: v === "body" ? {} : undefined, form: v === "form" ? {} : undefined, multipart: v === "multipart" ? [{ name: "file", file: "" }] : undefined, body_file: v === "body_file" ? "" : undefined });
            }}
          />
        }
      >
        {body === "body" && <ValueInput label={t("workflow.body")} value={c.body} onChange={(v) => set({ body: v })} />}
        {body === "form" && <KeyValues label={t("workflow.body")} add={t("workflow.addRow")} value={c.form} onChange={(form) => set({ form })} />}
        {body === "multipart" && <Parts value={c.multipart} onChange={(multipart) => set({ multipart })} />}
        {body === "body_file" && <ValueInput label={t("workflow.body")} value={c.body_file} onChange={(v) => set({ body_file: v })} />}
      </Item>
      <ToggleRow label={t("workflow.saveFile")} desc={t("workflow.saveFileHint")} checked={!!c.save_file} onChange={(v) => set({ save_file: v || undefined })} />
      <ToggleRow label={t("workflow.allowErrorStatus")} desc={t("workflow.allowErrorStatusHint")} checked={!!c.allow_error_status} onChange={(v) => set({ allow_error_status: v || undefined })} />
    </>
  );
}

function StartForm({ n, set, chat, nested, catalog }: FormProps) {
  const { t } = useTranslation();
  const c = n.config ?? {};
  if (nested) return <Notice>{t(nested === "iterate" ? "workflow.iterStart" : "workflow.loopStart")}</Notice>;
  return (
    <>
      <Item label={t("workflow.inputs")} hint={t("workflow.inputsHint")}>
        <FieldsEditor label={t("workflow.inputs")} add={t("workflow.addInput")} value={c.fields} onChange={(fields) => set({ fields: fields.length ? fields : undefined })} />
      </Item>
      {chat && (
        <>
          <Item label={t("workflow.convVars")} hint={t("workflow.convVarsHint")}>
            <FieldsEditor label={t("workflow.convVars")} add={t("workflow.addVar")} value={c.conversation} onChange={(v) => set({ conversation: v.length ? v : undefined })} />
          </Item>
          <Item label={t("workflow.opening")}>
            <textarea aria-label={t("workflow.opening")} rows={3} value={c.opening ?? ""} onChange={(e) => set({ opening: e.target.value || undefined })} className={areaCls} />
          </Item>
          <Item label={t("workflow.suggestions")} hint={t("workflow.onePerLine")}>
            <textarea aria-label={t("workflow.suggestions")} rows={3} value={(c.suggestions ?? []).join("\n")} onChange={(e) => set({ suggestions: e.target.value ? e.target.value.split("\n") : undefined })} className={areaCls} />
          </Item>
          <ToggleRow
            label={t("workflow.followUp")}
            desc={t("workflow.followUpHint")}
            checked={!!c.follow_up}
            onChange={(v) => set({ follow_up: v ? { model: catalog?.models[0]?.name ?? "" } : undefined })}
          />
          {c.follow_up && (
            <>
              <Item label={t("workflow.model")}>
                <Combobox aria-label={t("workflow.followUpModel")} value={c.follow_up.model} onChange={(model) => set({ follow_up: { ...c.follow_up, model } })} options={(catalog?.models ?? []).map((m) => ({ value: m.name, label: m.title || m.name, hint: m.name }))} />
              </Item>
              <Item label={t("workflow.instruction")}>
                <textarea aria-label={t("workflow.followUpInstruction")} rows={2} value={c.follow_up.instruction ?? ""} onChange={(e) => set({ follow_up: tidy({ ...c.follow_up, instruction: e.target.value || undefined }) })} className={areaCls} />
              </Item>
            </>
          )}
        </>
      )}
    </>
  );
}

function ParamsForm({ n, set }: FormProps) {
  const { t } = useTranslation();
  const list = (n.config?.parameters ?? []) as Config[];
  return (
    <Item label={t("workflow.params")}>
      <div className="space-y-2">
        {list.map((p, i) => {
          const patch = (x: Config) => set({ parameters: list.map((o, j) => (j === i ? tidy({ ...o, ...x }) : o)) });
          return (
            <div key={i} className="space-y-1.5 rounded-md border border-neutral-200 p-2">
              <div className="flex items-center gap-1.5">
                <input aria-label={`${t("workflow.params")} ${t("workflow.name")} ${i + 1}`} value={p.name} placeholder={t("workflow.name")} onChange={(e) => patch({ name: e.target.value.trim() })} className={cx(inputBase, "min-w-0 flex-1 font-mono")} />
                <Select className="w-32" label={`${t("workflow.params")} ${t("workflow.type")} ${i + 1}`} value={p.type} onChange={(type) => patch({ type })} options={PARAM_TYPES.map((x) => ({ value: x, label: x }))} />
                <RemoveButton onClick={() => set({ parameters: list.filter((_, j) => j !== i) })} />
              </div>
              <div className="flex items-center gap-2">
                <input aria-label={`${t("workflow.params")} ${t("workflow.description")} ${i + 1}`} value={p.description ?? ""} placeholder={t("workflow.description")} onChange={(e) => patch({ description: e.target.value || undefined })} className={cx(inputBase, "min-w-0 flex-1")} />
                <label className="flex shrink-0 items-center gap-1.5 text-xs text-neutral-600">
                  <input type="checkbox" checked={!!p.required} onChange={(e) => patch({ required: e.target.checked || undefined })} /> {t("workflow.required")}
                </label>
              </div>
            </div>
          );
        })}
      </div>
      <AddButton onClick={() => set({ parameters: [...list, { name: `value${list.length + 1}`, type: "string" }] })}>{t("workflow.addParam")}</AddButton>
    </Item>
  );
}

function SwitchForm({ n, set }: FormProps) {
  const { t } = useTranslation();
  const cases = (n.config?.cases ?? []) as Config[];
  return (
    <>
      {cases.map((c, i) => {
        const patch = (p: Config) => set({ cases: cases.map((x, j) => (j === i ? { ...x, ...p } : x)) });
        return (
          <Item
            key={i}
            label={t("workflow.case", { n: i + 1 })}
            aside={
              <span className="flex items-center gap-1">
                <input aria-label={`${t("workflow.case", { n: i + 1 })} ID`} value={c.id} onChange={(e) => patch({ id: e.target.value.trim() })} className={cx(inputBase, "h-7 w-24 font-mono font-normal")} />
                <MatchSelect value={c.match} onChange={(match) => patch({ match })} />
                <RemoveButton onClick={() => set({ cases: cases.filter((_, j) => j !== i) })} />
              </span>
            }
          >
            <Conditions value={c.conditions} onChange={(conditions) => patch({ conditions })} />
          </Item>
        );
      })}
      <AddButton
        onClick={() => {
          let k = cases.length + 1;
          while (cases.some((x) => x.id === `case${k}`)) k++;
          set({ cases: [...cases, { id: `case${k}`, match: "all", conditions: [{ left: "", op: "eq", right: "" }] }] });
        }}
      >
        {t("workflow.addCase")}
      </AddButton>
      <p className="text-xs text-neutral-500">{t("workflow.elseHint")}</p>
    </>
  );
}

function AggregateForm({ n, set }: FormProps) {
  const { t } = useTranslation();
  const [rows, setRows] = useState(() => Object.entries((n.config?.groups ?? {}) as Record<string, Json[]>));
  const commit = (r: typeof rows) => {
    setRows(r);
    set({ groups: Object.fromEntries(r.filter(([k]) => k)) });
  };
  return (
    <>
      <p className="text-xs leading-5 text-neutral-500">{t("workflow.aggregateHint")}</p>
      {rows.map(([name, values], i) => {
        const put = (k: string, v: Json[]) => commit(rows.map((r, j) => (j === i ? [k, v] : r)));
        return (
          <div key={i} className="space-y-1.5 rounded-md border border-neutral-200 p-2">
            <div className="flex items-center gap-1.5">
              <input aria-label={`${t("workflow.group")} ${i + 1}`} value={name} placeholder={t("workflow.name")} onChange={(e) => put(e.target.value.trim(), values)} className={cx(inputBase, "min-w-0 flex-1 font-mono")} />
              <RemoveButton onClick={() => commit(rows.filter((_, j) => j !== i))} />
            </div>
            {values.map((v, j) => (
              <div key={j} className="flex items-start gap-1.5">
                <ValueInput label={`${t("workflow.group")} ${i + 1} ${t("workflow.value")} ${j + 1}`} value={v} onChange={(x) => put(name, values.map((o, k) => (k === j ? x : o)))} />
                <RemoveButton onClick={() => put(name, values.filter((_, k) => k !== j))} />
              </div>
            ))}
            <AddButton onClick={() => put(name, [...values, ""])}>{t("workflow.addValue")}</AddButton>
          </div>
        );
      })}
      <AddButton onClick={() => commit([...rows, [`value${rows.length + 1}`, [""]]])}>{t("workflow.addGroup")}</AddButton>
    </>
  );
}

function ListForm({ n, set }: FormProps) {
  const { t } = useTranslation();
  const c = n.config ?? {};
  return (
    <>
      <Item label={t("workflow.items")}>
        <ValueInput label={t("workflow.items")} value={c.items} onChange={(items) => set({ items })} />
      </Item>
      <Item label={t("workflow.filter")} aside={c.filter && <MatchSelect value={c.filter.match} onChange={(match) => set({ filter: { ...c.filter, match } })} />}>
        <Conditions keyed value={c.filter?.conditions} onChange={(conditions) => set({ filter: conditions.length ? { match: c.filter?.match ?? "all", conditions } : undefined })} />
      </Item>
      <Item label={t("workflow.sort")}>
        <div className="flex gap-1.5">
          <Select className="w-32 shrink-0" label={t("workflow.sort")} value={c.sort?.order ?? ""} onChange={(order) => set({ sort: order ? tidy({ ...c.sort, order }) : undefined })} options={[{ value: "", label: t("workflow.sortNone") }, { value: "asc", label: t("workflow.sortAsc") }, { value: "desc", label: t("workflow.sortDesc") }]} />
          {c.sort && <input aria-label={t("workflow.sortKey")} placeholder={t("workflow.itemKeyHint")} value={c.sort.key ?? ""} onChange={(e) => set({ sort: tidy({ ...c.sort, key: e.target.value || undefined }) })} className={inputCls} />}
        </div>
      </Item>
      <Item label={t("workflow.limit")}>
        <NumberInput label={t("workflow.limit")} min={1} value={c.limit} onChange={(limit) => set({ limit })} />
      </Item>
    </>
  );
}

function NodeFields(p: FormProps) {
  const { t } = useTranslation();
  const { n, set, catalog, chat, nested, onOpen } = p;
  const c = n.config ?? {};
  const text = (key: string, label: string, rows?: number, hint?: string, optional?: boolean) => (
    <Item label={label} hint={hint}>
      <VarInput label={label} rows={rows} value={c[key] ?? ""} onChange={(v) => set({ [key]: optional && !v ? undefined : v })} />
    </Item>
  );
  switch (n.type) {
    case "start":
      return <StartForm {...p} />;
    case "end":
      return (
        <Item label={t("workflow.outputs")} hint={nested === "loop" ? t("workflow.loopEnd") : nested === "iterate" ? t("workflow.iterEnd") : undefined}>
          <KeyValues label={t("workflow.outputs")} add={t("workflow.addOutput")} value={c.outputs} onChange={(outputs) => set({ outputs })} />
        </Item>
      );
    case "llm":
      return (
        <>
          <ModelField {...p} />
          {text("system", t("workflow.system"), 3, undefined, true)}
          {text("prompt", t("workflow.prompt"), 7)}
          {chat && (
            <Item label={t("workflow.memory")} hint={t("workflow.memoryHint")}>
              <NumberInput label={t("workflow.memory")} min={0} max={50} value={c.memory} onChange={(memory) => set({ memory: memory || undefined })} />
            </Item>
          )}
          <div className="flex flex-wrap gap-4">
            <Item label={t("workflow.temperature")}>
              <NumberInput label={t("workflow.temperature")} min={0} max={2} step={0.1} value={c.temperature} onChange={(temperature) => set({ temperature })} />
            </Item>
            <Item label={t("workflow.maxTokens")}>
              <NumberInput label={t("workflow.maxTokens")} min={1} value={c.max_tokens} onChange={(max_tokens) => set({ max_tokens })} />
            </Item>
          </div>
          <Item label={t("workflow.images")} hint={t("workflow.imagesHint")}>
            <VarInput label={t("workflow.images")} value={typeof c.images === "string" ? c.images : ""} onChange={(images) => set({ images: images || undefined })} />
          </Item>
          <Item label={t("workflow.schema")} hint={t("workflow.schemaHint")}>
            <JsonInput object optional label={t("workflow.schema")} value={c.schema} onChange={(schema) => set({ schema })} />
          </Item>
        </>
      );
    case "classify":
      return (
        <>
          <ModelField {...p} />
          {text("query", t("workflow.classifyQuery"), 3)}
          <Item label={t("workflow.classes")}>
            <Named label={t("workflow.classes")} field="name" prefix="c" add={t("workflow.addClass")} value={c.classes} onChange={(classes) => set({ classes })} />
          </Item>
          {text("instruction", t("workflow.instruction"), 3, undefined, true)}
        </>
      );
    case "extract":
      return (
        <>
          <ModelField {...p} />
          {text("query", t("workflow.extractQuery"), 3)}
          <ParamsForm {...p} />
          {text("instruction", t("workflow.instruction"), 3, undefined, true)}
        </>
      );
    case "assistant":
      return (
        <>
          <ModelField {...p} />
          {text("system", t("workflow.system"), 3, undefined, true)}
          {text("prompt", t("workflow.assistantPrompt"), 5)}
          <Item label={t("workflow.assistantTools")} hint={t("workflow.assistantToolsHint")}>
            <ToolPicker catalog={catalog} value={c.tools} onChange={(tools) => set({ tools })} />
          </Item>
          <Item label={t("workflow.kbs")} hint={t("workflow.assistantKbsHint")}>
            <KbPicker catalog={catalog} value={c.kb_ids} onChange={(kb_ids) => set({ kb_ids })} />
          </Item>
          {chat && (
            <Item label={t("workflow.memory")} hint={t("workflow.memoryHint")}>
              <NumberInput label={t("workflow.memory")} min={0} max={50} value={c.memory} onChange={(memory) => set({ memory: memory || undefined })} />
            </Item>
          )}
          <Item label={t("workflow.maxSteps")}>
            <NumberInput label={t("workflow.maxSteps")} min={1} max={20} value={c.max_steps} onChange={(max_steps) => set({ max_steps })} />
          </Item>
        </>
      );
    case "agent":
      return text("prompt", t("workflow.agentPrompt"), 8, t("workflow.agentHint"));
    case "knowledge":
    case "research":
      return (
        <>
          {n.type === "research" && <ModelField {...p} />}
          {n.type === "research" ? text("question", t("workflow.question"), 3) : text("query", t("workflow.keywords"), 2)}
          <Item label={t("workflow.kbs")} hint={t("workflow.kbsHint")}>
            <KbPicker catalog={catalog} value={c.kb_ids} onChange={(kb_ids) => set({ kb_ids })} />
          </Item>
          {n.type === "research" ? (
            <>
              {text("instruction", t("workflow.instruction"), 3, undefined, true)}
              <Item label={t("workflow.maxSteps")}>
                <NumberInput label={t("workflow.maxSteps")} min={1} max={20} value={c.max_steps} onChange={(max_steps) => set({ max_steps })} />
              </Item>
            </>
          ) : (
            <Item label={t("workflow.limit")}>
              <NumberInput label={t("workflow.limit")} min={1} value={c.limit} onChange={(limit) => set({ limit })} />
            </Item>
          )}
        </>
      );
    case "document":
      return (
        <Item label={t("workflow.files")}>
          <ValueInput label={t("workflow.files")} value={c.files} onChange={(files) => set({ files })} />
        </Item>
      );
    case "http":
      return <HttpForm {...p} />;
    case "tool":
      return <ToolForm {...p} />;
    case "workflow":
      return <SubForm {...p} />;
    case "if":
      return (
        <Item label={t("workflow.conditions")} aside={<MatchSelect value={c.match} onChange={(match) => set({ match })} />}>
          <Conditions value={c.conditions} onChange={(conditions) => set({ conditions })} />
        </Item>
      );
    case "switch":
      return <SwitchForm {...p} />;
    case "aggregate":
      return <AggregateForm {...p} />;
    case "template":
      return text("template", t("workflow.template"), 8);
    case "code":
      return (
        <>
          {!!c.language && c.language !== "javascript" && (
            <Notice tone="warn">
              <p>{t("workflow.notRewritten", { language: c.language === "python" ? "Python" : "Jinja2" })}</p>
              <Button type="button" size="sm" variant="secondary" className="mt-2" onClick={() => set({ language: "javascript" })}>
                {t("workflow.isRewritten")}
              </Button>
            </Notice>
          )}
          <Item label={t("workflow.codeInputs")} hint={t("workflow.codeInputsHint")}>
            <KeyValues label={t("workflow.codeInputs")} add={t("workflow.addVar")} value={c.inputs} onChange={(inputs) => set({ inputs })} />
          </Item>
          <Item label={t("workflow.source")} hint={t("workflow.jsHint")}>
            <CodeInput label={t("workflow.source")} value={c.source ?? ""} onChange={(source) => set({ source })} />
          </Item>
        </>
      );
    case "list":
      return <ListForm {...p} />;
    case "human":
      return (
        <>
          {text("title", t("workflow.taskTitle"))}
          {text("body", t("workflow.taskBody"), 4, undefined, true)}
          <Item label={t("workflow.taskFields")}>
            <FieldsEditor label={t("workflow.taskFields")} add={t("workflow.addInput")} value={c.fields} onChange={(fields) => set({ fields: fields.length ? fields : undefined })} />
          </Item>
          <Item label={t("workflow.actions")} hint={t("workflow.actionsHint")}>
            <Named label={t("workflow.actions")} field="label" prefix="action" add={t("workflow.addAction")} value={c.actions} onChange={(actions) => set({ actions })} />
          </Item>
          <Item label={t("workflow.expires")} hint={t("workflow.expiresHint")}>
            <NumberInput label={t("workflow.expires")} min={1} max={2160} value={c.expires_hours} onChange={(expires_hours) => set({ expires_hours })} />
          </Item>
          <Item label={t("workflow.assignees")} hint={t("workflow.assigneesHint")}>
            <JsonInput optional rows={1} label={t("workflow.assignees")} value={c.assignees} onChange={(assignees) => set({ assignees })} />
          </Item>
        </>
      );
    case "answer":
      return text("text", t("workflow.answerText"), 6, t("workflow.answerHint"));
    case "assign":
      return (
        <>
          <Item label={t("workflow.setVars")}>
            <KeyValues label={t("workflow.setVars")} add={t("workflow.addVar")} value={c.set} onChange={(v) => set({ set: v })} />
          </Item>
          <Item label={t("workflow.appendVars")} hint={t("workflow.appendHint")}>
            <KeyValues label={t("workflow.appendVars")} add={t("workflow.addVar")} value={c.append} onChange={(v) => set({ append: Object.keys(v).length ? v : undefined })} />
          </Item>
        </>
      );
    case "iterate": {
      const outputs = Object.keys(bodyOf(n)?.nodes.find((x) => x.type === "end")?.config?.outputs ?? {});
      return (
        <>
          <Button variant="secondary" size="sm" onClick={onOpen}>
            <FolderInput size={14} /> {t("workflow.openBody")}
          </Button>
          <Item label={t("workflow.items")}>
            <ValueInput label={t("workflow.items")} value={c.items} onChange={(items) => set({ items })} />
          </Item>
          <Item label={t("workflow.collect")} hint={t("workflow.collectHint")}>
            <Select label={t("workflow.collect")} value={c.output ?? ""} onChange={(v) => set({ output: v || undefined })} options={[{ value: "", label: t("workflow.collectAll") }, ...outputs.map((o) => ({ value: o, label: o }))]} />
          </Item>
          <Item label={t("workflow.parallel")}>
            <NumberInput label={t("workflow.parallel")} min={1} max={10} value={c.parallel} onChange={(parallel) => set({ parallel })} />
          </Item>
          <Item label={t("workflow.onItemError")}>
            <Select label={t("workflow.onItemError")} value={c.on_item_error ?? ""} onChange={(v) => set({ on_item_error: v || undefined })} options={[{ value: "", label: t("workflow.itemStop") }, { value: "null", label: t("workflow.itemNull") }, { value: "skip", label: t("workflow.itemSkip") }]} />
          </Item>
          <ToggleRow label={t("workflow.flatten")} checked={!!c.flatten} onChange={(v) => set({ flatten: v || undefined })} />
        </>
      );
    }
    case "loop":
      return (
        <>
          <Button variant="secondary" size="sm" onClick={onOpen}>
            <FolderInput size={14} /> {t("workflow.openBody")}
          </Button>
          <Item label={t("workflow.loopVars")} hint={t("workflow.loopVarsHint")}>
            <KeyValues label={t("workflow.loopVars")} add={t("workflow.addVar")} value={c.vars} onChange={(vars) => set({ vars })} />
          </Item>
          <Item label={t("workflow.maxRounds")}>
            <NumberInput label={t("workflow.maxRounds")} min={1} max={100} value={c.max} onChange={(max) => set({ max: max ?? 1 })} />
          </Item>
          <Item label={t("workflow.until")} hint={t("workflow.untilHint")} aside={c.until && <MatchSelect value={c.until.match} onChange={(match) => set({ until: { ...c.until, match } })} />}>
            <Conditions value={c.until?.conditions} onChange={(conditions) => set({ until: conditions.length ? { match: c.until?.match ?? "all", conditions } : undefined })} />
          </Item>
        </>
      );
    default:
      return <Notice tone="warn">{t("workflow.unknownType", { type: n.type })}</Notice>;
  }
}

/** 重试、超时和失败后怎么办。 */
function Failure({ n, onChange }: { n: WfNode; onChange: (n: WfNode) => void }) {
  const { t } = useTranslation();
  const put = (p: Partial<WfNode>) => onChange(tidy({ ...n, ...p }) as WfNode);
  if (n.type === "start" || n.type === "end") return null;
  return (
    <details className="border-t border-neutral-200 pt-3">
      <summary className="cursor-pointer text-[13px] font-medium text-neutral-700">{t("workflow.failure")}</summary>
      <div className="mt-3 space-y-4">
        <div className="flex flex-wrap gap-4">
          <Item label={t("workflow.retry")}>
            <NumberInput label={t("workflow.retry")} min={0} max={5} value={n.retry} onChange={(v) => put({ retry: v || undefined })} />
          </Item>
          <Item label={t("workflow.timeout")}>
            <NumberInput label={t("workflow.timeout")} min={15} max={300} placeholder="300" value={n.timeout_seconds} onChange={(v) => put({ timeout_seconds: v || undefined })} />
          </Item>
        </div>
        {!NO_ON_ERROR.includes(n.type) && (
          <Item label={t("workflow.onError")}>
            <Select
              label={t("workflow.onError")}
              value={n.on_error ?? ""}
              onChange={(v) => put({ on_error: v || undefined, default_output: v === "default" ? (n.default_output ?? {}) : undefined })}
              options={[
                { value: "", label: t("workflow.onErrorStop") },
                { value: "default", label: t("workflow.onErrorDefault") },
                ...(n.type === "classify" ? [] : [{ value: "branch", label: t("workflow.onErrorBranch") }]),
              ]}
            />
          </Item>
        )}
        {n.on_error === "default" && (
          <Item label={t("workflow.defaultOutput")}>
            <JsonInput object label={t("workflow.defaultOutput")} value={n.default_output} onChange={(v) => put({ default_output: v })} />
          </Item>
        )}
        {["http", "tool"].includes(n.type) && (
          <Item label={t("workflow.onCrash")} hint={t("workflow.onCrashHint")}>
            <Select label={t("workflow.onCrash")} value={n.on_crash ?? ""} onChange={(v) => put({ on_crash: v || undefined })} options={[{ value: "", label: t("workflow.onCrashAuto") }, { value: "manual", label: t("workflow.onCrashManual") }, { value: "rerun", label: t("workflow.onCrashRerun") }]} />
          </Item>
        )}
      </div>
    </details>
  );
}

export function NodeForm({ node, onChange, refs, ...rest }: { node: WfNode; onChange: (n: WfNode) => void; refs: RefGroup[]; catalog: Catalog | null; chat: boolean; nested: string | null; onOpen: () => void }) {
  const { t } = useTranslation();
  const [raw, setRaw] = useState(false);
  const { body, ...config } = node.config ?? {};
  // 循环的结束条件在每轮之后判断，能用循环变量
  const all = useMemo(() => (node.type === "loop" ? [{ id: "loop", label: "loop", fields: [...Object.keys(node.config?.vars ?? {}), "index"] }, ...refs] : refs), [node, refs]);
  return (
    <RefsContext value={all}>
      <div className="space-y-4">
        {raw ? (
          <Item label="JSON" hint={body ? t("workflow.bodyHidden") : undefined}>
            <JsonInput object rows={18} label="JSON" value={config} onChange={(v) => onChange({ ...node, config: body ? { ...v, body } : v })} />
          </Item>
        ) : (
          <NodeFields {...rest} n={node} set={(p) => onChange({ ...node, config: tidy({ ...node.config, ...p }) })} />
        )}
        <Failure n={node} onChange={onChange} />
        <button type="button" onClick={() => setRaw(!raw)} className="text-xs font-medium text-neutral-500 hover:text-neutral-900 hover:underline">
          {t(raw ? "workflow.backToForm" : "workflow.editJson")}
        </button>
      </div>
    </RefsContext>
  );
}
