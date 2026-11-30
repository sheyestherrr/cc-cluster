// Package mihomo 由期望配置生成网关核心（Mihomo）的配置。
//
// 生成的配置是 JSON 文本；JSON 是 YAML 的子集，核心可以直接读取，
// 这样管理器不需要引入 YAML 库。
package mihomo

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/netplan"
)

// 网关容器内的固定路径。
const (
	HomeDir    = "/var/lib/ccgw"
	ConfigPath = HomeDir + "/config.yaml"
	SocketPath = HomeDir + "/mihomo.sock"
)

// TransitName 是中转在核心配置里的代理名；有候选中转时它是那个自动改用的组。
const TransitName = "transit"

// TransitCheckSeconds 是有候选中转时核心检查各中转是否可用的间隔。
const TransitCheckSeconds = 30

// TransitMemberName 是有候选中转时第 i 个中转（0 是主用的）的代理名。
func TransitMemberName(i int) string { return fmt.Sprintf("%s-%d", TransitName, i) }

// LandingName 返回落地节点在核心配置里的代理名。
func LandingName(nodeID string) string { return "land-" + nodeID }

// Binding 是"某个槽的来源网段 → 某个落地"的一条绑定。
type Binding struct {
	SlotID  string
	Link    netplan.Link
	Landing model.Node
}

// Input 是生成一个网关配置所需的全部期望状态。
type Input struct {
	Gateway  model.Gateway
	Transit  *model.Node  // 为 nil 表示单跳
	Backups  []model.Node // 候选中转，按顺序；Transit 为 nil 时必须为空
	Bindings []Binding
	// HostAddr 是宿主在出口网络上的地址。服务器为本机回环地址的首跳节点（见 model.Node.OnHost）
	// 经它连接：容器中的回环地址是容器自己。没有这样的节点时可以为空，见 NeedsHost。
	HostAddr netip.Addr
}

// NeedsHost 报告是否有首跳节点的服务器是本机回环地址，即生成配置是否需要 HostAddr。
// 经中转的落地由中转连接，它的回环地址指中转自己，不算在内。
func (in Input) NeedsHost() bool {
	if in.Transit != nil {
		if in.Transit.OnHost() {
			return true
		}
		for _, b := range in.Backups {
			if b.OnHost() {
				return true
			}
		}
		return false
	}
	for _, b := range in.Bindings {
		if b.Landing.OnHost() {
			return true
		}
	}
	return false
}

// firstHop 返回节点作首跳时网关直连的地址，并把服务器的写法对应到这个地址：域名写进 hosts，
// 服务器是本机回环地址时改连宿主（IP 与 localhost 直接替换；其他域名仍经 hosts，保留 TLS 的服务器名）。
func firstHop(n model.Node, host netip.Addr, entry map[string]any, hosts map[string]string) (netip.Addr, error) {
	hop, err := n.FirstHopIP()
	if err != nil {
		return hop, err
	}
	if n.OnHost() {
		if !host.IsValid() {
			return hop, fmt.Errorf("节点 %s 的服务器 %s 是本机回环地址，缺少宿主在出口网络上的地址", n.ID, n.Server())
		}
		hop = host
		if !n.ServerIsDomain() || strings.EqualFold(strings.TrimSuffix(n.Server(), "."), "localhost") {
			entry["server"] = hop.String()
			return hop, nil
		}
	}
	if n.ServerIsDomain() {
		hosts[n.Server()] = hop.String()
	}
	return hop, nil
}

// Output 是生成结果。
type Output struct {
	// Config 是核心配置文本，含节点凭据，不得写入日志。
	Config []byte
	// Digest 是 Config 的 SHA-256。
	Digest string
	// FirstHops 是网关主路由表里唯一允许直连的地址，已排序去重。
	FirstHops []netip.Addr
}

// 不允许 worker 经落地访问的目的网段：私网、回环、链路本地等。
// 这些地址在落地一侧指向落地自己的内网，与槽位的用途无关。
var rejectedDestinations = []string{
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
	"172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/4", "240.0.0.0/4",
}

// FakeIPRange 是核心答给槽内的映射地址段（第一个地址留给核心自己）。
//
// 用运营商级 NAT 的 100.64.0.0/10，而不是核心默认的 198.18.0.0/16：宿主或上游路由器
// 在用 fake-ip 透明代理时，首跳地址就落在 198.18.0.0/15 里，两者不要混在一起。
// 这一段也在 rejectedDestinations 里：有映射的连接按域名处理，目的地址不参与规则匹配；
// 没有映射的（例如网关重启后槽内还拿着旧地址）不会被当成真实地址送到落地。
const FakeIPRange = "100.64.0.1/10"

