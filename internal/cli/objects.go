package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
	"github.com/sheyestherrr/cc-cluster/internal/subscription"
)

// noteHelp 是各个 add 命令里 --note 的说明。
const noteHelp = "备注：用于显示的名称或说明，可使用中文、下划线与空格（ID 用于容器名和文件名，字符受限）"

// noteCmd 是各对象的 note 子命令：<对象> note <ID> [备注…]；不给备注就清掉。
func (a *app) noteCmd(kind, what string, obj object) *cobra.Command {
	return &cobra.Command{
		Use:               "note <" + what + "> [备注]",
		Short:             "设置" + what + "的备注；省略备注则清除",
		Long:              "设置" + what + "的备注（可使用中文、下划线与空格，仅用于显示）；省略备注则清除。",
		Args:              posArgs(1, -1),
		ValidArgsFunction: a.completeArgs(obj),
		RunE: func(_ *cobra.Command, args []string) error {
			id := args[0]
			note := strings.TrimSpace(strings.Join(args[1:], " "))
			eng, _, err := a.open(context.Background(), false)
			if err != nil {
				return err
			}
			if err := eng.SetNote(kind, id, note); err != nil {
				return err
			}
			if note == "" {
				fmt.Fprintf(a.out, "已清除%s %s 的备注\n", what, id)
			} else {
				fmt.Fprintf(a.out, "%s %s 的备注：%s\n", what, id, note)
			}
			return nil
		},
	}
}

// ---- node ----

func (a *app) nodeCmd() *cobra.Command {
	return group("node", "代理节点（中转 / 落地），可取自订阅",
		a.nodeAddCmd(), a.nodeListCmd(), a.noteCmd(engine.KindNode, "节点", objNode), a.nodeSetCmd(),
		a.nodeReportCmd(), a.nodeResolveCmd(), a.nodeTestCmd(), a.nodeRmCmd())
}

func (a *app) nodeRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "rm <节点>",
		Short:             "删除节点",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objNode),
		RunE: func(_ *cobra.Command, args []string) error {
			eng, _, err := a.open(context.Background(), false)
			if err != nil {
				return err
			}
			return eng.RemoveNode(args[0])
		},
	}
}

func (a *app) nodeResolveCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "resolve <节点>",
		Short:             "重新解析节点的首跳地址",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objNode),
		RunE: func(_ *cobra.Command, args []string) error {
			id := args[0]
			eng, _, err := a.open(context.Background(), false)
			if err != nil {
				return err
			}
			ip, err := eng.ResolveNode(context.Background(), id)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.out, "节点 %s 的首跳地址：%s；使用该节点的网关将在下次 gateway up 或 slot up 时应用\n", id, ip)
			return nil
		},
	}
}

func (a *app) nodeReportCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "report <落地>",
		Short:             "重新查询落地出口 IP 的第三方评估",
		Long:              "重新查询出口 IP 的评估：使用该落地的网关在运行时经其链路查询，否则由本机经一次性容器查询。",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objLanding),
		RunE: func(_ *cobra.Command, args []string) error {
			id := args[0]
			eng, _, err := a.open(context.Background(), true)
			if err != nil {
				return err
			}
			rep, err := eng.RefreshExitReport(context.Background(), id)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.out, "落地 %s 的出口 %s：%s\n", id, rep.IP, engine.ExitReportSummary(*rep))
			return nil
		},
	}
}

// nodeTestCmd 经落地测试已添加的中转的整条线路，结果保存在各中转节点上。
func (a *app) nodeTestCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "test",
		Short: "经落地测试已添加的中转",
		Long:  "经落地测试已添加的中转的整条线路（中转 → 落地 → 测试地址），结果保存在各中转节点上。",
		Args:  noArgs,
	}
	var opt engine.TransitTestOptions
	var ids multi
	fs := cmd.Flags()
	fs.StringVar(&opt.Landing, "landing", "", "经该落地测试整条线路（中转 → 落地 → 测试地址）")
	fs.Var(&ids, "transit", "只测试该中转，可重复指定；未指定时测试全部中转")
	fs.StringVar(&opt.Gateway, "gateway", "", "使用该网关的出口网络与连通性地址，与使用时的路径一致")
	fs.BoolVar(&opt.Speed, "speed", false, fmt.Sprintf("测试延迟后再测试速度：指定了 --transit 时测试其中可用的全部，否则测试延迟最低的 %d 个；每个最多下载 50 MB、最长 10 秒", engine.DefaultSpeedTop))
	fs.StringVar(&opt.SpeedURL, "speed-url", "", "测速地址（默认 "+engine.DefaultSpeedURL+"，无法访问时改用 "+engine.FallbackSpeedURL+" 重测一次；指定后不再改用其他地址）")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if opt.Landing == "" {
			return usageErrorf(cmd, "须用 --landing 指定落地")
		}
		if opt.SpeedURL != "" && !opt.Speed {
			return errors.New("--speed-url 须与 --speed 同时使用")
		}
		opt.IDs = ids
		ctx := context.Background()
		eng, _, err := a.open(ctx, true)
		if err != nil {
			return err
		}
		start := time.Now()
		lines, err := eng.TransitTest(ctx, opt)
		if err != nil {
			return err
		}
		want := map[string]bool{}
		for _, id := range ids {
			want[id] = true
		}
		w := a.table()
		fmt.Fprintln(w, "延迟\t速度\t中转\t类型\t服务器")
		ok, now := 0, time.Now()
		var shown []engine.NodeDelay
		for _, d := range lines {
			if len(want) > 0 && !want[d.Name] {
				continue
			}
			shown = append(shown, d)
			if d.Usable() {
				ok++
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", d.DelayText(), speedText(d, now), nameText(d), d.Type, d.Server)
		}
		if err := w.Flush(); err != nil {
			return err
		}
		for _, d := range shown {
			if d.Speed != nil && d.Speed.BPS == 0 && d.Speed.At.After(start) {
				fmt.Fprintf(a.out, "中转 %s 的测速地址无法访问：%s\n", d.Name, d.Speed.Error)
			}
		}
		fmt.Fprintf(a.out, "%d 个中转中 %d 个可连通落地 %s", len(shown), ok, opt.Landing)
		if best, has, rec := engine.Best(shown); rec {
			fmt.Fprintf(a.out, "；推荐：%s（延迟 %s，速度 %s）", best.Name, best.DelayText(), best.SpeedText())
		} else if has {
			fmt.Fprintf(a.out, "；延迟最低：%s（%s）", best.Name, best.DelayText())
		}
		fmt.Fprintln(a.out)
		return nil
	}
	return cmd
}

