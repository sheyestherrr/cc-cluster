package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

func TestSetSlot(t *testing.T) {
	eng, st := newTestEngine(t, nil, nil)
	ctx := context.Background()
	proxy := func(ip string) map[string]any {
		return map[string]any{"type": "socks5", "server": ip, "port": 1080}
	}
	for id, ip := range map[string]string{"land-a": "203.0.113.9", "land-b": "203.0.113.10"} {
		if err := eng.AddNode(ctx, model.Node{ID: id, Role: model.RoleLanding, Proxy: proxy(ip)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := eng.AddNode(ctx, model.Node{ID: "hop", Role: model.RoleTransit, Proxy: proxy("203.0.113.20")}); err != nil {
		t.Fatal(err)
	}
	if err := eng.AddGateway(model.Gateway{ID: "solo"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.AddSlot(ctx, model.Slot{ID: "s", Gateway: "solo", Landing: "land-a", UID: 1000, GID: 1000}, SlotOptions{}); err != nil {
		t.Fatal(err)
	}
	before, _ := st.Slot("s")
	ptr := func(v string) *string { return &v }

	// 只改限额与时区：不需要 Docker，网段与出口不变。
	mem, cpus, on := int64(4<<30), 2.0, true
	sl, warnings, err := eng.SetSlot(ctx, "s", SlotEdit{MemoryBytes: &mem, CPUs: &cpus, TZ: ptr("Asia/Tokyo"), FakeProc: &on})
	if err != nil || len(warnings) != 0 {
		t.Fatalf("修改限额失败: %v %v", err, warnings)
	}
	if sl.MemoryBytes != mem || sl.CPUs != 2 || sl.TZ != "Asia/Tokyo" || !sl.FakeProc || sl.Subnet != before.Subnet || sl.Landing != "land-a" {
		t.Fatalf("修改后的槽位不对: %+v", sl)
	}
	if saved, _ := st.Slot("s"); saved.MemoryBytes != mem {
		t.Fatal("修改应写入数据目录")
	}

	// .git 只读：只改配置，槽位的期望配置摘要随之改变（运行中的槽位显示“配置待应用”）。
	ident, _, _ := st.Identity("s")
	plan := &gatewayPlan{gw: model.Gateway{ID: "solo"}, landings: map[string]model.Node{}}
	d1, _ := eng.slotDigest(sl, ident, plan)
	if sl, _, err = eng.SetSlot(ctx, "s", SlotEdit{GitReadOnly: &on}); err != nil || !sl.GitReadOnly {
		t.Fatalf("开启 .git 只读失败: %v %+v", err, sl)
	}
	if d2, _ := eng.slotDigest(sl, ident, plan); d2 == d1 {
		t.Fatal("开启 .git 只读应改变槽位的期望配置摘要")
	}

	// 与当前相同：不改动，给出说明。
	if _, warnings, err := eng.SetSlot(ctx, "s", SlotEdit{CPUs: &cpus}); err != nil || len(warnings) != 1 {
		t.Fatalf("各项相同时应说明未作改动: %v %v", err, warnings)
	}

	negative := -1.0
	bad := []struct {
		what string
		ed   SlotEdit
	}{
		{"没有任何修改", SlotEdit{}},
		{"时区写法不对", SlotEdit{TZ: ptr("Asia/Tokyo; id")}},
		{"落地不存在", SlotEdit{Landing: ptr("none")}},
		{"落地的角色不对", SlotEdit{Landing: ptr("hop")}},
		{"网关不存在", SlotEdit{Gateway: ptr("none")}},
		{"CPU 限额为负", SlotEdit{CPUs: &negative}},
		{"关掉限额却保留显示", SlotEdit{MemoryBytes: new(int64), CPUs: new(float64)}},
	}
	for _, c := range bad {
		if _, _, err := eng.SetSlot(ctx, "s", c.ed); err == nil {
			t.Errorf("%s：应被拒绝", c.what)
		}
	}
	if saved, _ := st.Slot("s"); saved.Landing != "land-a" || saved.Gateway != "solo" || saved.TZ != "Asia/Tokyo" {
		t.Fatalf("被拒绝的修改不应写入: %+v", saved)
	}
	if _, _, err := eng.SetSlot(ctx, "none", SlotEdit{CPUs: &cpus}); err == nil {
		t.Error("不存在的槽位应报错")
	}

	// 更换出口要先撤线，所以需要 Docker；没有连接时不保存。
	_, _, err = eng.SetSlot(ctx, "s", SlotEdit{Landing: ptr("land-b")})
	if err == nil || !strings.Contains(err.Error(), "Docker") {
		t.Fatalf("没有 Docker 连接时不应更换出口: %v", err)
	}
	if saved, _ := st.Slot("s"); saved.Landing != "land-a" {
		t.Fatal("更换出口失败时配置不应改变")
	}
}
