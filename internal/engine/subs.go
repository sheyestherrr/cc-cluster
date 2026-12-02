package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/subscription"
)

// 以下三个函数是引擎与宿主网络打交道的全部入口，测试里替换成假的。
var (
	// fetchSubscription 拉取订阅内容。
	fetchSubscription = func(ctx context.Context, url string) ([]byte, error) {
		return subscription.Fetch(ctx, nil, url)
	}
	// lookupIPv4 在宿主上解析一个域名的 IPv4 地址。
	lookupIPv4 = func(ctx context.Context, host string) ([]netip.Addr, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
	}
)

// fakeIPRange 是 fake-ip 模式的透明代理（Clash / Mihomo 等）返回给客户端的假地址段。
// 宿主或上游路由器在用这种代理时，系统解析器对任何域名都返回这个段里的地址。
var fakeIPRange = netip.MustParsePrefix("198.18.0.0/15")

// IsFakeIP 报告一个地址是否落在 fake-ip 地址段里。
func IsFakeIP(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && fakeIPRange.Contains(a)
}

// resolveFirstHop 在节点的 server 是域名且没有手工指定首跳地址时，在宿主上解析并记进节点。
//
// 网关的主路由表只放行首跳地址，核心不能自己去解析它，所以要事先知道。解析用宿主的系统
// 解析器，结果原样采用：宿主上别的程序怎样到达这台服务器，网关就怎样到达。
//
// 这一点在宿主或上游路由器使用 fake-ip 透明代理的网络里尤其要紧：那里解析到的是假地址，
// 而且只有连这个假地址才通——透明代理靠它认出目标域名。实测中绕开它去连服务器的真实地址，
// 连接反而被透明代理按 TLS 里的域名改了去向，中转的握手认证失败。
//
// 多个地址时取排序后的第一个；已记下的地址仍在解析结果里就不换，配置不会无故变化。
// localhost 不解析：它指宿主本机，网关经宿主在出口网络上的地址连接（见 hostAddr）。
func resolveFirstHop(ctx context.Context, n *model.Node) error {
	if !n.ServerIsDomain() || model.IsLoopbackHost(n.Server()) || (n.ConnectIPv4 != "" && !n.ConnectAuto) {
		return nil
	}
	addrs, err := lookupIPv4(ctx, n.Server())
	if err != nil || len(addrs) == 0 {
		return fmt.Errorf("无法解析节点 %s 的服务器地址 %s；请检查宿主的网络，或用 --connect-ipv4 指定", n.ID, n.Server())
	}
	for i := range addrs {
		addrs[i] = addrs[i].Unmap()
	}
	sort.Slice(addrs, func(i, j int) bool { return addrs[i].Less(addrs[j]) })
	for _, a := range addrs {
		if a.String() == n.ConnectIPv4 {
			return nil
		}
	}
	n.ConnectIPv4, n.ConnectAuto = addrs[0].String(), true
	return nil
}

// refreshFirstHop 在启动网关前核对一个自动解析的首跳地址，变了就更新并保存。
// fake-ip 的映射在透明代理重启后会变，所以每次都核对；解析不出来时沿用已记下的地址。
func (e *Engine) refreshFirstHop(ctx context.Context, id string) {
	n, err := e.st.Node(id)
	if err != nil || !n.ConnectAuto {
		return
	}
	old := n.ConnectIPv4
	if err := resolveFirstHop(ctx, &n); err != nil {
		e.logf("提醒：%v；沿用已保存的 %s", err, old)
		return
	}
	if n.ConnectIPv4 == old {
		return
	}
	if err := e.st.SaveNode(n, false); err != nil {
		e.logf("提醒：保存节点 %s 的新首跳地址失败：%v", id, err)
		return
	}
	e.logf("节点 %s 的首跳地址由 %s 变为 %s", id, old, n.ConnectIPv4)
}

