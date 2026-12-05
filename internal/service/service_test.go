package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestRenderQuotesPaths(t *testing.T) {
	unit := Render("/opt/my bin/cc-cluster", `/data/it's "50%"/d`, 7900, map[string]string{"PATH": "/usr/bin:/bin", "DOCKER_HOST": ""})
	for _, want := range []string{
		Marker,
		`ExecStart="/opt/my bin/cc-cluster" --data-dir "/data/it's \"50%%\"/d" web --foreground --restore --port 7900`,
		`Environment="PATH=/usr/bin:/bin"`,
		"Restart=on-failure",
		"WantedBy=default.target",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("单元文件中应有 %q：\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "DOCKER_HOST") {
		t.Error("没有设置的环境变量不应写入")
	}
	if strings.Contains(Render("/b", "/d", 0, nil), "--port") {
		t.Error("未指定端口时不应带 --port")
	}
}

// 按单元文件中的数据目录查找，与服务名无关；别人的单元文件不算；默认名称被其他数据目录占用时标出。
func TestFind(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("仅支持 Linux")
	}
	conf := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", conf)
	dir := filepath.Join(conf, "systemd", "user")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name+".service"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	unavailable := false
	oldCtl, oldLinger := Systemctl, LingerEnabled
	t.Cleanup(func() { Systemctl, LingerEnabled = oldCtl, oldLinger })
	Systemctl = func(_ context.Context, args ...string) (string, error) {
		switch args[0] {
		case "show-environment":
			if unavailable {
				return "Failed to connect to bus", errors.New("exit status 1")
			}
		case "is-enabled":
			return "disabled", errors.New("exit status 1")
		case "is-active":
			return "active", nil
		case "show":
			if args[1] == "work.service" {
				return strconv.Itoa(os.Getpid()), nil
			}
			return "1", nil
		}
		return "", nil
	}
	LingerEnabled = func(context.Context, string) (bool, bool) { return false, true }

	ctx := context.Background()
	if st := Find(ctx, "/data/a"); !st.Supported || st.Name != "" || st.DefaultTaken || st.Linger != "no" {
		t.Fatalf("未安装时的状态不对：%+v", st)
	}
	write(DefaultName, Render("/bin/cc-cluster", "/data/other", 0, nil))
	write("work", Render("/bin/cc-cluster", "/data/a", 7901, nil))
	write("foreign", "[Service]\nExecStart=/bin/cc-cluster --data-dir \"/data/a\" web\n")
	st := Find(ctx, "/data/a")
	if st.Name != "work" || !st.DefaultTaken || st.Enabled != "disabled" || st.Active != "active" || !st.Current {
		t.Fatalf("已安装时的状态不对：%+v", st)
	}
	// 数据目录只是前缀相同的不算。
	if st := Find(ctx, "/data/a/b"); st.Name != "" {
		t.Fatalf("不应匹配其他数据目录的服务：%+v", st)
	}
	unavailable = true
	if st := Find(ctx, "/data/a"); st.Supported || !strings.Contains(st.Reason, "Failed to connect to bus") || st.Name != "" {
		t.Fatalf("systemd 不可用时的状态不对：%+v", st)
	}
}

func TestStateText(t *testing.T) {
	for in, want := range map[string]string{"enabled": "已启用", "inactive": "未运行", "transient": "临时", "masked": "已屏蔽", "deactivating": "停止中", "something-new": "something-new", "": ""} {
		if got := StateText(in); got != want {
			t.Errorf("StateText(%q) = %q，应为 %q", in, got, want)
		}
	}
}
