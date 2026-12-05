package dockerapi

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeDaemon 在临时目录的 Unix socket 上起一个假的 Docker 守护进程。
func fakeDaemon(t *testing.T, apiVersion string, h http.Handler) *Client {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/version", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(Version{Version: "test", APIVersion: apiVersion, MinAPIVersion: "1.24"})
	})
	if h != nil {
		mux.Handle("/", h)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	c, err := New(context.Background(), "unix://"+sock)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func frame(stream byte, payload string) []byte {
	hdr := make([]byte, 8)
	hdr[0] = stream
	binary.BigEndian.PutUint32(hdr[4:], uint32(len(payload)))
	return append(hdr, payload...)
}

func TestVersionNegotiation(t *testing.T) {
	if c := fakeDaemon(t, "1.54", nil); c.APIVersion() != maxAPIVersion {
		t.Errorf("新守护进程应封顶到 %s，得到 %s", maxAPIVersion, c.APIVersion())
	}
	if c := fakeDaemon(t, "1.41", nil); c.APIVersion() != "1.41" {
		t.Errorf("旧守护进程应使用它自己的版本，得到 %s", c.APIVersion())
	}

	sock := filepath.Join(t.TempDir(), "old.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(Version{APIVersion: "1.39"})
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	if _, err := New(context.Background(), "unix://"+sock); err == nil {
		t.Error("低于最低版本的守护进程应被拒绝")
	}
	if _, err := New(context.Background(), "tcp://127.0.0.1:2375"); err == nil {
		t.Error("非 unix:// 地址应被拒绝")
	}
}

func TestVersionLess(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{{"1.40", "1.44", true}, {"1.44", "1.40", false}, {"1.9", "1.10", true}, {"1.44", "1.44", false}, {"1.54", "2.0", true}}
	for _, c := range cases {
		if got := versionLess(c.a, c.b); got != c.want {
			t.Errorf("versionLess(%s,%s)=%v", c.a, c.b, got)
		}
	}
}

func TestErrorsAndNotModified(t *testing.T) {
	c := fakeDaemon(t, "1.44", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/gone/json"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"No such container: gone"}`))
		case strings.HasSuffix(r.URL.Path, "/containers/up/start"):
			w.WriteHeader(http.StatusNotModified)
		case strings.HasSuffix(r.URL.Path, "/containers/gone/stop"), r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"no such container"}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("plain text failure"))
		}
	}))
	ctx := context.Background()

	_, err := c.ContainerInspect(ctx, "gone")
	if !IsNotFound(err) || !strings.Contains(err.Error(), "No such container") {
		t.Errorf("404 应映射为 IsNotFound 并带上守护进程的消息: %v", err)
	}
	if err := c.ContainerStart(ctx, "up"); err != nil {
		t.Errorf("启动已在运行的容器（304）应视为成功: %v", err)
	}
	if err := c.ContainerStop(ctx, "gone", 0); err != nil {
		t.Errorf("停止不存在的容器不应报错: %v", err)
	}
	if err := c.ContainerRemove(ctx, "gone"); err != nil {
		t.Errorf("删除不存在的容器不应报错: %v", err)
	}
	if _, err := c.Info(ctx); err == nil || IsNotFound(err) || !strings.Contains(err.Error(), "plain text failure") {
		t.Errorf("非 JSON 的错误体应原样带回: %v", err)
	}
}

func TestDemux(t *testing.T) {
	var in bytes.Buffer
	in.Write(frame(1, "out-1 "))
	in.Write(frame(2, "err-1"))
	in.Write(frame(1, "out-2"))
	var o, e bytes.Buffer
	if err := demux(&in, &o, &e); err != nil {
		t.Fatal(err)
	}
	if o.String() != "out-1 out-2" || e.String() != "err-1" {
		t.Fatalf("拆流结果不对: %q %q", o.String(), e.String())
	}
	if err := demux(bytes.NewReader(frame(1, "abcdef")[:10]), io.Discard, io.Discard); err == nil {
		t.Fatal("截断的帧应报错")
	}
	if err := demux(bytes.NewReader([]byte{1, 0, 0}), io.Discard, io.Discard); err == nil {
		t.Fatal("截断的帧头应报错")
	}
}

