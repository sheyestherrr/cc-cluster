package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
)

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
