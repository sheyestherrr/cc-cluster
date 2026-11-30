package engine

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

func TestSetNode(t *testing.T) {
	yaml := `proxies:
  - {name: "JP 01", type: ss, server: 203.0.113.31, port: 8388, cipher: aes-256-gcm, password: a}
  - {name: "JP 02", type: ss, server: 203.0.113.32, port: 8388, cipher: aes-256-gcm, password: b}
`
	eng, st := newTestEngine(t, &yaml, map[string][]string{"hop.example.com": {"198.51.100.7"}})
	ctx := context.Background()
	socks := func(ip, pw string) map[string]any {
		return map[string]any{"type": "socks5", "server": ip, "port": 1080, "username": "u", "password": pw}
	}
	ptr := func(v string) *string { return &v }
	nodes := []model.Node{
		{ID: "free", Role: model.RoleLanding, Proxy: socks("203.0.113.9", "old"), TZ: "Asia/Tokyo", TZAuto: true,
			ExitReport: &model.ExitReport{IP: "203.0.113.50", CheckedAt: time.Now()}},
		{ID: "busy", Role: model.RoleLanding, Proxy: socks("203.0.113.10", "old")},
		{ID: "hop", Role: model.RoleTransit, Proxy: socks("203.0.113.20", "old")},
		{ID: "spare", Role: model.RoleTransit, Proxy: socks("203.0.113.21", "old")},
	}
	for _, n := range nodes {
		if err := eng.AddNode(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	if err := eng.AddGateway(model.Gateway{ID: "main", Transit: "hop"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.AddSlot(ctx, model.Slot{ID: "s", Gateway: "main", Landing: "busy", UID: 1000, GID: 1000}, SlotOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SubAdd(ctx, "air", "", SubInput{URL: "https://sub.example.com/x"}); err != nil {
		t.Fatal(err)
	}

	bad := []struct {
		what, id string
		ed       NodeEdit
		want     string
	}{
		{"没有任何修改", "free", NodeEdit{}, "未指定"},
		{"两种连接", "free", NodeEdit{Proxy: socks("203.0.113.9", "x"), Sub: &SubRef{Sub: "air", Name: "JP 01"}}, "只能指定一种"},
		{"使用中的节点改角色", "busy", NodeEdit{Role: ptr(model.RoleTransit)}, "槽位 s 用作落地"},
		{"使用中的中转改角色", "hop", NodeEdit{Role: ptr(model.RoleLanding)}, "网关 main 用作中转"},
		{"中转设时区", "spare", NodeEdit{TZ: ptr("Asia/Tokyo")}, "只有落地节点"},
		{"片段缺少 server", "free", NodeEdit{Proxy: map[string]any{"type": "socks5", "port": 1080}}, "缺少 server"},
		{"订阅中没有的节点", "free", NodeEdit{Sub: &SubRef{Sub: "air", Name: "none"}}, "没有名为"},
		// 使用中的节点改连接要撤线、重新应用网关，需要 Docker；没有时不改动。
		{"使用中的落地改连接", "busy", NodeEdit{Proxy: socks("203.0.113.10", "new")}, "需要连接 Docker"},
		{"使用中的中转改连接", "hop", NodeEdit{Proxy: socks("203.0.113.20", "new")}, "需要连接 Docker"},
	}
	for _, c := range bad {
		before, _ := st.Node(c.id)
		if _, err := eng.SetNode(ctx, c.id, c.ed); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：应报错（含 %q），得到 %v", c.what, c.want, err)
		}
		if after, _ := st.Node(c.id); !sameJSON(after.Proxy, before.Proxy) || after.Role != before.Role {
			t.Errorf("%s：失败时节点不应改变", c.what)
		}
	}

	// 只换口令：服务器没变，自动设置的时区与出口评估保留。
	res, err := eng.SetNode(ctx, "free", NodeEdit{Proxy: socks("203.0.113.9", "new")})
	if err != nil || res.Node.Proxy["password"] != "new" || res.Node.TZ != "Asia/Tokyo" || res.Node.ExitReport == nil {
		t.Fatalf("换口令: %+v %v", res.Node, err)
	}
	// 换服务器：未被使用的落地无从核对出口，按出口已改变处理，时区与出口评估清掉，下次启动时重新探测。
	res, err = eng.SetNode(ctx, "free", NodeEdit{Proxy: socks("203.0.113.19", "new")})
	if err != nil || res.Node.Server() != "203.0.113.19" || res.Node.TZ != "" || res.Node.TZAuto || res.Node.ExitReport != nil {
		t.Fatalf("换服务器: %+v %v", res.Node, err)
	}
	// 使用者指定的时区不随连接改变。
	if _, err := eng.SetNode(ctx, "free", NodeEdit{TZ: ptr("Europe/Berlin")}); err != nil {
		t.Fatal(err)
	}
	if res, err = eng.SetNode(ctx, "free", NodeEdit{Proxy: socks("203.0.113.29", "new")}); err != nil || res.Node.TZ != "Europe/Berlin" {
		t.Fatalf("指定的时区应保留: %+v %v", res.Node, err)
	}

	// 改为订阅中的节点：记下来源，沿用订阅条目上的出口预评估（时区）。
	sub, _ := st.Sub("air")
	sub.Proxies[1].Exit = &model.ExitProbe{IP: "198.51.100.32", TZ: "Asia/Seoul", At: time.Now()}
	if err := st.SaveSub(sub, false); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SetNode(ctx, "free", NodeEdit{TZ: ptr("")}); err != nil {
		t.Fatal(err)
	}
	res, err = eng.SetNode(ctx, "free", NodeEdit{Sub: &SubRef{Sub: "air", Name: "JP 02"}})
	if err != nil || res.Node.Source == nil || res.Node.Source.Name != "JP 02" || res.Node.Server() != "203.0.113.32" || res.Node.TZ != "Asia/Seoul" || !res.Node.TZAuto {
		t.Fatalf("改为订阅中的节点: %+v %v", res.Node, err)
	}
	// 改用其他来源后不再随订阅刷新，并给出提醒。
	res, err = eng.SetNode(ctx, "free", NodeEdit{Proxy: socks("203.0.113.32", "x")})
	if err != nil || res.Node.Source != nil || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "不再随订阅 air 刷新") {
		t.Fatalf("脱离订阅: %+v %v %v", res.Node, res.Warnings, err)
	}

	// 只改时区、预期出口：保存，提醒使用它的槽位重新启动后生效。
	res, err = eng.SetNode(ctx, "busy", NodeEdit{TZ: ptr("Asia/Tokyo"), ExpectExitIP: ptr("203.0.113.60")})
	if err != nil || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "槽位 s 使用该落地") {
		t.Fatalf("改时区: %v %v", res.Warnings, err)
	}
	if n, _ := st.Node("busy"); n.TZ != "Asia/Tokyo" || n.ExpectExitIP != "203.0.113.60" {
		t.Fatalf("修改应写入数据目录: %+v", n)
	}
	// 与当前相同：不改动，给出说明。
	if res, err = eng.SetNode(ctx, "busy", NodeEdit{TZ: ptr("Asia/Tokyo")}); err != nil || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "未作改动") {
		t.Fatalf("各项相同时应说明未作改动: %v %v", res.Warnings, err)
	}

	// 未被使用的中转：服务器改为域名时解析首跳地址；手动指定后不再自动解析。
	if res, err = eng.SetNode(ctx, "spare", NodeEdit{Proxy: socks("hop.example.com", "old")}); err != nil || res.Node.ConnectIPv4 != "198.51.100.7" || !res.Node.ConnectAuto {
		t.Fatalf("中转换为域名: %+v %v", res.Node, err)
	}
	if res, err = eng.SetNode(ctx, "spare", NodeEdit{ConnectIPv4: ptr("198.51.100.8")}); err != nil || res.Node.ConnectIPv4 != "198.51.100.8" || res.Node.ConnectAuto {
		t.Fatalf("指定首跳地址: %+v %v", res.Node, err)
	}
	if res, err = eng.SetNode(ctx, "spare", NodeEdit{ConnectIPv4: ptr("")}); err != nil || res.Node.ConnectIPv4 != "198.51.100.7" || !res.Node.ConnectAuto {
		t.Fatalf("清除首跳地址后应重新解析: %+v %v", res.Node, err)
	}

	// 未被使用的节点可以改角色；只属于另一角色的信息随之清掉。
	if res, err = eng.SetNode(ctx, "free", NodeEdit{Role: ptr(model.RoleTransit)}); err != nil || res.Node.Role != model.RoleTransit || res.Node.TZ != "" || res.Node.ExitReport != nil {
		t.Fatalf("落地改为中转: %+v %v", res.Node, err)
	}

	// 槽位专用的出口节点：连接与角色随槽位的出口设置，时区可以改。
	exit := model.Node{ID: ExitNodeID("s2"), Role: model.RoleLanding, Direct: true, Proxy: socks("203.0.113.40", "p")}
	if err := st.SaveNode(exit, true); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SetNode(ctx, exit.ID, NodeEdit{Proxy: socks("203.0.113.41", "p")}); err == nil || !strings.Contains(err.Error(), "请为槽位 s2 更换出口") {
		t.Errorf("槽位专用的出口节点不能单独改连接: %v", err)
	}
	if _, err := eng.SetNode(ctx, exit.ID, NodeEdit{TZ: ptr("Asia/Tokyo")}); err != nil {
		t.Errorf("槽位专用的出口节点可以改时区: %v", err)
	}
}

func TestRelinkNotices(t *testing.T) {
	r := Relink{
		Disconnected: []string{"a", "b", "c"},
		Rechecked:    []string{"a", "b"},
		Failed:       map[string]string{"b": "槽位 b 的出口由 1.1.1.1 变为 2.2.2.2，未接线；确认使用新的出口后请重新启动该槽位"},
	}
	got := strings.Join(r.Notices(), "\n")
	for _, want := range []string{"槽位 b 的出口由 1.1.1.1 变为 2.2.2.2", "槽位 a 已重新接线，出口未变", "槽位 c 已撤线，重新启动并通过出口核对后恢复"} {
		if !strings.Contains(got, want) {
			t.Errorf("说明中缺少 %q：\n%s", want, got)
		}
	}
	if (Relink{Reloaded: []string{"main"}}).Notices()[0] != "已重新应用网关 main 的配置" {
		t.Error("重新应用网关的说明不对")
	}

	// 出口是否仍可认为不变：有槽位以原来的出口通过核对时不变；否则看是否发现出口变了或服务器换了。
	cases := []struct {
		r      Relink
		server bool
		want   bool
	}{
		{Relink{}, false, false},
		{Relink{}, true, true},
		{Relink{Rechecked: []string{"a"}}, true, false},
		{Relink{Rechecked: []string{"a"}, Failed: map[string]string{"a": "x"}}, false, false},
		{Relink{Rechecked: []string{"a"}, Failed: map[string]string{"a": "x"}, moved: true}, false, true},
	}
	for i, c := range cases {
		if got := c.r.exitUnknown(c.server); got != c.want {
			t.Errorf("第 %d 组：exitUnknown = %v，应为 %v", i, got, c.want)
		}
	}
}
