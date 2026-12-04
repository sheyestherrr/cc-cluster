package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

// ValidateID 检查对象 ID：小写字母、数字和连字符，最长 31 个字符。
// ID 会出现在容器名、hostname、文件名和核心配置里的代理名中，所以只收这几样都接受的字符；
// 想用的名字（中文、下划线、空格）写在备注里，见 ValidateNote。
func ValidateID(kind, id string) error {
	if idRe.MatchString(id) {
		return nil
	}
	msg := fmt.Sprintf("%s ID %q 无效：仅可使用小写字母、数字和连字符，以字母或数字开头，最长 31 个字符（用于容器名和文件名）", kind, id)
	if s := SuggestID(id); s != "" {
		msg += fmt.Sprintf("；可改用 %q", s)
	}
	if kind != "集群" {
		msg += "；中文名称可写在备注中"
	}
	return errors.New(msg)
}

// SuggestID 把一个不合法的 ID 改写成合法的：大写转小写，下划线、空格和点换成连字符，其余不认识的字符去掉。
// 改不出来（例如全是中文）时返回空串。
func SuggestID(id string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(id) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == '.' || r == ' ':
			// 开头不能是连字符，连续的只留一个。
			if s := b.String(); s != "" && !strings.HasSuffix(s, "-") {
				b.WriteByte('-')
			}
		}
	}
	s := b.String()
	if len(s) > 31 {
		s = s[:31]
	}
	s = strings.TrimRight(s, "-")
	if !idRe.MatchString(s) {
		return ""
	}
	return s
}

// MaxNoteLen 是备注的最大长度（按字符数）。
const MaxNoteLen = 64

// ValidateNote 检查备注：给人看的一行文字，不参与任何逻辑，所以只限制长度和控制字符。
func ValidateNote(note string) error {
	if utf8.RuneCountInString(note) > MaxNoteLen {
		return fmt.Errorf("备注最长 %d 个字符", MaxNoteLen)
	}
	for _, r := range note {
		if unicode.IsControl(r) {
			return errors.New("备注须为单行文字，不能包含换行、制表符等控制字符")
		}
	}
	return nil
}

// MaxHoldReasonLen 是手动断网原因的最大长度（按字符数）。
const MaxHoldReasonLen = 200

// ValidateHoldReason 检查手动断网的原因：与备注一样是给人看的一行文字，会写进断网标记和操作记录。
func ValidateHoldReason(reason string) error {
	if utf8.RuneCountInString(reason) > MaxHoldReasonLen {
		return fmt.Errorf("断网原因最长 %d 个字符", MaxHoldReasonLen)
	}
	for _, r := range reason {
		if unicode.IsControl(r) {
			return errors.New("断网原因须为单行文字，不能包含换行、制表符等控制字符")
		}
	}
	return nil
}

// Normalize 给未填的字段补默认值。
func (c *Cluster) Normalize() {
	if c.Name == "" {
		c.Name = DefaultClusterName
	}
	if c.GatewayImage == "" {
		c.GatewayImage = DefaultGatewayImage
	}
	if c.WorkerImage == "" {
		c.WorkerImage = DefaultWorkerImage
	}
}

// Validate 检查集群设置。
func (c Cluster) Validate() error {
	if err := ValidateID("集群", c.Name); err != nil {
		return err
	}
	if c.GatewayImage == "" || c.WorkerImage == "" {
		return errors.New("镜像名不能为空")
	}
	return nil
}

// 由管理器控制、节点片段里不允许自带的字段。
var forbiddenProxyKeys = []string{"dialer-proxy", "interface-name", "routing-mark"}

