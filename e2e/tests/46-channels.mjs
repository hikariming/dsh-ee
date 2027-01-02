// 移动办公：管理员接入聊天软件、设默认助手、开通群聊；员工取绑定码；「只发链接」的结果页。
// E2E 环境没有配置云端运行时，相关接口用路由拦截代替；页面逻辑、登录和权限都是真的。
import { ADMIN_PW, BASE, api, assert, assertEq, login, newPage, shot, step, tag } from "../lib.mjs";

const json = (route, body, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });

const same = (got, want, what) => assertEq(JSON.stringify(got), JSON.stringify(want), what);

export default async function (t) {
  const admin = await newPage(t);
  const username = `channel-${tag}`;
  const password = "channel-password-12345";
  await login(admin, "admin", ADMIN_PW);
  assertEq((await api(admin, "GET", "/api/admin/channels")).status, 404, "没有云端运行时");
  assertEq((await api(admin, "POST", "/api/admin/users", { username, password })).status, 201, "创建员工");

  const saved = { channel: null, template: null, group: null };
  const data = {
    channels: [],
    templates: [],
    groups: [{ id: 5, channel_id: 1, chat_id: "oc_123", name: "生产群", enabled: false, assets: null }],
    failures: [{ id: 8, channel_id: 1, user_name: "李四", task_id: 12, status: "failed", error: "bot removed", created_at: new Date().toISOString() }],
    options: [{ ref: "conn:3", title: "ERP", kind: "connection" }, { ref: "kb:3", title: "设备手册", kind: "knowledge" }],
    base_url: BASE,
  };
  await admin.route("**/api/admin/channels", (route) => {
    if (route.request().method() === "GET") return json(route, data);
    saved.channel = route.request().postDataJSON();
    const c = { id: 1, platform: "slack", name: saved.channel.name, config: {}, enabled: true, link_only: false, hourly_limit: 60, status: "connected", status_note: "", accounts: 3, secret_set: true, app_token_set: true };
    data.channels = [c];
    return json(route, c);
  });
  await admin.route("**/api/admin/channels/1/test", (route) => json(route, { ok: true, bot: "云助手" }));
  await admin.route("**/api/admin/bot-templates", (route) => {
    saved.template = route.request().postDataJSON();
    data.templates = [{ ...saved.template, id: 2, users: 3 }];
    return json(route, data.templates[0]);
  });
  await admin.route("**/api/admin/channel-groups/5", (route) => {
    saved.group = route.request().postDataJSON();
    Object.assign(data.groups[0], saved.group);
    return json(route, data.groups[0]);
  });

  step("管理员接入 Slack");
  await admin.goto(`${BASE}/admin/settings`);
  const box = admin.locator("[data-channel-settings]");
  await box.getByRole("button", { name: "接入 Slack" }).click();
  const form = box.locator('[data-channel-form="slack"]');
  await form.getByLabel(/Bot Token/).fill("xoxb-test");
  await form.getByLabel(/App Token/).fill("xapp-test");
  await box.scrollIntoViewIfNeeded();
  await box.screenshot({ path: `${process.env.E2E_SHOTS || "shots"}/46-channel-form.png` });
  await form.getByRole("button", { name: "保存" }).click();
  await box.locator('[data-channel="slack"]').getByText("已连接").waitFor();
  same([saved.channel.platform, saved.channel.secret, saved.channel.app_token], ["slack", "xoxb-test", "xapp-test"], "提交的密钥");
  await box.getByRole("button", { name: "测试连接" }).click();
  await admin.getByText("连接正常，机器人是「云助手」").waitFor();

  step("默认助手：完全放行要确认风险；群聊默认什么都不放");
  await box.getByRole("button", { name: "新建默认助手" }).click();
  const tpl = box.locator("[data-template-form]");
  await tpl.getByLabel("名称").fill("云助手");
  await tpl.getByLabel("写操作审批").selectOption("full");
  await tpl.getByRole("button", { name: "保存" }).click();
  await admin.getByRole("alertdialog").getByRole("button", { name: "取消" }).click();
  assertEq(saved.template, null, "没确认风险就不提交");
  await tpl.getByLabel("写操作审批").selectOption("manual");
  await tpl.getByRole("button", { name: "保存" }).click();
  await box.locator('[data-bot-template=""]').getByText("3 人在用").waitFor();
  same([saved.template.assets, saved.template.approval_mode], [null, "manual"], "默认助手");
  await box.locator('[data-channel-group="oc_123"]').getByRole("button", { name: "开通" }).click();
  await box.getByLabel("设备手册").check();
  await box.getByRole("button", { name: "保存" }).click();
  await box.locator('[data-channel-group="oc_123"]').getByText("已开通").waitFor();
  same(saved.group, { enabled: true, assets: ["kb:3"] }, "群的范围");
  await box.screenshot({ path: `${process.env.E2E_SHOTS || "shots"}/46-channel-settings.png` });

  step("员工取绑定码、微信扫码");
  const page = await newPage(t);
  await login(page, username, password);
  const mine = [{ id: 1, platform: "slack", name: "Slack", linked: false, login: false, expired: false }, { id: 2, platform: "wechat", name: "个人微信", linked: false, login: false, expired: false }];
  await page.route("**/api/me/channels", (route) => json(route, { items: mine }));
  await page.route("**/api/me/channels/code", (route) => json(route, { code: "ABCD2345" }));
  await page.route("**/api/me/channels/2/wechat", (route) => json(route, { session: "s0", qr_png: "data:image/gif;base64,R0lGODlhAQABAAAAACH5BAEKAAEALAAAAAABAAEAAAICTAEAOw==" }));
  const polls = [];
  await page.route("**/api/me/channels/2/wechat/poll", (route) => {
    const b = route.request().postDataJSON();
    polls.push(b);
    if (b.code) {
      mine[1].linked = true;
      return json(route, { state: "confirmed" });
    }
    return json(route, { state: "verify", session: "s1" });
  });
  await page.goto(`${BASE}/account`);
  const card = page.locator("[data-chat-accounts]");
  await card.getByRole("button", { name: "生成绑定码" }).click();
  await card.getByText("绑定 ABCD2345").waitFor();
  await card.getByRole("button", { name: "微信扫码" }).click();
  await card.getByLabel("请输入手机上显示的数字").fill("66");
  await card.screenshot({ path: `${process.env.E2E_SHOTS || "shots"}/46-chat-accounts.png` });
  await card.getByRole("button", { name: "提交" }).click();
  await card.locator('[data-chat-account="wechat"]').getByText("已绑定").waitFor();
  same(polls.at(-1), { session: "s1", code: "66" }, "带上最新的会话和数字");

  step("只发链接时的结果页");
  let status = "running";
  await page.route("**/api/runtime/tasks/12", (route) => json(route, { id: 12, status, summary: status === "succeeded" ? "**库存** 20 件" : "", error: "" }));
  await page.route("**/api/runtime/tasks/12/artifacts", (route) => json(route, status === "succeeded" ? [{ id: 3, name: "补货.csv" }] : []));
  await page.goto(`${BASE}/cloud-task/12`);
  await page.getByText("还在处理…").waitFor();
  status = "succeeded";
  await page.getByText("20 件").waitFor();
  assertEq(await page.getByRole("link", { name: "补货.csv" }).getAttribute("href"), "/api/runtime/tasks/12/artifacts/3", "文件链接");
  await shot(page, "46-cloud-task");

  step("手机宽度不横向溢出");
  await admin.setViewportSize({ width: 390, height: 844 });
  await admin.waitForTimeout(300);
  assert(await admin.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), "后台在手机上溢出");
  await box.screenshot({ path: `${process.env.E2E_SHOTS || "shots"}/46-channel-phone.png` });
}
