package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// 补全的候选来自数据目录；用命令行先登记几个对象，再取各位置的候选。
func TestCompletionCandidates(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	subFile := filepath.Join(t.TempDir(), "sub.txt")
	link := "ss://" + "YWVzLTEyOC1nY206cGFzcw@192.0.2.9:8388#hk\n" // aes-128-gcm:pass
	if err := os.WriteFile(subFile, []byte(link), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "--name", "t"},
		{"node", "add", "land", "--role", "landing", "--type", "socks5", "--server", "192.0.2.1", "--port", "1080", "--note", "东京"},
		{"node", "add", "tr", "--role", "transit", "--type", "socks5", "--server", "192.0.2.2", "--port", "1080"},
		{"gateway", "add", "gw1", "--note", "主网关"},
		{"sub", "add", "air", "--file", subFile},
	} {
		if _, errOut, code := runCLI(append([]string{"--data-dir", dir}, args...)...); code != 0 {
			t.Fatalf("%v：%s", args, errOut)
		}
	}
	complete := func(args ...string) (lines []string, directive string) {
		out, _, code := runCLI(append([]string{"__complete", "--data-dir", dir}, args...)...)
		if code != 0 {
			t.Fatalf("__complete %v：退出码 %d", args, code)
		}
		all := strings.Split(strings.TrimSpace(out), "\n")
		return all[:len(all)-1], all[len(all)-1]
	}
	cases := []struct {
		args      []string
		want      []string
		directive string
	}{
		{[]string{"s"}, []string{"status\t显示网关与槽位的状态", "service\t", "sub\t", "slot\t工作槽位"}, ":4"},
		{[]string{"gateway", "up", ""}, []string{"gw1\t主网关"}, ":4"},
		{[]string{"node", "rm", ""}, []string{"land\t落地：东京", "tr\t中转"}, ":4"},
		{[]string{"node", "report", ""}, []string{"land\t落地：东京"}, ":4"},
		{[]string{"gateway", "set-transit", "gw1", ""}, []string{"tr\t中转"}, ":4"},
		{[]string{"slot", "add", "x", "--landing", ""}, []string{"land\t落地：东京"}, ":4"},
		{[]string{"slot", "add", "x", "--sub", "a"}, []string{"air:"}, ":6"},
		{[]string{"node", "add", "x", "--sub", ""}, []string{"air"}, ":4"},
		{[]string{"node", "add", "x", "--role", ""}, []string{"transit\t中转", "landing\t落地"}, ":4"},
		{[]string{"tmux", "a", "--shell", ""}, []string{"bash", "zsh", "fish"}, ":4"},
		{[]string{"tmux", "a", "--mode", ""}, []string{"read\t只读", "confirm\t执行前确认", "open\t完全开放"}, ":4"},
		{[]string{"slot", "add", "x", "--tmux-mode", ""}, []string{"read\t只读", "confirm\t执行前确认", "open\t完全开放"}, ":4"},
		{[]string{"slot", "add", "x", "--memory", ""}, nil, ":4"},
		{[]string{"export", ""}, nil, ":0"},
		{[]string{"enter", "./"}, nil, ":16"},
		{[]string{"enter", "w", ""}, nil, ":16"},
		{[]string{"enter", "w", "--", ""}, nil, ":4"},
		{[]string{"help", "sl"}, []string{"slot\t工作槽位"}, ":4"},
	}
	for _, c := range cases {
		lines, directive := complete(c.args...)
		if directive != c.directive {
			t.Errorf("%v：指令为 %s，应为 %s（候选 %q）", c.args, directive, c.directive, lines)
		}
		if len(c.want) == 0 && len(lines) > 0 {
			t.Errorf("%v：不应有候选，得到 %q", c.args, lines)
		}
		if c.args[0] == "s" || c.args[0] == "help" {
			for _, w := range c.want {
				if !hasPrefixIn(lines, w) {
					t.Errorf("%v：候选 %q 中缺少 %q", c.args, lines, w)
				}
			}
			continue
		}
		if len(c.want) > 0 && strings.Join(lines, "|") != strings.Join(c.want, "|") {
			t.Errorf("%v：候选为 %q，应为 %q", c.args, lines, c.want)
		}
	}
}

func hasPrefixIn(lines []string, prefix string) bool {
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			return true
		}
	}
	return false
}

