package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
)

// claudeInstallers 是在槽内安装 Claude Code 的方式，第一个为默认。两者装的是同一个原生二进制，
// 都放在当前用户的 HOME 中（~/.local/bin/claude），之后由 Claude Code 自行更新。
// 槽内的用户无权写入 /usr/local，npm 的全局前缀先设为 ~/.local（写入 HOME 中的 .npmrc），
// 否则安装与之后的自动更新都会因权限失败。
var claudeInstallers = []struct{ label, script string }{
	{"npm（npm install -g @anthropic-ai/claude-code）",
		`npm config set prefix "$HOME/.local" && npm install -g @anthropic-ai/claude-code@latest`},
	{"官方安装脚本（curl -fsSL https://claude.ai/install.sh | bash）",
		"curl -fsSL https://claude.ai/install.sh | bash"},
}

// enterRequest 是一次"进入槽位"的全部输入。
type enterRequest struct {
	Slot string
	// Dir 是宿主上的目录，已经是绝对路径。
	Dir string
	// DirGiven 表示目录是使用者明确给出的；没给时 Dir 是当前目录，挂不进去就改进默认目录。
	DirGiven bool
	// MountRoot 非空时，目录不在挂载范围内就挂这一级；为空则询问（或在 Yes 时挂 Dir 本身）。
	MountRoot string
	Yes       bool
	// Claude 为 true 时启动 claude，否则打开登录 shell；Command 非空时执行它。
	Claude  bool
	Command []string
}

// splitEnterArgs 拆出 enter / claude 命令开头的位置参数：[槽位] [目录]。
// 槽位 ID 里不会有斜杠和点，所以带斜杠或以点开头的那个是目录。
func splitEnterArgs(args []string) (slot, dir string, rest []string, err error) {
	i := 0
	for ; i < len(args) && i < 2 && !strings.HasPrefix(args[i], "-"); i++ {
		v := args[i]
		isPath := strings.ContainsRune(v, filepath.Separator) || strings.HasPrefix(v, ".") || strings.HasPrefix(v, "~")
		switch {
		case isPath && dir == "":
			dir = v
		case !isPath && slot == "" && dir == "":
			slot = v
		default:
			return "", "", nil, fmt.Errorf("无法识别参数 %q，用法为 [槽位] [目录]", v)
		}
	}
	return slot, dir, args[i:], nil
}

// enterDetail 是 enter 与 claude 共用的说明。
const enterDetail = `槽位省略时：只有一个槽位就用它，否则列出来让你选。
目录省略时用当前目录；相对路径按当前目录解析。目录在 worker 内的路径与宿主相同。
目录已经在该槽的挂载范围内（包括是已挂载目录的子目录）时直接进入；
否则先把它（或你选的上级目录）加进挂载并重建 worker，HOME 保留，容器内正在运行的进程会结束。`

// enterCmd 是 enter 与 claude 命令：进入槽位的 shell，或直接启动 Claude Code。
// 要在槽内执行的命令写在 -- 之后。
func (a *app) enterCmd(name string) *cobra.Command {
	// 有终端时进程被 docker 命令行替换，没有终端时作为子进程运行到槽内的命令结束：都不设时限。
	cmd := noTimeout(&cobra.Command{
		Use:               name + " [槽位] [目录] [-- 命令 …]",
		Short:             "进入槽位的 shell；目录默认为当前目录，不在挂载范围内时提示挂载",
		Args:              posArgs(0, -1),
		ValidArgsFunction: a.completeEnter,
	})
	if name == "claude" {
		cmd.Use = name + " [槽位] [目录] [-- claude 的参数 …]"
		cmd.Short = "进入槽位并直接启动 Claude Code（首次使用时提示在槽内安装）"
	}
	cmd.Long = cmd.Short + "\n\n" + enterDetail
	req := enterRequest{Claude: name == "claude"}
	cmd.Flags().StringVar(&req.MountRoot, "mount", "", "目录不在该槽位的挂载范围内时，挂载指定的目录（该目录本身或其上级目录）；未指定时询问")
	cmd.Flags().BoolVar(&req.Yes, "yes", false, "不询问，需要时直接挂载并重建 worker")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		var command []string
		if n := cmd.ArgsLenAtDash(); n >= 0 {
			args, command = args[:n], args[n:]
		}
		slot, dir, rest, err := splitEnterArgs(args)
		if err != nil {
			return usageErrorf(cmd, "%v", err)
		}
		req.Slot, req.Command = slot, append(rest, command...)

		req.DirGiven = dir != ""
		if dir == "" {
			dir = "."
		}
		if req.Dir, err = filepath.Abs(dir); err != nil {
			return err
		}
		if req.MountRoot != "" {
			if req.MountRoot, err = filepath.Abs(req.MountRoot); err != nil {
				return err
			}
		}
		return a.enter(cmd.Context(), req)
	}
	return cmd
}

