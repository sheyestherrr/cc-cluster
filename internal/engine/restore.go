package engine

import (
	"context"
	"errors"
	"time"
)

// 恢复现场：宿主或 Docker 重启之后，网关与 worker 都不会自己运行（没接线的 worker 不该先跑起来），
// 这里把重启前已就绪的槽位重新启动。
//
// “重启前已就绪”按应用记录判断：有记录（最近一次启动通过了出口复测）、之后没有被使用者停止、
// 也没有手动断网。启动走完整的流程（探测链路、核对出口），不因为是恢复而放宽。

// stoppedSince 报告操作记录中 since 之后是否有槽位 id 被成功停止的记录。
//
// v0.0.5 及更早的版本停止槽位时不在应用记录上留标记，只有操作记录里的这一条。升级之后据此认出它们，
// 不把使用者停掉的槽位当作需要恢复的。
//
// 操作记录只读取一次。此后的停止都会在应用记录上留标记，此后的启动会把应用时间推到已读到的停止时间之后，
// 所以读到的内容不会过时。
func (e *Engine) stoppedSince(id string, since time.Time) bool {
	e.stopsOnce.Do(func() { e.stops, _ = e.st.LastOK("slot.stop") })
	return e.stops[id].After(since)
}

// RestoreResult 是恢复一个槽位的结果。
type RestoreResult struct {
	Slot string `json:"slot"`
	// ExitIP 是恢复后的出口；失败时为空。
	ExitIP string `json:"exit_ip,omitempty"`
	// Error 是失败的原因；成功时为空。
	Error string `json:"error,omitempty"`
	// Err 是失败时原本的错误，供命令行输出。
	Err error `json:"-"`
	// MovedFrom 不为空时，失败的原因是出口与上次核对过的（MovedFrom）不同，这次探测到的是 MovedTo。
	MovedFrom string `json:"moved_from,omitempty"`
	MovedTo   string `json:"moved_to,omitempty"`
}

// Restorable 报告一个槽位是否需要恢复：此前已就绪、不是使用者停止的，而现在没有接线。
func (s SlotStatus) Restorable() bool {
	if !s.wasReady {
		return false
	}
	switch s.State {
	case StateAbsent, StateStopped, StateOffline:
		return true
	}
	return false // 已就绪、配置待应用（仍接着线，由使用者决定何时应用）、手动断网
}

// Restorable 列出需要恢复的槽位。
func (e *Engine) Restorable(ctx context.Context) ([]string, error) {
	all, err := e.SlotStatuses(ctx)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, s := range all {
		if s.Restorable() {
			out = append(out, s.Slot.ID)
		}
	}
	return out, nil
}

// RestoreSlots 逐个启动需要恢复的槽位，返回各自的结果；一个失败不影响其余的。
func (e *Engine) RestoreSlots(ctx context.Context) ([]RestoreResult, error) {
	ids, err := e.Restorable(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]RestoreResult, 0, len(ids))
	for _, id := range ids {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		r := RestoreResult{Slot: id}
		// 配置未改动而出口变了，不接线：与持续检测发现出口变更时断网的规则一致，由使用者确认。
		if res, err := e.SlotUp(ctx, id, UpOptions{KeepExit: true}); err != nil {
			r.Err, r.Error = err, WebErrorText(err)
			var moved *exitMovedError
			if errors.As(err, &moved) {
				r.MovedFrom, r.MovedTo = moved.from, moved.to
			}
			e.logf("槽位 %s 恢复失败：%v", id, err)
		} else {
			r.ExitIP = res.ExitIP
			e.logf("槽位 %s 已恢复：出口 %s", id, res.ExitSummary())
		}
		out = append(out, r)
	}
	return out, nil
}
