// Package web 提供 cc-cluster 的网页界面：一个只监听本机的 HTTP 服务，
// 由嵌入在二进制里的前端（web/ 目录的构建产物）和一组 JSON 接口组成。
//
// 接口与命令行做的是同一件事，都经 internal/engine；每个请求各自打开数据目录，
// 互斥仍由数据目录的锁保证，所以网页和命令行可以同时使用。
package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
	"github.com/sheyestherrr/cc-cluster/internal/engine"
	"github.com/sheyestherrr/cc-cluster/internal/forward"
	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
	"github.com/sheyestherrr/cc-cluster/internal/subscription"
	"github.com/sheyestherrr/cc-cluster/internal/update"
)

// dist 是前端的构建产物。仓库里只有一个占位文件，执行 make web 之后才有真正的页面；
// 发布版在构建二进制之前先构建前端。
//
//go:embed all:dist
var distFS embed.FS

// HasUI 报告这个二进制里是否带有前端页面。
func HasUI() bool {
	_, err := fs.Stat(distFS, "dist/index.html")
	return err == nil
}

// TokenHeader 是携带访问令牌的请求头。浏览器的跨站请求带不上自定义请求头，
// 所以它同时挡住了别的网页对本机接口的调用。
const TokenHeader = "X-CC-Token"

// opTimeout 是单个接口请求的时限；启动槽位要拉起网关并做几轮探测。
const opTimeout = 10 * time.Minute

// Options 是网页服务的设置。
type Options struct {
	DataDir string
	Version string
	// Assets 替换嵌入的前端，测试用。
	Assets fs.FS
	// NoWatch 关闭服务运行期间的持续检测；WatchInterval 是它的间隔，0 用默认值。
	NoWatch       bool
	WatchInterval time.Duration
	// NoSample 关闭服务运行期间对各槽位流量与连接的采样，测试用。
	NoSample bool
	// Token 是访问令牌；为空时生成一个只在这一次运行里有效的。
	Token string
	// NoUpdateCheck 为真时不自己去查新版本，只有使用者在页面上点了才查。
	NoUpdateCheck bool
	// UpdateClient 替换访问发布页的客户端，测试用。
	UpdateClient *update.Client
}

// Server 是网页服务。
type Server struct {
	opt    Options
	token  string
	assets fs.FS
	// traffic 是采样循环在内存里的状态：各槽位此刻的速率与连接。
	traffic *engine.Traffic
	// sessions 是后台会话状态读取在内存里的记录：各槽位等待确认的后台会话数。
	sessions *engine.SessionWatch
	// upd 是版本检查在内存里的结果。
	upd updater
	// fwd 是进行中的端口转发；ctx 是服务运行期间有效的 context，转发随它结束。
	fwd forwards
	// terms 是网页进程持有的终端，见 terminal.go。
	terms *terminals
	// exports 是导出下载的票据，见 export.go。
	exports exportTickets
	ctx     atomic.Pointer[context.Context]
}

// New 创建网页服务。没有给访问令牌时生成一个。
func New(opt Options) (*Server, error) {
	token := opt.Token
	if token == "" {
		var err error
		if token, err = NewToken(); err != nil {
			return nil, err
		}
	}
	s := &Server{opt: opt, token: token, assets: opt.Assets, traffic: engine.NewTraffic(), sessions: engine.NewSessionWatch(), terms: newTerminals()}
	s.fwd.all = map[forwardKey]*forward.Forward{}
	if s.assets == nil {
		sub, err := fs.Sub(distFS, "dist")
		if err != nil {
			return nil, err
		}
		s.assets = sub
	}
	return s, nil
}

// NewToken 生成一个访问令牌：32 个十六进制字符。
func NewToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Token 返回访问令牌。它只应出现在打印给用户的地址里（放在 # 之后，不会发给服务器）。
func (s *Server) Token() string { return s.token }

