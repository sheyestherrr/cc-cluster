package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/mihomo"
	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// 出口预评估：选用一个节点作为出口之前，在测试用的一次性容器里经它探测出口 IP 与时区，
// 再查询第三方评估。不需要网关或槽位；查询经该节点发出，对方看到的来源就是被评估的出口。

// ExitOptions 是出口预评估的选项，零值表示用默认值。
type ExitOptions struct {
	// Network 是发起评估的 Docker 网络，应与网关的出口网络相同；为空时用默认的出口网络。
	Network string
	// EchoURLs 是出口探测地址；为空时用 model.DefaultEchoURLs。
	EchoURLs []string
	// DelayURL 是探测前确认节点可用的延迟测试地址；为空时用 DefaultDelayURL。
	DelayURL string
}

// ExitEvaluation 是一次出口预评估的结果。
type ExitEvaluation struct {
	Probe model.ExitProbe
	// Report 是第三方评估；两家接口都未响应时为空，原因见 ReportError。
	Report      *model.ExitReport
	ReportError string
}

// evaluateExit 在一次性容器里经 candidate 探测出口，再查询第三方评估：同一个 IP 已有两家都应答过的
// 有效结果时直接沿用，不再查询。transit 不为空时先经该中转再到 candidate，与使用时的路径一致。
// 探测失败返回错误；第三方评估失败只记在 ReportError。不写数据目录，由调用方保存。
func (e *Engine) evaluateExit(ctx context.Context, candidate map[string]any, transit *model.Node, hosts map[string]string, opt ExitOptions) (ExitEvaluation, error) {
	urls := opt.EchoURLs
	if len(urls) == 0 {
		urls = model.DefaultEchoURLs
	}
	for _, u := range urls {
		// 探测地址放在 shell 的单引号里传给 curl。
		if err := checkURL(u, "出口探测地址"); err != nil || strings.ContainsAny(u, "'\\") {
			return ExitEvaluation{}, fmt.Errorf("出口探测地址 %q 无效", u)
		}
	}
	proxies, via := []map[string]any{candidate}, map[string]any(nil)
	if transit != nil {
		proxies, via = []map[string]any{transit.Proxy}, candidate
	}
	p, stop, err := e.startProbe(ctx, proxies, via, DelayOptions{URL: opt.DelayURL, Network: opt.Network, Hosts: hosts}, true)
	if err != nil {
		return ExitEvaluation{}, err
	}
	defer stop()
	// 先测一次延迟：节点不可用时立即报告，不必等每个探测地址各自超时。
	delays, err := p.delays(ctx)
	if err != nil {
		return ExitEvaluation{}, err
	}
	if delays[0] <= 0 {
		if transit != nil {
			return ExitEvaluation{}, fmt.Errorf("经中转 %s 无法连通该节点（延迟测试不可用）%s", transit.ID, hostHint(*transit))
		}
		return ExitEvaluation{}, fmt.Errorf("该节点不可用（延迟测试不可用）%s", hostHint(model.Node{Proxy: candidate}))
	}
	port := mihomo.SpeedPortBase
	info, err := e.probeExit(ctx, p.id, port, urls, true)
	if err != nil {
		return ExitEvaluation{}, fmt.Errorf("出口探测失败：%w", err)
	}
	ev := ExitEvaluation{Probe: model.ExitProbe{IP: info.IP, TZ: info.TZ, Country: info.Country, Org: info.Org, At: time.Now().UTC().Truncate(time.Second)}}
	if transit != nil {
		ev.Probe.Via = transit.ID
	}
	// 用同一个探测地址再测两次：有的节点每次连接换一个出口地址，这样的出口不适合作为槽位的出口。
	seen := []string{info.IP}
	for range 2 {
		if again, err := e.probeExit(ctx, p.id, port, []string{info.URL}, false); err == nil {
			seen = append(seen, again.IP)
		}
	}
	ev.Probe.Seen = otherAddrs(info.IP, seen)
	cached, has := e.cachedExitReport(info.IP)
	if has && len(cached.Sources) >= 2 {
		ev.Report = &cached
		return ev, nil
	}
	r, err := e.queryExitReport(ctx, p.id, port, info.IP, true)
	switch {
	case err != nil && has:
		ev.Report = &cached
	case err != nil:
		ev.ReportError = err.Error()
	case has && len(r.Sources) < len(cached.Sources):
		ev.Report = &cached
	default:
		ev.Report = &r
	}
	return ev, nil
}

