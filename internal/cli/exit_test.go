package cli

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestExitStatus(t *testing.T) {
	parent := &cobra.Command{Use: "p"}
	up := &cobra.Command{Use: "up <槽位>"}
	parent.AddCommand(up)
	cases := []struct {
		name   string
		err    error
		code   int
		stderr string
	}{
		{"成功", nil, 0, ""},
		{"用法错误", errUsage, 2, ""},
		{"用法有误", usageErrorf(up, "缺少 <槽位>"), 2, "错误：缺少 <槽位>\n用法：p up <槽位>\n执行 p up -h 查看说明\n"},
		{"已取消", errCancelled, 1, "已取消\n"},
		// 槽内命令的退出码原样返回，不另外输出，脚本与外部程序据此判断结果。
		{"槽内命令的退出码", cmdExit(3), 3, ""},
		{"包装过的槽内命令退出码", fmt.Errorf("执行失败：%w", cmdExit(42)), 42, ""},
		{"管理器自身的错误", errors.New("槽位 work 不存在"), 1, "错误：槽位 work 不存在\n"},
	}
	for _, c := range cases {
		var buf bytes.Buffer
		if got := exitStatus(c.err, &buf); got != c.code || buf.String() != c.stderr {
			t.Errorf("%s：退出码 %d，stderr %q；应为 %d、%q", c.name, got, buf.String(), c.code, c.stderr)
		}
	}
	if s := cmdExit(5).Error(); !strings.Contains(s, "5") {
		t.Errorf("cmdExit 的错误文字应包含退出码：%q", s)
	}
}