// Serve 在 ln 上提供服务，直到 ctx 结束。ln 必须监听在回环地址上。
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || !addr.IP.IsLoopback() {
		return errors.New("网页界面仅可监听本机回环地址")
	}
	s.ctx.Store(&ctx)
	defer s.fwd.stopAll()
	// 退出时断开网页终端：程序由 worker 中的 dtach 继续持有，下次启动时接管（见 terminal.go）。
	defer s.terms.closeAll()
	srv := &http.Server{Handler: s.Handler(addr.Port), ReadHeaderTimeout: 10 * time.Second}
	open := func(ctx context.Context) (*engine.Engine, error) {
		st, err := store.Open(s.opt.DataDir)
		if err != nil {
			return nil, err
		}
		dk, err := dockerapi.New(ctx, "")
		if err != nil {
			return nil, err
		}
		return engine.New(st, dk, io.Discard)
	}
	// 接管上一次运行时留下的网页终端。
	go s.adoptTerminals(ctx, open, s.terms.adopting())
	// 网页开着的时候顺带做持续检测：隔一段时间看一眼各槽的连通性与出口，出口变了就断网保持。
	// 同时读取后台会话的状态：转为等待确认或结束时发通知；槽位接线后在后台自检一次。
	if !s.opt.NoWatch {
		go engine.Watch(ctx, s.opt.WatchInterval, open)
		go engine.SessionLoop(ctx, s.sessions, 0, open)
		go engine.CheckLoop(ctx, 0, open)
	}
	// 没有浏览器开着页面时也按时查看新版本，有新版本时发通知。
	go s.notifyUpdateLoop(ctx)
	// 也顺带采样各槽位的流量与连接：界面上的实时数和历史趋势都从这里来。
	sampled := make(chan struct{})
	if s.opt.NoSample {
		close(sampled)
	} else {
		go func() {
			defer close(sampled)
			engine.SampleLoop(ctx, s.traffic, 0, open)
		}()
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = srv.Shutdown(sctx)
		case <-done:
		}
	}()
	err := srv.Serve(ln)
	close(done)
	if ctx.Err() != nil {
		// 等采样循环把还没落盘的那一段写完；等不到也不要紧，下次启动时按计数补上。
		select {
		case <-sampled:
		case <-time.After(3 * time.Second):
		}
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Handler 返回 HTTP 处理器。port 是监听端口，用来核对 Host 头。
func (s *Server) Handler(port int) http.Handler {
	mux := http.NewServeMux()
	api := func(pattern string, withDocker bool, fn func(*call) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { s.serveAPI(w, r, withDocker, fn) })
	}
	api("GET /api/state", false, s.state)
	api("GET /api/doctor", true, func(c *call) (any, error) { return checks(c.eng.Doctor(c.ctx)), nil })
	api("GET /api/ops", false, s.ops)
	api("GET /api/update", false, s.updateInfo)
	api("GET /api/service", false, s.serviceInfo)
	api("GET /api/notify", false, s.notifyList)
	api("POST /api/notify", false, s.notifyAdd)
	api("POST /api/notify/{id}", false, s.notifyUpdate)
	api("DELETE /api/notify/{id}", false, func(c *call) (any, error) { return nil, c.eng.RemoveNotifier(c.id) })
	api("POST /api/notify/{id}/test", false, func(c *call) (any, error) { return nil, c.eng.TestNotifier(c.ctx, c.id) })
	api("POST /api/settings/notify-rounds", false, s.notifyRounds)
	api("POST /api/settings/exit-report", false, func(c *call) (any, error) {
		var in struct {
			Auto bool `json:"auto"`
		}
		if err := c.body(&in); err != nil {
			return nil, err
		}
		return nil, c.eng.SetExitReportAuto(in.Auto)
	})
	api("POST /api/settings/auto-check", false, func(c *call) (any, error) {
		var in struct {
			Auto bool `json:"auto"`
		}
		if err := c.body(&in); err != nil {
			return nil, err
		}
		return nil, c.eng.SetAutoCheck(in.Auto)
	})
	api("POST /api/settings/sub-test", false, func(c *call) (any, error) {
		var in struct {
			Minutes int `json:"minutes"`
		}
		if err := c.body(&in); err != nil {
			return nil, err
		}
		return nil, c.eng.SetSubTestEvery(time.Duration(in.Minutes) * time.Minute)
	})
	api("POST /api/settings/images", false, func(c *call) (any, error) {
		var in struct {
			GatewayImage string `json:"gateway_image"`
			WorkerImage  string `json:"worker_image"`
		}
		if err := c.body(&in); err != nil {
			return nil, err
		}
		return nil, c.eng.SetImages(in.GatewayImage, in.WorkerImage)
	})
	api("GET /api/images/old", true, func(c *call) (any, error) {
		old, notes, err := c.eng.OldImages(c.ctx)
		if err != nil {
			return nil, err
		}
		out := make([]map[string]any, len(old))
		for i, o := range old {
			out[i] = map[string]any{"ref": o.Ref, "size": o.Size, "created": o.Created}
		}
		return map[string]any{"images": out, "notes": orEmpty(notes)}, nil
	})
	api("POST /api/images/prune", true, func(c *call) (any, error) {
		var in struct {
			Refs []string `json:"refs"`
		}
		if err := c.body(&in); err != nil {
			return nil, err
		}
		removed, err := c.eng.PruneImages(c.ctx, in.Refs)
		if err != nil {
			return nil, err
		}
		return map[string]any{"removed": orEmpty(removed)}, nil
	})

	// 备注：四类对象同一种写法，note 为空表示清掉。
	for kind, prefix := range map[string]string{
		engine.KindSub: "subs", engine.KindNode: "nodes", engine.KindGateway: "gateways", engine.KindSlot: "slots",
	} {
		api("POST /api/"+prefix+"/{id}/note", false, func(c *call) (any, error) {
			var in struct {
				Note string `json:"note"`
			}
			if err := c.body(&in); err != nil {
				return nil, err
			}
			return nil, c.eng.SetNote(kind, c.id, in.Note)
		})
	}

	api("POST /api/subs", false, s.subAdd)
	api("GET /api/subs/{id}/nodes", false, s.subNodes)
	// 刷新与修改来源后，已更新的节点正在使用时引擎按需连接 Docker（为槽位撤线、重新应用网关）。
	api("POST /api/subs/{id}/refresh", false, func(c *call) (any, error) { return refreshView(c.eng.SubRefresh(c.ctx, c.id)) })
	api("GET /api/subs/{id}/source", false, s.subSource)
	api("POST /api/subs/{id}/source", false, s.subSet)
	api("POST /api/subs/{id}/every", false, func(c *call) (any, error) {
		var in struct {
			Minutes int `json:"minutes"`
		}
		if err := c.body(&in); err != nil {
			return nil, err
		}
		if in.Minutes < 0 {
			return nil, errors.New("间隔不能为负数")
		}
		return nil, c.eng.SubSetEvery(c.id, time.Duration(in.Minutes)*time.Minute)
	})
	api("POST /api/subs/{id}/enabled", false, func(c *call) (any, error) {
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if err := c.body(&in); err != nil {
			return nil, err
		}
		return nil, c.eng.SubSetEnabled(c.id, in.Enabled)
	})
	api("POST /api/subs/{id}/test", true, s.subTest)
	api("POST /api/subs/{id}/speed", true, s.subSpeed)
	api("GET /api/subs/{id}/exit", false, s.subExit)
	api("POST /api/subs/{id}/exit", true, s.subEvaluateExit)
	api("DELETE /api/subs/{id}", false, func(c *call) (any, error) { return nil, c.eng.SubRemove(c.id) })
	api("GET /api/pool", false, s.pool)

	api("POST /api/nodes", false, s.nodeAdd)
	api("GET /api/nodes/lines", false, func(c *call) (any, error) {
		res, err := c.eng.TransitLines(c.r.URL.Query().Get("landing"))
		if err != nil {
			return nil, err
		}
		return c.delays(res)
	})
	api("POST /api/nodes/lines", true, s.transitTest)
	api("POST /api/nodes/{id}/resolve", false, func(c *call) (any, error) {
		ip, err := c.eng.ResolveNode(c.ctx, c.id)
		return map[string]string{"connect_ipv4": ip}, err
	})
	api("POST /api/nodes/{id}/report", true, func(c *call) (any, error) { return c.eng.RefreshExitReport(c.ctx, c.id) })
	api("POST /api/nodes/{id}/config", false, s.nodeSet)
	api("DELETE /api/nodes/{id}", false, func(c *call) (any, error) { return nil, c.eng.RemoveNode(c.id) })

	api("POST /api/gateways", false, s.gatewayAdd)
	api("POST /api/gateways/{id}/up", true, func(c *call) (any, error) { return nil, c.eng.GatewayUp(c.ctx, c.id) })
	api("POST /api/gateways/{id}/down", true, func(c *call) (any, error) {
		var in struct {
			Force bool `json:"force"`
		}
		if err := c.body(&in); err != nil {
			return nil, err
		}
		return nil, c.eng.GatewayDown(c.ctx, c.id, in.Force)
	})
	api("POST /api/gateways/{id}/transits", true, func(c *call) (any, error) {
		var in struct {
			Transits  []string `json:"transits"`
			SkipCheck bool     `json:"skip_check"`
		}
		if err := c.body(&in); err != nil {
			return nil, err
		}
		res, err := c.eng.SetGatewayTransits(c.ctx, c.id, in.Transits, engine.TransitOptions{SkipChainCheck: in.SkipCheck})
		if err != nil {
			return nil, err
		}
		return transitChange(res), nil
	})
	// 去掉中转，改为不经中转。
	api("DELETE /api/gateways/{id}/transits", true, func(c *call) (any, error) {
		res, err := c.eng.UnsetGatewayTransit(c.ctx, c.id, engine.TransitOptions{SkipChainCheck: c.r.URL.Query().Get("skip_check") == "1"})
		if err != nil {
			return nil, err
		}
		return transitChange(res), nil
	})
	api("DELETE /api/gateways/{id}", true, func(c *call) (any, error) { return nil, c.eng.RemoveGateway(c.ctx, c.id) })

	api("POST /api/slots", false, s.slotAdd)
	api("POST /api/slots/{id}/up", true, s.slotUp)
	api("POST /api/slots/{id}/stop", true, func(c *call) (any, error) {
		err := c.eng.SlotStop(c.ctx, c.id)
		if err == nil {
			s.fwd.stop(c.id, 0)
		}
		return nil, err
	})
	api("POST /api/slots/{id}/hold", true, func(c *call) (any, error) {
		var in struct {
			Reason string `json:"reason"`
		}
		if err := c.body(&in); err != nil {
			return nil, err
		}
		return nil, c.eng.SlotHold(c.ctx, c.id, in.Reason)
	})
	api("POST /api/slots/{id}/release", false, func(c *call) (any, error) { return nil, c.eng.SlotRelease(c.id) })
	api("DELETE /api/slots/{id}", true, func(c *call) (any, error) {
		err := c.eng.SlotRemove(c.ctx, c.id, c.r.URL.Query().Get("purge") == "1")
		if err == nil {
			s.fwd.stop(c.id, 0)
		}
		return nil, err
	})

	// 端口转发：宿主 127.0.0.1 上的端口接到槽内的 127.0.0.1，存在于本进程内。
	api("POST /api/slots/{id}/config", true, s.slotSet)
	api("POST /api/slots/{id}/mounts", false, func(c *call) (any, error) {
		var in struct {
			Dir string `json:"dir"`
		}
		if err := c.body(&in); err != nil {
			return nil, err
		}
		// 与新建槽位时相同：只填宿主目录，worker 内使用相同的路径。
		dir, err := engine.ExpandHome(strings.TrimSpace(in.Dir))
		if err != nil {
			return nil, err
		}
		if !filepath.IsAbs(dir) {
			return nil, fmt.Errorf("挂载目录 %q 须为绝对路径或以 ~/ 开头", dir)
		}
		return nil, c.eng.SlotAddWorkspace(c.id, dir)
	})
	api("DELETE /api/slots/{id}/mounts", false, func(c *call) (any, error) {
		return nil, c.eng.SlotRemoveMount(c.id, c.r.URL.Query().Get("target"))
	})
	api("GET /api/slots/{id}/forwards", false, s.forwardList)
	api("POST /api/slots/{id}/forwards", true, s.forwardAdd)
	api("DELETE /api/slots/{id}/forwards/{port}", false, s.forwardRemove)

	// 流量与连接：实时的数来自这个进程里的采样循环，历史来自数据目录。
	api("GET /api/traffic", false, func(c *call) (any, error) { return s.traffic.Snapshot(), nil })
	api("GET /api/slots/{id}/connections", false, func(c *call) (any, error) {
		if _, err := c.st.Slot(c.id); err != nil {
			return nil, err
		}
		return s.traffic.Conns(c.id), nil
	})
	api("GET /api/history", false, func(c *call) (any, error) { return c.eng.History(time.Now(), hoursParam(c.r)) })
	api("GET /api/slots/{id}/connlog", false, func(c *call) (any, error) {
		limit, _ := strconv.Atoi(c.r.URL.Query().Get("limit"))
		return c.eng.ConnLog(c.id, time.Now(), hoursParam(c.r), limit)
	})
	api("GET /api/slots/{id}/sessions", true, s.slotSessions)
	api("GET /api/slots/{id}/stats", true, func(c *call) (any, error) { return c.eng.WorkerStats(c.ctx, c.id) })
	api("POST /api/slots/{id}/sessions/{sid}/stop", true, func(c *call) (any, error) {
		return nil, c.eng.StopClaudeSession(c.ctx, c.id, c.r.PathValue("sid"))
	})
	api("POST /api/slots/{id}/sessions/{sid}/rm", true, func(c *call) (any, error) {
		return nil, c.eng.RemoveClaudeSession(c.ctx, c.id, c.r.PathValue("sid"))
	})
	api("GET /api/slots/{id}/bridge-calls", false, func(c *call) (any, error) { return c.eng.TmuxCalls(c.id, 100) })
	api("POST /api/slots/{id}/check", true, func(c *call) (any, error) { return c.eng.SlotCheck(c.ctx, c.id) })
	api("GET /api/terminals", false, s.termList)
	api("POST /api/slots/{id}/terminals", true, s.termOpen)
	api("POST /api/slots/{id}/upload", false, s.upload)
	api("DELETE /api/terminals/{id}", false, s.termClose)
	api("POST /api/terminals/{id}/ticket", false, s.termTicket)
	mux.HandleFunc("GET /api/terminals/{id}/ws", s.termSocket)
	api("POST /api/export", false, s.exportStart)
	mux.HandleFunc("GET /api/export", s.exportDownload)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "接口不存在"})
	})

	files := newStaticFiles(s.assets)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// 网页终端的 WebSocket 只连本机的这个地址（Host 已核对）。
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' ws://"+r.Host+"; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		files.ServeHTTP(w, r)
	})

	hosts := map[string]bool{
		fmt.Sprintf("127.0.0.1:%d", port): true,
		fmt.Sprintf("localhost:%d", port): true,
		fmt.Sprintf("[::1]:%d", port):     true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// 只认本机的名字：别的域名即使被解析到 127.0.0.1（DNS 重绑定），请求也到不了接口。
		if !hosts[r.Host] {
			http.Error(w, "仅接受对本机地址的访问", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// call 是一次接口调用的上下文。
type call struct {
	ctx context.Context
	r   *http.Request
	id  string // 路径里的对象 ID
	eng *engine.Engine
	st  *store.Store
	log *bytes.Buffer
}

// body 把请求体解析到 v；没有请求体时保持 v 不变。
func (c *call) body(v any) error {
	data, err := io.ReadAll(io.LimitReader(c.r.Body, 1<<20))
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, v); err != nil {
		return errors.New("请求内容不是有效的 JSON")
	}
	return nil
}

func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request, withDocker bool, fn func(*call) (any, error)) {
	w.Header().Set("Cache-Control", "no-store")
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(TokenHeader)), []byte(s.token)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "访问令牌无效。请在终端执行 cc-cluster web，并打开输出的地址"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), opTimeout)
	defer cancel()
	c := &call{ctx: ctx, r: r, id: r.PathValue("id"), log: &bytes.Buffer{}}
	// 路径里的 ID 会用在文件名和容器名里（转义过的斜杠在这里已经还原）；写法不对的不往下传。
	if c.id != "" {
		if err := model.ValidateID("对象", c.id); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "log": []string{}})
			return
		}
	}
	var err error
	if c.st, err = store.Open(s.opt.DataDir); err == nil {
		var dk *dockerapi.Client
		if withDocker {
			dk, err = dockerapi.New(ctx, "")
		}
		if err == nil {
			c.eng, err = engine.New(c.st, dk, c.log)
		}
	}
	var out any
	if err == nil {
		out, err = fn(c)
	}
	lines := splitLines(c.log.String())
	if err != nil {
		// 引擎的报错由命令行与网页共用；带处理办法的，这里换成界面上的入口。
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": engine.WebErrorText(err), "log": lines})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "log": lines})
}

