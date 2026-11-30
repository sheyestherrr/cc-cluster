package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
	"github.com/sheyestherrr/cc-cluster/internal/mihomo"
	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/subscription"
)

// DefaultDelayURL 是测延迟时访问的地址：应答只有一个状态码，各地都能访问，
// 常见的代理客户端也用它。
const DefaultDelayURL = "https://www.gstatic.com/generate_204"

// DefaultDelayTimeout 是单个节点测延迟的时限，超过就算不通。
const DefaultDelayTimeout = 5 * time.Second

// DefaultChainDelayTimeout 是接上落地测整条链路时的时限。
const DefaultChainDelayTimeout = 8 * time.Second

// DefaultExitURL 是测试延迟时经测通的节点取出口的地址：应答只有几百字节，给出出口 IP（IPv4 或 IPv6）
// 与国家代码。经落地测试时不取，那时的出口是落地的。
const DefaultExitURL = "https://www.cloudflare.com/cdn-cgi/trace"

// exitFetchParallel 是同时经多少个节点取出口；exitFetchTimeout 是每次请求的时限。
const (
	exitFetchParallel = 32
	exitFetchTimeout  = 8 * time.Second
)

// 测速度的取值（2026-11-30 定）。慢的线路按时间截止；快而延迟高的链式线路，TCP 提速要两秒以上，
// 下载量太小会明显低估。Cloudflare 的接口单次最多 99,999,999 字节，再大返回 403。
const (
	// DefaultSpeedURL 是默认的测速地址：节点多，经出口到它的最后一段短。
	DefaultSpeedURL = "https://speed.cloudflare.com/__down?bytes=50000000"
	// FallbackSpeedURL 在默认地址返回错误或无法连接时使用，只重测一次。
	FallbackSpeedURL = "https://cachefly.cachefly.net/50mb.test"
	// SpeedMaxBytes 与 SpeedTimeout 是每个节点下载量与耗时的上限，先到者为准。
	SpeedMaxBytes = 50_000_000
	SpeedTimeout  = 10 * time.Second
	// DefaultSpeedTop 是未指定节点时测速度的个数：延迟最低的前几个。
	DefaultSpeedTop = 5
	// MaxSpeedNodes 是一次最多测速度的节点数，限制流量；不提供“全部测试”。
	MaxSpeedNodes = 10
	// StaleAfter 之前的结果显示为“结果较旧”。
	StaleAfter = 24 * time.Hour
)

// estimateRTTs 与 estimateBytes 是综合推荐的估计耗时的参数：
// 4 个往返近似一次 TLS 连接加一次请求，1 MiB 代表一次较大的响应。
const (
	estimateRTTs  = 4
	estimateBytes = 1 << 20
)

// DelayOptions 是测延迟的选项，零值表示用默认值。
type DelayOptions struct {
	URL     string
	Timeout time.Duration
	// Network 是发起测速的 Docker 网络，应当与网关的出口网络相同，这样测到的就是网关连它的延迟。
	Network string
	// Landing 不为空时测的是整条链路：经订阅里的每个节点再到这个落地节点。
	// 节点自己能用不代表它肯转发到落地，挑中转时应当这样测。
	Landing string
	// Hosts 把域名固定到给出的地址（已登记节点的首跳地址），与网关里的做法一致。
	Hosts map[string]string
	// ExitURL 是测试订阅节点自身时，经测通的节点取出口的地址；为空时用 DefaultExitURL。
	ExitURL string
	// 以下两项只用于测试订阅中的节点（SubTest、SubSpeedTest）。
	//
	// Names 不为空时只测这些节点（订阅中的名称），不更新订阅的测试时间。
	Names []string
	// KeepExitFor 大于 0 时，这段时间内取得过出口的节点不再取（定期测试用它节省流量）。
	KeepExitFor time.Duration
}

// SpeedOptions 是测速度的选项。测速度前先在同一个容器里测这些节点的延迟。
type SpeedOptions struct {
	DelayOptions
	// Names（见 DelayOptions）为空时先测全部节点的延迟，再测其中延迟最低的前 Top 个（默认 DefaultSpeedTop），
	// 跳过提示项；不为空时只测这些节点的延迟与速度。
	Top int
	// SpeedURL 是测速地址；为空时用 DefaultSpeedURL，无法访问时改用 FallbackSpeedURL 重测一次。
	SpeedURL string
}

// NodeDelay 是订阅里一个节点（或经它到落地的整条链路）最近一次的测试结果。
type NodeDelay struct {
	Name   string
	Type   string
	Server string
	// DelayMS 是经该节点访问测试地址的耗时（毫秒，含握手）；0 表示没测过，model.DelayFailed 表示不通。
	DelayMS int
	// Speed 是最近一次测得的下载速度；没测过时为空。
	Speed *model.LineSpeed
	// EstimateMS 是综合推荐所用的估计耗时（毫秒）：4 × 延迟 + 1 MiB ÷ 速度；
	// 不可用或没有测得速度时为 0。
	EstimateMS int
	// Recommended 表示估计耗时最短，即综合推荐的第一个；提示项不参与。
	Recommended bool
	// Exit 是节点自身最近一次出口预评估探测到的出口；经落地的结果里为空（出口由落地决定）。
	Exit *model.ExitProbe
	// LastExit 是节点自身最近一次测试延迟时取得的出口（IP 与国家）；经落地的结果里为空。
	LastExit *model.ExitProbe
	// TestedAt、Fails 与 DelayError 是节点自身最近一次测得延迟的时间、连续不可用的次数与最近一次不可用的原因；
	// 经落地的结果里为空。
	TestedAt   time.Time
	Fails      int
	DelayError string
	// Info 表示名称像订阅里的提示项（剩余流量、到期时间等），自动挑选时跳过。
	Info bool
	// Region 是从名称里认出的国家或地区（两位大写代码），认不出或是提示项时为空。
	Region string
	// Hash 是片段内容的指纹（model.ProxyHash），用来对上已经登记的节点。
	Hash string
}

