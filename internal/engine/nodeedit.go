package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// NodeEdit 是对已有节点的修改；为 nil 的项保持不变。名称不能修改，备注用 SetNote 修改。
type NodeEdit struct {
	// Proxy 与 Sub 是新的连接，最多指定一个：完整的 Mihomo 片段，或订阅中的节点。
	// 取自订阅的节点改用 Proxy 后不再随订阅刷新。服务器改变时原来的首跳地址作废，除非同时给出 ConnectIPv4。
	Proxy map[string]any
	Sub   *SubRef
	// ConnectIPv4 是首跳地址；空串表示不指定，server 为域名时由管理器解析。
	ConnectIPv4  *string
	Role         *string
	TZ           *string
	Lang         *string
	ExpectExitIP *string
	// SkipChainCheck 跳过“中转能接通网关上各槽位的落地”这项验证（修改中转的连接时）。
	SkipChainCheck bool
}

// Empty 报告是否没有任何修改。
func (ed NodeEdit) Empty() bool {
	return ed.Proxy == nil && ed.Sub == nil && ed.ConnectIPv4 == nil && ed.Role == nil && ed.TZ == nil && ed.Lang == nil && ed.ExpectExitIP == nil
}

// Relink 是节点的连接改变后对槽位与网关的处理结果。
type Relink struct {
	// Disconnected 是使用该落地、已撤线的槽位（网关未运行时本来就没有线）。
	Disconnected []string
	// Reloaded 是因中转的连接改变而重新应用了配置的网关。
	Reloaded []string
	// Rechecked 是改变前已就绪、随后重新接线并核对出口的槽位；Failed 是其中未通过的及原因，它们已撤线。
	Rechecked []string
	Failed    map[string]string
	// moved 表示有槽位在重新核对时发现出口变了。
	moved bool
}

func (r *Relink) add(o Relink) {
	r.Disconnected = append(r.Disconnected, o.Disconnected...)
	r.Reloaded = append(r.Reloaded, o.Reloaded...)
	r.Rechecked = append(r.Rechecked, o.Rechecked...)
	for id, why := range o.Failed {
		if r.Failed == nil {
			r.Failed = map[string]string{}
		}
		r.Failed[id] = why
	}
	r.moved = r.moved || o.moved
}

// exitUnknown 报告落地的连接改变后，是否已不能认为它的出口与之前相同：没有槽位以原来的出口通过重新核对，
// 并且有槽位发现出口变了，或者服务器换了。
func (r Relink) exitUnknown(serverChanged bool) bool {
	return len(r.Rechecked) == len(r.Failed) && (r.moved || serverChanged)
}

// Notices 是给使用者的说明：重新应用的网关、重新核对的结果，以及需要重新启动的槽位。
func (r Relink) Notices() []string {
	var out []string
	if len(r.Reloaded) > 0 {
		out = append(out, fmt.Sprintf("已重新应用网关 %s 的配置", strings.Join(r.Reloaded, "、")))
	}
	var passed []string
	for _, id := range r.Rechecked {
		if why, failed := r.Failed[id]; failed {
			out = append(out, why)
		} else {
			passed = append(passed, id)
		}
	}
	if len(passed) > 0 {
		out = append(out, fmt.Sprintf("槽位 %s 已重新接线，出口未变", strings.Join(passed, "、")))
	}
	var idle []string
	for _, id := range r.Disconnected {
		if !slices.Contains(r.Rechecked, id) {
			idle = append(idle, id)
		}
	}
	if len(idle) > 0 {
		out = append(out, fmt.Sprintf("槽位 %s 已撤线，重新启动并通过出口核对后恢复", strings.Join(idle, "、")))
	}
	return out
}

// exitMovedError 是重新核对时发现链路出口与之前不同。
type exitMovedError struct{ id, from, to string }

func (x *exitMovedError) Error() string {
	return fmt.Sprintf("槽位 %s 的出口由 %s 变为 %s，未接线；确认使用新的出口后请重新启动该槽位", x.id, x.from, x.to)
}

// NodeChange 是 SetNode 的结果。Changed 是实际改变的项，为空表示未作改动。
type NodeChange struct {
	Node    model.Node
	Changed []string
	Relink
	Warnings []string
}

