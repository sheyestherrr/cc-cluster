package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

func bg(id, state string) ClaudeSession {
	return ClaudeSession{ID: id, Name: "任务 " + id, Kind: "background", State: state, Cwd: "/data/projects/shop"}
}

// 第一次读到的只作为基线；之后只在由执行中转为等待确认、或结束时返回。
func TestSessionWatchObserve(t *testing.T) {
	w := NewSessionWatch()
	if b, d := w.observe("a", []ClaudeSession{bg("1", "working"), bg("2", "blocked"), bg("3", "done")}); len(b)+len(d) != 0 {
		t.Fatalf("基线不应通知: %v %v", b, d)
	}
	if w.Blocked("a") != 1 {
		t.Fatalf("等待确认的数量不对: %d", w.Blocked("a"))
	}
	b, d := w.observe("a", []ClaudeSession{
		bg("1", "blocked"), // 执行中 → 等待确认
		bg("2", "blocked"), // 一直在等：不重复通知
		bg("3", "done"),    // 早已结束
		bg("4", "failed"),  // 新出现且已失败：执行时间短于读取间隔
		bg("5", "working"),
		{ID: "6", Kind: "interactive", State: "blocked"}, // 交互式会话不计
	})
	if len(b) != 1 || b[0].s.ID != "1" || len(d) != 1 || d[0].s.ID != "4" {
		t.Fatalf("应返回 1 转为等待确认、4 结束: %v %v", b, d)
	}
	if w.Blocked("a") != 2 {
		t.Fatalf("等待确认的数量不对: %d", w.Blocked("a"))
	}
	b, d = w.observe("a", []ClaudeSession{bg("1", "done"), bg("2", "working"), bg("3", "done"), bg("4", "failed"), bg("5", "stopped")})
	if len(b) != 0 || len(d) != 1 || d[0].s.ID != "1" {
		t.Fatalf("等待确认后完成应通知，手动停止的不通知: %v %v", b, d)
	}
	// worker 停止后丢掉记录：再次读到时重新作为基线，被中断的会话不通知。
	w.forget("a")
	if b, d := w.observe("a", []ClaudeSession{bg("2", "failed")}); len(b)+len(d) != 0 {
		t.Fatalf("重新作为基线时不应通知: %v %v", b, d)
	}
	w.keep(map[string]bool{})
	if w.Blocked("a") != 0 || len(w.last) != 0 {
		t.Fatal("删除的槽位应不再计入")
	}
	var none *SessionWatch
	if none.Blocked("a") != 0 {
		t.Fatal("nil 时应为 0")
	}
}

func TestWatchSessionsNotifies(t *testing.T) {
	eng, st := newTestEngine(t, nil, nil)
	got := stubNotify(t, nil)
	for _, n := range []model.Notifier{
		{ID: "plain", Kind: model.NotifyWebhook, URL: hookURL},
		{ID: "named", Kind: model.NotifyWebhook, URL: hookURL, WithSession: true, WithIP: true},
		{ID: "ip", Kind: model.NotifyWebhook, URL: hookURL, WithIP: true},
		{ID: "blocked-only", Kind: model.NotifyWebhook, URL: hookURL, Events: []string{model.EventSessionBlocked}},
	} {
		if err := eng.AddNotifier(n); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"a", "b", "c"} {
		if err := st.SaveSlot(model.Slot{ID: id, Gateway: "g", Landing: "l"}, true); err != nil {
			t.Fatal(err)
		}
	}
	// a、b 有后台会话记录；c 没有，不进入 worker 读取。
	for _, id := range []string{"a", "b"} {
		if err := os.MkdirAll(filepath.Join(st.HomeDir(id), ".claude", "jobs", "x"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	now := map[string][]ClaudeSession{"a": {bg("1", "working"), bg("2", "working")}, "b": {bg("3", "working")}}
	var read []string
	old := readSessions
	t.Cleanup(func() { readSessions = old })
	readSessions = func(_ context.Context, _ *Engine, slot string) ([]ClaudeSession, error) {
		read = append(read, slot)
		if now[slot] == nil {
			return nil, errors.New("worker 未运行")
		}
		return now[slot], nil
	}

	w := NewSessionWatch()
	ctx := context.Background()
	if err := eng.WatchSessions(ctx, w); err != nil {
		t.Fatal(err)
	}
	if strings.Join(read, ",") != "a,b" || len(*got) != 0 {
		t.Fatalf("只读取有记录的槽位，基线不通知: %v %v", read, *got)
	}

	now["a"] = []ClaudeSession{bg("1", "blocked"), bg("2", "done")}
	now["b"] = []ClaudeSession{bg("3", "failed")}
	if err := eng.WatchSessions(ctx, w); err != nil {
		t.Fatal(err)
	}
	msgs := map[string][]string{}
	for _, s := range *got {
		msgs[s.target] = append(msgs[s.target], s.msg.Event+"|"+s.msg.Title+"|"+s.msg.Text)
	}
	if len(msgs["plain"]) != 2 || len(msgs["named"]) != 2 || len(msgs["blocked-only"]) != 1 {
		t.Fatalf("各渠道收到的通知不对: %v", msgs)
	}
	blocked, ended := msgs["plain"][0], msgs["plain"][1]
	if !strings.HasPrefix(blocked, model.EventSessionBlocked+"|cc-cluster：后台会话等待确认|槽位 a 中有 1 个后台会话等待确认。") || strings.Contains(blocked, "任务") {
		t.Errorf("不含会话名称的等待确认通知不对: %s", blocked)
	}
	if !strings.HasPrefix(ended, model.EventSessionEnded+"|cc-cluster：后台会话已结束|槽位 a、b 中的后台会话已结束：完成 1 个，失败 1 个。") || strings.Contains(ended, "/data/projects") {
		t.Errorf("不含会话名称的结束通知不对: %s", ended)
	}
	if !strings.Contains(msgs["named"][0], "槽位 a：任务 1（/data/projects/shop）") ||
		!strings.Contains(msgs["named"][1], "槽位 a：任务 2（/data/projects/shop），已完成") || !strings.Contains(msgs["named"][1], "槽位 b：任务 3（/data/projects/shop），失败") {
		t.Errorf("包含会话名称的通知不对: %v", msgs["named"])
	}
	// 只开“包含出口 IP”的渠道不得到会话名称。
	for _, m := range msgs["ip"] {
		if strings.Contains(m, "任务") {
			t.Errorf("包含出口 IP 不等于包含会话名称: %s", m)
		}
	}
	if w.Blocked("a") != 1 || w.Blocked("b") != 0 {
		t.Errorf("等待确认的数量不对: a=%d b=%d", w.Blocked("a"), w.Blocked("b"))
	}

	// 读取失败（worker 未运行）：丢掉记录，不通知。
	*got = nil
	now["a"] = nil
	if err := eng.WatchSessions(ctx, w); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 0 || w.Blocked("a") != 0 {
		t.Fatalf("读取失败时不应通知，并清除计数: %v %d", *got, w.Blocked("a"))
	}
}
