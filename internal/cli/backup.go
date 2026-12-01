package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sheyestherrr/cc-cluster/internal/backup"
	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
	"github.com/sheyestherrr/cc-cluster/internal/engine"
	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
	"github.com/sheyestherrr/cc-cluster/internal/update"
)

// sizeText 把字节数写成给人看的大小。
func sizeText(n int64) string {
	const unit = 1024
	switch {
	case n >= unit*unit*unit:
		return fmt.Sprintf("%.1f GiB", float64(n)/(unit*unit*unit))
	case n >= unit*unit:
		return fmt.Sprintf("%.1f MiB", float64(n)/(unit*unit))
	case n >= unit:
		return fmt.Sprintf("%.1f KiB", float64(n)/unit)
	}
	return fmt.Sprintf("%d 字节", n)
}

// someOf 列出前几项，其余的只给出个数。
func someOf(items []string) string {
	const max = 5
	if len(items) <= max {
		return strings.Join(items, "、")
	}
	return fmt.Sprintf("%s 等 %d 项", strings.Join(items[:max], "、"), len(items))
}

// exportCmd 把数据目录导出为一个文件，用于备份或迁移到别的目录、别的机器。
func (a *app) exportCmd() *cobra.Command {
	cmd := noTimeout(&cobra.Command{
		Use:               "export <文件>",
		Short:             "将设置、节点、订阅、网关、通知渠道、槽位与身份导出为一个文件，用于备份或迁移",
		Args:              exactArgs(1),
		ValidArgsFunction: completeFiles,
	})
	withHome := cmd.Flags().Bool("with-home", false, "同时导出各槽位的 HOME（含登录状态，文件可能很大）")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		out, err := filepath.Abs(args[0])
		if err != nil {
			return err
		}
		_, st, err := a.open(ctx, false)
		if err != nil {
			return err
		}
		if rel, err := filepath.Rel(st.Dir(), out); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("导出文件不能放在数据目录 %s 之内", st.Dir())
		}
		if _, err := os.Lstat(out); err == nil {
			return fmt.Errorf("文件 %s 已存在，请指定其他文件名", out)
		}

		unlock, err := st.Lock()
		if err != nil {
			return err
		}
		locked := true
		release := func() {
			if locked {
				unlock()
				locked = false
			}
		}
		defer release()
		cl, err := st.Cluster()
		if err != nil {
			return err
		}
		slots, err := st.Slots()
		if err != nil {
			return err
		}
		m := backup.Manifest{Version: Version, Created: time.Now().UTC().Truncate(time.Second), Cluster: cl.Name, WithHome: *withHome}
		for _, sl := range slots {
			m.Slots = append(m.Slots, sl.ID)
		}
		if *withHome {
			if running := a.runningSlots(ctx, st, slots); len(running) > 0 {
				fmt.Fprintf(a.errw, "提醒：槽位 %s 正在运行，其 HOME 中的文件可能在导出期间变化；需要一致的备份时，先执行 slot stop 再导出\n", someOf(running))
			}
		}

		// 先写到同一目录下的临时文件，完成后再改名：中途失败不留下不完整的导出文件。
		tmp, err := os.CreateTemp(filepath.Dir(out), filepath.Base(out)+".*.tmp")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		if err := tmp.Chmod(0o600); err != nil {
			tmp.Close()
			return err
		}
		// 设置部分写完即释放数据目录的锁：HOME 可能很大，导出它时不占着锁。
		res, err := backup.Export(st.Dir(), tmp, m, release)
		if err == nil {
			err = tmp.Sync()
		}
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("导出失败：%w", err)
		}
		if err := os.Rename(tmp.Name(), out); err != nil {
			return err
		}
		fi, err := os.Stat(out)
		if err != nil {
			return err
		}
		what := "设置、节点、订阅、网关、通知渠道、槽位与身份"
		holds := "节点与订阅的凭据、通知渠道的地址"
		if *withHome {
			what += "，以及各槽位的 HOME"
			holds += "，以及各槽位的登录状态"
		}
		fmt.Fprintf(a.out, "已导出到 %s：%d 个槽位，%d 个文件，%s。内容为%s\n", out, len(m.Slots), res.Files, sizeText(fi.Size()), what)
		fmt.Fprintf(a.out, "该文件未加密，包含%s；权限已设为仅本人可读写（0600）。请妥善保管，经网络传输或存放到其他位置前自行加密\n", holds)
		if !*withHome {
			fmt.Fprintln(a.out, "未导出 HOME：导入后各槽位的 HOME 为空，需重新安装并登录 Claude Code；需要保留时加 --with-home")
		}
		if len(res.Changed) > 0 {
			fmt.Fprintf(a.errw, "提醒：%d 个文件在导出期间发生变化，内容可能不完整：%s\n", len(res.Changed), someOf(res.Changed))
		}
		if len(res.Skipped) > 0 {
			return fmt.Errorf("%d 个文件或目录无法读取，未包含在导出文件中：%s", len(res.Skipped), someOf(res.Skipped))
		}
		return nil
	}
	return cmd
}