// pickSlot 在没有指定槽位时决定用哪一个。
func (a *app) pickSlot(ctx context.Context, eng *engine.Engine, title string) (string, error) {
	sts, err := eng.SlotStatuses(ctx)
	if err != nil {
		return "", err
	}
	switch {
	case len(sts) == 0:
		return "", errors.New("暂无槽位；请先用 slot add 创建（或执行不带参数的 cc-cluster 并按提示操作）")
	case len(sts) == 1:
		return sts[0].Slot.ID, nil
	case !a.interactive:
		return "", errors.New("存在多个槽位，请指定槽位")
	}
	items := make([]string, len(sts))
	for i, s := range sts {
		items[i] = fmt.Sprintf("%-12s %-8s 落地 %s  出口 %s", s.Slot.ID, s.State, s.Slot.Landing, orDash(s.ExitIP))
	}
	i, err := a.choose(title, items, -1)
	if err != nil {
		return "", err
	}
	return sts[i].Slot.ID, nil
}

// enter 进入槽位：必要时挂载目录、重建并启动 worker，然后把终端交给容器里的程序。
func (a *app) enter(ctx context.Context, req enterRequest) error {
	eng, st, err := a.open(ctx, true)
	if err != nil {
		return err
	}
	if req.Slot == "" {
		if req.Slot, err = a.pickSlot(ctx, eng, "选择要进入的槽位："); err != nil {
			return err
		}
	}
	sl, err := st.Slot(req.Slot)
	if err != nil {
		return err
	}
	ident, _, err := st.Identity(req.Slot)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(req.Dir); err != nil {
		return fmt.Errorf("目录 %s 不可用：%w", req.Dir, err)
	} else if !fi.IsDir() {
		return fmt.Errorf("%s 不是目录", req.Dir)
	}
	status, err := eng.SlotStatus(ctx, req.Slot)
	if err != nil {
		return err
	}

	inside, mounted := model.ContainerPath(sl.Mounts, req.Dir)
	candidates := eng.WorkspaceCandidates(req.Dir, ident.Home())
	if !mounted && !req.DirGiven && len(candidates) == 0 {
		// 没有指定目录，当前目录又挂不进去（比如就在主目录里）：进到第一个挂载目录，没有挂载就是 HOME。
		inside, mounted = model.DefaultDir(sl.Mounts, ident.Home()), true
	}
	remounted := false
	if !mounted {
		root, err := a.pickMountRoot(req, ident.Home(), candidates)
		if err != nil {
			return err
		}
		exists := status.State != engine.StateAbsent
		if exists && !req.Yes {
			if !a.interactive {
				return fmt.Errorf("目录 %s 不在槽位 %s 的挂载范围内；加 --yes 可直接挂载并重建 worker（容器内正在运行的进程将结束）", req.Dir, req.Slot)
			}
			ok, err := a.confirm(fmt.Sprintf("将 %s 挂载到槽位 %s 需要重建 worker：HOME 保留，容器内正在运行的进程将结束。是否继续？", root, req.Slot), false)
			if err != nil {
				return err
			}
			if !ok {
				return errCancelled
			}
		}
		if err := eng.SlotAddWorkspace(req.Slot, root); err != nil {
			return err
		}
		fmt.Fprintf(a.errw, "已将 %s 添加到槽位 %s 的挂载\n", root, req.Slot)
		remounted = true
		inside, _ = model.ContainerPath(model.AddWorkspace(sl.Mounts, root), req.Dir)
	}

	if remounted || status.State != engine.StateReady {
		if status.State == engine.StateHold {
			return fmt.Errorf("槽位 %s 已手动断网（%s）；确认后请先执行 slot release %s", req.Slot, orDash(status.HoldReason), req.Slot)
		}
		res, err := eng.SlotUp(ctx, req.Slot, engine.UpOptions{Recreate: remounted})
		if err != nil {
			return err
		}
		fmt.Fprintf(a.errw, "槽位 %s 已就绪：出口 %s\n", req.Slot, res.ExitSummary())
		printExitMoved(a.errw, req.Slot, res)
	}

	// 持续检测跟着后台的网页界面运行；人在终端里进入槽位时顺手确认它开着。
	a.ensureWeb()

	docker, err := exec.LookPath("docker")
	if err != nil {
		return errors.New("进入槽位需要 docker 命令行工具，PATH 中未找到")
	}
	worker := eng.WorkerContainer(req.Slot)
	if err := a.offerClaudeInstall(docker, worker, st, req); err != nil {
		return err
	}
	// 该目录有后台会话时先让使用者选择附加还是新建；给了 claude 的参数时按参数执行，不询问。
	attach := false
	if req.Claude && a.interactive && len(req.Command) == 0 && eng.HasClaudeJobs(req.Slot) {
		args, err := a.pickClaudeSession(inside, func() ([]engine.ClaudeSession, error) {
			return eng.ClaudeSessions(ctx, req.Slot, inside, false)
		})
		if err != nil {
			return err
		}
		req.Command, attach = args, len(args) > 0 && args[0] == "attach"
	}

	// 开启了宿主桥接：确保该槽的宿主 tmux 在运行（第一个 session 的工作目录就是这次进入的目录）。
	// 桥接起不来不妨碍进入槽位，只是槽内用不了 tmux 工具。
	bridged := false
	if sl.TmuxBridge {
		if _, err := eng.TmuxEnsure(ctx, req.Slot, req.Dir); err != nil {
			fmt.Fprintf(a.errw, "宿主 tmux 桥接不可用：%v\n", err)
		} else {
			bridged = true
			fmt.Fprintf(a.errw, "宿主 tmux 桥接已开启（权限：%s）：槽内经其执行的命令使用宿主的权限与网络（可执行 cc-cluster tmux %s 接入查看）\n", model.TmuxModeNames[sl.EffectiveTmuxMode()], req.Slot)
		}
	}

	var command []string
	switch {
	case req.Claude:
		command = append([]string{"claude"}, req.Command...)
		if bridged && !attach {
			// 只在这一次启动里告诉 Claude Code 有这个 MCP 服务器，不改它自己的配置文件。
			// 放在用户给的参数之后：这个选项可以带多个值，放在前面会把紧跟着的提示词也当成配置文件。
			// 附加的会话沿用它启动时的配置，claude attach 不接受这个选项。
			command = append(command, "--mcp-config", engine.TmuxMCPConfig)
		}
	case len(req.Command) > 0:
		command = req.Command
	default:
		command = []string{sl.Shell, "-l"}
	}
	if a.interactive {
		// 终端交给 docker 命令行处理，本进程留下来等它结束：终端断开时代为结束槽内由它启动的进程（见 engine.TerminalCommand）。
		wrapped, file := engine.TerminalCommand(command)
		args := append([]string{"exec", "-i", "-t", "-w", inside, worker}, wrapped...)
		sigs := make(chan os.Signal, 1)
		signal.Notify(sigs, syscall.SIGHUP, syscall.SIGTERM)
		defer signal.Stop(sigs)
		return runTerminal(docker, args, sigs, func(hangup bool) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_ = eng.EndTerminal(ctx, req.Slot, file, hangup)
		})
	}
	// 没有终端时（脚本、管道）作为子进程运行，输出照常转交。
	cmd := exec.CommandContext(ctx, docker, append([]string{"exec", "-i", "-w", inside, worker}, command...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, a.out, a.errw
	return childExit(cmd.Run())
}

// terminalGrace 是终端断开后等 docker 命令行自行退出的时间，超过后将其结束。
var terminalGrace = 5 * time.Second

// runTerminal 运行持有终端的 docker 命令行并等它结束，之后调用 end：正常结束时 hangup 为假；
// 先收到 sigs（终端断开或被要求结束）时 hangup 为真，随后等 docker 命令行退出，退出码为 129。
func runTerminal(docker string, args []string, sigs <-chan os.Signal, end func(hangup bool)) error {
	cmd := exec.Command(docker, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		end(false)
		return childExit(err)
	case <-sigs:
		end(true)
		select {
		case <-done:
		case <-time.After(terminalGrace):
			_ = cmd.Process.Kill()
			<-done
		}
		return cmdExit(128 + int(syscall.SIGHUP))
	}
}

// childExit 把子进程的结果换成命令的结果：以非零退出码结束时原样作为退出码。
func childExit(err error) error {
	var ee *exec.ExitError
	// 被信号终止时退出码为 -1，按普通错误处理。
	if errors.As(err, &ee) && ee.ExitCode() > 0 {
		return cmdExit(ee.ExitCode())
	}
	return err
}

// pickMountRoot 从 candidates（可以作为挂载根的目录，由近到远）里决定把哪一级挂进槽位。
func (a *app) pickMountRoot(req enterRequest, home string, candidates []string) (string, error) {
	if len(candidates) == 0 {
		return "", fmt.Errorf("目录 %s 不能挂载到槽位：该目录位于系统目录或数据目录内，是主目录、数据目录或 Docker socket 所在目录的上级目录，或将覆盖槽内的 HOME（%s）", req.Dir, home)
	}
	if req.MountRoot != "" {
		for _, c := range candidates {
			if c == filepath.Clean(req.MountRoot) {
				return c, nil
			}
		}
		return "", fmt.Errorf("--mount 指定的 %s 不是 %s 本身或其上级目录，或不允许挂载", req.MountRoot, req.Dir)
	}
	if req.Yes || !a.interactive || len(candidates) == 1 {
		return candidates[0], nil
	}
	items := make([]string, len(candidates))
	for i, c := range candidates {
		items[i] = c
		if i == 0 {
			items[i] += "（当前目录）"
		}
	}
	fmt.Fprintf(a.out, "目录 %s 不在槽位 %s 的挂载范围内。\n", req.Dir, req.Slot)
	i, err := a.choose("选择要挂载的目录（挂载上级目录后，进入其下的其他项目时无需再次重建）：", items, 0)
	if err != nil {
		return "", err
	}
	return candidates[i], nil
}

// offerClaudeInstall 在槽内还没有 Claude Code 时询问是否安装。
// 安装在 worker 里进行，下载经该槽绑定的出口；装进该槽的 HOME，随 HOME 持久化。
func (a *app) offerClaudeInstall(docker, worker string, st *store.Store, req enterRequest) error {
	if _, err := os.Lstat(filepath.Join(st.HomeDir(req.Slot), ".local", "bin", "claude")); err == nil {
		return nil
	}
	if !a.interactive {
		if req.Claude {
			return fmt.Errorf("槽位 %s 尚未安装 Claude Code；在终端中执行 cc-cluster claude %s 时将提示安装", req.Slot, req.Slot)
		}
		return nil
	}
	ok, err := a.confirm(fmt.Sprintf("槽位 %s 尚未安装 Claude Code。是否现在安装？（在槽内安装，经该槽位的出口下载）", req.Slot), req.Claude)
	if err != nil {
		return err
	}
	if !ok {
		if req.Claude {
			return errCancelled
		}
		return nil
	}
	items := make([]string, len(claudeInstallers))
	for i, m := range claudeInstallers {
		items[i] = m.label
	}
	i, err := a.choose("选择安装方式：", items, 0)
	if errors.Is(err, errCancelled) && !req.Claude {
		return nil // 进入 shell 时取消安装，照常进入
	}
	if err != nil {
		return err
	}
	cmd := exec.Command(docker, "exec", "-it", worker, "/bin/sh", "-lc", claudeInstallers[i].script)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("安装 Claude Code 失败：%w", err)
	}
	return nil
}

