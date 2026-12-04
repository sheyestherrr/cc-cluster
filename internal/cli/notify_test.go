package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
)

func TestNotifyCommand(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	run := func(args ...string) (string, int) {
		var out, errOut strings.Builder
		code := Run(append([]string{"--data-dir", dir}, args...), strings.NewReader(""), &out, &errOut)
		return out.String() + errOut.String(), code
	}
	if out, code := run("init", "--name", "t", "--gateway-image", "gw:1", "--worker-image", "w:1"); code != 0 {
		t.Fatalf("init 失败: %s", out)
	}
	if out, code := run("notify", "list"); code != 0 || !strings.Contains(out, "暂无通知渠道") {
		t.Fatalf("没有渠道时的输出: %d %s", code, out)
	}

	// 推送服务：记下收到的请求数，按 status 应答。
	var hits int
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		hits++
		w.WriteHeader(status)
	}))
	defer srv.Close()
	urlFile := filepath.Join(t.TempDir(), "url")
	if err := os.WriteFile(urlFile, []byte(srv.URL+"/hook/PATH-CREDENTIAL\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 地址不通过命令行参数传递：非交互时必须给出文件。
	if out, code := run("notify", "add", "hook", "--kind", "webhook"); code == 0 || !strings.Contains(out, "--url-file") {
		t.Fatalf("未给出地址时应提示使用 --url-file: %d %s", code, out)
	}
	if out, code := run("notify", "add", "hook", "--kind", "sms", "--url-file", urlFile); code == 0 || !strings.Contains(out, "webhook") {
		t.Fatalf("类型无效时应列出可用的类型: %d %s", code, out)
	}
	if out, code := run("notify", "add", "hook", "--kind", "webhook", "--url-file", urlFile, "--events", "exit-changed, unreachable", "--with-ip"); code != 0 {
		t.Fatalf("添加失败: %d %s", code, out)
	}
	if out, code := run("notify", "add", "hook", "--kind", "webhook", "--url-file", urlFile); code == 0 || !strings.Contains(out, "已存在") {
		t.Fatalf("同名的渠道应被拒绝: %d %s", code, out)
	}
	out, code := run("notify", "list")
	if code != 0 || !strings.Contains(out, "hook") || !strings.Contains(out, "通用 Webhook") || !strings.Contains(out, "exit-changed,unreachable") || !strings.Contains(out, "包含会话名称") ||
		!strings.Contains(out, "连续 3 轮") || strings.Contains(out, "PATH-CREDENTIAL") || strings.Contains(out, "/hook/") {
		t.Fatalf("列表应显示类型、服务器与事件，不显示地址中的路径: %d %s", code, out)
	}

	if out, code := run("notify", "test", "hook"); code != 0 || hits != 1 || !strings.Contains(out, "已向通知渠道 hook 发送测试消息") {
		t.Fatalf("测试消息应发出: %d %d %s", code, hits, out)
	}
	status = http.StatusForbidden
	if out, code := run("notify", "test", "hook"); code == 0 || !strings.Contains(out, "403") || strings.Contains(out, "PATH-CREDENTIAL") {
		t.Fatalf("发送失败时应说明状态码，且不带地址: %d %s", code, out)
	}
	if out, code := run("notify", "test", "none"); code == 0 || !strings.Contains(out, "不存在") {
		t.Fatalf("不存在的渠道应报错: %d %s", code, out)
	}

	if out, code := run("notify", "rounds", "6"); code != 0 || !strings.Contains(out, "连续 6 轮") {
		t.Fatalf("设置轮数失败: %d %s", code, out)
	}
	if out, code := run("notify", "rounds", "0"); code == 0 {
		t.Fatalf("轮数为 0 应被拒绝: %s", out)
	}
	if out, code := run("notify", "rm", "hook"); code != 0 {
		t.Fatalf("删除失败: %d %s", code, out)
	}
	if out, code := run("notify", "list"); code != 0 || !strings.Contains(out, "暂无通知渠道") {
		t.Fatalf("删除后应没有渠道: %d %s", code, out)
	}

	// Telegram：密钥从文件读取，地址可省略。
	secretFile := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secretFile, []byte("TOKEN-CREDENTIAL\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := run("notify", "add", "tg", "--kind", "telegram", "--chat", "12345"); code == 0 || !strings.Contains(out, "bot token") {
		t.Fatalf("Telegram 缺少 bot token 时应说明: %d %s", code, out)
	}
	if out, code := run("notify", "add", "tg", "--kind", "telegram", "--chat", "12345", "--secret-file", secretFile); code != 0 {
		t.Fatalf("添加 Telegram 失败: %d %s", code, out)
	}
	if out, _ := run("notify", "list"); !strings.Contains(out, "官方接口") || strings.Contains(out, "TOKEN-CREDENTIAL") {
		t.Fatalf("列表不应显示密钥: %s", out)
	}
	ops, err := os.ReadFile(filepath.Join(dir, "ops.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"PATH-CREDENTIAL", "TOKEN-CREDENTIAL"} {
		if strings.Contains(string(ops), s) {
			t.Errorf("操作记录中不应出现 %q", s)
		}
	}
}

// 自动恢复结束时仍有槽位未恢复：发到通知渠道。
func TestRestoreFailureIsNotified(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	var out strings.Builder
	if code := Run([]string{"--data-dir", dir, "init", "--name", "t", "--gateway-image", "gw:1", "--worker-image", "w:1"}, strings.NewReader(""), &out, &out); code != 0 {
		t.Fatalf("init 失败: %s", out.String())
	}
	got := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- string(b)
	}))
	defer srv.Close()
	urlFile := filepath.Join(t.TempDir(), "url")
	if err := os.WriteFile(urlFile, []byte(srv.URL+"/hook"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := Run([]string{"--data-dir", dir, "notify", "add", "hook", "--kind", "webhook", "--url-file", urlFile}, strings.NewReader(""), &out, &out); code != 0 {
		t.Fatalf("添加渠道失败: %s", out.String())
	}
	a := &app{dataDir: dir, out: io.Discard, errw: io.Discard}
	a.notifyRestoreFailed(context.Background(), []string{"work", "side"})
	select {
	case body := <-got:
		if !strings.Contains(body, `"event":"restore-failed"`) || !strings.Contains(body, "槽位 work、side 未能恢复接线") {
			t.Errorf("通知的内容不对: %s", body)
		}
	default:
		t.Fatal("应发出通知")
	}

	// 恢复时出口与上次不同：以“出口变更”通知；不含出口 IP 的渠道只说槽位。
	a.notifyExitMoved(context.Background(), []engine.RestoreResult{{Slot: "work", MovedFrom: "198.51.100.1", MovedTo: "198.51.100.2"}})
	select {
	case body := <-got:
		if !strings.Contains(body, `"event":"exit-changed"`) || !strings.Contains(body, "恢复槽位 work 时，出口与上次不同，未接线") || strings.Contains(body, "198.51.100.2") {
			t.Errorf("通知的内容不对: %s", body)
		}
	default:
		t.Fatal("应发出通知")
	}
	a.notifyExitMoved(context.Background(), nil)
	select {
	case body := <-got:
		t.Errorf("没有出口变更时不应通知: %s", body)
	default:
	}
}

func TestPrintExitMoved(t *testing.T) {
	var b strings.Builder
	printExitMoved(&b, "work", engine.UpResult{ExitIP: "198.51.100.2"})
	if b.Len() != 0 {
		t.Fatalf("出口未变时不应输出: %q", b.String())
	}
	printExitMoved(&b, "work", engine.UpResult{ExitIP: "198.51.100.2", PrevExit: "198.51.100.1"})
	if got := b.String(); !strings.Contains(got, "槽位 work 的出口由 198.51.100.1 变为 198.51.100.2") || !strings.Contains(got, "slot hold work") {
		t.Fatalf("%q", got)
	}
}
