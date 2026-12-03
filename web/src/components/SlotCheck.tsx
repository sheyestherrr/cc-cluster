// 槽位详情“概况”页签里的槽内自检：在 worker 的位置逐项检查隔离与出口，只检查，不改变槽位的状态。
import { ShieldCheck } from "lucide-react";
import { useActions } from "@/components/Actions";
import { Tag } from "@/components/PageHeader";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { api, type CheckStatus, type Slot, type SlotCheck } from "@/lib/api";
import { relativeTime } from "@/lib/utils";

const statusText: Record<CheckStatus, string> = { pass: "通过", fail: "未通过", unverified: "未验证" };
const statusTone: Record<CheckStatus, "ok" | "danger" | "warn"> = { pass: "ok", fail: "danger", unverified: "warn" };

/** 各状态的项数，如“6 项通过，1 项未通过，1 项未验证”。 */
export function checkSummary(c: SlotCheck): string {
  return (["pass", "fail", "unverified"] as const)
    .map((st) => [st, c.items.filter((it) => it.status === st).length] as const)
    .filter(([, n]) => n > 0)
    .map(([st, n]) => `${n} 项${statusText[st]}`)
    .join("，");
}

export function SlotCheckCard({ s }: { s: Slot }) {
  const a = useActions();
  const key = `slot-check:${s.id}`;
  const running = !!a.busy[key];
  const ready = s.state === "ready";
  const c = s.check;
  const fails = c?.items.some((it) => it.status === "fail");
  const unverified = c?.items.some((it) => it.status === "unverified");

  return (
    <Card className="panel min-[1100px]:col-span-2">
      <div className="panel-head">
        <div>
          <h3>槽内自检</h3>
          <p>在 worker 的位置逐项检查隔离与出口，只检查，不改变槽位的状态</p>
        </div>
        <Button
          variant="outline"
          size="sm"
          disabled={!ready || running || !!a.busy[`slot:${s.id}`]}
          title={ready ? undefined : "槽位就绪后才能自检"}
          onClick={() => a.run(key, "自检中…", () => api.slotCheck(s.id), (r) => `槽位 ${s.id} 自检完成：${checkSummary(r.data)}`)}
        >
          <ShieldCheck />
          {running ? "自检中…" : c ? "重新自检" : "运行自检"}
        </Button>
      </div>
      {!c ? (
        <div className="empty-box plain">
          <p>{ready ? "尚未自检。逐项检查网卡与路由、路由只进核心、私网与宿主、UDP、DNS、IPv6、出口、时区与语言，约需 5～15 秒。" : "槽位就绪后才能自检。"}</p>
        </div>
      ) : (
        <>
          <div className={`callout ${fails ? "callout-error" : unverified ? "callout-warning" : "callout-success"}`}>
            <ShieldCheck size={15} />
            <span>
              <b>上次自检：</b>
              {relativeTime(c.at)}，用时 {c.duration} 秒；{checkSummary(c)}。
            </span>
          </div>
          <div className="grid gap-2.5 min-[1100px]:grid-cols-2">
            {c.items.map((it) => (
              <div className="platform-op-item" key={it.key}>
                <div className="platform-op-copy min-w-0">
                  <h5 className="flex min-w-0 items-center gap-2">
                    <span className="truncate">{it.name}</span>
                    <Tag tone={statusTone[it.status]}>{statusText[it.status]}</Tag>
                  </h5>
                  <p className="platform-op-hint">{it.detail}</p>
                </div>
              </div>
            ))}
          </div>
        </>
      )}
    </Card>
  );
}
