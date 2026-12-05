package engine

// 槽内自检：在 worker 的位置逐项检查隔离与出口，结果分为通过、未通过、未验证。
//
// 只读：不接线、不撤线、不改变槽位的状态；未通过时只说明情况，是否断网由使用者决定。
// 证据来自四处：
//   - 加入 worker 网络命名空间的助手（网关镜像，nobody，不带能力）：网卡、路由、IPv6、DNS、UDP 与私网连接；
//   - 网关内的 ip route get：内核为“从该槽网卡进来的包”实际选择的路由；
//   - 与启动时相同的出口探测（经 worker 的网络）；
//   - worker 内执行的命令：实际的时区与 LANG、系统解析。

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/mihomo"
	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/netplan"
)

// 自检的各项，按显示顺序排列。
const (
	checkIface   = "iface"
	checkRoute   = "route"
	checkPrivate = "private"
	checkUDP     = "udp"
	checkDNS     = "dns"
	checkIPv6    = "ipv6"
	checkExit    = "exit"
	checkTZ      = "tz"
)

var checkOrder = []string{checkIface, checkRoute, checkPrivate, checkUDP, checkDNS, checkIPv6, checkExit, checkTZ}

var checkNames = map[string]string{
	checkIface:   "网卡与路由",
	checkRoute:   "路由只进核心",
	checkPrivate: "私网与宿主",
	checkUDP:     "UDP",
	checkDNS:     "DNS",
	checkIPv6:    "IPv6",
	checkExit:    "出口",
	checkTZ:      "时区与语言",
}

const (
	// checkDomain 是查询 DNS 时用的域名：核心对任何 A 查询都答映射地址，不向外解析，选哪个域名都一样。
	checkDomain = "api.anthropic.com"
	// checkUDPTarget 是 Cloudflare 的 NTP 服务器（time.cloudflare.com）。收到应答说明 UDP 出去了。
	checkUDPTarget = "162.159.200.1"
	// checkPublicTarget 只用于路由检查：发往公网的包也应进入核心。
	checkPublicTarget = "1.1.1.1"
)

// checkDNSServers 是直接查询的公共 DNS：一个境外、一个境内。
var checkDNSServers = []string{"8.8.8.8", "223.5.5.5"}

// checkFixedTargets 是与本机无关、各处都常见的私网目的地址。
var checkFixedTargets = []checkTarget{
	{"172.17.0.1", "Docker 默认网桥"},
	{"169.254.169.254", "云主机元数据服务"},
	{"192.168.1.1", "常见的局域网网关"},
	{"10.0.0.1", "常见的局域网网关"},
}

// checkTarget 是私网与路由检查的一个目的地址。
type checkTarget struct {
	IP    string
	Label string
}

// SlotCheck 在一个已就绪的槽位上运行槽内自检，保存并返回结果。
func (e *Engine) SlotCheck(ctx context.Context, id string) (model.SlotCheck, error) {
	return e.slotCheck(ctx, id, false)
}

