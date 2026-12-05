package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestUploadName(t *testing.T) {
	cases := map[string]string{
		"shot.png":                 "shot.png",
		`C:\Users\me\my shot.png`:  "my_shot.png",
		"../../etc/passwd":         "passwd",
		".bashrc":                  "bashrc",
		"-rf":                      "rf",
		"a$(b) c;d|e.txt":          "a__b__c_d_e.txt",
		"截图 2026-12-05.png":        "截图_2026-12-05.png",
		"tab\tnew\nline.log":       "tab_new_line.log",
		"\xff.png":                 "_.png",
		"":                         "file",
		"...":                      "file",
		"dir/":                     "file",
		"report.final.v2.pdf":      "report.final.v2.pdf",
		"quote'\"`back.md":         "quote___back.md",
		"x=1,y=2:z.csv":            "x_1_y_2_z.csv",
		"~home#tag%ratio^[1]{2}*?": "_home_tag_ratio__1__2___",
	}
	for in, want := range cases {
		if got := UploadName(in); got != want {
			t.Errorf("UploadName(%q) = %q，应为 %q", in, got, want)
		}
	}

	long := UploadName(strings.Repeat("a", 300) + ".png")
	if len(long) != maxUploadName || !strings.HasSuffix(long, ".png") {
		t.Errorf("过长的名称应截短主名、保留扩展名: %d %q", len(long), long)
	}
	cjk := UploadName(strings.Repeat("截图", 100) + ".png")
	if len(cjk) > maxUploadName || !utf8.ValidString(cjk) || !strings.HasSuffix(cjk, ".png") {
		t.Errorf("截短不应切开多字节字符: %d %q", len(cjk), cjk)
	}
	if got := UploadName(strings.Repeat("b", 200) + "." + strings.Repeat("x", 40)); len(got) != maxUploadName {
		t.Errorf("扩展名过长时整体截短: %d", len(got))
	}
}

// 在本机运行上传的两段脚本（不经 docker）。
func TestUploadScripts(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "home", "uploads")
	run := func(script, stdin string, args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command("/bin/sh", append([]string{"-c", script, "sh"}, args...)...)
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.Output()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return string(out), code
	}
	reserve := func(name string) string {
		t.Helper()
		out, code := run(uploadReserve, "", dir, name)
		if code != 0 {
			t.Fatalf("预留 %s 失败: %d", name, code)
		}
		return strings.TrimSuffix(out, "\n")
	}

	// 目录不存在时创建；同名时在扩展名前加序号；没有扩展名时加在末尾；多段扩展名只算最后一段。
	for _, c := range []struct{ name, want string }{
		{"a.png", "a.png"}, {"a.png", "a-1.png"}, {"a.png", "a-2.png"},
		{"notes", "notes"}, {"notes", "notes-1"},
		{"x.tar.gz", "x.tar.gz"}, {"x.tar.gz", "x.tar-1.gz"},
	} {
		if got := reserve(c.name); got != filepath.Join(dir, c.want) {
			t.Fatalf("预留 %s 得到 %s，应为 %s", c.name, got, c.want)
		}
	}
	if fi, err := os.Stat(filepath.Join(dir, "a-1.png")); err != nil || fi.Size() != 0 {
		t.Fatalf("预留的文件应为空文件: %v", err)
	}

	// 同名的是符号链接（即使指向不存在的位置）时不跟随，换一个名称。
	outside := filepath.Join(root, "outside.png")
	if err := os.Symlink(outside, filepath.Join(dir, "link.png")); err != nil {
		t.Fatal(err)
	}
	if got := reserve("link.png"); got != filepath.Join(dir, "link-1.png") {
		t.Fatalf("应避开符号链接: %s", got)
	}
	if _, err := os.Lstat(outside); !os.IsNotExist(err) {
		t.Fatalf("不应写到符号链接指向的位置: %v", err)
	}

	// 写入恰好 n 字节。
	f := reserve("data.bin")
	if _, code := run(uploadWrite, "hello", f, "5"); code != 0 {
		t.Fatalf("写入失败: %d", code)
	}
	if b, _ := os.ReadFile(f); string(b) != "hello" {
		t.Fatalf("内容不对: %q", b)
	}
	// 多出的输入不写入。
	f = reserve("data.bin")
	if _, code := run(uploadWrite, "hello world", f, "5"); code != 0 {
		t.Fatalf("写入失败: %d", code)
	}
	if b, _ := os.ReadFile(f); string(b) != "hello" {
		t.Fatalf("只应写入 5 字节: %q", b)
	}
	// 空文件。
	f = reserve("empty.txt")
	if _, code := run(uploadWrite, "", f, "0"); code != 0 {
		t.Fatalf("空文件写入失败: %d", code)
	}
	// 输入提前结束：删除文件，以 4 结束。
	f = reserve("short.bin")
	if _, code := run(uploadWrite, "hel", f, "5"); code != 4 {
		t.Fatalf("内容不足时应以 4 结束: %d", code)
	}
	if _, err := os.Lstat(f); !os.IsNotExist(err) {
		t.Fatalf("未完成的文件应已删除: %v", err)
	}
}
