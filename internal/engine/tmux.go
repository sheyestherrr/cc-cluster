package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// 宿主 tmux 桥接。
//
// 开启后，每个槽位在宿主上有一个专用的 tmux server，它的 socket 放在该槽数据目录的 tmux/ 下；
// 这个目录（不是 socket 文件本身，这样 server 重建后 worker 仍看得到新的 socket）挂进 worker。
// 槽内的 tmux-mcp 用镜像里的 tmux 客户端连它，于是 Claude 能操作宿主上的终端。
//
// 目录在 worker 里的路径与宿主上相同。tmux-mcp 跟踪一条命令是否结束的办法，是在发给 pane 的命令后面
// 接一句 tmux -S <socket> wait-for …，这一句在宿主的 pane 里执行；两边路径不同的话，
// 宿主上找不到那个 socket，命令虽然执行了，结果却等不回来。
//
// 经桥接执行的命令在宿主上运行：用的是启动 tmux server 的那个用户的权限和宿主的网络，
// 不经过网关，也不受该槽断网与否的影响。这是用户按槽位选择的信任边界。
const (
	tmuxSocketName = "sock"
	// TmuxMCPConfig 是写进 worker 的 MCP 服务器配置，启动 Claude Code 时经 --mcp-config 给出。
	TmuxMCPConfig = "/etc/tmux-mcp/mcp.json"
	// tmuxPolicy 是写进 worker 的 tmux-mcp 配置（工具范围与允许的 socket）。
	tmuxPolicy = "/etc/tmux-mcp/config.toml"
	// bridgeManaged 是写进 worker 的 Claude Code 托管设置：按桥接的权限询问或禁止，并写下桥接记录。
	// 与“.git 只读”的托管设置在同一目录，Claude Code 按文件名的顺序合并其中的全部文件。
	bridgeManaged = "/etc/claude-code/managed-settings.d/tmux-bridge.json"
	// bridgeCallsName 是桥接记录在 socket 目录中的文件名；bridgeCallsOld 是超过 bridgeCallsMax 后换下的上一份。
	bridgeCallsName = "calls.jsonl"
	bridgeCallsOld  = "calls.1.jsonl"
	bridgeCallsMax  = 1 << 20
	// TmuxSession 是管理器启动 server 时建的第一个 session。
	TmuxSession = "main"
	// Unix socket 的路径放在 sockaddr_un.sun_path 里，Linux 上连同结尾的 0 最多 108 字节。
	maxSocketPath = 107
)

// TmuxHost 描述怎样在宿主上运行 tmux。零值表示用 PATH 里的 tmux、它自己的默认配置和本进程的环境。
type TmuxHost struct {
	// Bin 是 tmux 可执行文件；为空则在 PATH 里找。
	Bin string
	// Conf 传给 tmux 的 -f；为空则由 tmux 读它的默认配置。
	Conf string
	// Env 是追加到 tmux 环境里的 名=值。
	Env []string
}

// TmuxSocket 返回槽位的 tmux socket 在宿主上的路径。
func (e *Engine) TmuxSocket(id string) string {
	return filepath.Join(e.st.TmuxDir(id), tmuxSocketName)
}

func (e *Engine) tmuxBin() (string, error) {
	if e.Tmux.Bin != "" {
		return e.Tmux.Bin, nil
	}
	p, err := exec.LookPath("tmux")
	if err != nil {
		return "", errors.New("宿主的 PATH 中未找到 tmux")
	}
	return p, nil
}

// tmuxEnv 是运行宿主 tmux 时的环境：本进程的环境去掉 TMUX 与 TMUX_PANE
// （在别的 tmux 里运行管理器时，它们指向那一个 server），加上 extra，最后是 Tmux.Env。
// 同名的变量以后出现的为准。
func (e *Engine) tmuxEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "TMUX=") || strings.HasPrefix(kv, "TMUX_PANE=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, extra...)
	return append(env, e.Tmux.Env...)
}

// tmuxArgs 是访问该槽 tmux server 的参数（不含可执行文件本身）。
func (e *Engine) tmuxArgs(id string, args ...string) []string {
	argv := []string{"-S", e.TmuxSocket(id)}
	if e.Tmux.Conf != "" {
		argv = append(argv, "-f", e.Tmux.Conf)
	}
	return append(argv, args...)
}

