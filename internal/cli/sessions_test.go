package cli

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
	"github.com/sheyestherrr/cc-cluster/internal/web"
)

// 网页终端中的 shell 从本机运行的网页界面读取：只数该槽位的 shell，读不到时按 0 计。
func TestWebShells(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if n := webShells(ctx, dir, "a"); n != 0 {
		t.Fatalf("网页界面未运行时应为 0: %d", n)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/terminals" || r.Header.Get(web.TokenHeader) != "tok" {
			http.Error(w, "{}", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"slot":"a","kind":"shell"},{"slot":"a","kind":"claude"},{"slot":"b","kind":"shell"},{"slot":"a","kind":"shell"}]}`)
	}))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	record := func(token string) {
		// 运行记录中的进程须仍在运行且不是本进程：用父进程（go test）的进程号。
		b, _ := json.Marshal(webRun{PID: os.Getppid(), Port: port, Token: token})
		if err := os.WriteFile(webRunPath(dir), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	record("tok")
	if n := webShells(ctx, dir, "a"); n != 2 {
		t.Fatalf("应只数槽位 a 的 shell（Claude Code 已作为交互式会话计入）: %d", n)
	}
	record("bad")
	if n := webShells(ctx, dir, "a"); n != 0 {
		t.Fatalf("读取失败时应为 0: %d", n)
	}
}

func TestInterruptible(t *testing.T) {
	bg, fg := interruptible([]engine.ClaudeSession{
		{Kind: "background", State: "working", Status: "busy", PID: 1},    // 正在执行：计入
		{Kind: "background", State: "blocked", Status: "waiting", PID: 2}, // 等待确认：计入
		{Kind: "background", State: "done", Status: "idle", PID: 3},       // 空闲：停止后照常附加，不计入
		{Kind: "background", State: "failed"},                             // 进程已不在：不计入
		{Kind: "interactive", Status: "idle", PID: 4},                     // 交互式会话：计入
	})
	if bg != 2 || fg != 1 {
		t.Fatalf("bg=%d fg=%d", bg, fg)
	}
}
