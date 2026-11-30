// 添加节点：四种来源（手动、分享链接、从订阅选择、Mihomo 片段）。“节点与网关”页与出口选择器的“添加落地…”共用；
// 来源与各来源的输入（ConnectionFields）也用于修改节点。本项目自己写的。
import { useState } from "react";
import { ERRORS, FORMAT, Field, FormGrid, FormSection, NameInput } from "@/components/Form";
import { NOTE_PLACEHOLDER } from "@/components/NoteDialog";
import { ErrorBox } from "@/components/PageHeader";
import { SubNodePicker, type SubPick } from "@/components/SubNodePicker";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input, Select, Textarea } from "@/components/ui/input";
import { ID_HINT, NOTE_MAX, api, errorText, roleText, type NodeInput, type Role, type State } from "@/lib/api";

/** 对话框每次打开时调用 reset，重置表单。 */
export function useResetOnOpen(open: boolean, reset: () => void) {
  const [wasOpen, setWasOpen] = useState(false);
  if (open !== wasOpen) {
    setWasOpen(open);
    if (open) reset();
  }
}

/** 节点连接的来源；keep 只在修改节点时出现，表示不修改连接。 */
export type NodeSource = "keep" | "manual" | "link" | "sub" | "fragment";

/** 连接一节的填写内容。 */
export interface ConnectionForm {
  source: NodeSource;
  type: string;
  server: string;
  port: number;
  username: string;
  password: string;
  link: string;
  fragment: string;
  pick: SubPick;
}

export const emptyConnection = (source: NodeSource, state: State): ConnectionForm => ({
  source,
  type: "socks5",
  server: "",
  port: 0,
  username: "",
  password: "",
  link: "",
  fragment: "",
  pick: { sub: state.subs[0]?.id ?? "", name: "" },
});

/** 当前来源需要的项已填写（不修改连接时总是成立）。 */
export function connectionFilled(c: ConnectionForm): boolean {
  return {
    keep: true,
    manual: !!c.server.trim() && !!c.port,
    link: !!c.link.trim(),
    sub: !!c.pick.sub && !!c.pick.name,
    fragment: !!c.fragment.trim(),
  }[c.source];
}

const typeText: Record<string, string> = { socks5: "SOCKS5", http: "HTTP" };

/**
 * 代理一节的字段：来源与所选来源的输入。editing 为真时用于修改节点：多一项“不修改连接”；
 * 手动填写只改给出的项，类型可选原来的类型，用户名与密码留空表示不修改。
 */
export function ConnectionFields({ c, set, state, active, editing, currentType }: { c: ConnectionForm; set: (c: ConnectionForm) => void; state: State; active: boolean; editing?: boolean; currentType?: string }) {
  const types = [...new Set([currentType, "socks5", "http"].filter((t): t is string => !!t))];
  const keepHint = editing ? "留空则不修改" : "选填";
  return (
    <>
      <Field label="来源" wide>
        <Select aria-label="节点的来源" value={c.source} onChange={(e) => set({ ...c, source: e.target.value as NodeSource })}>
          {editing && <option value="keep">不修改连接</option>}
          <option value="manual">{editing ? "手动修改服务器、端口或凭据" : "手动填写 SOCKS5 或 HTTP 代理"}</option>
          <option value="link">分享链接（ss、vmess、vless、trojan、hysteria2 等）</option>
          <option value="sub">从订阅中选择</option>
          <option value="fragment">Mihomo 片段（JSON 或 YAML）</option>
        </Select>
      </Field>
      {c.source === "manual" && (
        <>
          <Field label="类型" wide>
            <Select aria-label="代理类型" value={c.type} onChange={(e) => set({ ...c, type: e.target.value })}>
              {types.map((t) => <option key={t} value={t}>{typeText[t] ?? t}</option>)}
            </Select>
          </Field>
          <Field label="服务器" error={ERRORS.server} required>
            <Input aria-label="服务器地址" required className="mono" placeholder="地址" value={c.server} onChange={(e) => set({ ...c, server: e.target.value })} />
          </Field>
          <Field label="端口" error={ERRORS.port} required>
            <Input aria-label="端口" required className="mono" type="number" min={1} max={65535} placeholder="1–65535" value={c.port || ""} onChange={(e) => set({ ...c, port: Number(e.target.value) || 0 })} />
          </Field>
          <Field label="用户名">
            <Input aria-label="用户名" autoComplete="off" placeholder={keepHint} value={c.username} onChange={(e) => set({ ...c, username: e.target.value })} />
          </Field>
          <Field label="密码">
            <Input aria-label="密码" type="password" autoComplete="new-password" placeholder={keepHint} value={c.password} onChange={(e) => set({ ...c, password: e.target.value })} />
          </Field>
        </>
      )}
      {c.source === "link" && (
        <Field label="分享链接" wide required hint="仅填写一条。">
          <Input aria-label="分享链接" required className="mono" autoComplete="off" spellCheck={false} placeholder="例如 trojan://…" value={c.link} onChange={(e) => set({ ...c, link: e.target.value })} />
        </Field>
      )}
      {c.source === "sub" && <SubNodePicker subs={state.subs} active={active && c.source === "sub"} value={c.pick} onChange={(pick) => set({ ...c, pick })} nodeLabel="订阅中的节点" />}
      {c.source === "fragment" && (
        <Field label="片段" wide required hint="一个代理的配置，可从 Mihomo 配置的 proxies 列表中复制一项；name 与 udp 由管理器设置。">
          <Textarea aria-label="Mihomo 片段" required spellCheck={false} rows={6} placeholder={"type: vless\nserver: …\nport: 443\nuuid: …"} value={c.fragment} onChange={(e) => set({ ...c, fragment: e.target.value })} />
        </Field>
      )}
    </>
  );
}

