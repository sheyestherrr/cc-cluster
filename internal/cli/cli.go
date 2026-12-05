// Package cli 实现 cc-cluster 的命令行。
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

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

type app struct {
	dataDir string
	out     io.Writer
	errw    io.Writer
	// in 是交互输入；interactive 表示标准输入和标准输出都接在终端上，可以提问。
	in          *bufio.Reader
	interactive bool
	// args 是这次执行的原始命令行（不含程序名），补全时用来判断已输入的内容。
	args []string
}

// cmdExit 是槽内命令的非零退出码。它的输出已经转交，Run 原样以它作为进程退出码，不另外输出。
type cmdExit int

func (c cmdExit) Error() string { return fmt.Sprintf("命令退出码 %d", int(c)) }

// exitStatus 把命令的结果换成进程退出码，需要时把原因写到 stderr。
func exitStatus(err error, stderr io.Writer) int {
	var code cmdExit
	var usage *usageError
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errUsage):
		return 2
	case errors.As(err, &usage):
		fmt.Fprintf(stderr, "错误：%s\n用法：%s\n执行 %s -h 查看说明\n", usage.msg, useLine(usage.cmd), usage.cmd.CommandPath())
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

// errUsage 表示用法有误，说明已经输出；退出码为 2。
var errUsage = errors.New("用法错误")

// opTimeout 是一条普通命令的时限；常驻的命令（面板、网页）与在槽内运行使用者命令的（enter、claude、slot exec）不受它限制。
const opTimeout = 10 * time.Minute

// multi 是可以重复出现的字符串参数。
type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }
func (m *multi) Type() string       { return "stringArray" }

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

// defaultImages 返回 init 默认使用的两个镜像：发布版用它所对应镜像版本（imagesRelease）的发布镜像，
// 从源码构建的用本机 make images 得到的那两个。
func defaultImages() (gateway, worker string) {
	if update.IsRelease(Version) {
		return update.Images(imagesRelease)
	}
	return model.DefaultGatewayImage, model.DefaultWorkerImage
}

// imagesCmd 查看或更换网关镜像与默认的 worker 镜像。
func (a *app) imagesCmd() *cobra.Command {
	cmd := noTimeout(&cobra.Command{
		Use:   "images",
		Short: "查看或更换网关镜像与默认的 worker 镜像；不带参数时显示当前设置",
		Args:  noArgs,
	})
	gateway := cmd.Flags().String("gateway-image", "", "新的网关镜像")
	worker := cmd.Flags().String("worker-image", "", "新的默认 worker 镜像")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		eng, _, err := a.open(cmd.Context(), false)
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
	cmd.AddCommand(a.imagesPruneCmd())
	return cmd
}

// imagesPruneCmd 删除不再使用的旧版本镜像。
func (a *app) imagesPruneCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "prune",
		Short: "删除不再使用的旧版本镜像",
		Long: "删除本项目发布的、版本比当前设置旧的网关镜像与 worker 镜像。\n" +
			"各槽位单独指定的镜像，以及本机任何容器（含已停止的）在用的镜像不删除：运行中的网关与 worker 仍使用旧版本时，先将网关停止后重新启动、重建 worker。\n" +
			"同一台机器上另有数据目录、其网关已停止时，它使用的旧版本镜像也会被删除，再次启动前需重新拉取。",
		Args: noArgs,
	}
	yes := cmd.Flags().Bool("yes", false, "不询问，直接删除")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		ctx := cmd.Context()
		eng, _, err := a.open(ctx, true)
		if err != nil {
			return err
		}
		old, notes, err := eng.OldImages(ctx)
		if err != nil {
			return err
		}
		for _, n := range notes {
			fmt.Fprintln(a.out, n)
		}
		if len(old) == 0 {
			fmt.Fprintln(a.out, "没有可删除的旧版本镜像")
			return nil
		}
		w := a.table()
		fmt.Fprintln(w, "镜像\t大小\t创建时间")
		refs := make([]string, len(old))
		for i, o := range old {
			refs[i] = o.Ref
			fmt.Fprintf(w, "%s\t%s\t%s\n", o.Ref, bytesText(o.Size), o.Created.Local().Format("2006-01-02"))
		}
		if err := w.Flush(); err != nil {
			return err
		}
		if !*yes {
			if !a.interactive {
				return errors.New("未删除任何镜像；确认删除以上镜像时加 --yes")
			}
			ok, err := a.confirm(fmt.Sprintf("删除以上 %d 个镜像？", len(old)), false)
			if err != nil {
				return err
			}
			if !ok {
				return errCancelled
			}
		}
		removed, err := eng.PruneImages(ctx, refs)
		if len(removed) > 0 {
			fmt.Fprintf(a.out, "已删除 %d 个镜像（大小含与其他镜像共享的层，实际释放的空间可能更少）\n", len(removed))
		}
		return err
	}
	return cmd
}

