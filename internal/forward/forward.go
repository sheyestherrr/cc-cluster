// Package forward 把宿主回环地址上的一个端口转发到容器内的回环端口。
//
// worker 没有任何网络入口：槽内启动的开发服务器、需要浏览器回调到 localhost 的登录流程，
// 从宿主都访问不到。这里不改 worker 的网络，每个连接经一次 docker exec 接到容器内的
// 127.0.0.1:<端口>；只多了“宿主进入槽内”这一个方向，监听只在宿主的回环地址上。
package forward

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"
)

// script 在容器内把标准输入输出接到本机的一个 TCP 端口。用 bash 自带的 /dev/tcp，不要求镜像里有 nc 或 socat。
// 连接不上时以 3 退出。端口一方关闭连接时立即结束；只是标准输入结束时继续传回应答，
// 至多再等 halfCloseWait 秒（bash 不能只关闭连接的写方向，对端可能一直不关闭）。
//
// 计时由读标准输入的一方在读完之后自己开始，主进程只按 PID 等读端口的一方。不用 wait -n 等“任一方结束”：
// 一方在 wait -n 之前就已结束并被 shell 回收时，wait -n 不再返回（bash 4.4 与 5.2 都是这样），
// 应答传完了连接也不结束。后台命令的标准输入默认是 /dev/null，所以读标准输入的一组要写明 <&0。
const script = `exec 3<>"/dev/tcp/127.0.0.1/$1" || exit 3
cat <&3 & down=$!
{ cat >&3 2>/dev/null; exec 3>&-; sleep "$2"; kill "$down"; } <&0 >/dev/null 2>&1 & up=$!
wait "$down"
kill "$up" 2>/dev/null
exit 0`

// halfCloseWait 是标准输入结束后继续等待应答的秒数。
const halfCloseWait = 300

// Dialer 建立一条到容器内端口的连接：写入的内容送到该端口，读出的是它的应答。
type Dialer func(ctx context.Context) (io.ReadWriteCloser, error)

// Check 确认容器内有 bash：转发靠它的 /dev/tcp 连接端口。docker 是 docker 命令行的路径。
// 没有时 docker exec 会把报错写到输出里，先查一次，免得它被当作应答转给客户端。
func Check(ctx context.Context, docker, container string) error {
	if err := exec.CommandContext(ctx, docker, "exec", container, "bash", "-c", "exit 0").Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("容器 %s 中无法运行 bash，不能转发端口（worker 镜像须包含 bash，容器须在运行）", container)
	}
	return nil
}

// ExecDialer 返回经 docker exec 连接容器内端口的 Dialer。docker 是 docker 命令行的路径。
func ExecDialer(docker, container string, port int) Dialer {
	return commandDialer(docker, "exec", "-i", container, "bash", "-c", script, "forward", fmt.Sprint(port), fmt.Sprint(halfCloseWait))
}

// commandDialer 返回以一条命令的标准输入输出作为连接的 Dialer。
func commandDialer(name string, args ...string) Dialer {
	return func(ctx context.Context) (io.ReadWriteCloser, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		in, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return &execConn{cmd: cmd, in: in, out: out}, nil
	}
}

type execConn struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  io.ReadCloser
	once sync.Once
}

func (c *execConn) Read(p []byte) (int, error)  { return c.out.Read(p) }
func (c *execConn) Write(p []byte) (int, error) { return c.in.Write(p) }

// CloseWrite 表示这一方向已经发完；容器内的一端读到结尾。
func (c *execConn) CloseWrite() error { return c.in.Close() }

func (c *execConn) Close() error {
	c.once.Do(func() {
		_ = c.in.Close()
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		_ = c.cmd.Wait()
	})
	return nil
}

// Forward 是一条进行中的转发。
type Forward struct {
	ln     net.Listener
	dial   Dialer
	cancel context.CancelFunc
	wg     sync.WaitGroup
	conns  atomic.Int64
}

// Start 在宿主的 127.0.0.1:hostPort 上监听并开始转发；hostPort 为 0 时由系统分配。
// ctx 结束或调用 Close 时停止。
func Start(ctx context.Context, hostPort int, dial Dialer) (*Forward, error) {
	if hostPort < 0 || hostPort > 65535 {
		return nil, fmt.Errorf("端口 %d 无效", hostPort)
	}
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", hostPort))
	if err != nil {
		return nil, fmt.Errorf("监听 127.0.0.1:%d 失败：%w", hostPort, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	f := &Forward{ln: ln, dial: dial, cancel: cancel}
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		<-ctx.Done()
		_ = ln.Close()
	}()
	f.wg.Add(1)
	go f.accept(ctx)
	return f, nil
}

// HostPort 返回宿主上监听的端口。
func (f *Forward) HostPort() int { return f.ln.Addr().(*net.TCPAddr).Port }

// Conns 返回至今接受过的连接数。
func (f *Forward) Conns() int64 { return f.conns.Load() }

// Close 停止监听并断开现有的连接，等它们结束后返回。
func (f *Forward) Close() {
	f.cancel()
	f.wg.Wait()
}

func (f *Forward) accept(ctx context.Context) {
	defer f.wg.Done()
	for {
		c, err := f.ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		f.conns.Add(1)
		f.wg.Add(1)
		go func() {
			defer f.wg.Done()
			f.serve(ctx, c)
		}()
	}
}

// serve 在一条宿主连接与容器内的端口之间来回转交数据，任何一方结束或 ctx 结束时收尾。
func (f *Forward) serve(ctx context.Context, c net.Conn) {
	defer c.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// ctx 结束时打断阻塞着的读写。
	defer context.AfterFunc(ctx, func() { _ = c.Close() })()
	remote, err := f.dial(ctx)
	if err != nil {
		linger(c)
		return
	}
	defer remote.Close()
	defer context.AfterFunc(ctx, func() { _ = remote.Close() })()
	up, down := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(up)
		_, _ = io.Copy(remote, c)
		// 宿主一方发完了：告诉容器内的一端，应答仍可继续传回。
		if cw, ok := remote.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
	}()
	go func() {
		defer close(down)
		_, _ = io.Copy(c, remote)
	}()
	// 容器内的一端结束就整体结束；只是宿主一方发完时，等应答传完。
	select {
	case <-down:
	case <-up:
		select {
		case <-down:
		case <-ctx.Done():
			return
		}
	}
	// 容器内的一端已经结束：停止转交（仍在写入的一方随之返回），再结束宿主一方的连接。
	_ = remote.Close()
	linger(c)
}

// lingerWait 是容器内的一端结束后，等待宿主一方关闭连接的最长时间。
const lingerWait = 2 * time.Second

// linger 结束一条宿主连接：先只关闭发送方向，读完对方已发出和仍在发送的内容，
// 对方关闭或超过 lingerWait 后返回，由调用方关闭连接。
// 连接上还有未读的内容时直接关闭，内核会以 RST 代替正常的结束，对方可能读不到已经传回的应答。
func linger(c net.Conn) {
	cw, ok := c.(interface{ CloseWrite() error })
	if !ok || cw.CloseWrite() != nil {
		return
	}
	_ = c.SetReadDeadline(time.Now().Add(lingerWait))
	_, _ = io.Copy(io.Discard, c)
}
