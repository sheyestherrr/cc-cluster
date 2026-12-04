// 一个网页终端的画面：xterm.js 渲染，连接见 terminal-stream。尺寸随容器变化，只在行列数改变时通知服务端。
import { FitAddon } from "@xterm/addon-fit";
import { Unicode11Addon } from "@xterm/addon-unicode11";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { WebglAddon } from "@xterm/addon-webgl";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { useEffect, useRef, useState } from "react";
import { TerminalStream, type StreamInfo, type StreamState } from "@/lib/terminal-stream";

/** 等宽字体：先用常见的编程字体，中文回落到系统的等宽或黑体。 */
const FONT = '"JetBrains Mono", "Cascadia Mono", "SF Mono", Menlo, Consolas, "DejaVu Sans Mono", "Noto Sans Mono CJK SC", "Sarasa Mono SC", "PingFang SC", "Microsoft YaHei", monospace';

/** 深色配色（与常见终端相近），不随页面的浅色主题变化：Claude Code 默认按深色背景配色。 */
const THEME = {
  background: "#14171c",
  foreground: "#d8dee9",
  cursor: "#d8dee9",
  selectionBackground: "#3b4252",
  black: "#1d2129", red: "#e06c75", green: "#98c379", yellow: "#e5c07b", blue: "#61afef", magenta: "#c678dd", cyan: "#56b6c2", white: "#d8dee9",
  brightBlack: "#5c6370", brightRed: "#ef7f88", brightGreen: "#a9d48c", brightYellow: "#f0cf8e", brightBlue: "#7cc0f7", brightMagenta: "#d690e8", brightCyan: "#6fc9d4", brightWhite: "#ffffff",
};

export interface TermStatus extends StreamInfo {
  state: StreamState;
}

/** 估算一个新终端的行列数（打开时还没有画面）；连接后按实际尺寸调整。 */
export function guessSize(): { rows: number; cols: number } {
  return { rows: Math.max(10, Math.floor((window.innerHeight - 230) / 17)), cols: Math.max(40, Math.floor((window.innerWidth - 330) / 8.4)) };
}

export function TerminalView({ id, active, onStatus }: { id: string; active: boolean; onStatus: (s: TermStatus) => void }) {
  const host = useRef<HTMLDivElement>(null);
  const termRef = useRef<Terminal | null>(null);
  const status = useRef(onStatus);
  status.current = onStatus;
  const [renderer, setRenderer] = useState<"webgl" | "dom">("dom");

  useEffect(() => {
    const el = host.current;
    if (!el) return;
    const term = new Terminal({
      fontFamily: FONT,
      fontSize: 14,
      cursorBlink: true,
      scrollback: 10_000,
      allowProposedApi: true,
      theme: THEME,
    });
    termRef.current = term;
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.loadAddon(new Unicode11Addon());
    term.unicode.activeVersion = "11";
    term.loadAddon(new WebLinksAddon((_e, uri) => window.open(uri, "_blank", "noopener,noreferrer")));
    term.open(el);
    // 优先用 WebGL 渲染；不支持或上下文丢失时改用 DOM 渲染。
    try {
      const gl = new WebglAddon();
      gl.onContextLoss(() => {
        gl.dispose();
        setRenderer("dom");
      });
      term.loadAddon(gl);
      setRenderer("webgl");
    } catch {
      setRenderer("dom");
    }

    const stream = new TerminalStream(id, term, (state, info) => status.current({ state, ...info }));
    let frame = 0;
    const fitNow = () => {
      frame = 0;
      if (el.clientWidth === 0 || el.clientHeight === 0) return; // 隐藏时不调整
      const d = fit.proposeDimensions();
      if (!d || !d.cols || !d.rows) return;
      if (d.cols !== term.cols || d.rows !== term.rows) term.resize(d.cols, d.rows);
      stream.resize(term.rows, term.cols);
    };
    const ro = new ResizeObserver(() => {
      if (!frame) frame = requestAnimationFrame(fitNow);
    });
    ro.observe(el);
    fitNow();
    return () => {
      ro.disconnect();
      cancelAnimationFrame(frame);
      stream.dispose();
      term.dispose();
      termRef.current = null;
    };
  }, [id]);

  useEffect(() => {
    if (active) termRef.current?.focus();
  }, [active]);

  return <div ref={host} className="term-screen" data-renderer={renderer} />;
}
