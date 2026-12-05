//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/sheyestherrr/cc-cluster/internal/web"
)

// webTest 以 Serve 运行网页界面（与 cc-cluster web 相同），并经 WebSocket 使用其中的网页终端。
// 失败时报告给 e.t（当前的子测试）。
type webTest struct {
	e   *env
	ctx context.Context
}

// webRunning 是一个运行中的网页界面；stop 使它像 web stop 一样退出。
type webRunning struct {
	srv  *web.Server
	port int
	stop func()
}

// termViewer 是网页终端的一个查看端；out 中是收到的输出，回放、结束与连接关闭分别记为 <replay>、<exit>、<closed>。
type termViewer struct {
	ws  *websocket.Conn
	out strings.Builder
}

func (w *webTest) start() webRunning {
	t := w.e.t
	t.Helper()
	srv, err := web.New(web.Options{DataDir: w.e.st.Dir(), Version: "e2e", NoWatch: true, NoSample: true, NoUpdateCheck: true})
	must(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	ctx, cancel := context.WithCancel(w.e.ctx)
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ctx, ln) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-served:
				must(t, err)
			case <-time.After(30 * time.Second):
				t.Fatal("网页界面没有退出")
			}
		})
	}
	t.Cleanup(stop)
	return webRunning{srv: srv, port: ln.Addr().(*net.TCPAddr).Port, stop: stop}
}

func (w *webTest) call(r webRunning, method, path, body string) (int, string) {
	t := w.e.t
	t.Helper()
	req, _ := http.NewRequestWithContext(w.ctx, method, fmt.Sprintf("http://127.0.0.1:%d%s", r.port, path), strings.NewReader(body))
	req.Header.Set(web.TokenHeader, r.srv.Token())
	resp, err := http.DefaultClient.Do(req)
	must(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// open 在槽位中打开一个运行登录 shell 的网页终端（30 行 100 列），返回它的 ID 与目录。
func (w *webTest) open(r webRunning, slot string) (id, dir string) {
	t := w.e.t
	t.Helper()
	var opened struct {
		Data struct{ ID, Dir string } `json:"data"`
	}
	code, body := w.call(r, "POST", "/api/slots/"+slot+"/terminals", `{"kind":"shell","rows":30,"cols":100}`)
	if code != 200 || json.Unmarshal([]byte(body), &opened) != nil || opened.Data.ID == "" {
		t.Fatalf("打开终端: %d %s", code, body)
	}
	return opened.Data.ID, opened.Data.Dir
}

// listed 报告网页界面的终端列表中是否有终端 id。
func (w *webTest) listed(r webRunning, id string) bool {
	_, body := w.call(r, "GET", "/api/terminals", "")
	return strings.Contains(body, `"id":"`+id+`"`)
}

// connect 取票据并建立 WebSocket；from 是已收到的位置。
func (w *webTest) connect(r webRunning, id string, from int64) *termViewer {
	t := w.e.t
	t.Helper()
	var tk struct {
		Data struct{ Ticket string } `json:"data"`
	}
	code, body := w.call(r, "POST", "/api/terminals/"+id+"/ticket", "")
	if code != 200 || json.Unmarshal([]byte(body), &tk) != nil {
		t.Fatalf("取票据: %d %s", code, body)
	}
	ws, _, err := websocket.Dial(w.ctx, fmt.Sprintf("ws://127.0.0.1:%d/api/terminals/%s/ws?ticket=%s&from=%d", r.port, id, tk.Data.Ticket, from),
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {fmt.Sprintf("http://127.0.0.1:%d", r.port)}}})
	must(t, err)
	t.Cleanup(func() { _ = ws.CloseNow() })
	return &termViewer{ws: ws}
}

// readUntil 读取，直到收到的内容与 pattern 相符。
func (w *webTest) readUntil(v *termViewer, what, pattern string) {
	t := w.e.t
	t.Helper()
	re := regexp.MustCompile(pattern)
	for !re.MatchString(v.out.String()) {
		if strings.HasSuffix(v.out.String(), "<closed>") {
			t.Fatalf("%s：连接已关闭，已收到 %q", what, truncateForLog(v.out.String()))
		}
		typ, p, err := v.ws.Read(w.ctx)
		switch {
		case err != nil:
			v.out.WriteString("<closed>")
		case typ == websocket.MessageBinary:
			v.out.Write(p)
		default:
			var m struct{ Type, Mode string }
			_ = json.Unmarshal(p, &m)
			if m.Type == "exit" {
				v.out.WriteString("<exit>")
			} else if m.Type == "hello" && m.Mode == "replay" {
				v.out.WriteString("<replay>")
			}
		}
	}
}

func (w *webTest) input(v *termViewer, s string) {
	must(w.e.t, v.ws.Write(w.ctx, websocket.MessageBinary, []byte(s)))
}

// alive 报告槽位中这些进程是否在运行，例如“alive gone ”。
func (w *webTest) alive(slot string, pids ...string) string {
	return w.e.wsh(slot, "for p in "+strings.Join(pids, " ")+"; do kill -0 $p 2>/dev/null && echo alive || echo gone; done | tr '\\n' ' '")
}
