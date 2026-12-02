package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
)

// interruptible 统计停止或重建 worker 时会被中断的 Claude Code 会话：
// 正在执行或等待确认的后台会话，以及前台会话（已打开的终端）。空闲的后台会话不计入，停止后照常可以接回。
func interruptible(sessions []engine.ClaudeSession) (bg, fg int) {
	for _, s := range sessions {
		switch {
		case !s.Running():
		case !s.Background():
			fg++
		case s.Status == "busy" || s.Status == "waiting":
			bg++
		}
	}
	return bg, fg
}

// interruptNote 说明槽内将被中断的会话，如“1 个正在执行的后台会话、1 个前台会话”；没有时为空。
// worker 未运行、槽内没有安装 Claude Code 或查询失败时同样为空。
func interruptNote(ctx context.Context, eng *engine.Engine, slot string) string {
	sessions, err := eng.ClaudeSessions(ctx, slot, "", false)
	if err != nil {
		return ""
	}
	bg, fg := interruptible(sessions)
	var parts []string
	if bg > 0 {
		parts = append(parts, fmt.Sprintf("%d 个正在执行的后台会话", bg))
	}
	if fg > 0 {
		parts = append(parts, fmt.Sprintf("%d 个前台会话", fg))
	}
	return strings.Join(parts, "、")
}

// confirmInterrupt 在有终端、且槽内有会被中断的 Claude Code 会话时请使用者确认；what 是将要做的操作，如“停止槽位”。
func (a *app) confirmInterrupt(ctx context.Context, eng *engine.Engine, slot, what string) error {
	if !a.interactive {
		return nil
	}
	note := interruptNote(ctx, eng, slot)
	if note == "" {
		return nil
	}
	ok, err := a.confirm(fmt.Sprintf("槽位 %s 中有 %s，%s将中断这些会话（对话记录保留）。是否继续？", slot, note, what), false)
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
		Long:              "列出槽内的 Claude Code 会话：后台会话（可以接回）与前台会话（已打开的终端）。worker 需在运行中。",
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
			kind, state := "前台", "运行中"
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
		fmt.Fprintf(a.out, "接回后台会话：在该目录执行 cc-cluster claude %s，在列表中选择\n", id)
		return nil
	}
	return cmd
}
