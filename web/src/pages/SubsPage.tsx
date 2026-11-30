// 订阅：表格列出全部订阅，点开是这个订阅的详情页——状态，和它的节点表（筛选、测延迟、登记为节点）；
// 来源、备注、自动刷新与启用在右侧的编辑面板中修改。
// 版面与样式取自 Resin（MIT）webui 的订阅页与节点池页（筛选栏、数据表、右侧面板），内容是本项目的。
import { Download, Eye, FileText, Gauge, Loader2, Pencil, Plus, RefreshCw, Rss, ShieldCheck, Trash2 } from "lucide-react";
import type React from "react";
import { useEffect, useId, useMemo, useRef, useState } from "react";
import { useActions, type Notice } from "@/components/Actions";
import { ExitCard, unstableTitle } from "@/components/ExitCard";
import { Flag, RegionIcon, regionName } from "@/components/Flag";
import { ERRORS, FORMAT, Field, FormGrid, NameInput, SwitchItem } from "@/components/Form";
import { Menu, type MenuEntry } from "@/components/Menu";
import { NOTE_PLACEHOLDER } from "@/components/NoteDialog";
import { ErrorBox, Page, PageHeader, Tabs, Tag, tabPanelProps } from "@/components/PageHeader";
import { Button } from "@/components/ui/button";
import { Badge, Card } from "@/components/ui/card";
import { Dialog } from "@/components/ui/dialog";
import { Input, Select, Textarea } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { useErrorToast, useToast } from "@/components/ui/toast";
import { ID_HINT, NOTE_MAX, api, errorText, roleText, type Delay, type ExitEvaluation, type ExitProbe, type RefreshResult, type Role, type State, type Sub } from "@/lib/api";
import { clockTime, cn, plainName, rateText, relativeTime } from "@/lib/utils";

interface Props {
  state: State | null;
  loadError: string | null;
  refresh: () => Promise<void>;
  /** 打开着详情页的订阅（取自地址栏）；null 时显示订阅列表。 */
  open: string | null;
  setOpen: (id: string | null) => void;
}


/** 自动刷新可选的间隔（分钟）。 */
const EVERY: [number, string][] = [[0, "不自动刷新"], [60, "每小时"], [360, "每 6 小时"], [720, "每 12 小时"], [1440, "每天"], [4320, "每 3 天"], [10080, "每周"]];

function everyText(minutes?: number): string {
  if (!minutes) return "";
  const known = EVERY.find(([m]) => m === minutes);
  if (known) return known[1];
  return minutes % 60 === 0 ? `每 ${minutes / 60} 小时` : `每 ${minutes} 分钟`;
}

function skippedText(n?: number): string {
  return n ? `，另有 ${n} 行无法识别` : "";
}

/** 刷新或修改来源之后的提示。 */
function refreshText(id: string, d: RefreshResult): string {
  const parts = [`订阅 ${id} 共 ${d.Total} 个节点${skippedText(d.Skipped)}`];
  if (d.Updated?.length) parts.push(`已更新节点 ${d.Updated.join("、")}`);
  if (d.Renamed?.length) parts.push(`${d.Renamed.join("、")} 在订阅中已改名，已同步更新`);
  return parts.join("；");
}

/**
 * 刷新后需要使用者处理的事：订阅中已找不到的节点，以及使用中的节点更新后对槽位的处理结果（撤线、重新核对）。
 * 留在页面上，不放进短暂的提示条。
 */
function refreshNotice(id: string, d: RefreshResult): Notice | null {
  const lines = [...(d.notices ?? [])];
  if (d.Missing?.length) lines.unshift(`订阅 ${id} 中已无 ${d.Missing.join("、")} 对应的节点。这些节点保持不变，不再随订阅更新；如已失效，请在“节点与网关”页更换或删除。`);
  return lines.length ? { tone: "warning", text: lines.join("\n") } : null;
}

interface SubActions {
  reload: () => void;
  /** 打开右侧的编辑面板。 */
  edit: () => void;
  remove: () => void;
  enable: (enabled: boolean) => void;
}

function subMenu(s: Sub, a: SubActions): (MenuEntry | "sep")[] {
  return [
    { label: s.local ? "重新解析" : "立即刷新", icon: RefreshCw, onSelect: a.reload },
    { label: "编辑…", icon: Pencil, onSelect: a.edit },
    "sep",
    { label: "删除…", icon: Trash2, danger: true, onSelect: a.remove },
  ];
}

const STOPPED_HINT = "停用后不自动刷新、不参加定期测试，节点不出现在节点池中；仍可手动刷新与测试，已添加的节点不受影响。";

/** 订阅的状态：已停用、刷新失败（悬停看原因）、正常；本地订阅不刷新，没有刷新状态。 */
function SubStatus({ s }: { s: Sub }) {
  if (s.off) return <Badge variant="neutral" title={STOPPED_HINT}>已停用</Badge>;
  if (s.last_error) return <Badge variant="danger" title={s.last_error}>刷新失败</Badge>;
  if (s.local) return <span className="text-faint">—</span>;
  return <Badge variant="success">正常</Badge>;
}

