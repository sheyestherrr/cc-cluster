package model

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// 通知渠道的类型。
const (
	NotifyWebhook  = "webhook"
	NotifyTelegram = "telegram"
	NotifyBark     = "bark"
	NotifyNtfy     = "ntfy"
	NotifyWeCom    = "wecom"
	NotifyFeishu   = "feishu"
	NotifyDingTalk = "dingtalk"
)

// 通知的事件。
const (
	EventExitChanged    = "exit-changed"    // 持续检测发现出口变更，已自动断网
	EventUnreachable    = "unreachable"     // 连续多轮检测无法连接
	EventRecovered      = "recovered"       // 发过无法连接的通知之后恢复
	EventRestoreFailed  = "restore-failed"  // 宿主重启后的自动恢复未能完成
	EventSubFailed      = "sub-failed"      // 订阅的自动刷新失败
	EventSessionBlocked = "session-blocked" // Claude Code 的后台会话由执行中转为等待确认
	EventSessionEnded   = "session-ended"   // Claude Code 的后台会话完成或失败
	EventUpdate         = "update"          // 有新版本
)

// Label 是给人看的名称。
type Label struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// NotifyKinds 是支持的通知渠道类型，按界面上的顺序。
var NotifyKinds = []Label{
	{NotifyWebhook, "通用 Webhook"},
	{NotifyTelegram, "Telegram"},
	{NotifyBark, "Bark"},
	{NotifyNtfy, "ntfy"},
	{NotifyWeCom, "企业微信群机器人"},
	{NotifyFeishu, "飞书自定义机器人"},
	{NotifyDingTalk, "钉钉自定义机器人"},
}

// NotifyEvents 是可以订阅的事件，按界面上的顺序。
var NotifyEvents = []Label{
	{EventExitChanged, "出口变更并已自动断网"},
	{EventUnreachable, "连续多轮无法连接"},
	{EventRecovered, "恢复连接"},
	{EventRestoreFailed, "宿主重启后槽位未能恢复"},
	{EventSubFailed, "订阅自动刷新失败"},
	{EventSessionBlocked, "后台会话等待确认"},
	{EventSessionEnded, "后台会话完成或失败"},
	{EventUpdate, "有新版本"},
}

// LabelOf 返回 id 在 list 中的名称；没有时 ok 为 false，名称为 id 本身。
func LabelOf(list []Label, id string) (label string, ok bool) {
	for _, l := range list {
		if l.ID == id {
			return l.Label, true
		}
	}
	return id, false
}

const (
	// MaxNotifiers 是通知渠道的个数上限。
	MaxNotifiers = 16
	// DefaultUnreachableRounds 是连续几轮无法连接后发出通知的默认值。
	DefaultUnreachableRounds = 3
	// MaxUnreachableRounds 是该设置的上限。
	MaxUnreachableRounds = 100
)

// Notifier 是一个通知渠道。URL 与 Secret 是凭据：不显示、不写入日志与操作记录。
type Notifier struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// URL 是推送地址。Telegram 可以留空（使用官方接口）；填写时是接口的地址，用于自建的反向代理。
	URL string `json:"url,omitempty"`
	// Secret 按类型含义不同：Telegram 是 bot token（必填）；通用 Webhook 与 ntfy 是访问令牌，
	// 以 Authorization: Bearer 发送；飞书与钉钉是签名密钥。其余类型不使用。
	Secret string `json:"secret,omitempty"`
	// Chat 是 Telegram 的 chat ID。
	Chat string `json:"chat,omitempty"`
	// Events 是要通知的事件；为空表示全部。
	Events []string `json:"events,omitempty"`
	// WithIP 为真时通知内容包含出口 IP。
	WithIP bool `json:"with_ip,omitempty"`
	// WithSession 为真时后台会话的通知包含会话名称与目录（会话名称取自任务内容，可能含有项目信息）。
	WithSession bool `json:"with_session,omitempty"`
}

