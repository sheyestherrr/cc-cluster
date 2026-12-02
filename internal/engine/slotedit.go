package engine

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/netplan"
	"github.com/sheyestherrr/cc-cluster/internal/store"
)

// SlotEdit 是对已有槽位的修改；为 nil 的项保持不变。
// 身份（machine-id、主机名、MAC、用户名）与 HOME 不在其中：它们随槽位保留，不能修改。
type SlotEdit struct {
	// Landing 与 ExitSub 是出口，最多指定一个：已添加的落地，或订阅中的节点（登记为槽位专用的出口节点）。
	Landing *string
	ExitSub *SubRef
	// Gateway 是线路；空串表示不经中转，使用不带中转的网关 DirectGatewayID（不存在时创建）。
	Gateway     *string
	Image       *string
	TZ          *string
	Lang        *string
	MemoryBytes *int64
	CPUs        *float64
	PidsLimit   *int64
	FakeDMI     *bool
	FakeProc    *bool
	GitReadOnly *bool
}

// Empty 报告是否没有任何修改。
func (ed SlotEdit) Empty() bool {
	return ed.Landing == nil && ed.ExitSub == nil && ed.Gateway == nil && ed.Image == nil && ed.TZ == nil && ed.Lang == nil &&
		ed.MemoryBytes == nil && ed.CPUs == nil && ed.PidsLimit == nil && ed.FakeDMI == nil && ed.FakeProc == nil &&
		ed.GitReadOnly == nil
}

