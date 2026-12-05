// 槽位：一格一张卡片，点开是带页签的详情页（概况、流量与连接、环境与挂载、运维）。
// “卡片网格 + 详情页”的版面和样式取自 Resin（MIT）webui 的 features/platforms/PlatformPage.tsx 与 PlatformDetailPage.tsx，内容是本项目的。
import { ArrowDown, ArrowLeftRight, Ban, Box, CopyPlus, Loader2, Pencil, Play, Plus, Power, RefreshCw, RotateCw, ShieldCheck, SlidersHorizontal, Sparkles, Terminal, Trash2, X } from "lucide-react";
import type React from "react";
import { useEffect, useId, useRef, useState } from "react";
import { useActions } from "@/components/Actions";
import type { OpenTerminalPreset } from "@/components/OpenTerminalDialog";
import { ExitCard } from "@/components/ExitCard";
import { ExitPicker, choiceOf, choiceReady, initialChoice, type ExitChoice } from "@/components/ExitPicker";
import { RegionIcon } from "@/components/Flag";
import { ERRORS, FORMAT, Field, FormGrid, FormSection, NameInput, SwitchItem } from "@/components/Form";
import { Menu, type MenuEntry } from "@/components/Menu";
import { NOTE_PLACEHOLDER, NoteDialog, type NoteTarget } from "@/components/NoteDialog";
import { SlotBridgeCalls, tmuxModeHints, tmuxModeNames } from "@/components/SlotBridgeCalls";
import { SlotCheckCard } from "@/components/SlotCheck";
import { SlotEditDialog, memoryInput, type SlotEditMode } from "@/components/SlotEditDialog";
import { SlotForwards } from "@/components/SlotForwards";
import { interruptNote, SlotSessions } from "@/components/SlotSessions";
import { ErrorBox, Fact, Page, PageHeader, Tabs, Tag, TileTitle, tabPanelProps, tileProps } from "@/components/PageHeader";
import { SlotTraffic } from "@/components/SlotTraffic";
import { Button } from "@/components/ui/button";
import { Badge, Card } from "@/components/ui/card";
import { Dialog } from "@/components/ui/dialog";
import { Input, Select, Textarea } from "@/components/ui/input";
import { useToast } from "@/components/ui/toast";
import { ID_HINT, NOTE_MAX, api, errorText, type NodeInfo, type Slot, type SlotInput, type SlotLive, type SlotState, type State, type TmuxMode } from "@/lib/api";
import { usePolled, usePolling } from "@/lib/live";
import { hasExit } from "@/lib/onboarding";
import { routeHash } from "@/lib/route";
import { dotTone, failedChecks, isRunning, isWired } from "@/lib/slot-state";
import { formatBytes, rateText, relativeTime, workerStatsText } from "@/lib/utils";

/** 槽位中将被中断的 Claude Code 会话与网页终端中的 shell，如“1 个正在执行的后台会话、1 个网页终端中的 shell”；
 *  没有时为空，各自查询失败时不计入。网页终端中的 Claude Code 已作为交互式会话计入。claude 表示其中有 Claude Code 会话。 */
async function interrupted(s: Slot): Promise<{ note: string; claude: boolean }> {
  if (s.state === "absent" || s.state === "stopped") return { note: "", claude: false };
  const [sessions, terms] = await Promise.all([api.slotSessions(s.id).catch(() => []), api.terminals().catch(() => [])]);
  const claude = interruptNote(sessions);
  const shells = terms.filter((t) => t.slot === s.id && t.kind === "shell").length;
  return { note: [claude, shells && `${shells} 个网页终端中的 shell`].filter(Boolean).join("、"), claude: !!claude };
}

/** 停止或重建 worker 之前的说明，如“其中有 1 个正在执行的后台会话，Claude Code 的对话记录保留。”；没有时为空。 */
async function sessionsNote(s: Slot): Promise<string> {
  const { note, claude } = await interrupted(s);
  if (!note) return "";
  return claude ? `其中有 ${note}，Claude Code 的对话记录保留。` : `其中有 ${note}。`;
}

interface Props {
  state: State | null;
  loadError: string | null;
  refresh: () => Promise<void>;
  goNetwork: () => void;
  goSubs: () => void;
  /** 打开着详情页的槽位；null 时显示卡片网格。 */
  open: string | null;
  setOpen: (id: string | null) => void;
  /** 打开“打开终端”对话框（在“终端”页）。 */
  openTerminal: (p: OpenTerminalPreset) => void;
  /** 从总览的“开始使用”请求打开对话框：为真时打开，随即调用 onAddHandled。 */
  addRequested: boolean;
  onAddHandled: () => void;
}

export const stateText: Record<SlotState, string> = {
  ready: "已接线",
  pending: "已接线 · 配置待应用",
  offline: "运行中 · 未接线",
  stopped: "已停止",
  absent: "未创建",
  hold: "手动断网",
  unknown: "状态未知",
};

/** 还不能新建槽位时的说明：槽位需要一个出口。 */
const NEED_EXIT = "请先在“节点与网关”页添加落地节点，或在“订阅管理”页添加订阅";

/** 出口为订阅中的节点时的说明。 */
const SUB_EXIT_HINT = "出口为订阅中的节点：出口地址为多人共用；节点已固定，不会自动更换";

/** 启动成功的提示；出口在槽位配置未改动时与上次不同，附上提醒。 */
function upDone(id: string, r: { exit: string; moved?: string }): string {
  return `${id} 已接线，出口 ${r.exit}` + (r.moved ? `。提醒：${r.moved}` : "");
}

/** 出口的种类：落地，或订阅中的节点（槽位专用的出口节点）。 */
function exitKind(landing?: NodeInfo): string {
  return landing?.direct ? "订阅节点" : "落地";
}

/** 出口的名称：订阅节点写节点名，落地写节点名称。 */
function exitName(s: Slot, landing?: NodeInfo): string {
  return landing?.direct && landing.source ? landing.source.name : s.landing;
}