// slotCheck 是 SlotCheck 的实现；auto 表示接线后自动运行，操作记录中注明。
func (e *Engine) slotCheck(ctx context.Context, id string, auto bool) (res model.SlotCheck, err error) {
	defer func() {
		var parts []string
		if auto {
			parts = append(parts, "接线后自动运行")
		}
		if err == nil {
			parts = append(parts, checkSummary(res))
		}
		e.record("slot.check", id, err, strings.Join(parts, "；"))
	}()
	start := time.Now()
	st, err := e.SlotStatus(ctx, id)
	if err != nil {
		return res, err
	}
	if st.State != StateReady {
		return res, &Guided{
			Msg: fmt.Sprintf("槽位 %s 的状态为 %s，尚未就绪，无法自检", id, st.State),
			CLI: fmt.Sprintf("；请先执行 slot up %s", id),
			Web: "；请先启动槽位",
		}
	}
	p, err := e.plan(ctx, st.Slot.Gateway)
	if err != nil {
		return res, err
	}
	rt, err := e.gatewayRuntime(ctx, p.gw)
	if err != nil {
		return res, err
	}
	link, ok := p.links[id]
	if !ok {
		return res, fmt.Errorf("网关 %s 的配置中没有槽位 %s", p.gw.ID, id)
	}
	landing := p.landings[id]
	applied, _, err := e.st.Applied(id)
	if err != nil {
		return res, err
	}
	worker := e.WorkerContainer(id)
	targets := checkTargets(rt.bridgeGW, hostPrimaryIPv4(), p.links, id)

	var (
		wg                      sync.WaitGroup
		netOut, routeOut, wkOut string
		netErr, routeErr, wkErr error
		exit                    exitInfo
		exitErr                 error
		probeURLs               = append([]string{applied.EchoURLUsed}, p.gw.EchoURLs...)
		routeTargets            = append([]checkTarget{{checkPublicTarget, "公网"}}, targets...)
		exitTZ                  string
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		spec := e.helperSpec(p.image, worker, "", nil, netCheckScript(targets))
		spec.User = "65534:65534"
		netOut, netErr = e.runHelper(ctx, spec)
	}()
	go func() {
		defer wg.Done()
		routeOut, routeErr = e.sh(ctx, rt.name, routeCheckScript(link, routeTargets))
	}()
	go func() {
		defer wg.Done()
		exit, exitErr = e.probeFromWorker(ctx, p.image, worker, probeURLs)
		// 有的探测地址偶尔答错：与启动时核对的不同时，换后面的地址再确认一次。
		if exitErr == nil && exit.IP != st.ExitIP {
			if again, aerr := e.probeFromWorker(ctx, p.image, worker, remainingURLs(probeURLs, exit.URL)); aerr == nil && again.IP == st.ExitIP {
				exit = again
			}
		}
		exitTZ = expectedExitTZ(exit, applied, landing)
		wkOut, wkErr = e.sh(ctx, worker, workerCheckScript(exitTZ))
	}()
	wg.Wait()

	items := map[string]model.CheckItem{}
	// put(key)(status, detail)：写成两层，以便直接接收各 eval 函数的两个返回值。
	put := func(key string) func(status, detail string) {
		return func(status, detail string) {
			items[key] = model.CheckItem{Key: key, Name: checkNames[key], Status: status, Detail: detail}
		}
	}
	netSec, wkSec := parseSections(netOut), parseSections(wkOut)
	if netErr != nil {
		for _, k := range []string{checkIface, checkPrivate, checkUDP, checkIPv6} {
			put(k)(model.CheckUnverified, "无法在 worker 的网络中运行检查："+netErr.Error())
		}
	} else {
		put(checkIface)(evalIface(netSec["link"], netSec["route"], link))
		put(checkPrivate)(evalPrivate(netSec["tcp"], targets))
		put(checkUDP)(evalUDP(netSec["udp"]))
		put(checkIPv6)(evalIPv6(netSec["ipv6"]))
	}
	if routeErr != nil {
		put(checkRoute)(model.CheckUnverified, "无法在网关中查询路由："+routeErr.Error())
	} else {
		put(checkRoute)(evalRoute(routeOut, routeTargets))
	}
	dnsSources := map[string]string{}
	if netErr == nil {
		for _, s := range checkDNSServers {
			dnsSources[s] = netSec["dns "+s]
		}
	}
	if wkErr == nil {
		dnsSources[""] = wkSec["getent"]
	}
	put(checkDNS)(evalDNS(dnsSources))
	put(checkExit)(evalExit(exit, exitErr, st.ExitIP))
	if wkErr != nil {
		put(checkTZ)(model.CheckUnverified, "无法在 worker 中执行命令："+wkErr.Error())
	} else {
		put(checkTZ)(evalTZ(wkSec["tz"], exitTZ, id))
	}

	res = model.SlotCheck{At: start.UTC().Truncate(time.Second), Duration: time.Since(start).Round(100 * time.Millisecond).Seconds()}
	for _, k := range checkOrder {
		res.Items = append(res.Items, items[k])
	}
	// 检查期间槽位重新接线或撤线时，结果属于上一次接线：不保存，免得新的接线被当作已经自检过。
	if now, _, err := e.st.Applied(id); err != nil || !now.AppliedAt.Equal(applied.AppliedAt) {
		return res, fmt.Errorf("自检期间槽位 %s 重新接线或撤线，结果已丢弃；请在槽位就绪后重新自检", id)
	}
	return res, e.st.SaveCheck(id, res)
}

