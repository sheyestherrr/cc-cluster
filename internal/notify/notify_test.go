package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// 记下收到的请求，并按 reply 应答。
type recorder struct {
	t      *testing.T
	srv    *httptest.Server
	status int
	reply  string
	path   string
	query  url.Values
	auth   string
	body   map[string]any
}

func newRecorder(t *testing.T) *recorder {
	r := &recorder{t: t, status: http.StatusOK, reply: `{}`}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.path, r.query, r.auth = req.URL.Path, req.URL.Query(), req.Header.Get("Authorization")
		raw, _ := io.ReadAll(req.Body)
		r.body = nil
		if err := json.Unmarshal(raw, &r.body); err != nil {
			t.Errorf("请求体应为 JSON: %q", raw)
		}
		if req.Method != http.MethodPost || !strings.HasPrefix(req.Header.Get("Content-Type"), "application/json") {
			t.Errorf("应以 POST 发送 JSON: %s %s", req.Method, req.Header.Get("Content-Type"))
		}
		w.WriteHeader(r.status)
		_, _ = io.WriteString(w, r.reply)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

var msg = Message{Event: model.EventUnreachable, Title: "cc-cluster：槽位无法连接", Text: "槽位 work 当前无网络。", Time: time.Unix(1700000000, 0)}

func TestSendFormats(t *testing.T) {
	now = func() time.Time { return time.UnixMilli(1700000000123) }
	defer func() { now = time.Now }()
	both := msg.Title + "\n" + msg.Text
	str := func(v any, keys ...string) string {
		for _, k := range keys {
			m, _ := v.(map[string]any)
			v = m[k]
		}
		s, _ := v.(string)
		return s
	}

	t.Run("通用 Webhook", func(t *testing.T) {
		r := newRecorder(t)
		n := model.Notifier{ID: "w", Kind: model.NotifyWebhook, URL: r.srv.URL + "/hook/abcdef", Secret: "bearer-x"}
		if err := Send(context.Background(), n, msg); err != nil {
			t.Fatal(err)
		}
		if r.path != "/hook/abcdef" || r.auth != "Bearer bearer-x" || str(r.body, "event") != model.EventUnreachable ||
			str(r.body, "title") != msg.Title || str(r.body, "text") != msg.Text || str(r.body, "time") != "2023-11-14T22:13:20Z" {
			t.Errorf("请求不对: %s %q %v", r.path, r.auth, r.body)
		}
	})

	t.Run("Telegram", func(t *testing.T) {
		r := newRecorder(t)
		r.reply = `{"ok":true,"result":{}}`
		n := model.Notifier{ID: "t", Kind: model.NotifyTelegram, URL: r.srv.URL + "/", Secret: "tg-token-x", Chat: "-1001234"}
		if err := Send(context.Background(), n, msg); err != nil {
			t.Fatal(err)
		}
		if r.path != "/bottg-token-x/sendMessage" || str(r.body, "chat_id") != "-1001234" || str(r.body, "text") != both {
			t.Errorf("请求不对: %s %v", r.path, r.body)
		}
		// 应答里 ok 不为真即失败；原因取 description，其中不应出现 token。
		r.status, r.reply = http.StatusUnauthorized, `{"ok":false,"error_code":401,"description":"Unauthorized: tg-token-x"}`
		err := Send(context.Background(), n, msg)
		if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "Unauthorized") || strings.Contains(err.Error(), "tg-token-x") {
			t.Errorf("失败的原因不对: %v", err)
		}
	})

	t.Run("Bark", func(t *testing.T) {
		r := newRecorder(t)
		r.reply = `{"code":200,"message":"success"}`
		n := model.Notifier{ID: "b", Kind: model.NotifyBark, URL: r.srv.URL + "/devkey123"}
		if err := Send(context.Background(), n, msg); err != nil {
			t.Fatal(err)
		}
		if r.path != "/devkey123" || str(r.body, "title") != msg.Title || str(r.body, "body") != msg.Text {
			t.Errorf("请求不对: %s %v", r.path, r.body)
		}
	})

	t.Run("ntfy", func(t *testing.T) {
		r := newRecorder(t)
		n := model.Notifier{ID: "n", Kind: model.NotifyNtfy, URL: r.srv.URL + "/sub/alerts-x1/", Secret: "ntfy-tok"}
		if err := Send(context.Background(), n, msg); err != nil {
			t.Fatal(err)
		}
		if r.path != "/sub/" || r.auth != "Bearer ntfy-tok" || str(r.body, "topic") != "alerts-x1" || str(r.body, "message") != msg.Text || str(r.body, "title") != msg.Title {
			t.Errorf("请求不对: %s %q %v", r.path, r.auth, r.body)
		}
		r.status, r.reply = http.StatusForbidden, `{"code":40301,"http":403,"error":"forbidden"}`
		if err := Send(context.Background(), n, msg); err == nil || !strings.Contains(err.Error(), "403：forbidden") {
			t.Errorf("失败的原因不对: %v", err)
		}
	})

	t.Run("企业微信", func(t *testing.T) {
		r := newRecorder(t)
		r.reply = `{"errcode":0,"errmsg":"ok"}`
		n := model.Notifier{ID: "q", Kind: model.NotifyWeCom, URL: r.srv.URL + "/cgi-bin/webhook/send?key=wecomkey1"}
		if err := Send(context.Background(), n, msg); err != nil {
			t.Fatal(err)
		}
		if r.query.Get("key") != "wecomkey1" || str(r.body, "msgtype") != "text" || str(r.body, "text", "content") != both {
			t.Errorf("请求不对: %v %v", r.query, r.body)
		}
		// 状态码是 200 而错误码不为 0：仍是失败，且原因中不出现 key。
		r.reply = `{"errcode":93000,"errmsg":"invalid webhook url, key=wecomkey1"}`
		err := Send(context.Background(), n, msg)
		if err == nil || !strings.Contains(err.Error(), "93000") || strings.Contains(err.Error(), "wecomkey1") {
			t.Errorf("失败的原因不对: %v", err)
		}
	})

	t.Run("飞书", func(t *testing.T) {
		r := newRecorder(t)
		r.reply = `{"code":0,"msg":"success"}`
		n := model.Notifier{ID: "f", Kind: model.NotifyFeishu, URL: r.srv.URL + "/open-apis/bot/v2/hook/feishutok"}
		if err := Send(context.Background(), n, msg); err != nil {
			t.Fatal(err)
		}
		if str(r.body, "msg_type") != "text" || str(r.body, "content", "text") != both || r.body["sign"] != nil {
			t.Errorf("请求不对: %v", r.body)
		}
		n.Secret = "feishu-sec"
		if err := Send(context.Background(), n, msg); err != nil {
			t.Fatal(err)
		}
		// 以 "1700000000\nfeishu-sec" 为密钥、对空内容计算的 HMAC-SHA256。
		if str(r.body, "timestamp") != "1700000000" || str(r.body, "sign") != sign([]byte("1700000000\nfeishu-sec"), nil) || len(str(r.body, "sign")) != 44 {
			t.Errorf("签名不对: %v", r.body)
		}
		r.reply = `{"code":19021,"msg":"sign match fail or timestamp is not within one hour from current time"}`
		if err := Send(context.Background(), n, msg); err == nil || !strings.Contains(err.Error(), "19021") {
			t.Errorf("失败的原因不对: %v", err)
		}
	})

	t.Run("钉钉", func(t *testing.T) {
		r := newRecorder(t)
		r.reply = `{"errcode":0,"errmsg":"ok"}`
		n := model.Notifier{ID: "d", Kind: model.NotifyDingTalk, URL: r.srv.URL + "/robot/send?access_token=dingtok1", Secret: "ding-sec"}
		if err := Send(context.Background(), n, msg); err != nil {
			t.Fatal(err)
		}
		want := sign([]byte("ding-sec"), []byte("1700000000123\nding-sec"))
		if r.query.Get("access_token") != "dingtok1" || r.query.Get("timestamp") != "1700000000123" || r.query.Get("sign") != want ||
			str(r.body, "msgtype") != "text" || str(r.body, "text", "content") != both {
			t.Errorf("请求不对: %v %v", r.query, r.body)
		}
		r.reply = `{"errcode":310000,"errmsg":"keywords not in content"}`
		if err := Send(context.Background(), n, msg); err == nil || !strings.Contains(err.Error(), "310000") {
			t.Errorf("失败的原因不对: %v", err)
		}
	})
}

