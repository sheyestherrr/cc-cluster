package engine

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestTerminalCommand(t *testing.T) {
	argv, file := TerminalCommand([]string{"claude", "--resume"})
	if !strings.HasPrefix(file, "/tmp/.") || len(file) != len("/tmp/.")+16 {
		t.Fatalf("记录文件 %q", file)
	}
	want := []string{"/bin/sh", "-c", terminalWrapper, file, "claude", "--resume"}
	if strings.Join(argv, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %q", argv)
	}
	if _, other := TerminalCommand(nil); other == file {
		t.Fatal("两次的记录文件相同")
	}
}

// 在本机模拟 docker exec -t：包装后的命令在新会话中运行，并在后台再启动一个子进程；
// 另有一个自己 setsid 的进程（相当于 Claude Code 的后台服务）。hangupScript 应结束前两个、留下第三个。
func TestHangupScript(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("依赖 /proc")
	}
	dir := t.TempDir()
	file, childFile := filepath.Join(dir, "rec"), filepath.Join(dir, "child")
	lead := exec.Command("/bin/sh", "-c", terminalWrapper, file,
		"/bin/sh", "-c", "sleep 30 & echo $! > "+childFile+"; exec sleep 30")
	lead.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := lead.Start(); err != nil {
		t.Fatal(err)
	}
	other := exec.Command("sleep", "30")
	other.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()

	readPID := func(f string) int {
		for i := 0; i < 50; i++ {
			if b, err := os.ReadFile(f); err == nil {
				if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
					return n
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("%s 未写入", f)
		return 0
	}
	if got := readPID(file); got != lead.Process.Pid {
		t.Fatalf("记录的进程号 %d，实际 %d（exec 后进程号应不变）", got, lead.Process.Pid)
	}
	child := readPID(childFile)

	if out, err := exec.Command("/bin/sh", "-c", hangupScript, "sh", file).CombinedOutput(); err != nil {
		t.Fatalf("hangupScript：%v %s", err, out)
	}
	done := make(chan error, 1)
	go func() { done <- lead.Wait() }()
	select {
	case err := <-done:
		if ee, ok := err.(*exec.ExitError); !ok || ee.Sys().(syscall.WaitStatus).Signal() != syscall.SIGHUP {
			t.Fatalf("会话首进程的结束方式：%v", err)
		}
	case <-time.After(3 * time.Second):
		_ = lead.Process.Kill()
		t.Fatal("会话首进程没有结束")
	}
	// 后台子进程：结束后由 1 号进程回收，可能短暂处于僵尸状态。
	gone := func(pid int) bool {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return true
		}
		s := string(b)
		return strings.HasPrefix(strings.TrimSpace(s[strings.LastIndex(s, ")")+1:]), "Z")
	}
	deadline := time.Now().Add(3 * time.Second)
	for !gone(child) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !gone(child) {
		_ = syscall.Kill(child, syscall.SIGKILL)
		t.Fatal("会话中的后台子进程没有结束")
	}
	if gone(other.Process.Pid) {
		t.Fatal("另一个会话中的进程也被结束了")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("记录文件未删除：%v", err)
	}
	// 记录文件已不存在时什么也不做。
	if out, err := exec.Command("/bin/sh", "-c", hangupScript, "sh", file).CombinedOutput(); err != nil {
		t.Fatalf("记录文件不存在时：%v %s", err, out)
	}
}

