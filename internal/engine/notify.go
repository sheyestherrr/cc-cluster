package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/notify"
)

// 通知：出问题时把一条消息发到使用者配置的渠道。请求由本机直接发出，不经过任何槽位的出口。
//
// 渠道的地址与密钥是凭据：操作记录里只记渠道的名称、类型与事件，发送失败的原因由 notify 包去掉了凭据。

// sendNotification 可在测试中替换。
var sendNotification = notify.Send

// NotifyConfig 返回通知的设置（含凭据，调用方不得原样输出）。
func (e *Engine) NotifyConfig() (model.Notify, error) { return e.st.Notify() }

// AddNotifier 新增一个通知渠道。
func (e *Engine) AddNotifier(n model.Notifier) (err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	defer func() { e.record("notify.add", n.ID, err, n.Kind) }()
	if err := n.Validate(); err != nil {
		return err
	}
	cfg, err := e.st.Notify()
	if err != nil {
		return err
	}
	if _, ok := cfg.Target(n.ID); ok {
		return fmt.Errorf("通知渠道 %s 已存在", n.ID)
	}
	if len(cfg.Targets) >= model.MaxNotifiers {
		return fmt.Errorf("通知渠道不能超过 %d 个", model.MaxNotifiers)
	}
	cfg.Targets = append(cfg.Targets, n)
	return e.st.SaveNotify(cfg)
}

// UpdateNotifier 修改一个已有的通知渠道。类型不变时，地址与密钥留空表示保持原值
// （它们保存后不再显示，修改其他项时不必重新填写）。
//
// 已保存的密钥只用于保存它时的地址：更换地址而不重新给出密钥时拒绝。
// 否则把地址改到别处再发送测试消息，就能取走已保存的密钥。
func (e *Engine) UpdateNotifier(n model.Notifier) (err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	defer func() { e.record("notify.set", n.ID, err, n.Kind) }()
	cfg, err := e.st.Notify()
	if err != nil {
		return err
	}
	for i, old := range cfg.Targets {
		if old.ID != n.ID {
			continue
		}
		if old.Kind == n.Kind {
			if n.URL != "" && n.URL != old.URL && n.Secret == "" && old.Secret != "" {
				return fmt.Errorf("通知渠道 %s：更换地址时须重新填写密钥，已保存的密钥只用于原地址", n.ID)
			}
			if n.URL == "" {
				n.URL = old.URL
			}
			if n.Secret == "" {
				n.Secret = old.Secret
			}
		}
		if err := n.Validate(); err != nil {
			return err
		}
		cfg.Targets[i] = n
		return e.st.SaveNotify(cfg)
	}
	return fmt.Errorf("通知渠道 %s 不存在", n.ID)
}

// RemoveNotifier 删除一个通知渠道。
func (e *Engine) RemoveNotifier(id string) (err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	defer func() { e.record("notify.rm", id, err, "") }()
	cfg, err := e.st.Notify()
	if err != nil {
		return err
	}
	for i, t := range cfg.Targets {
		if t.ID == id {
			cfg.Targets = append(cfg.Targets[:i], cfg.Targets[i+1:]...)
			return e.st.SaveNotify(cfg)
		}
	}
	return fmt.Errorf("通知渠道 %s 不存在", id)
}

// SetNotifyRounds 设置连续几轮检测无法连接后发出通知。
func (e *Engine) SetNotifyRounds(rounds int) (err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	defer func() { e.record("notify.rounds", "", err, fmt.Sprint(rounds)) }()
	if rounds < 1 || rounds > model.MaxUnreachableRounds {
		return fmt.Errorf("轮数 %d 无效：须为 1 至 %d 的整数", rounds, model.MaxUnreachableRounds)
	}
	cfg, err := e.st.Notify()
	if err != nil {
		return err
	}
	cfg.UnreachableRounds = rounds
	return e.st.SaveNotify(cfg)
}

// TestNotifier 向一个渠道发送测试消息。
func (e *Engine) TestNotifier(ctx context.Context, id string) (err error) {
	defer func() { e.record("notify.test", id, err, "") }()
	cfg, err := e.st.Notify()
	if err != nil {
		return err
	}
	t, ok := cfg.Target(id)
	if !ok {
		return fmt.Errorf("通知渠道 %s 不存在", id)
	}
	return sendNotification(ctx, t, notify.Message{
		Event: "test", Title: "cc-cluster：测试消息", Time: time.Now(),
		Text: fmt.Sprintf("通知渠道 %s 配置正确。", id) + hostSuffix(),
	})
}

// notification 是一条待发的通知。plain 不含出口 IP；detail 含出口 IP，发给开启了“包含出口 IP”的渠道，
// 为空时各渠道都用 plain。
type notification struct {
	event, title, plain, detail string
	// session 为真时 detail 中是后台会话的名称与目录，按渠道的 WithSession 决定是否使用；否则 detail 中是出口 IP，按 WithIP。
	session bool
}

