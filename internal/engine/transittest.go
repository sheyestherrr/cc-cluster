package engine

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// 已添加的中转经落地测试整条线路（中转 → 落地 → 测试地址）的延迟与速度，做法与订阅节点经落地的测试相同，
// 结果按落地保存在各中转节点上（model.Node.Via）。用于新建网关与更换中转时比较已添加的中转。

// TransitTestOptions 是经落地测试已添加的中转的选项。
type TransitTestOptions struct {
	// Landing 是经过的落地，必须指定。
	Landing string
	// IDs 是要测试的中转；为空时为全部中转。
	IDs []string
	// Gateway 不为空时使用该网关的出口网络与连通性地址，与使用时的路径一致；为空时用默认值。
	Gateway string
	// Speed 为真时在测延迟之后逐个测速度：指定了 IDs 时测其中可用的全部，否则测延迟最低的前 Top 个（默认 DefaultSpeedTop）。
	Speed bool
	Top   int
	// SpeedURL 是测速地址；为空时用 DefaultSpeedURL，无法访问时改用 FallbackSpeedURL 重测一次。
	SpeedURL string
}

// TransitLines 返回已添加的中转经落地 landingID 的已保存结果，按综合推荐排序；Name 为节点名称。
// 落地或中转的配置在测试之后变更过的，按未测试处理。
func (e *Engine) TransitLines(landingID string) ([]NodeDelay, error) {
	landing, err := e.transitLanding(landingID)
	if err != nil {
		return nil, err
	}
	nodes, err := e.st.Nodes()
	if err != nil {
		return nil, err
	}
	return transitLines(nodes, landing), nil
}

func transitLines(nodes []model.Node, landing model.Node) []NodeDelay {
	lh := model.ProxyHash(landing.Proxy)
	res := []NodeDelay{}
	for _, n := range nodes {
		if n.Role != model.RoleTransit {
			continue
		}
		typ, _ := n.Proxy["type"].(string)
		d := NodeDelay{Name: n.ID, Type: typ, Server: fmt.Sprintf("%s:%d", n.Server(), n.Port()), Hash: model.ProxyHash(n.Proxy)}
		if l, ok := n.Via[landing.ID]; ok && l.LandingHash == lh && l.ProxyHash == d.Hash {
			d.DelayMS, d.Speed = l.DelayMS, l.Speed
		}
		res = append(res, d)
	}
	recommend(res)
	return res
}

func (e *Engine) transitLanding(id string) (model.Node, error) {
	if id == "" {
		return model.Node{}, fmt.Errorf("未指定落地")
	}
	landing, err := e.st.Node(id)
	if err != nil {
		return landing, err
	}
	if landing.Role != model.RoleLanding {
		return landing, fmt.Errorf("节点 %s 的角色不是落地", landing.ID)
	}
	return landing, nil
}

