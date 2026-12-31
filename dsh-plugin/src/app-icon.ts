// 微应用的图标：线条图标 + 一枚强调色的「印」，图形来自 kou_UI（@kou-ui/tokens/icons）。
// 应用的 icon 可以直接写图标名（如 machine），也可以写 emoji（常见的换成对应的线条图标），
// 对不上的原样显示，没写就用标题首字。网页和 DSH 共用这一份。

type H = (...args: any[]) => any;

/** [线条, 印] */
export const appIcons: Record<string, [string, string]> = {
  home: ["M3.5 11.5L12 4l8.5 7.5M5.5 9.75V20.5h13V9.75", "M10 14h4v6.5h-4Z"],
  factory: ["M3.5 20.5V10l5 3.5V10l5 3.5v-10H18l2.5 17Z", "M7.25 15.5h3v3h-3Z"],
  machine: ["M6 17V3.5h12.5v5.25H11V17M14.75 8.75v2.5M3.5 17h17v3.5h-17Z", "M12.5 13.25h4.5v3.75h-4.5Z"],
  warehouse: ["M3.5 20.5V9L12 3.5 20.5 9v11.5M7.5 20.5v-8h9v8", "M10 16h4v4.5h-4Z"],
  gauge: ["M5.6 18.9A9 9 0 1 1 18.4 18.9M12 12.5L15.75 8M12 3.5v2M3 12.5h2M19 12.5h2", "M10.25 10.75h3.5v3.5h-3.5Z"],
  gear: ["M10.16 5.35L10.44 2.93L13.56 2.93L13.84 5.35L15.4 6L17.31 4.49L19.51 6.69L18 8.6L18.65 10.16L21.07 10.44L21.07 13.56L18.65 13.84L18 15.4L19.51 17.31L17.31 19.51L15.4 18L13.84 18.65L13.56 21.07L10.44 21.07L10.16 18.65L8.6 18L6.69 19.51L4.49 17.31L6 15.4L5.35 13.84L2.93 13.56L2.93 10.44L5.35 10.16L6 8.6L4.49 6.69L6.69 4.49L8.6 6Z", "M9.75 9.75h4.5v4.5h-4.5Z"],
  caliper: ["M3.5 4.5h17v4.25H8.25L5.5 19.5h-2ZM11.5 4.5v1.75M14.5 4.5v1.75M17.5 4.5v1.75", "M10.5 10.25h7V13h-4l-3 6.5Z"],
  forklift: ["M4.5 17h-1v-6.5h4V4H12l2.5 7v5.5M8.5 17.5h2.5M4.5 18.25a2 2 0 1 0 4 0a2 2 0 1 0 -4 0ZM11 18.25a2 2 0 1 0 4 0a2 2 0 1 0 -4 0ZM17.5 3.5v16.75h3.5", "M18.75 13h3v5h-3Z"],
  gantt: ["M3.5 3.5v17h17M6.5 4h6.5v3h-6.5ZM14 14.5h6.5v3h-6.5Z", "M9.5 9h7.5v3.5h-7.5Z"],
  milestone: ["M3 18h5.5M15.5 18H21M12 13V3.5l7 3-7 3", "M12 14.5l3.5 3.5-3.5 3.5L8.5 18Z"],
  kanban: ["M3.5 3.5h4.5v17h-4.5ZM9.75 3.5h4.5v12h-4.5ZM16 3.5h4.5v6.5h-4.5Z", "M15.5 13h5.5v7.5h-5.5Z"],
  timesheet: ["M8.5 3.5h7l5 5v7l-5 5h-7l-5 -5v-7ZM12 7v5l4 2.5", "M10.5 10.5h3v3h-3Z"],
  workload: ["M4.75 7.25a3.25 3.25 0 1 0 6.5 0a3.25 3.25 0 1 0 -6.5 0ZM3 20.5v-3l2.5-3h5l2.5 3v3M16 20.5V13", "M18 7h3.25v14.25h-3.25Z"],
  risk: ["M10.5 3.75h3L21 17.5l-1.5 3h-15L3 17.5ZM12 8.5v5", "M10.75 15.75h2.5v2.5h-2.5Z"],
  dependency: ["M5 3.5h5l1.5 1.5v4l-1.5 1.5h-5l-1.5 -1.5v-4ZM7.5 10.5v6.25h4.75M10 14l2.75 2.75L10 19.5", "M14.75 13.25h6.25v7h-6.25Z"],
  delivery: ["M12 3l8.25 4.4v9.2L12 21l-8.25-4.4V7.4ZM3.75 7.4L12 12l8.25-4.6M12 12v9", "M14.25 14l3.75-2.1v3.9l-3.75 2.1Z"],
  ticket: ["M3.5 5.5h17V10a2 2 0 0 0 0 4v4.5h-17V14a2 2 0 0 0 0-4ZM7.5 9.5h4M7.5 14.5h4", "M13.5 10h4v4h-4Z"],
  funds: ["M3 12a9 9 0 1 0 18 0a9 9 0 1 0 -18 0Z", "M9 9h6v6h-6Z"],
  ledger: ["M6 3.5h12l2 2v13l-2 2h-12l-2 -2v-13ZM8 3.5v17M11.25 8h5.5M11.25 11.5h5.5", "M13.5 14.25h3.25v3.25h-3.25Z"],
  invoice: ["M5 3.5h14v17l-2.33-2-2.34 2-2.33-2-2.33 2-2.34-2L5 20.5ZM8.5 7.5h7M8.5 11h2.5", "M12.5 10.75h3.5v3.5h-3.5Z"],
  card: ["M5 5h14l2 2v10l-2 2h-14l-2 -2v-10ZM3 9.5h18M14 15h3.5", "M6 12.75h4.5v3.5h-4.5Z"],
  budget: ["M10.5 4.6a8.5 8.5 0 1 0 8.9 8.9h-8.9Z", "M13.25 3a7.9 7.9 0 0 1 7.75 7.75h-7.75Z"],
  returns: ["M3.5 20.5h17M3.5 16l5.5-6 4 3.5L17.5 8", "M16.25 3.75h4.5v4.5h-4.5Z"],
  balance: ["M12 3.5v17M7.5 20.5h9M5 6.5h14M5.5 6.5L3 13.5h5ZM18.5 6.5l-2.5 7h5ZM3 13.5l1.25 2.5h2.5L8 13.5", "M15.5 13h6l-1.5 3.75h-3Z"],
  approval: ["M11.5 20.5h-6L4 19V5l1.5-1.5H13L17.5 8v3M7.5 9h4.5M7.5 13h3.5", "M14 14h7v7h-7Z"],
  audit: ["M3.5 10.5a7 7 0 1 0 14 0a7 7 0 1 0 -14 0ZM15.6 15.6l5 5M7.25 8.5h6.5", "M7.25 10.75h3.5v3.5h-3.5Z"],
  contract: ["M6.5 3.5h11l2 2v13l-2 2h-11l-2 -2v-13ZM8 7.5h8M8 11h8M7.75 17c.8-2.4 1.8-2.4 2.2-.6.3 1.3 1.2 1.2 1.8-.2", "M13.5 14.5h3.5v3.5h-3.5Z"],
  change: ["M10 7.5h10.5M17 4l3.5 3.5L17 11M20.5 16.5h-17M7 13l-3.5 3.5L7 20", "M3.5 5.5h4v4h-4Z"],
  compliance: ["M12 3l7.5 2.5V12c0 4-3.25 6.75-7.5 9-4.25-2.25-7.5-5-7.5-9V5.5Z", "M9.75 9h4.5v4.5h-4.5Z"],
};

