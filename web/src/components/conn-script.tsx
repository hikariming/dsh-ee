/** 脚本连接器：说清要接什么，AI 写代码并用模拟数据测试；人来核对、填密钥、真的试一次。 */
import { useState, type ReactNode } from "react";
import { Sparkles } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router";
import { api, type AssetSpec, type ConnScript } from "../lib/api";
import { useConfirm } from "../lib/confirm";
import { useAction, useApi } from "../lib/use-api";
import { ErrorNote } from "./api-ui";
import { Combobox } from "./pickers";
import { Badge, Button, Field, Notice, PasswordInput, Spinner, ToggleRow, inputCls } from "./ui";
import { areaCls, CodeInput, JsonInput } from "./workflow/inputs";

type Tool = ConnScript["tools"][number];

/** 按参数定义给一份示例，省得从空白写起。 */
const sample = (t: Tool) =>
  Object.fromEntries(Object.entries((t.input_schema?.properties ?? {}) as Record<string, any>).map(([k, p]) => [k, p.default ?? p.example ?? p.enum?.[0] ?? (p.type === "number" || p.type === "integer" ? 1 : p.type === "boolean" ? false : p.type === "array" ? [] : p.type === "object" ? {} : "")]));

export function ScriptFields({ spec, set, secret, setSecret, secretHint, assetId }: { spec: AssetSpec; set: (p: Partial<AssetSpec>) => void; secret: string; setSecret: (v: string) => void; secretHint?: string; assetId?: number }) {
  const { t } = useTranslation();
  const [params] = useSearchParams();
  const catalog = useApi(api.connectorModels);
  const need = params.get("need");
  const [picked, setPicked] = useState("");
  const [request, setRequest] = useState(need ? t("connScript.needRequest", { name: need }) : "");
  const [docs, setDocs] = useState("");
  const [note, setNote] = useState<{ setup: string; notes: string; tests: number } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const { busy, run } = useAction();
  const models = catalog.data?.models ?? [];
  const model = picked || models[0]?.name || "";
  const script = spec.script;
  const given = (secret ? JSON.parse(secret) : {}) as Record<string, string>;
  const put = (p: Partial<ConnScript>) => set({ script: { ...(script ?? { hosts: [], secrets: [], tools: [] }), ...p } });

  const write = async (what: string) => {
    setError(null);
    setNote(null);
    const r = await run(() => api.draftConnector({ model, request: what, docs, ...(script?.tools.length ? { spec: { title: spec.title, description: spec.description, type: "script" as const, script, timeout_seconds: spec.timeout_seconds } } : {}) }));
    if (!r.ok) return setError(r.error);
    const d = r.value;
    if (!d.ok || !d.spec) return setError(t("connScript.failed", { error: d.error }));
    // 已经起好的名字不覆盖
    set({ script: d.spec.script, title: spec.title || d.spec.title, description: spec.description || d.spec.description });
    setNote({ setup: d.setup ?? "", notes: d.notes ?? "", tests: d.tests ?? 0 });
    setRequest("");
  };

  return (
    <div className="space-y-5" data-conn-script>
      <p className="text-[13px] leading-5 text-neutral-600">{t("connScript.intro")}</p>
      {catalog.error && <ErrorNote>{catalog.error}</ErrorNote>}
      <Field label={t("connScript.model")}>
        <Combobox aria-label={t("connScript.model")} value={model} onChange={setPicked} options={models.map((m) => ({ value: m.name, label: m.title || m.name, hint: m.name }))} />
      </Field>
      <Field label={t("connScript.request")} hint={t("connScript.requestHint")}>
        <textarea aria-label={t("connScript.request")} rows={3} value={request} onChange={(e) => setRequest(e.target.value)} className={areaCls} />
      </Field>
      <Field label={t("connScript.docs")} hint={t("connScript.docsHint")}>
        <textarea aria-label={t("connScript.docs")} rows={5} value={docs} onChange={(e) => setDocs(e.target.value)} className={`${areaCls} font-mono text-xs`} />
      </Field>
      <div className="flex flex-wrap items-center gap-3">
        <Button type="button" disabled={busy || !model || !request.trim()} onClick={() => void write(request)}>
          <Sparkles size={14} /> {t(script?.tools.length ? "connScript.rewrite" : "connScript.write")}
        </Button>
        {busy && (
          <span role="status" className="flex items-center gap-2 text-[13px] text-neutral-600">
            <Spinner /> {t("connScript.writing")}
          </span>
        )}
      </div>
      {error && <ErrorNote>{error}</ErrorNote>}
      {note && (
        <Notice tone="success">
          <p>{t("connScript.written", { count: note.tests })}</p>
          {note.setup && <p className="mt-1.5 whitespace-pre-wrap">{t("connScript.setup")}：{note.setup}</p>}
          {note.notes && <p className="mt-1.5 whitespace-pre-wrap">{t("connScript.notes")}：{note.notes}</p>}
        </Notice>
      )}
      {!!script?.tools.length && (
        <>
          <Field label={t("connScript.hosts")} hint={t("connScript.hostsHint")}>
            <textarea aria-label={t("connScript.hosts")} rows={2} value={script.hosts.join("\n")} onChange={(e) => put({ hosts: e.target.value.split("\n") })} onBlur={() => put({ hosts: script.hosts.map((h) => h.trim()).filter(Boolean) })} className={`${areaCls} font-mono text-xs`} />
          </Field>
          <Group label={t("connScript.secrets")} hint={secretHint ? `${t("connScript.secretsHint")} ${t("connScript.saved", { hint: secretHint })}` : t("connScript.secretsHint")}>
            {!script.secrets?.length ? (
              <p className="text-[13px] text-neutral-600">{t("connScript.noSecrets")}</p>
            ) : (
              <div className="space-y-2">
                {script.secrets.map((name) => (
                  <div key={name} className="grid grid-cols-[minmax(0,12rem)_minmax(0,1fr)] items-center gap-3">
                    <span className="truncate font-mono text-xs" title={name}>
                      {name}
                    </span>
                    <PasswordInput label={name} className={inputCls} autoComplete="new-password" value={given[name] ?? ""} onChange={(e) => {
                      const next = Object.fromEntries(Object.entries({ ...given, [name]: e.target.value }).filter(([, v]) => v));
                      setSecret(Object.keys(next).length ? JSON.stringify(next) : "");
                    }} />
                  </div>
                ))}
              </div>
            )}
          </Group>
          <Group label={t("connScript.tools")}>
            <div className="space-y-3">
              {script.tools.map((x, i) => (
                <ToolCard
                  key={x.name}
                  tool={x}
                  busy={busy}
                  onChange={(p) => put({ tools: script.tools.map((o, j) => (j === i ? { ...o, ...p } : o)) })}
                  onTry={(args) => api.tryConnector({ id: assetId, spec: { title: spec.title || x.name, description: spec.description, type: "script", script, timeout_seconds: spec.timeout_seconds }, secrets: given, tool: x.name, args })}
                  onFix={(args, message) => void write(t("connScript.fixRequest", { tool: x.name, args: JSON.stringify(args), error: message, interpolation: { escapeValue: false } }))}
                />
              ))}
            </div>
          </Group>
        </>
      )}
    </div>
  );
}

