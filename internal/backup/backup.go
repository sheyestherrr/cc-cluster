// Package backup 导出与导入数据目录：设置、节点、订阅、网关、槽位与身份，可选各槽位的 HOME。
//
// 导出文件是 tar.gz，不加密。其中有节点与订阅的凭据、通知渠道的地址；带 HOME 时还有各槽位的登录状态。
// 运行期的内容不导出：应用记录、检测结果、操作记录、历史、网页界面的令牌与日志。它们属于原来那台机器上的容器。
package backup

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Format 是导出文件的格式版本。
const Format = 1

const (
	manifestName = "cc-cluster-export.json"
	dataPrefix   = "data/"
)

// Manifest 是导出文件开头的说明。
type Manifest struct {
	Format int `json:"format"`
	// Version 是创建它的 cc-cluster 的版本。
	Version string    `json:"version"`
	Created time.Time `json:"created"`
	// Cluster 是容器名前缀。
	Cluster  string   `json:"cluster"`
	WithHome bool     `json:"with_home"`
	Slots    []string `json:"slots"`
}

// Result 是导出或导入的统计。
type Result struct {
	Files int
	Bytes int64
	// Skipped 是没能读取而未导出的文件（相对数据目录的路径）。
	Skipped []string
	// Changed 是导出期间大小发生变化的文件：内容可能不完整。
	Changed []string
}

// slotFiles 是每个槽位目录下要导出的文件；home 另行处理。
var slotFiles = []string{"slot.json", "identity.json", "hold.json"}

// Export 把数据目录 dir 写成 tar.gz。config 在写完设置部分（不含 HOME）之后调用一次，
// 调用方可借此释放数据目录的锁：HOME 可能很大，导出它时不应一直占着锁。
func Export(dir string, out io.Writer, m Manifest, config func()) (Result, error) {
	var res Result
	zw := gzip.NewWriter(out)
	tw := tar.NewWriter(zw)
	m.Format = Format
	head, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return res, err
	}
	if err := tw.WriteHeader(&tar.Header{Name: manifestName, Mode: 0o600, Size: int64(len(head)), ModTime: m.Created, Format: tar.FormatPAX}); err != nil {
		return res, err
	}
	if _, err := tw.Write(head); err != nil {
		return res, err
	}
	e := &exporter{dir: dir, tw: tw, res: &res}

	for _, name := range []string{"cluster.json", "notify.json"} {
		if err := e.file(name, false); err != nil {
			return res, err
		}
	}
	for _, sub := range []string{"nodes.d", "subs"} {
		if err := e.jsonDir(sub); err != nil {
			return res, err
		}
	}
	gateways, err := subdirs(filepath.Join(dir, "gateways"))
	if err != nil {
		return res, err
	}
	for _, id := range gateways {
		if err := e.file(path.Join("gateways", id, "gateway.json"), false); err != nil {
			return res, err
		}
	}
	for _, id := range m.Slots {
		for _, name := range slotFiles {
			if err := e.file(path.Join("slots", id, name), false); err != nil {
				return res, err
			}
		}
		if err := e.tree(path.Join("slots", id, "etc")); err != nil {
			return res, err
		}
	}
	if config != nil {
		config()
	}
	if m.WithHome {
		for _, id := range m.Slots {
			if err := e.tree(path.Join("slots", id, "home")); err != nil {
				return res, err
			}
		}
	}
	if err := tw.Close(); err != nil {
		return res, err
	}
	return res, zw.Close()
}

type exporter struct {
	dir string
	tw  *tar.Writer
	res *Result
}

// subdirs 按名称顺序列出 dir 下的子目录；dir 不存在时为空。
func subdirs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

// jsonDir 导出 sub 目录下的各个 .json 文件。
func (e *exporter) jsonDir(sub string) error {
	entries, err := os.ReadDir(filepath.Join(e.dir, sub))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if ent.Type().IsRegular() && strings.HasSuffix(ent.Name(), ".json") {
			if err := e.file(path.Join(sub, ent.Name()), false); err != nil {
				return err
			}
		}
	}
	return nil
}