// ResolveNode 重新解析一个节点的首跳地址，返回解析后的地址。
func (e *Engine) ResolveNode(ctx context.Context, id string) (ip string, err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	defer func() { e.record("node.resolve", id, err, ip) }()
	n, err := e.st.Node(id)
	if err != nil {
		return "", err
	}
	if !n.ServerIsDomain() || model.IsLoopbackHost(n.Server()) {
		return n.Server(), nil
	}
	if n.ConnectIPv4 != "" && !n.ConnectAuto {
		return "", fmt.Errorf("节点 %s 的首跳地址为手动指定（%s），不自动解析", id, n.ConnectIPv4)
	}
	n.ConnectIPv4 = ""
	if err := resolveFirstHop(ctx, &n); err != nil {
		return "", err
	}
	return n.ConnectIPv4, e.st.SaveNode(n, false)
}

// MaxSubContent 是本地订阅内容的大小上限。
const MaxSubContent = 512 << 10

// SubInput 是登记或修改订阅时给出的来源。URL 与 Content 只能给一个：给 URL 是远程订阅，
// 给 Content 是本地订阅，内容是贴进来的分享链接、base64 订阅或 Clash 配置。
type SubInput struct {
	URL     string
	Content string
	// Append 只在修改本地订阅时有用：把 Content 接在现有内容后面，而不是整体替换。
	Append bool
}

func (in *SubInput) check() error {
	in.URL = strings.TrimSpace(in.URL)
	if strings.TrimSpace(in.Content) == "" {
		in.Content = ""
	}
	switch {
	case in.URL == "" && in.Content == "":
		return errors.New("请提供订阅地址或订阅内容（分享链接、base64 订阅或 Clash 配置）")
	case in.URL != "" && in.Content != "":
		return errors.New("订阅地址与订阅内容只能提供其一")
	case in.URL != "":
		return subscription.CheckURL(in.URL)
	case len(in.Content) > MaxSubContent:
		return fmt.Errorf("订阅内容超过 %d KB", MaxSubContent>>10)
	case subscription.LooksLikeSubURL(in.Content):
		return errors.New("所填内容是网址而非订阅内容：远程订阅请填写在订阅地址中")
	}
	return nil
}

// setSource 把来源写到订阅上。本地内容存成明文（整段 base64 的先解开），以后才好往后追加。
func setSource(sub *model.Subscription, in SubInput) error {
	if in.URL != "" {
		if in.Append {
			return errors.New("只有本地订阅可以追加内容")
		}
		sub.URL, sub.Content = in.URL, ""
		return nil
	}
	content := subscription.Canonical(in.Content)
	if in.Append {
		switch {
		case !sub.Local():
			return errors.New("只有本地订阅可以追加内容")
		case sub.Format != subscription.FormatLinks:
			return errors.New("现有内容不是分享链接，不支持追加，请整体替换")
		}
		rep, err := subscription.ParseReport([]byte(content))
		if err != nil {
			return err
		}
		if rep.Format != subscription.FormatLinks {
			return errors.New("追加的内容须为分享链接；Clash 配置只能整体替换")
		}
		content = strings.TrimRight(sub.Content, "\n") + "\n" + content
		if len(content) > MaxSubContent {
			return fmt.Errorf("订阅内容超过 %d KB", MaxSubContent>>10)
		}
	}
	sub.URL, sub.Content, sub.EveryMin = "", content, 0
	return nil
}

// SubAdd 登记一个订阅并取一次节点：远程订阅从本机去拉取，本地订阅直接解析贴进来的内容。
// note 是备注，可以为空。
func (e *Engine) SubAdd(ctx context.Context, id, note string, in SubInput) (sub model.Subscription, err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return sub, err
	}
	defer unlock()
	// 操作记录里不写订阅地址和内容：里面带着令牌和凭据。
	defer func() {
		e.record("sub.add", id, err, fmt.Sprintf("%s，%d 个节点", sourceText(sub), len(sub.Proxies)))
	}()
	if err := model.ValidateID("订阅", id); err != nil {
		return sub, err
	}
	if err := model.ValidateNote(note); err != nil {
		return sub, err
	}
	in.Append = false
	if err := in.check(); err != nil {
		return sub, err
	}
	if _, err := e.st.Sub(id); err == nil {
		return sub, fmt.Errorf("订阅 %s 已存在", id)
	}
	sub = model.Subscription{ID: id, Note: note, CreatedAt: time.Now().UTC()}
	if err := setSource(&sub, in); err != nil {
		return sub, err
	}
	if err := e.pull(ctx, &sub); err != nil {
		return sub, err
	}
	return sub, e.st.SaveSub(sub, true)
}

