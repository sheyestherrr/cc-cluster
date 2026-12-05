package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/service"
)

// 未安装时给出带数据目录的安装命令，默认名称被占用时另取名称；已安装时不给安装命令；未开启 linger 时给出开启的命令。
func TestServiceInfo(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("仅支持 Linux")
	}
	conf := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", conf)
	oldCtl, oldLinger := service.Systemctl, service.LingerEnabled
	t.Cleanup(func() { service.Systemctl, service.LingerEnabled = oldCtl, oldLinger })
	unavailable := false
	service.Systemctl = func(_ context.Context, args ...string) (string, error) {
		switch args[0] {
		case "show-environment":
			if unavailable {
				return "Failed to connect to bus", errors.New("exit status 1")
			}
		case "is-enabled":
			return "enabled", nil
		case "is-active":
			return "active", nil
		}
		return "", nil
	}
	service.LingerEnabled = func(context.Context, string) (bool, bool) { return false, true }

	srv, h := newTestServer(t)
	get := func() serviceView {
		t.Helper()
		code, _, raw := do(t, h, "GET", "/api/service", "127.0.0.1:7878", srv.Token(), "")
		var out struct{ Data serviceView }
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &out) != nil {
			t.Fatalf("GET /api/service: %d %s", code, raw)
		}
		return out.Data
	}
	dir, _ := filepath.Abs(srv.opt.DataDir)

	v := get()
	if !v.Supported || v.Name != "" || v.Install != "cc-cluster --data-dir "+dir+" service install" {
		t.Fatalf("未安装时的安装命令不对：%+v", v)
	}
	if v.User == "" || v.LingerCommand != "sudo loginctl enable-linger "+shellQuote(v.User) {
		t.Fatalf("未开启 linger 时应给出命令：%+v", v)
	}

	units := filepath.Join(conf, "systemd", "user")
	if err := os.MkdirAll(units, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(units, "cc-cluster.service"), []byte(service.Render("/bin/cc-cluster", "/data/other", 0, nil)), 0o644); err != nil {
		t.Fatal(err)
	}
	if v := get(); v.Install != "cc-cluster --data-dir "+dir+" service install --name t" {
		t.Fatalf("默认名称被占用时应另取名称：%+v", v)
	}

	if err := os.WriteFile(filepath.Join(units, "t.service"), []byte(service.Render("/bin/cc-cluster", dir, 0, nil)), 0o644); err != nil {
		t.Fatal(err)
	}
	v = get()
	if v.Name != "t" || v.Install != "" || v.EnabledText != "已启用" || v.ActiveText != "运行中" || v.Current {
		t.Fatalf("已安装时的状态不对：%+v", v)
	}

	unavailable = true
	if v := get(); v.Supported || v.Install != "" || v.Reason == "" {
		t.Fatalf("systemd 不可用时不应给出安装命令：%+v", v)
	}
}
