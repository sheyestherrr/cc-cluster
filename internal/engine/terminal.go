package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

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
	// ID 是网页终端的 ID，用作 worker 中记录目录的名称（见 webTermStart）。
	ID string
	// Dir 是 worker 内的目录，须在挂载的目录或 HOME 之内；为空时为默认目录（第一个挂载，没有挂载时为 HOME）。
	Dir  string
	Kind string // TermClaude 或 TermShell
	// Attach 是 Claude Code 后台会话的 ID：附加到它，而不是新建会话（Kind 为 TermClaude）。
	Attach string
	// Install 是 ClaudeInstaller.ID：尚未安装 Claude Code 时先以这种方式安装，再启动（Kind 为 TermClaude）。
	Install    string
	Rows, Cols int
}

// TerminalInfo 描述一个网页终端。启动时以一行 JSON 写入记录目录，接管时读出。
type TerminalInfo struct {
	ID      string    `json:"-"`
	Slot    string    `json:"-"`
	Dir     string    `json:"dir"`
	Kind    string    `json:"kind"`
	Attach  string    `json:"attach,omitempty"`
	Started time.Time `json:"started"`
	// Rows、Cols 是启动时的尺寸；重新连接时先用它，查看端连上后再调整。
	Rows int `json:"rows"`
	Cols int `json:"cols"`
}

// rec 是终端在 worker 中的记录目录。
func (i TerminalInfo) rec() string { return webTermRoot + "/" + i.ID }

// Terminal 是一个已启动或重新连接的网页终端。
type Terminal struct {
	*dockerapi.TTY
	Info TerminalInfo
}

// termEnv 是网页终端的环境变量：xterm.js 支持 256 色与真彩色，docker 默认只给 TERM=xterm。
var termEnv = []string{"TERM=xterm-256color", "COLORTERM=truecolor"}