// textFor 是发给渠道 t 的正文。
func (nt notification) textFor(t model.Notifier) string {
	if nt.detail != "" && (nt.session && t.WithSession || !nt.session && t.WithIP) {
		return nt.detail
	}
	return nt.plain
}

// dispatch 把通知发给要这个事件的各个渠道，返回是否至少送达一个；没有渠道要它时返回 false。
// 发送不随 ctx 取消：检测这一轮的时限将到时，已经发现的问题仍应通知出去。
func (e *Engine) dispatch(ctx context.Context, cfg model.Notify, nt notification) bool {
	var targets []model.Notifier
	for _, t := range cfg.Targets {
		if t.Wants(nt.event) {
			targets = append(targets, t)
		}
	}
	errs := make([]error, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		text := nt.textFor(t)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					errs[i] = fmt.Errorf("内部错误：%v", r)
				}
			}()
			errs[i] = sendNotification(context.WithoutCancel(ctx), t, notify.Message{
				Event: nt.event, Title: nt.title, Text: text + hostSuffix(), Time: time.Now(),
			})
		}()
	}
	wg.Wait()
	label, _ := model.LabelOf(model.NotifyEvents, nt.event)
	delivered := false
	for i, t := range targets {
		e.record("notify.send", t.ID, errs[i], label)
		if errs[i] == nil {
			delivered = true
		} else {
			e.logf("提醒：通知渠道 %s 发送失败：%v", t.ID, errs[i])
		}
	}
	return delivered
}

// notifyEvent 读取设置并发出一条通知，返回是否至少送达一个渠道。
func (e *Engine) notifyEvent(ctx context.Context, nt notification) bool {
	cfg, err := e.st.Notify()
	if err != nil || len(cfg.Targets) == 0 {
		return false
	}
	return e.dispatch(ctx, cfg, nt)
}

// hostSuffix 是附在通知正文后面的宿主名称：同一个渠道接收多台机器的通知时用来区分。
func hostSuffix() string {
	name, err := os.Hostname()
	if err != nil || name == "" {
		return ""
	}
	return "（宿主：" + name + "）"
}

// nameList 把名称接成一句话里的列表；过多时只列前几个。
func nameList(ids []string) string {
	const max = 8
	if len(ids) <= max {
		return strings.Join(ids, "、")
	}
	return fmt.Sprintf("%s 等 %d 个", strings.Join(ids[:max], "、"), len(ids))
}

// watchEvent 是持续检测中一个槽位需要通知的事。
type watchEvent struct {
	slot, event string
	// from、to 是出口变更前后的地址；holdFailed 表示自动断网没有成功。
	from, to   string
	holdFailed bool
}

// notifyWatch 把一轮检测中需要通知的事按事件合并发出：同一轮里多个槽位出同样的问题时只发一条。
// 出口变更与无法连接的通知送达后在检测结果上做标记，没有送达的下一轮再发。
func (e *Engine) notifyWatch(ctx context.Context, cfg model.Notify, events []watchEvent) {
	if len(events) == 0 || len(cfg.Targets) == 0 {
		return
	}
	pick := func(event string) (ids []string, evs []watchEvent) {
		for _, ev := range events {
			if ev.event == event {
				ids, evs = append(ids, ev.slot), append(evs, ev)
			}
		}
		return ids, evs
	}

	if ids, evs := pick(model.EventExitChanged); len(ids) > 0 {
		var held, unheld []string
		var lines []string
		for _, ev := range evs {
			state := "已自动断网"
			if ev.holdFailed {
				state = "自动断网失败"
				unheld = append(unheld, ev.slot)
			} else {
				held = append(held, ev.slot)
			}
			lines = append(lines, fmt.Sprintf("槽位 %s：出口由 %s 变更为 %s，%s。", ev.slot, ev.from, ev.to, state))
		}
		var plain []string
		if len(held) > 0 {
			plain = append(plain, fmt.Sprintf("槽位 %s 的出口已变更，已自动断网。", nameList(held)))
		}
		if len(unheld) > 0 {
			plain = append(plain, fmt.Sprintf("槽位 %s 的出口已变更，自动断网失败，请立即执行 cc-cluster slot hold <槽位>。", nameList(unheld)))
		}
		const next = "确认出口后执行 cc-cluster slot release <槽位>，再执行 cc-cluster slot up <槽位>。"
		nt := notification{
			event: model.EventExitChanged, title: "cc-cluster：槽位的出口已变更",
			plain: strings.Join(plain, "") + next, detail: strings.Join(lines, "\n") + "\n" + next,
		}
		if e.dispatch(ctx, cfg, nt) {
			e.markNotified(ids, WatchChanged)
		}
	}
	if ids, _ := pick(model.EventUnreachable); len(ids) > 0 {
		nt := notification{
			event: model.EventUnreachable, title: "cc-cluster：槽位无法连接",
			plain: fmt.Sprintf("槽位 %s 已连续 %d 轮检测无法连接，当前无网络；出口恢复后自动恢复。", nameList(ids), cfg.Rounds()),
		}
		if e.dispatch(ctx, cfg, nt) {
			e.markNotified(ids, WatchUnreachable)
		}
	}
	if ids, _ := pick(model.EventRecovered); len(ids) > 0 {
		e.dispatch(ctx, cfg, notification{
			event: model.EventRecovered, title: "cc-cluster：槽位已恢复连接",
			plain: fmt.Sprintf("槽位 %s 已恢复连接，出口未变。", nameList(ids)),
		})
	}
}

