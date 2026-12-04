// 网页终端的连接。
//
// 先用访问令牌换一张一次性的票据，再建立 WebSocket。下行的二进制帧是终端输出，文本帧是控制消息；上行的二进制帧是键盘输入。
// 终端由网页进程持有：断线、页面隐藏时只是不再显示，重新连接时带上已写入终端的位置，服务端只补发缺少的部分；
// 超出其缓冲时整屏回放。回放期间不接受输入，避免终端对历史中的查询（光标位置、设备属性）作答后把答案送进程序。
import type { IDisposable, Terminal } from "@xterm/xterm";
import { api, ApiError, errorText } from "./api.ts";

export type StreamState = "connecting" | "live" | "reconnecting" | "paused" | "ended";

export interface StreamInfo {
  /** 程序结束时的退出码。 */
  code?: number;
  /** 无法连接或终端已不存在的原因。 */
  error?: string;
}

/** 每次交给 xterm 的上限：按回调分块写入，大量输出时页面仍能响应。 */
const CHUNK = 16 * 1024;
/** 已收到、尚未写入终端的输出超过这个大小时断开重连，由服务端补发或回放。 */
const BACKLOG_LIMIT = 10 * 1024 * 1024;
/** 心跳间隔；超过这个时间加上 PONG_TIMEOUT_MS 仍未收到应答时视为断线。 */
const PING_MS = 10_000;
const PONG_TIMEOUT_MS = 8_000;
const RETRY_MS = [500, 1000, 2000, 4000, 8000];

type Item = { kind: "data"; b: Uint8Array } | { kind: "reset" } | { kind: "live" } | { kind: "exit"; code?: number };

export class TerminalStream {
  private ws: WebSocket | null = null;
  /** 已交给终端的输出在服务端的位置；-1 表示还没有收到过。 */
  private pos = -1;
  private queue: Item[] = [];
  private queued = 0;
  private writing = false;
  /** 正在整屏回放：不接受输入，结束后请程序重绘。 */
  private replaying = false;
  /** 这次回放缺了开头（服务端只保留最近的输出）。 */
  private partial = false;
  private pending = "";
  private flushQueued = false;
  private rows = 0;
  private cols = 0;
  private sentSize = "";
  private lastPong = 0;
  private heartbeat = 0;
  private retryTimer = 0;
  private retry = 0;
  private done = false;
  private readonly encoder = new TextEncoder();
  private readonly subs: IDisposable[];
  private readonly id: string;
  private readonly term: Terminal;
  private readonly onState: (s: StreamState, info?: StreamInfo) => void;

  constructor(id: string, term: Terminal, onState: (s: StreamState, info?: StreamInfo) => void) {
    this.id = id;
    this.term = term;
    this.onState = onState;
    this.subs = [term.onData((d) => this.input(d)), term.onBinary((d) => this.inputBinary(d))];
    document.addEventListener("visibilitychange", this.onVisibility);
    void this.connect();
  }

  /** 终端的行列数改变时调用；与上次发送的相同时不发送。 */
  resize(rows: number, cols: number) {
    this.rows = rows;
    this.cols = cols;
    this.sendSize();
  }

  dispose() {
    this.done = true;
    this.drop();
    clearTimeout(this.retryTimer);
    document.removeEventListener("visibilitychange", this.onVisibility);
    for (const s of this.subs) s.dispose();
  }

  private onVisibility = () => {
    if (this.done) return;
    if (document.visibilityState === "hidden") {
      // 页面隐藏时断开，不再接收输出；容器内的程序不受影响。
      this.drop();
      clearTimeout(this.retryTimer);
      this.onState("paused");
    } else if (!this.ws) {
      void this.connect();
    }
  };

