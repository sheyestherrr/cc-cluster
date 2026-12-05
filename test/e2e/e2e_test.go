//go:build e2e

// Package e2e 是端到端测试：在真实的 Docker 上用假节点验证数据路径与故障时的行为。
//
// 拓扑：两个 internal 网络（出口网段 203.0.113.0/28、远端网段 198.51.100.0/28），
// 假中转跨接两个网络，两个假落地和一个假目标在远端网段。所有网络都是 internal，
// 没有任何一条通往宿主外部的路径；真实代理协议不在这里验证。
//
// 运行：make e2e（需要 Docker 和网关镜像）。
package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/sheyestherrr/cc-cluster/internal/cli"
	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
	"github.com/sheyestherrr/cc-cluster/internal/engine"
	"github.com/sheyestherrr/cc-cluster/internal/forward"
	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
)

const (
	cluster   = "cce2e"
	netEgress = "cce2e-egress"
	netRemote = "cce2e-remote"
	e2eLabel  = "cc-cluster.e2e"

	ipTransitEgress = "203.0.113.3"
	ipTransitRemote = "198.51.100.2"
	// hostEgress 是宿主在出口网络上的地址（网桥的地址）。
	hostEgress = "203.0.113.1"
	// 第二个假中转，用作候选。
	ipTransit2Egress = "203.0.113.9"
	ipTransit2Remote = "198.51.100.9"
	ipLandA          = "198.51.100.3"
	ipLandB          = "198.51.100.4"
	ipTarget         = "198.51.100.5"
	fakenet          = "/opt/e2e/fakenet"
)

// echoURLs 是网关的出口探测地址：与生产的默认值一样给两个（同一个假目标、不同的路径），一个失败时换下一个。
// worker 侧的探测对每个地址只试一次，只有一个地址时一次瞬时的连接超时就会让槽位撤线（CI 中出现过）。
var echoURLs = []string{"http://" + ipTarget + "/json", "http://" + ipTarget + "/json?second"}

type env struct {
	t     *testing.T
	ctx   context.Context
	dk    *dockerapi.Client
	eng   *engine.Engine
	st    *store.Store
	image string
	bin   string
}

type logWriter struct{ t *testing.T }

