import assert from "node:assert/strict";
import { test } from "node:test";

// 网页终端的连接：用假的 WebSocket 与终端核对回放、补发、输入与重连。先摆好浏览器的全局对象，再加载模块。
const tickets: string[] = [];
let ticketFails = 0;

class FakeWS {
  static all: FakeWS[] = [];
  static OPEN = 1;
  readyState = 0;
  binaryType = "";
  sent: (string | Uint8Array)[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((e: { data: unknown }) => void) | null = null;
  onclose: (() => void) | null = null;
  closed = false;
  url: URL;
  constructor(url: URL) {
    this.url = url;
    FakeWS.all.push(this);
  }
  open() {
    this.readyState = FakeWS.OPEN;
    this.onopen?.();
  }
  text(m: object) {
    this.onmessage?.({ data: JSON.stringify(m) });
  }
  bin(s: string | Uint8Array) {
    const b = typeof s === "string" ? new TextEncoder().encode(s) : s;
    this.onmessage?.({ data: b.buffer.slice(b.byteOffset, b.byteOffset + b.byteLength) });
  }
  send(d: string | Uint8Array) {
    this.sent.push(d);
  }
  close() {
    this.closed = true;
    this.readyState = 3;
  }
  /** 服务端断开。 */
  drop() {
    this.readyState = 3;
    this.onclose?.();
  }
  controls() {
    return this.sent.filter((d): d is string => typeof d === "string").map((d) => JSON.parse(d));
  }
  inputs() {
    return this.sent.filter((d) => typeof d !== "string").map((d) => new TextDecoder().decode(d as Uint8Array));
  }
}

const docListeners: Record<string, () => void> = {};
const fake: Record<string, unknown> = {
  window: {
    location: { hash: "#token=abc", pathname: "/", search: "", href: "http://127.0.0.1:7878/#/terminal", protocol: "http:" },
    setTimeout: (fn: () => void, ms: number) => setTimeout(fn, Math.min(ms, 5)),
    setInterval: () => 0,
  },
  document: {
    visibilityState: "visible",
    addEventListener: (k: string, fn: () => void) => void (docListeners[k] = fn),
    removeEventListener: (k: string) => void delete docListeners[k],
  },
  localStorage: { getItem: () => null, setItem: () => {} },
  history: { replaceState: () => {} },
  WebSocket: FakeWS,
  fetch: async (url: string) => {
    if (ticketFails > 0) {
      ticketFails--;
      return Response.json({ error: "终端 t1 不存在或已结束" }, { status: 400 });
    }
    const t = `tk${tickets.length + 1}`;
    tickets.push(url);
    return Response.json({ data: { ticket: t } });
  },
};
for (const [name, value] of Object.entries(fake)) {
  Object.defineProperty(globalThis, name, { value, configurable: true, writable: true });
}

const { TerminalStream } = await import("./terminal-stream.ts");

/** 假的终端：记下写入的内容与清空，写入在下一轮事件循环中完成。 */
function fakeTerm() {
  const t = {
    out: [] as string[],
    writes: [] as number[],
    data: null as ((d: string) => void) | null,
    write(b: Uint8Array, cb: () => void) {
      t.writes.push(b.length);
      t.out.push(new TextDecoder().decode(b));
      setImmediate(cb);
    },
    reset() {
      t.out.push("<reset>");
    },
    onData(fn: (d: string) => void) {
      t.data = fn;
      return { dispose() {} };
    },
    onBinary() {
      return { dispose() {} };
    },
  };
  return t;
}

const tick = () => new Promise((r) => setTimeout(r, 20));
const last = () => FakeWS.all[FakeWS.all.length - 1];

test("首次连接回放，回放期间不发送输入；之后补发、输入与重连", async () => {
  const term = fakeTerm();
  const states: string[] = [];
  const s = new TerminalStream("t1", term as never, (st) => states.push(st));
  s.resize(30, 100);
  await tick();
  let ws = last();
  assert.match(ws.url.toString(), /^ws:\/\/127\.0\.0\.1:7878\/api\/terminals\/t1\/ws\?ticket=tk1&from=-1$/);
  ws.open();
  ws.text({ type: "hello", mode: "replay", pos: 0 });
  ws.bin("history-");
  term.data?.("x"); // 回放中：终端对历史中的查询作答，不能送进程序
  ws.bin("more");
  ws.text({ type: "live" });
  await tick();
  assert.deepEqual(term.out, ["<reset>", "history-", "more"]);
  assert.deepEqual(ws.inputs(), []);
  // 回放结束：发送尺寸；回放没有缺开头，不请求重绘。
  assert.deepEqual(ws.controls(), [{ type: "resize", rows: 30, cols: 100 }]);
  assert.equal(states[states.length - 1], "live");

  // 同一轮事件循环中的输入合并成一帧。
  term.data?.("l");
  term.data?.("s\r");
  await tick();
  assert.deepEqual(ws.inputs(), ["ls\r"]);
  // 尺寸不变时不重复发送。
  s.resize(30, 100);
  assert.equal(ws.controls().length, 1);

  // 断线：带着已写入的位置重新连接，服务端只补发缺少的部分，不清空画面。
  ws.drop();
  assert.equal(states[states.length - 1], "reconnecting");
  await tick();
  ws = last();
  assert.match(ws.url.toString(), /ticket=tk2&from=12$/);
  ws.open();
  ws.text({ type: "hello", mode: "delta", pos: 12 });
  ws.bin("new");
  ws.text({ type: "live" });
  await tick();
  assert.deepEqual(term.out, ["<reset>", "history-", "more", "new"]);
  assert.deepEqual(ws.controls(), [{ type: "resize", rows: 30, cols: 100 }]);

  // 程序结束：给出退出码，不再重连。
  ws.text({ type: "exit", code: 3 });
  await tick();
  const n = FakeWS.all.length;
  ws.drop();
  await tick();
  assert.equal(FakeWS.all.length, n);
  assert.equal(states[states.length - 1], "ended");
  s.dispose();
});

test("回放缺了开头时请程序重绘；大块输出分块写入", async () => {
  const term = fakeTerm();
  const s = new TerminalStream("t2", term as never, () => {});
  s.resize(24, 80);
  await tick();
  const ws = last();
  ws.open();
  ws.text({ type: "hello", mode: "replay", pos: 5000 });
  ws.bin(new Uint8Array(40 * 1024).fill(65));
  ws.text({ type: "live" });
  await tick();
  assert.deepEqual(term.writes, [16384, 16384, 8192]);
  assert.deepEqual(ws.controls(), [{ type: "resize", rows: 24, cols: 80 }, { type: "redraw" }]);
  s.dispose();
});

test("终端已不存在时不再重试，给出原因", async () => {
  const term = fakeTerm();
  let final: { st: string; error?: string } = { st: "" };
  ticketFails = 1;
  const n = FakeWS.all.length;
  const s = new TerminalStream("t3", term as never, (st, info) => (final = { st, error: info?.error }));
  await tick();
  await tick();
  assert.equal(FakeWS.all.length, n);
  assert.deepEqual(final, { st: "ended", error: "终端 t1 不存在或已结束" });
  s.dispose();
});
