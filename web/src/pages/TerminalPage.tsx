// “终端”页：网页进程持有的终端，以页签切换。页面切走后各终端保持连接（见 App），返回时不必重新回放。
// 页签栏右侧是工具：上传文件（也可拖入或粘贴截图）、在输出中搜索（Ctrl+Shift+F）、字号、专注模式（Ctrl+Shift+Enter，终端铺满窗口）。
// Esc 留给终端中的程序（Claude Code 用它中断执行），不用于退出专注模式。
import { AArrowDown, AArrowUp, ChevronDown, ChevronUp, Loader2, Maximize2, Minimize2, Plus, Search, SquareTerminal, Upload, X } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { useActions } from "@/components/Actions";
import { OpenTerminalDialog, type OpenTerminalPreset } from "@/components/OpenTerminalDialog";
import { ErrorBox, Page, PageHeader } from "@/components/PageHeader";
import { SEARCH_LIMIT, TerminalView, type SearchResults, type TermControl, type TermStatus } from "@/components/TerminalView";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { api, errorText, UPLOAD_MAX_MB, type State, type TermView } from "@/lib/api";
import { clampFontSize, FONT_SIZE_MAX, FONT_SIZE_MIN, isSearchEnter, loadFontSize, saveFontSize, termShortcut } from "@/lib/terminal-prefs";
import { hasFiles, pastedFiles, pasteName, pathsText } from "@/lib/upload";
import { cn } from "@/lib/utils";

const POLL_MS = 5000;

const kindName = { claude: "Claude Code", shell: "Shell" } as const;

const base = (dir: string) => dir.split("/").filter(Boolean).pop() ?? "/";

/** 搜索框旁的结果：当前第几个与总数；高亮达到上限时总数写作“1000+”。 */
function resultText(r: SearchResults | null, query: string): string {
  if (!query || !r) return "";
  if (r.count === 0) return "无结果";
  const total = r.count >= SEARCH_LIMIT ? `${SEARCH_LIMIT}+` : String(r.count);
  return r.index < 0 ? `共 ${total} 个` : `${r.index + 1}/${total}`;
}

function statusText(s: TermStatus | undefined): string {
  switch (s?.state) {
    case "connecting":
      return "正在连接…";
    case "reconnecting":
      return "连接中断，正在重新连接…";
    case "paused":
      return "页面隐藏，已暂停接收输出";
    case "ended":
      if (s.error) return s.error;
      return s.code === undefined ? "程序已结束" : `程序已结束（退出码 ${s.code}）`;
    default:
      return "";
  }
}

