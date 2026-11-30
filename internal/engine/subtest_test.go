package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

func TestSaveLinesCountsFailures(t *testing.T) {
	e, st := newTestEngine(t, nil, nil)
	frag := map[string]any{"type": "socks5", "server": "203.0.113.5", "port": 1080}
	if err := st.SaveSub(model.Subscription{ID: "s", URL: "https://sub.invalid/x", Proxies: []model.SubProxy{{Name: "a", Proxy: frag}}}, true); err != nil {
		t.Fatal(err)
	}
	save := func(delay int, reason string) model.SubProxy {
		t.Helper()
		if _, err := e.saveLines("s", nil, []lineUpdate{{name: "a", proxy: frag, delay: delay, reason: reason}}, false); err != nil {
			t.Fatal(err)
		}
		s, _ := st.Sub("s")
		if !s.TestedAt.IsZero() {
			t.Errorf("只测指定的节点时不应更新订阅的测试时间: %v", s.TestedAt)
		}
		return s.Proxies[0]
	}
	if p := save(model.DelayFailed, reasonTimeout); p.Fails != 1 || p.DelayError != "超时" || p.TestedAt.IsZero() {
		t.Errorf("第一次不可用: %+v", p)
	}
	if p := save(model.DelayFailed, reasonFailed); p.Fails != 2 || p.DelayError != "连接失败" {
		t.Errorf("连续不可用应累计次数并记下最近的原因: %+v", p)
	}
	if p := save(80, ""); p.DelayMS != 80 || p.Fails != 0 || p.DelayError != "" {
		t.Errorf("可用时应清零: %+v", p)
	}
	if d := SubDelays(must1(st.Sub("s"))); d[0].TestedAt.IsZero() {
		t.Errorf("结果中应带上测试时间: %+v", d[0])
	}
}

func TestSubTestEverySetting(t *testing.T) {
	e, _ := newTestEngine(t, nil, nil)
	if got := e.SubTestEvery(); got != DefaultSubTestEvery {
		t.Errorf("默认间隔 = %v，应为 %v", got, DefaultSubTestEvery)
	}
	for _, bad := range []time.Duration{-time.Minute, 10 * time.Minute} {
		if err := e.SetSubTestEvery(bad); err == nil {
			t.Errorf("间隔 %v 应当报错", bad)
		}
	}
	if err := e.SetSubTestEvery(6 * time.Hour); err != nil || e.SubTestEvery() != 6*time.Hour {
		t.Errorf("设为 6 小时: %v %v", e.SubTestEvery(), err)
	}
	if err := e.SetSubTestEvery(0); err != nil || e.SubTestEvery() != 0 {
		t.Errorf("关闭: %v %v", e.SubTestEvery(), err)
	}
	if got := SubTestEveryText(0) + "、" + SubTestEveryText(time.Hour); got != "关闭、每 1 小时" {
		t.Errorf("显示文本 = %q", got)
	}
}

func TestTestDueSubPicksOldest(t *testing.T) {
	e, st := newTestEngine(t, nil, nil)
	ctx := context.Background()
	frag := map[string]any{"type": "socks5", "server": "203.0.113.5", "port": 1080}
	now := time.Now().UTC()
	for _, s := range []model.Subscription{
		{ID: "fresh", TestedAt: now.Add(-10 * time.Minute)},
		{ID: "old", TestedAt: now.Add(-3 * time.Hour)},
		{ID: "older", TestedAt: now.Add(-5 * time.Hour)},
		{ID: "info", Proxies: []model.SubProxy{{Name: "剩余流量：10 GB", Proxy: frag}}},
		{ID: "off", TestedAt: now.Add(-9 * time.Hour), Off: true},
	} {
		s.URL = "https://sub.invalid/" + s.ID
		if len(s.Proxies) == 0 {
			s.Proxies = []model.SubProxy{{Name: "a", Proxy: frag}}
		}
		if err := st.SaveSub(s, true); err != nil {
			t.Fatal(err)
		}
	}
	// 单元测试没有 Docker：测试失败，订阅的测试时间不变，靠 tried 等到下一个间隔再试。
	tried := map[string]time.Time{}
	var picked []string
	for range 3 {
		id, err := e.TestDueSub(ctx, tried)
		if id != "" && err == nil {
			t.Errorf("没有 Docker 时测试应当失败: %s", id)
		}
		picked = append(picked, id)
	}
	if strings.Join(picked, ",") != "older,old," {
		t.Errorf("应先测上次测试最早的，只含提示项的、已停用的和未到时间的不测，失败的不立即重试: %q", picked)
	}
	b, _ := os.ReadFile(filepath.Join(st.Dir(), "ops.jsonl"))
	if n := strings.Count(string(b), `"op":"sub.test"`); n != 2 || !strings.Contains(string(b), "定期测试") {
		t.Errorf("失败的定期测试应各写一条操作记录: %s", b)
	}
	if err := e.SetSubTestEvery(0); err != nil {
		t.Fatal(err)
	}
	if id, err := e.TestDueSub(ctx, map[string]time.Time{}); id != "" || err != nil {
		t.Errorf("关闭后不应测试: %q %v", id, err)
	}
}

func TestSubSetEnabled(t *testing.T) {
	e, st := newTestEngine(t, nil, nil)
	frag := map[string]any{"type": "socks5", "server": "203.0.113.5", "port": 1080}
	// 到了自动刷新的时间，取订阅失败：启用时会去刷新并记下失败，停用时不刷新。
	old := fetchSubscription
	t.Cleanup(func() { fetchSubscription = old })
	fetchSubscription = func(context.Context, string) ([]byte, error) { return nil, errors.New("无法连接订阅服务器") }
	s := model.Subscription{ID: "air", URL: "https://sub.invalid/x", EveryMin: 60, FetchedAt: time.Now().Add(-2 * time.Hour), Proxies: []model.SubProxy{{Name: "a", Proxy: frag}}}
	if err := st.SaveSub(s, true); err != nil {
		t.Fatal(err)
	}
	if err := e.SubSetEnabled("air", false); err != nil {
		t.Fatal(err)
	}
	e.RefreshDueSubs(context.Background())
	if got := must1(st.Sub("air")); !got.Off || !got.CheckedAt.IsZero() {
		t.Errorf("停用的订阅不应自动刷新: off=%v checked=%v", got.Off, got.CheckedAt)
	}
	if err := e.SubSetEnabled("air", true); err != nil {
		t.Fatal(err)
	}
	e.RefreshDueSubs(context.Background())
	if got := must1(st.Sub("air")); got.Off || got.CheckedAt.IsZero() || got.LastError == "" {
		t.Errorf("启用后应恢复自动刷新: off=%v checked=%v err=%q", got.Off, got.CheckedAt, got.LastError)
	}
	b, _ := os.ReadFile(filepath.Join(st.Dir(), "ops.jsonl"))
	if !strings.Contains(string(b), `"op":"sub.disable"`) || !strings.Contains(string(b), `"op":"sub.enable"`) {
		t.Errorf("启用与停用应写入操作记录: %s", b)
	}
	if err := e.SubSetEnabled("nope", true); err == nil {
		t.Error("不存在的订阅应报错")
	}
}

func must1[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
