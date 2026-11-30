// Package cli 实现 cc-cluster 的命令行。
package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"os/user"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
	"github.com/sheyestherrr/cc-cluster/internal/engine"
	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
	"github.com/sheyestherrr/cc-cluster/internal/update"
)

// EnvDataDir 是指定数据目录的环境变量。
const EnvDataDir = "CC_CLUSTER_DATA"

// Version 由构建时注入。
var Version = "dev"

const usage = `cc-cluster：为 Claude Code 管理相互独立的工作槽位。
每个槽位的 worker 容器默认没有网络，全部流量由网关容器透明转发到绑定的落地。

常用命令：
  cc-cluster                在项目目录中执行：选择槽位，启动 Claude Code 或打开终端
  cc-cluster web            启动网页界面（后台运行），用于管理槽位、节点与订阅；web stop 停止

完整命令（用于脚本、排查问题和无浏览器的环境）：
  cc-cluster [--data-dir 目录] <命令> [参数]

数据目录默认为 ~/.cc-cluster，可用 --data-dir 或环境变量 CC_CLUSTER_DATA 指定。

日常使用：
  enter  [槽位] [目录]      进入槽位的 shell。目录默认为当前目录，不在挂载范围内时提示挂载
  claude [槽位] [目录]      同上，并直接启动 Claude Code（首次使用时提示在槽内安装）
  tmux   <槽位>             接入该槽位的宿主 tmux；--on、--off 开启或关闭宿主桥接，--kill 结束宿主 tmux
  forward <槽位> <端口>     将宿主 127.0.0.1 上的端口转发到槽内的同一端口（<端口>:<宿主端口> 可另选宿主端口）
  status                    显示网关与槽位的状态
  up                        重新启动此前已就绪、现未接线的槽位（宿主或 Docker 重启后使用）
  service install|uninstall|status
                            开机自动运行网页界面并恢复槽位（systemd 用户服务）
  traffic [槽位]            各槽位的流量；指定槽位时列出其当前连接与访问过的目标
  web [stop]                网页界面，默认在后台运行；运行期间执行持续检测，并记录流量与连接历史（--foreground 在前台运行）
  watch                     持续检测各槽位的连通性与出口，出口变更时断网并保持（--once 仅检测一次）；同时记录流量与连接历史
  panel                     交互式菜单

配置：
  init                      初始化数据目录
  doctor                    检查本机的运行环境（不访问外部地址）
  sub add|list|nodes|note|show|set|enable|disable|test|auto-test|report|refresh|rm
                            订阅：远程订阅地址，或本地的订阅内容与分享链接
  node add|list|note|set|report|resolve|test|rm
                            代理节点（中转 / 落地），可取自订阅
  gateway add|list|note|set-transit|up|down|rm
                            网关容器
  slot add|list|note|set|up|stop|hold|release|rm|exec|enter|mounts|mount|unmount
                            工作槽位
  render <网关>             预览网关的核心配置（默认隐藏凭据）
  notify add|list|test|rm|rounds
                            通知渠道：出口变更、槽位无法连接等情况发生时发送通知
  exit-report [on|off]      启动槽位时是否查询第三方对出口 IP 的评估
  images                    查看或更换网关镜像与默认的 worker 镜像
  update                    更新 cc-cluster 至最新版本（--check 仅检查；--images 同时更新镜像设置）
  export [--with-home] <文件>
                            将设置、节点、订阅、网关、通知渠道、槽位与身份导出为一个文件，用于备份或迁移
  import <文件>             将导出文件恢复到新的数据目录（用 --data-dir 指定）
  version                   显示版本

各命令与子命令均可加 -h 查看参数，例如 cc-cluster slot add -h。
`

type app struct {
	dataDir string
	out     io.Writer
	errw    io.Writer
	// in 是交互输入；interactive 表示标准输入和标准输出都接在终端上，可以提问。
	in          *bufio.Reader
	interactive bool
}

// Run 执行命令行并返回进程退出码。
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	a := &app{out: stdout, errw: stderr, in: newReader(stdin)}
	if fi, ok := stdin.(*os.File); ok {
		if fo, ok := stdout.(*os.File); ok {
			a.interactive = isTerminal(fi) && isTerminal(fo)
		}
	}
	fs := flag.NewFlagSet("cc-cluster", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	fs.StringVar(&a.dataDir, "data-dir", os.Getenv(EnvDataDir), "数据目录")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	rest := fs.Args()
	if a.dataDir == "" {
		a.dataDir = store.DefaultDir()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch {
	case len(rest) == 0 && a.interactive:
		err = a.home(ctx)
	case len(rest) == 0:
		fmt.Fprint(stderr, usage)
		return 2
	default:
		err = a.dispatch(ctx, rest[0], rest[1:])
	}
	return exitStatus(err, stderr)
}

// cmdExit 是槽内命令的非零退出码。它的输出已经转交，Run 原样以它作为进程退出码，不另外输出。
type cmdExit int

func (c cmdExit) Error() string { return fmt.Sprintf("命令退出码 %d", int(c)) }

// exitStatus 把命令的结果换成进程退出码，需要时把原因写到 stderr。
func exitStatus(err error, stderr io.Writer) int {
	var code cmdExit
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage):
		return 2
	case errors.Is(err, errCancelled):
		fmt.Fprintln(stderr, "已取消")
		return 1
	case errors.As(err, &code):
		return int(code)
	}
	fmt.Fprintf(stderr, "错误：%v\n", err)
	return 1
}

