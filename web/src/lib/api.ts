// 经 HTTP 调用 cc-cluster 的 Go 接口（internal/web）。

const TOKEN_KEY = "cc-cluster-token";

/**
 * 访问令牌来自地址里 # 之后的部分：读出来记在这个浏览器里，再把它从地址栏去掉。
 * 令牌是固定的，记住之后直接打开地址就能进，不用每次都带着它。
 */
function readToken(): string {
  const m = /(?:^#|&)token=([0-9a-f]+)/.exec(window.location.hash);
  if (m) {
    try {
      localStorage.setItem(TOKEN_KEY, m[1]);
    } catch {
      /* 存不了就只在这次加载里用 */
    }
    history.replaceState(null, "", window.location.pathname + window.location.search);
    return m[1];
  }
  try {
    return localStorage.getItem(TOKEN_KEY) ?? "";
  } catch {
    return "";
  }
}

const token = readToken();

/** 接口报错：message 是给用户看的说明，log 是出错之前的进度，status 是 HTTP 状态码（连不上时为 0）。 */
export class ApiError extends Error {
  log: string[];
  status: number;
  constructor(message: string, log: string[] = [], status = 0) {
    super(message);
    this.log = log;
    this.status = status;
  }
}

/** 这个错误是不是“没有令牌或令牌不对”。 */
export const isUnauthorized = (e: unknown) => e instanceof ApiError && e.status === 401;

export interface Result<T> {
  data: T;
  log: string[];
}

async function request<T>(method: string, path: string, body?: unknown): Promise<Result<T>> {
  let resp: Response;
  try {
    resp = await fetch(`./api/${path}`, {
      method,
      headers: { "X-CC-Token": token, ...(body === undefined ? {} : { "Content-Type": "application/json" }) },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new ApiError("无法连接 cc-cluster。网页界面可能已停止，请在终端执行 cc-cluster web 重新启动。");
  }
  let payload: { data?: T; error?: string; log?: string[] };
  try {
    payload = await resp.json();
  } catch {
    throw new ApiError(`无法解析服务端的响应（HTTP ${resp.status}）`, [], resp.status);
  }
  if (!resp.ok || payload.error) throw new ApiError(payload.error ?? `HTTP ${resp.status}`, payload.log ?? [], resp.status);
  return { data: payload.data as T, log: payload.log ?? [] };
}

const get = async <T>(path: string) => (await request<T>("GET", path)).data;
const post = <T = null>(path: string, body: unknown = {}) => request<T>("POST", path, body);
const del = (path: string) => request<null>("DELETE", path);
const id = encodeURIComponent;

/** 上传的单个文件的大小上限（MB），与服务端的 MaxUploadBytes 一致。 */
export const UPLOAD_MAX_MB = 100;

/**
 * 把文件上传到槽位 HOME 下的 uploads 目录，返回它在槽内的路径（重名时服务端在名称后加序号）。
 * 用 XMLHttpRequest 而不是 fetch：需要上传进度。onProgress 收到已发送的比例（0～1）；signal 取消上传。
 */
function uploadFile(slot: string, file: Blob, name: string, opts: { onProgress?: (p: number) => void; signal?: AbortSignal } = {}): Promise<string> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open("POST", `./api/slots/${id(slot)}/upload?name=${id(name)}`);
    xhr.setRequestHeader("X-CC-Token", token);
    xhr.setRequestHeader("Content-Type", "application/octet-stream");
    xhr.upload.onprogress = (e) => e.lengthComputable && opts.onProgress?.(e.loaded / e.total);
    xhr.onload = () => {
      let payload: { data?: { path: string }; error?: string; log?: string[] };
      try {
        payload = JSON.parse(xhr.responseText);
      } catch {
        reject(new ApiError(`无法解析服务端的响应（HTTP ${xhr.status}）`, [], xhr.status));
        return;
      }
      if (xhr.status >= 200 && xhr.status < 300 && payload.data?.path) resolve(payload.data.path);
      else reject(new ApiError(payload.error ?? `HTTP ${xhr.status}`, payload.log ?? [], xhr.status));
    };
    xhr.onerror = () => reject(new ApiError("无法连接 cc-cluster。网页界面可能已停止，请在终端执行 cc-cluster web 重新启动。"));
    xhr.onabort = () => reject(new DOMException("已取消上传", "AbortError"));
    if (opts.signal?.aborted) {
      reject(new DOMException("已取消上传", "AbortError"));
      return;
    }
    opts.signal?.addEventListener("abort", () => xhr.abort(), { once: true });
    xhr.send(file);
  });
}

