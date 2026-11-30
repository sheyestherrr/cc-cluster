package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSubShow(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "data")
	run := func(args ...string) (string, string, int) {
		var out, errOut strings.Builder
		code := Run(append([]string{"--data-dir", dir}, args...), strings.NewReader(""), &out, &errOut)
		return out.String(), errOut.String(), code
	}
	must := func(args ...string) string {
		t.Helper()
		out, errOut, code := run(args...)
		if code != 0 {
			t.Fatalf("%v 失败: %s%s", args, out, errOut)
		}
		return out
	}
	write := func(name, content string) string {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	must("init", "--name", "t", "--gateway-image", "gw:1", "--worker-image", "w:1")
	must("sub", "add", "mine", "--file", write("a.txt", "socks5://u:pw@203.0.113.9:1080#JP\n\n"))
	must("sub", "set", "mine", "--file", write("b.txt", "socks5://203.0.113.10:1080#SG\n"), "--append")
	// 本地订阅输出全部内容，末尾只有一个换行，可以直接重定向到文件、修改后写回。
	if out := must("sub", "show", "mine"); out != "socks5://u:pw@203.0.113.9:1080#JP\nsocks5://203.0.113.10:1080#SG\n" {
		t.Errorf("本地订阅的内容不对: %q", out)
	}
	if _, errOut, code := run("sub", "show", "none"); code == 0 || !strings.Contains(errOut, "none") {
		t.Errorf("不存在的订阅应报错: %d %s", code, errOut)
	}

	// 定期测试：默认每小时一次，可以修改或关闭；过短的间隔报错。
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "定期测试：每 1 小时测试一次"},
		{[]string{"6h"}, "定期测试：每 6 小时测试一次"},
		{[]string{"off"}, "定期测试：已关闭"},
	} {
		if out := must(append([]string{"sub", "auto-test"}, c.args...)...); !strings.Contains(out, c.want) {
			t.Errorf("sub auto-test %v 的输出 %q 应包含 %q", c.args, out, c.want)
		}
	}
	if _, errOut, code := run("sub", "auto-test", "10m"); code == 0 || !strings.Contains(errOut, "30 分钟") {
		t.Errorf("过短的间隔应报错: %d %s", code, errOut)
	}

	// 停用与启用：列表中标出已停用。
	if out := must("sub", "disable", "mine"); !strings.Contains(out, "已停用订阅 mine") || !strings.Contains(out, "sub enable mine") {
		t.Errorf("停用的输出不对: %q", out)
	}
	if out := must("sub", "list"); !strings.Contains(out, "已停用") {
		t.Errorf("列表中应标出已停用: %q", out)
	}
	if out := must("sub", "enable", "mine"); !strings.Contains(out, "已启用订阅 mine") {
		t.Errorf("启用的输出不对: %q", out)
	}
	if out := must("sub", "list"); strings.Contains(out, "已停用") {
		t.Errorf("启用后不应再标出已停用: %q", out)
	}
}
