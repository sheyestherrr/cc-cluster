package subscription

import (
	"strings"
	"testing"
)

func TestParseLink(t *testing.T) {
	p, err := ParseLink("  trojan://s3cret-pass@203.0.113.2:443#hk-01\n")
	if err != nil {
		t.Fatalf("应能解析: %v", err)
	}
	if p.Name != "hk-01" || p.Proxy["type"] != "trojan" || p.Proxy["server"] != "203.0.113.2" {
		t.Fatalf("解析结果不对: %+v", p)
	}
	for _, c := range []struct{ name, link, want string }{
		{"两条", "trojan://s3cret-pass@203.0.113.2:443#a\ntrojan://s3cret-pass@203.0.113.3:443#b", "只能填写一条"},
		{"不支持的协议", "wireguard://s3cret-pass@203.0.113.2:51820", "无法识别该分享链接的协议"},
		{"不是链接", "s3cret-pass", "无法识别该分享链接的协议"},
		{"格式有误", "trojan://s3cret-pass@:443", "无法解析该分享链接"},
	} {
		_, err := ParseLink(c.link)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：应报“%s”，实际 %v", c.name, c.want, err)
		}
		if err != nil && strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s：报错不应包含凭据: %v", c.name, err)
		}
	}
}

func TestParseFragment(t *testing.T) {
	for _, c := range []struct{ name, text string }{
		{"JSON", `{"name":"x","type":"vless","server":"203.0.113.5","port":443,"uuid":"u-u-i-d","udp":true}`},
		{"YAML", "name: x\ntype: vless\nserver: 203.0.113.5\nport: 443\nuuid: u-u-i-d\nudp: true\n"},
		{"列表中的一项", "- {name: x, type: vless, server: 203.0.113.5, port: 443, uuid: u-u-i-d}"},
		{"带 proxies", "proxies:\n  - name: x\n    type: vless\n    server: 203.0.113.5\n    port: 443\n    uuid: u-u-i-d\n"},
	} {
		p, err := ParseFragment(c.text)
		if err != nil {
			t.Errorf("%s：应能解析: %v", c.name, err)
			continue
		}
		if p["type"] != "vless" || p["server"] != "203.0.113.5" || p["uuid"] != "u-u-i-d" {
			t.Errorf("%s：解析结果不对: %v", c.name, p)
		}
		if _, ok := p["name"]; ok {
			t.Errorf("%s：name 应去掉: %v", c.name, p)
		}
		if _, ok := p["udp"]; ok {
			t.Errorf("%s：udp 应去掉: %v", c.name, p)
		}
	}
	for _, c := range []struct{ name, text, want string }{
		{"两个代理", "- {type: ss, server: a, port: 1}\n- {type: ss, server: b, port: 2}", "实际为 2 个"},
		{"无效", "{type: [", "不是有效的 JSON 或 YAML"},
		{"不是映射", "s3cret-pass", "应为一个代理的配置"},
		{"空", "  ", "应为一个代理的配置"},
	} {
		_, err := ParseFragment(c.text)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：应报“%s”，实际 %v", c.name, c.want, err)
		}
		if err != nil && strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s：报错不应包含内容: %v", c.name, err)
		}
	}
}
