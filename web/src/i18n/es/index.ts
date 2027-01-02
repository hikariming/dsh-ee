import type zh from "../zh";
import type { Messages } from "../types";
import common from "./common";
import config from "./config";
import infra from "./infra";
import ops from "./ops";
import llm_admin from "./llm-admin";
import menus_admin from "./menus-admin";
import access from "./access";
import landing from "./landing";
import distribution from "./distribution";
import market from "./market";
import portal from "./portal";
import keys from "./keys";
import auth from "./auth";
import registry from "./registry";
import audit from "./audit";
import hub from "./hub";
import tokens from "./tokens";
import onboarding from "./onboarding";
import getStarted from "./get-started";
import knowledge from "./knowledge";
import build from "./build";
import sso from "./sso";
import requests from "./requests";
import studio from "./studio";
import appGuide from "./app-guide";
import { sharedCredentials } from "./shared-credentials";
import apiErrors from "./api-errors";
import ext from "./ext";
import signingKeys from "./signing-keys";
import directory from "./directory";
import devdocs from "./devdocs";
import embed from "./embed";
import expertCenter from "./expert-center";
import { runtime } from "../en/runtime";
import { approval } from "../en/approval";
import { workflow } from "../en/workflow";
import { connScript } from "../en/conn-script";
import { botChat } from "../en/bot-chat";
import { channels } from "../en/channels";

export default {
  ...common,
  sharedCredentials,
  apiErrors,
  ...config,
  ...infra,
  ...ops,
  ...llm_admin,
  ...menus_admin,
  ...access,
  ...landing,
  ...distribution,
  ...market,
  ...portal,
  ...keys,
  ...auth,
  ...registry,
  ...audit,
  ...hub,
  ...tokens,
  ...onboarding,
  ...knowledge,
  ...getStarted,
  ...build,
  ...sso,
  ...requests,
  ...studio,
  ...appGuide,
  ...ext,
  ...signingKeys,
  ...directory,
  ...devdocs,
  ...embed,
  ...expertCenter,
  runtime,
  botChat,
  channels,
  approval,
  workflow,
  connScript,
} satisfies Messages<typeof zh>;
