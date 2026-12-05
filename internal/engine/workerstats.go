package engine

import (
	"context"
	"fmt"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
)

// WorkerStats 是 worker 容器当前的资源占用，以及容器实际生效的上限（配置改动后未重建时与配置不同）。
type WorkerStats struct {
	// CPU 是最近约 1 秒内平均占用的核数。
	CPU float64 `json:"cpu"`
	// CPULimit 是 CPU 上限（核），0 表示不限制；HostCPUs 是容器可见的 CPU 数。
	CPULimit float64 `json:"cpu_limit"`
	HostCPUs int     `json:"host_cpus"`
	// MemUsed 不含可回收的文件缓存，与 docker stats 相同。
	MemUsed uint64 `json:"mem_used"`
	// MemLimit 是内存上限，0 表示不限制；MemTotal 是容器可用的内存（不限制时为 Docker 所在主机的内存）。
	MemLimit uint64 `json:"mem_limit"`
	MemTotal uint64 `json:"mem_total"`
	Pids     uint64 `json:"pids"`
}

// WorkerStats 读取槽位 worker 的资源占用；worker 不在运行时返回错误。约需 1～2 秒。
func (e *Engine) WorkerStats(ctx context.Context, id string) (WorkerStats, error) {
	if _, err := e.st.Slot(id); err != nil {
		return WorkerStats{}, err
	}
	name := e.WorkerContainer(id)
	c, err := e.dk.ContainerInspect(ctx, name)
	if dockerapi.IsNotFound(err) || err == nil && !c.State.Running {
		return WorkerStats{}, fmt.Errorf("槽位 %s 的 worker 未运行", id)
	}
	if err != nil {
		return WorkerStats{}, err
	}
	s, err := e.dk.ContainerStats(ctx, name)
	if err != nil {
		return WorkerStats{}, err
	}
	return WorkerStats{
		CPU:      s.CPUCores(),
		CPULimit: float64(c.HostConfig.NanoCPUs) / 1e9,
		HostCPUs: s.OnlineCPUs(),
		MemUsed:  s.MemoryUsed(),
		MemLimit: uint64(max(c.HostConfig.Memory, 0)),
		MemTotal: s.Memory.Limit,
		Pids:     s.Pids.Current,
	}, nil
}
