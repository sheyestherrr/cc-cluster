import assert from "node:assert/strict";
import { test } from "node:test";

import type { SlotCheck } from "./api";
import { failedChecks } from "./slot-state.ts";

const check: SlotCheck = {
  at: "2026-12-05T08:00:00Z",
  duration: 6,
  items: [
    { key: "route", name: "路由只进核心", status: "pass", detail: "" },
    { key: "udp", name: "UDP", status: "fail", detail: "收到应答" },
    { key: "tz", name: "时区与语言", status: "unverified", detail: "" },
  ],
};

test("已接线时列出未通过的项，未验证的不算", () => {
  assert.deepEqual(failedChecks({ state: "ready", check }).map((i) => i.key), ["udp"]);
  assert.deepEqual(failedChecks({ state: "pending", check }).map((i) => i.key), ["udp"]);
});

test("未接线或没有自检结果时为空", () => {
  assert.deepEqual(failedChecks({ state: "stopped", check }), []);
  assert.deepEqual(failedChecks({ state: "hold", check }), []);
  assert.deepEqual(failedChecks({ state: "ready" }), []);
});
