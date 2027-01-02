import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { channelApi, type MyChannel } from "../lib/channels";
import { useConfirm } from "../lib/confirm";
import { useStore } from "../lib/store";
import { useAction, useApi } from "../lib/use-api";
import { Badge, Button, Card, CopyBox, inputBase } from "./ui";

/** 员工把自己的聊天账号绑定到 dsh-ee。管理员没有接入聊天软件时不显示。 */
export function ChatAccounts() {
  const { t } = useTranslation();
  const { notify } = useStore();
  const { busy, run } = useAction();
  const confirm = useConfirm();
  const { data, reload } = useApi(channelApi.mine);
  const [code, setCode] = useState("");
  const [scan, setScan] = useState<MyChannel | null>(null);
  // 在聊天软件里发完绑定码，回到这一页就能看到结果
  useEffect(() => {
    window.addEventListener("focus", reload);
    return () => window.removeEventListener("focus", reload);
  }, [reload]);
  if (!data?.length) return null;

  const create = async () => {
    const r = await run(channelApi.code);
    if (!r.ok) return notify(r.error);
    setCode(r.value.code);
  };
  const unlink = async (c: MyChannel) => {
    if (!(await confirm({ kind: "unbind", description: t("channels.me.unlinkConfirm", { name: c.name }) }))) return;
    const r = await run(() => channelApi.unlink(c.id));
    if (!r.ok) return notify(r.error);
    reload();
  };
  const needsCode = data.some((c) => c.platform !== "wechat" && !c.linked && !c.login);
  return (
    <Card className="mt-4 p-5" data-chat-accounts="">
      <h2 className="text-[15px] font-semibold leading-6 text-neutral-900">{t("channels.me.title")}</h2>
      <p className="mt-1 text-sm text-neutral-600">{t("channels.me.desc")}</p>
      <div className="mt-3 space-y-2">
        {data.map((c) => (
          <div key={c.id} className="flex flex-wrap items-center gap-3 text-sm" data-chat-account={c.platform}>
            <span className="min-w-20 font-medium text-neutral-900">{c.name}</span>
            <span className="min-w-0 flex-1 text-neutral-600">
              {c.expired ? <span className="text-amber-700">{t("channels.me.expired")}</span>
                : c.linked ? <Badge tone="green">{t("channels.me.linked")}</Badge>
                : t(c.login ? "channels.me.login" : "channels.me.unlinked")}
              {c.problem && !c.expired && <span className="ml-2 break-words text-xs text-neutral-500">{c.problem}</span>}
            </span>
            {c.platform === "wechat" && (!c.linked || c.expired) && (
              <Button size="sm" variant="secondary" disabled={busy} onClick={() => setScan(c)}>{t("channels.me.scan")}</Button>
            )}
            {c.linked && <Button size="sm" variant="secondary" disabled={busy} onClick={() => void unlink(c)}>{t("channels.me.unlink")}</Button>}
          </div>
        ))}
      </div>
      {needsCode && !code && <Button className="mt-3" size="sm" disabled={busy} onClick={() => void create()}>{t("channels.me.code")}</Button>}
      {needsCode && code && (
        <div className="mt-3 max-w-md">
          <p className="mb-2 text-sm text-neutral-600">{t("channels.me.codeHint")}</p>
          <CopyBox text={t("channels.me.bindText", { code })} />
        </div>
      )}
      {scan && <WeChatScan key={scan.id} channel={scan} onClose={(linked) => {
        setScan(null);
        if (linked) {
          notify(t("channels.me.done"));
          reload();
        }
      }} />}
    </Card>
  );
}

const hints = {
  wait: "channels.me.scanHint",
  scanned: "channels.me.scanned",
  verify: "channels.me.verify",
  expired: "channels.me.expiredQr",
  linked: "channels.me.conflict",
} as const;

function WeChatScan({ channel, onClose }: { channel: MyChannel; onClose: (linked: boolean) => void }) {
  const { t } = useTranslation();
  const [qr, setQr] = useState("");
  const [state, setState] = useState<"wait" | "scanned" | "verify" | "expired" | "linked">("wait");
  const [error, setError] = useState("");
  const [digits, setDigits] = useState("");
  const [round, setRound] = useState(0);
  const entered = useRef("");
  const close = useRef(onClose);
  close.current = onClose;
  useEffect(() => {
    let stopped = false;
    const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));
    void (async () => {
      try {
        const start = await channelApi.wechatStart(channel.id);
        if (stopped) return;
        setQr(start.qr_png);
        let session = start.session;
        while (!stopped) {
          const code = entered.current;
          entered.current = "";
          const r = await channelApi.wechatPoll(channel.id, session, code);
          if (stopped) return;
          if (r.state === "confirmed") return close.current(true);
          session = r.session ?? session;
          setState(r.state);
          if (r.state === "expired" || r.state === "linked") return;
          while (r.state === "verify" && !entered.current && !stopped) await wait(200);
          await wait(1000);
        }
      } catch (err) {
        if (!stopped) setError(err instanceof Error ? err.message : String(err));
      }
    })();
    return () => { stopped = true; };
  }, [channel.id, round]);
  const again = error || state === "expired" || state === "linked";
  return (
    <div className="mt-4 rounded-lg border border-neutral-200 p-4 text-sm" data-wechat-scan={state}>
      {error ? <p role="alert" className="text-red-600 dark:text-red-400">{error}</p> : (
        <p role="status" className="text-neutral-600">
          {t(hints[state])}
        </p>
      )}
      {qr && state === "wait" && !error && <img src={qr} alt={t("channels.me.scan")} className="mt-3 h-48 w-48 rounded-md border border-neutral-200 bg-white p-2" />}
      {state === "verify" && !error && (
        <form className="mt-3 flex gap-2" onSubmit={(e) => {
          e.preventDefault();
          entered.current = digits.trim();
          setDigits("");
        }}>
          <input className={inputBase} inputMode="numeric" required maxLength={16} aria-label={t("channels.me.verify")} value={digits} onChange={(e) => setDigits(e.target.value)} />
          <Button type="submit">{t("channels.me.submit")}</Button>
        </form>
      )}
      <div className="mt-3 flex gap-2">
        {again && <Button size="sm" onClick={() => { setError(""); setQr(""); setState("wait"); setRound(round + 1); }}>{t("channels.me.scan")}</Button>}
        <Button size="sm" variant="secondary" onClick={() => onClose(false)}>{t("channels.cancel")}</Button>
      </div>
    </div>
  );
}
