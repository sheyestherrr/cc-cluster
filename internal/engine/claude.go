package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
)

// ClaudeSession 是槽内的一个 Claude Code 会话，取自 claude agents --json。
type ClaudeSession struct {
	ID        string `json:"id"`        // 后台会话的短 ID（claude attach 用）
	SessionID string `json:"sessionId"` // 对话的完整 ID（claude --resume 用）
	Name      string `json:"name"`
	Kind      string `json:"kind"`   // background（后台会话）或 interactive（交互式会话）
	State     string `json:"state"`  // 后台会话：working、blocked、done、failed、stopped
	Status    string `json:"status"` // 进程在运行时：busy、waiting、idle
	PID       int    `json:"pid"`
	Cwd       string `json:"cwd"`
	StartedAt int64  `json:"startedAt"` // Unix 毫秒
}

// Background 表示后台会话（可以 claude attach 附加）。
func (s ClaudeSession) Background() bool { return s.Kind == "background" }

// Running 表示会话的进程正在运行。
func (s ClaudeSession) Running() bool { return s.PID > 0 }

// Interruptible 表示停止或重建 worker 会中断它：正在执行或等待确认的后台会话，以及交互式会话（已打开的终端）。
// 空闲的后台会话不算，停止后照常可以附加。
func (s ClaudeSession) Interruptible() bool {
	return s.Running() && (!s.Background() || s.Status == "busy" || s.Status == "waiting")
}

// HasClaudeJobs 表示槽位 HOME 中有后台会话的记录（~/.claude/jobs 非空）。
// 没有时不必进容器查询后台会话，省下一次启动 Claude Code 的时间。
func (e *Engine) HasClaudeJobs(slot string) bool {
	ents, err := os.ReadDir(filepath.Join(e.st.HomeDir(slot), ".claude", "jobs"))
	return err == nil && len(ents) > 0
}

// ClaudeSessions 列出槽内的 Claude Code 会话（经 claude agents --json，约 0.2 秒）。
// dir 不为空时只列在该目录（容器内路径）启动的会话；all 为真时包括已完成的后台会话。
// 槽内没有安装 Claude Code 时返回空列表；worker 需在运行中。
func (e *Engine) ClaudeSessions(ctx context.Context, slot, dir string, all bool) ([]ClaudeSession, error) {
	if _, err := os.Lstat(filepath.Join(e.st.HomeDir(slot), ".local", "bin", "claude")); err != nil {
		return nil, nil
	}
	cmd := []string{"claude", "agents", "--json"}
	if all {
		cmd = append(cmd, "--all")
	}
	if dir != "" {
		cmd = append(cmd, "--cwd", dir)
	}
	res, err := e.dk.Exec(ctx, e.WorkerContainer(slot), cmd, dockerapi.ExecOptions{})
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, &exitError{code: res.ExitCode, output: strings.TrimSpace(res.Stderr + res.Stdout)}
	}
	return parseClaudeSessions([]byte(res.Stdout))
}

func parseClaudeSessions(b []byte) ([]ClaudeSession, error) {
	var out []ClaudeSession
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("无法解析 claude agents --json 的输出：%w", err)
	}
	return out, nil
}
