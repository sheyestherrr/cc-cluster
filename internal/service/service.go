// Package service 管理开机自动运行用的 systemd 用户服务：单元文件的位置与内容、systemctl 的调用，
// 以及按数据目录查找已安装的服务。命令行的 service 命令与网页界面共用。
//
// 服务运行 web --foreground --restore：网页界面连同持续检测、流量记录、订阅刷新随之常驻；
// 启动时恢复重启前已就绪的槽位。用户服务不需要 root；要在没有人登录时也运行，需为该用户开启 linger。
package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// DefaultName 是服务的默认名称。同一用户有多个数据目录时用 --name 另取。
const DefaultName = "cc-cluster"

// Marker 写在单元文件的第一行：卸载与查找时据此确认文件是本程序生成的。
const Marker = "# 由 cc-cluster service install 生成；卸载请执行 cc-cluster service uninstall"

// Systemctl 执行 systemctl --user，返回它的输出。测试时换成假的。
var Systemctl = func(ctx context.Context, args ...string) (string, error) {
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...)
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

// LingerEnabled 报告用户 name 是否开启了 linger；查不到时 known 为假。测试时换成假的。
var LingerEnabled = func(ctx context.Context, name string) (on, known bool) {
	out, err := exec.CommandContext(ctx, "loginctl", "show-user", name, "--property=Linger", "--value").Output()
	if err != nil {
		return false, false
	}
	return strings.TrimSpace(string(out)) == "yes", true
}

// Dir 返回 systemd 用户服务的目录。
func Dir() (string, error) {
	if d := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "systemd", "user"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("无法确定用户的 HOME，不能安装用户服务")
	}
	return filepath.Join(home, ".config", "systemd", "user"), nil
}

// Path 返回服务 name 的单元文件路径。
func Path(name string) (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name+".service"), nil
}

// quote 把一个参数写成 systemd 单元文件里的一个词。
func quote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`)
	return `"` + r.Replace(s) + `"`
}

// Render 生成单元文件。exe 与 dataDir 须为绝对路径；port 为 0 时使用默认端口。
func Render(exe, dataDir string, port int, env map[string]string) string {
	args := []string{quote(exe), "--data-dir", quote(dataDir), "web", "--foreground", "--restore"}
	if port > 0 {
		args = append(args, "--port", fmt.Sprint(port))
	}
	var b strings.Builder
	fmt.Fprintln(&b, Marker)
	fmt.Fprintln(&b, "[Unit]")
	fmt.Fprintln(&b, "Description=cc-cluster web UI, watch and slot restore")
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "[Service]")
	fmt.Fprintf(&b, "ExecStart=%s\n", strings.Join(args, " "))
	for _, k := range []string{"PATH", "DOCKER_HOST"} {
		if v := env[k]; v != "" && !strings.ContainsAny(v, "\n\r") {
			fmt.Fprintf(&b, "Environment=%s\n", quote(k+"="+v))
		}
	}
	fmt.Fprintln(&b, "Restart=on-failure")
	fmt.Fprintln(&b, "RestartSec=10")
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "[Install]")
	fmt.Fprintln(&b, "WantedBy=default.target")
	return b.String()
}

// states 是 systemctl is-enabled 与 is-active 输出的说明（取值见 systemctl(1)）；其余的输出原样显示。
var states = map[string]string{
	// is-enabled
	"enabled": "已启用", "disabled": "未启用",
	"enabled-runtime": "本次运行期间启用", "linked": "已链接", "linked-runtime": "本次运行期间已链接",
	"alias": "别名", "masked": "已屏蔽", "masked-runtime": "本次运行期间已屏蔽",
	"static": "静态", "indirect": "间接启用", "generated": "自动生成", "transient": "临时", "bad": "单元文件有误",
	"not-found": "未找到",
	// is-active
	"active": "运行中", "inactive": "未运行", "activating": "启动中", "deactivating": "停止中",
	"reloading": "重新加载中", "failed": "运行失败",
}

// StateText 把 systemctl is-enabled 或 is-active 的输出换成说明文字；没有输出时为空。
func StateText(s string) string {
	if t, ok := states[s]; ok {
		return t
	}
	return s
}

// FirstLine 返回命令输出的第一行；没有输出时返回错误的说明。
func FirstLine(out string, err error) string {
	if line, _, _ := strings.Cut(strings.TrimSpace(out), "\n"); line != "" {
		return line
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

// Status 是数据目录对应的开机自动运行服务的状态。
type Status struct {
	// Supported 表示可以使用 systemd 用户服务；为假时 Reason 说明原因。
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty"`
	// Name 是为该数据目录安装的服务名；未安装时为空。
	Name string `json:"name,omitempty"`
	// Enabled、Active 是 systemctl is-enabled、is-active 的输出（第一行）。
	Enabled string `json:"enabled,omitempty"`
	Active  string `json:"active,omitempty"`
	// Current 表示当前进程由该服务运行。
	Current bool `json:"current"`
	// User 是当前用户名；Linger 为 "yes"、"no"，查不到时为空。
	User   string `json:"user,omitempty"`
	Linger string `json:"linger,omitempty"`
	// DefaultTaken 表示默认名称的服务已为其他数据目录安装：再安装时须用 --name 另取名称。
	DefaultTaken bool `json:"default_taken,omitempty"`
}

// Find 查找为数据目录 dataDir（绝对路径）安装的服务及其状态。按单元文件中的 --data-dir 匹配，与服务名无关。
func Find(ctx context.Context, dataDir string) Status {
	var st Status
	if u, err := user.Current(); err == nil {
		st.User = u.Username
	}
	if runtime.GOOS != "linux" {
		st.Reason = "仅支持使用 systemd 的 Linux"
		return st
	}
	dir, err := Dir()
	if err != nil {
		st.Reason = err.Error()
		return st
	}
	if out, err := Systemctl(ctx, "show-environment"); err != nil {
		st.Reason = "无法使用 systemd 用户服务（systemctl --user：" + FirstLine(out, err) + "）"
		return st
	}
	st.Supported = true
	arg := " --data-dir " + quote(dataDir) + " "
	units, _ := filepath.Glob(filepath.Join(dir, "*.service"))
	sort.Strings(units)
	for _, p := range units {
		b, err := os.ReadFile(p)
		if err != nil || !strings.HasPrefix(string(b), Marker) {
			continue
		}
		name := strings.TrimSuffix(filepath.Base(p), ".service")
		if !strings.Contains(string(b), arg) {
			if name == DefaultName {
				st.DefaultTaken = true
			}
			continue
		}
		if st.Name == "" {
			st.Name = name
		}
	}
	if st.Name != "" {
		unit := st.Name + ".service"
		enabled, _ := Systemctl(ctx, "is-enabled", unit)
		active, _ := Systemctl(ctx, "is-active", unit)
		st.Enabled, st.Active = FirstLine(enabled, nil), FirstLine(active, nil)
		if out, err := Systemctl(ctx, "show", unit, "--property=MainPID", "--value"); err == nil && strings.TrimSpace(out) == strconv.Itoa(os.Getpid()) {
			st.Current = true
		}
	}
	if st.User != "" {
		if on, known := LingerEnabled(ctx, st.User); known {
			st.Linger = map[bool]string{true: "yes", false: "no"}[on]
		}
	}
	return st
}
