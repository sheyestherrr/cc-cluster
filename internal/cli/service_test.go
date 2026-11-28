package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRenderUnitQuotesPaths(t *testing.T) {
	unit := renderUnit("/opt/my bin/cc-cluster", `/data/it's "50%"/d`, 7900, map[string]string{"PATH": "/usr/bin:/bin", "DOCKER_HOST": ""})
	for _, want := range []string{
		unitMarker,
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
	if strings.Contains(renderUnit("/b", "/d", 0, nil), "--port") {
		t.Error("未指定端口时不应带 --port")
	}
}

func TestServiceInstallAndUninstall(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("service 命令仅支持 Linux")
	}
	conf := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", conf)
	dir := filepath.Join(t.TempDir(), "data")
	var calls []string
	fail := ""
	oldCtl, oldLinger := systemctl, lingerEnabled
	t.Cleanup(func() { systemctl, lingerEnabled = oldCtl, oldLinger })
	systemctl = func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		if fail != "" && args[0] == fail {
			return "Failed to connect to bus", errors.New("exit status 1")
		}
		switch args[0] {
		case "is-enabled":
			return "enabled", nil
		case "is-active":
			return "active", nil
		}
		return "", nil
	}
	lingerEnabled = func(context.Context, string) (bool, bool) { return false, true }
	run := func(args ...string) (string, int) {
		var out, errOut strings.Builder
		code := Run(append([]string{"--data-dir", dir}, args...), strings.NewReader(""), &out, &errOut)
		return out.String() + errOut.String(), code
	}
	unit := filepath.Join(conf, "systemd", "user", "cc-cluster.service")

	if out, code := run("service", "install"); code == 0 {
		t.Fatalf("数据目录未初始化时应报错: %s", out)
	}
	if out, code := run("init", "--name", "t"); code != 0 {
		t.Fatalf("init 失败: %s", out)
	}
	if out, code := run("service", "status"); code != 0 || !strings.Contains(out, "未安装") {
		t.Fatalf("未安装时应如实说明: %d %s", code, out)
	}
	if out, code := run("service", "uninstall"); code != 0 || !strings.Contains(out, "未安装") {
		t.Fatalf("未安装时卸载应如实说明: %d %s", code, out)
	}

	// systemd 用户服务不可用：不留下单元文件。
	fail = "show-environment"
	if out, code := run("service", "install"); code == 0 || !strings.Contains(out, "cc-cluster up") {
		t.Fatalf("systemd 不可用时应报错并给出替代做法: %d %s", code, out)
	}
	if _, err := os.Stat(unit); err == nil {
		t.Fatal("安装失败时不应留下单元文件")
	}
	fail = ""

	calls = nil
	out, code := run("service", "install", "--port", "7901")
	if code != 0 {
		t.Fatalf("安装失败: %s", out)
	}
	b, err := os.ReadFile(unit)
	if err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs(dir)
	if !strings.Contains(string(b), `--data-dir "`+abs+`" web --foreground --restore --port 7901`) {
		t.Fatalf("单元文件的启动命令不对:\n%s", b)
	}
	if got := strings.Join(calls, "; "); got != "show-environment; daemon-reload; enable cc-cluster.service; restart cc-cluster.service" {
		t.Fatalf("调用 systemctl 的顺序不对: %s", got)
	}
	if !strings.Contains(out, "enable-linger") || !strings.Contains(out, "service uninstall") {
		t.Fatalf("应提示 linger 与卸载的命令: %s", out)
	}
	// 重复安装：覆盖自己生成的文件。
	if out, code := run("service", "install"); code != 0 {
		t.Fatalf("重复安装应成功: %s", out)
	}
	// 已安装：状态以说明文字显示，不直接输出 systemctl 的原文。
	if out, code := run("service", "status"); code != 0 || !strings.Contains(out, "开机自动运行：已启用") || !strings.Contains(out, "当前状态：运行中") {
		t.Fatalf("状态的显示不对: %d %s", code, out)
	}

	calls = nil
	if out, code := run("service", "uninstall"); code != 0 || !strings.Contains(out, "已停止并移除") {
		t.Fatalf("卸载失败: %d %s", code, out)
	}
	if _, err := os.Stat(unit); err == nil {
		t.Fatal("卸载后单元文件应被移除")
	}
	if got := strings.Join(calls, "; "); got != "disable --now cc-cluster.service; daemon-reload" {
		t.Fatalf("卸载时调用 systemctl 的顺序不对: %s", got)
	}

	// 不是本程序生成的文件：安装与卸载都不动它。
	if err := os.WriteFile(unit, []byte("[Unit]\nDescription=other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := run("service", "install"); code == 0 || !strings.Contains(out, "--name") {
		t.Fatalf("已有别人的同名文件时应拒绝: %d %s", code, out)
	}
	if out, code := run("service", "uninstall"); code == 0 {
		t.Fatalf("不是本程序生成的文件不应被移除: %s", out)
	}
	if b, _ := os.ReadFile(unit); string(b) != "[Unit]\nDescription=other\n" {
		t.Fatal("别人的单元文件不应被改动")
	}
	if out, code := run("service", "install", "--name", "bad name"); code == 0 {
		t.Fatalf("无效的服务名称应被拒绝: %s", out)
	}
	if out, code := run("web", "--restore"); code == 0 || !strings.Contains(out, "--foreground") {
		t.Fatalf("--restore 须与 --foreground 同用: %d %s", code, out)
	}
}