// Validate 检查节点。
func (n Node) Validate() error {
	if err := ValidateID("节点", n.ID); err != nil {
		return err
	}
	if err := ValidateNote(n.Note); err != nil {
		return err
	}
	if n.Role != RoleTransit && n.Role != RoleLanding {
		return fmt.Errorf("节点 %s 的角色必须是 %s 或 %s", n.ID, RoleTransit, RoleLanding)
	}
	if t, _ := n.Proxy["type"].(string); t == "" {
		return fmt.Errorf("节点 %s 的片段缺少 type", n.ID)
	}
	if n.Server() == "" {
		return fmt.Errorf("节点 %s 的片段缺少 server", n.ID)
	}
	if p := n.Port(); p < 1 || p > 65535 {
		return fmt.Errorf("节点 %s 的片段 port 无效", n.ID)
	}
	for _, k := range forbiddenProxyKeys {
		if _, ok := n.Proxy[k]; ok {
			return fmt.Errorf("节点 %s 的片段不能包含 %s（由管理器设置）", n.ID, k)
		}
	}
	if n.ConnectIPv4 != "" {
		if err := checkIPv4(n.ConnectIPv4); err != nil {
			return fmt.Errorf("节点 %s 的 connect_ipv4：%w", n.ID, err)
		}
	}
	if n.ExpectExitIP != "" {
		if n.Role != RoleLanding {
			return fmt.Errorf("节点 %s：只有落地节点可以设置 expect_exit_ip", n.ID)
		}
		if err := checkExitIP(n.ExpectExitIP); err != nil {
			return fmt.Errorf("节点 %s 的 expect_exit_ip：%w", n.ID, err)
		}
	}
	if (n.TZ != "" || n.Lang != "") && n.Role != RoleLanding {
		return fmt.Errorf("节点 %s：只有落地节点可以设置时区和语言", n.ID)
	}
	if err := checkLocale(n.TZ, n.Lang); err != nil {
		return fmt.Errorf("节点 %s：%w", n.ID, err)
	}
	return nil
}

// Server 返回片段里的 server 字段。
func (n Node) Server() string {
	s, _ := n.Proxy["server"].(string)
	return strings.TrimSpace(s)
}

// Port 返回片段里的 port 字段；无法识别时返回 0。
func (n Node) Port() int {
	switch v := n.Proxy["port"].(type) {
	case float64:
		if v == float64(int(v)) {
			return int(v)
		}
	case int:
		return v
	case int64:
		return int(v)
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return int(i)
		}
	case string:
		if i, err := strconv.Atoi(v); err == nil {
			return i
		}
	}
	return 0
}

// ServerIsDomain 报告 server 是否为域名（不是 IP 字面量）。
func (n Node) ServerIsDomain() bool {
	_, err := netip.ParseAddr(n.Server())
	return err != nil
}

// IsLoopbackHost 报告服务器地址是否指向本机：回环地址（127.0.0.0/8、::1）或 localhost。
func IsLoopbackHost(server string) bool {
	s := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(server)), ".")
	if s == "localhost" || strings.HasSuffix(s, ".localhost") {
		return true
	}
	a, err := netip.ParseAddr(strings.Trim(s, "[]"))
	return err == nil && a.Unmap().IsLoopback()
}

// OnHost 报告该节点作首跳时是否连向宿主本机：首跳地址或服务器是回环地址。
// 网关与测试容器中的回环地址是容器自己，这样的节点改经宿主在出口网络上的地址连接，
// 见 mihomo.Input.HostAddr。
func (n Node) OnHost() bool {
	if n.ConnectIPv4 != "" {
		a, err := netip.ParseAddr(n.ConnectIPv4)
		return err == nil && a.IsLoopback()
	}
	return IsLoopbackHost(n.Server())
}

// FirstHopIP 返回该节点作首跳时网关要直连的 IPv4 地址。
// server 是域名时取 connect_ipv4：它由用户指定，或由管理器在登记时解析一次后记下。
// 服务器是本机回环地址时返回 127.0.0.1，实际连接时换成宿主在出口网络上的地址。
func (n Node) FirstHopIP() (netip.Addr, error) {
	if n.ConnectIPv4 != "" {
		return netip.ParseAddr(n.ConnectIPv4)
	}
	if IsLoopbackHost(n.Server()) {
		return netip.AddrFrom4([4]byte{127, 0, 0, 1}), nil
	}
	a, err := netip.ParseAddr(n.Server())
	if err != nil {
		return netip.Addr{}, fmt.Errorf("节点 %s 的 server 为域名，用作首跳时需要其 IP 地址：请执行 node resolve %s 解析，或通过 --connect-ipv4 指定", n.ID, n.ID)
	}
	if !a.Is4() {
		return netip.Addr{}, fmt.Errorf("节点 %s 的 server 不是 IPv4 地址；首跳目前仅支持 IPv4", n.ID)
	}
	return a, nil
}