// markNotified 在检测结果上标记“已通知”；状态已经变了的不标。
func (e *Engine) markNotified(ids []string, status string) {
	for _, id := range ids {
		if w, ok, err := e.st.Watch(id); err == nil && ok && w.Status == status && !w.Notified {
			w.Notified = true
			_ = e.st.SaveWatch(id, w)
		}
	}
}

// NotifyRestoreFailed 通知：宿主重启后的自动恢复结束时，仍有槽位没有恢复接线。
// slots 为空表示恢复没能进行（例如 Docker 一直没有就绪），不知道是哪些槽位。
func (e *Engine) NotifyRestoreFailed(ctx context.Context, slots []string) {
	plain := "宿主重启后未能恢复槽位：Docker 未就绪，或数据目录不可用。排查后执行 cc-cluster up。"
	if len(slots) > 0 {
		plain = fmt.Sprintf("宿主重启后，槽位 %s 未能恢复接线，当前无网络。执行 cc-cluster status 查看状态，排查后执行 cc-cluster up。", nameList(slots))
	}
	e.notifyEvent(ctx, notification{event: model.EventRestoreFailed, title: "cc-cluster：槽位未能恢复", plain: plain})
}

// notifySubFailed 通知：订阅的自动刷新失败。
func (e *Engine) notifySubFailed(ctx context.Context, subs []string) {
	if len(subs) == 0 {
		return
	}
	e.notifyEvent(ctx, notification{
		event: model.EventSubFailed, title: "cc-cluster：订阅刷新失败",
		plain: fmt.Sprintf("订阅 %s 自动刷新失败，节点列表保持上次成功时的内容。原因见网页的“订阅管理”页，或执行 cc-cluster sub list。", nameList(subs)),
	})
}

// NotifyUpdate 通知有新版本；同一个版本只通知一次，没有送达时下次检查后再发。
func (e *Engine) NotifyUpdate(ctx context.Context, current, latest string) error {
	if latest == "" {
		return errors.New("未指定版本号")
	}
	cfg, err := e.st.Notify()
	if err != nil || len(cfg.Targets) == 0 || cfg.NotifiedVersion == latest {
		return err
	}
	delivered := e.dispatch(ctx, cfg, notification{
		event: model.EventUpdate, title: "cc-cluster：有新版本",
		plain: fmt.Sprintf("新版本 %s 已发布，当前版本 %s。执行 cc-cluster update 更新。", latest, current),
	})
	if !delivered {
		return nil
	}
	unlock, err := e.st.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	if cfg, err = e.st.Notify(); err != nil {
		return err
	}
	cfg.NotifiedVersion = latest
	return e.st.SaveNotify(cfg)
}

// NotifyExitMoved 通知：宿主重启后恢复槽位时，出口与上次核对过的不同，未接线。
// 与持续检测发现出口变更时相同，用“出口变更”事件。
func (e *Engine) NotifyExitMoved(ctx context.Context, moved []RestoreResult) {
	if len(moved) == 0 {
		return
	}
	ids := make([]string, 0, len(moved))
	lines := make([]string, 0, len(moved))
	for _, r := range moved {
		ids = append(ids, r.Slot)
		lines = append(lines, fmt.Sprintf("槽位 %s：出口由 %s 变更为 %s，未接线。", r.Slot, r.MovedFrom, r.MovedTo))
	}
	const next = "确认使用新的出口后执行 cc-cluster slot up <槽位>，或在网页中启动该槽位。"
	e.notifyEvent(ctx, notification{
		event: model.EventExitChanged, title: "cc-cluster：槽位的出口已变更",
		plain:  fmt.Sprintf("宿主重启后恢复槽位 %s 时，出口与上次不同，未接线，当前无网络。", nameList(ids)) + next,
		detail: "宿主重启后恢复槽位时，出口与上次不同：\n" + strings.Join(lines, "\n") + "\n" + next,
	})
}
