package engine

import (
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
	"github.com/sheyestherrr/cc-cluster/internal/model"
)

func addrs(ss ...string) []netip.Addr {
	var out []netip.Addr
	for _, s := range ss {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

func TestRouteCommandsFreshGateway(t *testing.T) {
	// 监督进程清空主路由表之后的首次设置；首跳在宿主之外，要经网桥地址转发。
	net := netip.MustParsePrefix("172.20.0.0/16")
	cmds, err := routeCommands("", "eth0", net, netip.MustParseAddr("172.20.0.1"), addrs("203.0.113.10"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"ip route replace 203.0.113.10 via 172.20.0.1 dev eth0 onlink"}
	if strings.Join(cmds, ";") != strings.Join(want, ";") {
		t.Fatalf("得到 %v，期望 %v", cmds, want)
	}
}

func TestRouteCommandsOnLinkHop(t *testing.T) {
	// 首跳与网关同网段（端到端测试的情形，或首跳是宿主在出口网络上的地址）。
	net := netip.MustParsePrefix("203.0.113.0/28")
	cmds, err := routeCommands("", "eth0", net, netip.Addr{}, addrs("203.0.113.3"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) != 1 || cmds[0] != "ip route replace 203.0.113.3 dev eth0 scope link" {
		t.Fatalf("同网段首跳应直接走出口网卡: %v", cmds)
	}
}

func TestRouteCommandsRemovesEverythingElseOnEgress(t *testing.T) {
	current := strings.Join([]string{
		"default via 172.20.0.1 dev eth0",
		"172.20.0.0/16 dev eth0 proto kernel scope link src 172.20.0.2",
		"198.51.100.9 via 172.20.0.1 dev eth0 onlink",                      // 不再使用的旧首跳
		"203.0.113.10 via 172.20.0.1 dev eth0 onlink",                      // 仍在使用
		"10.213.250.8/30 dev cs2 proto kernel scope link src 10.213.250.9", // 槽位回程路由，不能动
	}, "\n")
	cmds, err := routeCommands(current, "eth0", netip.MustParsePrefix("172.20.0.0/16"), netip.MustParseAddr("172.20.0.1"), addrs("203.0.113.10"))
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmds, "\n")
	for _, want := range []string{"ip route del default dev eth0", "ip route del 172.20.0.0/16 dev eth0", "ip route del 198.51.100.9 dev eth0"} {
		if !strings.Contains(joined, want) {
			t.Errorf("缺少 %q：%v", want, cmds)
		}
	}
	if strings.Contains(joined, "cs2") || strings.Contains(joined, "10.213.250") {
		t.Errorf("不能动槽位 veth 上的路由: %v", cmds)
	}
	if strings.Contains(joined, "203.0.113.10") {
		t.Errorf("已就位的首跳路由不应被重写（会打断既有连接）: %v", cmds)
	}
}

func TestRouteCommandsAlreadyAligned(t *testing.T) {
	current := "203.0.113.3 dev eth0 scope link\n10.213.250.0/30 dev cs0 proto kernel scope link src 10.213.250.1\n"
	cmds, err := routeCommands(current, "eth0", netip.MustParsePrefix("203.0.113.0/28"), netip.Addr{}, addrs("203.0.113.3"))
	if err != nil || len(cmds) != 0 {
		t.Fatalf("已对齐时不应有任何命令: %v %v", cmds, err)
	}
}

func TestRouteCommandsFixesWrongNexthop(t *testing.T) {
	current := "203.0.113.10 via 172.20.0.9 dev eth0 onlink\n"
	cmds, _ := routeCommands(current, "eth0", netip.MustParsePrefix("172.20.0.0/16"), netip.MustParseAddr("172.20.0.1"), addrs("203.0.113.10"))
	if len(cmds) != 1 || !strings.Contains(cmds[0], "replace 203.0.113.10 via 172.20.0.1") {
		t.Fatalf("下一跳不对的路由应被改写: %v", cmds)
	}
}

func TestRouteCommandsNoHopsMeansNoEgress(t *testing.T) {
	current := "default via 172.20.0.1 dev eth0\n172.20.0.0/16 dev eth0 proto kernel scope link src 172.20.0.2\n"
	cmds, _ := routeCommands(current, "eth0", netip.MustParsePrefix("172.20.0.0/16"), netip.MustParseAddr("172.20.0.1"), nil)
	if len(cmds) != 2 {
		t.Fatalf("没有首跳时出口网卡上不应留任何路由: %v", cmds)
	}
	for _, c := range cmds {
		if !strings.HasPrefix(c, "ip route del ") {
			t.Fatalf("只应有删除命令: %v", cmds)
		}
	}
}

func TestRouteCommandsErrors(t *testing.T) {
	// internal 网络没有网关地址，够不着网段之外的首跳。
	if _, err := routeCommands("", "eth0", netip.MustParsePrefix("203.0.113.0/28"), netip.Addr{}, addrs("198.51.100.3")); err == nil {
		t.Error("够不着的首跳应报错")
	}
	if _, err := routeCommands("", "eth0", netip.MustParsePrefix("203.0.113.0/28"), netip.Addr{}, addrs("2001:db8::1")); err == nil {
		t.Error("IPv6 首跳应报错")
	}
}

func TestIfaceWithAddr(t *testing.T) {
	out := "1: lo    inet 127.0.0.1/8 scope host lo\\       valid_lft forever preferred_lft forever\n" +
		"7: eth0    inet 203.0.113.2/28 brd 203.0.113.15 scope global eth0\\       valid_lft forever preferred_lft forever\n" +
		"9: cs0    inet 10.213.250.1/30 scope global cs0\\       valid_lft forever preferred_lft forever\n"
	if got := ifaceWithAddr(out, netip.MustParseAddr("203.0.113.2")); got != "eth0" {
		t.Fatalf("应找到 eth0，得到 %q", got)
	}
	if got := ifaceWithAddr(out, netip.MustParseAddr("203.0.113.9")); got != "" {
		t.Fatalf("不存在的地址应返回空，得到 %q", got)
	}
}

func TestParseExitIP(t *testing.T) {
	cases := map[string]string{
		"198.51.100.3\n":           "198.51.100.3",
		"SEEN 198.51.100.4\n":      "198.51.100.4",
		`{"ip":"203.0.113.77"}`:    "203.0.113.77",
		"999.1.1.1 then 192.0.2.5": "192.0.2.5",
		"<html>no address</html>":  "",
		"":                         "",
		// IPv6 出口：写成规范形式；IPv4 映射的地址按 IPv4。
		"2001:DB8:0:0::7\n":                 "2001:db8::7",
		`{"ip":"2001:db8::7"}`:              "2001:db8::7",
		"::ffff:198.51.100.3":               "198.51.100.3",
		"your address: 2001:db8::8 (v6)":    "2001:db8::8",
		"a::before at 12:34:56, fe80::1 ok": "",
		"::":                                "",
	}
	for body, want := range cases {
		got, ok := parseExitIP(body)
		if got != want || ok != (want != "") {
			t.Errorf("parseExitIP(%q) = %q, %v；期望 %q", body, got, ok, want)
		}
	}
}

func TestParseExit(t *testing.T) {
	info, ok := parseExit(`{"ip": "203.0.113.77", "country": "US", "org": "AS64500 Example", "timezone": "America/Los_Angeles"}`)
	if !ok || info.IP != "203.0.113.77" || info.TZ != "America/Los_Angeles" || info.Country != "US" || info.Org != "AS64500 Example" {
		t.Errorf("JSON 应答应给出 IP、时区、国家和运营商: %+v %v", info, ok)
	}
	// 时区会写进容器的环境变量和启动脚本，写法不对的不采用，但 IP 仍然有效。
	info, ok = parseExit(`{"ip": "203.0.113.77", "timezone": "x; rm -rf /"}`)
	if !ok || info.IP != "203.0.113.77" || info.TZ != "" {
		t.Errorf("不合法的时区应被丢弃: %+v %v", info, ok)
	}
	if info, ok = parseExit("198.51.100.3\n"); !ok || info.IP != "198.51.100.3" || info.TZ != "" || !info.plain {
		t.Errorf("纯文本应答只有 IP: %+v %v", info, ok)
	}
	// ipwho.is 的写法：时区是带 id 的对象，国家给全名和代码，运营商在 connection 里。
	info, ok = parseExit(`{"ip":"203.0.113.77","success":true,"country":"United Kingdom","country_code":"GB","connection":{"asn":64500,"org":"Example Ltd","isp":"Example ISP"},"timezone":{"id":"Europe/London","utc":"+00:00"}}`)
	if !ok || info.TZ != "Europe/London" || info.Country != "GB" || info.Org != "Example Ltd" || info.plain {
		t.Errorf("ipwho.is 写法的应答没有解析对: %+v %v", info, ok)
	}
	// Cloudflare 的 trace：有 IP 和国家代码，没有时区；ts 那一行不能被当成地址。
	info, ok = parseExit("fl=123f45\nh=www.cloudflare.com\nip=203.0.113.77\nts=1763632812.345\nuag=curl/8.5.0\ncolo=LHR\nloc=GB\ntls=TLSv1.3\n")
	if !ok || info.IP != "203.0.113.77" || info.Country != "GB" || info.TZ != "" || !info.plain {
		t.Errorf("trace 应答没有解析对: %+v %v", info, ok)
	}
	info, ok = parseExit("fl=123f45\nh=www.cloudflare.com\nip=2001:db8:0::77\nts=1763632812.345\nloc=DE\n")
	if !ok || info.IP != "2001:db8::77" || info.Country != "DE" {
		t.Errorf("IPv6 出口的 trace 应答没有解析对: %+v %v", info, ok)
	}
	for _, body := range []string{`{"error": "rate limited"}`, `{"ip": "not-an-ip"}`, `{broken`, "", `{"success":false,"message":"limit"}`} {
		if info, ok = parseExit(body); ok {
			t.Errorf("parseExit(%q) 不应成功: %+v", body, info)
		}
	}
	if got := (UpResult{ExitIP: "203.0.113.77", Exit: exitInfo{Country: "US", Org: "AS64500 Example"}}).ExitSummary(); got != "203.0.113.77（US，AS64500 Example）" {
		t.Errorf("出口描述: %q", got)
	}
	if got := (UpResult{ExitIP: "203.0.113.77"}).ExitSummary(); got != "203.0.113.77" {
		t.Errorf("没有归属信息时只显示 IP: %q", got)
	}
}

func testSlot() (model.Slot, model.Identity) {
	sl := model.Slot{
		ID: "a", Gateway: "main", Landing: "home-a", Subnet: "10.213.250.8/30", UID: 1002, GID: 1002,
		Mounts: []model.Mount{{Source: "/data/proj", Target: "/work"}, {Source: "/data/ref", Target: "/ref", ReadOnly: true}},
		Env:    map[string]string{"EDITOR": "vim", "HTTPS_PROXY": "http://should-never-appear"},
		TZ:     "Asia/Shanghai", MemoryBytes: 8 << 30, CPUs: 2.5,
	}
	sl.Normalize()
	return sl, model.Identity{
		MachineID: strings.Repeat("ab", 16), Hostname: "kevin-OptiPlex-7090", MAC: "3c:2c:30:33:44:55", User: "kevin",
		DMI: map[string]string{"sys_vendor": "Dell Inc.", "product_name": "OptiPlex 7090", "bios_date": "07/12/2023", "chassis_type": "3"},
	}
}

func testParams() workerParams {
	sl, ident := testSlot()
	return workerParams{Image: "img:1", Slot: sl, Ident: ident, TZ: sl.TZ, Lang: model.DefaultLang, HomeDir: "/d/slots/a/home", Labels: map[string]string{"k": "v"}}
}

func TestWorkerSpecIsolation(t *testing.T) {
	spec := workerSpec(testParams())
	hc := spec.HostConfig

	if hc.NetworkMode != "none" {
		t.Fatalf("worker 必须以无网络启动: %q", hc.NetworkMode)
	}
	if len(hc.CapDrop) != 1 || hc.CapDrop[0] != "ALL" || len(hc.CapAdd) != 0 {
		t.Fatalf("worker 不应有任何能力: drop=%v add=%v", hc.CapDrop, hc.CapAdd)
	}
	if len(hc.SecurityOpt) != 1 || hc.SecurityOpt[0] != "no-new-privileges" {
		t.Fatal("worker 必须禁止提权")
	}
	if hc.CgroupnsMode != "private" {
		t.Fatal("worker 必须使用私有的 cgroup 命名空间")
	}
	if len(hc.Devices) != 0 || hc.PidMode != "" {
		t.Fatal("worker 不应有设备或共享 PID 命名空间")
	}
	if spec.User != "1002:1002" || spec.Hostname != "kevin-OptiPlex-7090" || spec.WorkingDir != "/home/kevin" {
		t.Fatalf("用户、hostname 或工作目录不对: %s %s %s", spec.User, spec.Hostname, spec.WorkingDir)
	}
	if len(hc.ExtraHosts) != 1 || hc.ExtraHosts[0] != "kevin-OptiPlex-7090:127.0.1.1" {
		t.Fatalf("主机名应解析到 127.0.1.1: %v", hc.ExtraHosts)
	}
	if hc.Sysctls["net.ipv6.conf.all.disable_ipv6"] != "1" {
		t.Fatal("worker 必须关闭 IPv6")
	}
	if len(hc.DNS) != 1 || hc.DNS[0] != workerDNS || len(hc.DNSSearch) != 1 || hc.DNSSearch[0] != "." {
		t.Fatalf("Docker 生成的 resolv.conf 不应带宿主的 search 域: %v %v", hc.DNS, hc.DNSSearch)
	}
	if hc.Memory != 8<<30 || hc.NanoCPUs != 2_500_000_000 || hc.PidsLimit != model.DefaultPidsLimit {
		t.Fatalf("资源限额不对: %d %d %d", hc.Memory, hc.NanoCPUs, hc.PidsLimit)
	}

	env := strings.Join(spec.Env, "\n")
	if strings.Contains(strings.ToLower(env), "proxy") {
		t.Fatalf("worker 环境里不允许出现任何代理变量:\n%s", env)
	}
	for _, want := range []string{"HOME=/home/kevin", "USER=kevin", "EDITOR=vim", "TZ=Asia/Shanghai", "LANG=en_US.UTF-8"} {
		if !strings.Contains(env, want) {
			t.Errorf("环境变量缺少 %s", want)
		}
	}

	binds := strings.Join(hc.Binds, "\n")
	for _, want := range []string{"/d/slots/a/home:/home/kevin", "/data/proj:/work", "/data/ref:/ref:ro"} {
		if !strings.Contains(binds, want) {
			t.Errorf("挂载缺少 %s", want)
		}
	}
	// 身份文件写进容器自己的文件层，不走挂载：挂载会在容器内的 mountinfo 里带出宿主路径。
	for _, never := range []string{"docker.sock", "/etc/passwd", "/etc/machine-id", "/proc/cpuinfo", dmiPath} {
		if strings.Contains(binds, never) {
			t.Errorf("默认不应有挂载 %s", never)
		}
	}

	masked := strings.Join(hc.MaskedPaths, "\n")
	if !strings.Contains(masked, dmiPath) {
		t.Fatal("默认必须遮蔽 DMI 信息")
	}
	if !strings.Contains(masked, "/proc/kcore") || !strings.Contains(masked, "/sys/firmware") {
		t.Fatal("给出 MaskedPaths 会替换 Docker 的默认列表，默认项必须一并带上")
	}
}

func TestWorkerSpecHardwareOverrides(t *testing.T) {
	p := testParams()
	p.DMIDir, p.CPUInfo, p.MemInfo = "/d/slots/a/etc/dmi", "/d/slots/a/etc/cpuinfo", "/d/slots/a/etc/meminfo"
	hc := workerSpec(p).HostConfig
	binds := strings.Join(hc.Binds, "\n")
	for _, want := range []string{"/d/slots/a/etc/dmi:" + dmiPath + ":ro", "/d/slots/a/etc/cpuinfo:/proc/cpuinfo:ro", "/d/slots/a/etc/meminfo:/proc/meminfo:ro"} {
		if !strings.Contains(binds, want) {
			t.Errorf("挂载缺少 %s", want)
		}
	}
	// 遮蔽在挂载之后生效，留在列表里会把覆盖的内容再遮掉。
	if strings.Contains(strings.Join(hc.MaskedPaths, "\n"), dmiPath) {
		t.Fatal("覆盖 DMI 时不能同时遮蔽它")
	}
	if hc.CpusetCpus != "" || strings.Contains(binds, "/sys/devices/system/cpu/") {
		t.Fatal("没有给出核数时不应绑核，也不应覆盖 /sys 里的核范围")
	}

	// 只盖 /proc/cpuinfo 时，nproc 和 /sys 里仍是宿主的核数：还要绑核并盖住核范围。
	p.CPUOnline, p.FakeCPUs = "/d/slots/a/etc/cpu-online", 4
	hc = workerSpec(p).HostConfig
	binds = strings.Join(hc.Binds, "\n")
	if hc.CpusetCpus != "0-3" {
		t.Fatalf("应绑到前 4 个核: %q", hc.CpusetCpus)
	}
	for _, f := range []string{"online", "possible", "present"} {
		if want := "/d/slots/a/etc/cpu-online:/sys/devices/system/cpu/" + f + ":ro"; !strings.Contains(binds, want) {
			t.Errorf("挂载缺少 %s", want)
		}
	}
	if strings.Contains(binds, "/proc/stat") {
		t.Error("/proc/stat 是动态的，不应被静态文件盖住")
	}
	if cpuRange(1) != "0" || cpuRange(2) != "0-1" {
		t.Errorf("核范围的写法不对: %q %q", cpuRange(1), cpuRange(2))
	}
}

func TestBuildExitReport(t *testing.T) {
	const ip = "203.0.113.77"
	coffee := `{"ip": "203.0.113.77", "cidr": "203.0.113.0/24", "is_datacenter": true, "isResidential": false, "isBroadcast": null,
		"is_vpn": false, "is_proxy": true, "is_tor": false, "is_crawler": false, "is_abuser": true, "is_mobile": false,
		"company_type": "hosting", "company_name": "Example\u001b[31m Hosting", "abuser_score": "0.02 (Elevated)", "asn": 64500,
		"asOrganization": "EXAMPLE LTD", "country": "United Kingdom", "countryCode": "gb", "region": "England", "city": "London",
		"timezone": "Europe/London", "asn_kind": "hosting", "trust_score": 47}`
	meow := `{"ip": "203.0.113.77", "success": true,
		"api4": {"ip2location": {"usage_type": "DCH", "fraud_score": 12, "proxy": {"is_data_center": true, "is_vpn": false, "is_tor": false,
			"is_public_proxy": false, "is_web_proxy": false, "is_residential_proxy": false, "is_spammer": false, "is_botnet": false, "is_scanner": false}}},
		"minfraud": {"anonymizer": {"is_anonymous": null, "is_anonymous_vpn": null, "is_hosting_provider": null, "is_public_proxy": null,
			"is_residential_proxy": null, "is_tor_exit_node": null},
			"location": {"time_zone": "Europe/London"},
			"traits": {"user_type": "hosting", "connection_type": "Corporate", "static_ip_score": 8.1, "user_count": 179}},
		"risk_assessment": {"ipapi": {"hosting": true, "mobile": false, "proxy": false}, "scamalytics": {"error": "login_required", "restricted": true}},
		"core_data": {"asn": "AS64500", "as_name": "Example", "country": "United Kingdom", "country_code": "GB"}}`
	r, err := buildExitReport(ip, coffee, meow)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.Sources, " ") != "ip.net.coffee meowvps.com" {
		t.Errorf("来源: %v", r.Sources)
	}
	if r.CountryCode != "GB" || r.City != "London" || r.Timezone != "Europe/London" || r.ASN != 64500 || r.TrustScore == nil || *r.TrustScore != 47 {
		t.Errorf("ip.net.coffee 的字段没有解析对: %+v", r)
	}
	if r.UsageType != "DCH" || r.UserType != "hosting" || r.FraudScore == nil || *r.FraudScore != 12 || r.UserCount == nil || *r.UserCount != 179 || r.StaticIPScore == nil {
		t.Errorf("汇总接口的字段没有解析对: %+v", r)
	}
	// 文字会显示在终端和网页上，控制字符要去掉。
	if strings.ContainsRune(r.Company, 0x1b) {
		t.Errorf("公司名里的控制字符应被去掉: %q", r.Company)
	}
	// 各家的判断分开记：机房三家都命中；代理只有一家命中、三家给出了判断（MaxMind 是 null，不算）；
	// 没有任何一家命中的不列出。
	got := map[string]string{}
	for _, f := range r.Flags {
		got[f.Name] = fmt.Sprintf("%s %d", strings.Join(f.By, "+"), f.Of)
	}
	want := map[string]string{"机房": "ip.net.coffee+IP2Location+ip-api 3", "代理": "ip.net.coffee 3", "滥用": "ip.net.coffee 2"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("标记: %v，期望 %v", got, want)
	}
	if s := ExitReportSummary(r); !strings.Contains(s, "信任分 47") || !strings.Contains(s, "欺诈分 12") || !strings.Contains(s, "机房 3/3") || !strings.Contains(s, "代理 1/3") {
		t.Errorf("一行描述: %q", s)
	}

	// ip.net.coffee 按网段缓存：答回来的是同一个 /24 里的邻居时，网段包含所问的地址就算数；别的网段的不算。
	neighbor := strings.Replace(coffee, `"ip": "203.0.113.77"`, `"ip": "203.0.113.233"`, 1)
	if r, err := buildExitReport(ip, neighbor, ""); err != nil || len(r.Sources) != 1 || r.IP != ip {
		t.Errorf("同网段邻居的应答应被接受: %+v %v", r, err)
	}
	if _, err := buildExitReport("198.51.100.9", neighbor, ""); err == nil {
		t.Error("别的网段的应答不应被接受")
	}

	// 只有一个接口应答时也成立；针对别的地址的应答、不是 JSON 的应答不算数。
	r, err = buildExitReport(ip, "<html>blocked</html>", meow)
	if err != nil || len(r.Sources) != 1 || r.Country != "United Kingdom" || r.TrustScore != nil {
		t.Errorf("只有汇总接口时: %+v %v", r, err)
	}
	if _, err := buildExitReport("198.51.100.78", coffee, meow); err == nil {
		t.Error("针对别的地址的应答应被拒绝")
	}
	r, err = buildExitReport(ip, `{"ip":"203.0.113.77","timezone":"x; rm -rf /","is_datacenter":false}`, "")
	if err != nil || r.Timezone != "" || r.TrustScore != nil || len(r.Flags) != 0 || r.Flags == nil {
		t.Errorf("最小应答: %+v %v", r, err)
	}
	if s := ExitReportSummary(r); !strings.Contains(s, "无不利标记") {
		t.Errorf("没有标记时的描述: %q", s)
	}
}

// 登录 shell 读过会重设 PATH 的 /etc/profile 之后，profile 片段要把 HOME 下的程序目录补回最前面，且不重复添加。
func TestProfilePathScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("没有 sh")
	}
	for _, tc := range []struct{ name, path, want string }{
		{"被重设过", "/usr/local/bin:/usr/bin:/bin", "/home/kevin/.local/bin:/usr/local/bin:/usr/bin:/bin"},
		{"已经在里面", "/usr/bin:/home/kevin/.local/bin:/bin", "/usr/bin:/home/kevin/.local/bin:/bin"},
	} {
		cmd := exec.Command(sh, "-c", profilePathScript+`printf %s "$PATH"`)
		cmd.Env = []string{"HOME=/home/kevin", "PATH=" + tc.path}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s：%v", tc.name, err)
		}
		if string(out) != tc.want {
			t.Errorf("%s：PATH = %q，期望 %q", tc.name, out, tc.want)
		}
	}
}