// SetNode 修改一个节点。名称不能修改，备注用 SetNote 修改；角色只在节点未被使用时可以修改。
//
// 连接（片段、所取自的订阅节点、首跳地址）改变时，落地见 relinkLanding，中转见 relinkTransit。
// 只改时区、语言或预期出口时只保存，使用该落地的槽位重新启动后生效。
// 槽位专用的出口节点随槽位的出口设置，不能单独修改连接与角色。
func (e *Engine) SetNode(ctx context.Context, id string, ed NodeEdit) (res NodeChange, err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return res, err
	}
	defer unlock()
	var changed []string
	defer func() { e.record("node.set", id, err, strings.Join(changed, "，")) }()
	defer func() { res.Changed = changed }()

	n, err := e.st.Node(id)
	if err != nil {
		return res, err
	}
	res.Node = n
	if ed.Empty() {
		return res, errors.New("未指定要修改的项")
	}
	if ed.Proxy != nil && ed.Sub != nil {
		return res, errors.New("新的连接只能指定一种：片段或订阅中的节点")
	}
	if owner := exitOwner(n); owner != "" && (ed.Proxy != nil || ed.Sub != nil || ed.Role != nil || ed.ConnectIPv4 != nil) {
		return res, fmt.Errorf("节点 %s 是槽位 %s 专用的出口节点，连接与角色不能单独修改；请为槽位 %s 更换出口", id, owner, owner)
	}
	old := n
	set := func(name string, differs bool) {
		if differs {
			changed = append(changed, name)
		}
	}
	gws, err := e.st.Gateways()
	if err != nil {
		return res, err
	}
	slots, err := e.st.Slots()
	if err != nil {
		return res, err
	}

	if ed.Role != nil && *ed.Role != n.Role {
		if users := nodeUsers(id, gws, slots); users != "" {
			return res, fmt.Errorf("节点 %s 正在使用中（%s），不能修改角色", id, users)
		}
		set("角色", true)
		n.Role = *ed.Role
		if n.Role == model.RoleTransit {
			n.TZ, n.Lang, n.TZAuto, n.TZFallback, n.ExpectExitIP, n.ExitReport = "", "", false, false, "", nil
		} else {
			n.Via = nil
		}
	}

	// fromSub 是取自订阅的新连接，带着订阅条目上的出口预评估（时区与出口评估，与从订阅添加落地相同）。
	var fromSub *model.Node
	adopt := func() {
		if fromSub == nil {
			return
		}
		if n.TZ == "" && fromSub.TZ != "" {
			n.TZ, n.TZAuto = fromSub.TZ, fromSub.TZAuto
		}
		if n.ExitReport == nil {
			n.ExitReport = fromSub.ExitReport
		}
	}
	if ed.Proxy != nil || ed.Sub != nil {
		next := model.Node{ID: n.ID, Role: n.Role}
		if ed.Sub != nil {
			if next, err = e.nodeFromSub(next, ed.Sub.Sub, ed.Sub.Name); err != nil {
				return res, err
			}
			fromSub = &next
		} else {
			next.Proxy = maps.Clone(ed.Proxy)
			// name 与 udp 由管理器决定（与添加节点相同）。
			delete(next.Proxy, "name")
			delete(next.Proxy, "udp")
		}
		if !sameJSON(next.Proxy, n.Proxy) {
			set("连接", true)
			if next.Server() != n.Server() {
				// 首跳地址是原来那个服务器的，随之作废；需要时按新的服务器重新解析。
				n.ConnectIPv4, n.ConnectAuto = "", false
			}
			n.Proxy = next.Proxy
		}
		if next.Source == nil && n.Source != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("节点 %s 已不再随订阅 %s 刷新", id, n.Source.Sub))
		}
		set("来源", !sameSource(next.Source, n.Source))
		n.Source = next.Source
		adopt()
	}

	if ed.ConnectIPv4 != nil {
		ip := strings.TrimSpace(*ed.ConnectIPv4)
		switch {
		case ip == "" && n.ConnectIPv4 != "" && !n.ConnectAuto:
			set("首跳地址", true)
			n.ConnectIPv4 = ""
		case ip != "" && (ip != n.ConnectIPv4 || n.ConnectAuto):
			set("首跳地址", true)
			n.ConnectIPv4, n.ConnectAuto = ip, false
		}
	}
	// 作首跳的节点需要地址：中转，或被不带中转的网关直连的落地（与 AddNode、SetSlot 相同）。
	if n.Role == model.RoleTransit || landingIsFirstHop(id, gws, slots) {
		if err := resolveFirstHop(ctx, &n); err != nil {
			return res, err
		}
	}

	if ed.TZ != nil {
		tz := strings.TrimSpace(*ed.TZ)
		set("时区", tz != n.TZ)
		if tz != n.TZ {
			n.TZ, n.TZAuto, n.TZFallback = tz, false, false
		}
	}
	if ed.Lang != nil {
		lang := strings.TrimSpace(*ed.Lang)
		set("语言", lang != n.Lang)
		n.Lang = lang
	}
	if ed.ExpectExitIP != nil {
		ip := strings.TrimSpace(*ed.ExpectExitIP)
		set("预期出口", ip != n.ExpectExitIP)
		n.ExpectExitIP = ip
	}
	if err := n.Validate(); err != nil {
		return res, err
	}
	if len(changed) == 0 {
		res.Warnings = append(res.Warnings, "各项与当前配置相同，未作改动")
		return res, nil
	}

	save := func() error { return e.st.SaveNode(n, false) }
	connChanged := !sameJSON(n.Proxy, old.Proxy) || n.ConnectIPv4 != old.ConnectIPv4
	switch {
	case connChanged && n.Role == model.RoleLanding:
		if res.Relink, err = e.relinkLanding(ctx, id, save); err != nil {
			return res, err
		}
		if res.exitUnknown(n.Server() != old.Server()) && staleExit(&n) {
			// 时区与出口评估改用新连接自己的预评估（有的话）。
			adopt()
			if err := save(); err != nil {
				return res, err
			}
		}
	case connChanged:
		if res.Relink, err = e.relinkTransit(ctx, n, !ed.SkipChainCheck, save); err != nil {
			return res, err
		}
	default:
		if err := save(); err != nil {
			return res, err
		}
		var users []string
		for _, sl := range slots {
			if sl.Landing == id {
				users = append(users, sl.ID)
			}
		}
		if len(users) > 0 && (n.TZ != old.TZ || n.Lang != old.Lang || n.ExpectExitIP != old.ExpectExitIP) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("槽位 %s 使用该落地，重新启动后生效", strings.Join(users, "、")))
		}
	}
	// 重新核对时启动槽位可能又更新了节点（出口评估、时区），以保存的为准。
	res.Node = n
	if cur, err := e.st.Node(id); err == nil {
		res.Node = cur
	}
	return res, nil
}