// Usable 报告该节点是否测通。
func (d NodeDelay) Usable() bool { return d.DelayMS > 0 }

// LatestExit 返回最近取得的出口：测试延迟时取得的与出口预评估中较新的一个；都没有时为空。
func (d NodeDelay) LatestExit() *model.ExitProbe {
	if d.LastExit == nil || (d.Exit != nil && d.Exit.At.After(d.LastExit.At)) {
		return d.Exit
	}
	return d.LastExit
}

// DelayText 返回延迟的显示文本。
func (d NodeDelay) DelayText() string {
	switch {
	case d.DelayMS > 0:
		return fmt.Sprintf("%d ms", d.DelayMS)
	case d.DelayMS == model.DelayFailed:
		return "不可用"
	}
	return "未测试"
}

// SpeedText 返回速度的显示文本。
func (d NodeDelay) SpeedText() string {
	switch {
	case d.Speed == nil:
		return "未测试"
	case d.Speed.BPS > 0:
		return FormatSpeed(d.Speed.BPS)
	}
	return "测速地址无法访问"
}

// FormatSpeed 把字节/秒写成带单位的短形式（按 1024 进位）：不到 1 MB/s 时用 KB/s，
// 与流量速率的写法相同（不到 100 保留一位小数）。
func FormatSpeed(bps int64) string {
	const unit = 1024
	if bps < unit {
		return fmt.Sprintf("%d B/s", bps)
	}
	v, i := float64(bps)/unit, 0
	for ; v >= unit && i < 2; i++ {
		v /= unit
	}
	if v >= 100 {
		return fmt.Sprintf("%.0f %cB/s", v, "KMG"[i])
	}
	return fmt.Sprintf("%.1f %cB/s", v, "KMG"[i])
}

// Stale 报告该时间的结果是否较旧（超过 StaleAfter）。
func Stale(at, now time.Time) bool { return !at.IsZero() && now.Sub(at) > StaleAfter }

// SubDelays 返回订阅里各节点自身最近一次的结果，按综合推荐排序（见 recommend）。
func SubDelays(sub model.Subscription) []NodeDelay {
	return subLines(sub, true, func(p model.SubProxy, _ string) (int, *model.LineSpeed) { return p.DelayMS, p.Speed })
}

// ViaDelays 返回订阅里各节点经落地 landing 的整条链路最近一次的结果，排序同 SubDelays。
// 落地的配置变更后，以前的结果不再使用，全部视为未测试。
func ViaDelays(sub model.Subscription, landing model.Node) []NodeDelay {
	v := viaResult(sub, landing)
	return subLines(sub, false, func(_ model.SubProxy, hash string) (int, *model.LineSpeed) {
		l := v.Lines[hash]
		return l.DelayMS, l.Speed
	})
}

// ViaTestedAt 返回最近一次经落地 landing 测试全部节点延迟的时间；没测过时为零值。
func ViaTestedAt(sub model.Subscription, landing model.Node) time.Time {
	return viaResult(sub, landing).TestedAt
}

func viaResult(sub model.Subscription, landing model.Node) model.ViaResult {
	v, ok := sub.Via[landing.ID]
	if !ok || v.LandingHash != model.ProxyHash(landing.Proxy) {
		return model.ViaResult{}
	}
	return v
}

// subLines 列出订阅里的节点与 result 给出的结果；self 为 true 时是节点自身的结果，
// 带上出口预评估、测试时取得的出口、测试时间与连续不可用的次数。
func subLines(sub model.Subscription, self bool, result func(p model.SubProxy, hash string) (int, *model.LineSpeed)) []NodeDelay {
	res := make([]NodeDelay, len(sub.Proxies))
	for i, p := range sub.Proxies {
		n := model.Node{Proxy: p.Proxy}
		typ, _ := p.Proxy["type"].(string)
		hash := model.ProxyHash(p.Proxy)
		res[i] = NodeDelay{
			Name: p.Name, Type: typ, Server: fmt.Sprintf("%s:%d", n.Server(), n.Port()),
			Info: subscription.IsInfoName(p.Name), Hash: hash,
		}
		res[i].DelayMS, res[i].Speed = result(p, hash)
		if self {
			res[i].Exit, res[i].LastExit = p.Exit, p.LastExit
			res[i].TestedAt, res[i].Fails, res[i].DelayError = p.TestedAt, p.Fails, p.DelayError
		}
		if !res[i].Info {
			res[i].Region = model.RegionFromName(p.Name)
		}
	}
	recommend(res)
	return res
}