func (a *app) nodeAddCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <节点>",
		Short: "添加节点",
		Long:  "添加节点。连接的来源三选一：--sub 订阅 [--name 名称]（取自订阅）、--file 文件（Mihomo 代理片段），或 --type、--server、--port 等（手动填写）。",
		Args:  exactArgs(1),
	}
	n := model.Node{}
	fs := cmd.Flags()
	fs.StringVar(&n.Role, "role", "", "角色：transit（中转）或 landing（落地）")
	file := fs.String("file", "", "Mihomo 代理片段（JSON 或 YAML）；- 表示从标准输入读取")
	typ := fs.String("type", "", "未使用 --file 时：代理类型，例如 socks5、http")
	server := fs.String("server", "", "未使用 --file 时：服务器地址")
	port := fs.Int("port", 0, "未使用 --file 时：端口")
	username := fs.String("username", "", "未使用 --file 时：用户名")
	passwordFile := fs.String("password-file", "", "未使用 --file 时：保存密码的文件（密码不通过命令行参数传递，以免出现在进程列表和 shell 历史中）")
	fs.StringVar(&n.ConnectIPv4, "connect-ipv4", "", "该节点用作首跳时网关直连的 IPv4 地址；server 为域名且未指定时，在本机解析并保存")
	fs.StringVar(&n.ExpectExitIP, "expect-exit-ip", "", "落地的预期出口（IPv4 或 IPv6）；指定后必须与实测出口一致")
	fs.StringVar(&n.TZ, "tz", "", "落地所在地区的时区，例如 Asia/Tokyo；绑定该落地的槽位默认沿用")
	fs.StringVar(&n.Lang, "lang", "", "落地所在地区的语言，例如 en_US.UTF-8；绑定该落地的槽位默认沿用")
	sub := fs.String("sub", "", "从该订阅中选取节点（须先用 sub add 添加订阅）")
	subName := fs.String("name", "", "与 --sub 配合：订阅中的节点名称；未指定时先测试延迟，中转默认选用综合推荐的节点（无速度结果时为延迟最低的节点），落地则列出节点供选择")
	forLanding := fs.String("landing", "", "与 --sub 配合选择中转：经该落地测试整条链路，仅从可连通该落地的节点中选择")
	fs.StringVar(&n.Note, "note", "", noteHelp)
	cmd.RunE = func(_ *cobra.Command, args []string) error {
		var err error
		n.ID, n.Note = args[0], strings.TrimSpace(n.Note)

		ctx := context.Background()
		if *sub != "" {
			if *file != "" || *typ != "" || *server != "" || *port != 0 {
				return errors.New("--sub、--file、--type/--server/--port 三种方式只能使用一种")
			}
			eng, st, err := a.open(ctx, false)
			if err != nil {
				return err
			}
			name := *subName
			if *forLanding != "" && (name != "" || n.Role != model.RoleTransit) {
				return errors.New("--landing 仅用于从订阅中选择中转（--role transit 且未指定 --name）")
			}
			if name == "" {
				if name, err = a.pickSubNode(ctx, *sub, n.Role, *forLanding); err != nil {
					return err
				}
			}
			if err := eng.NodeFromSub(ctx, n, *sub, name); err != nil {
				return err
			}
			return a.reportNode(st, n.ID)
		}

		switch {
		case *file != "" && (*typ != "" || *server != "" || *port != 0):
			return errors.New("--file 与 --type/--server/--port 不能同时使用")
		case *file != "":
			if n.Proxy, err = readFragment(*file); err != nil {
				return err
			}
		default:
			n.Proxy = map[string]any{"type": *typ, "server": *server, "port": *port}
			if *username != "" {
				n.Proxy["username"] = *username
			}
			if *passwordFile != "" {
				b, err := os.ReadFile(*passwordFile)
				if err != nil {
					return err
				}
				n.Proxy["password"] = strings.TrimRight(string(b), "\r\n")
			}
		}
		// name 与 udp 由管理器决定；从现成配置里粘贴来的片段常带着它们，直接去掉。
		delete(n.Proxy, "name")
		delete(n.Proxy, "udp")

		eng, st, err := a.open(ctx, false)
		if err != nil {
			return err
		}
		if err := eng.AddNode(ctx, n); err != nil {
			return err
		}
		return a.reportNode(st, n.ID)
	}
	return cmd
}

// readFragment 读取文件 file（- 表示标准输入）中的一个 Mihomo 代理片段。
func readFragment(file string) (map[string]any, error) {
	var r io.Reader = os.Stdin
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r = f
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	return subscription.ParseFragment(string(b))
}