// Normalize 给未填的字段补默认值。
func (g *Gateway) Normalize() {
	if g.EgressNetwork == "" {
		g.EgressNetwork = DefaultEgressNetwork
	}
	if g.Pool == "" {
		g.Pool = DefaultPool
	}
	if len(g.DNS) == 0 {
		g.DNS = []string{DefaultDNS}
	}
	if len(g.EchoURLs) == 0 {
		g.EchoURLs = append([]string(nil), DefaultEchoURLs...)
	}
	if g.LogLevel == "" {
		g.LogLevel = DefaultLogLevel
	}
}

// Validate 检查网关。
func (g Gateway) Validate() error {
	if err := ValidateID("网关", g.ID); err != nil {
		return err
	}
	if err := ValidateNote(g.Note); err != nil {
		return err
	}
	if g.Transit == "" && len(g.Backups) > 0 {
		return fmt.Errorf("网关 %s 未设置主用中转，不能设置备用中转", g.ID)
	}
	seen := map[string]bool{}
	for _, t := range g.Transits() {
		if err := ValidateID("节点", t); err != nil {
			return err
		}
		if seen[t] {
			return fmt.Errorf("网关 %s 的中转 %s 重复", g.ID, t)
		}
		seen[t] = true
	}
	if len(g.Backups) > MaxTransitBackups {
		return fmt.Errorf("网关 %s 的备用中转最多 %d 个", g.ID, MaxTransitBackups)
	}
	if g.EgressNetwork == "" {
		return fmt.Errorf("网关 %s 缺少出口网络名", g.ID)
	}
	if err := CheckEgressNetwork(g.EgressNetwork); err != nil {
		return fmt.Errorf("网关 %s：%w", g.ID, err)
	}
	p, err := netip.ParsePrefix(g.Pool)
	if err != nil || !p.Addr().Is4() || p.Bits() > 30 || p != p.Masked() {
		return fmt.Errorf("网关 %s 的地址池 %q 无效：须为不小于 /30 的 IPv4 网段", g.ID, g.Pool)
	}
	if !p.Addr().IsPrivate() {
		return fmt.Errorf("网关 %s 的地址池 %q 必须是私有网段", g.ID, g.Pool)
	}
	if len(g.DNS) == 0 {
		return fmt.Errorf("网关 %s 至少需要一个 DNS 服务器", g.ID)
	}
	for _, d := range g.DNS {
		if err := checkDNS(d); err != nil {
			return fmt.Errorf("网关 %s 的 DNS %q：%w", g.ID, d, err)
		}
	}
	if len(g.EchoURLs) == 0 {
		return fmt.Errorf("网关 %s 至少需要一个出口探测地址", g.ID)
	}
	for _, e := range append(append([]string(nil), g.EchoURLs...), g.ConnectURLs...) {
		u, err := url.Parse(e)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("网关 %s 的探测地址 %q 无效", g.ID, e)
		}
		if strings.ContainsAny(e, " '\"\\$`") {
			return fmt.Errorf("网关 %s 的探测地址 %q 含有不允许的字符", g.ID, e)
		}
	}
	switch g.LogLevel {
	case "", "silent", "error", "warning", "info", "debug":
	default:
		return fmt.Errorf("网关 %s 的日志级别 %q 无效", g.ID, g.LogLevel)
	}
	return nil
}

