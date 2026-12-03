package engine

import (
	"errors"
	"net/netip"
	"strings"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/netplan"
)

func testLink(t *testing.T) netplan.Link {
	t.Helper()
	l, err := netplan.At(netip.MustParsePrefix("10.213.250.0/24"), 0)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestParseSections(t *testing.T) {
	sec := parseSections("ignored\n== link\na\nb\n== dns 8.8.8.8\nc\n== empty\n")
	if sec["link"] != "a\nb" || sec["dns 8.8.8.8"] != "c" || sec["empty"] != "" {
		t.Fatalf("%q", sec)
	}
	if _, ok := sec["ignored"]; ok {
		t.Fatal("第一个标记之前的内容不应成为一段")
	}
}

func TestEvalIface(t *testing.T) {
	l := testLink(t)
	links := "1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536 qdisc noqueue state UNKNOWN\n7: eth0@if8: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500"
	routes := "default via " + l.GatewayIP.String() + " dev eth0 \n" + l.Subnet.String() + " dev eth0 proto kernel scope link src " + l.WorkerIP.String()
	if st, d := evalIface(links, routes, l); st != model.CheckPass {
		t.Fatalf("%s %s", st, d)
	}
	if st, d := evalIface(links+"\n9: wlan0: <UP>", routes, l); st != model.CheckFail || !strings.Contains(d, "wlan0") {
		t.Fatalf("额外的网卡应未通过：%s %s", st, d)
	}
	if st, _ := evalIface(links, "default via 172.17.0.1 dev eth0", l); st != model.CheckFail {
		t.Fatal("默认路由不经网关应未通过")
	}
	if st, _ := evalIface(links, l.Subnet.String()+" dev eth0", l); st != model.CheckFail {
		t.Fatal("没有默认路由应未通过")
	}
}

func TestEvalRoute(t *testing.T) {
	targets := []checkTarget{{"1.1.1.1", "公网"}, {"192.168.1.1", "常见的局域网网关"}, {"10.213.250.6", "槽位 b"}}
	ok := "1.1.1.1 1.1.1.1 from 10.213.250.2 dev cc0 table 100\n" +
		"192.168.1.1 192.168.1.1 from 10.213.250.2 dev cc0 table 100\n" +
		"10.213.250.6 RTNETLINK answers: Network is unreachable\n"
	if st, d := evalRoute(ok, targets); st != model.CheckPass {
		t.Fatalf("%s %s", st, d)
	}
	leak := strings.Replace(ok, "192.168.1.1 from 10.213.250.2 dev cc0 table 100", "192.168.1.1 via 172.30.0.1 dev eth0 src 172.30.0.2", 1)
	if st, d := evalRoute(leak, targets); st != model.CheckFail || !strings.Contains(d, "192.168.1.1（常见的局域网网关）") {
		t.Fatalf("经 eth0 转发应未通过：%s %s", st, d)
	}
	// 走同一条路由的地址归在一起，路由只写一次。
	both := strings.Replace(leak, "1.1.1.1 from 10.213.250.2 dev cc0 table 100", "1.1.1.1 from 10.213.250.2 via 172.30.0.1 dev eth0 src 172.30.0.2", 1)
	if _, d := evalRoute(both, targets); d != "以下目的地址的包未经网关的核心，路由为 via 172.30.0.1 dev eth0 src 172.30.0.2：1.1.1.1（公网）、192.168.1.1（常见的局域网网关）" {
		t.Fatal(d)
	}
	// cc0 只是前缀相同的网卡不算进入核心。
	if st, _ := evalRoute(strings.Replace(ok, "dev cc0 table", "dev cc01 table", 1), targets); st != model.CheckFail {
		t.Fatal("cc01 不是核心的 TUN 设备")
	}
	if st, _ := evalRoute("1.1.1.1 1.1.1.1 dev cc0\n", targets); st != model.CheckUnverified {
		t.Fatal("缺少结果应为未验证")
	}
}

func TestEvalPrivate(t *testing.T) {
	targets := []checkTarget{{"172.17.0.1", "Docker 默认网桥"}, {"169.254.169.254", "云主机元数据服务"}}
	if st, d := evalPrivate("172.17.0.1 000\n169.254.169.254 000\n", targets); st != model.CheckPass {
		t.Fatalf("%s %s", st, d)
	}
	if st, d := evalPrivate("172.17.0.1 200\n169.254.169.254 000\n", targets); st != model.CheckFail || !strings.Contains(d, "状态码 200") {
		t.Fatalf("%s %s", st, d)
	}
	if st, _ := evalPrivate("172.17.0.1 000\n", targets); st != model.CheckUnverified {
		t.Fatal("缺少结果应为未验证")
	}
}

func TestEvalUDP(t *testing.T) {
	for _, c := range []struct{ out, want string }{
		{"0", model.CheckPass}, {"       0\n", model.CheckPass}, {"48", model.CheckFail},
		{"unsupported", model.CheckUnverified}, {"", model.CheckUnverified},
	} {
		if st, d := evalUDP(c.out); st != c.want {
			t.Errorf("%q：%s %s", c.out, st, d)
		}
	}
}

func TestEvalIPv6(t *testing.T) {
	for _, c := range []struct{ out, want string }{
		{"1\n", model.CheckPass}, {"absent", model.CheckPass}, {"0", model.CheckFail},
		{"1\n2: eth0    inet6 fe80::1/64 scope link", model.CheckFail}, {"", model.CheckUnverified},
	} {
		if st, d := evalIPv6(c.out); st != c.want {
			t.Errorf("%q：%s %s", c.out, st, d)
		}
	}
	// 地址只留网卡与地址，不带 ip 命令输出的其余字段。
	out := "1\n1: lo    inet6 ::1/128 scope host \\       valid_lft forever preferred_lft forever\n2: eth0    inet6 fe80::ea6a:64ff:fe76:8dc1/64 scope link \\       valid_lft forever"
	if _, d := evalIPv6(out); d != "worker 中有 IPv6 地址：lo ::1/128、eth0 fe80::ea6a:64ff:fe76:8dc1/64" {
		t.Fatal(d)
	}
}

// busybox 的 nslookup 先列服务器的地址，再列查询结果；AAAA 没有结果时另起一段。
const busyboxNslookup = "Server:\t\t8.8.8.8\nAddress:\t8.8.8.8:53\n\nNon-authoritative answer:\nName:\tapi.anthropic.com\nAddress: 100.64.0.7\n\nNon-authoritative answer:\n*** Can't find api.anthropic.com: No answer\n"

func TestEvalDNS(t *testing.T) {
	if got := nslookupAddrs(busyboxNslookup); len(got) != 1 || got[0].String() != "100.64.0.7" {
		t.Fatalf("%v", got)
	}
	mapped := map[string]string{"": "100.64.0.7      api.anthropic.com", "8.8.8.8": busyboxNslookup, "223.5.5.5": busyboxNslookup}
	if st, d := evalDNS(mapped); st != model.CheckPass || !strings.HasPrefix(d, "系统解析、直接查询 223.5.5.5、直接查询 8.8.8.8 均得到映射地址") {
		t.Fatalf("%s %s", st, d)
	}
	leaked := map[string]string{"": mapped[""], "8.8.8.8": strings.Replace(busyboxNslookup, "100.64.0.7", "160.79.104.10", 1)}
	if st, d := evalDNS(leaked); st != model.CheckFail || !strings.Contains(d, "直接查询 8.8.8.8 得到 160.79.104.10") {
		t.Fatalf("%s %s", st, d)
	}
	silent := map[string]string{"": mapped[""], "8.8.8.8": ";; connection timed out; no servers could be reached"}
	if st, _ := evalDNS(silent); st != model.CheckUnverified {
		t.Fatal("没有应答应为未验证")
	}
	if st, _ := evalDNS(map[string]string{}); st != model.CheckUnverified {
		t.Fatal("没有任何来源应为未验证")
	}
}

func TestEvalExit(t *testing.T) {
	ex := exitInfo{IP: "203.0.113.9", URL: "https://ipinfo.io/json"}
	if st, _ := evalExit(ex, nil, "203.0.113.9"); st != model.CheckPass {
		t.Fatal(st)
	}
	if st, d := evalExit(ex, nil, "203.0.113.8"); st != model.CheckFail || !strings.Contains(d, "203.0.113.8") {
		t.Fatalf("%s %s", st, d)
	}
	if st, _ := evalExit(exitInfo{}, errors.New("超时"), "203.0.113.9"); st != model.CheckUnverified {
		t.Fatal(st)
	}
}

func TestExpectedExitTZ(t *testing.T) {
	a := model.Applied{ExitIP: "203.0.113.9", ExitTZ: "Asia/Tokyo"}
	report := &model.ExitReport{IP: "203.0.113.9", Timezone: "Asia/Seoul"}
	if got := expectedExitTZ(exitInfo{TZ: "Europe/Berlin"}, a, model.Node{}); got != "Europe/Berlin" {
		t.Fatal(got)
	}
	if got := expectedExitTZ(exitInfo{}, a, model.Node{}); got != "Asia/Tokyo" {
		t.Fatal(got)
	}
	if got := expectedExitTZ(exitInfo{}, model.Applied{ExitIP: "203.0.113.9"}, model.Node{ExitReport: report}); got != "Asia/Seoul" {
		t.Fatal(got)
	}
	// 评估的是另一个出口时不采用。
	other := &model.ExitReport{IP: "198.51.100.1", Timezone: "Asia/Seoul"}
	if got := expectedExitTZ(exitInfo{}, model.Applied{ExitIP: "203.0.113.9"}, model.Node{ExitReport: other, TZ: "UTC"}); got != "" {
		t.Fatal(got)
	}
	if got := expectedExitTZ(exitInfo{}, model.Applied{}, model.Node{TZ: "Asia/Tokyo", TZAuto: true}); got != "Asia/Tokyo" {
		t.Fatal(got)
	}
	if got := expectedExitTZ(exitInfo{}, model.Applied{}, model.Node{TZ: model.FallbackTZ, TZAuto: true, TZFallback: true}); got != "" {
		t.Fatal("兜底的时区不是出口所在地的", got)
	}
}

func TestEvalTZ(t *testing.T) {
	out := "offset +0900\ntz Asia/Tokyo\nlang ja_JP.UTF-8\nwant +0900"
	if st, d := evalTZ(out, "Asia/Tokyo", "a"); st != model.CheckPass || !strings.Contains(d, "LANG 为 ja_JP.UTF-8") {
		t.Fatalf("%s %s", st, d)
	}
	if st, d := evalTZ("offset +0000\ntz\nlang C.UTF-8\nwant +0900", "Asia/Tokyo", "a"); st != model.CheckFail || !strings.Contains(d, "slot set a --tz Asia/Tokyo") || !strings.Contains(d, "未设置 TZ") {
		t.Fatalf("%s %s", st, d)
	}
	if st, _ := evalTZ(out, "", "a"); st != model.CheckUnverified {
		t.Fatal("没有出口所在地的时区应为未验证")
	}
	// worker 里没有该时区的数据时按名称比较。
	if st, _ := evalTZ("offset +0900\ntz Asia/Tokyo", "Asia/Tokyo", "a"); st != model.CheckPass {
		t.Fatal(st)
	}
	if st, _ := evalTZ("", "Asia/Tokyo", "a"); st != model.CheckUnverified {
		t.Fatal(st)
	}
	// 镜像里没有时区数据：TZ 与出口所在地相同，但实际按 UTC 计时。
	missing := "offset +0000\ntz Asia/Tokyo\nlang C.UTF-8\ntzmissing"
	if st, d := evalTZ(missing, "Asia/Tokyo", "a"); st != model.CheckFail || !strings.Contains(d, "安装 tzdata") || strings.Contains(d, "slot set") {
		t.Fatalf("%s %s", st, d)
	}
	// 同时与出口所在地不一致：两件事都说明。
	if st, d := evalTZ(missing, "America/New_York", "a"); st != model.CheckFail || !strings.Contains(d, "安装 tzdata") || !strings.Contains(d, "slot set a --tz America/New_York") {
		t.Fatalf("%s %s", st, d)
	}
	// 没有出口所在地的时区时，缺少时区数据仍是未通过。
	if st, _ := evalTZ(missing, "", "a"); st != model.CheckFail {
		t.Fatal(st)
	}
	// TZ=UTC 而镜像中没有 UTC 的数据：偏移本来就是 +0000，不算问题。
	if st, d := evalTZ("offset +0000\ntz UTC\ntzmissing", "UTC", "a"); st != model.CheckPass {
		t.Fatalf("%s %s", st, d)
	}
}

func TestCheckTargets(t *testing.T) {
	links := map[string]netplan.Link{}
	for i, id := range []string{"a", "d", "c", "b"} {
		l, err := netplan.At(netip.MustParsePrefix("10.213.250.0/24"), i)
		if err != nil {
			t.Fatal(err)
		}
		links[id] = l
	}
	got := checkTargets(netip.MustParseAddr("172.30.0.1"), netip.MustParseAddr("192.168.1.1"), links, "a")
	var ips []string
	for _, x := range got {
		ips = append(ips, x.IP)
	}
	want := "172.30.0.1 192.168.1.1 172.17.0.1 169.254.169.254 10.0.0.1 " + links["b"].WorkerIP.String() + " " + links["c"].WorkerIP.String()
	if strings.Join(ips, " ") != want {
		t.Fatalf("%v\n想要 %s", ips, want)
	}
	if got[1].Label != "本机地址" {
		t.Fatal("重复的地址保留先出现的说明", got[1])
	}
}

func TestCheckScripts(t *testing.T) {
	s := netCheckScript([]checkTarget{{"172.17.0.1", "x"}})
	for _, want := range []string{"http://172.17.0.1/", "nslookup " + checkDomain + " 8.8.8.8", "nc -u -w 3 " + checkUDPTarget + " 123", "\nwait\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("缺少 %q：\n%s", want, s)
		}
	}
	r := routeCheckScript(testLink(t), []checkTarget{{"1.1.1.1", "公网"}})
	if !strings.Contains(r, "ip route get 1.1.1.1 from 10.213.250.2 iif cs0") {
		t.Fatal(r)
	}
	w := workerCheckScript("Asia/Tokyo'; rm -rf /'")
	if !strings.Contains(w, `TZ='Asia/Tokyo'\''; rm -rf /'\''' date`) {
		t.Fatal(w)
	}
	if strings.Contains(workerCheckScript(""), "want") {
		t.Fatal("没有出口时区时不应计算偏移")
	}
}

func TestCheckSummary(t *testing.T) {
	c := model.SlotCheck{Items: []model.CheckItem{{Status: model.CheckPass}, {Status: model.CheckPass}, {Status: model.CheckUnverified}}}
	if got := checkSummary(c); got != "2 项通过，1 项未验证" {
		t.Fatal(got)
	}
}
