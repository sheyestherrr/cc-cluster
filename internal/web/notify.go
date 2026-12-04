package web

import (
	"errors"
	"net/url"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// 通知渠道的接口。渠道的地址与密钥是凭据：只接收，不返回；列表里只给出地址中的主机。

type notifierView struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Host 是推送地址中的主机；Telegram 使用官方接口时为空。
	Host string `json:"host,omitempty"`
	Chat string `json:"chat,omitempty"`
	// HasSecret 表示保存了密钥（不返回内容）。
	HasSecret   bool     `json:"has_secret"`
	Events      []string `json:"events"`
	WithIP      bool     `json:"with_ip"`
	WithSession bool     `json:"with_session"`
}

type notifyView struct {
	Targets []notifierView `json:"targets"`
	// Rounds 是槽位连续几轮检测无法连接后通知。
	Rounds int `json:"rounds"`
	// Kinds 与 Events 是可选的渠道类型与事件及其名称。
	Kinds  []model.Label `json:"kinds"`
	Events []model.Label `json:"events"`
}

type notifierInput struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	URL         string   `json:"url"`
	Secret      string   `json:"secret"`
	Chat        string   `json:"chat"`
	Events      []string `json:"events"`
	WithIP      bool     `json:"with_ip"`
	WithSession bool     `json:"with_session"`
}

func (in notifierInput) notifier(id string) model.Notifier {
	return model.Notifier{ID: id, Kind: in.Kind, URL: in.URL, Secret: in.Secret, Chat: in.Chat, Events: in.Events, WithIP: in.WithIP, WithSession: in.WithSession}
}

func (s *Server) notifyList(c *call) (any, error) {
	cfg, err := c.eng.NotifyConfig()
	if err != nil {
		return nil, err
	}
	out := notifyView{Targets: []notifierView{}, Rounds: cfg.Rounds(), Kinds: model.NotifyKinds, Events: model.NotifyEvents}
	for _, t := range cfg.Targets {
		v := notifierView{ID: t.ID, Kind: t.Kind, Chat: t.Chat, HasSecret: t.Secret != "", Events: orEmpty(t.Events), WithIP: t.WithIP, WithSession: t.WithSession}
		if u, err := url.Parse(t.URL); err == nil {
			v.Host = u.Host
		}
		out.Targets = append(out.Targets, v)
	}
	return out, nil
}

func (s *Server) notifyAdd(c *call) (any, error) {
	var in notifierInput
	if err := c.body(&in); err != nil {
		return nil, err
	}
	return nil, c.eng.AddNotifier(in.notifier(in.ID))
}

// notifyUpdate 修改一个渠道；类型不变时，地址与密钥留空表示保持原值。
func (s *Server) notifyUpdate(c *call) (any, error) {
	var in notifierInput
	if err := c.body(&in); err != nil {
		return nil, err
	}
	return nil, c.eng.UpdateNotifier(in.notifier(c.id))
}

func (s *Server) notifyRounds(c *call) (any, error) {
	var in struct {
		Rounds int `json:"rounds"`
	}
	if err := c.body(&in); err != nil {
		return nil, err
	}
	if in.Rounds == 0 {
		return nil, errors.New("未指定轮数")
	}
	return nil, c.eng.SetNotifyRounds(in.Rounds)
}
