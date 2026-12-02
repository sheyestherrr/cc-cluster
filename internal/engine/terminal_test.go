package engine

import (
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