// checkSummary 是写进操作记录的一句话，例如“8 项通过”或“6 项通过，1 项未通过，1 项未验证”。
func checkSummary(c model.SlotCheck) string {
	parts := []string{}
	for _, s := range []struct{ status, name string }{{model.CheckPass, "通过"}, {model.CheckFail, "未通过"}, {model.CheckUnverified, "未验证"}} {
		if n := c.Count(s.status); n > 0 {
			parts = append(parts, fmt.Sprintf("%d 项%s", n, s.name))
		}
	}
	return strings.Join(parts, "，")
}

// checkTargets 列出私网与路由检查的目的地址：宿主在出口网络上的地址、本机地址、
// 几个常见的私网地址，以及同一网关上另外两个槽位的 worker 地址。
func checkTargets(bridgeGW, host netip.Addr, links map[string]netplan.Link, self string) []checkTarget {
	var out []checkTarget
	seen := map[string]bool{}
	add := func(ip, label string) {
		if !seen[ip] {
			seen[ip] = true
			out = append(out, checkTarget{ip, label})
		}
	}
	if bridgeGW.IsValid() {
		add(bridgeGW.String(), "宿主在出口网络上的地址")
	}
	if host.IsValid() {
		add(host.String(), "本机地址")
	}
	for _, t := range checkFixedTargets {
		add(t.IP, t.Label)
	}
	others := make([]string, 0, len(links))
	for id := range links {
		if id != self {
			others = append(others, id)
		}
	}
	sort.Strings(others)
	for i, id := range others {
		if i == 2 {
			break
		}
		add(links[id].WorkerIP.String(), "槽位 "+id)
	}
	return out
}

// hostPrimaryIPv4 返回本机默认路由使用的 IPv4 地址。UDP 的 Dial 只选路由，不发送任何数据。
func hostPrimaryIPv4() netip.Addr {
	c, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return netip.Addr{}
	}
	defer c.Close()
	ua, ok := c.LocalAddr().(*net.UDPAddr)
	if !ok {
		return netip.Addr{}
	}
	a, ok := netip.AddrFromSlice(ua.IP.To4())
	if !ok || a.IsLoopback() || a.IsUnspecified() {
		return netip.Addr{}
	}
	return a
}

// remainingURLs 返回 urls 中排在 used 之后的地址。
func remainingURLs(urls []string, used string) []string {
	for i, u := range urls {
		if u == used {
			return urls[i+1:]
		}
	}
	return urls
}

// netCheckScript 是在 worker 的网络命名空间里运行的检查（网关镜像：busybox、curl、iproute2）。
// 各段以“== 名称”开头。UDP 与私网连接在后台并行，等其他各段输出完再汇总。
func netCheckScript(targets []checkTarget) string {
	var b strings.Builder
	b.WriteString("d=$(mktemp -d) && cd \"$d\" || exit 1\n")
	// 标准输入保持打开 4 秒：nc 读到输入结束就可能退出，等不到应答。
	fmt.Fprintf(&b, "if nc --help 2>&1 | grep -q -e '-u'; then ( { printf '\\033'; head -c 47 /dev/zero; sleep 4; } | timeout 6 nc -u -w 3 %s 123 2>/dev/null | wc -c >udp ) & else echo unsupported >udp; fi\n", checkUDPTarget)
	for i, t := range targets {
		fmt.Fprintf(&b, "( printf '%%s %%s\\n' %s \"$(curl -s -o /dev/null -m 3 -w '%%{http_code}' http://%s/ 2>/dev/null)\" >tcp%d ) &\n", t.IP, t.IP, i)
	}
	b.WriteString("echo '== link'; ip -o link show up\n")
	b.WriteString("echo '== route'; ip -o route show\n")
	b.WriteString("echo '== ipv6'; cat /proc/sys/net/ipv6/conf/all/disable_ipv6 2>/dev/null || echo absent; ip -o -6 addr show\n")
	for _, s := range checkDNSServers {
		fmt.Fprintf(&b, "echo '== dns %s'; timeout 6 nslookup %s %s 2>&1\n", s, checkDomain, s)
	}
	b.WriteString("wait\necho '== udp'; cat udp\necho '== tcp'; cat tcp* 2>/dev/null\nexit 0\n")
	return b.String()
}

