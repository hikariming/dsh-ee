import type { McpBridge } from "./bridge.js";
import type { DshContext } from "./dsh.js";

/** 把调用参数里最能说明「对谁做什么」的几项拼成一小段，放进审批框。 */
export function describeArgs(args: any, zh = true): string {
  if (!args || typeof args !== "object") return "";
  const parts: string[] = [];
  for (const key of ["id", "slug", "kind", "name", "path", "username", "user_id", "department", "decision", "enabled", "reason"]) {
    const value = args[key];
    if (typeof value === "string" || typeof value === "number") {
      const text = String(value);
      parts.push(`${key}=${text.length > 60 ? `${text.slice(0, 60)}…` : text}`);
    }
  }
  const title = args.spec?.title;
  if (typeof title === "string") parts.push(`title=${title.length > 60 ? `${title.slice(0, 60)}…` : title}`);
  if (!parts.length) return "";
  return zh ? `（${parts.join("，")}）` : ` (${parts.join(", ")})`;
}

const MAX_VALUE = 300;
const MAX_ARGS = 2000;

/** 企业连接的写工具参数各不相同，全部列出来给员工核对；太长的截断并写明。值用 JSON 写，换行不会伪造出别的行。 */
export function describeAllArgs(args: any, zh = true): string {
  const entries = args && typeof args === "object" ? Object.entries(args) : [];
  if (!entries.length) return zh ? "\n（没有参数）" : "\n(no arguments)";
  const lines: string[] = [];
  let size = 0;
  for (const [key, value] of entries) {
    const text = JSON.stringify(value) ?? "null";
    const line = `${JSON.stringify(key).slice(1, -1).slice(0, 80)}: ${text.length > MAX_VALUE ? `${text.slice(0, MAX_VALUE)}…${zh ? `（共 ${text.length} 字符，未显示完）` : ` (${text.length} characters, truncated)`}` : text}`;
    if (size + line.length > MAX_ARGS) break;
    size += line.length;
    lines.push(line);
  }
  const rest = entries.length - lines.length;
  if (rest) lines.push(zh ? `……还有 ${rest} 项参数没有显示` : `… ${rest} more argument(s) not shown`);
  // DSH 的审批卡会把换行合并成空格，所以每项之间还要有分号
  return zh ? `\n参数：${lines.join("；\n")}` : `\nArguments: ${lines.join(";\n")}`;
}

/**
 * 写操作和危险操作先让用户批准。只是第一道：危险操作的第二道在服务端（确认码），
 * 换一个不认这个钩子的客户端也不会误执行。
 */
export function registerApproval(ctx: DshContext, bridge: McpBridge): void {
  ctx.on("tools/pre-execute", async (exec: any, next: () => Promise<unknown>) => {
    const need = bridge.approval(String(exec.name), exec.arguments);
    if (!need) return next();
    bridge.noteAsked(exec.callId, String(exec.name), exec.arguments);
    const describe = need.allArgs ? describeAllArgs : describeArgs;
    const preview = need.preview ? `\n${need.preview}` : "";
    return {
      kind: "ask",
      reason: `dsh-ee ${need.effect}: ${exec.name}`,
      displayReason: {
        en: `dsh-ee: ${need.en}${describe(exec.arguments, false)}${preview}`,
        zh: `dsh-ee：${need.zh}${describe(exec.arguments)}${preview}`,
      },
    };
  });
}
