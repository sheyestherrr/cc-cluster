package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
)

// 网页终端：容器内的终端由网页进程持有，浏览器只是它的查看端。关闭页面、页面隐藏或网络中断时只是不再显示，
// 容器内的程序照常运行。重新连接时，断开期间的输出仍在缓冲中的只补发这一段；否则回放缓冲中最近的输出，
// 再由查看端请求重绘。在网页中关闭终端时，像关闭普通终端一样结束其中的程序（见 engine.EndWebTerminal）。
//
// 网页进程退出时只断开：程序由 worker 中的 dtach 继续持有，下一个网页进程启动时接管（见 engine.DetachedTerminals），
// 终端的 ID 不变，页面随之重新连接；画面由程序重绘，此前的输出不保留。worker 中没有 dtach 时，程序随网页进程退出而结束。
//
// 连接：页面先用访问令牌换一张一次性的票据，再带着票据建立 WebSocket（浏览器的 WebSocket 不能带自定义请求头）。
// 下行的终端输出是二进制帧，原样转发，不压缩；控制消息是文本帧中的 JSON。上行的键盘输入是二进制帧。

const (
	termBuffer   = 512 << 10 // 每个终端保留的最近输出
	termMax      = 16        // 同时打开的终端数上限
	termChunk    = 16 << 10  // 每次从终端读取的字节数，即一帧的上限
	viewerQueue  = 64        // 每个查看端待发送的帧数上限；满了即断开该查看端，不拖慢读取与其他查看端
	ticketTTL    = 30 * time.Second
	viewerPing   = 20 * time.Second
	writeTimeout = 10 * time.Second
	inputLimit   = 1 << 20 // 一条上行消息的上限（粘贴大段文字）
	endTimeout   = 10 * time.Second
	adoptTimeout = 15 * time.Second // 接管上一个网页进程留下的终端所用的时间上限
)

// termBackend 是终端在容器一侧的操作；测试中用假的替换。
type termBackend interface {
	io.ReadWriteCloser
	Resize(rows, cols int) error
	// ExitCode 在程序结束后返回退出码；读不到时 ok 为假。
	ExitCode() (code int, ok bool)
	// End 在终端结束时清理，方式见 engine.TermEnd。
	End(how engine.TermEnd)
}

// engineTerm 是经引擎打开的终端。
type engineTerm struct {
	*engine.Terminal
	eng *engine.Engine
}

func (t engineTerm) Read(p []byte) (int, error)  { return t.Conn.Read(p) }
func (t engineTerm) Write(p []byte) (int, error) { return t.Conn.Write(p) }
func (t engineTerm) Close() error                { return t.Conn.Close() }

func (t engineTerm) Resize(rows, cols int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return t.eng.ResizeTerminal(ctx, t.Terminal, rows, cols)
}

func (t engineTerm) ExitCode() (int, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return t.eng.TerminalExitCode(ctx, t.Terminal)
}

func (t engineTerm) End(how engine.TermEnd) {
	ctx, cancel := context.WithTimeout(context.Background(), endTimeout)
	defer cancel()
	_ = t.eng.EndWebTerminal(ctx, t.Terminal, how)
}

// termView 是接口中的一个终端。
type termView struct {
	ID      string    `json:"id"`
	Slot    string    `json:"slot"`
	Dir     string    `json:"dir"`
	Kind    string    `json:"kind"`
	Attach  string    `json:"attach,omitempty"`
	Started time.Time `json:"started"`
	Viewers int       `json:"viewers"`
}

// terminals 是网页进程持有的全部终端。
type terminals struct {
	mu      sync.Mutex
	all     map[string]*term
	tickets map[string]ticket
	closed  bool
	// ready 在没有进行接管时是关闭的（见 adopting）。
	ready chan struct{}
}

type ticket struct {
	term    string
	expires time.Time
}

func newTerminals() *terminals {
	ready := make(chan struct{})
	close(ready)
	return &terminals{all: map[string]*term{}, tickets: map[string]ticket{}, ready: ready}
}

// adopting 标记开始接管上一个网页进程留下的终端，返回接管结束时调用的函数。接管结束前，终端的列表、打开、关闭
// 与票据都先等它（见 wait）：否则网页界面刚重启时，重新连接的页面会被告知终端已结束，新打开的终端也会与接管冲突。
func (ts *terminals) adopting() (done func()) {
	ch := make(chan struct{})
	ts.mu.Lock()
	ts.ready = ch
	ts.mu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { close(ch) }) }
}

