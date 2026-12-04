package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// pushServer 是假的推送服务：记下收到的请求体，按 status 应答。
type pushServer struct {
	*httptest.Server
	mu     sync.Mutex
	status int
	bodies []string
}

func newPushServer(t *testing.T) *pushServer {
	p := &pushServer{status: http.StatusOK}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.bodies = append(p.bodies, string(b))
		status := p.status
		p.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *pushServer) got() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.bodies...)
}

func TestNotifyAPI(t *testing.T) {
	srv, h := newTestServer(t)
	push := newPushServer(t)
	call := func(method, path string, body any) (int, string) {
		raw := ""
		if body != nil {
			b, _ := json.Marshal(body)
			raw = string(b)
		}
		code, _, out := do(t, h, method, path, "127.0.0.1:7878", srv.Token(), raw)
		return code, out
	}
	list := func() notifyView {
		t.Helper()
		code, raw := call("GET", "/api/notify", nil)
		var out struct {
			Data notifyView `json:"data"`
		}
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &out) != nil {
			t.Fatalf("GET /api/notify: %d %s", code, raw)
		}
		for _, s := range []string{"PATH-CREDENTIAL", "BEARER-CREDENTIAL", "/hook/"} {
			if strings.Contains(raw, s) {
				t.Fatalf("列表中不应出现 %q: %s", s, raw)
			}
		}
		return out.Data
	}

	if v := list(); len(v.Targets) != 0 || v.Rounds != 3 || len(v.Kinds) != 7 || len(v.Events) != 8 {
		t.Fatalf("初始的设置不对: %+v", v)
	}
	if code, _, _ := do(t, h, "POST", "/api/notify", "127.0.0.1:7878", "", `{"id":"hook"}`); code != http.StatusUnauthorized {
		t.Fatalf("没有令牌不能添加渠道: %d", code)
	}
	hook := map[string]any{"id": "hook", "kind": "webhook", "url": push.URL + "/hook/PATH-CREDENTIAL", "secret": "BEARER-CREDENTIAL", "events": []string{"exit-changed"}}
	if code, raw := call("POST", "/api/notify", hook); code != http.StatusOK {
		t.Fatalf("添加失败: %d %s", code, raw)
	}
	if code, raw := call("POST", "/api/notify", hook); code != http.StatusBadRequest || !strings.Contains(raw, "已存在") {
		t.Fatalf("同名的渠道应被拒绝: %d %s", code, raw)
	}
	if code, raw := call("POST", "/api/notify", map[string]any{"id": "tg", "kind": "telegram", "chat": "1"}); code != http.StatusBadRequest || !strings.Contains(raw, "bot token") {
		t.Fatalf("配置不完整应被拒绝: %d %s", code, raw)
	}
	v := list()
	if len(v.Targets) != 1 || v.Targets[0].ID != "hook" || v.Targets[0].Host != strings.TrimPrefix(push.URL, "http://") || !v.Targets[0].HasSecret || len(v.Targets[0].Events) != 1 {
		t.Fatalf("列表应只给出主机与是否保存了密钥: %+v", v.Targets)
	}

	// 修改：不重新填写地址与密钥，只改事件、是否包含出口 IP 与会话名称。
	if code, raw := call("POST", "/api/notify/hook", map[string]any{"kind": "webhook", "events": []string{}, "with_ip": true, "with_session": true}); code != http.StatusOK {
		t.Fatalf("修改失败: %d %s", code, raw)
	}
	if v = list(); !v.Targets[0].WithIP || !v.Targets[0].WithSession || len(v.Targets[0].Events) != 0 || !v.Targets[0].HasSecret {
		t.Fatalf("修改后的渠道不对: %+v", v.Targets[0])
	}
	if code, raw := call("POST", "/api/notify/none", map[string]any{"kind": "webhook", "url": push.URL}); code != http.StatusBadRequest {
		t.Fatalf("修改不存在的渠道应报错: %d %s", code, raw)
	}

	// 发送测试：地址仍是原来的。
	if code, raw := call("POST", "/api/notify/hook/test", nil); code != http.StatusOK {
		t.Fatalf("发送测试失败: %d %s", code, raw)
	}
	if got := push.got(); len(got) != 1 || !strings.Contains(got[0], `"event":"test"`) || !strings.Contains(got[0], "通知渠道 hook 配置正确") {
		t.Fatalf("推送服务收到的内容不对: %v", got)
	}
	push.mu.Lock()
	push.status = http.StatusForbidden
	push.mu.Unlock()
	if code, raw := call("POST", "/api/notify/hook/test", nil); code != http.StatusBadRequest || !strings.Contains(raw, "403") || strings.Contains(raw, "PATH-CREDENTIAL") {
		t.Fatalf("发送失败时应给出状态码，且不带地址: %d %s", code, raw)
	}

	if code, raw := call("POST", "/api/settings/notify-rounds", map[string]int{"rounds": 5}); code != http.StatusOK {
		t.Fatalf("设置轮数失败: %d %s", code, raw)
	}
	for _, bad := range []int{0, -2, 1000} {
		if code, _ := call("POST", "/api/settings/notify-rounds", map[string]int{"rounds": bad}); code != http.StatusBadRequest {
			t.Errorf("轮数 %d 应被拒绝", bad)
		}
	}
	if v = list(); v.Rounds != 5 {
		t.Fatalf("轮数应为 5: %d", v.Rounds)
	}
	if code, raw := call("DELETE", "/api/notify/hook", nil); code != http.StatusOK {
		t.Fatalf("删除失败: %d %s", code, raw)
	}
	if v = list(); len(v.Targets) != 0 {
		t.Fatalf("删除后应没有渠道: %+v", v.Targets)
	}
}

// 没有浏览器开着页面时：有渠道要“有新版本”的通知才去查，查到后同一个版本只通知一次。
func TestNotifyUpdateWithoutBrowser(t *testing.T) {
	srv, h, hub, _ := newUpdateServer(t, "v0.0.2", Options{})
	hub.Add("v0.0.4", 28, "第四版")
	hub.Add("v0.0.2", 25, "第二版")
	push := newPushServer(t)
	ctx := context.Background()

	srv.notifyUpdateOnce(ctx)
	if !srv.upd.checked.IsZero() || len(push.got()) != 0 {
		t.Fatal("没有渠道要这个通知时不应去查版本")
	}
	add := func(id string, events ...string) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"id": id, "kind": "webhook", "url": push.URL + "/hook", "events": events})
		if code, _, raw := do(t, h, "POST", "/api/notify", "127.0.0.1:7878", srv.Token(), string(b)); code != http.StatusOK {
			t.Fatalf("添加渠道失败: %d %s", code, raw)
		}
	}
	add("other", "exit-changed")
	srv.notifyUpdateOnce(ctx)
	if !srv.upd.checked.IsZero() {
		t.Fatal("只有不要这个通知的渠道时不应去查版本")
	}
	add("news", "update")
	for i := 0; i < 3; i++ {
		srv.notifyUpdateOnce(ctx)
	}
	got := push.got()
	if len(got) != 1 || !strings.Contains(got[0], "新版本 v0.0.4 已发布，当前版本 v0.0.2") || !strings.Contains(got[0], `"event":"update"`) {
		t.Fatalf("同一个版本应只通知一次: %v", got)
	}
	// 页面随后来问时用的是同一次检查的结果。
	if v := getUpdate(t, srv, h, ""); !v.Newer || v.Latest.Version != "v0.0.4" {
		t.Fatalf("页面应看到同样的结果: %+v", v)
	}
}
