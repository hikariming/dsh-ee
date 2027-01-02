import { useEffect } from "react";
import { useParams } from "react-router";
import { useTranslation } from "react-i18next";
import { LoadState } from "../components/api-ui";
import { ChatMarkdown } from "../components/chat-markdown";
import { Card, Notice, PageHeader } from "../components/ui";
import { request } from "../lib/api";
import { chatApi } from "../lib/bot-chat";
import { useApi } from "../lib/use-api";

interface Task {
  id: number;
  status: "queued" | "running" | "succeeded" | "failed" | "canceled";
  summary: string;
  error: string;
}

/** /cloud-task/:id：一个云任务的结果。「只发链接」的渠道在群里回的就是这个地址，只有发起人能看。 */
export default function CloudTaskPage() {
  const { t } = useTranslation();
  const { id = "" } = useParams();
  const task = useApi(() => request<Task>("GET", `/api/runtime/tasks/${encodeURIComponent(id)}`));
  const files = useApi(() => chatApi.artifacts(id));
  const open = task.data?.status === "queued" || task.data?.status === "running";
  useEffect(() => {
    if (!open) return;
    const timer = setInterval(task.reload, 3000);
    return () => {
      clearInterval(timer);
      files.reload();
    };
  }, [open]);
  const x = task.data;
  return (
    <div className="max-w-3xl">
      <PageHeader title={t("channels.task.title")} />
      {task.error && !x ? <Notice tone="danger">{t("channels.task.notFound")}</Notice> : (
        <LoadState loading={task.loading && !x} error={null} onRetry={task.reload}>
          {x && (
            <Card className="space-y-4 p-5 text-sm" data-cloud-task={x.status}>
              {open && <p role="status" className="text-neutral-500">{t("channels.task.running")}</p>}
              {x.status === "canceled" && <p className="text-neutral-500">{t("channels.task.canceled")}</p>}
              {x.status === "failed" && <Notice tone="danger">{t("channels.task.failed")}{x.error && `：${x.error}`}</Notice>}
              {x.summary && <ChatMarkdown markdown={x.summary} />}
              {!!files.data?.length && (
                <div>
                  <h2 className="mb-1 font-semibold">{t("channels.task.files")}</h2>
                  {files.data.map((f) => <a key={String(f.id)} className="block break-all text-brand-600 underline" href={chatApi.artifactUrl(id, f.id)}>{f.name}</a>)}
                </div>
              )}
            </Card>
          )}
        </LoadState>
      )}
    </div>
  );
}
