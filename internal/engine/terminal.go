package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// sessionIDRe 是 Claude Code 后台会话 ID 的写法；它作为参数传给 claude attach。
var sessionIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// 有终端的 enter、claude 经 docker exec -t 运行。客户端断开（关闭窗口、SSH 断开）时，
// 终端由 Docker 持有，容器内的进程收不到挂断信号，会一直留在槽内，正在执行的任务也会无人看管地继续。
// 因此容器内的命令经 TerminalCommand 包装后启动：记下它的进程号（docker exec -t 下它是会话首进程，
// 进程号就是会话号）；终端断开时 EndTerminal 向该会话中的进程发送 SIGHUP，效果与关闭普通终端相同。
// 用 setsid 脱离会话的进程（如 Claude Code 的后台服务与后台会话）不受影响。

// terminalWrapper 写下自己的进程号再 exec 成目标命令；写不了也照常执行。$0 是记录文件的路径。
const terminalWrapper = `echo $$ >"$0" 2>/dev/null; exec "$@"`

// TerminalCommand 返回包装后的命令与记录文件在容器内的路径（/tmp 下的隐藏文件，文件名随机）。
func TerminalCommand(cmd []string) ([]string, string) {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	file := "/tmp/." + hex.EncodeToString(b)
	return append([]string{"/bin/sh", "-c", terminalWrapper, file}, cmd...), file
}

// hangupScript 读出记录的会话号，删除记录文件，向该会话中的全部进程发送 SIGHUP（停止的进程随后收到 SIGCONT）。
// 会话号取 /proc/<pid>/stat 中 ")" 之后的第 4 个字段，不依赖 pkill，BusyBox 中同样可用。$1 是记录文件。
const hangupScript = `f=$1
sid=
read -r sid < "$f" 2>/dev/null
rm -f "$f"
case $sid in '' | *[!0-9]*) exit 0 ;; esac
for s in /proc/[0-9]*/stat; do
	line=
	read -r line < "$s" 2>/dev/null || continue
	p=${s#/proc/}
	p=${p%/stat}
	set -- ${line##*) }
	if [ "$4" = "$sid" ] || [ "$p" = "$sid" ]; then
		kill -HUP "$p" 2>/dev/null
		kill -CONT "$p" 2>/dev/null
	fi
done
exit 0
`

// EndTerminal 在有终端的会话结束后清理：hangup 为真（终端已断开）时先结束该会话中的进程，然后删除记录文件。
// 以槽位用户的身份执行，只能向该用户的进程发送信号。
func (e *Engine) EndTerminal(ctx context.Context, slot, file string, hangup bool) error {
	cmd := []string{"rm", "-f", file}
	if hangup {
		cmd = []string{"/bin/sh", "-c", hangupScript, "sh", file}
	}
	res, err := e.dk.Exec(ctx, e.WorkerContainer(slot), cmd, dockerapi.ExecOptions{})
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return &exitError{code: res.ExitCode, output: strings.TrimSpace(res.Stderr + res.Stdout)}
	}
	return nil
}

// ClaudeInstaller 是在槽内安装 Claude Code 的一种方式。
type ClaudeInstaller struct {
	ID     string // 网页与接口中使用的名称
	Label  string
	Script string // 在槽内以 sh -lc 执行
}

// ClaudeInstallers 是在槽内安装 Claude Code 的方式，第一个为默认。两者装的是同一个原生二进制，
// 命令都在 ~/.local/bin/claude（npm 的全局前缀设为 ~/.local，与官方脚本的位置相同）。
var ClaudeInstallers = []ClaudeInstaller{
	{"npm", "npm（npm install -g @anthropic-ai/claude-code）",
		`npm config set prefix "$HOME/.local" && npm install -g @anthropic-ai/claude-code@latest`},
	{"script", "官方安装脚本（curl -fsSL https://claude.ai/install.sh | bash）",
		"curl -fsSL https://claude.ai/install.sh | bash"},
}

// ClaudeInstalled 报告槽位的 HOME 中是否已安装 Claude Code。
func (e *Engine) ClaudeInstalled(slot string) bool {
	_, err := os.Lstat(filepath.Join(e.st.HomeDir(slot), ".local", "bin", "claude"))
	return err == nil
}

// 网页终端运行的内容。
const (
	TermClaude = "claude"
	TermShell  = "shell"
)

// TerminalRequest 是网页终端要运行的内容。
type TerminalRequest struct {
	// Dir 是 worker 内的目录，须在挂载的目录或 HOME 之内；为空时为默认目录（第一个挂载，没有挂载时为 HOME）。
	Dir  string
	Kind string // TermClaude 或 TermShell
	// Attach 是 Claude Code 后台会话的 ID：附加到它，而不是新建会话（Kind 为 TermClaude）。
	Attach string
	// Install 是 ClaudeInstaller.ID：尚未安装 Claude Code 时先以这种方式安装，再启动（Kind 为 TermClaude）。
	Install    string
	Rows, Cols int
}