// wait 等接管结束，或 ctx 结束。
func (ts *terminals) wait(ctx context.Context) {
	ts.mu.Lock()
	ch := ts.ready
	ts.mu.Unlock()
	select {
	case <-ch:
	case <-ctx.Done():
	}
}

// full 报告是否已达上限。
func (ts *terminals) full() bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return len(ts.all) >= termMax
}

var errTermFull = fmt.Errorf("网页终端已达上限（%d 个）；请先关闭不用的终端", termMax)

// add 登记一个新打开的终端并开始转发；达到上限或网页进程正在退出时结束它并报错。
func (ts *terminals) add(v termView, be termBackend, rows, cols int) (*term, error) {
	return ts.put(v, be, rows, cols, false)
}

// adopt 登记一个接管来的终端。登记不了时只断开，不结束其中的程序。
//
// 它的输出位置从当前时间的微秒数开始计，大于页面在上一个网页进程中收到的位置（那里每微秒输出超过一个字节才会追上）：
// 页面带着旧的位置重新连接时，这个位置早于缓冲的开头，于是回放缓冲中的全部输出并请求重绘，不会按旧的位置补发。
func (ts *terminals) adopt(v termView, be termBackend, rows, cols int) (*term, error) {
	return ts.put(v, be, rows, cols, true)
}

func (ts *terminals) put(v termView, be termBackend, rows, cols int, adopted bool) (*term, error) {
	r, fail := newRing(termBuffer), engine.TermHangup
	if adopted {
		r, fail = newRingAt(termBuffer, time.Now().UnixMicro()), engine.TermDetach
	}
	t := &term{view: v, be: be, ring: r, viewers: map[*viewer]struct{}{},
		rows: rows, cols: cols, in: make(chan []byte, viewerQueue), done: make(chan struct{})}
	ts.mu.Lock()
	switch {
	case ts.closed:
		ts.mu.Unlock()
		t.end(fail)
		return nil, errors.New("网页界面正在退出")
	case len(ts.all) >= termMax:
		ts.mu.Unlock()
		t.end(fail)
		return nil, errTermFull
	case ts.all[v.ID] != nil:
		ts.mu.Unlock()
		t.end(fail)
		return nil, fmt.Errorf("终端 %s 已存在", v.ID)
	}
	ts.all[v.ID] = t
	ts.mu.Unlock()
	go t.writeLoop()
	go func() {
		t.readLoop()
		ts.mu.Lock()
		delete(ts.all, v.ID)
		ts.mu.Unlock()
	}()
	return t, nil
}

func (ts *terminals) get(id string) *term {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.all[id]
}

// list 按打开的先后列出终端。
func (ts *terminals) list() []termView {
	ts.mu.Lock()
	all := make([]*term, 0, len(ts.all))
	for _, t := range ts.all {
		all = append(all, t)
	}
	ts.mu.Unlock()
	out := make([]termView, 0, len(all))
	for _, t := range all {
		out = append(out, t.snapshot())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Started.Before(out[j].Started) })
	return out
}

// issue 为终端 id 签发一张一次性的票据。
func (ts *terminals) issue(id string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	k := hex.EncodeToString(b)
	now := time.Now()
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.all[id] == nil {
		return "", fmt.Errorf("终端 %s 不存在或已结束", id)
	}
	for k, tk := range ts.tickets {
		if now.After(tk.expires) {
			delete(ts.tickets, k)
		}
	}
	ts.tickets[k] = ticket{term: id, expires: now.Add(ticketTTL)}
	return k, nil
}

// redeem 用掉一张票据，返回它对应的终端；票据无效、过期或终端已结束时返回 nil。
func (ts *terminals) redeem(id, k string) *term {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	tk, ok := ts.tickets[k]
	delete(ts.tickets, k)
	if !ok || tk.term != id || time.Now().After(tk.expires) {
		return nil
	}
	return ts.all[id]
}

// closeAll 在网页进程退出时断开全部终端，至多等 endTimeout：程序由 dtach 继续持有，下一个网页进程启动时接管；
// worker 中没有 dtach 时程序随之结束。
func (ts *terminals) closeAll() {
	ts.mu.Lock()
	ts.closed = true
	all := make([]*term, 0, len(ts.all))
	for _, t := range ts.all {
		all = append(all, t)
	}
	ts.mu.Unlock()
	var wg sync.WaitGroup
	for _, t := range all {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t.leave()
		}()
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(endTimeout):
	}
}