func TestExecCollectsOutputAndExitCode(t *testing.T) {
	var gotCreate map[string]any
	c := fakeDaemon(t, "1.44", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/gw/exec"):
			_ = json.NewDecoder(r.Body).Decode(&gotCreate)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"Id":"e1"}`))
		case strings.HasSuffix(r.URL.Path, "/exec/e1/start"):
			w.Header().Set("Content-Type", "application/vnd.docker.raw-stream")
			_, _ = w.Write(frame(1, "hello\n"))
			_, _ = w.Write(frame(2, "warn\n"))
		case strings.HasSuffix(r.URL.Path, "/exec/e1/json"):
			_, _ = w.Write([]byte(`{"ExitCode":3,"Running":false}`))
		default:
			http.NotFound(w, r)
		}
	}))
	res, err := c.Exec(context.Background(), "gw", []string{"sh", "-c", "x"}, ExecOptions{User: "0"})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 3 || res.Stdout != "hello\n" || res.Stderr != "warn\n" {
		t.Fatalf("exec 结果不对: %+v", res)
	}
	if gotCreate["User"] != "0" || gotCreate["AttachStdout"] != true {
		t.Fatalf("exec 创建请求不对: %v", gotCreate)
	}
}

func TestExecTTYUpgradesAndEchoes(t *testing.T) {
	var gotCreate, gotStart map[string]any
	var resized string
	c := fakeDaemon(t, "1.44", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/w1/exec"):
			_ = json.NewDecoder(r.Body).Decode(&gotCreate)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"Id":"t1"}`))
		case strings.HasSuffix(r.URL.Path, "/exec/t1/start"):
			_ = json.NewDecoder(r.Body).Decode(&gotStart)
			if r.Header.Get("Upgrade") != "tcp" {
				http.Error(w, "需要升级", http.StatusBadRequest)
				return
			}
			conn, buf, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			_, _ = buf.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			_ = buf.Flush()
			// 回显输入，读到 "exit" 时结束。
			line := make([]byte, 64)
			for {
				n, err := buf.Read(line)
				if err != nil {
					return
				}
				_, _ = conn.Write([]byte("echo:" + string(line[:n])))
				if strings.Contains(string(line[:n]), "exit") {
					return
				}
			}
		case strings.HasSuffix(r.URL.Path, "/exec/t1/resize"):
			resized = r.URL.Query().Get("h") + "x" + r.URL.Query().Get("w")
		case strings.HasSuffix(r.URL.Path, "/exec/t1/json"):
			_, _ = w.Write([]byte(`{"ExitCode":0,"Running":false}`))
		default:
			http.NotFound(w, r)
		}
	}))
	ctx, cancel := context.WithCancel(context.Background())
	tty, err := c.ExecTTY(ctx, "w1", []string{"bash", "-l"}, TTYOptions{Dir: "/work", Env: []string{"TERM=xterm-256color"}, Rows: 40, Cols: 120})
	if err != nil {
		t.Fatal(err)
	}
	// 连接建立后取消 ctx 不影响这条连接。
	cancel()
	if gotCreate["Tty"] != true || gotCreate["AttachStdin"] != true || gotCreate["WorkingDir"] != "/work" {
		t.Fatalf("exec 创建请求不对: %v", gotCreate)
	}
	if fmt.Sprint(gotStart["ConsoleSize"]) != "[40 120]" || gotStart["Tty"] != true {
		t.Fatalf("exec 启动请求不对: %v", gotStart)
	}
	if _, err := tty.Conn.Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 64)
	n, err := tty.Conn.Read(got)
	if err != nil || string(got[:n]) != "echo:hi" {
		t.Fatalf("回显不对: %q %v", got[:n], err)
	}
	if err := c.ExecResize(context.Background(), "t1", 50, 160); err != nil || resized != "50x160" {
		t.Fatalf("调整尺寸: %q %v", resized, err)
	}
	_, _ = tty.Conn.Write([]byte("exit"))
	rest, _ := io.ReadAll(tty.Conn)
	if string(rest) != "echo:exit" {
		t.Fatalf("结束前的输出不对: %q", rest)
	}
	_ = tty.Conn.Close()
	if running, code, err := c.ExecState(context.Background(), "t1"); err != nil || running || code != 0 {
		t.Fatalf("exec 状态: %v %d %v", running, code, err)
	}
}

func TestExecTTYWithoutUpgradeFails(t *testing.T) {
	c := fakeDaemon(t, "1.44", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/exec") {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"Id":"t2"}`))
			return
		}
		http.Error(w, "container is not running", http.StatusConflict)
	}))
	_, err := c.ExecTTY(context.Background(), "w1", []string{"sh"}, TTYOptions{})
	var de *Error
	if !errors.As(err, &de) || de.Status != http.StatusConflict || !strings.Contains(de.Message, "not running") {
		t.Fatalf("应报出守护进程的错误: %v", err)
	}
}

