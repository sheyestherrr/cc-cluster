package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// workerDNS 写进 worker 的 /etc/resolv.conf。查询包经默认路由到网关，在 TUN 层被核心接管，
// 实际并不会到达这个地址；它只需要是一个普通的公网解析器地址。
const workerDNS = "1.1.1.1"

// dmiPath 是容器里 DMI 信息的位置（/sys/class/dmi/id 是指向它的符号链接）。
const dmiPath = "/sys/devices/virtual/dmi/id"

// Docker 默认遮蔽的路径。MaskedPaths 一旦给出就整体替换默认值，所以这里要带上它们。
var defaultMaskedPaths = []string{
	"/proc/asound", "/proc/acpi", "/proc/interrupts", "/proc/kcore", "/proc/keys",
	"/proc/latency_stats", "/proc/timer_list", "/proc/timer_stats", "/proc/sched_debug",
	"/proc/scsi", "/sys/firmware", "/sys/devices/virtual/powercap",
}

// workerParams 是构造 worker 容器所需的全部输入。
type workerParams struct {
	Image string
	Slot  model.Slot
	Ident model.Identity
	// TZ 与 Lang 是已经结合落地设置算出的实际值；TZ 可以为空。
	TZ, Lang string
	// HomeDir 是该槽的 HOME 在宿主上的路径。
	HomeDir string
	// 下面三项是可选的硬件信息覆盖在宿主上的路径；为空表示不覆盖。
	DMIDir, CPUInfo, MemInfo string
	// CPUOnline 是写着在线核范围的文件在宿主上的路径，与 CPUInfo 同时给出；
	// 给出时容器被绑到前 FakeCPUs 个核上，/sys 里的在线核范围用这个文件盖住。
	CPUOnline string
	FakeCPUs  int
	// TmuxDir 是该槽的宿主 tmux socket 目录；为空表示没有开启桥接。
	TmuxDir string
	// GitDirs 是要以只读方式再挂一次的 .git（见 gitDirs），只在槽位开启“.git 只读”时给出。
	GitDirs []model.Mount
	Labels  map[string]string
}