func (a *app) initCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "init", Short: "初始化数据目录", Args: noArgs}
	var c model.Cluster
	gwImage, wImage := defaultImages()
	f := cmd.Flags()
	f.StringVar(&c.Name, "name", defaultClusterName(), "容器名前缀，用于区分同一台机器上的多个用户和数据目录")
	f.StringVar(&c.GatewayImage, "gateway-image", gwImage, "网关镜像")
	f.StringVar(&c.WorkerImage, "worker-image", wImage, "默认的 worker 镜像")
	f.BoolVar(&c.NoExitReport, "no-exit-report", false, "启动槽位时不查询第三方对出口 IP 的评估（之后可用 exit-report on|off 更改）")
	cmd.RunE = func(*cobra.Command, []string) error {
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
	return cmd
}

// exitReportCmd 查看或更改“启动槽位时顺带查询出口评估”这个设置。
func (a *app) exitReportCmd() *cobra.Command {
	return noTimeout(&cobra.Command{
		Use:               "exit-report [on|off]",
		Short:             "启动槽位时是否查询第三方对出口 IP 的评估；不带参数时显示当前设置",
		Args:              posArgs(0, 1),
		ValidArgsFunction: words(cobra.CompletionWithDesc("on", "开启"), cobra.CompletionWithDesc("off", "关闭")),
		RunE: func(cmd *cobra.Command, args []string) error {
			v := ""
			if len(args) > 0 {
				v = args[0]
			}
			if v != "" && v != "on" && v != "off" {
				return usageErrorf(cmd, "取值 %q 无效，应为 on 或 off", v)
			}
			eng, _, err := a.open(cmd.Context(), false)
			if err != nil {
				return err
			}
			if v != "" {
				if err := eng.SetExitReportAuto(v == "on"); err != nil {
					return err
				}
			}
			if eng.ExitReportAuto() {
				fmt.Fprintln(a.out, "出口评估：已开启。启动槽位时经该槽位的链路查询一次，仅用于展示，查询失败不影响使用")
			} else {
				fmt.Fprintln(a.out, "出口评估：已关闭。启动槽位时不查询；仍可通过 node report <落地> 或网页界面的“重新检测”手动查询")
			}
			return nil
		},
	})
}

// autoCheckCmd 查看或更改“槽位接线后自动自检”这个设置。
func (a *app) autoCheckCmd() *cobra.Command {
	return noTimeout(&cobra.Command{
		Use:               "auto-check [on|off]",
		Short:             "槽位接线后是否自动运行槽内自检；不带参数时显示当前设置",
		Args:              posArgs(0, 1),
		ValidArgsFunction: words(cobra.CompletionWithDesc("on", "开启"), cobra.CompletionWithDesc("off", "关闭")),
		RunE: func(cmd *cobra.Command, args []string) error {
			v := ""
			if len(args) > 0 {
				v = args[0]
			}
			if v != "" && v != "on" && v != "off" {
				return usageErrorf(cmd, "取值 %q 无效，应为 on 或 off", v)
			}
			eng, _, err := a.open(cmd.Context(), false)
			if err != nil {
				return err
			}
			if v != "" {
				if err := eng.SetAutoCheck(v == "on"); err != nil {
					return err
				}
			}
			if eng.AutoCheck() {
				fmt.Fprintln(a.out, "自动自检：已开启。槽位接线后在后台运行一次槽内自检；仅在 cc-cluster web 或 cc-cluster watch 运行期间执行")
			} else {
				fmt.Fprintln(a.out, "自动自检：已关闭。仍可通过 slot check <槽位> 或网页界面的“运行自检”手动运行")
			}
			return nil
		},
	})
}

func (a *app) doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "检查本机的运行环境（不访问外部地址）",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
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
		},
	}
}

func (a *app) statusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "显示网关与槽位的状态",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			eng, _, err := a.open(ctx, true)
			if err != nil {
				return err
			}
			if err := a.printGateways(ctx, eng); err != nil {
				return err
			}
			fmt.Fprintln(a.out)
			return a.printSlots(ctx, eng)
		},
	}
}

func (a *app) renderCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "render <网关>",
		Short:             "预览网关的核心配置（默认隐藏凭据）",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objGateway),
	}
	show := cmd.Flags().Bool("show-secrets", false, "原样输出，包含节点凭据")
	cmd.RunE = func(_ *cobra.Command, args []string) error {
		ctx := context.Background()
		eng, _, err := a.open(ctx, false)
		if err != nil {
			return err
		}
		b, err := eng.Render(ctx, args[0], !*show)
		if err != nil {
			return err
		}
		_, err = a.out.Write(b)
		return err
	}
	return cmd
}

func (a *app) versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "显示版本",
		Args:  noArgs,
		RunE: func(*cobra.Command, []string) error {
			fmt.Fprintln(a.out, Version)
			return nil
		},
	}
}

func (a *app) panelCmd() *cobra.Command {
	return noTimeout(&cobra.Command{
		Use:     "panel",
		Aliases: []string{"menu"},
		Short:   "交互式菜单",
		Args:    noArgs,
		RunE:    func(cmd *cobra.Command, _ []string) error { return a.panel(cmd.Context()) },
	})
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