func (w logWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

func setup(t *testing.T) *env {
	t.Helper()
	base := os.Getenv("CC_E2E_DIR")
	if base == "" {
		t.Fatal("需要环境变量 CC_E2E_DIR（用 make e2e 运行）")
	}
	base, _ = filepath.Abs(base)
	image := os.Getenv("CC_E2E_GATEWAY_IMAGE")
	if image == "" {
		image = model.DefaultGatewayImage
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	t.Cleanup(cancel)

	dk, err := dockerapi.New(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if has, err := dk.ImageExists(ctx, image); err != nil || !has {
		t.Fatalf("本地没有网关镜像 %s（%v）；先执行 make image-gateway", image, err)
	}
	e := &env{t: t, ctx: ctx, dk: dk, image: image, bin: filepath.Join(base, "bin")}

	// 假服务的静态二进制，挂进各容器使用。
	if err := os.MkdirAll(e.bin, 0o755); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", filepath.Join(e.bin, "fakenet"), "./fakenet")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("构建 fakenet 失败: %v\n%s", err, out)
	}

	e.cleanup()
	if os.Getenv("CC_E2E_KEEP") == "" {
		t.Cleanup(e.cleanup)
	}

	// 出口网络明确给出网关地址：服务器为本机回环地址的节点经它连接宿主（Docker 28 的 internal 网络不指定时没有）。
	for name, ipam := range map[string][2]string{netEgress: {"203.0.113.0/28", hostEgress}, netRemote: {"198.51.100.0/28", ""}} {
		err := dk.NetworkCreate(ctx, dockerapi.NetworkSpec{Name: name, Internal: true, Subnet: ipam[0], Gateway: ipam[1], Labels: map[string]string{e2eLabel: "1"}})
		if err != nil {
			t.Fatalf("创建网络 %s: %v", name, err)
		}
	}
	e.service("target", netRemote, ipTarget, "target", ipTarget)
	e.service("land-a", netRemote, ipLandA, "socks5", "1080", ipTarget)
	e.service("land-b", netRemote, ipLandB, "socks5", "1080", ipTarget)
	e.service("transit", netEgress, ipTransitEgress, "socks5", "1080")
	if err := dk.NetworkConnect(ctx, netRemote, cluster+"-svc-transit", ipTransitRemote); err != nil {
		t.Fatalf("假中转接入远端网络: %v", err)
	}
	e.service("transit2", netEgress, ipTransit2Egress, "socks5", "1080")
	if err := dk.NetworkConnect(ctx, netRemote, cluster+"-svc-transit2", ipTransit2Remote); err != nil {
		t.Fatalf("第二个假中转接入远端网络: %v", err)
	}

	data := filepath.Join(base, "data")
	if err := os.RemoveAll(data); err != nil {
		t.Fatal(err)
	}
	e.st, err = store.Init(data, model.Cluster{Name: cluster, GatewayImage: image, WorkerImage: image})
	if err != nil {
		t.Fatal(err)
	}
	e.eng, err = engine.New(e.st, dk, logWriter{t})
	if e.eng != nil {
		e.eng.NoExitReport = true // 出口评估要访问外部接口，端到端测试不连外部地址
	}
	if err != nil {
		t.Fatal(err)
	}

	socks := func(server string) map[string]any {
		return map[string]any{"type": "socks5", "server": server, "port": 1080}
	}
	// 中转用域名 + connect_ipv4，顺带验证核心的 hosts 固定。
	must(t, e.eng.AddNode(e.ctx, model.Node{ID: "transit", Role: model.RoleTransit, Proxy: socks("transit.test"), ConnectIPv4: ipTransitEgress}))
	must(t, e.eng.AddNode(e.ctx, model.Node{ID: "transit2", Role: model.RoleTransit, Proxy: socks(ipTransit2Egress)}))
	must(t, e.eng.AddNode(e.ctx, model.Node{ID: "la", Role: model.RoleLanding, Proxy: socks(ipLandA), ExpectExitIP: ipLandA, TZ: "Asia/Tokyo"}))
	must(t, e.eng.AddNode(e.ctx, model.Node{ID: "lb", Role: model.RoleLanding, Proxy: socks(ipLandB), ExpectExitIP: ipLandB}))
	must(t, e.eng.AddNode(e.ctx, model.Node{ID: "lwrong", Role: model.RoleLanding, Proxy: socks(ipLandB), ExpectExitIP: "198.51.100.99"}))
	must(t, e.eng.AddNode(e.ctx, model.Node{ID: "ldead", Role: model.RoleLanding, Proxy: socks("198.51.100.98")}))
	must(t, e.eng.AddGateway(model.Gateway{
		ID: "main", Transit: "transit", EgressNetwork: netEgress,
		DNS: []string{"tcp://" + ipTarget + ":53"}, EchoURLs: echoURLs,
		ConnectURLs: []string{"http://" + ipTarget + "/"},
	}))
	e.addSlot("a", "la")
	e.addSlot("b", "lb")
	return e
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (e *env) hostTmuxVersion(bin string) string {
	out, _ := exec.Command(bin, "-V").Output()
	return strings.TrimSpace(string(out))
}

func truncateForLog(s string) string {
	if len(s) > 600 {
		return s[:600] + "…"
	}
	return s
}

func (e *env) addSlot(id, landing string) {
	e.t.Helper()
	sl := model.Slot{
		ID: id, Gateway: "main", Landing: landing, Shell: "/bin/sh", UID: os.Getuid(), GID: os.Getgid(),
		Mounts: []model.Mount{{Source: e.bin, Target: "/opt/e2e", ReadOnly: true}},
	}
	var opt engine.SlotOptions
	if id == "a" {
		// 槽 a 打开全部可选项，槽 b 保持默认，两种情形各有一个槽覆盖。
		opt.User = "kevin"
		sl.FakeDMI, sl.FakeProc, sl.CPUs, sl.MemoryBytes = true, true, 2, 1<<30
	}
	_, _, err := e.eng.AddSlot(e.ctx, sl, opt)
	must(e.t, err)
}

// service 启动一个假服务容器：没有任何能力，只接在 internal 网络上。
func (e *env) service(name, network, ip string, args ...string) {
	e.t.Helper()
	spec := dockerapi.ContainerSpec{
		Image:      e.image,
		Entrypoint: append([]string{fakenet}, args...),
		Labels:     map[string]string{e2eLabel: "1"},
		HostConfig: dockerapi.HostConfig{
			NetworkMode: network,
			Binds:       []string{e.bin + ":/opt/e2e:ro"},
			CapDrop:     []string{"ALL"},
			SecurityOpt: []string{"no-new-privileges"},
		},
		NetworkingConfig: &dockerapi.NetworkingConfig{EndpointsConfig: map[string]dockerapi.EndpointSettings{
			network: {IPAMConfig: &dockerapi.EndpointIPAM{IPv4Address: ip}},
		}},
	}
	cname := cluster + "-svc-" + name
	if _, err := e.dk.ContainerCreate(e.ctx, cname, spec); err != nil {
		e.t.Fatalf("创建假服务 %s: %v", name, err)
	}
	if err := e.dk.ContainerStart(e.ctx, cname); err != nil {
		e.t.Fatalf("启动假服务 %s: %v", name, err)
	}
}

// cleanup 删除本测试创建的全部容器和网络。
func (e *env) cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, sel := range []map[string]string{{"cc-cluster.cluster": cluster}, {e2eLabel: "1"}} {
		list, err := e.dk.ContainerList(ctx, sel)
		if err != nil {
			continue
		}
		for _, c := range list {
			_ = e.dk.ContainerRemove(ctx, c.ID)
		}
	}
	for _, n := range []string{netEgress, netRemote} {
		_ = e.dk.NetworkRemove(ctx, n)
	}
}

// w 在槽位的 worker 里运行 fakenet 客户端，返回它输出的那一行。
func (e *env) w(slot string, args ...string) string {
	e.t.Helper()
	return e.exec(e.eng.WorkerContainer(slot), append([]string{fakenet}, args...)...)
}

// wsh 在槽位的 worker 里运行一段 shell。
func (e *env) wsh(slot, script string) string {
	e.t.Helper()
	return e.exec(e.eng.WorkerContainer(slot), "/bin/sh", "-c", script)
}

// gw 在网关容器里运行一段 shell。
func (e *env) gw(script string) string {
	e.t.Helper()
	return e.exec(e.eng.GatewayContainer("main"), "/bin/sh", "-c", script)
}

func (e *env) exec(container string, cmd ...string) string {
	e.t.Helper()
	res, err := e.dk.Exec(e.ctx, container, cmd, dockerapi.ExecOptions{})
	if err != nil {
		e.t.Fatalf("在 %s 里执行 %v: %v", container, cmd, err)
	}
	return strings.TrimSpace(res.Stdout + res.Stderr)
}

// checkForward 在槽内启动一个只监听回环地址的服务，确认经端口转发能从宿主访问到它，且转发不改动 worker 的网络。
func (e *env) checkForward(t *testing.T, slot string) {
	t.Helper()
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Log("未找到 docker 命令行，跳过端口转发")
		return
	}
	worker := e.eng.WorkerContainer(slot)
	must(t, forward.Check(e.ctx, docker, worker))
	nics := func() string { return e.wsh(slot, "ls /sys/class/net | sort | tr '\\n' ' ' | sed 's/ $//'") }
	before := nics()
	e.wsh(slot, `nohup node -e 'require("http").createServer((q,s)=>s.end("in-slot:"+q.url)).listen(3000,"127.0.0.1")' >/dev/null 2>&1 &`)
	defer e.wsh(slot, "pkill -f 'listen(3000' || true")
	probe := `bash -c 'exec 3<>/dev/tcp/127.0.0.1/3000' 2>/dev/null && echo up || echo down`
	for i := 0; i < 50 && e.wsh(slot, probe) != "up"; i++ {
		time.Sleep(200 * time.Millisecond)
	}
	e.expect("槽内的服务已监听", `^up$`, e.wsh(slot, probe))

	get := func(port int) (string, error) {
		c, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 5*time.Second)
		if err != nil {
			return "", err
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
		fmt.Fprint(c, "GET /from-host HTTP/1.0\r\n\r\n")
		b, err := io.ReadAll(c)
		return string(b), err
	}
	f, err := forward.Start(e.ctx, 0, forward.ExecDialer(docker, worker, 3000))
	must(t, err)
	for i := 0; i < 2; i++ {
		body, err := get(f.HostPort())
		if err != nil || !strings.HasSuffix(body, "in-slot:/from-host") {
			t.Fatalf("经转发应读到槽内服务的应答: %q %v", body, err)
		}
	}
	port := f.HostPort()
	f.Close()
	if _, err := get(port); err == nil {
		t.Error("停止转发后端口不应再监听")
	}
	// 槽内没有服务监听的端口：连接直接结束，不挂起。
	f, err = forward.Start(e.ctx, 0, forward.ExecDialer(docker, worker, 3999))
	must(t, err)
	if body, _ := get(f.HostPort()); body != "" {
		t.Errorf("槽内无人监听时不应有应答: %q", body)
	}
	f.Close()
	if after := nics(); after != before {
		t.Errorf("转发不应改动 worker 的网卡：之前 %q，之后 %q", before, after)
	}
}

// pushRecorder 是假的推送服务，监听在本机：记下各渠道收到的通知；fail 为真时应答 500。
type pushRecorder struct {
	*httptest.Server
	mu   sync.Mutex
	fail bool
	got  []pushed
}

// pushed 是收到的一条通知：Path 区分渠道。
type pushed struct {
	Path  string
	Event string `json:"event"`
	Text  string `json:"text"`
}

func newPushRecorder(t *testing.T) *pushRecorder {
	p := &pushRecorder{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		msg := pushed{Path: r.URL.Path}
		_ = json.NewDecoder(r.Body).Decode(&msg)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.got = append(p.got, msg)
		if p.fail {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *pushRecorder) setFail(fail bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fail = fail
}

// take 取走到目前为止收到的通知，按渠道的路径索引。
func (p *pushRecorder) take() map[string]pushed {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[string]pushed{}
	for _, m := range p.got {
		out[m.Path] = m
	}
	p.got = nil
	return out
}

func (e *env) logs(service string) string {
	e.t.Helper()
	out, errOut, err := e.dk.ContainerLogs(e.ctx, cluster+"-svc-"+service)
	must(e.t, err)
	return out + errOut
}

func (e *env) expect(name, pattern, got string) {
	e.t.Helper()
	if !regexp.MustCompile(pattern).MatchString(got) {
		e.t.Errorf("%s：得到 %q，期望匹配 /%s/", name, got, pattern)
	}
}

func (e *env) state(slot string) string {
	e.t.Helper()
	s, err := e.eng.SlotStatus(e.ctx, slot)
	must(e.t, err)
	return s.State
}

func (e *env) up(slot, wantExit string) {
	e.t.Helper()
	res, err := e.eng.SlotUp(e.ctx, slot, engine.UpOptions{})
	if err != nil {
		e.t.Fatalf("slot up %s: %v", slot, err)
	}
	if res.ExitIP != wantExit {
		e.t.Fatalf("槽位 %s 的出口是 %s，期望 %s", slot, res.ExitIP, wantExit)
	}
}

const (
	seenA = `^OK SEEN 198\.51\.100\.3$`
	seenB = `^OK SEEN 198\.51\.100\.4$`
)

func TestEndToEnd(t *testing.T) {
	e := setup(t)

	t.Run("启动两个槽", func(t *testing.T) {
		e.t = t
		e.up("a", ipLandA)
		e.up("b", ipLandB)
		if e.state("a") != engine.StateReady || e.state("b") != engine.StateReady {
			t.Fatalf("两个槽都应是 ready: a=%s b=%s", e.state("a"), e.state("b"))
		}
	})
	if t.Failed() {
		t.Fatal("槽位没有起来，后续检查没有意义")
	}

	identA, _, _ := e.st.Identity("a")

	t.Run("worker内看到的环境", func(t *testing.T) {
		e.t = t
		e.expect("网卡只有 lo 和 eth0，没有 TUN", `^eth0 lo$`, e.wsh("a", "ls /sys/class/net | tr '\\n' ' ' | sed 's/ $//'"))
		e.expect("环境里没有代理变量", `^0$`, e.wsh("a", "env | grep -ci proxy"))
		e.expect("resolv.conf 只有一行 nameserver，不带宿主的 search 域", `^nameserver 1\.1\.1\.1$`, e.wsh("a", "cat /etc/resolv.conf"))
		e.expect("默认路由指向本槽网关", `^default via 10\.213\.250\.1 dev eth0`, e.wsh("a", "ip route show default"))
		e.expect("MAC 是持久化的那一个", "^"+identA.MAC+"$", e.wsh("a", "cat /sys/class/net/eth0/address"))
		e.expect("hostname", "^"+identA.Hostname+"/"+identA.Hostname+"$", e.wsh("a", "echo $(hostname)/$(cat /etc/hostname)"))
		e.expect("machine-id", "^"+identA.MachineID+"/"+identA.MachineID+"$", e.wsh("a", "echo $(cat /etc/machine-id)/$(cat /var/lib/dbus/machine-id)"))
		e.expect("以项目用户运行", `^`+regexp.QuoteMeta(e.wsh("a", "echo $(id -u):$(id -g)"))+`$`, e.wsh("a", "stat -c %u:%g /home/kevin"))
		e.expect("用户名与 HOME 是该槽自己的", `^kevin /home/kevin /home/kevin$`, e.wsh("a", "echo $(whoami) $HOME $(pwd)"))
		e.expect("passwd 保留镜像的系统账号并加入该槽用户", `^root:x:0:0:.*\nkevin:x:\d+:\d+:Kevin:/home/kevin:/bin/sh$`, e.wsh("a", "grep -E '^(root|kevin):' /etc/passwd"))
		e.expect("登录 shell 的 PATH 里仍有 HOME 下的程序目录", `(^|:)/home/kevin/\.local/bin(:|$)`, e.exec(e.eng.WorkerContainer("a"), "/bin/sh", "-lc", "echo $PATH"))
		e.expect("另一个槽没有指定用户名，用默认的 user", `^user /home/user$`, e.wsh("b", "echo $(whoami) $HOME"))
		e.expect("提示符片段写进了容器：两行，不带 hostname", `PS1='\\n[^']*\\u[^']*\\w[^']*\\A[^'h]*\\n❯ '`, e.wsh("b", "cat /etc/profile.d/prompt.sh"))
		e.expect("没有任何能力", `^CapEff:\s+0000000000000000$`, e.wsh("a", "grep CapEff /proc/self/status"))
		e.expect("系统目录写不动", `^denied denied$`, e.wsh("a", "for d in /etc /usr; do touch $d/.probe 2>/dev/null && echo wrote || echo denied; done | tr '\\n' ' ' | sed 's/ $//'"))
		e.expect("HOME 可写", `^ok$`, e.wsh("a", "touch /home/kevin/.probe && echo ok"))
		e.expect("/.dockerenv 已删除", `^gone$`, e.wsh("a", "test -e /.dockerenv && echo present || echo gone"))
		e.expect("/tmp、/var/tmp 不是单独的挂载，其中的程序可以运行", `^ran ran 0$`, e.wsh("a", "echo $(for d in /tmp /var/tmp; do printf '#!/bin/sh\\necho ran\\n' > $d/x && chmod +x $d/x && $d/x; rm -f $d/x; done) $(grep -cE ' /(var/)?tmp ' /proc/self/mountinfo)"))
		e.expect("cgroup 路径里没有容器 ID", `^0$`, e.wsh("a", "grep -c docker /proc/self/cgroup"))
		e.expect("身份文件不是挂载进来的", `^0$`, e.wsh("a", "grep -cE ' /etc/(passwd|group|machine-id) ' /proc/self/mountinfo"))
		e.expect("主机名解析到 127.0.1.1", `^127\.0\.1\.1\s+`+identA.Hostname+`$`, e.wsh("a", "grep 127.0.1.1 /etc/hosts"))
		e.expect("落地设置了时区的，沿用它而不是探测结果", `^Asia/Tokyo$`, e.wsh("a", "echo $TZ"))
		e.expect("落地没有设置时区的，首次启动时按出口探测结果设置", `^Europe/Berlin$`, e.wsh("b", "echo $TZ"))
		if lb, err := e.st.Node("lb"); err != nil || lb.TZ != "Europe/Berlin" || !lb.TZAuto {
			t.Errorf("探测到的时区应记在落地上，之后不再变动: %+v %v", lb, err)
		}
		e.expect("槽 a 的 DMI 是该槽身份里的机型", "^"+regexp.QuoteMeta(identA.DMI["sys_vendor"]+"/"+identA.DMI["product_name"])+"$", e.wsh("a", "echo \"$(cat /sys/class/dmi/id/sys_vendor)/$(cat /sys/class/dmi/id/product_name)\""))
		e.expect("槽 a 的 DMI 不含只有 root 可读的序列号", `^0$`, e.wsh("a", "ls /sys/class/dmi/id | grep -cE 'serial|uuid'"))
		e.expect("槽 b 的 DMI 信息被遮蔽", `^0$`, e.wsh("b", "ls /sys/devices/virtual/dmi/id 2>/dev/null | wc -l"))
		e.expect("槽 a 的 cpuinfo 与 meminfo 按限额显示", `^2 1048576$`, e.wsh("a", "echo $(grep -c ^processor /proc/cpuinfo) $(awk '/^MemTotal:/{print $2}' /proc/meminfo)"))
		e.expect("槽 a 被绑到前 2 个核，/sys 里的核范围一致", `^0-1 0-1 0-1 0-1$`, e.wsh("a", "echo $(cat /sys/devices/system/cpu/online) $(cat /sys/devices/system/cpu/possible) $(cat /sys/devices/system/cpu/present) $(awk '/^Cpus_allowed_list:/{print $2}' /proc/self/status)"))
		e.expect("worker 自己不能改路由", `not permitted`, e.wsh("a", "ip route add 192.0.2.0/24 dev eth0 2>&1"))
	})

	t.Run("透明转发与按来源分流", func(t *testing.T) {
		e.t = t
		e.expect("A 出口为落地 A", seenA, e.w("a", "get", ipTarget, "80", "sniff-a.example"))
		e.expect("B 出口为落地 B", seenB, e.w("b", "get", ipTarget, "80", "sniff-b.example"))
		e.expect("A 非嗅探端口 8080", seenA, e.w("a", "get", ipTarget, "8080"))
		// 槽内的 A 查询由核心答一个映射地址（100.64.0.0/10），不向外解析；连接时域名交给落地。
		const mapped = `^OK 100\.(6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7])\.`
		e.expect("A 系统解析得到映射地址（经 TUN 接管）", mapped, e.w("a", "resolve", "bar.example"))
		e.expect("A 直接问 8.8.8.8 也被接管", mapped, e.w("a", "dnsq", "8.8.8.8", "qux.example"))
		e.expect("A 按域名访问：出口为落地 A", seenA, e.w("a", "get", "byname.example", "80"))
		e.expect("按域名访问时域名交给落地解析", `REQ domain byname\.example:80`, e.logs("land-a"))
		if regexp.MustCompile(`DNSQ from \S+ qtype 1\b`).MatchString(e.logs("target")) {
			t.Errorf("槽内的 A 查询不应到达外部的 DNS 服务器：\n%s", e.logs("target"))
		}
		e.w("a", "dnsq", "8.8.8.8", "txt.example", "16")
		e.expect("映射答不了的查询（TXT）经中转到达 DNS", `DNSQ from 198\.51\.100\.2 qtype 16`, e.logs("target"))
		e.expect("嗅探到的域名交给落地", `REQ domain sniff-a\.example:80`, e.logs("land-a"))
		e.expect("A 业务 UDP 被拒", `^ERR`, e.w("a", "udp", ipTarget, "9999"))
		e.expect("A→B 跨槽不可达", `^ERR`, e.w("a", "get", "10.213.250.6", "80"))
		e.expect("A→网关地址上无开放端口", `^ERR ECONNREFUSED$`, e.w("a", "get", "10.213.250.1", "17000"))
		e.expect("A→首跳地址不被直接转发", `^ERR`, e.w("a", "get", ipTransitEgress, "1080"))
		e.expect("A→私网目的被拒", `^ERR`, e.w("a", "get", "192.168.1.1", "80"))

		gwIP := e.gw("ip -o -4 addr show eth0 | awk '{print $4}' | cut -d/ -f1")
		peers := map[string]bool{}
		for _, m := range regexp.MustCompile(`(?m)^PEER (\S+)`).FindAllStringSubmatch(e.logs("transit"), -1) {
			peers[m[1]] = true
		}
		if len(peers) != 1 || !peers[gwIP] {
			t.Errorf("中转只应见过网关（%s）一个来源，实际 %v", gwIP, peers)
		}
		if strings.Contains(e.logs("land-b"), "sniff-a.example") || strings.Contains(e.logs("land-a"), "sniff-b.example") {
			t.Error("出现了串线：一个槽的请求出现在另一个槽的落地上")
		}
	})

	t.Run("流量与连接归到各自的槽位", func(t *testing.T) {
		e.t = t
		began := time.Now()
		// 槽 A 开一条 6 秒的长连接，期间采样两次，结束后再采样一次。
		stream := make(chan string, 1)
		go func() {
			res, err := e.dk.Exec(e.ctx, e.eng.WorkerContainer("a"), []string{fakenet, "stream", ipTarget, "8081"}, dockerapi.ExecOptions{})
			if err != nil {
				stream <- "ERR " + err.Error()
				return
			}
			stream <- strings.TrimSpace(res.Stdout)
		}()
		time.Sleep(1500 * time.Millisecond)
		tr := engine.NewTraffic()
		must(t, e.eng.SampleInto(e.ctx, tr))
		time.Sleep(2 * time.Second)
		must(t, e.eng.SampleInto(e.ctx, tr))

		find := func(slot string) *engine.Conn {
			for _, c := range tr.Conns(slot) {
				if c.Port == 8081 {
					return &c
				}
			}
			return nil
		}
		snap := tr.Snapshot()
		a, b := snap.Slots["a"], snap.Slots["b"]
		t.Logf("采样：a=%+v b=%+v 连接 a=%+v b=%+v", a, b, tr.Conns("a"), tr.Conns("b"))
		if !snap.Recording {
			t.Error("这个进程应拿到写历史的互斥")
		}
		if _, ok := snap.Slots["b"]; !ok || a.Down == 0 || a.Up == 0 {
			t.Errorf("两个接了线的槽位都应有读数，A 的网卡上应有流量: a=%+v b=%+v", a, b)
		}
		if a.DownBps <= 0 || b.DownBps != 0 {
			t.Errorf("两次采样之间只有 A 在收数据: a=%v b=%v", a.DownBps, b.DownBps)
		}
		if c := find("a"); c == nil {
			t.Error("A 的长连接应出现在 A 的当前连接里")
		} else if c.Host != ipTarget || c.Net != "tcp" || c.Down == 0 || !strings.Contains(c.Chain, "la") || c.Start.Before(began.Add(-time.Minute)) || c.Start.After(time.Now()) {
			t.Errorf("A 的长连接：目标、流量、链路或开始时间不对: %+v", *c)
		}
		if c := find("b"); c != nil {
			t.Errorf("A 的连接不应算到 B 头上: %+v", *c)
		}

		e.expect("长连接正常结束", `^TICKS 12 closed$`, <-stream)
		time.Sleep(1500 * time.Millisecond)
		must(t, e.eng.SampleInto(e.ctx, tr))
		if c := find("a"); c != nil {
			t.Errorf("连接结束后不应还在当前连接里: %+v", *c)
		}
		ended, err := e.st.Conns("a", began, time.Now().Add(time.Minute))
		must(t, err)
		var got *model.ConnRecord
		for i := range ended {
			if ended[i].Port == 8081 {
				got = &ended[i]
			}
		}
		if got == nil || got.Host != ipTarget || got.Down == 0 || got.End.Before(got.Start) {
			t.Errorf("结束的连接应记进 A 的连接历史: %+v（全部 %+v）", got, ended)
		}
		if other, _ := e.st.Conns("b", began, time.Now().Add(time.Minute)); len(other) != 0 {
			for _, c := range other {
				if c.Port == 8081 {
					t.Errorf("B 的连接历史里不应有 A 的连接: %+v", c)
				}
			}
		}
	})

	t.Run("槽内自检", func(t *testing.T) {
		e.t = t
		// 端到端测试的 worker 用网关镜像（Alpine，没有 tzdata）：TZ 设置了也按 UTC 计时，时区一项应指出这一点；
		// 其余各项都应通过。
		check := func(slot string, tz func(detail string) bool) {
			res, err := e.eng.SlotCheck(e.ctx, slot)
			must(t, err)
			if len(res.Items) != 8 {
				t.Errorf("槽 %s 应有 8 项，实际 %d 项", slot, len(res.Items))
			}
			for _, it := range res.Items {
				switch {
				case it.Key == "tz":
					if it.Status != model.CheckFail || !tz(it.Detail) {
						t.Errorf("槽 %s 的时区一项不符：%s %s", slot, it.Status, it.Detail)
					}
				case it.Status != model.CheckPass:
					t.Errorf("槽 %s 的“%s”应通过，实际 %s：%s", slot, it.Name, it.Status, it.Detail)
				}
			}
			if s, err := e.eng.SlotStatus(e.ctx, slot); err != nil || s.Check == nil || s.Check.At != res.At {
				t.Errorf("槽 %s 的自检结果应保存下来: %+v %v", slot, s.Check, err)
			}
		}
		// 槽 b 的时区按出口探测结果设置（Europe/Berlin）：只缺时区数据。
		check("b", func(d string) bool { return strings.Contains(d, "安装 tzdata") && !strings.Contains(d, "slot set") })
		// 槽 a 的落地指定了 Asia/Tokyo，而探测服务答的出口所在地是 Europe/Berlin：两件事都应指出。
		check("a", func(d string) bool {
			return strings.Contains(d, "安装 tzdata") && strings.Contains(d, "slot set a --tz Europe/Berlin")
		})
		// 重新接线后，之前的自检结果不再适用。
		e.up("b", ipLandB)
		if s, err := e.eng.SlotStatus(e.ctx, "b"); err != nil || s.Check != nil {
			t.Errorf("重新接线后应清除自检结果: %+v %v", s.Check, err)
		}
	})

	t.Run("网关自身的出站限制", func(t *testing.T) {
		e.t = t
		e.expect("主路由表没有默认路由", `^0$`, e.gw("ip route show default | wc -l"))
		e.expect("出口网卡上只有首跳一条路由", `^203\.0\.113\.3 dev eth0 scope link\s*$`, e.gw("ip route show | grep eth0"))
		e.expect("网关直连目标不可达", `unreachable|Couldn't connect|Failed to connect`, e.gw("curl -sS -m 3 http://"+ipTarget+"/ 2>&1; true"))
		e.expect("网关直连出口网段其它地址不可达", `unreachable|Couldn't connect|Failed to connect`, e.gw("curl -sS -m 3 http://203.0.113.1/ 2>&1; true"))
		e.expect("控制接口只在 Unix socket 上", `^0$`, e.gw("netstat -lnt 2>/dev/null | grep -c ':9090' ; true"))
		// 127.0.0.11 是 Docker 给自定义网络配的内置解析器，同样只在回环网段上。
		e.expect("TCP 监听只在回环网段上", `^$`, e.gw("netstat -lnt 2>/dev/null | awk 'NR>2 && $4 !~ /^127\\./'"))
	})

	t.Run("出口与绑定不符时不接线且重载不影响别的槽", func(t *testing.T) {
		e.t = t
		// 槽 B 开一条 6 秒的长连接；期间登记槽 C 并尝试启动，这会让核心在线重载配置。
		stream := make(chan string, 1)
		go func() {
			res, err := e.dk.Exec(e.ctx, e.eng.WorkerContainer("b"), []string{fakenet, "stream", ipTarget, "8081"}, dockerapi.ExecOptions{})
			if err != nil {
				stream <- "ERR " + err.Error()
				return
			}
			stream <- strings.TrimSpace(res.Stdout)
		}()
		time.Sleep(1500 * time.Millisecond)

		e.addSlot("c", "lwrong")
		_, err := e.eng.SlotUp(e.ctx, "c", engine.UpOptions{})
		if err == nil || !strings.Contains(err.Error(), "不符") {
			t.Fatalf("出口与绑定不符时 slot up 应失败: %v", err)
		}
		if got := e.state("c"); got != engine.StateAbsent {
			t.Errorf("链路探测不过时不应创建 worker，状态是 %s", got)
		}
		e.expect("核心已加载新配置（槽 C 的探测入口在）", `^1$`, e.gw("netstat -lnt | grep -c '127.0.0.1:17002'"))
		e.expect("重载期间 B 的长连接一拍没丢", `^TICKS 12 closed$`, <-stream)
		e.expect("重载后 B 仍从落地 B 出", seenB, e.w("b", "get", ipTarget, "80"))
		e.expect("重载后 A 仍从落地 A 出", seenA, e.w("a", "get", ipTarget, "80"))

		must(t, e.eng.SlotRemove(e.ctx, "c", true))
		e.expect("删除槽 C 后它的探测入口消失", `^0$`, e.gw("netstat -lnt | grep -c '127.0.0.1:17002'; true"))
	})

	t.Run("链路不通时指出是哪一段", func(t *testing.T) {
		e.t = t
		// 中转可用，落地连不上：分段检查应当直接指出是中转到落地这一段。
		e.addSlot("d", "ldead")
		_, err := e.eng.SlotUp(e.ctx, "d", engine.UpOptions{})
		if err == nil || !strings.Contains(err.Error(), "中转 transit 自身可用，但经其无法连接落地 ldead") {
			t.Errorf("应指出中转可用而落地连不上: %v", err)
		}
		if got := e.state("d"); got != engine.StateAbsent {
			t.Errorf("链路不通时不应创建 worker，状态是 %s", got)
		}
		must(t, e.eng.SlotRemove(e.ctx, "d", true))

		// 同一个落地同时接线的槽位数有上限：槽 A 已经接着落地 la。
		e.eng.LandingLimit = 1
		e.addSlot("d", "la")
		_, err = e.eng.SlotUp(e.ctx, "d", engine.UpOptions{})
		if err == nil || !strings.Contains(err.Error(), "最多同时为 1 个槽位接线") {
			t.Errorf("落地接线的槽位数到上限时应拒绝: %v", err)
		}
		e.eng.LandingLimit = 0
		must(t, e.eng.SlotRemove(e.ctx, "d", true))
		e.expect("A 不受影响", seenA, e.w("a", "get", ipTarget, "80"))
	})

	t.Run("候选中转", func(t *testing.T) {
		e.t = t
		active := func() string {
			sts, err := e.eng.GatewayStatuses(e.ctx)
			must(t, err)
			for _, s := range sts {
				if s.Gateway.ID == "main" {
					return s.ActiveTransit
				}
			}
			return ""
		}
		// 候选接不通落地（这里是出口网段里一个没人应答的地址）：验证不过，不更换；明确跳过验证才换。
		must(t, e.eng.AddNode(e.ctx, model.Node{ID: "tdead", Role: model.RoleTransit, Proxy: map[string]any{"type": "socks5", "server": "203.0.113.13", "port": 1080}}))
		if _, err := e.eng.SetGatewayTransits(e.ctx, "main", []string{"transit", "tdead"}, engine.TransitOptions{}); err == nil || !strings.Contains(err.Error(), "tdead 无法连通落地") {
			t.Fatalf("接不通落地的候选应被拒绝并指名: %v", err)
		}
		if g, err := e.st.Gateway("main"); err != nil || len(g.Backups) != 0 {
			t.Fatalf("验证不过时网关不应改动: %+v %v", g, err)
		}
		if a := e.state("a"); a != engine.StateReady {
			t.Fatalf("验证不过不应影响已就绪的槽位: %s", a)
		}
		res, err := e.eng.SetGatewayTransits(e.ctx, "main", []string{"transit", "tdead"}, engine.TransitOptions{SkipChainCheck: true})
		must(t, err)
		if len(res.Failed) != 0 {
			t.Fatalf("跳过验证后应能更换，主用的仍可用: %+v", res)
		}

		// 在线加上一个候选：先验证每个中转都能接通两个槽位的落地（主用的中转是域名 + 固定地址），
		// 已就绪的槽位重新核对后仍然就绪，出口不变。
		res, err = e.eng.SetGatewayTransits(e.ctx, "main", []string{"transit", "transit2"}, engine.TransitOptions{})
		must(t, err)
		must(t, e.eng.RemoveNode("tdead"))
		if !res.Reloaded || len(res.Failed) != 0 || len(res.Rechecked) < 2 {
			t.Fatalf("加候选中转后的核对结果: %+v", res)
		}
		if a, b := e.state("a"), e.state("b"); a != engine.StateReady || b != engine.StateReady {
			t.Fatalf("加候选中转后槽位应仍就绪: a=%s b=%s", a, b)
		}
		e.expect("A 经主用中转，出口仍是落地 A", seenA, e.w("a", "get", ipTarget, "80"))
		if got := active(); got != "transit" {
			t.Errorf("主用的可用时应在用它，得到 %q", got)
		}

		// 主用的中转停掉：核心自己改用候选的，出口仍是各自的落地。
		must(t, e.dk.ContainerStop(e.ctx, cluster+"-svc-transit", 0))
		deadline := time.Now().Add(150 * time.Second)
		got := ""
		for time.Now().Before(deadline) {
			if got = e.w("a", "get", ipTarget, "80"); regexp.MustCompile(seenA).MatchString(got) {
				break
			}
			time.Sleep(3 * time.Second)
		}
		e.expect("主用中转停掉后 A 经候选恢复，出口仍是落地 A", seenA, got)
		e.expect("B 同样恢复，出口仍是落地 B", seenB, e.w("b", "get", ipTarget, "80"))
		if got := active(); got != "transit2" {
			t.Errorf("主用的不通时应在用候选，得到 %q", got)
		}
		if a := e.state("a"); a != engine.StateReady {
			t.Errorf("自动改用候选不应让槽位退出就绪: %s", a)
		}

		// 恢复主用的，并换回只有一个中转：后面的测试照旧。
		must(t, e.dk.ContainerStart(e.ctx, cluster+"-svc-transit"))
		res, err = e.eng.SetGatewayTransits(e.ctx, "main", []string{"transit"}, engine.TransitOptions{})
		must(t, err)
		if len(res.Failed) != 0 {
			t.Fatalf("换回单个中转后的核对结果: %+v", res)
		}
		e.expect("换回后 A 正常", seenA, e.w("a", "get", ipTarget, "80"))
		if _, err := e.eng.SetGatewayTransits(e.ctx, "main", []string{"transit", "la"}, engine.TransitOptions{}); err == nil {
			t.Error("落地不能当候选中转")
		}
		if err := e.eng.RemoveNode("transit2"); err != nil {
			t.Errorf("不再被引用的候选中转应能删除: %v", err)
		}
	})

	t.Run("网关在有无中转之间切换", func(t *testing.T) {
		e.t = t
		// main 的落地只在远端网络上，网关直连不到：验证不过，不去掉中转，槽位不受影响。
		if _, err := e.eng.UnsetGatewayTransit(e.ctx, "main", engine.TransitOptions{}); err == nil || !strings.Contains(err.Error(), "无法直连落地 la（槽位 a 使用中）") {
			t.Fatalf("直连不到落地时应拒绝并指名: %v", err)
		}
		if g, err := e.st.Gateway("main"); err != nil || g.Transit != "transit" {
			t.Fatalf("验证不过时网关不应改动: %+v %v", g, err)
		}
		if a := e.state("a"); a != engine.StateReady {
			t.Fatalf("验证不过不应影响已就绪的槽位: %s", a)
		}

		// 落地 lt 是出口网络上的假中转 transit2：网关直连与经中转都能到，目标看到的是它在远端网络的地址。
		const seenT2 = `^OK SEEN 198\.51\.100\.9$`
		must(t, e.eng.AddNode(e.ctx, model.Node{ID: "lt", Role: model.RoleLanding, Proxy: map[string]any{"type": "socks5", "server": ipTransit2Egress, "port": 1080}, ExpectExitIP: ipTransit2Remote}))
		must(t, e.eng.AddGateway(model.Gateway{
			ID: "flip", EgressNetwork: netEgress, Pool: "10.213.240.0/24",
			DNS: []string{"tcp://" + ipTarget + ":53"}, EchoURLs: echoURLs,
			ConnectURLs: []string{"http://" + ipTarget + "/"},
		}))
		_, _, err := e.eng.AddSlot(e.ctx, model.Slot{
			ID: "f", Gateway: "flip", Landing: "lt", Shell: "/bin/sh", UID: os.Getuid(), GID: os.Getgid(),
			Mounts: []model.Mount{{Source: e.bin, Target: "/opt/e2e", ReadOnly: true}},
		}, engine.SlotOptions{})
		must(t, err)
		e.up("f", ipTransit2Remote)
		dialsVia := func() bool {
			cfg, err := e.eng.Render(e.ctx, "flip", true)
			must(t, err)
			return strings.Contains(string(cfg), "dialer-proxy")
		}

		// 加上中转：先验证中转能接通落地，在线重载后重新核对，出口不变。
		res, err := e.eng.SetGatewayTransits(e.ctx, "flip", []string{"transit"}, engine.TransitOptions{})
		must(t, err)
		if !res.Reloaded || len(res.Failed) != 0 || len(res.Rechecked) != 1 {
			t.Fatalf("加上中转后的核对结果: %+v", res)
		}
		if !dialsVia() {
			t.Error("加上中转后落地应经中转拨号")
		}
		if f := e.state("f"); f != engine.StateReady {
			t.Fatalf("加上中转后槽位应仍就绪: %s", f)
		}
		e.expect("加上中转后 f 的出口不变", seenT2, e.w("f", "get", ipTarget, "80"))

		// 去掉中转：先验证网关能直连落地，在线重载后重新核对，出口不变。
		res, err = e.eng.UnsetGatewayTransit(e.ctx, "flip", engine.TransitOptions{})
		must(t, err)
		if !res.Reloaded || len(res.Failed) != 0 || len(res.Rechecked) != 1 {
			t.Fatalf("去掉中转后的核对结果: %+v", res)
		}
		if g, _ := e.st.Gateway("flip"); g.Transit != "" || dialsVia() {
			t.Errorf("去掉中转后应直连落地: %+v", g)
		}
		if f := e.state("f"); f != engine.StateReady {
			t.Fatalf("去掉中转后槽位应仍就绪: %s", f)
		}
		e.expect("去掉中转后 f 的出口不变", seenT2, e.w("f", "get", ipTarget, "80"))
		e.expect("A 不受影响", seenA, e.w("a", "get", ipTarget, "80"))

		must(t, e.eng.SlotRemove(e.ctx, "f", true))
		must(t, e.eng.GatewayDown(e.ctx, "flip", false))
		must(t, e.eng.RemoveGateway(e.ctx, "flip"))
		must(t, e.eng.RemoveNode("lt"))
	})

	t.Run("持续检测", func(t *testing.T) {
		e.t = t
		watch := func() map[string]model.Watch {
			res, err := e.eng.WatchOnce(e.ctx)
			must(t, err)
			out := map[string]model.Watch{}
			for _, w := range res {
				out[w.Slot] = w
			}
			return out
		}
		if w := watch(); w["a"].Status != engine.WatchOK || w["b"].Status != engine.WatchOK || w["a"].ExitIP != ipLandA {
			t.Fatalf("两个槽都正常时的检测结果: %+v", w)
		}

		// 通知：两个渠道，一个的内容包含出口 IP；连续 2 轮无法连接后通知。通知由测试进程（宿主）直接发出。
		push := newPushRecorder(t)
		must(t, e.eng.AddNotifier(model.Notifier{ID: "plain", Kind: model.NotifyWebhook, URL: push.URL + "/plain"}))
		must(t, e.eng.AddNotifier(model.Notifier{ID: "detail", Kind: model.NotifyWebhook, URL: push.URL + "/detail", WithIP: true}))
		must(t, e.eng.SetNotifyRounds(2))
		defer func() {
			_ = e.eng.RemoveNotifier("plain")
			_ = e.eng.RemoveNotifier("detail")
		}()

		// 落地连不上：只记下来，不断网保持；落地回来后自己恢复。
		must(t, e.dk.ContainerStop(e.ctx, cluster+"-svc-land-b", 0))
		if w := watch(); w["b"].Status != engine.WatchUnreachable || w["a"].Status != engine.WatchOK {
			t.Errorf("落地 B 停掉后的检测结果: %+v", w)
		}
		e.expect("落地停掉时 B 没有网络（不会改从中转出去）", `^ERR`, e.w("b", "get", ipTarget, "80"))
		if got := e.state("b"); got != engine.StateReady {
			t.Errorf("连不上不应让槽位被断网保持，状态是 %s", got)
		}
		if got := push.take(); len(got) != 0 {
			t.Errorf("只有一轮无法连接时不应通知: %+v", got)
		}
		// 第二轮仍然连不上：通知一次，之后不重复。
		if w := watch(); w["b"].Status != engine.WatchUnreachable || w["b"].Rounds != 2 || !w["b"].Since.Before(w["b"].At) {
			t.Errorf("第二轮的检测结果: %+v", w["b"])
		}
		got := push.take()
		if len(got) != 2 || got["/plain"].Event != model.EventUnreachable || !strings.Contains(got["/plain"].Text, "槽位 b 已连续 2 轮检测无法连接") {
			t.Errorf("连续两轮无法连接应通知两个渠道: %+v", got)
		}
		if w, _, _ := e.st.Watch("b"); !w.Notified {
			t.Errorf("通知送达后应在检测结果上标记: %+v", w)
		}
		must(t, e.dk.ContainerStart(e.ctx, cluster+"-svc-land-b"))
		time.Sleep(time.Second)
		if w := watch(); w["b"].Status != engine.WatchOK {
			t.Errorf("落地 B 回来后的检测结果: %+v", w["b"])
		}
		e.expect("落地回来后 B 自己恢复", seenB, e.w("b", "get", ipTarget, "80"))
		if got := push.take(); got["/plain"].Event != model.EventRecovered || !strings.Contains(got["/plain"].Text, "槽位 b 已恢复连接") {
			t.Errorf("恢复后应通知: %+v", got)
		}

		// 出口变了：把记录里“接线时核对过的出口”改成另一个地址，等于现在看到的出口与当时不同。
		// 这一轮推送服务出错：通知没有送达，留到下一轮再发。
		push.setFail(true)
		applied, ok, err := e.st.Applied("a")
		must(t, err)
		if !ok {
			t.Fatal("槽 a 应有接线记录")
		}
		applied.ExitIP = "198.51.100.77"
		must(t, e.st.SaveApplied("a", applied))
		if w := watch(); w["a"].Status != engine.WatchChanged || w["b"].Status != engine.WatchOK {
			t.Errorf("出口变了时的检测结果: %+v", w)
		}
		s, err := e.eng.SlotStatus(e.ctx, "a")
		must(t, err)
		if s.State != engine.StateHold || !strings.Contains(s.HoldReason, "持续检测") || !strings.Contains(s.HoldReason, ipLandA) {
			t.Errorf("出口变了应自动断网保持并写明原因: %s %q", s.State, s.HoldReason)
		}
		e.expect("断网保持后 A 没有网络", `^ERR`, e.w("a", "get", ipTarget, "80"))
		e.expect("B 不受影响", seenB, e.w("b", "get", ipTarget, "80"))
		if got := push.take(); len(got) != 2 || got["/plain"].Event != model.EventExitChanged {
			t.Errorf("出口变更时应尝试通知两个渠道: %+v", got)
		}
		if w, _, _ := e.st.Watch("a"); w.Notified {
			t.Error("通知没有送达时不应标记为已通知")
		}
		push.setFail(false)
		if w := watch(); len(w) != 1 || w["b"].Status != engine.WatchOK {
			t.Errorf("被断网保持的槽位不再检测: %+v", w)
		}
		// 上一轮没有送达的通知这一轮补发：默认不含出口 IP，开启了的渠道给出变更前后的地址。
		got = push.take()
		if !strings.Contains(got["/plain"].Text, "槽位 a 的出口已变更，已自动断网") || strings.Contains(got["/plain"].Text, "198.51.100") {
			t.Errorf("不含出口 IP 的通知不对: %+v", got["/plain"])
		}
		if !strings.Contains(got["/detail"].Text, "槽位 a：出口由 198.51.100.77 变更为 "+ipLandA+"，已自动断网") {
			t.Errorf("含出口 IP 的通知不对: %+v", got["/detail"])
		}
		if w, _, _ := e.st.Watch("a"); !w.Notified {
			t.Error("补发送达后应标记为已通知")
		}
		watch()
		if got := push.take(); len(got) != 0 {
			t.Errorf("送达之后不应重复通知: %+v", got)
		}
		must(t, e.eng.SlotRelease("a"))
		e.up("a", ipLandA)
		if s, _ := e.eng.SlotStatus(e.ctx, "a"); s.Watch != nil {
			t.Errorf("重新接线后应清掉之前的检测结果: %+v", s.Watch)
		}
	})

	t.Run("核心被杀", func(t *testing.T) {
		e.t = t
		stream := make(chan string, 1)
		go func() {
			res, _ := e.dk.Exec(e.ctx, e.eng.WorkerContainer("a"), []string{fakenet, "stream", ipTarget, "8081"}, dockerapi.ExecOptions{})
			stream <- strings.TrimSpace(res.Stdout)
		}()
		time.Sleep(1500 * time.Millisecond)
		// 先让监督进程暂停，否则它 1 秒后就把核心拉起来了，来不及观察"核心不在"时的状态。
		// 监督进程是容器 init 的唯一子进程。
		e.gw("kill -STOP $(pgrep -P 1 | head -1) && pkill mihomo")
		time.Sleep(300 * time.Millisecond)
		e.expect("TUN 消失且表 100 为空", `^nodev/$`, e.gw("(ip link show cc0 >/dev/null 2>&1 && echo dev || echo nodev) | tr -d '\\n'; echo /$(ip route show table 100 2>/dev/null)"))
		e.expect("A 新连接不可达", `^ERR E(NET|HOST)UNREACH$`, e.w("a", "get", ipTarget, "80"))
		e.expect("B 新连接不可达", `^ERR E(NET|HOST)UNREACH$`, e.w("b", "get", ipTarget, "80"))
		e.expect("A 的既有长连接中断", `^TICKS ([0-9]|1[01]) `, <-stream)

		// 不经管理器：监督进程自己把核心拉起来并恢复路由。
		e.gw("kill -CONT $(pgrep -P 1 | head -1)")
		deadline := time.Now().Add(30 * time.Second)
		var got string
		for time.Now().Before(deadline) {
			if got = e.w("a", "get", ipTarget, "80"); regexp.MustCompile(seenA).MatchString(got) {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		e.expect("监督进程重启核心后 A 自动恢复", seenA, got)
		e.expect("B 也恢复", seenB, e.w("b", "get", ipTarget, "80"))
	})

	t.Run("手动断网", func(t *testing.T) {
		e.t = t
		must(t, e.eng.SlotHold(e.ctx, "a", "e2e"))
		e.expect("A 断开后只剩 lo", `^lo$`, e.wsh("a", "ls /sys/class/net | tr '\\n' ' ' | sed 's/ $//'"))
		e.expect("A 无网", `^ERR ENETUNREACH$`, e.w("a", "get", ipTarget, "80"))
		e.expect("B 不受影响", seenB, e.w("b", "get", ipTarget, "80"))
		if got := e.state("a"); got != engine.StateHold {
			t.Errorf("状态应为 hold，得到 %s", got)
		}
		if _, err := e.eng.SlotUp(e.ctx, "a", engine.UpOptions{}); err == nil || !strings.Contains(err.Error(), "手动断网") {
			t.Fatalf("hold 期间 slot up 必须被拒绝: %v", err)
		}
		e.expect("被拒绝后仍然只有 lo", `^lo$`, e.wsh("a", "ls /sys/class/net | tr '\\n' ' ' | sed 's/ $//'"))
		must(t, e.eng.SlotRelease("a"))
		e.up("a", ipLandA)
		e.expect("解除后 A 恢复", seenA, e.w("a", "get", ipTarget, "80"))
	})

	t.Run("worker重启后没网直到重新接线", func(t *testing.T) {
		e.t = t
		name := e.eng.WorkerContainer("a")
		must(t, e.dk.ContainerStop(e.ctx, name, time.Second))
		must(t, e.dk.ContainerStart(e.ctx, name))
		e.expect("重启后只有 lo", `^lo$`, e.wsh("a", "ls /sys/class/net | tr '\\n' ' ' | sed 's/ $//'"))
		e.expect("重启后无网", `^ERR ENETUNREACH$`, e.w("a", "get", ipTarget, "80"))
		e.expect("网关侧的 veth 随之消失", `^gone$`, e.gw("ip link show cs0 >/dev/null 2>&1 && echo present || echo gone"))
		if got := e.state("a"); got != engine.StateOffline {
			t.Errorf("状态应为 offline，得到 %s", got)
		}
		e.up("a", ipLandA)
		e.expect("重新接线后 MAC 不变", "^"+identA.MAC+"$", e.wsh("a", "cat /sys/class/net/eth0/address"))
		e.expect("machine-id 不变", "^"+identA.MachineID+"$", e.wsh("a", "cat /etc/machine-id"))
		e.expect("HOME 里的文件还在", `^ok$`, e.wsh("a", "test -f /home/kevin/.probe && echo ok"))
		e.expect("重启后 /.dockerenv 没有回来，resolv.conf 仍只有一行", `^gone nameserver 1\.1\.1\.1$`, e.wsh("a", "echo $(test -e /.dockerenv && echo present || echo gone) $(cat /etc/resolv.conf)"))
	})

	t.Run("网关重建后逐槽恢复", func(t *testing.T) {
		e.t = t
		if err := e.eng.GatewayDown(e.ctx, "main", false); err == nil {
			t.Fatal("还有运行中的槽位时，不带 force 的 gateway down 必须被拒绝")
		}
		must(t, e.eng.GatewayDown(e.ctx, "main", true))
		e.expect("网关没了，A 只剩 lo", `^lo$`, e.wsh("a", "ls /sys/class/net | tr '\\n' ' ' | sed 's/ $//'"))
		e.expect("网关没了，B 无网", `^ERR ENETUNREACH$`, e.w("b", "get", ipTarget, "80"))
		workerBefore, _ := e.dk.ContainerInspect(e.ctx, e.eng.WorkerContainer("a"))

		e.up("a", ipLandA)
		e.expect("A 接回后出口正确", seenA, e.w("a", "get", ipTarget, "80"))
		e.expect("B 还没接线，仍无网", `^ERR ENETUNREACH$`, e.w("b", "get", ipTarget, "80"))
		if got := e.state("b"); got != engine.StateOffline {
			t.Errorf("B 的状态应为 offline，得到 %s", got)
		}
		e.up("b", ipLandB)
		e.expect("B 接回后出口正确", seenB, e.w("b", "get", ipTarget, "80"))
		workerAfter, _ := e.dk.ContainerInspect(e.ctx, e.eng.WorkerContainer("a"))
		if workerBefore.ID != workerAfter.ID || workerBefore.State.StartedAt != workerAfter.State.StartedAt {
			t.Error("重建网关不应重建或重启 worker")
		}
	})

	t.Run("宿主重启后恢复现场", func(t *testing.T) {
		e.t = t
		has := func(list []string, id string) bool {
			for _, v := range list {
				if v == id {
					return true
				}
			}
			return false
		}
		if list, err := e.eng.Restorable(e.ctx); err != nil || has(list, "a") || has(list, "b") {
			t.Fatalf("已就绪的槽位不需要恢复: %v %v", list, err)
		}
		// B 由使用者停止；随后模拟宿主重启：A 的 worker 与网关都停了。
		must(t, e.eng.SlotStop(e.ctx, "b"))
		must(t, e.dk.ContainerStop(e.ctx, e.eng.WorkerContainer("a"), time.Second))
		must(t, e.dk.ContainerStop(e.ctx, e.eng.GatewayContainer("main"), time.Second))
		list, err := e.eng.Restorable(e.ctx)
		must(t, err)
		if !has(list, "a") || has(list, "b") {
			t.Fatalf("应只恢复重启前已就绪、且不是使用者停止的槽位: %v", list)
		}
		// v0.0.5 及更早的版本停止槽位时不在应用记录上留标记，只有操作记录：
		// 升级之后（新的进程）仍应认出 B 是使用者停止的。
		ap, _, err := e.st.Applied("b")
		must(t, err)
		ap.Stopped = false
		must(t, e.st.SaveApplied("b", ap))
		upgraded, err := engine.New(e.st, e.dk, nil)
		must(t, err)
		if list, err := upgraded.Restorable(e.ctx); err != nil || !has(list, "a") || has(list, "b") {
			t.Fatalf("升级前由使用者停止的槽位不应计入需要恢复的: %v %v", list, err)
		}
		ap.Stopped = true
		must(t, e.st.SaveApplied("b", ap))
		// 槽位的配置未改动而出口与上次核对过的不同：恢复时不接线，报出口变更。记录改回后照常恢复。
		aa, _, err := e.st.Applied("a")
		must(t, err)
		realExit := aa.ExitIP
		aa.ExitIP = "198.51.100.77"
		must(t, e.st.SaveApplied("a", aa))
		res, err := e.eng.RestoreSlots(e.ctx)
		must(t, err)
		if len(res) != 1 || res[0].Slot != "a" || res[0].Err == nil || res[0].MovedFrom != "198.51.100.77" || res[0].MovedTo != ipLandA {
			t.Fatalf("出口与上次不同时不应恢复，并给出前后的出口: %+v", res)
		}
		if !strings.Contains(res[0].Error, "出口由 198.51.100.77 变为 "+ipLandA+"，未接线") {
			t.Errorf("恢复失败的说明: %s", res[0].Error)
		}
		if got := e.state("a"); got == engine.StateReady {
			t.Error("出口与上次不同时 A 不应接线")
		}
		aa.ExitIP = realExit
		must(t, e.st.SaveApplied("a", aa))
		res, err = e.eng.RestoreSlots(e.ctx)
		must(t, err)
		for _, r := range res {
			if r.Slot == "a" && (r.Err != nil || r.ExitIP != ipLandA) {
				t.Fatalf("A 应恢复到原来的出口: %+v", r)
			}
			if r.Slot == "b" {
				t.Fatal("使用者停止的槽位不应被恢复")
			}
		}
		e.expect("A 恢复后出口正确", seenA, e.w("a", "get", ipTarget, "80"))
		if got := e.state("b"); got != engine.StateStopped {
			t.Errorf("B 应保持停止，得到 %s", got)
		}
		// 使用者自己启动之后，B 重新计入“已就绪”。手动启动不比较出口，但出口与上次不同时给出提醒。
		ap.ExitIP = "198.51.100.78"
		must(t, e.st.SaveApplied("b", ap))
		up, err := e.eng.SlotUp(e.ctx, "b", engine.UpOptions{})
		if err != nil || up.ExitIP != ipLandB || up.PrevExit != "198.51.100.78" {
			t.Fatalf("手动启动应接线并给出上次的出口: %+v %v", up, err)
		}
		if up, err := e.eng.SlotUp(e.ctx, "b", engine.UpOptions{}); err != nil || up.PrevExit != "" {
			t.Errorf("出口与上次相同时不应提醒: %+v %v", up, err)
		}
		if list, _ := e.eng.Restorable(e.ctx); has(list, "b") {
			t.Errorf("B 已就绪，不需要恢复: %v", list)
		}
	})

	t.Run("端口转发需要bash", func(t *testing.T) {
		e.t = t
		docker, err := exec.LookPath("docker")
		if err != nil {
			t.Skip("未找到 docker 命令行")
		}
		// 这两个槽位用的是网关镜像，里面没有 bash：开启转发之前就应说明，而不是把 docker 的报错转给客户端。
		if err := forward.Check(e.ctx, docker, e.eng.WorkerContainer("a")); err == nil || !strings.Contains(err.Error(), "bash") {
			t.Errorf("镜像中没有 bash 时应说明原因: %v", err)
		}
	})

	t.Run("修改已有槽位", func(t *testing.T) {
		e.t = t
		set := func(ed engine.SlotEdit) []string {
			t.Helper()
			_, warnings, err := e.eng.SetSlot(e.ctx, "b", ed)
			must(t, err)
			return warnings
		}
		recreate := func(wantExit string) {
			t.Helper()
			res, err := e.eng.SlotUp(e.ctx, "b", engine.UpOptions{Recreate: true})
			must(t, err)
			if res.ExitIP != wantExit {
				t.Fatalf("B 的出口是 %s，期望 %s", res.ExitIP, wantExit)
			}
		}
		// 只改限额：线不动，出口不变，槽位变为“配置待应用”。
		cpus := 1.5
		if w := set(engine.SlotEdit{CPUs: &cpus}); len(w) != 0 {
			t.Errorf("只改限额不应有提醒: %v", w)
		}
		e.expect("改限额后 B 仍在线", seenB, e.w("b", "get", ipTarget, "80"))
		if got := e.state("b"); got != engine.StatePending {
			t.Errorf("改了配置后状态应为 pending，得到 %s", got)
		}
		// 更换落地：立即撤线，不会未经出口核对就从新的落地出站；别的槽位不受影响。
		la, lb := "la", "lb"
		if w := strings.Join(set(engine.SlotEdit{Landing: &la}), "\n"); !strings.Contains(w, "出口 IP") || !strings.Contains(w, "已撤线") {
			t.Errorf("更换落地应提醒出口改变与已撤线: %s", w)
		}
		e.expect("更换落地后 B 只剩 lo", `^lo$`, e.wsh("b", "ls /sys/class/net | tr '\\n' ' ' | sed 's/ $//'"))
		e.expect("更换落地后 B 无网", `^ERR ENETUNREACH$`, e.w("b", "get", ipTarget, "80"))
		e.expect("A 不受影响", seenA, e.w("a", "get", ipTarget, "80"))
		if list, _ := e.eng.Restorable(e.ctx); len(list) != 0 {
			t.Errorf("更换出口后的槽位不应被自动恢复: %v", list)
		}
		recreate(ipLandA)
		e.expect("B 改由新的落地出站", seenA, e.w("b", "get", ipTarget, "80"))
		e.expect("B 的 CPU 限额已生效", `^150000 100000$`, e.wsh("b", "cat /sys/fs/cgroup/cpu.max 2>/dev/null || echo \"$(cat /sys/fs/cgroup/cpu/cpu.cfs_quota_us) $(cat /sys/fs/cgroup/cpu/cpu.cfs_period_us)\""))
		// 改回原样，后面的检查按原来的出口进行。
		zero := 0.0
		set(engine.SlotEdit{Landing: &lb, CPUs: &zero})
		recreate(ipLandB)
		e.expect("B 回到原来的出口", seenB, e.w("b", "get", ipTarget, "80"))
		if got := e.state("b"); got != engine.StateReady {
			t.Errorf("改回并重建后应为 ready，得到 %s", got)
		}
	})

	t.Run("修改节点", func(t *testing.T) {
		e.t = t
		socks := func(server, password string) map[string]any {
			p := map[string]any{"type": "socks5", "server": server, "port": 1080}
			if password != "" {
				p["username"], p["password"] = "u", password
			}
			return p
		}
		set := func(id string, ed engine.NodeEdit) engine.Relink {
			t.Helper()
			res, err := e.eng.SetNode(e.ctx, id, ed)
			must(t, err)
			return res.Relink
		}
		ptr := func(v string) *string { return &v }
		onlyLo := func(slot string) {
			t.Helper()
			e.expect(slot+" 只剩 lo", `^lo$`, e.wsh(slot, "ls /sys/class/net | tr '\\n' ' ' | sed 's/ $//'"))
		}
		ready := func(slot, seen string) {
			t.Helper()
			if got := e.state(slot); got != engine.StateReady {
				t.Errorf("槽位 %s 应为 ready，得到 %s", slot, got)
			}
			e.expect(slot+" 在线", seen, e.w(slot, "get", ipTarget, "80"))
		}

		// 落地换口令：先撤线再保存，随后重新接线；出口未变，B 恢复，A 不受影响。
		r := set("lb", engine.NodeEdit{Proxy: socks(ipLandB, "new")})
		if len(r.Disconnected) != 1 || len(r.Rechecked) != 1 || len(r.Failed) != 0 {
			t.Errorf("换口令后的处理结果: %+v", r)
		}
		ready("b", seenB)
		e.expect("A 不受影响", seenA, e.w("a", "get", ipTarget, "80"))

		// 落地换成出口不同的服务器：重新核对发现出口变了，保持撤线，也不会被自动恢复。
		r = set("lb", engine.NodeEdit{Proxy: socks(ipLandA, "new"), ExpectExitIP: ptr("")})
		if why := r.Failed["b"]; !strings.Contains(why, "出口由 "+ipLandB+" 变为 "+ipLandA) {
			t.Errorf("出口改变时应保持撤线并说明: %+v", r)
		}
		onlyLo("b")
		e.expect("A 仍不受影响", seenA, e.w("a", "get", ipTarget, "80"))
		if list, _ := e.eng.Restorable(e.ctx); len(list) != 0 {
			t.Errorf("出口改变的槽位不应被自动恢复: %v", list)
		}
		// 改回：B 没有就绪，只撤线（本来就没有线）不重新核对；重新启动后恢复。
		r = set("lb", engine.NodeEdit{Proxy: socks(ipLandB, ""), ExpectExitIP: ptr(ipLandB)})
		if len(r.Rechecked) != 0 {
			t.Errorf("未就绪的槽位不应重新核对: %+v", r)
		}
		e.up("b", ipLandB)

		// 中转换口令：先验证能接通各落地，保存后在线重载网关，A、B 重新核对后仍就绪。
		r = set("transit", engine.NodeEdit{Proxy: socks("transit.test", "new")})
		if len(r.Reloaded) != 1 || len(r.Rechecked) != 2 || len(r.Failed) != 0 {
			t.Errorf("中转换口令后的处理结果: %+v", r)
		}
		ready("a", seenA)
		ready("b", seenB)
		// 新的连接接不通落地：不修改。
		if _, err := e.eng.SetNode(e.ctx, "transit", engine.NodeEdit{Proxy: socks("203.0.113.99", "")}); err == nil || !strings.Contains(err.Error(), "未修改") {
			t.Errorf("接不通落地的中转连接不应保存: %v", err)
		}
		if n, _ := e.st.Node("transit"); n.Server() != "transit.test" || n.ConnectIPv4 != ipTransitEgress {
			t.Errorf("验证不通过时中转应保持原样: %+v", n)
		}
		set("transit", engine.NodeEdit{Proxy: socks("transit.test", "")})
		ready("a", seenA)
	})

	t.Run("在项目目录里进入槽位", func(t *testing.T) {
		e.t = t
		// 项目放在单独的 work 目录下：数据目录的上级不允许挂进槽位。
		work := filepath.Join(filepath.Dir(e.st.Dir()), "work")
		proj := filepath.Join(work, "proj-b")
		other := filepath.Join(work, "proj-c")
		must(t, os.MkdirAll(filepath.Join(proj, "log"), 0o755))
		must(t, os.MkdirAll(other, 0o755))
		must(t, os.WriteFile(filepath.Join(proj, "log", "note.txt"), []byte("from-host\n"), 0o644))
		worker := e.eng.WorkerContainer("b")
		containerID := func() string {
			c, err := e.dk.ContainerInspect(e.ctx, worker)
			must(t, err)
			return c.ID
		}
		// 以非交互方式运行命令行：与用户在终端里敲的是同一条路径，只是命令的输出被收集回来。
		enter := func(args ...string) (string, int) {
			var out, errOut strings.Builder
			code := cli.Run(append([]string{"--data-dir", e.st.Dir(), "enter", "b"}, args...), strings.NewReader(""), &out, &errOut)
			return strings.TrimSpace(out.String()) + "|" + strings.TrimSpace(errOut.String()), code
		}

		before := containerID()
		got, code := enter(proj, "--", "pwd")
		if code == 0 || !strings.Contains(got, "--yes") {
			t.Fatalf("目录不在挂载范围内、又没有确认时，应拒绝并提示 --yes: %d %s", code, got)
		}
		if containerID() != before {
			t.Fatal("被拒绝时不应动 worker 容器")
		}

		got, code = enter(proj, "--yes", "--", "pwd")
		e.expect("新目录以相同的路径挂入并进入", "^"+regexp.QuoteMeta(proj)+`\|`, got)
		if code != 0 || containerID() == before {
			t.Fatalf("挂载新目录应重建 worker: code=%d", code)
		}
		e.expect("重建后仍从自己的落地出去", seenB, e.w("b", "get", ipTarget, "80"))
		e.expect("重建后身份文件重新写入，/.dockerenv 仍被删除", `^gone$`, e.wsh("b", "test -e /.dockerenv && echo present || echo gone"))

		after := containerID()
		got, code = enter(filepath.Join(proj, "log"), "--", "cat", "note.txt")
		e.expect("已挂载目录的子目录直接进入，工作目录就是它", `^from-host\|$`, got)
		if code != 0 || containerID() != after {
			t.Fatalf("子目录不应触发重建: code=%d", code)
		}

		// 包住数据目录的上级不能挂：里面有节点的账号密码和其他槽位的 HOME。
		got, code = enter(other, "--mount", filepath.Dir(work), "--yes", "--", "pwd")
		if code == 0 || !strings.Contains(got, "不允许挂载") || containerID() != after {
			t.Fatalf("包住数据目录的目录应被拒绝，且不动 worker: %d %s", code, got)
		}
		e.expect("挂载在 HOME 下有同名的快捷方式", `^from-host$`, e.wsh("b", "cat ~/proj-b/log/note.txt"))

		// 挂上级目录后，原先单独挂的子目录并进去；它下面的其他项目也不用再重建。
		got, code = enter(other, "--mount", work, "--yes", "--", "pwd")
		e.expect("用 --mount 指定挂上级目录", "^"+regexp.QuoteMeta(other)+`\|`, got)
		if code != 0 {
			t.Fatalf("挂上级目录失败: %s", got)
		}
		sl, err := e.st.Slot("b")
		must(t, err)
		if _, ok := model.ContainerPath(sl.Mounts, proj); !ok || len(sl.Mounts) != 2 {
			t.Fatalf("上级目录应覆盖原先的子目录挂载，只剩它和测试程序目录: %+v", sl.Mounts)
		}
		if e.state("b") != engine.StateReady {
			t.Fatalf("进入之后槽位应是 ready: %s", e.state("b"))
		}
	})

	t.Run("网页终端", func(t *testing.T) {
		e.t = t
		// 槽位 b 用网关镜像作 worker 镜像，其中没有 dtach：网页终端沿用直接运行的做法，网页界面退出时程序随之结束。
		// dtach 持有的情形见“网页终端由dtach持有”。
		ctx, cancel := context.WithTimeout(e.ctx, 2*time.Minute)
		defer cancel()
		wt := &webTest{e: e, ctx: ctx}
		w1 := wt.start()
		id, dir := wt.open(w1, "b")
		wt.upload(w1, "b")
		// 没有安装 Claude Code、也没有选安装方式时，说明须选择安装方式，不打开终端。
		if code, body := wt.call(w1, "POST", "/api/slots/b/terminals", `{"kind":"claude"}`); code == 200 || !strings.Contains(body, "尚未安装 Claude Code") {
			t.Fatalf("未安装 Claude Code 时应报错: %d %s", code, body)
		}
		v1 := wt.connect(w1, id, -1)

		// 登录 shell 在槽位的目录中运行，带终端，TERM 为 xterm-256color，尺寸为打开时给出的值。
		wt.input(v1, "echo T1-$((6*7)) $TERM $COLORTERM; tty; stty size; pwd; echo $$ >/tmp/e2e-term-shell; sleep 1234 & echo $! >/tmp/e2e-term-sleep\r")
		wt.readUntil(v1, "运行命令", `T1-42 xterm-256color truecolor\r\n/dev/pts/\d+\r\n30 100\r\n`+regexp.QuoteMeta(dir))
		// 调整尺寸后程序读到新的尺寸。
		must(t, v1.ws.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","rows":40,"cols":120}`)))
		time.Sleep(300 * time.Millisecond)
		wt.input(v1, "stty size\r")
		wt.readUntil(v1, "调整尺寸", `40 120\r\n`)
		shellPID := strings.TrimSpace(e.wsh("b", "cat /tmp/e2e-term-shell"))
		sleepPID := strings.TrimSpace(e.wsh("b", "cat /tmp/e2e-term-sleep"))
		e.expect("终端中的进程在运行", `^alive alive\s*$`, wt.alive("b", shellPID, sleepPID))

		// 在网页中关闭：查看端收到结束的消息，shell 与它启动的后台进程都结束（与关闭普通终端相同），记录目录删除。
		if code, body := wt.call(w1, "DELETE", "/api/terminals/"+id, ""); code != 200 {
			t.Fatalf("关闭终端: %d %s", code, body)
		}
		wt.readUntil(v1, "关闭后", `<exit>`)
		time.Sleep(time.Second)
		e.expect("关闭后终端中的进程都已结束", `^gone gone\s*$`, wt.alive("b", shellPID, sleepPID))
		e.expect("关闭后记录目录已删除", `^gone\s*$`, e.wsh("b", "[ -e /tmp/.cc-term/"+id+" ] && echo exists || echo gone"))
		if wt.listed(w1, id) {
			t.Fatal("关闭后不应在列表中")
		}

		// 网页界面退出：查看端只是断开，不收到结束的消息；没有 dtach，程序随之结束，再次启动后没有可接管的终端。
		id2, _ := wt.open(w1, "b")
		v2 := wt.connect(w1, id2, -1)
		wt.input(v2, "echo $$ >/tmp/e2e-term-shell2; echo T2-$((6*7))\r")
		wt.readUntil(v2, "第二个终端运行命令", `T2-42\r\n`)
		shell2 := strings.TrimSpace(e.wsh("b", "cat /tmp/e2e-term-shell2"))
		w1.stop()
		wt.readUntil(v2, "网页界面退出后", `<closed>$`)
		if strings.Contains(v2.out.String(), "<exit>") {
			t.Fatal("网页界面退出时不应发送结束的消息")
		}
		e.expect("没有 dtach 时网页界面退出后程序结束", `^gone\s*$`, wt.alive("b", shell2))
		w2 := wt.start()
		if wt.listed(w2, id2) {
			t.Fatal("没有 dtach 时不应接管终端")
		}
		w2.stop()
	})

	t.Run(".git只读", func(t *testing.T) {
		e.t = t
		// 槽位 b 此时挂载着 work（上一组），其下有 proj-b、proj-c 两个项目。
		work := filepath.Join(filepath.Dir(e.st.Dir()), "work")
		proj, wt := filepath.Join(work, "proj-b"), filepath.Join(work, "proj-c")
		must(t, os.MkdirAll(filepath.Join(proj, ".git", "hooks"), 0o755))
		must(t, os.WriteFile(filepath.Join(proj, ".git", "config"), []byte("[core]\n"), 0o644))
		must(t, os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: /elsewhere\n"), 0o644)) // 工作树：.git 是文件
		must(t, os.MkdirAll(filepath.Join(work, "deep", "x", ".git"), 0o755))                   // 更深的层级不处理
		canWrite := func(p string) string {
			return e.wsh("b", "touch "+p+" 2>/dev/null && echo rw || echo ro")
		}
		// 开启时写入 Claude Code 的托管设置，关掉后台会话的工作树隔离（工作树要写 .git）。
		bgIsolation := func() string {
			return e.wsh("b", "cat /etc/claude-code/managed-settings.d/worktree.json 2>/dev/null || echo absent")
		}
		const noIsolation = `^\{"worktree": \{"bgIsolation": "none"\}\}$`
		set := func(on bool) {
			t.Helper()
			_, _, err := e.eng.SetSlot(e.ctx, "b", engine.SlotEdit{GitReadOnly: &on})
			must(t, err)
		}
		recreate := func() {
			t.Helper()
			res, err := e.eng.SlotUp(e.ctx, "b", engine.UpOptions{Recreate: true})
			must(t, err)
			if res.ExitIP != ipLandB {
				t.Fatalf("B 的出口是 %s，期望 %s", res.ExitIP, ipLandB)
			}
		}
		e.expect("关闭时槽内可以写入钩子", `^rw$`, canWrite(proj+"/.git/hooks/pre-commit"))
		e.expect("关闭时没有关掉后台会话隔离的托管设置", `^absent$`, bgIsolation())
		must(t, os.Remove(filepath.Join(proj, ".git", "hooks", "pre-commit")))

		set(true)
		if got := e.state("b"); got != engine.StatePending {
			t.Errorf("开启后状态应为 pending，得到 %s", got)
		}
		if _, err := e.eng.SlotUp(e.ctx, "b", engine.UpOptions{}); err == nil || !strings.Contains(err.Error(), "--recreate") {
			t.Fatalf("开关改变后应要求重建 worker: %v", err)
		}
		recreate()
		e.expect("钩子目录只读", `^ro$`, canWrite(proj+"/.git/hooks/pre-commit"))
		e.expect(".git/config 只读", `^ro$`, e.wsh("b", "{ echo '[core] hooksPath = /tmp' >> "+proj+"/.git/config; } 2>/dev/null && echo rw || echo ro"))
		e.expect("工作树的 .git 文件只读", `^ro$`, e.wsh("b", "{ echo x >> "+wt+"/.git; } 2>/dev/null && echo rw || echo ro"))
		e.expect("项目中的其他文件可写", `^rw$`, canWrite(proj+"/main.go"))
		e.expect("更深层级的仓库不在其内", `^rw$`, canWrite(work+"/deep/x/.git/x"))
		e.expect("开启后写入关掉后台会话隔离的托管设置", noIsolation, bgIsolation())
		e.expect("开启后仍从自己的落地出站", seenB, e.w("b", "get", ipTarget, "80"))
		if b, _ := os.ReadFile(filepath.Join(proj, ".git", "config")); string(b) != "[core]\n" {
			t.Fatalf("宿主上的 .git/config 被改动: %q", b)
		}

		// worker 创建后新建的仓库：不要求重建（摘要不计入具体的 .git），要求重建时才重建，之后受保护。
		fresh := filepath.Join(work, "proj-d")
		must(t, os.MkdirAll(filepath.Join(fresh, ".git"), 0o755))
		id := func() string {
			c, err := e.dk.ContainerInspect(e.ctx, e.eng.WorkerContainer("b"))
			must(t, err)
			return c.ID
		}
		before := id()
		e.up("b", ipLandB)
		if got := e.state("b"); got != engine.StateReady || id() != before {
			t.Fatalf("新建仓库后 slot up 不应要求或自行重建：状态 %s", got)
		}
		e.expect("重建之前新仓库尚未受保护", `^rw$`, canWrite(fresh+"/.git/x"))
		recreate()
		if id() == before {
			t.Fatal("要求重建时，只读挂载的 .git 有变化应重建 worker")
		}
		e.expect("重建后新仓库也只读", `^ro$`, canWrite(fresh+"/.git/y"))
		before = id()
		recreate()
		if id() != before {
			t.Error("只读挂载的 .git 没有变化时，要求重建也不应重建")
		}

		// 已停止的 worker 所挂载的 .git 被删除：启动时直接重建，不在宿主上建出空目录。
		must(t, e.dk.ContainerStop(e.ctx, e.eng.WorkerContainer("b"), 0))
		must(t, os.RemoveAll(fresh))
		e.up("b", ipLandB)
		if _, err := os.Lstat(fresh); !os.IsNotExist(err) {
			t.Fatalf("已删除的项目不应被重新建出: %v", err)
		}
		e.expect("重建后其余仓库仍只读", `^ro$`, canWrite(proj+"/.git/x"))

		set(false)
		recreate()
		e.expect("关闭并重建后可以写入", `^rw$`, canWrite(proj+"/.git/hooks/pre-commit"))
		e.expect("关闭并重建后托管设置已删除", `^absent$`, bgIsolation())
		must(t, os.RemoveAll(filepath.Join(proj, ".git")))
		must(t, os.Remove(filepath.Join(wt, ".git")))
		must(t, os.RemoveAll(filepath.Join(work, "deep")))
		if got := e.state("b"); got != engine.StateReady {
			t.Errorf("关闭并重建后应为 ready，得到 %s", got)
		}
	})

	t.Run("删除槽位保留HOME与身份", func(t *testing.T) {
		e.t = t
		must(t, e.eng.SlotRemove(e.ctx, "b", false))
		if _, err := e.dk.ContainerInspect(e.ctx, e.eng.WorkerContainer("b")); !dockerapi.IsNotFound(err) {
			t.Errorf("worker 容器应已删除: %v", err)
		}
		cfg, err := e.eng.Render(e.ctx, "main", true)
		must(t, err)
		if strings.Contains(string(cfg), "land-lb") {
			t.Error("删除槽位后，网关配置里不应再有它的落地")
		}
		e.expect("网关里槽 B 的策略路由已删除", `^0$`, e.gw("ip rule | grep -c cs1; true"))
		if _, ok, _ := e.st.Identity("b"); !ok {
			t.Error("不带 purge 删除时身份应保留")
		}
		e.expect("A 不受影响", seenA, e.w("a", "get", ipTarget, "80"))
	})

	t.Run("订阅节点测延迟", func(t *testing.T) {
		socks5 := func(server string) map[string]any {
			return map[string]any{"type": "socks5", "server": server, "port": 1080}
		}
		must(t, e.st.SaveSub(model.Subscription{ID: "s", URL: "https://sub.invalid/x", Proxies: []model.SubProxy{
			{Name: "剩余流量：1 GB", Proxy: socks5(ipTransitEgress)},
			{Name: "不通的节点", Proxy: socks5("203.0.113.99")},
			{Name: "能用的节点", Proxy: socks5(ipTransitEgress)},
		}}, true))
		delays, err := e.eng.SubTest(e.ctx, "s", engine.DelayOptions{
			URL: "http://" + ipTarget + "/", Timeout: 4 * time.Second, Network: netEgress, ExitURL: "http://" + ipTarget + "/json",
		})
		must(t, err)
		byName := map[string]engine.NodeDelay{}
		for _, d := range delays {
			byName[d.Name] = d
		}
		if d := byName["能用的节点"]; !d.Usable() {
			t.Errorf("经假中转能到目标，应测通: %+v", d)
		}
		// 测通的节点顺带取出口：目标看到的是假中转在远端网络的地址，不是节点的服务器地址。提示项与不通的节点不取。
		if d := byName["能用的节点"]; d.LastExit == nil || d.LastExit.IP != ipTransitRemote || d.LastExit.Country != "DE" {
			t.Errorf("测通的节点应取得出口: %+v", d.LastExit)
		}
		if byName["剩余流量：1 GB"].LastExit != nil || byName["不通的节点"].LastExit != nil {
			t.Errorf("提示项与不通的节点不应取出口: %+v", delays)
		}
		if d := byName["不通的节点"]; d.DelayMS != model.DelayFailed || delays[len(delays)-1].Name != "不通的节点" {
			t.Errorf("连不上的节点应记为不通并排在最后: %+v", delays)
		}
		if best, ok := engine.Fastest(delays); !ok || best.Name != "能用的节点" {
			t.Errorf("自动挑选应跳过提示项，选中能用的节点: %+v %v", best, ok)
		}
		if s, err := e.st.Sub("s"); err != nil || s.TestedAt.IsZero() || s.Proxies[2].DelayMS <= 0 || s.Proxies[1].DelayMS != model.DelayFailed || s.Proxies[2].LastExit == nil {
			t.Errorf("测速结果与出口应记在订阅上: %+v %v", s.Proxies, err)
		}
		if d := byName["不通的节点"]; d.Fails != 1 || d.DelayError == "" || d.TestedAt.IsZero() {
			t.Errorf("不可用的节点应记下测试时间、连续不可用的次数与原因: %+v", d)
		}
		// 只测指定的节点：只更新这些节点，订阅的测试时间不变。
		before, _ := e.st.Sub("s")
		_, err = e.eng.SubTest(e.ctx, "s", engine.DelayOptions{
			URL: "http://" + ipTarget + "/", Timeout: 4 * time.Second, Network: netEgress, Names: []string{"不通的节点"},
		})
		must(t, err)
		if s, _ := e.st.Sub("s"); !s.TestedAt.Equal(before.TestedAt) || !s.Proxies[2].TestedAt.Equal(before.Proxies[2].TestedAt) || s.Proxies[1].Fails != 2 {
			t.Errorf("只测指定的节点时应只更新这些节点: %+v", s.Proxies)
		}
		// 定期测试的做法：最近取得过出口的节点不再取（这次的探测地址答的是另一个地址，取了就会变）。
		_, err = e.eng.SubTest(e.ctx, "s", engine.DelayOptions{
			URL: "http://" + ipTarget + "/", Timeout: 4 * time.Second, Network: netEgress, ExitURL: "http://" + ipTarget + "/json6", KeepExitFor: time.Hour,
		})
		must(t, err)
		if s, _ := e.st.Sub("s"); s.Proxies[2].LastExit == nil || s.Proxies[2].LastExit.IP != ipTransitRemote {
			t.Errorf("一小时内取得过出口的节点不应再取: %+v", s.Proxies[2].LastExit)
		}
		// 接上落地测整条链路：落地连得上的测通，连不上的全部不通。
		chain, err := e.eng.SubTest(e.ctx, "s", engine.DelayOptions{
			URL: "http://" + ipTarget + "/", Timeout: 4 * time.Second, Network: netEgress, Landing: "la",
		})
		must(t, err)
		if best, ok := engine.Fastest(chain); !ok || best.Name != "能用的节点" {
			t.Errorf("经假中转再到落地 la 应测通: %+v", chain)
		}
		chain, err = e.eng.SubTest(e.ctx, "s", engine.DelayOptions{
			URL: "http://" + ipTarget + "/", Timeout: 4 * time.Second, Network: netEgress, Landing: "ldead",
		})
		must(t, err)
		if best, ok := engine.Fastest(chain); ok {
			t.Errorf("落地连不上时整条链路都不通，却选出了 %+v", best)
		}
		if s, err := e.st.Sub("s"); err != nil || s.Proxies[2].DelayMS <= 0 {
			t.Errorf("链路测速的结果不应覆盖节点自身的延迟记录: %+v %v", s.Proxies, err)
		}

		// 测速度：同一个容器里先测延迟，只对可用的、不是提示项的测；结果随订阅保存。
		base := engine.DelayOptions{URL: "http://" + ipTarget + "/", Timeout: 4 * time.Second, Network: netEgress}
		speedURL := "http://" + ipTarget + "/__down?bytes=4000000"
		got, err := e.eng.SubSpeedTest(e.ctx, "s", engine.SpeedOptions{DelayOptions: base, SpeedURL: speedURL})
		must(t, err)
		byName = map[string]engine.NodeDelay{}
		for _, d := range got {
			byName[d.Name] = d
		}
		if d := byName["能用的节点"]; d.Speed == nil || d.Speed.BPS <= 0 || d.Speed.URL != speedURL || !d.Recommended || got[0].Name != "能用的节点" {
			t.Errorf("可用的节点应测得速度、标为推荐并排在最前: %+v", got)
		}
		if byName["剩余流量：1 GB"].Speed != nil || byName["不通的节点"].Speed != nil {
			t.Errorf("提示项与不可用的节点不应测速度: %+v", got)
		}
		s, err := e.st.Sub("s")
		must(t, err)
		if p := s.Proxies[2]; p.Speed == nil || p.Speed.BPS <= 0 || p.Speed.At.IsZero() {
			t.Errorf("速度应随订阅保存: %+v", p)
		}
		self := s.Proxies[2].Speed.BPS

		// 经落地、只测指定的节点；测速地址拒绝访问时记下原因，线路仍算可用。结果按落地保存，不覆盖节点自身的结果。
		base.Landing = "la"
		named := base
		named.Names = []string{"能用的节点"}
		got, err = e.eng.SubSpeedTest(e.ctx, "s", engine.SpeedOptions{DelayOptions: named, SpeedURL: "http://" + ipTarget + "/forbidden"})
		must(t, err)
		for _, d := range got {
			if d.Name == "能用的节点" && (d.DelayMS <= 0 || d.Speed == nil || d.Speed.BPS != 0 || !strings.Contains(d.Speed.Error, "HTTP 403")) {
				t.Errorf("测速地址返回 403 时应记为测速地址无法访问: %+v", d)
			}
		}
		s, err = e.st.Sub("s")
		must(t, err)
		la, err := e.st.Node("la")
		must(t, err)
		if engine.ViaTestedAt(s, la).IsZero() || s.Proxies[2].Speed == nil || s.Proxies[2].Speed.BPS != self {
			t.Errorf("经落地的结果应另行保存，不覆盖节点自身的速度: %+v %+v", s.Via, s.Proxies[2])
		}

		// 已添加的中转经落地测试：按网关 main 的出口网络与连通性地址，域名形式的中转按已解析的地址连接；结果保存在中转节点上。
		// 此时只剩中转 transit（transit2 已在“候选中转”一组中删除）。
		lines, err := e.eng.TransitTest(e.ctx, engine.TransitTestOptions{Landing: "la", Gateway: "main", Speed: true, SpeedURL: speedURL})
		must(t, err)
		if len(lines) != 1 || lines[0].Name != "transit" {
			t.Fatalf("应列出中转 transit: %+v", lines)
		}
		if d := lines[0]; d.DelayMS <= 0 || d.Speed == nil || d.Speed.BPS <= 0 || !d.Recommended {
			t.Errorf("中转经落地应可用、测得速度并标为推荐: %+v", d)
		}
		if n, err := e.st.Node("transit"); err != nil || n.Via["la"].DelayMS <= 0 || n.Via["la"].Speed == nil {
			t.Errorf("结果应保存在中转节点上: %+v %v", n.Via, err)
		}
		if saved, err := e.eng.TransitLines("la"); err != nil || len(saved) != 1 || saved[0].DelayMS != lines[0].DelayMS {
			t.Errorf("读取已保存的结果应与测试结果相同: %+v %v", saved, err)
		}
		if other, err := e.eng.TransitLines("lb"); err != nil || other[0].DelayMS != 0 {
			t.Errorf("未经测试的落地应显示为未测试: %+v %v", other, err)
		}
		// 测速用的一次性容器不能留下：里面有节点凭据。
		left, err := e.dk.ContainerList(e.ctx, map[string]string{"cc-cluster.cluster": cluster, "cc-cluster.role": "helper"})
		must(t, err)
		if len(left) != 0 {
			t.Errorf("测速后不应留下助手容器: %+v", left)
		}
	})

	t.Run("出口预评估", func(t *testing.T) {
		e.t = t
		// 模拟的探测服务给出时区；第三方评估接口在内部网络中不可达，只记下原因，不影响出口信息。
		opt := engine.ExitOptions{Network: netEgress, EchoURLs: []string{"http://" + ipTarget + "/json"}, DelayURL: "http://" + ipTarget + "/"}
		ev, err := e.eng.EvaluateSubExit(e.ctx, "s", "能用的节点", opt)
		must(t, err)
		if net.ParseIP(ev.Probe.IP).To4() == nil || ev.Probe.TZ != "Europe/Berlin" || ev.Probe.Country != "DE" || ev.Probe.Via != "" {
			t.Errorf("应在一次性容器里经该节点探测到出口与时区: %+v", ev.Probe)
		}
		if ev.Report != nil || ev.ReportError == "" {
			t.Errorf("第三方评估不可达时应只记下原因: %+v", ev)
		}
		s, err := e.st.Sub("s")
		must(t, err)
		if p := s.Proxies[2]; p.Exit == nil || p.Exit.IP != ev.Probe.IP || s.Proxies[0].Exit != nil {
			t.Errorf("探测结果应随订阅保存在该条目上: %+v", s.Proxies)
		}
		if _, err := e.eng.EvaluateSubExit(e.ctx, "s", "不通的节点", opt); err == nil || !strings.Contains(err.Error(), "不可用") {
			t.Errorf("节点不可用时应直接报告: %v", err)
		}
		// 添加为落地时沿用探测到的时区。
		must(t, e.eng.NodeFromSub(e.ctx, model.Node{ID: "lpre", Role: model.RoleLanding}, "s", "能用的节点"))
		n, err := e.st.Node("lpre")
		must(t, err)
		if n.TZ != "Europe/Berlin" || !n.TZAuto {
			t.Errorf("添加为落地时应沿用预评估的时区: %+v", n)
		}
		must(t, e.eng.RemoveNode("lpre"))
		left, err := e.dk.ContainerList(e.ctx, map[string]string{"cc-cluster.cluster": cluster, "cc-cluster.role": "helper"})
		must(t, err)
		if len(left) != 0 {
			t.Errorf("评估后不应留下助手容器: %+v", left)
		}
	})

	t.Run("订阅节点作出口", func(t *testing.T) {
		e.t = t
		// 不用落地：订阅里的节点直接当出口。测试里的“节点”是假中转，目标看到的来源是它在远端网络的地址。
		// 不经中转时的网关由管理器按默认值创建；这里先建好同名的，让它用测试的网络与探测地址。
		must(t, e.eng.AddGateway(model.Gateway{
			ID: engine.DirectGatewayID, EgressNetwork: netEgress, Pool: "10.213.249.0/24",
			DNS: []string{"tcp://" + ipTarget + ":53"}, EchoURLs: echoURLs,
			ConnectURLs: []string{"http://" + ipTarget + "/"},
		}))
		sub, err := e.st.Sub("s")
		must(t, err)
		sub.Proxies = append(sub.Proxies, model.SubProxy{Name: "第二个节点", Proxy: map[string]any{"type": "socks5", "server": ipTransit2Egress, "port": 1080}})
		must(t, e.st.SaveSub(sub, false))
		const seenDirect = `^OK SEEN 198\.51\.100\.2$`
		const seenSecond = `^OK SEEN 198\.51\.100\.9$`
		for _, id := range []string{"d1", "d2"} {
			gw, exit, undo, err := e.eng.PrepareExit(id, "", &engine.SubRef{Sub: "s", Name: "能用的节点"}, "")
			must(t, err)
			if gw != engine.DirectGatewayID || exit != engine.ExitNodeID(id) {
				t.Fatalf("不经中转的网关与专用出口节点: %s %s", gw, exit)
			}
			_, warnings, err := e.eng.AddSlot(e.ctx, model.Slot{
				ID: id, Gateway: gw, Landing: exit, Shell: "/bin/sh", UID: os.Getuid(), GID: os.Getgid(),
				Mounts: []model.Mount{{Source: e.bin, Target: "/opt/e2e", ReadOnly: true}},
			}, engine.SlotOptions{})
			if err != nil {
				undo()
				t.Fatal(err)
			}
			if id == "d2" && !strings.Contains(strings.Join(warnings, "\n"), "已是槽位 d1 的出口") {
				t.Errorf("两个槽位选同一个订阅节点时应提醒出口地址相同: %v", warnings)
			}
			e.up(id, ipTransitRemote)
		}
		// 不带中转的网关接了两个槽，各自从自己固定的节点出去。
		e.expect("d1 从它的节点出去", seenDirect, e.w("d1", "get", ipTarget, "80"))
		e.expect("d2 从它的节点出去", seenDirect, e.w("d2", "get", ipTarget, "80"))
		e.expect("A 不受影响", seenA, e.w("a", "get", ipTarget, "80"))
		if n, err := e.st.Node("d1-exit"); err != nil || !n.Direct || n.Role != model.RoleLanding || n.Source == nil {
			t.Errorf("专用出口节点应带标记并记下来源: %+v %v", n, err)
		}
		if _, _, _, err := e.eng.PrepareExit("d3", "", &engine.SubRef{Sub: "s", Name: "没有这个节点"}, ""); err == nil {
			t.Error("订阅里没有的节点不能作为出口")
		}
		// 订阅的内容变了（这里只给节点加上凭据，出口不变）：使用它的两个槽位先撤线，更新后重新核对，出口未变而恢复。
		content := fmt.Sprintf(`proxies:
  - {name: "剩余流量：1 GB", type: socks5, server: %[1]s, port: 1080}
  - {name: "不通的节点", type: socks5, server: 203.0.113.99, port: 1080}
  - {name: "能用的节点", type: socks5, server: %[1]s, port: 1080, username: u, password: p}
  - {name: "第二个节点", type: socks5, server: %[2]s, port: 1080}
`, ipTransitEgress, ipTransit2Egress)
		res, err := e.eng.SubSet(e.ctx, "s", engine.SubInput{Content: content})
		must(t, err)
		if len(res.Updated) != 2 || len(res.Rechecked) != 2 || len(res.Failed) != 0 {
			t.Errorf("订阅更新后的处理结果: %+v", res)
		}
		for _, id := range []string{"d1", "d2"} {
			if got := e.state(id); got != engine.StateReady {
				t.Errorf("订阅更新后 %s 应为 ready，得到 %s", id, got)
			}
			e.expect(id+" 仍从它的节点出去", seenDirect, e.w(id, "get", ipTarget, "80"))
		}

		// 节点与 cc-cluster 在同一台机器上，服务器写作 127.0.0.1：网关与测试容器改经宿主在出口网络上的地址连接。
		// 这里由测试进程在该地址上监听，转给假中转，模拟宿主上监听所有地址的代理。
		relay, err := net.Listen("tcp4", net.JoinHostPort(hostEgress, "0"))
		must(t, err)
		defer relay.Close()
		go func() {
			for {
				c, err := relay.Accept()
				if err != nil {
					return
				}
				go func() {
					defer c.Close()
					u, err := net.DialTimeout("tcp4", net.JoinHostPort(ipTransitEgress, "1080"), 5*time.Second)
					if err != nil {
						return
					}
					defer u.Close()
					go func() { _, _ = io.Copy(u, c); _ = u.(*net.TCPConn).CloseWrite() }()
					_, _ = io.Copy(c, u)
				}()
			}
		}()
		local := strings.Replace(content, fmt.Sprintf("server: %s, port: 1080, username", ipTransitEgress),
			fmt.Sprintf("server: 127.0.0.1, port: %d, username", relay.Addr().(*net.TCPAddr).Port), 1)
		res, err = e.eng.SubSet(e.ctx, "s", engine.SubInput{Content: local})
		must(t, err)
		if len(res.Updated) != 2 || len(res.Rechecked) != 2 || len(res.Failed) != 0 {
			t.Errorf("节点改为本机地址后的处理结果: %+v", res)
		}
		for _, id := range []string{"d1", "d2"} {
			e.expect(id+" 经宿主地址连接本机节点", seenDirect, e.w(id, "get", ipTarget, "80"))
		}
		delays, err := e.eng.SubTest(e.ctx, "s", engine.DelayOptions{URL: "http://" + ipTarget + "/", Timeout: 4 * time.Second, Network: netEgress})
		must(t, err)
		for _, d := range delays {
			if d.Name == "能用的节点" && !d.Usable() {
				t.Errorf("测试容器也应经宿主地址连接本机节点: %+v", d)
			}
		}
		// 出口为 IPv6：模拟的探测服务固定答 2001:db8::7，照常采用。
		ev, err := e.eng.EvaluateSubExit(e.ctx, "s", "能用的节点", engine.ExitOptions{
			Network: netEgress, EchoURLs: []string{"http://" + ipTarget + "/json6"}, DelayURL: "http://" + ipTarget + "/",
		})
		must(t, err)
		if ev.Probe.IP != "2001:db8::7" || ev.Probe.Country != "DE" {
			t.Errorf("IPv6 出口应照常探测: %+v", ev.Probe)
		}

		set := func(ed engine.SlotEdit) {
			t.Helper()
			_, warnings, err := e.eng.SetSlot(e.ctx, "d1", ed)
			must(t, err)
			if w := strings.Join(warnings, "\n"); !strings.Contains(w, "出口已更换") || !strings.Contains(w, "已撤线") {
				t.Errorf("更换出口应提醒出口改变与已撤线: %s", w)
			}
			e.expect("更换出口后 d1 只剩 lo", `^lo$`, e.wsh("d1", "ls /sys/class/net | tr '\\n' ' ' | sed 's/ $//'"))
			e.expect("d2 不受影响", seenDirect, e.w("d2", "get", ipTarget, "80"))
		}
		// 换成订阅中的另一个节点：替换专用出口节点的片段，复测后从新节点出去。
		set(engine.SlotEdit{ExitSub: &engine.SubRef{Sub: "s", Name: "第二个节点"}})
		if n, err := e.st.Node("d1-exit"); err != nil || n.Source == nil || n.Source.Name != "第二个节点" {
			t.Errorf("专用出口节点应换成新的订阅节点: %+v %v", n, err)
		}
		e.up("d1", ipTransit2Remote)
		e.expect("d1 改由第二个节点出去", seenSecond, e.w("d1", "get", ipTarget, "80"))
		// 改为经中转使用落地：删除专用出口节点。
		lb, gwMain := "lb", "main"
		set(engine.SlotEdit{Landing: &lb, Gateway: &gwMain})
		if _, err := e.st.Node("d1-exit"); err == nil {
			t.Error("改用落地后，专用出口节点应已删除")
		}
		e.up("d1", ipLandB)
		e.expect("d1 改由落地出去", seenB, e.w("d1", "get", ipTarget, "80"))
		// 再改回订阅节点且不经中转：重新登记专用出口节点，沿用不带中转的网关。
		direct := ""
		_, _, err = e.eng.SetSlot(e.ctx, "d1", engine.SlotEdit{ExitSub: &engine.SubRef{Sub: "s", Name: "能用的节点"}, Gateway: &direct})
		must(t, err)
		if sl, _ := e.st.Slot("d1"); sl.Gateway != engine.DirectGatewayID || sl.Landing != "d1-exit" {
			t.Errorf("应回到不带中转的网关与专用出口节点: %+v", sl)
		}
		e.up("d1", ipTransitRemote)
		e.expect("d1 回到原来的节点", seenDirect, e.w("d1", "get", ipTarget, "80"))
		e.expect("A 仍不受影响", seenA, e.w("a", "get", ipTarget, "80"))

		// 删除槽位时，它专用的出口节点一起删掉。
		for _, id := range []string{"d1", "d2"} {
			must(t, e.eng.SlotRemove(e.ctx, id, true))
			if _, err := e.st.Node(id + "-exit"); err == nil {
				t.Errorf("槽位 %s 删除后，它的出口节点应一起删掉", id)
			}
		}
		must(t, e.eng.GatewayDown(e.ctx, engine.DirectGatewayID, false))
		must(t, e.eng.RemoveGateway(e.ctx, engine.DirectGatewayID))
	})

	t.Run("宿主tmux桥接", func(t *testing.T) {
		tmuxBin, err := exec.LookPath("tmux")
		if err != nil {
			t.Skip("宿主的 PATH 里没有 tmux")
		}
		wimg := os.Getenv("CC_E2E_WORKER_IMAGE")
		if wimg == "" {
			wimg = model.DefaultWorkerImage
		}
		if has, err := e.dk.ImageExists(e.ctx, wimg); err != nil || !has {
			t.Skipf("本地没有 worker 镜像 %s；先执行 make image-worker", wimg)
		}
		base := filepath.Dir(e.bin)
		home, proj := filepath.Join(base, "tmux-home"), filepath.Join(base, "bridge-proj")
		must(t, os.RemoveAll(proj))
		must(t, os.MkdirAll(home, 0o700))
		must(t, os.MkdirAll(proj, 0o755))
		// 宿主的 tmux 不读用户自己的配置，HOME 也指到测试目录里。
		e.eng.Tmux = engine.TmuxHost{Bin: tmuxBin, Conf: "/dev/null", Env: []string{"HOME=" + home, "SHELL=/bin/bash"}}
		t.Cleanup(func() {
			_ = e.eng.TmuxKill(e.ctx, "t")
			_ = e.eng.SlotRemove(e.ctx, "t", true)
		})

		_, _, err = e.eng.AddSlot(e.ctx, model.Slot{
			ID: "t", Gateway: "main", Landing: "la", Shell: "/bin/sh", UID: os.Getuid(), GID: os.Getgid(),
			Image: wimg, TmuxBridge: true, TmuxShell: "bash",
			Mounts: []model.Mount{{Source: proj, Target: proj}},
		}, engine.SlotOptions{})
		must(t, err)
		res, err := e.eng.SlotUp(e.ctx, "t", engine.UpOptions{})
		must(t, err)
		worker := e.eng.WorkerContainer("t")
		if !res.Bridge {
			if out := e.exec(worker, "/bin/sh", "-c", "command -v tmux-mcp-rs tmux || echo missing"); strings.Contains(out, "missing") {
				t.Skipf("worker 镜像 %s 里没有 tmux 或 tmux-mcp-rs；先执行 make image-worker 重建", wimg)
			}
			t.Fatal("桥接没有接通")
		}
		if res.ExitIP != ipLandA {
			t.Errorf("开启桥接不应影响槽位的出口：%s", res.ExitIP)
		}
		t.Logf("宿主 %s；worker 里 %s", e.hostTmuxVersion(tmuxBin), e.exec(worker, "tmux", "-V"))

		// 槽内的 socket 路径与宿主相同。
		sock := e.eng.TmuxSocket("t")
		list := fmt.Sprintf("tmux -S %s list-sessions -F '#{session_name}'", sock)
		e.expect("槽内看到宿主的 session", `^main$`, e.exec(worker, "/bin/sh", "-c", list))
		// 两个配置文件属于容器内的 root，槽内的用户改不了工具范围。
		e.expect("配置文件的属主与权限", `^root 644$`, e.exec(worker, "stat", "-c", "%U %a", "/etc/tmux-mcp/config.toml"))
		e.expect("槽内不能改写工具范围", `denied`, e.exec(worker, "/bin/sh", "-c", "echo x >> /etc/tmux-mcp/config.toml 2>&1 || echo denied"))

		// 用一个写死调用内容的 MCP 客户端走一轮（不经过任何模型）：列出工具、列出 session、
		// 试一个不在允许范围内的 socket、在宿主的 pane 里执行 hostname 并取回结果。
		client, err := os.ReadFile("mcpclient.js")
		must(t, err)
		must(t, os.WriteFile(filepath.Join(proj, "mcpclient.js"), client, 0o644))
		paneOut, err := exec.Command(tmuxBin, "-S", sock, "list-panes", "-a", "-F", "#{pane_id}").Output()
		must(t, err)
		pane := strings.TrimSpace(strings.Split(string(paneOut), "\n")[0])
		// runMCP 运行一次 MCP 客户端；失败（等不到应答等）时记下原因与工具的标准错误，重启再试一次。
		// CI 中出现过一次重建 worker 后 20 秒等不到 tools/list 的应答，本机复现不了；保留记录，不让整轮失败。
		runMCP := func(args ...string) string {
			t.Helper()
			cmd := append([]string{"node", filepath.Join(proj, "mcpclient.js"), sock, pane}, args...)
			raw := e.exec(worker, cmd...)
			var out struct{ Fatal, Stderr string }
			if json.Unmarshal([]byte(raw), &out) == nil && out.Fatal != "" {
				t.Logf("MCP 客户端失败，重试一次：%s；tmux-mcp-rs 的标准错误：%s", out.Fatal, truncateForLog(out.Stderr))
				raw = e.exec(worker, cmd...)
			}
			return raw
		}
		raw := runMCP()
		type toolResult struct {
			IsError bool   `json:"isError"`
			Text    string `json:"text"`
		}
		var got struct {
			Fatal       string     `json:"fatal"`
			Tools       []string   `json:"tools"`
			Sessions    toolResult `json:"sessions"`
			OtherSocket toolResult `json:"otherSocket"`
			Exec        toolResult `json:"exec"`
			Result      toolResult `json:"result"`
			Screen      toolResult `json:"screen"`
		}
		if err := json.Unmarshal([]byte(raw), &got); err != nil || got.Fatal != "" {
			t.Fatalf("MCP 客户端没有跑完：%v %s", err, truncateForLog(raw))
		}
		tools := " " + strings.Join(got.Tools, " ") + " "
		for _, want := range []string{"execute-command", "send-keys", "capture-pane"} {
			if !strings.Contains(tools, " "+want+" ") {
				t.Errorf("tmux-mcp 的工具列表里缺少 %s", want)
			}
		}
		for _, banned := range []string{"kill-session", "kill-window", "kill-pane", "detach-client"} {
			if strings.Contains(tools, " "+banned+" ") {
				t.Errorf("默认的工具范围不应包含 %s", banned)
			}
		}
		if got.Sessions.IsError || !strings.Contains(got.Sessions.Text, "main") {
			t.Errorf("经 tmux-mcp 调用 list-sessions 没有看到 main：%+v", got.Sessions)
		}
		if !got.OtherSocket.IsError {
			t.Errorf("不在允许范围内的 socket 应被拒绝：%+v", got.OtherSocket)
		}

		// 新开启的桥接默认执行前确认：托管设置属于容器内的 root；槽内实际提供的工具中，
		// 查看类以外的都要被询问规则覆盖（tmux-mcp 增加了工具而询问规则没有跟上时，这里会发现）。
		managedPath := "/etc/claude-code/managed-settings.d/tmux-bridge.json"
		e.expect("托管设置的属主与权限", `^root 644$`, e.exec(worker, "stat", "-c", "%U %a", managedPath))
		e.expect("槽内不能改写托管设置", `denied`, e.exec(worker, "/bin/sh", "-c", "echo x >> "+managedPath+" 2>&1 || echo denied"))
		managed := e.bridgeManaged(worker, managedPath)
		readTool := regexp.MustCompile(`^(socket-for-path|list-.*|find-.*|get-.*|capture-pane|show-buffer|search-buffer|subsearch-buffer)$`)
		for _, tool := range got.Tools {
			asked := slices.ContainsFunc(managed.Permissions.Ask, func(rule string) bool {
				ok, _ := path.Match(rule, "mcp__tmux__"+tool)
				return ok
			})
			if asked == readTool.MatchString(tool) {
				t.Errorf("工具 %s：查看类不应询问，其余的应询问（询问=%v）", tool, asked)
			}
		}
		if !slices.Contains(managed.Permissions.Deny, "Bash(tmux *)") {
			t.Errorf("执行前确认应禁止 Claude 用 Bash 调用 tmux：%+v", managed.Permissions)
		}
		// 记录钩子以槽内的用户执行，写进挂载的 socket 目录，宿主读得到。
		hook := managed.Hooks["PostToolUse"][0].Hooks[0].Command
		sample := `{"session_id":"e2e","hook_event_name":"PostToolUse","tool_name":"mcp__tmux__execute-command","tool_input":{"paneId":"` + pane + `","command":"hostname"}}`
		e.exec(worker, "/bin/sh", "-c", `printf '%s' "$1" | /bin/sh -c "$2"`, "_", sample, hook)
		calls, err := e.eng.TmuxCalls("t", 0)
		must(t, err)
		if len(calls) != 1 || calls[0].Tool != "execute-command" || calls[0].Input != "hostname" || calls[0].Pane != pane {
			t.Errorf("桥接记录应有钩子写下的一条：%+v", calls)
		}
		// 命令的结束与退出码能取回来：tmux-mcp 让宿主的 pane 用同一个 socket 路径回报命令结束，
		// 槽内外路径不同时这一步会失败（pane 里出现 error connecting）。
		if got.Exec.IsError || got.Result.IsError ||
			!strings.Contains(got.Result.Text, `"status":"completed"`) || !strings.Contains(got.Result.Text, `"exitCode":0`) {
			t.Errorf("execute-command 应执行完并取回退出码：%+v / %+v", got.Exec, got.Result)
		}
		// 命令是在宿主上执行的：pane 里出现的是宿主的主机名，不是 worker 的。
		hostName, _ := os.Hostname()
		if got.Screen.IsError || !strings.Contains(got.Screen.Text, hostName) ||
			strings.Contains(got.Screen.Text, "error connecting") || hostName == e.exec(worker, "hostname") {
			t.Errorf("hostname 应在宿主上执行（宿主是 %q），pane 里是：%s", hostName, truncateForLog(got.Screen.Text))
		}

		// 改为只读并重建 worker：tmux-mcp 只提供查看类工具，托管设置只禁止、不询问。
		_, err = e.eng.SetTmuxBridge("t", engine.TmuxSettings{On: true, Mode: model.TmuxRead})
		must(t, err)
		_, err = e.eng.SlotUp(e.ctx, "t", engine.UpOptions{Recreate: true})
		must(t, err)
		raw = runMCP("list")
		var listed struct {
			Fatal string   `json:"fatal"`
			Tools []string `json:"tools"`
		}
		if err := json.Unmarshal([]byte(raw), &listed); err != nil || listed.Fatal != "" || len(listed.Tools) == 0 {
			t.Fatalf("MCP 客户端没有列出工具：%v %s", err, truncateForLog(raw))
		}
		for _, tool := range listed.Tools {
			if !readTool.MatchString(tool) {
				t.Errorf("只读权限下不应提供 %s", tool)
			}
		}
		managed = e.bridgeManaged(worker, managedPath)
		if len(managed.Permissions.Ask) != 0 || !slices.Contains(managed.Permissions.Deny, "Bash(tmux *)") {
			t.Errorf("只读权限的托管设置不对：%+v", managed.Permissions)
		}

		// 宿主的 server 重建后，worker 不用重建就能看到新的 socket。
		before, err := e.dk.ContainerInspect(e.ctx, worker)
		must(t, err)
		must(t, e.eng.TmuxKill(e.ctx, "t"))
		e.expect("server 结束后槽内连不上", `gone`, e.exec(worker, "/bin/sh", "-c", list+" 2>/dev/null || echo gone"))
		started, err := e.eng.TmuxEnsure(e.ctx, "t", proj)
		must(t, err)
		if !started {
			t.Error("server 结束后应重新启动")
		}
		e.expect("重建后槽内重新连上", `^main$`, e.exec(worker, "/bin/sh", "-c", list))
		after, err := e.dk.ContainerInspect(e.ctx, worker)
		must(t, err)
		if before.ID != after.ID {
			t.Error("worker 不应被重建")
		}

		// 端口转发：这个槽位用的是 worker 镜像，里面有 bash 和 node。
		e.checkForward(t, "t")

		// 停止槽位不结束宿主上的 tmux；它还在时不允许连 HOME 一起删除槽位。
		must(t, e.eng.SlotStop(e.ctx, "t"))
		if !e.eng.TmuxAlive(e.ctx, "t") {
			t.Error("停止槽位不应结束宿主的 tmux")
		}
		if err := e.eng.SlotRemove(e.ctx, "t", true); err == nil || !strings.Contains(err.Error(), "tmux") {
			t.Errorf("宿主 tmux 还在运行时应拒绝彻底删除槽位：%v", err)
		}
		must(t, e.eng.TmuxKill(e.ctx, "t"))
		must(t, e.eng.SlotRemove(e.ctx, "t", true))
	})

	t.Run("网页终端由dtach持有", func(t *testing.T) {
		e.t = t
		wimg := os.Getenv("CC_E2E_WORKER_IMAGE")
		if wimg == "" {
			wimg = model.DefaultWorkerImage
		}
		if has, err := e.dk.ImageExists(e.ctx, wimg); err != nil || !has {
			t.Skipf("本地没有 worker 镜像 %s；先执行 make image-worker", wimg)
		}
		proj := filepath.Join(filepath.Dir(e.bin), "term-proj")
		must(t, os.RemoveAll(proj))
		must(t, os.MkdirAll(proj, 0o755))
		t.Cleanup(func() { _ = e.eng.SlotRemove(e.ctx, "dt", true) })
		_, _, err := e.eng.AddSlot(e.ctx, model.Slot{
			ID: "dt", Gateway: "main", Landing: "la", Shell: "/bin/bash", UID: os.Getuid(), GID: os.Getgid(),
			Image: wimg, Mounts: []model.Mount{{Source: proj, Target: proj}},
		}, engine.SlotOptions{})
		must(t, err)
		_, err = e.eng.SlotUp(e.ctx, "dt", engine.UpOptions{})
		must(t, err)
		if out := e.wsh("dt", "command -v dtach || echo missing"); strings.Contains(out, "missing") {
			t.Skipf("worker 镜像 %s 里没有 dtach；先执行 make image-worker 重建", wimg)
		}

		ctx, cancel := context.WithTimeout(e.ctx, 2*time.Minute)
		defer cancel()
		wt := &webTest{e: e, ctx: ctx}
		w1 := wt.start()
		id, dir := wt.open(w1, "dt")
		wt.upload(w1, "dt")
		v1 := wt.connect(w1, id, -1)
		wt.input(v1, "echo $$ >/tmp/e2e-dt-shell; sleep 1234 & echo $! >/tmp/e2e-dt-sleep; echo T1-$((6*7)) $TERM; stty size\r")
		wt.readUntil(v1, "运行命令", `T1-42 xterm-256color\r\n30 100\r\n`)
		shellPID := strings.TrimSpace(e.wsh("dt", "cat /tmp/e2e-dt-shell"))
		sleepPID := strings.TrimSpace(e.wsh("dt", "cat /tmp/e2e-dt-sleep"))
		e.expect("终端中的进程在运行", `^alive alive\s*$`, wt.alive("dt", shellPID, sleepPID))
		// 程序由 dtach 持有：dtach -c 的进程有两个（主进程与客户端），重新连接的客户端是 dtach -a。
		rec := "/tmp/.cc-term/" + id
		dtach := func(mode string) string {
			return e.wsh("dt", "ps -eo args | grep -c '^dtach "+mode+" "+rec+"/sock' || true")
		}
		e.expect("dtach 的主进程与客户端", `^2\s*$`, dtach("-c"))
		e.expect("记录目录的权限", `^700\s*$`, e.wsh("dt", "stat -c %a "+rec))

		// 网页界面退出：查看端只是断开，不收到结束的消息；客户端结束，程序继续运行。
		w1.stop()
		wt.readUntil(v1, "网页界面退出后", `<closed>$`)
		if strings.Contains(v1.out.String(), "<exit>") {
			t.Fatal("网页界面退出时不应发送结束的消息")
		}
		e.expect("网页界面退出后终端中的进程仍在运行", `^alive alive\s*$`, wt.alive("dt", shellPID, sleepPID))
		e.expect("网页界面退出后只剩 dtach 的主进程", `^1\s*$`, dtach("-c"))

		// 再次启动：接管该终端，ID 与目录不变。页面带着旧的位置重新连接时回放，之后可以继续输入，仍是原来的 shell。
		w2 := wt.start()
		if _, body := wt.call(w2, "GET", "/api/terminals", ""); !strings.Contains(body, `"id":"`+id+`"`) || !strings.Contains(body, `"dir":"`+dir+`"`) {
			t.Fatalf("重启后的终端列表: %s", body)
		}
		v2 := wt.connect(w2, id, int64(v1.out.Len()))
		wt.readUntil(v2, "重新连接", `<replay>`)
		wt.input(v2, "echo T2-$((6*7)) $$\r")
		wt.readUntil(v2, "接管后运行命令", `T2-42 `+shellPID+`\r\n`)
		e.expect("接管后的客户端", `^1\s*$`, dtach("-a"))

		// 上一个网页界面被强制结束（来不及断开）时，下一个接管时结束它留下的客户端。这里不停止 w2，直接再启动一个：
		// w2 的客户端被结束，其中的查看端收到结束的消息；程序仍在运行，由 w3 接管。
		w3 := wt.start()
		if !wt.listed(w3, id) {
			t.Fatal("再次接管后应在列表中")
		}
		wt.readUntil(v2, "客户端被结束后", `<exit>`)
		e.expect("再次接管后只有一个客户端", `^1\s*$`, dtach("-a"))
		e.expect("客户端被结束后程序仍在运行", `^alive alive\s*$`, wt.alive("dt", shellPID, sleepPID))
		v3 := wt.connect(w3, id, -1)
		wt.input(v3, "echo T3-$((6*7))\r")
		wt.readUntil(v3, "再次接管后运行命令", `T3-42\r\n`)

		// 在网页中关闭：查看端收到结束的消息，shell 与它启动的后台进程都结束，dtach 退出，记录目录删除。
		if code, body := wt.call(w3, "DELETE", "/api/terminals/"+id, ""); code != 200 {
			t.Fatalf("关闭终端: %d %s", code, body)
		}
		wt.readUntil(v3, "关闭后", `<exit>`)
		time.Sleep(time.Second)
		e.expect("关闭后终端中的进程都已结束", `^gone gone\s*$`, wt.alive("dt", shellPID, sleepPID))
		e.expect("关闭后 dtach 已退出", `^0\s*$`, dtach("-[ac]"))
		e.expect("关闭后记录目录已删除", `^gone\s*$`, e.wsh("dt", "[ -e "+rec+" ] && echo exists || echo gone"))
		if wt.listed(w3, id) {
			t.Fatal("关闭后不应在列表中")
		}
		w2.stop()
		w3.stop()
	})

	t.Run("导出导入与环境检查", func(t *testing.T) {
		e.t = t
		check := func(eng *engine.Engine) engine.Check {
			t.Helper()
			for _, c := range eng.Doctor(e.ctx) {
				if c.Name == "数据目录与容器" {
					return c
				}
			}
			t.Fatal("环境检查中应有“数据目录与容器”一项")
			return engine.Check{}
		}
		if c := check(e.eng); !c.OK {
			t.Errorf("worker 挂载的就是当前数据目录: %s", c.Detail)
		}
		// 有 worker 容器的槽位：迁到新目录后，它们挂载的仍是原来的目录。
		slots, err := e.st.Slots()
		must(t, err)
		var live []string
		for _, sl := range slots {
			if _, err := e.dk.ContainerInspect(e.ctx, e.eng.WorkerContainer(sl.ID)); err == nil {
				live = append(live, sl.ID)
			}
		}
		if len(live) == 0 {
			t.Fatal("此时应仍有 worker 容器")
		}
		file := filepath.Join(t.TempDir(), "export.tar.gz")
		moved := filepath.Join(t.TempDir(), "moved")
		run := func(dataDir string, args ...string) string {
			t.Helper()
			var out strings.Builder
			if code := cli.Run(append([]string{"--data-dir", dataDir}, args...), strings.NewReader(""), &out, &out); code != 0 {
				t.Fatalf("%v 失败: %s", args, out.String())
			}
			return out.String()
		}
		if out := run(e.st.Dir(), "export", "--with-home", file); !strings.Contains(out, fmt.Sprintf("%d 个槽位", len(slots))) {
			t.Errorf("导出的说明不对: %s", out)
		}
		run(moved, "import", file)
		st2, err := store.Open(moved)
		must(t, err)
		eng2, err := engine.New(st2, e.dk, io.Discard)
		must(t, err)
		// 槽位、身份与 HOME 原样恢复。
		for _, id := range live {
			a, _, err := e.st.Identity(id)
			must(t, err)
			b, _, err := st2.Identity(id)
			must(t, err)
			if a.Hostname != b.Hostname || a.MachineID != b.MachineID {
				t.Errorf("槽位 %s 的身份应原样恢复", id)
			}
		}
		c := check(eng2)
		if c.OK || !strings.Contains(c.Detail, e.st.Dir()) || !strings.Contains(c.Detail, "--recreate") {
			t.Errorf("迁移后应指出 worker 挂载的是原来的数据目录: %+v", c)
		}
		for _, id := range live {
			if !strings.Contains(c.Detail, id) {
				t.Errorf("应列出槽位 %s: %s", id, c.Detail)
			}
		}
	})

	t.Run("操作记录", func(t *testing.T) {
		b, err := os.ReadFile(filepath.Join(e.st.Dir(), "ops.jsonl"))
		must(t, err)
		for _, want := range []string{`"op":"slot.up"`, `"op":"slot.hold"`, `"op":"gateway.down"`, `"ok":false`} {
			if !strings.Contains(string(b), want) {
				t.Errorf("操作记录里缺少 %s", want)
			}
		}
	})
}

// bridgeManaged 读出 worker 中宿主桥接的托管设置。
type bridgeManagedSettings struct {
	Permissions struct {
		Ask  []string `json:"ask"`
		Deny []string `json:"deny"`
	} `json:"permissions"`
	Hooks map[string][]struct {
		Hooks []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	} `json:"hooks"`
}

func (e *env) bridgeManaged(worker, path string) bridgeManagedSettings {
	e.t.Helper()
	var m bridgeManagedSettings
	raw := e.exec(worker, "cat", path)
	if err := json.Unmarshal([]byte(raw), &m); err != nil || len(m.Hooks["PostToolUse"]) == 0 || len(m.Hooks["PostToolUse"][0].Hooks) == 0 {
		e.t.Fatalf("桥接的托管设置不对：%v %s", err, truncateForLog(raw))
	}
	return m
}