func TestWorkerDigestTracksChanges(t *testing.T) {
	p := testParams()
	a := workerDigest(workerSpec(p), p.Ident, nil)
	if a != workerDigest(workerSpec(p), p.Ident, nil) {
		t.Fatal("相同输入应得到相同摘要")
	}
	q := p
	q.Slot.Mounts = q.Slot.Mounts[:1]
	if a == workerDigest(workerSpec(q), q.Ident, nil) {
		t.Fatal("挂载变化必须改变摘要")
	}
	q = p
	q.Ident.MachineID = strings.Repeat("cd", 16)
	if a == workerDigest(workerSpec(q), q.Ident, nil) {
		t.Fatal("machine-id 不在容器规格里，但写进了容器，也必须改变摘要")
	}
	if a != workerDigest(workerSpec(p), p.Ident, map[string][]byte{}) {
		t.Fatal("没有额外文件时摘要不应变化：否则已有的 worker 会被无故要求重建")
	}
	if a == workerDigest(workerSpec(p), p.Ident, map[string][]byte{"etc/x": []byte("1")}) {
		t.Fatal("写进容器的额外文件必须改变摘要")
	}
}

// 参照值是 v0.0.8 的代码对 testParams 算出的摘要，即 v0.0.8 创建的 worker 记下的标签。
// legacyWorkerDigest 必须与之相同，否则这些容器升级后被要求重建。
func TestLegacyWorkerDigest(t *testing.T) {
	p := testParams()
	if got := legacyWorkerDigest(p, p.Ident, nil); got != "092eade6261882ac5a3b9a21e53d075a" {
		t.Fatalf("与 v0.0.8 的摘要不同: %s", got)
	}
	if got := legacyWorkerDigest(p, p.Ident, map[string][]byte{"etc/x": []byte("1")}); got != "157ccadba508d0e3ad5dce0d2d2a968e" {
		t.Fatalf("带附加文件时与 v0.0.8 的摘要不同: %s", got)
	}
	spec, digest := workerSpecDigest(p, p.Ident, nil)
	if len(spec.HostConfig.Tmpfs) != 0 {
		t.Fatalf("/tmp、/var/tmp 应使用镜像自带的目录，不再是 tmpfs: %v", spec.HostConfig.Tmpfs)
	}
	if digest == legacyWorkerDigest(p, p.Ident, nil) {
		t.Fatal("新旧规格的摘要应当不同")
	}
}

