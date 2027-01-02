import { useEffect, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { FullAccessDialog } from "../../components/full-access-dialog";
import { Badge, Button, Field, Notice, ToggleRow, inputCls, type Tone } from "../../components/ui";
import { ApiError, formatTime } from "../../lib/api";
import { APPROVAL_MODES, type ApprovalMode } from "../../lib/bot-chat";
import { PLATFORMS, channelApi, type BotTemplate, type Channel, type ChannelGroup, type ChannelInput, type ChannelOverview, type Platform, type ScopeOption } from "../../lib/channels";
import { useConfirm } from "../../lib/confirm";
import { useStore } from "../../lib/store";

const statusTone: Record<Channel["status"], Tone> = { off: "slate", connecting: "amber", connected: "green", error: "red" };
const rowCls = "flex flex-wrap items-center gap-2 rounded-lg border border-neutral-200 p-3 text-sm";
const formCls = "space-y-4 rounded-lg border border-neutral-200 p-4";

/** 移动办公：接入聊天软件、默认助手、群聊范围和没送达的消息（docs/mobile-office.md）。 */
export default function ChannelSettings() {
  const { t } = useTranslation();
  const { notify } = useStore();
  const confirm = useConfirm();
  const [data, setData] = useState<ChannelOverview | null>(null);
  const [off, setOff] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [draft, setDraft] = useState<{ id: number; form: ChannelInput; channel?: Channel } | null>(null);
  const [template, setTemplate] = useState<BotTemplate | null>(null);
  const [group, setGroup] = useState<ChannelGroup | null>(null);

  const load = async () => {
    try {
      setData(await channelApi.overview());
      setOff(false);
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) setOff(true);
      else throw err;
    }
  };
  const act = async (fn: () => Promise<unknown>) => {
    setBusy(true);
    setError("");
    try {
      await fn();
      await load();
      return true;
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
      return false;
    } finally {
      setBusy(false);
    }
  };
  useEffect(() => {
    void act(() => Promise.resolve());
    // 连接状态会自己变，页面开着时每 10 秒刷新一次
    const timer = setInterval(() => { if (!document.hidden) void load().catch(() => undefined); }, 10000);
    return () => clearInterval(timer);
  }, []);

  if (off) return <p className="text-sm text-neutral-500">{t("channels.unavailable")}</p>;
  if (!data) return error ? <Notice tone="danger">{error}</Notice> : null;

  const open = (platform: Platform, c?: Channel) => setDraft({
    id: c?.id ?? 0,
    channel: c,
    form: {
      platform, name: c?.name ?? t(`channels.platform.${platform}`), app_id: c?.config.app_id ?? "", corp_id: c?.config.corp_id ?? "", region: c?.config.region ?? "",
      secret: "", app_token: "", enabled: c?.enabled ?? true, link_only: c?.link_only ?? false, hourly_limit: c?.hourly_limit ?? 60,
    },
  });
  const scopeText = (assets: string[] | null) => assets ? t("channels.scope.count", { n: assets.length }) : t("channels.scope.all");

  return (
    <div className="space-y-6" data-channel-settings="">
      {error && <Notice tone="danger">{error}</Notice>}
      {!data.base_url && <Notice tone="warn">{t("channels.noBase")}</Notice>}

      <section className="space-y-3">
        <h3 className="text-sm font-semibold">{t("channels.list")}</h3>
        {!data.channels.length && <p className="text-sm text-neutral-500">{t("channels.empty")}</p>}
        {data.channels.map((c) => (
          <div key={c.id} className={rowCls} data-channel={c.platform}>
            <div className="mr-auto min-w-0">
              <div className="flex flex-wrap items-center gap-2">
                <strong className="break-all">{c.name}</strong>
                <span className="text-neutral-500">{t(`channels.platform.${c.platform}`)}</span>
                <Badge tone={statusTone[c.status]}>{t(`channels.status.${c.status}`)}</Badge>
                {c.link_only && <Badge>{t("channels.linkOnly")}</Badge>}
              </div>
              <p className="mt-1 text-xs text-neutral-500">{t("channels.linked", { n: c.accounts })}</p>
              {(c.problem || c.status_note) && <p className="mt-1 break-words text-xs text-red-600 dark:text-red-400">{c.problem || c.status_note}</p>}
            </div>
            {c.platform !== "wechat" && (
              <Button size="sm" variant="secondary" disabled={busy} onClick={() => void act(async () => {
                const r = await channelApi.test(c.id);
                notify(r.bot ? t("channels.testOkBot", { bot: r.bot }) : t("channels.testOk"));
              })}>{t("channels.test")}</Button>
            )}
            <Button size="sm" variant="secondary" disabled={busy} onClick={() => open(c.platform, c)}>{t("channels.edit")}</Button>
            <Button size="sm" variant="secondary" disabled={busy} onClick={() => void act(async () => {
              if (await confirm({ kind: "delete", description: t("channels.removeConfirm", { name: c.name }) })) await channelApi.remove(c.id);
            })}>{t("channels.remove")}</Button>
          </div>
        ))}
        {!draft && (
          <div className="flex flex-wrap gap-2">
            {PLATFORMS.filter((p) => p !== "wechat" || !data.channels.some((c) => c.platform === "wechat")).map((p) => (
              <Button key={p} size="sm" variant="secondary" disabled={busy} onClick={() => open(p)}>{t("channels.add")} {t(`channels.platform.${p}`)}</Button>
            ))}
          </div>
        )}
        {draft && (
          <ChannelForm
            key={draft.id || draft.form.platform}
            initial={draft.form}
            channel={draft.channel}
            busy={busy}
            onCancel={() => setDraft(null)}
            onSave={(form) => void act(() => channelApi.save(draft.id, form)).then((ok) => { if (ok) setDraft(null); })}
          />
        )}
      </section>

      <section className="space-y-3">
        <div>
          <h3 className="text-sm font-semibold">{t("channels.template.title")}</h3>
          <p className="mt-1 text-xs leading-5 text-neutral-500">{t("channels.template.desc")}</p>
        </div>
        {!data.templates.length && !template && <Notice tone="warn">{t("channels.template.empty")}</Notice>}
        {data.templates.map((x) => (
          <div key={x.id} className={rowCls} data-bot-template={x.department}>
            <div className="mr-auto min-w-0">
              <div className="flex flex-wrap items-center gap-2">
                <strong className="break-all">{x.name}</strong>
                <span className="text-neutral-500">{x.department || t("channels.template.all")}</span>
                <Badge tone={x.approval_mode === "full" ? "red" : "slate"}>{t(`approval.modes.${x.approval_mode}`)}</Badge>
                {!x.enabled && <Badge>{t("channels.status.off")}</Badge>}
              </div>
              <p className="mt-1 text-xs text-neutral-500">{t("channels.template.users", { n: x.users })} · {scopeText(x.assets)}</p>
            </div>
            <Button size="sm" variant="secondary" disabled={busy} onClick={() => setTemplate(x)}>{t("channels.edit")}</Button>
          </div>
        ))}
        {template ? (
          <TemplateForm
            key={template.id}
            initial={template}
            options={data.options}
            busy={busy}
            onCancel={() => setTemplate(null)}
            onSave={(x, full) => void act(() => channelApi.saveTemplate(x, full)).then((ok) => { if (ok) setTemplate(null); })}
          />
        ) : (
          <Button size="sm" variant="secondary" disabled={busy} onClick={() => setTemplate({
            id: 0, name: "", prompt: t("channels.template.promptDefault"), department: "", approval_mode: "manual", approval_rules: [], assets: null, enabled: true, users: 0,
          })}>{t("channels.template.add")}</Button>
        )}
      </section>

      <section className="space-y-3">
        <div>
          <h3 className="text-sm font-semibold">{t("channels.group.title")}</h3>
          <p className="mt-1 text-xs leading-5 text-neutral-500">{t("channels.group.desc")}</p>
        </div>
        {!data.groups.length && <p className="text-sm text-neutral-500">{t("channels.group.empty")}</p>}
        {data.groups.map((g) => group?.id === g.id ? (
          <form key={g.id} className={formCls} onSubmit={(e) => {
            e.preventDefault();
            void act(() => channelApi.saveGroup(g.id, group.enabled, group.assets)).then((ok) => { if (ok) setGroup(null); });
          }}>
            <strong className="text-sm">{g.name || t("channels.group.unnamed")}</strong>
            <ToggleRow label={t("channels.group.enable")} checked={group.enabled} onChange={(enabled) => setGroup({ ...group, enabled })} />
            <ScopePicker value={group.assets} options={data.options} onChange={(assets) => setGroup({ ...group, assets })} />
            <div className="flex gap-2">
              <Button type="submit" disabled={busy}>{t("channels.save")}</Button>
              <Button type="button" variant="secondary" onClick={() => setGroup(null)}>{t("channels.cancel")}</Button>
            </div>
          </form>
        ) : (
          <div key={g.id} className={rowCls} data-channel-group={g.chat_id}>
            <div className="mr-auto min-w-0">
              <div className="flex flex-wrap items-center gap-2">
                <strong className="break-all">{g.name || t("channels.group.unnamed")}</strong>
                <Badge tone={g.enabled ? "green" : "slate"}>{t(g.enabled ? "channels.group.on" : "channels.group.off")}</Badge>
              </div>
              <p className="mt-1 break-all text-xs text-neutral-500">{data.channels.find((c) => c.id === g.channel_id)?.name} · {g.chat_id}{g.enabled ? ` · ${scopeText(g.assets)}` : ""}</p>
            </div>
            {/* 第一次开通时默认什么系统都不放，逼着管理员想一想全群能看什么 */}
            <Button size="sm" variant="secondary" disabled={busy} onClick={() => setGroup(g.enabled ? g : { ...g, enabled: true, assets: g.assets ?? [] })}>
              {t(g.enabled ? "channels.edit" : "channels.group.enable")}
            </Button>
          </div>
        ))}
      </section>

      {data.failures.length > 0 && (
        <section className="space-y-2">
          <h3 className="text-sm font-semibold">{t("channels.failure.title")}</h3>
          {data.failures.map((f) => (
            <div key={f.id} className={rowCls}>
              <div className="mr-auto min-w-0">
                <p>{f.user_name || "—"} · {data.channels.find((c) => c.id === f.channel_id)?.name}{f.task_id ? ` · ${t("channels.failure.task", { id: f.task_id })}` : ""} · {formatTime(f.created_at)}</p>
                <p className="mt-1 break-words text-xs text-neutral-500">{t(`channels.failure.${f.status}`)} · {f.error}</p>
              </div>
              <Button size="sm" variant="secondary" disabled={busy} onClick={() => void act(() => channelApi.retry(f.id))}>{t("channels.failure.retry")}</Button>
            </div>
          ))}
        </section>
      )}
    </div>
  );
}

