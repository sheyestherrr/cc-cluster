package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

func TestBridgeFiles(t *testing.T) {
	const sock = "/d/slots/a/tmux/sock"
	if files, err := bridgeFiles(model.Slot{ID: "a"}, sock); err != nil || files != nil {
		t.Fatalf("没有开启桥接时不应生成文件：%v %v", files, err)
	}
	files, err := bridgeFiles(model.Slot{ID: "a", TmuxBridge: true, TmuxShell: "zsh"}, sock)
	if err != nil {
		t.Fatal(err)
	}
	policy := string(files["etc/tmux-mcp/config.toml"])
	for _, want := range []string{
		`type = "zsh"`,
		`allowed_sockets = ["/d/slots/a/tmux/sock"]`,
		`mode = "deny"`,
		`items = ["@kill"]`,
	} {
		if !strings.Contains(policy, want) {
			t.Errorf("默认的工具范围里缺少 %s：\n%s", want, policy)
		}
	}
	mcp := string(files["etc/tmux-mcp/mcp.json"])
	for _, want := range []string{`"command": "tmux-mcp-rs"`, `"/d/slots/a/tmux/sock"`, `"/etc/tmux-mcp/config.toml"`} {
		if !strings.Contains(mcp, want) {
			t.Errorf("MCP 配置里缺少 %s：\n%s", want, mcp)
		}
	}

	files, err = bridgeFiles(model.Slot{ID: "a", TmuxBridge: true, TmuxTools: "allow:@read,execute-command"}, sock)
	if err != nil {
		t.Fatal(err)
	}
	policy = string(files["etc/tmux-mcp/config.toml"])
	if !strings.Contains(policy, `mode = "allow"`) || !strings.Contains(policy, `items = ["@read", "execute-command"]`) || !strings.Contains(policy, `type = "bash"`) {
		t.Errorf("指定的工具范围没有照写：\n%s", policy)
	}
	files, _ = bridgeFiles(model.Slot{ID: "a", TmuxBridge: true, TmuxTools: "deny:"}, sock)
	if !strings.Contains(string(files["etc/tmux-mcp/config.toml"]), "items = []") {
		t.Error("deny: 后面不带项应表示不限制")
	}
	// 路径原样写进 TOML 的字符串里，带引号的路径会破坏配置。
	if _, err := bridgeFiles(model.Slot{ID: "a", TmuxBridge: true}, `/d/x"y/sock`); err == nil {
		t.Error("带引号的 socket 路径应被拒绝")
	}
}

func TestParseTmuxTools(t *testing.T) {
	for _, bad := range []string{"@kill", "block:@kill", "allow:", "deny:@kill;rm", `deny:"x"`, "deny:Kill", "deny:a b"} {
		if _, _, err := model.ParseTmuxTools(bad); err == nil {
			t.Errorf("%q 应被拒绝", bad)
		}
	}
	mode, items, err := model.ParseTmuxTools("deny:@kill,send-keys")
	if err != nil || mode != "deny" || len(items) != 2 || items[1] != "send-keys" {
		t.Fatalf("解析结果不对：%s %v %v", mode, items, err)
	}
}

func TestWorkerSpecMountsTmuxDirectory(t *testing.T) {
	p := testParams()
	if strings.Contains(strings.Join(workerSpec(p).HostConfig.Binds, "\n"), "/tmux") {
		t.Fatal("没有开启桥接时不应出现 tmux 的挂载")
	}
	p.TmuxDir = "/d/slots/a/tmux"
	binds := strings.Join(workerSpec(p).HostConfig.Binds, "\n")
	// 必须挂目录：挂 socket 文件的话，宿主的 server 重建后 worker 里还是旧的那个。
	// 槽内路径必须与宿主相同：tmux-mcp 会让宿主的 pane 用同一个路径回连这个 socket。
	if !strings.Contains(binds, "/d/slots/a/tmux:/d/slots/a/tmux") || strings.Contains(binds, "tmux/sock:") {
		t.Fatalf("应把 socket 所在的目录以相同的路径挂进 worker：\n%s", binds)
	}
}