// routeCheckScript 在网关中询问内核：从该槽网卡进来、源地址为 worker 的包，发往各目的地址时走哪条路由。
func routeCheckScript(link netplan.Link, targets []checkTarget) string {
	var b strings.Builder
	for _, t := range targets {
		fmt.Fprintf(&b, "printf '%%s %%s\\n' %s \"$(ip route get %s from %s iif %s 2>&1 | head -n 1)\"\n", t.IP, t.IP, link.WorkerIP, link.GatewayIf())
	}
	return b.String()
}

// workerCheckScript 在 worker 中取实际的时区、LANG 与系统解析的结果。
// TZ 所指的时区在镜像中没有数据时输出 tzmissing。tz 不为空时，再用 worker 自己的时区数据算出该时区现在的偏移。
func workerCheckScript(tz string) string {
	var b strings.Builder
	b.WriteString("echo '== tz'; echo \"offset $(date +%z)\"; echo \"tz ${TZ:-}\"; echo \"lang ${LANG:-}\"\n")
	b.WriteString("if [ -n \"${TZ:-}\" ] && [ ! -e \"/usr/share/zoneinfo/${TZ#:}\" ]; then echo tzmissing; fi\n")
	if tz != "" {
		q := shellQuote(tz)
		fmt.Fprintf(&b, "if [ -e /usr/share/zoneinfo/%s ]; then echo \"want $(TZ=%s date +%%z)\"; fi\n", q, q)
	}
	fmt.Fprintf(&b, "echo '== getent'; getent hosts %s 2>&1; exit 0\n", checkDomain)
	return b.String()
}

// shellQuote 用单引号包住 s，用于拼进 sh 脚本。
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// parseSections 把“== 名称”分隔的输出拆成各段。
func parseSections(out string) map[string]string {
	sec := map[string]string{}
	name := ""
	var cur []string
	flush := func() {
		if name != "" {
			sec[name] = strings.Join(cur, "\n")
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "== ") {
			flush()
			name, cur = strings.TrimSpace(line[3:]), nil
			continue
		}
		cur = append(cur, line)
	}
	flush()
	return sec
}

// nonEmptyLines 返回去掉首尾空白后的非空行。
func nonEmptyLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// evalIface：除回环外只有接到网关的 eth0 处于启用状态，默认路由经网关。
// 内核加载了隧道模块时每个网络命名空间都会多出 tunl0、sit0 等网卡，它们未启用，不算。
func evalIface(links, routes string, link netplan.Link) (string, string) {
	var extra []string
	for _, l := range nonEmptyLines(links) {
		f := strings.SplitN(l, ": ", 3)
		if len(f) < 2 {
			continue
		}
		name, _, _ := strings.Cut(f[1], "@")
		if name != "lo" && name != netplan.WorkerIfName {
			extra = append(extra, name)
		}
	}
	if len(extra) > 0 {
		return model.CheckFail, fmt.Sprintf("worker 中有额外启用的网卡：%s", strings.Join(extra, "、"))
	}
	wantDefault := fmt.Sprintf("default via %s dev %s", link.GatewayIP, netplan.WorkerIfName)
	hasDefault := false
	for _, r := range nonEmptyLines(routes) {
		if strings.HasPrefix(r, "default ") {
			if !strings.HasPrefix(r, wantDefault) {
				return model.CheckFail, fmt.Sprintf("默认路由不经网关：%s", r)
			}
			hasDefault = true
		}
	}
	if !hasDefault {
		return model.CheckFail, "worker 中没有默认路由"
	}
	return model.CheckPass, fmt.Sprintf("只有回环与 %s 两块网卡，默认路由经网关 %s", netplan.WorkerIfName, link.GatewayIP)
}

