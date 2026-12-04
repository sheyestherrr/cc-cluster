// 槽位详情“运维”页签里的 Claude Code 会话：后台会话可以在终端中附加，交互式会话是已打开的终端。
import { Terminal } from "lucide-react";
import { CopyButton } from "@/components/CopyButton";
import { ErrorBox, Tag } from "@/components/PageHeader";
import { Button } from "@/components/ui/button";
import { api, type ClaudeSession, type Slot } from "@/lib/api";
import { usePolled } from "@/lib/live";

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
  const { data, error } = usePolled(() => (running ? api.slotSessions(s.id) : Promise.resolve([])), 15_000, [s.id, running]);

  return (
    <>
      <div className="platform-drawer-section-head">
        <h4>Claude Code 会话</h4>
        <p>后台会话在终端关闭后继续运行，可以在网页终端或本机终端中附加；交互式会话随终端关闭而结束。在 Claude Code 中按 ← 或输入 /bg 可将当前会话转入后台。停止或重建 worker 会中断正在执行的会话，对话记录保留。</p>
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
            return (
              <div className="platform-op-item" key={c.id || `fg-${i}`}>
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
                </div>
                {c.background && c.id && (
                  <div className="flex shrink-0 flex-wrap justify-end gap-2">
                    {onAttach && s.state === "ready" && <Button variant="outline" onClick={() => onAttach(c)}><Terminal />在网页中附加</Button>}
                    <CopyButton text={`cc-cluster claude ${s.id} ${quote(hostDir(s, c.cwd))} -- attach ${c.id}`} label="复制附加命令" variant="outline" />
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
