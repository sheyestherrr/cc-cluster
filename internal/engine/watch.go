package engine

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// 持续检测：隔一段时间经各槽的链路看一眼连通性和出口。
//
// 两条规则：
//   - 出口变了（与接线时核对过的不是同一个地址）：立即给该槽断网并保持（hold），等人确认。
//     出口是落地或订阅中的节点（被固定给该槽位），两种情况下出口都不该变。
//   - 连不上：只记下来。此时槽位本来就没网（流量只能从它的出口走，没有别的路），
//     出口恢复且地址没变时自己就恢复了，不需要人处理。
//
// 检测只在已就绪的槽位上做，不启动任何东西；网关没在运行、槽位没接线的直接跳过。

// 检测结果的几种状态。
const (
	WatchOK          = "ok"          // 连得通，出口与接线时一致
	WatchUnreachable = "unreachable" // 经链路访问不了探测地址
	WatchChanged     = "changed"     // 出口变了，已断网保持
)

// DefaultWatchInterval 是持续检测的默认间隔。
const DefaultWatchInterval = 5 * time.Minute

// watchHoldPrefix 是持续检测自动断网时写下的原因的开头，用来与使用者手动断网区分。
const watchHoldPrefix = "持续检测："

// WatchOnce 检测一遍所有已就绪的槽位，返回各自的结果（没有检测的槽位不在其中）。
// 需要通知的事（出口变更、连续多轮无法连接、恢复）在这一轮结束时合并发出。
func (e *Engine) WatchOnce(ctx context.Context) ([]model.Watch, error) {
	slots, err := e.st.Slots()
	if err != nil {
		return nil, err
	}
	cfg, _ := e.st.Notify()
	var out []model.Watch
	var events []watchEvent
	defer func() { e.notifyWatch(ctx, cfg, events) }()
	for _, sl := range slots {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		w, checked, ev, err := e.watchSlot(ctx, sl, cfg.Rounds())
		if err != nil {
			e.logf("提醒：检测槽位 %s 时出错：%v", sl.ID, err)
			continue
		}
		if ev != nil {
			events = append(events, *ev)
		}
		if checked {
			out = append(out, w)
		}
	}
	return out, nil
}

// watchSlot 检测一个槽位。rounds 是连续几轮无法连接后通知；ev 不为 nil 时是这个槽位需要通知的事。
func (e *Engine) watchSlot(ctx context.Context, sl model.Slot, rounds int) (w model.Watch, checked bool, ev *watchEvent, err error) {
	st, err := e.slotStatus(ctx, sl)
	if err != nil {
		return w, false, nil, err
	}
	if st.State != StateReady || st.ExitIP == "" {
		// 出口变更后已被自动断网的槽位不再检测；它的通知还没有送达时，这一轮再发。
		if st.State == StateHold {
			prev, had, _ := e.st.Watch(sl.ID)
			if h, held, _ := e.st.Hold(sl.ID); had && held && prev.Status == WatchChanged && !prev.Notified && strings.HasPrefix(h.Reason, watchHoldPrefix) {
				ev = &watchEvent{slot: sl.ID, event: model.EventExitChanged, from: prev.Expect, to: prev.ExitIP}
			}
		}
		return w, false, ev, nil
	}
	p, err := e.plan(ctx, sl.Gateway)
	if err != nil {
		return w, false, nil, err
	}
	rt, err := e.gatewayRuntime(ctx, p.gw)
	if err != nil {
		return w, false, nil, err
	}
	// 只要出口 IP：从清单的末尾问起，那里是纯文本、不容易被限流的保底地址；最多问两个，
	// 连不上的槽位不至于把一轮检测拖得很久。
	urls := make([]string, 0, 2)
	for i := len(p.gw.EchoURLs) - 1; i >= 0 && len(urls) < 2; i-- {
		urls = append(urls, p.gw.EchoURLs[i])
	}
	probe := func() (string, error) {
		exit, err := e.probeChain(ctx, rt, p.links[sl.ID], urls, false)
		return exit.IP, err
	}

	w = model.Watch{Slot: sl.ID, At: time.Now().UTC().Truncate(time.Second), Expect: st.ExitIP}
	ip, perr := probe()
	if perr != nil { // 偶尔一次超时不算数，隔一会儿再试一次
		select {
		case <-ctx.Done():
			return w, false, nil, ctx.Err()
		case <-time.After(3 * time.Second):
		}
		ip, perr = probe()
	}
	holdFailed := false
	switch {
	case perr != nil:
		w.Status, w.Detail = WatchUnreachable, "经链路无法访问探测地址；槽位当前无网络，出口恢复后自动恢复"
	case ip == st.ExitIP:
		w.Status, w.ExitIP = WatchOK, ip
	default:
		// 换一次再确认：有的探测地址偶尔会答错。两次都不是原来的地址才算变了。
		if again, aerr := probe(); aerr == nil && again == st.ExitIP {
			w.Status, w.ExitIP = WatchOK, again
			break
		}
		w.Status, w.ExitIP = WatchChanged, ip
		w.Detail = fmt.Sprintf("出口由 %s 变更为 %s", st.ExitIP, ip)
		if herr := e.holdIfUnchanged(ctx, sl.ID, st.ExitIP, watchHoldPrefix+w.Detail+"，已自动断网；确认后请执行 slot release，再执行 slot up"); herr != nil {
			w.Detail += "；自动断网失败：" + herr.Error()
			holdFailed = true
		}
	}

	prev, had, _ := e.st.Watch(sl.ID)
	if had && prev.Status == w.Status {
		w.Since, w.Rounds, w.Notified = prev.Since, prev.Rounds+1, prev.Notified
	} else {
		w.Since, w.Rounds = w.At, 1
		switch w.Status { // 状态变化时才出声
		case WatchUnreachable:
			e.logf("槽位 %s：%s", sl.ID, w.Detail)
		case WatchChanged:
			e.logf("槽位 %s：%s，已自动断网", sl.ID, w.Detail)
		case WatchOK:
			if had {
				e.logf("槽位 %s：已恢复，出口 %s", sl.ID, w.ExitIP)
			}
		}
	}
	// 需要通知的事。出口变更与无法连接的通知送达后才标记，没有送达的下一轮再发；
	// 恢复的通知只在此前发过“无法连接”时才发。
	switch {
	case w.Status == WatchChanged && !w.Notified:
		ev = &watchEvent{slot: sl.ID, event: model.EventExitChanged, from: st.ExitIP, to: ip, holdFailed: holdFailed}
	case w.Status == WatchUnreachable && !w.Notified && w.Rounds >= rounds:
		ev = &watchEvent{slot: sl.ID, event: model.EventUnreachable}
	case w.Status == WatchOK && had && prev.Status == WatchUnreachable && prev.Notified:
		ev = &watchEvent{slot: sl.ID, event: model.EventRecovered}
	}
	// 每一轮的结果另记一笔历史，界面上画成时间线。
	e.recordMetric(model.Metric{T: w.At, Kind: model.MetricWatch, Slot: sl.ID, Status: w.Status, ExitIP: w.ExitIP})
	if err := e.st.SaveWatch(sl.ID, w); err != nil {
		return w, true, ev, err
	}
	return w, true, ev, nil
}