// recommend 按综合推荐排序：测得速度的可用节点按估计耗时从短到长排在最前，
// 其后是没有测得速度的可用节点（按延迟从低到高），再后是没测过的和不通的，各自保持订阅里的顺序。
// 估计耗时最短的标为推荐，跳过提示项。
//
// 只按延迟会选到慢的线路；估计耗时在延迟相近时由速度决定，速度都够用时由延迟决定。
func recommend(res []NodeDelay) {
	for i := range res {
		res[i].EstimateMS, res[i].Recommended = 0, false
		if d := res[i]; d.DelayMS > 0 && d.Speed != nil && d.Speed.BPS > 0 {
			res[i].EstimateMS = estimateRTTs*d.DelayMS + int(int64(estimateBytes)*1000/d.Speed.BPS)
		}
	}
	group := func(d NodeDelay) int {
		switch {
		case d.EstimateMS > 0:
			return 0
		case d.DelayMS > 0:
			return 1
		case d.DelayMS == 0:
			return 2
		}
		return 3
	}
	sort.SliceStable(res, func(i, j int) bool {
		gi, gj := group(res[i]), group(res[j])
		switch {
		case gi != gj:
			return gi < gj
		case gi == 0:
			return res[i].EstimateMS < res[j].EstimateMS
		case gi == 1:
			return res[i].DelayMS < res[j].DelayMS
		}
		return false
	})
	for i := range res {
		if res[i].EstimateMS > 0 && !res[i].Info {
			res[i].Recommended = true
			break
		}
	}
}

// Fastest 返回测通的节点里延迟最低的那个，跳过提示项。
func Fastest(delays []NodeDelay) (NodeDelay, bool) {
	best, found := NodeDelay{}, false
	for _, d := range delays {
		if d.Usable() && !d.Info && (!found || d.DelayMS < best.DelayMS) {
			best, found = d, true
		}
	}
	return best, found
}

// Best 返回综合推荐的节点；没有节点测得速度时返回延迟最低的。第二个返回值表示找到了，
// 第三个表示找到的是推荐的（而不是延迟最低的）。
func Best(delays []NodeDelay) (best NodeDelay, found, recommended bool) {
	for _, d := range delays {
		if d.Recommended {
			return d, true, true
		}
	}
	best, found = Fastest(delays)
	return best, found, false
}

// testTarget 读取要测的订阅，以及指定了落地时的落地节点。
func (e *Engine) testTarget(id, landingID string) (model.Subscription, *model.Node, error) {
	sub, err := e.st.Sub(id)
	if err != nil {
		return sub, nil, err
	}
	if len(sub.Proxies) == 0 {
		return sub, nil, fmt.Errorf("订阅 %s 中没有节点", id)
	}
	if landingID == "" {
		return sub, nil, nil
	}
	landing, err := e.st.Node(landingID)
	if err != nil {
		return sub, nil, err
	}
	if landing.Role != model.RoleLanding {
		return sub, nil, fmt.Errorf("节点 %s 的角色不是落地", landing.ID)
	}
	return sub, &landing, nil
}

// SubTest 对订阅里的全部节点（指定了 Names 时只对这些节点）测一次延迟，结果随订阅保存并返回订阅中全部节点的结果（排序同 SubDelays）。
// 指定了落地时测的是整条链路，结果按落地另行保存，不覆盖节点自身的结果。
//
// 测速在一个一次性的容器里进行：用网关镜像里的同一个核心，接在出口网络上，
// 没有 TUN、没有任何能力，也不对外监听；节点配置经归档接口写入，不经过命令行。
func (e *Engine) SubTest(ctx context.Context, id string, opt DelayOptions) (res []NodeDelay, err error) {
	defer func() {
		named := map[string]bool{}
		for _, n := range opt.Names {
			named[n] = true
		}
		total, ok := 0, 0
		for _, d := range res {
			if len(named) > 0 && !named[d.Name] {
				continue
			}
			total++
			if d.Usable() {
				ok++
			}
		}
		detail := fmt.Sprintf("%d 个节点中 %d 个可用", total, ok)
		if len(named) > 0 {
			detail = fmt.Sprintf("测试了 %d 个指定的节点，%d 个可用", total, ok)
		}
		if opt.Landing != "" {
			detail += "（经落地 " + opt.Landing + "）"
		}
		e.record("sub.test", id, err, detail)
	}()
	return e.subTest(ctx, id, opt)
}

// subTest 是 SubTest 的测试部分，不写操作记录（定期测试只在失败时写）。
func (e *Engine) subTest(ctx context.Context, id string, opt DelayOptions) ([]NodeDelay, error) {
	sub, landing, err := e.testTarget(id, opt.Landing)
	if err != nil {
		return nil, err
	}
	idx, err := lineIndexes(sub, opt.Names)
	if err != nil {
		return nil, err
	}
	fragments := make([]map[string]any, len(idx))
	for k, i := range idx {
		fragments[k] = sub.Proxies[i].Proxy
	}
	var via map[string]any
	var delays []int
	var reasons []string
	var exits []*model.ExitProbe
	if landing != nil {
		via = landing.Proxy
		e.logf("正在测试订阅 %s 的 %d 个节点经落地 %s 的整条链路", id, len(fragments), landing.ID)
		delays, err = e.measureDelays(ctx, fragments, via, opt)
	} else {
		e.logf("正在测试订阅 %s 的 %d 个节点的延迟", id, len(fragments))
		now := time.Now()
		delays, reasons, exits, err = e.delaysAndExits(ctx, fragments, func(k int) bool {
			p := sub.Proxies[idx[k]]
			if len(opt.Names) == 0 && subscription.IsInfoName(p.Name) {
				return true
			}
			return opt.KeepExitFor > 0 && p.LastExit != nil && now.Sub(p.LastExit.At) < opt.KeepExitFor
		}, opt)
	}
	if err != nil {
		return nil, err
	}
	ups := make([]lineUpdate, len(idx))
	for k, i := range idx {
		ups[k] = lineUpdate{name: sub.Proxies[i].Name, proxy: sub.Proxies[i].Proxy, delay: delays[k]}
		if reasons != nil {
			ups[k].reason = reasons[k]
		}
		if exits != nil {
			ups[k].exit = exits[k]
		}
	}
	return e.saveLines(id, landing, ups, len(opt.Names) == 0)
}

