package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
)

func TestRing(t *testing.T) {
	r := newRing(8)
	if b, ok := r.since(0); !ok || len(b) != 0 {
		t.Fatalf("空缓冲: %q %v", b, ok)
	}
	r.write([]byte("abcde"))
	if b, _ := r.since(0); string(b) != "abcde" {
		t.Fatalf("since(0) = %q", b)
	}
	r.write([]byte("fghij")) // 共 10 个字节，保留最后 8 个
	if r.start() != 2 {
		t.Fatalf("start = %d", r.start())
	}
	if b, ok := r.since(2); !ok || string(b) != "cdefghij" {
		t.Fatalf("since(2) = %q %v", b, ok)
	}
	if b, ok := r.since(7); !ok || string(b) != "hij" {
		t.Fatalf("since(7) = %q %v", b, ok)
	}
	if _, ok := r.since(1); ok {
		t.Fatal("已被覆盖的位置应不可用")
	}
	if _, ok := r.since(11); ok {
		t.Fatal("晚于现在的位置应不可用")
	}
	r.write([]byte("0123456789xy")) // 一次写入超过缓冲的大小
	if b, ok := r.since(r.start()); !ok || string(b) != "456789xy" || r.start() != 14 {
		t.Fatalf("超长写入后: %q %v start=%d", b, ok, r.start())
	}
}

// fakeTerm 是假的终端：Emit 的内容由 Read 读出，写入的内容记下来。
type fakeTerm struct {
	pr *io.PipeReader
	pw *io.PipeWriter

	mu      sync.Mutex
	input   bytes.Buffer
	sizes   []string
	hangups []engine.TermEnd
}

func newFakeTerm() *fakeTerm {
	pr, pw := io.Pipe()
	return &fakeTerm{pr: pr, pw: pw}
}

func (f *fakeTerm) Emit(s string)              { _, _ = f.pw.Write([]byte(s)) }
func (f *fakeTerm) Read(p []byte) (int, error) { return f.pr.Read(p) }
func (f *fakeTerm) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.input.Write(p)
}
func (f *fakeTerm) Close() error { return f.pw.Close() }
func (f *fakeTerm) Resize(rows, cols int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sizes = append(f.sizes, fmt.Sprintf("%dx%d", rows, cols))
	return nil
}
func (f *fakeTerm) ExitCode() (int, bool) { return 3, true }
func (f *fakeTerm) End(how engine.TermEnd) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hangups = append(f.hangups, how)
}

func (f *fakeTerm) state() (string, []string, []engine.TermEnd) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.input.String(), append([]string(nil), f.sizes...), append([]engine.TermEnd(nil), f.hangups...)
}

// waitFor 等 cond 成立，至多 2 秒。
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待超时：%s", what)
}

