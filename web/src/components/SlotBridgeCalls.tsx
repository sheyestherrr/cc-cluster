// 槽位详情“运维”页签里的桥接记录：槽内的 Claude Code 经宿主桥接进行的查看以外的操作。
import { ErrorBox, Tag } from "@/components/PageHeader";
import { api, type Slot, type TmuxMode } from "@/lib/api";
import { usePolled } from "@/lib/live";

/** 宿主桥接的权限名称，与命令行一致。 */
export const tmuxModeNames: Record<TmuxMode, string> = { read: "只读", confirm: "执行前确认", open: "完全开放" };

/** 各权限的说明，用于新建槽位时的选项与槽位详情。 */
export const tmuxModeHints: Record<TmuxMode, string> = {
  read: "只能列出与查看宿主的 tmux，并禁止 Claude 用 Bash 调用 tmux",
  confirm: "查看以外的每次操作在 Claude Code 中询问，跳过权限的模式下同样询问；并禁止 Claude 用 Bash 调用 tmux",
  open: "调用前不额外询问",
};

export function SlotBridgeCalls({ s }: { s: Slot }) {
  const { data, error } = usePolled(() => api.bridgeCalls(s.id), 15_000, [s.id]);
  const calls = data ? [...data].reverse() : undefined;

  return (
    <>
      <div className="platform-drawer-section-head">
        <h4>桥接记录</h4>
        <p>槽内的 Claude Code 经宿主桥接进行的查看以外的操作，最近 100 条。记录由槽内写下，只作记录。此前开启桥接的槽位，重建 worker 后开始记录。</p>
      </div>
      {error && <ErrorBox text={error} />}
      {calls?.length === 0 ? (
        <div className="empty-box plain"><p>暂无记录。</p></div>
      ) : (
        <div className="platform-ops-list">
          {calls?.map((c, i) => (
            <div className="platform-op-item" key={`${c.at}-${i}`}>
              <div className="platform-op-copy min-w-0">
                <h5 className="flex min-w-0 items-center gap-2">
                  <span className="mono truncate">{c.tool}</span>
                  {c.failed && <Tag tone="danger" title={c.error}>失败</Tag>}
                </h5>
                {c.input && <p className="platform-op-hint mono break-all">{c.input}</p>}
                <p className="platform-op-hint">
                  {new Date(c.at).toLocaleString("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit" })}
                  {c.pane && ` · pane ${c.pane}`}
                  {c.failed && c.error && ` · ${c.error}`}
                </p>
              </div>
            </div>
          ))}
        </div>
      )}
    </>
  );
}