func TestTmuxSocketPathLimit(t *testing.T) {
	eng, _ := newTestEngine(t, nil, nil)
	if _, err := eng.prepareTmuxDir("a"); err != nil {
		t.Fatalf("正常长度的路径应可用：%v", err)
	}
	fi, err := os.Stat(eng.st.TmuxDir("a"))
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("socket 目录应只有本人可进入：%v %v", fi, err)
	}
	long := strings.Repeat("x", 30)
	if len(eng.TmuxSocket(long)) <= maxSocketPath {
		// 测试用的临时目录本身很短时，再换一个更长的数据目录。
		t.Skip("临时目录太短，构造不出超长的 socket 路径")
	}
	if _, err := eng.prepareTmuxDir(long); err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("超长的 socket 路径应被拒绝并说明原因：%v", err)
	}
}

func TestSetTmuxBridge(t *testing.T) {
	eng, st := newTestEngine(t, nil, nil)
	sl := model.Slot{ID: "a", Gateway: "g", Landing: "l", Subnet: "198.18.0.0/30", Shell: "/bin/bash", UID: os.Getuid(), GID: os.Getgid()}
	if sl.UID == 0 {
		t.Skip("不以 root 运行")
	}
	if err := st.SaveSlot(sl, true); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", "/usr/bin/zsh")
	if _, err := eng.SetTmuxBridge("a", TmuxSettings{On: true, Tools: "deny:@kill;x"}); err == nil {
		t.Fatal("不合法的工具范围应被拒绝")
	}
	out, err := eng.SetTmuxBridge("a", TmuxSettings{On: true})
	if err != nil {
		t.Fatal(err)
	}
	if !out.TmuxBridge || out.TmuxShell != "zsh" || out.EffectiveTmuxTools() != model.DefaultTmuxTools || out.TmuxMode != model.TmuxConfirm {
		t.Fatalf("开启后的设置不对（新开启时默认执行前确认）：%+v", out)
	}
	if _, err := eng.SetTmuxBridge("a", TmuxSettings{On: true, Mode: model.TmuxRead, Tools: "deny:"}); err == nil {
		t.Fatal("只读权限不应另行指定工具范围")
	}
	if out, err = eng.SetTmuxBridge("a", TmuxSettings{On: true, Mode: model.TmuxRead}); err != nil || out.EffectiveTmuxTools() != model.TmuxReadTools {
		t.Fatalf("只读权限的工具范围应为 %s：%+v %v", model.TmuxReadTools, out, err)
	}
	if _, err := eng.SetTmuxBridge("a", TmuxSettings{On: true, Mode: "all"}); err == nil {
		t.Fatal("不支持的权限应被拒绝")
	}
	if out, err = eng.SetTmuxBridge("a", TmuxSettings{On: true, Mode: model.TmuxConfirm}); err != nil || out.EffectiveTmuxTools() != model.DefaultTmuxTools {
		t.Fatalf("改回执行前确认后工具范围应恢复：%+v %v", out, err)
	}
	// shell 类型记下之后不随环境变化：它写进了 worker，变了就要重建。
	t.Setenv("SHELL", "/bin/bash")
	out, err = eng.SetTmuxBridge("a", TmuxSettings{On: true, Tools: "deny:"})
	if err != nil || out.TmuxShell != "zsh" || out.TmuxTools != "deny:" {
		t.Fatalf("再次设置不应改掉已记下的 shell：%+v %v", out, err)
	}
	out, err = eng.SetTmuxBridge("a", TmuxSettings{On: false})
	if err != nil || out.TmuxBridge {
		t.Fatalf("关闭失败：%+v %v", out, err)
	}
	if out, err = eng.SetTmuxBridge("a", TmuxSettings{On: true}); err != nil || out.TmuxMode != model.TmuxConfirm {
		t.Fatalf("再次开启应沿用设过的权限：%+v %v", out, err)
	}
	// 权限这一项出现之前开启的桥接（未设置权限）是完全开放的：修改其他设置时保持不变。
	legacy := sl
	legacy.TmuxBridge, legacy.TmuxShell = true, "bash"
	if err := st.SaveSlot(legacy, false); err != nil {
		t.Fatal(err)
	}
	if out, err = eng.SetTmuxBridge("a", TmuxSettings{On: true, Tools: "deny:"}); err != nil || out.TmuxMode != "" || out.EffectiveTmuxMode() != model.TmuxOpen {
		t.Fatalf("已开启的桥接不应被改成别的权限：%+v %v", out, err)
	}
	if _, err := eng.SetTmuxBridge("a", TmuxSettings{On: false}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.TmuxEnsure(context.Background(), "a", ""); err == nil {
		t.Fatal("没有开启桥接时不应启动宿主 tmux")
	}
}

// 用真实的 tmux 走一遍启动、探活、结束。需要 PATH 里有 tmux；配置和 HOME 都指向临时目录。
func TestTmuxServerLifecycle(t *testing.T) {
	bin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("PATH 里没有 tmux")
	}
	eng, st := newTestEngine(t, nil, nil)
	if os.Getuid() == 0 {
		t.Skip("不以 root 运行")
	}
	home := t.TempDir()
	eng.Tmux = TmuxHost{Bin: bin, Conf: "/dev/null", Env: []string{"HOME=" + home, "SHELL=/bin/sh"}}
	proj := t.TempDir()
	sl := model.Slot{ID: "a", Gateway: "g", Landing: "l", Subnet: "198.18.0.0/30", Shell: "/bin/bash",
		UID: os.Getuid(), GID: os.Getgid(), TmuxBridge: true, Mounts: []model.Mount{{Source: proj, Target: proj}}}
	if err := st.SaveSlot(sl, true); err != nil {
		t.Fatal(err)
	}
	if len(eng.TmuxSocket("a")) > maxSocketPath {
		t.Skip("临时目录太长，放不下 socket")
	}
	ctx := context.Background()
	t.Cleanup(func() { _ = eng.TmuxKill(ctx, "a") })

	if eng.TmuxAlive(ctx, "a") {
		t.Fatal("还没启动就报告在运行")
	}
	started, err := eng.TmuxEnsure(ctx, "a", "")
	if err != nil || !started {
		t.Fatalf("启动失败：%v %v", started, err)
	}
	if !eng.TmuxAlive(ctx, "a") {
		t.Fatal("启动后应在运行")
	}
	// 第一个 session 叫 main，工作目录是该槽的第一个挂载。
	out, err := eng.tmuxRun(ctx, "a", "list-panes", "-a", "-F", "#{session_name} #{pane_current_path}")
	want, _ := filepath.EvalSymlinks(proj)
	if err != nil || !strings.HasPrefix(out, TmuxSession+" ") || !strings.Contains(out, want) {
		t.Fatalf("session 或工作目录不对：%q %v（期望目录 %s）", out, err, want)
	}
	// shell 历史单独放在该槽的目录下，而且不在挂进 worker 的那个目录里。
	hist, err := eng.tmuxRun(ctx, "a", "show-environment", "-g", "HISTFILE")
	if want := "HISTFILE=" + st.TmuxHistory("a"); err != nil || hist != want {
		t.Fatalf("server 的环境里应有该槽自己的历史文件：%q %v（期望 %s）", hist, err, want)
	}
	if strings.HasPrefix(st.TmuxHistory("a"), st.TmuxDir("a")+"/") {
		t.Fatal("历史文件不应放在挂进 worker 的 socket 目录里")
	}
	if started, err := eng.TmuxEnsure(ctx, "a", ""); err != nil || started {
		t.Fatalf("已在运行时不应再启动一次：%v %v", started, err)
	}
	if err := eng.TmuxKill(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if eng.TmuxAlive(ctx, "a") {
		t.Fatal("结束后不应还在运行")
	}
	// socket 重建：同一个目录下再次启动，路径不变。
	if started, err := eng.TmuxEnsure(ctx, "a", proj); err != nil || !started {
		t.Fatalf("结束后应能重新启动：%v %v", started, err)
	}
}

// tmux-mcp-rs 的全部工具，按它的 README 分组整理：查看类（@read）与其余的。
var (
	tmuxMCPReadTools = []string{"socket-for-path", "list-sessions", "find-session", "list-windows", "list-panes", "list-clients",
		"list-buffers", "get-current-session", "capture-pane", "show-buffer", "search-buffer", "subsearch-buffer", "get-command-result"}
	tmuxMCPActTools = []string{"execute-command", "send-keys", "send-hex", "paste-text", "send-cancel", "send-eof", "send-escape",
		"send-enter", "send-tab", "send-backspace", "send-up", "send-down", "send-left", "send-right", "send-page-up", "send-page-down",
		"send-home", "send-end", "save-buffer", "load-buffer", "delete-buffer", "set-buffer", "append-buffer", "rename-buffer",
		"create-session", "create-window", "split-pane", "rename-session", "rename-window", "rename-pane", "move-window",
		"select-window", "select-pane", "resize-pane", "zoom-pane", "select-layout", "join-pane", "break-pane", "swap-pane",
		"set-synchronize-panes", "kill-session", "kill-window", "kill-pane", "detach-client"}
)

type managedSettings struct {
	Permissions struct {
		Ask  []string `json:"ask"`
		Deny []string `json:"deny"`
	} `json:"permissions"`
	Hooks map[string][]struct {
		Matcher string `json:"matcher"`
		Hooks   []struct {
			Type    string `json:"type"`
			Command string `json:"command"`
		} `json:"hooks"`
	} `json:"hooks"`
}

func readManaged(t *testing.T, sl model.Slot, sock string) (managedSettings, string) {
	t.Helper()
	files, err := bridgeFiles(sl, sock)
	if err != nil {
		t.Fatal(err)
	}
	var m managedSettings
	if err := json.Unmarshal(files["etc/claude-code/managed-settings.d/tmux-bridge.json"], &m); err != nil {
		t.Fatalf("托管设置不是有效的 JSON：%v", err)
	}
	return m, string(files["etc/tmux-mcp/config.toml"])
}

func asked(m managedSettings, tool string) bool {
	for _, rule := range m.Permissions.Ask {
		if ok, _ := path.Match(rule, bridgeMCPPrefix+tool); ok {
			return true
		}
	}
	return false
}

// 三种权限的托管设置：询问与禁止的规则、记录钩子；询问规则与钩子都覆盖且只覆盖查看类以外的工具。
func TestBridgeManagedSettings(t *testing.T) {
	const sock = "/d/slots/a/tmux/sock"
	bash := []string{"Bash(tmux)", "Bash(tmux *)"}

	open, _ := readManaged(t, model.Slot{ID: "a", TmuxBridge: true}, sock) // 未设置权限即完全开放
	if len(open.Permissions.Ask) != 0 || len(open.Permissions.Deny) != 0 {
		t.Errorf("完全开放不应有询问或禁止的规则：%+v", open.Permissions)
	}
	read, policy := readManaged(t, model.Slot{ID: "a", TmuxBridge: true, TmuxMode: model.TmuxRead, TmuxTools: "deny:"}, sock)
	if len(read.Permissions.Ask) != 0 || !slices.Equal(read.Permissions.Deny, bash) {
		t.Errorf("只读应禁止用 Bash 调用 tmux：%+v", read.Permissions)
	}
	if !strings.Contains(policy, `mode = "allow"`) || !strings.Contains(policy, `items = ["@read"]`) {
		t.Errorf("只读的工具范围应固定为 @read，不受另存的工具范围影响：\n%s", policy)
	}
	confirm, policy := readManaged(t, model.Slot{ID: "a", TmuxBridge: true, TmuxMode: model.TmuxConfirm}, sock)
	if !slices.Equal(confirm.Permissions.Deny, bash) || !strings.Contains(policy, `items = ["@kill"]`) {
		t.Errorf("执行前确认应禁止用 Bash 调用 tmux，工具范围同默认：%+v\n%s", confirm.Permissions, policy)
	}

	for _, m := range []managedSettings{open, read, confirm} {
		for _, ev := range []string{"PostToolUse", "PostToolUseFailure"} {
			if len(m.Hooks[ev]) != 1 || len(m.Hooks[ev][0].Hooks) != 1 || !strings.Contains(m.Hooks[ev][0].Hooks[0].Command, "/d/slots/a/tmux/calls.jsonl") {
				t.Fatalf("%s 应有一个写桥接记录的钩子：%+v", ev, m.Hooks[ev])
			}
		}
	}
	matcher := regexp.MustCompile(open.Hooks["PostToolUse"][0].Matcher)
	for _, tool := range tmuxMCPActTools {
		if !asked(confirm, tool) {
			t.Errorf("执行前确认应询问 %s", tool)
		}
		if !matcher.MatchString(bridgeMCPPrefix + tool) {
			t.Errorf("应记录 %s", tool)
		}
	}
	for _, tool := range tmuxMCPReadTools {
		if asked(confirm, tool) {
			t.Errorf("查看类工具 %s 不应询问", tool)
		}
		if matcher.MatchString(bridgeMCPPrefix + tool) {
			t.Errorf("查看类工具 %s 不应记录", tool)
		}
	}
	if matcher.MatchString("mcp__other__execute-command") || matcher.MatchString(bridgeMCPPrefix+"execute-commands") {
		t.Error("钩子只应匹配 tmux 这个服务器的工具全名")
	}
}

// 钩子的命令在 sh 中执行：写下的记录能被解析出来，路径中的空格与引号不影响。
func TestBridgeRecordHook(t *testing.T) {
	dir := filepath.Join(t.TempDir(), `x y'z`)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	m, _ := readManaged(t, model.Slot{ID: "a", TmuxBridge: true}, filepath.Join(dir, "sock"))
	cmd := m.Hooks["PostToolUse"][0].Hooks[0].Command
	for _, in := range []string{
		`{"session_id":"s1","hook_event_name":"PostToolUse","tool_name":"mcp__tmux__execute-command","tool_input":{"paneId":"%0","command":"make -j8 'all'"},"tool_response":{"commandId":"c1"}}`,
		"{\n  \"hook_event_name\": \"PostToolUseFailure\",\n  \"tool_name\": \"mcp__tmux__send-keys\",\n  \"tool_input\": {\"paneId\": \"%1\", \"keys\": \"C-c\"},\n  \"error\": \"pane not found\\nmore\"\n}",
	} {
		c := exec.Command("sh", "-c", cmd)
		c.Stdin = strings.NewReader(in)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("钩子执行失败：%v %s", err, out)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, bridgeCallsName))
	if err != nil {
		t.Fatal(err)
	}
	calls := parseBridgeCalls(data)
	if len(calls) != 2 || time.Since(calls[0].At) > time.Minute {
		t.Fatalf("应解析出两条带时间的记录：%+v\n%s", calls, data)
	}
	want := []model.BridgeCall{
		{Tool: "execute-command", Input: "make -j8 'all'", Pane: "%0", Session: "s1"},
		{Tool: "send-keys", Input: "C-c", Pane: "%1", Failed: true, Error: "pane not found"},
	}
	for i := range want {
		want[i].At = calls[i].At
		if calls[i] != want[i] {
			t.Errorf("第 %d 条：%+v，应为 %+v", i+1, calls[i], want[i])
		}
	}
}

