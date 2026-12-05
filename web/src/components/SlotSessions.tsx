// 槽位详情“运维”页签里的 Claude Code 会话：后台会话可以在终端中附加，运行中的可以停止，已结束的可以从列表中移除；
// 各后台会话下方显示任务与最新结果（取自 Claude Code 的会话记录）。交互式会话是已打开的终端。
import { Square, Terminal, Trash2 } from "lucide-react";
import { useState } from "react";
import { useActions } from "@/components/Actions";
import { CopyButton } from "@/components/CopyButton";
import { ErrorBox, Tag } from "@/components/PageHeader";
import { Button } from "@/components/ui/button";
import { api, type ClaudeSession, type Slot } from "@/lib/api";
import { usePolled } from "@/lib/live";
import { cn, relativeTime } from "@/lib/utils";

/** 后台会话的状态名称，与命令行一致。 */
export const sessionStates: Record<string, string> = {
  working: "运行中",
  blocked: "等待输入",
  done: "已完成",
  failed: "失败",
  stopped: "已停止",
};

const stateTone: Record<string, "warn" | "danger" | "ok" | undefined> = { working: "ok", blocked: "warn", failed: "danger" };

/** 槽内路径换成宿主上的目录：挂载的槽内路径与宿主不同时按挂载换算。 */
function hostDir(s: Slot, dir: string): string {
  const m = s.mounts.find((m) => dir === m.target || dir.startsWith(`${m.target}/`));
  return m ? m.source + dir.slice(m.target.length) : dir;
}

const quote = (p: string) => (/^[\w./~-]+$/.test(p) ? p : `'${p.replace(/'/g, `'\\''`)}'`);

/** 停止或重建 worker 将中断的会话，如“1 个正在执行的后台会话、1 个交互式会话”；没有时为空。 */
export function interruptNote(sessions: ClaudeSession[]): string {
  const bg = sessions.filter((c) => c.interrupt && c.background).length;
  const fg = sessions.filter((c) => c.interrupt && !c.background).length;
  return [bg && `${bg} 个正在执行的后台会话`, fg && `${fg} 个交互式会话`].filter(Boolean).join("、");
}

export function SlotSessions({ s, onAttach }: { s: Slot; onAttach?: (c: ClaudeSession) => void }) {
  const running = s.state !== "absent" && s.state !== "stopped";
  const { data, error, reload } = usePolled(() => (running ? api.slotSessions(s.id, true) : Promise.resolve([])), 15_000, [s.id, running]);
  const { busy, run, confirm } = useActions();
  // 展开了任务与结果全文的会话。
  const [open, setOpen] = useState<Record<string, boolean>>({});

  const act = (c: ClaudeSession, verb: "stop" | "rm") => {
    const id = c.id!;
    const name = c.name && c.name !== id ? `${c.name}（${id}）` : id;
    void run(
      `session:${s.id}:${id}`,
      verb === "stop" ? "停止中…" : "移除中…",
      () => (verb === "stop" ? api.sessionStop(s.id, id) : api.sessionRemove(s.id, id)),
      verb === "stop" ? `已停止后台会话 ${name}。` : `已移除后台会话 ${name}。`,
    ).then(reload);
  };
  const stop = (c: ClaudeSession) =>
    confirm({
      title: `停止后台会话 ${c.name || c.id}？`,
      text: "正在执行的任务将中断。对话记录保留，之后可再附加并继续。",
      action: "停止",
      onConfirm: () => act(c, "stop"),
    });

  return (
    <>
      <div className="platform-drawer-section-head">
        <h4>Claude Code 会话</h4>
        <p>后台会话在终端关闭后继续运行，可以在网页终端或本机终端中附加；交互式会话随终端关闭而结束。在 Claude Code 中按 ← 或输入 /bg 可将当前会话转入后台。停止或移除后台会话、停止或重建 worker 时，对话记录保留，可用 /resume 继续。</p>
      </div>
      {error && <ErrorBox text={error} />}
      {!running ? (
        <div className="empty-box plain"><p>槽位未运行。</p></div>
      ) : data?.length === 0 ? (
        <div className="empty-box plain"><p>暂无会话。</p></div>
      ) : (
        <div className="platform-ops-list">
          {data?.map((c, i) => {
            const started = c.started_at ? new Date(c.started_at).toLocaleString("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit" }) : "";
            const key = c.id || `fg-${i}`;
            const working = busy[`session:${s.id}:${c.id}`];
            const long = (c.intent?.length ?? 0) + (c.detail?.length ?? 0) > 160 || /\n/.test(`${c.intent ?? ""}${c.detail ?? ""}`);
            return (
              <div className="platform-op-item" key={key}>
                <div className="platform-op-copy min-w-0">
                  <h5 className="flex min-w-0 items-center gap-2">
                    <span className="truncate">{c.name || c.id}</span>
                    <Tag>{c.background ? "后台" : "交互式"}</Tag>
                    {c.background && c.state && <Tag tone={stateTone[c.state]}>{sessionStates[c.state] ?? c.state}</Tag>}
                  </h5>
                  <p className="platform-op-hint">
                    <span className="mono">{c.cwd}</span>
                    {started && ` · ${started} 启动`}
                  </p>
                  {c.background && (c.intent || c.detail) && (
                    <dl className={cn("session-result", !open[key] && "session-result-clamped")}>
                      {c.intent && (
                        <div>
                          <dt>任务</dt>
                          <dd>{c.intent}</dd>
                        </div>
                      )}
                      {c.detail && (
                        <div>
                          <dt>最新结果</dt>
                          <dd>
                            {c.detail}
                            {c.updated_at && <span className="session-result-time"> · {relativeTime(c.updated_at)}</span>}
                          </dd>
                        </div>
                      )}
                    </dl>
                  )}
                  {c.background && long && (
                    <button type="button" className="session-result-toggle" aria-expanded={!!open[key]} onClick={() => setOpen((o) => ({ ...o, [key]: !o[key] }))}>
                      {open[key] ? "收起" : "展开全文"}
                    </button>
                  )}
                </div>
                {c.background && c.id && (
                  <div className="flex shrink-0 flex-wrap justify-end gap-2">
                    {onAttach && s.state === "ready" && <Button variant="outline" onClick={() => onAttach(c)}><Terminal />在网页中附加</Button>}
                    <CopyButton text={`cc-cluster claude ${s.id} ${quote(hostDir(s, c.cwd))} -- attach ${c.id}`} label="复制附加命令" variant="outline" />
                    {c.running ? (
                      <Button variant="outline" disabled={!!working} onClick={() => stop(c)}><Square />{working ?? "停止"}</Button>
                    ) : (
                      <Button variant="outline" disabled={!!working} onClick={() => act(c, "rm")} title="从列表中移除，对话记录保留，可用 /resume 继续"><Trash2 />{working ?? "移除"}</Button>
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </>
  );
}
