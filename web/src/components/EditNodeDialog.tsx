// 修改节点：连接（四种来源，或手动只改服务器、端口与凭据）、角色、时区与预期出口。本项目自己写的。
import { useState } from "react";
import { ConnectionFields, RoleSelect, connectionFilled, emptyConnection, useResetOnOpen, type ConnectionForm } from "@/components/AddNodeDialog";
import { ERRORS, FORMAT, Field, FormGrid, FormSection, SwitchItem } from "@/components/Form";
import { ErrorBox } from "@/components/PageHeader";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { api, errorText, type NodeEdit, type NodeInfo, type Role, type State } from "@/lib/api";

/** 打开时的表单：连接默认不修改，手动填写一栏预先填好原来的类型、服务器与端口。 */
function initialConnection(n: NodeInfo, state: State): ConnectionForm {
  return { ...emptyConnection("keep", state), type: n.type, server: n.server, port: n.port };
}

/** 只把与原来不同的项发给服务端：例如时区原为自动设置的值时，不改它就仍按出口探测。 */
function editOf(n: NodeInfo, role: Role, tz: string, expect: string, c: ConnectionForm, skipCheck: boolean): NodeEdit {
  const ed: NodeEdit = {};
  if (role !== n.role) ed.role = role;
  if (role === "landing") {
    if (tz.trim() !== (n.tz ?? "")) ed.tz = tz.trim();
    if (expect.trim() !== (n.expect_exit_ip ?? "")) ed.expect_exit_ip = expect.trim();
  }
  switch (c.source) {
    case "manual":
      if (c.type !== n.type) ed.type = c.type;
      if (c.server.trim() !== n.server) ed.server = c.server.trim();
      if (c.port !== n.port) ed.port = c.port;
      // 用户名与密码不回传到网页：留空表示不修改。
      if (c.username) ed.username = c.username;
      if (c.password) ed.password = c.password;
      break;
    case "link":
      ed.link = c.link.trim();
      break;
    case "sub":
      ed.sub = c.pick.sub;
      ed.name = c.pick.name;
      break;
    case "fragment":
      ed.fragment = c.fragment;
      break;
  }
  if (skipCheck) ed.skip_check = true;
  return ed;
}

/** 连接是否会改变（手动填写时至少改了一项）。 */
function connectionChanged(ed: NodeEdit): boolean {
  return [ed.type, ed.server, ed.port, ed.username, ed.password, ed.link, ed.sub, ed.fragment].some((v) => v !== undefined);
}

export function EditNodeDialog({ node, state, onClose, onSaved }: { node: NodeInfo | null; state: State; onClose: () => void; onSaved: (n: NodeInfo, warnings: string[]) => void }) {
  const open = !!node;
  const [role, setRole] = useState<Role>("landing");
  const [tz, setTz] = useState("");
  const [expect, setExpect] = useState("");
  const [conn, setConn] = useState<ConnectionForm>(() => emptyConnection("keep", state));
  const [skipCheck, setSkipCheck] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  useResetOnOpen(open, () => {
    if (!node) return;
    setRole(node.role);
    setTz(node.tz ?? "");
    setExpect(node.expect_exit_ip ?? "");
    setConn(initialConnection(node, state));
    setSkipCheck(false);
    setError("");
  });
  if (!node) return null;

  const owner = node.direct ? node.id.replace(/-exit$/, "") : "";
  const used = node.used_by.length > 0;
  const ed = editOf(node, role, tz, expect, conn, skipCheck);
  const relink = connectionChanged(ed);
  const changed = Object.keys(ed).some((k) => k !== "skip_check");
  const landing = role === "landing";
  const slots = state.slots.filter((s) => s.landing === node.id).map((s) => s.id);
  const gateways = state.gateways.filter((g) => g.transit === node.id || g.transit_backups?.includes(node.id)).map((g) => g.id);

  // 保存之后会发生什么，在保存之前说明。
  const effects: string[] = [];
  if (relink && landing && slots.length) effects.push(`槽位 ${slots.join("、")} 将先撤线；其中已就绪的随即重新接线并核对出口，出口不变则恢复，出口改变则保持撤线，确认后再启动。`);
  if (relink && !landing && gateways.length) effects.push(`保存前验证该中转能否连通网关 ${gateways.join("、")} 上各槽位的落地；保存后运行中的网关重新应用配置，并重新核对已就绪的槽位。`);
  if (!relink && landing && slots.length && (ed.tz !== undefined || ed.expect_exit_ip !== undefined)) effects.push(`槽位 ${slots.join("、")} 使用该落地，重新启动后生效。`);
  if (conn.source !== "keep" && conn.source !== "sub" && node.source) effects.push(`保存后该节点不再随订阅 ${node.source.sub} 更新。`);

  const save = async () => {
    setSaving(true);
    setError("");
    try {
      const r = await api.setNode(node.id, ed);
      onSaved(node, r.data.warnings);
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
      title={`修改节点 ${node.id}`}
      busy={saving}
      form
      onSubmit={() => void save()}
      className="mid"
      footer={
        <>
          <Button variant="outline" onClick={onClose}>取消</Button>
          <Button type="submit" disabled={saving || !changed || !connectionFilled(conn)}>{saving ? "保存中…" : "保存"}</Button>
        </>
      }
    >
      <div className="flex flex-col gap-5">
        {owner ? (
          <p className="field-hint !mt-0">该节点是槽位 {owner} 专用的出口节点，连接与角色随槽位的出口设置；更换请在槽位的“更换出口”中进行。</p>
        ) : (
          <>
            <FormSection title="基础">
              <FormGrid>
                <Field label="角色" wide hint={used ? `正在使用中（${node.used_by.join("、")}），不能修改角色。` : undefined}>
                  <RoleSelect value={role} disabled={used} onChange={setRole} />
                </Field>
              </FormGrid>
            </FormSection>
            <FormSection title="代理" hint={node.source ? `当前取自订阅 ${node.source.sub} 的节点 ${node.source.name}。` : undefined}>
              <FormGrid>
                <ConnectionFields c={conn} set={setConn} state={state} active={open} editing currentType={node.type} />
              </FormGrid>
            </FormSection>
          </>
        )}

        {landing && (
          <FormSection title="出口" hint="均为选填。">
            <FormGrid>
              <Field label="时区" error={ERRORS.tz} hint={node.tz_auto ? "当前为按出口自动设置的值；留空则下次启动槽位时重新探测。" : "留空则首次启动槽位时按出口所在地设置。"}>
                <Input aria-label="时区" {...FORMAT.tz} placeholder="例如 America/Los_Angeles" value={tz} onChange={(e) => setTz(e.target.value)} />
              </Field>
              <Field label="预期出口" error={ERRORS.exitIP} hint="填写后必须与实测出口一致，否则不为槽位接线。">
                <Input aria-label="预期出口" className="mono" {...FORMAT.exitIP} placeholder="出口 IPv4 或 IPv6" value={expect} onChange={(e) => setExpect(e.target.value)} />
              </Field>
            </FormGrid>
          </FormSection>
        )}

        {relink && !landing && gateways.length > 0 && <SwitchItem label="跳过落地连通性验证" hint="仅在落地暂时无法连接时使用。" checked={skipCheck} onChange={setSkipCheck} />}
        {effects.length > 0 && <ErrorBox tone="warning" text={effects.join("\n")} />}
        {error && <ErrorBox text={error} />}
      </div>
    </Dialog>
  );
}
