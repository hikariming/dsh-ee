import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { Link, useNavigate } from "react-router";
import { api } from "../lib/api";
import { useAuth } from "../lib/auth";
import { useAction, useApi } from "../lib/use-api";
import { ErrorNote } from "../components/api-ui";
import { Button, Card, Field, inputCls, PageHeader, PasswordInput } from "../components/ui";
import { LangSwitch } from "../components/lang-switch";
import { ThemeToggle } from "../components/theme-toggle";
import { useTranslation } from "react-i18next";
import { useLabels } from "../lib/labels";
import { PageLink, useMenus } from "../lib/menus";
import { useStore } from "../lib/store";
import { useConfirm } from "../lib/confirm";
import type { PageKey } from "../lib/page-meta";
import { LANGUAGE_OPTIONS, isLanguageCode, setUiLanguage, type LanguageCode } from "../lib/languages";

/** 不在侧边栏里的接入页与开发页：员工侧栏只放每天用的页面，这些从账号页打开。 */
function Shortcuts() {
  const { t } = useTranslation();
  const { hasPage } = useMenus();
  const { settings } = useStore();
  const linkCls = "rounded-md border border-neutral-200 px-2.5 py-1 text-sm text-neutral-700 transition-colors hover:border-neutral-300 hover:bg-neutral-50 hover:text-neutral-900 dark:border-white/10";
  const pages = (keys: PageKey[]) => keys.filter((k) => hasPage(k) && (k !== "dsh-download" || settings.distribution.enabled));
  const connect = pages(["setup", "dsh-download", "my-keys"]);
  const develop = pages(["dev-docs", "dev-examples"]);
  const row = (label: string, keys: PageKey[], first?: ReactNode) => (
    <div className="flex flex-wrap items-center gap-2">
      <span className="w-14 shrink-0 text-sm text-neutral-600">{label}</span>
      {first}
      {keys.map((k) => (
        <PageLink key={k} page={k} className={linkCls}>
          {t(`pages.${k}`)}
        </PageLink>
      ))}
    </div>
  );
  return (
    <Card className="mt-4 p-5" data-account-shortcuts="">
      <h2 className="text-neutral-900 text-[15px] leading-6 font-semibold">{t("account.shortcuts.title")}</h2>
      <p className="mt-1 text-sm text-neutral-600">{t("account.shortcuts.hint")}</p>
      <div className="mt-4 space-y-3">
        {row(t("account.shortcuts.connect"), connect, <Link to="/get-started" className={linkCls}>{t("account.shortcuts.getStarted")}</Link>)}
        {develop.length > 0 && row(t("account.shortcuts.develop"), develop)}
      </div>
    </Card>
  );
}

function DingTalkConnection({ data }: { data: Awaited<ReturnType<typeof api.dingTalkChatStatus>> | null }) {
  const { t } = useTranslation();
  if (!data?.available) return null;
  return (
    <Card className="mt-4 p-5" data-dingtalk-connection="">
      <h2 className="text-[15px] font-semibold leading-6 text-neutral-900">{t("oidcAdmin.dingTalkConnection")}</h2>
      <p className="mt-1 text-sm text-neutral-600">
        {t(data.bound ? "oidcAdmin.dingTalkBound" : "oidcAdmin.dingTalkUnbound")}
      </p>
      <p className="mt-1 text-sm text-neutral-600">
        {t(!data.enabled ? "oidcAdmin.dingTalkDisabled" : data.online ? "oidcAdmin.dingTalkOnline" : "oidcAdmin.dingTalkOffline")}
      </p>
    </Card>
  );
}

