package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// 后台会话的状态通知：网页界面或 watch 命令运行期间，定期读取各槽位中 Claude Code 的后台会话，
// 状态由执行中转为等待确认，或会话完成、失败时发通知。只看后台会话：交互式会话就在使用者面前。

// DefaultSessionInterval 是读取后台会话状态的间隔。
const DefaultSessionInterval = 30 * time.Second

// SessionWatch 记着各槽位的后台会话上一次读到的状态，跨轮保留；由网页界面或 watch 命令持有。
type SessionWatch struct {
	mu sync.Mutex
	// last：槽位 → 会话 ID → 状态。没有该槽位表示还没有读到过，下一次读到的只作为基线，不通知。
	last map[string]map[string]string
	// blocked：槽位 → 等待确认的后台会话数（总览的“需要关注”用）。
	blocked map[string]int
}

// NewSessionWatch 返回一个空的 SessionWatch。
func NewSessionWatch() *SessionWatch {
	return &SessionWatch{last: map[string]map[string]string{}, blocked: map[string]int{}}
}

// Blocked 返回槽位中等待确认的后台会话数；w 为 nil（没有读取后台会话）时为 0。
func (w *SessionWatch) Blocked(slot string) int {
	if w == nil {
		return 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.blocked[slot]
}

// sessionChange 是一个需要通知的后台会话。
type sessionChange struct {
	slot string
	s    ClaudeSession
}

// observe 记下槽位这一次读到的会话，返回转为等待确认的与结束（完成或失败）的后台会话。
// 第一次读到该槽位时只记下，不返回：网页界面启动之前已有的状态不通知。
// 之后新出现的会话按“此前在执行中”处理：执行时间短于读取间隔的会话也能通知到。
func (w *SessionWatch) observe(slot string, sessions []ClaudeSession) (blocked, ended []sessionChange) {
	w.mu.Lock()
	defer w.mu.Unlock()
	prev, seen := w.last[slot]
	now := map[string]string{}
	waiting := 0
	for _, s := range sessions {
		if !s.Background() || s.ID == "" {
			continue
		}
		now[s.ID] = s.State
		if s.State == "blocked" {
			waiting++
		}
		if !seen {
			continue
		}
		was, known := prev[s.ID]
		switch s.State {
		case "blocked":
			if !known || was == "working" {
				blocked = append(blocked, sessionChange{slot, s})
			}
		case "done", "failed":
			if !known || was == "working" || was == "blocked" {
				ended = append(ended, sessionChange{slot, s})
			}
		}
	}
	w.last[slot], w.blocked[slot] = now, waiting
	return blocked, ended
}

// forget 丢掉槽位的记录。worker 没有运行或读取失败时调用，再次读到时重新作为基线：
// 停止或重建 worker 时被中断的会话，之后不作为“失败”通知（确认对话框中已列出）。
func (w *SessionWatch) forget(slot string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.last, slot)
	delete(w.blocked, slot)
}

// keep 只保留 ids 中的槽位：删除的槽位不再计入。
func (w *SessionWatch) keep(ids map[string]bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for id := range w.last {
		if !ids[id] {
			delete(w.last, id)
			delete(w.blocked, id)
		}
	}
}

// readSessions 读取槽位中的全部会话（含已结束的后台会话）；测试时替换。
var readSessions = func(ctx context.Context, e *Engine, slot string) ([]ClaudeSession, error) {
	return e.ClaudeSessions(ctx, slot, "", true)
}

