package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// tmuxCmd 管理槽位的宿主 tmux 桥接：开关、接入观察、结束。
func (a *app) tmuxCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tmux <槽位>",
		Short: "接入槽位的宿主 tmux；--on、--off 开启或关闭宿主桥接，--log 查看桥接记录，--kill 结束宿主 tmux",
		Long: `接入槽位的宿主 tmux；--on、--off 开启或关闭宿主桥接，--log 查看桥接记录，--kill 结束宿主 tmux。

不带参数时接入该槽位的宿主 tmux（未运行时先启动），用于观察或接管；分离方式与 tmux 相同（默认 Ctrl-b d）。

开启桥接后，槽内的 Claude 可经 tmux-mcp 操作宿主上专用的 tmux：其中的命令在宿主上执行，
使用当前用户的权限与宿主网络，不受该槽位的网络限制，手动断网（hold）对其无效。默认关闭，按槽位开启。

桥接的权限（--mode）：
  read     只读：只能列出与查看宿主的 tmux
  confirm  执行前确认：查看以外的每次操作在 Claude Code 中询问，跳过权限的模式下同样询问（新开启时的默认值）
  open     完全开放：调用前不额外询问
read 与 confirm 同时禁止 Claude 用 Bash 调用 tmux。权限与工具范围只约束槽内的 Claude Code，用于防止误操作，
不是安全边界：槽内的程序仍可直接用 tmux 命令连接该 socket。

桥接记录：Claude 经桥接进行的查看以外的每次操作（时间、工具、命令或按键、是否失败），由槽内写下，只作记录。`,
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSlot),
	}
	fs := cmd.Flags()
	on := fs.Bool("on", false, "开启该槽位的宿主 tmux 桥接，或修改其设置（下次 slot up --recreate 时生效）")
	off := fs.Bool("off", false, "关闭桥接（下次 slot up --recreate 时生效；不结束宿主上的 tmux）")
	kill := fs.Bool("kill", false, "结束该槽位的宿主 tmux，并终止其中所有 pane 内的程序")
	sock := fs.Bool("socket", false, "仅输出该槽位的 tmux socket 在宿主上的路径")
	log := fs.Bool("log", false, "列出最近的桥接记录")
	limit := fs.IntP("last", "n", 50, "与 --log 配合：列出最近的条数，0 表示全部")
	mode := fs.String("mode", "", "与 --on 配合："+tmuxModeHelp)
	tools := fs.String("tools", "", "与 --on 配合：对 Claude 开放的工具范围，格式为 deny:项,项 或 allow:项,项；默认为 "+model.DefaultTmuxTools)
	shell := fs.String("shell", "", "与 --on 配合：宿主 pane 中的 shell 类型 bash|zsh|fish；默认取自当前的 SHELL")
	yes := fs.Bool("yes", false, "与 --kill 配合：不询问")
	valueKind(fs, "shell", "shell-type")
	valueKind(fs, "mode", "tmux-mode")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx, id := cmd.Context(), args[0]
		n := 0
		for _, b := range []bool{*on, *off, *kill, *sock, *log} {
			if b {
				n++
			}
		}
		if n > 1 || ((*tools != "" || *shell != "" || *mode != "") && !*on) {
			return usageErrorf(cmd, "--on、--off、--log、--kill、--socket 只能使用一个；--mode、--tools 与 --shell 须与 --on 同时使用")
		}
		if cmd.Flags().Changed("last") && !*log {
			return usageErrorf(cmd, "--last 须与 --log 同时使用")
		}
		eng, st, err := a.open(ctx, false)
		if err != nil {
			return err
		}
		sl, err := st.Slot(id)
		if err != nil {
			return err
		}

		switch {
		case *sock:
			fmt.Fprintln(a.out, eng.TmuxSocket(id))
			return nil
		case *on, *off:
			out, err := eng.SetTmuxBridge(id, engine.TmuxSettings{On: *on, Mode: *mode, Tools: *tools, Shell: *shell})
			if err != nil {
				return err
			}
			if out.TmuxBridge {
				fmt.Fprintf(a.out, "槽位 %s 已开启宿主 tmux 桥接（权限：%s，工具范围 %s，shell %s）；执行 slot up %s --recreate 后生效\n",
					id, model.TmuxModeNames[out.EffectiveTmuxMode()], out.EffectiveTmuxTools(), out.TmuxShell, id)
				fmt.Fprintln(a.errw, bridgeNotice)
			} else {
				fmt.Fprintf(a.out, "槽位 %s 已关闭宿主 tmux 桥接；执行 slot up %s --recreate 后生效\n", id, id)
				if eng.TmuxAlive(ctx, id) {
					fmt.Fprintf(a.errw, "提醒：该槽位的宿主 tmux 仍在运行；不再需要时请执行 cc-cluster tmux %s --kill\n", id)
				}
			}
			return nil
		case *log:
			calls, err := eng.TmuxCalls(id, *limit)
			if err != nil {
				return err
			}
			if len(calls) == 0 {
				fmt.Fprintf(a.out, "槽位 %s 暂无桥接记录\n", id)
				return nil
			}
			w := a.table()
			fmt.Fprintln(w, "时间\t工具\tpane\t内容\t结果")
			for _, c := range calls {
				result := "成功"
				if c.Failed {
					result = "失败：" + c.Error
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", c.At.Local().Format("2006-01-02 15:04:05"), c.Tool, orDash(c.Pane),
					orDash(strings.Join(strings.Fields(c.Input), " ")), result)
			}
			return w.Flush()
		case *kill:
			if !eng.TmuxAlive(ctx, id) {
				fmt.Fprintf(a.out, "槽位 %s 的宿主 tmux 未运行\n", id)
				return nil
			}
			if !*yes {
				if !a.interactive {
					return errors.New("结束宿主 tmux 将终止其中所有 pane 内的程序；确认后请加 --yes")
				}
				ok, err := a.confirm(fmt.Sprintf("是否结束槽位 %s 的宿主 tmux？其中所有 pane 内正在运行的程序将被终止。", id), false)
				if err != nil {
					return err
				}
				if !ok {
					return errCancelled
				}
			}
			if err := eng.TmuxKill(ctx, id); err != nil {
				return err
			}
			fmt.Fprintf(a.out, "已结束槽位 %s 的宿主 tmux\n", id)
			return nil
		}

		if !sl.TmuxBridge {
			return fmt.Errorf("槽位 %s 未开启宿主 tmux 桥接；可执行 cc-cluster tmux %s --on 开启", id, id)
		}
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		if _, err := eng.TmuxEnsure(ctx, id, cwd); err != nil {
			return err
		}
		bin, argv, env, err := eng.TmuxAttach(id)
		if err != nil {
			return err
		}
		if !a.interactive {
			fmt.Fprintf(a.out, "宿主 tmux 正在运行。请在终端中执行以下命令接入：%s %s\n", bin, strings.Join(argv[1:], " "))
			return nil
		}
		// 终端交给 tmux：本进程被它替换。
		return syscall.Exec(bin, argv, env)
	}
	return cmd
}
