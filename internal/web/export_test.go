package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/backup"
)

// 先取票据再下载；票据只能用一次；下载的文件可以导入；导出记入操作记录。
func TestExportDownload(t *testing.T) {
	srv, h := newTestServer(t)
	const host = "127.0.0.1:7878"
	if code, _, _ := do(t, h, "POST", "/api/export", host, "", `{}`); code != http.StatusUnauthorized {
		t.Fatalf("没有令牌不应能取票据: %d", code)
	}
	ticket := func(withHome bool) string {
		t.Helper()
		body := `{"with_home":false}`
		if withHome {
			body = `{"with_home":true}`
		}
		code, _, raw := do(t, h, "POST", "/api/export", host, srv.Token(), body)
		var out struct{ Data struct{ Ticket string } }
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &out) != nil || len(out.Data.Ticket) != 32 {
			t.Fatalf("取票据失败: %d %s", code, raw)
		}
		return out.Data.Ticket
	}
	download := func(k string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/api/export?ticket="+k, nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := download("0123456789abcdef0123456789abcdef"); rec.Code != http.StatusForbidden {
		t.Fatalf("无效的票据应被拒绝: %d", rec.Code)
	}
	k := ticket(false)
	rec := download(k)
	cd := rec.Header().Get("Content-Disposition")
	if rec.Code != http.StatusOK || !strings.HasPrefix(cd, `attachment; filename=cc-cluster-t-`) || strings.Contains(cd, "-home") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("下载的响应不对: %d %v", rec.Code, rec.Header())
	}
	dir := filepath.Join(t.TempDir(), "restored")
	m, _, err := backup.Import(bytes.NewReader(rec.Body.Bytes()), dir, nil)
	if err != nil || m.Cluster != "t" || m.WithHome {
		t.Fatalf("下载的文件应能导入: %v %+v", err, m)
	}
	if rec := download(k); rec.Code != http.StatusForbidden {
		t.Fatalf("票据只能用一次: %d", rec.Code)
	}

	rec = download(ticket(true))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), "-home.tar.gz") {
		t.Fatalf("含 HOME 的下载不对: %d %v", rec.Code, rec.Header())
	}
	if m, _, err := backup.Import(bytes.NewReader(rec.Body.Bytes()), filepath.Join(t.TempDir(), "full"), nil); err != nil || !m.WithHome {
		t.Fatalf("含 HOME 的文件应能导入: %v %+v", err, m)
	}

	ops, err := os.ReadFile(filepath.Join(srv.opt.DataDir, "ops.jsonl"))
	if err != nil || strings.Count(string(ops), `"op":"export"`) != 2 || !strings.Contains(string(ops), "含各槽位的 HOME") {
		t.Fatalf("导出应记入操作记录: %v\n%s", err, ops)
	}
}
