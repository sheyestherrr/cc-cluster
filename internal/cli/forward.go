package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
	"github.com/sheyestherrr/cc-cluster/internal/forward"
)

// parseForwardPorts 解析 "<槽内端口>[:<宿主端口>]"；宿主端口省略时与槽内端口相同。
func parseForwardPorts(s string) (inside, host int, err error) {
	a, b, both := strings.Cut(s, ":")
	port := func(v string) (int, error) {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 {
			return 0, fmt.Errorf("端口 %q 无效：须为 1 至 65535 的整数", v)
		}
		return n, nil
	}
	if inside, err = port(a); err != nil {
		return 0, 0, err
	}
	host = inside
	if both {
		if host, err = port(b); err != nil {
			return 0, 0, err
		}
	}
	return inside, host, nil
}

// forwardCmd 把宿主回环地址上的端口转发到槽内的回环端口，直到收到中断信号。
func (a *app) forwardCmd() *cobra.Command {
	return noTimeout(&cobra.Command{
		Use:               "forward <槽位> <槽内端口>[:<宿主端口>]",
		Short:             "将宿主 127.0.0.1 上的端口转发到槽内的 127.0.0.1（用于访问槽内的开发服务器或登录回调）",
		Args:              exactArgs(2),
		ValidArgsFunction: a.completeArgs(objSlot),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, id := cmd.Context(), args[0]
			inside, host, err := parseForwardPorts(args[1])
			if err != nil {
				return err
			}
			eng, _, err := a.open(ctx, true)
			if err != nil {
				return err
			}
			status, err := eng.SlotStatus(ctx, id)
			if err != nil {
				return err
			}
			if status.State == engine.StateAbsent || status.State == engine.StateStopped {
				return fmt.Errorf("槽位 %s 的 worker 未运行；请先执行 slot up %s", id, id)
			}
			docker, err := exec.LookPath("docker")
			if err != nil {
				return errors.New("端口转发需要 docker 命令行工具，PATH 中未找到")
			}
			if err := forward.Check(ctx, docker, eng.WorkerContainer(id)); err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
			defer stop()
			f, err := forward.Start(ctx, host, forward.ExecDialer(docker, eng.WorkerContainer(id), inside))
			if err != nil {
				if host == inside {
					return fmt.Errorf("%w；可另选宿主端口：cc-cluster forward %s %d:<宿主端口>", err, id, inside)
				}
				return err
			}
			fmt.Fprintf(a.out, "已将 127.0.0.1:%d 转发到槽位 %s 内的 127.0.0.1:%d。按 Ctrl-C 停止。\n", f.HostPort(), id, inside)
			fmt.Fprintf(a.out, "仅监听本机地址；槽位的出口不受影响。从其他机器访问时请先建立 SSH 端口转发：ssh -L %d:127.0.0.1:%d <本机地址>\n", f.HostPort(), f.HostPort())
			<-ctx.Done()
			f.Close()
			fmt.Fprintf(a.out, "已停止转发（共 %d 个连接）。\n", f.Conns())
			return nil
		},
	})
}