export function SubsPage({ state, loadError, refresh, open, setOpen }: Props) {
  const toast = useToast();
  const { busy: allBusy, run: runAction, notify, confirm } = useActions();
  const busy = (id: string): string | undefined => allBusy[`sub:${id}`];
  const run = <T,>(id: string, label: string, action: () => Promise<T>, done?: string | ((r: T) => string)) => runAction(`sub:${id}`, label, action, done);
  const [adding, setAdding] = useState(false);
  // 打开着编辑面板的订阅；面板中的数据取自最新的现状。
  const [editing, setEditing] = useState<string | null>(null);
  const [q, setQ] = useState("");
  const [show, setShow] = useState<"" | "on" | "off">("");
  const opened = useRef(open);
  opened.current = open;

  const actions = (s: Sub): SubActions => ({
    reload: () => {
      let notice: Notice | null = null;
      void run(s.id, s.local ? "解析中…" : "刷新中…", () => api.refreshSub(s.id), (r) => {
        notice = refreshNotice(s.id, r.data);
        return refreshText(s.id, r.data);
      }).then(() => notice && notify(notice));
    },
    edit: () => setEditing(s.id),
    // 删除成功后关闭编辑面板、离开详情页；失败时留在原处。
    remove: () =>
      confirm({
        title: `删除订阅 ${s.id}？`,
        text: "已从该订阅添加的节点不受影响，但不再随订阅更新。",
        action: "删除",
        onConfirm: () =>
          void run(s.id, "删除中…", () => api.removeSub(s.id), `已删除订阅 ${s.id}`).then((ok) => {
            if (!ok) return;
            setEditing((e) => (e === s.id ? null : e));
            if (opened.current === s.id) setOpen(null);
          }),
      }),
    enable: (enabled) => void run(s.id, "保存中…", () => api.setSubEnabled(s.id, enabled), enabled ? `已启用订阅 ${s.id}` : `已停用订阅 ${s.id}：不再自动刷新与定期测试`),
  });

  const subs = state?.subs ?? [];
  const current = open ? subs.find((s) => s.id === open) : undefined;
  const editingSub = editing ? subs.find((s) => s.id === editing) : undefined;

  const alerts = (
    <>
      {loadError && <ErrorBox text={loadError} />}
    </>
  );

  const dialogs = (
    <>
      <AddSubDialog
        open={adding}
        onClose={() => setAdding(false)}
        onDone={async (id, text) => {
          setAdding(false);
          setOpen(id);
          await refresh();
          toast(text);
        }}
      />
      <SubEditPanel
        sub={editingSub ?? null}
        busy={editingSub ? busy(editingSub.id) : undefined}
        a={editingSub ? actions(editingSub) : null}
        onClose={() => setEditing(null)}
        onSaved={async (text, notice) => {
          setEditing(null);
          await refresh();
          toast(text);
          if (notice) notify(notice);
        }}
      />
    </>
  );

  if (state && current) {
    return (
      <>
        <SubDetail key={current.id} s={current} state={state} busy={busy(current.id)} a={actions(current)} alerts={alerts} refresh={refresh} onBack={() => setOpen(null)} />
        {dialogs}
      </>
    );
  }

  const needle = q.trim().toLowerCase();
  const shown = subs.filter((s) => (!show || (show === "off") === !!s.off) && (!needle || [s.id, s.note, s.host].some((v) => v?.toLowerCase().includes(needle))));
  const offCount = subs.filter((s) => s.off).length;

  return (
    <Page className="platform-page">
      <PageHeader
        title="订阅管理"
        subtitle="管理远程与本地订阅，从中选择节点。"
        actions={<Button onClick={() => setAdding(true)}><Plus />添加订阅</Button>}
      />
      {alerts}

      {!!subs.length && (
        <Card className="filter-card platform-list-card platform-directory-card flex flex-col gap-3">
          <div className="list-card-header !items-start flex-wrap">
            <div className="min-w-0">
              <h3>订阅列表</h3>
              <p>共 {subs.length} 个订阅{offCount ? `，${offCount} 个已停用` : ""}。点击订阅查看其中的节点。</p>
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Input aria-label="搜索订阅" placeholder="搜索名称、备注或域名" value={q} onChange={(e) => setQ(e.target.value)} className="!w-auto min-w-[180px] max-w-[260px] flex-1" />
            <Select aria-label="启用状态" value={show} onChange={(e) => setShow(e.target.value as typeof show)} className="!w-auto">
              <option value="">全部</option>
              <option value="on">已启用</option>
              <option value="off">已停用</option>
            </Select>
          </div>
        </Card>
      )}

      <Card className="platform-cards-container flex flex-col gap-3">
        {!state && !loadError && <p className="muted">加载中…</p>}

        {state && !subs.length && (
          <div className="empty-box plain flex-col !gap-3 !py-12">
            <Rss size={20} />
            <p className="text-[15px] font-semibold text-fg">暂无订阅</p>
            <p className="max-w-[480px] text-center text-[13px]">填写订阅地址，或直接粘贴 ss://、vmess://、vless://、trojan:// 等分享链接。</p>
            <Button onClick={() => setAdding(true)}>添加订阅</Button>
          </div>
        )}
        {!!subs.length && !shown.length && <div className="empty-box plain"><p>没有符合条件的订阅。</p></div>}

        {!!shown.length && (
          <div className="data-table-wrap !mt-0 !max-h-none">
            <table className="data-table compact !min-w-[1040px]">
              <thead>
                <tr>
                  <th>名称</th>
                  <th>来源</th>
                  <th>自动刷新</th>
                  <th className="right">可用 / 全部</th>
                  <th>状态</th>
                  <th>上次检查</th>
                  <th>上次更新</th>
                  <th>启用</th>
                  <th className="right">操作</th>
                </tr>
              </thead>
              <tbody>
                {shown.map((s) => <SubRow key={s.id} s={s} busy={busy(s.id)} a={actions(s)} onOpen={() => setOpen(s.id)} />)}
              </tbody>
            </table>
          </div>
        )}
      </Card>
      {dialogs}
    </Page>
  );
}

/** 订阅列表的一行：整行可点击进入详情页，名称是按钮，供键盘操作；点击行内的按钮与开关不进入详情页。 */
function SubRow({ s, busy, a, onOpen }: { s: Sub; busy?: string; a: SubActions; onOpen: () => void }) {
  // 上次检查：最近一次尝试取订阅的时间；较早添加的订阅没有记录时用上次更新的时间。本地订阅不检查。
  const checked = s.local ? undefined : (s.checked_at ?? s.fetched_at);
  return (
    <tr className={cn("clickable-row", s.off && "opacity-70")} onClick={(e) => !(e.target as HTMLElement).closest("button, a, label, input, [role=menu]") && onOpen()}>
      <td>
        <button type="button" className="cell-main block max-w-[240px] truncate text-left" title={`查看订阅 ${s.id} 的节点`} onClick={onOpen}>{s.id}</button>
        {s.note && <span className="cell-sub block max-w-[240px] truncate" title={s.note}>{s.note}</span>}
      </td>
      <td>{s.local ? <span className="text-muted">本地订阅</span> : <span className="mono" title="订阅地址中的域名">{s.host || "—"}</span>}</td>
      <td className="whitespace-nowrap">{s.local ? <span className="text-faint">—</span> : everyText(s.every_min) || "不自动刷新"}</td>
      <td className="right mono whitespace-nowrap" title={s.tested_at ? `${clockTime(s.tested_at)} 测试` : "尚未测试延迟"}>{s.tested_at ? s.usable : "—"} / {s.count}</td>
      <td><SubStatus s={s} /></td>
      <td className="whitespace-nowrap text-muted" title={checked ? clockTime(checked) : undefined}>{checked ? relativeTime(checked) : "—"}</td>
      <td className="whitespace-nowrap text-muted" title={clockTime(s.fetched_at)}>{relativeTime(s.fetched_at)}</td>
      <td><Switch checked={!s.off} disabled={!!busy} label={s.off ? `启用订阅 ${s.id}` : `停用订阅 ${s.id}`} onCheckedChange={a.enable} /></td>
      <td className="right">
        <span className="inline-flex items-center gap-0.5">
          {busy && <Loader2 className="spin mr-1 size-4 text-muted" aria-label={busy} />}
          <Button variant="ghost" size="icon" title="查看节点" aria-label={`查看订阅 ${s.id} 的节点`} onClick={onOpen}><Eye /></Button>
          <Button variant="ghost" size="icon" title="编辑" aria-label={`编辑订阅 ${s.id}`} onClick={a.edit}><Pencil /></Button>
          <Button variant="ghost" size="icon" title={s.local ? "重新解析" : "立即刷新"} aria-label={`${s.local ? "重新解析" : "刷新"}订阅 ${s.id}`} disabled={!!busy} onClick={a.reload}><RefreshCw /></Button>
          <Button variant="ghost" size="icon" title="删除" aria-label={`删除订阅 ${s.id}`} className="text-danger" disabled={!!busy} onClick={a.remove}><Trash2 /></Button>
        </span>
      </td>
    </tr>
  );
}

