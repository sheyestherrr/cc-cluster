package forward

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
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