// nodeUsers 说明节点被哪些网关、槽位使用；未被使用时返回空串。
func nodeUsers(id string, gws []model.Gateway, slots []model.Slot) string {
	var byGW, bySlot []string
	for _, g := range gws {
		if slices.Contains(g.Transits(), id) {
			byGW = append(byGW, g.ID)
		}
	}
	for _, sl := range slots {
		if sl.Landing == id {
			bySlot = append(bySlot, sl.ID)
		}
	}
	var parts []string
	if len(byGW) > 0 {
		parts = append(parts, "网关 "+strings.Join(byGW, "、")+" 用作中转")
	}
	if len(bySlot) > 0 {
		parts = append(parts, "槽位 "+strings.Join(bySlot, "、")+" 用作落地")
	}
	return strings.Join(parts, "、")
}

// landingIsFirstHop 报告落地 id 是否被不带中转的网关直连（有使用它的槽位在这样的网关上）。
func landingIsFirstHop(id string, gws []model.Gateway, slots []model.Slot) bool {
	direct := map[string]bool{}
	for _, g := range gws {
		direct[g.ID] = g.Transit == ""
	}
	for _, sl := range slots {
		if sl.Landing == id && direct[sl.Gateway] {
			return true
		}
	}
	return false
}

func sameSource(a, b *model.NodeSource) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// staleExit 在落地的出口可能已经改变时，清掉按原出口得到的信息：自动设置的时区（下次启动槽位时重新探测）
// 与出口评估。返回是否有改动。
func staleExit(n *model.Node) bool {
	changed := n.ExitReport != nil || n.TZAuto
	if n.TZAuto {
		n.TZ, n.TZAuto, n.TZFallback = "", false, false
	}
	n.ExitReport = nil
	return changed
}

// relinkLanding 在落地 id 的连接改变时保存新的配置（save），并处理使用它的槽位。
// 先撤线再保存：否则同一网关上别的槽位启动时，核心按新的配置重载，这些槽位的流量就在未核对出口的情况下换了落地。
// 保存后为原本就绪的槽位重新接线，出口与之前相同才恢复；不同则保持撤线，由使用者确认后重新启动。
func (e *Engine) relinkLanding(ctx context.Context, id string, save func() error) (r Relink, err error) {
	slots, err := e.st.Slots()
	if err != nil {
		return r, err
	}
	var users []model.Slot
	for _, sl := range slots {
		if sl.Landing == id {
			users = append(users, sl)
		}
	}
	if len(users) == 0 {
		return r, save()
	}
	if err := e.requireDocker(ctx, fmt.Sprintf("落地 %s 正在被槽位使用，修改它的连接", id)); err != nil {
		return r, err
	}
	ready := e.readyExits(ctx, users)
	for _, sl := range users {
		if err := e.disconnect(ctx, sl, false); err != nil {
			return r, err
		}
	}
	if err := save(); err != nil {
		return r, err
	}
	for _, sl := range users {
		r.Disconnected = append(r.Disconnected, sl.ID)
		_ = e.st.ClearApplied(sl.ID)
		_ = e.st.ClearWatch(sl.ID)
	}
	e.recheck(ctx, &r, users, ready)
	return r, nil
}

