package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, dir, rel, content string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// sample 建一个有两个槽位的数据目录，其中有不该导出的运行期文件。
func sample(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range map[string]string{
		"cluster.json":                  `{"name":"t"}`,
		"notify.json":                   `{"targets":[]}`,
		"nodes.d/land.json":             `{"id":"land"}`,
		"subs/air.json":                 `{"id":"air"}`,
		"gateways/main/gateway.json":    `{"id":"main"}`,
		"slots/a/slot.json":             `{"id":"a"}`,
		"slots/a/identity.json":         `{"user":"user"}`,
		"slots/a/hold.json":             `{"reason":"x"}`,
		"slots/a/etc/dmi/product_name":  "Model",
		"slots/a/home/.claude.json":     `{"login":"state"}`,
		"slots/a/home/project/main.go":  "package main\n",
		"slots/b/slot.json":             `{"id":"b"}`,
		"slots/b/identity.json":         `{"user":"user"}`,
		"slots/a/applied.json":          `{"exit_ip":"198.51.100.3"}`,
		"slots/a/watch.json":            `{"status":"ok"}`,
		"slots/a/tmux/history":          "x",
		"ops.jsonl":                     "{}\n",
		"history/2026-01-01.jsonl":      "{}\n",
		"web.token":                     "token",
		"web.log":                       "log",
		"lock":                          "",
		"gateways/main/config.yaml.tmp": "x",
	} {
		write(t, dir, rel, content, 0o600)
	}
	home := filepath.Join(dir, "slots", "a", "home")
	write(t, dir, "slots/a/home/bin/tool", "#!/bin/sh\n", 0o755)
	if err := os.Symlink("project/main.go", filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/data/projects/app", filepath.Join(home, "app")); err != nil {
		t.Fatal(err)
	}
	// 只读的目录：导入时要能写进去，之后恢复为只读。
	write(t, dir, "slots/a/home/ro/file", "ro", 0o400)
	if err := os.Chmod(filepath.Join(home, "ro"), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(home, "ro"), 0o700) })
	return dir
}

func export(t *testing.T, dir string, withHome bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	m := Manifest{Version: "v0.0.6", Created: time.Unix(1700000000, 0).UTC(), Cluster: "t", WithHome: withHome, Slots: []string{"a", "b"}}
	called := 0
	res, err := Export(dir, &buf, m, func() { called++ })
	if err != nil {
		t.Fatal(err)
	}
	if called != 1 || len(res.Skipped) != 0 || len(res.Changed) != 0 || res.Files == 0 {
		t.Fatalf("导出的统计不对: %+v（回调 %d 次）", res, called)
	}
	return buf.Bytes()
}

func TestExportImportRoundTrip(t *testing.T) {
	src := sample(t)
	dst := filepath.Join(t.TempDir(), "restored")
	m, res, err := Import(bytes.NewReader(export(t, src, true)), dst, func(m Manifest) error {
		if m.Version != "v0.0.6" || m.Cluster != "t" || !m.WithHome || len(m.Slots) != 2 || m.Format != Format {
			t.Errorf("说明不对: %+v", m)
		}
		if _, err := os.Stat(dst); err == nil {
			t.Error("核对说明之前不应创建目录")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if m.Created.Unix() != 1700000000 || res.Files == 0 {
		t.Errorf("导入的结果不对: %+v %+v", m, res)
	}
	same := []string{
		"cluster.json", "notify.json", "nodes.d/land.json", "subs/air.json", "gateways/main/gateway.json",
		"slots/a/slot.json", "slots/a/identity.json", "slots/a/hold.json", "slots/a/etc/dmi/product_name",
		"slots/a/home/.claude.json", "slots/a/home/project/main.go", "slots/a/home/bin/tool", "slots/a/home/ro/file", "slots/b/slot.json",
	}
	for _, rel := range same {
		want, _ := os.ReadFile(filepath.Join(src, filepath.FromSlash(rel)))
		got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(rel)))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s 应原样恢复: %v", rel, err)
		}
	}
	// 运行期的内容不导出。
	for _, rel := range []string{"slots/a/applied.json", "slots/a/watch.json", "slots/a/tmux", "ops.jsonl", "history", "web.token", "web.log", "lock", "gateways/main/config.yaml.tmp"} {
		if _, err := os.Lstat(filepath.Join(dst, filepath.FromSlash(rel))); err == nil {
			t.Errorf("%s 不应出现在导入的目录中", rel)
		}
	}
	// 设置文件只有本人可读；HOME 中的权限、符号链接与只读目录保持原样。
	mode := func(rel string) os.FileMode {
		fi, err := os.Lstat(filepath.Join(dst, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		return fi.Mode().Perm()
	}
	if mode("cluster.json") != 0o600 || mode("nodes.d") != 0o700 || mode("slots/a") != 0o700 || mode(".") != 0o700 {
		t.Error("设置文件与目录应只有本人可读写")
	}
	if mode("slots/a/home/bin/tool") != 0o755 || mode("slots/a/home/ro") != 0o500 || mode("slots/a/home/ro/file") != 0o400 {
		t.Error("HOME 中的权限应保持原样")
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dst, "slots", "a", "home", "ro"), 0o700) })
	for name, want := range map[string]string{"link": "project/main.go", "app": "/data/projects/app"} {
		if got, err := os.Readlink(filepath.Join(dst, "slots", "a", "home", name)); err != nil || got != want {
			t.Errorf("符号链接 %s 应保持原样: %q %v", name, got, err)
		}
	}
	// 目标目录已存在时不导入。
	if _, _, err := Import(bytes.NewReader(export(t, src, false)), dst, nil); err == nil {
		t.Error("目标目录已存在时应报错")
	}
}

