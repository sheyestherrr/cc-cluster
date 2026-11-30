// 出口选择器：新建槽位与更换出口共用。出口来源（已添加的落地，或订阅中的节点）与线路（是否经中转）分开选择，
// 并显示所选出口的评估，可就地评估。本项目自己写的。
import { Plus } from "lucide-react";
import { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { AddNodeDialog } from "@/components/AddNodeDialog";
import { ExitBrief } from "@/components/ExitCard";
import { Field } from "@/components/Form";
import { ErrorBox } from "@/components/PageHeader";
import { SubNodePicker, type SubPick } from "@/components/SubNodePicker";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/input";
import { api, errorText, type ExitEvaluation, type Gateway, type NodeInfo, type Slot, type SlotConfig, type State } from "@/lib/api";

export type ExitSource = "landing" | "sub";

export interface ExitChoice {
  source: ExitSource;
  /** source 为 landing 时：已添加的落地。 */
  landing: string;
  /** source 为 sub 时：订阅中的节点，登记为该槽位专用的出口节点。 */
  pick: SubPick;
  /** 网关；空串表示不经中转（使用不带中转的网关 direct，不存在时创建）。 */
  gateway: string;
}

/** 管理器自动创建的不带中转的网关（direct、direct-2…）：在“线路”中归入“不经中转”。 */
export function isAutoDirect(g: Gateway): boolean {
  return !g.transit && /^direct(-\d+)?$/.test(g.id);
}

/** 可选的落地：槽位专用的出口节点不在其中（它们属于各自的槽位）。 */
const landingsOf = (state: State) => state.nodes.filter((n) => n.role === "landing" && !n.direct);

/** 槽位当前的出口与线路。 */
export function choiceOf(slot: Slot, state: State): ExitChoice {
  const node = state.nodes.find((n) => n.id === slot.landing);
  const gw = state.gateways.find((g) => g.id === slot.gateway);
  const gateway = gw && isAutoDirect(gw) ? "" : slot.gateway;
  if (node?.direct && node.source) return { source: "sub", landing: "", pick: { ...node.source }, gateway };
  return { source: "landing", landing: slot.landing, pick: { sub: state.subs[0]?.id ?? "", name: "" }, gateway };
}

/** 新建槽位时的初始取值：有落地时选第一个落地与第一个非自动创建的网关，否则选订阅中的节点、不经中转。 */
export function initialChoice(state: State): ExitChoice {
  const landing = landingsOf(state)[0]?.id ?? "";
  const gateway = landing ? (state.gateways.find((g) => !isAutoDirect(g))?.id ?? "") : "";
  return { source: landing || !state.subs.length ? "landing" : "sub", landing, pick: { sub: state.subs[0]?.id ?? "", name: "" }, gateway };
}

/** 选择是否完整。 */
export function choiceReady(c: ExitChoice): boolean {
  return c.source === "landing" ? !!c.landing : !!c.pick.sub && !!c.pick.name;
}

/** 与 before 相比的改动，用于更换出口；没有改动时为空对象。 */
export function exitChanges(c: ExitChoice, before: ExitChoice): SlotConfig {
  const out: SlotConfig = {};
  if (c.gateway !== before.gateway) out.gateway = c.gateway;
  if (c.source === "landing" && (before.source !== "landing" || c.landing !== before.landing)) out.landing = c.landing;
  if (c.source === "sub" && (before.source !== "sub" || c.pick.sub !== before.pick.sub || c.pick.name !== before.pick.name)) {
    out.exit_sub = c.pick.sub;
    out.exit_name = c.pick.name;
  }
  return out;
}

function lineText(g: Gateway): string {
  return g.transit ? `经中转 ${g.transit}（网关 ${g.id}）` : `不经中转（网关 ${g.id}）`;
}

/**
 * 出口来源、落地或订阅节点、线路与出口评估，放在 FormGrid 中。
 * slotId 是正在修改的槽位，用于计算与其他槽位共用出口的提示；active 为 false 时不读取订阅节点。
 */
export function ExitPicker({ state, active, value, onChange, slotId, refresh }: { state: State; active: boolean; value: ExitChoice; onChange: (c: ExitChoice) => void; slotId?: string; refresh: () => Promise<void> }) {
  const [adding, setAdding] = useState(false);
  const set = (patch: Partial<ExitChoice>) => onChange({ ...value, ...patch });
  const landings = landingsOf(state);
  const lines = state.gateways.filter((g) => !isAutoDirect(g));
  const auto = state.gateways.find(isAutoDirect);
  const gw = state.gateways.find((g) => g.id === value.gateway);
  const sharing = value.source === "landing" ? state.slots.filter((s) => s.landing === value.landing && s.id !== slotId).length : 0;

  return (
    <>
      <Field label="出口来源" wide>
        {/* 改为落地且尚未选定时选中第一个：否则下拉框显示第一项，取值却为空。 */}
        <Select aria-label="出口来源" value={value.source} onChange={(e) => {
          const source = e.target.value as ExitSource;
          const keep = landings.some((n) => n.id === value.landing);
          set(source === "landing" && !keep ? { source, landing: landings[0]?.id ?? "" } : { source });
        }}>
          <option value="landing">已添加的落地</option>
          <option value="sub">订阅中的节点（出口地址为多人共用）</option>
        </Select>
      </Field>
      {value.source === "landing" ? (
        <>
          <Field label="落地" warn={sharing > 0 ? `该落地已绑定 ${sharing} 个槽位，这些槽位的出口地址相同；同一出口最多同时为 ${state.landing_limit} 个槽位接线。` : undefined}>
            <Select aria-label="落地" value={value.landing} disabled={!landings.length} onChange={(e) => set({ landing: e.target.value })}>
              {!landings.length && <option value="">暂无落地，请先添加</option>}
              {landings.map((n) => <option key={n.id} value={n.id}>{n.id}（{n.type}，{n.server}:{n.port}）</option>)}
            </Select>
          </Field>
          <div className="flex items-start pt-[22px]">
            <Button variant="outline" onClick={() => setAdding(true)}><Plus />添加落地…</Button>
          </div>
        </>
      ) : (
        <SubNodePicker subs={state.subs} active={active && value.source === "sub"} value={value.pick} onChange={(pick) => set({ pick })} nodeLabel="作为出口的节点" />
      )}
      <Field label="线路" wide hint={gw?.transit ? "流量经中转到达出口，由出口出站；出口无法连接时槽位无网络，不会改由中转出站。" : undefined}>
        <Select aria-label="线路" value={value.gateway} onChange={(e) => set({ gateway: e.target.value })}>
          <option value="">{auto ? `不经中转（网关 ${auto.id}）` : "不经中转（自动创建不带中转的网关）"}</option>
          {lines.map((g) => <option key={g.id} value={g.id}>{lineText(g)}</option>)}
        </Select>
      </Field>
      {value.source === "landing" ? (
        <LandingExit node={landings.find((n) => n.id === value.landing)} refresh={refresh} />
      ) : (
        <SubExit pick={value.pick} active={active} />
      )}
      {value.source === "sub" && (
        <div className="callout callout-warning field-span-2">
          <span>出口即该节点，出口地址为多人共用。节点不可用时槽位无网络，不会自动更换节点（否则出口可能切换到其他国家）；可随时通过“更换出口”改用其他节点或落地。</span>
        </div>
      )}
      {/* 添加落地的对话框不放在外层表单内：表单不能嵌套。 */}
      {adding &&
        createPortal(
          <AddNodeDialog
            open
            role="landing"
            state={state}
            onClose={() => setAdding(false)}
            onCreated={(id) => {
              setAdding(false);
              void refresh().then(() => onChange({ ...value, source: "landing", landing: id }));
            }}
          />,
          document.body,
        )}
    </>
  );
}

/** 出口评估一栏：标签与内容；不用 <label>，以免点击说明文字时触发按钮。 */
function ExitRow({ children, error }: { children: React.ReactNode; error?: string }) {
  return (
    <div className="field-group field-span-2">
      <span className="field-label">出口评估</span>
      {children}
      {error && <ErrorBox text={error} />}
    </div>
  );
}

function LandingExit({ node, refresh }: { node?: NodeInfo; refresh: () => Promise<void> }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  if (!node) return null;
  const evaluate = async () => {
    setBusy(true);
    setError("");
    try {
      await api.nodeReport(node.id);
      await refresh();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <ExitRow error={error}>
      <ExitBrief report={node.exit_report} busy={busy} onEvaluate={() => void evaluate()} emptyText="尚未评估该落地的出口。" />
    </ExitRow>
  );
}

function SubExit({ pick, active }: { pick: SubPick; active: boolean }) {
  const [ev, setEv] = useState<ExitEvaluation | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  // 读取已保存的预评估；换了节点时较早发出的请求后到，其结果丢弃。
  useEffect(() => {
    setEv(null);
    setError("");
    if (!active || !pick.sub || !pick.name) return;
    let stale = false;
    api.subExit(pick.sub, pick.name).then(
      (r) => !stale && setEv(r),
      () => {},
    );
    return () => {
      stale = true;
    };
  }, [active, pick.sub, pick.name]);
  if (!pick.name) return null;
  const evaluate = async () => {
    setBusy(true);
    setError("");
    try {
      setEv(await api.evaluateSubExit(pick.sub, pick.name).then((r) => r.data));
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <ExitRow error={error}>
      <ExitBrief report={ev?.report} probe={ev?.probe} busy={busy} onEvaluate={() => void evaluate()} emptyText="尚未评估该节点的出口。" />
    </ExitRow>
  );
}