interface Actions {
  up: (s: Slot, recreate?: boolean) => void;
  stop: (s: Slot) => void;
  hold: (s: Slot) => void;
  release: (s: Slot) => void;
  /** 打开终端：preset 中可指定目录与要附加的后台会话。 */
  terminal: (s: Slot, preset?: Omit<OpenTerminalPreset, "slot">) => void;
  note: (s: Slot) => void;
  edit: (s: Slot) => void;
  changeExit: (s: Slot) => void;
  /** 以该槽位为模板新建：复制设置，名称与出口重新选择。 */
  copy: (s: Slot) => void;
  /** 添加一个挂载目录；成功时返回 true。 */
  mount: (s: Slot, dir: string) => Promise<boolean>;
  unmount: (s: Slot, target: string) => void;
  remove: (s: Slot) => void;
  report: (s: Slot) => void;
}

function menuItems(s: Slot, a: Actions): (MenuEntry | "sep")[] {
  return [
    { label: "打开终端…", icon: Terminal, onSelect: () => a.terminal(s), disabled: s.state !== "ready" },
    { label: "重新探测并接线", icon: RefreshCw, onSelect: () => a.up(s), disabled: s.state === "hold" },
    { label: "重建 worker 并接线", icon: RotateCw, onSelect: () => a.up(s, true), disabled: s.state === "hold" },
    s.state === "hold" ? { label: "解除手动断网", icon: ShieldCheck, onSelect: () => a.release(s) } : { label: "手动断网", icon: Ban, onSelect: () => a.hold(s) },
    { label: "备注…", icon: Pencil, onSelect: () => a.note(s) },
    { label: "更换出口…", icon: ArrowLeftRight, onSelect: () => a.changeExit(s) },
    { label: "修改配置…", icon: SlidersHorizontal, onSelect: () => a.edit(s) },
    { label: "以此为模板新建…", icon: CopyPlus, onSelect: () => a.copy(s) },
    "sep",
    { label: "删除…", icon: Trash2, onSelect: () => a.remove(s), danger: true },
  ];
}

/** 主要的那个按钮：在运行就是“停止”，被断网就是“解除”，否则是“启动”。 */
function MainAction({ s, a, busy, size = "sm" }: { s: Slot; a: Actions; busy?: string; size?: "sm" | "default" }) {
  if (busy) {
    return (
      <Button variant="outline" size={size} disabled>
        <Loader2 className="spin" />
        {busy}
      </Button>
    );
  }
  if (isRunning(s)) return <Button variant="outline" size={size} onClick={() => a.stop(s)}><Power />停止</Button>;
  if (s.state === "hold") return <Button variant="outline" size={size} onClick={() => a.release(s)}><ShieldCheck />解除断网</Button>;
  return <Button variant={size === "sm" ? "success" : "default"} size={size} onClick={() => a.up(s)} disabled={s.state === "unknown"}><Play />启动</Button>;
}

