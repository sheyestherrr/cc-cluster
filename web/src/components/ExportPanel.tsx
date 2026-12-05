// “系统”页的备份与迁移：在浏览器中下载导出文件，可选包含各槽位的 HOME。导入只在命令行中进行。
import { Download, Loader2 } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useActions } from "@/components/Actions";
import { PanelHead } from "@/components/PanelHead";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { useToast } from "@/components/ui/toast";
import { api, errorText } from "@/lib/api";

/** 等待操作记录中出现这次导出的结果：含 HOME 的导出可能很久，至多等 1 小时。 */
const RESULT_POLL_MS = 3000;
const RESULT_WAIT_MS = 60 * 60 * 1000;

export function ExportPanel({ running, onDone }: { running: string[]; onDone: () => void }) {
  const { confirm } = useActions();
  const toast = useToast();
  const [withHome, setWithHome] = useState(false);
  const [waiting, setWaiting] = useState(false);
  const timer = useRef<ReturnType<typeof setInterval>>(undefined);
  useEffect(() => () => clearInterval(timer.current), []);

  // 下载由浏览器进行，页面得不到结果：从操作记录中取这次导出的那一条。
  const watch = (since: number, home: boolean) => {
    clearInterval(timer.current);
    setWaiting(true);
    timer.current = setInterval(async () => {
      const ops = await api.ops().catch(() => null);
      const op = ops?.find((o) => o.op === "export" && Date.parse(o.time) >= since - 2000);
      if (!op && Date.now() - since < RESULT_WAIT_MS) return;
      clearInterval(timer.current);
      setWaiting(false);
      onDone();
      if (!op) return;
      if (op.ok) toast(`已导出${home ? "（含各槽位的 HOME）" : ""}，文件在浏览器的下载目录中`, "success");
      else toast(`导出未完成：${[op.error, op.detail].filter(Boolean).join("；")}`, "error");
    }, RESULT_POLL_MS);
  };

  const start = async (home: boolean) => {
    try {
      const since = Date.now();
      const ticket = await api.exportTicket(home);
      const a = document.createElement("a");
      a.href = `./api/export?ticket=${encodeURIComponent(ticket)}`;
      a.download = "";
      document.body.append(a);
      a.click();
      a.remove();
      watch(since, home);
    } catch (e) {
      toast(`无法导出：${errorText(e)}`, "error");
    }
  };

  const ask = () => {
    const home = withHome;
    const holds = `节点与订阅的凭据、通知渠道的地址${home ? "，以及各槽位的登录状态" : ""}`;
    const busy = home && running.length ? `槽位 ${running.join("、")} 正在运行，其 HOME 中的文件可能在导出期间变化；需要一致的备份时先停止这些槽位。` : "";
    const how = home ? "文件可能很大，边生成边下载，进度见浏览器的下载列表；中途出错时浏览器将下载标为失败。" : "";
    confirm({
      title: home ? "导出设置与各槽位的 HOME？" : "导出设置？",
      text: `导出文件未加密，包含${holds}。请妥善保管，经网络传输或存放到其他位置前自行加密。${busy}${how}`,
      action: "导出",
      onConfirm: () => void start(home),
    });
  };

  return (
    <Card className="panel">
      <PanelHead title="备份与迁移" hint="导出为一个文件，用于备份或迁移到其他数据目录、其他机器">
        <Button variant="outline" size="sm" onClick={ask} disabled={waiting}>
          {waiting ? <Loader2 className="spin" /> : <Download />}
          {waiting ? "导出中…" : "导出…"}
        </Button>
      </PanelHead>
      <p className="field-hint">内容为设置、节点、订阅、网关、通知渠道、槽位与身份；不含操作记录、历史与检测结果。</p>
      <label className="subscription-switch-label !font-normal">
        <input type="checkbox" checked={withHome} onChange={(e) => setWithHome(e.target.checked)} />
        包含各槽位的 HOME（含 Claude Code 的登录状态，文件可能很大）
      </label>
      <p className="field-hint">
        导入在命令行中进行，只恢复到新的数据目录：<code className="mono">cc-cluster --data-dir &lt;新目录&gt; import &lt;导出文件&gt;</code>。请仅导入自己导出的文件。
      </p>
    </Card>
  );
}