// TransitTest 经落地测试已添加的中转，结果保存在各中转节点上，返回全部中转经该落地的结果（排序同 TransitLines）。
// 测试在与订阅节点测试相同的一次性容器里进行；测速度时逐个进行，每个最多下载 SpeedMaxBytes、最长 SpeedTimeout。
func (e *Engine) TransitTest(ctx context.Context, opt TransitTestOptions) (res []NodeDelay, err error) {
	var tested []string
	speeds := 0
	defer func() {
		detail := fmt.Sprintf("经落地 %s 测试了 %d 个中转", opt.Landing, len(tested))
		if opt.Speed {
			detail += fmt.Sprintf("，其中 %d 个测试了速度", speeds)
		}
		e.record("node.test", opt.Landing, err, detail)
	}()
	landing, err := e.transitLanding(opt.Landing)
	if err != nil {
		return nil, err
	}
	top := opt.Top
	if top <= 0 {
		top = DefaultSpeedTop
	}
	if opt.Speed && (top > MaxSpeedNodes || len(opt.IDs) > MaxSpeedNodes) {
		return nil, fmt.Errorf("一次最多测试 %d 个节点的速度", MaxSpeedNodes)
	}
	urls := []string{DefaultSpeedURL, FallbackSpeedURL}
	if opt.SpeedURL != "" {
		if err := checkURL(opt.SpeedURL, "测速地址"); err != nil {
			return nil, err
		}
		urls = []string{opt.SpeedURL}
	}
	var transits []model.Node
	if len(opt.IDs) > 0 {
		seen := map[string]bool{}
		for _, id := range opt.IDs {
			n, err := e.st.Node(id)
			if err != nil {
				return nil, err
			}
			if n.Role != model.RoleTransit {
				return nil, fmt.Errorf("节点 %s 的角色不是中转", n.ID)
			}
			if !seen[id] {
				seen[id] = true
				transits = append(transits, n)
			}
		}
	} else {
		all, err := e.st.Nodes()
		if err != nil {
			return nil, err
		}
		for _, n := range all {
			if n.Role == model.RoleTransit {
				transits = append(transits, n)
			}
		}
	}
	if len(transits) == 0 {
		return nil, fmt.Errorf("暂无中转节点；请先用 node add --role transit 添加")
	}

	// 与网关相同：域名形式的首跳固定到已解析的地址；有指定网关时用它的出口网络与连通性地址。
	dopt := DelayOptions{Hosts: map[string]string{}}
	if opt.Gateway != "" {
		g, err := e.st.Gateway(opt.Gateway)
		if err != nil {
			return nil, err
		}
		g.Normalize()
		dopt.URL, dopt.Network = g.ConnectivityURLs()[0], g.EgressNetwork
	}
	fragments := make([]map[string]any, len(transits))
	for i, n := range append(append([]model.Node(nil), transits...), landing) {
		if n.ConnectIPv4 != "" && n.ServerIsDomain() {
			dopt.Hosts[n.Server()] = n.ConnectIPv4
		}
		if i < len(transits) {
			fragments[i] = n.Proxy
		}
	}
	if opt.Speed {
		e.logf("正在测试 %d 个中转经落地 %s 的整条线路的延迟与速度", len(transits), landing.ID)
	} else {
		e.logf("正在测试 %d 个中转经落地 %s 的整条线路的延迟", len(transits), landing.ID)
	}

	p, stop, err := e.startProbe(ctx, fragments, landing.Proxy, dopt, opt.Speed)
	if err != nil {
		return nil, err
	}
	defer stop()
	delays, err := p.delays(ctx)
	if err != nil {
		return nil, err
	}
	measured := make([]*model.LineSpeed, len(transits))
	if opt.Speed {
		var pick []int
		for k := range transits {
			if delays[k] > 0 {
				pick = append(pick, k)
			}
		}
		if len(opt.IDs) == 0 {
			sort.SliceStable(pick, func(a, b int) bool { return delays[pick[a]] < delays[pick[b]] })
			if len(pick) > top {
				pick = pick[:top]
			}
		}
		for n, k := range pick {
			e.logf("正在测试中转 %s 的速度（%d/%d）", transits[k].ID, n+1, len(pick))
			s, err := measureSpeed(urls, func(u string) (download, error) { return p.download(ctx, k, u) })
			if err != nil {
				return nil, err
			}
			s.At = time.Now().UTC()
			measured[k] = &s
			speeds++
		}
	}
	stop()

	// 测试期间不占着数据目录的锁；写回时重新读取，只更新配置仍然相同的节点。
	unlock, err := e.st.Lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	now := time.Now().UTC()
	lh := model.ProxyHash(landing.Proxy)
	all, err := e.nodeMap()
	if err != nil {
		return nil, err
	}
	if cur, ok := all[landing.ID]; !ok || model.ProxyHash(cur.Proxy) != lh {
		return nil, fmt.Errorf("落地 %s 在测试期间被删除或修改，结果未保存", landing.ID)
	}
	for k, t := range transits {
		cur, ok := all[t.ID]
		if !ok || !sameJSON(cur.Proxy, t.Proxy) {
			continue
		}
		ph := model.ProxyHash(cur.Proxy)
		// 顺带清掉已作废的结果：落地已删除或配置已变更，或中转自身的配置已变更。
		for id, l := range cur.Via {
			if n, ok := all[id]; !ok || model.ProxyHash(n.Proxy) != l.LandingHash || l.ProxyHash != ph {
				delete(cur.Via, id)
			}
		}
		l := cur.Via[landing.ID]
		if l.LandingHash != lh || l.ProxyHash != ph {
			l = model.NodeLine{LandingHash: lh, ProxyHash: ph}
		}
		l.DelayMS, l.At = delays[k], now
		if measured[k] != nil {
			l.Speed = measured[k]
		}
		if cur.Via == nil {
			cur.Via = map[string]model.NodeLine{}
		}
		cur.Via[landing.ID] = l
		if err := e.st.SaveNode(cur, false); err != nil {
			return nil, err
		}
		tested = append(tested, t.ID)
		all[cur.ID] = cur
	}
	nodes := make([]model.Node, 0, len(all))
	for _, n := range all {
		nodes = append(nodes, n)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	return transitLines(nodes, landing), nil
}