export function SlotsPage({ state, loadError, refresh, goNetwork, goSubs, open, setOpen, openTerminal, addRequested, onAddHandled }: Props) {
  const toast = useToast();
  const { busy: allBusy, run: runAction, notify, confirm } = useActions();
  const opened = useRef(open);
  opened.current = open;
  const busy = (id: string): string | undefined => allBusy[`slot:${id}`];
  const run = <T,>(s: Slot, label: string, action: () => Promise<T>, done?: string | ((r: T) => string)) => runAction(`slot:${s.id}`, label, action, done);
  const [adding, setAdding] = useState(false);
  // 新建槽位时作为模板的槽位；从“新建槽位”按钮打开时为空。
  const [template, setTemplate] = useState<Slot | null>(null);
  const add = (t: Slot | null = null) => {
    setTemplate(t);
    setAdding(true);
  };
  useEffect(() => {
    if (!addRequested) return;
    setTemplate(null);
    setAdding(true);
    onAddHandled();
  }, [addRequested, onAddHandled]);
  const [deleting, setDeleting] = useState<Slot | null>(null);
  const [noting, setNoting] = useState<NoteTarget | null>(null);
  const [editing, setEditing] = useState<{ slot: Slot; mode: SlotEditMode } | null>(null);
  const [purge, setPurge] = useState(false);
  // 各槽位此刻的流量。
  const traffic = usePolling(api.traffic, 5000);

  const actions: Actions = {
    up: async (s, recreate = false) => {
      const up = () => run(s, recreate ? "重建中…" : "启动中…", () => api.slotUp(s.id, recreate), (r) => upDone(s.id, r.data));
      if (!recreate) return void up();
      const note = await sessionsNote(s);
      confirm({ title: `重建槽位 ${s.id} 的 worker？`, text: `将删除并重新创建 worker 容器，槽内正在运行的程序会中断。HOME 与身份保留。${note}`, action: "重建", onConfirm: up });
    },
    stop: async (s) => {
      const note = await sessionsNote(s);
      confirm({ title: `停止槽位 ${s.id}？`, text: `将停止 worker 容器并断开接线，槽内正在运行的程序会中断。${note}`, action: "停止", onConfirm: () => run(s, "停止中…", () => api.slotStop(s.id), `已停止 ${s.id}`) });
    },
    hold: (s) => run(s, "断网中…", () => api.slotHold(s.id, "通过网页界面手动断网"), `已断开 ${s.id} 的网络`),
    release: (s) => run(s, "解除中…", () => api.slotRelease(s.id), `已解除 ${s.id} 的手动断网，启动后恢复网络`),
    terminal: (s, preset) => openTerminal({ slot: s.id, ...preset }),
    note: (s) => setNoting({ kind: "slots", what: "槽位", id: s.id, note: s.note }),
    edit: (s) => setEditing({ slot: s, mode: "config" }),
    changeExit: (s) => setEditing({ slot: s, mode: "exit" }),
    copy: (s) => add(s),
    mount: (s, dir) => run(s, "保存中…", () => api.slotMountAdd(s.id, dir), `已为 ${s.id} 添加挂载 ${dir}，重建 worker 后生效`),
    unmount: (s, target) => void run(s, "保存中…", () => api.slotMountRemove(s.id, target), `已移除 ${s.id} 的挂载 ${target}，重建 worker 后生效`),
    remove: (s) => {
      setPurge(false);
      setDeleting(s);
    },
    report: (s) => run(s, "检测中…", () => api.nodeReport(s.landing), `已更新 ${s.landing} 的出口评估`),
  };

  const slots = state?.slots ?? null;
  // 有落地或订阅就能新建：不经中转时网关自动创建。
  const canAdd = !!state && hasExit(state);
  const current = open ? slots?.find((s) => s.id === open) : undefined;

  // 宿主或 Docker 重启后：此前已就绪的槽位都未接线，可一次全部启动。逐个进行，遇到失败即停，原因留在页面上。
  const restorable = slots?.filter((s) => s.restorable) ?? [];
  const restoring = restorable.some((s) => busy(s.id));
  const restore = async () => {
    for (const s of restorable) {
      if (!(await run(s, "启动中…", () => api.slotUp(s.id, false, true), (r) => upDone(s.id, r.data)))) break;
    }
  };

  // 批量启动与停止：逐个进行，某个失败时照常显示原因，继续处理其余的。手动断网的槽位须先解除，不在其内。
  const startable = slots?.filter((s) => s.state === "stopped" || s.state === "absent") ?? [];
  const stoppable = slots?.filter(isRunning) ?? [];
  const startAll = async () => {
    const list = startable;
    let ok = 0;
    for (const s of list) {
      if (await run(s, "启动中…", () => api.slotUp(s.id, false), (r) => upDone(s.id, r.data))) ok++;
    }
    if (ok < list.length) notify({ tone: "warning", text: `已启动 ${ok} 个槽位，${list.length - ok} 个启动失败，原因见各自的提示。` });
  };
  const stopAll = async () => {
    const list = stoppable;
    const found = await Promise.all(list.map(interrupted));
    const notes = list.map((s, i) => (found[i].note ? `${s.id} 有 ${found[i].note}` : "")).filter(Boolean);
    const claude = found.some((f) => f.claude);
    confirm({
      title: `停止全部 ${list.length} 个运行中的槽位？`,
      text: `将依次停止 ${list.map((s) => s.id).join("、")} 的 worker 容器并断开接线，槽内正在运行的程序会中断。${notes.length ? `其中 ${notes.join("；")}${claude ? "，Claude Code 的对话记录保留" : ""}。` : ""}`,
      action: "全部停止",
      onConfirm: async () => {
        for (const s of list) await run(s, "停止中…", () => api.slotStop(s.id), `已停止 ${s.id}`);
      },
    });
  };
  const bulk = slots !== null && slots.length > 0 && (
    <Menu
      label="批量操作"
      // 有槽位正在启动、停止等时不可用，免得同一个槽位被重复操作。
      disabled={!!state?.docker_error || slots.some((s) => busy(s.id))}
      items={[
        { label: `全部启动（${startable.length}）`, icon: Play, onSelect: () => void startAll(), disabled: startable.length === 0 },
        { label: `全部停止（${stoppable.length}）`, icon: Power, onSelect: () => void stopAll(), disabled: stoppable.length === 0 },
      ]}
    />
  );

  const alerts = (
    <>
      {loadError && <ErrorBox text={loadError} />}
      {state?.docker_error && <ErrorBox text={`无法连接 Docker，以下仅显示配置，状态未知：${state.docker_error}`} />}
    </>
  );

  const dialogs = (
    <>
      {state && (
        <AddSlotDialog
          open={adding}
          template={template}
          state={state}
          refresh={refresh}
          onClose={() => setAdding(false)}
          onCreated={async (id, warnings, start) => {
            setAdding(false);
            await refresh();
            // 创建时的提醒需要读完并处理，留在页面上，不放进短暂的提示条。
            if (warnings.length) notify({ tone: "warning", text: warnings.join("\n") });
            if (start) void runAction(`slot:${id}`, "启动中…", () => api.slotUp(id, false), (r) => upDone(id, r.data));
            else toast(`已创建槽位 ${id}，点击“启动”接线。`);
          }}
        />
      )}

      {state && (
        <SlotEditDialog
          slot={editing?.slot ?? null}
          mode={editing?.mode ?? "config"}
          state={state}
          refresh={refresh}
          onClose={() => setEditing(null)}
          onSaved={async (s, warnings) => {
            setEditing(null);
            await refresh();
            toast(`已保存槽位 ${s.id} 的配置，重新接线后生效。`);
            if (warnings.length) notify({ tone: "warning", text: warnings.join("\n") });
          }}
        />
      )}

      <NoteDialog
        target={noting}
        onClose={() => setNoting(null)}
        onSaved={(text) => {
          setNoting(null);
          toast(text);
          void refresh();
        }}
      />

      <Dialog
        open={!!deleting}
        onClose={() => setDeleting(null)}
        title={`删除槽位 ${deleting?.id ?? ""}？`}
        description="将删除 worker 容器并断开接线。默认保留 HOME 与身份，以同一名称重新创建槽位时沿用。"
        footer={
          <>
            <Button variant="outline" onClick={() => setDeleting(null)}>取消</Button>
            <Button
              variant="destructive"
              onClick={() => {
                const s = deleting!;
                setDeleting(null);
                // 删除成功后才离开详情页；失败时留在原处，原因显示在页面上。
                void run(s, "删除中…", () => api.removeSlot(s.id, purge), `已删除 ${s.id}`).then((ok) => ok && opened.current === s.id && setOpen(null));
              }}
            >
              删除
            </Button>
          </>
        }
      >
        <SwitchItem label="同时删除 HOME 与身份" hint="槽内的登录状态与文件将丢失，无法恢复。" checked={purge} onChange={setPurge} />
      </Dialog>
    </>
  );

  if (current && state) {
    return (
      <>
        <SlotDetail s={current} state={state} live={traffic?.slots[current.id]} busy={busy(current.id)} a={actions} alerts={alerts} onBack={() => setOpen(null)} />
        {dialogs}
      </>
    );
  }

  return (
    <Page className="platform-page">
      <PageHeader
        title="槽位"
        subtitle="管理槽位，查看状态与出口。"
        actions={
          <>
            {restorable.length > 0 && (
              <Button variant="outline" onClick={restore} disabled={restoring}>
                {restoring ? <Loader2 className="animate-spin" /> : <RotateCw />}
                恢复接线（{restorable.length}）
              </Button>
            )}
            {bulk}
            <Button onClick={() => add()} disabled={!canAdd}>
              <Plus />
              新建槽位
            </Button>
          </>
        }
      />
      {restorable.length > 0 && !restoring && (
        <ErrorBox tone="warning" text={`${restorable.length} 个槽位此前已就绪，现未接线（宿主或 Docker 可能重启过）：${restorable.map((s) => s.id).join("、")}。点击“恢复接线”逐个启动。`} />
      )}
      {alerts}
      {/* 已有槽位但落地、网关、订阅都已删除时，“新建槽位”不可用：原因写在页面上，不只放在按钮的悬停提示里。 */}
      {!canAdd && !!slots?.length && <ErrorBox tone="warning" text={`无法新建槽位：${NEED_EXIT}。`} />}

      <Card className="platform-cards-container">
        {slots === null && !loadError && <p className="muted">正在加载槽位…</p>}

        {slots && slots.length === 0 && (
          <div className="empty-box plain flex-col !gap-3 !py-12">
            <Sparkles size={20} />
            <p className="text-[15px] font-semibold text-fg">暂无槽位</p>
            <p className="max-w-[460px] text-center text-[13px]">{canAdd ? "新建槽位时选择出口（自己的落地，或订阅中的节点），并指定要挂载的项目目录。" : `${NEED_EXIT}。`}</p>
            {canAdd ? (
              <Button onClick={() => add()}>新建槽位</Button>
            ) : (
              <div className="flex flex-wrap justify-center gap-2">
                <Button onClick={goNetwork}>前往“节点与网关”</Button>
                <Button variant="outline" onClick={goSubs}>前往“订阅管理”</Button>
              </div>
            )}
          </div>
        )}

        {slots && slots.length > 0 && (
          <div className="tile-grid">
            {slots.map((s) => <SlotTile key={s.id} s={s} state={state!} live={traffic?.slots[s.id]} busy={busy(s.id)} a={actions} onOpen={() => setOpen(s.id)} />)}
          </div>
        )}
      </Card>
      {dialogs}
    </Page>
  );
}

