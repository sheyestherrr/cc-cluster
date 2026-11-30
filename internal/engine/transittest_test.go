package engine

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

func TestTransitLines(t *testing.T) {
	socks := func(ip string) map[string]any {
		return map[string]any{"type": "socks5", "server": ip, "port": 1080}
	}
	landing := model.Node{ID: "home", Role: model.RoleLanding, Proxy: socks("203.0.113.9")}
	lh := model.ProxyHash(landing.Proxy)
	at := time.Now().UTC()
	line := func(p map[string]any, landingHash string, delay int, bps int64) map[string]model.NodeLine {
		l := model.NodeLine{LandingHash: landingHash, ProxyHash: model.ProxyHash(p), DelayMS: delay, At: at}
		if bps > 0 {
			l.Speed = &model.LineSpeed{BPS: bps, At: at}
		}
		return map[string]model.NodeLine{"home": l}
	}
	fast, slow, stale, moved, fresh := socks("203.0.113.1"), socks("203.0.113.2"), socks("203.0.113.3"), socks("203.0.113.4"), socks("203.0.113.5")
	nodes := []model.Node{
		landing,
		// 延迟低但慢：综合推荐排在快的后面。
		{ID: "slow", Role: model.RoleTransit, Proxy: slow, Via: line(slow, lh, 200, 300*1024)},
		{ID: "fast", Role: model.RoleTransit, Proxy: fast, Via: line(fast, lh, 320, 10<<20)},
		// 落地的配置在测试之后变更过。
		{ID: "stale", Role: model.RoleTransit, Proxy: stale, Via: line(stale, "old", 100, 0)},
		// 中转自身的配置在测试之后变更过（例如随订阅刷新）。
		{ID: "moved", Role: model.RoleTransit, Proxy: moved, Via: line(socks("198.51.100.1"), lh, 100, 0)},
		{ID: "fresh", Role: model.RoleTransit, Proxy: fresh},
	}
	res := transitLines(nodes, landing)
	if len(res) != 5 {
		t.Fatalf("应只列出中转: %+v", res)
	}
	if res[0].Name != "fast" || !res[0].Recommended || res[1].Name != "slow" || res[1].Recommended {
		t.Errorf("应按综合推荐排序并标出推荐: %+v", res[:2])
	}
	for _, d := range res[2:] {
		if d.DelayMS != 0 || d.Speed != nil {
			t.Errorf("%s：配置变更过或未测试的应按未测试处理: %+v", d.Name, d)
		}
	}
}

func TestTransitTestRejects(t *testing.T) {
	eng, _ := newTestEngine(t, nil, nil)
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
	many := make([]string, MaxSpeedNodes+1)
	for i := range many {
		many[i] = "hop"
	}
	bad := []struct {
		what string
		opt  TransitTestOptions
		want string
	}{
		{"未指定落地", TransitTestOptions{}, "未指定落地"},
		{"落地的角色不对", TransitTestOptions{Landing: "hop"}, "不是落地"},
		{"中转的角色不对", TransitTestOptions{Landing: "home", IDs: []string{"home"}}, "不是中转"},
		{"中转不存在", TransitTestOptions{Landing: "home", IDs: []string{"none"}}, "none"},
		{"速度一次测得过多", TransitTestOptions{Landing: "home", IDs: many, Speed: true}, "一次最多"},
		{"测速地址无效", TransitTestOptions{Landing: "home", Speed: true, SpeedURL: "ftp://x"}, "测速地址"},
		{"没有 Docker", TransitTestOptions{Landing: "home"}, "Docker"},
	}
	for _, c := range bad {
		if _, err := eng.TransitTest(ctx, c.opt); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：应报错且包含 %q: %v", c.what, c.want, err)
		}
	}
}
