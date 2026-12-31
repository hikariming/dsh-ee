import assert from "node:assert/strict";
import { test } from "node:test";
import { applicationStatus, createSessionSnapshotAdapter, onSessionIdle, visibleAppStatus } from "../src/session-status.js";

test("待决定优先于工作中，子代理待决定也聚合到应用", () => {
  const snapshot = { byId: {
    parent: { running: true, pendingInteraction: { kind: "question" } },
    child: { parentId: "parent", running: true },
  } };
  assert.equal(applicationStatus(snapshot, "parent"), "need");
  const childPending = { byId: { parent: { running: true }, child: { parentId: "parent", pendingInteraction: { kind: "approval" } } } };
  assert.equal(applicationStatus(childPending, "parent"), "need");
});

test("子代理工作中为蓝，本轮结束为灰且不代表成功", () => {
  const busy = { byId: { parent: {}, child: { parentId: "parent", running: true } } };
  assert.equal(applicationStatus(busy, "parent"), "busy");
  const done = { byId: { parent: { completed: true } } };
  assert.equal(applicationStatus(done, "parent"), "done");
  assert.equal(applicationStatus({ byId: {} }, "deleted"), undefined);
});

test("运行到结束产生 done，点开后消失，下次运行可再次出现", () => {
  const adapt = createSessionSnapshotAdapter();
  const seen = new Set<string>();
  let snapshot = adapt({ phase: "ready", byId: { app: { running: true } } });
  assert.equal(visibleAppStatus(applicationStatus(snapshot, "app"), "app", seen), "busy");
  snapshot = adapt({ phase: "ready", byId: { app: { running: false } } });
  assert.equal(visibleAppStatus(applicationStatus(snapshot, "app"), "app", seen), "done");
  seen.add("app");
  assert.equal(visibleAppStatus(applicationStatus(snapshot, "app"), "app", seen), undefined);
  snapshot = adapt({ phase: "ready", byId: { app: { running: true } } });
  assert.equal(visibleAppStatus(applicationStatus(snapshot, "app"), "app", seen), "busy");
  snapshot = adapt({ phase: "ready", byId: { app: { running: false } } });
  assert.equal(visibleAppStatus(applicationStatus(snapshot, "app"), "app", seen), "done");
});

test("AI 干完一轮活通知一次；换会话、没在跑时不通知", () => {
  let running = false, current = "a", count = 0;
  const listeners = new Set<() => void>();
  const sessions = { getSnapshot: () => ({ byId: { a: { running }, b: { running: false } } }), subscribe: (fn: () => void) => { listeners.add(fn); return () => listeners.delete(fn); } };
  const emit = () => { for (const fn of listeners) fn(); };
  const off = onSessionIdle(sessions, undefined, () => current, () => { count++; });
  emit(); assert.equal(count, 0);
  running = true; emit(); emit(); assert.equal(count, 0);
  running = false; emit(); emit(); assert.equal(count, 1);
  running = true; emit(); current = "b"; emit(); assert.equal(count, 1, "切到别的会话不算干完");
  off(); assert.equal(listeners.size, 0);
});
