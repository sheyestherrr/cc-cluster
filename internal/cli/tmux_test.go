package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
)

// tmux --log 列出桥接记录；参数的搭配不对时给出用法错误。
func TestTmuxLog(t *testing.T) {
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "none.sock")) // 不去碰真的 Docker
	dir := filepath.Join(t.TempDir(), "data")
	st, err := store.Init(dir, model.Cluster{Name: "t", GatewayImage: "g", WorkerImage: "w"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSlot(model.Slot{ID: "a", Gateway: "g", Landing: "l", Subnet: "198.18.0.0/30", Shell: "/bin/bash", UID: 1000, GID: 1000}, true); err != nil {
		t.Fatal(err)
	}
	out, _, code := runCLI("--data-dir", dir, "tmux", "a", "--log")
	if code != 0 || !strings.Contains(out, "槽位 a 暂无桥接记录") {
		t.Fatalf("没有记录时（退出码 %d）：%s", code, out)
	}

	records := `{"t":"2026-12-04T01:02:03Z","call":{"hook_event_name":"PostToolUse","tool_name":"mcp__tmux__execute-command","tool_input":{"paneId":"%0","command":"make\n all"}}}
{"t":"2026-12-04T01:02:04Z","call":{"hook_event_name":"PostToolUseFailure","tool_name":"mcp__tmux__send-keys","tool_input":{"paneId":"%1","keys":"C-c"},"error":"pane not found"}}
`
	if err := os.MkdirAll(st.TmuxDir("a"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.TmuxDir("a"), "calls.jsonl"), []byte(records), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code = runCLI("--data-dir", dir, "tmux", "a", "--log")
	for _, want := range []string{"时间", "execute-command", "%0", "make all", "成功", "send-keys", "失败：pane not found"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("桥接记录中缺少 %q（退出码 %d）：\n%s", want, code, out)
		}
	}
	if out, _, _ = runCLI("--data-dir", dir, "tmux", "a", "--log", "-n", "1"); strings.Contains(out, "execute-command") || !strings.Contains(out, "send-keys") {
		t.Errorf("-n 1 应只列出最近的一条：\n%s", out)
	}

	for _, args := range [][]string{{"--mode", "read"}, {"--last", "3"}, {"--log", "--on"}} {
		_, errOut, code := runCLI(append([]string{"--data-dir", dir, "tmux", "a"}, args...)...)
		if code == 0 || !strings.Contains(errOut, "须") && !strings.Contains(errOut, "只能使用一个") {
			t.Errorf("%v 应报用法错误（退出码 %d）：%s", args, code, errOut)
		}
	}
}