// holdIfUnchanged 在取到锁之后再核对一遍：槽位还是刚才检测时的那次接线（期间没有人重新 slot up
// 或已经 hold），才断网保持。
func (e *Engine) holdIfUnchanged(ctx context.Context, id, expect, reason string) (err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	slot, err := e.st.Slot(id)
	if err != nil {
		return err
	}
	if _, held, _ := e.st.Hold(id); held {
		return nil
	}
	if a, ok, _ := e.st.Applied(id); !ok || a.ExitIP != expect {
		return nil
	}
	defer func() { e.record("slot.hold", id, err, reason) }()
	// 与 SlotHold 相同：先落标记再撤线。
	if err := e.st.SetHold(id, model.Hold{Reason: reason, At: time.Now().UTC()}); err != nil {
		return err
	}
	return e.disconnect(ctx, slot, false)
}

// Watch 每隔 interval 检测一遍，直到 ctx 结束；每一轮之后顺带刷新到了时间的远程订阅，并定期测试订阅节点（每轮至多一个订阅）。
// open 每一轮新开一个 Engine（数据目录与 Docker 连接），
// 用完由调用方回收；这样长时间运行时不握着旧的状态。第一轮在启动后稍等片刻就做。
func Watch(ctx context.Context, interval time.Duration, open func(context.Context) (*Engine, error)) {
	if interval <= 0 {
		interval = DefaultWatchInterval
	}
	wait := 20 * time.Second
	if wait > interval {
		wait = interval
	}
	// 定期测试各订阅上次尝试的时间，见 TestDueSub。
	tried := map[string]time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = interval
		var eng *Engine
		guard("持续检测", func() {
			var err error
			if eng, err = open(ctx); err != nil {
				eng = nil
				return
			}
			rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			_, _ = eng.WatchOnce(rctx)
		})
		if eng == nil {
			continue
		}
		// 顺带刷新到了时间的远程订阅：管理器没有别的常驻进程可以做这件事。
		// 与检测分开保护：其中一个出错不影响另一个。
		guard("订阅的定时刷新", func() {
			rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			eng.RefreshDueSubs(rctx)
		})
		guard("订阅节点的定期测试", func() {
			rctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			_, _ = eng.TestDueSub(rctx, tried)
		})
	}
}

// guardOut 是 guard 写入崩溃信息的地方；后台运行的网页界面把它收进 web.log。
var guardOut io.Writer = os.Stderr

// guard 运行 fn。fn 崩溃时记下原因和调用栈后返回，不让它结束整个进程：
// 后台循环（持续检测、流量采样）与网页服务在同一个进程里，一轮出错不应让之后的检测都停掉。
func guard(what string, fn func()) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(guardOut, "%s出错，已跳过本轮：%v\n%s\n", what, r, debug.Stack())
		}
	}()
	fn()
	return true
}