function StateBadges({ s }: { s: Slot }) {
  const fails = failedChecks(s);
  return (
    <>
      {s.state === "hold" && <Badge variant="danger" title={s.hold_reason}>已断网</Badge>}
      {s.watch?.status === "changed" && <Badge variant="danger" title={s.watch.detail}>出口已变更</Badge>}
      {s.watch?.status === "unreachable" && <Badge variant="warning" title={s.watch.detail}>无法连接</Badge>}
      {fails.length > 0 && (
        <Badge variant="danger" title={`${fails.length} 项未通过：${fails.map((i) => i.name).join("、")}。详情见槽位的“概况”页签。`}>
          自检未通过
        </Badge>
      )}
      {s.tmux_bridge && (
        <Badge variant="warning" title={`宿主桥接已开启，权限为“${tmuxModeNames[s.tmux_mode ?? "open"]}”：槽内经它执行的命令在宿主上运行，使用宿主的权限与网络，不受该槽位的网络限制，断网对其无效。${s.tmux_alive ? "宿主 tmux 正在运行。" : "宿主 tmux 未运行。"}`}>
          宿主桥接
        </Badge>
      )}
      {s.state === "pending" && <Badge variant="warning" title="配置在上次接线后有改动，重新启动后生效">待应用</Badge>}
      {s.state === "offline" && <Badge variant="warning" title="容器正在运行但未接线，槽内无网络">未接线</Badge>}
    </>
  );
}

function SlotTile({ s, state, live, busy, a, onOpen }: { s: Slot; state: State; live?: SlotLive; busy?: string; a: Actions; onOpen: () => void }) {
  const landing = state.nodes.find((n) => n.id === s.landing);
  const wired = isWired(s);
  return (
    <div {...tileProps(onOpen)}>
      <div className="tile-head">
        <RegionIcon code={landing?.region} from={landing?.region_from} icon={Box} />
        <div className="tile-title">
          <TileTitle href={routeHash("slots", [s.id])} name={s.id} note={s.note} label={`槽位 ${s.id}，打开详情`} />
          <p><span className={`status-dot mr-1.5 inline-block align-middle ${dotTone(s)}`} />{stateText[s.state]}</p>
        </div>
        <Menu items={menuItems(s, a)} disabled={!!busy} />
      </div>

      <div className="tile-figures">
        <div className="tile-figure"><span>下行</span><strong className="num">{live ? rateText(live.down_bps) : "—"}</strong></div>
        <div className="tile-figure"><span>上行</span><strong className="num">{live ? rateText(live.up_bps) : "—"}</strong></div>
        <div className="tile-figure"><span>连接</span><strong className="num">{live ? live.conns : "—"}</strong></div>
      </div>

      <div className="platform-tile-facts">
        <span className="platform-fact"><span>{exitKind(landing)}</span><strong>{exitName(s, landing)}</strong></span>
        <span className="platform-fact"><span>网关</span><strong>{s.gateway}</strong></span>
        <StateBadges s={s} />
      </div>

      <div className="platform-tile-foot">
        <span className="min-w-0 flex-1 truncate" title={wired && s.applied_at ? `最近一次槽内复测通过：${relativeTime(s.applied_at)}` : undefined}>
          {s.exit_ip ? <><span className="mono font-semibold text-fg">{s.exit_ip}</span>{s.exit_where ? ` · ${s.exit_where}` : ""}</> : "尚未探测到出口"}
        </span>
        <MainAction s={s} a={a} busy={busy} />
      </div>
    </div>
  );
}

