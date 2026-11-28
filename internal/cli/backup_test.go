package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

func TestExportAndImport(t *testing.T) {
	old := Version
	defer func() { Version = old }()
	Version = "v0.0.6"

	root := t.TempDir()
	dir := filepath.Join(root, "data")
	runIn := func(dataDir string, args ...string) (string, int) {
		var out, errOut strings.Builder
		code := Run(append([]string{"--data-dir", dataDir}, args...), strings.NewReader(""), &out, &errOut)
		return out.String() + errOut.String(), code
	}
	run := func(args ...string) (string, int) { return runIn(dir, args...) }
	must := func(args ...string) string {
		t.Helper()
		out, code := run(args...)
		if code != 0 {
			t.Fatalf("%v 失败: %s", args, out)
		}
		return out
	}
	must("init", "--name", "t", "--gateway-image", "gw:1", "--worker-image", "w:1")
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}
	nodeFile := filepath.Join(root, "node.txt")
	if err := os.WriteFile(nodeFile, []byte("socks5://203.0.113.9:1080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	must("sub", "add", "mine", "--file", nodeFile)
	must("node", "add", "land", "--role", "landing", "--type", "socks5", "--server", "203.0.113.9", "--port", "1080")
	must("gateway", "add", "solo")
	must("slot", "add", "work", "--gateway", "solo", "--landing", "land", "--mount", project)
	home := filepath.Join(dir, "slots", "work", "home")
	if err := os.WriteFile(filepath.Join(home, ".login"), []byte("LOGIN-STATE"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 运行期的记录与网页界面的令牌不导出。
	for _, rel := range []string{"web.token", "slots/work/applied.json"} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(rel)), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if out, code := run("export"); code == 0 {
		t.Fatalf("未给出文件名时应报用法: %s", out)
	}
	if out, code := run("export", filepath.Join(dir, "inside.tar.gz")); code == 0 || !strings.Contains(out, "数据目录") {
		t.Fatalf("导出文件不能放在数据目录之内: %d %s", code, out)
	}
	plain := filepath.Join(root, "plain.tar.gz")
	out := must("export", plain)
	if !strings.Contains(out, "1 个槽位") || !strings.Contains(out, "未加密") || !strings.Contains(out, "0600") || !strings.Contains(out, "未导出 HOME") {
		t.Fatalf("导出的说明不对: %s", out)
	}
	if fi, err := os.Stat(plain); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("导出文件的权限应为 0600: %v %v", fi, err)
	}
	if out, code := run("export", plain); code == 0 || !strings.Contains(out, "已存在") {
		t.Fatalf("不应覆盖已有的文件: %d %s", code, out)
	}
	// 目录中只有数据目录、项目目录、节点文件与导出文件。
	if entries, _ := os.ReadDir(root); len(entries) != 4 {
		t.Errorf("导出不应留下临时文件: %v", entries)
	}
	full := filepath.Join(root, "full.tar.gz")
	if out := must("export", "--with-home", full); !strings.Contains(out, "各槽位的登录状态") || strings.Contains(out, "未导出 HOME") {
		t.Fatalf("带 HOME 导出的说明不对: %s", out)
	}

	// 导入：只恢复到新的目录。
	if out, code := run("import", full); code == 0 || !strings.Contains(out, "不为空") {
		t.Fatalf("不应导入到已有数据的目录: %d %s", code, out)
	}
	restored := filepath.Join(root, "restored")
	out, code := runIn(restored, "import", "--name", "moved", full)
	if code != 0 {
		t.Fatalf("导入失败: %s", out)
	}
	if !strings.Contains(out, "1 个槽位、1 个节点、1 个网关、1 个订阅，容器名前缀 moved") || !strings.Contains(out, "cc-cluster doctor") || strings.Contains(out, "不含 HOME") {
		t.Fatalf("导入的说明不对: %s", out)
	}
	if b, err := os.ReadFile(filepath.Join(restored, "slots", "work", "home", ".login")); err != nil || string(b) != "LOGIN-STATE" {
		t.Fatalf("HOME 应一并恢复: %q %v", b, err)
	}
	for _, rel := range []string{"web.token", "slots/work/applied.json", "ops.jsonl"} {
		if _, err := os.Stat(filepath.Join(restored, filepath.FromSlash(rel))); err == nil {
			t.Errorf("%s 不应被导入", rel)
		}
	}
	if _, err := os.Lstat(restored + ".importing"); err == nil {
		t.Error("导入完成后不应留下临时目录")
	}
	// 导入后的数据目录可以直接使用。
	if out, code := runIn(restored, "slot", "list"); code != 0 || !strings.Contains(out, "work") {
		t.Fatalf("导入后的数据目录应可用: %d %s", code, out)
	}
	if out, code := runIn(restored, "node", "list"); code != 0 || !strings.Contains(out, "land") {
		t.Fatalf("节点应已导入: %d %s", code, out)
	}
	var cl model.Cluster
	b, _ := os.ReadFile(filepath.Join(restored, "cluster.json"))
	if json.Unmarshal(b, &cl) != nil || cl.Name != "moved" || cl.GatewayImage != "gw:1" {
		t.Fatalf("集群设置不对: %s", b)
	}

	// 换了机器：用户 ID 不同、挂载的目录不存在。
	var sl model.Slot
	slotFile := filepath.Join(dir, "slots", "work", "slot.json")
	b, _ = os.ReadFile(slotFile)
	if err := json.Unmarshal(b, &sl); err != nil {
		t.Fatal(err)
	}
	sl.UID, sl.GID = sl.UID+1000, sl.GID+1000
	sl.Mounts = append(sl.Mounts, model.Mount{Source: "/nonexistent/project", Target: "/nonexistent/project"})
	b, _ = json.Marshal(sl)
	if err := os.WriteFile(slotFile, b, 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(root, "other.tar.gz")
	must("export", other)
	elsewhere := filepath.Join(root, "elsewhere")
	if err := os.Mkdir(elsewhere, 0o700); err != nil { // 已存在但为空的目录可以导入
		t.Fatal(err)
	}
	out, code = runIn(elsewhere, "import", other)
	if code != 0 || !strings.Contains(out, "用户 ID 改为当前用户") || !strings.Contains(out, "/nonexistent/project（槽位 work）") || !strings.Contains(out, "不含 HOME") {
		t.Fatalf("导入时应调整用户 ID 并报告不存在的挂载目录: %d %s", code, out)
	}
	b, _ = os.ReadFile(filepath.Join(elsewhere, "slots", "work", "slot.json"))
	var got model.Slot
	if json.Unmarshal(b, &got) != nil || got.UID != os.Getuid() || got.GID != os.Getgid() {
		t.Fatalf("槽位的用户 ID 应为当前用户: %s", b)
	}

	// 由更新的版本导出的文件：先更新再导入。
	Version = "v0.0.5"
	newer := filepath.Join(root, "newer")
	if out, code := runIn(newer, "import", full); code == 0 || !strings.Contains(out, "cc-cluster update") {
		t.Fatalf("版本更高的导出文件应要求先更新: %d %s", code, out)
	}
	if _, err := os.Lstat(newer); err == nil {
		t.Error("导入被拒绝时不应创建数据目录")
	}
	Version = "v0.0.6"
	// 不是导出文件、已损坏的文件：不留下任何目录。
	bogus := filepath.Join(root, "bogus.tar.gz")
	if err := os.WriteFile(bogus, []byte("not an archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := runIn(newer, "import", bogus); code == 0 || !strings.Contains(out, "不是 cc-cluster 的导出文件") {
		t.Fatalf("不是导出文件时应说明: %d %s", code, out)
	}
	whole, _ := os.ReadFile(full)
	cut := filepath.Join(root, "cut.tar.gz")
	if err := os.WriteFile(cut, whole[:len(whole)*2/3], 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := runIn(newer, "import", cut); code == 0 || !strings.Contains(out, "未作任何改动") {
		t.Fatalf("已损坏的导出文件应报错: %d %s", code, out)
	}
	for _, p := range []string{newer, newer + ".importing"} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("导入失败后不应留下 %s", p)
		}
	}
}