// Terminal 是一个已启动的网页终端。
type Terminal struct {
	*dockerapi.TTY
	Slot string
	Dir  string
	// File 记录了会话号，结束时交给 EndTerminal（见 TerminalCommand）。
	File string
}

// StartTerminal 在已就绪的槽位中以终端方式启动 Claude Code 或登录 shell，不等它结束。
// ctx 只用于启动；之后终端一直可用，直到其中的程序结束或调用方关闭连接。
func (e *Engine) StartTerminal(ctx context.Context, slot string, req TerminalRequest) (*Terminal, error) {
	st, err := e.SlotStatus(ctx, slot)
	if err != nil {
		return nil, err
	}
	if st.State != StateReady {
		return nil, &Guided{
			Msg: fmt.Sprintf("槽位 %s 的状态为 %s，尚未就绪，无法打开终端", slot, st.State),
			CLI: fmt.Sprintf("；请先执行 slot up %s", slot),
			Web: "；请先启动槽位",
		}
	}
	sl := st.Slot
	home := st.Identity.Home()
	dir := req.Dir
	if dir == "" {
		dir = model.DefaultDir(sl.Mounts, home)
	}
	if !path.IsAbs(dir) {
		return nil, fmt.Errorf("目录 %s 不是绝对路径", dir)
	}
	dir = path.Clean(dir)
	if _, ok := model.HostPath(sl.Mounts, dir); !ok && dir != home && !strings.HasPrefix(dir, home+"/") {
		return nil, fmt.Errorf("目录 %s 不在槽位 %s 挂载的目录或 HOME 之内", dir, slot)
	}

	var command []string
	switch req.Kind {
	case TermShell:
		command = []string{sl.Shell, "-l"}
	case TermClaude:
		command = []string{"claude"}
		if req.Attach != "" {
			if !sessionIDRe.MatchString(req.Attach) {
				return nil, fmt.Errorf("会话 ID %q 无效", req.Attach)
			}
			command = append(command, "attach", req.Attach)
		} else if sl.TmuxBridge {
			// 开启了宿主桥接：确保宿主 tmux 在运行，与 cc-cluster claude 相同；起不来不妨碍打开终端，只是槽内用不了 tmux 工具。
			hostDir, _ := model.HostPath(sl.Mounts, dir)
			if _, err := e.TmuxEnsure(ctx, slot, hostDir); err != nil {
				fmt.Fprintf(e.out, "宿主 tmux 桥接不可用：%v\n", err)
			} else {
				command = append(command, "--mcp-config", TmuxMCPConfig)
			}
		}
		if !e.ClaudeInstalled(slot) {
			var script string
			for _, m := range ClaudeInstallers {
				if m.ID == req.Install {
					script = m.Script
				}
			}
			if script == "" {
				return nil, &Guided{
					Msg: fmt.Sprintf("槽位 %s 尚未安装 Claude Code", slot),
					CLI: fmt.Sprintf("；在终端中执行 cc-cluster claude %s 时将提示安装", slot),
					Web: "；请选择安装方式",
				}
			}
			// 先安装，成功后启动 Claude Code；参数经位置参数传入，不拼进脚本。
			command = append([]string{"/bin/sh", "-lc", script + ` && exec "$@"`, "sh"}, command...)
		}
	default:
		return nil, fmt.Errorf("终端只能运行 %s 或 %s，不能运行 %q", TermClaude, TermShell, req.Kind)
	}

	wrapped, file := TerminalCommand(command)
	tty, err := e.dk.ExecTTY(ctx, e.WorkerContainer(slot), wrapped, dockerapi.TTYOptions{
		Dir: dir,
		// xterm.js 支持 256 色与真彩色；docker 默认只给 TERM=xterm。
		Env:  []string{"TERM=xterm-256color", "COLORTERM=truecolor"},
		Rows: req.Rows, Cols: req.Cols,
	})
	if err != nil {
		return nil, fmt.Errorf("在槽位 %s 中打开终端失败：%w", slot, err)
	}
	return &Terminal{TTY: tty, Slot: slot, Dir: dir, File: file}, nil
}

// ResizeTerminal 调整网页终端的尺寸。
func (e *Engine) ResizeTerminal(ctx context.Context, t *Terminal, rows, cols int) error {
	return e.dk.ExecResize(ctx, t.ID, rows, cols)
}

// TerminalExitCode 返回网页终端中的程序结束时的退出码；仍在运行或无法读取时 ok 为假。
func (e *Engine) TerminalExitCode(ctx context.Context, t *Terminal) (code int, ok bool) {
	running, code, err := e.dk.ExecState(ctx, t.ID)
	return code, err == nil && !running
}
