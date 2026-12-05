package engine

import (
	"context"
	"math"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
)

// 上限取容器实际生效的值；worker 不在运行时报错，不读 stats。
func TestWorkerStats(t *testing.T) {
	var running, statsRead atomic.Bool
	running.Store(true)
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/version", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Version":"test","ApiVersion":"1.44","MinAPIVersion":"1.24"}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/json"):
			if !running.Load() {
				_, _ = w.Write([]byte(`{"State":{"Running":false}}`))
				return
			}
			_, _ = w.Write([]byte(`{"State":{"Running":true},"HostConfig":{"Memory":4294967296,"NanoCpus":2000000000}}`))
		case strings.HasSuffix(r.URL.Path, "/stats"):
			statsRead.Store(true)
			_, _ = w.Write([]byte(`{
				"cpu_stats": {"cpu_usage": {"total_usage": 1700000000}, "system_cpu_usage": 12000000000, "online_cpus": 4},
				"precpu_stats": {"cpu_usage": {"total_usage": 1000000000}, "system_cpu_usage": 10000000000},
				"memory_stats": {"usage": 1073741824, "limit": 4294967296, "stats": {"inactive_file": 268435456}},
				"pids_stats": {"current": 12}
			}`))
		default:
			http.NotFound(w, r)
		}
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	ctx := context.Background()
	st, err := store.Init(t.TempDir(), model.Cluster{Name: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSlot(model.Slot{ID: "w", Gateway: "g", Landing: "l"}, true); err != nil {
		t.Fatal(err)
	}
	dk, err := dockerapi.New(ctx, "unix://"+sock)
	if err != nil {
		t.Fatal(err)
	}
	eng, err := New(st, dk, nil)
	if err != nil {
		t.Fatal(err)
	}

	got, err := eng.WorkerStats(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(got.CPU-1.4) > 1e-9 || got.CPULimit != 2 || got.HostCPUs != 4 || got.MemUsed != 768<<20 || got.MemLimit != 4<<30 || got.MemTotal != 4<<30 || got.Pids != 12 {
		t.Fatalf("资源占用不对：%+v", got)
	}
	if _, err := eng.WorkerStats(ctx, "nope"); err == nil {
		t.Fatal("不存在的槽位应报错")
	}
	running.Store(false)
	statsRead.Store(false)
	if _, err := eng.WorkerStats(ctx, "w"); err == nil || !strings.Contains(err.Error(), "未运行") || statsRead.Load() {
		t.Fatalf("worker 未运行时应报错且不读 stats：%v %v", err, statsRead.Load())
	}
}
