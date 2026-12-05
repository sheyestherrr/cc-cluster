// 网页终端的偏好与快捷键。字号保存在浏览器中，所有终端共用。快捷键只用浏览器与终端中的程序都不使用的组合，
// 由页面在捕获阶段先处理，不交给终端。本项目自己写的。

export const FONT_SIZE_DEFAULT = 14;
export const FONT_SIZE_MIN = 10;
export const FONT_SIZE_MAX = 22;
const FONT_SIZE_KEY = "cc-cluster-term-font-size";

type Store = Pick<Storage, "getItem" | "setItem">;

/** 把字号限制在可用的范围内；不是数字时为默认值。 */
export function clampFontSize(n: number): number {
  if (!Number.isFinite(n)) return FONT_SIZE_DEFAULT;
  return Math.min(FONT_SIZE_MAX, Math.max(FONT_SIZE_MIN, Math.round(n)));
}

/** 读取保存的字号；没有保存或读取失败时为默认值。 */
export function loadFontSize(store: Store | undefined = globalThis.localStorage): number {
  try {
    const v = store?.getItem(FONT_SIZE_KEY);
    return v ? clampFontSize(Number(v)) : FONT_SIZE_DEFAULT;
  } catch {
    return FONT_SIZE_DEFAULT;
  }
}

/** 保存字号；写不了（如浏览器禁用了存储）时只在本次有效。 */
export function saveFontSize(n: number, store: Store | undefined = globalThis.localStorage): void {
  try {
    store?.setItem(FONT_SIZE_KEY, String(clampFontSize(n)));
  } catch {
    // 只在本次有效
  }
}

export type TermShortcut = "search" | "focus";

type Keys = Pick<KeyboardEvent, "key" | "code" | "ctrlKey" | "shiftKey" | "altKey" | "metaKey" | "isComposing">;

/** 终端页的快捷键：Ctrl+Shift+F 在输出中搜索，Ctrl+Shift+Enter 进入或退出专注模式。输入法组字时不算。 */
export function termShortcut(e: Keys): TermShortcut | null {
  if (e.isComposing || !e.ctrlKey || !e.shiftKey || e.altKey || e.metaKey) return null;
  if (e.code === "KeyF") return "search";
  if (e.key === "Enter") return "focus";
  return null;
}

/** 搜索框中按下的是否为用于查找的 Enter：输入法以 Enter 确认候选字时不算（Safari 中这个 Enter 的 keyCode 为 229）。 */
export function isSearchEnter(e: Pick<KeyboardEvent, "key" | "isComposing" | "keyCode">): boolean {
  return e.key === "Enter" && !e.isComposing && e.keyCode !== 229;
}