const emojiIcons: Record<string, string> = {
  "🏠": "home", "🏭": "factory", "⚙": "gear", "🛠": "gear", "🔧": "machine", "🔩": "machine", "📏": "caliper", "📐": "caliper", "📦": "warehouse", "🏬": "warehouse", "🚚": "delivery", "🚛": "delivery",
  "📅": "gantt", "🗓": "gantt", "🎯": "milestone", "🏁": "milestone", "🗂": "kanban", "📋": "kanban", "✅": "approval", "⏰": "timesheet", "⏱": "timesheet", "🕒": "timesheet",
  "🧑‍🤝‍🧑": "workload", "👥": "workload", "🤝": "contract", "⚠": "risk", "🚨": "risk", "🧭": "dependency", "🧳": "ticket", "🎫": "ticket", "✈": "ticket", "🏕": "milestone",
  "💰": "funds", "💵": "funds", "📖": "ledger", "📚": "ledger", "📒": "ledger", "🧾": "invoice", "💳": "card", "🥧": "budget", "📈": "returns", "📊": "returns", "⚖": "balance", "🔍": "audit", "🔎": "audit",
  "✒": "change", "✏": "change", "📝": "change", "📄": "contract", "📃": "contract", "🛡": "compliance",
};

/** 应用的 icon 对应哪个线条图标；没有返回 undefined。 */
export function appIconId(icon?: string): string | undefined {
  const key = (icon ?? "").replace(/\uFE0F/g, "").trim();
  return Object.hasOwn(appIcons, key) ? key : emojiIcons[key];
}

/** 图标本身（不带底板）：线条图标、emoji 或标题首字。 */
export function appGlyph(h: H, icon: string | undefined, title: string, size = 20) {
  const id = appIconId(icon);
  if (!id) return icon?.trim() || Array.from(title.trim())[0]?.toUpperCase() || "?";
  const [line, seal] = appIcons[id];
  return h("svg", { viewBox: "0 0 24 24", width: size, height: size, fill: "none", "aria-hidden": true, "data-app-icon": id, style: { display: "block" } },
    h("path", { d: line, stroke: "currentColor", strokeWidth: 1.5, strokeLinecap: "square", strokeLinejoin: "miter" }),
    h("path", { d: seal, fill: "var(--ee-a, #b04c06)" }));
}