// runningSlots 返回 worker 正在运行的槽位；连不上 Docker 时返回空。
func (a *app) runningSlots(ctx context.Context, st *store.Store, slots []model.Slot) []string {
	dk, err := dockerapi.New(ctx, "")
	if err != nil {
		return nil
	}
	eng, err := engine.New(st, dk, a.errw)
	if err != nil {
		return nil
	}
	var running []string
	for _, sl := range slots {
		if c, err := dk.ContainerInspect(ctx, eng.WorkerContainer(sl.ID)); err == nil && c.State.Running {
			running = append(running, sl.ID)
		}
	}
	return running
}

// importCmd 把导出文件恢复到一个新的数据目录。
func (a *app) importCmd() *cobra.Command {
	cmd := noTimeout(&cobra.Command{
		Use:               "import <文件>",
		Short:             "将导出文件恢复到新的数据目录（用 --data-dir 指定，须不存在或为空）",
		Args:              exactArgs(1),
		ValidArgsFunction: completeFiles,
	})
	name := cmd.Flags().String("name", "", "更换容器名前缀；原数据目录仍在同一台机器上使用时需要")
	cmd.RunE = func(_ *cobra.Command, args []string) error {
		file := args[0]
		if err := a.requireDataDir(); err != nil {
			return err
		}
		dir, err := filepath.Abs(a.dataDir)
		if err != nil {
			return err
		}
		if *name != "" {
			if err := model.ValidateID("集群", *name); err != nil {
				return err
			}
		}
		// 只恢复到新的目录：不与已有的数据合并，也不覆盖。
		existed := false
		if entries, err := os.ReadDir(dir); err == nil {
			if len(entries) > 0 {
				return fmt.Errorf("数据目录 %s 已存在且不为空；导入只恢复到新的数据目录，请用 --data-dir 指定一个不存在的目录", dir)
			}
			existed = true
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
			return err
		}
		in, err := os.Open(file)
		if err != nil {
			return err
		}
		defer in.Close()

		// 先解到旁边的临时目录，全部完成后再改名为数据目录。
		tmp := dir + ".importing"
		if _, err := os.Lstat(tmp); err == nil {
			return fmt.Errorf("上一次导入留下的临时目录 %s 仍在，请确认后删除再试", tmp)
		}
		m, res, err := backup.Import(in, tmp, func(m backup.Manifest) error {
			if update.IsRelease(m.Version) && update.IsRelease(Version) && update.Compare(m.Version, Version) > 0 {
				return fmt.Errorf("导出文件由 cc-cluster %s 创建，高于当前的 %s；请先执行 cc-cluster update，再导入", m.Version, Version)
			}
			return nil
		})
		if err != nil {
			if errors.Is(err, backup.ErrNotExport) {
				return fmt.Errorf("%s %w", file, err)
			}
			return fmt.Errorf("导入失败，未作任何改动：%w", err)
		}
		notes, err := adoptImported(tmp, *name)
		if err != nil {
			_ = backup.RemoveTree(tmp)
			return fmt.Errorf("导入失败，未作任何改动：%w", err)
		}
		if existed {
			if err := os.Remove(dir); err != nil {
				_ = backup.RemoveTree(tmp)
				return err
			}
		}
		if err := os.Rename(tmp, dir); err != nil {
			_ = backup.RemoveTree(tmp)
			return err
		}

		fmt.Fprintf(a.out, "已导入到 %s：%s，%d 个文件（导出于 %s，cc-cluster %s）\n", dir, notes.summary, res.Files, m.Created.Local().Format("2006-01-02 15:04"), m.Version)
		for _, line := range notes.lines {
			fmt.Fprintln(a.out, line)
		}
		if !m.WithHome {
			fmt.Fprintln(a.out, "导出文件不含 HOME：各槽位的 HOME 为空，启动后需重新安装并登录 Claude Code")
		}
		fmt.Fprintln(a.out, "下一步：执行 cc-cluster doctor 检查运行环境（两个镜像需已拉取到本机），再执行 cc-cluster slot up <槽位> 启动槽位")
		fmt.Fprintln(a.out, "请勿在两台机器上同时使用同一个槽位：两处的身份与出口相同")
		return nil
	}
	return cmd
}

