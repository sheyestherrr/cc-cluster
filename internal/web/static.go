package web

import (
	"bytes"
	"compress/gzip"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

// staticFiles 提供嵌入的网页文件。
//   - 文本类文件（脚本、样式、页面、SVG、JSON）在浏览器接受时以 gzip 发送：主包约 1/3 大小。
//     嵌入的文件不会变，压缩结果按路径缓存在内存中，每个文件只压缩一次。
//   - assets/ 下的文件名带内容哈希，内容变了名字就变，可长期缓存；其余（index.html）每次向服务核对。
type staticFiles struct {
	fsys  fs.FS
	files http.Handler
	mu    sync.Mutex
	gz    map[string][]byte
}

func newStaticFiles(fsys fs.FS) *staticFiles {
	return &staticFiles{fsys: fsys, files: http.FileServerFS(fsys), gz: map[string][]byte{}}
}

// compressible 报告文件是否值得压缩：字体与图片本身已压缩。
func compressible(name string) bool {
	switch path.Ext(name) {
	case ".js", ".css", ".html", ".svg", ".json", ".txt", ".map":
		return true
	}
	return false
}

// acceptsGzip 报告请求是否接受 gzip（不处理 q 值的细节，只排除明确写了 q=0 的）。
func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(name), "gzip") {
			q := strings.ReplaceAll(params, " ", "")
			return q != "q=0" && q != "q=0.0" && q != "q=0.00" && q != "q=0.000"
		}
	}
	return false
}

// gzipped 返回文件 name 压缩后的内容；文件不存在时返回错误。
func (s *staticFiles) gzipped(name string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b, ok := s.gz[name]; ok {
		return b, nil
	}
	raw, err := fs.ReadFile(s.fsys, name)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	_, _ = zw.Write(raw)
	if err := zw.Close(); err != nil {
		return nil, err
	}
	s.gz[name] = buf.Bytes()
	return buf.Bytes(), nil
}

func (s *staticFiles) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	h := w.Header()
	if strings.HasPrefix(name, "assets/") {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	if !compressible(name) {
		s.files.ServeHTTP(w, r)
		return
	}
	h.Add("Vary", "Accept-Encoding")
	// 带 Range 的请求交给文件服务按原始内容处理；/index.html 由文件服务重定向到 /。
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) || r.Header.Get("Range") != "" || !acceptsGzip(r) || r.URL.Path == "/index.html" {
		s.files.ServeHTTP(w, r)
		return
	}
	b, err := s.gzipped(name)
	if err != nil {
		s.files.ServeHTTP(w, r)
		return
	}
	if ctype := mime.TypeByExtension(path.Ext(name)); ctype != "" {
		h.Set("Content-Type", ctype)
	}
	h.Set("Content-Encoding", "gzip")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(b)
}
