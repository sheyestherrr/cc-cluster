package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
)

func TestSlotMountsAPI(t *testing.T) {
	srv, h := newTestServer(t)
	st, err := store.Open(srv.opt.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(st, nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	landing := model.Node{ID: "land", Role: model.RoleLanding, Proxy: map[string]any{"type": "socks5", "server": "203.0.113.9", "port": 1080}}
	if err := eng.AddNode(ctx, landing); err != nil {
		t.Fatal(err)
	}
	if err := eng.AddGateway(model.Gateway{ID: "solo"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.AddSlot(ctx, model.Slot{ID: "s", Gateway: "solo", Landing: "land", UID: 1000, GID: 1000}, engine.SlotOptions{}); err != nil {
		t.Fatal(err)
	}
	call := func(method, path string, body any) (int, string) {
		raw, _ := json.Marshal(body)
		code, _, out := do(t, h, method, path, "127.0.0.1:7878", srv.Token(), string(raw))
		return code, out
	}
	// 解析掉符号链接：临时目录在有的系统上本身就是链接。
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if code, raw := call("POST", "/api/slots/s/mounts", map[string]string{"dir": dir}); code != http.StatusOK {
		t.Fatalf("添加挂载失败: %d %s", code, raw)
	}
	if sl, _ := st.Slot("s"); len(sl.Mounts) != 1 || sl.Mounts[0].Source != dir || sl.Mounts[0].Target != dir {
		t.Fatalf("挂载应写入槽位: %+v", sl.Mounts)
	}
	for what, bad := range map[string]string{"相对路径": "projects", "不存在的目录": filepath.Join(dir, "none"), "数据目录": srv.opt.DataDir, "空": ""} {
		if code, raw := call("POST", "/api/slots/s/mounts", map[string]string{"dir": bad}); code != http.StatusBadRequest {
			t.Errorf("%s 应被拒绝: %d %s", what, code, raw)
		}
	}
	if code, raw := call("POST", "/api/slots/none/mounts", map[string]string{"dir": dir}); code != http.StatusBadRequest {
		t.Errorf("不存在的槽位应报错: %d %s", code, raw)
	}

	if code, raw := call("DELETE", "/api/slots/s/mounts?target="+url.QueryEscape("/not/mounted"), nil); code != http.StatusBadRequest {
		t.Errorf("没有这项挂载时应报错: %d %s", code, raw)
	}
	if code, raw := call("DELETE", "/api/slots/s/mounts?target="+url.QueryEscape(dir), nil); code != http.StatusOK {
		t.Fatalf("移除挂载失败: %d %s", code, raw)
	}
	if sl, _ := st.Slot("s"); len(sl.Mounts) != 0 {
		t.Fatalf("挂载应已移除: %+v", sl.Mounts)
	}
	if code, _, _ := do(t, h, "POST", "/api/slots/s/mounts", "127.0.0.1:7878", "", `{"dir":"/x"}`); code != http.StatusUnauthorized {
		t.Errorf("没有令牌不能修改挂载: %d", code)
	}
	if code, raw := call("POST", "/api/slots/s/config", map[string]any{}); code == http.StatusOK || strings.Contains(raw, "warnings") {
		t.Errorf("没有给出修改项时不应成功: %d %s", code, raw)
	}
}
