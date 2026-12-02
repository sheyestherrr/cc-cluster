package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
)

func TestSlotExitFromSub(t *testing.T) {
	eng, st := newTestEngine(t, nil, nil)
	ctx := context.Background()
	socks := func(ip string) map[string]any {
		return map[string]any{"type": "socks5", "server": ip, "port": 1080}
	}
	ptr := func(v string) *string { return &v }
	if err := st.SaveSub(model.Subscription{ID: "s", URL: "https://sub.invalid/x", Proxies: []model.SubProxy{
		{Name: "jp", Proxy: socks("203.0.113.1")},
		{Name: "us", Proxy: socks("203.0.113.2")},
	}}, true); err != nil {
		t.Fatal(err)
	}
	for _, n := range []model.Node{
		{ID: "home", Role: model.RoleLanding, Proxy: socks("203.0.113.9")},
		{ID: "hop", Role: model.RoleTransit, Proxy: socks("203.0.113.20")},
		{ID: "x-exit", Role: model.RoleLanding, Proxy: socks("203.0.113.30")},
	} {
		if err := eng.AddNode(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	// 名称 direct 已被带中转的网关占用：不经中转时改用 direct-2。
	if err := eng.AddGateway(model.Gateway{ID: DirectGatewayID, Transit: "hop"}); err != nil {
		t.Fatal(err)
	}
	add := func(id, landing string, sub *SubRef, gateway string) []string {
		t.Helper()
		gw, land, undo, err := eng.PrepareExit(id, landing, sub, gateway)
		if err != nil {
			t.Fatal(err)
		}
		_, warnings, err := eng.AddSlot(ctx, model.Slot{ID: id, Gateway: gw, Landing: land, UID: 1000, GID: 1000}, SlotOptions{})
		if err != nil {
			undo()
			t.Fatal(err)
		}
		return warnings
	}

	add("a", "", &SubRef{Sub: "s", Name: "jp"}, "")
	a, _ := st.Slot("a")
	if a.Gateway != "direct-2" || a.Landing != "a-exit" {
		t.Fatalf("应使用不带中转的网关 direct-2 与专用出口节点 a-exit: %+v", a)
	}
	n, err := st.Node("a-exit")
	if err != nil || !n.Direct || n.Role != model.RoleLanding || n.Source == nil || *n.Source != (model.NodeSource{Sub: "s", Name: "jp"}) {
		t.Fatalf("专用出口节点应记下来源并标记: %+v %v", n, err)
	}
	if gw, _ := st.Gateway("direct-2"); gw.Transit != "" {
		t.Fatalf("direct-2 不应带中转: %+v", gw)
	}

	// 另一个槽位选同一个订阅节点：各自登记一份，按片段相同提醒出口地址相同，并沿用 direct-2。
	w := strings.Join(add("b", "", &SubRef{Sub: "s", Name: "jp"}, ""), "\n")
	if b, _ := st.Slot("b"); b.Gateway != "direct-2" || b.Landing != "b-exit" {
		t.Fatalf("槽位 b 应有自己的出口节点并沿用 direct-2: %+v", b)
	}
	if !strings.Contains(w, "已是槽位 a 的出口") {
		t.Errorf("片段相同的出口应提醒地址相同: %s", w)
	}
	add("x", "home", nil, "")

	bad := []struct {
		what string
		run  func() error
	}{
		{"落地与订阅节点同时指定", func() error {
			_, _, _, err := eng.PrepareExit("c", "home", &SubRef{Sub: "s", Name: "jp"}, "")
			return err
		}},
		{"落地与订阅节点都未指定", func() error { _, _, _, err := eng.PrepareExit("c", "", nil, ""); return err }},
		{"订阅中没有该节点", func() error {
			_, _, _, err := eng.PrepareExit("c", "", &SubRef{Sub: "s", Name: "none"}, "")
			return err
		}},
		{"其他槽位的专用出口节点", func() error {
			_, _, err := eng.AddSlot(ctx, model.Slot{ID: "c", Gateway: "direct-2", Landing: "a-exit", UID: 1000, GID: 1000}, SlotOptions{})
			return err
		}},
		{"改用其他槽位的专用出口节点", func() error { _, _, err := eng.SetSlot(ctx, "b", SlotEdit{Landing: ptr("a-exit")}); return err }},
		{"落地与订阅节点同时修改", func() error {
			_, _, err := eng.SetSlot(ctx, "a", SlotEdit{Landing: ptr("home"), ExitSub: &SubRef{Sub: "s", Name: "us"}})
			return err
		}},
		{"同名的普通节点已存在", func() error {
			_, _, err := eng.SetSlot(ctx, "x", SlotEdit{ExitSub: &SubRef{Sub: "s", Name: "us"}})
			return err
		}},
	}
	for _, c := range bad {
		if err := c.run(); err == nil {
			t.Errorf("%s：应被拒绝", c.what)
		}
	}
	if _, err := st.Slot("c"); err == nil {
		t.Error("被拒绝时不应创建槽位")
	}

	// 与当前相同的订阅节点、已在使用的不带中转的网关：不改动，不需要 Docker。
	for _, ed := range []SlotEdit{{ExitSub: &SubRef{Sub: "s", Name: "jp"}}, {Gateway: ptr("")}} {
		if _, w, err := eng.SetSlot(ctx, "a", ed); err != nil || len(w) != 1 || !strings.Contains(w[0], "未作改动") {
			t.Errorf("与当前相同时应说明未作改动: %v %v", w, err)
		}
	}

	// 更换出口要先撤线：没有 Docker 时不保存，也不替换或删除出口节点。
	for _, ed := range []SlotEdit{{ExitSub: &SubRef{Sub: "s", Name: "us"}}, {Landing: ptr("home")}} {
		if _, _, err := eng.SetSlot(ctx, "a", ed); err == nil || !strings.Contains(err.Error(), "Docker") {
			t.Errorf("没有 Docker 连接时不应更换出口: %v", err)
		}
	}
	if n, err := st.Node("a-exit"); err != nil || n.Proxy["server"] != "203.0.113.1" {
		t.Errorf("更换失败时出口节点不应改变: %+v %v", n, err)
	}
	if a, _ := st.Slot("a"); a.Landing != "a-exit" {
		t.Errorf("更换失败时槽位不应改变: %+v", a)
	}

	// 创建槽位失败时 undo 删除登记的出口节点。
	_, land, undo, err := eng.PrepareExit("d", "", &SubRef{Sub: "s", Name: "us"}, "direct-2")
	if err != nil || land != "d-exit" {
		t.Fatalf("准备出口失败: %s %v", land, err)
	}
	undo()
	if _, err := st.Node("d-exit"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("undo 后出口节点应已删除: %v", err)
	}
}

// 网关在有无中转之间切换：供“不经中转”的槽位使用的网关不能加中转；其余的检查之后要连接 Docker。
func TestGatewayTransitSwitch(t *testing.T) {
	eng, st := newTestEngine(t, nil, nil)
	ctx := context.Background()
	socks := func(ip string) map[string]any {
		return map[string]any{"type": "socks5", "server": ip, "port": 1080}
	}
	for _, n := range []model.Node{
		{ID: "home", Role: model.RoleLanding, Proxy: socks("203.0.113.9")},
		{ID: "hop", Role: model.RoleTransit, Proxy: socks("203.0.113.20")},
	} {
		if err := eng.AddNode(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	// 名称 direct 已被带中转的网关占用：不经中转时改用 direct-2。
	for _, g := range []model.Gateway{{ID: DirectGatewayID, Transit: "hop"}, {ID: "solo"}} {
		if err := eng.AddGateway(g); err != nil {
			t.Fatal(err)
		}
	}
	gw, land, _, err := eng.PrepareExit("a", "home", nil, "")
	if err != nil || gw != "direct-2" {
		t.Fatalf("不经中转应使用 direct-2: %s %v", gw, err)
	}
	for id, g := range map[string]string{"a": gw, "b": "solo", "c": DirectGatewayID} {
		if _, _, err := eng.AddSlot(ctx, model.Slot{ID: id, Gateway: g, Landing: land, UID: 1000, GID: 1000}, SlotOptions{}); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		what, want string
		run        func() error
	}{
		{"供不经中转的槽位使用的网关加中转", "供不经中转的槽位使用", func() error {
			_, err := eng.SetGatewayTransits(ctx, "direct-2", []string{"hop"}, TransitOptions{})
			return err
		}},
		{"未指定中转", "至少指定一个中转", func() error {
			_, err := eng.SetGatewayTransits(ctx, "solo", nil, TransitOptions{})
			return err
		}},
		{"去掉不带中转的网关的中转", "未使用中转", func() error {
			_, err := eng.UnsetGatewayTransit(ctx, "solo", TransitOptions{})
			return err
		}},
		// 以下通过了检查，接着要在一次性容器里验证各槽位的落地：没有 Docker 时不保存。
		{"自己建的不带中转的网关加中转", "需要连接 Docker", func() error {
			_, err := eng.SetGatewayTransits(ctx, "solo", []string{"hop"}, TransitOptions{})
			return err
		}},
		{"去掉中转", "验证直连落地的连通性时出错，未去掉中转", func() error {
			_, err := eng.UnsetGatewayTransit(ctx, DirectGatewayID, TransitOptions{})
			return err
		}},
	}
	for _, c := range cases {
		if err := c.run(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：应报“%s”，得到 %v", c.what, c.want, err)
		}
	}
	if g, _ := st.Gateway("solo"); g.Transit != "" {
		t.Errorf("未保存时网关不应改变: %+v", g)
	}
	if g, _ := st.Gateway(DirectGatewayID); g.Transit != "hop" {
		t.Errorf("未保存时网关不应改变: %+v", g)
	}
	for id, want := range map[string]bool{"direct": true, "direct-2": true, "direct-12": true, "direct-": false, "direct-a": false, "direct-2a": false, "directs": false, "solo": false} {
		if isAutoDirect(id) != want {
			t.Errorf("isAutoDirect(%q) 应为 %v", id, want)
		}
	}
}
