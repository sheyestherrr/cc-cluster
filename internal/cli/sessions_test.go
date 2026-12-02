package cli

import (
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
)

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
