import assert from "node:assert/strict";
import { test } from "node:test";
import { createInventoryReporter, inventoryFromBundles, sourceKind } from "../src/plugin-inventory.js";

test("来源类别：官方、npm 源、git、本地路径、URL，不带出来源原文", () => {
  assert.equal(sourceKind({ official: true, source: "/Users/me/x" }), "official");
  assert.equal(sourceKind({ installed: true }), "registry");
  assert.equal(sourceKind({ source: "@company/tool@^1.0.0" }), "registry");
  assert.equal(sourceKind({ source: "community-x@2.0.0", update: "registry" }), "registry");
  assert.equal(sourceKind({ source: "git+https://git.example.com/a/b.git#abc", update: "git" }), "git");
  assert.equal(sourceKind({ source: "github:me/plugin" }), "git");
  assert.equal(sourceKind({ source: "/Users/me/dev/plugin" }), "path");
  assert.equal(sourceKind({ source: "file:../plugin" }), "path");
  assert.equal(sourceKind({ source: "C:\\work\\plugin" }), "path");
  assert.equal(sourceKind({ source: "https://ee.example.com/npm/x/-/x-1.0.0.tgz" }), "url");
  assert.equal(sourceKind({ source: "workspace:*" }), "other");
});

test("清单只含装了或启用了的插件，去重、排序，不含来源原文", () => {
  const list = inventoryFromBundles([
    { name: "zeta", version: "1.0.0", installed: true, enabled: true, source: "/secret/path/zeta" },
    { name: "catalog-only", official: true, installed: false, enabled: false },
    { name: "@deepseek-ai/shipped", version: "0.9.0", official: true, installed: false, enabled: true },
    { name: "zeta", version: "9.9.9", installed: true },
    { name: "alpha", installed: true, enabled: false },
  ]);
  assert.deepEqual(list, [
    { name: "@deepseek-ai/shipped", version: "0.9.0", enabled: true, official: true, source_kind: "official" },
    { name: "alpha", version: "", enabled: false, official: false, source_kind: "registry" },
    { name: "zeta", version: "1.0.0", enabled: true, official: false, source_kind: "path" },
  ]);
  assert.ok(!JSON.stringify(list).includes("/secret/path"));
});

function harness(statuses: number[] = [], reply: () => unknown = () => ({ ok: true })) {
  let clock = 0;
  let bundles: any[] = [{ name: "a", version: "1.0.0", installed: true, enabled: true }];
  const posts: any[] = [];
  const ctx = { get: (n: string) => (n === "pluginManager" ? { listBundles: async () => bundles } : undefined) } as any;
  const http = {
    fetch: async (path: string, init: any) => {
      assert.equal(path, "/api/dsh/plugin-inventory");
      assert.equal(init.method, "POST");
      posts.push(JSON.parse(init.body));
      return { ok: (statuses[0] ?? 200) < 300, status: statuses.shift() ?? 200, json: async () => reply() } as unknown as Response;
    },
  } as any;
  const reporter = createInventoryReporter(ctx, http, { refreshMs: 1000, checkMs: 100, unsupportedBackoffMs: 5000, now: () => clock });
  return {
    reporter, posts,
    advance: (ms: number) => { clock += ms; },
    setBundles: (b: any[]) => { bundles = b; },
  };
}

test("清单变了马上报，没变按间隔重报，读取有节流", async () => {
  const h = harness();
  assert.equal(await h.reporter.tick(), "sent");
  assert.equal(h.posts.length, 1);
  assert.deepEqual(h.posts[0].plugins.map((p: any) => p.name), ["a"]);

  h.advance(50);
  assert.equal(await h.reporter.tick(), "skipped", "两次读取间隔太短");
  h.advance(100);
  assert.equal(await h.reporter.tick(), "skipped", "清单没变、还没到重报时间");

  h.setBundles([{ name: "a", version: "1.1.0", installed: true, enabled: true }]);
  assert.equal(await h.reporter.tick(true), "sent", "强制检查时清单变了马上报");
  assert.equal(h.posts[1].plugins[0].version, "1.1.0");

  h.advance(1000);
  assert.equal(await h.reporter.tick(), "sent", "到了重报时间，没变也报");
  assert.equal(h.posts.length, 3);
});

test("上报失败下次重试；服务端没有这个接口就暂停一段时间", async () => {
  const failed = harness([500]);
  assert.equal(await failed.reporter.tick(), "failed");
  failed.advance(100);
  assert.equal(await failed.reporter.tick(), "sent", "失败后不记成已报，下次重试");

  const old = harness([404]);
  assert.equal(await old.reporter.tick(), "failed");
  old.advance(4000);
  assert.equal(await old.reporter.tick(true), "skipped", "旧服务端：暂停期间不再请求");
  assert.equal(old.posts.length, 1);
  old.advance(1000);
  assert.equal(await old.reporter.tick(), "sent");
});

test("没有插件管理接口时什么都不做", async () => {
  const reporter = createInventoryReporter({ get: () => undefined } as any, { fetch: async () => assert.fail("不应请求") } as any);
  assert.equal(await reporter.tick(true), "skipped");
});

test("记下服务端认出的私装插件；有私装时更快重报，上架后提醒自动消失", async () => {
  let unmanaged: unknown = ["a", 1];
  const h = harness([], () => ({ ok: true, unmanaged }));
  const reporter = h.reporter;
  assert.deepEqual(reporter.unmanaged(), []);
  await reporter.tick();
  assert.deepEqual(reporter.unmanaged(), ["a"]);
  unmanaged = undefined; // 服务端这次没查出来
  h.advance(1000);
  await reporter.tick();
  assert.deepEqual(reporter.unmanaged(), ["a"], "没有结果时保留上次的");
  unmanaged = [];
  h.advance(1000);
  await reporter.tick();
  assert.deepEqual(reporter.unmanaged(), []);
  unmanaged = ["a"];
  reporter.reset();
  assert.equal(await reporter.tick(true), "sent", "换了服务端后清单没变也要重报");
  assert.deepEqual(reporter.unmanaged(), ["a"]);
  reporter.reset();
  assert.deepEqual(reporter.unmanaged(), []);

  let clock = 0;
  let posts = 0;
  const fast = createInventoryReporter(
    { get: () => ({ listBundles: async () => [{ name: "a", installed: true }] }) } as any,
    { fetch: async () => ({ ok: true, status: 200, json: async () => ({ unmanaged: posts++ ? [] : ["a"] }) }) } as any,
    { refreshMs: 1000, unmanagedRefreshMs: 200, checkMs: 0, now: () => clock },
  );
  await fast.tick();
  clock = 200;
  assert.equal(await fast.tick(), "sent", "有私装插件时按短间隔重报");
  assert.deepEqual(fast.unmanaged(), []);
  clock = 400;
  assert.equal(await fast.tick(), "skipped", "没有私装插件后恢复长间隔");
});
