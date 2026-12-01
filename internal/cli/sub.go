package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
)

// subCmd 管理订阅：远程的订阅地址，或者贴进来的订阅内容与分享链接。
func (a *app) subCmd() *cobra.Command {
	return group("sub", "订阅：远程订阅地址，或本地的订阅内容与分享链接",
		a.subAddCmd(), a.subListCmd(), a.subNodesCmd(), a.noteCmd(engine.KindSub, "订阅", objSub), a.subShowCmd(),
		a.subSetCmd(), a.subEnableCmd(true), a.subEnableCmd(false), a.subTestCmd(), a.subAutoTestCmd(),
		a.subReportCmd(), a.subRefreshCmd(), a.subRmCmd())
}

func (a *app) subEnableCmd(enabled bool) *cobra.Command {
	cmd := &cobra.Command{
		Use:               "enable <订阅>",
		Short:             "启用订阅",
		Long:              "启用订阅：恢复自动刷新与定期测试，节点重新出现在节点池中。",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSub),
	}
	if !enabled {
		cmd.Use = "disable <订阅>"
		cmd.Short = "停用订阅"
		cmd.Long = "停用订阅：不自动刷新、不参加定期测试，节点不出现在节点池中；仍可手动刷新与测试，已添加的节点不受影响。"
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		id := args[0]
		eng, _, err := a.open(cmd.Context(), false)
		if err != nil {
			return err
		}
		if err := eng.SubSetEnabled(id, enabled); err != nil {
			return err
		}
		if enabled {
			fmt.Fprintf(a.out, "已启用订阅 %s\n", id)
		} else {
			fmt.Fprintf(a.out, "已停用订阅 %s：不再自动刷新与定期测试，仍可手动刷新与测试；可执行 cc-cluster sub enable %s 恢复\n", id, id)
		}
		return nil
	}
	return cmd
}

func (a *app) subShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "show <订阅>",
		Short:             "输出远程订阅的地址或本地订阅的内容（含令牌或节点密码）",
		Long:              "输出远程订阅的地址或本地订阅的内容（含令牌或节点密码）。可重定向到文件，修改后用 sub set --url-file 或 --file 写回。",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSub),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, st, err := a.open(cmd.Context(), false)
			if err != nil {
				return err
			}
			s, err := st.Sub(args[0])
			if err != nil {
				return err
			}
			if s.Local() {
				fmt.Fprintln(a.out, strings.TrimRight(s.Content, "\n"))
			} else {
				fmt.Fprintln(a.out, s.URL)
			}
			return nil
		},
	}
}

func (a *app) subListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "列出订阅",
		Args:    noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, st, err := a.open(cmd.Context(), false)
			if err != nil {
				return err
			}
			subs, err := st.Subs()
			if err != nil {
				return err
			}
			w := a.table()
			fmt.Fprintln(w, "订阅\t来源\t节点数\t最近更新\t自动刷新\t状态\t备注")
			for _, s := range subs {
				source, every := "远程", engine.EveryText(s)
				if s.Local() {
					source, every = "本地", "-"
				}
				status := "正常"
				if s.LastError != "" {
					status = fmt.Sprintf("%s 刷新失败：%s", s.CheckedAt.Local().Format("01-02 15:04"), s.LastError)
				}
				if s.Off {
					status = "已停用；" + status
				}
				fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\t%s\t%s\n", s.ID, source, len(s.Proxies), s.FetchedAt.Local().Format("2006-01-02 15:04:05"), every, status, orDash(s.Note))
			}
			return w.Flush()
		},
	}
}

