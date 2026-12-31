import { useEffect, useState, type FormEvent } from "react";
import { Link, Navigate, useNavigate, useSearchParams } from "react-router";
import { WhaleMark } from "../components/whale-mark";
import { useAuth } from "../lib/auth";
import { api } from "../lib/api";
import { useApi } from "../lib/use-api";
import { Button, buttonCls, cx, inputCls, Notice, PasswordInput, Spinner } from "../components/ui";
import { ErrorNote } from "../components/api-ui";
import { LangSwitch } from "../components/lang-switch";
import { ThemeToggle } from "../components/theme-toggle";
import { DemoResetCountdown } from "../components/demo-reset";
import { DemoConnectDsh, DemoPersonas } from "../components/demo-site";
import type { DemoPersona } from "../lib/api";
import { useTranslation } from "react-i18next";
import InitAdmin from "./init-admin";

/** 只允许站内相对路径，防止 next 参数被拿来做开放重定向。 */
function safeNext(raw: string | null) {
  return raw && raw.startsWith("/") && !raw.startsWith("//") ? raw : "/go";
}

export default function Login() {
  const { t } = useTranslation();
  const { user, loading, error: bootError, login, loginMfa, logout, refresh } = useAuth();
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const next = safeNext(params.get("next"));
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [mfaToken, setMfaToken] = useState("");
  const [otp, setOtp] = useState("");
  const [busy, setBusy] = useState(false);
  const [signingOut, setSigningOut] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // 演示站：点了哪张场景卡片、登录后去哪
  const [picking, setPicking] = useState<string | null>(null);
  const [pickError, setPickError] = useState<string | null>(null);
  const [demoScenario, setDemoScenario] = useState("xinghe");
  const [dest, setDest] = useState<string | null>(null);
  const methods = useApi(api.authMethods);
  const ldap = !!methods.data?.ldap;
  const sso = methods.data?.oidc ?? null;
  // 飞书和钉钉同时开着时的第二个登录入口
  const sso2 = methods.data?.oidc_secondary ?? null;
  const saml = methods.data?.saml ?? null;
  const demo = methods.data?.demo ?? null;
  // 企业统一登录失败时，回调把原因放在 oidc_error 里带回来
  const ssoError = params.get("saml_error") ?? params.get("oidc_error");
  // 从 DSH 自动登录的会话只带员工权限：带 reauth=1 进来时照常显示登录表单
  const reauth = params.get("reauth") === "1" && !!user?.limited;
  const handoffExpired = params.get("handoff") === "expired";
  // 浏览器里已经登录着别的账号：handoff 不会替换会话，只把人送回登录页（见 /api/auth/handoff）。
  // 这时不能自动跳走，否则提示没机会显示；也不自动登出，由用户点「退出当前账号」。
  const handoffOtherSession = params.get("handoff") === "other-session";
  useEffect(() => {
    if (reauth && user) setUsername((current) => current || user.username);
  }, [reauth, user]);

  if (!loading && user && !reauth && !handoffOtherSession) return <Navigate to={dest ?? next} replace />;

  const signOut = async () => {
    setSigningOut(true);
    try {
      await logout();
    } finally {
      setSigningOut(false);
    }
  };

  const pick = async (p: DemoPersona) => {
    setPicking(p.username);
    setPickError(null);
    try {
      await api.demoLogin(p.username);
      // 从设备授权等页面跳过来的（带 next），登录后回到原处；否则直接打开这个人常用的应用
      setDest(params.get("next") ? next : `/a/${encodeURIComponent(p.app)}`);
      await refresh();
    } catch (err) {
      setPickError(err instanceof Error ? err.message : String(err));
    } finally {
      setPicking(null);
    }
  };
  const allPersonas = demo?.personas ?? [];
  // 示例场景（示例公司 / 小团队）：多于一个时在卡片上方给一排切换
  const scenarioIds = [...new Set(allPersonas.map((p) => p.scenario ?? "xinghe"))];
  const scenario = scenarioIds.includes(demoScenario) ? demoScenario : (scenarioIds[0] ?? "xinghe");
  const personas = allPersonas.filter((p) => (p.scenario ?? "xinghe") === scenario);

  if (methods.data?.init_admin && !user) return <InitAdmin onDone={() => navigate("/", { replace: true })} />;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      if (mfaToken) {
        await loginMfa(mfaToken, otp);
        navigate(next, { replace: true });
        return;
      }
      const result = await login(username.trim(), password);
      if ("mfa_required" in result) {
        setPassword("");
        setMfaToken(result.mfa_token);
        setOtp("");
        return;
      }
      navigate(next, { replace: true });
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="auth-bg relative flex min-h-screen flex-col items-center justify-center overflow-hidden px-4 py-10">
      <Link to="/" className="relative mb-7 flex items-center gap-2.5 rounded-md">
        <WhaleMark size={36} />
        <span className="text-lg font-semibold">dsh-ee</span>
      </Link>
      {personas.length > 0 && !mfaToken && (
        <section className="relative mb-10 w-full max-w-3xl">
          <div className="mb-6 text-center">
            <h1 className="text-2xl leading-9 font-semibold">{scenario === "novel" || scenario === "factory" ? t(`login.demo.scenarios.${scenario}.heroTitle`) : t("login.demo.heroTitle")}</h1>
            <p className="mx-auto mt-2 max-w-2xl text-sm leading-6 text-(--sh-muted)">
              {scenario === "novel" || scenario === "factory" ? t(`login.demo.scenarios.${scenario}.heroSubtitle`) : t("login.demo.heroSubtitle")}
            </p>
            {scenarioIds.length > 1 && (
              <div role="tablist" aria-label={t("login.demo.scenarios.pick")} className="mt-4 inline-flex flex-wrap justify-center gap-1 rounded-md border border-(--sh-line) bg-(--sh-surface) p-0.5">
                {scenarioIds.map((id) => (
                  <button
                    key={id}
                    type="button"
                    role="tab"
                    aria-selected={id === scenario}
                    data-scenario={id}
                    onClick={() => setDemoScenario(id)}
                    className={cx("rounded-sm px-4 py-1 text-[13px] transition-colors", id === scenario ? "bg-(--sh-active) font-medium text-(--sh-fg)" : "text-(--sh-muted) hover:text-(--sh-fg)")}
                  >
                    {t(`login.demo.scenarios.${id}.tab`, { defaultValue: allPersonas.find((p) => p.scenario === id)?.scenario_title ?? id })}
                  </button>
                ))}
              </div>
            )}
          </div>
          {pickError && (
            <div className="mb-3">
              <ErrorNote>{pickError}</ErrorNote>
            </div>
          )}
          <DemoPersonas personas={personas} busy={picking} onPick={pick} />
          <DemoConnectDsh className="mt-3" />
          <p className="mt-8 text-center text-sm font-medium text-(--sh-muted)">{t("login.demo.adminDivider")}</p>
        </section>
      )}
      <form onSubmit={submit} className="relative w-full max-w-[400px] rounded-lg bg-card p-7 text-neutral-900 shadow-modal sm:p-8">
        <h1 className="text-lg leading-7 font-semibold text-neutral-900">{mfaToken ? t("login.mfaTitle") : t("login.title")}</h1>
        <p className="mt-1.5 text-sm leading-6 text-neutral-600">{mfaToken ? t("login.mfaSubtitle") : ldap ? t("login.ldapHint") : t("login.subtitle")}</p>
        {(reauth || handoffExpired || handoffOtherSession) && (
          <Notice role="status" className="mt-4">
            {t(reauth ? "login.reauth" : handoffOtherSession ? "login.handoffOtherSession" : "login.handoffExpired")}
            {handoffOtherSession && user && (
              <div className="mt-2">
                <Button type="button" size="sm" variant="secondary" disabled={signingOut} onClick={() => void signOut()}>
                  {t("shell.logout")}
                </Button>
              </div>
            )}
          </Notice>
        )}
        {demo && !mfaToken && (
          <Notice role="status" className="mt-4">
            <p className="font-medium">{t("login.demo.title")}</p>
            <p className="mt-1 font-mono text-[13px]">{t("login.demo.account", { username: demo.username, password: demo.password })}</p>
            {demo.reset && <p className="mt-1">{t("login.demo.reset", { reset: demo.reset })}</p>}
            {demo.next_reset && (
              <p className="mt-1 font-medium">
                <DemoResetCountdown at={demo.next_reset} />
              </p>
            )}
            <Button
              type="button"
              size="sm"
              variant="secondary"
              className="mt-2"
              onClick={() => {
                setUsername(demo.username);
                setPassword(demo.password);
              }}
            >
              {t("login.demo.fill")}
            </Button>
          </Notice>
        )}
        {(sso || saml) && !mfaToken && (
          <>
            {sso && (
              <a href={`/api/auth/oidc/start?next=${encodeURIComponent(next)}`} className={buttonCls("primary", "lg", "mt-6 w-full")}>
                {t("ssoLogin.button", { name: sso.name })}
              </a>
            )}
            {sso2 && (
              <a href={`/api/auth/oidc/start?provider=${sso2.provider}&next=${encodeURIComponent(next)}`} className={buttonCls("secondary", "lg", "mt-3 w-full")} data-sso-secondary="">
                {t("ssoLogin.button", { name: sso2.name })}
              </a>
            )}
            {saml && (
              <a href={`/api/auth/saml/start?next=${encodeURIComponent(next)}`} className={buttonCls(sso ? "secondary" : "primary", "lg", sso ? "mt-3 w-full" : "mt-6 w-full")} data-sso-saml="">
                {t("ssoLogin.button", { name: saml.name })}
              </a>
            )}
            <div className="mt-5 flex items-center gap-3 text-xs text-neutral-500">
              <span className="h-px flex-1 bg-neutral-200" />
              {t("ssoLogin.or")}
              <span className="h-px flex-1 bg-neutral-200" />
            </div>
          </>
        )}
        <div className={sso || saml ? "mt-4 space-y-4" : "mt-6 space-y-4"}>
          {mfaToken ? (
            <label className="block">
              <span className="mb-1.5 block text-[13px] font-medium text-neutral-700">{t("login.mfaCode")}</span>
              <input
                className={inputCls}
                inputMode="numeric"
                autoComplete="one-time-code"
                autoFocus
                required
                maxLength={6}
                pattern="[0-9]*"
                value={otp}
                onChange={(e) => setOtp(e.target.value.replace(/\D/g, "").slice(0, 6))}
              />
            </label>
          ) : (
            <>
              <label className="block">
                <span className="mb-1.5 block text-[13px] font-medium text-neutral-700">{t("login.username")}</span>
                <input
                  className={inputCls}
                  autoComplete="username"
                  autoFocus
                  required
                  value={username}
                  onChange={(e) => setUsername(e.target.value)}
                />
              </label>
              <label className="block">
                <span className="mb-1.5 block text-[13px] font-medium text-neutral-700">{t("login.password")}</span>
                <PasswordInput
                  label={t("login.password")}
                  className={inputCls}
                  autoComplete="current-password"
                  required
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                />
              </label>
            </>
          )}
        </div>
        {(error ?? bootError ?? ssoError) && (
          <div className="mt-4">
            <ErrorNote>{error ?? bootError ?? t("ssoLogin.failed", { error: ssoError })}</ErrorNote>
          </div>
        )}
        <Button type="submit" size="lg" variant={(sso || saml) && !mfaToken ? "secondary" : "primary"} className="mt-6 w-full" disabled={busy || (mfaToken ? otp.length !== 6 : !username || !password)}>
          {busy && <Spinner />}
          {busy ? t(mfaToken ? "login.mfaVerifying" : "login.submitting") : t(mfaToken ? "login.mfaVerify" : "login.submit")}
        </Button>
        {mfaToken && (
          <button
            type="button"
            className="mt-3 w-full text-center text-[13px] font-medium text-neutral-500 hover:text-neutral-900"
            onClick={() => {
              setMfaToken("");
              setOtp("");
              setError(null);
            }}
          >
            {t("login.mfaBack")}
          </button>
        )}
      </form>
      {!mfaToken && <p className="relative mt-6 text-center text-[13px] text-(--sh-muted)">{ldap ? t("login.ldapForgot") : t("login.forgot")}</p>}
      <div className="on-tray relative mt-3 flex items-center justify-center gap-2">
        <LangSwitch />
        <ThemeToggle />
      </div>
    </div>
  );
}
