package engine

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

func TestReportFreshAndBetter(t *testing.T) {
	now := time.Now()
	full := model.ExitReport{IP: "203.0.113.1", Sources: []string{srcCoffee, srcMeow}, CheckedAt: now.Add(-23 * time.Hour)}
	partial := model.ExitReport{IP: "203.0.113.1", Sources: []string{srcCoffee}, CheckedAt: now.Add(-2 * time.Hour)}
	if !reportFresh(full, now) || reportFresh(partial, now) {
		t.Error("两家都有应答的 24 小时内有效，只有一家的 1 小时内有效")
	}
	if !betterReport(full, nil) || betterReport(partial, &full) || !betterReport(full, &partial) {
		t.Error("来源多的更可取")
	}
	newer := full
	newer.CheckedAt = now
	if !betterReport(newer, &full) || betterReport(full, &newer) {
		t.Error("来源一样多时新的更可取")
	}
}

// 订阅节点做过出口预评估，24 小时内添加为落地时沿用时区与评估；中转、过期的和已指定时区的不受影响。
func TestNodeFromSubAdoptsExitProbe(t *testing.T) {
	eng, st := newTestEngine(t, nil, nil)
	ctx := context.Background()
	now := time.Now().UTC()
	if err := st.SaveExitReport(model.ExitReport{IP: "198.51.100.7", Sources: []string{srcCoffee, srcMeow}, CheckedAt: now, Country: "日本"}, now.Add(-exitReportTTL)); err != nil {
		t.Fatal(err)
	}
	socks := func(host string) map[string]any {
		return map[string]any{"type": "socks5", "server": host, "port": 1080}
	}
	probe := &model.ExitProbe{IP: "198.51.100.7", TZ: "Asia/Tokyo", At: now.Add(-time.Hour)}
	old := &model.ExitProbe{IP: "198.51.100.7", TZ: "Asia/Tokyo", At: now.Add(-25 * time.Hour)}
	if err := st.SaveSub(model.Subscription{ID: "s", URL: "https://sub.invalid/x", Proxies: []model.SubProxy{
		{Name: "jp", Proxy: socks("203.0.113.1"), Exit: probe},
		{Name: "jp-old", Proxy: socks("203.0.113.2"), Exit: old},
	}}, true); err != nil {
		t.Fatal(err)
	}

	if err := eng.NodeFromSub(ctx, model.Node{ID: "l1", Role: model.RoleLanding}, "s", "jp"); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.Node("l1"); n.TZ != "Asia/Tokyo" || !n.TZAuto || n.ExitReport == nil || n.ExitReport.Country != "日本" {
		t.Errorf("应沿用预评估的时区与评估: %+v", n)
	}
	if err := eng.NodeFromSub(ctx, model.Node{ID: "l2", Role: model.RoleLanding, TZ: "Europe/Berlin"}, "s", "jp"); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.Node("l2"); n.TZ != "Europe/Berlin" || n.TZAuto || n.ExitReport == nil {
		t.Errorf("已指定的时区不应被替换，评估仍沿用: %+v", n)
	}
	if err := eng.NodeFromSub(ctx, model.Node{ID: "t1", Role: model.RoleTransit}, "s", "jp"); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.Node("t1"); n.TZ != "" || n.ExitReport != nil {
		t.Errorf("中转不沿用出口评估: %+v", n)
	}
	if err := eng.NodeFromSub(ctx, model.Node{ID: "l3", Role: model.RoleLanding}, "s", "jp-old"); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.Node("l3"); n.TZ != "" || n.ExitReport != nil {
		t.Errorf("超过 24 小时的预评估不沿用: %+v", n)
	}

	ev, ok, err := eng.SubExit("s", "jp")
	if err != nil || !ok || ev.Probe.IP != "198.51.100.7" || ev.Report == nil {
		t.Errorf("SubExit = %+v %v %v", ev, ok, err)
	}
}

func TestEvaluateExitChecksInput(t *testing.T) {
	eng, st := newTestEngine(t, nil, nil)
	ctx := context.Background()
	if _, err := eng.evaluateExit(ctx, map[string]any{"type": "socks5"}, nil, nil, ExitOptions{EchoURLs: []string{"http://x/'; true '"}}); err == nil || !strings.Contains(err.Error(), "出口探测地址") {
		t.Errorf("带引号的探测地址应被拒绝: %v", err)
	}
	// 没有槽位使用的落地改在一次性容器里评估，不再要求先启动槽位；这里没有 Docker，报告的是 Docker 的问题。
	if err := st.SaveNode(model.Node{ID: "l", Role: model.RoleLanding, Proxy: map[string]any{"type": "socks5", "server": "203.0.113.1", "port": 1080}}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.RefreshExitReport(ctx, "l"); err == nil || !strings.Contains(err.Error(), "Docker") {
		t.Errorf("RefreshExitReport = %v", err)
	}
	if _, err := eng.EvaluateSubExit(ctx, "nope", "x", ExitOptions{}); err == nil {
		t.Error("订阅不存在时应报错")
	}
}

func TestUnstableExit(t *testing.T) {
	if got := otherAddrs("192.0.2.1", []string{"192.0.2.1", "192.0.2.7", "192.0.2.1", "192.0.2.7", "192.0.2.9"}); strings.Join(got, ",") != "192.0.2.7,192.0.2.9" {
		t.Errorf("其他地址按出现顺序、去掉重复: %v", got)
	}
	if got := otherAddrs("192.0.2.1", []string{"192.0.2.1", "192.0.2.1"}); got != nil {
		t.Errorf("地址固定时没有其他地址: %v", got)
	}
	notice := UnstableExitNotice(model.ExitProbe{IP: "192.0.2.1", Seen: []string{"192.0.2.7"}})
	if !strings.Contains(notice, "出口地址不固定（先后探测到 192.0.2.1、192.0.2.7）") {
		t.Errorf("提醒应列出先后探测到的地址: %s", notice)
	}

	// 链路自身的出口也在变化：报告出口地址不固定，列出链路与 worker 侧探测到的全部地址。
	err := exitMismatch("s1", "192.0.2.5", []string{"192.0.2.1", "192.0.2.1", "192.0.2.7"})
	if err == nil || !strings.Contains(err.Error(), "槽位 s1 的出口地址不固定（先后探测到 192.0.2.1、192.0.2.7、192.0.2.5），已撤线") ||
		!strings.Contains(err.Error(), "请为槽位 s1 更换出口") {
		t.Errorf("出口地址不固定: %v", err)
	}
	// 链路的出口固定，只有 worker 侧不同：仍按出口不符报告（多半是规则映射的问题）。
	err = exitMismatch("s1", "192.0.2.5", []string{"192.0.2.1", "192.0.2.1", "192.0.2.1"})
	if err == nil || err.Error() != "槽位 s1 的 worker 实际出口为 192.0.2.5，与链路出口 192.0.2.1 不符，已撤线" {
		t.Errorf("出口不符: %v", err)
	}
	// 复测都失败时只有接线前的结果。
	if err = exitMismatch("s1", "192.0.2.5", []string{"192.0.2.1"}); err == nil || !strings.Contains(err.Error(), "不符") {
		t.Errorf("复测失败时按出口不符报告: %v", err)
	}
}
