import assert from "node:assert/strict";
import { test } from "node:test";

import type { NodeInfo, Slot, Sub } from "./api";
import { hasExit, loadOnboardingHidden, onboardingDone, onboardingSteps, saveOnboardingHidden } from "./onboarding.ts";

/** 内存中的存储；broken 为真时读写都抛出（相当于浏览器禁用了存储）。 */
function memoryStore(broken = false) {
  const m = new Map<string, string>();
  return {
    getItem(k: string) {
      if (broken) throw new Error("denied");
      return m.get(k) ?? null;
    },
    setItem(k: string, v: string) {
      if (broken) throw new Error("denied");
      m.set(k, v);
    },
  };
}

const node = (role: "landing" | "transit", direct = false) => ({ id: role, role, direct }) as unknown as NodeInfo;
const sub = { id: "air" } as unknown as Sub;
const slot = (claude: boolean) => ({ id: "work", claude_installed: claude }) as unknown as Slot;

test("出口：自己的落地或订阅才算；中转、订阅节点登记的专用落地不算", () => {
  assert.equal(hasExit({ nodes: [], subs: [] }), false);
  assert.equal(hasExit({ nodes: [node("transit")], subs: [] }), false);
  assert.equal(hasExit({ nodes: [node("landing", true)], subs: [] }), false);
  assert.equal(hasExit({ nodes: [node("landing")], subs: [] }), true);
  assert.equal(hasExit({ nodes: [], subs: [sub] }), true);
});

test("三步依次完成", () => {
  const empty = onboardingSteps({ nodes: [], subs: [], slots: [] });
  assert.deepEqual(empty, { exit: false, slot: false, claude: false });
  assert.equal(onboardingDone(empty), false);

  assert.deepEqual(onboardingSteps({ nodes: [node("landing")], subs: [], slots: [] }), { exit: true, slot: false, claude: false });
  assert.deepEqual(onboardingSteps({ nodes: [node("landing")], subs: [], slots: [slot(false)] }), { exit: true, slot: true, claude: false });

  const done = onboardingSteps({ nodes: [node("landing")], subs: [], slots: [slot(false), slot(true)] });
  assert.deepEqual(done, { exit: true, slot: true, claude: true });
  assert.equal(onboardingDone(done), true);
});

test("已有槽位时出口一步算完成：以订阅节点为出口后删除了订阅", () => {
  assert.deepEqual(onboardingSteps({ nodes: [node("landing", true)], subs: [], slots: [slot(false)] }), { exit: true, slot: true, claude: false });
});

test("不再显示：记在浏览器中，存储不可用时按未选择", () => {
  const s = memoryStore();
  assert.equal(loadOnboardingHidden(s), false);
  saveOnboardingHidden(s);
  assert.equal(loadOnboardingHidden(s), true);

  const broken = memoryStore(true);
  saveOnboardingHidden(broken);
  assert.equal(loadOnboardingHidden(broken), false);
  assert.equal(loadOnboardingHidden(undefined), false);
});
