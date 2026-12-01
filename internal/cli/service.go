package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/spf13/cobra"
)

// 开机自动运行：一个 systemd 用户服务，运行 web --foreground --restore。
// 网页界面连同持续检测、流量记录、订阅刷新随之常驻；启动时恢复重启前已就绪的槽位。
// 用户服务不需要 root；要在没有人登录时也运行，需为该用户开启 linger。

// DefaultServiceName 是服务的默认名称。同一用户有多个数据目录时用 --name 另取。
const DefaultServiceName = "cc-cluster"

var serviceNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// systemctl 执行 systemctl --user，返回它的输出。测试时换成假的。
var systemctl = func(ctx context.Context, args ...string) (string, error) {
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...)
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

// lingerEnabled 报告当前用户是否开启了 linger；查不到时 known 为假。测试时换成假的。
var lingerEnabled = func(ctx context.Context, name string) (on, known bool) {
	out, err := exec.CommandContext(ctx, "loginctl", "show-user", name, "--property=Linger", "--value").Output()
	if err != nil {
		return false, false
	}
	return strings.TrimSpace(string(out)) == "yes", true
}

// unitDir 返回 systemd 用户服务的目录。
func unitDir() (string, error) {
	if d := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "systemd", "user"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("无法确定用户的 HOME，不能安装用户服务")
	}
	return filepath.Join(home, ".config", "systemd", "user"), nil
}

func unitPath(name string) (string, error) {
	dir, err := unitDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name+".service"), nil
}