func (e *Engine) tmuxRun(ctx context.Context, id string, args ...string) (string, error) {
	return e.tmuxRunEnv(ctx, id, nil, args...)
}

// tmuxRunEnv 同 tmuxRun，另外带上 extra 里的环境变量。启动 server 的那一次调用的环境
// 会成为 server 的全局环境，之后每个 pane 里的 shell 都继承它。
func (e *Engine) tmuxRunEnv(ctx context.Context, id string, extra []string, args ...string) (string, error) {
	bin, err := e.tmuxBin()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, e.tmuxArgs(id, args...)...)
	cmd.Env = e.tmuxEnv(extra...)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text != "" {
			return text, fmt.Errorf("%s", truncate(text, 300))
		}
		return text, err
	}
	return text, nil
}

// prepareTmuxDir 确保槽位的 socket 目录存在（只有本人可进入），并检查 socket 路径没有超长。
// 目录必须在创建 worker 之前就有：挂载源不存在时 Docker 会以 root 身份把它建出来。
func (e *Engine) prepareTmuxDir(id string) (string, error) {
	sock := e.TmuxSocket(id)
	if len(sock) > maxSocketPath {
		return "", fmt.Errorf("槽位 %s 的 tmux socket 路径长 %d 字节，超过 Unix socket 的上限 %d；请将数据目录移到更短的路径下再开启桥接（%s）",
			id, len(sock), maxSocketPath, sock)
	}
	dir := e.st.TmuxDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// TmuxAlive 报告槽位的宿主 tmux server 是否在运行。
func (e *Engine) TmuxAlive(ctx context.Context, id string) bool {
	if _, err := os.Stat(e.TmuxSocket(id)); err != nil {
		return false
	}
	_, err := e.tmuxRun(ctx, id, "list-sessions", "-F", "#{session_name}")
	return err == nil
}

// TmuxVersion 返回宿主 tmux 的版本行，例如 "tmux 3.8"。
func (e *Engine) TmuxVersion(ctx context.Context) (string, error) {
	bin, err := e.tmuxBin()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "-V").Output()
	if err != nil {
		return "", fmt.Errorf("运行 %s -V 失败：%w", bin, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// TmuxEnsure 确保槽位的宿主 tmux server 在运行；没有在运行时启动它，并建一个名为 main 的 session。
// dir 是这个 session 的工作目录，为空时取该槽的第一个挂载，再没有就用当前目录。
// 已经在运行的 server 不受影响。started 报告这次调用是否启动了 server。
func (e *Engine) TmuxEnsure(ctx context.Context, id, dir string) (started bool, err error) {
	sl, err := e.st.Slot(id)
	if err != nil {
		return false, err
	}
	if !sl.TmuxBridge {
		return false, fmt.Errorf("槽位 %s 未开启宿主 tmux 桥接；可执行 cc-cluster tmux %s --on 开启", id, id)
	}
	if sl.UID != os.Getuid() {
		return false, fmt.Errorf("槽位 %s 在 worker 中的 UID 为 %d，当前用户为 %d：tmux 只接受同一用户的连接，桥接须由创建该槽位的用户启动", id, sl.UID, os.Getuid())
	}
	if _, err := e.prepareTmuxDir(id); err != nil {
		return false, err
	}
	if e.TmuxAlive(ctx, id) {
		return false, nil
	}
	if dir == "" {
		for _, m := range sl.Mounts {
			if fi, err := os.Stat(m.Source); err == nil && fi.IsDir() {
				dir = m.Source
				break
			}
		}
	}
	if dir == "" {
		if dir, err = os.Getwd(); err != nil {
			return false, err
		}
	}
	// pane 里是用户自己的登录 shell（module、许可证等环境要靠它的启动文件）。历史单独放在
	// 该槽的目录下：经桥接执行的命令不混进用户平时的历史，事后也能在这里查到执行过什么。
	// 只对读 HISTFILE 的 shell（bash、zsh）有效；启动文件里自己重设了 HISTFILE 的以它为准。
	hist := []string{"HISTFILE=" + e.st.TmuxHistory(id)}
	if _, err := e.tmuxRunEnv(ctx, id, hist, "new-session", "-d", "-s", TmuxSession, "-c", dir); err != nil {
		return false, fmt.Errorf("启动槽位 %s 的宿主 tmux 失败：%w", id, err)
	}
	e.record("tmux.start", id, nil, dir)
	return true, nil
}

// TmuxKill 结束槽位的宿主 tmux server，连同其中所有 pane 里的进程。server 没在运行时什么也不做。
func (e *Engine) TmuxKill(ctx context.Context, id string) (err error) {
	if _, err := e.st.Slot(id); err != nil {
		return err
	}
	if !e.TmuxAlive(ctx, id) {
		return nil
	}
	defer func() { e.record("tmux.kill", id, err, "") }()
	_, err = e.tmuxRun(ctx, id, "kill-server")
	return err
}

// TmuxAttach 返回在终端里接入槽位 tmux 的可执行文件、参数（含 argv[0]）和环境。
func (e *Engine) TmuxAttach(id string) (bin string, argv, env []string, err error) {
	if bin, err = e.tmuxBin(); err != nil {
		return "", nil, nil, err
	}
	return bin, append([]string{"tmux"}, e.tmuxArgs(id, "attach-session")...), e.tmuxEnv(), nil
}

// TmuxSettings 是桥接在槽位上的设置。
type TmuxSettings struct {
	On    bool
	Mode  string // 为空表示不改；新开启且没有设置过时为 model.TmuxConfirm
	Tools string // 为空表示不改
	Shell string // 为空表示不改；首次开启且没有设置过时取 HostShellType()
}

// SetTmuxBridge 修改槽位的桥接设置。只改期望配置：运行中的 worker 要重建后才生效。
func (e *Engine) SetTmuxBridge(id string, set TmuxSettings) (out model.Slot, err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return out, err
	}
	defer unlock()
	defer func() {
		detail := fmt.Sprintf("on=%v", set.On)
		if err == nil && out.TmuxBridge {
			detail += " mode=" + out.EffectiveTmuxMode()
		}
		e.record("slot.tmux", id, err, detail)
	}()

	sl, err := e.st.Slot(id)
	if err != nil {
		return out, err
	}
	if set.On && !sl.TmuxBridge && sl.TmuxMode == "" && set.Mode == "" {
		set.Mode = model.TmuxConfirm // 这一项出现之前开启的桥接保持完全开放，新开启的默认执行前确认
	}
	sl.TmuxBridge = set.On
	if set.Mode != "" {
		sl.TmuxMode = set.Mode
	}
	if set.Tools != "" {
		if sl.TmuxMode == model.TmuxRead {
			return out, fmt.Errorf("只读权限的工具范围固定为 %s，不能另行指定", model.TmuxReadTools)
		}
		sl.TmuxTools = set.Tools
	}
	if set.Shell != "" {
		sl.TmuxShell = set.Shell
	}
	if sl.TmuxBridge {
		if sl.TmuxShell == "" {
			sl.TmuxShell = HostShellType()
		}
		if _, err := e.prepareTmuxDir(id); err != nil {
			return out, err
		}
	}
	if err := sl.Validate(); err != nil {
		return out, err
	}
	return sl, e.st.SaveSlot(sl, false)
}

// HostShellType 按当前环境的 SHELL 给出 tmux-mcp 认识的 shell 类型；认不出时是 bash。
// tmux-mcp 靠它在命令前后加标记来判断一条命令何时结束、退出码是多少。
func HostShellType() string {
	switch t := filepath.Base(os.Getenv("SHELL")); t {
	case "zsh", "fish":
		return t
	}
	return "bash"
}

// bridgeFiles 是开启桥接时写进 worker 文件层的配置文件（路径相对容器根）：tmux-mcp 的配置、
// MCP 服务器的定义和 Claude Code 的托管设置。它们属于容器内的 root，槽内的用户改不了。
// sock 是 tmux socket 的路径（宿主与 worker 里相同）。
func bridgeFiles(sl model.Slot, sock string) (map[string][]byte, error) {
	if !sl.TmuxBridge {
		return nil, nil
	}
	if strings.ContainsAny(sock, "\"\\\n") {
		return nil, fmt.Errorf("tmux socket 的路径 %q 包含引号、反斜杠或换行，无法开启桥接", sock)
	}
	mode, items, err := model.ParseTmuxTools(sl.EffectiveTmuxTools())
	if err != nil {
		return nil, err
	}
	quoted := make([]string, len(items))
	for i, it := range items {
		quoted[i] = `"` + it + `"`
	}
	shell := sl.TmuxShell
	if shell == "" {
		shell = "bash"
	}
	policy := fmt.Sprintf(`# 由 cc-cluster 生成，重建 worker 时重新写入。

[shell]
type = "%s"

[security]
allowed_sockets = ["%s"]

[security.tools]
mode = "%s"
items = [%s]
`, shell, sock, mode, strings.Join(quoted, ", "))

	mcp, err := json.MarshalIndent(map[string]any{
		"mcpServers": map[string]any{
			"tmux": map[string]any{
				"command": "tmux-mcp-rs",
				"args":    []string{"--socket", sock, "--config", tmuxPolicy},
			},
		},
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	managed, err := bridgeManagedSettings(sl.EffectiveTmuxMode(), filepath.Join(filepath.Dir(sock), bridgeCallsName))
	if err != nil {
		return nil, err
	}
	return map[string][]byte{
		strings.TrimPrefix(tmuxPolicy, "/"):    []byte(policy),
		strings.TrimPrefix(TmuxMCPConfig, "/"): append(mcp, '\n'),
		strings.TrimPrefix(bridgeManaged, "/"): managed,
	}, nil
}

// bridgeActTools 是 tmux-mcp 中查看类以外的工具（执行命令、输入按键与文字、新建与结束、写缓冲区、调整布局），
// 写成 Claude Code 权限规则中的工具名通配。查看类是 @read 组：socket-for-path、list-*、find-*、get-*、
// capture-pane、show-buffer、search-buffer、subsearch-buffer。tmux-mcp 增加工具时要核对这张表（e2e 会检查）。
var bridgeActTools = []string{
	"execute-command", "send-*", "paste-*",
	"create-*", "split-*", "kill-*", "detach-*",
	"save-buffer", "load-buffer", "delete-buffer", "append-buffer", "rename-*", "set-*",
	"move-*", "select-*", "resize-*", "zoom-*", "join-*", "break-*", "swap-*",
}

// bridgeMCPPrefix 是 Claude Code 中名为 tmux 的 MCP 服务器的工具名前缀。
const bridgeMCPPrefix = "mcp__tmux__"

// bridgeManagedSettings 是写进 worker 的 Claude Code 托管设置。托管设置的优先级最高，
// 槽内的使用者与项目的设置都覆盖不了；其中的询问规则在跳过权限的模式下仍然询问；询问中“不再询问”的选项会在项目里写一条允许规则，但不生效，之后照样询问（2026-12-04 实测）。
//   - 只读与执行前确认：禁止 Claude 用 Bash 调用 tmux（否则可以绕开 tmux-mcp 直接操作宿主的 tmux）；
//     执行前确认另外对查看类以外的每次调用询问。只读权限下 tmux-mcp 本身只提供查看类工具。
//   - 三种权限都在查看类以外的工具调用之后（成功或失败）把钩子收到的内容追加到 calls，作为桥接记录。
func bridgeManagedSettings(mode, calls string) ([]byte, error) {
	acts := make([]string, len(bridgeActTools))
	alts := make([]string, len(bridgeActTools))
	for i, t := range bridgeActTools {
		acts[i] = bridgeMCPPrefix + t
		alts[i] = regexp.QuoteMeta(strings.TrimSuffix(t, "*"))
		if strings.HasSuffix(t, "*") {
			alts[i] += ".*"
		}
	}
	// 钩子的输入是一个 JSON 对象，外面再包一层，加上时间。写不进去也不影响这次调用。
	record := fmt.Sprintf(`{ printf '{"t":"%%s","call":' "$(date -u +%%Y-%%m-%%dT%%H:%%M:%%SZ)"; cat; printf '}\n'; } >> %s 2>/dev/null || true`, shellQuote(calls))
	hook := []map[string]any{{
		"matcher": "^" + regexp.QuoteMeta(bridgeMCPPrefix) + "(" + strings.Join(alts, "|") + ")$",
		"hooks":   []map[string]any{{"type": "command", "command": record, "timeout": 10}},
	}}
	settings := map[string]any{
		"hooks": map[string]any{"PostToolUse": hook, "PostToolUseFailure": hook},
	}
	switch mode {
	case model.TmuxRead:
		settings["permissions"] = map[string]any{"deny": []string{"Bash(tmux)", "Bash(tmux *)"}}
	case model.TmuxConfirm:
		settings["permissions"] = map[string]any{"ask": acts, "deny": []string{"Bash(tmux)", "Bash(tmux *)"}}
	}
	b, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func orUnknown(s string) string {
	if s == "" {
		return "未知版本"
	}
	return s
}

// bridgeUp 在 worker 就绪后把桥接接通并核对两端。桥接的问题不影响槽位本身的网络，
// 所以这里只给出说明，不让 slot up 失败。返回值报告桥接是否可用。
func (e *Engine) bridgeUp(ctx context.Context, sl model.Slot, worker string) bool {
	started, err := e.TmuxEnsure(ctx, sl.ID, "")
	if err != nil {
		e.logf("宿主 tmux 桥接不可用：%v", err)
		return false
	}
	if started {
		e.logf("已启动槽位 %s 的宿主 tmux（可执行 cc-cluster tmux %s 接入查看）", sl.ID, sl.ID)
	}
	inWorker := func(cmd ...string) (string, bool) {
		res, err := e.dk.Exec(ctx, worker, cmd, dockerapi.ExecOptions{})
		if err != nil || res.ExitCode != 0 {
			return strings.TrimSpace(res.Stdout + res.Stderr), false
		}
		return strings.TrimSpace(res.Stdout), true
	}
	client, ok := inWorker("tmux", "-V")
	if !ok {
		e.logf("宿主 tmux 桥接不可用：该槽位的 worker 镜像中没有 tmux")
		return false
	}
	if _, ok := inWorker("tmux-mcp-rs", "--version"); !ok {
		e.logf("宿主 tmux 桥接不可用：该槽位的 worker 镜像中没有 tmux-mcp-rs")
		return false
	}
	if out, ok := inWorker("tmux", "-S", e.TmuxSocket(sl.ID), "list-sessions", "-F", "#{session_name}"); !ok {
		// tmux 的客户端与 server 要同一版本：版本不同时协议号可能相同，但照样连不上，报错也看不出原因。
		host, _ := e.TmuxVersion(ctx)
		hint := ""
		if host != "" && host != client {
			hint = "；两端版本不一致：请用 make image-worker 在本机构建 worker 镜像（按宿主的 tmux 版本编译），将该槽位改用此镜像后执行 slot up --recreate"
		}
		e.logf("宿主 tmux 桥接不可用：槽内无法连接宿主的 tmux（%s）。宿主为 %s，worker 镜像中为 %s%s", truncate(out, 200), orUnknown(host), client, hint)
		return false
	}
	e.logf("宿主 tmux 桥接已连接（权限：%s）：槽内经其执行的命令使用宿主的权限与网络，不受该槽位的网络限制", model.TmuxModeNames[sl.EffectiveTmuxMode()])
	return true
}

// TmuxCalls 返回槽位最近的 n 条桥接记录（n ≤ 0 时全部），按时间先后排列。
// 记录由槽内 Claude Code 的托管钩子写在 socket 目录中，槽内可以修改，只作记录；无法解析的部分跳过。
func (e *Engine) TmuxCalls(id string, n int) ([]model.BridgeCall, error) {
	if _, err := e.st.Slot(id); err != nil {
		return nil, err
	}
	dir := e.st.TmuxDir(id)
	rotateBridgeCalls(dir)
	var data []byte
	for _, name := range []string{bridgeCallsOld, bridgeCallsName} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		data = append(data, b...)
	}
	calls := parseBridgeCalls(data)
	if n > 0 && len(calls) > n {
		calls = calls[len(calls)-n:]
	}
	return calls, nil
}

// rotateBridgeCalls 在桥接记录超过 bridgeCallsMax 时把它换成上一份，最多保留两份。
// 钩子每次追加时按文件名重新打开，换下之后写进新的文件。
func rotateBridgeCalls(dir string) {
	cur := filepath.Join(dir, bridgeCallsName)
	if fi, err := os.Stat(cur); err == nil && fi.Size() > bridgeCallsMax {
		_ = os.Rename(cur, filepath.Join(dir, bridgeCallsOld))
	}
}

// parseBridgeCalls 解析钩子写下的记录：每条是 {"t":时间,"call":钩子的输入}。
// 钩子的输入可能跨行，所以按 JSON 值而不是按行读；遇到损坏的部分，从下一条记录的开头继续。
func parseBridgeCalls(data []byte) []model.BridgeCall {
	var out []model.BridgeCall
	start := []byte(`{"t":"`)
	for i := bytes.Index(data, start); i >= 0; {
		var raw struct {
			T    time.Time `json:"t"`
			Call struct {
				Event   string         `json:"hook_event_name"`
				Session string         `json:"session_id"`
				Tool    string         `json:"tool_name"`
				Input   map[string]any `json:"tool_input"`
				Error   string         `json:"error"`
			} `json:"call"`
		}
		dec := json.NewDecoder(bytes.NewReader(data[i:]))
		next := i + 1
		if err := dec.Decode(&raw); err == nil {
			next = i + int(dec.InputOffset())
			if tool, ok := strings.CutPrefix(raw.Call.Tool, bridgeMCPPrefix); ok {
				c := model.BridgeCall{At: raw.T, Tool: tool, Session: raw.Call.Session}
				c.Input, c.Pane = bridgeCallInput(raw.Call.Input)
				if raw.Call.Event == "PostToolUseFailure" {
					c.Failed = true
					c.Error = truncate(strings.TrimSpace(strings.SplitN(strings.TrimSpace(raw.Call.Error), "\n", 2)[0]), 200)
				}
				out = append(out, c)
			}
		}
		j := bytes.Index(data[next:], start)
		if j < 0 {
			break
		}
		i = next + j
	}
	return out
}

// bridgeArgNames 是桥接工具参数的显示名称；未列出的按原名显示。
var bridgeArgNames = map[string]string{
	"name": "名称", "title": "标题", "sessionId": "会话", "windowId": "窗口", "targetSessionId": "目标会话",
	"index": "位置", "targetIndex": "目标位置", "direction": "方向", "size": "大小", "amount": "幅度", "lines": "行数",
}

// bridgeArgValues 是参数取值的显示名称；未列出的原样显示。
var bridgeArgValues = map[string]string{
	"horizontal": "水平", "vertical": "垂直", "up": "上", "down": "下", "left": "左", "right": "右",
}

// bridgeCallInput 从工具的参数中取出要显示的内容：命令、按键或文字；其他工具按“名称 build · 会话 $0”
// 列出除 pane 以外的参数（按参数名排序）。
func bridgeCallInput(in map[string]any) (text, pane string) {
	pane, _ = in["paneId"].(string)
	for _, k := range []string{"command", "keys", "text", "hex"} {
		if s, ok := in[k].(string); ok {
			return truncate(s, 300), pane
		}
	}
	keys := make([]string, 0, len(in))
	for k, v := range in {
		if k != "paneId" && v != nil {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		name := k
		if n, ok := bridgeArgNames[k]; ok {
			name = n
		}
		parts = append(parts, name+" "+bridgeArgValue(in[k]))
	}
	return truncate(strings.Join(parts, " · "), 300), pane
}

// bridgeArgValue 是一个参数取值的显示文字。
func bridgeArgValue(v any) string {
	switch x := v.(type) {
	case string:
		if s, ok := bridgeArgValues[x]; ok {
			return s
		}
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		if x {
			return "是"
		}
		return "否"
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}