// file 导出一个普通文件；不存在时略过。tolerant 为真时读不了的文件记入 Skipped 而不报错（用于 HOME）。
func (e *exporter) file(rel string, tolerant bool) error {
	full := filepath.Join(e.dir, filepath.FromSlash(rel))
	fi, err := os.Lstat(full)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(full)
	if err != nil {
		if tolerant {
			e.res.Skipped = append(e.res.Skipped, rel)
			return nil
		}
		return err
	}
	defer f.Close()
	hdr := &tar.Header{Typeflag: tar.TypeReg, Name: dataPrefix + rel, Mode: int64(fi.Mode().Perm()), Size: fi.Size(), ModTime: fi.ModTime(), Format: tar.FormatPAX}
	if err := e.tw.WriteHeader(hdr); err != nil {
		return err
	}
	// 文件可能正被槽内的程序改写，而归档里的长度在写文件头时已经定了：
	// 变短的补零并记入 Changed；变长的只取开头的这一段。
	n, err := io.CopyN(e.tw, f, fi.Size())
	if err != nil && !errors.Is(err, io.EOF) {
		if !tolerant {
			return fmt.Errorf("读取 %s：%w", rel, err)
		}
	}
	if n < fi.Size() {
		if _, werr := io.CopyN(e.tw, zeros{}, fi.Size()-n); werr != nil {
			return werr
		}
		e.res.Changed = append(e.res.Changed, rel)
	}
	e.res.Files++
	e.res.Bytes += fi.Size()
	return nil
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// tree 导出一个目录及其下的目录、普通文件与符号链接；套接字、管道与设备不导出。
func (e *exporter) tree(rel string) error {
	root := filepath.Join(e.dir, filepath.FromSlash(rel))
	if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		r, rerr := filepath.Rel(e.dir, p)
		if rerr != nil {
			return rerr
		}
		r = filepath.ToSlash(r)
		if err != nil {
			// 读不了的目录：记下来，继续导出其余部分。
			e.res.Skipped = append(e.res.Skipped, r)
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			e.res.Skipped = append(e.res.Skipped, r)
			return nil
		}
		switch {
		case fi.IsDir():
			return e.tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: dataPrefix + r + "/", Mode: int64(fi.Mode().Perm()), ModTime: fi.ModTime(), Format: tar.FormatPAX})
		case fi.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				e.res.Skipped = append(e.res.Skipped, r)
				return nil
			}
			return e.tw.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: dataPrefix + r, Linkname: target, Mode: 0o777, ModTime: fi.ModTime(), Format: tar.FormatPAX})
		case fi.Mode().IsRegular():
			return e.file(r, true)
		}
		return nil
	})
}

// ErrNotExport 表示文件不是 cc-cluster 的导出文件。
var ErrNotExport = errors.New("不是 cc-cluster 的导出文件")

// topLevel 是导出文件中允许出现的顶层名称。
var topLevel = map[string]bool{"cluster.json": true, "notify.json": true, "nodes.d": true, "subs": true, "gateways": true, "slots": true}

