// Package notify 把一条通知发到使用者配置的渠道：通用 Webhook、Telegram、Bark、ntfy，
// 以及企业微信、飞书、钉钉的群机器人。请求由本机直接发出，不经过任何槽位的出口。
//
// 渠道的地址与密钥是凭据：这里返回的错误都不包含它们。
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// Timeout 是发送一条通知的时限。
const Timeout = 15 * time.Second

// TelegramAPI 是 Telegram 接口的默认地址。
const TelegramAPI = "https://api.telegram.org"

// Message 是一条通知。
type Message struct {
	// Event 是事件的标识（model.Event*），测试消息为 "test"。
	Event string
	Title string
	Text  string
	Time  time.Time
}

// client 不跟随重定向：推送接口不应重定向，跟随会把请求体与凭据带到别的地址。
var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// now 可在测试中替换，签名用到时间。
var now = time.Now

// Send 把 m 发到渠道 n。返回的错误不包含渠道的地址与密钥。
func Send(ctx context.Context, n model.Notifier, m Message) error {
	if err := n.Validate(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, check, err := build(ctx, n, m)
	if err != nil {
		return redact(n, err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "cc-cluster")
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errors.New("请求超时")
		}
		// url.Error 的文字里带完整的请求地址，只取其中的原因。
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return redact(n, fmt.Errorf("无法连接推送服务：%w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return redact(n, check(resp.StatusCode, body))
}

// checker 按状态码与应答判断是否发送成功。
type checker func(status int, body []byte) error

func build(ctx context.Context, n model.Notifier, m Message) (*http.Request, checker, error) {
	text := m.Title + "\n" + m.Text
	post := func(target string, payload any) (*http.Request, error) {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		return http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(b))
	}
	bearer := func(req *http.Request) {
		if n.Secret != "" {
			req.Header.Set("Authorization", "Bearer "+n.Secret)
		}
	}
	switch n.Kind {
	case model.NotifyWebhook:
		req, err := post(n.URL, map[string]any{
			"event": m.Event, "title": m.Title, "text": m.Text, "time": m.Time.UTC().Format(time.RFC3339), "source": "cc-cluster",
		})
		if err == nil {
			bearer(req)
		}
		return req, status(""), err

	case model.NotifyTelegram:
		base := n.URL
		if base == "" {
			base = TelegramAPI
		}
		req, err := post(strings.TrimRight(base, "/")+"/bot"+n.Secret+"/sendMessage", map[string]any{"chat_id": n.Chat, "text": text})
		return req, func(code int, body []byte) error {
			var r struct {
				OK          bool   `json:"ok"`
				Description string `json:"description"`
			}
			if json.Unmarshal(body, &r) == nil && r.OK && code/100 == 2 {
				return nil
			}
			return failed(code, r.Description)
		}, err

	case model.NotifyBark:
		// 地址是 https://<服务器>/<设备 key>：标题与正文放在 JSON 里。
		req, err := post(n.URL, map[string]any{"title": m.Title, "body": m.Text, "group": "cc-cluster"})
		return req, status("message"), err

	case model.NotifyNtfy:
		// 以 JSON 发布时请求发到服务器的根地址，主题写在 JSON 里。
		u, err := url.Parse(n.URL)
		if err != nil {
			return nil, nil, errors.New("地址无效")
		}
		clean := strings.TrimRight(u.Path, "/")
		topic := path.Base(clean)
		u.Path, u.RawPath = strings.TrimSuffix(clean, topic), ""
		req, err := post(u.String(), map[string]any{"topic": topic, "title": m.Title, "message": m.Text})
		if err == nil {
			bearer(req)
		}
		return req, status("error"), err

	case model.NotifyWeCom:
		req, err := post(n.URL, map[string]any{"msgtype": "text", "text": map[string]string{"content": text}})
		return req, errcode("errcode", "errmsg"), err

	case model.NotifyFeishu:
		payload := map[string]any{"msg_type": "text", "content": map[string]string{"text": text}}
		if n.Secret != "" {
			// 签名：以 "<秒级时间戳>\n<密钥>" 为密钥，对空内容计算 HMAC-SHA256。
			ts := strconv.FormatInt(now().Unix(), 10)
			payload["timestamp"], payload["sign"] = ts, sign([]byte(ts+"\n"+n.Secret), nil)
		}
		req, err := post(n.URL, payload)
		return req, errcode("code", "msg"), err

	case model.NotifyDingTalk:
		target := n.URL
		if n.Secret != "" {
			// 加签：以密钥对 "<毫秒级时间戳>\n<密钥>" 计算 HMAC-SHA256，与时间戳一起附在地址上。
			u, err := url.Parse(n.URL)
			if err != nil {
				return nil, nil, errors.New("地址无效")
			}
			ts := strconv.FormatInt(now().UnixMilli(), 10)
			q := u.Query()
			q.Set("timestamp", ts)
			q.Set("sign", sign([]byte(n.Secret), []byte(ts+"\n"+n.Secret)))
			u.RawQuery = q.Encode()
			target = u.String()
		}
		req, err := post(target, map[string]any{"msgtype": "text", "text": map[string]string{"content": text}})
		return req, errcode("errcode", "errmsg"), err
	}
	return nil, nil, fmt.Errorf("通知渠道的类型 %q 无效", n.Kind)
}

func sign(key, msg []byte) string {
	h := hmac.New(sha256.New, key)
	h.Write(msg)
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// status 只按状态码判断；失败时取应答 JSON 中 field 字段的文字作为原因。
func status(field string) checker {
	return func(code int, body []byte) error {
		if code/100 == 2 {
			return nil
		}
		var r map[string]any
		reason := ""
		if field != "" && json.Unmarshal(body, &r) == nil {
			reason, _ = r[field].(string)
		}
		return failed(code, reason)
	}
}

// errcode 用于企业微信、飞书、钉钉：状态码为 2xx 且应答中的错误码为 0 才算成功。
func errcode(codeField, msgField string) checker {
	return func(code int, body []byte) error {
		var r map[string]any
		if err := json.Unmarshal(body, &r); err != nil {
			if code/100 == 2 {
				return errors.New("推送服务的响应无法解析")
			}
			return failed(code, "")
		}
		n, ok := r[codeField].(float64)
		if code/100 == 2 && ok && n == 0 {
			return nil
		}
		reason, _ := r[msgField].(string)
		if ok {
			reason = fmt.Sprintf("错误码 %d %s", int64(n), reason)
		}
		return failed(code, reason)
	}
}

func failed(code int, reason string) error {
	reason = strings.TrimSpace(reason)
	if r := []rune(reason); len(r) > 200 {
		reason = string(r[:200]) + "…"
	}
	if reason == "" {
		return fmt.Errorf("推送服务返回 HTTP %d", code)
	}
	return fmt.Errorf("推送服务返回 HTTP %d：%s", code, reason)
}

// redact 去掉错误文字中可能出现的地址与密钥（推送服务的应答有时会原样带回请求的内容）。
func redact(n model.Notifier, err error) error {
	if err == nil {
		return nil
	}
	s := err.Error()
	secrets := []string{n.URL, n.Secret}
	if u, perr := url.Parse(n.URL); perr == nil && n.URL != "" {
		secrets = append(secrets, u.RequestURI(), u.RawQuery, strings.Trim(u.Path, "/"))
		if pw, ok := u.User.Password(); ok {
			secrets = append(secrets, pw)
		}
		for _, v := range u.Query() {
			secrets = append(secrets, v...)
		}
	}
	for _, x := range secrets {
		if len(x) >= 6 {
			s = strings.ReplaceAll(s, x, "<已隐藏>")
		}
	}
	return errors.New(s)
}
