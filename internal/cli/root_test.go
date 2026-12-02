package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// runCLI 以非交互方式执行命令行，返回标准输出、标准错误与退出码。
func runCLI(args ...string) (string, string, int) {
	var out, errOut strings.Builder
	code := Run(args, strings.NewReader(""), &out, &errOut)
	return out.String(), errOut.String(), code
}

func TestHelp(t *testing.T) {
	out, _, code := runCLI("--help")
	if code != 0 {
		t.Fatalf("--help 的退出码为 %d", code)
	}
	for _, want := range []string{"日常使用：", "配置：", "  enter ", "  slot ", "--data-dir 目录", "执行 cc-cluster <命令> -h 查看命令的说明。"} {
		if !strings.Contains(out, want) {
			t.Errorf("顶层帮助缺少 %q：\n%s", want, out)
		}
	}

	// 只用于归类的命令不带子命令时显示帮助，退出码为 0。
	out, _, code = runCLI("slot")
	if code != 0 || !strings.Contains(out, "用法：cc-cluster slot <命令> [参数]") || !strings.Contains(out, "创建槽位") {
		t.Errorf("slot 的帮助（退出码 %d）：\n%s", code, out)
	}

	out, _, code = runCLI("slot", "add", "-h")
	for _, want := range []string{"用法：cc-cluster slot add <槽位> [参数]", "--landing 值", "--pids 整数", "（默认为 ", "全局参数："} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("slot add 的帮助缺少 %q（退出码 %d）：\n%s", want, code, out)
		}
	}
	if same, _, _ := runCLI("help", "slot", "add"); same != out {
		t.Errorf("help slot add 与 slot add -h 的输出不同：\n%s", same)
	}

	// 不带命令、不在终端中运行时：帮助写到标准错误，退出码为 2。
	out, errOut, code := runCLI()
	if code != 2 || out != "" || !strings.Contains(errOut, "日常使用：") {
		t.Errorf("不带命令：退出码 %d，stdout %q，stderr：\n%s", code, out, errOut)
	}
}

// 每个命令的帮助都不应出现 cobra 与 pflag 自带的英文。
func TestHelpHasNoEnglishTemplate(t *testing.T) {
	root := (&app{}).newRoot()
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		args := append(strings.Fields(strings.TrimPrefix(c.CommandPath(), "cc-cluster")), "-h")
		out, errOut, code := runCLI(args...)
		if code != 0 {
			t.Errorf("%s -h：退出码 %d，stderr %q", c.CommandPath(), code, errOut)
		}
		for _, bad := range []string{"Usage:", "Flags:", "Available Commands", "Aliases:", "(default", "help for", "[flags]", "[command]"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s -h 含有 %q：\n%s", c.CommandPath(), bad, out)
			}
		}
		for _, s := range c.Commands() {
			walk(s)
		}
	}
	walk(root)
}

func TestUsageErrors(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"stauts"}, `未知命令 "stauts"；相近的命令：status`},
		{[]string{"slot", "upp"}, `未知命令 "upp"`},
		{[]string{"web", "start"}, `未知命令 "start"`},
		{[]string{"slot", "up"}, "缺少 <槽位>"},
		{[]string{"gateway", "set-transit", "gw"}, "缺少 <主用中转>"},
		{[]string{"slot", "rm", "a", "b"}, `多余的参数 "b"`},
		{[]string{"slot", "up", "a", "--bogus"}, "未知参数 --bogus"},
		{[]string{"slot", "up", "a", "-recreate"}, "未知参数 -recreate；参数名须以 -- 开头：--recreate"},
		{[]string{"traffic", "--hours", "x"}, `参数 --hours 的取值 "x" 无效：须为整数`},
		{[]string{"sub", "test", "a", "--speed"}, "参数 --speed 缺少取值"},
		{[]string{"exit-report", "maybe"}, `取值 "maybe" 无效，应为 on 或 off`},
		{[]string{"slot", "exec", "a"}, "缺少要执行的命令"},
		{[]string{"node", "test"}, "须用 --landing 指定落地"},
		{[]string{"enter", "a", "b"}, `无法识别参数 "b"`},
	}
	for _, c := range cases {
		_, errOut, code := runCLI(append([]string{"--data-dir", dir}, c.args...)...)
		if code != 2 || !strings.Contains(errOut, "错误："+c.want) || !strings.Contains(errOut, "用法：") {
			t.Errorf("%v：退出码 %d，stderr：\n%s应包含 %q", c.args, code, errOut, c.want)
		}
	}
}

// 槽位之后的内容原样作为命令：-la 之类不当作 cc-cluster 的参数；enter 的命令写在 -- 之后。
// 这里的数据目录未初始化，命令行解析通过后会在打开数据目录时失败（退出码 1）。
// 在槽内运行使用者命令的不受 opTimeout 限制：没有终端时它们作为子进程运行，时限一到命令就被中断。
func TestTimed(t *testing.T) {
	root := (&app{}).newRoot()
	for _, c := range []struct {
		args []string
		want bool
	}{
		{[]string{"slot", "exec", "a", "--", "npm", "install"}, false},
		{[]string{"slot", "exec", "a", "sleep", "900"}, false},
		{[]string{"enter", "a", "--", "sleep", "900"}, false},
		{[]string{"claude", "a", ".", "--", "-p", "hi"}, false},
		{[]string{"web"}, false},
		{[]string{"slot", "up", "a"}, true},
		{[]string{"slot", "list"}, true},
	} {
		cmd, _, err := root.Find(c.args)
		if err != nil {
			t.Fatalf("%v：%v", c.args, err)
		}
		if got := timed(cmd); got != c.want {
			t.Errorf("%v：timed = %v，应为 %v", c.args, got, c.want)
		}
	}
}

func TestCommandArgsPassThrough(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"slot", "exec", "a", "ls", "-la"},
		{"slot", "exec", "a", "--", "ls", "-la"},
		{"enter", "a", "--", "ls", "-la"},
		{"claude", "a", ".", "--", "-p", "hi"},
	} {
		_, errOut, code := runCLI(append([]string{"--data-dir", dir}, args...)...)
		if code != 1 || !strings.Contains(errOut, "尚未初始化") {
			t.Errorf("%v：退出码 %d，stderr：\n%s", args, code, errOut)
		}
	}
}

// --data-dir 可以写在命令之前或之后；未指定时使用环境变量。
func TestDataDirAnywhere(t *testing.T) {
	base := t.TempDir()
	d1, d2, d3 := filepath.Join(base, "a"), filepath.Join(base, "b"), filepath.Join(base, "c")
	for _, args := range [][]string{
		{"--data-dir", d1, "init", "--name", "t"},
		{"init", "--name", "t", "--data-dir", d2},
	} {
		if _, errOut, code := runCLI(args...); code != 0 {
			t.Fatalf("%v：退出码 %d：%s", args, code, errOut)
		}
	}
	t.Setenv(EnvDataDir, d3)
	if _, errOut, code := runCLI("init", "--name", "t"); code != 0 {
		t.Fatalf("经环境变量指定：退出码 %d：%s", code, errOut)
	}
	for _, d := range []string{d1, d2, d3} {
		if _, err := os.Stat(filepath.Join(d, "cluster.json")); err != nil {
			t.Errorf("数据目录 %s 未初始化：%v", d, err)
		}
	}
}