// Render 生成网关的核心配置。
func Render(in Input) (Output, error) {
	gw := in.Gateway
	if in.Transit == nil && len(in.Backups) > 0 {
		return Output{}, fmt.Errorf("网关 %s 未设置主用中转，不能设置备用中转", gw.ID)
	}

	bindings := append([]Binding(nil), in.Bindings...)
	sort.Slice(bindings, func(i, j int) bool { return bindings[i].Link.Index < bindings[j].Link.Index })

	hosts := map[string]string{}
	hops := map[netip.Addr]bool{}
	var proxies []map[string]any
	var groups []map[string]any
	dnsVia := ""

	if t := in.Transit; t != nil {
		// 只有一个中转时它就叫 TransitName；有候选时每个中转各有名字，TransitName 是按顺序
		// 自动改用的组（fallback）：排在前面的通就用前面的。落地经这个名字拨号，两种情况写法相同。
		all := append([]model.Node{*t}, in.Backups...)
		var members []string
		for i, n := range all {
			if n.Role != model.RoleTransit {
				return Output{}, fmt.Errorf("节点 %s 的角色不是中转", n.ID)
			}
			name := TransitName
			if len(all) > 1 {
				name = TransitMemberName(i)
				members = append(members, name)
			}
			entry := proxyEntry(n, name, "")
			hop, err := firstHop(n, in.HostAddr, entry, hosts)
			if err != nil {
				return Output{}, err
			}
			hops[hop] = true
			proxies = append(proxies, entry)
		}
		if len(all) > 1 {
			groups = append(groups, map[string]any{
				"name": TransitName, "type": "fallback", "proxies": members,
				"url": gw.ConnectivityURLs()[0], "interval": TransitCheckSeconds, "timeout": 5000,
				"lazy": false, "max-failed-times": 2,
			})
		}
		dnsVia = TransitName
	}

	seenLanding := map[string]bool{}
	seenIndex := map[int]string{}
	var listeners []map[string]any
	var srcRules []string
	for _, b := range bindings {
		if other, dup := seenIndex[b.Link.Index]; dup {
			return Output{}, fmt.Errorf("槽位 %s 与 %s 使用了同一网段 %s", b.SlotID, other, b.Link.Subnet)
		}
		seenIndex[b.Link.Index] = b.SlotID
		if b.Landing.Role != model.RoleLanding {
			return Output{}, fmt.Errorf("槽位 %s 引用的节点 %s 不是落地", b.SlotID, b.Landing.ID)
		}
		name := LandingName(b.Landing.ID)
		if !seenLanding[b.Landing.ID] {
			seenLanding[b.Landing.ID] = true
			dialer := ""
			if in.Transit != nil {
				dialer = TransitName
			}
			entry := proxyEntry(b.Landing, name, dialer)
			if in.Transit != nil {
				if b.Landing.ConnectIPv4 != "" && b.Landing.ServerIsDomain() {
					hosts[b.Landing.Server()] = b.Landing.ConnectIPv4
				}
			} else {
				hop, err := firstHop(b.Landing, in.HostAddr, entry, hosts)
				if err != nil {
					return Output{}, err
				}
				hops[hop] = true
				// 没有中转时，核心自己的解析（映射答不了的 TXT、SRV 等）只有在全网关只有一个出口时
				// 才经它发出；有几个出口时不指定：让一个槽的查询从另一个槽的出口出去是不对的，
				// 那时这些查询失败（主路由表里没有通往 DNS 服务器的路由），不影响按域名访问。
				if len(seenLanding) == 1 {
					dnsVia = name
				} else {
					dnsVia = ""
				}
			}
			proxies = append(proxies, entry)
		}
		listeners = append(listeners, map[string]any{
			"name":   fmt.Sprintf("probe-%d", b.Link.Index),
			"type":   "mixed",
			"listen": "127.0.0.1",
			"port":   b.Link.ProbePort(),
			"proxy":  name,
		})
		srcRules = append(srcRules, fmt.Sprintf("SRC-IP-CIDR,%s,%s", b.Link.Subnet, name))
	}

	// 槽内的 A 记录查询由核心直接答一个映射地址（fake-ip），不向外解析；连接时域名原样交给落地，
	// 由落地那一侧解析，所以外部看到的解析器在落地所在地。下面的上游只用于映射答不了的查询
	// （TXT、SRV 等其他类型），走中转（共享网关）或本槽落地（专用网关）。
	// 两者都没有时不加后缀：主路由表里没有通往 DNS 服务器的路由，解析只会失败，不会泄漏。
	nameservers := make([]string, 0, len(gw.DNS))
	for _, d := range gw.DNS {
		if dnsVia != "" {
			d += "#" + dnsVia
		}
		nameservers = append(nameservers, d)
	}

	rules := []string{"NETWORK,udp,REJECT"} // 首版不转发业务 UDP；DNS 已在 TUN 层被接管
	for _, cidr := range rejectedDestinations {
		rules = append(rules, "IP-CIDR,"+cidr+",REJECT,no-resolve")
	}
	rules = append(rules, srcRules...)
	rules = append(rules, "MATCH,REJECT") // 未登记的来源一律拒绝

	logLevel := gw.LogLevel
	if logLevel == "" {
		logLevel = model.DefaultLogLevel
	}
	cfg := map[string]any{
		"mode":                     "rule",
		"ipv6":                     false,
		"allow-lan":                false,
		"log-level":                logLevel,
		"find-process-mode":        "off",
		"geo-auto-update":          false,
		"external-controller-unix": SocketPath,
		"profile":                  map[string]any{"store-selected": false, "store-fake-ip": false},
		"tun": map[string]any{
			"enable":                true,
			"device":                netplan.TUNDevice,
			"stack":                 "gvisor",
			"auto-route":            false, // 路由由监督进程和管理器设置
			"auto-detect-interface": false,
			"dns-hijack":            []string{"any:53", "tcp://any:53"},
		},
		"sniffer": map[string]any{
			"enable": true,
			"sniff": map[string]any{
				"HTTP": map[string]any{"ports": []int{80}},
				"TLS":  map[string]any{"ports": []int{443}},
			},
		},
		"dns": map[string]any{
			"enable":           true,
			"ipv6":             false,
			"enhanced-mode":    "fake-ip",
			"fake-ip-range":    FakeIPRange,
			"use-hosts":        true,
			"use-system-hosts": false,
			"nameserver":       nameservers,
		},
		"hosts":     hosts,
		"proxies":   orEmpty(proxies),
		"listeners": orEmpty(listeners),
		"rules":     rules,
	}
	if len(groups) > 0 { // 没有候选中转时不出现这一项，已有网关的配置摘要不变
		cfg["proxy-groups"] = groups
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cfg); err != nil {
		return Output{}, err
	}
	sum := sha256.Sum256(buf.Bytes())

	out := Output{Config: buf.Bytes(), Digest: hex.EncodeToString(sum[:])}
	for h := range hops {
		out.FirstHops = append(out.FirstHops, h)
	}
	sort.Slice(out.FirstHops, func(i, j int) bool { return out.FirstHops[i].Less(out.FirstHops[j]) })
	return out, nil
}

