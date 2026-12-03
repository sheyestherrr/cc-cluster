package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// checkMarks 是槽内自检各状态在命令行上的写法。
var checkMarks = map[string]string{
	model.CheckPass:       "通过",
	model.CheckFail:       "未通过",
	model.CheckUnverified: "未验证",
}

// slotCheckCmd 在槽内逐项检查隔离与出口。
func (a *app) slotCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check <槽位>",
		Short: "槽内自检：在 worker 的位置逐项检查隔离与出口",
		Long: "在 worker 的位置逐项检查：网卡与路由、路由只进核心、私网与宿主、UDP、DNS、IPv6、出口、时区与语言。\n" +
			"结果分为通过、未通过、未验证。槽位须已就绪；只检查，不改变槽位的状态。有未通过的项时退出码为 1。",
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeArgs(objSlot),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, id := cmd.Context(), args[0]
			eng, _, err := a.open(ctx, true)
			if err != nil {
				return err
			}
			res, err := eng.SlotCheck(ctx, id)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.out, "槽位 %s 的槽内自检（用时 %.1f 秒）：\n", id, res.Duration)
			for _, it := range res.Items {
				fmt.Fprintf(a.out, "[%s] %s：%s\n", checkMarks[it.Status], it.Name, it.Detail)
			}
			if n := res.Count(model.CheckFail); n > 0 {
				return fmt.Errorf("槽位 %s 有 %d 项自检未通过", id, n)
			}
			return nil
		},
	}
}
