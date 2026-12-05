// 总览页顶部的“开始使用”：添加出口 → 新建槽位 → 打开终端。三步都完成，或使用者选择“不再显示”后不再出现。
// 各步的按钮直接打开对应的对话框；完成的步骤打勾、不再显示按钮，尚不能做的步骤按钮不可用。
import { Check } from "lucide-react";
import type React from "react";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import type { State } from "@/lib/api";
import { loadOnboardingHidden, onboardingDone, onboardingSteps, saveOnboardingHidden, type AddKind } from "@/lib/onboarding";
import { cn } from "@/lib/utils";

export function GettingStarted({ state, add, openTerminal }: {
  state: State;
  /** 打开添加节点、添加订阅或新建槽位的对话框。 */
  add: (k: AddKind) => void;
  /** 打开“打开终端”对话框。 */
  openTerminal: () => void;
}) {
  const [hidden, setHidden] = useState(loadOnboardingHidden);
  const s = onboardingSteps(state);
  if (hidden || onboardingDone(s)) return null;
  const current = !s.exit ? 1 : !s.slot ? 2 : 3;

  return (
    <Card className="dashboard-panel onboard" aria-labelledby="onboard-title">
      <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-2">
        <div className="dashboard-panel-header">
          <h3 id="onboard-title">开始使用</h3>
          <p>完成以下三步，即可在槽位中使用 Claude Code。</p>
        </div>
        <Button
          variant="ghost"
          size="sm"
          onClick={() => {
            saveOnboardingHidden();
            setHidden(true);
          }}
        >
          不再显示
        </Button>
      </div>
      <ol className="onboard-steps">
        <Step n={1} done={s.exit} current={current === 1} title="添加出口" text="槽位的流量只经出口发出。添加自己的落地，或添加订阅后以其中的节点为出口。">
          <Button size="sm" onClick={() => add("node")}>添加节点</Button>
          <Button size="sm" variant="outline" onClick={() => add("sub")}>添加订阅</Button>
        </Step>
        <Step n={2} done={s.slot} current={current === 2} title="新建槽位" text="选择出口与要挂载的项目目录，创建并启动。">
          <Button size="sm" variant={current === 2 ? "default" : "outline"} disabled={!s.exit} onClick={() => add("slot")}>新建槽位</Button>
        </Step>
        <Step n={3} done={s.claude} current={current === 3} title="打开终端" text="在已就绪的槽位中打开终端并运行 Claude Code；槽内尚未安装时先安装。">
          <Button size="sm" variant={current === 3 ? "default" : "outline"} disabled={!s.slot} onClick={openTerminal}>打开终端</Button>
        </Step>
      </ol>
    </Card>
  );
}

function Step({ n, done, current, title, text, children }: { n: number; done: boolean; current: boolean; title: string; text: string; children: React.ReactNode }) {
  return (
    <li className={cn("onboard-step", done && "onboard-step-done", current && "onboard-step-current")} aria-current={current ? "step" : undefined}>
      <span className="onboard-mark" aria-hidden>{done ? <Check size={14} strokeWidth={3} /> : n}</span>
      <div className="min-w-0">
        <h4>
          {title}
          {done && <span className="sr-only">（已完成）</span>}
        </h4>
        <p>{text}</p>
        {!done && <div className="onboard-actions">{children}</div>}
      </div>
    </li>
  );
}