const emptyNode = (role: Role): NodeInput => ({ id: "", note: "", role, tz: "", expect_exit_ip: "" });

/** role 给出时角色固定，不显示角色的选项。 */
export function AddNodeDialog({ open, state, role, onClose, onCreated }: { open: boolean; state: State; role?: Role; onClose: () => void; onCreated: (id: string) => void }) {
  const [node, setNode] = useState<NodeInput>(() => emptyNode(role ?? "landing"));
  const [conn, setConn] = useState<ConnectionForm>(() => emptyConnection("manual", state));
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  useResetOnOpen(open, () => {
    setNode(emptyNode(role ?? "landing"));
    setConn(emptyConnection("manual", state));
    setError("");
  });

  const save = async () => {
    setSaving(true);
    setError("");
    const id = node.id.trim();
    const landing = node.role === "landing";
    const base: NodeInput = { id, note: node.note, role: node.role, tz: landing ? node.tz : "", expect_exit_ip: landing ? node.expect_exit_ip : "" };
    const from: Partial<NodeInput> = {
      keep: {},
      manual: { type: conn.type, server: conn.server, port: conn.port, username: conn.username, password: conn.password },
      link: { link: conn.link.trim() },
      sub: { sub: conn.pick.sub, name: conn.pick.name },
      fragment: { fragment: conn.fragment },
    }[conn.source];
    try {
      await api.addNode({ ...base, ...from });
      onCreated(id);
    } catch (e) {
      setError(errorText(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={role ? `添加${roleText[role]}` : "添加节点"}
      busy={saving}
      form
      onSubmit={() => void save()}
      className="mid"
      footer={
        <>
          <Button variant="outline" onClick={onClose}>取消</Button>
          <Button type="submit" disabled={saving || !node.id.trim() || !connectionFilled(conn)}>{saving ? "添加中…" : "添加"}</Button>
        </>
      }
    >
      <div className="flex flex-col gap-5">
        <FormSection title="基础">
          <FormGrid>
            <Field label="名称" hint={ID_HINT} error={ERRORS.id} required>
              <NameInput aria-label="节点名称" value={node.id} placeholder="例如 home-la" onChange={(e) => setNode({ ...node, id: e.target.value })} />
            </Field>
            <Field label="备注">
              <Input aria-label="节点备注" value={node.note} maxLength={NOTE_MAX} placeholder={NOTE_PLACEHOLDER} onChange={(e) => setNode({ ...node, note: e.target.value })} />
            </Field>
            {!role && (
              <Field label="角色" wide>
                <RoleSelect value={node.role} onChange={(r) => setNode({ ...node, role: r })} />
              </Field>
            )}
          </FormGrid>
        </FormSection>

        <FormSection title="代理">
          <FormGrid>
            <ConnectionFields c={conn} set={setConn} state={state} active={open} />
          </FormGrid>
        </FormSection>

        {node.role === "landing" && (
          <FormSection title="出口" hint="均为选填。">
            <FormGrid>
              <Field label="时区" error={ERRORS.tz} hint="留空则首次启动槽位时按出口所在地设置。">
                <Input aria-label="时区" {...FORMAT.tz} placeholder="例如 America/Los_Angeles" value={node.tz} onChange={(e) => setNode({ ...node, tz: e.target.value })} />
              </Field>
              <Field label="预期出口" error={ERRORS.exitIP} hint="填写后必须与实测出口一致，否则不为槽位接线。">
                <Input aria-label="预期出口" className="mono" {...FORMAT.exitIP} placeholder="出口 IPv4 或 IPv6" value={node.expect_exit_ip} onChange={(e) => setNode({ ...node, expect_exit_ip: e.target.value })} />
              </Field>
            </FormGrid>
          </FormSection>
        )}

        {error && <ErrorBox text={error} />}
      </div>
    </Dialog>
  );
}

/** 角色的选项，添加与修改节点共用。 */
export function RoleSelect({ value, onChange, disabled }: { value: Role; onChange: (r: Role) => void; disabled?: boolean }) {
  return (
    <Select aria-label="角色" value={value} disabled={disabled} onChange={(e) => onChange(e.target.value as Role)}>
      <option value="landing">落地：某个槽位的出口</option>
      <option value="transit">中转：多个槽位共用的第一跳</option>
    </Select>
  );
}