var errUsage = errors.New("用法错误")

// opTimeout 是一条普通命令的时限；常驻的命令（面板、网页）不受它限制。
const opTimeout = 10 * time.Minute

func (a *app) dispatch(ctx context.Context, cmd string, args []string) error {
	switch cmd {
	case "panel", "menu":
		return a.panel(ctx)
	case "web":
		return a.cmdWeb(ctx, args)
	case "watch":
		return a.cmdWatch(ctx, args)
	case "exit-report":
		return a.cmdExitReport(ctx, args)
	case "images":
		return a.cmdImages(ctx, args)
	case "update", "upgrade":
		return a.cmdUpdate(ctx, args)
	case "forward":
		return a.cmdForward(ctx, args)
	case "export":
		return a.cmdExport(ctx, args)
	case "import":
		return a.cmdImport(ctx, args)
	}
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	switch cmd {
	case "init":
		return a.cmdInit(args)
	case "doctor":
		return a.cmdDoctor(ctx, args)
	case "status":
		return a.cmdStatus(ctx, args)
	case "up":
		return a.cmdUp(ctx, args)
	case "service":
		return a.cmdService(ctx, args)
	case "traffic":
		return a.cmdTraffic(ctx, args)
	case "enter", "claude":
		return a.cmdEnter(ctx, cmd, args)
	case "tmux":
		return a.cmdTmux(ctx, args)
	case "node":
		return a.cmdNode(args)
	case "sub":
		return a.cmdSub(ctx, args)
	case "notify":
		return a.cmdNotify(ctx, args)
	case "gateway":
		return a.cmdGateway(ctx, args)
	case "slot":
		return a.cmdSlot(ctx, args)
	case "render":
		return a.cmdRender(args)
	case "version":
		fmt.Fprintln(a.out, Version)
		return nil
	case "help", "-h", "--help":
		fmt.Fprint(a.out, usage)
		return nil
	}
	fmt.Fprintf(a.errw, "未知命令 %q\n\n%s", cmd, usage)
	return errUsage
}

// newFlags 创建子命令的参数集；synopsis 是用法行。
func (a *app) newFlags(name, synopsis string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(a.errw)
	fs.Usage = func() {
		fmt.Fprintf(a.errw, "用法：cc-cluster %s\n", synopsis)
		fs.PrintDefaults()
	}
	return fs
}

// parseWithID 解析形如 "<ID> [参数]" 的命令行：ID 必须在最前面，其后才是参数。
func parseWithID(fs *flag.FlagSet, args []string) (string, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "-help") {
			fs.Usage()
			return "", flag.ErrHelp
		}
		fs.Usage()
		return "", errUsage
	}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return "", err
		}
		return "", errUsage
	}
	return args[0], nil
}

func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return errUsage
	}
	return nil
}

// multi 是可以重复出现的字符串参数。
type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func (a *app) requireDataDir() error {
	if a.dataDir == "" {
		return fmt.Errorf("无法确定用户的 HOME，不能使用默认数据目录：请用 --data-dir 指定，或设置环境变量 %s", EnvDataDir)
	}
	return nil
}

// open 打开数据目录；withDocker 为 true 时同时连接 Docker。
func (a *app) open(ctx context.Context, withDocker bool) (*engine.Engine, *store.Store, error) {
	if err := a.requireDataDir(); err != nil {
		return nil, nil, err
	}
	st, err := store.Open(a.dataDir)
	if err != nil {
		return nil, nil, err
	}
	var dk *dockerapi.Client
	if withDocker {
		if dk, err = dockerapi.New(ctx, ""); err != nil {
			return nil, nil, err
		}
	}
	eng, err := engine.New(st, dk, a.errw)
	return eng, st, err
}

func (a *app) table() *tabwriter.Writer {
	return tabwriter.NewWriter(a.out, 0, 4, 2, ' ', 0)
}

// defaultClusterName 返回默认的容器名前缀：cc-<宿主用户名>，这样同一台机器上不同用户的容器不会重名。
// 用户名取不到或整理后为空时退回 cc。
func defaultClusterName() string {
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
	}
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	s := strings.TrimRight(b.String(), "-")
	if len(s) > 20 {
		s = strings.TrimRight(s[:20], "-")
	}
	if s == "" {
		return model.DefaultClusterName
	}
	return model.DefaultClusterName + "-" + s
}

// defaultImages 返回 init 默认使用的两个镜像：发布版用与自己同版本的发布镜像，
// 从源码构建的用本机 make images 得到的那两个。
func defaultImages() (gateway, worker string) {
	if update.IsRelease(Version) {
		return update.Images(Version)
	}
	return model.DefaultGatewayImage, model.DefaultWorkerImage
}

