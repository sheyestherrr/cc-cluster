package engine

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/netplan"
	"github.com/sheyestherrr/cc-cluster/internal/update"
)

// 槽位状态。只有 StateReady 允许进入。
const (
	StateHold    = "hold"    // 手动断网
	StateAbsent  = "absent"  // 没有 worker 容器
	StateStopped = "stopped" // worker 容器没在运行
	StateOffline = "offline" // worker 在运行但没有接线（刚启动、网关重启过等）
	StatePending = "pending" // 已接线，但期望配置在上次应用之后变过，或没有应用记录
	StateReady   = "ready"   // 已接线，且与最近一次通过出口复测的配置一致
)

// SlotStatus 是一个槽位的现状。
type SlotStatus struct {
	Slot       model.Slot
	Identity   model.Identity
	State      string
	HoldReason string
	ExitIP     string    // 最近一次复测通过的出口
	ExitWhere  string    // 出口的国家与运营商，探测地址给出时才有
	AppliedAt  time.Time // 最近一次复测通过的时间
	WorkerIP   string
	// TmuxAlive 报告该槽的宿主 tmux 是否在运行；只在槽位开启了桥接时检查。
	TmuxAlive bool
	// Watch 是持续检测最近一次的结果；没有检测过（或重新接线后还没轮到）时为 nil。
	Watch *model.Watch
	// Check 是最近一次槽内自检的结果；没有自检过（或重新接线后还没有）时为 nil。
	Check *model.SlotCheck
	// wasReady 表示槽位最近一次启动通过了出口复测，之后没有被使用者停止；见 Restorable。
	wasReady bool
}

