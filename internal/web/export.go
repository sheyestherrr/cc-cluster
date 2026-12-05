package web

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/backup"
	"github.com/sheyestherrr/cc-cluster/internal/store"
)

// 网页中的导出：与命令行的 export 相同，导出文件未加密，含节点与订阅的凭据（含 HOME 时还有登录状态）。
// 浏览器的下载链接带不上令牌请求头，先经 API 取一张一次性的票据，再以它下载；票据 30 秒内有效。
// 导入只在命令行中进行：它只恢复到新的数据目录，与网页正在使用的数据目录无关。

const exportTicketTTL = 30 * time.Second

type exportTicket struct {
	withHome bool
	expires  time.Time
}

// exportTickets 是尚未使用的导出票据；零值可用。
type exportTickets struct {
	mu sync.Mutex
	m  map[string]exportTicket
}

func (t *exportTickets) issue(withHome bool) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	k := hex.EncodeToString(b)
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[string]exportTicket{}
	}
	for k, tk := range t.m {
		if now.After(tk.expires) {
			delete(t.m, k)
		}
	}
	t.m[k] = exportTicket{withHome: withHome, expires: now.Add(exportTicketTTL)}
	return k, nil
}

// redeem 用掉一张票据；无效或过期时 ok 为假。
func (t *exportTickets) redeem(k string) (tk exportTicket, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tk, ok = t.m[k]
	delete(t.m, k)
	return tk, ok && time.Now().Before(tk.expires)
}

// exportStart 是 POST /api/export：返回一张下载用的票据。
func (s *Server) exportStart(c *call) (any, error) {
	var in struct {
		WithHome bool `json:"with_home"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	k, err := s.exports.issue(in.WithHome)
	if err != nil {
		return nil, err
	}
	return map[string]string{"ticket": k}, nil
}

// exportDownload 是 GET /api/export?ticket=<票据>：下载导出文件。Host 已由外层核对。
// 不含 HOME 时文件很小，生成完整后再发送，出错时返回错误；含 HOME 时边生成边发送，
// 中途出错则中断连接，浏览器将这次下载标为失败，不留下看似完整的文件。结果记入操作记录。
func (s *Server) exportDownload(w http.ResponseWriter, r *http.Request) {
	tk, ok := s.exports.redeem(r.URL.Query().Get("ticket"))
	if !ok {
		http.Error(w, "票据无效或已过期，请在“系统”页重新导出", http.StatusForbidden)
		return
	}
	st, err := store.Open(s.opt.DataDir)
	if err != nil {
		http.Error(w, "无法打开数据目录："+err.Error(), http.StatusInternalServerError)
		return
	}
	cl, err := st.Cluster()
	if err != nil {
		http.Error(w, "无法读取设置："+err.Error(), http.StatusInternalServerError)
		return
	}
	name := fmt.Sprintf("cc-cluster-%s-%s.tar.gz", cl.Name, time.Now().Format("20060102-150405"))
	if tk.withHome {
		name = strings.TrimSuffix(name, ".tar.gz") + "-home.tar.gz"
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	if !tk.withHome {
		var buf bytes.Buffer
		_, res, err := backup.ExportStore(st, &buf, s.opt.Version, false)
		if err == nil && len(res.Skipped) > 0 {
			err = fmt.Errorf("%d 个文件无法读取：%s", len(res.Skipped), strings.Join(res.Skipped, "、"))
		}
		if err != nil {
			http.Error(w, "导出失败："+err.Error(), http.StatusInternalServerError)
			return
		}
		h.Set("Content-Type", "application/gzip")
		h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		h.Set("Content-Length", strconv.Itoa(buf.Len()))
		_, _ = w.Write(buf.Bytes())
		return
	}
	h.Set("Content-Type", "application/gzip")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	if _, _, err := backup.ExportStore(st, w, s.opt.Version, true); err != nil {
		panic(http.ErrAbortHandler)
	}
}
