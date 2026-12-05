package engine

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
)

// 样本取自 Claude Code 2.1.334 的 claude agents --json（后台会话与终端已断开的交互式会话）。
func TestParseClaudeSessions(t *testing.T) {
	out := `[
  {"pid": 118, "id": "9e717f68", "cwd": "/w/app", "kind": "background", "startedAt": 1796225661085,
   "sessionId": "9e717f68-6c3a-43e4-b210-f36c5dbdcbab", "name": "probe", "status": "idle", "state": "done"},
  {"id": "190c76eb", "name": "fix tests", "kind": "background", "state": "failed", "cwd": "/w/app"},
  {"id": null, "name": "app-aa", "kind": "interactive", "state": null, "status": "idle", "pid": 640, "cwd": "/w/app"}
]`
	got, err := parseClaudeSessions([]byte(out))
	if err != nil || len(got) != 3 {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	if s := got[0]; !s.Background() || !s.Running() || s.ID != "9e717f68" || s.State != "done" || s.SessionID == "" {
		t.Errorf("运行中的后台会话：%+v", s)
	}
	if s := got[1]; !s.Background() || s.Running() || s.State != "failed" {
		t.Errorf("已结束的后台会话：%+v", s)
	}
	if s := got[2]; s.Background() || !s.Running() || s.ID != "" {
		t.Errorf("交互式会话：%+v", s)
	}
	if _, err := parseClaudeSessions([]byte("Error: unknown option")); err == nil {
		t.Error("不是 JSON 时应报错")
	}
}

func TestClaudeSessionsWithoutClaude(t *testing.T) {
	eng, st := newTestEngine(t, nil, nil)
	if eng.HasClaudeJobs("a") {
		t.Error("没有 HOME 时不应有后台会话的记录")
	}
	jobs := filepath.Join(st.HomeDir("a"), ".claude", "jobs")
	if err := os.MkdirAll(jobs, 0o755); err != nil {
		t.Fatal(err)
	}
	if eng.HasClaudeJobs("a") {
		t.Error("jobs 目录为空时不应有记录")
	}
	if err := os.Mkdir(filepath.Join(jobs, "9e717f68"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !eng.HasClaudeJobs("a") {
		t.Error("jobs 目录非空时应有记录")
	}
	// 没有安装 Claude Code：不进容器查询（这里的引擎没有 Docker），直接返回空列表。
	if got, err := eng.ClaudeSessions(context.Background(), "a", "", true); err != nil || got != nil {
		t.Fatalf("got=%v err=%v", got, err)
	}
}

// 样本的字段取自 Claude Code 2.1.334 的 ~/.claude/jobs/<ID>/state.json（节选）。
func TestSessionDetails(t *testing.T) {
	root := t.TempDir()
	jobs := filepath.Join(root, ".claude", "jobs")
	write := func(id, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(jobs, id), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(jobs, id, "state.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("185aa777", `{"state":"working","detail":"已完成：在 README 中补充了安装说明。\n","intent":"say hi","providerEnv":{"CLAUDE_BG_SESSION_CREDENTIAL":"env-key"},"updatedAt":"2026-12-05T10:44:21.302Z"}`)
	write("d7e377da", `{"state":"working","intent":"`+strings.Repeat("长", maxSessionText+5)+`"}`)
	write("broken01", `{"state":`)
	if err := os.WriteFile(filepath.Join(jobs, "pins.json"), []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(jobs, "empty000"), 0o755); err != nil {
		t.Fatal(err)
	}

	out, err := exec.Command("/bin/sh", "-c", sessionDetailsScript, "sh", root).Output()
	if err != nil {
		t.Fatal(err)
	}
	got := parseSessionDetails(string(out))
	if len(got) != 2 {
		t.Fatalf("应解析出两条记录（损坏的、没有 state.json 的跳过）: %v", got)
	}
	if d := got["185aa777"]; d.Intent != "say hi" || d.Detail != "已完成：在 README 中补充了安装说明。" || d.UpdatedAt != "2026-12-05T10:44:21.302Z" {
		t.Errorf("记录不对: %+v", d)
	}
	if d := got["d7e377da"]; len([]rune(d.Intent)) != maxSessionText+1 || !strings.HasSuffix(d.Intent, "…") || d.Detail != "" {
		t.Errorf("过长的任务应截短: %d", len([]rune(d.Intent)))
	}
	// 没有记录目录时输出为空。
	if out, err := exec.Command("/bin/sh", "-c", sessionDetailsScript, "sh", t.TempDir()).Output(); err != nil || len(out) != 0 {
		t.Errorf("没有记录时应无输出: %q %v", out, err)
	}
	// ID 写法不对的记录不采用。
	if got := parseSessionDetails("\036../x\n{\"detail\":\"x\"}"); len(got) != 0 {
		t.Errorf("ID 无效的记录应跳过: %v", got)
	}
}

func TestClaudeSessionID(t *testing.T) {
	for id, ok := range map[string]bool{"a8ccfb2f": true, "c74b1f98": true, "my_job-1": true, "": false, "-rf": false, "a b": false, "../x": false, strings.Repeat("a", 65): false} {
		if claudeIDRe.MatchString(id) != ok {
			t.Errorf("%q 应为 %v", id, ok)
		}
	}
	// ID 写法不对时不进容器（这里的引擎没有 Docker）。
	eng, _ := newTestEngine(t, nil, nil)
	if err := eng.StopClaudeSession(context.Background(), "a", "-rf"); err == nil || !strings.Contains(err.Error(), "无效") {
		t.Errorf("应报 ID 无效: %v", err)
	}
	if err := eng.RemoveClaudeSession(context.Background(), "a", "x y"); err == nil || !strings.Contains(err.Error(), "无效") {
		t.Errorf("应报 ID 无效: %v", err)
	}
}

// execDaemon 是只处理 exec 的假 Docker 守护进程：按命令行返回写死的输出与退出码，并记下执行过的命令。
func execDaemon(t *testing.T, reply func(cmd []string) (string, int)) (*dockerapi.Client, *[][]string) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var cmds [][]string
	codes := map[string]int{}
	outs := map[string]string{}
	mux := http.NewServeMux()
	mux.HandleFunc("/version", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Version":"test","ApiVersion":"1.44","MinAPIVersion":"1.24"}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/exec") && strings.Contains(r.URL.Path, "/containers/"):
			var body struct{ Cmd []string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			id := fmt.Sprintf("e%d", len(cmds))
			cmds = append(cmds, body.Cmd)
			outs[id], codes[id] = reply(body.Cmd)
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprintf(w, `{"Id":%q}`, id)
		case strings.HasSuffix(r.URL.Path, "/start"):
			id := path.Base(path.Dir(r.URL.Path))
			hdr := make([]byte, 8)
			hdr[0] = 1
			binary.BigEndian.PutUint32(hdr[4:], uint32(len(outs[id])))
			_, _ = w.Write(append(hdr, outs[id]...))
		case strings.HasSuffix(r.URL.Path, "/json"):
			_, _ = fmt.Fprintf(w, `{"ExitCode":%d,"Running":false}`, codes[path.Base(path.Dir(r.URL.Path))])
		default:
			http.NotFound(w, r)
		}
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	dk, err := dockerapi.New(context.Background(), "unix://"+sock)
	if err != nil {
		t.Fatal(err)
	}
	return dk, &cmds
}

// 停止只用于运行中的后台会话，移除只用于已结束的；核对通过后才执行 claude stop / rm。
func TestStopAndRemoveClaudeSession(t *testing.T) {
	list := `[{"pid": 61, "id": "d7e377da", "name": "slow1", "kind": "background", "status": "busy", "state": "working", "cwd": "/w"},
{"id": "185aa777", "name": "done1", "kind": "background", "state": "stopped", "cwd": "/w"},
{"id": null, "name": "app-aa", "kind": "interactive", "pid": 640, "cwd": "/w"}]`
	dk, cmds := execDaemon(t, func(cmd []string) (string, int) {
		switch strings.Join(cmd, " ") {
		case "claude agents --json --all":
			return list, 0
		case "claude stop d7e377da":
			return "stopped d7e377da\n", 0
		case "claude rm 185aa777":
			return "removed 185aa777\n", 0
		}
		return "No session matching\n", 1
	})
	st, err := store.Init(t.TempDir(), model.Cluster{Name: "t"})
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(st.HomeDir("a"), ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	eng, err := New(st, dk, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ran := func() string {
		var out []string
		for _, c := range *cmds {
			if c[0] == "claude" && c[1] != "agents" {
				out = append(out, strings.Join(c, " "))
			}
		}
		*cmds = nil
		return strings.Join(out, ";")
	}

	if err := eng.StopClaudeSession(ctx, "a", "d7e377da"); err != nil || ran() != "claude stop d7e377da" {
		t.Fatalf("停止运行中的会话: %v", err)
	}
	if err := eng.StopClaudeSession(ctx, "a", "185aa777"); err == nil || !strings.Contains(err.Error(), "已结束") || ran() != "" {
		t.Fatalf("已结束的会话不应停止: %v", err)
	}
	if err := eng.RemoveClaudeSession(ctx, "a", "d7e377da"); err == nil || !strings.Contains(err.Error(), "请先停止") || ran() != "" {
		t.Fatalf("运行中的会话不应移除: %v", err)
	}
	if err := eng.RemoveClaudeSession(ctx, "a", "185aa777"); err != nil || ran() != "claude rm 185aa777" {
		t.Fatalf("移除已结束的会话: %v", err)
	}
	if err := eng.StopClaudeSession(ctx, "a", "nosuch01"); err == nil || !strings.Contains(err.Error(), "没有后台会话 nosuch01") || ran() != "" {
		t.Fatalf("不存在的会话: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(st.Dir(), "ops.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var ops []model.Op
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var o model.Op
		if json.Unmarshal([]byte(l), &o) == nil {
			ops = append(ops, o)
		}
	}
	if len(ops) != 5 || ops[0].Op != "session.stop" || !ops[0].OK || ops[1].OK || ops[3].Op != "session.rm" || !ops[3].OK {
		t.Fatalf("操作记录不对: %+v", ops)
	}
}
