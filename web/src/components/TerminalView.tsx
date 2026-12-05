// 一个网页终端的画面：xterm.js 渲染，连接见 terminal-stream。尺寸随容器变化，只在行列数改变时通知服务端。
// 字号由页面给出，改变后重新计算行列数；输出内的搜索用 xterm 的搜索插件，由页面经 TermControl 调用。
import { FitAddon } from "@xterm/addon-fit";
import { SearchAddon } from "@xterm/addon-search";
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

/** 搜索的结果：index 是当前一项（从 0 起），匹配过多、超出高亮上限时为 -1。 */
export interface SearchResults {
  index: number;
  count: number;
}

/** 页面对一个终端的操作。find 的 how：type 为输入时逐字查找（停在当前一项上），next、prev 为下一项、上一项。 */
export interface TermControl {
  find: (text: string, how: "type" | "next" | "prev") => void;
  clearSearch: () => void;
  focus: () => void;
  /** 像粘贴一样输入文字：程序开启了括号粘贴模式时以粘贴的形式发送（Claude Code 据此识别其中的文件路径）。 */
  paste: (text: string) => void;
}

/** 高亮的匹配项至多这么多个；超过时 SearchResults.count 停在这个数。 */
export const SEARCH_LIMIT = 1000;

/** 匹配项的高亮（须为 #RRGGBB）：全部匹配为蓝灰底，当前一项为暗黄底加边框，前景色不变也看得清。 */
const SEARCH_DECORATIONS = {
  matchBackground: "#3b4a5c",
  matchOverviewRuler: "#61afef",
  activeMatchBackground: "#7a5c16",
  activeMatchBorder: "#e5c07b",
  activeMatchColorOverviewRuler: "#e5c07b",
};

/** 估算一个新终端的行列数（打开时还没有画面）；连接后按实际尺寸调整。 */
export function guessSize(): { rows: number; cols: number } {
  return { rows: Math.max(10, Math.floor((window.innerHeight - 230) / 17)), cols: Math.max(40, Math.floor((window.innerWidth - 330) / 8.4)) };
}

export function TerminalView({ id, active, fontSize, onStatus, control, onSearchResults }: {
  id: string;
  active: boolean;
  fontSize: number;
  onStatus: (s: TermStatus) => void;
  /** 终端建立时交出操作，销毁时交出 null。 */
  control?: (c: TermControl | null) => void;
  onSearchResults?: (r: SearchResults) => void;
}) {
  const host = useRef<HTMLDivElement>(null);
  const termRef = useRef<Terminal | null>(null);
  const status = useRef(onStatus);
  status.current = onStatus;
  const ctl = useRef(control);
  ctl.current = control;
  const results = useRef(onSearchResults);
  results.current = onSearchResults;
  const font = useRef(fontSize);
  font.current = fontSize;
  const refit = useRef<() => void>(() => {});
  const [renderer, setRenderer] = useState<"webgl" | "dom">("dom");

  useEffect(() => {
    const el = host.current;
    if (!el) return;
    const term = new Terminal({
      fontFamily: FONT,
      fontSize: font.current,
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
    const search = new SearchAddon({ highlightLimit: SEARCH_LIMIT });
    term.loadAddon(search);
    search.onDidChangeResults((r) => results.current?.({ index: r.resultIndex, count: r.resultCount }));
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
    refit.current = fitNow;
    ctl.current?.({
      find: (text, how) => {
        const opts = { decorations: SEARCH_DECORATIONS };
        if (how === "prev") search.findPrevious(text, opts);
        else search.findNext(text, { ...opts, incremental: how === "type" });
      },
      clearSearch: () => {
        search.clearDecorations();
        term.clearSelection();
      },
      focus: () => term.focus(),
      paste: (text) => term.paste(text),
    });
    return () => {
      ctl.current?.(null);
      refit.current = () => {};
      ro.disconnect();
      cancelAnimationFrame(frame);
      stream.dispose();
      term.dispose();
      termRef.current = null;
    };
  }, [id]);

  // 字号改变：重新计算行列数（隐藏的终端在显示时再计算）。
  useEffect(() => {
    const term = termRef.current;
    if (!term || term.options.fontSize === fontSize) return;
    term.options.fontSize = fontSize;
    refit.current();
  }, [fontSize]);

  useEffect(() => {
    if (active) termRef.current?.focus();
  }, [active]);

  return <div ref={host} className="term-screen" data-renderer={renderer} />;
}