func sourceText(sub model.Subscription) string {
	if sub.Local() {
		return "本地"
	}
	return "远程"
}

// pull 取一次订阅内容并解析，结果写在 sub 上；失败时 sub 不变。
func (e *Engine) pull(ctx context.Context, sub *model.Subscription) error {
	body := []byte(sub.Content)
	if !sub.Local() {
		var err error
		if body, err = fetchSubscription(ctx, sub.URL); err != nil {
			return err
		}
	}
	rep, err := subscription.ParseReport(body)
	if err != nil {
		return err
	}
	sub.Proxies, sub.Format, sub.Skipped, sub.FetchedAt = rep.Proxies, rep.Format, len(rep.Skipped), time.Now().UTC()
	sub.CheckedAt, sub.LastError = sub.FetchedAt, ""
	return nil
}

// 自动刷新间隔的范围。
const (
	MinSubEvery = 10 * time.Minute
	MaxSubEvery = 30 * 24 * time.Hour
)

// SubSetEvery 设置远程订阅自动刷新的间隔；0 表示不自动刷新。
func (e *Engine) SubSetEvery(id string, every time.Duration) (err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	defer func() { e.record("sub.every", id, err, everyText(every)) }()
	sub, err := e.st.Sub(id)
	if err != nil {
		return err
	}
	if err := CheckSubEvery(every, sub.Local()); err != nil {
		return err
	}
	sub.EveryMin = int(every / time.Minute)
	return e.st.SaveSub(sub, false)
}

// CheckSubEvery 检查自动刷新的间隔：0 表示不自动刷新；本地订阅没有地址，只能为 0。
func CheckSubEvery(every time.Duration, local bool) error {
	switch {
	case every == 0:
	case local:
		return errors.New("本地订阅没有可获取的地址，不支持自动刷新")
	case every < MinSubEvery || every > MaxSubEvery:
		return fmt.Errorf("自动刷新的间隔须在 %s 到 %d 天之间", everyText(MinSubEvery), int(MaxSubEvery.Hours()/24))
	}
	return nil
}

// SubSetEnabled 启用或停用订阅。停用的订阅不自动刷新、不参加定期测试，节点不出现在节点池中；
// 仍可手动刷新与测试，已从它添加的节点不受影响。
func (e *Engine) SubSetEnabled(id string, enabled bool) (err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	defer func() { e.record(map[bool]string{true: "sub.enable", false: "sub.disable"}[enabled], id, err, "") }()
	sub, err := e.st.Sub(id)
	if err != nil {
		return err
	}
	sub.Off = !enabled
	return e.st.SaveSub(sub, false)
}

func everyText(every time.Duration) string {
	switch {
	case every <= 0:
		return "不自动刷新"
	case every%(24*time.Hour) == 0:
		return fmt.Sprintf("每 %d 天", every/(24*time.Hour))
	case every%time.Hour == 0:
		return fmt.Sprintf("每 %d 小时", every/time.Hour)
	}
	return fmt.Sprintf("每 %d 分钟", every/time.Minute)
}

// EveryText 返回订阅自动刷新间隔的显示文本。
func EveryText(sub model.Subscription) string {
	return everyText(time.Duration(sub.EveryMin) * time.Minute)
}

