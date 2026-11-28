package engine

import (
	"context"
)

// 恢复现场：宿主或 Docker 重启之后，网关与 worker 都不会自己运行（没接线的 worker 不该先跑起来），
// 这里把重启前已就绪的槽位重新启动。
//
// “重启前已就绪”按应用记录判断：有记录（最近一次启动通过了出口复测）、之后没有被使用者停止、
// 也没有手动断网。启动走完整的流程（探测链路、核对出口），不因为是恢复而放宽。

// RestoreResult 是恢复一个槽位的结果。
type RestoreResult struct {
	Slot string `json:"slot"`
	// ExitIP 是恢复后的出口；失败时为空。
	ExitIP string `json:"exit_ip,omitempty"`
	// Error 是失败的原因；成功时为空。
	Error string `json:"error,omitempty"`
	// Err 是失败时原本的错误，供命令行输出。
	Err error `json:"-"`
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
		if res, err := e.SlotUp(ctx, id, UpOptions{}); err != nil {
			r.Err, r.Error = err, WebErrorText(err)
			e.logf("槽位 %s 恢复失败：%v", id, err)
		} else {
			r.ExitIP = res.ExitIP
			e.logf("槽位 %s 已恢复：出口 %s", id, res.ExitSummary())
		}
		out = append(out, r)
	}
	return out, nil
}
