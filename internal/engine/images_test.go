package engine

import (
	"strings"
	"testing"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
	"github.com/sheyestherrr/cc-cluster/internal/update"
)

func TestOldImages(t *testing.T) {
	r := update.ImageRepo
	imgs := []dockerapi.ImageSummary{
		{ID: "g5", RepoTags: []string{r + "gateway:v0.0.5"}, Size: 100, Created: 1},
		{ID: "g7", RepoTags: []string{r + "gateway:v0.0.7"}, Size: 100},      // 当前设置
		{ID: "g8", RepoTags: []string{r + "gateway:v0.0.8"}, Size: 100},      // 比当前新
		{ID: "g4", RepoTags: []string{r + "gateway:v0.0.4"}, Size: 100},      // 容器在用（按 ID）
		{ID: "w3", RepoTags: []string{r + "worker:v0.0.3"}, Size: 200},       // 槽位单独指定
		{ID: "w2", RepoTags: []string{r + "worker:v0.0.2", "mine:x"}},        // 另有别名：只删这个名称
		{ID: "w1", RepoTags: []string{r + "worker:latest", "<none>:<none>"}}, // 不是带版本号的
		{ID: "x1", RepoTags: []string{r + "gateway:v0.0.6"}},
	}
	keep := map[string]bool{"g4": true, r + "worker:v0.0.3": true}
	got := oldImages(imgs, map[string]string{"gateway": "v0.0.7", "worker": "v0.0.7"}, keep)
	var refs []string
	for _, o := range got {
		refs = append(refs, o.Ref)
	}
	want := []string{r + "gateway:v0.0.5", r + "gateway:v0.0.6", r + "worker:v0.0.2"}
	if strings.Join(refs, " ") != strings.Join(want, " ") {
		t.Fatalf("得到 %v，应为 %v（按种类、版本排序）", refs, want)
	}
	if got[0].Size != 100 || got[0].Created.Unix() != 1 {
		t.Errorf("大小与创建时间: %+v", got[0])
	}
	// 只有一类镜像能判断新旧时，另一类不列出。
	if got := oldImages(imgs, map[string]string{"worker": "v0.0.7"}, keep); len(got) != 1 || got[0].Ref != r+"worker:v0.0.2" {
		t.Fatalf("网关镜像的设置不是发布版时不应列出网关镜像: %+v", got)
	}
}