/** 飞书 / 钉钉身份绑定：两个登录入口都开着时，员工可以把另一个身份绑到当前账号上，之后用哪边登录都是这个账号。 */
function IdentityBindings({ onUnlinkSuccess }: { onUnlinkSuccess: (provider: string) => void }) {
  const { t, i18n } = useTranslation();
  const { notify } = useStore();
  const { data, reload } = useApi(api.myIdentities);
  const unlink = useAction();
  const confirm = useConfirm();
  // 绑定流程从飞书 / 钉钉回来时，结果带在地址上
  const params = new URLSearchParams(window.location.search);
  const errorKey = `apiErrors.${params.get("identity_error_code")}`;
  const failed = i18n.exists(errorKey) ? t(errorKey as never) : params.get("identity_error");
  const bound = params.get("identity_bound");
  if (!data || data.identities.length === 0) return null;
  const onUnlink = async (provider: string, name: string) => {
    if (!(await confirm({ kind: "unbind", description: t("oidcAdmin.identity.unlinkConfirm", { name }) }))) return;
    const r = await unlink.run(() => api.unlinkIdentity(provider));
    if (!r.ok) return notify(r.error);
    notify(t("oidcAdmin.identity.unlinked", { name }));
    reload();
    onUnlinkSuccess(provider);
  };
  return (
    <Card className="mt-4 p-5" data-identity-bindings="">
      <h2 className="text-[15px] font-semibold leading-6 text-neutral-900">{t("oidcAdmin.identity.title")}</h2>
      <p className="mt-1 text-sm text-neutral-600">{t("oidcAdmin.identity.desc")}</p>
      {bound && <p className="mt-2 text-sm text-emerald-700" data-identity-bound="">{t("oidcAdmin.identity.boundNow")}</p>}
      <ErrorNote>{failed}</ErrorNote>
      <div className="mt-3 space-y-2">
        {data.identities.map((it) => (
          <div key={it.provider} className="flex flex-wrap items-center gap-3 text-sm" data-identity={it.provider}>
            <span className="w-20 shrink-0 font-medium text-neutral-900">{it.name}</span>
            <span className="min-w-0 flex-1 text-neutral-600">{t(it.bound ? `oidcAdmin.identity.via.${it.via ?? "explicit"}` : "oidcAdmin.identity.unbound")}</span>
            {it.canBind && (
              <a href={`/api/auth/oidc/start?provider=${it.provider}&bind=1`} className="rounded-md border border-neutral-200 px-2.5 py-1 text-sm text-neutral-700 transition-colors hover:border-neutral-300 hover:bg-neutral-50 hover:text-neutral-900 dark:border-white/10">
                {t("oidcAdmin.identity.bind", { name: it.name })}
              </a>
            )}
            {it.canUnlink && (
              <Button size="sm" variant="secondary" disabled={unlink.busy} onClick={() => void onUnlink(it.provider, it.name)}>
                {t("oidcAdmin.identity.unlink")}
              </Button>
            )}
          </div>
        ))}
      </div>
    </Card>
  );
}

