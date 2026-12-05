package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
)

// 不带 Content-Length 或超过上限的上传在读取请求体、连接 Docker 之前拒绝。
func TestUploadChecksSizeFirst(t *testing.T) {
	srv, h := newTestServer(t)
	for _, c := range []struct {
		size int64
		want string
	}{
		{-1, "Content-Length"},
		{engine.MaxUploadBytes + 1, "超过上限 100 MB"},
	} {
		body := &countReader{r: strings.NewReader("x")}
		req := httptest.NewRequest(http.MethodPost, "/api/slots/work/upload?name=a.png", body)
		req.Host = "127.0.0.1:7878"
		req.Header.Set(TokenHeader, srv.Token())
		req.ContentLength = c.size
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		out, _ := io.ReadAll(rec.Result().Body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(string(out), c.want) {
			t.Errorf("大小 %d：应以 400 拒绝并写明 %q，得到 %d %s", c.size, c.want, rec.Code, out)
		}
		if body.n != 0 {
			t.Errorf("大小 %d：不应读取请求体，读了 %d 字节", c.size, body.n)
		}
	}
}

type countReader struct {
	r io.Reader
	n int
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}