// Import 把导出文件解到目录 dir（须不存在，由本函数创建）。check 在读到说明之后、写入任何文件之前调用，
// 返回错误时中止。中途失败时删除已经写入的内容，不留下 dir。
//
// 导出文件的内容不可信：路径不得越出 dir，不经过符号链接写入，只有槽位的 HOME 中可以有符号链接。
func Import(in io.Reader, dir string, check func(Manifest) error) (m Manifest, res Result, err error) {
	zr, err := gzip.NewReader(in)
	if err != nil {
		return m, res, ErrNotExport
	}
	defer zr.Close()
	// 只读第一个 gzip 流：它之后的内容与导出文件无关。
	zr.Multistream(false)
	tr := tar.NewReader(zr)
	hdr, err := tr.Next()
	if err != nil || hdr.Name != manifestName || hdr.Typeflag != tar.TypeReg {
		return m, res, ErrNotExport
	}
	if err := json.NewDecoder(io.LimitReader(tr, 1<<20)).Decode(&m); err != nil {
		return m, res, ErrNotExport
	}
	if m.Format < 1 || m.Format > Format {
		return m, res, fmt.Errorf("导出文件的格式版本为 %d，当前的 cc-cluster 最高支持 %d；请先执行 cc-cluster update", m.Format, Format)
	}
	if check != nil {
		if err := check(m); err != nil {
			return m, res, err
		}
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return m, res, err
	}
	defer func() {
		if err != nil {
			_ = RemoveTree(dir)
		}
	}()
	// 目录的权限最后再设：HOME 中可能有只读的目录，先设了就写不进去。
	type dirMode struct {
		path string
		mode fs.FileMode
		time time.Time
	}
	var dirs []dirMode
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return m, res, damaged(err)
		}
		rel, inHome, err := entryPath(hdr.Name)
		if err != nil {
			return m, res, err
		}
		dest := filepath.Join(dir, filepath.FromSlash(rel))
		if err := safeParents(dir, rel); err != nil {
			return m, res, err
		}
		perm := fs.FileMode(0o600)
		if inHome {
			perm = fs.FileMode(hdr.Mode) & 0o777
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if !inHome {
				perm = 0o700
			}
			if err := os.Mkdir(dest, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return m, res, err
			}
			if fi, err := os.Lstat(dest); err != nil || !fi.IsDir() {
				return m, res, fmt.Errorf("导出文件的内容无效：%s 不是目录", rel)
			}
			dirs = append(dirs, dirMode{dest, perm, hdr.ModTime})
		case tar.TypeReg:
			// O_EXCL：不覆盖已有的文件，也不跟随末尾的符号链接。
			f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
			if err != nil {
				return m, res, fmt.Errorf("写入 %s：%w", rel, err)
			}
			src := &source{r: tr}
			n, err := io.Copy(f, src)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			// 读不下去是导出文件的问题，写不进去是本机的问题：分开说明。
			if src.err != nil {
				return m, res, damaged(src.err)
			}
			if err != nil {
				return m, res, fmt.Errorf("写入 %s：%w", rel, err)
			}
			_ = os.Chtimes(dest, hdr.ModTime, hdr.ModTime)
			res.Files++
			res.Bytes += n
		case tar.TypeSymlink:
			if !inHome {
				return m, res, fmt.Errorf("导出文件的内容无效：%s 是符号链接", rel)
			}
			if err := os.Symlink(hdr.Linkname, dest); err != nil {
				return m, res, fmt.Errorf("写入 %s：%w", rel, err)
			}
		default:
			return m, res, fmt.Errorf("导出文件的内容无效：%s 的类型不受支持", rel)
		}
	}
	// tar 读到结束标记即停，而 gzip 的校验和在流的末尾：读完才知道内容是否完整。
	if _, err := io.Copy(io.Discard, zr); err != nil {
		return m, res, damaged(err)
	}
	if fi, err := os.Lstat(filepath.Join(dir, "cluster.json")); err != nil || !fi.Mode().IsRegular() {
		return m, res, fmt.Errorf("导出文件的内容无效：缺少集群设置")
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Chmod(dirs[i].path, dirs[i].mode)
		_ = os.Chtimes(dirs[i].path, dirs[i].time, dirs[i].time)
	}
	return m, res, nil
}

// damaged 说明导出文件读不下去：被截断，或内容与校验和不符。
func damaged(err error) error {
	return fmt.Errorf("导出文件已损坏（%w）；请重新传输或重新导出", err)
}

// source 记下从导出文件读取时的错误，用来与写入目标时的错误区分。
type source struct {
	r   io.Reader
	err error
}

func (s *source) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		s.err = err
	}
	return n, err
}

// RemoveTree 删除导入的目录。其中可能有只读的目录，先改成可写再删。
// 只用于本包创建的目录。
func RemoveTree(dir string) error {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// entryPath 检查归档中的一个名称，返回它相对数据目录的路径，以及是否位于某个槽位的 HOME 之内。
func entryPath(name string) (rel string, inHome bool, err error) {
	bad := fmt.Errorf("导出文件的内容无效：路径 %q 不在允许的范围内", name)
	if !strings.HasPrefix(name, dataPrefix) || strings.ContainsRune(name, 0) || strings.Contains(name, `\`) {
		return "", false, bad
	}
	raw := strings.TrimSuffix(strings.TrimPrefix(name, dataPrefix), "/")
	rel = path.Clean(raw)
	// 写法须已是规范的：不含 .、.. 与多余的斜杠。
	if rel != raw || rel == "." || path.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false, bad
	}
	parts := strings.Split(rel, "/")
	if !topLevel[parts[0]] {
		return "", false, bad
	}
	inHome = len(parts) >= 4 && parts[0] == "slots" && parts[2] == "home"
	return rel, inHome, nil
}

// safeParents 确认 rel 的各级上级目录都是 dir 之内真实的目录（不是符号链接），不存在的逐级创建。
func safeParents(dir, rel string) error {
	cur := dir
	parts := strings.Split(rel, "/")
	for _, p := range parts[:len(parts)-1] {
		cur = filepath.Join(cur, p)
		fi, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			if err := os.Mkdir(cur, 0o700); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("导出文件的内容无效：%s 的上级不是目录", rel)
		}
	}
	return nil
}