  private async connect() {
    if (this.done || this.ws) return;
    if (document.visibilityState === "hidden") {
      this.onState("paused");
      return;
    }
    this.onState(this.pos < 0 ? "connecting" : "reconnecting");
    let ticket: string;
    try {
      ticket = await api.terminalTicket(this.id);
    } catch (e) {
      if (this.done) return;
      // 接口答复了错误（终端已结束、令牌无效）：不再重试。连不上网页界面时稍后重试。
      if (e instanceof ApiError && e.status !== 0) this.finish(undefined, errorText(e));
      else this.scheduleReconnect();
      return;
    }
    if (this.done || this.ws) return;
    const url = new URL(`api/terminals/${encodeURIComponent(this.id)}/ws`, window.location.href);
    url.protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
    url.search = `?ticket=${encodeURIComponent(ticket)}&from=${this.pos}`;
    url.hash = "";
    const ws = new WebSocket(url);
    ws.binaryType = "arraybuffer";
    this.ws = ws;
    ws.onopen = () => {
      this.retry = 0;
      this.lastPong = Date.now();
      this.heartbeat = window.setInterval(() => this.ping(ws), PING_MS);
    };
    ws.onmessage = (ev) => this.message(ws, ev);
    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.drop();
      this.scheduleReconnect();
    };
  }

  /** 断开当前连接，丢弃已收到、尚未写入终端的输出（重新连接时由服务端补发）。 */
  private drop() {
    const ws = this.ws;
    this.ws = null;
    clearInterval(this.heartbeat);
    this.queue = this.queue.filter((i) => i.kind !== "data" && i.kind !== "live");
    this.queued = 0;
    this.sentSize = "";
    if (ws) {
      ws.onclose = ws.onmessage = ws.onopen = null;
      ws.close();
    }
  }

  private scheduleReconnect() {
    if (this.done) return;
    this.onState("reconnecting");
    clearTimeout(this.retryTimer);
    const delay = RETRY_MS[Math.min(this.retry, RETRY_MS.length - 1)];
    this.retry++;
    this.retryTimer = window.setTimeout(() => void this.connect(), delay);
  }

  private ping(ws: WebSocket) {
    if (this.ws !== ws) return;
    if (Date.now() - this.lastPong > PING_MS + PONG_TIMEOUT_MS) {
      // 很久没有应答：连接已失效（休眠、网络切换），不等关闭握手，直接重连。
      this.drop();
      this.scheduleReconnect();
      return;
    }
    this.send(JSON.stringify({ type: "ping" }));
  }

  private message(ws: WebSocket, ev: MessageEvent) {
    if (this.ws !== ws) return;
    if (typeof ev.data !== "string") {
      const b = new Uint8Array(ev.data as ArrayBuffer);
      this.queue.push({ kind: "data", b });
      this.queued += b.length;
      if (this.queued > BACKLOG_LIMIT) {
        this.drop();
        this.scheduleReconnect();
        return;
      }
      this.pump();
      return;
    }
    let m: { type?: string; mode?: string; pos?: number; code?: number };
    try {
      m = JSON.parse(ev.data);
    } catch {
      return;
    }
    switch (m.type) {
      case "hello":
        if (m.mode === "replay") {
          this.replaying = true;
          this.partial = (m.pos ?? 0) > 0;
          this.queue.push({ kind: "reset" });
        }
        this.pos = m.pos ?? 0;
        this.pump();
        break;
      case "live":
        this.queue.push({ kind: "live" });
        this.pump();
        break;
      case "exit":
        this.queue.push({ kind: "exit", code: m.code });
        this.pump();
        break;
      case "pong":
        this.lastPong = Date.now();
        break;
    }
  }

  /** 按顺序把输出交给终端：每次至多 CHUNK 字节，等 xterm 处理完再交下一块。 */
  private pump() {
    if (this.writing) return;
    while (this.queue.length) {
      const item = this.queue[0];
      if (item.kind === "data") {
        let b = item.b;
        if (b.length > CHUNK) {
          this.queue[0] = { kind: "data", b: b.subarray(CHUNK) };
          b = b.subarray(0, CHUNK);
        } else {
          this.queue.shift();
        }
        this.queued -= b.length;
        this.pos += b.length;
        this.writing = true;
        this.term.write(b, () => {
          this.writing = false;
          this.pump();
        });
        return;
      }
      this.queue.shift();
      if (item.kind === "reset") {
        this.term.reset();
      } else if (item.kind === "live") {
        this.goLive();
      } else {
        this.finish(item.code);
        return;
      }
    }
  }

  private goLive() {
    // 回放缺了开头时，画面可能不完整：先发送当前尺寸，再请程序按这个尺寸重绘。
    const redraw = this.replaying && this.partial;
    this.replaying = false;
    this.sendSize();
    if (redraw) this.send(JSON.stringify({ type: "redraw" }));
    this.onState("live");
  }

  private finish(code?: number, error?: string) {
    if (this.done) return;
    this.done = true;
    this.drop();
    clearTimeout(this.retryTimer);
    this.onState("ended", { code, error });
  }

  private send(data: string | Uint8Array<ArrayBuffer>) {
    if (this.ws?.readyState === WebSocket.OPEN) this.ws.send(data);
  }

  private sendSize() {
    if (!this.rows || !this.cols || this.ws?.readyState !== WebSocket.OPEN || this.replaying) return;
    const key = `${this.rows}x${this.cols}`;
    if (key === this.sentSize) return;
    this.sentSize = key;
    this.send(JSON.stringify({ type: "resize", rows: this.rows, cols: this.cols }));
  }

  /** 同一轮事件循环中的多次输入合并成一帧发送。未连接或回放期间的输入被丢弃。 */
  private input(d: string) {
    if (this.replaying || this.ws?.readyState !== WebSocket.OPEN) return;
    this.pending += d;
    if (this.flushQueued) return;
    this.flushQueued = true;
    queueMicrotask(() => {
      this.flushQueued = false;
      const p = this.pending;
      this.pending = "";
      if (p) this.send(this.encoder.encode(p));
    });
  }

  /** 鼠标上报等按字节发送的输入（每个字符的编码即一个字节）。 */
  private inputBinary(d: string) {
    if (this.replaying || this.ws?.readyState !== WebSocket.OPEN) return;
    const b = new Uint8Array(d.length);
    for (let i = 0; i < d.length; i++) b[i] = d.charCodeAt(i) & 0xff;
    this.send(b);
  }
}
