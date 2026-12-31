/** 对话流程的聊天界面：逐字显示回答、附件、中途等人处理、停止和评价。 */
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { MessageSquarePlus, SendHorizontal, Square, ThumbsDown, ThumbsUp, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useConfirm } from "../../lib/confirm";
import { useAction } from "../../lib/use-api";
import { isActive, ownChat, wfApi, type ChatApi, type Conversation, type Json, type Message, type RunNode, type WfFile, type Workflow } from "../../lib/workflow";
import { ErrorNote } from "../api-ui";
import { ChatMarkdown } from "../chat-markdown";
import { Button, Spinner, cx } from "../ui";
import { FieldsForm, FileInput, fieldDefaults, fieldsReady } from "./fields";
import { areaCls, iconBtn } from "./inputs";
import { PromptForm } from "./run-view";

function Answer({ m, onRate, onChanged, onSend }: { m: Message; onRate: (r: string) => void; onChanged: () => void; onSend?: (text: string) => void }) {
  const { t } = useTranslation();
  const [wait, setWait] = useState<RunNode[]>([]);
  const [error, setError] = useState<string | null>(null);
  const { busy, run } = useAction();
  useEffect(() => {
    setWait([]);
    if (m.status !== "waiting") return;
    let live = true;
    void wfApi.detail(m.run_id).then(
      (d) => live && setWait(d.nodes.filter((n) => n.status === "waiting" && n.wait)),
      () => {},
    );
    return () => {
      live = false;
    };
  }, [m.status, m.run_id]);
  return (
    <div className="max-w-full space-y-2">
      {m.answer && <ChatMarkdown rich markdown={m.answer} onSend={onSend} />}
      {isActive(m.status) && !m.answer && <Spinner className="text-neutral-400" />}
      {m.status === "failed" && <ErrorNote>{m.error || t("workflow.status.failed")}</ErrorNote>}
      {m.status === "canceled" && <div className="text-xs text-neutral-500">{t("workflow.status.canceled")}</div>}
      {m.status === "waiting" && wait.length === 0 && <div className="text-xs text-neutral-500">{t("workflow.status.waiting")}</div>}
      {wait.map((n) => (
        <div key={n.node_id} className="rounded-md border border-amber-300 bg-amber-50 p-3">
          <PromptForm
            prompt={n.wait!}
            busy={busy}
            onRespond={async (a, v) => {
              const r = await run(() => wfApi.respond(m.run_id, n.node_id, a, v));
              setError(r.ok ? null : r.error);
              if (r.ok) onChanged();
            }}
          />
        </div>
      ))}
      {error && <ErrorNote>{error}</ErrorNote>}
      {m.status === "succeeded" && (
        <div className="flex gap-0.5">
          {(["like", "dislike"] as const).map((r) => (
            <button key={r} type="button" aria-label={t(`workflow.${r}`)} aria-pressed={m.feedback === r} onClick={() => onRate(m.feedback === r ? "" : r)} className={cx(iconBtn, m.feedback === r && "text-brand-600")}>
              {r === "like" ? <ThumbsUp size={13} /> : <ThumbsDown size={13} />}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

/** draft 为真时用草稿对话，发送前先调用 beforeSend 保存。 */
export function ChatView({ wf, api: given, draft, list, beforeSend, onRun }: { wf: Pick<Workflow, "id" | "fields" | "opening" | "suggestions" | "follow_up">; api?: ChatApi; draft?: boolean; list?: boolean; beforeSend?: () => Promise<boolean>; onRun?: (id: number) => void }) {
  const { t } = useTranslation();
  const confirm = useConfirm();
  const api = useMemo(() => given ?? ownChat(wf.id), [given, wf.id]);
  const [next, setNext] = useState<{ id: string; list: string[] } | null>(null);
  const [convs, setConvs] = useState<Conversation[]>([]);
  const [current, setCurrent] = useState("");
  const [messages, setMessages] = useState<Message[]>([]);
  const [values, setValues] = useState<Record<string, Json>>(() => fieldDefaults(wf.fields));
  const [query, setQuery] = useState("");
  const [files, setFiles] = useState<WfFile[]>([]);
  const [attach, setAttach] = useState(0);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const end = useRef<HTMLDivElement>(null);
  const stop = useRef(() => {});
  const shown = useRef("");
  const last = messages.at(-1);
  const busy = sending || (!!last && (isActive(last.status) || last.status === "waiting"));

  const loadList = useCallback(() => {
    if (list)
      api.conversations().then(
        (c) => setConvs(c.filter((x) => x.draft === !!draft)),
        (e: Error) => setError(e.message),
      );
  }, [list, api, draft]);
  useEffect(loadList, [loadList]);
  useEffect(() => () => stop.current(), []);
  // 用块体：新版浏览器的 scrollIntoView 会返回 Promise，被当成清理函数会报错
  useEffect(() => {
    end.current?.scrollIntoView({ block: "end" });
  }, [messages]);

  // 回答完再要推荐问题；生成不出来就不显示，不算出错
  const ended = last?.status === "succeeded" ? last.id : "";
  useEffect(() => {
    if (!wf.follow_up || !ended || !current) return;
    let live = true;
    api.suggested(current, ended).then(
      (list) => live && setNext({ id: ended, list }),
      () => {},
    );
    return () => {
      live = false;
    };
  }, [api, wf.follow_up, current, ended]);
  useEffect(() => {
    if (next?.list.length) end.current?.scrollIntoView({ block: "end" });
  }, [next]);

  const patch = (id: string, p: (m: Message) => Partial<Message>) => setMessages((ms) => ms.map((m) => (m.id === id ? { ...m, ...p(m) } : m)));

  const refresh = async (conv: string) => {
    try {
      const ms = await api.messages(conv);
      if (shown.current !== conv) return;
      setMessages(ms);
      const m = ms.at(-1);
      if (m && isActive(m.status)) follow(conv, m);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };
  const follow = (conv: string, m: Message) => {
    stop.current();
    stop.current = api.watch(m.run_id, {
      answer: (text, replace) => patch(m.id, (x) => ({ answer: replace ? text : x.answer + text })),
      done: () => void refresh(conv),
    });
  };
  const show = (conv: string) => {
    stop.current();
    shown.current = conv;
    setCurrent(conv);
    setMessages([]);
    setError(null);
    if (conv) void refresh(conv);
  };

  const send = async (text: string) => {
    if (!text.trim() || busy) return;
    const from = shown.current;
    setSending(true);
    setError(null);
    try {
      if (beforeSend && !(await beforeSend())) return;
      const r = await api.chat({ conversation_id: current, query: text, inputs: current ? {} : values, files, draft: !!draft });
      setQuery((q) => (q === text ? "" : q));
      setFiles([]);
      setAttach(0);
      loadList();
      if (shown.current !== from) return; // 等待时切到了别的会话：回答留在原来的会话里
      shown.current = r.conversation.id;
      setCurrent(r.conversation.id);
      const m = { ...r.message, status: r.message.status || "queued", answer: r.message.answer ?? "" };
      setMessages((ms) => [...ms, m]);
      onRun?.(m.run_id);
      follow(r.conversation.id, m);
    } catch (e) {
      if (shown.current === from) setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };

  const needForm = !current && !!wf.fields?.length;
  return (
    <div className="flex h-full min-h-0 gap-4">
      {list && (
        <aside className="hidden w-52 shrink-0 overflow-y-auto md:block">
          <Button variant="secondary" size="sm" className="mb-2 w-full" onClick={() => show("")}>
            <MessageSquarePlus size={14} /> {t("workflow.newChat")}
          </Button>
          {convs.map((c) => (
            <div key={c.id} className={cx("group flex items-center rounded-md", c.id === current ? "bg-neutral-100" : "hover:bg-neutral-50")}>
              <button type="button" onClick={() => show(c.id)} className="min-w-0 flex-1 truncate px-2.5 py-1.5 text-left text-[13px]">
                {c.title}
              </button>
              <button
                type="button"
                aria-label={t("workflow.deleteChat", { name: c.title })}
                className={cx(iconBtn, "opacity-0 group-hover:opacity-100 focus-visible:opacity-100")}
                onClick={async () => {
                  if (!(await confirm({ kind: "delete", description: t("workflow.deleteChatHint") }))) return;
                  try {
                    await api.deleteConversation(c.id);
                    if (c.id === current) show("");
                  } catch (e) {
                    setError(e instanceof Error ? e.message : String(e));
                  }
                  loadList();
                }}
              >
                <Trash2 size={13} />
              </button>
            </div>
          ))}
        </aside>
      )}
      <div className="flex min-w-0 flex-1 flex-col">
        <div className="min-h-0 flex-1 space-y-5 overflow-y-auto pb-4" aria-live="polite">
          {messages.length === 0 && (
            <div className="space-y-4">
              {wf.opening && <ChatMarkdown rich markdown={wf.opening} onSend={busy || (needForm && !fieldsReady(wf.fields, values)) ? undefined : (v) => void send(v)} />}
              {needForm && <FieldsForm fields={wf.fields!} values={values} onChange={setValues} />}
              <div className="flex flex-wrap gap-2">
                {(wf.suggestions ?? []).filter(Boolean).map((s) => (
                  <Button key={s} size="sm" variant="secondary" className="h-auto min-h-7 py-1 whitespace-normal" disabled={busy || (needForm && !fieldsReady(wf.fields, values))} onClick={() => void send(s)}>
                    {s}
                  </Button>
                ))}
              </div>
            </div>
          )}
          {messages.map((m) => (
            <div key={m.id} data-message={m.id} data-status={m.status} className="space-y-3">
              <div className="ml-auto w-fit max-w-[85%] rounded-lg bg-neutral-100 px-3 py-2 text-[13px] leading-5 break-words whitespace-pre-wrap text-neutral-900">
                {m.query}
                {!!m.files?.length && <div className="mt-1 text-xs text-neutral-500">{m.files.map((f) => f.name).join("、")}</div>}
              </div>
              <Answer
                m={m}
                onSend={m.id === last?.id && !busy ? (v) => void send(v) : undefined}
                onChanged={() => void refresh(current)}
                onRate={(r) => {
                  patch(m.id, () => ({ feedback: r }));
                  api.feedback(current, m.id, r).catch((e: Error) => {
                    patch(m.id, () => ({ feedback: m.feedback }));
                    setError(e.message);
                  });
                }}
              />
            </div>
          ))}
          {!busy && !!next?.list.length && next.id === last?.id && (
            <div data-follow-up className="flex flex-wrap gap-2">
              {next.list.map((s) => (
                <Button key={s} size="sm" variant="secondary" className="h-auto min-h-7 py-1 whitespace-normal" onClick={() => void send(s)}>
                  {s}
                </Button>
              ))}
            </div>
          )}
          <div ref={end} />
        </div>
        {error && <ErrorNote>{error}</ErrorNote>}
        <form
          className="mt-2 space-y-2 border-t border-neutral-200 pt-3"
          onSubmit={(e) => {
            e.preventDefault();
            void send(query);
          }}
        >
          <textarea
            rows={2}
            value={query}
            aria-label={t("workflow.message")}
            placeholder={t("workflow.messageHint")}
            className={areaCls}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              // 输入法选词时的回车不发送
              if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                e.preventDefault();
                void send(query);
              }
            }}
          />
          <div className="flex items-end justify-between gap-3">
            <FileInput key={attach} multiple label={t("workflow.chooseFile")} value={files} onChange={setFiles} />
            {last && busy && !sending ? (
              <Button
                type="button"
                size="sm"
                variant="secondary"
                onClick={() =>
                  void api.cancel(last.run_id).then(
                    () => refresh(current),
                    (e: Error) => setError(e.message),
                  )
                }
              >
                <Square size={12} /> {t("workflow.stop")}
              </Button>
            ) : (
              <Button type="submit" size="sm" disabled={busy || !query.trim() || (needForm && !fieldsReady(wf.fields, values))}>
                <SendHorizontal size={13} /> {t("workflow.send")}
              </Button>
            )}
          </div>
        </form>
      </div>
    </div>
  );
}