export function TerminalPage({ state, active, open, go, preset, clearPreset }: {
  state: State | null;
  /** 这一页正在显示。 */
  active: boolean;
  /** 地址栏中选中的终端。 */
  open: string | null;
  go: (id?: string) => void;
  /** 从别处请求打开终端时的预设（槽位、目录、要附加的会话）。 */
  preset: OpenTerminalPreset | null;
  clearPreset: () => void;
}) {
  const { confirm, notify } = useActions();
  // 页签：服务端的终端，以及已结束但尚未关闭页签的终端。
  const [tabs, setTabs] = useState<TermView[]>([]);
  const [status, setStatus] = useState<Record<string, TermStatus>>({});
  const [loadError, setLoadError] = useState("");
  const [dialog, setDialog] = useState(false);

  const load = useCallback(async () => {
    try {
      const list = await api.terminals();
      setLoadError("");
      setTabs((old) => {
        const known = new Set(old.map((t) => t.id));
        return [...old.map((t) => list.find((x) => x.id === t.id) ?? t), ...list.filter((t) => !known.has(t.id))];
      });
    } catch (e) {
      setLoadError(errorText(e));
    }
  }, []);

  useEffect(() => {
    void load();
    const timer = setInterval(() => active && document.visibilityState === "visible" && void load(), POLL_MS);
    return () => clearInterval(timer);
  }, [load, active]);

  // 打开了列表中还没有的终端（刚打开、或在别的页面打开）：立即重新读取。
  useEffect(() => {
    if (open && !tabs.some((t) => t.id === open)) void load();
  }, [open, tabs, load]);

  useEffect(() => {
    if (preset) setDialog(true);
  }, [preset]);

  // 地址栏中没有指定（从侧栏进入、或这一页被隐藏）时，显示上次选中的终端。
  const [last, setLast] = useState<string | null>(null);
  useEffect(() => {
    if (open) setLast(open);
  }, [open]);
  const current = tabs.find((t) => t.id === (open ?? last)) ?? tabs[0];
  const hasTabs = tabs.length > 0;

  // 字号：所有终端共用，保存在浏览器中。
  const [fontSize, setFontSize] = useState(loadFontSize);
  const changeFont = (n: number) => {
    const v = clampFontSize(n);
    setFontSize(v);
    saveFontSize(v);
  };

  // 各终端交出的操作（见 TerminalView），按终端 ID。
  const controls = useRef<Record<string, TermControl>>({});
  const focusTerminal = () => current && controls.current[current.id]?.focus();

  // 专注模式：终端卡片铺满窗口。离开这一页或没有终端时退出。
  const [focusMode, setFocusMode] = useState(false);
  useEffect(() => {
    if (!active || !hasTabs) setFocusMode(false);
  }, [active, hasTabs]);
  const toggleFocus = () => {
    setFocusMode((f) => !f);
    focusTerminal();
  };

  // 在当前终端的输出中搜索。
  const [searchOpen, setSearchOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [results, setResults] = useState<SearchResults | null>(null);
  const searchInput = useRef<HTMLInputElement>(null);
  const find = (text: string, how: "type" | "next" | "prev") => {
    const c = current && controls.current[current.id];
    if (!c) return;
    if (!text) {
      c.clearSearch();
      setResults(null);
      return;
    }
    c.find(text, how);
  };
  const openSearch = () => {
    setSearchOpen(true);
    requestAnimationFrame(() => searchInput.current?.select());
  };
  const closeSearch = () => {
    if (current) controls.current[current.id]?.clearSearch();
    setSearchOpen(false);
    setResults(null);
    focusTerminal();
  };
  // 切换页签时：清除上一个终端中的高亮，在新的终端中重新查找。
  const searched = useRef<string | null>(null);
  useEffect(() => {
    const id = current?.id ?? null;
    if (searched.current && searched.current !== id) controls.current[searched.current]?.clearSearch();
    searched.current = searchOpen ? id : null;
    setResults(null);
    if (searchOpen && id && query) controls.current[id]?.find(query, "type");
  }, [current?.id, searchOpen]); // 输入时由 onChange 查找，这里不随 query 重新运行
  useEffect(() => {
    if (!hasTabs) setSearchOpen(false);
  }, [hasTabs]);

  // 上传文件到当前终端所在槽位的 ~/uploads/：按钮选择、拖入终端或粘贴图片。上传完成后把路径粘贴进该终端。
  // 一次只进行一批；进度显示在终端右下角，可取消。
  const [upload, setUpload] = useState<{ name: string; index: number; total: number; progress: number } | null>(null);
  const uploadAbort = useRef<AbortController | null>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const canUpload = !!current && status[current.id]?.state !== "ended" && !upload;
  const uploadFiles = async (list: File[], pasted: boolean) => {
    const t = current;
    if (!t || !list.length) return;
    if (!canUpload) {
      notify({ tone: "warning", text: upload ? "正在上传文件。完成或取消后再上传其他文件。" : "终端中的程序已结束，无法上传文件。" });
      return;
    }
    const tooBig = list.filter((f) => f.size > UPLOAD_MAX_MB * 2 ** 20);
    if (tooBig.length) notify({ tone: "error", text: `文件超过 ${UPLOAD_MAX_MB} MB，未上传：${tooBig.map((f) => f.name).join("、")}` });
    const files = list.filter((f) => f.size <= UPLOAD_MAX_MB * 2 ** 20);
    if (!files.length) return;
    const ac = new AbortController();
    uploadAbort.current = ac;
    const paths: string[] = [];
    let name = "";
    try {
      for (const [i, f] of files.entries()) {
        name = pasted ? pasteName(f, new Date()) : f.name;
        setUpload({ name, index: i + 1, total: files.length, progress: 0 });
        paths.push(await api.upload(t.slot, f, name, { signal: ac.signal, onProgress: (p) => setUpload((u) => u && { ...u, progress: p }) }));
      }
    } catch (e) {
      if (!(e instanceof DOMException && e.name === "AbortError")) notify({ tone: "error", text: `上传 ${name} 失败：${errorText(e)}` });
    } finally {
      uploadAbort.current = null;
      setUpload(null);
      // 已上传完的照常粘贴进终端（取消或失败时只含之前的文件）。
      const c = controls.current[t.id];
      if (paths.length && c) {
        c.paste(pathsText(paths));
        c.focus();
      }
    }
  };
  // 拖入文件时盖住终端显示提示。dragenter 与 dragleave 在子元素之间成对出现，按层数计。
  const [dragging, setDragging] = useState(false);
  const dragDepth = useRef(0);
  const endDrag = () => {
    dragDepth.current = 0;
    setDragging(false);
  };

  // 快捷键：在捕获阶段先于终端处理，不交给其中的程序。打开终端的对话框显示时不处理。
  const shortcuts = useRef({ openSearch, toggleFocus });
  shortcuts.current = { openSearch, toggleFocus };
  useEffect(() => {
    if (!active || !hasTabs || dialog) return;
    const onKey = (e: KeyboardEvent) => {
      const s = termShortcut(e);
      if (!s) return;
      e.preventDefault();
      e.stopPropagation();
      if (s === "search") shortcuts.current.openSearch();
      else shortcuts.current.toggleFocus();
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [active, hasTabs, dialog]);

  const removeTab = (id: string) => {
    setTabs((old) => {
      const next = old.filter((t) => t.id !== id);
      if (current?.id === id) go(next[0]?.id);
      return next;
    });
    setStatus(({ [id]: _, ...rest }) => rest);
  };

  const close = (t: TermView) => {
    if (status[t.id]?.state === "ended") return removeTab(t.id);
    confirm({
      title: `关闭终端？`,
      text: t.attach
        ? "附加到的后台会话继续运行，可再次附加。"
        : t.kind === "claude"
          ? "将结束其中的 Claude Code，与关闭本机终端相同；已转入后台的会话不受影响。对话记录保留，可用 /resume 继续。要让当前会话继续运行，先在其中按 ←（输入框为空时）或输入 /bg 转入后台。"
          : "将结束其中运行的程序，与关闭本机终端相同。",
      action: "关闭",
      onConfirm: async () => {
        try {
          await api.terminalClose(t.id);
        } catch {
          // 已经结束：照常关闭页签。
        }
        removeTab(t.id);
      },
    });
  };

  const onStatus = useCallback((id: string, s: TermStatus) => setStatus((old) => ({ ...old, [id]: s })), []);

  return (
    <Page className={cn("platform-page term-page", focusMode && "term-focus")}>
      <PageHeader
        title="终端"
        subtitle="在已就绪的槽位中运行 Claude Code 或 shell。关闭页面后其中的程序继续运行；在此关闭终端时随之结束。"
        actions={<Button onClick={() => setDialog(true)}><Plus />打开终端</Button>}
      />
      {loadError && <ErrorBox text={loadError} />}
      {tabs.length === 0 ? (
        <div className="card term-empty">
          <SquareTerminal size={28} aria-hidden />
          <p>暂无打开的终端。</p>
          <Button variant="outline" onClick={() => setDialog(true)}><Plus />打开终端</Button>
        </div>
      ) : (
        <div className="card term-card">
          <div className="term-bar">
            <div className="term-tabs" role="tablist" aria-label="终端">
              {tabs.map((t) => {
                const s = status[t.id];
                const selected = t.id === current?.id;
                return (
                  <div key={t.id} className={cn("term-tab", selected && "term-tab-active", s?.state === "ended" && "term-tab-ended")}>
                    <button type="button" role="tab" aria-selected={selected} title={`${t.slot}：${t.dir}`} onClick={() => go(t.id)}>
                      <span className={cn("status-dot", s?.state === "live" ? "ok" : s?.state === "ended" ? "" : "warn")} aria-hidden />
                      <span className="truncate">{t.slot} · {t.attach ? "附加的会话" : kindName[t.kind]} · {base(t.dir)}</span>
                    </button>
                    <button type="button" className="term-tab-close" aria-label={`关闭终端 ${t.slot} · ${base(t.dir)}`} onClick={() => close(t)}><X size={14} /></button>
                  </div>
                );
              })}
            </div>
            <div className="term-tools" role="group" aria-label="终端工具">
              <button type="button" className="term-tool" aria-label="上传文件" title="上传文件到槽位的 ~/uploads/，完成后路径粘贴进终端（也可拖入文件或粘贴截图）" disabled={!canUpload} onClick={() => fileInput.current?.click()}>
                <Upload size={15} />
              </button>
              <input
                ref={fileInput}
                type="file"
                multiple
                hidden
                onChange={(e) => {
                  const files = Array.from(e.target.files ?? []);
                  e.target.value = "";
                  void uploadFiles(files, false);
                }}
              />
              <span className="term-tool-sep" aria-hidden />
              <button type="button" className="term-tool" aria-label="在输出中搜索" aria-expanded={searchOpen} aria-keyshortcuts="Control+Shift+F" title="在输出中搜索（Ctrl+Shift+F）" onClick={() => (searchOpen ? closeSearch() : openSearch())}>
                <Search size={15} />
              </button>
              <span className="term-tool-sep" aria-hidden />
              <button type="button" className="term-tool" aria-label="减小字号" title="减小字号" disabled={fontSize <= FONT_SIZE_MIN} onClick={() => changeFont(fontSize - 1)}>
                <AArrowDown size={16} />
              </button>
              <span className="term-font-size" title="字号"><span className="sr-only">字号 </span>{fontSize}</span>
              <button type="button" className="term-tool" aria-label="增大字号" title="增大字号" disabled={fontSize >= FONT_SIZE_MAX} onClick={() => changeFont(fontSize + 1)}>
                <AArrowUp size={16} />
              </button>
              <span className="term-tool-sep" aria-hidden />
              <button type="button" className="term-tool" aria-label="专注模式" aria-pressed={focusMode} aria-keyshortcuts="Control+Shift+Enter" title={focusMode ? "退出专注模式（Ctrl+Shift+Enter）" : "专注模式：终端铺满窗口（Ctrl+Shift+Enter）"} onClick={toggleFocus}>
                {focusMode ? <Minimize2 size={15} /> : <Maximize2 size={15} />}
              </button>
            </div>
          </div>
          <div
            className="term-stack"
            onDragEnter={(e) => {
              if (!hasFiles(e.dataTransfer)) return;
              e.preventDefault();
              dragDepth.current += 1;
              setDragging(true);
            }}
            onDragOver={(e) => {
              if (!hasFiles(e.dataTransfer)) return;
              e.preventDefault();
              e.dataTransfer.dropEffect = canUpload ? "copy" : "none";
            }}
            onDragLeave={(e) => {
              if (!hasFiles(e.dataTransfer)) return;
              dragDepth.current -= 1;
              if (dragDepth.current <= 0) endDrag();
            }}
            onDrop={(e) => {
              if (!hasFiles(e.dataTransfer)) return;
              e.preventDefault();
              endDrag();
              void uploadFiles(Array.from(e.dataTransfer.files), false);
            }}
            // 粘贴的只有文件（截图）时上传，先于终端处理；有文字时照常交给终端。搜索框中的粘贴不处理。
            onPasteCapture={(e) => {
              if ((e.target as HTMLElement).closest(".term-search")) return;
              const files = pastedFiles(e.clipboardData);
              if (!files) return;
              e.preventDefault();
              e.stopPropagation();
              void uploadFiles(files, true);
            }}
          >
            {dragging && current && (
              <div className="term-drop" aria-hidden>
                {canUpload ? `松开鼠标，上传到槽位 ${current.slot} 的 ~/uploads/` : upload ? "正在上传文件，完成后再拖入" : "终端中的程序已结束，无法上传文件"}
              </div>
            )}
            {upload && (
              <div className="term-upload" role="status">
                <Loader2 size={14} className="spin" aria-hidden />
                <span className="truncate">
                  正在上传 {upload.name}
                  {upload.total > 1 && `（${upload.index}/${upload.total}）`} {Math.round(upload.progress * 100)}%
                </span>
                <Button size="sm" variant="outline" onClick={() => uploadAbort.current?.abort()}>取消</Button>
              </div>
            )}
            {searchOpen && (
              <div className="term-search" role="search" aria-label="在输出中搜索">
                <Input
                  ref={searchInput}
                  className="term-search-input"
                  aria-label="搜索内容"
                  placeholder="在输出中搜索"
                  autoComplete="off"
                  spellCheck={false}
                  value={query}
                  onChange={(e) => {
                    setQuery(e.target.value);
                    // 输入法组字时不查找，确认后（compositionend）再查找。
                    if (!(e.nativeEvent as InputEvent).isComposing) find(e.target.value, "type");
                  }}
                  onCompositionEnd={(e) => find(e.currentTarget.value, "type")}
                  onKeyDown={(e) => {
                    if (e.key === "Escape") {
                      e.preventDefault();
                      closeSearch();
                    } else if (e.key === "Enter") {
                      e.preventDefault();
                      if (isSearchEnter(e.nativeEvent)) find(query, e.shiftKey ? "prev" : "next");
                    }
                  }}
                />
                <span className="term-search-count" aria-live="polite">{resultText(results, query)}</span>
                <button type="button" aria-label="上一个" title="上一个（Shift+Enter）" disabled={!query} onClick={() => find(query, "prev")}><ChevronUp size={15} /></button>
                <button type="button" aria-label="下一个" title="下一个（Enter）" disabled={!query} onClick={() => find(query, "next")}><ChevronDown size={15} /></button>
                <button type="button" aria-label="关闭搜索" title="关闭搜索（Esc）" onClick={closeSearch}><X size={15} /></button>
              </div>
            )}
            {tabs.map((t) => {
              const s = status[t.id];
              const text = statusText(s);
              return (
                <div key={t.id} className="term-pane" hidden={t.id !== current?.id} role="tabpanel">
                  <TerminalView
                    id={t.id}
                    active={active && t.id === current?.id && !searchOpen}
                    fontSize={fontSize}
                    onStatus={(x) => onStatus(t.id, x)}
                    control={(c) => {
                      if (c) controls.current[t.id] = c;
                      else delete controls.current[t.id];
                    }}
                    onSearchResults={(r) => t.id === current?.id && setResults(r)}
                  />
                  {text && (
                    <div className={cn("term-status", s?.state === "ended" && "term-status-ended")} role="status">
                      {text}
                      {s?.state === "ended" && <Button size="sm" variant="outline" onClick={() => removeTab(t.id)}>关闭页签</Button>}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      )}
      <OpenTerminalDialog
        open={dialog}
        onClose={() => {
          setDialog(false);
          clearPreset();
        }}
        slots={state?.slots ?? []}
        preset={preset ?? undefined}
        onOpened={(t) => {
          setTabs((old) => [...old, t]);
          go(t.id);
        }}
      />
    </Page>
  );
}