type DetailTab = "overview" | "traffic" | "env" | "ops";

interface DetailProps {
  s: Slot;
  state: State;
  /** 此刻的流量；没接线或还没采样到时没有。 */
  live?: SlotLive;
  busy?: string;
  a: Actions;
  alerts: React.ReactNode;
  onBack: () => void;
}

/** 添加一个挂载目录。 */
function MountForm({ busy, onAdd }: { busy: boolean; onAdd: (dir: string) => Promise<boolean> }) {
  const [dir, setDir] = useState("");
  return (
    <form
      className="flex items-center gap-2"
      onSubmit={async (e) => {
        e.preventDefault();
        if (await onAdd(dir.trim())) setDir("");
      }}
    >
      <Input aria-label="要挂载的目录" className="min-w-0 flex-1" required pattern="\s*(/|~/).*" title="本机的绝对路径，或以 ~/ 开头" spellCheck={false} placeholder="例如 /data/projects/app 或 ~/projects/app" value={dir} onChange={(e) => setDir(e.target.value)} />
      <Button type="submit" variant="outline" size="sm" disabled={busy}><Plus />添加</Button>
    </form>
  );
}

/** 链路上的一站：一行，名称在左，取值、说明与标签在右。 */
function Hop({ label, name, sub, children }: { label: string; name: string; sub?: string; children?: React.ReactNode }) {
  return (
    <div className="chain-hop">
      <span>{label}</span>
      <div className="chain-hop-body">
        <strong className="mono" title={name}>{name}</strong>
        {sub && <small>{sub}</small>}
        {children}
      </div>
    </div>
  );
}