func TestExportWithoutHome(t *testing.T) {
	src := sample(t)
	dst := filepath.Join(t.TempDir(), "restored")
	if _, _, err := Import(bytes.NewReader(export(t, src, false)), dst, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "slots", "a", "home")); err == nil {
		t.Error("不带 HOME 导出时不应包含 HOME")
	}
	if _, err := os.Stat(filepath.Join(dst, "slots", "a", "identity.json")); err != nil {
		t.Error("身份应始终导出")
	}
}

func TestImportStopsWhenCheckFails(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "restored")
	stop := errors.New("版本不符")
	if _, _, err := Import(bytes.NewReader(export(t, sample(t), false)), dst, func(Manifest) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("核对不通过时应中止: %v", err)
	}
	if _, err := os.Stat(dst); err == nil {
		t.Error("核对不通过时不应创建目录")
	}
}

// archive 按给出的条目造一个导出文件；条目的名称不加前缀，原样写入。
func archive(t *testing.T, manifest string, entries ...tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	put := func(h tar.Header, body string) {
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(body))
		}
		if h.Mode == 0 {
			h.Mode = 0o600
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if manifest != "" {
		put(tar.Header{Name: manifestName, Typeflag: tar.TypeReg}, manifest)
	}
	for _, h := range entries {
		put(h, "x")
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestImportRejectsUnsafeArchives(t *testing.T) {
	const ok = `{"format":1,"version":"v0.0.6","cluster":"t"}`
	cluster := tar.Header{Name: "data/cluster.json", Typeflag: tar.TypeReg}
	reg := func(name string) tar.Header { return tar.Header{Name: name, Typeflag: tar.TypeReg} }
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		what    string
		data    []byte
		notOurs bool
	}{
		{"不是 gzip", []byte("plain text"), true},
		{"没有说明", archive(t, "", cluster), true},
		{"说明不是 JSON", archive(t, "not json", cluster), true},
		{"格式版本更新", archive(t, `{"format":99}`, cluster), false},
		{"缺少集群设置", archive(t, ok, reg("data/nodes.d/a.json")), false},
		{"路径越出目录", archive(t, ok, cluster, reg("data/../evil")), false},
		{"路径越出目录（深处）", archive(t, ok, cluster, reg("data/slots/a/home/../../../../evil")), false},
		{"绝对路径", archive(t, ok, cluster, reg("/etc/evil")), false},
		{"不带前缀", archive(t, ok, cluster, reg("cluster.json")), false},
		{"不认识的顶层名称", archive(t, ok, cluster, reg("data/web.token")), false},
		{"设置部分的符号链接", archive(t, ok, cluster, tar.Header{Name: "data/nodes.d/x.json", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}), false},
		{"经符号链接写到目录之外", archive(t, ok, cluster,
			tar.Header{Name: "data/slots/a/home/out", Typeflag: tar.TypeSymlink, Linkname: outside},
			reg("data/slots/a/home/out/evil")), false},
		{"覆盖符号链接指向的文件", archive(t, ok, cluster,
			tar.Header{Name: "data/slots/a/home/f", Typeflag: tar.TypeSymlink, Linkname: filepath.Join(outside, "target")},
			reg("data/slots/a/home/f")), false},
		{"设备文件", archive(t, ok, cluster, tar.Header{Name: "data/slots/a/home/dev", Typeflag: tar.TypeChar}), false},
		{"硬链接", archive(t, ok, cluster, tar.Header{Name: "data/slots/a/home/hl", Typeflag: tar.TypeLink, Linkname: "data/cluster.json"}), false},
		{"重复的条目", archive(t, ok, cluster, cluster), false},
		{"集群设置是目录", archive(t, ok, reg("data/cluster.json/x")), false},
	}
	for _, c := range cases {
		dst := filepath.Join(t.TempDir(), "restored")
		_, _, err := Import(bytes.NewReader(c.data), dst, nil)
		if err == nil {
			t.Errorf("%s：应被拒绝", c.what)
			continue
		}
		if c.notOurs != errors.Is(err, ErrNotExport) {
			t.Errorf("%s：报错不对: %v", c.what, err)
		}
		if _, err := os.Lstat(dst); err == nil {
			t.Errorf("%s：失败后不应留下目录", c.what)
		}
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("不应写到目标目录之外: %v", entries)
	}
	// 校验和不符的文件：报告已损坏，不留下目录。HOME 中有只读的目录，同样要删干净。
	full := export(t, sample(t), true)
	flipped := bytes.Clone(full)
	flipped[len(flipped)-8] ^= 0xff // gzip 流末尾的 CRC-32
	dst := filepath.Join(t.TempDir(), "restored")
	if _, _, err := Import(bytes.NewReader(flipped), dst, nil); err == nil || !strings.Contains(err.Error(), "损坏") {
		t.Errorf("校验和不符的导出文件应报告已损坏: %v", err)
	}
	if _, err := os.Lstat(dst); err == nil {
		t.Error("校验和不符：失败后不应留下目录")
	}
	// 截断的文件：不论断在说明、文件头、文件内容还是末尾的校验和，都要报告，且不留下目录。
	// 压缩后的字节随 Go 的版本不同，所以各个位置都试，不依赖某一个位置落在哪一部分。
	for cut := 1; cut < len(full); cut += 5 {
		dst := filepath.Join(t.TempDir(), "restored")
		_, _, err := Import(bytes.NewReader(full[:cut]), dst, nil)
		if err == nil || !(errors.Is(err, ErrNotExport) || strings.Contains(err.Error(), "损坏")) {
			t.Fatalf("截断在第 %d 字节（共 %d）的导出文件应报告已损坏: %v", cut, len(full), err)
		}
		if _, err := os.Lstat(dst); err == nil {
			t.Fatalf("截断在第 %d 字节：失败后不应留下目录", cut)
		}
	}
	// 流之后多出的内容不影响导入。
	padded := append(bytes.Clone(full), "trailing"...)
	dst = filepath.Join(t.TempDir(), "restored")
	if _, _, err := Import(bytes.NewReader(padded), dst, nil); err != nil {
		t.Errorf("导出文件之后多出的内容应被忽略: %v", err)
	}
	if err := RemoveTree(dst); err != nil {
		t.Error(err)
	}
}

// noise 生成一段压缩不了的内容。
func noise(n int) []byte {
	out := make([]byte, 0, n+sha256.Size)
	sum := sha256.Sum256([]byte("cc-cluster"))
	for len(out) < n {
		out = append(out, sum[:]...)
		sum = sha256.Sum256(sum[:])
	}
	return out[:n]
}

// 断在一个文件的内容中间：原因是导出文件不完整，不应报告为写入失败。
func TestImportReportsTruncationInsideFile(t *testing.T) {
	src := sample(t)
	// 这个文件压缩后仍占导出文件的绝大部分，中点一定落在它的内容里。
	write(t, src, "slots/a/home/blob", string(noise(64<<10)), 0o600)
	full := export(t, src, true)
	dst := filepath.Join(t.TempDir(), "restored")
	_, _, err := Import(bytes.NewReader(full[:len(full)/2]), dst, nil)
	if err == nil || !strings.Contains(err.Error(), "损坏") || strings.Contains(err.Error(), "写入") {
		t.Errorf("断在文件内容中间时应报告导出文件已损坏: %v", err)
	}
	if _, err := os.Lstat(dst); err == nil {
		t.Error("失败后不应留下目录")
	}
}

// HOME 中读不了的文件略过并记入 Skipped，归档仍然完整。
func TestExportTolerantOfUnreadableHomeFiles(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("以 root 运行时没有读不了的文件")
	}
	src := sample(t)
	secret := filepath.Join(src, "slots", "a", "home", "unreadable")
	if err := os.WriteFile(secret, []byte("x"), 0o000); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	res, err := Export(src, &buf, Manifest{Cluster: "t", WithHome: true, Slots: []string{"a"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skipped) != 1 || res.Skipped[0] != "slots/a/home/unreadable" {
		t.Errorf("读不了的文件应记入 Skipped: %+v", res.Skipped)
	}
	dst := filepath.Join(t.TempDir(), "restored")
	if _, _, err := Import(bytes.NewReader(buf.Bytes()), dst, nil); err != nil {
		t.Fatalf("略过读不了的文件后归档仍应完整: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dst, "slots", "a", "home", "ro"), 0o700) })
	// 导入到一半的目录要能删干净，其中有只读的目录。
	if err := RemoveTree(dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dst); err == nil {
		t.Error("RemoveTree 之后目录应不存在")
	}
}
