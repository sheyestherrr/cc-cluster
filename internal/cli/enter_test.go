package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
)

func TestOfferClaudeInstall(t *testing.T) {
	st, err := store.Init(t.TempDir(), model.Cluster{Name: "t", GatewayImage: "g", WorkerImage: "w"})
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
		err := a.offerClaudeInstall(docker, "cc-w-work", st, enterRequest{Slot: "work", Claude: claude})
		b, _ := os.ReadFile(argsFile)
		return string(b), err
	}

	// claude 两次直接回车：安装，方式为默认的 npm，先设全局前缀。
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
