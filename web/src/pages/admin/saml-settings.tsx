import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type SamlConfig, type SamlView } from "../../lib/api";
import { useStore } from "../../lib/store";
import { useAction, useApi } from "../../lib/use-api";
import { ErrorNote, LoadState } from "../../components/api-ui";
import { Button, CopyBox, cx, Field, inputBase, inputCls, ToggleRow } from "../../components/ui";

function configOf(v: SamlView): SamlConfig {
  const { metadataUrl: _m, acsUrl: _a, entityId: _e, idpEntityId: _i, idpSsoUrl: _s, spKeySet: _k, spMetadataXml: _x, ...c } = v;
  return c;
}

/** 系统设置里的企业统一登录（SAML 2.0）。SP 私钥只保存在服务端，不经过页面。 */
export default function SamlSettings() {
  const { t } = useTranslation();
  const { notify } = useStore();
  const { data, error, loading, reload } = useApi(api.saml);
  const [saved, setSaved] = useState<SamlView | null>(null);
  const [form, setForm] = useState<SamlConfig | null>(null);
  const [saveError, setSaveError] = useState<string | null>(null);
  const save = useAction();

  useEffect(() => {
    if (!data) return;
    setSaved(data);
    setForm(configOf(data));
  }, [data]);

  if (!form || !saved) {
    return (
      <LoadState loading={loading} error={error} onRetry={reload}>
        {null}
      </LoadState>
    );
  }

  const set = (patch: Partial<SamlConfig>) => setForm((f) => (f ? { ...f, ...patch } : f));
  const onSave = async () => {
    setSaveError(null);
    const r = await save.run(() => api.saveSaml(form));
    if (!r.ok) return setSaveError(r.error);
    setSaved(r.value);
    setForm(configOf(r.value));
    notify(t("samlAdmin.saved"));
  };

  return (
    <div className="space-y-5">
      <ToggleRow label={t("samlAdmin.enabled")} desc={t("samlAdmin.desc")} checked={form.enabled} onChange={(v) => set({ enabled: v })} />
      <Field label={t("samlAdmin.name")}>
        <input className={inputCls} required value={form.name} onChange={(e) => set({ name: e.target.value })} placeholder="企业统一登录（SAML）" />
      </Field>
      <Field label={t("samlAdmin.idpMetadata")} hint={t("samlAdmin.idpMetadataHint")}>
        <textarea
          className={cx(inputBase, "min-h-40 w-full font-mono text-xs")}
          value={form.idpMetadataXml}
          onChange={(e) => set({ idpMetadataXml: e.target.value })}
          placeholder="<EntityDescriptor ...>"
        />
      </Field>

      <div className="border-t border-neutral-100 pt-4">
        <h3 className="text-sm font-semibold text-neutral-900">{t("samlAdmin.attributes")}</h3>
        <p className="mt-1 text-xs text-neutral-500">{t("samlAdmin.attributesHint")}</p>
        <div className="mt-3 grid gap-4 sm:grid-cols-2">
          <Field label={t("samlAdmin.usernameAttr")} hint={t("samlAdmin.usernameAttrHint")}>
            <input className={inputCls} value={form.usernameAttr} onChange={(e) => set({ usernameAttr: e.target.value })} placeholder="uid" />
          </Field>
          <Field label={t("samlAdmin.displayNameAttr")} hint={t("samlAdmin.displayNameHint")}>
            <input className={inputCls} value={form.displayNameAttr} onChange={(e) => set({ displayNameAttr: e.target.value })} placeholder="displayName" />
          </Field>
          <Field label={t("samlAdmin.emailAttr")}>
            <input className={inputCls} value={form.emailAttr} onChange={(e) => set({ emailAttr: e.target.value })} placeholder="mail" />
          </Field>
          <Field label={t("samlAdmin.departmentAttr")}>
            <input className={inputCls} value={form.departmentAttr} onChange={(e) => set({ departmentAttr: e.target.value })} placeholder="department" />
          </Field>
        </div>
      </div>

      <ToggleRow label={t("samlAdmin.autoCreate")} desc={t("samlAdmin.autoCreateDesc")} checked={form.autoCreate} onChange={(v) => set({ autoCreate: v })} />
      <div className="flex items-center gap-3">
        <Button variant="secondary" disabled={save.busy} onClick={onSave} data-saml-save="">
          {t("samlAdmin.save")}
        </Button>
        {form.enabled && !saved.spKeySet && <span className="text-xs text-amber-700">{t("samlAdmin.noKey")}</span>}
      </div>
      <ErrorNote>{saveError}</ErrorNote>

      <div className="border-t border-neutral-100 pt-5">
        <h3 className="text-sm font-semibold text-neutral-900">{t("samlAdmin.spInfo")}</h3>
        <p className="mt-1 text-xs text-neutral-500">{t("samlAdmin.spInfoDesc")}</p>
        {saved.spKeySet ? (
          <div className="mt-3 space-y-3">
            <CopyBox label={t("samlAdmin.entityId")} text={saved.entityId} />
            <CopyBox label={t("samlAdmin.acsUrl")} text={saved.acsUrl} />
            <CopyBox label={t("samlAdmin.metadataUrl")} text={saved.metadataUrl} />
            <CopyBox label={t("samlAdmin.metadataXml")} text={saved.spMetadataXml} wrap />
          </div>
        ) : (
          <p className="mt-3 text-sm text-neutral-600">{t("samlAdmin.noKey")}</p>
        )}
      </div>

      {(saved.idpEntityId || saved.idpSsoUrl) && (
        <div className="rounded-md border border-neutral-200 p-4">
          <h3 className="text-sm font-semibold text-neutral-900">{t("samlAdmin.idpInfo")}</h3>
          {saved.idpEntityId && (
            <div className="mt-2 text-xs">
              <div className="text-neutral-500">{t("samlAdmin.idpEntityId")}</div>
              <div className="break-all font-mono text-neutral-800">{saved.idpEntityId}</div>
            </div>
          )}
          {saved.idpSsoUrl && (
            <div className="mt-2 text-xs">
              <div className="text-neutral-500">{t("samlAdmin.idpSsoUrl")}</div>
              <div className="break-all font-mono text-neutral-800">{saved.idpSsoUrl}</div>
            </div>
          )}
        </div>
      )}

      <p className="text-xs text-neutral-500">{t("samlAdmin.securityNote")}</p>
    </div>
  );
}