// term 是一个打开的终端。
type term struct {
	view termView // 打开后不再改变
	be   termBackend

	mu         sync.Mutex
	ring       *ring
	viewers    map[*viewer]struct{}
	rows, cols int
	exit       []byte // 结束时发给查看端的消息；结束前为空
	leaving    bool   // 网页进程退出时断开（见 leave）

	in      chan []byte
	done    chan struct{}
	endOnce sync.Once
}

// frame 是发给查看端的一条消息。
type frame struct {
	text bool
	data []byte
}

// viewer 是一个查看端（一条 WebSocket 连接）。
type viewer struct {
	out      chan frame
	kicked   chan struct{}
	kickOnce sync.Once
}

func (v *viewer) kick() { v.kickOnce.Do(func() { close(v.kicked) }) }

// send 不阻塞地交给查看端；队列已满时断开它。
func (v *viewer) send(f frame) {
	select {
	case v.out <- f:
	default:
		v.kick()
	}
}

func (t *term) snapshot() termView {
	t.mu.Lock()
	defer t.mu.Unlock()
	v := t.view
	v.Viewers = len(t.viewers)
	return v
}

// end 结束终端，只执行一次，方式见 engine.TermEnd。
func (t *term) end(how engine.TermEnd) {
	t.endOnce.Do(func() {
		t.be.End(how)
		_ = t.be.Close()
	})
}

// leave 在网页进程退出时断开终端。查看端只是断开连接，不会收到结束的消息，随后重新连接到下一个网页进程。
func (t *term) leave() {
	t.mu.Lock()
	t.leaving = true
	t.mu.Unlock()
	t.end(engine.TermDetach)
}

// readLoop 把终端的输出写进缓冲并转给各查看端，直到程序结束或终端断开。
func (t *term) readLoop() {
	buf := make([]byte, termChunk)
	for {
		n, err := t.be.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			t.mu.Lock()
			t.ring.write(chunk)
			for v := range t.viewers {
				v.send(frame{data: chunk})
			}
			t.mu.Unlock()
		}
		if err != nil {
			break
		}
	}
	close(t.done)
	t.mu.Lock()
	leaving := t.leaving
	if leaving {
		for v := range t.viewers {
			v.kick()
		}
	}
	t.mu.Unlock()
	if leaving {
		return
	}
	msg := map[string]any{"type": "exit"}
	if code, ok := t.be.ExitCode(); ok {
		msg["code"] = code
	}
	t.end(engine.TermCleanup)
	b, _ := json.Marshal(msg)
	t.mu.Lock()
	t.exit = b
	for v := range t.viewers {
		v.send(frame{text: true, data: b})
	}
	t.mu.Unlock()
}

// writeLoop 把各查看端的输入依次写进终端。
func (t *term) writeLoop() {
	for {
		select {
		case p := <-t.in:
			if _, err := t.be.Write(p); err != nil {
				return
			}
		case <-t.done:
			return
		}
	}
}

func (t *term) input(ctx context.Context, p []byte) {
	select {
	case t.in <- p:
	case <-t.done:
	case <-ctx.Done():
	}
}

// resize 调整尺寸；与当前尺寸相同时不做什么。
func (t *term) resize(rows, cols int) {
	if rows < 1 || cols < 1 || rows > 1000 || cols > 1000 {
		return
	}
	t.mu.Lock()
	same := rows == t.rows && cols == t.cols
	t.rows, t.cols = rows, cols
	t.mu.Unlock()
	if !same {
		_ = t.be.Resize(rows, cols)
	}
}

// redraw 让终端中的程序重绘：把宽度改小一列再改回来，程序先后收到两次 SIGWINCH（尺寸不变时不会收到）。
func (t *term) redraw() {
	t.mu.Lock()
	rows, cols := t.rows, t.cols
	t.mu.Unlock()
	if rows < 1 || cols < 2 {
		return
	}
	_ = t.be.Resize(rows, cols-1)
	time.Sleep(50 * time.Millisecond)
	t.mu.Lock()
	rows, cols = t.rows, t.cols
	t.mu.Unlock()
	_ = t.be.Resize(rows, cols)
}