func (a *app) subNodesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "nodes <订阅>",
		Short:             "列出订阅中的节点（按综合推荐排序）",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSub),
	}
	landingID := cmd.Flags().String("landing", "", "显示经该落地测得的整条链路的结果（默认显示节点自身的结果）")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		id := args[0]
		_, st, err := a.open(cmd.Context(), false)
		if err != nil {
			return err
		}
		s, err := st.Sub(id)
		if err != nil {
			return err
		}
		lines, testedAt := engine.SubDelays(s), s.TestedAt
		test := "sub test " + id
		if *landingID != "" {
			landing, err := st.Node(*landingID)
			if err != nil {
				return err
			}
			lines, testedAt = engine.ViaDelays(s, landing), engine.ViaTestedAt(s, landing)
			test += " --landing " + landing.ID
		}
		w := a.table()
		fmt.Fprintln(w, "序号\t名称\t类型\t出口 IP\t延迟\t速度")
		now := time.Now()
		for i, d := range lines {
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\n", i+1, nameText(d), d.Type, exitIPText(d), d.DelayText(), speedText(d, now))
		}
		if err := w.Flush(); err != nil {
			return err
		}
		if testedAt.IsZero() {
			fmt.Fprintf(a.out, "尚未测试全部节点的延迟；可执行 %s 测试\n", test)
		} else {
			fmt.Fprintf(a.out, "延迟测试时间：%s；可执行 %s 重新测试\n", testedAt.Local().Format("2006-01-02 15:04:05"), test)
		}
		fmt.Fprintf(a.out, "按综合推荐排序；可执行 %s --speed %d 测试延迟最低的 %d 个节点的速度，每个节点最多下载 50 MB\n", test, engine.DefaultSpeedTop, engine.DefaultSpeedTop)
		return nil
	}
	return cmd
}

func (a *app) subTestCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "test <订阅>",
		Short:             "测试订阅中节点的延迟，可同时测试速度",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSub),
	}
	var opt engine.SpeedOptions
	var names multi
	fs := cmd.Flags()
	fs.StringVar(&opt.URL, "url", "", "延迟测试访问的地址（默认 "+engine.DefaultDelayURL+"）")
	fs.DurationVar(&opt.Timeout, "timeout", 0, "单个节点的超时时间，超时视为不可用（默认 5s，指定 --landing 时为 8s）")
	fs.StringVar(&opt.Network, "egress-network", "", "发起测试的 Docker 网络，应与网关的出口网络相同（默认 <容器名前缀>-egress）")
	fs.StringVar(&opt.Landing, "landing", "", "经该落地测试整条链路，用于选择中转：节点自身可用不代表能转发到落地")
	fs.IntVar(&opt.Top, "speed", 0, fmt.Sprintf("测试全部节点的延迟后，再测试延迟最低的 N 个节点的速度（最多 %d 个）；每个节点最多下载 50 MB、最长 10 秒", engine.MaxSpeedNodes))
	fs.Var(&names, "name", "只测试该节点的延迟与速度，可重复指定；不能与 --speed 同时使用")
	fs.StringVar(&opt.SpeedURL, "speed-url", "", "测速地址（默认 "+engine.DefaultSpeedURL+"，无法访问时改用 "+engine.FallbackSpeedURL+" 重测一次；指定后不再改用其他地址）")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx, id := cmd.Context(), args[0]
		opt.Names = names
		speed := opt.Top > 0 || len(names) > 0
		switch {
		case opt.Top < 0:
			return errors.New("--speed 须为正整数")
		case opt.Top > 0 && len(names) > 0:
			return errors.New("--speed 与 --name 不能同时使用")
		case opt.SpeedURL != "" && !speed:
			return errors.New("--speed-url 须与 --speed 或 --name 同时使用")
		}
		eng, _, err := a.open(ctx, true)
		if err != nil {
			return err
		}
		var delays []engine.NodeDelay
		start := time.Now()
		if speed {
			delays, err = eng.SubSpeedTest(ctx, id, opt)
		} else {
			delays, err = eng.SubTest(ctx, id, opt.DelayOptions)
		}
		if err != nil {
			return err
		}
		if len(names) > 0 {
			// 只测了指定的节点：只列出这些。
			want := map[string]bool{}
			for _, n := range names {
				want[n] = true
			}
			kept := delays[:0:0]
			for _, d := range delays {
				if want[d.Name] {
					kept = append(kept, d)
				}
			}
			delays = kept
		}
		w := a.table()
		fmt.Fprintln(w, "延迟\t速度\t名称\t类型\t出口 IP")
		ok, now := 0, time.Now()
		var failed []engine.NodeDelay
		for _, d := range delays {
			if d.Usable() {
				ok++
			}
			if d.Speed != nil && d.Speed.BPS == 0 && d.Speed.At.After(start) {
				failed = append(failed, d)
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", d.DelayText(), speedText(d, now), nameText(d), d.Type, exitIPText(d))
		}
		if err := w.Flush(); err != nil {
			return err
		}
		for _, d := range failed {
			fmt.Fprintf(a.out, "节点 %s 的测速地址无法访问：%s\n", d.Name, d.Speed.Error)
		}
		fmt.Fprintf(a.out, "%d 个节点中 %d 个可用", len(delays), ok)
		if opt.Landing != "" {
			fmt.Fprintf(a.out, "（经节点到落地 %s 的整条链路）", opt.Landing)
		}
		if best, has, rec := engine.Best(delays); rec {
			fmt.Fprintf(a.out, "；推荐：%s（延迟 %s，速度 %s）", best.Name, best.DelayText(), best.SpeedText())
		} else if has {
			fmt.Fprintf(a.out, "；延迟最低：%s（%s）", best.Name, best.DelayText())
		}
		fmt.Fprintln(a.out)
		return nil
	}
	return cmd
}

