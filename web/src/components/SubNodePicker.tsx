// 从订阅中选一个节点：先选订阅，再从可用的节点中选（接口已按综合推荐排序，默认选第一个）。
// 出口选择器、添加节点与从订阅添加中转共用。本项目自己写的。
import { useEffect, useRef, useState } from "react";
import { Field } from "@/components/Form";
import { Select } from "@/components/ui/input";
import { api, errorText, type Delay, type Sub } from "@/lib/api";
import { rateText } from "@/lib/utils";

export interface SubPick {
  sub: string;
  name: string;
}

/**
 * 订阅与节点两个字段，放在 FormGrid 中。active 为 false 时不读取节点（例如对话框未打开）。
 * landing 不为空时显示经该落地测试整条线路的结果（用于选择中转）；reload 变化时重新读取（例如测试之后）。
 */
export function SubNodePicker({ subs, active, value, onChange, nodeLabel, landing = "", reload = 0 }: { subs: Sub[]; active: boolean; value: SubPick; onChange: (v: SubPick) => void; nodeLabel: string; landing?: string; reload?: number }) {
  const [nodes, setNodes] = useState<Delay[] | null>(null);
  const [failed, setFailed] = useState("");
  const latest = useRef({ value, onChange });
  latest.current = { value, onChange };

  // 读取所选订阅的可用节点；订阅换得快时，较早发出的请求后到，其结果丢弃。
  // 已选中的节点即使不可用也保留在列表中（例如更换出口时的当前节点），不替换为其他节点。
  useEffect(() => {
    setNodes(null);
    setFailed("");
    if (!active || !value.sub) return;
    let stale = false;
    api.subNodes(value.sub, landing).then(
      (all) => {
        if (stale) return;
        const { value: v, onChange: set } = latest.current;
        const usable = all.filter((d) => !d.info && (d.delay_ms >= 0 || d.name === v.name));
        setNodes(usable);
        if (!usable.some((d) => d.name === v.name)) set({ sub: v.sub, name: usable.find((d) => d.delay_ms >= 0)?.name ?? "" });
      },
      (e) => !stale && setFailed(errorText(e)),
    );
    return () => {
      stale = true;
    };
  }, [active, value.sub, landing, reload]);

  const chosen = nodes?.find((d) => d.name === value.name);
  const warn = failed
    ? `无法读取该订阅的节点：${failed}`
    : nodes?.length === 0
      ? landing
        ? `该订阅中没有可经落地 ${landing} 连通的节点。`
        : "该订阅中没有可用的节点，请先在“订阅管理”页测试延迟。"
      : chosen && chosen.delay_ms < 0
        ? "该节点最近一次测试不可用。"
        : undefined;
  const hint = landing
    ? `按经落地 ${landing} 测试整条线路的综合推荐排序，不含无法连通该落地的节点。`
    : "按综合推荐排序（延迟与速度），不含不可用的节点；尚未测试时，请先在“订阅管理”页测试延迟与速度。";
  return (
    <>
      <Field label="订阅">
        <Select aria-label="订阅" value={value.sub} disabled={!subs.length} onChange={(e) => onChange({ sub: e.target.value, name: "" })}>
          {subs.length === 0 && <option value="">暂无订阅，请先在“订阅管理”页添加</option>}
          {subs.map((s) => <option key={s.id} value={s.id}>{s.id}（{s.count} 个节点）</option>)}
        </Select>
      </Field>
      <Field label="节点" warn={warn} hint={warn ? undefined : hint}>
        <Select aria-label={nodeLabel} value={value.name} disabled={!nodes?.length} onChange={(e) => onChange({ ...value, name: e.target.value })}>
          {!nodes && <option value="">{failed ? "读取失败" : value.sub ? "加载中…" : "请先选择订阅"}</option>}
          {nodes?.length === 0 && <option value="">无可用节点</option>}
          {nodes?.map((d, i) => <option key={`${i}:${d.name}`} value={d.name}>{optionText(d)}</option>)}
        </Select>
      </Field>
    </>
  );
}

function optionText(d: Delay): string {
  const delay = d.delay_ms > 0 ? `${d.delay_ms} ms` : d.delay_ms < 0 ? "不可用" : "未测试";
  const speed = d.speed?.bps ? ` · ${rateText(d.speed.bps)}` : "";
  const mark = d.recommended ? "（推荐）" : "";
  const added = d.nodes?.length ? `（已添加为 ${d.nodes.join("、")}）` : "";
  return `${delay}${speed} · ${d.name}${mark}${added}`;
}
