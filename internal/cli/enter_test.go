package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
)

func TestOfferClaudeInstall(t *testing.T) {
	st, err := store.Init(t.TempDir(), model.Cluster{Name: "t", GatewayImage: "g", WorkerImage: "w"})
	if err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(st, nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	// 假的 docker：把参数逐行写进文件。
	tmp := t.TempDir()
	argsFile := filepath.Join(tmp, "args")
	docker := filepath.Join(tmp, "docker")
	if err := os.WriteFile(docker, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > '"+argsFile+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(input string, claude bool) (string, error) {
		t.Helper()
		_ = os.Remove(argsFile)
		var out bytes.Buffer
		a := &app{out: &out, errw: &out, in: newReader(strings.NewReader(input)), interactive: true}
		err := a.offerClaudeInstall(docker, "cc-w-work", eng, enterRequest{Slot: "work", Claude: claude})
		b, _ := os.ReadFile(argsFile)
		return string(b), err
	}

	// claude 两次直附加车：安装，方式为默认的 npm，先设全局前缀。
	got, err := run("\n\n", true)
	if err != nil || !strings.Contains(got, `npm config set prefix "$HOME/.local" && npm install -g @anthropic-ai/claude-code@latest`) {
		t.Fatalf("默认方式：err=%v args=%q", err, got)
	}
	// 选 2：官方安装脚本。
	if got, err = run("y\n2\n", false); err != nil || !strings.Contains(got, "curl -fsSL https://claude.ai/install.sh | bash") {
		t.Fatalf("官方安装脚本：err=%v args=%q", err, got)
	}
	// 在选择处取消：enter 照常进入，claude 返回取消，都不执行安装。
	if got, err = run("y\n0\n", false); err != nil || got != "" {
		t.Fatalf("enter 取消：err=%v args=%q", err, got)
	}
	if got, err = run("y\n0\n", true); !errors.Is(err, errCancelled) || got != "" {
		t.Fatalf("claude 取消：err=%v args=%q", err, got)
	}
	// 已安装时不询问。
	bin := filepath.Join(st.HomeDir("work"), ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err = run("", true); err != nil || got != "" {
		t.Fatalf("已安装：err=%v args=%q", err, got)
	}
}

func TestRunTerminal(t *testing.T) {
	docker := filepath.Join(t.TempDir(), "docker")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(docker, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var calls []bool
	end := func(hangup bool) { calls = append(calls, hangup) }

	// 正常结束：退出码原样返回，只做清理。
	write("exit 3")
	if err := runTerminal(docker, nil, make(chan os.Signal), end); err != cmdExit(3) || len(calls) != 1 || calls[0] {
		t.Fatalf("正常结束：err=%v calls=%v", err, calls)
	}

	// 终端断开：先结束槽内的进程，docker 命令行不退出时在宽限时间后被结束，退出码 129。
	old := terminalGrace
	terminalGrace = 100 * time.Millisecond
	defer func() { terminalGrace = old }()
	write("exec sleep 30")
	calls = nil
	sigs := make(chan os.Signal, 1)
	sigs <- syscall.SIGHUP
	start := time.Now()
	if err := runTerminal(docker, nil, sigs, end); err != cmdExit(129) || len(calls) != 1 || !calls[0] {
		t.Fatalf("终端断开：err=%v calls=%v", err, calls)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("终端断开后用了 %v 才返回", d)
	}
}

func TestPickClaudeSession(t *testing.T) {
	sessions := []engine.ClaudeSession{
		{ID: "aa11", Name: strings.Repeat("长", 41), Kind: "background", State: "working", PID: 7},
		{ID: "bb22", Name: "t2", Kind: "background", State: "failed"},
		{Name: "app-83", Kind: "interactive", PID: 9},
	}
	run := func(input string, list []engine.ClaudeSession, listErr error) ([]string, string, error) {
		t.Helper()
		var out bytes.Buffer
		a := &app{out: &out, errw: &out, in: newReader(strings.NewReader(input)), interactive: true}
		args, err := a.pickClaudeSession("/w/app", func() ([]engine.ClaudeSession, error) { return list, listErr })
		return args, out.String(), err
	}
	// 直附加车：新建会话。只列后台会话，名称过长时截断。
	args, out, err := run("\n", sessions, nil)
	if err != nil || args != nil {
		t.Fatalf("默认：args=%v err=%v", args, err)
	}
	for _, want := range []string{"目录 /w/app 有 2 个后台会话", "1) 新建会话", "2) 附加到 " + strings.Repeat("长", 39) + "…（运行中）", "3) 附加到 t2（失败）", "4) 打开 agent view（claude agents）"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q：\n%s", want, out)
		}
	}
	if strings.Contains(out, "app-83") {
		t.Errorf("交互式会话不应列出：\n%s", out)
	}
	if args, _, _ = run("3\n", sessions, nil); strings.Join(args, " ") != "attach bb22" {
		t.Errorf("附加：%v", args)
	}
	if args, _, _ = run("4\n", sessions, nil); strings.Join(args, " ") != "agents --cwd /w/app" {
		t.Errorf("agent view：%v", args)
	}
	if _, _, err = run("0\n", sessions, nil); !errors.Is(err, errCancelled) {
		t.Errorf("取消：%v", err)
	}
	// 没有后台会话、查询失败：不询问，新建会话。
	for _, c := range []struct {
		list []engine.ClaudeSession
		err  error
	}{{sessions[2:], nil}, {nil, errors.New("claude 未运行")}} {
		if args, out, err := run("", c.list, c.err); args != nil || out != "" || err != nil {
			t.Errorf("不应询问：args=%v out=%q err=%v", args, out, err)
		}
	}
}