func (a *app) subReportCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "report <订阅>",
		Short:             "出口预评估：经订阅中的节点探测出口 IP 与时区，并查询第三方评估",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSub),
	}
	name := cmd.Flags().String("name", "", "订阅中的节点名称")
	var opt engine.ExitOptions
	cmd.Flags().StringVar(&opt.Network, "egress-network", "", "发起评估的 Docker 网络，应与网关的出口网络相同（默认 <容器名前缀>-egress）")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx, id := cmd.Context(), args[0]
		if *name == "" {
			return fmt.Errorf("请用 --name 指定订阅中的节点名称；可用 sub nodes %s 查看", id)
		}
		eng, _, err := a.open(ctx, true)
		if err != nil {
			return err
		}
		ev, err := eng.EvaluateSubExit(ctx, id, *name, opt)
		if err != nil {
			return err
		}
		pr := ev.Probe
		facts := []string{}
		for _, s := range []string{pr.Country, pr.TZ, pr.Org} {
			if s != "" {
				facts = append(facts, s)
			}
		}
		fmt.Fprintf(a.out, "节点 %s 的出口：%s", *name, pr.IP)
		if len(facts) > 0 {
			fmt.Fprintf(a.out, "（%s）", strings.Join(facts, "，"))
		}
		fmt.Fprintln(a.out)
		if len(pr.Seen) > 0 {
			fmt.Fprintf(a.out, "提醒：%s\n", engine.UnstableExitNotice(pr))
		}
		if ev.Report != nil {
			fmt.Fprintf(a.out, "出口评估（%s，%s 检测）：%s\n", strings.Join(ev.Report.Sources, "、"), ev.Report.CheckedAt.Local().Format("01-02 15:04"), engine.ExitReportSummary(*ev.Report))
		} else {
			fmt.Fprintf(a.out, "未获取到第三方评估：%s\n", ev.ReportError)
		}
		fmt.Fprintln(a.out, "24 小时内将该节点添加为落地时沿用以上结果；未指定 --tz 时采用以上时区")
		return nil
	}
	return cmd
}

func (a *app) subRefreshCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "refresh <订阅>",
		Short:             "刷新订阅",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSub),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, id := cmd.Context(), args[0]
			eng, _, err := a.open(ctx, false)
			if err != nil {
				return err
			}
			res, err := eng.SubRefresh(ctx, id)
			if err != nil {
				return err
			}
			a.printRefresh(id, res)
			return nil
		},
	}
}