// WatchSessions 读取各槽位的后台会话一次，有需要通知的变化时发通知。
// HOME 中没有后台会话记录（~/.claude/jobs 为空）的槽位不进入 worker 读取。
func (e *Engine) WatchSessions(ctx context.Context, w *SessionWatch) error {
	slots, err := e.st.Slots()
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	var blocked, ended []sessionChange
	for _, sl := range slots {
		ids[sl.ID] = true
		if !e.HasClaudeJobs(sl.ID) {
			w.observe(sl.ID, nil)
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		sessions, err := readSessions(rctx, e, sl.ID)
		cancel()
		if err != nil {
			w.forget(sl.ID)
			continue
		}
		b, d := w.observe(sl.ID, sessions)
		blocked, ended = append(blocked, b...), append(ended, d...)
	}
	w.keep(ids)
	e.notifySessions(ctx, blocked, ended)
	return nil
}

// SessionLoop 每隔 interval 读取一次各槽位的后台会话，直到 ctx 结束。
func SessionLoop(ctx context.Context, w *SessionWatch, interval time.Duration, open func(context.Context) (*Engine, error)) {
	if interval <= 0 {
		interval = DefaultSessionInterval
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	var eng *Engine
	for {
		// 一轮出错（包括崩溃）时丢开这个连接，下一轮重新打开。
		if !guard("后台会话的状态读取", func() {
			if eng == nil {
				if e, err := open(ctx); err == nil {
					eng = e
				}
			}
			if eng != nil {
				rctx, cancel := context.WithTimeout(ctx, 2*interval)
				defer cancel()
				if err := eng.WatchSessions(rctx, w); err != nil {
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

// sessionAttachHint 是等待确认的通知中给出的处理方式。
const sessionAttachHint = "可在网页中槽位详情的“运维”页签附加该会话，或执行 cc-cluster claude <槽位> <目录> 后选择附加。"

// notifySessions 把一轮中转为等待确认的与结束的后台会话各合并为一条通知。
// 渠道开启“包含会话名称与目录”时逐个写出，否则只写槽位与数量。没有送达的不补发。
func (e *Engine) notifySessions(ctx context.Context, blocked, ended []sessionChange) {
	if len(blocked) > 0 {
		lines := make([]string, 0, len(blocked))
		for _, c := range blocked {
			lines = append(lines, sessionLine(c))
		}
		e.notifyEvent(ctx, notification{
			event: model.EventSessionBlocked, title: "cc-cluster：后台会话等待确认", session: true,
			plain:  fmt.Sprintf("槽位 %s 中有 %d 个后台会话等待确认。", nameList(changeSlots(blocked)), len(blocked)) + sessionAttachHint,
			detail: "以下后台会话等待确认：\n" + strings.Join(lines, "\n") + "\n" + sessionAttachHint,
		})
	}
	if len(ended) > 0 {
		done, failed := 0, 0
		lines := make([]string, 0, len(ended))
		for _, c := range ended {
			state := "已完成"
			if c.s.State == "failed" {
				state = "失败"
				failed++
			} else {
				done++
			}
			lines = append(lines, sessionLine(c)+"，"+state)
		}
		var counts []string
		if done > 0 {
			counts = append(counts, fmt.Sprintf("完成 %d 个", done))
		}
		if failed > 0 {
			counts = append(counts, fmt.Sprintf("失败 %d 个", failed))
		}
		e.notifyEvent(ctx, notification{
			event: model.EventSessionEnded, title: "cc-cluster：后台会话已结束", session: true,
			plain:  fmt.Sprintf("槽位 %s 中的后台会话已结束：%s。", nameList(changeSlots(ended)), strings.Join(counts, "，")),
			detail: "以下后台会话已结束：\n" + strings.Join(lines, "\n"),
		})
	}
}

// sessionLine 是通知中的一个会话：槽位、会话名称（没有名称时为 ID）与目录。
func sessionLine(c sessionChange) string {
	name := c.s.Name
	if name == "" {
		name = c.s.ID
	}
	if c.s.Cwd == "" {
		return fmt.Sprintf("槽位 %s：%s", c.slot, name)
	}
	return fmt.Sprintf("槽位 %s：%s（%s）", c.slot, name, c.s.Cwd)
}

// changeSlots 返回涉及的槽位，按出现的顺序，不重复。
func changeSlots(cs []sessionChange) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range cs {
		if !seen[c.slot] {
			seen[c.slot] = true
			out = append(out, c.slot)
		}
	}
	return out
}
