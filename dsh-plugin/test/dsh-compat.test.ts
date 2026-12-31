import assert from "node:assert/strict";
import { test } from "node:test";
import { Context } from "@deepseek-ai/cordis";
import { remoteMethods } from "@deepseek-ai/dsh-typert-protocol";
import { DshEEClientService } from "../src/brand.js";
import { remoteServiceKey, subService } from "../src/host-session.js";

test("远程服务名：DSH 0.4 是 remote:dshEE，更早是 remote.dshEE", () => {
  const ctxWith = (key: string) => ({ get: (name: string) => (name === key ? {} : undefined) });
  assert.equal(remoteServiceKey(ctxWith("remote:dshEE")), "remote:dshEE");
  assert.equal(remoteServiceKey(ctxWith("remote.dshEE")), "remote.dshEE");
});

test("后端服务带网关要的 typertRemote 绑定和方法标记", async () => {
  const root = new Context();
  let service: any;
  await root.plugin({ name: "t", apply: (ctx: any) => {
    service = new DshEEClientService(ctx, {} as any);
  } } as any);
  assert.equal(service.typertRemote.serviceKey, "dshEE");
  assert.equal(service.typertRemote.namespace, "dshEE");
  assert.ok(remoteMethods(service).some((item) => item.method === "overview"));
});

test("子服务：0.4 读「父:子」，旧版读父服务的字段，读不到或抛错都返回空", () => {
  const status = { getSnapshot: () => new Map() };
  const strict = { get sessionStatus(): any { throw new Error('cannot get property "uiSession:sessionStatus" without inject'); } };
  assert.equal(subService({ get: (n: string) => (n === "uiSession:sessionStatus" ? status : strict) }, "uiSession", "sessionStatus"), status);
  assert.equal(subService({ get: (n: string) => (n === "uiSession" ? { sessionStatus: status } : undefined) }, "uiSession", "sessionStatus"), status);
  assert.equal(subService({ get: (n: string) => (n === "uiSession" ? strict : undefined) }, "uiSession", "sessionStatus"), undefined);
  assert.equal(subService({ conversation: { input: status } }, "conversation", "input"), status);
  assert.equal(subService({}, "conversation", "input"), undefined);
});
