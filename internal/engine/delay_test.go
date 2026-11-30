package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/mihomo"
	"github.com/sheyestherrr/cc-cluster/internal/model"
)

func TestParseDelays(t *testing.T) {
	names := []string{"n0", "n1", "n2", "n3", "n4"}
	// n0 可用；n1 核心报告超时；n2 被 curl 中止，没有应答；n3 不在输出里；n4 核心报告出错。
	out := "n0\t{\"delay\":120}\nn1\t{\"message\":\"Timeout\"}\nn2\t\nn3x\t{\"delay\":9}\nn4\t{\"message\":\"An error occurred in the delay test\"}\ncurl\tcurl: (28) Operation timed out after 13000 milliseconds\n"
	got, reasons, err := parseDelays(out, names)
	if err != nil || got[0] != 120 || got[1] != model.DelayFailed || got[2] != model.DelayFailed || got[3] != model.DelayFailed || got[4] != model.DelayFailed {
		t.Errorf("可用的记毫秒，其余记不通: %v %v", got, err)
	}
	if want := []string{"", "超时", "超时", "超时", "连接失败"}; !slices.Equal(reasons, want) {
		t.Errorf("不可用的原因 = %q，应为 %q", reasons, want)
	}
	// 全部不通但核心有应答：不算测试本身失败。
	got, _, err = parseDelays("n0\t{\"message\":\"Timeout\"}\nn1\t{\"message\":\"An error occurred in the delay test\"}\n", names[:2])
	if err != nil || got[0] != model.DelayFailed || got[1] != model.DelayFailed {
		t.Errorf("全部不通: %v %v", got, err)
	}
	// 一条应答都没有：控制接口的问题，报错并带上 curl 的原因。
	for out, want := range map[string]string{
		"n0\t\nn1\t\ncurl\tcurl: (7) Failed to connect to localhost port 80\n": "(7) Failed to connect",
		"":       "没有输出",
		"n0\t\n": "没有输出",
	} {
		if got, _, err = parseDelays(out, names[:2]); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("parseDelays(%q) 应当报错并包含 %q: %v %v", out, want, got, err)
		}
	}
}

func TestSubDelaysOrderAndFastest(t *testing.T) {
	sub := model.Subscription{Proxies: []model.SubProxy{
		{Name: "没测过", Proxy: map[string]any{"type": "ss", "server": "a.example", "port": 1}},
		{Name: "不通", DelayMS: model.DelayFailed},
		{Name: "慢", DelayMS: 300},
		{Name: "套餐到期：2026-11-23", DelayMS: 20},
		{Name: "快", DelayMS: 80},
	}}
	delays := SubDelays(sub)
	var order []string
	for _, d := range delays {
		order = append(order, d.Name)
	}
	want := []string{"套餐到期：2026-11-23", "快", "慢", "没测过", "不通"}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("顺序应是测通的按延迟、没测过的、不通的: %v", order)
		}
	}
	if delays[3].Type != "ss" || delays[3].Server != "a.example:1" {
		t.Errorf("类型与服务器取自片段: %+v", delays[3])
	}
	// 提示项即使延迟最低也不自动选用。
	if best, ok := Fastest(delays); !ok || best.Name != "快" {
		t.Errorf("Fastest = %+v, %v", best, ok)
	}
	if _, ok := Fastest(SubDelays(model.Subscription{Proxies: []model.SubProxy{{Name: "不通", DelayMS: model.DelayFailed}}})); ok {
		t.Error("没有测通的节点时不应选出任何一个")
	}
	if got := []string{delays[1].DelayText(), delays[3].DelayText(), delays[4].DelayText()}; got[0] != "80 ms" || got[1] != "未测试" || got[2] != "不可用" {
		t.Errorf("延迟的显示文本: %v", got)
	}
}

