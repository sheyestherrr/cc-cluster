package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/sheyestherrr/cc-cluster/internal/service"
	"github.com/spf13/cobra"
)

// 开机自动运行：一个 systemd 用户服务，运行 web --foreground --restore。单元文件与 systemctl 的调用见 internal/service。

// DefaultServiceName 是服务的默认名称。同一用户有多个数据目录时用 --name 另取。
const DefaultServiceName = service.DefaultName

var serviceNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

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
	if out, err := service.Systemctl(ctx, "show-environment"); err != nil {
		return fmt.Errorf("无法使用 systemd 用户服务（systemctl --user：%s）；可改为手动运行 cc-cluster web，重启后执行 cc-cluster up", firstLine(out, err))
	}
	path, err := service.Path(name)
	if err != nil {
		return err
	}
	if b, err := os.ReadFile(path); err == nil && !strings.HasPrefix(string(b), service.Marker) {
		return fmt.Errorf("%s 已存在且不是本程序生成的；请用 --name 指定其他名称", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	unit := service.Render(exe, dataDir, port, map[string]string{"PATH": os.Getenv("PATH"), "DOCKER_HOST": os.Getenv("DOCKER_HOST")})
	if err := os.WriteFile(path, []byte(unit), 0o644); err != nil {
		return err
	}
	// 后台已有一份网页界面时先停掉：同一数据目录只运行一个实例，之后由服务运行。
	if r, ok := runningWeb(a.dataDir); ok {
		if err := stopWeb(a.dataDir, r); err != nil {
			return err
		}
	}
	if out, err := service.Systemctl(ctx, "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl --user daemon-reload 失败：%s", firstLine(out, err))
	}
	if out, err := service.Systemctl(ctx, "enable", name+".service"); err != nil {
		return fmt.Errorf("启用服务失败：%s", firstLine(out, err))
	}
	if out, err := service.Systemctl(ctx, "restart", name+".service"); err != nil {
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
	if on, known := service.LingerEnabled(ctx, u.Username); known && !on {
		fmt.Fprintf(a.out, "当前用户未开启 linger：开机后需该用户登录，服务才会启动。开启：sudo loginctl enable-linger %s\n", u.Username)
	}
}

func (a *app) serviceUninstall(ctx context.Context, name string) error {
	path, err := service.Path(name)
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
	if !strings.HasPrefix(string(b), service.Marker) {
		return fmt.Errorf("%s 不是本程序生成的，未作改动", path)
	}
	// 停止与取消启用失败（例如此刻连不上用户的 systemd）不妨碍移除文件：下次开机它不会再启动。
	if out, err := service.Systemctl(ctx, "disable", "--now", name+".service"); err != nil {
		fmt.Fprintf(a.errw, "停止服务时出错：%s\n", firstLine(out, err))
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	_, _ = service.Systemctl(ctx, "daemon-reload")
	fmt.Fprintf(a.out, "服务 %s 已停止并移除，开机后不再自动运行。网页界面与持续检测已停止；槽位与网关不受影响。\n", name)
	fmt.Fprintln(a.out, "需要时执行 cc-cluster web 手动启动。")
	return nil
}

func (a *app) serviceStatus(ctx context.Context, name string) error {
	path, err := service.Path(name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(a.out, "服务 %s 未安装。安装：cc-cluster service install\n", name)
		return nil
	}
	enabled, _ := service.Systemctl(ctx, "is-enabled", name+".service")
	active, _ := service.Systemctl(ctx, "is-active", name+".service")
	fmt.Fprintf(a.out, "服务 %s\n开机自动运行：%s\n当前状态：%s\n", name, orDash(service.StateText(firstLine(enabled, nil))), orDash(service.StateText(firstLine(active, nil))))
	fmt.Fprintf(a.out, "单元文件：%s\n", path)
	a.lingerHint(ctx)
	return nil
}

// restartService 在网页界面由本程序安装的服务运行时重启该服务，返回是否已重启。
// 供 update 在替换二进制之后调用；pid 是运行中的网页进程。
func restartService(ctx context.Context, pid int) bool {
	if runtime.GOOS != "linux" || pid <= 0 {
		return false
	}
	dir, err := service.Dir()
	if err != nil {
		return false
	}
	units, _ := filepath.Glob(filepath.Join(dir, "*.service"))
	for _, p := range units {
		b, err := os.ReadFile(p)
		if err != nil || !strings.HasPrefix(string(b), service.Marker) {
			continue
		}
		unit := filepath.Base(p)
		if out, err := service.Systemctl(ctx, "show", unit, "--property=MainPID", "--value"); err != nil || strings.TrimSpace(out) != fmt.Sprint(pid) {
			continue
		}
		_, err = service.Systemctl(ctx, "restart", unit)
		return err == nil
	}
	return false
}

func firstLine(out string, err error) string { return service.FirstLine(out, err) }