func TestWorkerDigestGitReadOnly(t *testing.T) {
	p := testParams()
	_, plain := workerSpecDigest(p, p.Ident, nil)
	p.Labels = map[string]string{"k": "v", labelGitReadOnly: "1"}
	p.GitDirs = []model.Mount{{Source: "/data/proj/.git", Target: "/work/.git", ReadOnly: true}}
	spec, on := workerSpecDigest(p, p.Ident, nil)
	if on == plain {
		t.Fatal("开关改变必须改变摘要")
	}
	if m := spec.HostConfig.Mounts; len(m) != 1 || m[0] != (dockerapi.Mount{Type: "bind", Source: "/data/proj/.git", Target: "/work/.git", ReadOnly: true}) {
		t.Fatalf(".git 应以只读的 bind 挂载（Mounts，不是 Binds）: %+v", m)
	}
	if strings.Contains(strings.Join(spec.HostConfig.Binds, " "), ".git") {
		t.Fatalf(".git 不应出现在 Binds 中（挂载源不存在时 Docker 会建出空目录）: %v", spec.HostConfig.Binds)
	}
	p.GitDirs = append(p.GitDirs, model.Mount{Source: "/data/proj/sub/.git", Target: "/work/sub/.git", ReadOnly: true})
	if _, d := workerSpecDigest(p, p.Ident, nil); d != on {
		t.Fatal("摘要不应随具体挂载了哪些 .git 变化：新建或删除仓库不应让槽位要求重建")
	}
	p.GitDirs = nil
	if _, d := workerSpecDigest(p, p.Ident, nil); d != on {
		t.Fatal("没有 .git 时摘要与有时相同")
	}
}

