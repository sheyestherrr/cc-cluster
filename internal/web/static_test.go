package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestStaticFiles(t *testing.T) {
	js := strings.Repeat("console.log('cc-cluster');\n", 200)
	h := newStaticFiles(fstest.MapFS{
		"index.html":            {Data: []byte("<!doctype html><title>cc-cluster</title>")},
		"assets/app-abc.js":     {Data: []byte(js)},
		"assets/font-abc.woff2": {Data: []byte("wOF2....")},
	})
	get := func(p, enc string, hdr ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", p, nil)
		if enc != "" {
			req.Header.Set("Accept-Encoding", enc)
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	gunzip := func(b []byte) string {
		zr, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(zr)
		return string(out)
	}

	rec := get("/assets/app-abc.js", "br, gzip, deflate")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" || gunzip(rec.Body.Bytes()) != js || rec.Body.Len() >= len(js)/5 {
		t.Fatalf("脚本应以 gzip 发送: %d %v %d", rec.Code, rec.Header(), rec.Body.Len())
	}
	if rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" || rec.Header().Get("Vary") != "Accept-Encoding" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/javascript") {
		t.Fatalf("脚本的响应头不对: %v", rec.Header())
	}
	// 第二次取的是缓存的压缩结果，内容相同。
	if again := get("/assets/app-abc.js", "gzip"); !bytes.Equal(again.Body.Bytes(), rec.Body.Bytes()) {
		t.Fatal("两次压缩的结果应相同")
	}

	for _, enc := range []string{"", "gzip;q=0", "deflate"} {
		if rec := get("/assets/app-abc.js", enc); rec.Header().Get("Content-Encoding") != "" || rec.Body.String() != js {
			t.Fatalf("不接受 gzip（%q）时应发送原文: %v", enc, rec.Header())
		}
	}
	if rec := get("/assets/app-abc.js", "gzip", "Range", "bytes=0-9"); rec.Code != http.StatusPartialContent || rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("Range 请求应按原文处理: %d %v", rec.Code, rec.Header())
	}

	rec = get("/", "gzip")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-cache" || !strings.Contains(gunzip(rec.Body.Bytes()), "<title>cc-cluster</title>") || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("首页的响应不对: %d %v", rec.Code, rec.Header())
	}
	if rec := get("/assets/font-abc.woff2", "gzip"); rec.Header().Get("Content-Encoding") != "" || rec.Header().Get("Vary") != "" || rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("字体不应压缩，但应长期缓存: %v", rec.Header())
	}
	if rec := get("/assets/missing.js", "gzip"); rec.Code != http.StatusNotFound {
		t.Fatalf("不存在的文件应返回 404: %d", rec.Code)
	}
}