// UnstableExitNotice 说明评估时探测到的出口地址不固定。
func UnstableExitNotice(p model.ExitProbe) string {
	return fmt.Sprintf("出口地址不固定（先后探测到 %s），不适合作为槽位的出口", strings.Join(append([]string{p.IP}, p.Seen...), "、"))
}

// EvaluateSubExit 对订阅中名为 name 的节点做出口预评估（本机经一次性容器直连该节点）。
// 探测结果随订阅保存，第三方评估按出口 IP 保存；该节点之后添加为落地时沿用。
func (e *Engine) EvaluateSubExit(ctx context.Context, subID, name string, opt ExitOptions) (ev ExitEvaluation, err error) {
	defer func() {
		detail := name
		if ev.Probe.IP != "" {
			detail += "：出口 " + ev.Probe.IP
		}
		e.record("sub.exit", subID, err, detail)
	}()
	sub, err := e.st.Sub(subID)
	if err != nil {
		return ev, err
	}
	p, ok := sub.Find(name)
	if !ok {
		return ev, fmt.Errorf("订阅 %s 中没有名为 %s 的节点；可用 sub nodes %s 查看", subID, name, subID)
	}
	e.logf("正在评估订阅 %s 中节点 %s 的出口", subID, name)
	ev, err = e.evaluateExit(ctx, p.Proxy, nil, nil, opt)
	if err != nil {
		return ev, err
	}

	// 评估期间不占着数据目录的锁；写回时重新读取，只更新配置仍然相同的条目。
	unlock, err := e.st.Lock()
	if err != nil {
		return ev, err
	}
	defer unlock()
	if ev.Report != nil {
		e.keepExitReport(*ev.Report)
	}
	cur, err := e.st.Sub(subID)
	if err != nil {
		return ev, err
	}
	for i := range cur.Proxies {
		if cur.Proxies[i].Name == name && sameJSON(cur.Proxies[i].Proxy, p.Proxy) {
			probe := ev.Probe
			cur.Proxies[i].Exit = &probe
		}
	}
	if err := e.st.SaveSub(cur, false); err != nil {
		return ev, err
	}
	return ev, nil
}

// SubExit 返回订阅中名为 name 的节点已保存的出口预评估，附上按出口 IP 保存的第三方评估（可能已过期，
// 以检测时间为准）；没有评估过时第二个返回值为 false。
func (e *Engine) SubExit(subID, name string) (ExitEvaluation, bool, error) {
	sub, err := e.st.Sub(subID)
	if err != nil {
		return ExitEvaluation{}, false, err
	}
	p, ok := sub.Find(name)
	if !ok {
		return ExitEvaluation{}, false, fmt.Errorf("订阅 %s 中没有名为 %s 的节点", subID, name)
	}
	if p.Exit == nil {
		return ExitEvaluation{}, false, nil
	}
	ev := ExitEvaluation{Probe: *p.Exit}
	if m, err := e.st.ExitReports(); err == nil {
		if r, ok := m[p.Exit.IP]; ok {
			ev.Report = &r
		}
	}
	return ev, true, nil
}

// adoptExitProbe 把订阅条目上 24 小时内的出口预评估沿用到新添加的落地 n 上：
// 未指定时区时采用探测到的时区（标为自动设置），并带上按出口 IP 保存的有效评估。
func (e *Engine) adoptExitProbe(n *model.Node, p model.SubProxy) {
	if n.Role != model.RoleLanding || p.Exit == nil || time.Since(p.Exit.At) >= exitReportTTL {
		return
	}
	if n.TZ == "" && p.Exit.TZ != "" {
		n.TZ, n.TZAuto = p.Exit.TZ, true
	}
	if r, ok := e.cachedExitReport(p.Exit.IP); ok {
		n.ExitReport = &r
	}
}