// unitQuote 把一个参数写成 systemd 单元文件里的一个词。
func unitQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`)
	return `"` + r.Replace(s) + `"`
}

// unitMarker 写在单元文件的第一行：卸载时据此确认文件是本程序生成的。
const unitMarker = "# 由 cc-cluster service install 生成；卸载请执行 cc-cluster service uninstall"

// renderUnit 生成单元文件。exe 与 dataDir 须为绝对路径；port 为 0 时使用默认端口。
func renderUnit(exe, dataDir string, port int, env map[string]string) string {
	args := []string{unitQuote(exe), "--data-dir", unitQuote(dataDir), "web", "--foreground", "--restore"}
	if port > 0 {
		args = append(args, "--port", fmt.Sprint(port))
	}
	var b strings.Builder
	fmt.Fprintln(&b, unitMarker)
	fmt.Fprintln(&b, "[Unit]")
	fmt.Fprintln(&b, "Description=cc-cluster web UI, watch and slot restore")
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "[Service]")
	fmt.Fprintf(&b, "ExecStart=%s\n", strings.Join(args, " "))
	for _, k := range []string{"PATH", "DOCKER_HOST"} {
		if v := env[k]; v != "" && !strings.ContainsAny(v, "\n\r") {
			fmt.Fprintf(&b, "Environment=%s\n", unitQuote(k+"="+v))
		}
	}
	fmt.Fprintln(&b, "Restart=on-failure")
	fmt.Fprintln(&b, "RestartSec=10")
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "[Install]")
	fmt.Fprintln(&b, "WantedBy=default.target")
	return b.String()
}

func (a *app) serviceCmd() *cobra.Command {
	sub := func(use, short string, install bool, run func(ctx context.Context, name string, port int) error) *cobra.Command {
		cmd := &cobra.Command{Use: use, Short: short, Args: noArgs}
		name := cmd.Flags().String("name", DefaultServiceName, "服务名称；同一用户使用多个数据目录时，为每个目录指定不同的名称")
		port := new(int)
		if install {
			port = cmd.Flags().Int("port", 0, "网页界面监听的本机端口；默认 "+fmt.Sprint(DefaultWebPort)+"，被占用时自动改用后续的空闲端口")
		}
		cmd.RunE = func(cmd *cobra.Command, _ []string) error {
			if !serviceNameRe.MatchString(*name) {
				return fmt.Errorf("服务名称 %q 无效：仅可使用字母、数字、下划线、点和连字符", *name)
			}
			if runtime.GOOS != "linux" {
				return errors.New("service 命令仅支持使用 systemd 的 Linux；其他系统请用系统自带的方式在登录后运行 cc-cluster web --foreground --restore")
			}
			return run(cmd.Context(), *name, *port)
		}
		return cmd
	}
	return group("service", "开机自动运行网页界面并恢复槽位（systemd 用户服务）",
		sub("install", "安装并启动 systemd 用户服务：开机自动运行网页界面并恢复槽位", true, a.serviceInstall),
		sub("uninstall", "停止并移除该服务", false, func(ctx context.Context, name string, _ int) error { return a.serviceUninstall(ctx, name) }),
		sub("status", "显示该服务的状态", false, func(ctx context.Context, name string, _ int) error { return a.serviceStatus(ctx, name) }))
}

func (a *app) serviceInstall(ctx context.Context, name string, port int) error {
	if err := a.requireDataDir(); err != nil {
		return err
	}
	if _, _, err := a.open(ctx, false); err != nil {
		return err
	}
	dataDir, err := filepath.Abs(a.dataDir)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("无法确定 cc-cluster 的路径：%w", err)
	}
	if out, err := systemctl(ctx, "show-environment"); err != nil {
		return fmt.Errorf("无法使用 systemd 用户服务（systemctl --user：%s）；可改为手动运行 cc-cluster web，重启后执行 cc-cluster up", firstLine(out, err))
	}
	path, err := unitPath(name)
	if err != nil {
		return err
	}
	if b, err := os.ReadFile(path); err == nil && !strings.HasPrefix(string(b), unitMarker) {
		return fmt.Errorf("%s 已存在且不是本程序生成的；请用 --name 指定其他名称", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	unit := renderUnit(exe, dataDir, port, map[string]string{"PATH": os.Getenv("PATH"), "DOCKER_HOST": os.Getenv("DOCKER_HOST")})
	if err := os.WriteFile(path, []byte(unit), 0o644); err != nil {
		return err
	}
	// 后台已有一份网页界面时先停掉：同一数据目录只运行一个实例，之后由服务运行。
	if r, ok := runningWeb(a.dataDir); ok {
		if err := stopWeb(a.dataDir, r); err != nil {
			return err
		}
	}
	if out, err := systemctl(ctx, "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl --user daemon-reload 失败：%s", firstLine(out, err))
	}
	if out, err := systemctl(ctx, "enable", name+".service"); err != nil {
		return fmt.Errorf("启用服务失败：%s", firstLine(out, err))
	}
	if out, err := systemctl(ctx, "restart", name+".service"); err != nil {
		return fmt.Errorf("启动服务失败：%s；可执行 journalctl --user -u %s 查看日志", firstLine(out, err), name)
	}
	fmt.Fprintf(a.out, "服务 %s 已安装并启动：开机后自动运行网页界面与持续检测，并重新启动此前已就绪的槽位。\n", name)
	fmt.Fprintf(a.out, "单元文件：%s\n", path)
	fmt.Fprintf(a.out, "查看访问地址：cc-cluster web；查看日志：journalctl --user -u %s；卸载：cc-cluster service uninstall\n", name)
	a.lingerHint(ctx)
	return nil
}

// lingerHint 在没有开启 linger 时说明后果与开启的命令。
func (a *app) lingerHint(ctx context.Context) {
	u, err := user.Current()
	if err != nil {
		return
	}
	if on, known := lingerEnabled(ctx, u.Username); known && !on {
		fmt.Fprintf(a.out, "当前用户未开启 linger：开机后需该用户登录，服务才会启动。开启：sudo loginctl enable-linger %s\n", u.Username)
	}
}

func (a *app) serviceUninstall(ctx context.Context, name string) error {
	path, err := unitPath(name)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(a.out, "服务 %s 未安装。\n", name)
		return nil
	}
	if err != nil {
		return err
	}
	if !strings.HasPrefix(string(b), unitMarker) {
		return fmt.Errorf("%s 不是本程序生成的，未作改动", path)
	}
	// 停止与取消启用失败（例如此刻连不上用户的 systemd）不妨碍移除文件：下次开机它不会再启动。
	if out, err := systemctl(ctx, "disable", "--now", name+".service"); err != nil {
		fmt.Fprintf(a.errw, "停止服务时出错：%s\n", firstLine(out, err))
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	_, _ = systemctl(ctx, "daemon-reload")
	fmt.Fprintf(a.out, "服务 %s 已停止并移除，开机后不再自动运行。网页界面与持续检测已停止；槽位与网关不受影响。\n", name)
	fmt.Fprintln(a.out, "需要时执行 cc-cluster web 手动启动。")
	return nil
}

func (a *app) serviceStatus(ctx context.Context, name string) error {
	path, err := unitPath(name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(a.out, "服务 %s 未安装。安装：cc-cluster service install\n", name)
		return nil
	}
	enabled, _ := systemctl(ctx, "is-enabled", name+".service")
	active, _ := systemctl(ctx, "is-active", name+".service")
	fmt.Fprintf(a.out, "服务 %s\n开机自动运行：%s\n当前状态：%s\n", name, unitState(firstLine(enabled, nil)), unitState(firstLine(active, nil)))
	fmt.Fprintf(a.out, "单元文件：%s\n", path)
	a.lingerHint(ctx)
	return nil
}

// unitStates 是 systemctl is-enabled 与 is-active 常见输出的说明；其余的输出原样显示。
var unitStates = map[string]string{
	"enabled": "已启用", "disabled": "未启用",
	"active": "运行中", "inactive": "未运行", "activating": "启动中", "failed": "运行失败",
}

func unitState(s string) string {
	if t, ok := unitStates[s]; ok {
		return t
	}
	return orDash(s)
}

// restartService 在网页界面由本程序安装的服务运行时重启该服务，返回是否已重启。
// 供 update 在替换二进制之后调用；pid 是运行中的网页进程。
func restartService(ctx context.Context, pid int) bool {
	if runtime.GOOS != "linux" || pid <= 0 {
		return false
	}
	dir, err := unitDir()
	if err != nil {
		return false
	}
	units, _ := filepath.Glob(filepath.Join(dir, "*.service"))
	for _, p := range units {
		b, err := os.ReadFile(p)
		if err != nil || !strings.HasPrefix(string(b), unitMarker) {
			continue
		}
		unit := filepath.Base(p)
		if out, err := systemctl(ctx, "show", unit, "--property=MainPID", "--value"); err != nil || strings.TrimSpace(out) != fmt.Sprint(pid) {
			continue
		}
		_, err = systemctl(ctx, "restart", unit)
		return err == nil
	}
	return false
}

func firstLine(out string, err error) string {
	if line, _, _ := strings.Cut(strings.TrimSpace(out), "\n"); line != "" {
		return line
	}
	if err != nil {
		return err.Error()
	}
	return ""
}
