package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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

// claudeIDRe 是后台会话短 ID 的写法（claude --bg 打印的 8 位十六进制，这里放宽为字母、数字、下划线与短横线）。
// 不以短横线开头，传给 claude 时不会被当作选项。claude stop 与 rm 只认 ID，不认名称。
var claudeIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// SessionDetail 是后台会话记录中的任务与最新结果，取自 ~/.claude/jobs/<ID>/state.json。
// 记录中还有启动参数、提供方的环境等字段，只取这三项。
type SessionDetail struct {
	Intent    string // 启动时的要求
	Detail    string // 最新的状态或结果（Claude Code 在会话列表中显示的那一行）
	UpdatedAt string // 记录的更新时间（RFC 3339）
}

// sessionDetailsScript 依次打印 $1/.claude/jobs 下各后台会话的 ID 与 state.json（每份至多 64 KB），以 \036 分隔。
const sessionDetailsScript = `for f in "$1"/.claude/jobs/*/state.json; do
	[ -f "$f" ] || continue
	d=${f%/state.json}
	printf '\036%s\n' "${d##*/}"
	head -c 65536 "$f"
done`

// maxSessionText 是任务与结果显示的最大字符数。
const maxSessionText = 2000

// ClaudeSessionDetails 读取槽内各后台会话的任务与最新结果，键是会话的短 ID。在 worker 中读取（HOME 中的符号链接
// 在容器内解析）；没有记录时为空。worker 需在运行中。
func (e *Engine) ClaudeSessionDetails(ctx context.Context, slot string) (map[string]SessionDetail, error) {
	if !e.HasClaudeJobs(slot) {
		return nil, nil
	}
	ident, ok, err := e.st.Identity(slot)
	if err != nil || !ok {
		return nil, err
	}
	res, err := e.dk.Exec(ctx, e.WorkerContainer(slot), []string{"/bin/sh", "-c", sessionDetailsScript, "sh", ident.Home()}, dockerapi.ExecOptions{})
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, &exitError{code: res.ExitCode, output: strings.TrimSpace(res.Stderr)}
	}
	return parseSessionDetails(res.Stdout), nil
}

// parseSessionDetails 解析 sessionDetailsScript 的输出。解析不了的记录（被截断、格式改变）跳过。
func parseSessionDetails(out string) map[string]SessionDetail {
	m := map[string]SessionDetail{}
	for _, rec := range strings.Split(out, "\036") {
		id, body, ok := strings.Cut(rec, "\n")
		if !ok || !claudeIDRe.MatchString(id) {
			continue
		}
		var st struct {
			Intent    string `json:"intent"`
			Detail    string `json:"detail"`
			UpdatedAt string `json:"updatedAt"`
		}
		if json.Unmarshal([]byte(body), &st) != nil {
			continue
		}
		m[id] = SessionDetail{Intent: clip(st.Intent, maxSessionText), Detail: clip(st.Detail, maxSessionText), UpdatedAt: st.UpdatedAt}
	}
	return m
}

// clip 去掉首尾空白，超过 n 个字符时截短并加省略号。
func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// StopClaudeSession 停止槽内的后台会话（claude stop），对话记录保留，之后可以再附加。worker 需在运行中。
func (e *Engine) StopClaudeSession(ctx context.Context, slot, id string) error {
	err := e.claudeSessionCmd(ctx, slot, id, "stop", func(s ClaudeSession) error {
		if !s.Running() {
			return fmt.Errorf("后台会话 %s 已结束", sessionName(s))
		}
		return nil
	})
	e.record("session.stop", slot, err, "会话 "+id)
	return err
}

// RemoveClaudeSession 把已结束的后台会话从列表中移除（claude rm），对话记录保留，可用 claude --resume 继续。
// 正在运行的会话不移除（claude rm 会一并结束它），须先停止。
func (e *Engine) RemoveClaudeSession(ctx context.Context, slot, id string) error {
	err := e.claudeSessionCmd(ctx, slot, id, "rm", func(s ClaudeSession) error {
		if s.Running() {
			return fmt.Errorf("后台会话 %s 正在运行；请先停止", sessionName(s))
		}
		return nil
	})
	e.record("session.rm", slot, err, "会话 "+id)
	return err
}

// claudeSessionCmd 核对后台会话存在且满足 check 后，在槽内执行 claude <verb> <ID>。
func (e *Engine) claudeSessionCmd(ctx context.Context, slot, id, verb string, check func(ClaudeSession) error) error {
	if !claudeIDRe.MatchString(id) {
		return fmt.Errorf("后台会话 ID %q 无效", id)
	}
	sessions, err := e.ClaudeSessions(ctx, slot, "", true)
	if err != nil {
		return fmt.Errorf("无法列出槽位 %s 中的 Claude Code 会话：%w", slot, err)
	}
	var found *ClaudeSession
	for i := range sessions {
		if sessions[i].Background() && sessions[i].ID == id {
			found = &sessions[i]
		}
	}
	if found == nil {
		return fmt.Errorf("槽位 %s 中没有后台会话 %s", slot, id)
	}
	if err := check(*found); err != nil {
		return err
	}
	res, err := e.dk.Exec(ctx, e.WorkerContainer(slot), []string{"claude", verb, id}, dockerapi.ExecOptions{})
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return &exitError{code: res.ExitCode, output: strings.TrimSpace(res.Stderr + res.Stdout)}
	}
	return nil
}

// sessionName 是会话给人看的名称：有名称时写“名称（ID）”。
func sessionName(s ClaudeSession) string {
	if s.Name != "" && s.Name != s.ID {
		return s.Name + "（" + s.ID + "）"
	}
	return s.ID
}
