package web

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/forward"
)

func TestForwardsListAndStop(t *testing.T) {
	// 槽内的端口用本机的一个监听代替。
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
			fmt.Fprint(c, "inside")
			c.Close()
		}
	}()
	dial := func(ctx context.Context) (io.ReadWriteCloser, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp4", ln.Addr().String())
	}
	f := forwards{all: map[forwardKey]*forward.Forward{}}
	for _, k := range []forwardKey{{"a", 3000}, {"a", 8080}, {"b", 3000}} {
		fw, err := forward.Start(context.Background(), 0, dial)
		if err != nil {
			t.Fatal(err)
		}
		f.all[k] = fw
	}
	list := f.list("a")
	if len(list) != 2 || list[0].Port != 3000 || list[1].Port != 8080 || list[0].HostPort == 0 {
		t.Fatalf("应按端口列出槽位 a 的两条转发: %+v", list)
	}
	c, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", list[0].HostPort), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if b, _ := io.ReadAll(c); string(b) != "inside" {
		t.Fatalf("经转发应读到槽内端口的应答: %q", b)
	}
	c.Close()

	if n := f.stop("a", 8080); n != 1 || len(f.list("a")) != 1 {
		t.Fatalf("应只结束指定的一条: %d %+v", n, f.list("a"))
	}
	if n := f.stop("a", 0); n != 1 || len(f.list("a")) != 0 || len(f.list("b")) != 1 {
		t.Fatalf("端口为 0 时结束该槽位的全部转发，不影响别的槽位: %d", n)
	}
	if n := f.stop("a", 3000); n != 0 {
		t.Fatalf("没有可结束的转发时返回 0: %d", n)
	}
	b := f.list("b")[0].HostPort
	f.stopAll()
	if c, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", b), time.Second); err == nil {
		c.Close()
		t.Fatal("全部结束后端口不应再监听")
	}
}

func TestForwardAPIRejectsBadInput(t *testing.T) {
	srv, h := newTestServer(t)
	call := func(method, path, body string) (int, string) {
		code, _, raw := do(t, h, method, path, "127.0.0.1:7878", srv.Token(), body)
		return code, raw
	}
	if code, raw := call("GET", "/api/slots/none/forwards", ""); code != http.StatusBadRequest {
		t.Errorf("不存在的槽位应报错: %d %s", code, raw)
	}
	for _, path := range []string{"/api/slots/a/forwards/0", "/api/slots/a/forwards/x", "/api/slots/a/forwards/70000"} {
		if code, raw := call("DELETE", path, ""); code != http.StatusBadRequest || !strings.Contains(raw, "端口无效") {
			t.Errorf("%s 应以端口无效拒绝: %d %s", path, code, raw)
		}
	}
	if code, raw := call("DELETE", "/api/slots/a/forwards/3000", ""); code != http.StatusBadRequest || !strings.Contains(raw, "未在转发") {
		t.Errorf("没有这条转发时应如实说明: %d %s", code, raw)
	}
	if code, _, _ := do(t, h, "POST", "/api/slots/a/forwards", "127.0.0.1:7878", "", `{"port":3000}`); code != http.StatusUnauthorized {
		t.Errorf("没有令牌不能开启转发: %d", code)
	}
}
