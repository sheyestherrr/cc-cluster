package web

import (
	"path/filepath"

	"github.com/sheyestherrr/cc-cluster/internal/service"
)

// serviceView 是“系统”页显示的开机自动运行的状态，以及需要使用者在宿主上执行的命令。
// 网页不代为安装：安装要改用户的 systemd 配置，开启 linger 需要 root。
type serviceView struct {
	service.Status
	EnabledText string `json:"enabled_text,omitempty"`
	ActiveText  string `json:"active_text,omitempty"`
	// Install 是安装命令；不支持或已安装时为空。
	Install string `json:"install,omitempty"`
	// LingerCommand 是开启 linger 的命令；已开启或查不到时为空。
	LingerCommand string `json:"linger_command,omitempty"`
}

func (s *Server) serviceInfo(c *call) (any, error) {
	dataDir, err := filepath.Abs(s.opt.DataDir)
	if err != nil {
		return nil, err
	}
	st := service.Find(c.ctx, dataDir)
	v := serviceView{Status: st, EnabledText: service.StateText(st.Enabled), ActiveText: service.StateText(st.Active)}
	if st.Supported && st.Name == "" {
		rest := "service install"
		// 默认名称的服务已为其他数据目录安装：再用默认名称会覆盖它。
		if st.DefaultTaken {
			rest += " --name " + c.eng.Cluster().Name
		}
		v.Install = SelfCommand(dataDir, rest)
	}
	if st.Linger == "no" && st.User != "" {
		v.LingerCommand = "sudo loginctl enable-linger " + shellQuote(st.User)
	}
	return v, nil
}
