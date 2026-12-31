/** 输入项：运行时要填的表单，和声明输入项的编辑器。 */
import { createContext, use, useState } from "react";
import { Paperclip, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { formatBytes } from "../../lib/format";
import { FIELD_TYPES, wfApi, type Json, type WfField, type WfFile } from "../../lib/workflow";
import { Spinner, Toggle, cx, inputBase, inputCls } from "../ui";
import { AddButton, areaCls, Item, JsonInput, NumberInput, RemoveButton, Select } from "./inputs";

/** 上传用哪个接口；公开网页会换成访客的那个。 */
export const UploadContext = createContext<(f: File) => Promise<WfFile>>(wfApi.upload);

export const fieldDefaults = (fields: WfField[] = []): Record<string, Json> => Object.fromEntries(fields.filter((f) => f.default !== undefined && f.default !== null).map((f) => [f.name, f.default!]));

/** 必填项都填了没有。 */
export const fieldsReady = (fields: WfField[] = [], values: Record<string, Json>) =>
  fields.every((f) => !f.required || (values[f.name] !== undefined && values[f.name] !== null && values[f.name] !== "" && !(f.type === "files" && (values[f.name] as Json[]).length === 0)));

export function FileInput({ value, onChange, multiple, label }: { value: WfFile[]; onChange: (v: WfFile[]) => void; multiple?: boolean; label: string }) {
  const { t } = useTranslation();
  const upload = use(UploadContext);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const pick = async (files: FileList | null) => {
    if (!files?.length) return;
    setBusy(true);
    setError(null);
    const added: WfFile[] = [];
    try {
      for (const f of files) added.push(await upload(f));
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
    if (added.length) onChange(multiple ? [...value, ...added] : added.slice(-1));
    setBusy(false);
  };
  return (
    <div>
      {value.map((f) => (
        <div key={f.key ?? f.file_id} className="mb-1 flex items-center gap-2 text-[13px]">
          <Paperclip size={13} className="shrink-0 text-neutral-500" aria-hidden />
          <span className="min-w-0 truncate">{f.name}</span>
          <span className="shrink-0 text-xs text-neutral-500">{formatBytes(f.size)}</span>
          <button type="button" aria-label={t("workflow.removeFile", { name: f.name })} onClick={() => onChange(value.filter((x) => x !== f))} className="text-neutral-500 hover:text-neutral-900">
            <X size={13} />
          </button>
        </div>
      ))}
      <label className={cx("inline-flex cursor-pointer items-center gap-1.5 text-[13px] font-medium text-brand-600 hover:underline", busy && "pointer-events-none opacity-60")}>
        {busy ? <Spinner size={14} /> : <Paperclip size={14} />} {t("workflow.chooseFile")}
        <input
          type="file"
          multiple={multiple}
          aria-label={label}
          className="sr-only"
          onChange={(e) => {
            void pick(e.target.files);
            e.target.value = "";
          }}
        />
      </label>
      {error && <div className="mt-1 text-xs text-red-600">{error}</div>}
    </div>
  );
}

/** 按声明生成的表单。 */
export function FieldsForm({ fields, values, onChange }: { fields: WfField[]; values: Record<string, Json>; onChange: (v: Record<string, Json>) => void }) {
  const { t } = useTranslation();
  return (
    <div className="space-y-4">
      {fields.map((f) => {
        const label = f.label || f.name;
        const v = values[f.name];
        const set = (x: Json | undefined) => {
          const { [f.name]: _, ...rest } = values;
          onChange(x === undefined ? rest : { ...rest, [f.name]: x });
        };
        const text = typeof v === "string" ? v : "";
        const control =
          f.type === "paragraph" ? (
            <textarea aria-label={label} rows={4} value={text} maxLength={f.max_length || undefined} onChange={(e) => set(e.target.value)} className={areaCls} />
          ) : f.type === "number" ? (
            <NumberInput label={label} value={typeof v === "number" ? v : undefined} step={0.01} onChange={set} />
          ) : f.type === "boolean" ? (
            <Toggle checked={v === true} onChange={set} />
          ) : f.type === "select" ? (
            <Select label={label} value={text} onChange={set} options={[{ value: "", label: t("pickers.choose") }, ...(f.options ?? []).map((o) => ({ value: o, label: o }))]} />
          ) : f.type === "json" ? (
            <JsonInput label={label} value={v} optional onChange={set} />
          ) : f.type === "file" ? (
            <FileInput label={label} value={v ? [v as unknown as WfFile] : []} onChange={(x) => set(x[0] as unknown as Json)} />
          ) : f.type === "files" ? (
            <FileInput label={label} multiple value={(v as unknown as WfFile[]) ?? []} onChange={(x) => set(x as unknown as Json)} />
          ) : (
            <input aria-label={label} value={text} maxLength={f.max_length || undefined} onChange={(e) => set(e.target.value)} className={inputCls} />
          );
        return (
          <Item key={f.name} label={f.required ? `${label} *` : label} hint={f.hint}>
            {control}
          </Item>
        );
      })}
    </div>
  );
}

/** 声明输入项。 */
export function FieldsEditor({ value, onChange, label, add }: { value: WfField[] | undefined; onChange: (v: WfField[]) => void; label: string; add: string }) {
  const { t } = useTranslation();
  const list = value ?? [];
  return (
    <div>
      <div className="space-y-2">
        {list.map((f, i) => {
          const patch = (p: Partial<WfField>) => onChange(list.map((x, j) => (j === i ? { ...x, ...p } : x)));
          return (
            <div key={i} className="rounded-md border border-neutral-200 p-2">
              <div className="flex items-center gap-1.5">
                <input aria-label={`${label} ${t("workflow.name")} ${i + 1}`} placeholder={t("workflow.name")} value={f.name} onChange={(e) => patch({ name: e.target.value.trim() })} className={cx(inputBase, "min-w-0 flex-1 font-mono")} />
                <Select className="w-28" label={`${label} ${t("workflow.type")} ${i + 1}`} value={f.type} onChange={(type) => patch({ type, default: undefined })} options={FIELD_TYPES.map((x) => ({ value: x, label: t(`workflow.fieldType.${x}`) }))} />
                <RemoveButton onClick={() => onChange(list.filter((_, j) => j !== i))} />
              </div>
              <div className="mt-1.5 flex items-center gap-2">
                <input aria-label={`${label} ${t("workflow.label")} ${i + 1}`} placeholder={t("workflow.label")} value={f.label ?? ""} onChange={(e) => patch({ label: e.target.value || undefined })} className={cx(inputBase, "min-w-0 flex-1")} />
                <label className="flex shrink-0 items-center gap-1.5 text-xs text-neutral-600">
                  <input type="checkbox" checked={!!f.required} onChange={(e) => patch({ required: e.target.checked || undefined })} /> {t("workflow.required")}
                </label>
              </div>
              {f.type === "select" && (
                <textarea
                  aria-label={`${label} ${t("workflow.options")} ${i + 1}`}
                  placeholder={t("workflow.optionsHint")}
                  rows={3}
                  value={(f.options ?? []).join("\n")}
                  onChange={(e) => patch({ options: e.target.value ? e.target.value.split("\n") : [] })}
                  onBlur={() => patch({ options: (f.options ?? []).map((o) => o.trim()).filter(Boolean) })}
                  className={cx(areaCls, "mt-1.5")}
                />
              )}
              {["text", "paragraph", "select"].includes(f.type) && (
                <input aria-label={`${label} ${t("workflow.default")} ${i + 1}`} placeholder={t("workflow.default")} value={typeof f.default === "string" ? f.default : ""} onChange={(e) => patch({ default: e.target.value || undefined })} className={cx(inputCls, "mt-1.5")} />
              )}
              {["number", "boolean", "json"].includes(f.type) && (
                <div className="mt-1.5">
                  <JsonInput key={f.type} label={`${label} ${t("workflow.default")} ${i + 1}`} value={f.default} optional rows={1} onChange={(v) => patch({ default: v })} />
                </div>
              )}
            </div>
          );
        })}
      </div>
      <AddButton onClick={() => onChange([...list, { name: `field${list.length + 1}`, type: "text" }])}>{add}</AddButton>
    </div>
  );
}