// SetSlot 修改一个槽位的期望配置，返回修改后的槽位和需要提醒使用者的事项。
// 只改配置：运行中的槽位变为“配置待应用”，重新启动（worker 的规格变了时重建）后生效。
//
// 更换网关时槽位在新网关的地址池里重新分配网段；它在原网关上的线随即撤掉（两个网关的地址互不相通）。
// 出口改为订阅中的节点时，该节点登记为槽位专用的出口节点（已有时替换其片段）；改为落地时删除该节点。
func (e *Engine) SetSlot(ctx context.Context, id string, ed SlotEdit) (out model.Slot, warnings []string, err error) {
	unlock, err := e.st.Lock()
	if err != nil {
		return out, nil, err
	}
	defer unlock()
	var changed []string
	defer func() { e.record("slot.set", id, err, strings.Join(changed, "，")) }()

	sl, err := e.st.Slot(id)
	if err != nil {
		return out, nil, err
	}
	if ed.Empty() {
		return sl, nil, errors.New("未指定要修改的项")
	}
	if ed.Landing != nil && ed.ExitSub != nil {
		return sl, nil, errors.New("落地与订阅中的节点只能指定一个")
	}
	old := sl
	set := func(name string, differs bool) {
		if differs {
			changed = append(changed, name)
		}
	}
	// exitNode 是要新建或替换的槽位专用出口节点，在撤线之后保存；newGW 是要创建的不带中转的网关。
	var exitNode *model.Node
	var newGW *model.Gateway
	if ed.Landing != nil {
		set("落地 "+*ed.Landing, sl.Landing != *ed.Landing)
		sl.Landing = *ed.Landing
	}
	if ed.ExitSub != nil {
		n, err := e.subExitNode(id, *ed.ExitSub)
		if err != nil {
			return out, nil, err
		}
		cur, cerr := e.st.Node(n.ID)
		switch {
		case cerr != nil && !errors.Is(cerr, store.ErrNotFound):
			return out, nil, cerr
		case cerr == nil && exitOwner(cur) != id:
			return out, nil, fmt.Errorf("节点 %s 已存在且不是该槽位专用的出口节点，无法登记；请先删除该节点", n.ID)
		case cerr == nil && sameJSON(cur.Proxy, n.Proxy) && cur.Source != nil && *cur.Source == *n.Source:
		default:
			exitNode = &n
		}
		set("出口 "+exitLabel(n), sl.Landing != n.ID || exitNode != nil)
		sl.Landing = n.ID
	}
	if ed.Gateway != nil {
		gid := *ed.Gateway
		if gid == "" {
			g, create, err := e.directGateway()
			if err != nil {
				return out, nil, err
			}
			if create {
				newGW = &g
			}
			gid = g.ID
		}
		set("网关 "+gid, sl.Gateway != gid)
		sl.Gateway = gid
	}
	if ed.Image != nil {
		set("镜像", sl.Image != *ed.Image)
		sl.Image = *ed.Image
	}
	if ed.TZ != nil {
		set("时区", sl.TZ != *ed.TZ)
		sl.TZ = *ed.TZ
	}
	if ed.Lang != nil {
		set("语言", sl.Lang != *ed.Lang)
		sl.Lang = *ed.Lang
	}
	if ed.MemoryBytes != nil {
		set("内存上限", sl.MemoryBytes != *ed.MemoryBytes)
		sl.MemoryBytes = *ed.MemoryBytes
	}
	if ed.CPUs != nil {
		set("CPU 上限", sl.CPUs != *ed.CPUs)
		sl.CPUs = *ed.CPUs
	}
	if ed.PidsLimit != nil {
		set("进程数上限", sl.PidsLimit != *ed.PidsLimit)
		sl.PidsLimit = *ed.PidsLimit
	}
	if ed.FakeDMI != nil {
		set("DMI 覆盖", sl.FakeDMI != *ed.FakeDMI)
		sl.FakeDMI = *ed.FakeDMI
	}
	if ed.FakeProc != nil {
		set("/proc 显示", sl.FakeProc != *ed.FakeProc)
		sl.FakeProc = *ed.FakeProc
	}
	if ed.GitReadOnly != nil {
		set(".git 只读", sl.GitReadOnly != *ed.GitReadOnly)
		sl.GitReadOnly = *ed.GitReadOnly
	}
	if len(changed) == 0 {
		return sl, []string{"各项与当前配置相同，未作改动"}, nil
	}

	exitChanged := sl.Landing != old.Landing || sl.Gateway != old.Gateway || exitNode != nil
	var gw model.Gateway
	if newGW != nil {
		gw = *newGW
	} else if gw, err = e.st.Gateway(sl.Gateway); err != nil {
		return out, nil, err
	}
	gw.Normalize()
	var landing model.Node
	if exitNode != nil {
		landing = *exitNode
	} else if landing, err = e.st.Node(sl.Landing); err != nil {
		return out, nil, err
	}
	if landing.Role != model.RoleLanding {
		return out, nil, fmt.Errorf("节点 %s 的角色不是落地", landing.ID)
	}
	if owner := exitOwner(landing); owner != "" && owner != id {
		return out, nil, fmt.Errorf("节点 %s 是槽位 %s 专用的出口节点，不能用于其他槽位；需要多个槽位共用该出口时，请将订阅中的节点添加为落地后选用", landing.ID, owner)
	}
	// 原出口是该槽位专用的出口节点、现在不再使用时，保存后删除。
	dropExit := ""
	if sl.Landing != old.Landing {
		if n, nerr := e.st.Node(old.Landing); nerr == nil && exitOwner(n) == id {
			dropExit = n.ID
		}
	}
	if exitChanged && gw.Transit == "" {
		// 不带中转的网关直连落地：落地就是首跳，需要事先知道它的地址（与 AddSlot 相同）。
		if _, herr := landing.FirstHopIP(); herr != nil {
			if err := resolveFirstHop(ctx, &landing); err != nil {
				return out, nil, err
			}
			if exitNode != nil {
				exitNode = &landing
			} else if err := e.st.SaveNode(landing, false); err != nil {
				return out, nil, err
			}
		}
	}

	all, err := e.st.Slots()
	if err != nil {
		return out, nil, err
	}
	nodes, err := e.nodeMap()
	if err != nil {
		return out, nil, err
	}
	var used []netip.Prefix
	var sharing []string
	for _, o := range all {
		if o.ID == sl.ID {
			continue
		}
		if n, ok := nodes[o.Landing]; ok && sameExit(n, landing) {
			sharing = append(sharing, o.ID)
		}
		if o.Gateway == sl.Gateway {
			if p, perr := netip.ParsePrefix(o.Subnet); perr == nil {
				used = append(used, p)
			}
		}
	}
	if sl.Gateway != old.Gateway {
		pool, err := netip.ParsePrefix(gw.Pool)
		if err != nil {
			return out, nil, err
		}
		link, err := netplan.Allocate(pool, used)
		if err != nil {
			return out, nil, fmt.Errorf("网关 %s：%w", gw.ID, err)
		}
		sl.Subnet = link.Subnet.String()
	}
	sl.Normalize()
	if err := sl.Validate(); err != nil {
		return out, nil, err
	}
	if sl.FakeDMI {
		if ident, _, ierr := e.st.Identity(id); ierr != nil {
			return out, nil, ierr
		} else if len(ident.DMI) == 0 {
			return out, nil, fmt.Errorf("槽位 %s 保留的身份中没有机型信息，无法开启 DMI 覆盖", id)
		}
	}

	// 换了出口：先撤掉现有的线，再保存。否则同一网关上别的槽位启动时会按新配置重载核心，
	// 这个槽位的流量就在没有核对出口的情况下换到了新的落地。撤线后它没有网络，重新启动并通过出口复测后恢复。
	// 网关不在运行时线本来就不存在。
	if exitChanged {
		if e.dk == nil {
			return out, nil, errors.New("更换出口需要连接 Docker")
		}
		if err := e.disconnect(ctx, old, sl.Gateway != old.Gateway); err != nil {
			return out, nil, err
		}
	}
	if newGW != nil {
		err := e.st.SaveGateway(*newGW, true)
		e.record("gateway.add", newGW.ID, err, "")
		if err != nil {
			return out, nil, err
		}
	}
	if exitNode != nil {
		if err := e.st.SaveNode(*exitNode, false); err != nil {
			return out, nil, err
		}
	}
	if err := e.st.SaveSlot(sl, false); err != nil {
		return out, nil, err
	}
	if exitChanged {
		_ = e.st.ClearApplied(id)
		_ = e.st.ClearWatch(id)
	}
	if dropExit != "" {
		if err := e.st.DeleteNode(dropExit); err != nil {
			warnings = append(warnings, fmt.Sprintf("未能删除原出口节点 %s：%v", dropExit, err))
		}
	}
	if sl.Gateway != old.Gateway {
		// 原网关在运行就把这个槽的来源规则去掉（与 SlotRemove 相同）。
		if c, ok, ierr := e.inspect(ctx, e.GatewayContainer(old.Gateway)); ierr == nil && ok && c.State.Running {
			if _, _, uerr := e.gatewayUp(ctx, old.Gateway); uerr != nil {
				warnings = append(warnings, fmt.Sprintf("更新原网关 %s 的配置失败：%v", old.Gateway, uerr))
			}
		}
	}
	if sl.Landing != old.Landing || exitNode != nil {
		from := "落地 " + old.Landing
		if n, ok := nodes[old.Landing]; ok {
			from = exitLabel(n)
		}
		warnings = append(warnings, fmt.Sprintf("出口已更换，原为%s，现为%s；重新启动后，该槽位中账号的出口 IP 随之改变", from, exitLabel(landing)))
		if len(sharing) > 0 {
			warnings = append(warnings, e.sharingNotice(landing, sharing))
		}
		if landing.Direct {
			warnings = append(warnings, SubExitNotice)
		}
	}
	if exitChanged {
		warnings = append(warnings, "该槽位已撤线，当前无网络；重新启动并通过出口核对后恢复")
	}
	return sl, warnings, nil
}
