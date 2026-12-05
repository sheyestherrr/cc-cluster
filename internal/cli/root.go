package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func init() {
	// 子命令按定义的顺序列出（常用的在前），不按字母排序。
	cobra.EnableCommandSorting = false
}

// 顶层命令在帮助中分为两组。
const (
	groupDaily  = "daily"
	groupConfig = "config"
)

// 命令的标注：groupKey 表示只用于归类子命令；noTimeoutKey 表示不受 opTimeout 限制（常驻或耗时不定的命令）。
const (
	groupKey     = "cc-cluster/group"
	noTimeoutKey = "cc-cluster/no-timeout"
)

const rootLong = `cc-cluster：为 Claude Code 管理相互独立的工作槽位。
每个槽位的 worker 容器默认没有网络，全部流量由网关容器透明转发到绑定的落地。

常用命令：
  cc-cluster                在项目目录中执行：选择槽位，启动 Claude Code 或打开终端
  cc-cluster web            启动网页界面（后台运行），用于管理槽位、节点与订阅；web stop 停止

其余命令用于脚本、排查问题和无浏览器的环境。数据目录默认为 ~/.cc-cluster，可用 --data-dir 或环境变量 ` + EnvDataDir + ` 指定。`

// Run 执行命令行并返回进程退出码。
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	a := &app{out: stdout, errw: stderr, in: newReader(stdin), args: args}
	if fi, ok := stdin.(*os.File); ok {
		if fo, ok := stdout.(*os.File); ok {
			a.interactive = isTerminal(fi) && isTerminal(fo)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	root := a.newRoot()
	root.SetArgs(args)
	if isCompletion(args) {
		a.registerFlagValues(root)
	}
	if c, _, err := root.Find(args); err == nil && timed(c) {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opTimeout)
		defer cancel()
	}
	return exitStatus(root.ExecuteContext(ctx), stderr)
}

// runCmd 按命令行执行一条命令。交互式面板与首页借此复用各命令的实现。
func (a *app) runCmd(ctx context.Context, args ...string) error {
	root := a.newRoot()
	root.SetArgs(args)
	return root.ExecuteContext(ctx)
}

// newRoot 组装全部命令。每次执行都新建一棵，参数的取值不会留到下一次。
func (a *app) newRoot() *cobra.Command {
	var dataDir string
	root := &cobra.Command{
		Use:               "cc-cluster",
		Short:             "为 Claude Code 管理相互独立的工作槽位",
		Long:              rootLong,
		Args:              noArgs,
		SilenceErrors:     true,
		SilenceUsage:      true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		Annotations:       map[string]string{noTimeoutKey: "1"},
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			switch {
			case cmd.Flags().Changed("data-dir"):
				a.dataDir = dataDir
			case a.dataDir == "":
				a.dataDir = defaultDataDir()
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !a.interactive {
				printHelp(a.errw, cmd)
				return errUsage
			}
			return a.home(cmd.Context())
		},
	}
	root.SetOut(a.out)
	root.SetErr(a.errw)
	root.PersistentFlags().StringVar(&dataDir, "data-dir", "", "数据`目录`；默认为 ~/.cc-cluster，也可用环境变量 "+EnvDataDir+" 指定")
	root.AddGroup(&cobra.Group{ID: groupDaily, Title: "日常使用："}, &cobra.Group{ID: groupConfig, Title: "配置："})
	for _, c := range []*cobra.Command{
		a.enterCmd("enter"), a.enterCmd("claude"), a.tmuxCmd(), a.forwardCmd(), a.statusCmd(), a.upCmd(),
		a.serviceCmd(), a.trafficCmd(), a.webCmd(), a.watchCmd(), a.panelCmd(),
	} {
		c.GroupID = groupDaily
		root.AddCommand(c)
	}
	for _, c := range []*cobra.Command{
		a.initCmd(), a.doctorCmd(), a.subCmd(), a.nodeCmd(), a.gatewayCmd(), a.slotCmd(), a.renderCmd(),
		a.notifyCmd(), a.exitReportCmd(), a.autoCheckCmd(), a.imagesCmd(), a.updateCmd(), a.completionCmd(), a.exportCmd(), a.importCmd(), a.versionCmd(),
	} {
		c.GroupID = groupConfig
		root.AddCommand(c)
	}
	root.SetHelpCommand(helpCmd())
	root.SetHelpFunc(func(c *cobra.Command, _ []string) { printHelp(c.OutOrStdout(), c) })
	root.SetUsageFunc(func(c *cobra.Command) error { printUsage(c.OutOrStderr(), c); return nil })
	root.SetFlagErrorFunc(flagError)
	prepareFlags(root)
	return root
}

// prepareFlags 为每个命令加上中文说明的 -h/--help，让参数按定义的顺序列出；
// 没有指定位置参数补全的命令不补全位置参数，也不列出文件。
func prepareFlags(c *cobra.Command) {
	c.Flags().SortFlags = false
	c.PersistentFlags().SortFlags = false
	if c.Flags().Lookup("help") == nil {
		c.Flags().BoolP("help", "h", false, "显示帮助")
	}
	if c.ValidArgsFunction == nil && !c.HasSubCommands() {
		c.ValidArgsFunction = cobra.NoFileCompletions
	}
	for _, sub := range c.Commands() {
		prepareFlags(sub)
	}
}