function ChannelForm({ initial, channel, busy, onSave, onCancel }: { initial: ChannelInput; channel?: Channel; busy: boolean; onSave: (f: ChannelInput) => void; onCancel: () => void }) {
  const { t } = useTranslation();
  const [f, setF] = useState(initial);
  const p = f.platform;
  const set = (x: Partial<ChannelInput>) => setF({ ...f, ...x });
  const secret = (key: "secret" | "app_token", label: string, saved?: boolean) => (
    <Field label={label} hint={saved ? t("channels.secretKeep") : undefined}>
      <input className={inputCls} type="password" autoComplete="new-password" required={!saved} maxLength={1024} value={f[key]} onChange={(e) => set({ [key]: e.target.value })} />
    </Field>
  );
  const submit = (e: FormEvent) => {
    e.preventDefault();
    onSave(f);
  };
  return (
    <form className={formCls} onSubmit={submit} data-channel-form={p}>
      <p className="text-xs leading-5 text-neutral-500">{t(`channels.steps.${p}`)}</p>
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label={t("channels.name")}>
          <input className={inputCls} required maxLength={128} value={f.name} onChange={(e) => set({ name: e.target.value })} />
        </Field>
        {p === "feishu" && (
          <Field label={t("channels.region")}>
            <select className={inputCls} value={f.region} onChange={(e) => set({ region: e.target.value })}>
              <option value="">{t("channels.regionCn")}</option>
              <option value="lark">{t("channels.regionLark")}</option>
            </select>
          </Field>
        )}
        {(p === "feishu" || p === "wecom" || p === "dingtalk") && (
          <Field label={t(`channels.appId.${p}`)}>
            <input className={inputCls} required autoComplete="off" maxLength={255} value={f.app_id} onChange={(e) => set({ app_id: e.target.value })} />
          </Field>
        )}
        {p === "dingtalk" && (
          <Field label={t("channels.corpId")}>
            <input className={inputCls} required autoComplete="off" maxLength={255} value={f.corp_id} onChange={(e) => set({ corp_id: e.target.value })} />
          </Field>
        )}
        {p !== "wechat" && secret("secret", t(`channels.secret.${p}`), channel?.secret_set)}
        {p === "slack" && secret("app_token", t("channels.appToken"), channel?.app_token_set)}
        <Field label={t("channels.hourly")}>
          <input className={inputCls} type="number" min={1} max={10000} required value={f.hourly_limit} onChange={(e) => set({ hourly_limit: Number(e.target.value) })} />
        </Field>
      </div>
      <ToggleRow label={t("channels.linkOnly")} desc={t("channels.linkOnlyDesc")} checked={f.link_only} onChange={(link_only) => set({ link_only })} />
      <ToggleRow label={t("channels.enabled")} checked={f.enabled} onChange={(enabled) => set({ enabled })} />
      <div className="flex gap-2">
        <Button type="submit" disabled={busy}>{t("channels.save")}</Button>
        <Button type="button" variant="secondary" onClick={onCancel}>{t("channels.cancel")}</Button>
      </div>
    </form>
  );
}