// lineIndexes 返回要测试的节点在订阅中的序号：names 为空时是全部节点，否则是这些名称的节点（去重，保持给出的顺序）。
func lineIndexes(sub model.Subscription, names []string) ([]int, error) {
	var idx []int
	if len(names) == 0 {
		for i := range sub.Proxies {
			idx = append(idx, i)
		}
		return idx, nil
	}
	seen := map[int]bool{}
	for _, name := range names {
		i := slices.IndexFunc(sub.Proxies, func(p model.SubProxy) bool { return p.Name == name })
		if i < 0 {
			return nil, fmt.Errorf("订阅 %s 中没有名为 %s 的节点；可用 sub nodes %s 查看", sub.ID, name, sub.ID)
		}
		if !seen[i] {
			seen[i] = true
			idx = append(idx, i)
		}
	}
	return idx, nil
}

// delaysAndExits 在同一个测试容器里测全部节点的延迟，再经测通的节点各取一次出口（skip 为真的跳过，例如提示项）。
// reasons 是各节点不可用的原因。出口取不到不算失败：对应的项为空。
func (e *Engine) delaysAndExits(ctx context.Context, proxies []map[string]any, skip func(i int) bool, opt DelayOptions) (delays []int, reasons []string, exits []*model.ExitProbe, err error) {
	p, stop, err := e.startProbe(ctx, proxies, nil, opt, true)
	if err != nil {
		return nil, nil, nil, err
	}
	defer stop()
	delays, reasons, err = p.results(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	var lines []int
	for i, d := range delays {
		if d > 0 && !skip(i) {
			lines = append(lines, i)
		}
	}
	return delays, reasons, p.exits(ctx, lines, opt.ExitURL), nil
}

// SubSpeedTest 测订阅里节点的下载速度，结果随订阅保存并返回（排序同 SubDelays）。
// 先在同一个容器里测这些节点的延迟，只对可用的测速度；逐个进行，避免相互挤占带宽。
// 每个节点最多下载 SpeedMaxBytes、最长 SpeedTimeout。
func (e *Engine) SubSpeedTest(ctx context.Context, id string, opt SpeedOptions) (res []NodeDelay, err error) {
	tested := 0
	defer func() {
		detail := fmt.Sprintf("测试了 %d 个节点的速度", tested)
		if opt.Landing != "" {
			detail += "（经落地 " + opt.Landing + "）"
		}
		e.record("sub.speed", id, err, detail)
	}()
	urls := []string{DefaultSpeedURL, FallbackSpeedURL}
	if opt.SpeedURL != "" {
		if err := checkURL(opt.SpeedURL, "测速地址"); err != nil {
			return nil, err
		}
		urls = []string{opt.SpeedURL}
	}
	top := opt.Top
	if top <= 0 {
		top = DefaultSpeedTop
	}
	if top > MaxSpeedNodes || len(opt.Names) > MaxSpeedNodes {
		return nil, fmt.Errorf("一次最多测试 %d 个节点的速度", MaxSpeedNodes)
	}
	sub, landing, err := e.testTarget(id, opt.Landing)
	if err != nil {
		return nil, err
	}

	// 参加测试的节点（在订阅中的序号）：指定了名称时只有这些，否则是全部节点。
	idx, err := lineIndexes(sub, opt.Names)
	if err != nil {
		return nil, err
	}
	fragments := make([]map[string]any, len(idx))
	for k, i := range idx {
		fragments[k] = sub.Proxies[i].Proxy
	}
	var via map[string]any
	what := "节点自身"
	if landing != nil {
		via = landing.Proxy
		what = "经落地 " + landing.ID + " 的整条链路"
	}
	if len(opt.Names) > 0 {
		e.logf("正在测试订阅 %s 中 %d 个节点（%s）的延迟与速度", id, len(idx), what)
	} else {
		e.logf("正在测试订阅 %s 的 %d 个节点（%s）的延迟，再测试其中延迟最低的 %d 个的速度", id, len(idx), what, top)
	}

	p, stop, err := e.startProbe(ctx, fragments, via, opt.DelayOptions, true)
	if err != nil {
		return nil, err
	}
	defer stop()
	delays, reasons, err := p.results(ctx)
	if err != nil {
		return nil, err
	}
	// 测速度的：延迟测试可用的；未指定名称时取其中延迟最低的前 top 个，跳过提示项。
	var pick []int
	for k, i := range idx {
		if delays[k] > 0 && (len(opt.Names) > 0 || !subscription.IsInfoName(sub.Proxies[i].Name)) {
			pick = append(pick, k)
		}
	}
	if len(opt.Names) == 0 {
		sort.SliceStable(pick, func(a, b int) bool { return delays[pick[a]] < delays[pick[b]] })
		if len(pick) > top {
			pick = pick[:top]
		}
	}
	// 测节点自身时顺带经测通的节点取出口；经落地时出口是落地的，不取。
	var exits []*model.ExitProbe
	if landing == nil {
		var lines []int
		for k, i := range idx {
			if delays[k] > 0 && (len(opt.Names) > 0 || !subscription.IsInfoName(sub.Proxies[i].Name)) {
				lines = append(lines, k)
			}
		}
		exits = p.exits(ctx, lines, opt.ExitURL)
	}
	speeds := make([]*model.LineSpeed, len(idx))
	for n, k := range pick {
		e.logf("正在测试节点 %s 的速度（%d/%d）", sub.Proxies[idx[k]].Name, n+1, len(pick))
		s, err := measureSpeed(urls, func(u string) (download, error) { return p.download(ctx, k, u) })
		if err != nil {
			return nil, err
		}
		s.At = time.Now().UTC()
		speeds[k] = &s
		tested++
	}
	stop()

	ups := make([]lineUpdate, len(idx))
	for k, i := range idx {
		ups[k] = lineUpdate{name: sub.Proxies[i].Name, proxy: sub.Proxies[i].Proxy, delay: delays[k], reason: reasons[k], speed: speeds[k]}
		if exits != nil {
			ups[k].exit = exits[k]
		}
	}
	return e.saveLines(id, landing, ups, len(opt.Names) == 0)
}

// lineUpdate 是一次测试得到的一个节点的结果。
type lineUpdate struct {
	name  string
	proxy map[string]any
	delay int
	// reason 是不可用的原因；经落地测试时为空。
	reason string
	// speed 在这次没有测速度时为空，保留以前的结果。
	speed *model.LineSpeed
	// exit 是这次取得的出口；没有取到（不可用、经落地测试或接口无应答）时为空，保留以前的结果。
	exit *model.ExitProbe
}

// saveLines 把测试结果写回订阅并返回新的结果（排序同 SubDelays）。landing 不为空时写到该落地名下。
// full 表示测了全部节点的延迟，同时更新测试时间；节点自身的结果另记一笔历史。
//
// 测试期间不占着数据目录的锁；写回时重新读取，订阅在此期间被刷新过的话只更新配置仍然相同的节点。
func (e *Engine) saveLines(id string, landing *model.Node, ups []lineUpdate, full bool) ([]NodeDelay, error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	cur, err := e.st.Sub(id)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if landing == nil {
		byName := make(map[string][]int, len(ups))
		for k, u := range ups {
			byName[u.name] = append(byName[u.name], k)
		}
		for i := range cur.Proxies {
			for _, k := range byName[cur.Proxies[i].Name] {
				if u := ups[k]; sameJSON(u.proxy, cur.Proxies[i].Proxy) {
					p := &cur.Proxies[i]
					p.DelayMS, p.TestedAt = u.delay, now
					if u.delay > 0 {
						p.Fails, p.DelayError = 0, ""
					} else {
						p.Fails, p.DelayError = p.Fails+1, u.reason
					}
					if u.speed != nil {
						p.Speed = u.speed
					}
					if u.exit != nil {
						p.LastExit = u.exit
					}
					break
				}
			}
		}
		if full {
			cur.TestedAt = now
		}
	} else {
		hash := model.ProxyHash(landing.Proxy)
		v := cur.Via[landing.ID]
		if v.LandingHash != hash || v.Lines == nil {
			v = model.ViaResult{LandingHash: hash, Lines: map[string]model.ViaLine{}}
		}
		live := make(map[string]bool, len(cur.Proxies))
		for _, p := range cur.Proxies {
			live[model.ProxyHash(p.Proxy)] = true
		}
		for _, u := range ups {
			h := model.ProxyHash(u.proxy)
			if !live[h] {
				continue
			}
			l := v.Lines[h]
			l.DelayMS = u.delay
			if u.speed != nil {
				l.Speed = u.speed
			}
			v.Lines[h] = l
		}
		if full {
			v.TestedAt = now
		}
		if cur.Via == nil {
			cur.Via = map[string]model.ViaResult{}
		}
		cur.Via[landing.ID] = v
	}
	nodes, err := e.st.Nodes()
	if err != nil {
		return nil, err
	}
	pruneVia(&cur, nodes)
	if err := e.st.SaveSub(cur, false); err != nil {
		return nil, err
	}
	if landing != nil {
		return ViaDelays(cur, *landing), nil
	}
	res := SubDelays(cur)
	if full {
		// 测通了几个另记一笔历史，看一个订阅的质量随时间的变化。提示项不算在内。
		m := model.Metric{T: now, Kind: model.MetricSub, Sub: cur.ID}
		for _, d := range res {
			if d.Info {
				continue
			}
			m.Total++
			if d.DelayMS > 0 {
				m.Usable++
			}
		}
		e.recordMetric(m)
	}
	return res, nil
}

// pruneVia 删除经落地的结果中已不在订阅里的节点，以及落地已删除或配置已变更的整组结果。
func pruneVia(sub *model.Subscription, nodes []model.Node) {
	if len(sub.Via) == 0 {
		return
	}
	landings := map[string]string{}
	for _, n := range nodes {
		if n.Role == model.RoleLanding {
			landings[n.ID] = model.ProxyHash(n.Proxy)
		}
	}
	live := make(map[string]bool, len(sub.Proxies))
	for _, p := range sub.Proxies {
		live[model.ProxyHash(p.Proxy)] = true
	}
	for id, v := range sub.Via {
		if h, ok := landings[id]; !ok || h != v.LandingHash {
			delete(sub.Via, id)
			continue
		}
		for h := range v.Lines {
			if !live[h] {
				delete(v.Lines, h)
			}
		}
	}
	if len(sub.Via) == 0 {
		sub.Via = nil
	}
}

// measureDelays 返回与 proxies 一一对应的延迟（毫秒），不通的是 model.DelayFailed。
// via 不为空时每个节点后面接上这个落地，测整条链路。
func (e *Engine) measureDelays(ctx context.Context, proxies []map[string]any, via map[string]any, opt DelayOptions) ([]int, error) {
	p, stop, err := e.startProbe(ctx, proxies, via, opt, false)
	if err != nil {
		return nil, err
	}
	defer stop()
	return p.delays(ctx)
}

// checkURL 检查测试用的地址是 http 或 https 地址。
func checkURL(s, what string) error {
	if u, err := url.Parse(s); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s %q 无效，须为 http 或 https 地址", what, s)
	}
	return nil
}