// 综合推荐：估计耗时 = 4 × 延迟 + 1 MiB ÷ 速度。第 23 项的例子：
// 200 ms、300 KB/s 约 4.2 s；322 ms、1.25 MB/s 约 2.1 s，推荐后者。
func TestRecommendOrder(t *testing.T) {
	speed := func(bps int64) *model.LineSpeed { return &model.LineSpeed{BPS: bps} }
	sub := model.Subscription{Proxies: []model.SubProxy{
		{Name: "不通", DelayMS: model.DelayFailed, Speed: speed(10 << 20)},
		{Name: "延迟低但慢", DelayMS: 200, Speed: speed(300 << 10)},
		{Name: "未测速度", DelayMS: 50},
		{Name: "测速地址无法访问", DelayMS: 40, Speed: &model.LineSpeed{Error: "HTTP 403"}},
		{Name: "延迟高但快", DelayMS: 322, Speed: speed(1310720)},
		{Name: "剩余流量：1 GB", DelayMS: 10, Speed: speed(100 << 20)},
		{Name: "未测试"},
	}}
	res := SubDelays(sub)
	var order []string
	for _, d := range res {
		order = append(order, d.Name)
	}
	want := []string{"剩余流量：1 GB", "延迟高但快", "延迟低但慢", "测速地址无法访问", "未测速度", "未测试", "不通"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("顺序应是测得速度的按估计耗时，其后按延迟、未测试、不可用:\n%v", order)
	}
	if res[1].EstimateMS != 1288+800 || res[2].EstimateMS != 800+3413 || res[3].EstimateMS != 0 || res[6].EstimateMS != 0 {
		t.Errorf("估计耗时: %+v", res)
	}
	if res[0].Recommended || !res[1].Recommended || res[2].Recommended {
		t.Errorf("推荐的应是估计耗时最短的非提示项: %+v", res)
	}
	if best, ok, rec := Best(res); !ok || !rec || best.Name != "延迟高但快" {
		t.Errorf("Best = %+v %v %v", best, ok, rec)
	}
	if f, ok := Fastest(res); !ok || f.Name != "测速地址无法访问" {
		t.Errorf("延迟最低的非提示项: %+v %v", f, ok)
	}
	// 没有测得速度时退回延迟最低的。
	res = SubDelays(model.Subscription{Proxies: []model.SubProxy{{Name: "慢", DelayMS: 300}, {Name: "快", DelayMS: 80}}})
	if best, ok, rec := Best(res); !ok || rec || best.Name != "快" {
		t.Errorf("没有速度时 Best = %+v %v %v", best, ok, rec)
	}
	if got := []string{res[0].SpeedText(), (NodeDelay{Speed: &model.LineSpeed{Error: "x"}}).SpeedText()}; got[0] != "未测试" || got[1] != "测速地址无法访问" {
		t.Errorf("速度的显示文本: %v", got)
	}
}

func TestFormatSpeed(t *testing.T) {
	for bps, want := range map[int64]string{512: "512 B/s", 20 << 10: "20.0 KB/s", 300 << 10: "300 KB/s", 1310720: "1.2 MB/s", 52 << 20: "52.0 MB/s"} {
		if got := FormatSpeed(bps); got != want {
			t.Errorf("FormatSpeed(%d) = %q，应为 %q", bps, got, want)
		}
	}
	now := time.Now()
	if Stale(time.Time{}, now) || Stale(now.Add(-time.Hour), now) || !Stale(now.Add(-25*time.Hour), now) {
		t.Error("超过 24 小时的结果才算较旧，零值不算")
	}
}

func TestDownloadRate(t *testing.T) {
	cases := []struct {
		stdout, stderr string
		exit           int
		bps            int64
		why            string
	}{
		// 按首字节之后的时间计算：2 MiB 用了 2 秒。
		{"200 2097152 0.500000 2.500000", "", 0, 1 << 20, ""},
		// 到时限被中止的按已收到的数据计算；Range 请求的应答是 206。
		{"206 10485760 1.000000 10.000000", "curl: (28) Operation timed out after 10000 milliseconds with 10485760 bytes received", 28, 1165084, ""},
		{"403 1 0.100000 0.100000", "", 0, 0, "HTTP 403"},
		{"000 0 0.000000 3.000000", "curl: (97) Can't complete SOCKS5 connection to speed.example. (5)", 97, 0, "(97) Can't complete SOCKS5 connection to speed.example. (5)"},
		{"200 0 0.1 0.1", "", 0, 0, "未收到数据"},
		{"", "", 7, 0, "curl 退出码 7"},
	}
	for _, c := range cases {
		bps, why := parseDownload(c.stdout, c.stderr, c.exit).rate()
		if bps != c.bps || why != c.why {
			t.Errorf("%q: rate = %d %q，应为 %d %q", c.stdout, bps, why, c.bps, c.why)
		}
	}
}

