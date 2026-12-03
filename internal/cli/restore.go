package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
)

// upCmd 恢复现场：重新启动宿主或 Docker 重启之前已就绪的槽位。
func (a *app) upCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "up",
		Short: "重新启动此前已就绪、现未接线的槽位（宿主或 Docker 重启后使用）",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			eng, _, err := a.open(ctx, true)
			if err != nil {
				return err
			}
			res, err := eng.RestoreSlots(ctx)
			if err != nil {
				return err
			}
			if len(res) == 0 {
				fmt.Fprintln(a.out, "没有需要恢复的槽位。手动停止或手动断网的槽位不在恢复范围内。")
				return nil
			}
			failed := 0
			for _, r := range res {
				if r.Err != nil {
					failed++
					fmt.Fprintf(a.out, "槽位 %s 恢复失败：%v\n", r.Slot, r.Err)
					continue
				}
				fmt.Fprintf(a.out, "槽位 %s 已恢复：出口 %s\n", r.Slot, r.ExitIP)
			}
			if failed > 0 {
				return fmt.Errorf("%d 个槽位恢复失败；排查后可再次执行 cc-cluster up", failed)
			}
			return nil
		},
	}
}

// 开机后自动恢复时的重试：Docker 与网络可能比本程序晚就绪。
const (
	restoreRounds = 10
	restoreWait   = 30 * time.Second
)

// restoreLoop 在网页界面启动后恢复现场（web --restore）。失败的隔一段时间再试，
// 全部恢复、没有可恢复的槽位或试满次数后结束。restoreWait 之内 ctx 结束则提前返回。
//
// 出口与上次核对过的不同而未接线的槽位，第一次发现时立即以“出口变更”通知，每个槽位只发一次；
// 之后照常重试（原来的出口回来了就恢复），最后的“未能恢复”通知不再列出它们。
func (a *app) restoreLoop(ctx context.Context, wait time.Duration) {
	var failed []string
	movedSent := map[string]bool{}
	for round := 1; round <= restoreRounds; round++ {
		var err error
		var moved []engine.RestoreResult
		failed, moved, err = a.restoreOnce(ctx)
		var fresh []engine.RestoreResult
		for _, r := range moved {
			if !movedSent[r.Slot] {
				movedSent[r.Slot] = true
				fresh = append(fresh, r)
			}
		}
		a.notifyExitMoved(ctx, fresh)
		if err == nil && len(failed) == 0 {
			return
		}
		if err != nil {
			fmt.Fprintf(a.out, "恢复槽位：%v（第 %d 次，共 %d 次）\n", err, round, restoreRounds)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
	fmt.Fprintln(a.out, "恢复槽位：仍有槽位未恢复，已停止重试；排查后请执行 cc-cluster up")
	var rest []string
	for _, id := range failed {
		if !movedSent[id] {
			rest = append(rest, id)
		}
	}
	if len(failed) > 0 && len(rest) == 0 {
		return // 未恢复的都已作为出口变更通知过
	}
	a.notifyRestoreFailed(ctx, rest)
}

// notifyRestoreFailed 把“仍有槽位未恢复”发到通知渠道：开机自动恢复时没有人在看输出。
func (a *app) notifyRestoreFailed(ctx context.Context, failed []string) {
	defer func() { _ = recover() }()
	if eng, _, err := a.open(ctx, false); err == nil {
		eng.NotifyRestoreFailed(ctx, failed)
	}
}

// notifyExitMoved 把“恢复时出口与上次不同，未接线”发到通知渠道。
func (a *app) notifyExitMoved(ctx context.Context, moved []engine.RestoreResult) {
	if len(moved) == 0 {
		return
	}
	defer func() { _ = recover() }()
	if eng, _, err := a.open(ctx, false); err == nil {
		eng.NotifyExitMoved(ctx, moved)
	}
}

// restoreOnce 恢复一遍，返回仍未恢复的槽位，以及其中因出口与上次不同而未接线的。
func (a *app) restoreOnce(ctx context.Context) (failed []string, moved []engine.RestoreResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("内部错误：%v", r)
		}
	}()
	rctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	eng, _, err := a.open(rctx, true)
	if err != nil {
		return nil, nil, err
	}
	res, err := eng.RestoreSlots(rctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		return nil, nil, err
	}
	for _, r := range res {
		if r.Err != nil {
			failed = append(failed, r.Slot)
			if r.MovedFrom != "" {
				moved = append(moved, r)
			}
		}
	}
	return failed, moved, nil
}

// printExitMoved 在出口与上次核对过的不同、而槽位的配置未改动时输出提醒。
func printExitMoved(w io.Writer, id string, res engine.UpResult) {
	if res.PrevExit == "" {
		return
	}
	fmt.Fprintf(w, "提醒：槽位 %s 的出口由 %s 变为 %s，槽位的配置未改动；如非预期，请执行 slot hold %s 断网后排查\n", id, res.PrevExit, res.ExitIP, id)
}