function MFASettings() {
  const { t } = useTranslation();
  const { user, refresh } = useAuth();
  const { busy, run } = useAction();
  const [mode, setMode] = useState<"idle" | "setup" | "disable" | "recovery">("idle");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [setup, setSetup] = useState<{ secret: string; qr_png: string } | null>(null);
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const enabled = !!user?.mfa_enabled;

  if (!user) return null;
  if (user.auth_source === "oidc") {
    return (
      <Card className="mt-4 p-5">
        <h2 className="text-neutral-900 text-[15px] leading-6 font-semibold">{t("account.mfaTitle")}</h2>
        <p className="mt-2 text-sm text-neutral-600">{t("account.mfaOidcManaged")}</p>
      </Card>
    );
  }

  const reset = () => {
    setMode("idle");
    setSetup(null);
    setPassword("");
    setCode("");
    setRecoveryCodes(null);
    setError(null);
  };

  const start = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setNotice(null);
    const r = await run(() => api.setupMfa(password));
    if (!r.ok) return setError(r.error);
    setSetup(r.value);
    setPassword("");
  };

  const enable = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    const r = await run(() => api.enableMfa(code));
    if (!r.ok) return setError(r.error);
    await refresh();
    reset();
    setNotice(t("account.mfaEnabledMsg"));
  };

  const disable = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setNotice(null);
    const r = await run(() => api.disableMfa(password, code));
    if (!r.ok) return setError(r.error);
    await refresh();
    reset();
    setNotice(t("account.mfaDisabledMsg"));
  };

  const generateRecovery = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setNotice(null);
    const r = await run(() => api.generateMfaRecoveryCodes(password));
    if (!r.ok) return setError(r.error);
    setRecoveryCodes(r.value.codes);
    setMode("idle");
    setPassword("");
    await refresh();
  };

  return (
    <Card className="mt-4 p-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-neutral-900 text-[15px] leading-6 font-semibold">{t("account.mfaTitle")}</h2>
          <p className="mt-2 text-sm text-neutral-600">{t("account.mfaDesc")}</p>
        </div>
        <span className={`rounded px-2 py-0.5 text-xs font-medium ${enabled ? "bg-emerald-50 text-emerald-700" : "bg-neutral-100 text-neutral-600"}`}>
          {enabled ? t("account.mfaEnabled") : t("account.mfaNotEnabled")}
        </span>
      </div>
      {notice && <p className="mt-3 text-sm text-emerald-700">{notice}</p>}
      {error && <div className="mt-3"><ErrorNote>{error}</ErrorNote></div>}

      {mode === "idle" && (
        <div className="mt-4">
          <Button
            type="button"
            variant={enabled ? "secondary" : "primary"}
            size="sm"
            onClick={() => {
              setMode(enabled ? "disable" : "setup");
              setError(null);
              setNotice(null);
              setRecoveryCodes(null);
            }}
          >
            {enabled ? t("account.mfaDisable") : t("account.mfaEnable")}
          </Button>
        </div>
      )}

      {mode === "setup" && !setup && (
        <form onSubmit={start} className="mt-4 space-y-4">
          <p className="text-sm text-neutral-600">{t("account.mfaSetupHint")}</p>
          <Field label={t("account.currentPassword")}>
            <PasswordInput label={t("account.currentPassword")} className={inputCls} autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
          <div className="flex flex-wrap gap-2">
            <Button type="submit" size="sm" disabled={busy || !password}>{busy ? t("common.submitting") : t("account.mfaStart")}</Button>
            <Button type="button" size="sm" variant="secondary" onClick={reset}>{t("common.cancel")}</Button>
          </div>
        </form>
      )}

      {mode === "setup" && setup && (
        <form onSubmit={enable} className="mt-4 space-y-4">
          <p className="text-sm text-neutral-600">{t("account.mfaScan")}</p>
          <div className="flex flex-wrap items-start gap-4">
            <img src={setup.qr_png} alt={t("account.mfaQrAlt")} className="h-44 w-44 rounded-md border border-neutral-200 bg-white p-2" />
            <div className="min-w-0 flex-1">
              <div className="text-xs font-medium text-neutral-500">{t("account.mfaManual")}</div>
              <code className="mt-1 block break-all rounded-md bg-neutral-50 px-3 py-2 font-mono text-xs text-neutral-800">{setup.secret}</code>
            </div>
          </div>
          <Field label={t("login.mfaCode")}>
            <input
              className={inputCls}
              inputMode="numeric"
              autoComplete="one-time-code"
              required
              maxLength={6}
              pattern="[0-9]*"
              value={code}
              onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
            />
          </Field>
          <div className="flex flex-wrap gap-2">
            <Button type="submit" size="sm" disabled={busy || code.length !== 6}>{busy ? t("common.submitting") : t("account.mfaConfirmEnable")}</Button>
            <Button type="button" size="sm" variant="secondary" onClick={reset}>{t("common.cancel")}</Button>
          </div>
        </form>
      )}

      {mode === "disable" && (
        <form onSubmit={disable} className="mt-4 space-y-4">
          <p className="text-sm text-neutral-600">{t("account.mfaDisableHint")}</p>
          <Field label={t("account.currentPassword")}>
            <PasswordInput label={t("account.currentPassword")} className={inputCls} autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
          <Field label={t("login.mfaCode")}>
            <input
              className={inputCls}
              inputMode="numeric"
              autoComplete="one-time-code"
              required
              maxLength={6}
              pattern="[0-9]*"
              value={code}
              onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
            />
          </Field>
          <div className="flex flex-wrap gap-2">
            <Button type="submit" size="sm" variant="secondary" disabled={busy || !password || code.length !== 6}>{busy ? t("common.submitting") : t("account.mfaConfirmDisable")}</Button>
            <Button type="button" size="sm" variant="secondary" onClick={reset}>{t("common.cancel")}</Button>
          </div>
        </form>
      )}

      {enabled && mode !== "disable" && (
        <div className="mt-4 border-t border-neutral-200 pt-4 dark:border-white/10" data-mfa-recovery="">
          <h3 className="text-sm font-semibold text-neutral-900">{t("account.mfaRecoveryTitle")}</h3>
          <p className="mt-1 text-sm text-neutral-600">{t("account.mfaRecoveryDesc")}</p>
          <p className="mt-1 text-sm text-neutral-600">
            {(user.mfa_recovery_codes_remaining ?? 0) > 0
              ? t("account.mfaRecoveryRemaining", { count: user.mfa_recovery_codes_remaining })
              : t("account.mfaRecoveryNone")}
          </p>

          {recoveryCodes ? (
            <div className="mt-3 rounded-md border border-amber-200 bg-amber-50 p-3">
              <p className="text-sm font-medium text-amber-900">{t("account.mfaRecoveryShowOnce")}</p>
              <div className="mt-2 grid grid-cols-1 gap-1 font-mono text-sm text-neutral-900 sm:grid-cols-2">
                {recoveryCodes.map((c) => (
                  <code key={c}>{c}</code>
                ))}
              </div>
              <Button type="button" size="sm" variant="secondary" className="mt-3" onClick={() => setRecoveryCodes(null)}>
                {t("account.mfaRecoverySaved")}
              </Button>
            </div>
          ) : mode === "recovery" ? (
            <form onSubmit={generateRecovery} className="mt-3 space-y-3">
              <p className="text-sm text-neutral-600">{t("account.mfaRecoveryHint")}</p>
              <Field label={t("account.currentPassword")}>
                <PasswordInput label={t("account.currentPassword")} className={inputCls} autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
              </Field>
              <div className="flex flex-wrap gap-2">
                <Button type="submit" size="sm" disabled={busy || !password}>
                  {busy ? t("common.submitting") : t((user.mfa_recovery_codes_remaining ?? 0) > 0 ? "account.mfaRecoveryRegenerate" : "account.mfaRecoveryGenerate")}
                </Button>
                <Button type="button" size="sm" variant="secondary" onClick={reset}>{t("common.cancel")}</Button>
              </div>
            </form>
          ) : (
            <Button
              type="button"
              size="sm"
              variant="secondary"
              className="mt-3"
              onClick={() => {
                setMode("recovery");
                setPassword("");
                setError(null);
                setNotice(null);
              }}
            >
              {t((user.mfa_recovery_codes_remaining ?? 0) > 0 ? "account.mfaRecoveryRegenerate" : "account.mfaRecoveryGenerate")}
            </Button>
          )}
        </div>
      )}
    </Card>
  );
}