export function errorText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

export interface Mount {
  source: string;
  target: string;
  read_only?: boolean;
}

export type SlotState = "hold" | "absent" | "stopped" | "offline" | "pending" | "ready" | "unknown";

/** 槽内自检一项的结果：通过、未通过、未验证（没能取得足以判断的证据）。 */
export type CheckStatus = "pass" | "fail" | "unverified";

export interface SlotCheck {
  at: string;
  /** 用时，秒。 */
  duration: number;
  items: { key: string; name: string; status: CheckStatus; detail: string }[];
}

export interface Slot {
  id: string;
  /** 备注：给人看的名字或说明，只用于显示。 */
  note?: string;
  gateway: string;
  landing: string;
  state: SlotState;
  hold_reason?: string;
  /** 此前已就绪、不是手动停止的，而现在未接线（宿主或 Docker 重启过）。 */
  restorable?: boolean;
  /** 持续检测最近一次的结果。 */
  watch?: { at: string; since: string; status: "ok" | "unreachable" | "changed"; expect?: string; exit_ip?: string; detail?: string };
  /** 等待确认的后台会话数（网页界面每 30 秒读取一次）。 */
  sessions_blocked?: number;
  /** 最近一次槽内自检的结果；重新接线后清除。 */
  check?: SlotCheck;
  exit_ip?: string;
  exit_where?: string;
  applied_at?: string;
  hostname: string;
  user: string;
  home: string;
  tz?: string;
  mounts: Mount[];
  memory_bytes?: number;
  cpus?: number;
  fake_dmi?: boolean;
  fake_proc?: boolean;
  /** 读写挂载的目录本身及其下一级目录中的 .git 以只读方式挂载。 */
  git_read_only?: boolean;
  tmux_bridge?: boolean;
  tmux_alive?: boolean;
  /** 宿主桥接的权限，仅在开启桥接时给出。 */
  tmux_mode?: TmuxMode;
  enter_command: string;
  /** 槽位的 HOME 中已安装 Claude Code。 */
  claude_installed?: boolean;
}

export interface Gateway {
  id: string;
  note?: string;
  transit?: string;
  /** 候选中转，按顺序；主用的不通时核心自动改用。 */
  transit_backups?: string[];
  /** 有候选时当前在用的中转；问不到时没有。 */
  active_transit?: string;
  egress_network: string;
  pool: string;
  container: string;
  core_ready: boolean;
  config_current: boolean;
  slots: string[];
}

/** 设置或去掉网关的中转之后的结果。 */
export interface TransitChange {
  /** 网关在运行，新配置已经生效。 */
  reloaded: boolean;
  /** 重新核对过的槽位。 */
  rechecked: string[];
  /** 未通过核对的槽位及原因。 */
  failed: Record<string, string> | null;
}

export type Role = "transit" | "landing";
export const roleText: Record<Role, string> = { transit: "中转", landing: "落地" };

/** 一项不利标记：by 是命中它的数据来源，of 是对这一项给出了判断的来源数。 */
export interface ExitFlag {
  name: string;
  by: string[];
  of: number;
}

/** 第三方对落地出口 IP 的评估，只用于展示。 */
export interface ExitReport {
  ip: string;
  checked_at: string;
  sources: string[];
  country?: string;
  country_code?: string;
  region?: string;
  city?: string;
  timezone?: string;
  asn?: number;
  as_org?: string;
  asn_kind?: string;
  company?: string;
  company_type?: string;
  usage_type?: string;
  user_type?: string;
  connection_type?: string;
  residential: boolean;
  mobile: boolean;
  abuser_score?: string;
  trust_score?: number;
  fraud_score?: number;
  static_ip_score?: number;
  user_count?: number;
  flags: ExitFlag[];
}