type Sort = "recommend" | "delay" | "name";

/** 测试速度的个数（未指定节点时：延迟最低的前几个）与每个节点的下载上限，与后端一致。 */
const SPEED_TOP = 5;
export const SPEED_LIMIT = "每个节点最多下载 50 MB、最长 10 秒";
/** 延迟一栏的说明：核心开启了 unified-delay，取已建立的连接上第二次请求的耗时。 */
export const DELAY_HINT = "在已建立的连接上请求一次的耗时，约为经整条线路的一个往返";
/** 超过这个时间的速度结果标为“结果较旧”。 */
const STALE_MS = 24 * 3600_000;

/** 详情页：一个订阅的状态，和它的节点表。 */
function SubDetail({ s, state, busy, a, alerts, refresh, onBack }: { s: Sub; state: State; busy?: string; a: SubActions; alerts: React.ReactNode; refresh: () => Promise<void>; onBack: () => void }) {
  const landings = state.nodes.filter((n) => n.role === "landing");
  const used = state.nodes.filter((n) => n.source?.sub === s.id);
  const [nodes, setNodes] = useState<Delay[] | null>(null);
  const [error, setError] = useState("");
  // 节点表加载不出来时原因留在表格处；之后的测试失败以提示条显示。
  useErrorToast(nodes ? error : "");
  // 测试方式：空为节点自身，否则是落地的 ID；表格显示该方式下保存的结果。
  const [via, setVia] = useState("");
  // 进行中的测试：delay（全部节点的延迟）、top（前几个的速度）、node（单个节点的速度）或 exit（单个节点的出口预评估）。
  const [testing, setTesting] = useState<{ kind: "delay" | "top" } | { kind: "node" | "exit"; name: string } | null>(null);
  const [picked, setPicked] = useState<Delay | null>(null);
  // 打开着的出口评估对话框：ev 为 undefined 时正在读取或评估。
  const [exitOf, setExitOf] = useState<{ name: string; ev?: ExitEvaluation | null; error?: string } | null>(null);

  const [query, setQuery] = useState("");
  const [region, setRegion] = useState("");
  const [type, setType] = useState("");
  const [sort, setSort] = useState<Sort>("recommend");
  const [hideDead, setHideDead] = useState(true);
  const [hideInfo, setHideInfo] = useState(true);
  const [showAll, setShowAll] = useState(false);

  // 订阅刷新、测试或添加的节点有变化时重读；测试方式改变时读取该方式下保存的结果。
  // 换得快时，较早发出的请求后到，其结果丢弃。
  const registered = state.nodes.length;
  const viaTested = via ? s.via_tested_at?.[via] : s.tested_at;
  useEffect(() => {
    let stale = false;
    api.subNodes(s.id, via).then(
      (fresh) => {
        if (stale) return;
        setNodes(fresh);
        setError("");
      },
      (e) => !stale && setError(errorText(e)),
    );
    return () => {
      stale = true;
    };
  }, [s.id, s.fetched_at, viaTested, registered, via]);

  const run = async (kind: NonNullable<typeof testing>, call: () => Promise<{ data: Delay[] }>) => {
    setTesting(kind);
    setError("");
    try {
      const r = await call();
      setNodes(r.data);
      void refresh();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setTesting(null);
    }
  };
  const testDelay = () => run({ kind: "delay" }, () => api.testSub(s.id, via));
  const testTop = () => run({ kind: "top" }, () => api.speedSub(s.id, via, { top: SPEED_TOP }));
  const testOne = (name: string) => run({ kind: "node", name }, () => api.speedSub(s.id, via, { names: [name] }));

  // 出口预评估：对话框先打开（显示进度），结果回来后显示在其中；表格中该节点的“地区”改按出口显示。
  const evaluate = async (name: string) => {
    setTesting({ kind: "exit", name });
    setExitOf((cur) => ({ name, ev: cur?.name === name ? cur.ev : undefined }));
    try {
      const r = await api.evaluateSubExit(s.id, name);
      setExitOf((cur) => (cur?.name === name ? { name, ev: r.data } : cur));
      setNodes((cur) => cur?.map((d) => (d.name === name ? { ...d, exit: r.data.probe } : d)) ?? cur);
    } catch (e) {
      setExitOf((cur) => (cur?.name === name ? { ...cur, ev: cur.ev ?? null, error: errorText(e) } : cur));
    } finally {
      setTesting(null);
    }
  };
  const showExit = async (name: string) => {
    setExitOf({ name });
    try {
      const ev = await api.subExit(s.id, name);
      setExitOf((cur) => (cur?.name === name ? { name, ev } : cur));
    } catch (e) {
      setExitOf((cur) => (cur?.name === name ? { name, ev: null, error: errorText(e) } : cur));
    }
  };

  // 接口给的顺序是综合推荐：测得速度的按估计耗时，其后按延迟，然后是未测试的、不可用的。
  const regions = useMemo(() => tally((nodes ?? []).filter((d) => !d.info).map((d) => regionOf(d))), [nodes]);
  const types = useMemo(() => tally((nodes ?? []).map((d) => d.type)), [nodes]);
  const shown = useMemo(() => {
    const q = query.trim().toLowerCase();
    const list = (nodes ?? []).filter(
      (d) =>
        (!hideDead || d.delay_ms >= 0) &&
        (!hideInfo || !d.info) &&
        (!region || (region === "?" ? !regionOf(d) : regionOf(d) === region)) &&
        (!type || d.type === type) &&
        (!q || d.name.toLowerCase().includes(q) || d.server.toLowerCase().includes(q) || (latestExit(d)?.ip ?? "").includes(q) || (d.nodes ?? []).some((n) => n.includes(q))),
    );
    if (sort === "name") list.sort((x, y) => x.name.localeCompare(y.name, "zh-CN"));
    if (sort === "delay") list.sort((x, y) => delayKey(x) - delayKey(y));
    return list;
  }, [nodes, query, region, type, sort, hideDead, hideInfo]);

  const lowest = useMemo(() => (nodes ?? []).reduce<Delay | undefined>((best, d) => (d.delay_ms > 0 && !d.info && (!best || d.delay_ms < best.delay_ms) ? d : best), undefined), [nodes]);
  const recommended = nodes?.find((d) => d.recommended);
  const suggested = recommended ?? lowest;
  const dead = nodes?.filter((d) => d.delay_ms < 0).length ?? 0;
  const infos = nodes?.filter((d) => d.info).length ?? 0;
  const LIMIT = 150;
  const visible = showAll ? shown : shown.slice(0, LIMIT);
  const format = s.format === "links" ? "分享链接" : s.format === "clash" ? "Clash 格式" : "";

  return (
    <Page className="platform-page platform-detail-page">
      <PageHeader
        back={{ label: "全部订阅", onClick: onBack }}
        title={s.id}
        note={s.note}
        subtitle="筛选节点、测试延迟与速度，并将选中的添加为节点。"
        actions={
          <>
            {busy ? (
              <Button variant="outline" disabled><Loader2 className="spin" />{busy}</Button>
            ) : (
              <>
                {!s.local && <Button variant="outline" onClick={a.reload}><RefreshCw />刷新</Button>}
                <Button variant="outline" onClick={a.edit}><Pencil />编辑</Button>
              </>
            )}
            <Menu items={subMenu(s, a)} disabled={!!busy} />
          </>
        }
      />
      {alerts}
      {s.off && <ErrorBox tone="warning" text={`订阅 ${s.id} 已停用：${STOPPED_HINT}`} />}
      {s.last_error && <ErrorBox text={`${relativeTime(s.checked_at)}刷新失败：${s.last_error}。以下为${relativeTime(s.fetched_at)}获取的节点。`} />}

      <Card className="platform-directory-card platform-detail-header-card">
        <div className="platform-detail-header-main">
          <div className="flex min-w-0 items-center gap-3">
            <RegionIcon icon={s.local ? FileText : Rss} size="detail" />
            <div className="min-w-0">
              <h3 className="truncate">{s.count} 个节点</h3>
              <p>{s.local ? "本地订阅" : `远程订阅（${s.host || "—"}）`}{format && ` · ${format}`} · {relativeTime(s.fetched_at)}更新{s.skipped ? ` · ${s.skipped} 行无法识别` : ""}</p>
            </div>
          </div>
          <div className="platform-detail-header-meta">
            <div className="flex flex-wrap justify-end gap-1.5"><SubStatus s={s} /></div>
            <span>{s.tested_at ? `${s.usable} 个可用，${relativeTime(s.tested_at)}测试` : "尚未测试延迟"}</span>
          </div>
        </div>
        <div className="platform-detail-header-footer">
          <div className="flex flex-wrap items-center gap-x-6 gap-y-2">
            <div className="min-w-0 flex-1 text-[13px] text-muted">
              已添加的节点：<span className="font-semibold text-fg">{used.length ? used.map((n) => `${n.id}（${n.region ? plainName(n.source!.name) : n.source!.name}）`).join("、") : "暂无"}</span>
            </div>
            {!s.local && (
              <span className="shrink-0 text-[13px] text-muted" title="在 cc-cluster web 或 cc-cluster watch 运行期间执行；在“编辑”中修改">
                自动刷新：<span className="font-semibold text-fg">{everyText(s.every_min) || "不自动刷新"}</span>
              </span>
            )}
          </div>
        </div>
      </Card>

      <Card className="platform-cards-container flex flex-col gap-3">
        <div className="flex flex-wrap items-end justify-between gap-3">
          <div className="platform-drawer-section-head min-w-[260px] flex-1">
            <h4>节点</h4>
            <p>
              {via
                ? `以下为经节点到落地 ${via} 的整条链路的结果${viaTested ? `，全部节点的延迟于${relativeTime(viaTested)}测试` : "，尚未测试全部节点的延迟"}。`
                : "以下为节点自身的结果。节点自身可用，不代表能转发到落地；选择中转时，请先指定落地再测试，以验证“节点 → 落地”的整条链路。"}
            </p>
            <p>按综合推荐排序：估计耗时 = 4 × 延迟 + 1 MB ÷ 速度，未测试速度的节点按延迟排在其后。测试速度时{SPEED_LIMIT}。</p>
          </div>
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <Select aria-label="测试方式" className="!w-auto" value={via} disabled={!!testing} onChange={(e) => setVia(e.target.value)}>
              <option value="">仅测试节点自身</option>
              {landings.map((n) => <option key={n.id} value={n.id}>经落地 {n.id} 测试整条链路</option>)}
            </Select>
            <Button variant="outline" onClick={testDelay} disabled={!!testing || !nodes} title="测试全部节点的延迟">
              {testing?.kind === "delay" ? <Loader2 className="spin" /> : <Gauge />}
              {testing?.kind === "delay" ? "测试中…" : "测试延迟"}
            </Button>
            <Button onClick={testTop} disabled={!!testing || !nodes} title={`测试全部节点的延迟后，测试延迟最低的 ${SPEED_TOP} 个节点的速度；${SPEED_LIMIT}`}>
              {testing?.kind === "top" ? <Loader2 className="spin" /> : <Download />}
              {testing?.kind === "top" ? "测试中…" : `测试前 ${SPEED_TOP} 个的速度`}
            </Button>
          </div>
        </div>

        <div className="toolbar">
          <Input aria-label="搜索节点" placeholder="搜索名称、服务器或出口 IP" title="按节点名称、服务器、出口 IP 或已添加的节点名搜索" value={query} onChange={(e) => setQuery(e.target.value)} className="!w-auto min-w-[200px] max-w-[320px] flex-1" />
          <Select aria-label="地区" value={region} onChange={(e) => setRegion(e.target.value)} className="!w-auto">
            <option value="">全部地区</option>
            {regions.filter(([code]) => code).map(([code, n]) => <option key={code} value={code}>{regionName(code)}（{n}）</option>)}
            {regions.some(([code]) => !code) && <option value="?">未识别地区（{regions.find(([code]) => !code)![1]}）</option>}
          </Select>
          {types.length > 1 && (
            <Select aria-label="协议" value={type} onChange={(e) => setType(e.target.value)} className="!w-auto">
              <option value="">全部协议</option>
              {types.map(([t, n]) => <option key={t} value={t}>{t}（{n}）</option>)}
            </Select>
          )}
          <Select aria-label="排序" value={sort} onChange={(e) => setSort(e.target.value as Sort)} className="!w-auto">
            <option value="recommend">综合推荐</option>
            <option value="delay">按延迟</option>
            <option value="name">按名称</option>
          </Select>
          <label className="flex cursor-pointer items-center gap-1.5 text-[13px] text-fg-2">
            <input type="checkbox" checked={hideDead} onChange={(e) => setHideDead(e.target.checked)} />
            隐藏不可用{dead ? `（${dead}）` : ""}
          </label>
          <label className="flex cursor-pointer items-center gap-1.5 text-[13px] text-fg-2" title="订阅服务常以节点的形式在列表中附带剩余流量、到期时间等信息">
            <input type="checkbox" checked={hideInfo} onChange={(e) => setHideInfo(e.target.checked)} />
            隐藏提示项{infos ? `（${infos}）` : ""}
          </label>
          <span className="grow" />
          {nodes && <span className="text-[12px] text-muted">显示 {shown.length} / {nodes.length} 个</span>}
        </div>

        {error && !nodes && <ErrorBox text={error} />}
        {nodes === null && !error && <div className="empty-box plain"><p>加载中…</p></div>}
        {nodes && !shown.length && <div className="empty-box plain"><p>无符合条件的节点</p></div>}
        {!!visible.length && (
          <div className="data-table-wrap !mt-0 !max-h-none">
            <table className="data-table compact !min-w-[860px]">
              <thead>
                <tr>
                  <th>节点</th>
                  <th>地区</th>
                  <th>协议</th>
                  <th>出口 IP</th>
                  <th>已添加为</th>
                  <th className="right" title={DELAY_HINT}>延迟</th>
                  <th className="right">速度</th>
                  <th className="right">操作</th>
                </tr>
              </thead>
              <tbody>
                {visible.map((d, i) => (
                  <tr key={`${d.name}-${i}`} className={d.info ? "opacity-60" : undefined}>
                    <td>
                      <span className="flex items-center gap-1.5">
                        <span className="cell-main" title={d.name}>{d.region ? plainName(d.name) : d.name}</span>
                        {d.recommended && <Tag tone="ok" title={`综合推荐：估计耗时 ${((d.estimate_ms ?? 0) / 1000).toFixed(1)} 秒（4 × 延迟 + 1 MB ÷ 速度）`}>推荐</Tag>}
                        {d === lowest && <Tag>延迟最低</Tag>}
                        {d.info && <Tag title="订阅中的提示信息，不是可用的线路">提示项</Tag>}
                      </span>
                    </td>
                    <td><RegionCell d={d} /></td>
                    <td className="mono whitespace-nowrap">{d.type}</td>
                    <ExitIPCell d={d} />
                    <td>
                      {d.nodes?.length
                        ? <span className="flex flex-wrap gap-1">{d.nodes.map((n) => <Tag key={n} tone="env" title={`已添加为节点 ${n}`}>{n}</Tag>)}</span>
                        : <span className="text-faint">—</span>}
                    </td>
                    <td className="right mono whitespace-nowrap">{delayLabel(d)}</td>
                    <td className="right whitespace-nowrap">{speedLabel(d)}</td>
                    <td className="right">
                      <span className="inline-flex items-center gap-1.5">
                        {testing && "name" in testing && testing.name === d.name && <Loader2 className="spin size-4 text-muted" aria-label={testing.kind === "exit" ? "评估中…" : "测试中…"} />}
                        <Menu
                          disabled={d.info || !!testing}
                          items={[
                            { label: "测试速度", icon: Download, onSelect: () => testOne(d.name) },
                            d.exit
                              ? { label: "查看出口评估…", icon: ShieldCheck, onSelect: () => void showExit(d.name) }
                              : { label: "评估出口…", icon: ShieldCheck, onSelect: () => void evaluate(d.name) },
                          ]}
                        />
                        <Button variant={d === suggested && !d.nodes?.length ? "default" : "outline"} size="sm" disabled={d.info} onClick={() => setPicked(d)}>添加</Button>
                      </span>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {shown.length > visible.length && (
          <Button variant="ghost" className="self-start" onClick={() => setShowAll(true)}>
            另有 {shown.length - visible.length} 个未列出，显示全部
          </Button>
        )}
      </Card>

      <RegisterDialog sub={s.id} node={picked} onClose={() => setPicked(null)} onDone={refresh} />
      <ExitDialog open={exitOf} busy={testing?.kind === "exit" && testing.name === exitOf?.name} onEvaluate={(name) => void evaluate(name)} onClose={() => setExitOf(null)} />
    </Page>
  );
}

// 以下的单元格、对话框与工具函数也用于节点池（PoolPage）。

/** 订阅中一个节点的出口预评估：探测到的出口，与第三方评估（复用出口评估卡片）。 */
export function ExitDialog({ open, busy, onEvaluate, onClose }: { open: { name: string; ev?: ExitEvaluation | null; error?: string } | null; busy: boolean; onEvaluate: (name: string) => void; onClose: () => void }) {
  const ev = open?.ev;
  const p = ev?.probe;
  const empty = busy ? "评估中…" : ev === undefined ? "加载中…" : ev?.report_error ? `未获取到第三方评估：${ev.report_error}` : "尚未评估该节点的出口。";
  return (
    <Dialog
      open={!!open}
      onClose={onClose}
      title={`出口评估：${open?.name ?? ""}`}
      description="本机经一次性容器直连该节点，探测出口 IP 与时区，并查询第三方评估。24 小时内将该节点添加为落地时沿用这些结果；未指定时区时采用探测到的时区。"
      busy={busy}
      footer={<Button variant="outline" onClick={onClose} disabled={busy}>关闭</Button>}
    >
      {open?.error && <ErrorBox text={open.error} />}
      {p && (
        <div className="kv-grid">
          <div className="kv">
            <span>出口 IP</span>
            <strong className="mono flex items-center gap-1.5">{p.ip}{p.seen?.length ? <Tag tone="danger" title={unstableTitle(p)}>地址不固定</Tag> : null}</strong>
          </div>
          {!!p.seen?.length && <div className="kv"><span>复测得到的其他地址</span><strong className="mono">{p.seen.join("、")}</strong></div>}
          <div className="kv">
            <span>所在地</span>
            <strong className="flex items-center gap-1.5">{p.country ? <><Flag code={p.country} />{regionName(p.country)}</> : "未知"}</strong>
          </div>
          <div className="kv"><span>时区</span><strong className="mono">{p.tz || "未探测到"}</strong></div>
          {p.org && <div className="kv"><span>网络</span><strong>{p.org}</strong></div>}
          <div className="kv"><span>评估时间</span><strong>{clockTime(p.at)}</strong></div>
        </div>
      )}
      <ExitCard report={ev?.report} busy={busy} onRefresh={() => open && onEvaluate(open.name)} emptyText={empty} />
    </Dialog>
  );
}

/** 节点最近取得的出口：测试延迟时取得的与出口预评估中较新的一个。 */
export function latestExit(d: Delay): ExitProbe | undefined {
  if (!d.last_exit || (d.exit && d.exit.at > d.last_exit.at)) return d.exit;
  return d.last_exit;
}

/** 节点所在的国家或地区：取得过出口的按出口，否则按名称识别。 */
export function regionOf(d: Delay): string {
  return latestExit(d)?.country || d.region || "";
}

/** 出口的来历：出口预评估还是测试延迟时取得，以及时间。 */
function exitTitle(d: Delay, x: ExitProbe): string {
  return `出口 ${x.ip}${x.tz ? ` · ${x.tz}` : ""} · ${relativeTime(x.at)}${x === d.exit ? "评估" : "测试"}`;
}

/** “地区”一栏：取得过出口的按出口所在地，否则按名称识别。 */
export function RegionCell({ d }: { d: Delay }) {
  const x = latestExit(d);
  if (x?.country) {
    return (
      <span className="flex items-center gap-1.5 whitespace-nowrap" title={exitTitle(d, x)}>
        <Flag code={x.country} />
        {regionName(x.country)}
        <span className="text-[11px] text-muted">出口</span>
        {d.exit?.seen?.length ? <Tag tone="danger" title={unstableTitle(d.exit)}>地址不固定</Tag> : null}
      </span>
    );
  }
  if (d.region) {
    return (
      <span className="flex items-center gap-1.5 whitespace-nowrap" title="根据名称识别，不代表实际出口">
        <Flag code={d.region} />
        {regionName(d.region)}
      </span>
    );
  }
  return <span className="text-faint">—</span>;
}

/** “出口 IP”一栏：测试延迟或评估出口时取得的出口；服务器地址不一定是出口，放在提示中。 */
export function ExitIPCell({ d }: { d: Delay }) {
  const x = latestExit(d);
  const title = [x ? exitTitle(d, x) : "测试延迟后显示", `服务器 ${d.server}`].join("\n");
  return <td className="mono cell-sub break-all" title={title}>{x ? x.ip : <span className="text-faint">—</span>}</td>;
}

/** 统计各个取值出现的次数，按次数从多到少排。 */
export function tally(values: string[]): [string, number][] {
  const count = new Map<string, number>();
  for (const v of values) count.set(v, (count.get(v) ?? 0) + 1);
  return [...count.entries()].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
}

/** “按延迟”的排序键：可用的按延迟，其后是未测试的、不可用的。 */
export function delayKey(d: Delay) {
  return d.delay_ms > 0 ? d.delay_ms : d.delay_ms === 0 ? 1e9 : 2e9;
}

/** 延迟；提示中是测试时间，不可用时还有原因与连续失败的次数。 */
export function delayLabel(d: Delay) {
  const when = d.tested_at ? `${clockTime(d.tested_at)} 测试` : "";
  if (d.delay_ms > 0) return <span className="font-semibold text-ok" title={when || undefined}>{d.delay_ms} ms</span>;
  if (d.delay_ms < 0) {
    const title = [when, d.delay_error && `原因：${d.delay_error}`, (d.fails ?? 0) > 1 && `连续 ${d.fails} 次不可用`].filter(Boolean).join("\n");
    return <span className="text-danger" title={title || undefined}>不可用</span>;
  }
  return <span className="text-muted">未测试</span>;
}

export function speedLabel(d: Delay) {
  const sp = d.speed;
  if (!sp) return <span className="text-muted">未测试</span>;
  const title = `${clockTime(sp.at)} 测试 · ${sp.url}${sp.error ? `\n${sp.error}` : ""}`;
  const old = Date.now() - Date.parse(sp.at) > STALE_MS;
  return (
    <span className="inline-flex items-center justify-end gap-1.5" title={title}>
      {sp.bps ? <span className="mono font-semibold">{rateText(sp.bps)}</span> : <span className="text-warn">测速地址无法访问</span>}
      {old && <Tag tone="warn">结果较旧</Tag>}
    </span>
  );
}

/** 把订阅里的一个节点登记为中转或落地。 */
export function RegisterDialog({ sub, node, onClose, onDone }: { sub: string; node: Delay | null; onClose: () => void; onDone: () => Promise<void> }) {
  const toast = useToast();
  const [form, setForm] = useState<{ id: string; note: string; role: Role; tz: string }>({ id: "", note: "", role: "transit", tz: "" });
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const name = node?.name;
  useEffect(() => {
    if (!name) return;
    setForm({ id: "", note: "", role: "transit", tz: "" });
    setError("");
  }, [name]);

  const add = async () => {
    if (!node) return;
    setSaving(true);
    setError("");
    try {
      await api.addNode({ id: form.id.trim(), note: form.note.trim(), role: form.role, tz: form.role === "landing" ? form.tz.trim() : "", sub, name: node.name });
      toast(`已添加节点 ${form.id.trim()}（${roleText[form.role]}）。`);
      onClose();
      await onDone();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog
      open={!!node}
      onClose={onClose}
      title="添加为节点"
      error={error}
      busy={saving}
      form
      onSubmit={() => void add()}
      description={<>将 <span className="font-semibold text-fg">{node?.name}</span> 添加为槽位可使用的节点。该节点随订阅 {sub} 更新。</>}
      className="mid"
      footer={
        <>
          <Button variant="outline" onClick={onClose}>取消</Button>
          <Button type="submit" disabled={saving || !form.id.trim()}>{saving ? "添加中…" : "添加"}</Button>
        </>
      }
    >
      <div className="flex flex-col gap-4">
        {!!node?.nodes?.length && <div className="callout callout-warning"><span>该节点已添加（{node.nodes.join("、")}）。再次添加将得到另一个配置相同的节点。</span></div>}
        <FormGrid>
          <Field label="名称" hint={ID_HINT} error={ERRORS.id} required>
            <NameInput aria-label="节点名称" value={form.id} onChange={(e) => setForm({ ...form, id: e.target.value })} />
          </Field>
          <Field label="备注">
            <Input aria-label="节点备注" value={form.note} maxLength={NOTE_MAX} placeholder={NOTE_PLACEHOLDER} onChange={(e) => setForm({ ...form, note: e.target.value })} />
          </Field>
          <Field label="角色" wide>
            <Select aria-label="角色" value={form.role} onChange={(e) => setForm({ ...form, role: e.target.value as Role })}>
              <option value="transit">中转：多个槽位共用的第一跳</option>
              <option value="landing">落地：某个槽位的出口</option>
            </Select>
          </Field>
          {form.role === "landing" && (
            <Field label="时区" wide error={ERRORS.tz} hint="留空则首次启动槽位时按出口所在地设置。">
              <Input aria-label="时区" {...FORMAT.tz} placeholder="例如 America/Los_Angeles" value={form.tz} onChange={(e) => setForm({ ...form, tz: e.target.value })} />
            </Field>
          )}
        </FormGrid>
      </div>
    </Dialog>
  );
}

const CONTENT_PLACEHOLDER = `每行一个分享链接，例如：
ss://…  vmess://…  vless://…  trojan://…
hysteria2://…  socks5://用户:密码@地址:端口  http://地址:端口

也可粘贴 base64 订阅的内容，或完整的 Clash 配置（含 proxies 列表）。`;

/** 添加订阅，或修改一个订阅的来源。修改时先读取现有的地址或内容填入，可以直接编辑。 */
/** 订阅的来源：订阅地址或粘贴的内容；添加订阅与编辑面板共用。current 为正在编辑的订阅。 */
function SourceFields({ kind, setKind, url, setUrl, content, setContent, loading, current }: {
  kind: "url" | "content";
  setKind: (k: "url" | "content") => void;
  url: string;
  setUrl: (v: string) => void;
  content: string;
  setContent: (v: string) => void;
  loading?: boolean;
  current?: Sub;
}) {
  const panel = useId();
  const [showUrl, setShowUrl] = useState(false);
  return (
    <div className="flex flex-col gap-3">
      <Tabs label="来源" panel={panel} value={kind} onChange={setKind} items={[["url", "订阅地址"], ["content", "粘贴内容"]]} />
      <div {...tabPanelProps(panel, kind)}>
        {kind === "url" ? (
          <Field label="订阅地址" hint={<>支持 Clash（Mihomo）格式与通用的 base64 订阅。由本机直接访问订阅服务器，不经过任何槽位的出口。{current?.local && " 保存后该订阅转为远程订阅，原有内容不再保留。"}</>}>
            {/* 地址里通常带有令牌，默认遮住；需要核对或修改时可以显示。 */}
            <span className="flex items-stretch gap-2">
              <Input aria-label="订阅地址" type={showUrl ? "url" : "password"} autoComplete="off" spellCheck={false} disabled={loading} placeholder={loading ? "读取中…" : "https://…"} value={url} onChange={(e) => setUrl(e.target.value)} />
              <Button variant="outline" aria-pressed={showUrl} onClick={() => setShowUrl((v) => !v)}>{showUrl ? "隐藏" : "显示"}</Button>
            </span>
          </Field>
        ) : (
          <Field label="订阅内容" hint={current && !current.local ? "保存后该订阅转为本地订阅，不再从原地址获取。" : undefined}>
            <Textarea aria-label="订阅内容" rows={10} spellCheck={false} disabled={loading} placeholder={loading ? "读取中…" : CONTENT_PLACEHOLDER} value={content} onChange={(e) => setContent(e.target.value)} />
          </Field>
        )}
      </div>
    </div>
  );
}

/** 远程订阅自动刷新的间隔。不在预设中的间隔（命令行设置的）也列出。 */
function EveryField({ value, onChange }: { value: number; onChange: (minutes: number) => void }) {
  const options = EVERY.some(([m]) => m === value) ? EVERY : [...EVERY, [value, everyText(value)] as [number, string]];
  return (
    <Field label="自动刷新" hint="在 cc-cluster web 或 cc-cluster watch 运行期间执行。已添加的节点随订阅更新，使用中的节点更新后，相关槽位重新核对出口。">
      <Select aria-label="自动刷新" value={value} onChange={(e) => onChange(Number(e.target.value))}>
        {options.map(([m, label]) => <option key={m} value={m}>{label}</option>)}
      </Select>
    </Field>
  );
}

const SECRET_HINT = "订阅地址通常包含令牌，分享链接包含节点密码，两者仅保存在本机的数据目录中。";

function AddSubDialog({ open, onClose, onDone }: { open: boolean; onClose: () => void; onDone: (id: string, text: string) => void }) {
  const [id, setId] = useState("");
  const [note, setNote] = useState("");
  const [kind, setKind] = useState<"url" | "content">("url");
  const [url, setUrl] = useState("");
  const [content, setContent] = useState("");
  const [every, setEvery] = useState(0);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!open) return;
    setId("");
    setNote("");
    setKind("url");
    setUrl("");
    setContent("");
    setEvery(0);
    setError("");
  }, [open]);

  const filled = kind === "url" ? !!url.trim() : !!content.trim();
  const save = async () => {
    setSaving(true);
    setError("");
    try {
      const source = kind === "url" ? { url: url.trim() } : { content };
      const r = await api.addSub(id.trim(), source, note.trim(), kind === "url" ? every : 0);
      onDone(r.data.id, `已添加订阅 ${r.data.id}：${r.data.count} 个节点${skippedText(r.data.skipped)}。`);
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
      title="添加订阅"
      error={error}
      busy={saving}
      form
      onSubmit={() => void save()}
      description={SECRET_HINT}
      className="mid"
      footer={
        <>
          <Button variant="outline" onClick={onClose}>取消</Button>
          <Button type="submit" disabled={saving || !filled || !id.trim()}>{saving ? "添加中…" : "添加"}</Button>
        </>
      }
    >
      <div className="flex flex-col gap-4">
        <FormGrid>
          <Field label="名称" hint={ID_HINT} error={ERRORS.id} required>
            <NameInput aria-label="订阅名称" value={id} placeholder="例如 air" onChange={(e) => setId(e.target.value)} />
          </Field>
          <Field label="备注">
            <Input aria-label="订阅备注" value={note} maxLength={NOTE_MAX} placeholder={NOTE_PLACEHOLDER} onChange={(e) => setNote(e.target.value)} />
          </Field>
        </FormGrid>
        <SourceFields kind={kind} setKind={setKind} url={url} setUrl={setUrl} content={content} setContent={setContent} />
        {kind === "url" && <EveryField value={every} onChange={setEvery} />}
      </div>
    </Dialog>
  );
}

/** 右侧的编辑面板：订阅的状态，配置（备注、启用、来源、自动刷新，一并保存），以及运维操作。 */
function SubEditPanel({ sub, busy, a, onClose, onSaved }: { sub: Sub | null; busy?: string; a: SubActions | null; onClose: () => void; onSaved: (text: string, notice: Notice | null) => void }) {
  const [note, setNote] = useState("");
  const [enabled, setEnabled] = useState(true);
  const [kind, setKind] = useState<"url" | "content">("url");
  const [url, setUrl] = useState("");
  const [content, setContent] = useState("");
  const [every, setEvery] = useState(0);
  // 打开时读到的来源：保存时据此判断来源是否修改过，未修改时不重新获取。
  const [orig, setOrig] = useState<{ url: string; content: string } | null>(null);
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  // 只在打开（或换成另一个订阅）时填入；同一订阅的现状刷新不覆盖正在编辑的内容。
  const key = sub?.id ?? "";
  useEffect(() => {
    if (!sub) return;
    setNote(sub.note ?? "");
    setEnabled(!sub.off);
    setKind(sub.local ? "content" : "url");
    setEvery(sub.every_min ?? 0);
    setUrl("");
    setContent("");
    setOrig(null);
    setError("");
    let live = true;
    setLoading(true);
    api
      .subSource(sub.id)
      .then((s) => {
        if (!live) return;
        setUrl(s.url);
        setContent(s.content);
        setOrig(s);
      })
      .catch((e) => live && setError(`读取现有来源失败：${errorText(e)}`))
      .finally(() => live && setLoading(false));
    return () => {
      live = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key]);

  const filled = kind === "url" ? !!url.trim() : !!content.trim();
  // 依次保存修改过的项：备注、来源（修改后立即按新来源获取节点）、自动刷新、启用。
  const save = async () => {
    if (!sub) return;
    setSaving(true);
    setError("");
    try {
      let text = "";
      let notice: Notice | null = null;
      if (note.trim() !== (sub.note ?? "")) await api.setNote("subs", sub.id, note.trim());
      const changed = !orig || (kind === "url" ? !!sub.local || url.trim() !== orig.url : !sub.local || content !== orig.content);
      if (changed) {
        const r = await api.setSubSource(sub.id, kind === "url" ? { url: url.trim() } : { content });
        text = refreshText(sub.id, r.data);
        notice = refreshNotice(sub.id, r.data);
      }
      const want = kind === "url" ? every : 0;
      if (want !== (sub.every_min ?? 0)) await api.setSubEvery(sub.id, want);
      if (enabled === !!sub.off) await api.setSubEnabled(sub.id, enabled);
      onSaved(text || `已保存订阅 ${sub.id} 的配置`, notice);
    } catch (e) {
      setError(errorText(e));
    } finally {
      setSaving(false);
    }
  };

  const checked = sub && !sub.local ? (sub.checked_at ?? sub.fetched_at) : undefined;
  return (
    <Dialog
      open={!!sub}
      onClose={onClose}
      title={sub ? `订阅 ${sub.id}` : ""}
      className="drawer"
      error={error}
      busy={saving}
      form
      onSubmit={() => void save()}
      description={`修改后点击“保存配置”。${SECRET_HINT}`}
      footer={
        <>
          <Button variant="outline" onClick={onClose}>取消</Button>
          <Button type="submit" disabled={saving || loading || !filled}>{saving ? "保存中…" : "保存配置"}</Button>
        </>
      }
    >
      {sub && a && (
        <div className="platform-drawer-layout !mt-0">
          <section className="platform-drawer-section">
            <div className="platform-drawer-section-head">
              <h4>订阅状态</h4>
            </div>
            <div className="stats-grid !mt-0">
              <div><span>状态</span><p><SubStatus s={sub} /></p></div>
              <div><span>可用 / 全部</span><p className="mono">{sub.tested_at ? sub.usable : "—"} / {sub.count}</p></div>
              <div><span>添加时间</span><p>{sub.created_at ? clockTime(sub.created_at) : "—"}</p></div>
              <div><span>上次检查</span><p>{checked ? `${clockTime(checked)}（${relativeTime(checked)}）` : "—"}</p></div>
              <div><span>上次更新</span><p>{clockTime(sub.fetched_at)}（{relativeTime(sub.fetched_at)}）</p></div>
              <div><span>上次测试</span><p>{sub.tested_at ? `${clockTime(sub.tested_at)}（${relativeTime(sub.tested_at)}）` : "未测试"}</p></div>
            </div>
            {!sub.local && (sub.last_error ? <div className="callout callout-error">最近一次刷新失败：{sub.last_error}</div> : <p className="field-hint !mt-0">最近一次刷新成功。</p>)}
          </section>

          <section className="platform-drawer-section">
            <div className="platform-drawer-section-head">
              <h4>订阅配置</h4>
            </div>
            <div className="flex flex-col gap-4">
              <Field label="备注">
                <Input aria-label="订阅备注" value={note} maxLength={NOTE_MAX} placeholder={NOTE_PLACEHOLDER} onChange={(e) => setNote(e.target.value)} />
              </Field>
              <SwitchItem label="启用" hint={STOPPED_HINT} checked={enabled} onChange={setEnabled} />
              <SourceFields kind={kind} setKind={setKind} url={url} setUrl={setUrl} content={content} setContent={setContent} loading={loading} current={sub} />
              {kind === "url" && <EveryField value={every} onChange={setEvery} />}
            </div>
          </section>

          <section className="platform-drawer-section platform-ops-section">
            <div className="platform-drawer-section-head">
              <h4>运维操作</h4>
            </div>
            <div className="platform-ops-list">
              <OpItem title={sub.local ? "重新解析" : "立即刷新"} hint={sub.local ? "按保存的内容重新解析节点。" : "从订阅地址获取最新的节点。"}>
                <Button variant="outline" disabled={!!busy} onClick={a.reload}>{busy ?? (sub.local ? "重新解析" : "立即刷新")}</Button>
              </OpItem>
              <OpItem title="删除订阅" hint="已从该订阅添加的节点不受影响，但不再随订阅更新。">
                <Button variant="destructive" disabled={!!busy} onClick={a.remove}>删除…</Button>
              </OpItem>
            </div>
          </section>
        </div>
      )}
    </Dialog>
  );
}

/** 右侧面板中的一项操作：标题、说明与按钮。节点池的详情面板也用它。 */
export function OpItem({ title, hint, children }: { title: string; hint: string; children: React.ReactNode }) {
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