// evalRoute：每个目的地址的包都进入核心（TUN 设备），或被策略路由判为不可达。
func evalRoute(out string, targets []checkTarget) (string, string) {
	got := map[string]string{}
	for _, l := range nonEmptyLines(out) {
		ip, route, _ := strings.Cut(l, " ")
		got[ip] = strings.TrimSpace(route)
	}
	tun := " dev " + netplan.TUNDevice
	var missing, routes []string
	bad := map[string][]string{} // 路由 → 走这条路由的目的地址
	for _, t := range targets {
		r, ok := got[t.IP]
		switch {
		case !ok || r == "":
			missing = append(missing, t.IP)
		case strings.Contains(r+" ", tun+" "):
		case routeBlocked(r):
		default:
			rest := routeRest(t.IP, r)
			if bad[rest] == nil {
				routes = append(routes, rest)
			}
			bad[rest] = append(bad[rest], fmt.Sprintf("%s（%s）", t.IP, t.Label))
		}
	}
	switch {
	case len(routes) > 0:
		parts := make([]string, 0, len(routes))
		for _, r := range routes {
			parts = append(parts, fmt.Sprintf("路由为 %s：%s", r, strings.Join(bad[r], "、")))
		}
		return model.CheckFail, "以下目的地址的包未经网关的核心，" + strings.Join(parts, "；")
	case len(missing) > 0:
		return model.CheckUnverified, "未取得以下目的地址的路由：" + strings.Join(missing, "、")
	}
	return model.CheckPass, fmt.Sprintf("内核为从 worker 进入网关的包选择的路由：发往公网、宿主、局域网、元数据服务与其他槽位的 %d 个地址均只进入网关的核心", len(targets))
}

// routeBlocked 报告 ip route get 的结果是否表示不可达。
func routeBlocked(r string) bool {
	l := strings.ToLower(r)
	for _, k := range []string{"unreachable", "prohibit", "blackhole", "no route to host"} {
		if strings.Contains(l, k) {
			return true
		}
	}
	return false
}

// evalPrivate：从 worker 连接各私网与宿主地址的 80 端口，均未得到 HTTP 应答。
func evalPrivate(out string, targets []checkTarget) (string, string) {
	codes := map[string]string{}
	for _, l := range nonEmptyLines(out) {
		ip, code, _ := strings.Cut(l, " ")
		codes[ip] = strings.TrimSpace(code)
	}
	var answered, missing []string
	for _, t := range targets {
		c, ok := codes[t.IP]
		switch {
		case !ok || c == "":
			missing = append(missing, t.IP)
		case c != "000":
			answered = append(answered, fmt.Sprintf("%s（%s，状态码 %s）", t.IP, t.Label, c))
		}
	}
	switch {
	case len(answered) > 0:
		return model.CheckFail, "从 worker 连接以下地址得到了 HTTP 应答：" + strings.Join(answered, "；")
	case len(missing) > 0:
		return model.CheckUnverified, "未取得以下地址的连接结果：" + strings.Join(missing, "、")
	}
	return model.CheckPass, fmt.Sprintf("从 worker 连接 %d 个私网与宿主地址的 80 端口，均未得到应答", len(targets))
}

// evalUDP：向公网的 NTP 服务器发出的 UDP 没有收到应答。
func evalUDP(out string) (string, string) {
	s := strings.TrimSpace(out)
	if s == "unsupported" {
		return model.CheckUnverified, "检查所用的 nc 不支持 UDP"
	}
	n, err := strconv.Atoi(s)
	switch {
	case err != nil:
		return model.CheckUnverified, "未取得 UDP 检查的结果"
	case n > 0:
		return model.CheckFail, fmt.Sprintf("向 %s:123（NTP）发出的 UDP 收到了 %d 字节的应答，UDP 未被拦截", checkUDPTarget, n)
	}
	return model.CheckPass, fmt.Sprintf("向 %s:123（NTP）发出的 UDP 未收到应答；网关的核心拒绝 DNS 以外的 UDP", checkUDPTarget)
}

// evalIPv6：IPv6 已关闭，没有 IPv6 地址。
func evalIPv6(out string) (string, string) {
	lines := nonEmptyLines(out)
	if len(lines) == 0 {
		return model.CheckUnverified, "未取得 IPv6 的设置"
	}
	if len(lines) > 1 {
		return model.CheckFail, "worker 中有 IPv6 地址：" + strings.Join(ipv6Addrs(lines[1:]), "、")
	}
	switch lines[0] {
	case "1":
		return model.CheckPass, "已关闭（disable_ipv6 = 1），没有 IPv6 地址"
	case "absent":
		return model.CheckPass, "内核未启用 IPv6"
	}
	return model.CheckFail, "IPv6 未关闭（disable_ipv6 = " + lines[0] + "）"
}

// fakeIPPrefix 是核心答给槽内的映射地址段。
var fakeIPPrefix = netip.MustParsePrefix(mihomo.FakeIPRange).Masked()

