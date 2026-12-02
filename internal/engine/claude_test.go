package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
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
