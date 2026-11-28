package engine

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/netplan"
)

// SlotEdit 是对已有槽位的修改；为 nil 的项保持不变。
// 身份（machine-id、主机名、MAC、用户名）与 HOME 不在其中：它们随槽位保留，不能修改。
type SlotEdit struct {
	Landing     *string
	Gateway     *string
	Image       *string
	TZ          *string
	Lang        *string
	MemoryBytes *int64
	CPUs        *float64
	PidsLimit   *int64
	FakeDMI     *bool
	FakeProc    *bool
}

// Empty 报告是否没有任何修改。
func (ed SlotEdit) Empty() bool {
	return ed.Landing == nil && ed.Gateway == nil && ed.Image == nil && ed.TZ == nil && ed.Lang == nil &&
		ed.MemoryBytes == nil && ed.CPUs == nil && ed.PidsLimit == nil && ed.FakeDMI == nil && ed.FakeProc == nil
}

// SetSlot 修改一个槽位的期望配置，返回修改后的槽位和需要提醒使用者的事项。
// 只改配置：运行中的槽位变为“配置待应用”，重新启动（worker 的规格变了时重建）后生效。
//
// 更换网关时槽位在新网关的地址池里重新分配网段；它在原网关上的线随即撤掉（两个网关的地址互不相通）。
// 直出的槽位的出口节点与网关由管理器创建，不能更换。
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
	old := sl
	set := func(name string, differs bool) {
		if differs {
			changed = append(changed, name)
		}
	}
	if ed.Landing != nil {
		set("落地 "+*ed.Landing, sl.Landing != *ed.Landing)
		sl.Landing = *ed.Landing
	}
	if ed.Gateway != nil {
		set("网关 "+*ed.Gateway, sl.Gateway != *ed.Gateway)
		sl.Gateway = *ed.Gateway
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
	if len(changed) == 0 {
		return sl, []string{"各项与当前配置相同，未作改动"}, nil
	}

	exitChanged := sl.Landing != old.Landing || sl.Gateway != old.Gateway
	if exitChanged {
		if n, nerr := e.st.Node(old.Landing); nerr == nil && n.Direct {
			return out, nil, fmt.Errorf("槽位 %s 为直出，出口节点与网关由管理器创建，不能更换；需要其他出口时请删除槽位（保留 HOME 与身份）后以相同名称重新创建", id)
		}
	}
	gw, err := e.st.Gateway(sl.Gateway)
	if err != nil {
		return out, nil, err
	}
	gw.Normalize()
	landing, err := e.st.Node(sl.Landing)
	if err != nil {
		return out, nil, err
	}
	if landing.Role != model.RoleLanding {
		return out, nil, fmt.Errorf("节点 %s 的角色不是落地", landing.ID)
	}
	if landing.Direct && exitChanged {
		return out, nil, fmt.Errorf("节点 %s 是直出槽位专用的出口，不能绑定到其他槽位", landing.ID)
	}
	if exitChanged && gw.Transit == "" {
		// 不带中转的网关直连落地：落地就是首跳，需要事先知道它的地址（与 AddSlot 相同）。
		if _, herr := landing.FirstHopIP(); herr != nil {
			if err := resolveFirstHop(ctx, &landing); err != nil {
				return out, nil, err
			}
			if err := e.st.SaveNode(landing, false); err != nil {
				return out, nil, err
			}
		}
	}

	all, err := e.st.Slots()
	if err != nil {
		return out, nil, err
	}
	var used []netip.Prefix
	var sharing []string
	for _, o := range all {
		if o.ID == sl.ID {
			continue
		}
		if o.Landing == sl.Landing {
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
	if err := e.st.SaveSlot(sl, false); err != nil {
		return out, nil, err
	}
	if exitChanged {
		_ = e.st.ClearApplied(id)
		_ = e.st.ClearWatch(id)
	}
	if sl.Gateway != old.Gateway {
		// 原网关在运行就把这个槽的来源规则去掉（与 SlotRemove 相同）。
		if c, ok, ierr := e.inspect(ctx, e.GatewayContainer(old.Gateway)); ierr == nil && ok && c.State.Running {
			if _, _, uerr := e.gatewayUp(ctx, old.Gateway); uerr != nil {
				warnings = append(warnings, fmt.Sprintf("更新原网关 %s 的配置失败：%v", old.Gateway, uerr))
			}
		}
	}
	if sl.Landing != old.Landing {
		warnings = append(warnings, fmt.Sprintf("出口由落地 %s 更换为 %s：重新启动后，该槽位中账号的出口 IP 随之改变", old.Landing, sl.Landing))
		if len(sharing) > 0 {
			warnings = append(warnings, fmt.Sprintf("落地 %s 已绑定槽位 %s，这些槽位的出口地址相同；同一落地最多同时为 %d 个槽位接线",
				sl.Landing, strings.Join(sharing, "、"), model.MaxSlotsPerLanding))
		}
	}
	if exitChanged {
		warnings = append(warnings, "该槽位已撤线，当前无网络；重新启动并通过出口核对后恢复")
	}
	return sl, warnings, nil
}