// relinkTransit 在中转 n 的连接改变时保存新的配置（save），并重新应用使用它的网关：
// 在运行的网关在线重载，以它为主用中转、原本就绪的槽位重新核对出口（出口由落地决定，不应改变），未通过的撤线。
// check 为 true 时先验证新的连接能接通各网关上槽位的落地，有接不通的就不保存。
func (e *Engine) relinkTransit(ctx context.Context, n model.Node, check bool, save func() error) (r Relink, err error) {
	gws, err := e.st.Gateways()
	if err != nil {
		return r, err
	}
	var users []model.Gateway
	for _, g := range gws {
		if slices.Contains(g.Transits(), n.ID) {
			g.Normalize()
			users = append(users, g)
		}
	}
	if len(users) == 0 {
		return r, save()
	}
	if err := e.requireDocker(ctx, fmt.Sprintf("中转 %s 正在被网关使用，修改它的连接", n.ID)); err != nil {
		return r, err
	}
	if check {
		for _, g := range users {
			if err := e.verifyTransitChains(ctx, g, []model.Node{n}, "修改", "请核对新的连接信息"); err != nil {
				return r, err
			}
		}
	}
	all, err := e.st.Slots()
	if err != nil {
		return r, err
	}
	var running []string
	var slots []model.Slot
	for _, g := range users {
		c, ok, err := e.inspect(ctx, e.GatewayContainer(g.ID))
		if err != nil {
			return r, err
		}
		if !ok || !c.State.Running {
			continue
		}
		running = append(running, g.ID)
		if g.Transit != n.ID {
			continue // 只是候选：槽位的出口与配置摘要都不涉及它
		}
		for _, sl := range all {
			if sl.Gateway == g.ID {
				slots = append(slots, sl)
			}
		}
	}
	ready := e.readyExits(ctx, slots)
	if err := save(); err != nil {
		return r, err
	}
	for _, gid := range running {
		if _, _, err := e.gatewayUp(ctx, gid); err != nil {
			return r, fmt.Errorf("已保存，但重新应用网关 %s 的配置失败：%w", gid, err)
		}
		r.Reloaded = append(r.Reloaded, gid)
	}
	e.recheck(ctx, &r, slots, ready)
	return r, nil
}

// readyExits 返回 slots 中已就绪的槽位及其最近一次核对过的出口。须在保存新配置之前调用：保存之后摘要就对不上了。
func (e *Engine) readyExits(ctx context.Context, slots []model.Slot) map[string]string {
	ready := map[string]string{}
	for _, sl := range slots {
		if s, err := e.slotStatus(ctx, sl); err == nil && s.State == StateReady && s.ExitIP != "" {
			ready[sl.ID] = s.ExitIP
		}
	}
	return ready
}

// recheck 为 slots 中原本就绪的槽位（ready 记着各自核对过的出口）重新接线并核对出口，出口必须与之前相同。
// 未通过的撤线，清掉应用记录，由使用者排查后重新启动。
func (e *Engine) recheck(ctx context.Context, r *Relink, slots []model.Slot, ready map[string]string) {
	for _, sl := range slots {
		ip, ok := ready[sl.ID]
		if !ok {
			continue
		}
		r.Rechecked = append(r.Rechecked, sl.ID)
		_, err := e.slotUp(ctx, sl.ID, UpOptions{skipBackupCheck: true, sameExit: ip})
		if err == nil {
			continue
		}
		if r.Failed == nil {
			r.Failed = map[string]string{}
		}
		r.Failed[sl.ID] = err.Error()
		var moved *exitMovedError
		r.moved = r.moved || errors.As(err, &moved)
		e.logf("提醒：%v", err)
		if derr := e.disconnect(ctx, sl, false); derr != nil {
			e.logf("提醒：%v", derr)
		}
		_ = e.st.ClearApplied(sl.ID)
		_ = e.st.ClearWatch(sl.ID)
	}
}