func (a *app) subSetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "set <订阅>",
		Short:             "修改订阅的来源或自动刷新的间隔",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSub),
	}
	fs := cmd.Flags()
	urlFile := fs.String("url-file", "", urlFileHelp)
	file := fs.String("file", "", contentFileHelp)
	appendTo := fs.Bool("append", false, "将 --file 中的分享链接追加到本地订阅的现有内容之后，而非整体替换")
	every := fs.String("every", "", "远程订阅自动刷新的间隔，例如 12h、30m；off 表示关闭自动刷新。自动刷新仅在 cc-cluster web 或 cc-cluster watch 运行期间执行")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx, id := cmd.Context(), args[0]
		var interval time.Duration
		var err error
		if *every != "" && *every != "off" {
			if interval, err = time.ParseDuration(*every); err != nil || interval <= 0 {
				return fmt.Errorf("--every 的值 %q 无效，应为 12h、30m 等时间间隔，或 off", *every)
			}
		}
		eng, _, err := a.open(ctx, false)
		if err != nil {
			return err
		}
		if *urlFile != "" || *file != "" || *every == "" {
			in, err := a.subInput(*urlFile, *file, false)
			if err != nil {
				return err
			}
			in.Append = *appendTo
			res, err := eng.SubSet(ctx, id, in)
			if err != nil {
				return err
			}
			a.printRefresh(id, res)
		}
		if *every != "" {
			if err := eng.SubSetEvery(id, interval); err != nil {
				return err
			}
			if interval == 0 {
				fmt.Fprintf(a.out, "订阅 %s 的自动刷新已关闭\n", id)
			} else {
				fmt.Fprintf(a.out, "订阅 %s 已设为每 %s 自动刷新（仅在 cc-cluster web 或 cc-cluster watch 运行期间执行）\n", id, interval)
			}
		}
		return nil
	}
	return cmd
}

func (a *app) subAutoTestCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "auto-test [间隔|off]",
		Short:             "定期测试订阅节点的间隔，例如 1h、6h；off 表示关闭；不带参数时显示当前设置",
		Args:              posArgs(0, 1),
		ValidArgsFunction: words(cobra.CompletionWithDesc("off", "关闭定期测试")),
		RunE: func(cmd *cobra.Command, args []string) error {
			eng, _, err := a.open(cmd.Context(), false)
			if err != nil {
				return err
			}
			v := ""
			if len(args) > 0 {
				v = args[0]
			}
			switch v {
			case "":
			case "off":
				if err := eng.SetSubTestEvery(0); err != nil {
					return err
				}
			default:
				every, err := time.ParseDuration(v)
				if err != nil || every <= 0 {
					return fmt.Errorf("间隔 %q 无效，应为 1h、6h 等时间间隔，或 off", v)
				}
				if err := eng.SetSubTestEvery(every); err != nil {
					return err
				}
			}
			if every := eng.SubTestEvery(); every > 0 {
				fmt.Fprintf(a.out, "定期测试：%s测试一次各订阅全部节点的延迟，出口 IP 每个节点每天至多取一次；仅在 cc-cluster web 或 cc-cluster watch 运行期间执行\n", engine.SubTestEveryText(every))
			} else {
				fmt.Fprintln(a.out, "定期测试：已关闭；可执行 cc-cluster sub auto-test 1h 开启")
			}
			return nil
		},
	}
}

func (a *app) subRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "rm <订阅>",
		Short:             "删除订阅",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSub),
		RunE: func(cmd *cobra.Command, args []string) error {
			eng, _, err := a.open(cmd.Context(), false)
			if err != nil {
				return err
			}
			return eng.SubRemove(args[0])
		},
	}
}

func (a *app) subAddCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <订阅>",
		Short: "添加订阅",
		Long:  "添加订阅。远程订阅用 --url-file 指定保存地址的文件，本地订阅用 --file 指定内容；都未指定时在终端中询问订阅地址。",
		Args:  exactArgs(1),
	}
	urlFile := cmd.Flags().String("url-file", "", urlFileHelp)
	file := cmd.Flags().String("file", "", contentFileHelp)
	note := cmd.Flags().String("note", "", noteHelp)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		in, err := a.subInput(*urlFile, *file, true)
		if err != nil {
			return err
		}
		return a.addSub(cmd.Context(), args[0], strings.TrimSpace(*note), in)
	}
	return cmd
}

