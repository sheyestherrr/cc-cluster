package forward

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// tcpDialer 直接连本机的一个端口，代替 docker exec。
func tcpDialer(addr string) Dialer {
	return func(ctx context.Context) (io.ReadWriteCloser, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp4", addr)
	}
}

// echoServer 把收到的内容加上前缀发回；对方发完后关闭连接。
func echoServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				b, _ := io.ReadAll(c)
				fmt.Fprintf(c, "echo:%s", b)
			}()
		}
	}()
	return ln.Addr().String()
}

func TestForwardRelaysBothDirections(t *testing.T) {
	f, err := Start(context.Background(), 0, tcpDialer(echoServer(t)))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for i := 0; i < 3; i++ {
		c, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", f.HostPort()))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(c, "hello-%d", i)
		// 只关闭发送方向：应答仍应传回。
		_ = c.(*net.TCPConn).CloseWrite()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		b, err := io.ReadAll(c)
		c.Close()
		if err != nil || string(b) != fmt.Sprintf("echo:hello-%d", i) {
			t.Fatalf("第 %d 次应答不对: %q %v", i, b, err)
		}
	}
	if f.Conns() != 3 {
		t.Errorf("应记下 3 个连接，得到 %d", f.Conns())
	}
}

// stuckRemote 代替容器内的一端：不读取发来的内容；release 关闭后给出应答并结束。
type stuckRemote struct {
	writing, release, closed chan struct{}
	writeOnce, closeOnce     sync.Once
	replied                  bool
}

func (r *stuckRemote) Read(p []byte) (int, error) {
	select {
	case <-r.release:
	case <-r.closed:
		return 0, io.ErrClosedPipe
	}
	if r.replied {
		return 0, io.EOF
	}
	r.replied = true
	return copy(p, "reply"), nil
}

func (r *stuckRemote) Write([]byte) (int, error) {
	r.writeOnce.Do(func() { close(r.writing) })
	<-r.closed
	return 0, io.ErrClosedPipe
}

func (r *stuckRemote) Close() error {
	r.closeOnce.Do(func() { close(r.closed) })
	return nil
}

// 容器内的一端结束时，宿主一方发来的内容还没有读完：连接不应被重置，已传回的应答应完整。
func TestForwardEndsCleanlyWithUnreadClientData(t *testing.T) {
	remote := &stuckRemote{writing: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{})}
	f, err := Start(context.Background(), 0, func(context.Context) (io.ReadWriteCloser, error) { return remote, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	c, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", f.HostPort()))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	// 第一段被读走后卡在向容器内写入上；第二段留在连接的接收缓冲区里，没有人读。
	fmt.Fprint(c, "first")
	select {
	case <-remote.writing:
	case <-time.After(5 * time.Second):
		t.Fatal("第一段没有被转交")
	}
	fmt.Fprint(c, "second")
	time.Sleep(50 * time.Millisecond)
	close(remote.release)
	if b, err := io.ReadAll(c); err != nil || string(b) != "reply" {
		t.Fatalf("应答应完整传回，连接应正常结束: %q %v", b, err)
	}
}

func TestForwardClosesClientWhenDialFails(t *testing.T) {
	f, err := Start(context.Background(), 0, func(context.Context) (io.ReadWriteCloser, error) {
		return nil, errors.New("容器未运行")
	})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	c, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", f.HostPort()))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	// 对方已经发出请求（浏览器即如此）：连接应正常结束，而不是被重置。
	fmt.Fprint(c, "GET / HTTP/1.1\r\n\r\n")
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("连不上容器内的端口时应直接关闭连接: %v", err)
	}
}

func TestForwardCloseDropsConnectionsAndPort(t *testing.T) {
	// 对方一直不应答、不关闭：Close 仍应在限定时间内返回。
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	f, err := Start(context.Background(), 0, tcpDialer(ln.Addr().String()))
	if err != nil {
		t.Fatal(err)
	}
	port := f.HostPort()
	c, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprint(c, "x")
	closed := make(chan struct{})
	go func() { f.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close 没有返回")
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Error("停止转发后现有连接应断开")
	}
	if c2, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second); err == nil {
		c2.Close()
		t.Error("停止转发后端口不应再监听")
	}
	if _, err := Start(context.Background(), 70000, nil); err == nil {
		t.Error("无效的端口应被拒绝")
	}
}