// SlotStatuses 返回全部槽位的现状。只读，不取锁。
func (e *Engine) SlotStatuses(ctx context.Context) ([]SlotStatus, error) {
	slots, err := e.st.Slots()
	if err != nil {
		return nil, err
	}
	out := make([]SlotStatus, 0, len(slots))
	for _, sl := range slots {
		s, err := e.slotStatus(ctx, sl)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// SlotStatus 返回一个槽位的现状。
func (e *Engine) SlotStatus(ctx context.Context, id string) (SlotStatus, error) {
	sl, err := e.st.Slot(id)
	if err != nil {
		return SlotStatus{}, err
	}
	return e.slotStatus(ctx, sl)
}

func (e *Engine) slotStatus(ctx context.Context, sl model.Slot) (SlotStatus, error) {
	s, err := e.readSlotStatus(ctx, sl)
	// 应用记录上没有“已停止”的标记，不一定就不是使用者停的（见 stoppedSince）；只在要据此恢复时才查。
	if err == nil && s.Restorable() && e.stoppedSince(sl.ID, s.AppliedAt) {
		s.wasReady = false
	}
	return s, err
}

func (e *Engine) readSlotStatus(ctx context.Context, sl model.Slot) (SlotStatus, error) {
	s := SlotStatus{Slot: sl}
	s.Identity, _, _ = e.st.Identity(sl.ID)
	applied, hasApplied, err := e.st.Applied(sl.ID)
	if err != nil {
		return s, err
	}
	if hasApplied {
		s.wasReady = !applied.Stopped
		s.ExitIP, s.AppliedAt = applied.ExitIP, applied.AppliedAt
		s.ExitWhere = exitWhere(applied.ExitCountry, applied.ExitOrg)
	}
	if p, err := netip.ParsePrefix(sl.Subnet); err == nil {
		s.WorkerIP = p.Addr().Next().Next().String()
	}
	if sl.TmuxBridge {
		s.TmuxAlive = e.TmuxAlive(ctx, sl.ID)
		rotateBridgeCalls(e.st.TmuxDir(sl.ID)) // 桥接记录不读也不会无限增长
	}
	if w, ok, _ := e.st.Watch(sl.ID); ok {
		s.Watch = &w
	}
	if c, ok, _ := e.st.Check(sl.ID); ok {
		s.Check = &c
	}

	if h, held, err := e.st.Hold(sl.ID); err != nil {
		return s, err
	} else if held {
		s.State, s.HoldReason = StateHold, h.Reason
		return s, nil
	}
	wc, ok, err := e.inspect(ctx, e.WorkerContainer(sl.ID))
	if err != nil {
		return s, err
	}
	switch {
	case !ok:
		s.State = StateAbsent
		return s, nil
	case !wc.State.Running:
		s.State = StateStopped
		return s, nil
	}

	s.State = StateOffline
	p, err := e.plan(ctx, sl.Gateway)
	if err != nil {
		return s, nil // 期望配置本身有问题时，只报告容器层面的状态
	}
	gc, ok, err := e.inspect(ctx, e.GatewayContainer(sl.Gateway))
	if err != nil {
		return s, err
	}
	if !ok || !gc.State.Running {
		return s, nil
	}
	plumbed, err := e.isPlumbed(ctx, &gatewayRuntime{name: gc.Name}, p.links[sl.ID])
	if err != nil || !plumbed {
		return s, err
	}
	s.State = StatePending
	digest, err := e.slotDigest(sl, s.Identity, p)
	if err != nil {
		return s, err
	}
	if hasApplied && applied.Digest != digest {
		// 之前的版本启动的槽位记下的是旧算法的摘要。
		if legacy, lerr := e.legacySlotDigest(sl, s.Identity, p); lerr == nil && applied.Digest == legacy {
			digest = legacy
		}
	}
	if hasApplied && applied.Digest == digest && applied.WorkerID == wc.ID && applied.GatewayID == gc.ID {
		s.State = StateReady
	}
	return s, nil
}

// RequireReady 在槽位不处于 ready 时返回说明原因的错误。进入槽位前调用。
func (e *Engine) RequireReady(ctx context.Context, id string) error {
	s, err := e.SlotStatus(ctx, id)
	if err != nil {
		return err
	}
	if s.State != StateReady {
		return fmt.Errorf("槽位 %s 的状态为 %s，尚未就绪；请先执行 slot up %s", id, s.State, id)
	}
	return nil
}

// Check 是 doctor 的一项检查结果。
type Check struct {
	Name   string
	OK     bool
	Detail string
}

// Doctor 检查这台机器能否运行本项目：Docker 可用、镜像在、
// 容器里能建 veth、写策略路由、打开 TUN 设备。不访问任何外部地址。
func (e *Engine) Doctor(ctx context.Context) []Check {
	var out []Check
	add := func(name string, ok bool, detail string) { out = append(out, Check{name, ok, detail}) }

	v := e.dk.Server()
	add("Docker 守护进程", true, fmt.Sprintf("版本 %s，API %s（使用 %s），%s/%s，内核 %s", v.Version, v.APIVersion, e.dk.APIVersion(), v.Os, v.Arch, v.KernelVersion))
	if info, err := e.dk.Info(ctx); err != nil {
		add("Docker 信息", false, err.Error())
	} else {
		add("Docker 信息", true, fmt.Sprintf("%s，cgroup v%s，存储驱动 %s，安全选项 %v", info.OperatingSystem, info.CgroupVersion, info.Driver, info.SecurityOptions))
	}

	// 槽内的用户取自运行 cc-cluster 的用户：以 root 运行时无法创建槽位，在这里提前指出。
	if uid, gid := os.Getuid(), os.Getgid(); uid == 0 || gid == 0 {
		add("运行用户", false, fmt.Sprintf("cc-cluster 正以 root 运行（UID %d，GID %d），无法创建槽位。%s", uid, gid, model.RootUserHint))
	} else {
		add("运行用户", true, fmt.Sprintf("UID %d，GID %d", uid, gid))
	}

	// 数据目录迁移或改名后，已有的 worker 仍挂载原来的路径。
	if stale, from := e.staleWorkers(ctx); len(stale) > 0 {
		add("数据目录与容器", false, fmt.Sprintf(
			"槽位 %s 的 worker 挂载的是另一个数据目录（%s）。数据目录已迁移或改名时，对这些槽位执行 slot up <槽位> --recreate 重建 worker；"+
				"该目录仍在使用时，两个数据目录的容器名前缀相同（%s），需为其中之一使用不同的前缀（导入时用 import --name 指定）",
			nameList(stale), from, e.cl.Name))
	} else {
		add("数据目录与容器", true, "现有的 worker 挂载的均为当前数据目录")
	}

	gwImage := e.cl.GatewayImage
	hasGW, err := e.dk.ImageExists(ctx, gwImage)
	add("网关镜像 "+gwImage, hasGW && err == nil, imageDetail(hasGW, err, imageHint(gwImage)))
	hasW, err := e.dk.ImageExists(ctx, e.cl.WorkerImage)
	add("worker 镜像 "+e.cl.WorkerImage, hasW && err == nil, imageDetail(hasW, err, imageHint(e.cl.WorkerImage)))
	// 镜像设置是本项目发布的版本时才能判断新旧。可删除的旧版本镜像只提示，不算未通过。
	_, gwRelease := update.ImageVersion(gwImage)
	_, wRelease := update.ImageVersion(e.cl.WorkerImage)
	if gwRelease || wRelease {
		switch old, _, err := e.OldImages(ctx); {
		case err != nil:
			add("旧版本镜像", false, err.Error())
		case len(old) == 0:
			add("旧版本镜像", true, "没有可删除的旧版本镜像")
		default:
			add("旧版本镜像", true, fmt.Sprintf("%d 个可删除；执行 cc-cluster images prune，或在网页界面的“系统”页点击“清理旧版本镜像”", len(old)))
		}
	}
	if !hasGW {
		add("容器内网络能力", false, "未找到网关镜像，已跳过")
		return out
	}

	// 在一个无网的一次性容器里走一遍网关要用的内核功能。
	script := fmt.Sprintf("ip link add t0 type veth peer name t1 && echo veth-ok && "+
		"ip rule add pref 1000 iif t0 lookup %d && ip rule add pref 1001 iif t0 unreachable && echo rule-ok && "+
		"test -c /dev/net/tun && echo tun-ok && mihomo -v | head -1", netplan.RouteTable)
	spec := dockerapi.ContainerSpec{
		Image:      gwImage,
		Entrypoint: []string{"/bin/sh", "-c"},
		Cmd:        []string{script},
		Labels:     e.labels(roleHelper, ""),
		HostConfig: dockerapi.HostConfig{
			NetworkMode: "none",
			CapDrop:     []string{"ALL"},
			CapAdd:      []string{"NET_ADMIN"},
			SecurityOpt: []string{"no-new-privileges"},
			Devices:     []dockerapi.DeviceMapping{{PathOnHost: "/dev/net/tun", PathInContainer: "/dev/net/tun", CgroupPermissions: "rwm"}},
		},
	}
	res, err := e.dk.RunOnce(ctx, spec)
	switch {
	case err != nil:
		add("容器内网络能力", false, err.Error())
	case res.ExitCode != 0:
		add("容器内网络能力", false, truncate(res.Stdout+res.Stderr, 300))
	default:
		add("容器内网络能力", true, "veth、策略路由、TUN 设备可用；"+lastLines(res.Stdout, 1))
	}
	return out
}

// staleWorkers 找出 HOME 挂载自别处的 worker：返回这些槽位，以及其中一个实际挂载的数据目录。
func (e *Engine) staleWorkers(ctx context.Context) (stale []string, from string) {
	slots, err := e.st.Slots()
	if err != nil {
		return nil, ""
	}
	for _, sl := range slots {
		c, ok, err := e.inspect(ctx, e.WorkerContainer(sl.ID))
		if err != nil || !ok {
			continue
		}
		ident, _, err := e.st.Identity(sl.ID)
		if err != nil {
			continue
		}
		if src, moved := homeMovedFrom(c.HostConfig.Binds, ident.Home(), e.st.HomeDir(sl.ID)); moved {
			stale = append(stale, sl.ID)
			if from == "" {
				// HOME 在 <数据目录>/slots/<槽位>/home。
				from = filepath.Dir(filepath.Dir(filepath.Dir(src)))
			}
		}
	}
	return stale, from
}

// homeMovedFrom 在容器的挂载中找出挂到 home 的那一项；它的宿主路径不是 want 时返回该路径。
func homeMovedFrom(binds []string, home, want string) (src string, moved bool) {
	for _, b := range binds {
		parts := strings.SplitN(b, ":", 3)
		if len(parts) >= 2 && parts[1] == home {
			return parts[0], filepath.Clean(parts[0]) != filepath.Clean(want)
		}
	}
	return "", false
}

func imageDetail(has bool, err error, hint string) string {
	switch {
	case err != nil:
		return err.Error()
	case !has:
		return "本机未找到；" + hint
	}
	return "已在本机"
}

// imageHint 说明本地缺一个镜像时该怎么办：带仓库地址的拉取，本机构建的名字用 make。
func imageHint(image string) string {
	if strings.Contains(image, "/") {
		return "执行 docker pull " + image
	}
	return "从源码执行 make images 构建"
}