function SlotDetail({ s, state, live, busy, a, alerts, onBack }: DetailProps) {
  const [tab, setTab] = useState<DetailTab>("overview");
  // 最近 24 小时的趋势：只有详情页用得到，列表页不请求。
  const history = usePolling(() => api.history(24), 60_000);
  const panel = useId();
  const wired = isWired(s);
  const landing = state.nodes.find((n) => n.id === s.landing);
  const gateway = state.gateways.find((g) => g.id === s.gateway);
  const gatewayUp = gateway?.container === "running" && gateway.core_ready;
  const limits = [s.cpus ? `${s.cpus} 核` : "", formatBytes(s.memory_bytes)].filter(Boolean).join(" · ");
  // worker 的 CPU 与内存占用：在运行时每 5 秒读取一次（每次约 1～2 秒）。
  const running = isRunning(s);
  const { data: stats } = usePolled(() => (running ? api.slotStats(s.id) : Promise.resolve(null)), 5_000, [s.id, running]);
  const fakes = [s.fake_dmi ? "机型信息" : "", s.fake_proc ? "CPU 与内存" : ""].filter(Boolean).join("、");
  const inheritsTZ = !!s.tz && s.tz === landing?.tz;
  const arrow = <ArrowDown size={14} className="chain-arrow" aria-hidden />;
  const gatewayText = !gateway ? "已不存在" : gatewayUp ? "运行中" : gateway.container === "running" ? "核心未就绪" : "未运行";

  return (
    <Page className="platform-page platform-detail-page">
      <PageHeader
        back={{ label: "全部槽位", onClick: onBack }}
        title={s.id}
        note={s.note}
        subtitle="出口、流量、环境与运维。"
        actions={
          <>
            {s.state === "ready" && !busy && <Button variant="outline" onClick={() => a.terminal(s)}><Terminal />打开终端</Button>}
            <MainAction s={s} a={a} busy={busy} size="default" />
          </>
        }
      />
      {alerts}

      <Card className="platform-directory-card platform-detail-header-card">
        <div className="platform-detail-header-main">
          <div className="flex min-w-0 items-center gap-3">
            <RegionIcon code={landing?.region} from={landing?.region_from} icon={Box} size="detail" />
            <div className="min-w-0">
              <h3 className="truncate">{s.exit_ip && wired ? <span className="mono">{s.exit_ip}</span> : s.id}</h3>
              <p>
                <span className={`status-dot mr-1.5 inline-block align-middle ${dotTone(s)}`} />
                {stateText[s.state]}
                {wired && s.exit_where && ` · ${s.exit_where}`}
                {wired && s.applied_at && ` · ${relativeTime(s.applied_at)}槽内复测通过`}
                {s.state === "hold" && s.hold_reason && ` · ${s.hold_reason}`}
              </p>
            </div>
          </div>
          <div className="platform-detail-header-meta">
            <div className="flex flex-wrap justify-end gap-1.5">
              {wired && !s.watch?.status && <Badge variant="success">已接线</Badge>}
              {s.watch?.status === "ok" && <Badge variant="success">检测正常</Badge>}
              <StateBadges s={s} />
            </div>
            <span>{live ? `↓ ${rateText(live.down_bps)} · ↑ ${rateText(live.up_bps)} · ${live.conns} 条连接` : "无实时流量"}</span>
            {running && stats && <span title={`worker 中有 ${stats.pids} 个进程；内存不含可回收的文件缓存`}>{workerStatsText(stats)}</span>}
          </div>
        </div>
        <div className="platform-detail-header-footer">
          <div className="platform-tile-facts">
            <Fact k={exitKind(landing)}>{exitName(s, landing)}</Fact>
            <Fact k="网关">{s.gateway}</Fact>
            {gateway?.transit && <Fact k="中转">{gateway.transit}</Fact>}
            <Fact k="用户">{s.user}</Fact>
            <Fact k="时区">{s.tz || "未设置"}</Fact>
            {limits && <Fact k="资源上限">{limits}</Fact>}
          </div>
        </div>
      </Card>

      <Card className="platform-cards-container platform-detail-main-card">
        <Tabs
          label="槽位详情板块"
          panel={panel}
          value={tab}
          onChange={setTab}
          items={[["overview", "概况"], ["traffic", "流量与连接"], ["env", "环境与挂载"], ["ops", "运维"]]}
        />

        <div className="flex min-w-0 flex-col gap-3" {...tabPanelProps(panel, tab)}>
        {tab === "overview" && (
          <div className="grid items-start gap-3.5 min-[1100px]:grid-cols-2">
            <ExitCard
              report={landing?.exit_report}
              currentIP={wired ? s.exit_ip : undefined}
              busy={busy === "检测中…"}
              onRefresh={() => a.report(s)}
            />

            <Card className="panel">
              <div className="panel-head">
                <div>
                  <h3>链路</h3>
                  <p>流量从槽位到出口依次经过的节点</p>
                </div>
                <Button variant="outline" size="sm" onClick={() => a.changeExit(s)} disabled={!!busy}><ArrowLeftRight />更换出口</Button>
              </div>
              <div className="chain">
                <Hop label="槽位" name={s.id} sub={s.user} />
                {arrow}
                <Hop label="网关" name={s.gateway} sub={gatewayText}>
                  {gateway && !gateway.transit && <Tag title="不经中转，直接连接出口节点">不经中转</Tag>}
                  {gateway && gatewayUp && !gateway.config_current && <Tag tone="warn" title="节点或槽位的设置有改动，重新启动槽位后生效">配置待更新</Tag>}
                </Hop>
                {gateway?.transit && <>{arrow}<Hop label="中转" name={gateway.transit} /></>}
                {arrow}
                <Hop label={exitKind(landing)} name={exitName(s, landing)} sub={landing ? `${landing.type} · ${landing.server}:${landing.port}` : "已不存在"}>
                  {landing?.direct && <Tag tone="warn" title={SUB_EXIT_HINT}>多人共用</Tag>}
                </Hop>
                {wired && s.exit_ip && <>{arrow}<Hop label="出口" name={s.exit_ip} sub={s.exit_where} /></>}
              </div>
              {landing?.expect_exit_ip && (
                <div className="kv-grid">
                  <div className="kv"><span>预期出口</span><strong className="mono">{landing.expect_exit_ip}</strong></div>
                </div>
              )}
              <div className={`callout ${s.watch?.status === "changed" ? "callout-error" : s.watch?.status === "unreachable" ? "callout-warning" : s.watch?.status === "ok" ? "callout-success" : "callout-info"}`}>
                <ShieldCheck size={15} />
                <span>
                  <b>持续检测：</b>
                  {!s.watch && (wired ? "尚未检测。网页界面运行期间，默认每 2 分钟检测一次连通性与出口。" : "仅检测已接线的槽位。")}
                  {s.watch?.status === "ok" && `正常，${relativeTime(s.watch.at)}检测，出口未变。`}
                  {s.watch?.status === "unreachable" && `无法连接，自${relativeTime(s.watch.since)}起。槽位当前无网络，出口恢复后自动恢复。`}
                  {s.watch?.status === "changed" && `出口已变更：${s.watch.detail}，已自动断网。`}
                </span>
              </div>
            </Card>
            <SlotCheckCard s={s} />
          </div>
        )}

        {tab === "traffic" && <SlotTraffic s={s} live={live} history={history} />}

        {tab === "env" && (
          <div className="platform-detail-tabpanel">
            <div className="platform-drawer-section-head">
              <h4>槽内环境</h4>
              <p>槽内程序可见的身份与硬件信息。</p>
            </div>
            <div><Button variant="outline" size="sm" onClick={() => a.edit(s)}><SlidersHorizontal />修改配置</Button></div>
            <div className="kv-grid">
              <div className="kv"><span>用户</span><strong className="mono">{s.user}</strong></div>
              <div className="kv"><span>主机名</span><strong className="mono">{s.hostname}</strong></div>
              <div className="kv"><span>HOME</span><strong className="mono">{s.home}</strong></div>
              <div className="kv">
                <span>时区</span>
                <strong className="flex flex-wrap items-center gap-1.5">
                  <span className="mono">{s.tz || "未设置"}</span>
                  {inheritsTZ && landing?.tz_fallback && <Tag tone="warn" title="带时区信息的探测地址均无响应，暂用默认值；下次启动时重新探测，也可为落地指定时区">默认值</Tag>}
                  {inheritsTZ && landing?.tz_auto && !landing.tz_fallback && <Tag title="按探测到的出口所在地自动设置，保存在落地上">随出口</Tag>}
                </strong>
              </div>
              <div className="kv"><span>资源上限</span><strong>{limits || "不限制"}</strong></div>
              <div className="kv"><span>硬件信息</span><strong>{fakes ? `按该槽位的设置显示：${fakes}` : "机型信息已屏蔽，CPU 与内存为宿主的实际值"}</strong></div>
            </div>
            {s.tmux_bridge && (
              <div className="callout callout-warning">
                <Terminal size={15} />
                <span>宿主桥接已开启，权限为“{tmuxModeNames[s.tmux_mode ?? "open"]}”，宿主 tmux {s.tmux_alive ? "正在运行" : "未运行"}。经它执行的命令在宿主上运行，不经该出口。</span>
              </div>
            )}

            <div className="platform-drawer-section-head mt-2">
              <h4>挂载的目录</h4>
              <p>槽内路径与宿主相同，~ 下有同名的快捷方式。挂载的增删在重建 worker 后生效。</p>
            </div>
            {s.git_read_only && (
              <div className="callout callout-success">
                <ShieldCheck size={15} />
                <span>.git 只读已开启：挂载的目录本身及其下一级目录中、创建 worker 时已存在的 .git 以只读方式挂载，槽内无法改写 Git 钩子与配置，也无法提交。之后新建或克隆的仓库在重建 worker 后受保护。可在“修改配置”中关闭。</span>
              </div>
            )}
            {s.mounts.length === 0 ? (
              <div className="empty-box plain"><p>未挂载项目目录。在项目目录中执行进入命令时，会询问是否挂载。</p></div>
            ) : (
              <div className="flex flex-col gap-2">
                {s.mounts.map((m) => (
                  <div key={m.target} className="flex items-center gap-2">
                    <code className="code-line min-w-0 flex-1">{m.source === m.target ? m.source : `${m.source} → ${m.target}`}</code>
                    {m.read_only && <Tag>只读</Tag>}
                    <Button variant="outline" size="sm" aria-label={`移除挂载 ${m.target}`} disabled={!!busy} onClick={() => a.unmount(s, m.target)}><X />移除</Button>
                  </div>
                ))}
              </div>
            )}
            <MountForm busy={!!busy} onAdd={(dir) => a.mount(s, dir)} />
          </div>
        )}

        {tab === "ops" && (
          <div className="platform-detail-tabpanel platform-ops-tabpanel">
            <SlotSessions s={s} onAttach={(c) => a.terminal(s, { dir: c.cwd, attach: c.id })} />
            {s.tmux_bridge && <SlotBridgeCalls s={s} />}
            <SlotForwards s={s} />
            <div className="platform-drawer-section-head">
              <h4>运维操作</h4>
              <p>以下操作立即对该槽位生效，请谨慎执行。</p>
            </div>
            <div className="platform-ops-list">
              <Op title="打开终端" hint="在网页中运行 Claude Code 或 shell；对话框中也给出在本机终端进入的命令。槽位须已就绪。">
                <Button variant="outline" onClick={() => a.terminal(s)} disabled={s.state !== "ready"}><Terminal />打开终端</Button>
              </Op>
              <Op title="更换出口" hint="更换网关或落地。保存后自动撤线，无需先停止或断网。">
                <Button variant="outline" onClick={() => a.changeExit(s)} disabled={!!busy}><ArrowLeftRight />更换出口</Button>
              </Op>
              <Op title="重新探测并接线" hint="按已保存的配置重新探测链路与出口，通过后为槽位接线；不修改配置。">
                <Button variant="outline" onClick={() => a.up(s)} disabled={!!busy || s.state === "hold"}><RefreshCw />重新接线</Button>
              </Op>
              <Op title="重建 worker 并接线" hint="删除并重新创建 worker 容器，HOME 与身份保留；槽内正在运行的程序将中断。">
                <Button variant="outline" onClick={() => a.up(s, true)} disabled={!!busy || s.state === "hold"}><RotateCw />重建 worker</Button>
              </Op>
              {s.state === "hold" ? (
                <Op title="解除手动断网" hint="解除后启动槽位即可恢复网络。">
                  <Button variant="outline" onClick={() => a.release(s)} disabled={!!busy}><ShieldCheck />解除断网</Button>
                </Op>
              ) : (
                <Op title="手动断网" hint="立即断开该槽位的网络，容器保留；解除前不会重新接线。">
                  <Button variant="outline" onClick={() => a.hold(s)} disabled={!!busy}><Ban />手动断网</Button>
                </Op>
              )}
              <Op title="备注" hint="仅用于显示，可随时修改，不影响运行中的槽位。">
                <Button variant="outline" onClick={() => a.note(s)}><Pencil />修改备注</Button>
              </Op>
              <Op title="删除槽位" hint="删除 worker 容器并断开接线；默认保留 HOME 与身份。">
                <Button variant="destructive" onClick={() => a.remove(s)} disabled={!!busy}><Trash2 />删除槽位</Button>
              </Op>
            </div>
          </div>
        )}
        </div>
      </Card>
    </Page>
  );
}

