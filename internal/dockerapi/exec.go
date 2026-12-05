package dockerapi

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// demux 拆开 Docker 的多路复用流（非 TTY 的 attach / logs / exec 输出）。
// 每一帧是 8 字节头（第 0 字节为流编号，后 4 字节为大端长度）加载荷。
func demux(r io.Reader, stdout, stderr io.Writer) error {
	var hdr [8]byte
	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("读取输出流帧头: %w", err)
		}
		w := stdout
		if hdr[0] == 2 {
			w = stderr
		}
		if _, err := io.CopyN(w, r, int64(binary.BigEndian.Uint32(hdr[4:]))); err != nil {
			return fmt.Errorf("读取输出流载荷: %w", err)
		}
	}
}

// ExecOptions 是 exec 的可选项。
type ExecOptions struct {
	User string
	Env  []string
}

// Exec 在运行中的容器里执行命令并等它结束。命令不接标准输入。
func (c *Client) Exec(ctx context.Context, container string, cmd []string, opt ExecOptions) (RunResult, error) {
	var created struct {
		ID string `json:"Id"`
	}
	body := map[string]any{"AttachStdout": true, "AttachStderr": true, "Cmd": cmd}
	if opt.User != "" {
		body["User"] = opt.User
	}
	if len(opt.Env) > 0 {
		body["Env"] = opt.Env
	}
	if err := c.do(ctx, http.MethodPost, "/containers/"+container+"/exec", nil, body, &created); err != nil {
		return RunResult{}, err
	}

	// 不请求连接升级：守护进程直接在应答体里写多路复用流，命令结束后关闭连接。
	resp, err := c.request(ctx, http.MethodPost, "/exec/"+created.ID+"/start", nil, "application/json",
		bytes.NewReader([]byte(`{"Detach":false,"Tty":false}`)))
	if err != nil {
		return RunResult{}, err
	}
	var o, e bytes.Buffer
	err = demux(resp.Body, &o, &e)
	resp.Body.Close()
	if err != nil {
		return RunResult{}, err
	}

	var st struct {
		ExitCode int  `json:"ExitCode"`
		Running  bool `json:"Running"`
	}
	if err := c.do(ctx, http.MethodGet, "/exec/"+created.ID+"/json", nil, nil, &st); err != nil {
		return RunResult{}, err
	}
	if st.Running {
		return RunResult{}, fmt.Errorf("docker: exec 的输出流已结束但进程仍在运行")
	}
	return RunResult{ExitCode: st.ExitCode, Stdout: o.String(), Stderr: e.String()}, nil
}

// TTYOptions 是带终端的 exec 的设置。
type TTYOptions struct {
	Dir  string   // 工作目录（容器内的路径）
	Env  []string // 追加的环境变量
	Rows int      // 终端的初始行数；为 0 时由守护进程决定
	Cols int
}

// TTY 是一个带终端的 exec：Conn 是与容器内终端之间的原始字节流，读到的是终端的输出，写入的是键盘输入。
type TTY struct {
	ID   string
	Conn io.ReadWriteCloser
}

// ExecTTY 在运行中的容器里以终端方式启动命令，不等它结束。ctx 只用于建立连接；
// 之后连接一直可用，直到命令结束（读到 EOF）或调用方关闭 Conn。
func (c *Client) ExecTTY(ctx context.Context, container string, cmd []string, opt TTYOptions) (*TTY, error) {
	var created struct {
		ID string `json:"Id"`
	}
	body := map[string]any{"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Tty": true, "Cmd": cmd}
	if opt.Dir != "" {
		body["WorkingDir"] = opt.Dir
	}
	if len(opt.Env) > 0 {
		body["Env"] = opt.Env
	}
	start := map[string]any{"Detach": false, "Tty": true}
	if opt.Rows > 0 && opt.Cols > 0 {
		// 创建时就给出尺寸，程序第一次读取终端尺寸时即为正确的值（API 1.42 起支持；更早的版本忽略此字段）。
		body["ConsoleSize"] = []int{opt.Rows, opt.Cols}
		start["ConsoleSize"] = []int{opt.Rows, opt.Cols}
	}
	if err := c.do(ctx, http.MethodPost, "/containers/"+container+"/exec", nil, body, &created); err != nil {
		return nil, err
	}
	b, err := json.Marshal(start)
	if err != nil {
		return nil, err
	}
	// 请求连接升级：守护进程应答 101 后，这条连接改为双向的原始字节流（终端方式下不分 stdout 与 stderr）。
	resp, err := c.upgrade(ctx, "/exec/"+created.ID+"/start", b)
	if err != nil {
		return nil, err
	}
	return &TTY{ID: created.ID, Conn: resp}, nil
}

// upgrade 发出请求连接升级的 POST，返回升级后的连接。守护进程没有升级时报错。
func (c *Client) upgrade(ctx context.Context, path string, body []byte) (io.ReadWriteCloser, error) {
	u := "http://docker"
	if c.version != "" {
		u += "/v" + c.version
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer resp.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return nil, &Error{Status: resp.StatusCode, Message: strings.TrimSpace(string(msg))}
	}
	rw, ok := resp.Body.(io.ReadWriteCloser)
	if !ok {
		resp.Body.Close()
		return nil, fmt.Errorf("docker: 升级后的连接不可写")
	}
	return rw, nil
}

