import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { api, formatTime, type ScimTokenView } from "../../lib/api";
import { useStore } from "../../lib/store";
import { useAction, useApi } from "../../lib/use-api";
import { useConfirm } from "@/lib/confirm";
import { ErrorNote, LoadState } from "../../components/api-ui";
import { Button, CopyBox, inputCls } from "../../components/ui";

export default function ScimSettings() {
  const { t } = useTranslation();
  const { notify } = useStore();
  const confirm = useConfirm();
  const { data: tokens, error, loading, reload } = useApi(api.scimTokens);
  const { busy, run } = useAction();
  const [name, setName] = useState("");
  const [issued, setIssued] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);
  const base = typeof window === "undefined" ? "/scim/v2" : `${window.location.origin}/scim/v2`;

  const create = async (e: FormEvent) => {
    e.preventDefault();
    setFormError(null);
    const r = await run(() => api.createScimToken(name.trim()));
    if (!r.ok) return setFormError(r.error);
    setIssued(r.value.token);
    setName("");
    notify(t("scimAdmin.created"));
    reload();
  };

  const revoke = async (tok: ScimTokenView) => {
    if (!(await confirm({ kind: "revoke", description: t("scimAdmin.revokeConfirm", { name: tok.name }) }))) return;
    const r = await run(() => api.revokeScimToken(tok.id));
    if (!r.ok) return notify(r.error);
    setIssued(null);
    notify(t("scimAdmin.revoked"));
    reload();
  };

  return (
    <div className="space-y-4 text-sm">
      <p className="text-neutral-600">{t("scimAdmin.desc")}</p>
      <p className="rounded-md border border-neutral-200 bg-neutral-50 px-3 py-2 text-xs leading-5 text-neutral-600">{t("scimAdmin.usersOnly")}</p>

      <div>
        <div className="text-[13px] font-medium text-neutral-700">{t("scimAdmin.endpoint")}</div>
        <div className="mt-1.5">
          <CopyBox text={base} wrap />
        </div>
        <p className="mt-1.5 text-xs text-neutral-500">{t("scimAdmin.authHeader")}</p>
      </div>

      {issued && (
        <div className="rounded-lg border border-amber-200 bg-amber-50 p-3 dark:border-amber-400/30 dark:bg-amber-500/10">
          <div className="font-medium text-amber-900 dark:text-amber-200">{t("scimAdmin.created")}</div>
          <p className="mt-1 text-xs leading-5 text-amber-900/80 dark:text-amber-200/80">{t("scimAdmin.tokenOnce")}</p>
          <div className="mt-2">
            <CopyBox text={issued} wrap />
          </div>
        </div>
      )}

      <form onSubmit={create} className="flex flex-wrap items-end gap-3">
        <label className="min-w-56 flex-1">
          <span className="mb-1.5 block text-[13px] font-medium text-neutral-700">{t("scimAdmin.name")}</span>
          <input
            className={inputCls}
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t("scimAdmin.namePlaceholder")}
            maxLength={128}
          />
        </label>
        <Button variant="secondary" type="submit" disabled={busy || !name.trim()}>
          {busy ? t("common.submitting") : t("scimAdmin.create")}
        </Button>
      </form>
      <ErrorNote>{formError}</ErrorNote>

      <div>
        <h3 className="text-sm font-semibold text-neutral-900">{t("scimAdmin.tokens")}</h3>
        <LoadState loading={loading} error={error} onRetry={reload}>
          {!tokens?.length ? (
            <p className="py-3 text-neutral-500">{t("scimAdmin.tokenNone")}</p>
          ) : (
            <ul className="divide-y divide-neutral-100">
              {tokens.map((tok) => (
                <li key={tok.id} className="flex flex-wrap items-center justify-between gap-2 py-3">
                  <div className="min-w-0">
                    <div className="font-medium text-neutral-900">{tok.name}</div>
                    <div className="mt-0.5 text-xs text-neutral-500">
                      {t("scimAdmin.createdAt")}: {formatTime(tok.created_at)} · {t("scimAdmin.lastUsed")}:{" "}
                      {tok.last_used_at ? formatTime(tok.last_used_at) : t("scimAdmin.neverUsed")}
                    </div>
                  </div>
                  <Button type="button" size="sm" variant="secondary" disabled={busy} onClick={() => void revoke(tok)}>
                    {t("scimAdmin.revoke")}
                  </Button>
                </li>
              ))}
            </ul>
          )}
        </LoadState>
      </div>
    </div>
  );
}
