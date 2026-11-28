package model

import (
	"strings"
	"testing"
)

func TestNotifierValidate(t *testing.T) {
	good := []Notifier{
		{ID: "hook", Kind: NotifyWebhook, URL: "https://example.com/hook"},
		{ID: "hook2", Kind: NotifyWebhook, URL: "http://192.0.2.1:8080/hook", Secret: "tok", Events: []string{EventExitChanged, EventUpdate}},
		{ID: "tg", Kind: NotifyTelegram, Secret: "tok", Chat: "-100123456"},
		{ID: "tg2", Kind: NotifyTelegram, URL: "https://tg.example.com", Secret: "tok", Chat: "@my_channel"},
		{ID: "bark", Kind: NotifyBark, URL: "https://api.day.app/devicekey"},
		{ID: "ntfy", Kind: NotifyNtfy, URL: "https://ntfy.sh/topic", Secret: "tok", WithIP: true},
		{ID: "wecom", Kind: NotifyWeCom, URL: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=k"},
		{ID: "feishu", Kind: NotifyFeishu, URL: "https://open.feishu.cn/open-apis/bot/v2/hook/k", Secret: "sec"},
		{ID: "ding", Kind: NotifyDingTalk, URL: "https://oapi.dingtalk.com/robot/send?access_token=k"},
	}
	for _, n := range good {
		if err := n.Validate(); err != nil {
			t.Errorf("%s 应通过: %v", n.ID, err)
		}
	}
	bad := []struct {
		what string
		n    Notifier
	}{
		{"名称无效", Notifier{ID: "我的", Kind: NotifyWebhook, URL: "https://example.com/h"}},
		{"类型无效", Notifier{ID: "a", Kind: "sms", URL: "https://example.com/h"}},
		{"缺少地址", Notifier{ID: "a", Kind: NotifyWebhook}},
		{"地址不是 HTTP", Notifier{ID: "a", Kind: NotifyWebhook, URL: "file:///etc/passwd"}},
		{"地址没有主机", Notifier{ID: "a", Kind: NotifyWebhook, URL: "https:///hook"}},
		{"地址带换行", Notifier{ID: "a", Kind: NotifyWebhook, URL: "https://example.com/h\nX: y"}},
		{"密钥带换行", Notifier{ID: "a", Kind: NotifyWebhook, URL: "https://example.com/h", Secret: "a\r\nX: y"}},
		{"Telegram 缺少 token", Notifier{ID: "a", Kind: NotifyTelegram, Chat: "1"}},
		{"Telegram 缺少 chat", Notifier{ID: "a", Kind: NotifyTelegram, Secret: "tok"}},
		{"Telegram chat 无效", Notifier{ID: "a", Kind: NotifyTelegram, Secret: "tok", Chat: "abc"}},
		{"chat 用在别的类型上", Notifier{ID: "a", Kind: NotifyWebhook, URL: "https://example.com/h", Chat: "1"}},
		{"Bark 缺少设备 key", Notifier{ID: "a", Kind: NotifyBark, URL: "https://bark.example.com/"}},
		{"Bark 不使用密钥", Notifier{ID: "a", Kind: NotifyBark, URL: "https://api.day.app/k", Secret: "x"}},
		{"ntfy 缺少主题", Notifier{ID: "a", Kind: NotifyNtfy, URL: "https://ntfy.example.com"}},
		{"企业微信不使用密钥", Notifier{ID: "a", Kind: NotifyWeCom, URL: "https://qyapi.weixin.qq.com/x?key=k", Secret: "x"}},
		{"事件无效", Notifier{ID: "a", Kind: NotifyWebhook, URL: "https://example.com/h", Events: []string{"boom"}}},
		{"事件重复", Notifier{ID: "a", Kind: NotifyWebhook, URL: "https://example.com/h", Events: []string{EventUpdate, EventUpdate}}},
		{"地址过长", Notifier{ID: "a", Kind: NotifyWebhook, URL: "https://example.com/" + strings.Repeat("a", 2100)}},
	}
	for _, c := range bad {
		err := c.n.Validate()
		if err == nil {
			t.Errorf("%s：应被拒绝", c.what)
			continue
		}
		// 报错中不带地址与密钥。
		if (c.n.Secret != "" && strings.Contains(err.Error(), c.n.Secret)) || (len(c.n.URL) > 12 && strings.Contains(err.Error(), c.n.URL)) {
			t.Errorf("%s：报错中不应包含地址或密钥: %v", c.what, err)
		}
	}

	n := Notifier{Events: []string{EventUpdate}}
	if !n.Wants(EventUpdate) || n.Wants(EventRecovered) || !(Notifier{}).Wants(EventRecovered) {
		t.Error("Events 为空表示全部，否则只通知列出的事件")
	}
	if (Notify{}).Rounds() != DefaultUnreachableRounds || (Notify{UnreachableRounds: 5}).Rounds() != 5 {
		t.Error("未设置时使用默认的轮数")
	}
	for _, l := range NotifyKinds {
		if got, ok := LabelOf(NotifyKinds, l.ID); !ok || got != l.Label {
			t.Errorf("类型 %s 应能查到名称", l.ID)
		}
	}
}