/** 里面有多个控件，不能用 label 包起来，否则点文字会误触第一个。 */
function Group({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  return (
    <div role="group" aria-label={label}>
      <div className="mb-1.5 text-[13px] font-medium text-neutral-800">{label}</div>
      {children}
      {hint && <p className="mt-1.5 text-xs leading-5 text-neutral-500">{hint}</p>}
    </div>
  );
}

function ToolCard({ tool, busy, onChange, onTry, onFix }: { tool: Tool; busy: boolean; onChange: (p: Partial<Tool>) => void; onTry: (args: unknown) => ReturnType<typeof api.tryConnector>; onFix: (args: unknown, error: string) => void }) {
  const { t } = useTranslation();
  const confirm = useConfirm();
  const [args, setArgs] = useState<any>(() => sample(tool));
  const [valid, setValid] = useState(true);
  const [result, setResult] = useState<Awaited<ReturnType<typeof onTry>> | null>(null);
  const { busy: trying, run } = useAction();
  return (
    <div className="space-y-3 rounded-md border border-neutral-200 p-3" data-script-tool={tool.name}>
      <div className="flex items-center gap-2">
        <span className="font-mono text-[13px] font-medium text-neutral-900">{tool.name}</span>
        <Badge tone={tool.read_only ? "slate" : "amber"}>{tool.read_only ? t("asset.toolReadOnly") : t("asset.toolWrite")}</Badge>
      </div>
      <p className="text-[13px] leading-5 text-neutral-600">{tool.description}</p>
      <ToggleRow label={t("connScript.readOnly")} desc={t("connScript.readOnlyHint")} checked={tool.read_only} onChange={(read_only) => onChange({ read_only })} />
      <details>
        <summary className="cursor-pointer text-[13px] font-medium text-neutral-700">{t("connScript.source")}</summary>
        <div className="mt-2">
          <CodeInput label={`${tool.name} ${t("connScript.source")}`} value={tool.source} onChange={(source) => onChange({ source })} />
        </div>
      </details>
      <div className="space-y-2 border-t border-neutral-100 pt-3">
        <JsonInput object rows={3} label={`${tool.name} ${t("workflow.args")}`} value={args} onChange={setArgs} onValid={setValid} />
        <div className="flex flex-wrap items-center gap-3">
          <Button
            type="button"
            size="sm"
            variant="secondary"
            disabled={busy || trying || !valid}
            onClick={async () => {
              if (!tool.read_only && !(await confirm({ kind: "run", description: t("connScript.tryWrite") }))) return;
              const r = await run(() => onTry(args));
              setResult(r.ok ? r.value : { ok: false, error: r.error, latency_ms: 0 });
            }}
          >
            {trying ? <Spinner size={13} /> : null} {t("connScript.try")}
          </Button>
          <span className="text-xs text-neutral-500">{t("connScript.tryHint")}</span>
        </div>
        {result?.ok && (
          <div>
            <div className="mb-1 text-xs text-emerald-700">{t("connScript.tryOk", { ms: result.latency_ms })}</div>
            <pre className="max-h-56 overflow-auto rounded-md bg-neutral-50 p-2.5 font-mono text-xs leading-5 break-all whitespace-pre-wrap">{result.result}</pre>
          </div>
        )}
        {result && !result.ok && (
          <div className="space-y-2">
            <ErrorNote>{result.error}</ErrorNote>
            <Button type="button" size="sm" variant="secondary" disabled={busy} onClick={() => onFix(args, result.error ?? "")}>
              <Sparkles size={13} /> {t("connScript.fixWith")}
            </Button>
          </div>
        )}
      </div>
    </div>
  );
}