// nodeSetCmd 修改已有的节点。连接可以整体替换（--sub、--file），也可以只改手动填写的几项（--server 等），
// 其余部分保持不变；例如落地换口令只需 --password-file。
func (a *app) nodeSetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "set <节点>",
		Short:             "修改节点",
		Long:              "修改已有的节点。连接可以整体替换（--sub 与 --name，或 --file），也可以只修改手动填写的几项（--server 等），其余保持不变。",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objNode),
	}
	fs := cmd.Flags()
	sub := fs.String("sub", "", "改为该订阅中的节点（与 --name 配合）")
	subName := fs.String("name", "", "与 --sub 配合：订阅中的节点名称")
	file := fs.String("file", "", "以该文件中的 Mihomo 代理片段（JSON 或 YAML）替换连接；- 表示从标准输入读取")
	typ := fs.String("type", "", "代理类型，例如 socks5、http；只修改这一项")
	server := fs.String("server", "", "服务器地址；只修改这一项")
	port := fs.Int("port", 0, "端口；只修改这一项")
	username := fs.String("username", "", "用户名；空字符串表示去掉用户名")
	passwordFile := fs.String("password-file", "", "保存新密码的文件；文件为空表示去掉密码")
	connect := fs.String("connect-ipv4", "", "该节点用作首跳时网关直连的 IPv4 地址；空字符串表示由管理器解析")
	role := fs.String("role", "", "角色：transit（中转）或 landing（落地）；仅在节点未被使用时可以修改")
	tz := fs.String("tz", "", "落地所在地区的时区；空字符串表示首次启动槽位时按出口探测")
	lang := fs.String("lang", "", "落地所在地区的语言；空字符串表示不指定")
	expect := fs.String("expect-exit-ip", "", "落地的预期出口（IPv4 或 IPv6）；空字符串表示不检查")
	skip := fs.Bool("skip-check", false, "修改中转的连接时，跳过“能连通网关上各槽位的落地”的验证")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		var err error
		id := args[0]
		ed := engine.NodeEdit{SkipChainCheck: *skip}
		manual := map[string]bool{}
		cmd.Flags().Visit(func(f *pflag.Flag) {
			switch f.Name {
			case "connect-ipv4":
				ed.ConnectIPv4 = connect
			case "role":
				ed.Role = role
			case "tz":
				ed.TZ = tz
			case "lang":
				ed.Lang = lang
			case "expect-exit-ip":
				ed.ExpectExitIP = expect
			case "type", "server", "port", "username", "password-file":
				manual[f.Name] = true
			}
		})
		sources := 0
		for _, given := range []bool{*sub != "", *file != "", len(manual) > 0} {
			if given {
				sources++
			}
		}
		switch {
		case sources > 1:
			return errors.New("--sub、--file、--type/--server/--port 等三种方式只能使用一种")
		case *subName != "" && *sub == "":
			return errors.New("--name 须与 --sub 一起使用")
		case *sub != "" && *subName == "":
			return fmt.Errorf("请用 --name 指定订阅中的节点名称；可用 sub nodes %s 查看", *sub)
		case *sub != "":
			ed.Sub = &engine.SubRef{Sub: *sub, Name: *subName}
		case *file != "":
			if ed.Proxy, err = readFragment(*file); err != nil {
				return err
			}
		}

		ctx := context.Background()
		// 不预先连接 Docker：只有改的是使用中节点的连接时才需要，由引擎按需连接。
		eng, st, err := a.open(ctx, false)
		if err != nil {
			return err
		}
		if len(manual) > 0 {
			n, err := st.Node(id)
			if err != nil {
				return err
			}
			p := maps.Clone(n.Proxy)
			if manual["type"] {
				p["type"] = *typ
			}
			if manual["server"] {
				p["server"] = strings.TrimSpace(*server)
			}
			if manual["port"] {
				p["port"] = *port
			}
			if manual["username"] {
				if *username == "" {
					delete(p, "username")
				} else {
					p["username"] = *username
				}
			}
			if manual["password-file"] {
				b, err := os.ReadFile(*passwordFile)
				if err != nil {
					return err
				}
				if pw := strings.TrimRight(string(b), "\r\n"); pw == "" {
					delete(p, "password")
				} else {
					p["password"] = pw
				}
			}
			ed.Proxy = p
		}
		if ed.Empty() {
			return usageErrorf(cmd, "未指定要修改的项")
		}
		res, err := eng.SetNode(ctx, id, ed)
		if err != nil {
			return err
		}
		for _, w := range append(res.Warnings, res.Notices()...) {
			fmt.Fprintln(a.errw, "提醒："+w)
		}
		if len(res.Changed) > 0 {
			fmt.Fprintf(a.out, "已修改节点 %s 的%s\n", id, strings.Join(res.Changed, "、"))
		}
		return nil
	}
	return cmd
}

// reportNode 打印刚登记的节点；首跳地址是自动解析出来的也一并说明。
func (a *app) reportNode(st *store.Store, id string) error {
	n, err := st.Node(id)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "已添加节点 %s（%s，%s:%d）\n", n.ID, n.Role, n.Server(), n.Port())
	if n.ConnectAuto {
		fmt.Fprintf(a.out, "服务器地址为域名，已在本机解析为 %s 并保存；地址变更后请执行 node resolve %s\n", n.ConnectIPv4, n.ID)
	}
	return nil
}

// pickSubNode 从订阅里定下一个节点，返回它的名称。先测一遍延迟：
// 中转默认用综合推荐的那个（终端里可以改选，非交互时直接采用）；落地决定出口，必须由人来选。
// landing 不为空时按"经节点再到这个落地"的整条链路测。
func (a *app) pickSubNode(ctx context.Context, subID, role, landing string) (string, error) {
	_, st, err := a.open(ctx, false)
	if err != nil {
		return "", err
	}
	sub, err := st.Sub(subID)
	if err != nil {
		return "", err
	}
	auto := role == model.RoleTransit
	if !a.interactive && !auto {
		return "", fmt.Errorf("请用 --name 指定订阅中的节点名称；可用 sub nodes %s 查看", subID)
	}
	delays, terr := a.testSub(ctx, subID, engine.DelayOptions{Landing: landing})
	if terr != nil {
		if !a.interactive {
			return "", fmt.Errorf("延迟测试失败，无法自动选择：%w；可用 --name 直接指定节点", terr)
		}
		fmt.Fprintf(a.errw, "延迟测试失败（%v），按已有记录列出\n", terr)
		delays = engine.SubDelays(sub)
		if landing != "" {
			if l, err := st.Node(landing); err == nil {
				delays = engine.ViaDelays(sub, l)
			}
		}
	}
	what := "延迟"
	if landing != "" {
		what = "经落地 " + landing + " 的链路延迟"
	}
	// 测试只更新延迟；已保存的速度参与综合推荐。没有速度结果时推荐的就是延迟最低的。
	best, hasBest, rec := engine.Best(delays)
	if !a.interactive {
		if !hasBest {
			return "", fmt.Errorf("订阅 %s 中没有可用的节点（按%s测试）；请用 sub refresh %s 刷新后重试，或用 --name 直接指定", subID, what, subID)
		}
		if rec {
			fmt.Fprintf(a.out, "按综合推荐选用订阅 %s 的节点 %s（%s，%s）\n", subID, best.Name, best.DelayText(), best.SpeedText())
		} else {
			fmt.Fprintf(a.out, "按%s选用订阅 %s 的节点 %s（%s）\n", what, subID, best.Name, best.DelayText())
		}
		return best.Name, nil
	}
	items, def := make([]string, len(delays)), -1
	now := time.Now()
	for i, d := range delays {
		items[i] = fmt.Sprintf("%-8s %-10s %s  (%s, %s)", d.DelayText(), speedText(d, now), nameText(d), d.Type, d.Server)
		if auto && hasBest && def < 0 && d.Name == best.Name {
			def = i
		}
	}
	title := fmt.Sprintf("订阅 %s 的节点（按综合推荐排序，延迟为%s）：", subID, what)
	switch {
	case def >= 0 && rec:
		title = fmt.Sprintf("订阅 %s 的节点（按综合推荐排序，延迟为%s；直接回车选用推荐的节点）：", subID, what)
	case def >= 0:
		title = fmt.Sprintf("订阅 %s 的节点（按综合推荐排序，延迟为%s；直接回车选用延迟最低的节点）：", subID, what)
	}
	i, err := a.choose(title, items, def)
	if err != nil {
		return "", err
	}
	return delays[i].Name, nil
}