// 在本机运行网页终端的脚本（不经 docker，不需要 dtach）：用 Unix 套接字文件和以 setsid 启动的进程模拟 dtach 持有的终端。
func TestWebTermScripts(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("依赖 /proc")
	}
	root := t.TempDir()
	run := func(script string, args ...string) (string, int) {
		t.Helper()
		out, err := exec.Command("/bin/sh", append([]string{"-c", script}, args...)...).CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return string(out), code
	}
	mkrec := func(id string, sock bool) string {
		t.Helper()
		d := filepath.Join(root, id)
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "meta"), []byte(`{"kind":"shell"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if sock {
			ln, err := net.Listen("unix", filepath.Join(d, "sock"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = ln.Close() })
		}
		return d
	}
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }

	// t1：dtach 持有的终端；t2：连接文件还在、记录的进程号已被复用（启动时间不符）；t3：没有连接文件。
	d1 := mkrec("t1", true)
	prog, progChild := startSession(t, d1, filepath.Join(d1, "pid"))
	cli, _ := startSession(t, d1, filepath.Join(d1, "client"))
	d2 := mkrec("t2", true)
	_ = os.WriteFile(filepath.Join(d2, "pid"), []byte(fmt.Sprintf("%d 1\n", prog.Process.Pid)), 0o600)
	d3 := mkrec("t3", false)
	// 只读地列出：只列 t1，不删除记录。
	if out, _ := run(webTermList, root, ""); out != "t1\t{\"kind\":\"shell\"}\n" {
		t.Fatalf("列出：%q", out)
	}
	if !exists(d1) || !exists(d2) || !exists(d3) {
		t.Fatalf("只读地列出后记录应都在：%v %v %v", exists(d1), exists(d2), exists(d3))
	}
	// prune：同时删除其余的记录。
	if out, _ := run(webTermList, root, "prune"); out != "t1\t{\"kind\":\"shell\"}\n" {
		t.Fatalf("列出并删除：%q", out)
	}
	if !exists(d1) || exists(d2) || exists(d3) {
		t.Fatalf("删除后应只保留 t1：%v %v %v", exists(d1), exists(d2), exists(d3))
	}

	// 程序仍在运行时，cleanup 保留记录。
	if out, code := run(webTermEnd, d1, "cleanup"); code != 0 || !exists(d1) {
		t.Fatalf("cleanup：%d %s", code, out)
	}
	// detach 只结束客户端所在的会话。
	if out, code := run(webTermEnd, d1, "detach"); code != 0 || !exists(d1) {
		t.Fatalf("detach：%d %s", code, out)
	}
	if sig := waitSignal(t, cli); sig != syscall.SIGHUP {
		t.Fatalf("客户端的结束方式：%v", sig)
	}
	if !alive(prog.Process.Pid) || !alive(progChild) {
		t.Fatal("detach 不应结束程序")
	}
	// 记录的进程号已被复用时，hangup 不向它发送信号，只删除记录。
	d4 := mkrec("t4", true)
	_ = os.WriteFile(filepath.Join(d4, "pid"), []byte(fmt.Sprintf("%d 1\n", prog.Process.Pid)), 0o600)
	if out, code := run(webTermEnd, d4, "hangup"); code != 0 || exists(d4) || !alive(prog.Process.Pid) {
		t.Fatalf("进程号被复用时的 hangup：%d %s", code, out)
	}
	// hangup 结束程序所在会话中的全部进程，删除记录。
	if out, code := run(webTermEnd, d1, "hangup"); code != 0 || exists(d1) {
		t.Fatalf("hangup：%d %s", code, out)
	}
	if sig := waitSignal(t, prog); sig != syscall.SIGHUP {
		t.Fatalf("程序的结束方式：%v", sig)
	}
	waitGone(t, progChild)

	// 内层：记下自己，以程序的退出码退出并记下它。
	d5 := mkrec("t5", false)
	if _, code := run(webTermInner, d5, "/bin/sh", "-c", "exit 5"); code != 5 {
		t.Fatalf("内层的退出码：%d", code)
	}
	if b, _ := os.ReadFile(filepath.Join(d5, "code")); string(b) != "5\n" {
		t.Fatalf("记下的退出码：%q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(d5, "pid")); len(strings.Fields(string(b))) != 2 {
		t.Fatalf("记下的进程：%q", b)
	}
	// 外层在客户端结束后：有记录时用记录的退出码，没有时用客户端的。
	if _, code := run(`d=$0; (exit 3); `+webTermExit, d5); code != 5 {
		t.Fatalf("有记录时的退出码：%d", code)
	}
	if _, code := run(`d=$0; (exit 3); `+webTermExit, filepath.Join(root, "none")); code != 3 {
		t.Fatalf("没有记录时的退出码：%d", code)
	}

	// 没有 dtach 时直接运行：建立记录目录（权限 700），写入元信息，以程序的退出码退出。
	if _, err := exec.LookPath("dtach"); err == nil {
		t.Log("本机有 dtach，跳过没有 dtach 时的启动")
		return
	}
	d6 := filepath.Join(root, "sub", "t6")
	if out, code := run(webTermStart, d6, `{"kind":"claude"}`, "/bin/sh", "-c", "exit 7"); code != 7 {
		t.Fatalf("没有 dtach 时启动：%d %s", code, out)
	}
	if fi, err := os.Stat(d6); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("记录目录：%v %v", fi, err)
	}
	if b, _ := os.ReadFile(filepath.Join(d6, "meta")); string(b) != "{\"kind\":\"claude\"}\n" {
		t.Fatalf("元信息：%q", b)
	}
	pid, _ := os.ReadFile(filepath.Join(d6, "pid"))
	client, _ := os.ReadFile(filepath.Join(d6, "client"))
	if len(strings.Fields(string(pid))) != 2 || string(pid) != string(client) {
		t.Fatalf("没有 dtach 时程序与客户端是同一个会话：%q %q", pid, client)
	}
}

// 有 dtach 时的启动与重新连接：用一个假的 dtach（-c 时直接运行其后的命令，其余什么也不做）在本机运行脚本。
func TestWebTermWithDtach(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("依赖 /proc")
	}
	bin := t.TempDir()
	argv := filepath.Join(bin, "argv")
	fake := "#!/bin/sh\necho \"$1 $2 $3 $4 $5 $6\" >>" + argv + "\ncase $1 in -c) shift 6; \"$@\" ;; esac\n"
	if err := os.WriteFile(filepath.Join(bin, "dtach"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(script string, args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command("/bin/sh", append([]string{"-c", script}, args...)...)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		if ee, ok := err.(*exec.ExitError); ok {
			return string(out), ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return string(out), 0
	}
	read := func(f string) string { b, _ := os.ReadFile(f); return string(b) }
	lastArgs := func() string {
		lines := strings.Split(strings.TrimSpace(read(argv)), "\n")
		return lines[len(lines)-1]
	}

	// 启动：内层记下自己与程序的退出码，外层以该退出码退出，不输出别的内容。
	d := filepath.Join(t.TempDir(), "t1")
	if out, code := run(webTermStart, d, `{"kind":"shell"}`, "/bin/sh", "-c", "exit 6"); code != 6 || out != "" {
		t.Fatalf("启动：%d %q", code, out)
	}
	if lastArgs() != "-c "+d+"/sock -E -z -r winch" {
		t.Fatalf("dtach 的参数：%q", lastArgs())
	}
	pid, client := read(filepath.Join(d, "pid")), read(filepath.Join(d, "client"))
	if read(filepath.Join(d, "code")) != "6\n" || len(strings.Fields(pid)) != 2 || len(strings.Fields(client)) != 2 || pid == client {
		t.Fatalf("记录：code=%q pid=%q client=%q", read(filepath.Join(d, "code")), pid, client)
	}

	// 重新连接：先结束上一个客户端所在的会话，再记下自己，以记录的退出码退出。
	old, oldChild := startSession(t, d, filepath.Join(d, "client"))
	if out, code := run(webTermAttach, d); code != 6 || out != "" {
		t.Fatalf("重新连接：%d %q", code, out)
	}
	if lastArgs() != "-a "+d+"/sock -E -z -r winch" {
		t.Fatalf("dtach 的参数：%q", lastArgs())
	}
	if sig := waitSignal(t, old); sig != syscall.SIGHUP {
		t.Fatalf("上一个客户端的结束方式：%v", sig)
	}
	waitGone(t, oldChild)
	if c := read(filepath.Join(d, "client")); len(strings.Fields(c)) != 2 || strings.Fields(c)[0] == strconv.Itoa(old.Process.Pid) {
		t.Fatalf("重新连接后的客户端记录：%q", c)
	}
	// 上一个客户端已不在时什么也不做，也不输出错误（输出会出现在网页终端中）。
	if out, code := run(webTermAttach, d); code != 6 || out != "" {
		t.Fatalf("上一个客户端已不在时重新连接：%d %q", code, out)
	}
}

// startSession 在新会话中启动一个 sh（参数中带记录目录 d，与实际相同），它在 file 中记下自己，并在后台启动一个子进程；
// 返回它与子进程的进程号。
func startSession(t *testing.T, d, file string) (*exec.Cmd, int) {
	t.Helper()
	child := file + ".child"
	_ = os.Remove(file) // waitFile 等它重新写入
	cmd := exec.Command("/bin/sh", "-c", webTermStamp+`sleep 30 & echo $! >"$2"; me "$1"; wait`, d, file, child)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Wait() })
	waitFile(t, file)
	b, _ := os.ReadFile(child)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return cmd, pid
}

// waitFile 等文件写入内容，至多 1 秒。
func waitFile(t *testing.T, f string) {
	t.Helper()
	for i := 0; i < 50; i++ {
		if b, err := os.ReadFile(f); err == nil && len(b) > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s 未写入", f)
}

// waitSignal 等进程结束，返回使它结束的信号，至多 3 秒。
func waitSignal(t *testing.T, cmd *exec.Cmd) syscall.Signal {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.Sys().(syscall.WaitStatus).Signal()
		}
		return 0
	case <-time.After(3 * time.Second):
		t.Fatalf("进程 %d 没有结束", cmd.Process.Pid)
		return 0
	}
}

// alive 报告进程是否在运行（僵尸进程不算）。
func alive(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	s := string(b)
	return !strings.HasPrefix(strings.TrimSpace(s[strings.LastIndex(s, ")")+1:]), "Z")
}

// waitGone 等进程结束，至多 3 秒。
func waitGone(t *testing.T, pid int) {
	t.Helper()
	for i := 0; i < 150 && alive(pid); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if alive(pid) {
		t.Fatalf("进程 %d 没有结束", pid)
	}
}
