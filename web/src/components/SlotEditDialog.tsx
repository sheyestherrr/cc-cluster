// 修改已有槽位：更换出口（网关与落地），或修改资源上限、时区与硬件信息的显示。本项目自己写的。
import { useEffect, useState } from "react";
import { ERRORS, FORMAT, Field, FormGrid, SwitchItem } from "@/components/Form";
import { ErrorBox } from "@/components/PageHeader";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input, Select } from "@/components/ui/input";
import { api, errorText, type Slot, type SlotConfig, type State } from "@/lib/api";

/** 把字节数写成内存上限输入框接受的写法。 */
export function memoryInput(bytes?: number): string {
  if (!bytes) return "";
  for (const [unit, size] of [["g", 2 ** 30], ["m", 2 ** 20], ["k", 2 ** 10]] as const) {
    if (bytes % size === 0) return `${bytes / size}${unit}`;
  }
  return String(bytes);
}

type Form = { gateway: string; landing: string; tz: string; memory: string; cpus: number; fake_dmi: boolean; fake_proc: boolean };

const formOf = (s: Slot): Form => ({
  gateway: s.gateway,
  landing: s.landing,
  tz: s.tz ?? "",
  memory: memoryInput(s.memory_bytes),
  cpus: s.cpus ?? 0,
  fake_dmi: !!s.fake_dmi,
  fake_proc: !!s.fake_proc,
});

/** exit：更换出口（网关与落地）；config：修改其余配置。 */
export type SlotEditMode = "exit" | "config";