// testSub 测一遍订阅里各节点的延迟。
func (a *app) testSub(ctx context.Context, subID string, opt engine.DelayOptions) ([]engine.NodeDelay, error) {
	eng, _, err := a.open(ctx, true)
	if err != nil {
		return nil, err
	}
	return eng.SubTest(ctx, subID, opt)
}

func (a *app) nodeListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "列出节点",
		Args:    noArgs,
		RunE: func(*cobra.Command, []string) error {
			_, st, err := a.open(context.Background(), false)
			if err != nil {
				return err
			}
			nodes, err := st.Nodes()
			if err != nil {
				return err
			}
			w := a.table()
			fmt.Fprintln(w, "节点\t角色\t类型\t服务器\t首跳地址\t预期出口\t时区\t来源\t备注")
			for _, n := range nodes {
				typ, _ := n.Proxy["type"].(string)
				src := "-"
				if n.Source != nil {
					src = n.Source.Sub + " / " + n.Source.Name
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s:%d\t%s\t%s\t%s\t%s\t%s\n", n.ID, n.Role, typ, n.Server(), n.Port(),
					orDash(n.ConnectIPv4), orDash(n.ExpectExitIP), orDash(n.TZ), src, orDash(n.Note))
			}
			return w.Flush()
		},
	}
}

// ---- gateway ----

func (a *app) gatewayCmd() *cobra.Command {
	return group("gateway", "网关容器",
		a.gatewayAddCmd(), a.gatewayListCmd(), a.noteCmd(engine.KindGateway, "网关", objGateway), a.gatewaySetTransitCmd(), a.gatewayUnsetTransitCmd(),
		a.gatewayUpCmd(), a.gatewayDownCmd(), a.gatewayRmCmd())
}

func (a *app) gatewaySetTransitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "set-transit <网关> <主用中转> [备用中转…]",
		Short: "设置网关的中转，可同时设置备用中转",
		Long: "设置网关的中转：网关已有中转时更换，不经中转时加上。其后列出的为备用中转，按顺序使用：主用不可用时自动切换，出口不变。\n" +
			"不经中转的槽位所用的网关（" + engine.DirectGatewayID + "、" + engine.DirectGatewayID + "-2 等）不能加中转。",
		Args: posArgs(2, -1),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
			if len(args) == 0 {
				return a.objectNames(cmd, objGateway), cobra.ShellCompDirectiveNoFileComp
			}
			return a.objectNames(cmd, objTransit), cobra.ShellCompDirectiveNoFileComp
		},
	}
	var topt engine.TransitOptions
	cmd.Flags().BoolVar(&topt.SkipChainCheck, "skip-check", false, "跳过中转到各槽位落地的连通性验证（默认验证，任一无法连通则不更换）")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		id, transits := args[0], args[1:]
		eng, _, err := a.open(ctx, true)
		if err != nil {
			return err
		}
		res, err := eng.SetGatewayTransits(ctx, id, transits, topt)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.out, "网关 %s 的中转已设为 %s", id, transits[0])
		if len(transits) > 1 {
			fmt.Fprintf(a.out, "（备用：%s；主用不可用时自动切换，出口不变）", strings.Join(transits[1:], "、"))
		}
		a.printTransitChange(res)
		return nil
	}
	return cmd
}

func (a *app) gatewayUnsetTransitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "unset-transit <网关>",
		Short:             "去掉网关的中转，各槽位直连自己的出口",
		Long:              "去掉网关的中转（连同备用中转），改为不经中转：各槽位直连自己的出口，出口不变。",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objGateway),
	}
	var topt engine.TransitOptions
	cmd.Flags().BoolVar(&topt.SkipChainCheck, "skip-check", false, "跳过网关直连各槽位落地的连通性验证（默认验证，任一无法连通则不去掉中转）")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		eng, _, err := a.open(ctx, true)
		if err != nil {
			return err
		}
		res, err := eng.UnsetGatewayTransit(ctx, args[0], topt)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.out, "网关 %s 已改为不经中转", args[0])
		a.printTransitChange(res)
		return nil
	}
	return cmd
}

// printTransitChange 接着“网关 X 的中转……”一句输出是否已生效与重新核对的结果。
func (a *app) printTransitChange(res engine.TransitChange) {
	switch {
	case !res.Reloaded:
		fmt.Fprintln(a.out, "；网关未运行，下次启动时生效")
	case len(res.Failed) > 0:
		fmt.Fprintf(a.out, "；已生效，但 %d 个槽位未通过出口核对（见上方提醒），请排查后重新执行 slot up\n", len(res.Failed))
	default:
		fmt.Fprintf(a.out, "；已生效，已重新核对 %d 个槽位的出口\n", len(res.Rechecked))
	}
}

func (a *app) gatewayListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "列出网关及其状态",
		Args:    noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			eng, _, err := a.open(ctx, true)
			if err != nil {
				return err
			}
			return a.printGateways(ctx, eng)
		},
	}
}

func (a *app) gatewayUpCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "up <网关>",
		Short:             "启动网关并应用配置",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objGateway),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, id := cmd.Context(), args[0]
			eng, _, err := a.open(ctx, true)
			if err != nil {
				return err
			}
			if err := eng.GatewayUp(ctx, id); err != nil {
				return err
			}
			fmt.Fprintf(a.out, "网关 %s 已就绪\n", id)
			return nil
		},
	}
}

