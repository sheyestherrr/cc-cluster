package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
	"github.com/sheyestherrr/cc-cluster/internal/web"
)

// interruptible 统计停止或重建 worker 时会被中断的后台会话与交互式会话（见 engine.ClaudeSession.Interruptible）。
func interruptible(sessions []engine.ClaudeSession) (bg, fg int) {
	for _, s := range sessions {
		switch {
		case !s.Interruptible():
		case s.Background():
			bg++
		default:
			fg++
		}
	}
	return bg, fg
}

// interruptNote 说明槽内将被中断的会话，如“1 个正在执行的后台会话、1 个交互式会话、1 个网页终端中的 shell”；
// 没有时为空。claude 报告其中是否有 Claude Code 的会话（它们的对话记录保留）。
// worker 未运行、槽内没有安装 Claude Code 或查询失败时，Claude Code 的会话不计入。
// 网页终端中的 Claude Code 已作为交互式会话计入；其中的 shell 见 webShells。
func (a *app) interruptNote(ctx context.Context, eng *engine.Engine, slot string) (note string, claude bool) {
	var parts []string
	if sessions, err := eng.ClaudeSessions(ctx, slot, "", false); err == nil {
		bg, fg := interruptible(sessions)
		if bg > 0 {
			parts = append(parts, fmt.Sprintf("%d 个正在执行的后台会话", bg))
		}
		if fg > 0 {
			parts = append(parts, fmt.Sprintf("%d 个交互式会话", fg))
		}
	}
	claude = len(parts) > 0
	held, _ := eng.WebTerminals(ctx, slot)
	if n := webShells(ctx, a.dataDir, slot, held); n > 0 {
		parts = append(parts, fmt.Sprintf("%d 个网页终端中的 shell", n))
	}
	return strings.Join(parts, "、"), claude
}

// webShells 统计槽位 slot 的网页终端里运行 shell 的个数：held 是 worker 中由 dtach 持有的终端（网页界面未运行时同样存在），
// 再加上本机运行的网页界面列出的终端（worker 中没有 dtach 时，终端只在网页界面中），按终端 ID 去重。
// 读取失败的部分不计，不妨碍停止与重建。
func webShells(ctx context.Context, dataDir, slot string, held []engine.TerminalInfo) int {
	ids := map[string]bool{}
	for _, t := range held {
		if t.Kind == engine.TermShell {
			ids[t.ID] = true
		}
	}
	for _, t := range webTerminals(ctx, dataDir) {
		if t.Slot == slot && t.Kind == engine.TermShell {
			ids[t.ID] = true
		}
	}
	return len(ids)
}

// webTerm 是本机运行的网页界面列出的一个终端。
type webTerm struct {
	ID   string `json:"id"`
	Slot string `json:"slot"`
	Kind string `json:"kind"`
}

// webTerminals 读取本机运行的网页界面中的终端；网页界面未运行或读取失败时为空。
func webTerminals(ctx context.Context, dataDir string) []webTerm {
	if dataDir == "" {
		return nil
	}
	r, ok := runningWeb(dataDir)
	if !ok || r.Token == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/terminals", r.Port), nil)
	if err != nil {
		return nil
	}
	req.Header.Set(web.TokenHeader, r.Token)
	// 不经代理：访问的是本机。
	resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var out struct {
		Data []webTerm `json:"data"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out) != nil {
		return nil
	}
	return out.Data
}

// confirmInterrupt 在有终端、且槽内有会被中断的会话时请使用者确认；what 是将要做的操作，如“停止槽位”。
func (a *app) confirmInterrupt(ctx context.Context, eng *engine.Engine, slot, what string) error {
	if !a.interactive {
		return nil
	}
	note, claude := a.interruptNote(ctx, eng, slot)
	if note == "" {
		return nil
	}
	msg := fmt.Sprintf("槽位 %s 中有 %s，%s将中断这些会话", slot, note, what)
	if claude {
		msg += "（对话记录保留）"
	}
	ok, err := a.confirm(msg+"。是否继续？", false)
	if err != nil {
		return err
	}
	if !ok {
		return errCancelled
	}
	return nil
}

// slotSessionsCmd 列出槽内的 Claude Code 会话。
func (a *app) slotSessionsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "sessions <槽位>",
		Short:             "列出槽内的 Claude Code 会话",
		Long:              "列出槽内的 Claude Code 会话：后台会话（可以附加）与交互式会话（已打开的终端）。worker 需在运行中。",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSlot),
	}
	all := cmd.Flags().Bool("all", false, "同时列出已完成的后台会话")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx, id := cmd.Context(), args[0]
		eng, _, err := a.open(ctx, true)
		if err != nil {
			return err
		}
		status, err := eng.SlotStatus(ctx, id)
		if err != nil {
			return err
		}
		if status.State == engine.StateAbsent || status.State == engine.StateStopped {
			return fmt.Errorf("槽位 %s 的 worker 未运行；请先执行 slot up %s", id, id)
		}
		sessions, err := eng.ClaudeSessions(ctx, id, "", *all)
		if err != nil {
			return fmt.Errorf("无法列出槽位 %s 中的 Claude Code 会话：%w", id, err)
		}
		if len(sessions) == 0 {
			fmt.Fprintln(a.out, "暂无会话")
			return nil
		}
		// 后台会话的最新结果（读不到时照常列出，结果一栏为空）。
		details, _ := eng.ClaudeSessionDetails(ctx, id)
		w := a.table()
		fmt.Fprintln(w, "ID\t类型\t状态\t启动时间\t目录\t名称\t最新结果")
		for _, s := range sessions {
			kind, state := "交互式", "运行中"
			if s.Background() {
				kind, state = "后台", claudeStates[s.State]
				if state == "" {
					state = s.State
				}
			}
			started := "-"
			if s.StartedAt > 0 {
				started = time.UnixMilli(s.StartedAt).Format("01-02 15:04")
			}
			result := ""
			if s.Background() {
				result = oneLine(details[s.ID].Detail, 40)
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", orDash(s.ID), kind, state, started, s.Cwd, s.Name, result)
		}
		if err := w.Flush(); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "附加到后台会话：cc-cluster claude %s <目录> -- attach <ID>；或在该目录执行 cc-cluster claude %s 后选择\n", id, id)
		fmt.Fprintf(a.out, "停止：cc-cluster slot exec %s -- claude stop <ID>；移除已结束的：cc-cluster slot exec %s -- claude rm <ID>（对话记录保留）\n", id, id)
		return nil
	}
	return cmd
}

// oneLine 把文字合成一行（换行与连续空白换成一个空格），超过 n 个字符时截短并加省略号。
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
