package engine

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/dockerapi"
	"github.com/sheyestherrr/cc-cluster/internal/update"
)

// OldImage 是一个可删除的旧版本镜像。
type OldImage struct {
	Ref string
	// Size 含与其他镜像共享的层，删除后实际释放的空间可能更少。
	Size    int64
	Created time.Time
}

// OldImages 列出可删除的旧版本镜像：本项目发布的网关与 worker 镜像中，版本比当前设置旧的。
// 各槽位单独指定的镜像，以及本机任何容器（含已停止的，也含其他数据目录的）在用的镜像不在其中。
// 当前设置不是本项目发布的版本时无法判断新旧，这一类镜像不列出，notes 说明原因。
func (e *Engine) OldImages(ctx context.Context) (out []OldImage, notes []string, err error) {
	if err := e.requireDocker(ctx, "查找旧版本镜像"); err != nil {
		return nil, nil, err
	}
	current := map[string]string{}
	for _, c := range []struct{ kind, name, ref string }{
		{"gateway", "网关", e.cl.GatewayImage},
		{"worker", "worker", e.cl.WorkerImage},
	} {
		if kind, v, ok := update.ParseImage(c.ref); ok && kind == c.kind {
			current[kind] = v
		} else {
			notes = append(notes, fmt.Sprintf("当前的%s镜像 %s 不是本项目发布的版本，无法判断新旧，未查找旧版本的%s镜像", c.name, c.ref, c.name))
		}
	}
	if len(current) == 0 {
		return nil, notes, nil
	}
	keep := map[string]bool{}
	slots, err := e.st.Slots()
	if err != nil {
		return nil, nil, err
	}
	for _, sl := range slots {
		if sl.Image != "" {
			keep[sl.Image] = true
		}
	}
	containers, err := e.dk.ContainerList(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	for _, c := range containers {
		keep[c.Image], keep[c.ImageID] = true, true
	}
	imgs, err := e.dk.ImageList(ctx, update.ImageRepo+"*")
	if err != nil {
		return nil, nil, err
	}
	return oldImages(imgs, current, keep), notes, nil
}

// oldImages 从 imgs 中挑出本项目发布的、版本比 current（种类 → 版本）旧的镜像名。
// keep 中的镜像名或镜像 ID 不挑：槽位单独指定的、容器在用的。结果按种类、版本排序。
func oldImages(imgs []dockerapi.ImageSummary, current map[string]string, keep map[string]bool) []OldImage {
	type item struct {
		OldImage
		kind, version string
	}
	var found []item
	for _, img := range imgs {
		if keep[img.ID] {
			continue
		}
		for _, ref := range img.RepoTags {
			kind, v, ok := update.ParseImage(ref)
			if !ok || keep[ref] {
				continue
			}
			if cur, has := current[kind]; !has || !update.Newer(cur, v) {
				continue
			}
			found = append(found, item{OldImage{Ref: ref, Size: img.Size, Created: time.Unix(img.Created, 0)}, kind, v})
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].kind != found[j].kind {
			return found[i].kind < found[j].kind
		}
		return update.Compare(found[i].version, found[j].version) < 0
	})
	out := make([]OldImage, len(found))
	for i, f := range found {
		out[i] = f.OldImage
	}
	return out
}

// PruneImages 删除 refs 中的旧版本镜像。删除之前重新查找一次：期间已有容器使用、或已不存在的跳过并报告。
func (e *Engine) PruneImages(ctx context.Context, refs []string) (removed []string, err error) {
	defer func() { e.record("images.prune", "", err, strings.Join(removed, "，")) }()
	if len(refs) == 0 {
		return nil, errors.New("未指定要删除的镜像")
	}
	old, _, err := e.OldImages(ctx)
	if err != nil {
		return nil, err
	}
	ok := map[string]bool{}
	for _, o := range old {
		ok[o.Ref] = true
	}
	var failed []string
	for _, ref := range refs {
		if !ok[ref] {
			failed = append(failed, ref+" 已不是可删除的旧版本镜像（已被使用或已删除）")
			continue
		}
		if err := e.dk.ImageRemove(ctx, ref); err != nil {
			failed = append(failed, ref+"："+err.Error())
			continue
		}
		removed = append(removed, ref)
	}
	if len(failed) > 0 {
		return removed, fmt.Errorf("%d 个镜像未删除：%s", len(failed), strings.Join(failed, "；"))
	}
	return removed, nil
}