// checkDNS 要求 DNS 服务器写成 IP 字面量：核心在网关里没有可用的引导解析，
// 域名形式的 DoH 地址解析不出来。'#' 后缀由管理器追加，用来指定这次查询走哪条链。
func checkDNS(s string) error {
	if strings.Contains(s, "#") {
		return errors.New("不能包含 # 后缀")
	}
	u, err := url.Parse(s)
	if err != nil {
		return err
	}
	switch u.Scheme {
	case "https", "tls", "tcp":
	default:
		return errors.New("仅支持 https://、tls://、tcp:// 三种形式（网关不转发 UDP）")
	}
	if _, err := netip.ParseAddr(u.Hostname()); err != nil {
		return errors.New("主机部分必须是 IP 地址")
	}
	return nil
}

// Normalize 给未填的字段补默认值。时区和语言留空表示沿用落地的设置，见 EffectiveLocale。
func (s *Slot) Normalize() {
	if s.Shell == "" {
		s.Shell = DefaultShell
	}
	if s.PidsLimit == 0 {
		s.PidsLimit = DefaultPidsLimit
	}
}

// EffectiveLocale 返回槽位实际使用的时区和语言：槽位自己的设置优先，其次是落地的，
// 语言最后落到 DefaultLang。时区可能为空，此时槽内是 UTC。
func EffectiveLocale(s Slot, landing Node) (tz, lang string) {
	tz, lang = s.TZ, s.Lang
	if tz == "" {
		tz = landing.TZ
	}
	if lang == "" {
		lang = landing.Lang
	}
	if lang == "" {
		lang = DefaultLang
	}
	return tz, lang
}

