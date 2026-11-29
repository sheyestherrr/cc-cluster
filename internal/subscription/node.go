package subscription

// 单独添加一个节点时的两种输入：一条分享链接，或一个 Mihomo 代理片段。本项目自己写的。

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// ParseLink 解析一条分享链接。出错时不回显链接本身：其中带有凭据。
func ParseLink(link string) (model.SubProxy, error) {
	line := strings.TrimSpace(link)
	if strings.ContainsAny(line, "\r\n") {
		return model.SubProxy{}, errors.New("只能填写一条分享链接")
	}
	scheme, _, _ := strings.Cut(line, "://")
	if linkSchemes[strings.ToLower(scheme)] == nil {
		return model.SubProxy{}, errors.New("无法识别该分享链接的协议：支持 ss、vmess、vless、trojan、hysteria2、socks5、http")
	}
	out, _, _ := parseLinks(line)
	if len(out) != 1 {
		return model.SubProxy{}, errors.New("无法解析该分享链接：格式有误，或使用了 Mihomo 不支持的传输方式")
	}
	return out[0], nil
}

// ParseFragment 解析一个 Mihomo 代理片段：JSON 或 YAML 的映射。从配置的 proxies 列表中复制的单个条目
// （带着“proxies:”一行或开头的“- ”）也可以。name 与 udp 由管理器设置，去掉；
// 类型、服务器、端口与不允许的字段由节点的校验检查。出错时不回显内容：其中带有凭据。
func ParseFragment(text string) (map[string]any, error) {
	text = strings.TrimSpace(text)
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		v = nil
		if err := yaml.Unmarshal([]byte(text), &v); err != nil {
			return nil, errors.New("片段不是有效的 JSON 或 YAML")
		}
	}
	if m, ok := v.(map[string]any); ok && len(m) == 1 {
		if list, ok := m["proxies"]; ok {
			v = list
		}
	}
	if list, ok := v.([]any); ok {
		if len(list) != 1 {
			return nil, fmt.Errorf("片段应只包含一个代理，实际为 %d 个", len(list))
		}
		v = list[0]
	}
	p, ok := plain(v).(map[string]any)
	if !ok || len(p) == 0 {
		return nil, errors.New(`片段应为一个代理的配置（键值映射），例如 {"type": "vless", "server": "…", "port": 443, …}`)
	}
	delete(p, "name")
	delete(p, "udp")
	return p, nil
}