export interface NodeInfo {
  id: string;
  note?: string;
  /** 槽位专用的出口节点（<槽位>-exit）：订阅中的节点被选作该槽位的出口时登记，随槽位删除。 */
  direct?: boolean;
  role: Role;
  type: string;
  server: string;
  port: number;
  connect_ipv4?: string;
  connect_auto?: boolean;
  fake_ip?: boolean;
  expect_exit_ip?: string;
  tz?: string;
  tz_auto?: boolean;
  tz_fallback?: boolean;
  exit_report?: ExitReport;
  source?: { sub: string; name: string };
  used_by: string[];
  /** 国家或地区代码（两位大写）；region_from 是 exit（出口评估）或 name（从名称里认出来的）。 */
  region?: string;
  region_from?: "exit" | "name";
}

export interface Sub {
  id: string;
  note?: string;
  count: number;
  fetched_at: string;
  tested_at?: string;
  /** 经各落地测试全部节点延迟的时间，按落地节点 ID。 */
  via_tested_at?: Record<string, string>;
  usable: number;
  /** 本地订阅：内容是贴进来的，没有地址可拉取。 */
  local?: boolean;
  /** 远程订阅地址中的域名（不含路径与参数）。 */
  host?: string;
  /** 已停用：不自动刷新、不参加定期测试，节点不出现在节点池中。 */
  off?: boolean;
  /** 添加的时间；早于记录这一项的订阅没有。 */
  created_at?: string;
  format?: "clash" | "links";
  /** 分享链接里没能解析的行数。 */
  skipped?: number;
  /** 自动刷新的间隔（分钟）；没有或 0 表示只手动刷新。 */
  every_min?: number;
  /** 最近一次尝试取订阅的时间；last_error 是那次失败的原因。 */
  checked_at?: string;
  last_error?: string;
}

export type SubSource = { url: string } | { content: string };

/** 刷新或修改订阅之后的结果（字段名是 Go 一侧原样给出的）。 */
export interface RefreshResult {
  Total: number;
  Skipped: number;
  Updated: string[] | null;
  Renamed: string[] | null;
  Missing: string[] | null;
  /** 已更新的节点正在使用时的处理结果：撤线、重新应用网关、重新核对。 */
  notices: string[];
}

export interface State {
  version: string;
  data_dir: string;
  cluster: { name: string; gateway_image: string; worker_image: string };
  exit_report_auto: boolean;
  /** 槽位接线后在后台自动运行槽内自检。 */
  auto_check: boolean;
  /** 本网页服务在进行持续检测；为假（以 --watch 0 运行）时持续检测与自动自检都不进行。 */
  watch: boolean;
  /** watch 为假时，改为进行持续检测需依次执行的命令。 */
  watch_commands?: string[];
  /** 定期测试订阅节点的间隔（分钟），0 表示关闭。 */
  sub_test_every_min: number;
  docker_error?: string;
  landing_limit: number;
  gateways: Gateway[];
  slots: Slot[];
  nodes: NodeInfo[];
  subs: Sub[];
}

/** 一个发布的版本。只查到版本号时没有发布时间（年份是 1）和说明。 */
export interface Release {
  version: string;
  published_at: string;
  url: string;
  /** 发布页上写的更新说明（Markdown）。 */
  notes?: string;
}

/** worker 容器当前的资源占用，以及容器实际生效的上限。 */
export interface WorkerStats {
  /** 最近约 1 秒内平均占用的核数。 */
  cpu: number;
  /** CPU 上限（核），0 表示不限制。 */
  cpu_limit: number;
  host_cpus: number;
  /** 不含可回收的文件缓存。 */
  mem_used: number;
  /** 内存上限，0 表示不限制；mem_total 是不限制时可用的内存。 */
  mem_limit: number;
  mem_total: number;
  pids: number;
}

/** 开机自动运行（systemd 用户服务）的状态。网页不代为安装，只给出命令。 */
export interface ServiceInfo {
  /** 假表示不能使用 systemd 用户服务，原因见 reason。 */
  supported: boolean;
  reason?: string;
  /** 为该数据目录安装的服务名；未安装时为空。 */
  name?: string;
  enabled_text?: string;
  active_text?: string;
  /** 当前网页界面由该服务运行。 */
  current: boolean;
  /** "yes"、"no"；查不到时为空。 */
  linger?: string;
  /** 安装命令；不支持或已安装时为空。 */
  install?: string;
  /** 开启 linger 的命令；已开启或查不到时为空。 */
  linger_command?: string;
}

