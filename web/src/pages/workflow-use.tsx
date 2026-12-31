import { useState } from "react";
import { Link, useParams } from "react-router";
import { ArrowLeft } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ErrorNote, LoadState } from "../components/api-ui";
import { Button, Card, CardHeader, Notice, PageHeader, backLinkCls, buttonCls } from "../components/ui";
import { ChatView } from "../components/workflow/chat-view";
import { FieldsForm, fieldDefaults, fieldsReady } from "../components/workflow/fields";
import { RunsPanel } from "../components/workflow/panels";
import { RunView } from "../components/workflow/run-view";
import { useAction, useApi } from "../lib/use-api";
import { wfApi, type Json, type Workflow } from "../lib/workflow";

function RunForm({ wf }: { wf: Workflow }) {
  const { t } = useTranslation();
  const [values, setValues] = useState<Record<string, Json>>(() => fieldDefaults(wf.fields));
  const [run, setRun] = useState<number | null>(null);
  const [error, setError] = useState<string | null>(null);
  const { busy, run: act } = useAction();
  return (
    <div className="grid items-start gap-6 lg:grid-cols-2">
      <Card className="p-5">
        <form
          className="space-y-5"
          onSubmit={async (e) => {
            e.preventDefault();
            const r = await act(() => wfApi.run(wf.id, values, false));
            setError(r.ok ? null : r.error);
            if (r.ok) setRun(r.value.id);
          }}
        >
          {wf.fields?.length ? <FieldsForm fields={wf.fields} values={values} onChange={setValues} /> : <p className="text-[13px] text-neutral-500">{t("workflow.noInputs")}</p>}
          {error && <ErrorNote>{error}</ErrorNote>}
          <Button type="submit" disabled={busy || !fieldsReady(wf.fields, values)}>
            {t("workflow.run")}
          </Button>
        </form>
      </Card>
      <Card>
        <CardHeader title={t("workflow.panel.runs")} />
        <div className="px-5 pb-5">
          {run === null ? (
            <RunsPanel wf={wf} layout={wf.layout ?? {}} onOpen={setRun} />
          ) : (
            <div className="space-y-3">
              <Button size="sm" variant="ghost" onClick={() => setRun(null)}>
                ← {t("workflow.panel.runs")}
              </Button>
              <RunView key={run} id={run} layout={wf.layout} />
            </div>
          )}
        </div>
      </Card>
    </div>
  );
}

/** 使用一个已发布的流程：填表运行，或直接对话。 */
export default function WorkflowUse() {
  const { t } = useTranslation();
  const id = Number(useParams().id);
  // 自己的流程返回的是草稿的输入项，用正式版本的才对
  const live = useApi(async () => {
    const x = await wfApi.get(id);
    if (!x.can_edit || !x.published_version) return x;
    const v = await wfApi.version(id, x.published_version);
    const c = v.spec?.nodes.find((n) => n.type === "start")?.config ?? {};
    return { ...x, fields: c.fields, opening: c.opening, suggestions: c.suggestions, follow_up: !!c.follow_up, layout: v.layout } as Workflow;
  });
  return (
    <div>
      <Link to="/workflows" className={backLinkCls}>
        <ArrowLeft size={14} /> {t("pages.workflows")}
      </Link>
      <LoadState loading={!live.data && live.loading} error={live.data ? null : live.error} onRetry={live.reload}>
        {live.data && (
          <>
            <PageHeader
              title={live.data.name}
              desc={live.data.description}
              actions={
                live.data.can_edit && (
                  <Link to={`/workflows/${id}`} className={buttonCls("secondary")}>
                    {t("workflow.edit")}
                  </Link>
                )
              }
            />
            {live.data.run_version === 0 ? (
              <Notice tone="warn">{t("workflow.needPublish")}</Notice>
            ) : live.data.mode === "chat" ? (
              <Card className="h-[calc(100dvh-15rem)] min-h-96 p-4">
                <ChatView wf={live.data} list />
              </Card>
            ) : (
              <RunForm wf={live.data} />
            )}
          </>
        )}
      </LoadState>
    </div>
  );
}
