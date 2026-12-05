// 节点池：全部订阅中的节点（不含提示项）与最近一次的测试结果，在一张表中按订阅、地区、协议、出口 IP 与状态筛选；
// 点开一个节点查看详情，可单独测试延迟或速度、评估出口，并添加为节点。筛选后可一次测试其中延迟最低的几个节点的速度。
// 版面取自 Resin（MIT）webui 的节点池页（筛选卡片、数据表、右侧的节点详情），内容是本项目的。
import { Download, Eraser, Gauge, Loader2, Plus, RefreshCw, Rss, ShieldCheck } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { useActions } from "@/components/Actions";
import { Flag, regionName } from "@/components/Flag";
import { Menu, type MenuEntry } from "@/components/Menu";
import { ErrorBox, Page, PageHeader, Tag } from "@/components/PageHeader";
import { Button } from "@/components/ui/button";
import { Badge, Card } from "@/components/ui/card";
import { Dialog } from "@/components/ui/dialog";
import { Input, Select } from "@/components/ui/input";
import { useErrorToast, useToast } from "@/components/ui/toast";
import { api, errorText, type Delay, type ExitEvaluation, type Pool, type State } from "@/lib/api";
import { clockTime, plainName, relativeTime } from "@/lib/utils";
import { DELAY_HINT, ExitDialog, ExitIPCell, OpItem, RegionCell, RegisterDialog, SPEED_LIMIT, SPEED_MAX_MB, SPEED_MAX_NODES, delayKey, delayLabel, latestExit, regionOf, speedLabel, tally } from "@/pages/SubsPage";

interface Props {
  state: State | null;
  loadError: string | null;
  refresh: () => Promise<void>;
  /** 打开订阅的详情页。 */
  goSub: (id: string) => void;
}

type Status = "ok" | "dead" | "untested";
const STATUS: Record<Status, { text: string; variant: "success" | "danger" | "muted" }> = {
  ok: { text: "可用", variant: "success" },
  dead: { text: "不可用", variant: "danger" },
  untested: { text: "未测试", variant: "muted" },
};

function statusOf(d: Delay): Status {
  return d.delay_ms > 0 ? "ok" : d.delay_ms < 0 ? "dead" : "untested";
}

/** 定期测试可选的间隔（分钟），0 表示关闭。系统页使用同一组选项。 */
export const SUB_TEST_EVERY: [number, string][] = [[0, "关闭"], [60, "每小时"], [180, "每 3 小时"], [360, "每 6 小时"], [720, "每 12 小时"], [1440, "每天"]];

/** 定期测试的间隔选项；当前值（例如经命令行设置的）不在其中时补上。 */
export function subTestOptions(current: number): [number, string][] {
  if (SUB_TEST_EVERY.some(([m]) => m === current)) return SUB_TEST_EVERY;
  const text = current % 1440 === 0 ? `每 ${current / 1440} 天` : current % 60 === 0 ? `每 ${current / 60} 小时` : `每 ${current} 分钟`;
  return [...SUB_TEST_EVERY, [current, text]];
}

/** 定期测试的说明，与命令行 sub auto-test 的输出一致。 */
export const SUB_TEST_HINT = "按此间隔测试各订阅全部节点的延迟，出口 IP 每个节点每天至多取一次；仅在 cc-cluster web 或 cc-cluster watch 运行期间执行。";

type Sort = "sub" | "delay" | "speed" | "fails" | "name";

/** 按速度排序的键：测得的速度从快到慢，其次是测速地址无法访问的，未测速的在最后。 */
function speedKey(d: Delay): number {
  if (d.speed?.bps) return -d.speed.bps;
  return d.speed ? 1 : 2;
}

interface Filters {
  q: string;
  sub: string;
  region: string;
  type: string;
  ip: string;
  status: "" | Status;
}

const NO_FILTERS: Filters = { q: "", sub: "", region: "", type: "", ip: "", status: "" };

/** 表格最多先列出的行数，其余点“显示全部”。 */
const LIMIT = 150;

/** 节点在池中的标识：所在的订阅加名称。 */
const keyOf = (d: Delay) => `${d.sub}\n${d.name}`;

