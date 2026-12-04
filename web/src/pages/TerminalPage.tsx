// “终端”页：网页进程持有的终端，以页签切换。页面切走后各终端保持连接（见 App），返回时不必重新回放。
import { Plus, SquareTerminal, X } from "lucide-react";
import { useCallback, useEffect, useState } from "react";
import { useActions } from "@/components/Actions";
import { OpenTerminalDialog, type OpenTerminalPreset } from "@/components/OpenTerminalDialog";
import { ErrorBox, Page, PageHeader } from "@/components/PageHeader";
import { TerminalView, type TermStatus } from "@/components/TerminalView";
import { Button } from "@/components/ui/button";
import { api, errorText, type State, type TermView } from "@/lib/api";
import { cn } from "@/lib/utils";

const POLL_MS = 5000;

const kindName = { claude: "Claude Code", shell: "Shell" } as const;

const base = (dir: string) => dir.split("/").filter(Boolean).pop() ?? "/";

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
  const { confirm } = useActions();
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
    <Page className="platform-page term-page">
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
          <div className="term-stack">
            {tabs.map((t) => {
              const s = status[t.id];
              const text = statusText(s);
              return (
                <div key={t.id} className="term-pane" hidden={t.id !== current?.id} role="tabpanel">
                  <TerminalView id={t.id} active={active && t.id === current?.id} onStatus={(x) => onStatus(t.id, x)} />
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