/** 版本检查的结果：由 cc-cluster 去问 GitHub，浏览器不直接访问外面。 */
export interface UpdateInfo {
  current: string;
  /** 假表示从源码构建的：没法与发布的版本比较。 */
  is_release: boolean;
  /** 假表示关掉了自动检查，只在点“检查更新”时查。 */
  auto_check: boolean;
  checked_at?: string;
  latest?: Release;
  newer: boolean;
  /** 要给使用者看的更新说明，新的在前。 */
  releases: Release[];
  /** 最近一次检查失败的原因。 */
  error?: string;
  /** 在终端里更新的命令。 */
  command: string;
  releases_url: string;
  /** 镜像的设置比本程序使用的镜像版本旧时：它们现在的版本、本程序使用的镜像版本，和更新镜像设置的命令。 */
  images_from?: string;
  images_to?: string;
  images_command?: string;
}

/** delay_ms：大于 0 是毫秒，0 是没测过，-1 是不通。接口按综合推荐排序。 */
export interface Delay {
  name: string;
  type: string;
  server: string;
  delay_ms: number;
  /** 最近一次测得的下载速度；bps 为 0（缺省）时 error 是测速地址无法访问的原因。 */
  speed?: LineSpeed;
  /** 综合推荐的估计耗时（毫秒）：4 × 延迟 + 1 MiB ÷ 速度。 */
  estimate_ms?: number;
  /** 综合推荐的第一名。 */
  recommended?: boolean;
  /** 节点自身最近一次出口预评估探测到的出口。 */
  exit?: ExitProbe;
  /** 最近一次测试延迟时经该节点取得的出口（IP 与国家）。 */
  last_exit?: ExitProbe;
  info?: boolean;
  /** 从名称里认出的国家或地区代码。 */
  region?: string;
  /** 配置与它相同的已登记节点。 */
  nodes?: string[];
  /** 节点自身最近一次测得延迟的时间、连续不可用的次数与最近一次不可用的原因（超时、连接失败）。 */
  tested_at?: string;
  fails?: number;
  delay_error?: string;
  /** 节点所在的订阅，只在节点池中给出。 */
  sub?: string;
}

/** 节点池：全部订阅中的节点（不含提示项），与定期测试的间隔（分钟，0 表示关闭）。 */
export interface Pool {
  nodes: Delay[];
  every_min: number;
}

export interface LineSpeed {
  /** 字节/秒。 */
  bps?: number;
  /** 所用的测速地址。 */
  url: string;
  error?: string;
  at: string;
}

/** 出口预评估探测到的出口。 */
export interface ExitProbe {
  ip: string;
  tz?: string;
  /** 国家或地区代码（两位大写）。 */
  country?: string;
  org?: string;
  /** 经过的中转节点；本机直连时为空。 */
  via?: string;
  /** 评估时复测得到的其他出口地址；不为空表示出口地址不固定。 */
  seen?: string[];
  at: string;
}

/** 一次出口预评估：探测到的出口，与第三方评估（未取到时为空，原因见 report_error）。 */
export interface ExitEvaluation {
  probe: ExitProbe;
  report?: ExitReport;
  report_error?: string;
}

export interface Check {
  name: string;
  ok: boolean;
  detail: string;
}

/** 可删除的旧版本镜像。size 含与其他镜像共享的层。 */
export interface OldImage {
  ref: string;
  size: number;
  created: string;
}

export interface OldImages {
  images: OldImage[];
  /** 当前设置不是本项目发布的版本、无法判断新旧时的说明。 */
  notes: string[];
}

/** 一个槽位此刻的流量：速率是最近两次采样之间的平均（字节每秒），up / down 是接线以来的累计字节。 */
export interface SlotLive {
  up_bps: number;
  down_bps: number;
  up: number;
  down: number;
  conns: number;
}

/** 各槽位此刻的流量。at 是最近一次采样的时间（还没采样过时是公元 1 年）；recording 表示这个进程在写历史。 */
export interface Traffic {
  at: string;
  recording: boolean;
  slots: Record<string, SlotLive>;
}

