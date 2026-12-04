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
// 网页终端中的 Claude Code 已作为交互式会话计入；其中的 shell 从本机运行的网页界面读取。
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
	if n := webShells(ctx, a.dataDir, slot); n > 0 {
		parts = append(parts, fmt.Sprintf("%d 个网页终端中的 shell", n))
	}
	return strings.Join(parts, "、"), claude
}

// webShells 统计本机运行的网页界面中，槽位 slot 的网页终端里运行 shell 的个数。
// 网页界面未运行时没有网页终端；读取失败时同样为 0，不妨碍停止与重建。
func webShells(ctx context.Context, dataDir, slot string) int {
	if dataDir == "" {
		return 0
	}
	r, ok := runningWeb(dataDir)
	if !ok || r.Token == "" {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/terminals", r.Port), nil)
	if err != nil {
		return 0
	}
	req.Header.Set(web.TokenHeader, r.Token)
	// 不经代理：访问的是本机。
	resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	var out struct {
		Data []struct {
			Slot string `json:"slot"`
			Kind string `json:"kind"`
		} `json:"data"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out) != nil {
		return 0
	}
	n := 0
	for _, t := range out.Data {
		if t.Slot == slot && t.Kind == engine.TermShell {
			n++
		}
	}
	return n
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
		w := a.table()
		fmt.Fprintln(w, "ID\t类型\t状态\t启动时间\t目录\t名称")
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
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", orDash(s.ID), kind, state, started, s.Cwd, s.Name)
		}
		if err := w.Flush(); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "附加到后台会话：cc-cluster claude %s <目录> -- attach <ID>；或在该目录执行 cc-cluster claude %s 后选择\n", id, id)
		return nil
	}
	return cmd
}