// Wants 报告这个渠道是否要 event 的通知。
func (n Notifier) Wants(event string) bool {
	if len(n.Events) == 0 {
		return true
	}
	for _, e := range n.Events {
		if e == event {
			return true
		}
	}
	return false
}

// Notify 是通知的设置，保存在数据目录的 notify.json（含凭据，0600）。
type Notify struct {
	Targets []Notifier `json:"targets,omitempty"`
	// UnreachableRounds 是连续几轮检测无法连接后发出通知；0 表示使用默认值。
	UnreachableRounds int `json:"unreachable_rounds,omitempty"`
	// NotifiedVersion 是已经通知过的最新版本，同一个版本只通知一次。
	NotifiedVersion string `json:"notified_version,omitempty"`
}

// Rounds 返回连续几轮无法连接后发出通知。
func (n Notify) Rounds() int {
	if n.UnreachableRounds <= 0 {
		return DefaultUnreachableRounds
	}
	return n.UnreachableRounds
}

// Target 返回名称为 id 的渠道。
func (n Notify) Target(id string) (Notifier, bool) {
	for _, t := range n.Targets {
		if t.ID == id {
			return t, true
		}
	}
	return Notifier{}, false
}

var chatRe = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z0-9_]{1,64})$`)

// Validate 检查通知渠道的各项。报错中不包含地址与密钥。
func (n Notifier) Validate() error {
	if err := ValidateID("通知渠道", n.ID); err != nil {
		return err
	}
	kind, ok := LabelOf(NotifyKinds, n.Kind)
	if !ok {
		return fmt.Errorf("通知渠道的类型 %q 无效", n.Kind)
	}
	if len(n.URL) > 2048 || len(n.Secret) > 512 {
		return errors.New("通知渠道的地址或密钥过长")
	}
	for _, r := range n.URL + n.Secret + n.Chat {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return errors.New("通知渠道的地址、密钥与 chat ID 不能包含空白或控制字符")
		}
	}
	var u *url.URL
	if n.URL != "" {
		var err error
		if u, err = url.Parse(n.URL); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("通知渠道的地址无效：须为 HTTP 或 HTTPS 地址")
		}
	}
	needURL := func() error {
		if u == nil {
			return fmt.Errorf("%s 需要填写推送地址", kind)
		}
		return nil
	}
	noSecret := func() error {
		if n.Secret != "" {
			return fmt.Errorf("%s 不使用密钥", kind)
		}
		return nil
	}
	if n.Kind != NotifyTelegram && n.Chat != "" {
		return fmt.Errorf("%s 不使用 chat ID", kind)
	}
	switch n.Kind {
	case NotifyTelegram:
		if n.Secret == "" {
			return errors.New("Telegram 需要填写 bot token")
		}
		if !chatRe.MatchString(n.Chat) {
			return errors.New("Telegram 的 chat ID 无效：须为数字 ID，或以 @ 开头的频道名")
		}
	case NotifyBark, NotifyNtfy:
		if err := needURL(); err != nil {
			return err
		}
		// 地址的最后一段是 Bark 的设备 key 或 ntfy 的主题。
		if strings.Trim(u.Path, "/") == "" {
			if n.Kind == NotifyBark {
				return errors.New("Bark 的地址须包含设备 key，例如 https://api.day.app/<设备 key>")
			}
			return errors.New("ntfy 的地址须包含主题，例如 https://ntfy.sh/<主题>")
		}
		if n.Kind == NotifyBark {
			if err := noSecret(); err != nil {
				return err
			}
		}
	case NotifyWeCom:
		if err := needURL(); err != nil {
			return err
		}
		if err := noSecret(); err != nil {
			return err
		}
	default: // 通用 Webhook、飞书、钉钉
		if err := needURL(); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for _, e := range n.Events {
		if _, ok := LabelOf(NotifyEvents, e); !ok {
			return fmt.Errorf("通知事件 %q 无效", e)
		}
		if seen[e] {
			return fmt.Errorf("通知事件 %q 重复", e)
		}
		seen[e] = true
	}
	return nil
}