func TestTerminalSocket(t *testing.T) {
	srv, _ := newTestServer(t)
	ts := httptest.NewUnstartedServer(nil)
	port := ts.Listener.Addr().(*net.TCPAddr).Port
	ts.Config.Handler = srv.Handler(port)
	ts.Start()
	defer ts.Close()
	host := fmt.Sprintf("127.0.0.1:%d", port)

	ft := newFakeTerm()
	view := termView{ID: "t1", Slot: "work", Dir: "/work", Kind: "shell", Started: time.Now()}
	if _, err := srv.terms.add(view, ft, 24, 80); err != nil {
		t.Fatal(err)
	}
	ft.Emit("hello1")
	waitFor(t, "输出进入缓冲", func() bool { return buffered(srv.terms.get("t1")) == "hello1" })

	api := func(method, path string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+path, nil)
		req.Header.Set(TokenHeader, srv.Token())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	ticket := func() string {
		code, body := api("POST", "/api/terminals/t1/ticket")
		var r struct {
			Data struct{ Ticket string } `json:"data"`
		}
		if code != 200 || json.Unmarshal([]byte(body), &r) != nil || r.Data.Ticket == "" {
			t.Fatalf("取票据: %d %s", code, body)
		}
		return r.Data.Ticket
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dial := func(tk string, from int64, origin string) (*websocket.Conn, error) {
		c, _, err := websocket.Dial(ctx, fmt.Sprintf("ws://%s/api/terminals/t1/ws?ticket=%s&from=%d", host, tk, from),
			&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
		return c, err
	}
	read := func(c *websocket.Conn) (bool, string) {
		t.Helper()
		typ, p, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("读取: %v", err)
		}
		return typ == websocket.MessageText, string(p)
	}
	self := "http://" + host

	// 列表中有这个终端。
	if code, body := api("GET", "/api/terminals"); code != 200 || !strings.Contains(body, `"id":"t1"`) {
		t.Fatalf("列表: %d %s", code, body)
	}
	// 没有令牌拿不到票据；没有票据连不上。
	if code, _, _ := do(t, srv.Handler(port), "POST", "/api/terminals/t1/ticket", host, "", ""); code != http.StatusUnauthorized {
		t.Fatalf("无令牌取票据应被拒绝，得到 %d", code)
	}
	if _, err := dial("bad", -1, self); err == nil {
		t.Fatal("无效的票据应连不上")
	}
	// 别的网页发起的连接（Origin 不同）被拒绝，票据随之作废。
	tk := ticket()
	if _, err := dial(tk, -1, "http://evil.example"); err == nil {
		t.Fatal("跨站连接应被拒绝")
	}

	// 第一次连接：回放缓冲中的全部输出。
	tk = ticket()
	c, err := dial(tk, -1, self)
	if err != nil {
		t.Fatal(err)
	}
	if text, m := read(c); !text || !strings.Contains(m, `"mode":"replay"`) || !strings.Contains(m, `"pos":0`) {
		t.Fatalf("hello: %v %s", text, m)
	}
	if text, m := read(c); text || m != "hello1" {
		t.Fatalf("回放: %v %q", text, m)
	}
	if text, m := read(c); !text || m != `{"type":"live"}` {
		t.Fatalf("live: %v %s", text, m)
	}
	// 票据只能用一次。
	if _, err := dial(tk, -1, self); err == nil {
		t.Fatal("票据重复使用应被拒绝")
	}
	// 输入、调整尺寸（相同尺寸不重复调整）、心跳。
	_ = c.Write(ctx, websocket.MessageBinary, []byte("ls\r"))
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","rows":30,"cols":100}`))
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","rows":30,"cols":100}`))
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"ping"}`))
	if text, m := read(c); !text || m != `{"type":"pong"}` {
		t.Fatalf("pong: %v %s", text, m)
	}
	waitFor(t, "输入与尺寸", func() bool {
		in, sizes, _ := ft.state()
		return in == "ls\r" && len(sizes) == 1 && sizes[0] == "30x100"
	})
	ft.Emit("out2")
	if text, m := read(c); text || m != "out2" {
		t.Fatalf("实时输出: %v %q", text, m)
	}
	_ = c.Close(websocket.StatusNormalClosure, "")
	waitFor(t, "查看端离开", func() bool { return srv.terms.get("t1").snapshot().Viewers == 0 })

	// 断开期间的输出：带着已收到的位置重新连接，只补发这一段。
	ft.Emit("while-away")
	waitFor(t, "输出进入缓冲", func() bool { return buffered(srv.terms.get("t1")) == "hello1out2while-away" })
	c, err = dial(ticket(), int64(len("hello1out2")), self)
	if err != nil {
		t.Fatal(err)
	}
	if text, m := read(c); !text || !strings.Contains(m, `"mode":"delta"`) {
		t.Fatalf("hello: %s", m)
	}
	if text, m := read(c); text || m != "while-away" {
		t.Fatalf("补发: %v %q", text, m)
	}
	read(c) // live

	// 在网页中关闭：结束其中的程序（hangup），查看端收到结束的消息，终端从列表中消失。
	if code, body := api("DELETE", "/api/terminals/t1"); code != 200 {
		t.Fatalf("关闭: %d %s", code, body)
	}
	if text, m := read(c); !text || m != `{"code":3,"type":"exit"}` {
		t.Fatalf("结束: %v %s", text, m)
	}
	_, _, hangups := ft.state()
	if len(hangups) != 1 || hangups[0] != engine.TermHangup {
		t.Fatalf("应以 hangup 结束一次: %v", hangups)
	}
	waitFor(t, "从列表中移除", func() bool { return srv.terms.get("t1") == nil })
	if code, _ := api("POST", "/api/terminals/t1/ticket"); code == 200 {
		t.Fatal("已结束的终端不应再签发票据")
	}
}

func TestTerminalEndsByItself(t *testing.T) {
	srv, _ := newTestServer(t)
	ft := newFakeTerm()
	tm, err := srv.terms.add(termView{ID: "t2", Started: time.Now()}, ft, 24, 80)
	if err != nil {
		t.Fatal(err)
	}
	v, _, _ := tm.attach(-1)
	ft.Emit("bye")
	_ = ft.pw.Close() // 程序自行结束
	var got []string
	for f := range v.out {
		got = append(got, string(f.data))
		if f.text {
			break
		}
	}
	if strings.Join(got, "|") != `bye|{"code":3,"type":"exit"}` {
		t.Fatalf("查看端收到: %q", got)
	}
	_, _, hangups := ft.state()
	if len(hangups) != 1 || hangups[0] != engine.TermCleanup {
		t.Fatalf("自行结束时只清理、不 hangup: %v", hangups)
	}
	waitFor(t, "从列表中移除", func() bool { return srv.terms.get("t2") == nil })
	// 已结束的终端不再接受查看端。
	if v, _, _ := tm.attach(-1); v != nil {
		t.Fatal("已结束的终端不应接受查看端")
	}
}

func TestTerminalLimit(t *testing.T) {
	srv, _ := newTestServer(t)
	for i := 0; i < termMax; i++ {
		if _, err := srv.terms.add(termView{ID: fmt.Sprint("t", i)}, newFakeTerm(), 24, 80); err != nil {
			t.Fatal(err)
		}
	}
	extra := newFakeTerm()
	if _, err := srv.terms.add(termView{ID: "over"}, extra, 24, 80); err != errTermFull {
		t.Fatalf("超过上限应报错: %v", err)
	}
	if _, _, h := extra.state(); len(h) != 1 || h[0] != engine.TermHangup {
		t.Fatalf("超过上限的终端应被结束: %v", h)
	}
	srv.terms.closeAll()
	if _, err := srv.terms.add(termView{ID: "late"}, newFakeTerm(), 24, 80); err == nil {
		t.Fatal("退出后不应再接受终端")
	}
}

func TestRingAt(t *testing.T) {
	r := newRingAt(8, 1000)
	if r.start() != 1000 {
		t.Fatalf("start = %d", r.start())
	}
	for _, from := range []int64{0, 999, 1001} {
		if _, ok := r.since(from); ok {
			t.Fatalf("位置 %d 应不可用", from)
		}
	}
	if b, ok := r.since(1000); !ok || len(b) != 0 {
		t.Fatalf("since(1000) = %q %v", b, ok)
	}
	r.write([]byte("abcdefghij"))
	if b, ok := r.since(r.start()); !ok || string(b) != "cdefghij" || r.start() != 1002 {
		t.Fatalf("写满后: %q %v start=%d", b, ok, r.start())
	}
}

// 网页进程退出时只断开：程序继续运行（TermDetach），查看端被断开、不收到结束的消息，此后不再接受查看端。
func TestTerminalLeave(t *testing.T) {
	srv, _ := newTestServer(t)
	ft := newFakeTerm()
	tm, err := srv.terms.add(termView{ID: "t3", Started: time.Now()}, ft, 24, 80)
	if err != nil {
		t.Fatal(err)
	}
	v, _, _ := tm.attach(-1)
	srv.terms.closeAll()
	if _, _, h := ft.state(); len(h) != 1 || h[0] != engine.TermDetach {
		t.Fatalf("应以 detach 结束一次: %v", h)
	}
	select {
	case <-v.kicked:
	case <-time.After(2 * time.Second):
		t.Fatal("查看端应被断开")
	}
	for len(v.out) > 0 {
		if f := <-v.out; f.text {
			t.Fatalf("断开时不应发送 %s", f.data)
		}
	}
	if v, _, _ := tm.attach(-1); v != nil {
		t.Fatal("断开后不应接受查看端")
	}
}

// 接管：接管结束前，票据与列表先等它；接管来的终端以回放开始（页面在上一个网页进程中收到的位置不可用），
// 登记不了时只断开。
func TestTerminalAdopt(t *testing.T) {
	srv, h := newTestServer(t)
	done := srv.terms.adopting()
	ft := newFakeTerm()
	go func() {
		time.Sleep(100 * time.Millisecond)
		if _, err := srv.terms.adopt(termView{ID: "t4", Kind: "claude", Started: time.Now()}, ft, 30, 100); err != nil {
			t.Error(err)
		}
		done()
	}()
	if code, _, body := do(t, h, "POST", "/api/terminals/t4/ticket", "127.0.0.1:7878", srv.Token(), ""); code != 200 {
		t.Fatalf("接管中取票据应等接管结束: %d %s", code, body)
	}
	if _, _, body := do(t, h, "GET", "/api/terminals", "127.0.0.1:7878", srv.Token(), ""); !strings.Contains(body, `"id":"t4"`) {
		t.Fatalf("列表: %s", body)
	}
	tm := srv.terms.get("t4")
	ft.Emit("redrawn")
	waitFor(t, "输出进入缓冲", func() bool { return buffered(tm) == "redrawn" })
	for _, from := range []int64{-1, 0, 7, 5 << 20} {
		v, hello, data := tm.attach(from)
		var m struct {
			Mode       string
			Pos        int64
			Rows, Cols int
		}
		if v == nil || json.Unmarshal(hello, &m) != nil || m.Mode != "replay" || m.Pos < time.Now().Add(-time.Minute).UnixMicro() || string(data) != "redrawn" || m.Rows != 30 {
			t.Fatalf("from=%d: %s %q", from, hello, data)
		}
		tm.detach(v)
	}
	srv.terms.closeAll()
	late := newFakeTerm()
	if _, err := srv.terms.adopt(termView{ID: "t5"}, late, 24, 80); err == nil {
		t.Fatal("退出后不应再接管终端")
	}
	if _, _, h := late.state(); len(h) != 1 || h[0] != engine.TermDetach {
		t.Fatalf("登记不了的接管终端应只断开: %v", h)
	}
}

// buffered 返回终端缓冲中的全部输出。
func buffered(t *term) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	b, _ := t.ring.since(t.ring.start())
	return string(b)
}
