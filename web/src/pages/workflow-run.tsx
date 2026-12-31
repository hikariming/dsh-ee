import { useState } from "react";
import { Link, useParams } from "react-router";
import { ArrowLeft } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, PageHeader, backLinkCls } from "../components/ui";
import { RunView } from "../components/workflow/run-view";
import { wfApi, type Workflow } from "../lib/workflow";

/** 一次运行的独立页面，方便发链接、从待办回来查看。 */
export default function WorkflowRunPage() {
  const { t } = useTranslation();
  const id = Number(useParams().id);
  const [wf, setWf] = useState<Workflow | null>(null);
  return (
    <div className="max-w-4xl">
      <Link to={wf ? (wf.can_edit ? `/workflows/${wf.id}` : `/workflows/${wf.id}/use`) : "/workflows"} className={backLinkCls}>
        <ArrowLeft size={14} /> {wf?.name ?? t("pages.workflows")}
      </Link>
      <PageHeader title={t("workflow.runTitle", { id })} />
      <Card className="p-5">
        <RunView
          key={id}
          id={id}
          layout={wf?.layout}
          onDetail={(d) => {
            // 流程可能已经删了，或者不再共享：运行照样能看，只是没有名字
            if (!wf && d.run.workflow_id) wfApi.get(d.run.workflow_id).then(setWf, () => {});
          }}
        />
      </Card>
    </div>
  );
}