// hoursParam 读出查询串里的 hours（往回看多少小时）；没有或写得不对时是 0，由引擎取默认值。
func hoursParam(r *http.Request) time.Duration {
	h, err := strconv.Atoi(r.URL.Query().Get("hours"))
	if err != nil || h <= 0 {
		return 0
	}
	return time.Duration(h) * time.Hour
}

func splitLines(s string) []string {
	out := []string{}
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// ---- 读取现状 ----

type nodeView struct {
	Direct       bool              `json:"direct,omitempty"`
	ID           string            `json:"id"`
	Note         string            `json:"note,omitempty"`
	Role         string            `json:"role"`
	Type         string            `json:"type"`
	Server       string            `json:"server"`
	Port         int               `json:"port"`
	ConnectIPv4  string            `json:"connect_ipv4,omitempty"`
	ConnectAuto  bool              `json:"connect_auto,omitempty"`
	FakeIP       bool              `json:"fake_ip,omitempty"`
	ExpectExitIP string            `json:"expect_exit_ip,omitempty"`
	TZ           string            `json:"tz,omitempty"`
	TZAuto       bool              `json:"tz_auto,omitempty"`
	TZFallback   bool              `json:"tz_fallback,omitempty"`
	ExitReport   *model.ExitReport `json:"exit_report,omitempty"`
	Source       *model.NodeSource `json:"source,omitempty"`
	UsedBy       []string          `json:"used_by"`
	// Region 是国家或地区代码；RegionFrom 说明它来自出口评估（exit）还是从名称里认出来的（name）。
	Region     string `json:"region,omitempty"`
	RegionFrom string `json:"region_from,omitempty"`
}

type subView struct {
	ID        string     `json:"id"`
	Note      string     `json:"note,omitempty"`
	Count     int        `json:"count"`
	FetchedAt time.Time  `json:"fetched_at"`
	TestedAt  *time.Time `json:"tested_at,omitempty"`
	// ViaTestedAt 是经各落地测试全部节点延迟的时间，按落地节点 ID；落地的配置变更后不再列出。
	ViaTestedAt map[string]time.Time `json:"via_tested_at,omitempty"`
	Usable      int                  `json:"usable"`
	// Local 表示内容是贴进来的（没有地址可拉取）；地址和内容本身不随现状返回。
	Local bool `json:"local,omitempty"`
	// Host 是远程订阅地址中的域名（不含路径与参数，令牌通常在其中），用于列表的“来源”一栏。
	Host string `json:"host,omitempty"`
	// Off 表示已停用；CreatedAt 是添加的时间，早于记录这一项的订阅没有。
	Off       bool       `json:"off,omitempty"`
	CreatedAt *time.Time `json:"created_at,omitempty"`
	// Format 是 clash 或 links；Skipped 是分享链接里没能解析的行数。
	Format  string `json:"format,omitempty"`
	Skipped int    `json:"skipped,omitempty"`
	// EveryMin 是自动刷新的间隔（分钟），0 表示只手动刷新；CheckedAt 是最近一次尝试的时间，
	// LastError 是那次失败的原因。
	EveryMin  int        `json:"every_min,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

type gatewayView struct {
	ID            string   `json:"id"`
	Note          string   `json:"note,omitempty"`
	Transit       string   `json:"transit,omitempty"`
	Backups       []string `json:"transit_backups,omitempty"`
	ActiveTransit string   `json:"active_transit,omitempty"`
	EgressNetwork string   `json:"egress_network"`
	Pool          string   `json:"pool"`
	Container     string   `json:"container"`
	CoreReady     bool     `json:"core_ready"`
	ConfigCurrent bool     `json:"config_current"`
	Slots         []string `json:"slots"`
}

type slotView struct {
	ID          string        `json:"id"`
	Note        string        `json:"note,omitempty"`
	Gateway     string        `json:"gateway"`
	Landing     string        `json:"landing"`
	State       string        `json:"state"`
	HoldReason  string        `json:"hold_reason,omitempty"`
	Restorable  bool          `json:"restorable,omitempty"`
	ExitIP      string        `json:"exit_ip,omitempty"`
	ExitWhere   string        `json:"exit_where,omitempty"`
	AppliedAt   *time.Time    `json:"applied_at,omitempty"`
	Hostname    string        `json:"hostname"`
	User        string        `json:"user"`
	Home        string        `json:"home"`
	TZ          string        `json:"tz,omitempty"`
	Mounts      []model.Mount `json:"mounts"`
	Memory      int64         `json:"memory_bytes,omitempty"`
	CPUs        float64       `json:"cpus,omitempty"`
	FakeDMI     bool          `json:"fake_dmi,omitempty"`
	FakeProc    bool          `json:"fake_proc,omitempty"`
	GitReadOnly bool          `json:"git_read_only,omitempty"`
	// TmuxBridge 为真时，槽内可以经宿主 tmux 执行不受该槽网络约束的宿主命令；页面要明确显示。
	TmuxBridge bool `json:"tmux_bridge,omitempty"`
	TmuxAlive  bool `json:"tmux_alive,omitempty"`
	// TmuxMode 是桥接的权限（read、confirm、open），仅在开启桥接时给出。
	TmuxMode string `json:"tmux_mode,omitempty"`
	// Watch 是持续检测最近一次的结果。
	Watch *model.Watch `json:"watch,omitempty"`
	// SessionsBlocked 是等待确认的后台会话数（后台会话状态读取的最近一次结果）。
	SessionsBlocked int `json:"sessions_blocked,omitempty"`
	// Check 是最近一次槽内自检的结果。
	Check *model.SlotCheck `json:"check,omitempty"`
	// EnterCommand 是在本机终端里进入这个槽位的命令。
	EnterCommand string `json:"enter_command"`
	// ClaudeInstalled 表示槽位的 HOME 中已安装 Claude Code。
	ClaudeInstalled bool `json:"claude_installed,omitempty"`
}

type stateView struct {
	Version      string        `json:"version"`
	DataDir      string        `json:"data_dir"`
	Cluster      model.Cluster `json:"cluster"`
	DockerError  string        `json:"docker_error,omitempty"`
	LandingLimit int           `json:"landing_limit"`
	Gateways     []gatewayView `json:"gateways"`
	Slots        []slotView    `json:"slots"`
	Nodes        []nodeView    `json:"nodes"`
	Subs         []subView     `json:"subs"`

	// ExitReportAuto 表示启动槽位时顺带查询出口评估。
	ExitReportAuto bool `json:"exit_report_auto"`
	// AutoCheck 表示槽位接线后在后台自动运行槽内自检。
	AutoCheck bool `json:"auto_check"`
	// Watch 表示本网页服务在进行持续检测；为假（以 --watch 0 运行）时持续检测与自动自检都不进行，
	// WatchCommands 是改为进行时依次执行的命令。
	Watch         bool     `json:"watch"`
	WatchCommands []string `json:"watch_commands,omitempty"`
	// SubTestEveryMin 是定期测试订阅节点的间隔（分钟），0 表示关闭。
	SubTestEveryMin int `json:"sub_test_every_min"`
}

// StateUnknown 是连不上 Docker 时槽位与网关容器的状态。
const StateUnknown = "unknown"

func (s *Server) state(c *call) (any, error) {
	dataDir, err := filepath.Abs(s.opt.DataDir)
	if err != nil {
		dataDir = s.opt.DataDir
	}
	out := stateView{
		Version: s.opt.Version, DataDir: dataDir, Cluster: c.eng.Cluster(), ExitReportAuto: c.eng.ExitReportAuto(), AutoCheck: c.eng.AutoCheck(), LandingLimit: model.MaxSlotsPerLanding,
		Gateways: []gatewayView{}, Slots: []slotView{}, Nodes: []nodeView{}, Subs: []subView{},
		SubTestEveryMin: int(c.eng.SubTestEvery() / time.Minute),
		Watch:           !s.opt.NoWatch,
	}
	if s.opt.NoWatch {
		out.WatchCommands = []string{SelfCommand(dataDir, "web stop"), SelfCommand(dataDir, "web --watch "+strings.TrimSuffix(engine.DefaultWatchInterval.String(), "0s"))}
	}
	slots, err := c.st.Slots()
	if err != nil {
		return nil, err
	}
	gateways, err := c.st.Gateways()
	if err != nil {
		return nil, err
	}

	// 现状要问 Docker；连不上时仍然给出配置，状态标成未知。
	var slotSt []engine.SlotStatus
	var gwSt []engine.GatewayStatus
	if dk, derr := dockerapi.New(c.ctx, ""); derr != nil {
		out.DockerError = derr.Error()
	} else if eng, eerr := engine.New(c.st, dk, nil); eerr != nil {
		return nil, eerr
	} else {
		if slotSt, err = eng.SlotStatuses(c.ctx); err != nil {
			return nil, err
		}
		if gwSt, err = eng.GatewayStatuses(c.ctx); err != nil {
			return nil, err
		}
	}
	if out.DockerError != "" {
		for _, sl := range slots {
			ident, _, _ := c.st.Identity(sl.ID)
			slotSt = append(slotSt, engine.SlotStatus{Slot: sl, Identity: ident, State: StateUnknown})
		}
		for _, g := range gateways {
			gs := engine.GatewayStatus{Gateway: g, Container: StateUnknown}
			for _, sl := range slots {
				if sl.Gateway == g.ID {
					gs.Slots = append(gs.Slots, sl.ID)
				}
			}
			gwSt = append(gwSt, gs)
		}
	}

	nodes, err := c.st.Nodes()
	if err != nil {
		return nil, err
	}
	landings := map[string]model.Node{}
	for _, n := range nodes {
		landings[n.ID] = n
	}
	for _, g := range gwSt {
		out.Gateways = append(out.Gateways, gatewayView{
			ID: g.Gateway.ID, Note: g.Gateway.Note, Transit: g.Gateway.Transit, Backups: g.Gateway.Backups, ActiveTransit: g.ActiveTransit,
			EgressNetwork: g.Gateway.EgressNetwork, Pool: g.Gateway.Pool,
			Container: g.Container, CoreReady: g.CoreReady, ConfigCurrent: g.ConfigCurrent, Slots: orEmpty(g.Slots),
		})
	}
	for _, st := range slotSt {
		sl := st.Slot
		tz, _ := model.EffectiveLocale(sl, landings[sl.Landing])
		v := slotView{
			ID: sl.ID, Note: sl.Note, Gateway: sl.Gateway, Landing: sl.Landing, State: st.State, HoldReason: st.HoldReason,
			ExitIP: st.ExitIP, ExitWhere: st.ExitWhere, Hostname: st.Identity.Hostname,
			User: st.Identity.UserName(), Home: st.Identity.Home(), TZ: tz,
			Mounts: sl.Mounts, Memory: sl.MemoryBytes, CPUs: sl.CPUs, FakeDMI: sl.FakeDMI, FakeProc: sl.FakeProc, GitReadOnly: sl.GitReadOnly,
			TmuxBridge: sl.TmuxBridge, TmuxAlive: st.TmuxAlive, Watch: st.Watch, Check: st.Check,
			EnterCommand: enterCommand(dataDir, sl.ID), ClaudeInstalled: c.eng.ClaudeInstalled(sl.ID),
			Restorable: st.Restorable(), SessionsBlocked: s.sessions.Blocked(sl.ID),
		}
		if sl.TmuxBridge {
			v.TmuxMode = sl.EffectiveTmuxMode()
		}
		if v.Mounts == nil {
			v.Mounts = []model.Mount{}
		}
		if !st.AppliedAt.IsZero() {
			at := st.AppliedAt
			v.AppliedAt = &at
		}
		out.Slots = append(out.Slots, v)
	}
	for _, n := range nodes {
		typ, _ := n.Proxy["type"].(string)
		v := nodeView{
			ID: n.ID, Note: n.Note, Role: n.Role, Type: typ, Server: n.Server(), Port: n.Port(),
			ConnectIPv4: n.ConnectIPv4, ConnectAuto: n.ConnectAuto, FakeIP: engine.IsFakeIP(n.ConnectIPv4),
			ExpectExitIP: n.ExpectExitIP, TZ: n.TZ, TZAuto: n.TZAuto, TZFallback: n.TZFallback, ExitReport: n.ExitReport, Direct: n.Direct,
			Source: n.Source, UsedBy: []string{},
		}
		v.Region, v.RegionFrom = n.Region()
		for _, g := range gateways {
			for i, t := range g.Transits() {
				if t != n.ID {
					continue
				}
				if i == 0 {
					v.UsedBy = append(v.UsedBy, "网关 "+g.ID)
				} else {
					v.UsedBy = append(v.UsedBy, "网关 "+g.ID+"（备用）")
				}
			}
		}
		for _, sl := range slots {
			if sl.Landing == n.ID {
				v.UsedBy = append(v.UsedBy, "槽位 "+sl.ID)
			}
		}
		out.Nodes = append(out.Nodes, v)
	}
	subs, err := c.st.Subs()
	if err != nil {
		return nil, err
	}
	for _, sub := range subs {
		v := subView{ID: sub.ID, Note: sub.Note, Count: len(sub.Proxies), FetchedAt: sub.FetchedAt, Local: sub.Local(), Format: sub.Format, Skipped: sub.Skipped, EveryMin: sub.EveryMin, LastError: sub.LastError, Off: sub.Off}
		if !sub.Local() {
			if u, err := url.Parse(sub.URL); err == nil {
				v.Host = u.Hostname()
			}
		}
		if !sub.CreatedAt.IsZero() {
			at := sub.CreatedAt
			v.CreatedAt = &at
		}
		if !sub.CheckedAt.IsZero() {
			at := sub.CheckedAt
			v.CheckedAt = &at
		}
		if !sub.TestedAt.IsZero() {
			at := sub.TestedAt
			v.TestedAt = &at
		}
		for _, n := range nodes {
			if n.Role != model.RoleLanding {
				continue
			}
			if at := engine.ViaTestedAt(sub, n); !at.IsZero() {
				if v.ViaTestedAt == nil {
					v.ViaTestedAt = map[string]time.Time{}
				}
				v.ViaTestedAt[n.ID] = at
			}
		}
		for _, p := range sub.Proxies {
			if p.DelayMS > 0 {
				v.Usable++
			}
		}
		out.Subs = append(out.Subs, v)
	}
	return out, nil
}

func orEmpty(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// transitChange 是设置或去掉网关的中转之后返回给网页的结果。
func transitChange(res engine.TransitChange) map[string]any {
	return map[string]any{"reloaded": res.Reloaded, "rechecked": orEmpty(res.Rechecked), "failed": res.Failed}
}

// enterCommand 是在终端里进入槽位的命令。
func enterCommand(dataDir, slot string) string {
	return SelfCommand(dataDir, "enter "+slot)
}

// SelfCommand 是让使用者在终端里照着执行的一条 cc-cluster 命令；数据目录就是默认的那个时不用带 --data-dir。
// 网页服务不知道使用者的终端里有没有用环境变量另外指定数据目录，所以只认默认的那个。
func SelfCommand(dataDir, rest string) string {
	return CommandFor(dataDir, store.DefaultDir(), rest)
}

// CommandFor 同 SelfCommand，implicit 是执行这条命令的终端里不带 --data-dir 时会用的数据目录：
// dataDir 就是它时不用带，否则一定带上。
func CommandFor(dataDir, implicit, rest string) string {
	if implicit != "" && filepath.Clean(dataDir) == filepath.Clean(implicit) {
		return "cc-cluster " + rest
	}
	return fmt.Sprintf("cc-cluster --data-dir %s %s", shellQuote(dataDir), rest)
}

// shellQuote 给路径加上单引号，除非它只含不需要引号的字符。
func shellQuote(s string) string {
	safe := s != ""
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+:@", r)) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

type checkView struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

func checks(in []engine.Check) []checkView {
	out := make([]checkView, len(in))
	for i, c := range in {
		out[i] = checkView{c.Name, c.OK, c.Detail}
	}
	return out
}

// opsTail 是读取操作记录时从文件末尾取的长度。记录只追加、不轮换，界面又会定时来取，
// 所以不读整个文件；一条记录至多两千字节左右，这一段足够放下要显示的条数。
const opsTail = 1 << 20

// ops 返回最近的操作记录，新的在前。
func (s *Server) ops(c *call) (any, error) {
	f, err := os.Open(filepath.Join(c.st.Dir(), "ops.jsonl"))
	if errors.Is(err, fs.ErrNotExist) {
		return []model.Op{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	cut := fi.Size() > opsTail
	if cut {
		if _, err := f.Seek(-opsTail, io.SeekEnd); err != nil {
			return nil, err
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, opsTail))
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if cut {
		lines = lines[1:] // 第一行多半只有后半截
	}
	out := []model.Op{}
	for i := len(lines) - 1; i >= 0 && len(out) < 200; i-- {
		var op model.Op
		if json.Unmarshal([]byte(lines[i]), &op) == nil {
			out = append(out, op)
		}
	}
	return out, nil
}

// ---- 订阅 ----

type delayView struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Server  string `json:"server"`
	DelayMS int    `json:"delay_ms"`
	// Speed 是最近一次测得的下载速度；EstimateMS 与 Recommended 是综合推荐的估计耗时与第一名。
	Speed       *model.LineSpeed `json:"speed,omitempty"`
	EstimateMS  int              `json:"estimate_ms,omitempty"`
	Recommended bool             `json:"recommended,omitempty"`
	// Exit 是节点自身最近一次出口预评估探测到的出口；LastExit 是最近一次测试延迟时取得的出口。
	Exit     *model.ExitProbe `json:"exit,omitempty"`
	LastExit *model.ExitProbe `json:"last_exit,omitempty"`
	Info     bool             `json:"info,omitempty"`
	// Region 是从名称里认出的国家或地区代码；Nodes 是配置与它相同的已登记节点。
	Region string   `json:"region,omitempty"`
	Nodes  []string `json:"nodes,omitempty"`
	// TestedAt、Fails 与 DelayError 是节点自身最近一次测得延迟的时间、连续不可用的次数与最近一次不可用的原因。
	TestedAt   *time.Time `json:"tested_at,omitempty"`
	Fails      int        `json:"fails,omitempty"`
	DelayError string     `json:"delay_error,omitempty"`
	// Sub 是节点所在的订阅，只在节点池中给出。
	Sub string `json:"sub,omitempty"`
}

func (c *call) delays(in []engine.NodeDelay) ([]delayView, error) {
	nodes, err := c.st.Nodes()
	if err != nil {
		return nil, err
	}
	registered := map[string][]string{}
	for _, n := range nodes {
		if h := model.ProxyHash(n.Proxy); h != "" {
			registered[h] = append(registered[h], n.ID)
		}
	}
	out := make([]delayView, len(in))
	for i, d := range in {
		out[i] = delayView{
			Name: d.Name, Type: d.Type, Server: d.Server, DelayMS: d.DelayMS, Speed: d.Speed, EstimateMS: d.EstimateMS, Recommended: d.Recommended,
			Exit: d.Exit, LastExit: d.LastExit, Info: d.Info, Region: d.Region, Nodes: registered[d.Hash],
			Fails: d.Fails, DelayError: d.DelayError,
		}
		if !d.TestedAt.IsZero() {
			out[i].TestedAt = &d.TestedAt
		}
	}
	return out, nil
}

// poolView 是节点池：全部订阅中的节点（不含提示项）与节点自身最近一次的结果，
// 按订阅排列，订阅内的顺序同 SubDelays；以及定期测试的间隔（分钟，0 表示关闭）。
type poolView struct {
	Nodes    []delayView `json:"nodes"`
	EveryMin int         `json:"every_min"`
}

func (s *Server) pool(c *call) (any, error) {
	subs, err := c.st.Subs()
	if err != nil {
		return nil, err
	}
	var lines []engine.NodeDelay
	var owner []string
	for _, sub := range subs {
		// 停用的订阅不出现在节点池中。
		if sub.Off {
			continue
		}
		for _, d := range engine.SubDelays(sub) {
			if !d.Info {
				lines = append(lines, d)
				owner = append(owner, sub.ID)
			}
		}
	}
	out, err := c.delays(lines)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Sub = owner[i]
	}
	return poolView{Nodes: out, EveryMin: int(c.eng.SubTestEvery() / time.Minute)}, nil
}

func (s *Server) subAdd(c *call) (any, error) {
	var in struct {
		ID      string `json:"id"`
		URL     string `json:"url"`
		Content string `json:"content"`
		Note    string `json:"note"`
		// EveryMin 是添加时一并设置的自动刷新间隔（分钟），0 表示不自动刷新。
		EveryMin int `json:"every_min"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	// 间隔先检查，不合法时不添加，避免订阅已添加而间隔没有设上。
	every := time.Duration(in.EveryMin) * time.Minute
	if err := engine.CheckSubEvery(every, in.URL == ""); err != nil {
		return nil, err
	}
	sub, err := c.eng.SubAdd(c.ctx, in.ID, strings.TrimSpace(in.Note), engine.SubInput{URL: in.URL, Content: in.Content})
	if err != nil {
		return nil, err
	}
	if every > 0 {
		if err := c.eng.SubSetEvery(sub.ID, every); err != nil {
			return nil, err
		}
	}
	return map[string]any{"id": sub.ID, "count": len(sub.Proxies), "skipped": sub.Skipped}, nil
}

// subSource 返回订阅的来源：远程订阅的地址，或本地订阅的内容。地址里通常有令牌、内容里有节点密码，
// 所以不放在 /api/state 中，只在打开修改来源的对话框时读取一次，也不写入操作记录。
func (s *Server) subSource(c *call) (any, error) {
	sub, err := c.st.Sub(c.id)
	if err != nil {
		return nil, err
	}
	return map[string]string{"url": sub.URL, "content": sub.Content}, nil
}

// subSet 修改订阅的来源：换地址或换内容；append 为真时把内容接在本地订阅现有内容的后面（命令行的 --append）。
func (s *Server) subSet(c *call) (any, error) {
	var in struct {
		URL     string `json:"url"`
		Content string `json:"content"`
		Append  bool   `json:"append"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	return refreshView(c.eng.SubSet(c.ctx, c.id, engine.SubInput{URL: in.URL, Content: in.Content, Append: in.Append}))
}

// refreshView 是刷新或修改订阅来源的结果，附上对使用中节点的处理说明（撤线、重新应用网关、重新核对）。
func refreshView(res engine.RefreshResult, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return struct {
		engine.RefreshResult
		Notices []string `json:"notices"`
	}{res, orEmpty(res.Notices())}, nil
}

// subNodes 返回订阅中各节点最近一次的结果，按综合推荐排序；查询参数 landing 指定落地时，
// 返回经该落地测得的整条链路的结果。
func (s *Server) subNodes(c *call) (any, error) {
	sub, err := c.st.Sub(c.id)
	if err != nil {
		return nil, err
	}
	if id := c.r.URL.Query().Get("landing"); id != "" {
		landing, err := c.st.Node(id)
		if err != nil {
			return nil, err
		}
		return c.delays(engine.ViaDelays(sub, landing))
	}
	return c.delays(engine.SubDelays(sub))
}

// subTest 测试延迟：names 不为空时只测这些节点，否则测全部节点。
func (s *Server) subTest(c *call) (any, error) {
	var in struct {
		Landing string   `json:"landing"`
		Names   []string `json:"names"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	res, err := c.eng.SubTest(c.ctx, c.id, engine.DelayOptions{Landing: in.Landing, Names: in.Names})
	if err != nil {
		return nil, err
	}
	return c.delays(res)
}

// transitTest 经落地测试已添加的中转：ids 为空时为全部中转；speed 为真时再测速度
// （ids 为空时测延迟最低的前几个）。gateway 不为空时使用该网关的出口网络与连通性地址。
func (s *Server) transitTest(c *call) (any, error) {
	var in struct {
		Landing string   `json:"landing"`
		IDs     []string `json:"ids"`
		Gateway string   `json:"gateway"`
		Speed   bool     `json:"speed"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	res, err := c.eng.TransitTest(c.ctx, engine.TransitTestOptions{Landing: in.Landing, IDs: in.IDs, Gateway: in.Gateway, Speed: in.Speed})
	if err != nil {
		return nil, err
	}
	return c.delays(res)
}

// subSpeed 测试速度：names 不为空时只测这些节点，否则测试全部节点的延迟后测延迟最低的前 top 个。
func (s *Server) subSpeed(c *call) (any, error) {
	var in struct {
		Landing string   `json:"landing"`
		Names   []string `json:"names"`
		Top     int      `json:"top"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	res, err := c.eng.SubSpeedTest(c.ctx, c.id, engine.SpeedOptions{DelayOptions: engine.DelayOptions{Landing: in.Landing, Names: in.Names}, Top: in.Top})
	if err != nil {
		return nil, err
	}
	return c.delays(res)
}

// exitView 是一次出口预评估：探测到的出口，与第三方评估（未取到时为空，原因见 report_error）。
type exitView struct {
	Probe       model.ExitProbe   `json:"probe"`
	Report      *model.ExitReport `json:"report,omitempty"`
	ReportError string            `json:"report_error,omitempty"`
}

func newExitView(ev engine.ExitEvaluation) exitView {
	return exitView{Probe: ev.Probe, Report: ev.Report, ReportError: ev.ReportError}
}

// subExit 返回订阅中一个节点已保存的出口预评估；没有评估过时为 null。
func (s *Server) subExit(c *call) (any, error) {
	ev, ok, err := c.eng.SubExit(c.id, c.r.URL.Query().Get("name"))
	if err != nil || !ok {
		return nil, err
	}
	return newExitView(ev), nil
}

// subEvaluateExit 对订阅中的一个节点做出口预评估。
func (s *Server) subEvaluateExit(c *call) (any, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	ev, err := c.eng.EvaluateSubExit(c.ctx, c.id, in.Name, engine.ExitOptions{})
	if err != nil {
		return nil, err
	}
	return newExitView(ev), nil
}

// ---- 节点、网关、槽位 ----

func (s *Server) nodeAdd(c *call) (any, error) {
	var in struct {
		ID           string `json:"id"`
		Note         string `json:"note"`
		Role         string `json:"role"`
		TZ           string `json:"tz"`
		ExpectExitIP string `json:"expect_exit_ip"`
		// 取自订阅
		Sub  string `json:"sub"`
		Name string `json:"name"`
		// 一条分享链接
		Link string `json:"link"`
		// Mihomo 代理片段（JSON 或 YAML）
		Fragment string `json:"fragment"`
		// 手工填写
		Type     string `json:"type"`
		Server   string `json:"server"`
		Port     int    `json:"port"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	n := model.Node{ID: in.ID, Note: strings.TrimSpace(in.Note), Role: in.Role, TZ: in.TZ, ExpectExitIP: in.ExpectExitIP}
	manual := in.Type != "" || strings.TrimSpace(in.Server) != "" || in.Port != 0
	sources := 0
	for _, given := range []bool{in.Sub != "", strings.TrimSpace(in.Link) != "", strings.TrimSpace(in.Fragment) != "", manual} {
		if given {
			sources++
		}
	}
	if sources > 1 {
		return nil, errors.New("节点的来源只能选择一种：订阅、分享链接、Mihomo 片段或手动填写")
	}
	switch {
	case in.Sub != "":
		if in.Name == "" {
			return nil, errors.New("请选择订阅中的一个节点")
		}
		return nil, c.eng.NodeFromSub(c.ctx, n, in.Sub, in.Name)
	case strings.TrimSpace(in.Link) != "":
		p, err := subscription.ParseLink(in.Link)
		if err != nil {
			return nil, err
		}
		n.Proxy = p.Proxy
	case strings.TrimSpace(in.Fragment) != "":
		p, err := subscription.ParseFragment(in.Fragment)
		if err != nil {
			return nil, err
		}
		n.Proxy = p
	default:
		n.Proxy = map[string]any{"type": in.Type, "server": strings.TrimSpace(in.Server), "port": in.Port}
		if in.Username != "" {
			n.Proxy["username"] = in.Username
		}
		if in.Password != "" {
			n.Proxy["password"] = in.Password
		}
	}
	return nil, c.eng.AddNode(c.ctx, n)
}

// nodeSet 修改已有节点，只处理请求里给出的字段。新的连接最多一种来源：订阅中的节点、分享链接、Mihomo 片段，
// 或手动填写——只替换给出的类型、服务器、端口与凭据，其余沿用原来的片段；用户名或密码为空串表示去掉。
// 返回需要提醒使用者的事项，含使用中节点的处理结果（撤线、重新应用网关、重新核对）。
func (s *Server) nodeSet(c *call) (any, error) {
	var in struct {
		Role         *string `json:"role"`
		TZ           *string `json:"tz"`
		ExpectExitIP *string `json:"expect_exit_ip"`
		SkipCheck    bool    `json:"skip_check"`
		Sub          string  `json:"sub"`
		Name         string  `json:"name"`
		Link         string  `json:"link"`
		Fragment     string  `json:"fragment"`
		Type         *string `json:"type"`
		Server       *string `json:"server"`
		Port         *int    `json:"port"`
		Username     *string `json:"username"`
		Password     *string `json:"password"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	ed := engine.NodeEdit{Role: in.Role, TZ: in.TZ, ExpectExitIP: in.ExpectExitIP, SkipChainCheck: in.SkipCheck}
	manual := in.Type != nil || in.Server != nil || in.Port != nil || in.Username != nil || in.Password != nil
	sources := 0
	for _, given := range []bool{in.Sub != "", strings.TrimSpace(in.Link) != "", strings.TrimSpace(in.Fragment) != "", manual} {
		if given {
			sources++
		}
	}
	if sources > 1 {
		return nil, errors.New("新的连接只能选择一种来源：订阅、分享链接、Mihomo 片段或手动填写")
	}
	switch {
	case in.Sub != "":
		if in.Name == "" {
			return nil, errors.New("请选择订阅中的一个节点")
		}
		ed.Sub = &engine.SubRef{Sub: in.Sub, Name: in.Name}
	case strings.TrimSpace(in.Link) != "":
		p, err := subscription.ParseLink(in.Link)
		if err != nil {
			return nil, err
		}
		ed.Proxy = p.Proxy
	case strings.TrimSpace(in.Fragment) != "":
		p, err := subscription.ParseFragment(in.Fragment)
		if err != nil {
			return nil, err
		}
		ed.Proxy = p
	case manual:
		n, err := c.st.Node(c.id)
		if err != nil {
			return nil, err
		}
		p := maps.Clone(n.Proxy)
		if in.Type != nil {
			p["type"] = *in.Type
		}
		if in.Server != nil {
			p["server"] = strings.TrimSpace(*in.Server)
		}
		if in.Port != nil {
			p["port"] = *in.Port
		}
		for key, v := range map[string]*string{"username": in.Username, "password": in.Password} {
			switch {
			case v == nil:
			case *v == "":
				delete(p, key)
			default:
				p[key] = *v
			}
		}
		ed.Proxy = p
	}
	if ed.Empty() {
		return nil, errors.New("未指定要修改的项")
	}
	res, err := c.eng.SetNode(c.ctx, c.id, ed)
	if err != nil {
		return nil, err
	}
	return map[string]any{"warnings": orEmpty(append(res.Warnings, res.Notices()...))}, nil
}

func (s *Server) gatewayAdd(c *call) (any, error) {
	var in struct {
		ID      string `json:"id"`
		Note    string `json:"note"`
		Transit string `json:"transit"`
		// 备用中转，按顺序使用；须同时给出主用的中转。
		Backups []string `json:"backups"`
		Pool    string   `json:"pool"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	return nil, c.eng.AddGateway(model.Gateway{ID: in.ID, Note: strings.TrimSpace(in.Note), Transit: in.Transit, Backups: in.Backups, Pool: in.Pool})
}

func (s *Server) slotAdd(c *call) (any, error) {
	var in struct {
		ID       string   `json:"id"`
		Note     string   `json:"note"`
		Gateway  string   `json:"gateway"`
		Landing  string   `json:"landing"`
		Mounts   []string `json:"mounts"`
		Memory   string   `json:"memory"`
		CPUs     float64  `json:"cpus"`
		User     string   `json:"user"`
		Hostname string   `json:"hostname"`
		TZ       string   `json:"tz"`
		FakeDMI  bool     `json:"fake_dmi"`
		FakeProc bool     `json:"fake_proc"`
		GitRO    bool     `json:"git_read_only"`
		Tmux     bool     `json:"tmux_bridge"`
		TmuxMode string   `json:"tmux_mode"`
		// 出口为订阅中的节点时给出订阅和其中的节点名，不给 landing；gateway 为空表示不经中转。
		ExitSub  string `json:"exit_sub"`
		ExitName string `json:"exit_name"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	sl := model.Slot{
		ID: in.ID, Note: strings.TrimSpace(in.Note), Gateway: in.Gateway, Landing: in.Landing, UID: os.Getuid(), GID: os.Getgid(),
		CPUs: in.CPUs, TZ: in.TZ, FakeDMI: in.FakeDMI, FakeProc: in.FakeProc, GitReadOnly: in.GitRO, TmuxBridge: in.Tmux,
	}
	if in.Tmux {
		sl.TmuxMode = in.TmuxMode // 为空时按新开启的默认值
	}
	var err error
	if sl.MemoryBytes, err = model.ParseBytes(in.Memory); err != nil {
		return nil, err
	}
	for _, m := range in.Mounts {
		if m = strings.TrimSpace(m); m == "" {
			continue
		}
		// 网页上只填宿主目录：worker 内使用相同的路径，和 enter 自动挂载的做法一致。
		dir, err := engine.ExpandHome(m)
		if err != nil {
			return nil, err
		}
		if !filepath.IsAbs(dir) {
			return nil, fmt.Errorf("挂载目录 %q 须为绝对路径或以 ~/ 开头", m)
		}
		dir = filepath.Clean(dir)
		sl.Mounts = append(sl.Mounts, model.Mount{Source: dir, Target: dir})
	}
	// 出口为订阅中的节点时登记为该槽位专用的出口节点；不经中转时使用（必要时创建）不带中转的网关。
	var sub *engine.SubRef
	if in.ExitSub != "" {
		sub = &engine.SubRef{Sub: in.ExitSub, Name: in.ExitName}
	}
	gw, landing, undo, err := c.eng.PrepareExit(sl.ID, in.Landing, sub, in.Gateway)
	if err != nil {
		return nil, err
	}
	sl.Gateway, sl.Landing = gw, landing
	_, warnings, err := c.eng.AddSlot(c.ctx, sl, engine.SlotOptions{Hostname: in.Hostname, User: in.User})
	if err != nil {
		undo()
		return nil, err
	}
	if sub != nil {
		warnings = append(warnings, engine.SubExitNotice)
	}
	return map[string]any{"warnings": orEmpty(warnings)}, nil
}

// slotSet 修改已有槽位的配置。只处理请求里给出的字段；内存上限用和新建时相同的写法，空串表示不限。
// gateway 为空串表示不经中转；exit_sub 与 exit_name 表示改用订阅中的节点作为出口。
func (s *Server) slotSet(c *call) (any, error) {
	var in struct {
		Gateway  *string  `json:"gateway"`
		Landing  *string  `json:"landing"`
		ExitSub  *string  `json:"exit_sub"`
		ExitName string   `json:"exit_name"`
		TZ       *string  `json:"tz"`
		Memory   *string  `json:"memory"`
		CPUs     *float64 `json:"cpus"`
		FakeDMI  *bool    `json:"fake_dmi"`
		FakeProc *bool    `json:"fake_proc"`
		GitRO    *bool    `json:"git_read_only"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	ed := engine.SlotEdit{Gateway: in.Gateway, Landing: in.Landing, TZ: in.TZ, CPUs: in.CPUs, FakeDMI: in.FakeDMI, FakeProc: in.FakeProc, GitReadOnly: in.GitRO}
	if in.ExitSub != nil {
		ed.ExitSub = &engine.SubRef{Sub: *in.ExitSub, Name: in.ExitName}
	}
	if in.Memory != nil {
		n, err := model.ParseBytes(*in.Memory)
		if err != nil {
			return nil, err
		}
		ed.MemoryBytes = &n
	}
	if ed.Empty() {
		return nil, errors.New("未指定要修改的项")
	}
	_, warnings, err := c.eng.SetSlot(c.ctx, c.id, ed)
	if err != nil {
		return nil, err
	}
	return map[string]any{"warnings": orEmpty(warnings)}, nil
}

func (s *Server) slotUp(c *call) (any, error) {
	var in struct {
		Recreate bool `json:"recreate"`
		// KeepExit：“恢复接线”时出口须与上次核对过的相同，与 cc-cluster up 一致。
		KeepExit bool `json:"keep_exit"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	res, err := c.eng.SlotUp(c.ctx, c.id, engine.UpOptions{Recreate: in.Recreate, KeepExit: in.KeepExit})
	if err != nil {
		return nil, err
	}
	out := map[string]any{"exit": res.ExitSummary()}
	if res.PrevExit != "" {
		out["moved"] = fmt.Sprintf("出口由 %s 变为 %s，槽位的配置未改动；如非预期，请点击“手动断网”后排查", res.PrevExit, res.ExitIP)
	}
	return out, nil
}

// claudeSession 是槽内的一个 Claude Code 会话。
type claudeSession struct {
	ID         string `json:"id,omitempty"` // 后台会话的短 ID
	Name       string `json:"name"`
	Background bool   `json:"background"`
	State      string `json:"state,omitempty"` // 后台会话：working、blocked、done、failed、stopped
	Running    bool   `json:"running"`
	// Interrupt 表示停止或重建 worker 会中断它（见 engine.ClaudeSession.Interruptible）。
	Interrupt bool   `json:"interrupt"`
	Cwd       string `json:"cwd"`
	StartedAt string `json:"started_at,omitempty"`
	// 以下只在 all=1 时给出（见 engine.SessionDetail）：启动时的要求、最新的状态或结果、记录的更新时间。
	Intent    string `json:"intent,omitempty"`
	Detail    string `json:"detail,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// slotSessions 列出槽内的 Claude Code 会话；worker 未运行时为空。查询参数 all=1 时（“运维”页签的会话列表）
// 包括已结束的后台会话，并附上各后台会话的任务与最新结果；不带时（附加、停止前的确认）只列运行中的。
func (s *Server) slotSessions(c *call) (any, error) {
	status, err := c.eng.SlotStatus(c.ctx, c.id)
	if err != nil {
		return nil, err
	}
	out := []claudeSession{}
	if status.State == engine.StateAbsent || status.State == engine.StateStopped {
		return out, nil
	}
	all := c.r.URL.Query().Get("all") == "1"
	sessions, err := c.eng.ClaudeSessions(c.ctx, c.id, "", all)
	if err != nil {
		return nil, fmt.Errorf("无法列出槽位 %s 中的 Claude Code 会话：%w", c.id, err)
	}
	var details map[string]engine.SessionDetail
	if all {
		// 读不到记录时照常列出会话，只是没有任务与结果。
		details, _ = c.eng.ClaudeSessionDetails(c.ctx, c.id)
	}
	for _, x := range sessions {
		cs := claudeSession{ID: x.ID, Name: x.Name, Background: x.Background(), State: x.State,
			Running: x.Running(), Interrupt: x.Interruptible(), Cwd: x.Cwd}
		if x.StartedAt > 0 {
			cs.StartedAt = time.UnixMilli(x.StartedAt).Format(time.RFC3339)
		}
		if d, ok := details[x.ID]; ok && x.Background() {
			cs.Intent, cs.Detail, cs.UpdatedAt = d.Intent, d.Detail, d.UpdatedAt
		}
		out = append(out, cs)
	}
	return out, nil
}