// probe 是测试用的一次性容器：用网关镜像里的同一个核心，接在出口网络上，
// 没有 TUN、没有任何能力，也不对外监听；节点配置经归档接口写入，不经过命令行。
type probe struct {
	e       *Engine
	id      string
	names   []string
	target  string
	timeout time.Duration
}

// startProbe 启动测试用的容器并等核心就绪。listen 为 true 时每条线路在容器的回环地址上有一个入口，
// 用于下载测速文件。stop 删除容器，可以调用多次。
func (e *Engine) startProbe(ctx context.Context, proxies []map[string]any, via map[string]any, opt DelayOptions, listen bool) (p *probe, stop func(), err error) {
	if e.dk == nil {
		return nil, nil, errors.New("测试节点需要连接 Docker")
	}
	target := opt.URL
	if target == "" {
		target = DefaultDelayURL
	}
	if err := checkURL(target, "测试地址"); err != nil {
		return nil, nil, err
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = DefaultDelayTimeout
		if via != nil { // 两跳的握手更久
			timeout = DefaultChainDelayTimeout
		}
	}
	network := opt.Network
	if network == "" {
		network = e.DefaultEgressNetwork()
	}
	image := e.cl.GatewayImage
	if has, err := e.dk.ImageExists(ctx, image); err != nil {
		return nil, nil, err
	} else if !has {
		return nil, nil, fmt.Errorf("本机未找到网关镜像 %s；请先%s", image, imageHint(image))
	}
	if err := e.ensureEgressNetwork(ctx, network); err != nil {
		return nil, nil, err
	}
	proxies, hosts := e.probeOnHost(ctx, network, proxies, opt.Hosts)
	config, names, err := mihomo.RenderLineProbe(proxies, via, hosts, listen)
	if err != nil {
		return nil, nil, err
	}

	id, err := e.dk.ContainerCreate(ctx, "", dockerapi.ContainerSpec{
		Image:      image,
		Entrypoint: []string{"mihomo"},
		Cmd:        []string{"-d", mihomo.HomeDir, "-f", mihomo.DelayConfigPath},
		Labels:     e.labels(roleHelper, ""),
		HostConfig: dockerapi.HostConfig{
			NetworkMode: network,
			CapDrop:     []string{"ALL"},
			SecurityOpt: []string{"no-new-privileges"},
			Init:        dockerapi.Bool(true),
			PidsLimit:   512,
			LogConfig:   &dockerapi.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "1m"}},
		},
	})
	if err != nil {
		return nil, nil, err
	}
	// 清理不随调用方的取消而中断：容器里有节点凭据，不能留下。
	removed := false
	stop = func() {
		if removed {
			return
		}
		removed = true
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		_ = e.dk.ContainerRemove(cctx, id)
	}
	defer func() {
		if err != nil {
			stop()
		}
	}()
	err = e.dk.CopyTo(ctx, id, mihomo.HomeDir, map[string]dockerapi.File{
		"delay.yaml": {Data: config, Mode: 0o600},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("写入测试所用的配置：%w", err)
	}
	if err = e.dk.ContainerStart(ctx, id); err != nil {
		return nil, nil, err
	}
	err = poll(ctx, 20*time.Second, 200*time.Millisecond, func() (bool, error) {
		c, err := e.dk.ContainerInspect(ctx, id)
		if err != nil {
			return false, err
		}
		if !c.State.Running {
			// 核心不接受配置时直接退出，多半是订阅里有它不认识的节点写法。
			stdout, stderr, _ := e.dk.ContainerLogs(ctx, id)
			return false, &configError{detail: lastLines(strings.TrimSpace(stdout+stderr), 3)}
		}
		_, err = e.sh(ctx, id, "test -S "+mihomo.SocketPath)
		var xe *exitError
		if errors.As(err, &xe) {
			return false, nil
		}
		return err == nil, err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("测试所用的核心未就绪：%w", err)
	}
	return &probe{e: e, id: id, names: names, target: target, timeout: timeout}, stop, nil
}

// probeOnHost 把服务器为本机回环地址的首跳片段改连宿主在出口网络上的地址，hosts 中指向回环地址的
// 一并改（做法同网关，见 mihomo.Input.HostAddr）；经落地测试时落地由首跳连接，不在此列。
// 取不到宿主地址时（例如 Docker Desktop）记一条提醒并保持原样，这些节点测试结果为不可用。
// 不修改传入的片段。
func (e *Engine) probeOnHost(ctx context.Context, network string, proxies []map[string]any, hosts map[string]string) ([]map[string]any, map[string]string) {
	local := func(s any) bool {
		str, _ := s.(string)
		return model.IsLoopbackHost(str)
	}
	need := false
	for _, p := range proxies {
		need = need || local(p["server"])
	}
	for _, v := range hosts {
		need = need || local(v)
	}
	if !need {
		return proxies, hosts
	}
	host, err := e.hostAddr(ctx, network)
	if err != nil {
		e.logf("提醒：%v", err)
		return proxies, hosts
	}
	out := make([]map[string]any, len(proxies))
	for i, p := range proxies {
		out[i] = p
		if local(p["server"]) {
			out[i] = maps.Clone(p)
			out[i]["server"] = host.String()
		}
	}
	h := maps.Clone(hosts)
	for k, v := range h {
		if local(v) {
			h[k] = host.String()
		}
	}
	return out, h
}

// delayParallel 是逐条测延迟时同时进行的请求数。
const delayParallel = 64

// delayGrace 是每条线路的请求在核心的时限之外多等的时间；超过后由 curl 中止，这条线路记为不通。
const delayGrace = 5 * time.Second

// delayCollect 在 curl 结束后逐行输出“线路名<Tab>核心的应答”，最后一行是 curl 的最后一条报错，随后删除临时目录。
const delayCollect = ` 2>err
for n in "$@"; do printf '%s\t%s\n' "$n" "$(cat "$n" 2>/dev/null)"; done
printf 'curl\t%s\n' "$(tail -n 1 err)"
cd / && rm -rf "$d"`

// delays 测全部线路的延迟：容器里的 curl 并发地经控制接口逐条请求，每条各自限时，超时或失败的记为不通。
// 不用核心的整组接口：它要等组内每条线路都返回，一条线路超过时限仍不返回时，整组的结果都拿不到。
func (p *probe) delays(ctx context.Context) ([]int, error) {
	delays, _, err := p.results(ctx)
	return delays, err
}

// results 与 delays 相同，另外给出各条线路不可用的原因（可用的为空）。
func (p *probe) results(ctx context.Context) ([]int, []string, error) {
	if len(p.names) == 0 {
		return nil, nil, nil
	}
	query := url.Values{"url": {p.target}, "timeout": {fmt.Sprint(p.timeout.Milliseconds())}}.Encode()
	var b strings.Builder
	fmt.Fprintf(&b, "set -- %s\n", strings.Join(p.names, " "))
	fmt.Fprintf(&b, "d=$(mktemp -d) && cd \"$d\" || exit 1\ncurl -sS -Z --parallel-max %d -m %d --unix-socket %s",
		delayParallel, int((p.timeout + delayGrace).Seconds()), mihomo.SocketPath)
	// 线路名由 RenderLineProbe 生成（n0、c0 这样的字母加数字），可以直接写进命令；测试地址经过编码，不含单引号。
	for _, n := range p.names {
		fmt.Fprintf(&b, " -o %s 'http://localhost/proxies/%s/delay?%s'", n, url.PathEscape(n), query)
	}
	b.WriteString(delayCollect)
	out, err := p.e.sh(ctx, p.id, b.String())
	if err != nil {
		return nil, nil, fmt.Errorf("发起延迟测试：%w", err)
	}
	return parseDelays(out, p.names)
}

// exitSep 分隔各条线路取出口的应答。
const exitSep = "\n@@cc-exit "

// exits 经 lines 中的各条线路（需要启动时带入口）访问 target（为空时用 DefaultExitURL）各取一次出口，
// 结果与线路一一对应，取不到的为空。同时进行至多 exitFetchParallel 个请求；整体失败只记一条提醒。
func (p *probe) exits(ctx context.Context, lines []int, target string) []*model.ExitProbe {
	out := make([]*model.ExitProbe, len(p.names))
	if len(lines) == 0 {
		return out
	}
	if target == "" {
		target = DefaultExitURL
	}
	// 地址放在 shell 的单引号里传给 curl。
	if err := checkURL(target, "出口地址"); err != nil || strings.ContainsAny(target, "'\\") {
		p.e.logf("提醒：出口地址 %q 无效，未取出口", target)
		return out
	}
	set := make([]string, len(lines))
	for k, i := range lines {
		set[k] = strconv.Itoa(i)
	}
	script := fmt.Sprintf(`set -- %s
d=$(mktemp -d) && cd "$d" || exit 1
n=0
for i in "$@"; do
  curl -s -m %d --max-filesize 65536 -o "$i" -x "socks5h://127.0.0.1:$((%d + i))" '%s' &
  n=$((n + 1)); [ $((n %% %d)) -eq 0 ] && wait
done
wait
for i in "$@"; do printf '%s%%s\n' "$i"; cat "$i" 2>/dev/null; done
cd / && rm -rf "$d"`, strings.Join(set, " "), int(exitFetchTimeout.Seconds()), mihomo.SpeedPortBase, target, exitFetchParallel, exitSep)
	res, err := p.e.sh(ctx, p.id, script)
	if err != nil {
		p.e.logf("提醒：未能经节点取出口：%v", err)
		return out
	}
	at := time.Now().UTC().Truncate(time.Second)
	for _, part := range strings.Split(res, exitSep)[1:] {
		num, body, _ := strings.Cut(part, "\n")
		i, err := strconv.Atoi(num)
		if err != nil || i < 0 || i >= len(out) {
			continue
		}
		if info, ok := parseExit(body); ok {
			out[i] = &model.ExitProbe{IP: info.IP, TZ: info.TZ, Country: info.Country, Org: info.Org, At: at}
		}
	}
	return out
}

// download 经第 i 条线路的入口下载测速文件。参数直接传给 curl，不经过 shell。
func (p *probe) download(ctx context.Context, i int, target string) (download, error) {
	res, err := p.e.dk.Exec(ctx, p.id, []string{
		"curl", "-sS", "-o", "/dev/null",
		"-r", fmt.Sprintf("0-%d", SpeedMaxBytes-1),
		"-m", strconv.Itoa(int(SpeedTimeout.Seconds())),
		"-x", fmt.Sprintf("socks5h://127.0.0.1:%d", mihomo.SpeedPortBase+i),
		"-w", "%{http_code} %{size_download} %{time_starttransfer} %{time_total}",
		target,
	}, dockerapi.ExecOptions{})
	if err != nil {
		return download{}, fmt.Errorf("发起速度测试：%w", err)
	}
	return parseDownload(res.Stdout, res.Stderr, res.ExitCode), nil
}

// download 是一次下载的结果，取自 curl 的 -w 输出。
type download struct {
	code  int // HTTP 状态码，未收到响应时为 0
	bytes int64
	// first 是收到首字节的时刻，total 是结束的时刻（秒，从发起请求算起）。
	first, total float64
	exit         int
	msg          string // curl 的报错
}

func parseDownload(stdout, stderr string, exit int) download {
	d := download{exit: exit, msg: strings.TrimPrefix(lastLines(strings.TrimSpace(stderr), 1), "curl: ")}
	if f := strings.Fields(stdout); len(f) == 4 {
		d.code, _ = strconv.Atoi(f[0])
		d.bytes, _ = strconv.ParseInt(f[1], 10, 64)
		d.first, _ = strconv.ParseFloat(f[2], 64)
		d.total, _ = strconv.ParseFloat(f[3], 64)
	}
	return d
}

// rate 返回下载速度（字节/秒）；没有下载到数据时返回 0 和原因。
// 速度按首字节之后的时间计算，不含握手与等待响应的时间；到时限被中止（curl 退出码 28）的按已收到的数据计算。
func (d download) rate() (int64, string) {
	if d.code >= 200 && d.code < 300 && d.bytes > 0 {
		dt := d.total - d.first
		if dt < 0.001 {
			dt = 0.001
		}
		return int64(float64(d.bytes) / dt), ""
	}
	switch {
	case d.code >= 300:
		return 0, fmt.Sprintf("HTTP %d", d.code)
	case d.msg != "":
		return 0, d.msg
	case d.exit != 0:
		return 0, fmt.Sprintf("curl 退出码 %d", d.exit)
	}
	return 0, "未收到数据"
}

// measureSpeed 依次用 urls 中的地址下载，取第一个下载到数据的结果；都失败时记下各地址的原因。
// get 返回错误（容器或 Docker 的问题）时中止。
func measureSpeed(urls []string, get func(url string) (download, error)) (model.LineSpeed, error) {
	why := make([]string, 0, len(urls))
	for _, u := range urls {
		d, err := get(u)
		if err != nil {
			return model.LineSpeed{}, err
		}
		bps, reason := d.rate()
		if bps > 0 {
			return model.LineSpeed{BPS: bps, URL: u}, nil
		}
		host := u
		if pu, err := url.Parse(u); err == nil {
			host = pu.Host
		}
		why = append(why, host+"："+reason)
	}
	return model.LineSpeed{URL: urls[len(urls)-1], Error: strings.Join(why, "；")}, nil
}

// 不可用的原因。核心的延迟接口只区分超时与其他错误，不给出底层的原因。
const (
	reasonTimeout = "超时"
	reasonFailed  = "连接失败"
)

// parseDelays 解析逐条测延迟的输出：每行是“线路名<Tab>核心的应答”，最后一行是 curl 的最后一条报错。
// 应答带正的 delay 时记毫秒；核心报告超时或出错、或请求被 curl 中止（应答为空）的记为不通，reasons 中是原因。
// 没有任何一条线路收到应答时，问题在控制接口本身，返回错误。
func parseDelays(out string, names []string) ([]int, []string, error) {
	got := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(line, "\t"); ok {
			got[k] = strings.TrimSpace(v)
		}
	}
	res := make([]int, len(names))
	reasons := make([]string, len(names))
	answered := false
	for i, name := range names {
		res[i], reasons[i] = model.DelayFailed, reasonTimeout
		body := got[name]
		if body == "" {
			continue
		}
		answered = true
		var r struct {
			Delay   int    `json:"delay"`
			Message string `json:"message"`
		}
		switch {
		case json.Unmarshal([]byte(body), &r) != nil:
			reasons[i] = "核心的应答无法解析"
		case r.Delay > 0:
			res[i], reasons[i] = r.Delay, ""
		case r.Message != "Timeout":
			reasons[i] = reasonFailed
		}
	}
	if !answered && len(names) > 0 {
		why := strings.TrimPrefix(got["curl"], "curl: ")
		if why == "" {
			why = "没有输出"
		}
		return nil, nil, fmt.Errorf("核心的控制接口没有应答：%s", truncate(why, 200))
	}
	return res, reasons, nil
}