// ExecResize 调整带终端的 exec 的尺寸，容器内的程序随即收到 SIGWINCH（尺寸未变时不会收到）。
func (c *Client) ExecResize(ctx context.Context, id string, rows, cols int) error {
	q := url.Values{"h": {strconv.Itoa(rows)}, "w": {strconv.Itoa(cols)}}
	return c.do(ctx, http.MethodPost, "/exec/"+id+"/resize", q, nil, nil)
}

// ExecState 读取 exec 的状态：是否仍在运行，结束时的退出码。
func (c *Client) ExecState(ctx context.Context, id string) (running bool, code int, err error) {
	var st struct {
		ExitCode int  `json:"ExitCode"`
		Running  bool `json:"Running"`
	}
	if err := c.do(ctx, http.MethodGet, "/exec/"+id+"/json", nil, nil, &st); err != nil {
		return false, 0, err
	}
	return st.Running, st.ExitCode, nil
}

// ExecInput 在运行中的容器里执行命令，把 in 的内容写入它的标准输入，等它结束后收集输出。
// 升级后的连接不能只关闭写入的一侧，命令读不到标准输入的结束，须按约定的长度读取（例如 head -c）。
// 读取 in 出错时关闭连接，命令随即读到标准输入的结束；ctx 结束时同样关闭连接。命令提前结束、写入失败时
// 不关闭，照常读完输出。命令结束后返回其结果；写入失败时同时返回错误，调用方先看退出码与标准错误。
func (c *Client) ExecInput(ctx context.Context, container string, cmd []string, in io.Reader) (RunResult, error) {
	var created struct {
		ID string `json:"Id"`
	}
	body := map[string]any{"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Cmd": cmd}
	if err := c.do(ctx, http.MethodPost, "/containers/"+container+"/exec", nil, body, &created); err != nil {
		return RunResult{}, err
	}
	conn, err := c.upgrade(ctx, "/exec/"+created.ID+"/start", []byte(`{"Detach":false,"Tty":false}`))
	if err != nil {
		return RunResult{}, err
	}
	var once sync.Once
	closeConn := func() { once.Do(func() { _ = conn.Close() }) }
	defer context.AfterFunc(ctx, closeConn)()
	defer closeConn()

	written := make(chan error, 1)
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, rerr := in.Read(buf)
			if n > 0 {
				if _, err := conn.Write(buf[:n]); err != nil {
					written <- err
					return
				}
			}
			if rerr == io.EOF {
				written <- nil
				return
			}
			if rerr != nil {
				closeConn()
				written <- rerr
				return
			}
		}
	}()
	var o, e bytes.Buffer
	derr := demux(conn, &o, &e)
	closeConn()
	// 命令已结束：写入已完成，或因连接关闭而失败。in 一直读不出数据时不等它，直到 ctx 结束。
	var werr error
	select {
	case werr = <-written:
	case <-ctx.Done():
		werr = ctx.Err()
	}
	// 命令提前结束时守护进程带着未读的输入关闭连接，这一侧读输出可能报连接被重置，已缓冲的输出随之丢失；
	// 退出码照常向守护进程查询，输出只作参考。
	running, code, err := c.ExecState(ctx, created.ID)
	switch {
	case err != nil && werr != nil:
		return RunResult{}, fmt.Errorf("写入标准输入: %w", werr)
	case err != nil && derr != nil:
		return RunResult{}, derr
	case err != nil:
		return RunResult{}, err
	case running:
		return RunResult{}, fmt.Errorf("docker: exec 的输出流已结束但进程仍在运行")
	}
	res := RunResult{ExitCode: code, Stdout: o.String(), Stderr: e.String()}
	switch {
	case werr != nil:
		return res, fmt.Errorf("写入标准输入: %w", werr)
	case derr != nil:
		return res, derr
	}
	return res, nil
}

// File 是要放进容器的一个文件。
type File struct {
	Data []byte
	Mode int64
}

// CopyTo 把一组文件写进容器的 dir 目录，属主为容器内的 root。
// 文件内容经请求体传输，不出现在命令行和容器元数据里，适合带凭据的配置。
func (c *Client) CopyTo(ctx context.Context, container, dir string, files map[string]File) error {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	now := time.Now()
	for _, n := range names {
		f := files[n]
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: f.Mode, Size: int64(len(f.Data)), ModTime: now, Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		if _, err := tw.Write(f.Data); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	resp, err := c.request(ctx, http.MethodPut, "/containers/"+container+"/archive", url.Values{"path": {dir}}, "application/x-tar", &buf)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// maxCopyFrom 是 CopyFrom 读取单个文件的上限。
const maxCopyFrom = 1 << 20

// CopyFrom 读出容器里的一个普通文件；容器不必在运行。文件不存在时返回的错误满足 IsNotFound。
func (c *Client) CopyFrom(ctx context.Context, container, file string) ([]byte, error) {
	resp, err := c.request(ctx, http.MethodGet, "/containers/"+container+"/archive", url.Values{"path": {file}}, "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	tr := tar.NewReader(resp.Body)
	hdr, err := tr.Next()
	if err != nil {
		return nil, fmt.Errorf("读取容器文件 %s: %w", file, err)
	}
	if hdr.Typeflag != tar.TypeReg {
		return nil, fmt.Errorf("容器中的 %s 不是普通文件", file)
	}
	if hdr.Size > maxCopyFrom {
		return nil, fmt.Errorf("容器中的 %s 超过 %d 字节", file, maxCopyFrom)
	}
	return io.ReadAll(io.LimitReader(tr, maxCopyFrom))
}