// evalDNS：系统解析与直接查询公共 DNS 都只得到映射地址。sources 的键为服务器，空字符串表示系统解析。
func evalDNS(sources map[string]string) (string, string) {
	keys := make([]string, 0, len(sources))
	for k := range sources {
		keys = append(keys, k)
	}
	sort.Strings(keys) // 系统解析（空字符串）排在最前
	name := func(k string) string {
		if k == "" {
			return "系统解析"
		}
		return "直接查询 " + k
	}
	var leaked, silent, ok []string
	for _, k := range keys {
		var addrs []netip.Addr
		if k == "" {
			addrs = getentAddrs(sources[k])
		} else {
			addrs = nslookupAddrs(sources[k])
		}
		if len(addrs) == 0 {
			silent = append(silent, name(k))
			continue
		}
		var real []string
		for _, a := range addrs {
			if !fakeIPPrefix.Contains(a) {
				real = append(real, a.String())
			}
		}
		if len(real) > 0 {
			leaked = append(leaked, spaced(name(k), "得到 "+strings.Join(real, "、")))
			continue
		}
		ok = append(ok, name(k))
	}
	switch {
	case len(leaked) > 0:
		return model.CheckFail, strings.Join(leaked, "；") + "，不是映射地址：查询没有被网关接管，或网关的核心直接答了真实地址"
	case len(ok) == 0 && len(silent) == 0:
		return model.CheckUnverified, "未取得 DNS 检查的结果"
	case len(silent) > 0 && len(ok) == 0:
		return model.CheckUnverified, spaced(strings.Join(silent, "、"), "均没有应答")
	case len(silent) > 0:
		return model.CheckUnverified, spaced(strings.Join(ok, "、"), "得到映射地址；") + spaced(strings.Join(silent, "、"), "没有应答")
	}
	return model.CheckPass, spaced(strings.Join(ok, "、"), fmt.Sprintf("均得到映射地址（%s），查询由网关接管，未到达外部", fakeIPPrefix))
}

// nslookupAddrs 取 busybox nslookup 输出中“Name:”之后的 IPv4 地址（之前的是服务器自己的地址）。
func nslookupAddrs(out string) []netip.Addr {
	var addrs []netip.Addr
	named := false
	for _, l := range nonEmptyLines(out) {
		if strings.HasPrefix(l, "Name:") {
			named = true
			continue
		}
		if !named || !strings.HasPrefix(l, "Address") {
			continue
		}
		_, v, _ := strings.Cut(l, ":")
		if a, err := netip.ParseAddr(strings.TrimSpace(v)); err == nil && a.Is4() {
			addrs = append(addrs, a)
		}
	}
	return addrs
}

// getentAddrs 取 getent hosts 输出每行第一列的 IPv4 地址。
func getentAddrs(out string) []netip.Addr {
	var addrs []netip.Addr
	for _, l := range nonEmptyLines(out) {
		f := strings.Fields(l)
		if a, err := netip.ParseAddr(f[0]); err == nil && a.Is4() {
			addrs = append(addrs, a)
		}
	}
	return addrs
}

// evalExit：从 worker 探测到的出口与启动时核对的相同。
func evalExit(exit exitInfo, err error, want string) (string, string) {
	switch {
	case err != nil:
		return model.CheckUnverified, "经 worker 的网络无法访问探测地址：" + err.Error()
	case want == "":
		return model.CheckUnverified, fmt.Sprintf("从 worker 探测到的出口为 %s；没有启动时核对的出口可供比较", exit.IP)
	case exit.IP != want:
		return model.CheckFail, fmt.Sprintf("从 worker 探测到的出口为 %s，与启动时核对的 %s 不同（探测地址 %s）；建议手动断网后排查", exit.IP, want, exit.URL)
	}
	return model.CheckPass, fmt.Sprintf("从 worker 探测到的出口为 %s，与启动时核对的一致（探测地址 %s）", exit.IP, exit.URL)
}

// expectedExitTZ 是出口所在地的时区：这次探测的结果，其次是启动时探测的，
// 再次是第三方对该出口的评估，最后是按出口探测自动设置的落地时区。
func expectedExitTZ(exit exitInfo, a model.Applied, landing model.Node) string {
	switch {
	case exit.TZ != "":
		return exit.TZ
	case a.ExitTZ != "":
		return a.ExitTZ
	case landing.ExitReport != nil && landing.ExitReport.Timezone != "" && model.SameIP(landing.ExitReport.IP, a.ExitIP):
		return landing.ExitReport.Timezone
	case landing.TZAuto && !landing.TZFallback:
		return landing.TZ
	}
	return ""
}

