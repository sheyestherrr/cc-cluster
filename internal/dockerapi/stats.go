package dockerapi

import (
	"context"
	"net/http"
	"net/url"
)

// Stats 是容器的一次资源占用采样（GET /containers/{id}/stats?stream=false）。
// 守护进程在两次采样之后返回，precpu_stats 是前一次，约需 1～2 秒。
type Stats struct {
	CPU    CPUStats `json:"cpu_stats"`
	PreCPU CPUStats `json:"precpu_stats"`
	Memory struct {
		Usage uint64 `json:"usage"`
		Limit uint64 `json:"limit"`
		// Stats 是 cgroup 的 memory.stat：v2 有 inactive_file，v1 有 total_inactive_file。
		Stats map[string]uint64 `json:"stats"`
	} `json:"memory_stats"`
	Pids struct {
		Current uint64 `json:"current"`
	} `json:"pids_stats"`
}

// CPUStats 是一次采样中的 CPU 计数（纳秒）。
type CPUStats struct {
	Usage struct {
		Total  uint64   `json:"total_usage"`
		PerCPU []uint64 `json:"percpu_usage"`
	} `json:"cpu_usage"`
	System uint64 `json:"system_cpu_usage"`
	Online uint32 `json:"online_cpus"`
}

// ContainerStats 读取容器的一次资源占用；不存在时返回的错误满足 IsNotFound。
func (c *Client) ContainerStats(ctx context.Context, id string) (Stats, error) {
	var out Stats
	err := c.do(ctx, http.MethodGet, "/containers/"+id+"/stats", url.Values{"stream": {"false"}}, nil, &out)
	return out, err
}

// OnlineCPUs 是容器可见的 CPU 数；守护进程没有给出时按每个 CPU 的计数推算。
func (s Stats) OnlineCPUs() int {
	if s.CPU.Online > 0 {
		return int(s.CPU.Online)
	}
	return len(s.CPU.Usage.PerCPU)
}

// CPUCores 是两次采样之间平均占用的核数，与 docker stats 的 CPU 百分比除以 100 相同。
// 缺少前一次采样（容器刚启动）时为 0。
func (s Stats) CPUCores() float64 {
	if s.PreCPU.System == 0 || s.CPU.System <= s.PreCPU.System || s.CPU.Usage.Total <= s.PreCPU.Usage.Total {
		return 0
	}
	cpu := float64(s.CPU.Usage.Total - s.PreCPU.Usage.Total)
	sys := float64(s.CPU.System - s.PreCPU.System)
	return cpu / sys * float64(s.OnlineCPUs())
}

// MemoryUsed 与 docker stats 相同：总用量减去可回收的文件缓存（inactive_file）。
func (s Stats) MemoryUsed() uint64 {
	inactive, ok := s.Memory.Stats["inactive_file"]
	if !ok {
		inactive = s.Memory.Stats["total_inactive_file"]
	}
	if inactive > s.Memory.Usage {
		return 0
	}
	return s.Memory.Usage - inactive
}