function TemplateForm({ initial, options, busy, onSave, onCancel }: { initial: BotTemplate; options: ScopeOption[]; busy: boolean; onSave: (x: BotTemplate, full: boolean) => void; onCancel: () => void }) {
  const { t } = useTranslation();
  const [x, setX] = useState(initial);
  const [rules, setRules] = useState(initial.approval_rules.join("\n"));
  const [asking, setAsking] = useState(false);
  const set = (v: Partial<BotTemplate>) => setX({ ...x, ...v });
  const save = (full: boolean) => onSave({ ...x, approval_rules: rules.split("\n").map((r) => r.trim()).filter(Boolean) }, full);
  return (
    <form className={formCls} data-template-form="" onSubmit={(e) => {
      e.preventDefault();
      if (x.approval_mode === "full" && initial.approval_mode !== "full") setAsking(true);
      else save(false);
    }}>
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label={t("channels.template.name")}>
          <input className={inputCls} required maxLength={128} value={x.name} onChange={(e) => set({ name: e.target.value })} />
        </Field>
        <Field label={t("channels.template.department")} hint={t("channels.template.departmentHint")}>
          <input className={inputCls} maxLength={128} value={x.department} placeholder={t("channels.template.all")} onChange={(e) => set({ department: e.target.value })} />
        </Field>
      </div>
      <Field label={t("channels.template.prompt")}>
        <textarea className={inputCls} required rows={4} maxLength={2600} value={x.prompt} onChange={(e) => set({ prompt: e.target.value })} />
      </Field>
      <Field label={t("channels.template.mode")} hint={t(`approval.modeHints.${x.approval_mode}`)}>
        <select className={inputCls} value={x.approval_mode} onChange={(e) => set({ approval_mode: e.target.value as ApprovalMode })}>
          {APPROVAL_MODES.map((m) => <option key={m} value={m}>{t(`approval.modes.${m}`)}</option>)}
        </select>
      </Field>
      {x.approval_mode === "auto" && (
        <Field label={t("channels.template.rules")} hint={t("approval.admin.rulesHint")}>
          <textarea className={inputCls} rows={3} placeholder={"wiki__create_page\n*__comment"} value={rules} onChange={(e) => setRules(e.target.value)} />
        </Field>
      )}
      <ScopePicker value={x.assets} options={options} onChange={(assets) => set({ assets })} />
      <ToggleRow label={t("channels.template.enabled")} checked={x.enabled} onChange={(enabled) => set({ enabled })} />
      <div className="flex gap-2">
        <Button type="submit" disabled={busy}>{t("channels.save")}</Button>
        <Button type="button" variant="secondary" onClick={onCancel}>{t("channels.cancel")}</Button>
      </div>
      <FullAccessDialog open={asking} botName={x.name} onResult={(ok) => {
        setAsking(false);
        if (ok) save(true);
      }} />
    </form>
  );
}