func TestGitDirs(t *testing.T) {
	root := t.TempDir()
	mk := func(p string) {
		if err := os.MkdirAll(filepath.Join(root, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p string) {
		if err := os.WriteFile(filepath.Join(root, p), []byte("gitdir: /elsewhere\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("proj/.git")      // 挂载的目录本身
	mk("proj/a/.git")    // 下一级的仓库
	mk("proj/b")         // 工作树：.git 是文件
	write("proj/b/.git") //
	mk("proj/c/d/.git")  // 更深的层级不处理
	mk("proj/e")         // .git 是符号链接，不处理
	if err := os.Symlink(filepath.Join(root, "proj/a/.git"), filepath.Join(root, "proj/e/.git")); err != nil {
		t.Fatal(err)
	}
	mk("proj/f/.git") // 由另一个挂载提供的位置
	mk("other/.git")
	mk("ro/.git") // 只读的挂载
	mk("ro/x/.git")
	mk("plain/x") // 不是仓库

	mounts := []model.Mount{
		{Source: filepath.Join(root, "proj"), Target: "/w"},
		{Source: filepath.Join(root, "other"), Target: "/w/f"},
		{Source: filepath.Join(root, "ro"), Target: "/r", ReadOnly: true},
		{Source: filepath.Join(root, "plain"), Target: "/p"},
		{Source: filepath.Join(root, "proj", "a"), Target: "/w/a"}, // 与第一个挂载重叠
	}
	got := map[string]string{}
	for _, g := range gitDirs(mounts) {
		if !g.ReadOnly {
			t.Errorf("%s 应只读", g.Target)
		}
		if _, dup := got[g.Target]; dup {
			t.Errorf("%s 重复", g.Target)
		}
		rel, _ := filepath.Rel(root, g.Source)
		got[g.Target] = rel
	}
	want := map[string]string{
		"/w/.git":   "proj/.git",
		"/w/b/.git": "proj/b/.git",
		"/w/f/.git": "other/.git",
		"/w/a/.git": "proj/a/.git",
	}
	if len(got) != len(want) {
		t.Fatalf("得到 %v，应为 %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s 应来自 %s，得到 %q（全部：%v）", k, v, got[k], got)
		}
	}
	key := gitDirsKey(gitDirs(mounts))
	if key != gitDirsKey(gitDirs(mounts)) {
		t.Fatal("相同的一组 .git 应得到相同的摘要")
	}
	mk("proj/g/.git")
	if gitDirsKey(gitDirs(mounts)) == key {
		t.Fatal("新建仓库后摘要应改变：要求重建 worker 时据此重建")
	}
}

func TestMergePasswdAndGroup(t *testing.T) {
	sl, ident := testSlot()
	base := "root:x:0:0:root:/root:/bin/bash\ndaemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin\nnode:x:1002:1002::/home/node:/bin/bash\nkevin:x:1500:1500::/home/old:/bin/sh\n"
	pw := string(mergePasswd([]byte(base), ident, sl))
	if !strings.HasSuffix(pw, "kevin:x:1002:1002:Kevin:/home/kevin:/bin/bash\n") || !strings.HasPrefix(pw, "root:x:0:0:") || !strings.Contains(pw, "daemon:x:1:1:") {
		t.Fatalf("passwd 内容不对:\n%s", pw)
	}
	if strings.Contains(pw, "node:") || strings.Contains(pw, "/home/old") {
		t.Fatalf("同 UID 或同名的旧条目应被去掉:\n%s", pw)
	}
	if got := string(mergePasswd(nil, ident, sl)); !strings.HasPrefix(got, "root:x:0:0:") || !strings.Contains(got, "kevin:x:1002:1002:") {
		t.Fatalf("镜像没有 passwd 时应从最小内容开始:\n%s", got)
	}

	gr := string(mergeGroup([]byte("root:x:0:\nusers:x:100:\nkevin:x:1500:\n"), ident, sl))
	if gr != "root:x:0:\nusers:x:100:\nkevin:x:1002:\n" {
		t.Fatalf("group 内容不对:\n%s", gr)
	}
	if gr := string(mergeGroup([]byte("root:x:0:\nstaff:x:1002:\n"), ident, sl)); gr != "root:x:0:\nstaff:x:1002:\n" {
		t.Fatalf("已有同 GID 的组时应沿用:\n%s", gr)
	}
}

func TestLimitCPUInfo(t *testing.T) {
	block := func(i int) string {
		return "processor\t: " + strconv.Itoa(i) + "\nmodel name\t: Intel(R) Xeon(R)\nsiblings\t: 48\ncore id\t\t: " + strconv.Itoa(i) + "\ncpu cores\t: 24"
	}
	real := block(0) + "\n\n" + block(1) + "\n\n" + block(2) + "\n\n" + block(3) + "\n\n"
	got := string(limitCPUInfo([]byte(real), 2))
	if strings.Count(got, "processor\t:") != 2 || strings.Contains(got, ": 48") || strings.Contains(got, ": 24") {
		t.Fatalf("应只剩 2 个处理器且核数字段一致:\n%s", got)
	}
	if !strings.Contains(got, "siblings\t: 2\n") || !strings.Contains(got, "cpu cores\t: 2") || !strings.Contains(got, "model name\t: Intel(R) Xeon(R)") {
		t.Fatalf("字段改写不对:\n%s", got)
	}
	if n := strings.Count(string(limitCPUInfo([]byte(real), 99)), "processor\t:"); n != 4 {
		t.Fatalf("限额超过实际核数时保持原样，得到 %d", n)
	}
}

func TestLimitMemInfo(t *testing.T) {
	real := "MemTotal:       16000000 kB\nMemFree:         8000000 kB\nHugePages_Total:       0\nHugepagesize:       2048 kB\n"
	got := string(limitMemInfo([]byte(real), 4000000*1024))
	for _, want := range []string{"MemTotal:        4000000 kB", "MemFree:         2000000 kB", "HugePages_Total:       0", "Hugepagesize:       2048 kB"} {
		if !strings.Contains(got, want) {
			t.Errorf("缺少 %q:\n%s", want, got)
		}
	}
	if string(limitMemInfo([]byte(real), 32000000*1024)) != real {
		t.Fatal("限额不小于实际总量时保持原样")
	}
}

func TestDMIFiles(t *testing.T) {
	_, ident := testSlot()
	files := dmiFiles(ident.DMI)
	if string(files["sys_vendor"]) != "Dell Inc.\n" || string(files["product_name"]) != "OptiPlex 7090\n" {
		t.Fatalf("字段内容不对: %q", files["sys_vendor"])
	}
	if !strings.HasPrefix(string(files["modalias"]), "dmi:bvn") || !strings.Contains(string(files["modalias"]), ":svnDellInc.:pnOptiPlex7090:") {
		t.Fatalf("modalias 不对: %s", files["modalias"])
	}
	if string(files["uevent"]) != "MODALIAS="+string(files["modalias"]) {
		t.Fatal("uevent 应与 modalias 一致")
	}
}