type importNotes struct {
	summary string
	lines   []string
}

// adoptImported 让导入的数据目录适应这台机器：按需更换容器名前缀，把槽位的用户 ID 改为当前用户
// （导入的文件归当前用户所有），并找出本机不存在的挂载目录。
func adoptImported(dir, name string) (notes importNotes, err error) {
	st, err := store.Open(dir)
	if err != nil {
		return notes, err
	}
	cl, err := st.Cluster()
	if err != nil {
		return notes, err
	}
	if name != "" && name != cl.Name {
		cl.Name = name
		if err := st.SaveCluster(cl); err != nil {
			return notes, err
		}
	}
	if err := cl.Validate(); err != nil {
		return notes, fmt.Errorf("集群设置无效：%w", err)
	}
	slots, err := st.Slots()
	if err != nil {
		return notes, err
	}
	nodes, err := st.Nodes()
	if err != nil {
		return notes, err
	}
	gateways, err := st.Gateways()
	if err != nil {
		return notes, err
	}
	subs, err := st.Subs()
	if err != nil {
		return notes, err
	}
	notes.summary = fmt.Sprintf("%d 个槽位、%d 个节点、%d 个网关、%d 个订阅，容器名前缀 %s", len(slots), len(nodes), len(gateways), len(subs), cl.Name)

	uid, gid := os.Getuid(), os.Getgid()
	var reowned, missing []string
	for _, sl := range slots {
		if sl.UID != uid || sl.GID != gid {
			sl.UID, sl.GID = uid, gid
			if err := st.SaveSlot(sl, false); err != nil {
				return notes, err
			}
			reowned = append(reowned, sl.ID)
		}
		for _, mt := range sl.Mounts {
			if fi, err := os.Stat(mt.Source); err != nil || !fi.IsDir() {
				missing = append(missing, fmt.Sprintf("%s（槽位 %s）", mt.Source, sl.ID))
			}
		}
	}
	if len(reowned) > 0 {
		notes.lines = append(notes.lines, fmt.Sprintf("已将槽位 %s 的用户 ID 改为当前用户（%d:%d），与导入的文件一致", someOf(reowned), uid, gid))
	}
	if len(missing) > 0 {
		notes.lines = append(notes.lines, "以下挂载的目录在本机不存在，启动对应的槽位前请创建，或用 slot unmount 移除：")
		for _, line := range missing {
			notes.lines = append(notes.lines, "  "+line)
		}
	}
	return notes, nil
}