// claudeStates 是后台会话状态的名称，与 claude agents 的分组一致。
var claudeStates = map[string]string{
	"working": "运行中",
	"blocked": "等待输入",
	"done":    "已完成",
	"failed":  "失败",
	"stopped": "已停止",
}

// pickClaudeSession 在目录 dir（容器内路径）有后台会话时，让使用者选择新建会话、附加到其中一个或打开 agent view（claude agents），
// 返回传给 claude 的参数；新建时为空。list 列出该目录的会话，查询失败不妨碍进入，按新建处理。
func (a *app) pickClaudeSession(dir string, list func() ([]engine.ClaudeSession, error)) ([]string, error) {
	sessions, err := list()
	if err != nil {
		return nil, nil
	}
	var bg []engine.ClaudeSession
	for _, s := range sessions {
		if s.Background() {
			bg = append(bg, s)
		}
	}
	if len(bg) == 0 {
		return nil, nil
	}
	items := []string{"新建会话"}
	for _, s := range bg {
		name := s.Name
		if name == "" {
			name = s.ID
		}
		if r := []rune(name); len(r) > 40 {
			name = string(r[:39]) + "…"
		}
		state := claudeStates[s.State]
		if state == "" {
			state = s.State
		}
		items = append(items, fmt.Sprintf("附加到 %s（%s）", name, state))
	}
	items = append(items, "打开 agent view（claude agents）")
	fmt.Fprintf(a.out, "目录 %s 有 %d 个后台会话。\n", dir, len(bg))
	i, err := a.choose("选择操作：", items, 0)
	switch {
	case err != nil:
		return nil, err
	case i == 0:
		return nil, nil
	case i == len(items)-1:
		return []string{"agents", "--cwd", dir}, nil
	}
	return []string{"attach", bg[i-1].ID}, nil
}