// cmdImages 查看或更换网关镜像与默认的 worker 镜像。
func (a *app) cmdImages(ctx context.Context, args []string) error {
	fs := a.newFlags("images", "images [--gateway-image 镜像] [--worker-image 镜像]    不带参数时显示当前设置")
	gateway := fs.String("gateway-image", "", "新的网关镜像")
	worker := fs.String("worker-image", "", "新的默认 worker 镜像")
	if err := parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return errUsage
	}
	eng, _, err := a.open(ctx, false)
	if err != nil {
		return err
	}
	before := eng.Cluster()
	if *gateway != "" || *worker != "" {
		if err := eng.SetImages(*gateway, *worker); err != nil {
			return err
		}
	}
	c := eng.Cluster()
	fmt.Fprintf(a.out, "网关镜像：%s\nworker 镜像：%s\n", c.GatewayImage, c.WorkerImage)
	if c != before {
		fmt.Fprintln(a.out, "运行中的容器仍使用原镜像：网关停止后重新启动、槽位重建 worker 后生效（网页界面的网络页与槽位页提供这两项操作）。")
	}
	return nil
}

func (a *app) cmdInit(args []string) error {
	fs := a.newFlags("init", "init [参数]")
	var c model.Cluster
	gwImage, wImage := defaultImages()
	fs.StringVar(&c.Name, "name", defaultClusterName(), "容器名前缀，用于区分同一台机器上的多个用户和数据目录")
	fs.StringVar(&c.GatewayImage, "gateway-image", gwImage, "网关镜像")
	fs.StringVar(&c.WorkerImage, "worker-image", wImage, "默认的 worker 镜像")
	fs.BoolVar(&c.NoExitReport, "no-exit-report", false, "启动槽位时不查询第三方对出口 IP 的评估（之后可用 exit-report on|off 更改）")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := a.requireDataDir(); err != nil {
		return err
	}
	c.Normalize()
	if err := c.Validate(); err != nil {
		return err
	}
	st, err := store.Init(a.dataDir, c)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "已初始化数据目录 %s（容器名前缀 %s）\n", st.Dir(), c.Name)
	return nil
}

// cmdExitReport 查看或更改“启动槽位时顺带查询出口评估”这个设置。
func (a *app) cmdExitReport(ctx context.Context, args []string) error {
	fs := a.newFlags("exit-report", "exit-report [on|off]    启动槽位时是否查询第三方对出口 IP 的评估；不带参数时显示当前设置")
	if err := parse(fs, args); err != nil {
		return err
	}
	eng, _, err := a.open(ctx, false)
	if err != nil {
		return err
	}
	switch fs.Arg(0) {
	case "":
	case "on", "off":
		if err := eng.SetExitReportAuto(fs.Arg(0) == "on"); err != nil {
			return err
		}
	default:
		fs.Usage()
		return errUsage
	}
	if eng.ExitReportAuto() {
		fmt.Fprintln(a.out, "出口评估：已开启。启动槽位时经该槽位的链路查询一次，仅用于展示，查询失败不影响使用")
	} else {
		fmt.Fprintln(a.out, "出口评估：已关闭。启动槽位时不查询；仍可通过 node report <落地> 或网页界面的“重新检测”手动查询")
	}
	return nil
}

func (a *app) cmdDoctor(ctx context.Context, args []string) error {
	if err := parse(a.newFlags("doctor", "doctor"), args); err != nil {
		return err
	}
	eng, _, err := a.open(ctx, true)
	if err != nil {
		return err
	}
	failed := 0
	for _, c := range eng.Doctor(ctx) {
		mark := "通过"
		if !c.OK {
			mark = "失败"
			failed++
		}
		fmt.Fprintf(a.out, "[%s] %s：%s\n", mark, c.Name, c.Detail)
	}
	if failed > 0 {
		return fmt.Errorf("%d 项检查未通过", failed)
	}
	return nil
}

func (a *app) cmdStatus(ctx context.Context, args []string) error {
	if err := parse(a.newFlags("status", "status"), args); err != nil {
		return err
	}
	eng, _, err := a.open(ctx, true)
	if err != nil {
		return err
	}
	if err := a.printGateways(ctx, eng); err != nil {
		return err
	}
	fmt.Fprintln(a.out)
	return a.printSlots(ctx, eng)
}

func (a *app) cmdRender(args []string) error {
	fs := a.newFlags("render", "render <网关> [参数]")
	show := fs.Bool("show-secrets", false, "原样输出，包含节点凭据")
	id, err := parseWithID(fs, args)
	if err != nil {
		return err
	}
	ctx := context.Background()
	eng, _, err := a.open(ctx, false)
	if err != nil {
		return err
	}
	b, err := eng.Render(ctx, id, !*show)
	if err != nil {
		return err
	}
	_, err = a.out.Write(b)
	return err
}

func yesNo(b bool) string {
	if b {
		return "是"
	}
	return "否"
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
