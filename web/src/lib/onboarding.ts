// 总览页“开始使用”引导的三步：添加出口 → 新建槽位 → 打开终端。各步是否完成取自集群的现状，换浏览器结果相同；
// 使用者选择“不再显示”时记在浏览器中。本项目自己写的。
import type { State } from "./api";

const HIDDEN_KEY = "cc-cluster-onboarding-hidden";

type Store = Pick<Storage, "getItem" | "setItem">;

/** 引导中可直接打开的对话框：添加节点、添加订阅、新建槽位。 */
export type AddKind = "node" | "sub" | "slot";

/** 各对话框所在的页面。 */
export const ADD_PAGE = { node: "network", sub: "subs", slot: "slots" } as const satisfies Record<AddKind, string>;

/** 已有可用作槽位出口的节点：自己的落地，或订阅（可用其中的节点）。新建槽位的前提。 */
export function hasExit(state: Pick<State, "nodes" | "subs">): boolean {
  return state.nodes.some((n) => n.role === "landing" && !n.direct) || state.subs.length > 0;
}

export interface Steps {
  exit: boolean;
  slot: boolean;
  /** 有槽位已安装 Claude Code。 */
  claude: boolean;
}

export function onboardingSteps(state: Pick<State, "nodes" | "subs" | "slots">): Steps {
  return {
    exit: hasExit(state) || state.slots.length > 0,
    slot: state.slots.length > 0,
    claude: state.slots.some((s) => s.claude_installed),
  };
}

export function onboardingDone(s: Steps): boolean {
  return s.exit && s.slot && s.claude;
}

/** 使用者是否选择过“不再显示”；读取失败时按未选择。 */
export function loadOnboardingHidden(store: Store | undefined = globalThis.localStorage): boolean {
  try {
    return store?.getItem(HIDDEN_KEY) === "1";
  } catch {
    return false;
  }
}

/** 记住“不再显示”；写不了（如浏览器禁用了存储）时只在本次有效。 */
export function saveOnboardingHidden(store: Store | undefined = globalThis.localStorage): void {
  try {
    store?.setItem(HIDDEN_KEY, "1");
  } catch {
    // 只在本次有效
  }
}
