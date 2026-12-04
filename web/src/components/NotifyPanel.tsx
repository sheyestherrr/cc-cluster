// 系统页的“通知”面板：通知渠道的列表、添加与修改、发送测试，以及连续几轮无法连接后通知。本项目自己写的。
// 渠道的地址与密钥是凭据：保存后接口不再返回，修改时留空表示保持原值。
import { Loader2, Pencil, Plus, Send, Trash2 } from "lucide-react";
import { useCallback, useEffect, useId, useState } from "react";
import { useActions } from "@/components/Actions";
import { Field, FormGrid, NameInput, SwitchItem } from "@/components/Form";
import { ErrorBox } from "@/components/PageHeader";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Dialog } from "@/components/ui/dialog";
import { Input, Select } from "@/components/ui/input";
import { useErrorToast, useToast } from "@/components/ui/toast";
import { api, errorText, type Notifier, type NotifierInput, type NotifySettings } from "@/lib/api";

/** 各类型要填写的项。url 为 "optional" 时可留空；secret 没有时该类型不使用密钥。 */
const FIELDS: Record<string, { url: { label: string; hint: string; optional?: boolean }; secret?: { label: string; hint: string; required?: boolean }; chat?: boolean }> = {
  webhook: {
    url: { label: "推送地址", hint: "以 POST 发送 JSON：event、title、text、time。" },
    secret: { label: "访问令牌", hint: "选填。填写后以 Authorization: Bearer 发送。" },
  },
  telegram: {
    url: { label: "接口地址", hint: "选填，默认使用 https://api.telegram.org。本机无法直接访问时，填写反向代理的地址。", optional: true },
    secret: { label: "Bot token", hint: "由 @BotFather 创建机器人后获得。", required: true },
    chat: true,
  },
  bark: { url: { label: "推送地址", hint: "格式为 https://api.day.app/<设备 key>，自建服务器同理。" } },
  ntfy: {
    url: { label: "推送地址", hint: "格式为 https://ntfy.sh/<主题>，自建服务器同理。" },
    secret: { label: "访问令牌", hint: "选填。主题需要登录时填写。" },
  },
  wecom: { url: { label: "Webhook 地址", hint: "在群设置中添加消息推送（群机器人）后获得。" } },
  feishu: {
    url: { label: "Webhook 地址", hint: "在群设置中添加自定义机器人后获得。使用关键词校验时，将关键词设为 cc-cluster。" },
    secret: { label: "签名密钥", hint: "选填。机器人开启了签名校验时填写。" },
  },
  dingtalk: {
    url: { label: "Webhook 地址", hint: "在群设置中添加自定义机器人后获得。使用关键词校验时，将关键词设为 cc-cluster。" },
    secret: { label: "加签密钥", hint: "选填。机器人开启了加签时填写。" },
  },
};

const emptyInput = (): NotifierInput => ({ id: "", kind: "webhook", url: "", secret: "", chat: "", events: [], with_ip: false, with_session: false });