/** 槽内的一个 Claude Code 会话：后台会话可以附加，交互式会话是已打开的终端。 */
export interface ClaudeSession {
  /** 后台会话的短 ID（claude attach 用）。 */
  id?: string;
  name: string;
  background: boolean;
  /** 后台会话的状态：working、blocked、done、failed、stopped。 */
  state?: string;
  running: boolean;
  /** 停止或重建 worker 会中断它：正在执行或等待确认的后台会话，以及交互式会话。 */
  interrupt: boolean;
  /** 启动会话的目录（槽内路径）。 */
  cwd: string;
  started_at?: string;
  /** 后台会话启动时的要求（只在 all 时给出）。 */
  intent?: string;
  /** 后台会话最新的状态或结果，取自 Claude Code 的会话记录（只在 all 时给出）。 */
  detail?: string;
  updated_at?: string;
}

/** 一条当前的连接。看得到目标、流量和时长，看不到 HTTPS 的路径与内容。 */
export interface Conn {
  id: string;
  net: string;
  host: string;
  port: number;
  up: number;
  down: number;
  start: string;
  chain?: string;
}

/** 一档里的流量：up / down 是这一档里的字节，conns 是同时连接数的峰值。 */
export interface TrafficPoint {
  up: number;
  down: number;
  conns: number;
}

export interface HistoryPoint extends TrafficPoint {
  /** 这一档开始的时间。 */
  t: string;
  slots?: Record<string, TrafficPoint>;
}

export type WatchStatus = "ok" | "unreachable" | "changed";

/** 持续检测里状态没有变的一段。 */
export interface WatchSpan {
  from: string;
  to: string;
  status: WatchStatus;
  exit_ip?: string;
  checks: number;
}

export interface SubPoint {
  t: string;
  usable: number;
  total: number;
}

/** 一段时间里的趋势；step 是每一档的秒数。 */
export interface History {
  from: string;
  to: string;
  step: number;
  traffic: HistoryPoint[];
  totals: Record<string, TrafficPoint>;
  watch: Record<string, WatchSpan[]>;
  subs: Record<string, SubPoint[]>;
}

/** 一条已经结束的连接。 */
export interface ConnRecord {
  slot: string;
  start: string;
  end: string;
  net?: string;
  host: string;
  port?: number;
  up?: number;
  down?: number;
  chain?: string;
}

export interface HostStat {
  host: string;
  count: number;
  up: number;
  down: number;
  last: string;
}

/** 一个槽位的连接历史：最近结束的若干条（新的在前），和按流量排的目标。 */
export interface ConnLog {
  from: string;
  to: string;
  total: number;
  records: ConnRecord[];
  hosts: HostStat[];
}

export interface Op {
  time: string;
  op: string;
  target?: string;
  ok: boolean;
  error?: string;
  detail?: string;
}

export interface NodeInput {
  id: string;
  note?: string;
  role: Role;
  tz?: string;
  expect_exit_ip?: string;
  sub?: string;
  name?: string;
  /** 一条分享链接。 */
  link?: string;
  /** Mihomo 代理片段（JSON 或 YAML）。 */
  fragment?: string;
  type?: string;
  server?: string;
  port?: number;
  username?: string;
  password?: string;
}

/**
 * 对已有节点的修改：只给出要改的项。新的连接最多一种来源（sub 与 name、link、fragment，或手动填写的几项）；
 * 手动填写时只替换给出的项，用户名或密码为空串表示去掉。skip_check 跳过“中转能连通各落地”的验证。
 */
export interface NodeEdit {
  role?: Role;
  tz?: string;
  expect_exit_ip?: string;
  skip_check?: boolean;
  sub?: string;
  name?: string;
  link?: string;
  fragment?: string;
  type?: string;
  server?: string;
  port?: number;
  username?: string;
  password?: string;
}

export interface SlotInput {
  id: string;
  note?: string;
  gateway: string;
  landing: string;
  mounts: string[];
  memory: string;
  cpus: number;
  user: string;
  hostname: string;
  tz: string;
  fake_dmi: boolean;
  fake_proc: boolean;
  git_read_only: boolean;
  tmux_bridge: boolean;
  tmux_mode: TmuxMode;
  /** 出口为订阅中的节点时给出这两项，landing 留空；gateway 为空表示不经中转。 */
  exit_sub?: string;
  exit_name?: string;
}

/** 宿主桥接的权限：只读、执行前确认、完全开放。 */
export type TmuxMode = "read" | "confirm" | "open";

