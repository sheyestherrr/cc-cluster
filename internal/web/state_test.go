package web

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
)

// 以 --watch 0 运行时，状态中注明不进行持续检测，并给出改为进行的命令；默认进行时不给。
func TestStateReportsWatch(t *testing.T) {
	get := func(noWatch bool) stateView {
		t.Helper()
		dir := t.TempDir()
		if _, err := store.Init(dir, model.Cluster{Name: "t"}); err != nil {
			t.Fatal(err)
		}
		srv, err := New(Options{DataDir: dir, Version: "test", NoWatch: noWatch, Assets: fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}}})
		if err != nil {
			t.Fatal(err)
		}
		code, _, raw := do(t, srv.Handler(testPort), "GET", "/api/state", "127.0.0.1:7878", srv.Token(), "")
		var out struct{ Data stateView }
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &out) != nil {
			t.Fatalf("GET /api/state: %d %s", code, raw)
		}
		abs, _ := filepath.Abs(dir)
		if out.Data.DataDir != abs {
			t.Fatalf("数据目录不对: %s", out.Data.DataDir)
		}
		return out.Data
	}
	if v := get(false); !v.Watch || v.WatchCommands != nil {
		t.Fatalf("默认应进行持续检测，且不给命令: %+v", v)
	}
	v := get(true)
	if v.Watch || len(v.WatchCommands) != 2 || v.WatchCommands[0] != "cc-cluster --data-dir "+v.DataDir+" web stop" || v.WatchCommands[1] != "cc-cluster --data-dir "+v.DataDir+" web --watch 2m" {
		t.Fatalf("以 --watch 0 运行时的状态不对: %+v", v.WatchCommands)
	}
}