export default function Account() {
  const { t } = useTranslation();
  const L = useLabels();
  const { user, logout, clear } = useAuth();
  const navigate = useNavigate();
  const { busy, run } = useAction();
  const { data: dingTalkStatus, reload: reloadDingTalkStatus } = useApi(api.dingTalkChatStatus);
  const [oldPw, setOldPw] = useState("");
  const [newPw, setNewPw] = useState("");
  const [confirmPw, setConfirmPw] = useState("");
  const [error, setError] = useState<string | null>(null);
  // 空 = 跟随组织默认语言；有值 = 个人的规范语言短码。
  const [languagePref, setLanguagePref] = useState<"follow" | LanguageCode>(
    user && isLanguageCode(user.language) ? user.language : "follow",
  );
  const [orgLanguage, setOrgLanguage] = useState<LanguageCode>("zh");
  useEffect(() => {
    let alive = true;
    api
      .settings()
      .then((s) => {
        if (alive && isLanguageCode(s.defaultLanguage)) setOrgLanguage(s.defaultLanguage);
      })
      .catch(() => {
        // 组织默认语言读不到不影响个人选择：切换语言仍会尽量保存。
      });
    return () => {
      alive = false;
    };
  }, []);
  useEffect(() => {
    setLanguagePref(user && isLanguageCode(user.language) ? user.language : "follow");
  }, [user?.language]);

  if (!user) return null;

  // 界面立即切换；保存服务端是尽力而为，失败不阻塞切换（下次登录可能回到旧偏好）。
  const changeLanguage = async (value: string) => {
    if (value === "follow") {
      setLanguagePref("follow");
      setUiLanguage(orgLanguage);
    } else if (isLanguageCode(value)) {
      setLanguagePref(value);
      setUiLanguage(value);
    } else {
      return;
    }
    try {
      await api.updatePreferences({ language: value === "follow" ? "" : value });
    } catch {
      // 忽略：语言偏好属于界面设置，不应因为网络失败打断用户。
    }
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    if (newPw !== confirmPw) return setError(t("account.mismatch"));
    const r = await run(() => api.changePassword(oldPw, newPw));
    if (!r.ok) return setError(r.error);
    // 服务端已让所有会话失效，回登录页用新密码登录
    clear();
    navigate("/login?next=%2Faccount", { replace: true });
  };

  return (
    <div className="max-w-2xl">
      <PageHeader
        title={t("account.title")}
        actions={
          <Button
            variant="secondary"
            size="sm"
            onClick={() => void logout()}
          >
            {t("account.logout")}
          </Button>
        }
      />
      <Card className="mt-4 p-5">
        <h2 className="text-neutral-900 text-[15px] leading-6 font-semibold">{t("account.language")}</h2>
        <p className="mt-1 text-sm text-neutral-600">{t("account.languageHint")}</p>
        <div className="mt-4">
          <Field label={t("account.language")}>
            <select className={inputCls} value={languagePref} onChange={(e) => void changeLanguage(e.target.value)}>
              <option value="follow">{t("account.followOrg")}</option>
              {LANGUAGE_OPTIONS.map((l) => (
                <option key={l.code} value={l.code}>
                  {l.label}
                </option>
              ))}
            </select>
          </Field>
        </div>
      </Card>

      <Card className="p-5">
        <dl className="grid grid-cols-[6rem_1fr] gap-y-2 text-sm">
          <dt className="text-neutral-600">{t("account.username")}</dt>
          <dd className="text-neutral-900">{user.username}</dd>
          <dt className="text-neutral-600">{t("account.displayName")}</dt>
          <dd className="text-neutral-900">{user.display_name || "—"}</dd>
          <dt className="text-neutral-600">{t("account.department")}</dt>
          <dd className="text-neutral-900">{user.department || "—"}</dd>
          {user.email && (
            <>
              <dt className="text-neutral-600">{t("account.email")}</dt>
              <dd className="text-neutral-900">{user.email}</dd>
            </>
          )}
          <dt className="text-neutral-600">{t("account.source")}</dt>
          <dd className="text-neutral-900">
            {user.auth_source === "ldap" ? t("account.sourceLdap") : user.auth_source === "oidc" ? t("ssoLogin.sourceOidc") : user.auth_source === "saml" ? t("ssoLogin.sourceSaml") : t("account.sourceLocal")}
          </dd>
          <dt className="text-neutral-600">{t("account.roles")}</dt>
          <dd className="text-neutral-900">{(user.roles ?? []).map((r) => L.role(r)).join(", ") || t("shell.noRoles")}</dd>
        </dl>
      </Card>

      <Card className="mt-4 p-5">
        <h2 className="text-neutral-900 text-[15px] leading-6 font-semibold">{t("account.preferences")}</h2>
        <p className="mt-2 text-sm text-neutral-600">{t("account.preferencesHint")}</p>
        <div className="mt-4 flex flex-wrap items-center gap-x-8 gap-y-3">
          <div className="flex items-center gap-2">
            <span className="text-sm text-neutral-600">{t("account.language")}</span>
            <LangSwitch />
          </div>
          <div className="flex items-center gap-2">
            <span className="text-sm text-neutral-600">{t("account.theme")}</span>
            <ThemeToggle />
          </div>
        </div>
      </Card>

      <IdentityBindings onUnlinkSuccess={(provider) => {
        if (provider === "dingtalk") reloadDingTalkStatus();
      }} />
      <DingTalkConnection data={dingTalkStatus} />
      <Shortcuts />

      {user.auth_source !== "local" ? (
        <Card className="mt-4 p-5">
          <h2 className="text-neutral-900 text-[15px] leading-6 font-semibold">{t("account.changePassword")}</h2>
          <p className="mt-2 text-sm text-neutral-600">
            {user.auth_source === "oidc" ? t("ssoLogin.oidcManaged") : user.auth_source === "saml" ? t("ssoLogin.samlManaged") : t("account.ldapManaged")}
          </p>
        </Card>
      ) : (
        <Card className="mt-4 p-5">
          <form onSubmit={submit} className="space-y-4">
            <h2 className="text-neutral-900 text-[15px] leading-6 font-semibold">{t("account.changePassword")}</h2>
            <Field label={t("account.currentPassword")}>
              <PasswordInput label={t("account.currentPassword")} className={inputCls} autoComplete="current-password" required value={oldPw} onChange={(e) => setOldPw(e.target.value)} />
            </Field>
            <Field label={t("account.newPassword")} hint={t("account.newPasswordHint")}>
              <PasswordInput label={t("account.newPassword")} className={inputCls} autoComplete="new-password" required value={newPw} onChange={(e) => setNewPw(e.target.value)} />
            </Field>
            <Field label={t("account.confirmPassword")}>
              <PasswordInput label={t("account.confirmPassword")} className={inputCls} autoComplete="new-password" required value={confirmPw} onChange={(e) => setConfirmPw(e.target.value)} />
            </Field>
            <ErrorNote>{error}</ErrorNote>
            <Button type="submit" disabled={busy || !oldPw || !newPw}>
              {busy ? t("common.submitting") : t("account.changePassword")}
            </Button>
          </form>
        </Card>
      )}
      <MFASettings />
    </div>
  );
}
