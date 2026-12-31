import { useEffect, useMemo, useRef, useState } from "react";
import { useParams } from "react-router";
import { useTranslation } from "react-i18next";
import { ErrorNote, LoadState } from "../components/api-ui";
import { ChatMarkdown } from "../components/chat-markdown";
import { Button, Card, Spinner, buttonCls } from "../components/ui";
import { ChatView } from "../components/workflow/chat-view";
import { FieldsForm, UploadContext, fieldDefaults, fieldsReady } from "../components/workflow/fields";
import { FileLinks, JsonBlock } from "../components/workflow/run-view";
import { useApi } from "../lib/use-api";
import { filesIn, siteApi, type Json, type SiteInfo } from "../lib/workflow";

type SiteApi = ReturnType<typeof siteApi>;

/** 只有文字的输出按 Markdown 显示，其余给 JSON。 */
function Outputs({ value, api }: { value: Json; api: SiteApi }) {
  const entries = Object.entries((value ?? {}) as Record<string, Json>).filter(([, v]) => v !== null && v !== "");
  return (
    <div className="space-y-4" data-site-result>
      {entries.map(([k, v]) => {
        const files = filesIn(v).length > 0;
        return (
          <div key={k}>
            {entries.length > 1 && (typeof v === "string" || files) && <div className="mb-1 text-xs text-neutral-500">{k}</div>}
            {typeof v === "string" ? <ChatMarkdown rich markdown={v} /> : files ? <FileLinks value={v} url={api.fileUrl} /> : <JsonBlock label={k} value={v} />}
          </div>
        );
      })}
    </div>
  );
}

function RunForm({ info, api }: { info: SiteInfo; api: SiteApi }) {
  const { t } = useTranslation();
  const fields = info.fields ?? [];
  const [values, setValues] = useState<Record<string, Json>>(() => fieldDefaults(fields));
  const [state, setState] = useState<{ busy: boolean; error?: string; outputs?: Json }>({ busy: false });
  const stop = useRef(() => {});
  useEffect(() => () => stop.current(), []);
  return (
    <div className="space-y-6">
      <form
        className="space-y-5"
        onSubmit={async (e) => {
          e.preventDefault();
          setState({ busy: true });
          try {
            const { id } = await api.run(values);
            stop.current = api.chat.watch(id, { done: (d) => setState({ busy: false, outputs: d.outputs, error: d.status === "succeeded" ? undefined : d.error || t("workflow.status.failed") }) });
          } catch (err) {
            setState({ busy: false, error: err instanceof Error ? err.message : String(err) });
          }
        }}
      >
        {fields.length > 0 && <FieldsForm fields={fields} values={values} onChange={setValues} />}
        <Button type="submit" disabled={state.busy || !fieldsReady(fields, values)}>
          {t("workflow.siteStart")}
        </Button>
      </form>
      {state.busy && (
        <div role="status" className="flex items-center gap-2 text-[13px] text-neutral-600">
          <Spinner /> {t("workflow.siteRunning")}
        </div>
      )}
      {state.error && <ErrorNote>{state.error}</ErrorNote>}
      {!state.busy && !state.error && !!state.outputs && <Outputs value={state.outputs} api={api} />}
    </div>
  );
}

/** /w/<标识>：不用登录的公开网页，也会嵌在别的网站里，所以不放任何站内入口。 */
export default function WorkflowSite() {
  const { t } = useTranslation();
  const { token = "" } = useParams();
  const api = useMemo(() => siteApi(token), [token]);
  const info = useApi(() => api.info());
  const d = info.data && !("blocked" in info.data) ? info.data : null;
  const blocked = info.data && "blocked" in info.data ? info.data : null;
  const name = d?.name;
  useEffect(() => {
    if (name) document.title = name;
  }, [name]);
  return (
    <UploadContext value={api.upload}>
      <main className="mx-auto flex h-dvh max-w-4xl flex-col gap-4 p-4 sm:p-6">
        {blocked ? (
          <Card className="mx-auto mt-16 w-full max-w-md space-y-4 p-6 text-center">
            <p className="text-sm leading-6">{blocked.blocked === "login" ? t("workflow.siteLogin") : blocked.message}</p>
            {blocked.blocked === "login" && (
              <a href={`/login?next=${encodeURIComponent(`/w/${token}`)}`} className={buttonCls("primary")}>
                {t("workflow.siteLoginButton")}
              </a>
            )}
          </Card>
        ) : !d ? (
          <LoadState loading={info.loading} error={info.error && t("workflow.siteGone")} onRetry={info.reload}>
            {null}
          </LoadState>
        ) : (
          <>
            <header>
              <h1 className="text-lg leading-7 font-semibold text-neutral-900">{d.name}</h1>
              {d.description && <p className="mt-1 text-[13px] leading-5 text-neutral-600">{d.description}</p>}
            </header>
            {d.mode === "chat" ? (
              <Card className="min-h-0 flex-1 p-4">
                <ChatView list api={api.chat} wf={{ id: 0, fields: d.fields ?? [], opening: d.opening, suggestions: d.suggestions ?? [], follow_up: d.follow_up }} />
              </Card>
            ) : (
              <Card className="p-5">
                <RunForm info={d} api={api} />
              </Card>
            )}
            <footer className="pb-2 text-center text-xs text-neutral-500">{t("workflow.siteAi")}</footer>
          </>
        )}
      </main>
    </UploadContext>
  );
}