/** 允许清单：null 表示不额外限制，空数组表示什么系统都不能用。 */
function ScopePicker({ value, options, onChange }: { value: string[] | null; options: ScopeOption[]; onChange: (v: string[] | null) => void }) {
  const { t } = useTranslation();
  return (
    <fieldset className="space-y-2 text-sm">
      <legend className="mb-1.5 text-[13px] font-medium text-neutral-700">{t("channels.scope.label")}</legend>
      <label className="flex items-center gap-2"><input type="radio" checked={value === null} onChange={() => onChange(null)} />{t("channels.scope.all")}</label>
      <label className="flex items-center gap-2"><input type="radio" checked={value !== null} onChange={() => onChange(value ?? [])} />{t("channels.scope.some")}</label>
      {value && (
        <div className="grid max-h-56 gap-1.5 overflow-auto rounded-md border border-neutral-200 p-3 sm:grid-cols-2">
          {!options.length && <p className="text-neutral-500">{t("channels.scope.none")}</p>}
          {options.map((o) => (
            <label key={o.ref} className="flex min-w-0 items-center gap-2">
              <input type="checkbox" checked={value.includes(o.ref)} onChange={(e) => onChange(e.target.checked ? [...value, o.ref] : value.filter((r) => r !== o.ref))} />
              <span className="truncate">{o.title}</span>
            </label>
          ))}
        </div>
      )}
      <p className="text-xs leading-5 text-neutral-500">{t("channels.scope.hint")}</p>
    </fieldset>
  );
}