function Op({ title, hint, children }: { title: string; hint: string; children: React.ReactNode }) {
  return (
    <div className="platform-op-item">
      <div className="platform-op-copy">
        <h5>{title}</h5>
        <p className="platform-op-hint">{hint}</p>
      </div>
      {children}
    </div>
  );
}

const emptySlot = (): SlotInput => ({ id: "", note: "", gateway: "", landing: "", mounts: [], memory: "", cpus: 0, user: "user", hostname: "", tz: "", fake_dmi: false, fake_proc: false, git_read_only: false, tmux_bridge: false, tmux_mode: "confirm" });

/**
 * 以现有槽位为模板的初始取值：复制资源上限、机型与 /proc 的显示方式、.git 只读与宿主桥接；
 * 名称、备注、用户名与主机名（身份）、时区（随出口而定）不复制。项目目录与线路另行复制。
 */
const fromTemplate = (t: Slot): SlotInput => ({
  ...emptySlot(),
  memory: memoryInput(t.memory_bytes),
  cpus: t.cpus ?? 0,
  fake_dmi: !!t.fake_dmi,
  fake_proc: !!t.fake_proc,
  git_read_only: !!t.git_read_only,
  tmux_bridge: !!t.tmux_bridge,
  tmux_mode: t.tmux_mode ?? "confirm",
});