// RefreshDueSubs 刷新到了时间的远程订阅，返回刷新成功的个数。失败的记在订阅和操作记录里，
// 下一次到时间再试。
func (e *Engine) RefreshDueSubs(ctx context.Context) int {
	subs, err := e.st.Subs()
	if err != nil {
		return 0
	}
	done := 0
	var failed []string
	for _, sub := range subs {
		if sub.Local() || sub.Off || sub.EveryMin <= 0 || ctx.Err() != nil {
			continue
		}
		last := sub.CheckedAt
		if last.IsZero() {
			last = sub.FetchedAt
		}
		if time.Since(last) < time.Duration(sub.EveryMin)*time.Minute {
			continue
		}
		if _, err := e.SubRefresh(ctx, sub.ID); err == nil {
			done++
		} else if sub.LastError == "" {
			// 只在由成功转为失败时通知：持续失败的订阅不每次都通知。
			// 失败已记在订阅上才算数，否则（例如没有取到锁）下一轮还会再来。
			if now, rerr := e.st.Sub(sub.ID); rerr == nil && now.LastError != "" {
				failed = append(failed, sub.ID)
			}
		}
	}
	e.notifySubFailed(ctx, failed)
	return done
}

// noteFailure 在订阅上记下一次失败的尝试；节点列表保持上一次成功时的样子。
func (e *Engine) noteFailure(id string, cause error) {
	sub, err := e.st.Sub(id)
	if err != nil {
		return
	}
	sub.CheckedAt, sub.LastError = time.Now().UTC(), cause.Error()
	_ = e.st.SaveSub(sub, false)
}

// RefreshResult 是刷新订阅的结果。
type RefreshResult struct {
	Total   int      // 订阅里的节点数
	Skipped int      // 分享链接里没能解析的行数
	Updated []string // 片段有变化、已更新的节点 ID
	Renamed []string // 订阅里只是改了名、已跟着改过来的节点 ID
	Missing []string // 订阅里已经找不到的节点 ID；它们保持原样
	// Relink 是已更新的节点正在使用时，对槽位与网关的处理结果。
	Relink
}

func (res RefreshResult) detail() string {
	detail := fmt.Sprintf("%d 个节点，更新 %d 个已添加的节点，%d 个已不在订阅中", res.Total, len(res.Updated), len(res.Missing))
	if len(res.Renamed) > 0 {
		detail += fmt.Sprintf("，%d 个已改名", len(res.Renamed))
	}
	if n := len(res.Disconnected); n > 0 {
		detail += fmt.Sprintf("，%d 个槽位撤线", n)
	}
	if n := len(res.Reloaded); n > 0 {
		detail += fmt.Sprintf("，%d 个网关重新应用配置", n)
	}
	if n := len(res.Rechecked); n > 0 {
		detail += fmt.Sprintf("，%d 个槽位重新核对（%d 个未通过）", n, len(res.Failed))
	}
	return detail
}

// SubRefresh 重新取一次订阅（远程订阅重新拉取，本地订阅重新解析），并更新取自它的节点。
// 已更新的节点正在使用时，处理与修改节点的连接相同（见 reload）。
func (e *Engine) SubRefresh(ctx context.Context, id string) (res RefreshResult, err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return res, err
	}
	defer unlock()
	defer func() { e.record("sub.refresh", id, err, res.detail()) }()
	sub, err := e.st.Sub(id)
	if err != nil {
		return res, err
	}
	if res, err = e.reload(ctx, &sub); err != nil {
		e.noteFailure(id, err)
	}
	return res, err
}

// SubSet 修改订阅的来源：换地址、换内容，或者往本地订阅后面追加分享链接；远程与本地之间也可以互换。
// 改完立即取一次，并像刷新那样更新取自它的节点。新的来源取不到或解析不了时，订阅保持原样。
func (e *Engine) SubSet(ctx context.Context, id string, in SubInput) (res RefreshResult, err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return res, err
	}
	defer unlock()
	sub, err := e.st.Sub(id)
	if err != nil {
		return res, err
	}
	defer func() { e.record("sub.set", id, err, sourceText(sub)+"，"+res.detail()) }()
	if err := in.check(); err != nil {
		return res, err
	}
	if err := setSource(&sub, in); err != nil {
		return res, err
	}
	return e.reload(ctx, &sub)
}

