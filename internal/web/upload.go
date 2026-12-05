package web

import (
	"errors"
	"fmt"

	"github.com/sheyestherrr/cc-cluster/internal/engine"
)

// upload 把请求体作为一个文件写入槽位 HOME 下的 uploads 目录，返回它在槽内的路径。
// 文件名在查询参数 name 中，请求体是文件的原始内容，须带 Content-Length（浏览器上传文件时总会带上），
// 超过上限的在读取请求体之前拒绝。连接 Docker 由引擎在检查过大小之后进行。
func (s *Server) upload(c *call) (any, error) {
	n := c.r.ContentLength
	if n < 0 {
		return nil, errors.New("请求缺少 Content-Length，无法确定文件大小")
	}
	if n > engine.MaxUploadBytes {
		return nil, fmt.Errorf("文件大小超过上限 %d MB", engine.MaxUploadBytes>>20)
	}
	file, err := c.eng.Upload(c.ctx, c.id, c.r.URL.Query().Get("name"), n, c.r.Body)
	if err != nil {
		return nil, err
	}
	return map[string]string{"path": file}, nil
}