/** 桥接记录的一条：槽内的 Claude Code 经宿主桥接进行的一次查看以外的操作。 */
export interface BridgeCall {
  at: string;
  tool: string;
  input?: string;
  pane?: string;
  failed?: boolean;
  error?: string;
  session?: string;
}

/** 能设置备注的对象种类，取值就是接口地址里的那一段。 */
export type NoteKind = "subs" | "nodes" | "gateways" | "slots";

/** 对象名称（ID）的写法；备注不受这个限制。服务端按同样的规则检查。 */
export const ID_HINT = "小写字母、数字、连字符";
export const NOTE_MAX = 64;

export const api = {
  state: () => get<State>("state"),
  doctor: () => get<Check[]>("doctor"),
  ops: () => get<Op[]>("ops"),
  /** 版本检查；refresh 为真是使用者点了“重新检查”。 */
  update: (refresh = false) => get<UpdateInfo>(`update${refresh ? "?refresh=1" : ""}`),
  service: () => get<ServiceInfo>("service"),

  /** 各槽位此刻的流量（来自 cc-cluster web 进程里的采样）。 */
  traffic: () => get<Traffic>("traffic"),
  /** 最近 hours 小时的趋势：流量、持续检测的时间线、订阅测通的个数。 */
  history: (hours: number) => get<History>(`history?hours=${hours}`),
  slotConns: (slot: string) => get<Conn[]>(`slots/${id(slot)}/connections`),
  slotConnLog: (slot: string, hours: number, limit = 100) => get<ConnLog>(`slots/${id(slot)}/connlog?hours=${hours}&limit=${limit}`),

  /** 设置备注；空串表示清掉。 */
  setNote: (kind: NoteKind, target: string, note: string) => post(`${kind}/${id(target)}/note`, { note }),

  /** 添加订阅：source 里给 url 是远程订阅，给 content 是本地订阅（贴进来的分享链接、base64 订阅或 Clash 配置）。 */
  addSub: (sub: string, source: SubSource, note = "", everyMin = 0) => post<{ id: string; count: number; skipped: number }>("subs", { id: sub, note, every_min: everyMin, ...source }),
  /** 订阅的来源：远程订阅的地址或本地订阅的内容（含令牌或节点密码），只在修改来源时读取。 */
  subSource: (sub: string) => get<{ url: string; content: string }>(`subs/${id(sub)}/source`),
  /** 修改订阅的来源：给 url 改为（或更换）远程订阅，给 content 改为本地订阅并替换全部内容。 */
  setSubSource: (sub: string, source: SubSource) => post<RefreshResult>(`subs/${id(sub)}/source`, source),
  /** 设置远程订阅自动刷新的间隔（分钟）；0 表示不自动刷新。 */
  setSubEvery: (sub: string, minutes: number) => post(`subs/${id(sub)}/every`, { minutes }),
  setSubEnabled: (sub: string, enabled: boolean) => post(`subs/${id(sub)}/enabled`, { enabled }),
  subNodes: (sub: string, landing = "") => get<Delay[]>(`subs/${id(sub)}/nodes${landing ? `?landing=${encodeURIComponent(landing)}` : ""}`),
  refreshSub: (sub: string) => post<RefreshResult>(`subs/${id(sub)}/refresh`),
  /** 测试延迟：names 不为空时只测这些节点。 */
  testSub: (sub: string, landing: string, names?: string[]) => post<Delay[]>(`subs/${id(sub)}/test`, { landing, names }),
  pool: () => get<Pool>("pool"),
  /** 测试速度：给出 names 时只测这些节点，否则测试全部节点的延迟后测延迟最低的前 top 个。 */
  speedSub: (sub: string, landing: string, pick: { names: string[] } | { top: number }) => post<Delay[]>(`subs/${id(sub)}/speed`, { landing, ...pick }),
  /** 订阅中一个节点已保存的出口预评估；没有评估过时为 null。 */
  subExit: (sub: string, name: string) => get<ExitEvaluation | null>(`subs/${id(sub)}/exit?name=${encodeURIComponent(name)}`),
  /** 对订阅中的一个节点做出口预评估。 */
  evaluateSubExit: (sub: string, name: string) => post<ExitEvaluation>(`subs/${id(sub)}/exit`, { name }),
  removeSub: (sub: string) => del(`subs/${id(sub)}`),

  addNode: (node: NodeInput) => post("nodes", node),
  /** 修改节点：只给出要改的项；返回需要提醒的事项（含使用中节点的撤线与重新核对结果）。 */
  setNode: (node: string, edit: NodeEdit) => post<{ warnings: string[] }>(`nodes/${id(node)}/config`, edit),
  resolveNode: (node: string) => post<{ connect_ipv4: string }>(`nodes/${id(node)}/resolve`),
  nodeReport: (node: string) => post<ExitReport>(`nodes/${id(node)}/report`),
  /** 已添加的中转经落地测试整条线路的已保存结果，按综合推荐排序；name 是节点名称。 */
  transitLines: (landing: string) => get<Delay[]>(`nodes/lines?landing=${encodeURIComponent(landing)}`),
  /** 经落地测试已添加的中转；ids 为空时为全部中转，speed 为真时再测速度。 */
  testTransits: (body: { landing: string; ids?: string[]; gateway?: string; speed?: boolean }) => post<Delay[]>("nodes/lines", body),
  removeNode: (node: string) => del(`nodes/${id(node)}`),

  addGateway: (gw: { id: string; note?: string; transit: string; backups?: string[]; pool: string }) => post("gateways", gw),
  /** 设置网关的中转：第一个是主用的，其余是候选。网关不经中转时由此加上中转。 */
  setTransits: (gw: string, transits: string[], skipCheck = false) =>
    post<TransitChange>(`gateways/${id(gw)}/transits`, { transits, skip_check: skipCheck }),
  /** 去掉网关的中转，改为不经中转。 */
  unsetTransit: (gw: string, skipCheck = false) => request<TransitChange>("DELETE", `gateways/${id(gw)}/transits${skipCheck ? "?skip_check=1" : ""}`),
  setExitReportAuto: (auto: boolean) => post("settings/exit-report", { auto }),
  setAutoCheck: (auto: boolean) => post("settings/auto-check", { auto }),
  setSubTestEvery: (minutes: number) => post("settings/sub-test", { minutes }),
  setImages: (gateway_image: string, worker_image: string) => post("settings/images", { gateway_image, worker_image }),
  oldImages: () => get<OldImages>("images/old"),
  pruneImages: (refs: string[]) => post<{ removed: string[] }>("images/prune", { refs }),
  gatewayUp: (gw: string) => post(`gateways/${id(gw)}/up`),
  gatewayDown: (gw: string, force: boolean) => post(`gateways/${id(gw)}/down`, { force }),
  removeGateway: (gw: string) => del(`gateways/${id(gw)}`),

  addSlot: (slot: SlotInput) => post<{ warnings: string[] }>("slots", slot),
  /** keepExit：恢复接线时出口须与上次核对过的相同，否则不接线。moved：出口在槽位配置未改动时与上次不同，需要提醒。 */
  slotUp: (slot: string, recreate: boolean, keepExit = false) => post<{ exit: string; moved?: string }>(`slots/${id(slot)}/up`, { recreate, keep_exit: keepExit }),
  slotStop: (slot: string) => post(`slots/${id(slot)}/stop`),
  slotHold: (slot: string, reason: string) => post(`slots/${id(slot)}/hold`, { reason }),
  slotRelease: (slot: string) => post(`slots/${id(slot)}/release`),
  removeSlot: (slot: string, purge: boolean) => del(`slots/${id(slot)}${purge ? "?purge=1" : ""}`),
  /** 修改已有槽位的配置：只发送要改的字段，重新启动后生效。 */
  slotSet: (slot: string, config: SlotConfig) => post<{ warnings: string[] }>(`slots/${id(slot)}/config`, config),
  slotMountAdd: (slot: string, dir: string) => post(`slots/${id(slot)}/mounts`, { dir }),
  slotMountRemove: (slot: string, target: string) => del(`slots/${id(slot)}/mounts?target=${id(target)}`),
  notify: () => get<NotifySettings>("notify"),
  notifyAdd: (n: NotifierInput) => post("notify", n),
  /** 修改通知渠道；url 与 secret 留空表示保持原值。 */
  notifyUpdate: (n: NotifierInput) => post(`notify/${id(n.id)}`, n),
  notifyRemove: (target: string) => del(`notify/${id(target)}`),
  notifyTest: (target: string) => post(`notify/${id(target)}/test`),
  setNotifyRounds: (rounds: number) => post("settings/notify-rounds", { rounds }),
  slotForwards: (slot: string) => get<Forward[]>(`slots/${id(slot)}/forwards`),
  /** all 为真时包括已结束的后台会话，并附上任务与最新结果（“运维”页签）。 */
  slotSessions: (slot: string, all = false) => get<ClaudeSession[]>(`slots/${id(slot)}/sessions${all ? "?all=1" : ""}`),
  /** worker 的 CPU 与内存占用；约需 1～2 秒。 */
  slotStats: (slot: string) => get<WorkerStats>(`slots/${id(slot)}/stats`),
  sessionStop: (slot: string, session: string) => post(`slots/${id(slot)}/sessions/${id(session)}/stop`),
  sessionRemove: (slot: string, session: string) => post(`slots/${id(slot)}/sessions/${id(session)}/rm`),
  bridgeCalls: (slot: string) => get<BridgeCall[]>(`slots/${id(slot)}/bridge-calls`),
  slotCheck: (slot: string) => post<SlotCheck>(`slots/${id(slot)}/check`),
  slotForwardAdd: (slot: string, port: number, hostPort: number) => post<Forward>(`slots/${id(slot)}/forwards`, { port, host_port: hostPort }),
  slotForwardRemove: (slot: string, port: number) => del(`slots/${id(slot)}/forwards/${port}`),
  terminals: () => get<TermView[]>("terminals"),
  terminalOpen: (slot: string, input: TermInput) => post<TermView>(`slots/${id(slot)}/terminals`, input),
  terminalClose: (term: string) => del(`terminals/${id(term)}`),
  terminalTicket: async (term: string) => (await post<{ ticket: string }>(`terminals/${id(term)}/ticket`)).data.ticket,
  /** 导出下载用的一次性票据；随后以 GET ./api/export?ticket= 下载。 */
  exportTicket: async (withHome: boolean) => (await post<{ ticket: string }>("export", { with_home: withHome })).data.ticket,
  upload: uploadFile,
};