function NotifierDialog({ settings, editing, open, onClose, onSaved }: { settings: NotifySettings; editing: Notifier | null; open: boolean; onClose: () => void; onSaved: (text: string) => void }) {
  const [form, setForm] = useState<NotifierInput>(emptyInput);
  const [all, setAll] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const eventsLegend = useId();
  useEffect(() => {
    if (!open) return;
    setForm(editing ? { id: editing.id, kind: editing.kind, url: "", secret: "", chat: editing.chat ?? "", events: editing.events, with_ip: editing.with_ip, with_session: editing.with_session } : emptyInput());
    setAll(!editing || editing.events.length === 0);
    setError("");
  }, [open, editing]);

  const fields = FIELDS[form.kind] ?? FIELDS.webhook;
  // 修改且类型不变时，地址与密钥可以留空（保持原值）。
  const keep = !!editing && editing.kind === form.kind;
  const kept = keep ? "留空表示不修改" : undefined;
  // 已保存的密钥只用于原地址：填写了新的地址时，密钥须重新填写。
  const rekey = keep && !!editing?.has_secret && form.url.trim() !== "";
  const toggle = (event: string, on: boolean) => setForm({ ...form, events: on ? [...form.events, event] : form.events.filter((e) => e !== event) });

  const save = async () => {
    if (!all && form.events.length === 0) {
      setError("请至少选择一个事件，或开启“通知全部事件”。");
      return;
    }
    setSaving(true);
    setError("");
    try {
      const body = { ...form, id: form.id.trim(), url: form.url.trim(), secret: form.secret.trim(), chat: fields.chat ? form.chat.trim() : "", events: all ? [] : form.events };
      if (editing) await api.notifyUpdate(body);
      else await api.notifyAdd(body);
      onSaved(editing ? `已修改通知渠道 ${body.id}` : `已添加通知渠道 ${body.id}`);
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
      title={editing ? `修改通知渠道 ${editing.id}` : "添加通知渠道"}
      error={error}
      description="通知由本机直接发出，不经过任何槽位的出口。地址与密钥仅保存在本机的数据目录中，保存后不再显示。"
      className="mid"
      busy={saving}
      form
      onSubmit={() => void save()}
      footer={
        <>
          <Button variant="outline" onClick={onClose}>取消</Button>
          <Button type="submit" disabled={saving}>{saving ? "保存中…" : "保存"}</Button>
        </>
      }
    >
      <div className="space-y-3">
        <FormGrid>
          <Field label="名称" required>
            <NameInput aria-label="名称" placeholder="例如 phone" value={form.id} disabled={!!editing} onChange={(e) => setForm({ ...form, id: e.target.value })} />
          </Field>
          <Field label="类型">
            <Select aria-label="类型" value={form.kind} onChange={(e) => setForm({ ...form, kind: e.target.value, url: "", secret: "" })}>
              {settings.kinds.map((k) => <option key={k.id} value={k.id}>{k.label}</option>)}
            </Select>
          </Field>
          <Field label={fields.url.label} wide required={!fields.url.optional && !keep} hint={fields.url.hint}>
            <Input aria-label={fields.url.label} type="password" autoComplete="off" autoCapitalize="none" spellCheck={false} required={!fields.url.optional && !keep} placeholder={kept ?? "https://…"} value={form.url} onChange={(e) => setForm({ ...form, url: e.target.value })} />
          </Field>
          {fields.secret && (
            <Field label={fields.secret.label} wide={!fields.chat} required={(fields.secret.required && !keep) || rekey} hint={fields.secret.hint}>
              <Input aria-label={fields.secret.label} type="password" autoComplete="off" autoCapitalize="none" spellCheck={false} required={(fields.secret.required && !keep) || rekey} placeholder={rekey ? "更换地址时须重新填写" : kept} value={form.secret} onChange={(e) => setForm({ ...form, secret: e.target.value })} />
            </Field>
          )}
          {fields.chat && (
            <Field label="Chat ID" required hint="数字 ID，或以 @ 开头的频道名。">
              <Input aria-label="Chat ID" required pattern="-?[0-9]{1,20}|@[A-Za-z0-9_]{1,64}" title="数字 ID，或以 @ 开头的频道名" autoComplete="off" autoCapitalize="none" spellCheck={false} placeholder="例如 123456789" value={form.chat} onChange={(e) => setForm({ ...form, chat: e.target.value })} />
            </Field>
          )}
          <SwitchItem wide label="通知全部事件" hint={all ? "包括以后新增的事件" : "仅通知下方选中的事件"} checked={all} onChange={setAll} />
          {!all && (
            <fieldset className="field-span-2 m-0 min-w-0 border-0 p-0" aria-labelledby={eventsLegend}>
              <legend id={eventsLegend} className="field-label p-0">要通知的事件</legend>
              <div className="mt-1.5 grid gap-2 sm:grid-cols-2">
                {settings.events.map((ev) => (
                  <label key={ev.id} className="checkbox-line cursor-pointer">
                    <input type="checkbox" checked={form.events.includes(ev.id)} onChange={(e) => toggle(ev.id, e.target.checked)} />
                    {ev.label}
                  </label>
                ))}
              </div>
            </fieldset>
          )}
          <SwitchItem wide label="通知内容包含出口 IP" hint={form.with_ip ? "出口变更的通知中给出变更前后的地址" : "通知中不包含出口 IP"} checked={form.with_ip} onChange={(with_ip) => setForm({ ...form, with_ip })} />
          <SwitchItem wide label="通知内容包含会话名称与目录" hint={form.with_session ? "后台会话的通知中逐个给出会话名称与所在目录；会话名称取自任务内容，可能含有项目信息" : "后台会话的通知中只给出槽位与数量"} checked={form.with_session} onChange={(with_session) => setForm({ ...form, with_session })} />
        </FormGrid>
      </div>
    </Dialog>
  );
}

export function NotifyPanel({ onChanged }: { onChanged: () => void }) {
  const toast = useToast();
  const { confirm } = useActions();
  const [settings, setSettings] = useState<NotifySettings | null>(null);
  const [error, setError] = useState("");
  // 设置读取不出来时原因留在面板中；之后的操作失败以提示条显示。
  useErrorToast(settings ? error : "");
  const [busy, setBusy] = useState("");
  const [dialog, setDialog] = useState<{ open: boolean; editing: Notifier | null }>({ open: false, editing: null });
  const [rounds, setRounds] = useState("");

  const load = useCallback(async () => {
    try {
      const s = await api.notify();
      setSettings(s);
      setRounds(String(s.rounds));
    } catch (e) {
      setError(errorText(e));
    }
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  /** 执行一项操作：key 标记进行中的按钮，成功后提示并重新读取。 */
  const act = async (key: string, action: () => Promise<unknown>, done: string) => {
    setBusy(key);
    setError("");
    try {
      await action();
      toast(done);
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy("");
      await load();
      onChanged();
    }
  };
  const kindLabel = (kind: string) => settings?.kinds.find((k) => k.id === kind)?.label ?? kind;
  const eventText = (t: Notifier) => (t.events.length === 0 ? "全部事件" : t.events.map((e) => settings?.events.find((x) => x.id === e)?.label ?? e).join("、"));
  const roundsChanged = !!settings && rounds !== String(settings.rounds);

  return (
    <Card className="panel">
      <div className="panel-head">
        <div>
          <h3>通知</h3>
          <p>槽位的出口变更、无法连接等情况发生时，向以下渠道发送通知</p>
        </div>
        <Button variant="outline" size="sm" disabled={!settings} onClick={() => setDialog({ open: true, editing: null })}><Plus />添加渠道</Button>
      </div>
      {error && !settings && <ErrorBox text={error} />}
      {!settings && !error && <div className="empty-box plain"><p>加载中…</p></div>}
      {settings?.targets.length === 0 && <div className="empty-box plain"><p>暂无通知渠道。支持通用 Webhook、Telegram、Bark、ntfy，以及企业微信、飞书、钉钉的群机器人。</p></div>}
      {!!settings?.targets.length && (
        <div className="flex flex-col gap-2">
          {settings.targets.map((t) => (
            <div key={t.id} className="snapshot-row flex-wrap">
              <div className="min-w-0 flex-1 basis-[240px]">
                <p className="font-semibold"><span className="mono">{t.id}</span> · {kindLabel(t.kind)}</p>
                <p className="break-words text-[12px] text-muted">
                  {t.host || "官方接口"}{t.chat ? ` · Chat ${t.chat}` : ""} · {eventText(t)}{t.with_ip ? " · 包含出口 IP" : ""}{t.with_session ? " · 包含会话名称与目录" : ""}
                </p>
              </div>
              <Button variant="outline" size="sm" disabled={!!busy} onClick={() => act(`test:${t.id}`, () => api.notifyTest(t.id), `已向通知渠道 ${t.id} 发送测试消息`)}>
                {busy === `test:${t.id}` ? <Loader2 className="spin" /> : <Send />}
                {busy === `test:${t.id}` ? "发送中…" : "发送测试"}
              </Button>
              <Button variant="outline" size="sm" disabled={!!busy} onClick={() => setDialog({ open: true, editing: t })}><Pencil />修改</Button>
              <Button
                variant="outline"
                size="sm"
                disabled={!!busy}
                onClick={() => confirm({ title: `删除通知渠道 ${t.id}？`, text: "删除后不再向该渠道发送通知。", action: "删除", onConfirm: () => act(`rm:${t.id}`, () => api.notifyRemove(t.id), `已删除通知渠道 ${t.id}`) })}
              >
                <Trash2 />删除
              </Button>
            </div>
          ))}
        </div>
      )}
      {settings && (
        <form
          className="flex flex-wrap items-center gap-2 text-[13px] text-fg-2"
          onSubmit={(e) => {
            e.preventDefault();
            void act("rounds", () => api.setNotifyRounds(Number(rounds)), `已设置：槽位连续 ${rounds} 轮检测无法连接后发送通知`);
          }}
        >
          <label className="flex flex-wrap items-center gap-2">
            槽位连续
            <Input aria-label="连续无法连接的轮数" className="!w-[76px]" type="number" min={1} max={100} step={1} required value={rounds} onChange={(e) => setRounds(e.target.value)} />
            轮检测无法连接后通知
          </label>
          {roundsChanged && <Button type="submit" variant="outline" size="sm" disabled={!!busy}>保存</Button>}
          <span className="text-muted">持续检测默认每 2 分钟一轮；通知送达后，恢复时再通知一次。</span>
        </form>
      )}
      {settings && <NotifierDialog settings={settings} editing={dialog.editing} open={dialog.open} onClose={() => setDialog({ ...dialog, open: false })} onSaved={(text) => (setDialog({ ...dialog, open: false }), toast(text), void load(), onChanged())} />}
    </Card>
  );
}