// reload 按 sub 上的来源取一次节点、保存，并更新取自它的已登记节点。
//
// 节点先按名称对上订阅里的条目；名称不在了，但有一项的配置与它完全相同，就认为只是改了名。
// 配置没变的条目保留上一次的结果：延迟、速度、出口预评估、测试时取得的出口、测试时间与连续不可用的次数；经落地的结果同样按配置保留。
// 配置变了的已登记节点正在使用时，与修改节点的连接相同：落地见 relinkLanding，中转见 relinkTransit。
func (e *Engine) reload(ctx context.Context, sub *model.Subscription) (res RefreshResult, err error) {
	id := sub.ID
	prev := map[string]model.SubProxy{}
	for _, p := range sub.Proxies {
		prev[model.ProxyHash(p.Proxy)] = p
	}
	if err := e.pull(ctx, sub); err != nil {
		return res, err
	}
	byHash := map[string]string{}
	for i, p := range sub.Proxies {
		h := model.ProxyHash(p.Proxy)
		if r, ok := prev[h]; ok {
			r.Name, r.Proxy = p.Name, p.Proxy
			sub.Proxies[i] = r
		}
		if _, dup := byHash[h]; !dup {
			byHash[h] = p.Name
		}
	}
	nodes, err := e.st.Nodes()
	if err != nil {
		return res, err
	}
	pruneVia(sub, nodes)
	if err := e.st.SaveSub(*sub, false); err != nil {
		return res, err
	}
	res.Total, res.Skipped = len(sub.Proxies), sub.Skipped

	for _, n := range nodes {
		if n.Source == nil || n.Source.Sub != id {
			continue
		}
		p, ok := sub.Find(n.Source.Name)
		if !ok {
			name, same := byHash[model.ProxyHash(n.Proxy)]
			if !same {
				res.Missing = append(res.Missing, n.ID)
				continue
			}
			n.Source = &model.NodeSource{Sub: id, Name: name}
			if err := e.st.SaveNode(n, false); err != nil {
				return res, err
			}
			res.Renamed = append(res.Renamed, n.ID)
			continue
		}
		if sameJSON(p.Proxy, n.Proxy) {
			continue
		}
		old := n
		n.Proxy = p.Proxy
		if n.ConnectAuto {
			n.ConnectIPv4 = ""
			if err := resolveFirstHop(ctx, &n); err != nil {
				return res, err
			}
		}
		if err := n.Validate(); err != nil {
			return res, err
		}
		// 与修改节点的连接相同（见 SetNode）：落地先给使用它的槽位撤线再保存，原本就绪的槽位出口不变才恢复；
		// 中转保存后重新应用使用它的网关。订阅的内容由提供方决定，不另外验证能否接通落地。
		save := func() error { return e.st.SaveNode(n, false) }
		var r Relink
		var rerr error
		if n.Role == model.RoleLanding {
			r, rerr = e.relinkLanding(ctx, n.ID, save)
			if rerr == nil && r.exitUnknown(n.Server() != old.Server()) && staleExit(&n) {
				rerr = save()
			}
		} else {
			r, rerr = e.relinkTransit(ctx, n, false, save)
		}
		res.Relink.add(r)
		if rerr != nil {
			return res, rerr
		}
		res.Updated = append(res.Updated, n.ID)
	}
	return res, nil
}