func TestParseBridgeCalls(t *testing.T) {
	data := strings.Join([]string{
		`{"t":"2026-12-04T01:02:03Z","call":{"tool_name":"mcp__tmux__create-window","tool_input":{"sessionId":"$0","name":"build"}}}`,
		`{"t":"2026-12-04T01:02:04Z","call":{"tool_name":"mcp__tmux__send-ke`, // 写了一半
		`{"t":"2026-12-04T01:02:05Z","call":{"tool_name":"Bash","tool_input":{"command":"ls"}}}`,
		`{"t":"2026-12-04T01:02:06Z","call":{"tool_name":"mcp__tmux__paste-text","tool_input":{"paneId":"%2","text":"` + strings.Repeat("x", 400) + `"}}}`,
	}, "\n")
	calls := parseBridgeCalls([]byte(data))
	if len(calls) != 2 {
		t.Fatalf("应跳过损坏的与其他工具的记录：%+v", calls)
	}
	if calls[0].Tool != "create-window" || calls[0].Input != "名称 build · 会话 $0" || calls[0].Pane != "" {
		t.Errorf("其他工具应按字段列出除 pane 以外的参数：%+v", calls[0])
	}
	if calls[1].Pane != "%2" || len([]rune(calls[1].Input)) != 301 || !strings.HasSuffix(calls[1].Input, "…") {
		t.Errorf("过长的内容应截断：%+v", calls[1])
	}
}