// StartTerminal 在已就绪的槽位中以终端方式启动 Claude Code 或登录 shell，不等它结束。
// ctx 只用于启动；之后终端一直可用，直到其中的程序结束或调用方结束它（见 EndWebTerminal）。
func (e *Engine) StartTerminal(ctx context.Context, slot string, req TerminalRequest) (*Terminal, error) {
	if !termIDRe.MatchString(req.ID) {
		return nil, fmt.Errorf("终端 ID %q 无效", req.ID)
	}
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

	info := TerminalInfo{ID: req.ID, Slot: slot, Dir: dir, Kind: req.Kind, Attach: req.Attach, Started: time.Now(), Rows: req.Rows, Cols: req.Cols}
	meta, err := json.Marshal(info)
	if err != nil {
		return nil, err
	}
	wrapped := append([]string{"/bin/sh", "-c", webTermStart, info.rec(), string(meta)}, command...)
	tty, err := e.dk.ExecTTY(ctx, e.WorkerContainer(slot), wrapped, dockerapi.TTYOptions{
		Dir: dir, Env: termEnv, Rows: req.Rows, Cols: req.Cols,
	})
	if err != nil {
		return nil, fmt.Errorf("在槽位 %s 中打开终端失败：%w", slot, err)
	}
	return &Terminal{TTY: tty, Info: info}, nil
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

// ---- 网页终端的保持与接管 ----
//
// 网页终端中的程序由 worker 中的 dtach 持有：docker exec -t 中运行的只是 dtach 的客户端，dtach 的主进程脱离了这个会话，
// 程序在主进程创建的终端中运行。网页界面退出时只结束客户端（断开），程序继续运行；网页界面再次启动后列出这些终端，
// 重新连接（接管）。dtach 只转发字节，不做终端模拟；重新连接后的画面由程序重绘，此前的输出不保留。
// worker 中没有 dtach 时（自定义镜像、旧镜像）直接运行，网页界面退出时结束程序，与命令行的终端相同。
//
// 每个网页终端在 worker 中有一个记录目录 webTermRoot/<终端 ID>（权限 700），其中：
//
//	sock    dtach 的连接文件
//	pid     程序所在会话的首进程（内层 sh，dtach 中它是会话首进程；没有 dtach 时为外层 sh）
//	client  客户端所在会话的首进程（docker exec -t 中的外层 sh）
//	code    程序的退出码
//	meta    TerminalInfo，一行 JSON
//
// pid 与 client 中是“进程号 启动时间”。启动时间取自 /proc/<pid>/stat 的第 22 个字段（自开机以来的时钟周期数），
// 进程号被复用（例如 worker 重新启动后记录目录还在）时不同，据此判断记录的进程是否仍在运行。

// webTermRoot 是网页终端的记录目录所在的目录。
const webTermRoot = "/tmp/.cc-term"

// termIDRe 是网页终端 ID 的写法。
var termIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// TermEnd 是结束网页终端的方式。
type TermEnd string

const (
	// TermHangup 结束其中的程序，与关闭终端相同（在网页中关闭）。
	TermHangup TermEnd = "hangup"
	// TermDetach 只结束客户端，程序由 dtach 继续持有（网页界面退出）；没有 dtach 时同 TermHangup。
	TermDetach TermEnd = "detach"
	// TermCleanup 在客户端结束后删除记录；程序仍由 dtach 持有（连接意外中断）时保留，留待下次接管。
	TermCleanup TermEnd = "cleanup"
)

// webTermStamp 记下进程：stamp 进程号 输出进程的启动时间；me 文件 在文件中记下本 sh 的进程号与启动时间。
// 只用 shell 的内建命令，自定义镜像中同样可用。
const webTermStamp = `stamp() {
	line=
	{ read -r line <"/proc/$1/stat"; } 2>/dev/null || return 1
	set -- ${line##*) }
	echo "${20}"
}
me() { echo "$$ $(stamp $$)" >"$1"; }
`

// webTermLib 是以下几段脚本共用的函数，d 是记录目录。
//
//	leader 文件：文件中记录的进程仍在运行时输出它的进程号（即会话号），否则失败。
//	hup 文件：向该会话中的全部进程发送 SIGHUP（停止的进程随后收到 SIGCONT）。会话号的取法同 hangupScript。
//	alive：程序仍由 dtach 持有。
const webTermLib = webTermStamp + `leader() {
	pid=
	at=
	{ read -r pid at <"$1"; } 2>/dev/null
	case $pid in '' | *[!0-9]*) return 1 ;; esac
	[ -n "$at" ] && [ "$(stamp "$pid")" = "$at" ] && echo "$pid"
}
hup() {
	sid=$(leader "$1") || return 0
	for s in /proc/[0-9]*/stat; do
		line=
		{ read -r line <"$s"; } 2>/dev/null || continue
		p=${s#/proc/}
		p=${p%/stat}
		set -- ${line##*) }
		if [ "$4" = "$sid" ]; then
			kill -HUP "$p" 2>/dev/null
			kill -CONT "$p" 2>/dev/null
		fi
	done
}
alive() { [ -S "$d/sock" ] && leader "$d/pid" >/dev/null; }
`

// webTermStart 启动网页终端中的程序：$0 是记录目录，$1 是元信息，其余是要运行的命令。
// 有 dtach 时程序经 webTermInner 启动；-E、-z 使 Ctrl-\ 与 Ctrl-Z 交给程序，不由 dtach 处理。
// dtach 的主进程只在客户端请求重绘时按客户端设置终端的尺寸，因此用 -r winch（用 none 时终端为 0 行 0 列）。
// 外层等 dtach 的客户端结束后以程序的退出码退出。
const webTermStart = webTermLib + `d=$0
meta=$1
shift
(umask 077 && mkdir -p "$d") || exit 1
printf '%s\n' "$meta" >"$d/meta"
me "$d/client"
if ! command -v dtach >/dev/null 2>&1; then
	me "$d/pid"
	"$@"
	exit
fi
dtach -c "$d/sock" -E -z -r winch /bin/sh -c '` + webTermInner + `' "$d" "$@"
` + webTermExit

// webTermInner 是 dtach 中的会话首进程：记下自己，运行程序，记下程序的退出码。$0 是记录目录。
// 它嵌在 webTermStart 的单引号中，不能含有单引号。
const webTermInner = webTermStamp + `me "$0/pid"
"$@"
c=$?
echo $c >"$0/code"
exit $c
`

// webTermAttach 重新连接网页终端：$0 是记录目录。上一个网页界面被强制结束时来不及断开，它的客户端仍在，先结束它。
// 连接后 dtach 向程序发送 SIGWINCH，全屏程序（如 Claude Code）随之重绘。
const webTermAttach = webTermLib + `d=$0
hup "$d/client"
me "$d/client"
dtach -a "$d/sock" -E -z -r winch
` + webTermExit

// webTermExit 在 dtach 的客户端结束后以程序的退出码退出；没有记录时用客户端自己的退出码。
const webTermExit = `c=$?
[ -f "$d/code" ] && read -r c <"$d/code"
case $c in '' | *[!0-9]*) c=1 ;; esac
exit "$c"
`

// webTermEnd 结束网页终端：$0 是记录目录，$1 是方式（TermEnd）。
const webTermEnd = webTermLib + `d=$0
case $1 in
detach)
	if alive; then
		hup "$d/client"
		exit 0
	fi
	hup "$d/pid"
	;;
hangup)
	hup "$d/pid"
	hup "$d/client"
	;;
*)
	alive && exit 0
	;;
esac
rm -rf "$d"
`

// webTermList 列出仍由 dtach 持有的网页终端，每行一个：终端 ID、制表符、元信息。$0 是 webTermRoot；
// $1 为 prune 时删除其余的记录目录（只在网页界面启动后、接管之前进行，此时没有正在启动的终端）。
const webTermList = webTermLib + `prune=$1
for d in "$0"/*; do
	[ -d "$d" ] || continue
	meta=
	if alive && { read -r meta <"$d/meta"; } 2>/dev/null && [ -n "$meta" ]; then
		printf '%s\t%s\n' "${d##*/}" "$meta"
	elif [ "$prune" = prune ]; then
		rm -rf "$d"
	fi
done
exit 0
`

// EndWebTerminal 结束网页终端，方式见 TermEnd。以槽位用户的身份执行，只能向该用户的进程发送信号。
func (e *Engine) EndWebTerminal(ctx context.Context, t *Terminal, how TermEnd) error {
	res, err := e.dk.Exec(ctx, e.WorkerContainer(t.Info.Slot), []string{"/bin/sh", "-c", webTermEnd, t.Info.rec(), string(how)}, dockerapi.ExecOptions{})
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return &exitError{code: res.ExitCode, output: strings.TrimSpace(res.Stderr + res.Stdout)}
	}
	return nil
}