// 数据目录不存在时不给候选，也不创建它。
func TestCompletionWithoutDataDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "none")
	out, _, code := runCLI("__complete", "--data-dir", dir, "slot", "up", "")
	if code != 0 || strings.TrimSpace(out) != ":4" {
		t.Errorf("退出码 %d，输出 %q", code, out)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("补全不应创建数据目录：%v", err)
	}
}

func TestRCBlock(t *testing.T) {
	lines := []string{"export PATH=\"$HOME/.local/bin:$PATH\""}
	block := rcBegin + "\n" + lines[0] + "\n" + rcEnd + "\n"
	if got := withRCBlock("", lines); got != block {
		t.Errorf("空文件：%q", got)
	}
	got := withRCBlock("alias ll='ls -l'", lines)
	if got != "alias ll='ls -l'\n\n"+block {
		t.Errorf("追加：%q", got)
	}
	if again := withRCBlock(got, lines); again != got {
		t.Errorf("重复执行应不变：%q", again)
	}
	// 已有的一段原位替换，前后的内容不动。
	old := "a\n" + rcBegin + "\nold\n" + rcEnd + "\nb\n"
	if got := withRCBlock(old, lines); got != "a\n"+block+"b\n" {
		t.Errorf("替换：%q", got)
	}
}

func TestPlanCompletion(t *testing.T) {
	root := (&app{}).newRoot()
	env := shellEnv{home: "/home/u", binDir: "/home/u/.local/bin", bashCompletion: true}

	env.shell = "bash"
	p, err := planCompletion(root, env)
	if err != nil || p.file != "/home/u/.local/share/bash-completion/completions/cc-cluster" || len(p.script) == 0 {
		t.Fatalf("bash：%+v %v", p.file, err)
	}
	if p.rc != "/home/u/.bashrc" || strings.Join(p.lines, "\n") != `export PATH="$HOME/.local/bin:$PATH"` || p.rcCompletion {
		t.Errorf("bash 的启动文件：%s %q", p.rc, p.lines)
	}

	env.shell, env.inPath, env.zdotdir = "zsh", true, "/home/u/.config/zsh"
	p, _ = planCompletion(root, env)
	if p.file != "" || p.rc != "/home/u/.config/zsh/.zshrc" || !p.rcCompletion || len(p.lines) != 2 || !strings.Contains(p.lines[1], "cc-cluster completion zsh") {
		t.Errorf("zsh：%+v", p)
	}

	env.shell, env.inPath, env.configHome, env.binDir = "fish", false, "/cfg", "/opt/cc"
	p, _ = planCompletion(root, env)
	if p.file != "/cfg/fish/completions/cc-cluster.fish" || p.rc != "/cfg/fish/conf.d/cc-cluster.fish" ||
		strings.Join(p.lines, "\n") != `contains -- "/opt/cc" $PATH; or set -gx PATH "/opt/cc" $PATH` {
		t.Errorf("fish：%s %s %q", p.file, p.rc, p.lines)
	}

	if _, err := currentShellEnv("tcsh"); err == nil {
		t.Error("不支持的 shell 应报错")
	}
}

// 不在终端中运行且未加 --yes 时不修改启动文件；启动文件是符号链接时写入它指向的文件。
func TestApplyCompletion(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "dotfiles", "zshrc")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("setopt autocd\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rc := filepath.Join(home, ".zshrc")
	if err := os.Symlink(target, rc); err != nil {
		t.Fatal(err)
	}
	p := completionPlan{rc: rc, lines: []string{"source <(cc-cluster completion zsh)"}, rcCompletion: true}
	var out strings.Builder
	a := &app{out: &out, errw: &out}
	if err := a.applyCompletion(p, false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "setopt autocd\n" || !strings.Contains(out.String(), "未修改") {
		t.Errorf("未确认时不应修改：%q\n%s", b, out.String())
	}
	if err := a.applyCompletion(p, true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(target)
	if !strings.Contains(string(b), "setopt autocd\n\n"+rcBegin+"\nsource <(cc-cluster completion zsh)\n"+rcEnd+"\n") {
		t.Errorf("写入的内容：%q", b)
	}
	if fi, err := os.Lstat(rc); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("符号链接应保留：%v", err)
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o600 {
		t.Errorf("应保留原来的权限，现为 %v", fi.Mode().Perm())
	}
}

// 补全的说明来自命令的定义：每个可用的命令都应有说明。
func TestEveryCommandHasShort(t *testing.T) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.IsAvailableCommand() && c.Short == "" {
			t.Errorf("%s 缺少说明", c.CommandPath())
		}
		for _, s := range c.Commands() {
			walk(s)
		}
	}
	walk((&app{}).newRoot())
}
