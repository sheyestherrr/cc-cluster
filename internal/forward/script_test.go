package forward

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// lineServer 读一行就应答。closeAfter 为真时应答后立即关闭连接，否则等对方先关闭。
func lineServer(t *testing.T, closeAfter bool) int {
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
				line, _ := bufio.NewReader(c).ReadString('\n')
				fmt.Fprintf(c, "reply:%s", line)
				if !closeAfter {
					_, _ = io.Copy(io.Discard, c)
				}
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// 容器内运行的脚本：这里直接在本机用 bash 运行它，连本机的端口。
func TestScript(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("未找到 bash")
	}
	dial := func(port int) Dialer {
		return commandDialer(bash, "-c", script, "forward", strconv.Itoa(port), "1")
	}
	request := func(t *testing.T, port int, halfClose bool) string {
		t.Helper()
		f, err := Start(context.Background(), 0, dial(port))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		c, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", f.HostPort()))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprint(c, "ping\n")
		if halfClose {
			_ = c.(*net.TCPConn).CloseWrite()
		}
		b, err := io.ReadAll(c)
		if err != nil {
			t.Fatalf("连接应正常结束: %q %v", b, err)
		}
		return string(b)
	}

	t.Run("端口一方先关闭", func(t *testing.T) {
		if got := request(t, lineServer(t, true), false); got != "reply:ping\n" {
			t.Errorf("应答不对: %q", got)
		}
	})
	t.Run("发送方先结束而端口一方不关闭", func(t *testing.T) {
		if got := request(t, lineServer(t, false), true); got != "reply:ping\n" {
			t.Errorf("应答不对: %q", got)
		}
	})
	t.Run("端口无人监听", func(t *testing.T) {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		ln.Close()
		if got := request(t, port, false); got != "" {
			t.Errorf("不应有应答: %q", got)
		}
	})
}
