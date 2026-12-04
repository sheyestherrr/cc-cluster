// “打开终端”对话框：选择槽位、目录，以及运行 Claude Code 还是 shell；该目录有后台会话时可附加到其中一个。
import { useEffect, useMemo, useState } from "react";
import { CopyButton } from "@/components/CopyButton";
import { Field, FormGrid } from "@/components/Form";
import { sessionStates } from "@/components/SlotSessions";
import { guessSize } from "@/components/TerminalView";
import { Dialog } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/input";
import { api, errorText, type ClaudeSession, type Slot, type TermKind, type TermView } from "@/lib/api";

/** 在槽内安装 Claude Code 的方式，与命令行相同，第一个为默认。 */
const installers = [
  { id: "npm", label: "npm（npm install -g @anthropic-ai/claude-code）" },
  { id: "script", label: "官方安装脚本（curl -fsSL https://claude.ai/install.sh | bash）" },
];

export interface OpenTerminalPreset {
  slot?: string;
  dir?: string;
  /** 附加到这个后台会话。 */
  attach?: string;
}

/** 槽位中可选的目录：各挂载的目录，以及 HOME。 */
function dirsOf(s: Slot | undefined): { value: string; label: string }[] {
  if (!s) return [];
  const out = s.mounts.map((m) => ({ value: m.target, label: m.read_only ? `${m.target}（只读）` : m.target }));
  if (!out.some((d) => d.value === s.home)) out.push({ value: s.home, label: `${s.home}（HOME）` });
  return out;
}

export function OpenTerminalDialog({ open, onClose, slots, preset, onOpened }: { open: boolean; onClose: () => void; slots: Slot[]; preset?: OpenTerminalPreset; onOpened: (t: TermView) => void }) {
  const ready = slots.filter((s) => s.state === "ready");
  const [slotId, setSlotId] = useState("");
  const [dir, setDir] = useState("");
  const [kind, setKind] = useState<TermKind>("claude");
  const [attach, setAttach] = useState("");
  const [install, setInstall] = useState(installers[0].id);
  const [sessions, setSessions] = useState<ClaudeSession[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const slot = slots.find((s) => s.id === slotId);
  const dirs = useMemo(() => {
    const d = dirsOf(slot);
    if (preset?.dir && slot?.id === preset.slot && !d.some((x) => x.value === preset.dir)) d.unshift({ value: preset.dir, label: preset.dir });
    return d;
  }, [slot, preset]);

  // 打开时按预设或第一个已就绪的槽位填写。
  useEffect(() => {
    if (!open) return;
    const s = preset?.slot ?? ready[0]?.id ?? "";
    setSlotId(s);
    setDir(preset?.dir ?? "");
    setKind("claude");
    setAttach(preset?.attach ?? "");
    setInstall(installers[0].id);
    setError("");
  }, [open, preset]);

  // 换了槽位：目录取第一个（与命令行的默认目录相同），并读取该槽内的后台会话。
  useEffect(() => {
    if (!open || !slot) return;
    setDir((d) => (dirs.some((x) => x.value === d) ? d : (dirs[0]?.value ?? "")));
    let stale = false;
    setSessions([]);
    if (slot.state === "ready") {
      api.slotSessions(slot.id).then((list) => !stale && setSessions(list), () => {});
    }
    return () => {
      stale = true;
    };
  }, [open, slot, dirs]);

  const background = sessions.filter((c) => c.background && c.id && c.cwd === dir);
  useEffect(() => {
    if (attach && !background.some((c) => c.id === attach) && sessions.length) setAttach("");
  }, [attach, background, sessions]);

  const submit = async () => {
    if (!slot) return;
    setBusy(true);
    setError("");
    try {
      const { data } = await api.terminalOpen(slot.id, {
        dir,
        kind,
        attach: kind === "claude" && attach ? attach : undefined,
        install: kind === "claude" && !slot.claude_installed ? install : undefined,
        ...guessSize(),
      });
      onOpened(data);
      onClose();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const notReady = slot && slot.state !== "ready";
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title="打开终端"
      description="终端由网页界面持有：关闭页面后其中的程序继续运行，可再次打开查看；在网页中关闭终端时，其中的程序随之结束。"
      className="mid"
      busy={busy}
      error={error}
      onSubmit={() => void submit()}
      footer={
        <>
          <Button variant="outline" type="button" onClick={onClose} disabled={busy}>取消</Button>
          <Button type="submit" disabled={busy || !slot || !!notReady || !dir}>{busy ? "打开中…" : "打开终端"}</Button>
        </>
      }
    >
      {ready.length === 0 && <p className="field-hint !mt-0 mb-3">没有已就绪的槽位。请先启动槽位。</p>}
      <FormGrid>
        <Field label="槽位" warn={notReady ? "该槽位尚未就绪。请先启动槽位，或在“重新探测并接线”后再打开。" : undefined}>
          <Select value={slotId} onChange={(e) => setSlotId(e.target.value)}>
            {slots.map((s) => (
              <option key={s.id} value={s.id} disabled={s.state !== "ready"}>{s.note ? `${s.id}（${s.note}）` : s.id}{s.state !== "ready" ? "（未就绪）" : ""}</option>
            ))}
          </Select>
        </Field>
        <Field label="目录">
          <Select value={dir} onChange={(e) => setDir(e.target.value)}>
            {dirs.map((d) => <option key={d.value} value={d.value}>{d.label}</option>)}
          </Select>
        </Field>
        <Field label="运行" wide>
          <Select value={kind} onChange={(e) => setKind(e.target.value as TermKind)}>
            <option value="claude">Claude Code</option>
            <option value="shell">Shell</option>
          </Select>
        </Field>
        {kind === "claude" && background.length > 0 && (
          <Field label="会话" wide hint={`该目录有 ${background.length} 个后台会话。`}>
            <Select value={attach} onChange={(e) => setAttach(e.target.value)}>
              <option value="">新建会话</option>
              {background.map((c) => <option key={c.id} value={c.id}>附加到 {c.name || c.id}（{sessionStates[c.state ?? ""] ?? c.state}）</option>)}
            </Select>
          </Field>
        )}
        {kind === "claude" && slot && !slot.claude_installed && (
          <Field label="安装方式" wide hint="槽内尚未安装 Claude Code：先在终端中安装（经该槽位的出口下载），完成后启动。">
            <Select value={install} onChange={(e) => setInstall(e.target.value)}>
              {installers.map((m) => <option key={m.id} value={m.id}>{m.label}</option>)}
            </Select>
          </Field>
        )}
      </FormGrid>
      {slot && (
        <div className="mt-4">
          <div className="field-label mb-1.5">在本机终端中进入</div>
          <div className="flex items-center gap-2">
            <code className="code-line min-w-0 flex-1">{slot.enter_command}</code>
            <CopyButton text={slot.enter_command} label="复制" />
          </div>
          <p className="field-hint mt-1.5">将 enter 替换为 claude 可直接启动 Claude Code。在项目目录中执行时，若该目录未挂载，会询问是否挂载。</p>
        </div>
      )}
    </Dialog>
  );
}
