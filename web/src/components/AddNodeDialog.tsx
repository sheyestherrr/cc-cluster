// 添加节点：四种来源（手动、分享链接、从订阅选择、Mihomo 片段）。“节点与网关”页与出口选择器的“添加落地…”共用。本项目自己写的。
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

const emptyNode = (role: Role): NodeInput => ({ id: "", note: "", role, type: "socks5", server: "", port: 0, username: "", password: "", tz: "", expect_exit_ip: "" });

/** 节点配置的四种来源。 */
type NodeSource = "manual" | "link" | "sub" | "fragment";

/** role 给出时角色固定，不显示角色的选项。 */
export function AddNodeDialog({ open, state, role, onClose, onCreated }: { open: boolean; state: State; role?: Role; onClose: () => void; onCreated: (id: string) => void }) {
  const [node, setNode] = useState<NodeInput>(() => emptyNode(role ?? "landing"));
  const [source, setSource] = useState<NodeSource>("manual");
  const [link, setLink] = useState("");
  const [fragment, setFragment] = useState("");
  const [pick, setPick] = useState<SubPick>({ sub: "", name: "" });
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  useResetOnOpen(open, () => {
    setNode(emptyNode(role ?? "landing"));
    setSource("manual");
    setLink("");
    setFragment("");
    setPick({ sub: state.subs[0]?.id ?? "", name: "" });
    setError("");
  });

  const filled = {
    manual: !!node.server?.trim() && !!node.port,
    link: !!link.trim(),
    sub: !!pick.sub && !!pick.name,
    fragment: !!fragment.trim(),
  }[source];

  const save = async () => {
    setSaving(true);
    setError("");
    const id = node.id.trim();
    const landing = node.role === "landing";
    const base: NodeInput = { id, note: node.note, role: node.role, tz: landing ? node.tz : "", expect_exit_ip: landing ? node.expect_exit_ip : "" };
    const from: Partial<NodeInput> = {
      manual: { type: node.type, server: node.server, port: node.port, username: node.username, password: node.password },
      link: { link: link.trim() },
      sub: { sub: pick.sub, name: pick.name },
      fragment: { fragment },
    }[source];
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
          <Button type="submit" disabled={saving || !node.id.trim() || !filled}>{saving ? "添加中…" : "添加"}</Button>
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
                <Select aria-label="角色" value={node.role} onChange={(e) => setNode({ ...node, role: e.target.value as Role })}>
                  <option value="landing">落地：某个槽位的出口</option>
                  <option value="transit">中转：多个槽位共用的第一跳</option>
                </Select>
              </Field>
            )}
          </FormGrid>
        </FormSection>

        <FormSection title="代理">
          <FormGrid>
            <Field label="来源" wide>
              <Select aria-label="节点的来源" value={source} onChange={(e) => setSource(e.target.value as NodeSource)}>
                <option value="manual">手动填写 SOCKS5 或 HTTP 代理</option>
                <option value="link">分享链接（ss、vmess、vless、trojan、hysteria2 等）</option>
                <option value="sub">从订阅中选择</option>
                <option value="fragment">Mihomo 片段（JSON 或 YAML）</option>
              </Select>
            </Field>
            {source === "manual" && (
              <>
                <Field label="类型" wide>
                  <Select aria-label="代理类型" value={node.type} onChange={(e) => setNode({ ...node, type: e.target.value })}>
                    <option value="socks5">SOCKS5</option>
                    <option value="http">HTTP</option>
                  </Select>
                </Field>
                <Field label="服务器" error={ERRORS.server} required>
                  <Input aria-label="服务器地址" required className="mono" placeholder="地址" value={node.server} onChange={(e) => setNode({ ...node, server: e.target.value })} />
                </Field>
                <Field label="端口" error={ERRORS.port} required>
                  <Input aria-label="端口" required className="mono" type="number" min={1} max={65535} placeholder="1–65535" value={node.port || ""} onChange={(e) => setNode({ ...node, port: Number(e.target.value) || 0 })} />
                </Field>
                <Field label="用户名">
                  <Input aria-label="用户名" autoComplete="off" placeholder="选填" value={node.username} onChange={(e) => setNode({ ...node, username: e.target.value })} />
                </Field>
                <Field label="密码">
                  <Input aria-label="密码" type="password" autoComplete="new-password" placeholder="选填" value={node.password} onChange={(e) => setNode({ ...node, password: e.target.value })} />
                </Field>
              </>
            )}
            {source === "link" && (
              <Field label="分享链接" wide required hint="仅填写一条。">
                <Input aria-label="分享链接" required className="mono" autoComplete="off" spellCheck={false} placeholder="例如 trojan://…" value={link} onChange={(e) => setLink(e.target.value)} />
              </Field>
            )}
            {source === "sub" && <SubNodePicker subs={state.subs} active={open && source === "sub"} value={pick} onChange={setPick} nodeLabel="订阅中的节点" />}
            {source === "fragment" && (
              <Field label="片段" wide required hint="一个代理的配置，可从 Mihomo 配置的 proxies 列表中复制一项；name 与 udp 由管理器设置。">
                <Textarea aria-label="Mihomo 片段" required spellCheck={false} rows={6} placeholder={"type: vless\nserver: …\nport: 443\nuuid: …"} value={fragment} onChange={(e) => setFragment(e.target.value)} />
              </Field>
            )}
          </FormGrid>
        </FormSection>

        {node.role === "landing" && (
          <FormSection title="出口" hint="均为选填。">
            <FormGrid>
              <Field label="时区" error={ERRORS.tz} hint="留空则首次启动槽位时按出口所在地设置。">
                <Input aria-label="时区" {...FORMAT.tz} placeholder="例如 America/Los_Angeles" value={node.tz} onChange={(e) => setNode({ ...node, tz: e.target.value })} />
              </Field>
              <Field label="预期出口" error={ERRORS.ipv4} hint="填写后必须与实测出口一致，否则不为槽位接线。">
                <Input aria-label="预期出口" className="mono" {...FORMAT.ipv4} placeholder="出口 IPv4" value={node.expect_exit_ip} onChange={(e) => setNode({ ...node, expect_exit_ip: e.target.value })} />
              </Field>
            </FormGrid>
          </FormSection>
        )}

        {error && <ErrorBox text={error} />}
      </div>
    </Dialog>
  );
}
