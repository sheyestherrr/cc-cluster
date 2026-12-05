package engine

import (
	"context"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
)

// 从网页向槽位上传文件：写入槽位 HOME 下的 uploads 目录，返回文件在槽内的路径（网页终端把它粘贴进输入，
// Claude Code 据此读取）。只写 HOME，不写挂载的项目；不自动清理。
//
// 写入在 worker 中以槽位的用户执行，不在宿主上直接写 HOME：HOME 中的符号链接由槽内的程序控制，
// 在宿主上跟随它们可能写到 HOME 以外的地方；在容器内解析时最多写到容器能写的位置。文件属主也因此是槽位的用户。

// MaxUploadBytes 是上传的单个文件的大小上限。
const MaxUploadBytes = 100 << 20

// UploadDir 是 HOME 下保存上传文件的目录。
const UploadDir = "uploads"

// maxUploadName 是文件名的最大字节数（不含重名时加的序号）。
const maxUploadName = 120

// uploadReserve 在 $1 目录下以 $2 为名预留一个空文件，打印它的路径。同名的文件（含符号链接）已存在时
// 在扩展名之前加“-序号”。以 noclobber 创建，与同时进行的上传不会占用同一个名称。
const uploadReserve = `set -eu
d=$1 n=$2
mkdir -p "$d"
case $n in
?*.*) b=${n%.*} x=.${n##*.} ;;
*) b=$n x= ;;
esac
f=$d/$n i=1
while [ -e "$f" ] || [ -L "$f" ]; do
	if [ "$i" -gt 999 ]; then echo "同名文件过多" >&2; exit 3; fi
	f=$d/$b-$i$x
	i=$((i+1))
done
set -C
: >"$f"
printf '%s\n' "$f"`

// uploadWrite 从标准输入读取恰好 $2 字节写入 $1；读到的字节数不对（上传中断）时删除文件并以 4 结束。
// 标准输入读不到结束（见 dockerapi.ExecInput），所以按长度读取。
const uploadWrite = `f=$1 n=$2
if head -c "$n" >"$f"; then
	s=$(wc -c <"$f")
	[ $s -eq "$n" ] && exit 0
fi
rm -f "$f"
exit 4`

// UploadName 把浏览器给出的文件名整理为可用的文件名：只取最后一段；空白、控制字符与 shell 的特殊字符
// 换成下划线，粘贴进终端时不必加引号；去掉开头的点与短横线（不成为隐藏文件，也不像命令的选项）；
// 过长时截短主名、保留扩展名。整理后为空时为 file。
func UploadName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r == utf8.RuneError, unicode.IsSpace(r), unicode.IsControl(r), strings.ContainsRune("\"'`$!&;|<>(){}[]*?~#%^=,:\\", r):
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	name = strings.TrimLeft(b.String(), ".-")
	if len(name) > maxUploadName {
		ext := path.Ext(name)
		if len(ext) > 16 {
			ext = ""
		}
		base := name[:maxUploadName-len(ext)]
		for !utf8.ValidString(base) {
			base = base[:len(base)-1]
		}
		name = base + ext
	}
	if name == "" {
		name = "file"
	}
	return name
}

// Upload 把 r 中 size 字节的内容写入槽位 HOME 下的 uploads 目录，文件名由 name 整理而来（见 UploadName），
// 返回文件在槽内的路径。槽位须已就绪。写入失败时删除已写入的部分。
func (e *Engine) Upload(ctx context.Context, slot, name string, size int64, r io.Reader) (string, error) {
	if size < 0 {
		return "", fmt.Errorf("文件大小未知")
	}
	if size > MaxUploadBytes {
		return "", fmt.Errorf("文件大小超过上限 %d MB", MaxUploadBytes>>20)
	}
	if err := e.requireDocker(ctx, "上传文件"); err != nil {
		return "", err
	}
	st, err := e.SlotStatus(ctx, slot)
	if err != nil {
		return "", err
	}
	if st.State != StateReady {
		return "", &Guided{
			Msg: fmt.Sprintf("槽位 %s 的状态为 %s，尚未就绪，无法上传文件", slot, st.State),
			CLI: fmt.Sprintf("；请先执行 slot up %s", slot),
			Web: "；请先启动槽位",
		}
	}
	dir := path.Join(st.Identity.Home(), UploadDir)
	container := e.WorkerContainer(slot)

	res, err := e.dk.Exec(ctx, container, []string{"/bin/sh", "-c", uploadReserve, "sh", dir, UploadName(name)}, dockerapi.ExecOptions{})
	if err != nil {
		return "", fmt.Errorf("在槽位 %s 中创建文件: %w", slot, err)
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("在槽位 %s 中创建文件失败：%s", slot, firstLine(res.Stderr, res.ExitCode))
	}
	file := strings.TrimSuffix(res.Stdout, "\n")
	if path.Dir(file) != dir || strings.ContainsAny(path.Base(file), "/\n") {
		return "", fmt.Errorf("在槽位 %s 中创建文件：返回的路径 %q 不在 %s 中", slot, file, dir)
	}

	res, err = e.dk.ExecInput(ctx, container, []string{"/bin/sh", "-c", uploadWrite, "sh", file, strconv.FormatInt(size, 10)}, r)
	if err == nil && res.ExitCode == 0 {
		return file, nil
	}
	// 写入中断：脚本通常已删除文件；连接断开、来不及删除时在这里再删一次（请求可能已结束，另用一个期限）。
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_, _ = e.dk.Exec(cctx, container, []string{"rm", "-f", "--", file}, dockerapi.ExecOptions{})
	if res.ExitCode == 4 {
		return "", fmt.Errorf("上传中断：收到的内容少于 %d 字节，已删除未完成的文件", size)
	}
	if err != nil {
		return "", fmt.Errorf("向槽位 %s 写入文件: %w", slot, err)
	}
	return "", fmt.Errorf("向槽位 %s 写入文件失败：%s", slot, firstLine(res.Stderr, res.ExitCode))
}

// firstLine 取命令标准错误的第一行作为原因；没有输出时写退出码。
func firstLine(stderr string, code int) string {
	if s, _, _ := strings.Cut(strings.TrimSpace(stderr), "\n"); s != "" {
		return s
	}
	return fmt.Sprintf("退出码 %d", code)
}
