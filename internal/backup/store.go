package backup

import (
	"io"
	"strings"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
)

// ExportStore 导出数据目录 st，供命令行与网页界面共用：持数据目录的锁写设置部分，写 HOME 之前释放
// （HOME 可能很大，导出它时不占着锁）。version 是本程序的版本。结果记入操作记录。
func ExportStore(st *store.Store, out io.Writer, version string, withHome bool) (m Manifest, res Result, err error) {
	unlock, err := st.Lock()
	if err != nil {
		return m, res, err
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
		return m, res, err
	}
	slots, err := st.Slots()
	if err != nil {
		return m, res, err
	}
	m = Manifest{Version: version, Created: time.Now().UTC().Truncate(time.Second), Cluster: cl.Name, WithHome: withHome}
	for _, sl := range slots {
		m.Slots = append(m.Slots, sl.ID)
	}
	res, err = Export(st.Dir(), out, m, release)
	recordExport(st, m, res, err)
	return m, res, err
}

// recordExport 把一次导出记入操作记录：导出文件含凭据，记下何时导出过。
func recordExport(st *store.Store, m Manifest, res Result, err error) {
	detail := []string{"不含 HOME"}
	if m.WithHome {
		detail[0] = "含各槽位的 HOME"
	}
	if err == nil && len(res.Skipped) > 0 {
		detail = append(detail, "无法读取而未导出："+strings.Join(res.Skipped[:min(len(res.Skipped), 5)], "、"))
	}
	if err == nil && len(res.Changed) > 0 {
		detail = append(detail, "导出期间发生变化："+strings.Join(res.Changed[:min(len(res.Changed), 5)], "、"))
	}
	o := model.Op{Time: time.Now().UTC(), Op: "export", OK: err == nil && len(res.Skipped) == 0, Detail: strings.Join(detail, "；")}
	if err != nil {
		o.Error = err.Error()
	} else if len(res.Skipped) > 0 {
		o.Error = "部分文件无法读取"
	}
	_ = st.AppendOp(o)
}