// attach 登记一个查看端，返回先要发给它的内容：from 是它已收到的输出的位置，这之后的输出仍在缓冲中时只补发这一段
// （mode 为 delta），否则发送缓冲中的全部输出（mode 为 replay，查看端须先清空画面）。在同一把锁下取出缓冲并登记，
// 之后的输出进入查看端的队列，不丢也不重复。程序已结束或终端已断开时 v 为 nil。
func (t *term) attach(from int64) (v *viewer, hello []byte, data []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.exit != nil || t.leaving {
		return nil, nil, nil
	}
	mode, pos := "delta", from
	data, ok := t.ring.since(from)
	if !ok {
		mode, pos = "replay", t.ring.start()
		data, _ = t.ring.since(pos)
	}
	hello, _ = json.Marshal(map[string]any{"type": "hello", "mode": mode, "pos": pos, "rows": t.rows, "cols": t.cols})
	v = &viewer{out: make(chan frame, viewerQueue), kicked: make(chan struct{})}
	t.viewers[v] = struct{}{}
	return v, hello, data
}

func (t *term) detach(v *viewer) {
	t.mu.Lock()
	delete(t.viewers, v)
	t.mu.Unlock()
}

// ---- 接口 ----

func (s *Server) termList(c *call) (any, error) {
	s.terms.wait(c.ctx)
	return s.terms.list(), nil
}