// DetachedTerminals 列出各槽位的 worker 中仍由 dtach 持有的网页终端（上一个网页界面退出时断开的），
// 同时删除已结束的终端的记录。worker 未运行的槽位跳过。
func (e *Engine) DetachedTerminals(ctx context.Context) ([]TerminalInfo, error) {
	slots, err := e.st.Slots()
	if err != nil {
		return nil, err
	}
	var out []TerminalInfo
	for _, sl := range slots {
		infos, err := e.listWebTerms(ctx, sl.ID, true)
		if err == nil {
			out = append(out, infos...)
		}
	}
	return out, nil
}

// WebTerminals 列出槽位 slot 的 worker 中仍由 dtach 持有的网页终端，不修改记录。网页界面未运行时它们同样存在。
func (e *Engine) WebTerminals(ctx context.Context, slot string) ([]TerminalInfo, error) {
	return e.listWebTerms(ctx, slot, false)
}

// listWebTerms 在槽位 slot 的 worker 中运行 webTermList。
func (e *Engine) listWebTerms(ctx context.Context, slot string, prune bool) ([]TerminalInfo, error) {
	arg := ""
	if prune {
		arg = "prune"
	}
	res, err := e.dk.Exec(ctx, e.WorkerContainer(slot), []string{"/bin/sh", "-c", webTermList, webTermRoot, arg}, dockerapi.ExecOptions{})
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, &exitError{code: res.ExitCode, output: strings.TrimSpace(res.Stderr + res.Stdout)}
	}
	var out []TerminalInfo
	for _, line := range strings.Split(res.Stdout, "\n") {
		id, meta, ok := strings.Cut(line, "\t")
		var info TerminalInfo
		if !ok || !termIDRe.MatchString(id) || json.Unmarshal([]byte(meta), &info) != nil {
			continue
		}
		info.ID, info.Slot = id, slot
		out = append(out, info)
	}
	return out, nil
}

// ResumeTerminal 重新连接 DetachedTerminals 列出的终端。ctx 只用于连接。
func (e *Engine) ResumeTerminal(ctx context.Context, info TerminalInfo) (*Terminal, error) {
	if !termIDRe.MatchString(info.ID) {
		return nil, fmt.Errorf("终端 ID %q 无效", info.ID)
	}
	tty, err := e.dk.ExecTTY(ctx, e.WorkerContainer(info.Slot), []string{"/bin/sh", "-c", webTermAttach, info.rec()}, dockerapi.TTYOptions{
		Env: termEnv, Rows: info.Rows, Cols: info.Cols,
	})
	if err != nil {
		return nil, fmt.Errorf("重新连接槽位 %s 中的终端失败：%w", info.Slot, err)
	}
	return &Terminal{TTY: tty, Info: info}, nil
}