const (
	urlFileHelp     = "远程订阅：保存订阅地址的文件（地址通常包含令牌，不通过命令行参数传递）"
	contentFileHelp = "本地订阅：保存订阅内容的文件，内容为每行一个分享链接（ss、vmess、vless、trojan、hysteria2、socks5、http），或 base64 订阅、Clash 配置；- 表示从标准输入读取"
)

// subInput 按参数读出订阅的来源。两个文件都没给时：askURL 为真就问（或从标准输入读一行）订阅地址，否则报错。
func (a *app) subInput(urlFile, file string, askURL bool) (in engine.SubInput, err error) {
	switch {
	case urlFile != "" && file != "":
		return in, errors.New("--url-file 与 --file 不能同时使用")
	case urlFile != "":
		b, err := os.ReadFile(urlFile)
		if err != nil {
			return in, err
		}
		in.URL = strings.TrimSpace(string(b))
	case file == "-":
		if a.in == nil {
			return in, errors.New("标准输入不可用")
		}
		b, err := io.ReadAll(io.LimitReader(a.in, engine.MaxSubContent+1))
		if err != nil {
			return in, err
		}
		in.Content = string(b)
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			return in, err
		}
		in.Content = string(b)
	case !askURL:
		return in, errors.New("请用 --url-file 指定新的订阅地址，或用 --file 指定新的订阅内容")
	case a.interactive:
		if in.URL, err = a.askSecret("订阅地址"); err != nil {
			return in, err
		}
	default:
		if in.URL, err = a.readLine(); err != nil {
			return in, errors.New("未提供订阅地址：请用 --url-file 指定地址，或用 --file 指定订阅内容")
		}
	}
	return in, nil
}

// addSub 登记订阅并报告结果。拉取远程订阅是本机直接访问订阅服务器。
func (a *app) addSub(ctx context.Context, id, note string, in engine.SubInput) error {
	eng, _, err := a.open(ctx, false)
	if err != nil {
		return err
	}
	if in.URL != "" {
		fmt.Fprintln(a.errw, "正在获取订阅…")
	}
	s, err := eng.SubAdd(ctx, id, note, in)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "已添加订阅 %s：%d 个节点%s。可用 sub nodes %s 查看节点，用 node add <节点> --role transit --sub %s 添加为节点\n", id, len(s.Proxies), skippedText(s.Skipped), id, id)
	return nil
}

// nameText 是节点名称；综合推荐的第一个注明“推荐”。
func nameText(d engine.NodeDelay) string {
	if d.Recommended {
		return d.Name + "（推荐）"
	}
	return d.Name
}

// exitIPText 是节点最近取得的出口 IP（测试延迟或出口预评估时取得）；没有时为 -。
func exitIPText(d engine.NodeDelay) string {
	if x := d.LatestExit(); x != nil {
		return x.IP
	}
	return "-"
}

// speedText 是速度；超过 24 小时的注明“结果较旧”。
func speedText(d engine.NodeDelay, now time.Time) string {
	if d.Speed != nil && engine.Stale(d.Speed.At, now) {
		return d.SpeedText() + "（结果较旧）"
	}
	return d.SpeedText()
}

func skippedText(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("（另有 %d 行无法解析：协议不受支持或格式有误）", n)
}

// printRefresh 报告刷新或修改订阅之后的结果。
func (a *app) printRefresh(id string, res engine.RefreshResult) {
	fmt.Fprintf(a.out, "订阅 %s 共 %d 个节点%s\n", id, res.Total, skippedText(res.Skipped))
	if len(res.Updated) > 0 {
		fmt.Fprintf(a.out, "已更新的节点：%s\n", strings.Join(res.Updated, "、"))
	}
	if len(res.Renamed) > 0 {
		fmt.Fprintf(a.out, "在订阅中已改名并已同步的节点：%s\n", strings.Join(res.Renamed, "、"))
	}
	if len(res.Missing) > 0 {
		fmt.Fprintf(a.out, "订阅中已不存在、保持不变的节点：%s\n", strings.Join(res.Missing, "、"))
	}
	for _, s := range res.Notices() {
		fmt.Fprintln(a.errw, "提醒："+s)
	}
}
