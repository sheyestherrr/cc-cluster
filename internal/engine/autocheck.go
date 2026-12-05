package engine

// 自动自检：槽位接线后，在后台对它运行一次槽内自检，不阻塞启动。
//
// 重新接线时自检结果随之清除（见 SlotUp），因此“已接线、未断网、没有自检结果”的槽位就是
// 接线后还没有自检过的。自动自检随持续检测进行（cc-cluster web 运行期间，或 cc-cluster watch），
// 命令行启动的槽位也由它补上。

import (
	"context"
	"fmt"
	"time"
)

// DefaultCheckInterval 是自动自检查看各槽位的间隔：接线后最晚约这么久开始自检。
const DefaultCheckInterval = 15 * time.Second

// autoCheckTimeout 是单个槽位的自动自检最长的用时；手动自检通常 5～15 秒。
const autoCheckTimeout = 2 * time.Minute

// AutoCheck 报告槽位接线后是否自动运行槽内自检。每次从数据目录读取：网页运行期间可以改这个设置。
func (e *Engine) AutoCheck() bool {
	c, err := e.st.Cluster()
	return err != nil || !c.NoAutoCheck
}

// SetAutoCheck 打开或关掉接线后的自动自检。
func (e *Engine) SetAutoCheck(on bool) (err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	defer func() { e.record("cluster.auto-check", "", err, fmt.Sprintf("auto=%t", on)) }()
	c, err := e.st.Cluster()
	if err != nil {
		return err
	}
	c.NoAutoCheck = !on
	return e.st.SaveCluster(c)
}

// dueCheck 是一个等待自动自检的槽位，以及它的这次接线。
type dueCheck struct {
	id        string
	appliedAt time.Time
}

// dueChecks 只读数据目录，列出接线后还没有自检过的槽位：已接线、没有停止、没有手动断网、没有自检结果，
// 且这次接线没有尝试过（tried 记着各槽位尝试过的那次接线，自检出错时不反复重试）。
func (e *Engine) dueChecks(tried map[string]time.Time) ([]dueCheck, error) {
	slots, err := e.st.Slots()
	if err != nil {
		return nil, err
	}
	var out []dueCheck
	for _, sl := range slots {
		a, ok, err := e.st.Applied(sl.ID)
		if err != nil || !ok || a.Stopped || a.AppliedAt.IsZero() || tried[sl.ID].Equal(a.AppliedAt) {
			continue
		}
		if _, held, err := e.st.Hold(sl.ID); err != nil || held {
			continue
		}
		if _, checked, err := e.st.Check(sl.ID); err != nil || checked {
			continue
		}
		out = append(out, dueCheck{sl.ID, a.AppliedAt})
	}
	return out, nil
}

// CheckDue 对接线后还没有自检过、当前已就绪的槽位依次运行一次槽内自检。设置关闭时不运行。
// 槽位尚未就绪（例如正在启动）时跳过，下一轮再看；运行过的不论结果都记入 tried。
func (e *Engine) CheckDue(ctx context.Context, tried map[string]time.Time) error {
	if !e.AutoCheck() {
		return nil
	}
	due, err := e.dueChecks(tried)
	if err != nil {
		return err
	}
	for _, d := range due {
		if ctx.Err() != nil {
			return nil
		}
		st, err := e.SlotStatus(ctx, d.id)
		if err != nil || st.State != StateReady {
			continue
		}
		tried[d.id] = d.appliedAt
		cctx, cancel := context.WithTimeout(ctx, autoCheckTimeout)
		_, _ = e.slotCheck(cctx, d.id, true)
		cancel()
	}
	return nil
}

// CheckLoop 每隔 interval 运行一次 CheckDue，直到 ctx 结束。
func CheckLoop(ctx context.Context, interval time.Duration, open func(context.Context) (*Engine, error)) {
	if interval <= 0 {
		interval = DefaultCheckInterval
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	tried := map[string]time.Time{}
	var eng *Engine
	for {
		// 一轮出错（包括崩溃）时丢开这个连接，下一轮重新打开。
		if !guard("自动自检", func() {
			if eng == nil {
				if e, err := open(ctx); err == nil {
					eng = e
				}
			}
			if eng != nil {
				if err := eng.CheckDue(ctx, tried); err != nil {
					eng = nil
				}
			}
		}) {
			eng = nil
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
