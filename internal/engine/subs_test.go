package engine

import (
	"context"
	"encoding/base64"
	"errors"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
)

// newTestEngine 建一个只有数据目录、没有 Docker 的引擎，并把宿主网络的两个入口换成假的。
func newTestEngine(t *testing.T, yaml *string, addrs map[string][]string) (*Engine, *store.Store) {
	t.Helper()
	st, err := store.Init(t.TempDir(), model.Cluster{Name: "t"})
	if err != nil {
		t.Fatal(err)
	}
	eng, err := New(st, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	oldFetch, oldLookup, oldDial := fetchSubscription, lookupIPv4, dialDocker
	t.Cleanup(func() { fetchSubscription, lookupIPv4, dialDocker = oldFetch, oldLookup, oldDial })
	// 单元测试不连接本机的 Docker，结果不随机器上有没有 Docker 而变。
	dialDocker = func(ctx context.Context) (*dockerapi.Client, error) {
		return nil, errors.New("单元测试不连接 Docker")
	}
	fetchSubscription = func(ctx context.Context, url string) ([]byte, error) {
		if yaml == nil {
			return nil, errors.New("不应拉取订阅")
		}
		return []byte(*yaml), nil
	}
	lookupIPv4 = func(ctx context.Context, host string) ([]netip.Addr, error) {
		var out []netip.Addr
		for _, a := range addrs[host] {
			out = append(out, netip.MustParseAddr(a))
		}
		if len(out) == 0 {
			return nil, errors.New("no such host")
		}
		return out, nil
	}
	return eng, st
}

func TestTransitDomainIsResolvedOnce(t *testing.T) {
	addrs := map[string][]string{"hk.example.com": {"203.0.113.9", "203.0.113.2"}}
	eng, st := newTestEngine(t, nil, addrs)
	ctx := context.Background()
	socks := func(server string) map[string]any {
		return map[string]any{"type": "socks5", "server": server, "port": 1080}
	}

	if err := eng.AddNode(ctx, model.Node{ID: "hk", Role: model.RoleTransit, Proxy: socks("hk.example.com")}); err != nil {
		t.Fatal(err)
	}
	n, _ := st.Node("hk")
	if n.ConnectIPv4 != "203.0.113.2" || !n.ConnectAuto {
		t.Fatalf("应取排序后的第一个地址并标记为自动解析: %+v", n)
	}

	// 已有的地址仍在解析结果里时不换，避免轮转的域名让配置来回变。
	addrs["hk.example.com"] = []string{"203.0.113.1", "203.0.113.2"}
	if err := resolveFirstHop(ctx, &n); err != nil || n.ConnectIPv4 != "203.0.113.2" {
		t.Fatalf("地址仍然有效时应保持不变: %s %v", n.ConnectIPv4, err)
	}
	// 明确要求重新解析时才换。
	addrs["hk.example.com"] = []string{"203.0.113.50"}
	if ip, err := eng.ResolveNode(ctx, "hk"); err != nil || ip != "203.0.113.50" {
		t.Fatalf("重新解析的结果不对: %s %v", ip, err)
	}

	// 手工指定的地址不被覆盖；落地节点登记时不解析（它在中转之后，由核心经中转解析）。
	if err := eng.AddNode(ctx, model.Node{ID: "manual", Role: model.RoleTransit, Proxy: socks("hk.example.com"), ConnectIPv4: "198.51.100.7"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.Node("manual"); n.ConnectIPv4 != "198.51.100.7" || n.ConnectAuto {
		t.Fatalf("手工指定的地址应原样保留: %+v", n)
	}
	if _, err := eng.ResolveNode(ctx, "manual"); err == nil {
		t.Fatal("手工指定的地址不应被自动解析覆盖")
	}
	if err := eng.AddNode(ctx, model.Node{ID: "land", Role: model.RoleLanding, Proxy: socks("nowhere.example.com")}); err != nil {
		t.Fatalf("落地节点登记时不应解析: %v", err)
	}
	if err := eng.AddNode(ctx, model.Node{ID: "bad", Role: model.RoleTransit, Proxy: socks("nowhere.example.com")}); err == nil {
		t.Fatal("中转的域名解析不出来时应报错")
	}

	// 专用网关直连落地：登记槽位时才需要落地的地址，此时解析并记下。
	addrs["nowhere.example.com"] = []string{"198.51.100.20"}
	if err := eng.AddGateway(model.Gateway{ID: "solo"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.AddSlot(ctx, model.Slot{ID: "s", Gateway: "solo", Landing: "land", UID: 1000, GID: 1000}, SlotOptions{}); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.Node("land"); n.ConnectIPv4 != "198.51.100.20" || !n.ConnectAuto {
		t.Fatalf("专用网关的落地应在登记槽位时解析: %+v", n)
	}
}

func TestFakeIPFirstHopIsKeptAndFollowed(t *testing.T) {
	// 宿主或上游路由器在用 fake-ip 模式的透明代理时，系统解析器返回 198.18.0.0/15 里的假地址。
	// 这个地址要原样采用：只有连它才通。透明代理重启后映射会变，启动网关前要跟着更新。
	addrs := map[string][]string{"hk.example.com": {"198.18.0.160"}}
	eng, st := newTestEngine(t, nil, addrs)
	ctx := context.Background()
	if err := eng.AddNode(ctx, model.Node{ID: "hk", Role: model.RoleTransit, Proxy: map[string]any{"type": "socks5", "server": "hk.example.com", "port": 1080}}); err != nil {
		t.Fatal(err)
	}
	n, _ := st.Node("hk")
	if n.ConnectIPv4 != "198.18.0.160" || !IsFakeIP(n.ConnectIPv4) || IsFakeIP("203.0.113.8") {
		t.Fatalf("假地址应原样记下并能被认出来: %+v", n)
	}

	addrs["hk.example.com"] = []string{"198.18.3.77"}
	eng.refreshFirstHop(ctx, "hk")
	if n, _ := st.Node("hk"); n.ConnectIPv4 != "198.18.3.77" {
		t.Fatalf("映射变了以后应更新: %+v", n)
	}
	// 解析不出来时沿用已记下的地址，不清空。
	delete(addrs, "hk.example.com")
	eng.refreshFirstHop(ctx, "hk")
	if n, _ := st.Node("hk"); n.ConnectIPv4 != "198.18.3.77" {
		t.Fatalf("解析失败时应沿用旧地址: %+v", n)
	}
}

func TestSubscriptionLifecycle(t *testing.T) {
	yaml := `proxies:
  - {name: "HK 01", type: ss, server: hk1.example.com, port: 8388, cipher: aes-256-gcm, password: old}
  - {name: "JP 02", type: socks5, server: 203.0.113.9, port: 1080}
`
	eng, st := newTestEngine(t, &yaml, map[string][]string{"hk1.example.com": {"203.0.113.2"}, "hk9.example.com": {"203.0.113.77"}})
	ctx := context.Background()
	const url = "https://sub.example.com/link?token=SECRET-TOKEN"

	sub, err := eng.SubAdd(ctx, "main", "", SubInput{URL: url})
	if err != nil || len(sub.Proxies) != 2 {
		t.Fatalf("登记订阅失败: %v %+v", err, sub)
	}
	if _, err := eng.SubAdd(ctx, "main", "", SubInput{URL: url}); err == nil {
		t.Fatal("同名订阅应被拒绝")
	}
	if _, err := eng.SubAdd(ctx, "other", "", SubInput{URL: "ftp://x"}); err == nil {
		t.Fatal("非 HTTP 的订阅地址应被拒绝")
	}

	if err := eng.NodeFromSub(ctx, model.Node{ID: "hk", Role: model.RoleTransit}, "main", "HK 01"); err != nil {
		t.Fatal(err)
	}
	if err := eng.NodeFromSub(ctx, model.Node{ID: "jp", Role: model.RoleLanding, TZ: "Asia/Tokyo"}, "main", "JP 02"); err != nil {
		t.Fatal(err)
	}
	if err := eng.NodeFromSub(ctx, model.Node{ID: "x", Role: model.RoleTransit}, "main", "不存在"); err == nil {
		t.Fatal("订阅里没有的名称应报错")
	}
	hk, _ := st.Node("hk")
	if hk.Source == nil || hk.Source.Sub != "main" || hk.Source.Name != "HK 01" || hk.ConnectIPv4 != "203.0.113.2" || hk.Proxy["password"] != "old" {
		t.Fatalf("取自订阅的节点不对: %+v", hk)
	}

	// 没有变化时刷新不动任何节点。
	if res, err := eng.SubRefresh(ctx, "main"); err != nil || len(res.Updated) != 0 || len(res.Missing) != 0 || res.Total != 2 {
		t.Fatalf("没有变化时不应更新: %+v %v", res, err)
	}
	// 订阅变了：HK 换了服务器和口令，JP 被拿掉。
	yaml = `proxies:
  - {name: "HK 01", type: ss, server: hk9.example.com, port: 8388, cipher: aes-256-gcm, password: new}
`
	res, err := eng.SubRefresh(ctx, "main")
	if err != nil || len(res.Updated) != 1 || res.Updated[0] != "hk" || len(res.Missing) != 1 || res.Missing[0] != "jp" {
		t.Fatalf("刷新结果不对: %+v %v", res, err)
	}
	hk, _ = st.Node("hk")
	if hk.Proxy["password"] != "new" || hk.ConnectIPv4 != "203.0.113.77" || hk.Role != model.RoleTransit {
		t.Fatalf("节点应随订阅更新并重新解析首跳: %+v", hk)
	}
	if jp, _ := st.Node("jp"); jp.Server() != "203.0.113.9" || jp.TZ != "Asia/Tokyo" {
		t.Fatalf("订阅里找不到的节点应保持原样: %+v", jp)
	}

	// 订阅里只是改了名：节点跟着改来源名称，片段不动；配置没变的条目保留测速结果。
	// 经落地的结果：只保留订阅里仍有的节点；落地已删除或配置已变的整组删除。
	sub, _ = st.Sub("main")
	sub.Proxies[0].DelayMS = 88
	sub.Proxies[0].Speed = &model.LineSpeed{BPS: 4096, URL: "https://speed.example/x"}
	sub.Proxies[0].Exit = &model.ExitProbe{IP: "198.51.100.9", TZ: "Asia/Hong_Kong"}
	tested := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	sub.Proxies[0].TestedAt, sub.Proxies[0].Fails, sub.Proxies[0].DelayError = tested, 2, "超时"
	jp, _ := st.Node("jp")
	kept := model.ProxyHash(sub.Proxies[0].Proxy)
	sub.Via = map[string]model.ViaResult{
		"jp":    {LandingHash: model.ProxyHash(jp.Proxy), Lines: map[string]model.ViaLine{kept: {DelayMS: 120}, "gone": {DelayMS: 50}}},
		"stale": {LandingHash: "old", Lines: map[string]model.ViaLine{kept: {DelayMS: 130}}},
	}
	if err := st.SaveSub(sub, false); err != nil {
		t.Fatal(err)
	}
	yaml = `proxies:
  - {name: "🇭🇰 香港 01", type: ss, server: hk9.example.com, port: 8388, cipher: aes-256-gcm, password: new}
`
	res, err = eng.SubRefresh(ctx, "main")
	if err != nil || len(res.Renamed) != 1 || res.Renamed[0] != "hk" || len(res.Updated) != 0 || len(res.Missing) != 1 {
		t.Fatalf("改名后的刷新结果不对: %+v %v", res, err)
	}
	if hk, _ = st.Node("hk"); hk.Source.Name != "🇭🇰 香港 01" || hk.Proxy["password"] != "new" {
		t.Fatalf("节点应跟着订阅改名: %+v", hk)
	}
	if sub, _ = st.Sub("main"); sub.Proxies[0].DelayMS != 88 || sub.Proxies[0].Speed == nil || sub.Proxies[0].Speed.BPS != 4096 || sub.Proxies[0].Exit == nil || sub.Proxies[0].Exit.IP != "198.51.100.9" {
		t.Fatalf("配置没变的条目应保留测速结果: %+v", sub.Proxies[0])
	}
	if p := sub.Proxies[0]; p.Name != "🇭🇰 香港 01" || !p.TestedAt.Equal(tested) || p.Fails != 2 || p.DelayError != "超时" {
		t.Fatalf("改名的条目应使用新名称，并保留测试时间与连续不可用的次数: %+v", p)
	}
	if v, ok := sub.Via["jp"]; !ok || len(sub.Via) != 1 || len(v.Lines) != 1 || v.Lines[kept].DelayMS != 120 {
		t.Fatalf("经落地的结果应只保留仍在订阅里的节点与仍然有效的落地: %+v", sub.Via)
	}
	if d := ViaDelays(sub, jp); len(d) != 1 || d[0].DelayMS != 120 {
		t.Fatalf("按落地读取的结果: %+v", d)
	}
	jp.Proxy = map[string]any{"type": "socks5", "server": "203.0.113.10", "port": 1080}
	if d := ViaDelays(sub, jp); d[0].DelayMS != 0 || !ViaTestedAt(sub, jp).IsZero() {
		t.Fatalf("落地的配置变更后，以前的结果应视为未测试: %+v", d)
	}

	// 订阅地址带令牌：只出现在订阅文件里（0600），不进操作记录。
	ops, err := os.ReadFile(st.Dir() + "/ops.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ops), "SECRET-TOKEN") || strings.Contains(string(ops), "sub.example.com") {
		t.Fatalf("操作记录里不应出现订阅地址:\n%s", ops)
	}
	if fi, err := os.Stat(st.Dir() + "/subs/main.json"); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("订阅文件应为 0600: %v %v", fi, err)
	}

	if err := eng.SubRemove("main"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Node("hk"); err != nil {
		t.Fatal("删除订阅后，取自它的节点应保留")
	}
}

func TestLocalSubscription(t *testing.T) {
	eng, st := newTestEngine(t, nil, nil) // 本地订阅不应去拉取任何地址
	ctx := context.Background()
	const hk = "trojan://SECRET-PW@203.0.113.2:443#HK 01"
	const jp = "socks5://user:pw@203.0.113.9:1080#JP 02"

	for what, in := range map[string]SubInput{
		"什么都没给":  {},
		"两样都给":   {URL: "https://sub.example.com/x", Content: hk},
		"贴的是网址":  {Content: "https://sub.example.com/link?token=abc\n"},
		"认不出的内容": {Content: "hello world"},
	} {
		if _, err := eng.SubAdd(ctx, "bad", "", in); err == nil {
			t.Errorf("%s：应报错", what)
		}
	}

	// 贴 base64 订阅：存下来的是解开后的明文；有一行认不出来。
	sub, err := eng.SubAdd(ctx, "mine", "自己的节点", SubInput{Content: b64(hk + "\nwireguard://x\n")})
	if err != nil || len(sub.Proxies) != 1 || sub.Skipped != 1 || !sub.Local() || sub.Format != "links" {
		t.Fatalf("登记本地订阅失败: %v %+v", err, sub)
	}
	if !strings.HasPrefix(sub.Content, "trojan://") {
		t.Fatalf("本地内容应存成明文: %q", sub.Content)
	}
	if err := eng.NodeFromSub(ctx, model.Node{ID: "hk", Role: model.RoleLanding}, "mine", "HK 01"); err != nil {
		t.Fatal(err)
	}

	// 追加一条链接。
	res, err := eng.SubSet(ctx, "mine", SubInput{Content: jp, Append: true})
	if err != nil || res.Total != 2 || res.Skipped != 1 || len(res.Missing) != 0 {
		t.Fatalf("追加失败: %+v %v", res, err)
	}
	if _, err := eng.SubSet(ctx, "mine", SubInput{Content: "proxies:\n  - {name: a, type: socks5, server: 203.0.113.1, port: 1}\n", Append: true}); err == nil {
		t.Fatal("Clash 配置不能追加到分享链接后面")
	}
	// 新内容解析不了时订阅保持原样。
	if _, err := eng.SubSet(ctx, "mine", SubInput{Content: "hello world"}); err == nil {
		t.Fatal("认不出的内容应报错")
	}
	if sub, _ = st.Sub("mine"); len(sub.Proxies) != 2 {
		t.Fatalf("修改失败后订阅应保持原样: %+v", sub)
	}
	// 本地订阅的刷新只是重新解析。
	if res, err := eng.SubRefresh(ctx, "mine"); err != nil || res.Total != 2 {
		t.Fatalf("刷新本地订阅: %+v %v", res, err)
	}

	// 整体替换：HK 换了口令，取自它的节点跟着更新；JP 不在了。
	res, err = eng.SubSet(ctx, "mine", SubInput{Content: "trojan://NEW-PW@203.0.113.2:443#HK 01"})
	if err != nil || res.Total != 1 || len(res.Updated) != 1 || res.Updated[0] != "hk" {
		t.Fatalf("替换内容: %+v %v", res, err)
	}
	if n, _ := st.Node("hk"); n.Proxy["password"] != "NEW-PW" {
		t.Fatalf("节点应随内容更新: %+v", n.Proxy)
	}

	// 改成远程订阅：内容清掉，从地址拉取。
	yaml := "proxies:\n  - {name: \"HK 01\", type: trojan, server: 203.0.113.2, port: 443, password: REMOTE}\n"
	fetchSubscription = func(ctx context.Context, url string) ([]byte, error) { return []byte(yaml), nil }
	if _, err := eng.SubSet(ctx, "mine", SubInput{URL: "https://sub.example.com/x?token=SECRET-TOKEN"}); err != nil {
		t.Fatal(err)
	}
	if sub, _ = st.Sub("mine"); sub.Local() || sub.Content != "" || sub.Format != "clash" {
		t.Fatalf("应变成远程订阅: %+v", sub)
	}

	ops, err := os.ReadFile(st.Dir() + "/ops.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ops), "SECRET") || strings.Contains(string(ops), "203.0.113") {
		t.Fatalf("操作记录里不应出现订阅的内容或地址:\n%s", ops)
	}
}

func TestSubscriptionAutoRefresh(t *testing.T) {
	yaml := "proxies:\n  - {name: A, type: socks5, server: 203.0.113.1, port: 1080}\n"
	eng, st := newTestEngine(t, &yaml, nil)
	ctx := context.Background()
	if _, err := eng.SubAdd(ctx, "air", "", SubInput{URL: "https://sub.example.com/x?token=SECRET-TOKEN"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SubAdd(ctx, "mine", "", SubInput{Content: "socks5://203.0.113.9:1080"}); err != nil {
		t.Fatal(err)
	}
	if err := eng.SubSetEvery("air", time.Minute); err == nil {
		t.Error("太短的间隔应被拒绝")
	}
	if err := eng.SubSetEvery("mine", time.Hour); err == nil {
		t.Error("本地订阅不应能设置自动刷新")
	}
	if err := eng.SubSetEvery("air", time.Hour); err != nil {
		t.Fatal(err)
	}
	// 还没到时间：不刷新。
	yaml = "proxies:\n  - {name: A, type: socks5, server: 203.0.113.1, port: 1080}\n  - {name: B, type: socks5, server: 203.0.113.2, port: 1080}\n"
	if n := eng.RefreshDueSubs(ctx); n != 0 {
		t.Fatalf("没到时间不应刷新: %d", n)
	}
	// 把上次检查的时间拨回去两小时：到时间了。
	backdate := func() {
		sub, _ := st.Sub("air")
		sub.CheckedAt = time.Now().Add(-2 * time.Hour)
		if err := st.SaveSub(sub, false); err != nil {
			t.Fatal(err)
		}
	}
	backdate()
	if n := eng.RefreshDueSubs(ctx); n != 1 {
		t.Fatalf("到时间应刷新一个: %d", n)
	}
	sub, _ := st.Sub("air")
	if len(sub.Proxies) != 2 || sub.LastError != "" || time.Since(sub.CheckedAt) > time.Minute {
		t.Fatalf("刷新后的订阅不对: %+v", sub)
	}
	// 拉取失败：节点保持原样，记下失败的时间和原因；下次到时间才再试。
	fetchSubscription = func(ctx context.Context, url string) ([]byte, error) {
		return nil, errors.New("订阅服务器返回 HTTP 502")
	}
	backdate()
	if n := eng.RefreshDueSubs(ctx); n != 0 {
		t.Fatalf("失败的不算: %d", n)
	}
	sub, _ = st.Sub("air")
	if len(sub.Proxies) != 2 || !strings.Contains(sub.LastError, "502") || time.Since(sub.CheckedAt) > time.Minute || time.Since(sub.FetchedAt) > time.Hour {
		t.Fatalf("失败后的订阅不对: %+v", sub)
	}
	if n := eng.RefreshDueSubs(ctx); n != 0 {
		t.Fatal("刚失败过，没到时间不应再试")
	}
	if err := eng.SubSetEvery("air", 0); err != nil {
		t.Fatal(err)
	}
	// 远程改成本地时自动刷新随之关掉。
	if err := eng.SubSetEvery("air", time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SubSet(ctx, "air", SubInput{Content: "socks5://203.0.113.9:1080"}); err != nil {
		t.Fatal(err)
	}
	if sub, _ = st.Sub("air"); sub.EveryMin != 0 || sub.LastError != "" {
		t.Fatalf("改成本地后不应再自动刷新: %+v", sub)
	}
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
