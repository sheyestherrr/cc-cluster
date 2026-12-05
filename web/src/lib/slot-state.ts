// 槽位状态的判断、名称与配色：各页共用，同一状态在各处的名称与颜色一致。
import type { Slot, SlotState } from "./api";

type HasState = Pick<Slot, "state">;

/** 各状态的名称。 */
export const stateText: Record<SlotState, string> = {
  ready: "已接线",
  pending: "已接线 · 配置待应用",
  offline: "运行中 · 未接线",
  stopped: "已停止",
  absent: "未创建",
  hold: "手动断网",
  unknown: "状态未知",
};

/** 已接线：有网络。配置待应用（pending）时仍按上次的配置在线。 */
export const isWired = (s: HasState) => s.state === "ready" || s.state === "pending";

/** worker 容器在运行：已接线，或在运行但未接线。 */
export const isRunning = (s: HasState) => isWired(s) || s.state === "offline";

/** 状态圆点的颜色：已接线为绿，手动断网为红，在运行但未接线为黄，其余为灰。 */
export const dotTone = (s: HasState) => (isWired(s) ? "ok" : s.state === "hold" ? "bad" : s.state === "offline" ? "warn" : "");

/** 最近一次自检中未通过的项。槽位未接线时不算：结果属于上一次接线。 */
export const failedChecks = (s: Pick<Slot, "state" | "check">) => (isWired(s) ? (s.check?.items ?? []).filter((i) => i.status === "fail") : []);