// inputDaemon 是带标准输入的 exec 的假守护进程：升级连接后读取至多 want 字节（相当于 head -c），
// 把读到的内容写回标准输出，再以 code 结束。want 为负时什么都不读，等连接关闭。
func inputDaemon(t *testing.T, want int, code int, gotCreate *map[string]any) *Client {
	return fakeDaemon(t, "1.44", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/w1/exec"):
			_ = json.NewDecoder(r.Body).Decode(gotCreate)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"Id":"i1"}`))
		case strings.HasSuffix(r.URL.Path, "/exec/i1/start"):
			// 启动请求的正文（JSON）先读完，之后的字节才是标准输入。
			_, _ = io.Copy(io.Discard, r.Body)
			if r.Header.Get("Upgrade") != "tcp" {
				http.Error(w, "需要升级", http.StatusBadRequest)
				return
			}
			conn, buf, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			_, _ = buf.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			_ = buf.Flush()
			if want < 0 {
				_, _ = io.Copy(io.Discard, buf)
				return
			}
			got := make([]byte, want)
			n, _ := io.ReadFull(buf, got)
			_, _ = conn.Write(frame(1, fmt.Sprintf("%d:%s", n, got[:n])))
			_, _ = conn.Write(frame(2, "done"))
		case strings.HasSuffix(r.URL.Path, "/exec/i1/json"):
			_, _ = fmt.Fprintf(w, `{"ExitCode":%d,"Running":false}`, code)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestExecInputWritesStdin(t *testing.T) {
	var gotCreate map[string]any
	c := inputDaemon(t, 5, 0, &gotCreate)
	res, err := c.ExecInput(context.Background(), "w1", []string{"sh", "-c", "head -c 5"}, strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || res.Stdout != "5:hello" || res.Stderr != "done" {
		t.Fatalf("结果不对: %+v", res)
	}
	if gotCreate["AttachStdin"] != true || gotCreate["Tty"] != nil {
		t.Fatalf("exec 创建请求不对: %v", gotCreate)
	}
}

func TestExecInputCommandEndsEarly(t *testing.T) {
	var gotCreate map[string]any
	c := inputDaemon(t, 2, 4, &gotCreate)
	// 命令只读 2 字节就以 4 结束：其余的写入失败或留在缓冲区中，都不应卡住，退出码照常返回（输出可能丢失）。
	res, _ := c.ExecInput(context.Background(), "w1", []string{"sh"}, bytes.NewReader(make([]byte, 4<<20)))
	if res.ExitCode != 4 || (res.Stdout != "" && !strings.HasPrefix(res.Stdout, "2:")) {
		t.Fatalf("结果不对: %+v", res)
	}
}

func TestExecInputStopsWithContext(t *testing.T) {
	var gotCreate map[string]any
	c := inputDaemon(t, -1, 0, &gotCreate)
	// 标准输入一直没有数据（如上传的一方停住）：ctx 结束时关闭连接并返回，不一直等下去。
	pr, pw := io.Pipe()
	defer pw.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.ExecInput(ctx, "w1", []string{"sh"}, pr); err == nil {
		t.Fatal("应当报错")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("等了 %v 才返回", d)
	}
}

func TestCopyToSendsTar(t *testing.T) {
	got := map[string]string{}
	var mode int64
	var path string
	c := fakeDaemon(t, "1.44", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Query().Get("path")
		tr := tar.NewReader(r.Body)
		for {
			h, err := tr.Next()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(tr)
			got[h.Name] = string(b)
			mode = h.Mode
			if h.Uid != 0 || h.Gid != 0 {
				t.Errorf("文件属主应为容器内 root: %d:%d", h.Uid, h.Gid)
			}
		}
	}))
	err := c.CopyTo(context.Background(), "gw", "/var/lib/ccgw", map[string]File{"config.new.yaml": {Data: []byte("{}"), Mode: 0o600}})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/var/lib/ccgw" || got["config.new.yaml"] != "{}" || mode != 0o600 {
		t.Fatalf("上传内容不对: path=%s files=%v mode=%o", path, got, mode)
	}
}

func TestSplitImageRef(t *testing.T) {
	for ref, want := range map[string][2]string{
		"ghcr.io/o/gw:v0.0.3":     {"ghcr.io/o/gw", "v0.0.3"},
		"gw":                      {"gw", "latest"},
		"localhost:5000/gw":       {"localhost:5000/gw", "latest"},
		"localhost:5000/gw:dev":   {"localhost:5000/gw", "dev"},
		"ghcr.io/o/gw@sha256:abc": {"ghcr.io/o/gw", "sha256:abc"},
	} {
		if repo, tag := splitImageRef(ref); repo != want[0] || tag != want[1] {
			t.Errorf("splitImageRef(%q) = %q %q", ref, repo, tag)
		}
	}
}

func TestImagePull(t *testing.T) {
	var query string
	body := `{"status":"Pulling from o/gw","id":"v0.0.3"}` + "\n" + `{"status":"Downloading","id":"abc123"}` + "\n" + `{"status":"Status: Downloaded newer image for ghcr.io/o/gw:v0.0.3"}` + "\n"
	c := fakeDaemon(t, "1.44", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/images/create") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		query = r.URL.RawQuery
		_, _ = w.Write([]byte(body))
	}))
	var seen []string
	if err := c.ImagePull(context.Background(), "ghcr.io/o/gw:v0.0.3", func(s string) { seen = append(seen, s) }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query, "fromImage=ghcr.io%2Fo%2Fgw") || !strings.Contains(query, "tag=v0.0.3") {
		t.Fatalf("应分开传仓库和标签: %s", query)
	}
	// 逐层的进度不往外报，只报整体的那几句。
	if len(seen) != 1 || !strings.Contains(seen[0], "Downloaded newer image") {
		t.Fatalf("进度不对: %q", seen)
	}

	// 拉取中途的失败在应答体里，状态码仍是 200。
	body = `{"status":"Pulling from o/gw","id":"v9"}` + "\n" + `{"error":"manifest unknown"}` + "\n"
	if err := c.ImagePull(context.Background(), "ghcr.io/o/gw:v9", nil); err == nil || !strings.Contains(err.Error(), "manifest unknown") {
		t.Fatalf("应答体里的错误应当报出来: %v", err)
	}
}

func TestImageListAndRemove(t *testing.T) {
	var got []string
	c := fakeDaemon(t, "1.44", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path+" "+r.URL.Query().Get("filters"))
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`[{"Id":"sha256:1","RepoTags":["r/x-gateway:v0.0.1"],"Created":5,"Size":7}]`))
			return
		}
		_, _ = w.Write([]byte(`[{"Untagged":"r/x-gateway:v0.0.1"}]`))
	}))
	imgs, err := c.ImageList(context.Background(), "r/x-*")
	if err != nil || len(imgs) != 1 || imgs[0].RepoTags[0] != "r/x-gateway:v0.0.1" || imgs[0].Size != 7 || imgs[0].Created != 5 {
		t.Fatalf("镜像列表不对: %+v %v", imgs, err)
	}
	if err := c.ImageRemove(context.Background(), "r/x-gateway:v0.0.1"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !strings.HasSuffix(got[0], `/images/json {"reference":["r/x-*"]}`) || !strings.HasPrefix(got[1], "DELETE ") || !strings.HasSuffix(got[1], "/images/r/x-gateway:v0.0.1 ") {
		t.Fatalf("请求不对: %q", got)
	}
}

func TestContainerListAll(t *testing.T) {
	var q string
	c := fakeDaemon(t, "1.44", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q = r.URL.RawQuery
		_, _ = w.Write([]byte(`[{"Id":"abc","Image":"img:1","ImageID":"sha256:9"}]`))
	}))
	out, err := c.ContainerList(context.Background(), nil)
	if err != nil || len(out) != 1 || out[0].Image != "img:1" || out[0].ImageID != "sha256:9" {
		t.Fatalf("列表结果不对: %+v %v", out, err)
	}
	if strings.Contains(q, "filters") || !strings.Contains(q, "all=1") {
		t.Fatalf("不带标签时应列出全部容器（含已停止的）: %s", q)
	}
}

func TestContainerListFiltersByLabel(t *testing.T) {
	var filters string
	c := fakeDaemon(t, "1.44", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		filters = r.URL.Query().Get("filters")
		_, _ = w.Write([]byte(`[{"Id":"abc","Names":["/cc-w-a"],"State":"running"}]`))
	}))
	out, err := c.ContainerList(context.Background(), map[string]string{"cc-cluster.cluster": "cc"})
	if err != nil || len(out) != 1 || out[0].ID != "abc" {
		t.Fatalf("列表结果不对: %+v %v", out, err)
	}
	if !strings.Contains(filters, `"cc-cluster.cluster=cc"`) {
		t.Fatalf("应按标签过滤: %s", filters)
	}
}