// workerSpec 构造 worker 容器。
//
// 网络模式固定为 none：容器启动时只有 lo，之后由助手接一条到网关的 veth。
// 环境变量是白名单，任何代理变量都不会出现。
//
// 身份文件（passwd、group、machine-id）不用挂载，而是在容器创建后写进它自己的文件层，见 workerSeed：
// 挂载会出现在容器内的 /proc/self/mountinfo 里，并带出宿主上的路径。rootfs 因此不是只读的，
// 但 worker 内的用户没有 root 身份也没有任何能力，写不了系统目录。
func workerSpec(p workerParams) dockerapi.ContainerSpec {
	home, user := p.Ident.Home(), p.Ident.UserName()
	env := map[string]string{
		"HOME":    home,
		"USER":    user,
		"LOGNAME": user,
		"SHELL":   p.Slot.Shell,
		"PATH":    home + "/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"TERM":    "xterm-256color",
		"LANG":    p.Lang,
	}
	if p.TZ != "" {
		env["TZ"] = p.TZ
	}
	for k, v := range p.Slot.Env {
		if !model.IsProxyEnv(k) {
			env[k] = v
		}
	}
	envList := make([]string, 0, len(env))
	for k, v := range env {
		envList = append(envList, k+"="+v)
	}
	sort.Strings(envList)

	binds := []string{p.HomeDir + ":" + home}
	for _, m := range p.Slot.Mounts {
		b := m.Source + ":" + m.Target
		if m.ReadOnly {
			b += ":ro"
		}
		binds = append(binds, b)
	}
	masked := append([]string(nil), defaultMaskedPaths...)
	if p.DMIDir != "" {
		binds = append(binds, p.DMIDir+":"+dmiPath+":ro")
	} else {
		// DMI 信息（厂商、型号等）是宿主机的硬件身份，所有槽都相同；不覆盖时就遮成空的。
		masked = append(masked, dmiPath)
	}
	if p.CPUInfo != "" {
		binds = append(binds, p.CPUInfo+":/proc/cpuinfo:ro")
	}
	if p.MemInfo != "" {
		binds = append(binds, p.MemInfo+":/proc/meminfo:ro")
	}
	cpuset := ""
	if p.CPUOnline != "" && p.FakeCPUs > 0 {
		// 只盖住 /proc/cpuinfo 的话，nproc、sysconf 和调度亲和性仍是宿主的核数。
		// 绑核让亲和性变成 N 个，这三个文件让按 /sys 数核的程序也得到 N。
		// /proc/stat 是动态的，不盖：换成静态文件的话 CPU 时间不再变化。
		cpuset = cpuRange(p.FakeCPUs)
		for _, f := range cpuRangeFiles {
			binds = append(binds, p.CPUOnline+":"+f+":ro")
		}
	}
	if p.TmuxDir != "" {
		// 挂的是目录而不是 socket 文件：宿主的 tmux server 重建后，worker 里看到的仍是新的 socket。
		// 槽内的路径与宿主相同，原因见 tmux.go 开头。
		binds = append(binds, p.TmuxDir+":"+p.TmuxDir)
	}

	var mounts []dockerapi.Mount
	for _, g := range p.GitDirs {
		mounts = append(mounts, dockerapi.Mount{Type: "bind", Source: g.Source, Target: g.Target, ReadOnly: true})
	}

	hc := dockerapi.HostConfig{
		NetworkMode: "none",
		Binds:       binds,
		Mounts:      mounts,
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		// /tmp 与 /var/tmp 用镜像自带的目录：可以执行程序，文件在磁盘上，不计入内存限额。
		// v0.0.9 之前二者是 tmpfs（根文件系统只读时留下的），Docker 默认给它加了 noexec，go test 等因此失败；见 legacyTmpfs。
		Sysctls: map[string]string{"net.ipv6.conf.all.disable_ipv6": "1"},
		// 私有的 cgroup 命名空间：否则 /proc/self/cgroup 里能看到带容器 ID 的 /docker/<id>。
		CgroupnsMode: "private",
		// 与桌面发行版一致：主机名解析到 127.0.1.1。
		ExtraHosts: []string{p.Ident.Hostname + ":127.0.1.1"},
		// Docker 每次启动容器都会重新生成 /etc/resolv.conf。这两项让生成的内容不带宿主的
		// search 域；启动后 workerSettle 再把它改写成只有一行 nameserver。
		DNS:         []string{workerDNS},
		DNSSearch:   []string{"."},
		Memory:      p.Slot.MemoryBytes,
		NanoCPUs:    int64(p.Slot.CPUs * 1e9),
		CpusetCpus:  cpuset,
		PidsLimit:   p.Slot.PidsLimit,
		Init:        dockerapi.Bool(true),
		MaskedPaths: masked,
		LogConfig:   &dockerapi.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "5m", "max-file": "2"}},
	}
	return dockerapi.ContainerSpec{
		Image:    p.Image,
		Hostname: p.Ident.Hostname,
		User:     fmt.Sprintf("%d:%d", p.Slot.UID, p.Slot.GID),
		Env:      envList,
		// 覆盖镜像自带的入口：worker 只是一个常驻的环境，实际程序经 exec 进入。
		Entrypoint: []string{"sleep", "infinity"},
		WorkingDir: home,
		Labels:     p.Labels,
		HostConfig: hc,
	}
}

// gitDirs 列出开启“.git 只读”时要以只读方式再挂一次的 .git：每个读写挂载的目录本身及其下一级目录中的 .git
// （目录，或工作树、子模块所用的文件）。槽内不能改写其中的钩子与配置，宿主上的 git 也就不会执行槽内写入的命令。
// 只看创建 worker 时已存在的：之后新建或克隆的仓库在重建 worker 后才受保护。符号链接不处理。
// 某个位置由更具体的另一个挂载提供时，由那个挂载负责；它是只读的就不必再挂。
func gitDirs(mounts []model.Mount) []model.Mount {
	var out []model.Mount
	seen := map[string]bool{}
	add := func(i int, src, dst string) {
		if seen[dst] || ownerMount(mounts, dst) != i {
			return
		}
		if fi, err := os.Lstat(src); err != nil || !(fi.IsDir() || fi.Mode().IsRegular()) {
			return
		}
		seen[dst] = true
		out = append(out, model.Mount{Source: src, Target: dst, ReadOnly: true})
	}
	for i, m := range mounts {
		if m.ReadOnly {
			continue
		}
		add(i, filepath.Join(m.Source, ".git"), path.Join(m.Target, ".git"))
		entries, err := os.ReadDir(m.Source)
		if err != nil {
			continue
		}
		for _, en := range entries {
			if en.IsDir() && en.Name() != ".git" {
				add(i, filepath.Join(m.Source, en.Name(), ".git"), path.Join(m.Target, en.Name(), ".git"))
			}
		}
	}
	return out
}

