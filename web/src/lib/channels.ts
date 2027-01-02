import { request } from "./api";
import type { ApprovalMode } from "./bot-chat";

export const PLATFORMS = ["feishu", "slack", "wecom", "dingtalk", "wechat"] as const;
export type Platform = (typeof PLATFORMS)[number];

export interface Channel {
  id: number;
  platform: Platform;
  name: string;
  config: { app_id?: string; corp_id?: string; region?: string };
  enabled: boolean;
  link_only: boolean;
  hourly_limit: number;
  status: "off" | "connecting" | "connected" | "error";
  status_note: string;
  accounts: number;
  secret_set: boolean;
  app_token_set: boolean;
  problem?: string;
}

/** 提交用；密钥留空表示不改。 */
export interface ChannelInput {
  platform: Platform;
  name: string;
  app_id: string;
  corp_id: string;
  region: string;
  secret: string;
  app_token: string;
  enabled: boolean;
  link_only: boolean;
  hourly_limit: number;
}

export interface ChannelGroup {
  id: number;
  channel_id: number;
  chat_id: string;
  name: string;
  enabled: boolean;
  assets: string[] | null;
}

export interface BotTemplate {
  id: number;
  name: string;
  prompt: string;
  department: string;
  approval_mode: ApprovalMode;
  approval_rules: string[];
  assets: string[] | null;
  enabled: boolean;
  users: number;
}

export interface ScopeOption {
  ref: string;
  title: string;
  kind: "connection" | "knowledge";
}

export interface ChannelFailure {
  id: number;
  channel_id: number;
  user_name: string;
  task_id: number;
  status: "failed" | "held";
  error: string;
  created_at: string;
}

export interface ChannelOverview {
  channels: Channel[];
  groups: ChannelGroup[];
  failures: ChannelFailure[];
  templates: BotTemplate[];
  options: ScopeOption[];
  base_url: string;
}

export interface MyChannel {
  id: number;
  platform: Platform;
  name: string;
  linked: boolean;
  login: boolean;
  expired: boolean;
  problem?: string;
}

const admin = "/api/admin";
const me = "/api/me/channels";

export const channelApi = {
  overview: () => request<ChannelOverview>("GET", `${admin}/channels`),
  save: (id: number, c: ChannelInput) => request<Channel>(id ? "PUT" : "POST", id ? `${admin}/channels/${String(id)}` : `${admin}/channels`, c),
  remove: (id: number) => request<void>("DELETE", `${admin}/channels/${String(id)}`),
  test: (id: number) => request<{ bot?: string }>("POST", `${admin}/channels/${String(id)}/test`, {}),
  saveGroup: (id: number, enabled: boolean, assets: string[] | null) => request<ChannelGroup>("PUT", `${admin}/channel-groups/${String(id)}`, { enabled, assets }),
  retry: (id: number) => request<void>("POST", `${admin}/channel-outbox/${String(id)}/retry`, {}),
  saveTemplate: (t: BotTemplate, confirmFullAccess: boolean) => {
    const { id, users: _users, ...body } = t;
    return request<BotTemplate>(id ? "PUT" : "POST", id ? `${admin}/bot-templates/${String(id)}` : `${admin}/bot-templates`, { ...body, confirm_full_access: confirmFullAccess });
  },

  mine: () => request<{ items: MyChannel[] }>("GET", me).then((x) => x.items),
  code: () => request<{ code: string }>("POST", `${me}/code`, {}),
  unlink: (id: number) => request<void>("DELETE", `${me}/${String(id)}`),
  wechatStart: (id: number) => request<{ session: string; qr_png: string }>("POST", `${me}/${String(id)}/wechat`, {}),
  wechatPoll: (id: number, session: string, code: string) =>
    request<{ state: "wait" | "scanned" | "verify" | "expired" | "linked" | "confirmed"; session?: string }>("POST", `${me}/${String(id)}/wechat/poll`, { session, code }),
};