func (a *app) gatewayDownCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "down <网关>",
		Short:             "停止网关",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objGateway),
	}
	force := cmd.Flags().Bool("force", false, "即使仍有运行中的槽位也停止（这些槽位将断网）")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		eng, _, err := a.open(ctx, true)
		if err != nil {
			return err
		}
		return eng.GatewayDown(ctx, args[0], *force)
	}
	return cmd
}

func (a *app) gatewayRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "rm <网关>",
		Short:             "删除网关",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objGateway),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			eng, _, err := a.open(ctx, true)
			if err != nil {
				return err
			}
			return eng.RemoveGateway(ctx, args[0])
		},
	}
}

func (a *app) gatewayAddCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <网关>",
		Short: "创建网关",
		Long:  "创建网关。未指定 --transit 时不经中转，各槽位直连自己的出口。",
		Args:  exactArgs(1),
	}
	g := model.Gateway{}
	var dns, echo, connect, backups multi
	fs := cmd.Flags()
	fs.Var(&backups, "backup", "备用中转，可重复指定，按顺序使用：主用不可用时核心自动切换，恢复后切回；出口由落地决定，不随之改变")
	fs.Var(&connect, "connect-url", "连通性检查使用的地址，可重复指定（默认为 Google 与 Cloudflare 的 204 地址）；出口探测前用于分段检查链路")
	fs.StringVar(&g.Transit, "transit", "", "中转节点；未指定时不经中转，各槽位直连自己的出口")
	fs.StringVar(&g.EgressNetwork, "egress-network", "", "出口所在的 Docker 网络（默认 <容器名前缀>-egress）；不存在时创建为普通 bridge 网络")
	fs.StringVar(&g.Pool, "pool", model.DefaultPool, "为各槽位分配 /30 网段的私有地址池")
	fs.Var(&dns, "dns", "核心使用的 DNS 服务器，可重复；主机部分必须是 IP（默认 "+model.DefaultDNS+"）")
	fs.Var(&echo, "echo-url", "出口 IP 探测地址，可重复（默认使用内置的几个公共地址）")
	fs.StringVar(&g.Image, "image", "", "网关镜像；默认使用集群的镜像设置")
	fs.StringVar(&g.LogLevel, "log-level", model.DefaultLogLevel, "核心日志级别：silent|error|warning|info|debug")
	fs.StringVar(&g.Note, "note", "", noteHelp)
	cmd.RunE = func(_ *cobra.Command, args []string) error {
		g.ID, g.DNS, g.EchoURLs, g.ConnectURLs, g.Backups = args[0], dns, echo, connect, backups
		g.Note = strings.TrimSpace(g.Note)
		eng, _, err := a.open(context.Background(), false)
		if err != nil {
			return err
		}
		if err := eng.AddGateway(g); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "已创建网关 %s\n", g.ID)
		return nil
	}
	return cmd
}

func (a *app) printGateways(ctx context.Context, eng *engine.Engine) error {
	sts, err := eng.GatewayStatuses(ctx)
	if err != nil {
		return err
	}
	w := a.table()
	fmt.Fprintln(w, "网关\t中转\t出口网络\t容器\t核心就绪\t配置最新\t槽位\t备注")
	for _, s := range sts {
		transit := orDash(s.Gateway.Transit)
		if n := len(s.Gateway.Backups); n > 0 {
			transit += fmt.Sprintf(" +%d 备用", n)
			if s.ActiveTransit != "" && s.ActiveTransit != s.Gateway.Transit {
				transit += "（当前 " + s.ActiveTransit + "）"
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.Gateway.ID, transit, s.Gateway.EgressNetwork,
			s.Container, yesNo(s.CoreReady), yesNo(s.ConfigCurrent), orDash(strings.Join(s.Slots, ",")), orDash(s.Gateway.Note))
	}
	return w.Flush()
}

// ---- slot ----

func (a *app) slotCmd() *cobra.Command {
	return group("slot", "工作槽位",
		a.slotAddCmd(), a.slotListCmd(), a.noteCmd(engine.KindSlot, "槽位", objSlot), a.slotSetCmd(), a.slotUpCmd(),
		a.slotStopCmd(), a.slotHoldCmd(), a.slotReleaseCmd(), a.slotRmCmd(), a.slotExecCmd(), a.enterCmd("enter"),
		a.slotMountsCmd(), a.slotMountCmd(), a.slotUnmountCmd(), a.slotSessionsCmd(), a.slotCheckCmd())
}

func (a *app) slotListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls", "status"},
		Short:   "列出槽位及其状态",
		Args:    noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			eng, _, err := a.open(ctx, true)
			if err != nil {
				return err
			}
			return a.printSlots(ctx, eng)
		},
	}
}

func (a *app) slotUpCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "up <槽位>",
		Short:             "启动槽位",
		Long:              "启动槽位：应用网关配置，检查链路，探测出口，启动 worker 并接线，然后在 worker 侧复测出口。",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSlot),
	}
	recreate := cmd.Flags().Bool("recreate", false, "worker 容器与当前配置不一致时删除并重建（容器内的进程将结束）")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx, id := cmd.Context(), args[0]
		eng, _, err := a.open(ctx, true)
		if err != nil {
			return err
		}
		opt := engine.UpOptions{Recreate: *recreate}
		if *recreate {
			opt.BeforeRecreate = func(ctx context.Context) error { return a.confirmInterrupt(ctx, eng, id, "重建 worker ") }
		}
		res, err := eng.SlotUp(ctx, id, opt)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.out, "槽位 %s 已就绪：出口 %s（已在 worker 侧复测）\n", id, res.ExitSummary())
		printExitMoved(a.out, id, res)
		return nil
	}
	return cmd
}

func (a *app) slotStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "stop <槽位>",
		Short:             "停止槽位",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSlot),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			eng, _, err := a.open(ctx, true)
			if err != nil {
				return err
			}
			if err := a.confirmInterrupt(ctx, eng, args[0], "停止槽位"); err != nil {
				return err
			}
			return eng.SlotStop(ctx, args[0])
		},
	}
}

func (a *app) slotHoldCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "hold <槽位>",
		Short:             "为槽位手动断网",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSlot),
	}
	reason := cmd.Flags().String("reason", "", "断网原因，记入状态")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx, id := cmd.Context(), args[0]
		eng, _, err := a.open(ctx, true)
		if err != nil {
			return err
		}
		if err := eng.SlotHold(ctx, id, *reason); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "槽位 %s 已断网；恢复时请先执行 slot release，再执行 slot up\n", id)
		return nil
	}
	return cmd
}