func TestMeasureSpeedFallback(t *testing.T) {
	urls := []string{"https://first.example/a", "https://second.example/b"}
	var tried []string
	get := func(results map[string]download) func(string) (download, error) {
		return func(u string) (download, error) {
			tried = append(tried, u)
			return results[u], nil
		}
	}
	ok := download{code: 200, bytes: 1 << 20, first: 0.5, total: 1.5}
	s, err := measureSpeed(urls, get(map[string]download{urls[0]: ok}))
	if err != nil || s.BPS != 1<<20 || s.URL != urls[0] || len(tried) != 1 {
		t.Errorf("第一个地址可用时不应再试第二个: %+v %v %v", s, err, tried)
	}
	tried = nil
	s, _ = measureSpeed(urls, get(map[string]download{urls[0]: {code: 403, bytes: 1}, urls[1]: ok}))
	if s.BPS != 1<<20 || s.URL != urls[1] || s.Error != "" || len(tried) != 2 {
		t.Errorf("第一个地址返回错误时应改用第二个重测: %+v %v", s, tried)
	}
	s, _ = measureSpeed(urls, get(map[string]download{urls[0]: {code: 403, bytes: 1}, urls[1]: {exit: 7, msg: "(7) Failed to connect"}}))
	if s.BPS != 0 || s.Error != "first.example：HTTP 403；second.example：(7) Failed to connect" {
		t.Errorf("都无法访问时应记下各地址的原因: %+v", s)
	}
	if _, err := measureSpeed(urls, func(string) (download, error) { return download{}, errors.New("docker") }); err == nil {
		t.Error("容器的错误应中止测试")
	}
}

func TestSubSpeedTestLimits(t *testing.T) {
	e, _ := newTestEngine(t, nil, nil)
	ctx := context.Background()
	if _, err := e.SubSpeedTest(ctx, "s", SpeedOptions{Top: MaxSpeedNodes + 1}); err == nil || !strings.Contains(err.Error(), "最多") {
		t.Errorf("超过上限应报错: %v", err)
	}
	if _, err := e.SubSpeedTest(ctx, "s", SpeedOptions{SpeedURL: "ftp://x"}); err == nil || !strings.Contains(err.Error(), "测速地址") {
		t.Errorf("测速地址无效应报错: %v", err)
	}
}

func TestMeasureDelaysNeedsDocker(t *testing.T) {
	e, _ := newTestEngine(t, nil, nil)
	if _, err := e.measureDelays(context.Background(), nil, nil, DelayOptions{URL: "https://example.com"}); err == nil {
		t.Error("没有 Docker 连接时应当报错")
	}
}

func TestRenderDelayProbe(t *testing.T) {
	src := []map[string]any{{"type": "socks5", "server": "a.example", "port": 1080}, {"type": "http", "server": "b.example", "port": 80}}
	cfg, names, err := mihomo.RenderDelayProbe(src, nil)
	if err != nil || len(names) != 2 || names[0] != "n0" || names[1] != "n1" {
		t.Fatalf("names = %v, err = %v", names, err)
	}
	if _, has := src[0]["name"]; has {
		t.Error("不应改动传入的片段")
	}
	text := string(cfg)
	for _, want := range []string{`"name":"n1"`, `"proxy-groups":[{"name":"all","proxies":["n0","n1"],"type":"select"}]`, `"rules":["MATCH,REJECT"]`, `"unified-delay":true`} {
		if !strings.Contains(text, want) {
			t.Errorf("配置里缺少 %s:\n%s", want, text)
		}
	}
	for _, banned := range []string{`"tun"`, `"listeners"`, `"mixed-port"`, `"port":7890`, `"external-controller":`} {
		if strings.Contains(text, banned) {
			t.Errorf("测速配置不应有入口 %s", banned)
		}
	}

	// 接上落地测整条链路：每个节点后面跟一个经它拨号的落地，测的是这些落地。
	via := map[string]any{"type": "socks5", "server": "land.example", "port": 1080, "dialer-proxy": "someone-else"}
	cfg, names, err = mihomo.RenderDelayProbe(src, via)
	if err != nil || names[0] != "c0" || names[1] != "c1" {
		t.Fatalf("names = %v, err = %v", names, err)
	}
	text = string(cfg)
	for _, want := range []string{`"dialer-proxy":"n0"`, `"dialer-proxy":"n1"`, `"proxies":["c0","c1"]`, `"name":"n1"`} {
		if !strings.Contains(text, want) {
			t.Errorf("链路测速配置里缺少 %s:\n%s", want, text)
		}
	}
	if strings.Contains(text, "someone-else") || via["dialer-proxy"] != "someone-else" {
		t.Error("落地片段自带的拨号方式不应进入配置，也不应改动传入的片段")
	}

	// 测速度：每条线路在回环地址上有一个入口，入口直接交给这条线路；规则仍然全部拒绝。
	cfg, _, err = mihomo.RenderLineProbe(src, via, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	text = string(cfg)
	for _, want := range []string{
		`{"listen":"127.0.0.1","name":"speed-0","port":20000,"proxy":"c0","type":"mixed"}`,
		`{"listen":"127.0.0.1","name":"speed-1","port":20001,"proxy":"c1","type":"mixed"}`,
		`"rules":["MATCH,REJECT"]`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("测速配置里缺少 %s:\n%s", want, text)
		}
	}
}