// proxyEntry 把节点片段变成核心配置里的一个 proxy：名字、udp 和拨号方式由管理器决定。
func proxyEntry(n model.Node, name, dialer string) map[string]any {
	p := make(map[string]any, len(n.Proxy)+3)
	for k, v := range n.Proxy {
		p[k] = v
	}
	for _, k := range []string{"dialer-proxy", "interface-name", "routing-mark"} {
		delete(p, k)
	}
	p["name"] = name
	p["udp"] = false
	if dialer != "" {
		p["dialer-proxy"] = dialer
	}
	return p
}

func orEmpty(v []map[string]any) []map[string]any {
	if v == nil {
		return []map[string]any{}
	}
	return v
}

// 预览时可以原样显示的 proxy 字段；其余字段（口令、UUID、密钥等）一律隐藏。
var visibleProxyKeys = map[string]bool{
	"name": true, "type": true, "server": true, "port": true, "udp": true,
	"dialer-proxy": true, "tls": true, "network": true,
}

// Redact 返回隐藏了节点凭据的配置文本，用于预览和排查。
func Redact(config []byte) ([]byte, error) {
	var cfg map[string]any
	if err := json.Unmarshal(config, &cfg); err != nil {
		return nil, err
	}
	proxies, ok := cfg["proxies"].([]any)
	if !ok {
		return nil, errors.New("配置中没有 proxies 列表")
	}
	for _, p := range proxies {
		m, ok := p.(map[string]any)
		if !ok {
			continue
		}
		for k := range m {
			if !visibleProxyKeys[k] {
				m[k] = "<已隐藏>"
			}
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cfg); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