function AddSlotDialog({ open, template, state, refresh, onClose, onCreated }: { open: boolean; template: Slot | null; state: State; refresh: () => Promise<void>; onClose: () => void; onCreated: (id: string, warnings: string[], start: boolean) => void }) {
  const [slot, setSlot] = useState<SlotInput>(emptySlot);
  const [mounts, setMounts] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [wasOpen, setWasOpen] = useState(false);
  const [exit, setExit] = useState<ExitChoice>(() => initialChoice(state));

  // 每次打开时重置表单，并预选第一个落地与线路；以槽位为模板时填入它的设置、项目目录与线路，出口仍按默认预选。
  if (open !== wasOpen) {
    setWasOpen(open);
    if (open) {
      setSlot(template ? fromTemplate(template) : emptySlot());
      setMounts(template ? template.mounts.map((m) => m.source).join("\n") : "");
      setError("");
      setExit(template ? { ...initialChoice(state), gateway: choiceOf(template, state).gateway } : initialChoice(state));
    }
  }

  // start 为真时创建后接着启动（与卡片上的“启动”相同）。
  const save = async (start: boolean) => {
    setSaving(true);
    setError("");
    try {
      const base = { ...slot, id: slot.id.trim(), mounts: mounts.split("\n").map((m) => m.trim()).filter(Boolean), gateway: exit.gateway };
      const r = await api.addSlot(exit.source === "sub" ? { ...base, landing: "", exit_sub: exit.pick.sub, exit_name: exit.pick.name } : { ...base, landing: exit.landing });
      onCreated(slot.id.trim(), r.data.warnings, start);
    } catch (e) {
      setError(errorText(e));
    } finally {
      setSaving(false);
    }
  };
  const ready = !saving && !!slot.id.trim() && choiceReady(exit);

  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={template ? `以 ${template.id} 为模板新建槽位` : "新建槽位"}
      busy={saving}
      error={error}
      form
      onSubmit={() => void save(true)}
      description={`${template ? `已填入槽位 ${template.id} 的项目目录、线路、资源上限、.git 只读与宿主桥接等设置；名称与出口需重新选择，身份（用户名、主机名、MAC 等）重新生成。` : ""}“创建并启动”在创建后探测链路与出口，通过后为槽位接线；“仅创建”只保存配置，之后在槽位上点击“启动”。`}
      className="!w-[min(840px,calc(100vw-36px))]"
      footer={
        <>
          <Button variant="outline" onClick={onClose}>取消</Button>
          <Button variant="outline" disabled={!ready} onClick={() => void save(false)}>仅创建</Button>
          <Button type="submit" disabled={!ready}>{saving ? "创建中…" : "创建并启动"}</Button>
        </>
      }
    >
      <div className="flex flex-col gap-5">
        <FormSection title="基础">
          <FormGrid>
            <Field label="名称" hint={ID_HINT} error={ERRORS.id} required>
              <NameInput aria-label="槽位名称" value={slot.id} placeholder="例如 work-a" onChange={(e) => setSlot({ ...slot, id: e.target.value })} />
            </Field>
            <Field label="备注">
              <Input aria-label="槽位备注" value={slot.note} maxLength={NOTE_MAX} placeholder={NOTE_PLACEHOLDER} onChange={(e) => setSlot({ ...slot, note: e.target.value })} />
            </Field>
          </FormGrid>
        </FormSection>

        <FormSection title="出口">
          <FormGrid>
            <ExitPicker state={state} active={open} value={exit} onChange={setExit} refresh={refresh} />
          </FormGrid>
        </FormSection>

        <FormSection title="项目目录" hint="每行一个本机目录：绝对路径，或以 ~/ 开头（运行 cc-cluster 的用户的主目录）。槽内路径相同，槽内主目录下有同名的快捷方式。不能挂载整个主目录。">
          <Textarea aria-label="挂载的目录" rows={3} spellCheck={false} placeholder="/data/projects" value={mounts} onChange={(e) => setMounts(e.target.value)} />
          <SwitchItem wide label=".git 只读" hint={slot.git_read_only ? "挂载的目录本身及其下一级目录中的 .git 以只读方式挂载：槽内无法改写 Git 钩子与配置，也无法提交" : "默认关闭：槽内可以提交；槽内改写的 Git 钩子与配置会在宿主上执行 git 时运行"} checked={slot.git_read_only} onChange={(git_read_only) => setSlot({ ...slot, git_read_only })} />
        </FormSection>

        <FormSection title="资源与身份" hint="均为选填。">
          <FormGrid>
            <Field label="CPU 核数">
              <Input aria-label="CPU 核数" type="number" min={0} step={0.5} placeholder="不限" value={slot.cpus || ""} onChange={(e) => setSlot({ ...slot, cpus: Number(e.target.value) || 0 })} />
            </Field>
            <Field label="内存上限" error={ERRORS.memory}>
              <Input aria-label="内存上限" {...FORMAT.memory} placeholder="例如 8g，留空不限" value={slot.memory} onChange={(e) => setSlot({ ...slot, memory: e.target.value })} />
            </Field>
            <Field label="用户名">
              <Input aria-label="用户名" placeholder="user" value={slot.user} onChange={(e) => setSlot({ ...slot, user: e.target.value })} />
            </Field>
            <Field label="主机名">
              <Input aria-label="主机名" placeholder="留空则按“用户名-机型”生成" value={slot.hostname} onChange={(e) => setSlot({ ...slot, hostname: e.target.value })} />
            </Field>
            <Field label="时区" wide error={ERRORS.tz} hint="留空则沿用落地的时区（首次启动时按出口所在地设置）。">
              <Input aria-label="时区" {...FORMAT.tz} placeholder="例如 America/Los_Angeles" value={slot.tz} onChange={(e) => setSlot({ ...slot, tz: e.target.value })} />
            </Field>
            <SwitchItem label="覆盖机型信息" hint={slot.fake_dmi ? "使用该槽位自己的机型信息覆盖 DMI" : "默认屏蔽 DMI 信息"} checked={slot.fake_dmi} onChange={(fake_dmi) => setSlot({ ...slot, fake_dmi })} />
            <SwitchItem label="按限额显示 CPU 与内存" hint={slot.fake_proc ? "/proc/cpuinfo 与 meminfo 按上述限额显示（需填写 CPU 或内存）" : "默认显示宿主的 CPU 与内存"} checked={slot.fake_proc} onChange={(fake_proc) => setSlot({ ...slot, fake_proc })} />
            <SwitchItem wide label="宿主 tmux 桥接" hint={slot.tmux_bridge ? "槽内的 Claude 可操作宿主上该槽位专用的 tmux；其中的命令使用宿主的权限与网络，不受该槽位的网络限制" : "默认关闭：槽内无法访问宿主"} checked={slot.tmux_bridge} onChange={(tmux_bridge) => setSlot({ ...slot, tmux_bridge })} />
            {slot.tmux_bridge && (
              <Field label="桥接权限" wide hint={`${tmuxModeHints[slot.tmux_mode]}。用于防止 Claude 误操作，不是安全边界。`}>
                <Select aria-label="桥接权限" value={slot.tmux_mode} onChange={(e) => setSlot({ ...slot, tmux_mode: e.target.value as TmuxMode })}>
                  {(["read", "confirm", "open"] as const).map((m) => <option key={m} value={m}>{tmuxModeNames[m]}</option>)}
                </Select>
              </Field>
            )}
          </FormGrid>
        </FormSection>
      </div>
    </Dialog>
  );
}