func (a *app) slotReleaseCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "release <槽位>",
		Short:             "解除槽位的手动断网",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSlot),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			eng, _, err := a.open(cmd.Context(), false)
			if err != nil {
				return err
			}
			if err := eng.SlotRelease(id); err != nil {
				return err
			}
			fmt.Fprintf(a.out, "已解除槽位 %s 的手动断网；请执行 slot up %s 重新接线\n", id, id)
			return nil
		},
	}
}

func (a *app) slotRmCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "rm <槽位>",
		Short:             "删除槽位",
		Long:              "删除槽位。默认保留该槽位的 HOME 与身份，以相同名称重新创建时沿用；加 --purge 一并删除。",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSlot),
	}
	purge := cmd.Flags().Bool("purge", false, "同时删除该槽位的 HOME 与身份（不可恢复）")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		eng, _, err := a.open(ctx, true)
		if err != nil {
			return err
		}
		return eng.SlotRemove(ctx, args[0], *purge)
	}
	return cmd
}

// slotSetCmd 修改已有槽位的配置。
func (a *app) slotSetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "set <槽位>",
		Short:             "修改槽位的配置",
		Long:              "修改已有槽位的配置，HOME、身份与名称不变。只修改指定的项，执行 slot up 后生效。",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSlot),
	}
	fs := cmd.Flags()
	landing := fs.String("landing", "", "改用该落地节点作为出口；槽位随即撤线，重新启动后出口 IP 改变")
	subExit := fs.String("sub", "", "改用订阅中的该节点作为出口（格式为 订阅:节点名），登记为该槽位专用的出口节点；槽位随即撤线")
	gateway := fs.String("gateway", "", "更换所属网关（是否经中转）；空字符串表示不经中转，使用不带中转的网关 "+engine.DirectGatewayID+"（不存在时创建）；槽位随即撤线")
	image := fs.String("image", "", "worker 镜像；空字符串表示使用集群的镜像设置")
	tz := fs.String("tz", "", "时区，例如 Asia/Shanghai；空字符串表示沿用落地的设置")
	lang := fs.String("lang", "", "LANG；空字符串表示沿用落地的设置")
	memory := fs.String("memory", "", "内存上限，例如 8g；0 表示不限")
	cpus := fs.Float64("cpus", 0, "CPU 上限（核数）；0 表示不限")
	pids := fs.Int64("pids", model.DefaultPidsLimit, "进程数上限")
	fakeDMI := fs.Bool("fake-dmi", false, "以该槽位身份中的机型信息覆盖 DMI；--fake-dmi=false 关闭")
	fakeProc := fs.Bool("fake-proc", false, "使 /proc/cpuinfo 与 /proc/meminfo 按限额显示；--fake-proc=false 关闭")
	gitRO := fs.Bool("git-readonly", false, "将挂载的目录本身及其下一级目录中的 .git 以只读方式挂载，防止槽内改写 Git 钩子与配置后在宿主上执行代码；槽内无法提交；--git-readonly=false 关闭")
	valueKind(fs, "sub", "subref")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx, id := cmd.Context(), args[0]
		var ed engine.SlotEdit
		var perr error
		cmd.Flags().Visit(func(f *pflag.Flag) {
			switch f.Name {
			case "landing":
				ed.Landing = landing
			case "sub":
				if ed.ExitSub, perr = parseSubRef(*subExit); perr == nil && ed.ExitSub == nil {
					perr = errors.New("--sub 的格式应为 订阅:节点名")
				}
			case "gateway":
				ed.Gateway = gateway
			case "image":
				ed.Image = image
			case "tz":
				ed.TZ = tz
			case "lang":
				ed.Lang = lang
			case "memory":
				n, err := model.ParseBytes(*memory)
				if err != nil {
					perr = err
				}
				ed.MemoryBytes = &n
			case "cpus":
				ed.CPUs = cpus
			case "pids":
				ed.PidsLimit = pids
			case "fake-dmi":
				ed.FakeDMI = fakeDMI
			case "fake-proc":
				ed.FakeProc = fakeProc
			case "git-readonly":
				ed.GitReadOnly = gitRO
			}
		})
		if perr != nil {
			return perr
		}
		if ed.Empty() {
			return usageErrorf(cmd, "未指定要修改的项")
		}
		eng, _, err := a.open(ctx, true)
		if err != nil {
			return err
		}
		_, warnings, err := eng.SetSlot(ctx, id, ed)
		if err != nil {
			return err
		}
		for _, w := range warnings {
			fmt.Fprintln(a.errw, "提醒："+w)
		}
		fmt.Fprintf(a.out, "已保存槽位 %s 的配置；执行 slot up %s 后生效，提示 worker 与当前配置不一致时加 --recreate\n", id, id)
		return nil
	}
	return cmd
}

// slotMountCmd 把一个宿主目录以相同的路径加进槽位的挂载。
func (a *app) slotMountCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mount <槽位> <宿主目录>",
		Short: "为槽位添加挂载的目录（槽内路径相同）",
		Args:  exactArgs(2),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
			switch len(args) {
			case 0:
				return a.objectNames(cmd, objSlot), cobra.ShellCompDirectiveNoFileComp
			case 1:
				return nil, cobra.ShellCompDirectiveFilterDirs
			}
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(_ *cobra.Command, args []string) error {
			id := args[0]
			dir, err := engine.ExpandHome(args[1])
			if err != nil {
				return err
			}
			if dir, err = filepath.Abs(dir); err != nil {
				return err
			}
			eng, _, err := a.open(context.Background(), false)
			if err != nil {
				return err
			}
			if err := eng.SlotAddWorkspace(id, dir); err != nil {
				return err
			}
			fmt.Fprintf(a.out, "已将 %s 添加到槽位 %s 的挂载（槽内路径相同）；运行中的 worker 需执行 slot up %s --recreate 后生效\n", dir, id, id)
			return nil
		},
	}
}

