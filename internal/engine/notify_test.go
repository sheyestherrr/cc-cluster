package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/notify"
)

// sent 是一次发送：渠道与消息。
type sent struct {
	target string
	msg    notify.Message
}

// stubNotify 把发送换成记录；fail 中列出的渠道发送失败。
func stubNotify(t *testing.T, fail map[string]bool) *[]sent {
	t.Helper()
	var mu sync.Mutex
	var out []sent
	old := sendNotification
	t.Cleanup(func() { sendNotification = old })
	sendNotification = func(_ context.Context, n model.Notifier, m notify.Message) error {
		mu.Lock()
		defer mu.Unlock()
		out = append(out, sent{n.ID, m})
		if fail[n.ID] {
			return errors.New("推送服务返回 HTTP 500")
		}
		return nil
	}
	return &out
}

const (
	hookURL    = "https://hooks.example.com/in/PATH-CREDENTIAL"
	hookSecret = "BEARER-CREDENTIAL"
)

func TestNotifierSettings(t *testing.T) {
	eng, st := newTestEngine(t, nil, nil)
	hook := model.Notifier{ID: "hook", Kind: model.NotifyWebhook, URL: hookURL, Secret: hookSecret}
	if err := eng.AddNotifier(hook); err != nil {
		t.Fatal(err)
	}
	if err := eng.AddNotifier(hook); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Errorf("同名的渠道应被拒绝: %v", err)
	}
	if err := eng.AddNotifier(model.Notifier{ID: "bad", Kind: model.NotifyTelegram}); err == nil {
		t.Error("配置不完整的渠道应被拒绝")
	}

	// 修改：类型不变时，地址与密钥留空表示保持原值。
	if err := eng.UpdateNotifier(model.Notifier{ID: "hook", Kind: model.NotifyWebhook, Events: []string{model.EventUpdate}, WithIP: true}); err != nil {
		t.Fatal(err)
	}
	cfg, _ := eng.NotifyConfig()
	if got, _ := cfg.Target("hook"); got.URL != hookURL || got.Secret != hookSecret || !got.WithIP || len(got.Events) != 1 {
		t.Errorf("修改后的渠道不对: %+v", got)
	}
	// 换了类型就要重新给出地址。
	if err := eng.UpdateNotifier(model.Notifier{ID: "hook", Kind: model.NotifyBark}); err == nil {
		t.Error("更换类型而不给地址应被拒绝")
	}
	// 已保存的密钥只用于原地址：更换地址而不重新给出密钥时拒绝，渠道保持原样。
	moved := "https://other.example.com/hook"
	if err := eng.UpdateNotifier(model.Notifier{ID: "hook", Kind: model.NotifyWebhook, URL: moved}); err == nil || !strings.Contains(err.Error(), "重新填写密钥") {
		t.Errorf("更换地址而不给密钥应被拒绝: %v", err)
	}
	cfg, _ = eng.NotifyConfig()
	if got, _ := cfg.Target("hook"); got.URL != hookURL || got.Secret != hookSecret {
		t.Errorf("被拒绝的修改不应生效: %+v", got)
	}
	// 地址原样重填不算更换；同时给出新的密钥时可以更换。
	if err := eng.UpdateNotifier(model.Notifier{ID: "hook", Kind: model.NotifyWebhook, URL: hookURL}); err != nil {
		t.Errorf("地址未变时密钥应保持原值: %v", err)
	}
	if err := eng.UpdateNotifier(model.Notifier{ID: "hook", Kind: model.NotifyWebhook, URL: moved, Secret: "new-token"}); err != nil {
		t.Fatal(err)
	}
	cfg, _ = eng.NotifyConfig()
	if got, _ := cfg.Target("hook"); got.URL != moved || got.Secret != "new-token" {
		t.Errorf("同时给出地址与密钥时应一并更换: %+v", got)
	}
	if err := eng.UpdateNotifier(model.Notifier{ID: "none", Kind: model.NotifyWebhook, URL: hookURL}); err == nil {
		t.Error("修改不存在的渠道应报错")
	}

	for _, n := range []int{0, -1, model.MaxUnreachableRounds + 1} {
		if err := eng.SetNotifyRounds(n); err == nil {
			t.Errorf("轮数 %d 应被拒绝", n)
		}
	}
	if err := eng.SetNotifyRounds(5); err != nil {
		t.Fatal(err)
	}
	if cfg, _ = eng.NotifyConfig(); cfg.Rounds() != 5 || len(cfg.Targets) != 1 {
		t.Errorf("设置轮数不应影响渠道: %+v", cfg)
	}

	for i := 0; i < model.MaxNotifiers-1; i++ {
		n := model.Notifier{ID: "n" + strings.Repeat("x", i+1), Kind: model.NotifyWebhook, URL: "https://example.com/h"}
		if err := eng.AddNotifier(n); err != nil {
			t.Fatal(err)
		}
	}
	if err := eng.AddNotifier(model.Notifier{ID: "extra", Kind: model.NotifyWebhook, URL: "https://example.com/h"}); err == nil {
		t.Error("超过个数上限应被拒绝")
	}
	if err := eng.RemoveNotifier("hook"); err != nil {
		t.Fatal(err)
	}
	if err := eng.RemoveNotifier("hook"); err == nil {
		t.Error("删除不存在的渠道应报错")
	}

	// 设置文件只有本人可读；操作记录里没有地址与密钥。
	if fi, err := os.Stat(filepath.Join(st.Dir(), "notify.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("notify.json 的权限应为 0600: %v %v", fi, err)
	}
	ops, err := os.ReadFile(filepath.Join(st.Dir(), "ops.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"PATH-CREDENTIAL", hookSecret, "hooks.example.com"} {
		if strings.Contains(string(ops), secret) {
			t.Errorf("操作记录中不应出现 %q", secret)
		}
	}
	if !strings.Contains(string(ops), `"notify.add"`) || !strings.Contains(string(ops), `"notify.rm"`) {
		t.Error("渠道的增删应写入操作记录")
	}
}

func TestDispatch(t *testing.T) {
	eng, st := newTestEngine(t, nil, nil)
	got := stubNotify(t, map[string]bool{"broken": true})
	for _, n := range []model.Notifier{
		{ID: "all", Kind: model.NotifyWebhook, URL: hookURL},
		{ID: "ip", Kind: model.NotifyWebhook, URL: hookURL, WithIP: true, Events: []string{model.EventExitChanged}},
		{ID: "broken", Kind: model.NotifyWebhook, URL: hookURL},
		{ID: "updates", Kind: model.NotifyWebhook, URL: hookURL, Events: []string{model.EventUpdate}},
	} {
		if err := eng.AddNotifier(n); err != nil {
			t.Fatal(err)
		}
	}
	by := func() map[string]notify.Message {
		out := map[string]notify.Message{}
		for _, s := range *got {
			out[s.target] = s.msg
		}
		*got = nil
		return out
	}
	// 检测结果：a 出口变更（已断网），b 自动断网失败，c、d 无法连接，e 恢复。
	for id, status := range map[string]string{"a": WatchChanged, "b": WatchChanged, "c": WatchUnreachable, "d": WatchUnreachable} {
		if err := os.MkdirAll(filepath.Join(st.Dir(), "slots", id), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveWatch(id, model.Watch{Slot: id, Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	cfg, _ := eng.NotifyConfig()
	eng.notifyWatch(context.Background(), cfg, []watchEvent{
		{slot: "a", event: model.EventExitChanged, from: "198.51.100.3", to: "198.51.100.9"},
		{slot: "b", event: model.EventExitChanged, from: "198.51.100.4", to: "198.51.100.9", holdFailed: true},
	})
	m := by()
	if len(m) != 3 || m["updates"].Title != "" {
		t.Fatalf("应发给要这个事件的三个渠道: %+v", m)
	}
	plain, detail := m["all"].Text, m["ip"].Text
	if strings.Contains(plain, "198.51.100") || !strings.Contains(plain, "槽位 a 的出口已变更，已自动断网") || !strings.Contains(plain, "槽位 b 的出口已变更，自动断网失败") {
		t.Errorf("不含出口 IP 的正文不对: %s", plain)
	}
	if !strings.Contains(detail, "槽位 a：出口由 198.51.100.3 变更为 198.51.100.9，已自动断网") || !strings.Contains(detail, "槽位 b：出口由 198.51.100.4 变更为 198.51.100.9，自动断网失败") {
		t.Errorf("含出口 IP 的正文不对: %s", detail)
	}
	if m["all"].Event != model.EventExitChanged || !strings.HasPrefix(m["all"].Title, "cc-cluster：") {
		t.Errorf("事件与标题不对: %+v", m["all"])
	}
	for _, id := range []string{"a", "b"} {
		if w, _, _ := st.Watch(id); !w.Notified {
			t.Errorf("送达后槽位 %s 的检测结果应标记为已通知", id)
		}
	}

	// 无法连接：两个槽位合并为一条；只有失败的渠道要它时不算送达，不做标记。
	if err := eng.UpdateNotifier(model.Notifier{ID: "all", Kind: model.NotifyWebhook, Events: []string{model.EventExitChanged}}); err != nil {
		t.Fatal(err)
	}
	cfg, _ = eng.NotifyConfig()
	events := []watchEvent{{slot: "c", event: model.EventUnreachable}, {slot: "d", event: model.EventUnreachable}}
	eng.notifyWatch(context.Background(), cfg, events)
	if m = by(); len(m) != 1 || !strings.Contains(m["broken"].Text, "槽位 c、d 已连续 3 轮检测无法连接") {
		t.Fatalf("无法连接的通知不对: %+v", m)
	}
	if w, _, _ := st.Watch("c"); w.Notified {
		t.Error("没有送达时不应标记为已通知")
	}
	if err := eng.UpdateNotifier(model.Notifier{ID: "all", Kind: model.NotifyWebhook}); err != nil {
		t.Fatal(err)
	}
	cfg, _ = eng.NotifyConfig()
	eng.notifyWatch(context.Background(), cfg, events)
	by()
	if w, _, _ := st.Watch("d"); !w.Notified {
		t.Error("送达后应标记为已通知")
	}
	eng.notifyWatch(context.Background(), cfg, []watchEvent{{slot: "c", event: model.EventRecovered}})
	if m = by(); !strings.Contains(m["all"].Text, "槽位 c 已恢复连接") {
		t.Errorf("恢复的通知不对: %+v", m)
	}

	// 发送的结果写入操作记录：成功与失败各一条，记的是事件的名称。
	raw, err := os.ReadFile(filepath.Join(st.Dir(), "ops.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var ok, failed bool
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var o model.Op
		if err := json.Unmarshal([]byte(line), &o); err != nil {
			t.Fatal(err)
		}
		if o.Op == "notify.send" && o.Target == "all" && o.OK && o.Detail == "出口变更并已自动断网" {
			ok = true
		}
		if o.Op == "notify.send" && o.Target == "broken" && !o.OK && strings.Contains(o.Error, "HTTP 500") {
			failed = true
		}
	}
	if !ok || !failed {
		t.Errorf("操作记录中应有发送成功与失败的记录: %s", raw)
	}
}

func TestNotifyUpdateOncePerVersion(t *testing.T) {
	eng, _ := newTestEngine(t, nil, nil)
	fail := map[string]bool{"hook": true}
	got := stubNotify(t, fail)
	ctx := context.Background()
	if err := eng.NotifyUpdate(ctx, "v0.0.5", "v0.0.6"); err != nil || len(*got) != 0 {
		t.Fatalf("没有渠道时不发送: %v %v", err, *got)
	}
	if err := eng.AddNotifier(model.Notifier{ID: "hook", Kind: model.NotifyWebhook, URL: hookURL}); err != nil {
		t.Fatal(err)
	}
	// 没有送达：不记，下次再发。
	if err := eng.NotifyUpdate(ctx, "v0.0.5", "v0.0.6"); err != nil || len(*got) != 1 {
		t.Fatalf("应尝试发送一次: %v %v", err, *got)
	}
	delete(fail, "hook")
	for i := 0; i < 3; i++ {
		if err := eng.NotifyUpdate(ctx, "v0.0.5", "v0.0.6"); err != nil {
			t.Fatal(err)
		}
	}
	if len(*got) != 2 || !strings.Contains((*got)[1].msg.Text, "新版本 v0.0.6 已发布，当前版本 v0.0.5") {
		t.Fatalf("同一个版本送达后只通知一次: %+v", *got)
	}
	if err := eng.NotifyUpdate(ctx, "v0.0.5", "v0.0.7"); err != nil || len(*got) != 3 {
		t.Fatalf("更新的版本应再通知: %v %d", err, len(*got))
	}
}

func TestNotifySubRefreshFailure(t *testing.T) {
	yaml := "proxies:\n  - {name: A, type: socks5, server: 203.0.113.1, port: 1080}\n"
	eng, st := newTestEngine(t, &yaml, nil)
	got := stubNotify(t, nil)
	ctx := context.Background()
	if _, err := eng.SubAdd(ctx, "air", "", SubInput{URL: "https://sub.example.com/x?token=SUB-CREDENTIAL"}); err != nil {
		t.Fatal(err)
	}
	if err := eng.SubSetEvery("air", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := eng.AddNotifier(model.Notifier{ID: "hook", Kind: model.NotifyWebhook, URL: hookURL}); err != nil {
		t.Fatal(err)
	}
	due := func() {
		t.Helper()
		sub, err := st.Sub("air")
		if err != nil {
			t.Fatal(err)
		}
		sub.CheckedAt = time.Now().Add(-2 * time.Hour)
		if err := st.SaveSub(sub, false); err != nil {
			t.Fatal(err)
		}
	}
	due()
	if eng.RefreshDueSubs(ctx) != 1 || len(*got) != 0 {
		t.Fatalf("刷新成功时不通知: %+v", *got)
	}
	fetchSubscription = func(context.Context, string) ([]byte, error) {
		return nil, errors.New("订阅服务器返回 HTTP 502")
	}
	due()
	eng.RefreshDueSubs(ctx)
	if len(*got) != 1 || (*got)[0].msg.Event != model.EventSubFailed || !strings.Contains((*got)[0].msg.Text, "订阅 air 自动刷新失败") ||
		strings.Contains((*got)[0].msg.Text, "SUB-CREDENTIAL") {
		t.Fatalf("由成功转为失败时应通知一次: %+v", *got)
	}
	// 持续失败：不重复通知。
	due()
	eng.RefreshDueSubs(ctx)
	if len(*got) != 1 {
		t.Fatalf("持续失败时不应重复通知: %+v", *got)
	}
}