// group 创建只用于归类子命令的命令；不带子命令时显示帮助。
func group(use, short string, subs ...*cobra.Command) *cobra.Command {
	c := &cobra.Command{
		Use:         use,
		Short:       short,
		Args:        noArgs,
		Annotations: map[string]string{groupKey: "1"},
		RunE:        func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	c.AddCommand(subs...)
	return c
}

// noTimeout 标记不受 opTimeout 限制的命令。
func noTimeout(c *cobra.Command) *cobra.Command {
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[noTimeoutKey] = "1"
	return c
}

// timed 判断命令是否受 opTimeout 限制：命令本身或它所属的命令带有 noTimeout 标注时不受限制。
// 不带命令时进入首页，同样不受限制。
func timed(c *cobra.Command) bool {
	if !c.HasParent() {
		return false
	}
	for ; c.HasParent(); c = c.Parent() {
		if _, ok := c.Annotations[noTimeoutKey]; ok {
			return false
		}
	}
	return true
}

func isGroup(c *cobra.Command) bool {
	_, ok := c.Annotations[groupKey]
	return ok || !c.HasParent()
}

func helpCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "help [命令]",
		Short:             "显示命令的说明",
		Hidden:            true,
		ValidArgsFunction: completeSubcommands,
		RunE: func(c *cobra.Command, args []string) error {
			cmd, rest, err := c.Root().Find(args)
			if err != nil || len(rest) > 0 {
				return usageErrorf(c, "未知命令 %q", strings.Join(args, " "))
			}
			return cmd.Help()
		},
	}
}

// ---- 参数个数 ----

// posArgs 限定位置参数的个数，max 为 -1 时不限。缺少时按用法中的占位符说明缺的是哪一项。
func posArgs(min, max int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) < min {
			if ph := placeholders(cmd.Use); len(ph) >= min {
				return usageErrorf(cmd, "缺少 %s", strings.Join(ph[len(args):min], " "))
			}
			return usageErrorf(cmd, "缺少参数")
		}
		if max >= 0 && len(args) > max {
			if cmd.HasAvailableSubCommands() {
				return unknownCommand(cmd, args[max])
			}
			return usageErrorf(cmd, "多余的参数 %q", args[max])
		}
		return nil
	}
}

var noArgs = posArgs(0, 0)

func exactArgs(n int) cobra.PositionalArgs { return posArgs(n, n) }

func unknownCommand(cmd *cobra.Command, name string) error {
	if cmd.SuggestionsMinimumDistance <= 0 {
		cmd.SuggestionsMinimumDistance = 2
	}
	if s := cmd.SuggestionsFor(name); len(s) > 0 {
		return usageErrorf(cmd, "未知命令 %q；相近的命令：%s", name, strings.Join(s, "、"))
	}
	return usageErrorf(cmd, "未知命令 %q", name)
}

// placeholders 取出用法中命令名之后的位置参数，例如 "up <槽位>" 中的 "<槽位>"。
func placeholders(use string) []string {
	f := strings.Fields(use)
	if len(f) == 0 {
		return nil
	}
	return f[1:]
}

// ---- 报错 ----

// usageError 是命令行的用法有误：未知的命令或参数、参数个数或取值不对。退出码为 2。
type usageError struct {
	cmd *cobra.Command
	msg string
}

func (e *usageError) Error() string { return e.msg }

func usageErrorf(cmd *cobra.Command, format string, args ...any) error {
	return &usageError{cmd: cmd, msg: fmt.Sprintf(format, args...)}
}

// flagError 把 pflag 的报错换成中文。
func flagError(cmd *cobra.Command, err error) error {
	var (
		notExist *pflag.NotExistError
		required *pflag.ValueRequiredError
		invalid  *pflag.InvalidValueError
		syntax   *pflag.InvalidSyntaxError
	)
	switch {
	case errors.As(err, &notExist):
		short := notExist.GetSpecifiedShortnames()
		switch {
		case short == "":
			return usageErrorf(cmd, "未知参数 --%s", notExist.GetSpecifiedName())
		case len(short) > 1 && cmd.Flags().Lookup(short) != nil:
			return usageErrorf(cmd, "未知参数 -%s；参数名须以 -- 开头：--%s", short, short)
		default:
			return usageErrorf(cmd, "未知参数 -%s", short)
		}
	case errors.As(err, &required):
		return usageErrorf(cmd, "参数 --%s 缺少取值", required.GetFlag().Name)
	case errors.As(err, &invalid):
		f := invalid.GetFlag()
		return usageErrorf(cmd, "参数 --%s 的取值 %q 无效：%s", f.Name, invalid.GetValue(), valueHint(f, invalid.Unwrap()))
	case errors.As(err, &syntax):
		return usageErrorf(cmd, "无法识别参数 %q", syntax.GetSpecifiedFlag())
	}
	return usageErrorf(cmd, "%v", err)
}