export function SlotEditDialog({ slot, mode, state, onClose, onSaved }: { slot: Slot | null; mode: SlotEditMode; state: State; onClose: () => void; onSaved: (s: Slot, warnings: string[]) => void }) {
  const [form, setForm] = useState<Form | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    setForm(slot ? formOf(slot) : null);
    setError("");
    // 只在换了槽位或模式时重置：轮询刷新不应覆盖正在填写的内容。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [slot?.id, mode]);
  if (!slot || !form) return null;

  const before = formOf(slot);
  const landings = state.nodes.filter((n) => n.role === "landing" && (!n.direct || n.id === slot.landing));
  const direct = !!state.nodes.find((n) => n.id === slot.landing)?.direct;
  const sharing = form.landing === before.landing ? 0 : state.slots.filter((x) => x.landing === form.landing && x.id !== slot.id).length;
  const changes: SlotConfig = {};
  if (form.gateway !== before.gateway) changes.gateway = form.gateway;
  if (form.landing !== before.landing) changes.landing = form.landing;
  if (form.tz.trim() !== before.tz) changes.tz = form.tz.trim();
  if (form.memory.trim() !== before.memory) changes.memory = form.memory.trim();
  if (form.cpus !== before.cpus) changes.cpus = form.cpus;
  if (form.fake_dmi !== before.fake_dmi) changes.fake_dmi = form.fake_dmi;
  if (form.fake_proc !== before.fake_proc) changes.fake_proc = form.fake_proc;
  const unchanged = Object.keys(changes).length === 0;

  const save = async () => {
    setSaving(true);
    setError("");
    try {
      const r = await api.slotSet(slot.id, changes);
      onSaved(slot, r.data.warnings);
    } catch (e) {
      setError(errorText(e));
    } finally {
      setSaving(false);
    }
  };

  if (mode === "exit") {
    return (
      <Dialog
        open
        onClose={onClose}
        title={`更换槽位 ${slot.id} 的出口`}
        description={direct ? undefined : "无需先停止或断网。保存后该槽位自动撤线，槽内暂无网络；执行“重新探测并接线”，通过出口核对后恢复。"}
        className="mid"
        busy={saving}
        form={!direct}
        onSubmit={() => void save()}
        footer={
          direct ? (
            <Button variant="outline" onClick={onClose}>关闭</Button>
          ) : (
            <>
              <Button variant="outline" onClick={onClose}>取消</Button>
              <Button type="submit" disabled={saving || unchanged}>{saving ? "保存中…" : "保存"}</Button>
            </>
          )
        }
      >
        <div className="space-y-3">
          {direct ? (
            <div className="callout">
              <span>该槽位为直出，出口是订阅中的节点，不能更换。需要其他出口时请删除槽位（保留 HOME 与身份）后以相同名称重新创建。</span>
            </div>
          ) : (
            <FormGrid>
              <Field label="网关">
                <Select aria-label="网关" value={form.gateway} onChange={(e) => setForm({ ...form, gateway: e.target.value })}>
                  {state.gateways.map((g) =><option key={g.id} value={g.id}>{g.id}（{g.transit ? `中转 ${g.transit}` : "不经中转"}）</option>)}
                </Select>
              </Field>
              <Field label="落地" warn={sharing > 0 ? `该落地已绑定 ${sharing} 个槽位，这些槽位的出口地址相同。` : undefined}>
                <Select aria-label="落地" value={form.landing} onChange={(e) => setForm({ ...form, landing: e.target.value })}>
                  {landings.map((n) => <option key={n.id} value={n.id}>{n.id}（{n.type}，{n.server}:{n.port}）</option>)}
                </Select>
              </Field>
              {form.landing !== before.landing && (
                <div className="callout callout-warning field-span-2">
                  <span>更换落地后出口 IP 改变，槽内已登录的账号将从新的地址访问。</span>
                </div>
              )}
            </FormGrid>
          )}
          {error && <ErrorBox text={error} />}
        </div>
      </Dialog>
    );
  }

  return (
    <Dialog
      open
      onClose={onClose}
      title={`修改槽位 ${slot.id} 的配置`}
      description="修改只写入配置，重新接线后生效；提示 worker 与配置不一致时，执行“重建 worker 并接线”。HOME、身份与名称不变。更换网关或落地请使用“更换出口”。"
      className="mid"
      busy={saving}
      form
      onSubmit={() => void save()}
      footer={
        <>
          <Button variant="outline" onClick={onClose}>取消</Button>
          <Button type="submit" disabled={saving || unchanged}>{saving ? "保存中…" : "保存"}</Button>
        </>
      }
    >
      <div className="space-y-3">
        <FormGrid>
          <Field label="CPU 核数">
            <Input aria-label="CPU 核数" type="number" min={0} step={0.5} placeholder="不限" value={form.cpus || ""} onChange={(e) => setForm({ ...form, cpus: Number(e.target.value) || 0 })} />
          </Field>
          <Field label="内存上限" error={ERRORS.memory}>
            <Input aria-label="内存上限" {...FORMAT.memory} placeholder="例如 8g，留空不限" value={form.memory} onChange={(e) => setForm({ ...form, memory: e.target.value })} />
          </Field>
          <Field label="时区" wide error={ERRORS.tz} hint="留空则沿用落地的时区。">
            <Input aria-label="时区" {...FORMAT.tz} placeholder="例如 America/Los_Angeles" value={form.tz} onChange={(e) => setForm({ ...form, tz: e.target.value })} />
          </Field>
          <SwitchItem label="覆盖机型信息" hint={form.fake_dmi ? "使用该槽位自己的机型信息覆盖 DMI" : "屏蔽 DMI 信息"} checked={form.fake_dmi} onChange={(fake_dmi) => setForm({ ...form, fake_dmi })} />
          <SwitchItem label="按限额显示 CPU 与内存" hint={form.fake_proc ? "/proc/cpuinfo 与 meminfo 按上述限额显示（需填写 CPU 或内存）" : "显示宿主的 CPU 与内存"} checked={form.fake_proc} onChange={(fake_proc) => setForm({ ...form, fake_proc })} />
        </FormGrid>
        {error && <ErrorBox text={error} />}
      </div>
    </Dialog>
  );
}