func TestBridgeCallInput(t *testing.T) {
	for _, c := range []struct {
		in         map[string]any
		text, pane string
	}{
		{map[string]any{"paneId": "%1", "direction": "horizontal", "size": float64(50)}, "方向 水平 · 大小 50", "%1"},
		{map[string]any{"paneId": "%3"}, "", "%3"},
		{map[string]any{"zoom": true, "extra": []any{"a"}, "skip": nil}, `extra ["a"] · zoom 是`, ""},
		{map[string]any{"paneId": "%0", "keys": "C-c", "name": "x"}, "C-c", "%0"},
	} {
		if text, pane := bridgeCallInput(c.in); text != c.text || pane != c.pane {
			t.Errorf("bridgeCallInput(%v) = %q, %q；期望 %q, %q", c.in, text, pane, c.text, c.pane)
		}
	}
}

func TestTmuxCallsRotate(t *testing.T) {
	eng, st := newTestEngine(t, nil, nil)
	if err := st.SaveSlot(model.Slot{ID: "a", Gateway: "g", Landing: "l", Subnet: "198.18.0.0/30", Shell: "/bin/bash", UID: 1000, GID: 1000}, true); err != nil {
		t.Fatal(err)
	}
	if calls, err := eng.TmuxCalls("a", 0); err != nil || len(calls) != 0 {
		t.Fatalf("没有记录时应为空：%v %v", calls, err)
	}
	dir := st.TmuxDir("a")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	line := func(i int) string {
		return fmt.Sprintf(`{"t":"2026-12-04T01:02:03Z","call":{"tool_name":"mcp__tmux__send-keys","tool_input":{"keys":"k%d"}}}`+"\n", i)
	}
	var big strings.Builder
	for i := 0; big.Len() <= bridgeCallsMax; i++ {
		big.WriteString(line(i))
	}
	if err := os.WriteFile(filepath.Join(dir, bridgeCallsName), []byte(big.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	calls, err := eng.TmuxCalls("a", 3)
	if err != nil || len(calls) != 3 {
		t.Fatalf("应返回最近的 3 条：%v %v", calls, err)
	}
	if _, err := os.Stat(filepath.Join(dir, bridgeCallsOld)); err != nil {
		t.Fatalf("超过上限后应换成上一份：%v", err)
	}
	// 换下之后写进新文件的记录排在后面。
	if err := os.WriteFile(filepath.Join(dir, bridgeCallsName), []byte(line(-1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if calls, _ = eng.TmuxCalls("a", 1); len(calls) != 1 || calls[0].Input != "k-1" {
		t.Fatalf("最近的一条应来自新文件：%+v", calls)
	}
}

// 桥接有权限设置之前开启的槽位：那时创建的容器（没有托管设置）不算不一致；设过权限的槽位则要求重建。
func TestOldWorkerDigestsBridge(t *testing.T) {
	p := testParams()
	sl := model.Slot{ID: "a", TmuxBridge: true}
	extra, err := bridgeFiles(sl, "/d/slots/a/tmux/sock")
	if err != nil {
		t.Fatal(err)
	}
	pre := map[string][]byte{}
	for k, v := range extra {
		if !strings.HasPrefix(k, "etc/claude-code/") {
			pre[k] = v
		}
	}
	_, before := workerSpecDigest(p, p.Ident, pre)
	_, now := workerSpecDigest(p, p.Ident, extra)
	if before == now {
		t.Fatal("托管设置应计入摘要")
	}
	if !slices.Contains(oldWorkerDigests(sl, p, p.Ident, extra), before) {
		t.Error("未设置权限的槽位，没有托管设置的容器应仍可使用")
	}
	sl.TmuxMode = model.TmuxOpen
	if slices.Contains(oldWorkerDigests(sl, p, p.Ident, extra), before) {
		t.Error("设过权限的槽位应要求重建")
	}
}
