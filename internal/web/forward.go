package web

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"sync"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
	"github.com/sheyestherrr/cc-cluster/internal/forward"
)

// 端口转发：把宿主 127.0.0.1 上的端口接到槽内的 127.0.0.1。转发存在于网页进程里，
// 进程结束（或槽位停止、删除）时随之结束，不写入数据目录。

// maxForwards 是同时进行的转发数上限。
const maxForwards = 32

type forwardKey struct {
	slot string
	port int
}

type forwards struct {
	mu  sync.Mutex
	all map[forwardKey]*forward.Forward
}

type forwardView struct {
	// Port 是槽内的端口，HostPort 是宿主上监听的端口。
	Port     int   `json:"port"`
	HostPort int   `json:"host_port"`
	Conns    int64 `json:"conns"`
}

// newDialer 返回连接容器内端口的 Dialer；测试时换成假的。
var newDialer = func(ctx context.Context, container string, port int) (forward.Dialer, error) {
	docker, err := exec.LookPath("docker")
	if err != nil {
		return nil, errors.New("端口转发需要 docker 命令行工具，网页进程的 PATH 中未找到")
	}
	if err := forward.Check(ctx, docker, container); err != nil {
		return nil, err
	}
	return forward.ExecDialer(docker, container, port), nil
}

func (f *forwards) list(slot string) []forwardView {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []forwardView{}
	for k, fw := range f.all {
		if k.slot == slot {
			out = append(out, forwardView{Port: k.port, HostPort: fw.HostPort(), Conns: fw.Conns()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out
}

// stop 结束一个槽位的转发；port 为 0 时是它的全部转发。返回结束的个数。
func (f *forwards) stop(slot string, port int) int {
	f.mu.Lock()
	var closing []*forward.Forward
	for k, fw := range f.all {
		if k.slot == slot && (port == 0 || k.port == port) {
			closing = append(closing, fw)
			delete(f.all, k)
		}
	}
	f.mu.Unlock()
	for _, fw := range closing {
		fw.Close()
	}
	return len(closing)
}

func (f *forwards) stopAll() {
	f.mu.Lock()
	all := f.all
	f.all = nil
	f.mu.Unlock()
	for _, fw := range all {
		fw.Close()
	}
}

func checkPort(what string, n int) error {
	if n < 1 || n > 65535 {
		return fmt.Errorf("%s %d 无效：须为 1 至 65535 的整数", what, n)
	}
	return nil
}

func (s *Server) forwardList(c *call) (any, error) {
	if _, err := c.st.Slot(c.id); err != nil {
		return nil, err
	}
	return s.fwd.list(c.id), nil
}

func (s *Server) forwardAdd(c *call) (any, error) {
	var in struct {
		Port     int `json:"port"`
		HostPort int `json:"host_port"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	if err := checkPort("槽内端口", in.Port); err != nil {
		return nil, err
	}
	if in.HostPort == 0 {
		in.HostPort = in.Port
	}
	if err := checkPort("宿主端口", in.HostPort); err != nil {
		return nil, err
	}
	status, err := c.eng.SlotStatus(c.ctx, c.id)
	if err != nil {
		return nil, err
	}
	if status.State == engine.StateAbsent || status.State == engine.StateStopped {
		return nil, fmt.Errorf("槽位 %s 的 worker 未运行，请先启动", c.id)
	}
	dial, err := newDialer(c.ctx, c.eng.WorkerContainer(c.id), in.Port)
	if err != nil {
		return nil, err
	}
	key := forwardKey{c.id, in.Port}
	s.fwd.mu.Lock()
	defer s.fwd.mu.Unlock()
	if s.fwd.all == nil {
		return nil, errors.New("网页界面正在停止")
	}
	if _, ok := s.fwd.all[key]; ok {
		return nil, fmt.Errorf("槽位 %s 的端口 %d 已在转发", c.id, in.Port)
	}
	if len(s.fwd.all) >= maxForwards {
		return nil, fmt.Errorf("同时进行的端口转发不能超过 %d 个，请先停止不再使用的转发", maxForwards)
	}
	// 转发不随这次请求结束：用服务自己的 context。
	fw, err := forward.Start(s.runCtx(), in.HostPort, dial)
	if err != nil {
		return nil, fmt.Errorf("%w；可另选宿主端口", err)
	}
	s.fwd.all[key] = fw
	return forwardView{Port: in.Port, HostPort: fw.HostPort()}, nil
}

func (s *Server) forwardRemove(c *call) (any, error) {
	port, err := strconv.Atoi(c.r.PathValue("port"))
	if err != nil || checkPort("端口", port) != nil {
		return nil, errors.New("端口无效")
	}
	if s.fwd.stop(c.id, port) == 0 {
		return nil, fmt.Errorf("槽位 %s 的端口 %d 未在转发", c.id, port)
	}
	return nil, nil
}

// runCtx 返回服务运行期间有效的 context；还没有开始 Serve（测试里直接用 Handler）时是 Background。
func (s *Server) runCtx() context.Context {
	if ctx := s.ctx.Load(); ctx != nil {
		return *ctx
	}
	return context.Background()
}