// slotMountsCmd 列出槽位的挂载。
func (a *app) slotMountsCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "mounts <槽位>",
		Short:             "列出槽位挂载的目录",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSlot),
		RunE: func(_ *cobra.Command, args []string) error {
			_, st, err := a.open(context.Background(), false)
			if err != nil {
				return err
			}
			sl, err := st.Slot(args[0])
			if err != nil {
				return err
			}
			w := a.table()
			fmt.Fprintln(w, "宿主目录\tworker 内路径\t只读")
			for _, m := range sl.Mounts {
				fmt.Fprintf(w, "%s\t%s\t%s\n", m.Source, m.Target, yesNo(m.ReadOnly))
			}
			if err := w.Flush(); err != nil {
				return err
			}
			if sl.GitReadOnly {
				fmt.Fprintln(a.out, ".git 只读：已开启。读写挂载的目录本身及其下一级目录中的 .git 以只读方式挂载（只包括创建 worker 时已存在的）")
			}
			return nil
		},
	}
}

// slotUnmountCmd 从槽位的挂载里去掉一项。
func (a *app) slotUnmountCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "unmount <槽位> <worker 内路径>",
		Short:             "移除槽位挂载的目录",
		Args:              exactArgs(2),
		ValidArgsFunction: a.completeMountTargets,
		RunE: func(_ *cobra.Command, args []string) error {
			id, target := args[0], args[1]
			eng, _, err := a.open(context.Background(), false)
			if err != nil {
				return err
			}
			if err := eng.SlotRemoveMount(id, target); err != nil {
				return err
			}
			fmt.Fprintf(a.out, "已移除槽位 %s 的挂载 %s；运行中的 worker 需执行 slot up %s --recreate 后生效\n", id, target, id)
			return nil
		},
	}
}

func (a *app) slotAddCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <槽位>",
		Short: "创建槽位",
		Long:  "创建槽位。出口二选一：--landing 落地，或 --sub 订阅:节点名；--gateway 决定是否经中转。",
		Args:  exactArgs(1),
	}
	s := model.Slot{UID: os.Getuid(), GID: os.Getgid()}
	var mounts, envs multi
	fs := cmd.Flags()
	subExit := fs.String("sub", "", "以订阅中的该节点作为出口（格式为 订阅:节点名），登记为该槽位专用的出口节点 <槽位>-exit。出口地址为多人共用；节点固定，不自动更换")
	direct := fs.String("direct", "", "同 --sub（旧写法）")
	fs.StringVar(&s.Gateway, "gateway", "", "所属网关，决定是否经中转；未指定时不经中转，使用不带中转的网关 "+engine.DirectGatewayID+"（不存在时创建）")
	fs.StringVar(&s.Landing, "landing", "", "以该落地节点作为出口")
	fs.StringVar(&s.Image, "image", "", "worker 镜像；默认使用集群的镜像设置")
	fs.StringVar(&s.Shell, "shell", model.DefaultShell, "worker 内的登录 shell")
	fs.Var(&mounts, "mount", "挂载，格式为 宿主目录[:容器路径[:ro]]，可重复指定；仅指定宿主目录时 worker 内使用相同路径，相对路径按当前目录解析，~/ 开头的按主目录解析")
	fs.Var(&envs, "env", "额外的环境变量，格式为 名=值，可重复指定；不允许设置代理变量")
	fs.StringVar(&s.TZ, "tz", "", "时区，例如 Asia/Shanghai；未指定时沿用落地的设置")
	fs.StringVar(&s.Lang, "lang", "", "LANG；未指定时沿用落地的设置，均未设置时为 "+model.DefaultLang)
	memory := fs.String("memory", "", "内存上限，例如 8g")
	fs.Float64Var(&s.CPUs, "cpus", 0, "CPU 上限（核数）")
	fs.Int64Var(&s.PidsLimit, "pids", model.DefaultPidsLimit, "进程数上限")
	var opt engine.SlotOptions
	fs.StringVar(&opt.Hostname, "hostname", "", "hostname；未指定时按“用户名-机型”生成并保存")
	fs.StringVar(&opt.User, "user", "", "worker 内的用户名；默认为 user")
	fs.BoolVar(&s.FakeDMI, "fake-dmi", false, "以该槽位身份中的机型信息覆盖 DMI（默认将 DMI 屏蔽为空）")
	fs.BoolVar(&s.FakeProc, "fake-proc", false, "使 /proc/cpuinfo 与 /proc/meminfo 按 --cpus、--memory 的限额显示（静态内容，不随用量变化）；指定 --cpus 时同时将容器绑定到前 N 个核")
	fs.BoolVar(&s.GitReadOnly, "git-readonly", false, "将挂载的目录本身及其下一级目录中的 .git 以只读方式挂载，防止槽内改写 Git 钩子与配置后在宿主上执行代码；槽内无法提交")
	fs.BoolVar(&s.TmuxBridge, "tmux-bridge", false, "开启宿主 tmux 桥接：槽内的 Claude 可经 tmux-mcp 操作宿主上该槽位专用的 tmux（宿主上的命令不受该槽位的网络限制）")
	fs.StringVar(&s.TmuxTools, "tmux-tools", "", "桥接开放的工具范围，格式为 deny:项,项 或 allow:项,项；默认为 "+model.DefaultTmuxTools)
	fs.StringVar(&s.TmuxMode, "tmux-mode", "", tmuxModeHelp)
	valueKind(fs, "tmux-mode", "tmux-mode")
	fs.StringVar(&s.Note, "note", "", noteHelp)
	valueKind(fs, "sub", "subref")
	_ = fs.MarkHidden("direct") // 旧写法仍可使用，帮助与补全中不再列出
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		s.ID, s.Note = args[0], strings.TrimSpace(s.Note)
		if *subExit != "" && *direct != "" {
			return errors.New("--sub 与 --direct 只能使用一个（--direct 是 --sub 的旧写法）")
		}
		if *direct != "" {
			subExit = direct
		}
		sub, err := parseSubRef(*subExit)
		if err != nil {
			return err
		}
		if (sub == nil) == (s.Landing == "") {
			if sub != nil {
				return errors.New("--landing 与 --sub 只能使用一个")
			}
			return usageErrorf(cmd, "须用 --landing 指定落地，或用 --sub 指定订阅中的节点")
		}
		if s.MemoryBytes, err = model.ParseBytes(*memory); err != nil {
			return err
		}
		if (s.TmuxMode != "" || s.TmuxTools != "") && !s.TmuxBridge {
			return usageErrorf(cmd, "--tmux-mode 与 --tmux-tools 须与 --tmux-bridge 同时使用")
		}
		if s.TmuxMode == model.TmuxRead && s.TmuxTools != "" {
			return fmt.Errorf("只读权限的工具范围固定为 %s，不能另行指定 --tmux-tools", model.TmuxReadTools)
		}
		for _, m := range mounts {
			parts := strings.Split(m, ":")
			if len(parts) > 3 || (len(parts) == 3 && parts[2] != "ro" && parts[2] != "rw") {
				return fmt.Errorf("挂载 %q 的格式应为 宿主目录[:容器路径[:ro]]", m)
			}
			src, err := engine.ExpandHome(parts[0])
			if err != nil {
				return err
			}
			if src, err = filepath.Abs(src); err != nil {
				return err
			}
			// 只给宿主目录时，worker 内使用相同的路径。
			target := src
			if len(parts) >= 2 {
				target = parts[1]
			}
			s.Mounts = append(s.Mounts, model.Mount{Source: src, Target: target, ReadOnly: len(parts) == 3 && parts[2] == "ro"})
		}
		for _, kv := range envs {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				return fmt.Errorf("环境变量 %q 的格式应为 名=值", kv)
			}
			if s.Env == nil {
				s.Env = map[string]string{}
			}
			s.Env[k] = v
		}

		eng, _, err := a.open(context.Background(), false)
		if err != nil {
			return err
		}
		ctx := context.Background()
		gw, landing, undo, err := eng.PrepareExit(s.ID, s.Landing, sub, s.Gateway)
		if err != nil {
			return err
		}
		s.Gateway, s.Landing = gw, landing
		out, warnings, err := eng.AddSlot(ctx, s, opt)
		if err != nil {
			undo()
			return err
		}
		if sub != nil {
			warnings = append(warnings, engine.SubExitNotice)
		}
		for _, w := range warnings {
			fmt.Fprintf(a.errw, "提醒：%s\n", w)
		}
		fmt.Fprintf(a.out, "已创建槽位 %s（网关 %s，落地 %s，网段 %s）；请执行 slot up %s 启动\n", out.ID, out.Gateway, out.Landing, out.Subnet, out.ID)
		if out.TmuxBridge {
			fmt.Fprintf(a.errw, "%s桥接的权限为“%s”。\n", bridgeNotice, model.TmuxModeNames[out.EffectiveTmuxMode()])
		}
		return nil
	}
	return cmd
}

