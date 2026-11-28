// 槽位详情“运维”页签里的端口转发：把宿主 127.0.0.1 上的端口接到槽内的 127.0.0.1。
import { Plus, X } from "lucide-react";
import { useId, useState } from "react";
import { useActions } from "@/components/Actions";
import { CopyButton } from "@/components/CopyButton";
import { ErrorBox } from "@/components/PageHeader";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { api, type Slot } from "@/lib/api";
import { usePolled } from "@/lib/live";

const PORT = "[1-9][0-9]{0,4}";

export function SlotForwards({ s }: { s: Slot }) {
  const { busy, run } = useActions();
  const id = useId();
  const key = `forward:${s.id}`;
  const [port, setPort] = useState("");
  const [hostPort, setHostPort] = useState("");
  // 开启或停止之后立即重新读取。
  const [rev, setRev] = useState(0);
  const { data, error } = usePolled(() => api.slotForwards(s.id), 5000, [s.id, rev]);
  const running = s.state !== "absent" && s.state !== "stopped";

  const add = async (e: React.FormEvent) => {
    e.preventDefault();
    const p = Number(port);
    const hp = hostPort ? Number(hostPort) : p;
    if (await run(key, "开启中…", () => api.slotForwardAdd(s.id, p, hp), (r) => `已将 127.0.0.1:${r.data.host_port} 转发到 ${s.id} 内的端口 ${p}`)) {
      setPort("");
      setHostPort("");
    }
    setRev((n) => n + 1);
  };
  const remove = async (p: number) => {
    await run(key, "停止中…", () => api.slotForwardRemove(s.id, p), `已停止端口 ${p} 的转发`);
    setRev((n) => n + 1);
  };

  return (
    <>
      <div className="platform-drawer-section-head">
        <h4>端口转发</h4>
        <p>在浏览器中访问槽内的开发服务器或登录回调：将本机 127.0.0.1 上的端口转发到槽内的同一地址。仅监听本机地址，槽位的出口不受影响；网页界面或槽位停止后转发随之结束。</p>
      </div>
      {error && <ErrorBox text={error} />}
      <div className="platform-ops-list">
        {data?.map((f) => {
          const url = `http://127.0.0.1:${f.host_port}`;
          return (
            <div className="platform-op-item" key={f.port}>
              <div className="platform-op-copy">
                <h5>
                  槽内端口 {f.port} → <a href={url} target="_blank" rel="noopener noreferrer">{url}</a>
                </h5>
                <p className="platform-op-hint">已接受 {f.conns} 个连接。从其他机器访问时请先建立 SSH 端口转发：ssh -L {f.host_port}:127.0.0.1:{f.host_port} &lt;本机地址&gt;</p>
              </div>
              <div className="flex shrink-0 flex-wrap justify-end gap-2">
                <CopyButton text={url} label="复制地址" variant="outline" />
                <Button variant="outline" onClick={() => remove(f.port)} disabled={!!busy[key]}><X />停止</Button>
              </div>
            </div>
          );
        })}
        <form className="platform-op-item" onSubmit={add}>
          <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-[13px] text-fg-2">
            <label className="flex items-center gap-2" htmlFor={`${id}-port`}>
              槽内端口
              <Input id={`${id}-port`} className="!w-[110px]" inputMode="numeric" pattern={PORT} title="1 至 65535 的端口号" required placeholder="例如 3000" value={port} onChange={(e) => setPort(e.target.value)} />
            </label>
            <label className="flex items-center gap-2" htmlFor={`${id}-host`}>
              宿主端口
              <Input id={`${id}-host`} className="!w-[110px]" inputMode="numeric" pattern={PORT} title="1 至 65535 的端口号" placeholder="默认相同" value={hostPort} onChange={(e) => setHostPort(e.target.value)} />
            </label>
            {!running && <span className="platform-op-hint">槽位未运行，启动后可开启转发。</span>}
          </div>
          <Button type="submit" variant="outline" disabled={!running || !!busy[key]}><Plus />{busy[key] ?? "开启转发"}</Button>
        </form>
      </div>
    </>
  );
}
