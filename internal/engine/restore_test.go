package engine

import (
	"testing"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// v0.0.5 及更早的版本停止槽位时只留下操作记录：升级后按它认出使用者停掉的槽位。
func TestStoppedSince(t *testing.T) {
	eng, st := newTestEngine(t, nil, nil)
	at := func(min int) time.Time { return time.Date(2026, 1, 1, 0, min, 0, 0, time.UTC) }
	for _, o := range []model.Op{
		{Time: at(10), Op: "slot.stop", Target: "a", OK: true},
		{Time: at(10), Op: "slot.stop", Target: "b", Error: "容器不存在"},
		{Time: at(10), Op: "slot.hold", Target: "c", OK: true},
	} {
		if err := st.AppendOp(o); err != nil {
			t.Fatal(err)
		}
	}
	if !eng.stoppedSince("a", at(5)) {
		t.Error("应用之后被停止的槽位应认出")
	}
	if eng.stoppedSince("a", at(15)) {
		t.Error("停止之后又启动过（应用时间更晚）的槽位不算")
	}
	for _, id := range []string{"b", "c", "d"} {
		if eng.stoppedSince(id, at(5)) {
			t.Errorf("槽位 %s 没有成功的停止记录，不应认作已停止", id)
		}
	}
}

// 没有操作记录（例如被使用者删除）时一律不认作已停止。
func TestStoppedSinceWithoutOps(t *testing.T) {
	eng, _ := newTestEngine(t, nil, nil)
	if eng.stoppedSince("a", time.Time{}) {
		t.Error("没有操作记录时不应认作已停止")
	}
}
