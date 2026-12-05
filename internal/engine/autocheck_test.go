package engine

import (
	"context"
	"testing"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// 只列出已接线、没有停止或断网、没有自检结果、这次接线没有尝试过的槽位；关闭设置后不运行。
func TestDueChecks(t *testing.T) {
	eng, st := newTestEngine(t, nil, nil)
	at := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
	for _, id := range []string{"fresh", "rewired", "checked", "held", "stopped", "never", "tried"} {
		if err := st.SaveSlot(model.Slot{ID: id, Gateway: "g", Landing: "l"}, true); err != nil {
			t.Fatal(err)
		}
		if id == "never" {
			continue
		}
		if err := st.SaveApplied(id, model.Applied{AppliedAt: at, Stopped: id == "stopped"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SaveCheck("checked", model.SlotCheck{At: at}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetHold("held", model.Hold{Reason: "测试", At: at}); err != nil {
		t.Fatal(err)
	}
	// rewired 尝试过的是上一次接线，这次接线仍要自检。
	tried := map[string]time.Time{"tried": at, "rewired": at.Add(-time.Hour)}
	due, err := eng.dueChecks(tried)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, d := range due {
		got[d.id] = true
		if !d.appliedAt.Equal(at) {
			t.Errorf("%s 的接线时间为 %v", d.id, d.appliedAt)
		}
	}
	if len(got) != 2 || !got["fresh"] || !got["rewired"] {
		t.Fatalf("等待自检的槽位为 %v，应为 fresh 与 rewired", due)
	}

	if !eng.AutoCheck() {
		t.Fatal("默认应开启自动自检")
	}
	if err := eng.SetAutoCheck(false); err != nil {
		t.Fatal(err)
	}
	if eng.AutoCheck() {
		t.Fatal("关闭后仍报告开启")
	}
	// 关闭时不查看槽位状态（测试引擎没有 Docker，查看就会出错），也不记入 tried。
	if err := eng.CheckDue(context.Background(), tried); err != nil {
		t.Fatal(err)
	}
	if len(tried) != 2 {
		t.Fatalf("关闭时记入了 tried：%v", tried)
	}
}
