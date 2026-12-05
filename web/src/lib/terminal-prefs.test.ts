import assert from "node:assert/strict";
import { test } from "node:test";

import { clampFontSize, FONT_SIZE_DEFAULT, FONT_SIZE_MAX, FONT_SIZE_MIN, isSearchEnter, loadFontSize, saveFontSize, termShortcut } from "./terminal-prefs.ts";

/** 内存中的存储；broken 为真时读写都抛出（相当于浏览器禁用了存储）。 */
function memoryStore(broken = false) {
  const m = new Map<string, string>();
  return {
    getItem: (k: string) => {
      if (broken) throw new Error("denied");
      return m.get(k) ?? null;
    },
    setItem: (k: string, v: string) => {
      if (broken) throw new Error("denied");
      m.set(k, v);
    },
  };
}

test("clampFontSize 限制在范围内并取整", () => {
  assert.equal(clampFontSize(15.4), 15);
  assert.equal(clampFontSize(3), FONT_SIZE_MIN);
  assert.equal(clampFontSize(99), FONT_SIZE_MAX);
  assert.equal(clampFontSize(Number.NaN), FONT_SIZE_DEFAULT);
});

test("字号保存在浏览器中，读不到或内容无效时为默认值", () => {
  const s = memoryStore();
  assert.equal(loadFontSize(s), FONT_SIZE_DEFAULT);
  saveFontSize(17, s);
  assert.equal(loadFontSize(s), 17);
  saveFontSize(40, s);
  assert.equal(loadFontSize(s), FONT_SIZE_MAX);
  s.setItem("cc-cluster-term-font-size", "abc");
  assert.equal(loadFontSize(s), FONT_SIZE_DEFAULT);
  const broken = memoryStore(true);
  saveFontSize(17, broken);
  assert.equal(loadFontSize(broken), FONT_SIZE_DEFAULT);
  assert.equal(loadFontSize(undefined), FONT_SIZE_DEFAULT);
});

const key = (k: Partial<KeyboardEvent>) => ({ key: "", code: "", ctrlKey: false, shiftKey: false, altKey: false, metaKey: false, isComposing: false, ...k });

test("termShortcut 只认 Ctrl+Shift+F 与 Ctrl+Shift+Enter", () => {
  assert.equal(termShortcut(key({ key: "F", code: "KeyF", ctrlKey: true, shiftKey: true })), "search");
  assert.equal(termShortcut(key({ key: "Enter", code: "Enter", ctrlKey: true, shiftKey: true })), "focus");
  assert.equal(termShortcut(key({ key: "Enter", code: "NumpadEnter", ctrlKey: true, shiftKey: true })), "focus");
  // 少了或多了修饰键：交给终端中的程序（Ctrl+F、Ctrl+Enter 等）。
  assert.equal(termShortcut(key({ key: "f", code: "KeyF", ctrlKey: true })), null);
  assert.equal(termShortcut(key({ key: "F", code: "KeyF", shiftKey: true })), null);
  assert.equal(termShortcut(key({ key: "F", code: "KeyF", ctrlKey: true, shiftKey: true, altKey: true })), null);
  assert.equal(termShortcut(key({ key: "F", code: "KeyF", ctrlKey: true, shiftKey: true, metaKey: true })), null);
  assert.equal(termShortcut(key({ key: "Enter", ctrlKey: true })), null);
  // Esc 留给程序；输入法组字时不算。
  assert.equal(termShortcut(key({ key: "Escape", code: "Escape" })), null);
  assert.equal(termShortcut(key({ key: "F", code: "KeyF", ctrlKey: true, shiftKey: true, isComposing: true })), null);
});

test("isSearchEnter 不把输入法确认候选字的 Enter 当作查找", () => {
  assert.equal(isSearchEnter({ key: "Enter", isComposing: false, keyCode: 13 }), true);
  assert.equal(isSearchEnter({ key: "Enter", isComposing: true, keyCode: 13 }), false);
  assert.equal(isSearchEnter({ key: "Enter", isComposing: false, keyCode: 229 }), false);
  assert.equal(isSearchEnter({ key: "a", isComposing: false, keyCode: 65 }), false);
});
