// “系统”页的开机自动运行：是否已为该数据目录安装 systemd 用户服务及其状态。
// 网页不代为安装（要改用户的 systemd 配置，开启 linger 需要 root），只给出在宿主上执行的命令。
import { CommandLine } from "@/components/CopyButton";
import { Badge } from "@/components/ui/card";
import { api } from "@/lib/api";
import { usePolled } from "@/lib/live";

const enabledTone = (t?: string) => (t === "已启用" ? "success" : "warning");
const activeTone = (t?: string) => (t === "运行中" ? "success" : t === "运行失败" ? "danger" : "warning");

export function ServiceStatus() {
  // 在终端中安装后，页面在下一次读取时更新。
  const { data: s, error } = usePolled(api.service, 30_000);

  let hint = "读取中…";
  if (error) hint = `无法读取：${error}`;
  else if (s && !s.supported) hint = `${s.reason ?? "无法使用 systemd 用户服务"}。可改用系统自带的方式，在登录后运行 cc-cluster web --foreground --restore。`;
  else if (s && !s.name) hint = "未设置。在宿主上执行以下命令安装 systemd 用户服务：开机后自动运行网页界面与持续检测，并恢复此前已就绪的槽位。";
  else if (s?.name) hint = `服务 ${s.name}${s.current ? "，当前网页界面由该服务运行" : ""}。查看日志：journalctl --user -u ${s.name}`;

  return (
    <div className="subscription-switch-item !block space-y-2">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <div className="field-label">开机自动运行</div>
          <p className="field-hint !mt-0.5">{hint}</p>
        </div>
        <div className="flex shrink-0 flex-wrap justify-end gap-1.5">
          {s && !s.supported && <Badge variant="muted">不支持</Badge>}
          {s?.supported && !s.name && <Badge variant="warning">未设置</Badge>}
          {s?.name && s.enabled_text && <Badge variant={enabledTone(s.enabled_text)}>{s.enabled_text}</Badge>}
          {s?.name && s.active_text && <Badge variant={activeTone(s.active_text)}>{s.active_text}</Badge>}
        </div>
      </div>
      {s?.install && <CommandLine text={s.install} />}
      {s?.supported && s.linger_command && (
        <>
          <p className="field-hint">当前用户未开启 linger：开机后需该用户登录，服务才会启动。开启：</p>
          <CommandLine text={s.linger_command} />
        </>
      )}
    </div>
  );
}