var (
	tzRe   = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+){0,2}$`)
	langRe = regexp.MustCompile(`^[A-Za-z0-9_.@-]+$`)
)

// CheckTZ 检查一个时区名的写法；空值也不合格。
func CheckTZ(tz string) error {
	if !tzRe.MatchString(tz) {
		return fmt.Errorf("时区 %q 无效，格式应为 Asia/Tokyo", tz)
	}
	return nil
}

// checkLocale 检查时区与语言的写法；空值表示未设置。时区是否存在取决于镜像里的 tzdata。
func checkLocale(tz, lang string) error {
	if tz != "" {
		if err := CheckTZ(tz); err != nil {
			return err
		}
	}
	if lang != "" && !langRe.MatchString(lang) {
		return fmt.Errorf("语言 %q 无效，格式应为 en_US.UTF-8", lang)
	}
	return nil
}

// worker 内不允许被用户挂载覆盖的目录树：系统目录与由管理器写入身份文件的位置。
var reservedTrees = []string{"/proc", "/sys", "/dev", "/etc", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/boot", "/run", "/var/lib/dbus"}

// CheckMountTarget 检查一个挂载目标：规范的绝对路径，且不落在系统目录里。
// home 是该槽在 worker 内的 HOME；非空时还要求目标不是 HOME 本身或它的上级目录。
func CheckMountTarget(target, home string) error {
	t := path.Clean(target)
	if !path.IsAbs(target) || t != target {
		return fmt.Errorf("挂载目标 %q 必须是规范的绝对路径", target)
	}
	if t == "/" {
		return errors.New("不能挂载到根目录")
	}
	for _, r := range reservedTrees {
		if t == r || strings.HasPrefix(t, r+"/") {
			return fmt.Errorf("挂载目标 %q 位于系统目录 %s 下", target, r)
		}
	}
	if home != "" && (t == home || strings.HasPrefix(home, t+"/")) {
		return fmt.Errorf("挂载目标 %q 将覆盖该槽位的 HOME（%s）", target, home)
	}
	return nil
}

var networkNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

// CheckEgressNetwork 检查网关的出口网络名：须为一个自定义 Docker 网络的名称。
// 这个值直接用作网关容器的网络模式，而网关带 NET_ADMIN 并会清空所在网络命名空间的主路由表：
// host 会让它操作宿主的网络，container:<名称> 会让它操作另一个容器的网络，none 则没有出口。
func CheckEgressNetwork(name string) error {
	switch strings.ToLower(name) {
	case "host", "none", "default":
		return fmt.Errorf("出口网络不能是 %s，请指定一个 Docker 网络的名称", name)
	}
	if !networkNameRe.MatchString(name) {
		return fmt.Errorf("出口网络名 %q 无效：仅可使用字母、数字、下划线、点和连字符，以字母或数字开头", name)
	}
	return nil
}

// RootUserHint 说明槽位为什么不能以 root 运行以及处理办法；槽位的校验、doctor 与网页界面的启动提示共用。
const RootUserHint = "槽位以运行 cc-cluster 的用户的身份运行，请改用能直接运行 docker 的普通用户（例如已加入 docker 组的用户）运行 cc-cluster"

// Validate 检查槽位。
func (s Slot) Validate() error {
	if err := ValidateID("槽位", s.ID); err != nil {
		return err
	}
	if err := ValidateNote(s.Note); err != nil {
		return err
	}
	if err := ValidateID("网关", s.Gateway); err != nil {
		return err
	}
	if err := ValidateID("节点", s.Landing); err != nil {
		return err
	}
	p, err := netip.ParsePrefix(s.Subnet)
	if err != nil || !p.Addr().Is4() || p.Bits() != 30 || p != p.Masked() {
		return fmt.Errorf("槽位 %s 的网段 %q 无效：须为 IPv4 /30 网段", s.ID, s.Subnet)
	}
	if s.UID == 0 || s.GID == 0 {
		return fmt.Errorf("槽位 %s 不能使用 root 的 UID 或 GID（当前为 %d:%d）：%s", s.ID, s.UID, s.GID, RootUserHint)
	}
	if s.UID < 0 || s.GID < 0 {
		return fmt.Errorf("槽位 %s 的 UID/GID 无效（%d:%d）", s.ID, s.UID, s.GID)
	}
	if !path.IsAbs(s.Shell) || strings.ContainsAny(s.Shell, ":\n ") {
		return fmt.Errorf("槽位 %s 的 shell 必须是不含空白和冒号的绝对路径", s.ID)
	}
	if err := checkLocale(s.TZ, s.Lang); err != nil {
		return fmt.Errorf("槽位 %s：%w", s.ID, err)
	}
	for _, m := range s.Mounts {
		if !filepath.IsAbs(m.Source) {
			return fmt.Errorf("槽位 %s 的挂载源 %q 必须是绝对路径", s.ID, m.Source)
		}
		if filepath.Base(m.Source) == "docker.sock" {
			return fmt.Errorf("槽位 %s：不允许将 Docker socket 挂载到 worker", s.ID)
		}
		if strings.ContainsAny(m.Source+m.Target, ":\n") {
			return fmt.Errorf("槽位 %s 的挂载路径不能包含冒号或换行", s.ID)
		}
		if err := CheckMountTarget(m.Target, ""); err != nil {
			return fmt.Errorf("槽位 %s：%w", s.ID, err)
		}
	}
	for k := range s.Env {
		if IsProxyEnv(k) {
			return fmt.Errorf("槽位 %s：不允许设置代理环境变量 %s（流量由网关透明转发）", s.ID, k)
		}
		if k == "" || strings.ContainsAny(k, "= \n") {
			return fmt.Errorf("槽位 %s 的环境变量名 %q 无效", s.ID, k)
		}
	}
	if s.MemoryBytes < 0 || s.CPUs < 0 || s.PidsLimit < 0 {
		return fmt.Errorf("槽位 %s 的资源限额不能为负", s.ID)
	}
	// 命令行的 --cpus 接受 nan 与 inf；它们换算成 Docker 的限额时结果没有定义。
	if math.IsNaN(s.CPUs) || s.CPUs > MaxCPUs {
		return fmt.Errorf("槽位 %s 的 CPU 限额无效：须为不超过 %d 的数", s.ID, MaxCPUs)
	}
	if s.FakeProc && s.CPUs == 0 && s.MemoryBytes == 0 {
		return fmt.Errorf("槽位 %s：按限额显示 /proc 信息前，须先设置 CPU 或内存上限", s.ID)
	}
	if s.TmuxTools != "" {
		if _, _, err := ParseTmuxTools(s.TmuxTools); err != nil {
			return fmt.Errorf("槽位 %s：%w", s.ID, err)
		}
	}
	switch s.TmuxShell {
	case "", "bash", "zsh", "fish":
	default:
		return fmt.Errorf("槽位 %s 的 tmux shell 类型 %q 不受支持，可选 bash、zsh、fish", s.ID, s.TmuxShell)
	}
	switch s.TmuxMode {
	case "", TmuxRead, TmuxConfirm, TmuxOpen:
	default:
		return fmt.Errorf("槽位 %s 的宿主桥接权限 %q 不受支持，可选 read（只读）、confirm（执行前确认）、open（完全开放）", s.ID, s.TmuxMode)
	}
	return nil
}

var tmuxToolItem = regexp.MustCompile(`^@?[a-z][a-z0-9-]*$`)

// ParseTmuxTools 解析桥接的工具范围 "deny:项,项" 或 "allow:项,项"。
// 项是 tmux-mcp 的工具名或 @组名；项是否存在由 tmux-mcp 在启动时检查。
// "deny:" 后面不带任何项表示不限制。
func ParseTmuxTools(v string) (mode string, items []string, err error) {
	mode, list, ok := strings.Cut(v, ":")
	if !ok || (mode != "allow" && mode != "deny") {
		return "", nil, fmt.Errorf("tmux 工具范围 %q 格式有误，应为 deny:项,项 或 allow:项,项", v)
	}
	for _, it := range strings.Split(list, ",") {
		if it == "" {
			continue
		}
		if !tmuxToolItem.MatchString(it) {
			return "", nil, fmt.Errorf("tmux 工具范围中的 %q 不是工具名或 @组名", it)
		}
		items = append(items, it)
	}
	if mode == "allow" && len(items) == 0 {
		return "", nil, fmt.Errorf("tmux 工具范围 %q 未允许任何工具", v)
	}
	return mode, items, nil
}

// IsProxyEnv 报告一个环境变量名是否属于代理变量。
func IsProxyEnv(k string) bool {
	switch strings.ToLower(k) {
	case "http_proxy", "https_proxy", "all_proxy", "no_proxy", "ftp_proxy":
		return true
	}
	return false
}

func checkIPv4(s string) error {
	a, err := netip.ParseAddr(s)
	if err != nil {
		return fmt.Errorf("%q 不是有效的 IP 地址", s)
	}
	if !a.Is4() {
		return errors.New("须为 IPv4 地址")
	}
	return nil
}

// checkExitIP 检查出口地址：IPv4 或 IPv6，不带区域标识。
func checkExitIP(s string) error {
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" {
		return fmt.Errorf("%q 不是有效的 IP 地址", s)
	}
	return nil
}

// SameIP 报告两个地址是否相同：IPv6 的不同写法（省略零、大小写）以及 IPv4 映射的 IPv6 地址按同一个地址比较。
func SameIP(a, b string) bool {
	x, errx := netip.ParseAddr(a)
	y, erry := netip.ParseAddr(b)
	if errx != nil || erry != nil {
		return a == b
	}
	return x.Unmap() == y.Unmap()
}

// ParseBytes 解析形如 512m、8g 的内存大小；纯数字按字节计。
func ParseBytes(s string) (int64, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return 0, nil
	}
	mult := int64(1)
	switch s[len(s)-1] {
	case 'k':
		mult = 1 << 10
	case 'm':
		mult = 1 << 20
	case 'g':
		mult = 1 << 30
	}
	if mult != 1 {
		s = s[:len(s)-1]
	}
	v, err := strconv.ParseFloat(s, 64)
	// ParseFloat 接受 nan、inf 和超出 int64 的数；它们转成整数的结果没有定义，一律不收。
	if err != nil || math.IsNaN(v) || v < 0 || v*float64(mult) >= maxBytes {
		return 0, fmt.Errorf("无法解析大小 %q", s)
	}
	return int64(v * float64(mult)), nil
}

// maxBytes 是 ParseBytes 接受的上限（不含）：1 EiB，远大于任何实际的内存限额，又在 int64 的范围内。
const maxBytes = float64(1 << 60)

// MaxCPUs 是槽位 CPU 限额的上限。
const MaxCPUs = 4096