func valueHint(f *pflag.Flag, cause error) string {
	switch f.Value.Type() {
	case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64":
		return "须为整数"
	case "float32", "float64":
		return "须为数字"
	case "bool":
		return "须为 true 或 false"
	case "duration":
		return "须为时长，例如 30s、5m、1h"
	}
	return cause.Error()
}

// ---- 帮助 ----

func printHelp(w io.Writer, c *cobra.Command) {
	desc := c.Long
	if desc == "" {
		desc = c.Short
	}
	if desc = strings.TrimRight(desc, " \n"); desc != "" {
		fmt.Fprintf(w, "%s\n\n", desc)
	}
	printUsage(w, c)
}

// useLine 是命令的用法行：归类用的命令写成 "<命令>"，有参数时加 "[参数]"。
func useLine(c *cobra.Command) string {
	if isGroup(c) {
		return c.CommandPath() + " <命令> [参数]"
	}
	line := c.Use
	if c.HasParent() {
		line = c.Parent().CommandPath() + " " + c.Use
	}
	hasFlags := false
	c.NonInheritedFlags().VisitAll(func(f *pflag.Flag) { hasFlags = hasFlags || (!f.Hidden && f.Name != "help") })
	if hasFlags {
		line += " [参数]"
	}
	return line
}

func printUsage(w io.Writer, c *cobra.Command) {
	fmt.Fprint(w, "用法：")
	lines := []string{}
	if !isGroup(c) {
		lines = append(lines, useLine(c))
	}
	if c.HasAvailableSubCommands() {
		lines = append(lines, c.CommandPath()+" <命令> [参数]")
	}
	if len(lines) == 1 {
		fmt.Fprintf(w, "%s\n", lines[0])
	} else {
		fmt.Fprintf(w, "\n  %s\n", strings.Join(lines, "\n  "))
	}
	if len(c.Aliases) > 0 {
		fmt.Fprintf(w, "\n别名：%s\n", strings.Join(c.Aliases, "、"))
	}
	if c.HasExample() {
		fmt.Fprintf(w, "\n示例：\n%s\n", strings.TrimRight(c.Example, "\n"))
	}
	if c.HasAvailableSubCommands() {
		pad := 0
		for _, s := range c.Commands() {
			if s.IsAvailableCommand() {
				pad = max(pad, len(s.Name()))
			}
		}
		list := func(title, groupID string) {
			fmt.Fprintf(w, "\n%s\n", title)
			for _, s := range c.Commands() {
				if s.IsAvailableCommand() && s.GroupID == groupID {
					fmt.Fprintf(w, "  %-*s  %s\n", pad, s.Name(), s.Short)
				}
			}
		}
		if len(c.Groups()) == 0 {
			list("命令：", "")
		}
		for _, g := range c.Groups() {
			list(g.Title, g.ID)
		}
	}
	if s := flagUsages(c.LocalFlags()); s != "" {
		fmt.Fprintf(w, "\n参数：\n%s", s)
	}
	if s := flagUsages(c.InheritedFlags()); s != "" {
		fmt.Fprintf(w, "\n全局参数：\n%s", s)
	}
	if c.HasAvailableSubCommands() {
		fmt.Fprintf(w, "\n执行 %s <命令> -h 查看命令的说明。\n", c.CommandPath())
	}
}

// typeNames 是参数取值的类型在帮助中的写法；说明中用反引号标出名称的以标出的为准。
var typeNames = map[string]string{
	"string": "值", "stringArray": "值", "int": "整数", "float": "数值", "duration": "时长",
}

// flagUsages 列出参数及其说明，按显示宽度对齐；取值不为零值的默认值写在说明之后。
func flagUsages(fs *pflag.FlagSet) string {
	type row struct{ left, usage string }
	var rows []row
	width := 0
	fs.VisitAll(func(f *pflag.Flag) {
		if f.Hidden {
			return
		}
		left := "      --" + f.Name
		if f.Shorthand != "" {
			left = "  -" + f.Shorthand + ", --" + f.Name
		}
		name, usage := pflag.UnquoteUsage(f)
		if t, ok := typeNames[name]; ok {
			name = t
		}
		if name != "" {
			left += " " + name
		}
		switch f.DefValue {
		case "", "0", "false", "[]", "0s":
		default:
			usage += "（默认为 " + f.DefValue + "）"
		}
		rows = append(rows, row{left, usage})
		width = max(width, displayWidth(left))
	})
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(r.left)
		b.WriteString(strings.Repeat(" ", width-displayWidth(r.left)+3))
		b.WriteString(strings.ReplaceAll(r.usage, "\n", "\n"+strings.Repeat(" ", width+3)))
		b.WriteByte('\n')
	}
	return b.String()
}

// displayWidth 是字符串在终端中的显示宽度：中日韩文字与全角符号按两列计。
func displayWidth(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x2E80 {
			n += 2
		} else {
			n++
		}
	}
	return n
}