func (s *Server) termOpen(c *call) (any, error) {
	var in struct {
		Dir     string `json:"dir"`
		Kind    string `json:"kind"`
		Attach  string `json:"attach"`
		Install string `json:"install"`
		Rows    int    `json:"rows"`
		Cols    int    `json:"cols"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	if in.Rows < 1 || in.Cols < 1 || in.Rows > 1000 || in.Cols > 1000 {
		in.Rows, in.Cols = 24, 80
	}
	s.terms.wait(c.ctx)
	if s.terms.full() {
		return nil, errTermFull
	}
	token, err := NewToken()
	if err != nil {
		return nil, err
	}
	id := "t" + token[:11]
	t, err := c.eng.StartTerminal(c.ctx, c.id, engine.TerminalRequest{
		ID: id, Dir: in.Dir, Kind: in.Kind, Attach: in.Attach, Install: in.Install, Rows: in.Rows, Cols: in.Cols,
	})
	if err != nil {
		return nil, err
	}
	v := termView{ID: id, Slot: c.id, Dir: t.Info.Dir, Kind: in.Kind, Attach: in.Attach, Started: t.Info.Started}
	if _, err := s.terms.add(v, engineTerm{Terminal: t, eng: c.eng}, in.Rows, in.Cols); err != nil {
		return nil, err
	}
	return v, nil
}

func (s *Server) termClose(c *call) (any, error) {
	s.terms.wait(c.ctx)
	t := s.terms.get(c.id)
	if t == nil {
		return nil, fmt.Errorf("终端 %s 不存在或已结束", c.id)
	}
	t.end(engine.TermHangup)
	return nil, nil
}

func (s *Server) termTicket(c *call) (any, error) {
	s.terms.wait(c.ctx)
	k, err := s.terms.issue(c.id)
	if err != nil {
		return nil, err
	}
	return map[string]string{"ticket": k}, nil
}

// adoptTerminals 接管上一个网页进程留下的终端：列出各槽位的 worker 中仍由 dtach 持有的网页终端，重新连接，
// 至多用 adoptTimeout。结束时调用 done。
func (s *Server) adoptTerminals(ctx context.Context, open func(context.Context) (*engine.Engine, error), done func()) {
	defer done()
	ctx, cancel := context.WithTimeout(ctx, adoptTimeout)
	defer cancel()
	e, err := open(ctx)
	if err != nil {
		return
	}
	infos, err := e.DetachedTerminals(ctx)
	if err != nil {
		return
	}
	for _, info := range infos {
		if info.Rows < 1 || info.Cols < 1 || info.Rows > 1000 || info.Cols > 1000 {
			info.Rows, info.Cols = 24, 80
		}
		t, err := e.ResumeTerminal(ctx, info)
		if err != nil {
			continue
		}
		v := termView{ID: info.ID, Slot: info.Slot, Dir: info.Dir, Kind: info.Kind, Attach: info.Attach, Started: info.Started}
		_, _ = s.terms.adopt(v, engineTerm{Terminal: t, eng: e}, info.Rows, info.Cols)
	}
}

// termSocket 是查看端的 WebSocket：GET /api/terminals/{id}/ws?ticket=<票据>&from=<已收到的位置>。
// Host 已由外层核对；Origin 须与 Host 相同（websocket.Accept 默认核对），别的网页无法发起连接。
func (s *Server) termSocket(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	t := s.terms.redeem(r.PathValue("id"), q.Get("ticket"))
	if t == nil {
		http.Error(w, "票据无效或已过期，或终端已结束", http.StatusForbidden)
		return
	}
	from, err := strconv.ParseInt(q.Get("from"), 10, 64)
	if err != nil {
		from = -1
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(inputLimit)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	v, hello, data := t.attach(from)
	if v == nil {
		_ = c.Close(websocket.StatusNormalClosure, "终端已结束")
		return
	}
	defer t.detach(v)
	go t.serveInput(ctx, cancel, c, v)

	write := func(typ websocket.MessageType, p []byte) error {
		wctx, wcancel := context.WithTimeout(ctx, writeTimeout)
		defer wcancel()
		return c.Write(wctx, typ, p)
	}
	if write(websocket.MessageText, hello) != nil {
		return
	}
	for len(data) > 0 {
		n := min(len(data), termChunk)
		if write(websocket.MessageBinary, data[:n]) != nil {
			return
		}
		data = data[n:]
	}
	if write(websocket.MessageText, []byte(`{"type":"live"}`)) != nil {
		return
	}
	ping := time.NewTicker(viewerPing)
	defer ping.Stop()
	for {
		select {
		case f := <-v.out:
			typ := websocket.MessageBinary
			if f.text {
				typ = websocket.MessageText
			}
			if write(typ, f.data) != nil {
				return
			}
			if f.text && isExit(f.data) {
				_ = c.Close(websocket.StatusNormalClosure, "")
				return
			}
		case <-ping.C:
			pctx, pcancel := context.WithTimeout(ctx, writeTimeout)
			err := c.Ping(pctx)
			pcancel()
			if err != nil {
				return
			}
		case <-v.kicked:
			// 查看端处理不过来：断开它，由它重新连接后补发。
			_ = c.Close(websocket.StatusTryAgainLater, "slow")
			return
		case <-ctx.Done():
			return
		}
	}
}

// serveInput 读取查看端发来的消息：二进制帧是键盘输入，文本帧是控制消息。连接断开时取消 ctx。
func (t *term) serveInput(ctx context.Context, cancel context.CancelFunc, c *websocket.Conn, v *viewer) {
	defer cancel()
	for {
		typ, p, err := c.Read(ctx)
		if err != nil {
			return
		}
		if typ == websocket.MessageBinary {
			if len(p) > 0 {
				t.input(ctx, p)
			}
			continue
		}
		var m struct {
			Type string `json:"type"`
			Rows int    `json:"rows"`
			Cols int    `json:"cols"`
		}
		if json.Unmarshal(p, &m) != nil {
			continue
		}
		switch m.Type {
		case "resize":
			t.resize(m.Rows, m.Cols)
		case "redraw":
			go t.redraw()
		case "ping":
			v.send(frame{text: true, data: []byte(`{"type":"pong"}`)})
		}
	}
}

func isExit(b []byte) bool {
	var m struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(b, &m) == nil && m.Type == "exit"
}

// ---- 环形缓冲 ----

// ring 保留最近写入的 size 个字节，按自开始以来的位置读取。
type ring struct {
	b     []byte
	n     int64 // 下一个字节的位置
	first int64 // 第一个字节的位置
}

func newRing(size int) *ring { return &ring{b: make([]byte, size)} }

// newRingAt 返回位置从 base 开始计的缓冲。
func newRingAt(size int, base int64) *ring { return &ring{b: make([]byte, size), n: base, first: base} }

func (r *ring) write(p []byte) {
	size := int64(len(r.b))
	if int64(len(p)) > size {
		r.n += int64(len(p)) - size
		p = p[int64(len(p))-size:]
	}
	for len(p) > 0 {
		k := copy(r.b[r.n%size:], p)
		p = p[k:]
		r.n += int64(k)
	}
}

// start 是缓冲中最早一个字节的位置。
func (r *ring) start() int64 { return max(r.first, r.n-int64(len(r.b))) }

// since 返回从位置 from 到现在的输出；from 早于缓冲中最早的字节或晚于现在时 ok 为假。
func (r *ring) since(from int64) ([]byte, bool) {
	if from < r.start() || from > r.n {
		return nil, false
	}
	size := int64(len(r.b))
	out := make([]byte, r.n-from)
	for i := from; i < r.n; {
		off := i % size
		k := copy(out[i-from:], r.b[off:min(size, off+r.n-i)])
		i += int64(k)
	}
	return out, true
}
