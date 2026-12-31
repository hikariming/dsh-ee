import { useState, type ReactNode } from "react";
import { Link, useNavigate, useSearchParams } from "react-router";
import { FileInput, Plus, Workflow as WorkflowIcon } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/shadcn/dialog";
import { ErrorNote, LoadState } from "../components/api-ui";
import { Badge, Button, Card, Empty, Field, Notice, PageHeader, Segmented, buttonCls, inputCls } from "../components/ui";
import { ImportDialog } from "../components/workflow/import-dialog";
import { Changes } from "../components/workflow/panels";
import { OfferCard, WorkflowAdmin } from "../components/workflow/governance";
import { JsonBlock, PromptForm } from "../components/workflow/run-view";
import { useAuth } from "../lib/auth";
import { useConfirm } from "../lib/confirm";
import { formatDateTime } from "../lib/format";
import { scopeSummary } from "../lib/hub";
import { useScopeOptions } from "../components/scope-dialog";
import { useStore } from "../lib/store";
import { useAction, useApi } from "../lib/use-api";
import { diffSpecs, wfApi, type Spec, type Workflow } from "../lib/workflow";

function CreateDialog({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [name, setName] = useState("");
  const [mode, setMode] = useState<"workflow" | "chat">("workflow");
  const [error, setError] = useState<string | null>(null);
  const { busy, run } = useAction();
  return (
    <Dialog open onOpenChange={(v) => !v && onClose()}>
      <DialogContent aria-describedby={undefined}>
        <DialogHeader>
          <DialogTitle>{t("workflow.create")}</DialogTitle>
        </DialogHeader>
        <form
          className="space-y-4"
          onSubmit={async (e) => {
            e.preventDefault();
            const chat = {
              version: 1,
              nodes: [
                { id: "start", type: "start" },
                { id: "answer", type: "answer", config: { text: "" } },
                { id: "end", type: "end", config: { outputs: {} } },
              ],
              edges: [
                { from: "start", to: "answer" },
                { from: "answer", to: "end" },
              ],
            };
            const r = await run(() => wfApi.create({ name, description: "", mode, ...(mode === "chat" ? { draft: chat } : {}) }));
            if (r.ok) navigate(`/workflows/${r.value.id}`);
            else setError(r.error);
          }}
        >
          <Field label={t("workflow.name")}>
            <input autoFocus value={name} onChange={(e) => setName(e.target.value)} className={inputCls} />
          </Field>
          <div className="space-y-2">
            <Segmented value={mode} onChange={setMode} options={[{ value: "workflow", label: t("workflow.modeFlow") }, { value: "chat", label: t("workflow.modeChat") }]} />
            <p className="text-xs text-neutral-500">{t(mode === "chat" ? "workflow.modeChatHint" : "workflow.modeFlowHint")}</p>
          </div>
          {error && <ErrorNote>{error}</ErrorNote>}
          <DialogFooter>
            <Button type="button" variant="secondary" onClick={onClose}>
              {t("common.cancel")}
            </Button>
            <Button type="submit" disabled={busy || !name.trim()}>
              {t("workflow.create")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function Row({ w, onDeleted }: { w: Workflow; onDeleted: () => void }) {
  const { t } = useTranslation();
  const confirm = useConfirm();
  const { notify } = useStore();
  const { busy, run } = useAction();
  return (
    <li className="flex flex-wrap items-center gap-x-4 gap-y-3 border-t border-neutral-100 px-5 py-4 first:border-t-0">
      <div className="min-w-0 flex-1 basis-52">
        <div className="flex flex-wrap items-center gap-2">
          <Link to={w.can_edit ? `/workflows/${w.id}` : `/workflows/${w.id}/use`} className="font-medium text-neutral-900 hover:text-brand-600">
            {w.name}
          </Link>
          <Badge>{t(w.mode === "chat" ? "workflow.modeChat" : "workflow.modeFlow")}</Badge>
          {w.can_edit && (w.published_version > 0 ? <Badge tone="green">v{w.published_version}</Badge> : <Badge>{t("workflow.draft")}</Badge>)}
          {w.can_edit && !w.is_owner && <Badge>{t("workflow.collaborating")}</Badge>}
          {w.suspended && <Badge tone="red">{t("workflow.suspended")}</Badge>}
          {w.can_edit && w.shared_version > 0 && <Badge>{t("workflow.shared")}</Badge>}
          {!!w.pending_version && <Badge tone="amber">{t("workflow.pending")}</Badge>}
        </div>
        <div className="mt-0.5 truncate text-[13px] text-neutral-600">{w.description || (w.is_owner ? t("workflow.updated", { time: formatDateTime(w.updated_at) }) : t("workflow.by", { name: w.owner_name }))}</div>
      </div>
      <div className="flex shrink-0 items-center gap-2">
        {w.run_version > 0 && !w.suspended && (
          <Link to={`/workflows/${w.id}/use`} className={buttonCls("secondary", "sm")}>
            {t(w.mode === "chat" ? "workflow.openChat" : "workflow.run")}
          </Link>
        )}
        {w.can_edit && (
          <>
            <Link to={`/workflows/${w.id}`} className={buttonCls("secondary", "sm")}>
              {t("workflow.edit")}
            </Link>
            {w.is_owner && <Button
              size="sm"
              variant="danger"
              disabled={busy}
              onClick={async () => {
                if (!(await confirm({ kind: "delete", description: t("workflow.deleteHint", { name: w.name }) }))) return;
                const r = await run(() => wfApi.remove(w.id));
                if (!r.ok) notify(r.error);
                onDeleted();
              }}
            >
              {t("workflow.delete")}
            </Button>}
          </>
        )}
      </div>
    </li>
  );
}

function Tasks() {
  const { t } = useTranslation();
  const { notify } = useStore();
  const tasks = useApi(wfApi.tasks);
  const { busy, run } = useAction();
  return (
    <LoadState loading={tasks.loading && !tasks.data} error={tasks.data ? null : tasks.error} onRetry={tasks.reload}>
      {tasks.data?.length === 0 && (
        <Card>
          <Empty>{t("workflow.noTasks")}</Empty>
        </Card>
      )}
      <div className="space-y-4">
        {(tasks.data ?? []).map((x) => (
          <Card key={`${x.run_id}/${x.node_id}`} className="p-5" data-task={x.node_id}>
            <div className="mb-3 text-xs text-neutral-500">
              {t("workflow.taskFrom", { workflow: x.workflow_name || `#${x.run_id}`, name: x.requester })}
              {x.started_at && ` · ${formatDateTime(x.started_at)}`}
              {x.until && ` · ${t("workflow.until_", { time: formatDateTime(x.until) })}`}
            </div>
            <PromptForm
              prompt={x.prompt}
              busy={busy}
              onRespond={async (action, values) => {
                const r = await run(() => wfApi.respond(x.run_id, x.node_id, action, values));
                notify(r.ok ? t("workflow.handled") : r.error);
                tasks.reload();
              }}
            />
          </Card>
        ))}
      </div>
    </LoadState>
  );
}

/** 共享和公开网页的审批卡片：看清改了什么，再决定。 */
function ReviewCard({ name, owner, detail, hint, current, spec, decide: act, onDone, ...rest }: { name: string; owner: string; detail: ReactNode; hint: string; current?: Spec; spec: Spec; decide: (approve: boolean, note: string) => Promise<void>; onDone: () => void; "data-share"?: number; "data-site"?: number }) {
  const { t } = useTranslation();
  const { notify } = useStore();
  const [note, setNote] = useState("");
  const { busy, run } = useAction();
  const decide = async (approve: boolean) => {
    const r = await run(() => act(approve, note));
    notify(r.ok ? t(approve ? "workflow.approved" : "workflow.rejected") : r.error);
    onDone();
  };
  return (
    <Card className="space-y-4 p-5" {...rest}>
      <div>
        <div className="font-medium">{name}</div>
        <div className="mt-1 text-[13px] text-neutral-600">
          {t("workflow.by", { name: owner })} · {detail}
        </div>
      </div>
      <Notice tone="warn">{hint}</Notice>
      <div>
        <div className="mb-1.5 text-xs text-neutral-500">{t(current ? "workflow.changesFrom" : "workflow.allNodes")}</div>
        <Changes list={diffSpecs(current, spec)} />
      </div>
      <details>
        <summary className="cursor-pointer text-[13px] font-medium">{t("workflow.fullSpec")}</summary>
        <div className="mt-2">
          <JsonBlock label="JSON" value={spec} />
        </div>
      </details>
      <input aria-label={t("workflow.reviewNote")} placeholder={t("workflow.reviewNote")} value={note} onChange={(e) => setNote(e.target.value)} className={inputCls} />
      <div className="flex gap-2">
        <Button size="sm" variant="secondary" disabled={busy} onClick={() => void decide(true)}>
          {t("workflow.approve")}
        </Button>
        <Button size="sm" variant="danger" disabled={busy} onClick={() => void decide(false)}>
          {t("workflow.reject")}
        </Button>
      </div>
    </Card>
  );
}

function Shares() {
  const { t } = useTranslation();
  const opts = useScopeOptions();
  const shares = useApi(wfApi.shares);
  const sites = useApi(wfApi.sites);
  const error = shares.error ?? sites.error;
  return (
    <LoadState loading={!(shares.data && sites.data) && !error} error={shares.data && sites.data ? null : error} onRetry={() => (shares.reload(), sites.reload())}>
      {shares.data?.length === 0 && sites.data?.length === 0 && (
        <Card>
          <Empty>{t("workflow.noShares")}</Empty>
        </Card>
      )}
      <div className="space-y-4">
        {(shares.data ?? []).map((s) => (
          <ReviewCard
            key={s.id}
            data-share={s.id}
            name={s.name}
            owner={s.owner_name}
            detail={`v${s.pending_version} · ${s.pending_scope ? scopeSummary(t, s.pending_scope, opts.roleName) : ""}`}
            hint={t("workflow.approveHint")}
            current={s.current}
            spec={s.spec}
            decide={(ok, note) => wfApi.resolveShare(s, ok, note)}
            onDone={shares.reload}
          />
        ))}
        {(sites.data ?? []).map((s) => (
          <ReviewCard
            key={`site${s.workflow_id}`}
            data-site={s.workflow_id}
            name={`${s.name} · ${t("workflow.panel.site")}`}
            owner={s.owner_name}
            detail={`v${s.pending_version} · ${s.pending_access === "scope" ? scopeSummary(t, s.pending_scope, opts.roleName) : t(`workflow.access_.${s.pending_access}`)} · ${t("workflow.siteDetail", { limit: s.pending_limit, origins: s.pending_origins?.join("、") || t("workflow.siteNoEmbed") })}`}
            hint={t(s.pending_access === "public" ? "workflow.approveSiteHint" : "workflow.approveSiteStaffHint")}
            current={s.current}
            spec={s.spec}
            decide={(ok, note) => wfApi.resolveSite(s, ok, note)}
            onDone={sites.reload}
          />
        ))}
      </div>
    </LoadState>
  );
}

/** 「造 → 工作流」：自己做的和别人共享的流程、等我处理的事、共享审批。 */
export default function Workflows() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const tab = params.get("tab") ?? "list";
  const list = useApi(wfApi.list);
  // 还没接手、自己又用不了的只显示在上面的卡片里
  const mine = list.data?.workflows.filter((w) => w.can_edit || w.run_version > 0);
  const [dialog, setDialog] = useState<"create" | "import" | null>(null);
  return (
    <div>
      <PageHeader
        title={t("pages.workflows")}
        desc={t("pageDesc.workflows")}
        actions={
          <>
            <Button variant="secondary" disabled={!list.data?.can_create} onClick={() => setDialog("import")}>
              <FileInput size={15} /> {t("workflow.importDify")}
            </Button>
            <Button disabled={!list.data?.can_create} onClick={() => setDialog("create")}>
              <Plus size={15} /> {t("workflow.create")}
            </Button>
          </>
        }
      />
      <div className="mb-4">
        <Segmented
          value={tab}
          onChange={(v) => setParams(v === "list" ? {} : { tab: v })}
          options={[
            { value: "list", label: t("workflow.tabList") },
            { value: "tasks", label: t("workflow.tabTasks") },
            ...(can("plugins.manage") ? [{ value: "shares", label: t("workflow.tabShares") }, { value: "manage", label: t("workflow.tabManage") }] : []),
          ]}
        />
      </div>
      {tab === "tasks" ? (
        <Tasks />
      ) : tab === "shares" ? (
        <Shares />
      ) : tab === "manage" ? (
        <WorkflowAdmin />
      ) : (
        <LoadState loading={list.loading && !list.data} error={list.data ? null : list.error} onRetry={list.reload}>
          {list.data && !list.data.can_create && (
            <div className="mb-4">
              <Notice>{t("workflow.cannotCreate")}</Notice>
            </div>
          )}
          {(list.data?.workflows ?? []).filter((w) => w.offered).map((w) => (
            <OfferCard key={w.id} id={w.id} onDone={list.reload} />
          ))}
          <Card>
            {mine?.length === 0 ? (
              <Empty icon={WorkflowIcon}>{t("workflow.empty")}</Empty>
            ) : (
              <ul>
                {(mine ?? []).map((w) => (
                  <Row key={w.id} w={w} onDeleted={list.reload} />
                ))}
              </ul>
            )}
          </Card>
        </LoadState>
      )}
      {dialog === "create" && <CreateDialog onClose={() => setDialog(null)} />}
      {dialog === "import" && <ImportDialog onClose={() => setDialog(null)} onDone={(w, report) => navigate(`/workflows/${w.id}`, { state: { report } })} />}
    </div>
  );
}