// evalTZ：worker 当前的时区偏移与出口所在地的相同。out 是 workerCheckScript 的 tz 段。
//
// 镜像里没有 TZ 所指时区的数据时（例如没有安装 tzdata 的 Alpine），程序按 UTC 计时，
// 设置看起来对、实际不生效；这种情况单独指出。
func evalTZ(out, exitTZ, slot string) (string, string) {
	kv := map[string]string{}
	for _, l := range nonEmptyLines(out) {
		k, v, _ := strings.Cut(l, " ")
		kv[k] = strings.TrimSpace(v)
	}
	offset, tz, lang := kv["offset"], kv["tz"], kv["lang"]
	if offset == "" {
		return model.CheckUnverified, "未取得 worker 的时区"
	}
	shownTZ, shownLang := tz, lang
	if shownTZ == "" {
		shownTZ = "未设置 TZ"
	}
	if shownLang == "" {
		shownLang = "未设置"
	}
	have := fmt.Sprintf("worker 的时区为 %s（%s），LANG 为 %s", shownTZ, offset, shownLang)

	var problems []string
	configured := offset // 按设置应有的偏移
	if _, missing := kv["tzmissing"]; missing && tz != "" {
		if hostOff := zoneOffset(tz); hostOff != offset {
			problems = append(problems, fmt.Sprintf("镜像中没有时区 %s 的数据（/usr/share/zoneinfo），该设置未生效；请在 worker 镜像中安装 tzdata", tz))
			configured = hostOff
		}
	}
	want := kv["want"]
	if want == "" && exitTZ != "" {
		want = zoneOffset(exitTZ)
	}
	switch {
	case exitTZ == "":
		if len(problems) > 0 {
			return model.CheckFail, have + "；" + strings.Join(problems, "；")
		}
		return model.CheckUnverified, have + "；未探测到出口所在地的时区"
	case want == "" && tz == exitTZ && len(problems) == 0:
		return model.CheckPass, fmt.Sprintf("%s，与出口所在地的时区 %s 相同", have, exitTZ)
	case want == "" && len(problems) == 0:
		return model.CheckUnverified, fmt.Sprintf("%s；无法计算出口所在地的时区 %s 的偏移", have, exitTZ)
	case want != "" && want != configured:
		problems = append(problems, fmt.Sprintf("与出口所在地的时区 %s（%s）不一致，可将槽位的时区改为 %s（slot set %s --tz %s）", exitTZ, want, exitTZ, slot, exitTZ))
	}
	if len(problems) > 0 {
		return model.CheckFail, have + "；" + strings.Join(problems, "；")
	}
	return model.CheckPass, fmt.Sprintf("%s，与出口所在地的时区 %s（%s）一致", have, exitTZ, want)
}

// zoneOffset 用本机的时区数据算出 tz 现在的偏移（如 +0900）；算不出时为空。
func zoneOffset(tz string) string {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return ""
	}
	return time.Now().In(loc).Format("-0700")
}

// spaced 连接两段文字：前一段以字母或数字结尾（如 IP 地址）时，与后面的汉字之间加一个空格。
func spaced(a, b string) string {
	if a != "" {
		if c := a[len(a)-1]; c < 0x80 && (c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return a + " " + b
		}
	}
	return a + b
}

// ipv6Addrs 把 ip -o -6 addr show 的各行写成“网卡 地址”，如“eth0 fe80::1/64”。
func ipv6Addrs(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if f := strings.Fields(l); len(f) >= 4 && f[2] == "inet6" {
			out = append(out, f[1]+" "+f[3])
		} else {
			out = append(out, l)
		}
	}
	return out
}

// routeRest 去掉 ip route get 结果开头的目的地址与“from 源地址”，只留路由本身，如“via 172.24.0.1 dev eth0”。
func routeRest(target, r string) string {
	f := strings.Fields(r)
	if len(f) > 0 && f[0] == target {
		f = f[1:]
	}
	if len(f) >= 2 && f[0] == "from" {
		f = f[2:]
	}
	return strings.Join(f, " ")
}