/** 进行中的测试：key 是单个节点；批量测速时 keys 是尚未测完的节点。 */
type Testing = { key: string; kind: "delay" | "speed" | "exit" | "batch"; keys?: string[] };

export function PoolPage({ state, loadError, refresh, goSub }: Props) {
  const [pool, setPool] = useState<Pool | null>(null);
  const [loading, setLoading] = useState(false);
  const [reloads, setReloads] = useState(0);
  const [error, setError] = useState("");
  // 列表加载不出来时原因留在页面上；之后的测试与刷新失败以提示条显示。
  useErrorToast(pool ? error : "");
  const toast = useToast();
  const { confirm } = useActions();
  const [f, setF] = useState<Filters>(NO_FILTERS);
  const [sort, setSort] = useState<Sort>("sub");
  const [showAll, setShowAll] = useState(false);
  const [testing, setTesting] = useState<Testing | null>(null);
  // 打开着详情的节点（keyOf）、要添加为节点的节点、打开着的出口评估（ev 为 undefined 时正在读取或评估）。
  const [open, setOpen] = useState<string | null>(null);
  const [picked, setPicked] = useState<Delay | null>(null);
  const [exitOf, setExitOf] = useState<{ sub: string; name: string; ev?: ExitEvaluation | null; error?: string } | null>(null);

  // 订阅刷新、测试（含定期测试）或添加的节点有变化时重读；较早发出的请求后到时丢弃其结果。
  const version = state ? `${state.subs.map((s) => `${s.id} ${s.fetched_at} ${s.tested_at ?? ""}`).join("\n")}#${state.nodes.length}` : "";
  useEffect(() => {
    let stale = false;
    setLoading(true);
    api
      .pool()
      .then(
        (p) => {
          if (stale) return;
          setPool(p);
          setError("");
        },
        (e) => !stale && setError(errorText(e)),
      )
      .finally(() => !stale && setLoading(false));
    return () => {
      stale = true;
    };
  }, [version, reloads]);
  const reload = () => setReloads((n) => n + 1);

  const run = async (d: Delay, kind: Testing["kind"], call: () => Promise<unknown>) => {
    setTesting({ key: keyOf(d), kind });
    setError("");
    try {
      await call();
      reload();
      void refresh();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setTesting(null);
    }
  };
  const testDelay = (d: Delay) => run(d, "delay", () => api.testSub(d.sub!, "", [d.name]));
  const testSpeed = (d: Delay) => run(d, "speed", () => api.speedSub(d.sub!, "", { names: [d.name] }));

  // 出口预评估：对话框先打开（显示进度），结果回来后显示在其中。
  const same = (x: { sub: string; name: string } | null, sub: string, name: string) => x?.sub === sub && x.name === name;
  const evaluate = async (sub: string, name: string) => {
    setTesting({ key: `${sub}\n${name}`, kind: "exit" });
    setExitOf((cur) => ({ sub, name, ev: same(cur, sub, name) ? cur!.ev : undefined }));
    try {
      const r = await api.evaluateSubExit(sub, name);
      setExitOf((cur) => (same(cur, sub, name) ? { sub, name, ev: r.data } : cur));
      reload();
    } catch (e) {
      setExitOf((cur) => (same(cur, sub, name) ? { ...cur!, ev: cur!.ev ?? null, error: errorText(e) } : cur));
    } finally {
      setTesting(null);
    }
  };
  const showExit = async (sub: string, name: string) => {
    setExitOf({ sub, name });
    try {
      const ev = await api.subExit(sub, name);
      setExitOf((cur) => (same(cur, sub, name) ? { sub, name, ev } : cur));
    } catch (e) {
      setExitOf((cur) => (same(cur, sub, name) ? { sub, name, ev: null, error: errorText(e) } : cur));
    }
  };
  const exitAction = (d: Delay) => (d.exit ? () => void showExit(d.sub!, d.name) : () => void evaluate(d.sub!, d.name));

  const setEvery = async (minutes: number) => {
    setError("");
    try {
      await api.setSubTestEvery(minutes);
      reload();
      void refresh();
    } catch (e) {
      setError(errorText(e));
    }
  };

  const nodes = useMemo(() => pool?.nodes ?? [], [pool]);
  const subs = useMemo(() => tally(nodes.map((d) => d.sub ?? "")).sort((a, b) => a[0].localeCompare(b[0])), [nodes]);
  const regions = useMemo(() => tally(nodes.map((d) => regionOf(d))), [nodes]);
  const types = useMemo(() => tally(nodes.map((d) => d.type)), [nodes]);
  const statuses = useMemo(() => new Map(tally(nodes.map((d) => statusOf(d)))), [nodes]);
  const shown = useMemo(() => {
    const q = f.q.trim().toLowerCase();
    const ip = f.ip.trim().toLowerCase();
    const list = nodes.filter(
      (d) =>
        (!f.sub || d.sub === f.sub) &&
        (!f.region || (f.region === "?" ? !regionOf(d) : regionOf(d) === f.region)) &&
        (!f.type || d.type === f.type) &&
        (!f.status || statusOf(d) === f.status) &&
        (!ip || (latestExit(d)?.ip ?? "").toLowerCase().includes(ip)) &&
        (!q || d.name.toLowerCase().includes(q) || d.server.toLowerCase().includes(q) || (d.nodes ?? []).some((n) => n.includes(q))),
    );
    if (sort === "delay") list.sort((x, y) => delayKey(x) - delayKey(y));
    if (sort === "speed") list.sort((x, y) => speedKey(x) - speedKey(y));
    if (sort === "fails") list.sort((x, y) => (y.fails ?? 0) - (x.fails ?? 0));
    if (sort === "name") list.sort((x, y) => x.name.localeCompare(y.name, "zh-CN"));
    return list;
  }, [nodes, f, sort]);
  const usable = shown.filter((d) => d.delay_ms > 0);
  const ips = new Set(usable.map((d) => latestExit(d)?.ip).filter(Boolean)).size;

  // 批量测速：筛选结果中可用的节点按延迟取最低的至多 SPEED_MAX_NODES 个，确认后按订阅分组依次测试。
  const batch = [...usable].sort((x, y) => x.delay_ms - y.delay_ms).slice(0, SPEED_MAX_NODES);
  const testBatch = () => {
    const list = batch;
    confirm({
      title: `测试 ${list.length} 个节点的速度？`,
      text: `测试当前筛选结果中延迟最低的 ${list.length} 个可用节点。${SPEED_LIMIT}，共计最多下载 ${list.length * SPEED_MAX_MB} MB，消耗订阅的流量。`,
      action: "测试速度",
      tone: "default",
      onConfirm: () => void runBatch(list),
    });
  };
  const runBatch = async (list: Delay[]) => {
    const bySub = new Map<string, string[]>();
    for (const d of list) bySub.set(d.sub!, [...(bySub.get(d.sub!) ?? []), d.name]);
    let left = list.map(keyOf);
    setTesting({ key: "", kind: "batch", keys: left });
    setError("");
    const failed: string[] = [];
    for (const [sub, names] of bySub) {
      try {
        await api.speedSub(sub, "", { names });
      } catch (e) {
        failed.push(`订阅 ${sub}：${errorText(e)}`);
      }
      // 每测完一个订阅的节点就重读，结果逐步显示出来。
      left = left.filter((k) => !names.some((n) => k === `${sub}\n${n}`));
      setTesting({ key: "", kind: "batch", keys: left });
      reload();
    }
    setTesting(null);
    void refresh();
    if (failed.length) setError(`部分节点测速失败。${failed.join("；")}`);
    else toast(`已测试 ${list.length} 个节点的速度`);
  };
  const visible = showAll ? shown : shown.slice(0, LIMIT);
  const detail = open ? (nodes.find((d) => keyOf(d) === open) ?? null) : null;
  const filtered = JSON.stringify(f) !== JSON.stringify(NO_FILTERS);
  const every = pool?.every_min ?? state?.sub_test_every_min ?? 60;

  const menu = (d: Delay): MenuEntry[] => [
    { label: "测试速度", icon: Download, onSelect: () => void testSpeed(d) },
    { label: d.exit ? "查看出口评估…" : "评估出口…", icon: ShieldCheck, onSelect: exitAction(d) },
    { label: "添加为节点…", icon: Plus, onSelect: () => setPicked(d) },
    { label: "查看所在订阅", icon: Rss, onSelect: () => goSub(d.sub!) },
  ];

  return (
    <Page className="platform-page">
      <PageHeader title="节点池" subtitle="全部订阅中的节点与最近一次的测试结果。点击节点查看详情。" />
      {loadError && <ErrorBox text={loadError} />}
      {error && !pool && <ErrorBox text={error} />}

      <Card className="filter-card platform-list-card platform-directory-card flex flex-col gap-3">
        <div className="list-card-header !items-start flex-wrap">
          <div className="min-w-0">
            <h3>节点列表</h3>
            <p>{pool ? `共 ${shown.length} 个节点，${usable.length} 个可用${usable.length ? `，可用节点共有 ${ips} 个出口 IP` : ""}。` : "加载中…"}</p>
          </div>
          <label className="flex shrink-0 items-center gap-2 text-[13px] text-muted" title={SUB_TEST_HINT}>
            定期测试
            <Select aria-label="定期测试" className="field-sm !w-auto" value={every} disabled={!pool} onChange={(e) => void setEvery(Number(e.target.value))}>
              {subTestOptions(every).map(([m, label]) => <option key={m} value={m}>{label}</option>)}
            </Select>
          </label>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Input aria-label="搜索节点" placeholder="搜索名称或服务器" title="按节点名称、服务器或已添加的节点名搜索" value={f.q} onChange={(e) => setF({ ...f, q: e.target.value })} className="!w-auto min-w-[180px] max-w-[260px] flex-1" />
          <Select aria-label="订阅" value={f.sub} onChange={(e) => setF({ ...f, sub: e.target.value })} className="!w-auto">
            <option value="">全部订阅</option>
            {subs.map(([id, n]) => <option key={id} value={id}>{id}（{n}）</option>)}
          </Select>
          <Select aria-label="地区" value={f.region} onChange={(e) => setF({ ...f, region: e.target.value })} className="!w-auto">
            <option value="">全部地区</option>
            {regions.filter(([code]) => code).map(([code, n]) => <option key={code} value={code}>{regionName(code)}（{n}）</option>)}
            {regions.some(([code]) => !code) && <option value="?">未识别地区（{regions.find(([code]) => !code)![1]}）</option>}
          </Select>
          {types.length > 1 && (
            <Select aria-label="协议" value={f.type} onChange={(e) => setF({ ...f, type: e.target.value })} className="!w-auto">
              <option value="">全部协议</option>
              {types.map(([t, n]) => <option key={t} value={t}>{t}（{n}）</option>)}
            </Select>
          )}
          <Input aria-label="出口 IP" placeholder="出口 IP" value={f.ip} onChange={(e) => setF({ ...f, ip: e.target.value })} className="mono !w-[150px]" />
          <Select aria-label="状态" value={f.status} onChange={(e) => setF({ ...f, status: e.target.value as Filters["status"] })} className="!w-auto">
            <option value="">全部状态</option>
            {(Object.keys(STATUS) as Status[]).map((s) => <option key={s} value={s}>{STATUS[s].text}（{statuses.get(s) ?? 0}）</option>)}
          </Select>
          <Select aria-label="排序" value={sort} onChange={(e) => setSort(e.target.value as Sort)} className="!w-auto">
            <option value="sub">按订阅</option>
            <option value="delay">按延迟</option>
            <option value="speed">按速度</option>
            <option value="fails">按连续失败</option>
            <option value="name">按名称</option>
          </Select>
          <span className="ml-auto flex gap-2">
            <Button
              variant="outline"
              size="sm"
              onClick={testBatch}
              disabled={!!testing || !batch.length}
              title={batch.length ? `测试当前筛选结果中延迟最低的 ${batch.length} 个可用节点的速度；${SPEED_LIMIT}` : "当前筛选结果中没有可用的节点；请先测试延迟"}
            >
              {testing?.kind === "batch" ? <Loader2 className="spin" /> : <Download />}
              {testing?.kind === "batch" ? "测速中…" : "测试速度"}
            </Button>
            <Button variant="outline" size="sm" onClick={reload} disabled={loading}><RefreshCw className={loading ? "spin" : undefined} />刷新</Button>
            <Button variant="outline" size="sm" onClick={() => setF(NO_FILTERS)} disabled={!filtered}><Eraser />重置</Button>
          </span>
        </div>
      </Card>

      <Card className="platform-cards-container flex flex-col gap-3">
        {pool && !nodes.length && <div className="empty-box plain"><p>暂无订阅节点。请先在“订阅管理”中添加订阅。</p></div>}
        {pool && !!nodes.length && !shown.length && <div className="empty-box plain"><p>没有符合条件的节点。</p></div>}
        {!!visible.length && (
          <div className="data-table-wrap !mt-0 !max-h-none">
            <table className="data-table compact !min-w-[1060px]">
              <thead>
                <tr>
                  <th>节点</th>
                  <th>地区</th>
                  <th>出口 IP</th>
                  <th className="right" title={DELAY_HINT}>延迟</th>
                  <th className="right">速度</th>
                  <th>上次测试</th>
                  <th className="right">连续失败</th>
                  <th>状态</th>
                  <th className="right">操作</th>
                </tr>
              </thead>
              <tbody>
                {visible.map((d) => {
                  const k = keyOf(d);
                  return (
                    // 整行可点击打开详情；节点名称是按钮，供键盘操作。点击行内的按钮不打开详情。
                    <tr key={k} className="clickable-row" onClick={(e) => !(e.target as HTMLElement).closest("button, a, [role=menu]") && setOpen(k)}>
                      <td>
                        <button type="button" className="cell-main block max-w-[320px] truncate text-left" title={d.name} onClick={() => setOpen(k)}>
                          {d.region ? plainName(d.name) : d.name}
                        </button>
                        <span className="cell-sub flex flex-wrap items-center gap-1">
                          订阅 {d.sub}
                          {d.nodes?.map((n) => <Tag key={n} tone="env" title={`已添加为节点 ${n}`}>{n}</Tag>)}
                        </span>
                      </td>
                      <td><RegionCell d={d} /></td>
                      <ExitIPCell d={d} />
                      <td className="right mono whitespace-nowrap">{delayLabel(d)}</td>
                      <td className="right whitespace-nowrap">{speedLabel(d)}</td>
                      <td className="whitespace-nowrap text-muted" title={d.tested_at ? clockTime(d.tested_at) : undefined}>{d.tested_at ? relativeTime(d.tested_at) : "—"}</td>
                      <td className="right mono">{d.fails ? <span className="text-danger">{d.fails}</span> : <span className="text-faint">0</span>}</td>
                      <td><StatusBadge d={d} /></td>
                      <td className="right">
                        <span className="inline-flex items-center gap-1.5">
                          {(testing?.key === k || testing?.keys?.includes(k)) && <Loader2 className="spin size-4 text-muted" aria-label={testing.kind === "exit" ? "评估中…" : "测试中…"} />}
                          <Button variant="outline" size="sm" disabled={!!testing} title="测试延迟，并取得出口 IP" onClick={() => void testDelay(d)}>
                            <Gauge />测试
                          </Button>
                          <Menu disabled={!!testing} items={menu(d)} />
                        </span>
                      </td>
                    </tr>
                  );
                })}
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

      <Dialog open={!!detail} onClose={() => setOpen(null)} title={detail?.name ?? ""} className="drawer" description={detail && `订阅 ${detail.sub} · ${detail.type} · 服务器 ${detail.server}`}>
        {detail && (
          <NodeDetail
            d={detail}
            testing={testing?.key === keyOf(detail) ? testing.kind : testing ? "other" : null}
            onTestDelay={() => void testDelay(detail)}
            onTestSpeed={() => void testSpeed(detail)}
            onExit={exitAction(detail)}
            onAdd={() => setPicked(detail)}
            onOpenSub={() => goSub(detail.sub!)}
          />
        )}
      </Dialog>
      <RegisterDialog sub={picked?.sub ?? ""} node={picked} onClose={() => setPicked(null)} onDone={async () => { reload(); await refresh(); }} />
      <ExitDialog open={exitOf} busy={testing?.kind === "exit" && !!exitOf && testing.key === `${exitOf.sub}\n${exitOf.name}`} onEvaluate={() => exitOf && void evaluate(exitOf.sub, exitOf.name)} onClose={() => setExitOf(null)} />
    </Page>
  );
}

function StatusBadge({ d }: { d: Delay }) {
  const s = STATUS[statusOf(d)];
  const why = d.delay_ms < 0 && d.delay_error ? `最近一次不可用的原因：${d.delay_error}` : undefined;
  return <Badge variant={s.variant} title={why}>{s.text}</Badge>;
}

/** 右侧的节点详情：状态、已添加为的节点与操作。 */
function NodeDetail({ d, testing, onTestDelay, onTestSpeed, onExit, onAdd, onOpenSub }: {
  d: Delay;
  /** 该节点正在进行的测试；other 表示正在测试别的节点。 */
  testing: Testing["kind"] | "other" | null;
  onTestDelay: () => void;
  onTestSpeed: () => void;
  onExit: () => void;
  onAdd: () => void;
  onOpenSub: () => void;
}) {
  const x = latestExit(d);
  return (
    <div className="platform-drawer-layout !mt-0">
      <section className="platform-drawer-section">
        <div className="platform-drawer-section-head">
          <h4>节点状态</h4>
          <p>最近一次测试的结果；手动测试与定期测试都会更新。</p>
        </div>
        <div className="stats-grid !mt-0">
          <div><span>状态</span><p><StatusBadge d={d} /></p></div>
          <div><span>延迟</span><p className="mono">{delayLabel(d)}</p></div>
          <div><span>速度</span><p>{speedLabel(d)}</p></div>
          <div><span>上次测试</span><p>{d.tested_at ? `${clockTime(d.tested_at)}（${relativeTime(d.tested_at)}）` : "未测试"}</p></div>
          <div><span>连续失败</span><p>{d.fails ?? 0} 次</p></div>
          <div>
            <span>出口 IP</span>
            <p className="mono flex items-center gap-1.5">{x?.country && <Flag code={x.country} />}{x?.ip ?? "—"}</p>
          </div>
        </div>
        {d.delay_ms < 0 && d.delay_error && <div className="callout callout-error">最近一次不可用的原因：{d.delay_error}</div>}
      </section>

      <section className="platform-drawer-section">
        <div className="platform-drawer-section-head">
          <h4>所在订阅</h4>
        </div>
        <div className="flex flex-wrap items-center justify-between gap-2 text-[13px]">
          <span>
            订阅 <span className="font-semibold">{d.sub}</span>
            {x?.country ? `，出口在${regionName(x.country)}` : d.region ? `，按名称识别为${regionName(d.region)}` : ""}
            {d.nodes?.length ? `，已添加为节点 ${d.nodes.join("、")}` : "，尚未添加为节点"}
          </span>
          <Button variant="outline" size="sm" onClick={onOpenSub}><Rss />查看所在订阅</Button>
        </div>
      </section>

      <section className="platform-drawer-section platform-ops-section">
        <div className="platform-drawer-section-head">
          <h4>操作</h4>
        </div>
        <div className="platform-ops-list">
          <OpItem title="测试延迟" hint="测试该节点的延迟，并取得出口 IP。">
            <Button variant="outline" disabled={!!testing} onClick={onTestDelay}>{testing === "delay" ? "测试中…" : "测试延迟"}</Button>
          </OpItem>
          <OpItem title="测试速度" hint={`先测试延迟，再下载测速文件；${SPEED_LIMIT}。`}>
            <Button variant="outline" disabled={!!testing} onClick={onTestSpeed}>{testing === "speed" ? "测试中…" : "测试速度"}</Button>
          </OpItem>
          <OpItem title="评估出口" hint="探测出口 IP 与时区，并查询第三方评估。">
            <Button variant="outline" disabled={!!testing} onClick={onExit}>{testing === "exit" ? "评估中…" : d.exit ? "查看出口评估" : "评估出口"}</Button>
          </OpItem>
          <OpItem title="添加为节点" hint="添加为中转或落地，随订阅更新。">
            <Button variant="outline" onClick={onAdd}>添加…</Button>
          </OpItem>
        </div>
      </section>
    </div>
  );
}
