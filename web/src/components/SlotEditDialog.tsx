// 修改已有槽位：更换出口（出口与线路），或修改资源上限、时区与硬件信息的显示。本项目自己写的。
import { useEffect, useState } from "react";
import { ExitPicker, choiceOf, choiceReady, exitChanges, type ExitChoice } from "@/components/ExitPicker";
import { ERRORS, FORMAT, Field, FormGrid, SwitchItem } from "@/components/Form";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { api, errorText, type Slot, type SlotConfig, type State } from "@/lib/api";

/** 把字节数写成内存上限输入框接受的写法。 */
export function memoryInput(bytes?: number): string {
  if (!bytes) return "";
  for (const [unit, size] of [["g", 2 ** 30], ["m", 2 ** 20], ["k", 2 ** 10]] as const) {
    if (bytes % size === 0) return `${bytes / size}${unit}`;
  }
  return String(bytes);
}

type Form = { tz: string; memory: string; cpus: number; fake_dmi: boolean; fake_proc: boolean; git_read_only: boolean };

const formOf = (s: Slot): Form => ({
  tz: s.tz ?? "",
  memory: memoryInput(s.memory_bytes),
  cpus: s.cpus ?? 0,
  fake_dmi: !!s.fake_dmi,
  fake_proc: !!s.fake_proc,
  git_read_only: !!s.git_read_only,
});

/** exit：更换出口（出口与线路）；config：修改其余配置。 */
export type SlotEditMode = "exit" | "config";

export function SlotEditDialog({ slot, mode, state, refresh, onClose, onSaved }: { slot: Slot | null; mode: SlotEditMode; state: State; refresh: () => Promise<void>; onClose: () => void; onSaved: (s: Slot, warnings: string[]) => void }) {
  const [form, setForm] = useState<Form | null>(null);
  const [exit, setExit] = useState<ExitChoice | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    setForm(slot ? formOf(slot) : null);
    setExit(slot ? choiceOf(slot, state) : null);
    setError("");
    // 只在换了槽位或模式时重置：轮询刷新不应覆盖正在填写的内容。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [slot?.id, mode]);
  if (!slot || !form || !exit) return null;

  const before = formOf(slot);
  const changes: SlotConfig = mode === "exit" ? exitChanges(exit, choiceOf(slot, state)) : {};
  if (mode === "config") {
    if (form.tz.trim() !== before.tz) changes.tz = form.tz.trim();
    if (form.memory.trim() !== before.memory) changes.memory = form.memory.trim();
    if (form.cpus !== before.cpus) changes.cpus = form.cpus;
    if (form.fake_dmi !== before.fake_dmi) changes.fake_dmi = form.fake_dmi;
    if (form.fake_proc !== before.fake_proc) changes.fake_proc = form.fake_proc;
    if (form.git_read_only !== before.git_read_only) changes.git_read_only = form.git_read_only;
  }
  const unchanged = Object.keys(changes).length === 0;
  const exitMoved = changes.landing !== undefined || changes.exit_sub !== undefined;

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
        error={error}
        description="无需先停止或断网。保存后该槽位自动撤线，槽内暂无网络；执行“重新探测并接线”，通过出口核对后恢复。"
        className="mid"
        busy={saving}
        form
        onSubmit={() => void save()}
        footer={
          <>
            <Button variant="outline" onClick={onClose}>取消</Button>
            <Button type="submit" disabled={saving || unchanged || !choiceReady(exit)}>{saving ? "保存中…" : "保存"}</Button>
          </>
        }
      >
        <div className="space-y-3">
          <FormGrid>
            <ExitPicker state={state} active value={exit} onChange={setExit} slotId={slot.id} refresh={refresh} />
            {exitMoved && (
              <div className="callout callout-warning field-span-2">
                <span>更换出口后出口 IP 改变，槽内已登录的账号将从新的地址访问。</span>
              </div>
            )}
          </FormGrid>
        </div>
      </Dialog>
    );
  }

  return (
    <Dialog
      open
      onClose={onClose}
      title={`修改槽位 ${slot.id} 的配置`}
      error={error}
      description="修改只写入配置，重新接线后生效；提示 worker 与配置不一致时，执行“重建 worker 并接线”。HOME、身份与名称不变。更换出口与线路请使用“更换出口”。"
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
          <SwitchItem wide label=".git 只读" hint={form.git_read_only ? "挂载的目录本身及其下一级目录中的 .git 以只读方式挂载：槽内无法改写 Git 钩子与配置，也无法提交" : "槽内可以提交；槽内改写的 Git 钩子与配置会在宿主上执行 git 时运行"} checked={form.git_read_only} onChange={(git_read_only) => setForm({ ...form, git_read_only })} />
        </FormGrid>
      </div>
    </Dialog>
  );
}