// bridgeNotice 在开启桥接时给出：这是一条信任边界，要让用户每次都看到。
const bridgeNotice = "提醒：已开启宿主 tmux 桥接。槽内经其执行的命令在宿主上运行，使用当前用户的权限与宿主网络，不受该槽位的网络限制，手动断网（hold）对其无效。"

// tmuxModeHelp 是桥接权限参数的说明。
const tmuxModeHelp = "宿主桥接的权限：read（只读：只能查看宿主的 tmux）、confirm（执行前确认：查看以外的每次操作在 Claude Code 中询问）、open（完全开放）；新开启时默认为 confirm"

// parseSubRef 解析 --sub 的取值“订阅:节点名”；为空时返回 nil。
func parseSubRef(s string) (*engine.SubRef, error) {
	if s == "" {
		return nil, nil
	}
	sub, name, ok := strings.Cut(s, ":")
	if !ok || sub == "" || name == "" {
		return nil, errors.New("--sub 的格式应为 订阅:节点名；节点名可用 sub nodes <订阅> 查看（按综合推荐排序）")
	}
	return &engine.SubRef{Sub: sub, Name: name}, nil
}

func (a *app) printSlots(ctx context.Context, eng *engine.Engine) error {
	sts, err := eng.SlotStatuses(ctx)
	if err != nil {
		return err
	}
	w := a.table()
	fmt.Fprintln(w, "槽位\t状态\t网关\t落地\t已验证出口\t出口归属\t验证时间\thostname\t备注")
	for _, s := range sts {
		at := "-"
		if !s.AppliedAt.IsZero() {
			at = s.AppliedAt.Local().Format("2006-01-02 15:04:05")
		}
		// 备注列先放用户写的备注，再放状态说明（断网原因、宿主桥接）。
		var notes []string
		for _, v := range []string{s.Slot.Note, s.HoldReason} {
			if v != "" {
				notes = append(notes, v)
			}
		}
		if s.Slot.TmuxBridge {
			b := "宿主桥接（" + model.TmuxModeNames[s.Slot.EffectiveTmuxMode()]
			if !s.TmuxAlive {
				b += "，tmux 未运行"
			}
			notes = append(notes, b+"）")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.Slot.ID, s.State, s.Slot.Gateway, s.Slot.Landing,
			orDash(s.ExitIP), orDash(s.ExitWhere), at, s.Identity.Hostname, orDash(strings.Join(notes, "；")))
	}
	return w.Flush()
}

// slotExecCmd 在槽内执行一条命令。槽位之后的内容原样作为命令，不再解析为参数，
// 因此命令自己的选项（如 ls -la）不必写在 -- 之后。命令运行多久由使用者决定，不设时限。
func (a *app) slotExecCmd() *cobra.Command {
	cmd := noTimeout(&cobra.Command{
		Use:               "exec <槽位> -- <命令> [参数…]",
		Short:             "在槽位中执行命令",
		ValidArgsFunction: a.completeArgs(objSlot),
		Args: func(cmd *cobra.Command, args []string) error {
			switch {
			case len(args) == 0:
				return usageErrorf(cmd, "缺少 <槽位>")
			case len(args) == 1 || (len(args) == 2 && args[1] == "--"):
				return usageErrorf(cmd, "缺少要执行的命令")
			}
			return nil
		},
	})
	cmd.Flags().SetInterspersed(false)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx, id, command := cmd.Context(), args[0], args[1:]
		if command[0] == "--" {
			command = command[1:]
		}
		eng, _, err := a.open(ctx, true)
		if err != nil {
			return err
		}
		if err := eng.RequireReady(ctx, id); err != nil {
			return err
		}
		res, err := eng.SlotExec(ctx, id, command)
		if err != nil {
			return err
		}
		fmt.Fprint(a.out, res.Stdout)
		fmt.Fprint(a.errw, res.Stderr)
		if res.ExitCode != 0 {
			return cmdExit(res.ExitCode)
		}
		return nil
	}
	return cmd
}
