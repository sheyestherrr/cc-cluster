package dockerapi

import (
	"context"
	"math"
	"net/http"
	"testing"
)

func TestContainerStats(t *testing.T) {
	c := fakeDaemon(t, "1.43", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1.43/containers/w/stats" || r.URL.Query().Get("stream") != "false" {
			http.Error(w, `{"message":"no such container"}`, http.StatusNotFound)
			return
		}
		// 两次采样之间：容器用了 0.7 秒 CPU，宿主 4 核共 2 秒（即 0.5 秒墙钟）→ 1.4 核。
		_, _ = w.Write([]byte(`{
			"cpu_stats": {"cpu_usage": {"total_usage": 1700000000}, "system_cpu_usage": 12000000000, "online_cpus": 4},
			"precpu_stats": {"cpu_usage": {"total_usage": 1000000000}, "system_cpu_usage": 10000000000, "online_cpus": 4},
			"memory_stats": {"usage": 1073741824, "limit": 4294967296, "stats": {"inactive_file": 268435456}},
			"pids_stats": {"current": 12}
		}`))
	}))
	s, err := c.ContainerStats(context.Background(), "w")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.CPUCores(); math.Abs(got-1.4) > 1e-9 {
		t.Errorf("CPU 核数为 %v，应为 1.4", got)
	}
	if s.MemoryUsed() != 768<<20 || s.Memory.Limit != 4<<30 || s.Pids.Current != 12 || s.OnlineCPUs() != 4 {
		t.Errorf("内存或进程数不对：used=%d %+v", s.MemoryUsed(), s)
	}
	if _, err := c.ContainerStats(context.Background(), "gone"); !IsNotFound(err) {
		t.Errorf("不存在的容器应返回 IsNotFound 的错误：%v", err)
	}
}

func TestStatsEdgeCases(t *testing.T) {
	var s Stats
	// 刚启动：没有前一次采样。
	s.CPU.System, s.CPU.Usage.Total, s.CPU.Online = 100, 50, 2
	if s.CPUCores() != 0 {
		t.Error("没有前一次采样时应为 0")
	}
	// cgroup v1：在线 CPU 数按每个 CPU 的计数推算，文件缓存取 total_inactive_file。
	s.CPU.Online, s.CPU.Usage.PerCPU = 0, []uint64{1, 2, 3}
	if s.OnlineCPUs() != 3 {
		t.Errorf("在线 CPU 数为 %d，应为 3", s.OnlineCPUs())
	}
	s.Memory.Usage, s.Memory.Stats = 100, map[string]uint64{"total_inactive_file": 30}
	if s.MemoryUsed() != 70 {
		t.Errorf("v1 的内存用量为 %d，应为 70", s.MemoryUsed())
	}
	s.Memory.Stats = map[string]uint64{"inactive_file": 200}
	if s.MemoryUsed() != 0 {
		t.Error("缓存大于用量时应为 0，不应下溢")
	}
}