// sameJSON 比较两个片段存成 JSON 后是否相同。刚从 YAML 解出的整数与从 JSON 文件读回的浮点数
// 在这种比较下是相等的。
func sameJSON(a, b map[string]any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// SubRemove 删除一个订阅。取自它的节点保留，只是不能再随订阅刷新。
func (e *Engine) SubRemove(id string) (err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	defer func() { e.record("sub.rm", id, err, "") }()
	return e.st.DeleteSub(id)
}

// DirectGatewayID 是“不经中转”时默认使用的不带中转的网关，由管理器在需要时创建。
const DirectGatewayID = "direct"

// isAutoDirect 报告名称 id 是否为管理器给不经中转的槽位创建的网关所用的名称（direct、direct-2…）。
// 网页按同样的规则把这些网关归入“不经中转”。
func isAutoDirect(id string) bool {
	n, ok := strings.CutPrefix(id, DirectGatewayID+"-")
	if !ok {
		return id == DirectGatewayID
	}
	for _, c := range n {
		if c < '0' || c > '9' {
			return false
		}
	}
	return n != ""
}

// SubExitNotice 是以订阅中的节点作为槽位出口时给使用者的提醒。
const SubExitNotice = "该槽位的出口为订阅中的节点：出口地址为多人共用；节点已固定，不会自动更换，节点不可用时槽位无网络"

// SubRef 指定订阅中的一个节点。
type SubRef struct {
	Sub  string
	Name string
}

// ExitNodeID 是槽位专用出口节点的名称。以订阅中的节点作为槽位的出口时，管理器把该节点登记为
// 这个名称的落地（标记为 Direct）；槽位更换为其他出口或被删除时，该节点一并删除。
func ExitNodeID(slotID string) string { return slotID + "-exit" }

// exitOwner 返回槽位专用出口节点所属的槽位；n 不是这类节点时返回空串。
func exitOwner(n model.Node) string {
	if !n.Direct {
		return ""
	}
	return strings.TrimSuffix(n.ID, "-exit")
}

// exitLabel 是出口在提示中的写法：落地写名称，槽位专用的出口写所取自的订阅节点。
func exitLabel(n model.Node) string {
	if n.Direct && n.Source != nil {
		return fmt.Sprintf("订阅 %s 的节点 %s", n.Source.Sub, n.Source.Name)
	}
	return "落地 " + n.ID
}

// sameExit 报告两个落地是否为同一个出口：同一个节点，或片段相同（例如两个槽位各自以订阅中的同一个节点作为出口）。
func sameExit(a, b model.Node) bool {
	return a.ID == b.ID || model.ProxyHash(a.Proxy) == model.ProxyHash(b.Proxy)
}

// sharingNotice 是出口与其他槽位相同时的提醒。
func (e *Engine) sharingNotice(landing model.Node, slots []string) string {
	return fmt.Sprintf("%s 已是槽位 %s 的出口，这些槽位的出口地址相同；同一出口最多同时为 %d 个槽位接线",
		exitLabel(landing), strings.Join(slots, "、"), e.landingLimit())
}

// nodeMap 按名称读取全部节点。
func (e *Engine) nodeMap() (map[string]model.Node, error) {
	ns, err := e.st.Nodes()
	if err != nil {
		return nil, err
	}
	m := make(map[string]model.Node, len(ns))
	for _, n := range ns {
		m[n.ID] = n
	}
	return m, nil
}

// PrepareExit 为新建槽位 slotID 准备出口与线路，返回网关与落地的名称，调用方接着用它们创建槽位。
// landing 与 sub 指定其一：sub 不为空时把订阅中的该节点登记为槽位专用的出口节点（ExitNodeID）。
// gateway 为空表示不经中转：使用不带中转的网关 DirectGatewayID，不存在时创建。
// 创建槽位失败时调用 undo 删除这里登记的出口节点。
func (e *Engine) PrepareExit(slotID, landing string, sub *SubRef, gateway string) (gw, land string, undo func(), err error) {
	undo = func() {}
	if err := model.ValidateID("槽位", slotID); err != nil {
		return "", "", undo, err
	}
	if (landing == "") == (sub == nil) {
		return "", "", undo, errors.New("落地与订阅中的节点须指定其一")
	}
	unlock, err := e.st.Lock()
	if err != nil {
		return "", "", undo, err
	}
	defer unlock()
	gw, land = gateway, landing
	if gw == "" {
		g, create, err := e.directGateway()
		if err != nil {
			return "", "", undo, err
		}
		if create {
			err := e.st.SaveGateway(g, true)
			e.record("gateway.add", g.ID, err, "")
			if err != nil {
				return "", "", undo, err
			}
		}
		gw = g.ID
	}
	if sub != nil {
		n, err := e.subExitNode(slotID, *sub)
		if err != nil {
			return "", "", undo, err
		}
		err = e.st.SaveNode(n, true)
		e.record("node.add", n.ID, err, exitLabel(n))
		if err != nil {
			return "", "", undo, err
		}
		land = n.ID
		undo = func() { _ = e.RemoveNode(n.ID) }
	}
	return gw, land, undo, nil
}

// directGateway 返回不经中转时使用的网关：已有的 DirectGatewayID（或此前因重名创建的 direct-N）且不带中转时直接返回；
// 否则生成一个新的（create 为 true，由调用方保存）。调用方须持有数据目录的锁。
func (e *Engine) directGateway() (g model.Gateway, create bool, err error) {
	gws, err := e.st.Gateways()
	if err != nil {
		return g, false, err
	}
	used := map[string]bool{}
	taken := map[string]bool{}
	for i := range gws {
		gws[i].Normalize()
		used[gws[i].Pool], taken[gws[i].ID] = true, true
	}
	id := DirectGatewayID
	for i := 2; ; i++ {
		if !taken[id] {
			break
		}
		for _, g := range gws {
			if g.ID == id && g.Transit == "" {
				return g, false, nil
			}
		}
		id = fmt.Sprintf("%s-%d", DirectGatewayID, i) // 该名称已被带中转的网关占用
	}
	pool := ""
	for i := 249; i >= 200; i-- {
		if p := fmt.Sprintf("10.213.%d.0/24", i); !used[p] {
			pool = p
			break
		}
	}
	if pool == "" {
		return g, false, errors.New("没有可分配给不带中转的网关的空闲地址池；请先用 gateway add --pool 手动创建不带中转的网关")
	}
	g = model.Gateway{ID: id, Pool: pool, EgressNetwork: e.DefaultEgressNetwork()}
	g.Normalize()
	return g, true, g.Validate()
}

// subExitNode 由订阅中的节点生成槽位 slotID 专用的出口节点（尚未保存）。
func (e *Engine) subExitNode(slotID string, ref SubRef) (model.Node, error) {
	n, err := e.nodeFromSub(model.Node{ID: ExitNodeID(slotID), Role: model.RoleLanding, Direct: true}, ref.Sub, ref.Name)
	if err != nil {
		return n, err
	}
	return n, n.Validate()
}

// nodeFromSub 用订阅 subID 中名为 name 的节点填好 n 的片段与来源（尚未保存）。
func (e *Engine) nodeFromSub(n model.Node, subID, name string) (model.Node, error) {
	sub, err := e.st.Sub(subID)
	if err != nil {
		return n, err
	}
	p, ok := sub.Find(name)
	if !ok {
		return n, fmt.Errorf("订阅 %s 中没有名为 %q 的节点；可用 sub nodes %s 查看", subID, name, subID)
	}
	if len(n.Proxy) != 0 {
		return n, errors.New("取自订阅的节点不能另行指定片段")
	}
	n.Proxy = p.Proxy
	n.Source = &model.NodeSource{Sub: subID, Name: name}
	e.adoptExitProbe(&n, p)
	return n, nil
}

// NodeFromSub 把订阅里名为 name 的节点登记为节点 n（n 的 ID、角色等已填好，片段由订阅提供）。
func (e *Engine) NodeFromSub(ctx context.Context, n model.Node, subID, name string) error {
	n, err := e.nodeFromSub(n, subID, name)
	if err != nil {
		return err
	}
	return e.AddNode(ctx, n)
}