// 已知结果的签名：与飞书、钉钉文档中的算法各自独立计算过的值比较。
func TestSign(t *testing.T) {
	// HMAC-SHA256(key="key", msg="The quick brown fox jumps over the lazy dog")，RFC 中常用的示例。
	if got := sign([]byte("key"), []byte("The quick brown fox jumps over the lazy dog")); got != "97yD9DBThCSxMpjmqm+xQ+9NWaFJRhdZl0edvC0aPNg=" {
		t.Errorf("HMAC-SHA256 不对: %s", got)
	}
}

func TestSendErrorsDoNotLeakCredentials(t *testing.T) {
	// 连不上：错误里只有原因，没有完整的地址。
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.URL
	srv.Close()
	n := model.Notifier{ID: "w", Kind: model.NotifyWebhook, URL: addr + "/hook/secret-path-1?token=secret-q-1", Secret: "secret-bearer"}
	err := Send(context.Background(), n, msg)
	if err == nil {
		t.Fatal("连不上时应报错")
	}
	for _, s := range []string{"secret-path-1", "secret-q-1", "secret-bearer", "/hook/"} {
		if strings.Contains(err.Error(), s) {
			t.Errorf("错误中不应出现 %q: %v", s, err)
		}
	}
	if !strings.Contains(err.Error(), "无法连接推送服务") {
		t.Errorf("应说明无法连接: %v", err)
	}

	// 重定向不跟随，按失败处理。
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { t.Error("不应跟随重定向") }))
	defer target.Close()
	redir := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusFound))
	defer redir.Close()
	n = model.Notifier{ID: "w", Kind: model.NotifyWebhook, URL: redir.URL + "/hook"}
	if err := Send(context.Background(), n, msg); err == nil || !strings.Contains(err.Error(), "302") {
		t.Errorf("重定向应按失败处理: %v", err)
	}

	// 超时。服务端先读完请求体，才能察觉客户端断开。
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer slow.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	n = model.Notifier{ID: "w", Kind: model.NotifyWebhook, URL: slow.URL + "/hook/secret-path-1"}
	if err := Send(ctx, n, msg); err == nil || strings.Contains(err.Error(), "secret-path-1") {
		t.Errorf("超时的错误不对: %v", err)
	}

	// 配置不完整的渠道不发送。
	if err := Send(context.Background(), model.Notifier{ID: "t", Kind: model.NotifyTelegram, Chat: "1"}, msg); err == nil {
		t.Error("缺少 bot token 时应报错")
	}
}