/** 网页终端运行的内容：Claude Code 或登录 shell。 */
export type TermKind = "claude" | "shell";

/** 网页进程持有的一个终端。 */
export interface TermView {
  id: string;
  slot: string;
  /** 槽内的目录。 */
  dir: string;
  kind: TermKind;
  /** 附加的后台会话的 ID。 */
  attach?: string;
  started: string;
  /** 正在查看的页面数。 */
  viewers: number;
}

export interface TermInput {
  dir?: string;
  kind: TermKind;
  attach?: string;
  /** 尚未安装 Claude Code 时先以这种方式安装：npm 或 script。 */
  install?: string;
  rows: number;
  cols: number;
}

/** 名称与中文说明。 */
export interface Label {
  id: string;
  label: string;
}

/** 一个通知渠道。地址与密钥保存后不返回：host 是地址中的主机，has_secret 表示保存了密钥。 */
export interface Notifier {
  id: string;
  kind: string;
  host?: string;
  chat?: string;
  has_secret: boolean;
  /** 要通知的事件；为空表示全部。 */
  events: string[];
  with_ip: boolean;
  with_session: boolean;
}

export interface NotifySettings {
  targets: Notifier[];
  /** 槽位连续几轮检测无法连接后通知。 */
  rounds: number;
  kinds: Label[];
  events: Label[];
}

/** 新增或修改通知渠道时提交的内容；修改时 url 与 secret 留空表示保持原值。 */
export interface NotifierInput {
  id: string;
  kind: string;
  url: string;
  secret: string;
  chat: string;
  events: string[];
  with_ip: boolean;
  with_session: boolean;
}

/** 槽位里可以修改的配置；memory 的写法与新建时相同，空串表示不限。 */
export interface SlotConfig {
  /** 空串表示不经中转（使用不带中转的网关，不存在时创建）。 */
  gateway?: string;
  landing?: string;
  /** 改用订阅中的节点作为出口。 */
  exit_sub?: string;
  exit_name?: string;
  tz?: string;
  memory?: string;
  cpus?: number;
  fake_dmi?: boolean;
  fake_proc?: boolean;
  git_read_only?: boolean;
}

/** 一条端口转发：宿主 127.0.0.1 上的 host_port 接到槽内 127.0.0.1 的 port。 */
export interface Forward {
  port: number;
  host_port: number;
  conns: number;
}
