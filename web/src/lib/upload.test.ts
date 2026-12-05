import assert from "node:assert/strict";
import { test } from "node:test";

import { hasFiles, pastedFiles, pasteName, pathsText } from "./upload.ts";

const file = (name: string, type: string) => ({ name, type }) as File;

test("拖入的内容中有文件", () => {
  assert.equal(hasFiles({ types: ["Files"] }), true);
  assert.equal(hasFiles({ types: ["text/plain", "text/uri-list"] }), false);
  assert.equal(hasFiles(null), false);
});

test("粘贴：只有文件时上传，有文字时照常粘贴文字", () => {
  const shot = file("image.png", "image/png");
  assert.deepEqual(pastedFiles({ types: ["Files"], files: [shot] }), [shot]);
  // 从网页复制的图片：带 HTML，没有纯文本。
  assert.deepEqual(pastedFiles({ types: ["text/html", "Files"], files: [shot] }), [shot]);
  assert.equal(pastedFiles({ types: ["text/plain", "Files"], files: [shot] }), null);
  assert.equal(pastedFiles({ types: ["text/plain"], files: [] }), null);
  assert.equal(pastedFiles({ types: [], files: [] }), null);
  assert.equal(pastedFiles(null), null);
});

test("粘贴的截图按时间命名，有名称的文件保留原名", () => {
  const now = new Date(2026, 11, 5, 9, 3, 7);
  assert.equal(pasteName(file("image.png", "image/png"), now), "paste-20261205-090307.png");
  assert.equal(pasteName(file("", "image/jpeg"), now), "paste-20261205-090307.jpg");
  assert.equal(pasteName(file("Image.PNG", "image/png"), now), "paste-20261205-090307.png");
  assert.equal(pasteName(file("diagram.png", "image/png"), now), "diagram.png");
  assert.equal(pasteName(file("notes.pdf", "application/pdf"), now), "notes.pdf");
  assert.equal(pasteName(file("", ""), now), "paste");
});

test("路径以空格分隔，末尾留空格", () => {
  assert.equal(pathsText(["/home/u/uploads/a.png"]), "/home/u/uploads/a.png ");
  assert.equal(pathsText(["/h/a.png", "/h/b.png"]), "/h/a.png /h/b.png ");
});