// gitDirsKey 是一组只读挂载的 .git 的摘要，用来判断 worker 创建之后挂载的目录中是否新建或删除了仓库。
func gitDirsKey(dirs []model.Mount) string {
	h := sha256.New()
	for _, d := range dirs {
		fmt.Fprintf(h, "%s\x00%s\n", d.Source, d.Target)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// ownerMount 返回槽内路径 target 实际所在的挂载：目标路径覆盖它的挂载中最具体的一个；没有时为 -1。
func ownerMount(mounts []model.Mount, target string) int {
	best := -1
	for i, m := range mounts {
		t := path.Clean(m.Target)
		if (t == "/" || target == t || strings.HasPrefix(target, t+"/")) && (best < 0 || len(t) > len(path.Clean(mounts[best].Target))) {
			best = i
		}
	}
	return best
}

// missingBindSource 返回容器的 Mounts 中宿主上已不存在的 bind 挂载源；都在时为空。
func missingBindSource(c dockerapi.Container) string {
	for _, m := range c.HostConfig.Mounts {
		if m.Type == "bind" {
			if _, err := os.Lstat(m.Source); err != nil {
				return m.Source
			}
		}
	}
	return ""
}

// linkMounts 在槽位的 HOME 里给每个挂载放一个同名的符号链接（~/project → /home/pi/project），
// 这样在槽内从 ~ 就能走到挂进来的目录。挂载仍在原路径上，链接只是多一个入口。
// HOME 里已有同名的东西时不动它；建不出来也不妨碍启动。
func linkMounts(homeDir, home string, mounts []model.Mount) {
	for _, m := range mounts {
		name, ok := model.LinkName(m.Target, home)
		if !ok {
			continue
		}
		link := filepath.Join(homeDir, name)
		if _, err := os.Lstat(link); err == nil {
			continue
		}
		_ = os.Symlink(m.Target, link)
	}
}

// unlinkMount 去掉 linkMounts 为 target 建的链接；只删仍然指向 target 的符号链接。
func unlinkMount(homeDir, home, target string) {
	name, ok := model.LinkName(target, home)
	if !ok {
		return
	}
	link := filepath.Join(homeDir, name)
	if dst, err := os.Readlink(link); err == nil && dst == target {
		_ = os.Remove(link)
	}
}

// /sys 里给出核范围的三个文件；glibc 的 sysconf、lscpu 等按它们数核。
var cpuRangeFiles = []string{
	"/sys/devices/system/cpu/online",
	"/sys/devices/system/cpu/possible",
	"/sys/devices/system/cpu/present",
}

// cpuRange 返回前 n 个核的范围写法："0" 或 "0-3"。
func cpuRange(n int) string {
	if n <= 1 {
		return "0"
	}
	return "0-" + strconv.Itoa(n-1)
}

// 镜像里没有 passwd / group 时使用的最小内容。
const (
	minimalPasswd = "root:x:0:0:root:/root:/sbin/nologin\nnobody:x:65534:65534:nobody:/nonexistent:/sbin/nologin\n"
	minimalGroup  = "root:x:0:\nnogroup:x:65534:\n"
)

// mergePasswd 在镜像自带的 /etc/passwd 上加入该槽的用户：去掉同名或同 UID 的已有条目，再追加一行。
// 保留镜像原有的系统账号，读起来和一台普通机器一样。
func mergePasswd(base []byte, ident model.Identity, slot model.Slot) []byte {
	if len(bytes.TrimSpace(base)) == 0 {
		base = []byte(minimalPasswd)
	}
	user, uid := ident.UserName(), strconv.Itoa(slot.UID)
	var out []string
	for _, line := range strings.Split(strings.TrimRight(string(base), "\n"), "\n") {
		f := strings.Split(line, ":")
		if len(f) >= 3 && (f[0] == user || f[2] == uid) {
			continue
		}
		out = append(out, line)
	}
	gecos := strings.ToUpper(user[:1]) + user[1:]
	out = append(out, fmt.Sprintf("%s:x:%d:%d:%s:%s:%s", user, slot.UID, slot.GID, gecos, ident.Home(), slot.Shell))
	return []byte(strings.Join(out, "\n") + "\n")
}

// mergeGroup 保证该槽的 GID 在 /etc/group 里有名字：已有同 GID 的组就沿用，
// 否则去掉同名的组并追加一个与用户同名的组。
func mergeGroup(base []byte, ident model.Identity, slot model.Slot) []byte {
	if len(bytes.TrimSpace(base)) == 0 {
		base = []byte(minimalGroup)
	}
	user, gid := ident.UserName(), strconv.Itoa(slot.GID)
	var out []string
	hasGID := false
	for _, line := range strings.Split(strings.TrimRight(string(base), "\n"), "\n") {
		f := strings.Split(line, ":")
		if len(f) >= 3 && f[2] == gid {
			hasGID = true
		} else if len(f) >= 3 && f[0] == user {
			continue
		}
		out = append(out, line)
	}
	if !hasGID {
		out = append(out, fmt.Sprintf("%s:x:%d:", user, slot.GID))
	}
	return []byte(strings.Join(out, "\n") + "\n")
}

// workerSettleScript 在 worker 每次启动后以容器内的 root 身份执行一次。
//
// 容器内的 root 没有任何能力，但它是这些文件的属主，所以改得动：
//   - 删除 /.dockerenv：这个文件是"我在 Docker 容器里"的直接标记。
//   - 把 Docker 生成的 /etc/resolv.conf 改写成只有一行 nameserver。
//   - 镜像里有对应的时区数据时，设置 /etc/localtime 与 /etc/timezone。
//   - 槽位开启“.git 只读”时，写入 Claude Code 的托管设置，关掉后台会话的工作树隔离；关闭时删除。
//     后台会话默认先在 .claude/worktrees/ 新建工作树（要写 .git），失败后 Claude Code 拒绝修改文件。
//     托管设置在容器自己的 /etc 中，只作用于该槽内的 Claude Code，不改 HOME 与项目文件；写不进去不影响启动。
const workerSettleScript = `set -e
rm -f /.dockerenv
printf 'nameserver %s\n' "$CC_DNS" > /etc/resolv.conf
if [ -n "$CC_TZ" ] && [ -e "/usr/share/zoneinfo/$CC_TZ" ]; then
	ln -sfn "/usr/share/zoneinfo/$CC_TZ" /etc/localtime
	printf '%s\n' "$CC_TZ" > /etc/timezone
fi
d=/etc/claude-code/managed-settings.d
if [ -n "$CC_NO_BG_ISOLATION" ]; then
	{ mkdir -p "$d" && printf '%s\n' '{"worktree": {"bgIsolation": "none"}}' > "$d/worktree.json"; } || true
else
	rm -f "$d/worktree.json" 2>/dev/null || true
	rmdir "$d" /etc/claude-code 2>/dev/null || true
fi
`

// dmiFiles 把身份里的机型信息展开成 DMI 目录下的文件。
func dmiFiles(dmi map[string]string) map[string][]byte {
	files := map[string][]byte{}
	for k, v := range dmi {
		files[k] = []byte(v + "\n")
	}
	us := func(k string) string { return strings.ReplaceAll(dmi[k], " ", "") }
	alias := fmt.Sprintf("dmi:bvn%s:bvr%s:bd%s:svn%s:pn%s:pvr%s:rvn%s:rn%s:rvr%s:cvn%s:ct%s:cvr:sku%s:",
		us("bios_vendor"), us("bios_version"), dmi["bios_date"], us("sys_vendor"), us("product_name"), us("product_version"),
		us("board_vendor"), us("board_name"), us("board_version"), us("chassis_vendor"), dmi["chassis_type"], us("product_sku"))
	files["modalias"] = []byte(alias + "\n")
	files["uevent"] = []byte("MODALIAS=" + alias + "\n")
	return files
}

// limitCPUInfo 把 /proc/cpuinfo 截成 n 个处理器，并让每个处理器里的核数字段与之一致。
func limitCPUInfo(real []byte, n int) []byte {
	blocks := strings.Split(strings.TrimSpace(string(real)), "\n\n")
	if n <= 0 || n > len(blocks) {
		n = len(blocks)
	}
	var out []string
	for _, b := range blocks[:n] {
		lines := strings.Split(b, "\n")
		for i, l := range lines {
			k, _, ok := strings.Cut(l, ":")
			if !ok {
				continue
			}
			switch strings.TrimSpace(k) {
			case "siblings", "cpu cores":
				lines[i] = k + ": " + strconv.Itoa(n)
			}
		}
		out = append(out, strings.Join(lines, "\n"))
	}
	return []byte(strings.Join(out, "\n\n") + "\n\n")
}

// limitMemInfo 把 /proc/meminfo 里以 kB 计的各项按"限额 / 实际总量"等比例缩小，
// 使 MemTotal 等于限额、其余各项仍然自洽。
func limitMemInfo(real []byte, limitBytes int64) []byte {
	lines := strings.Split(strings.TrimRight(string(real), "\n"), "\n")
	var total int64
	for _, l := range lines {
		if f := strings.Fields(l); len(f) == 3 && f[0] == "MemTotal:" {
			total, _ = strconv.ParseInt(f[1], 10, 64)
		}
	}
	limit := limitBytes / 1024
	if total <= 0 || limit <= 0 || limit >= total {
		return real
	}
	ratio := float64(limit) / float64(total)
	for i, l := range lines {
		f := strings.Fields(l)
		if len(f) != 3 || f[2] != "kB" || f[0] == "Hugepagesize:" {
			continue
		}
		v, err := strconv.ParseInt(f[1], 10, 64)
		if err != nil {
			continue
		}
		scaled := int64(math.Round(float64(v) * ratio))
		if f[0] == "MemTotal:" {
			scaled = limit
		}
		lines[i] = fmt.Sprintf("%-16s%8d kB", f[0], scaled)
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}
