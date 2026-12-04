package cli

import (
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/store"
)

// Tab 补全的候选来自数据目录：只读取文件，不连接 Docker，不修改任何内容；
// 数据目录不存在或未初始化时不给候选。补全由 shell 调用隐藏的 __complete 命令取得。

// object 是补全时列出的一类对象。
type object int

const (
	objSlot object = iota
	objNode
	objLanding
	objTransit
	objGateway
	objSub
	objNotify
)

// defaultDataDir 是未指定 --data-dir 时使用的数据目录：环境变量 CC_CLUSTER_DATA，未设置时为 ~/.cc-cluster。
func defaultDataDir() string {
	if d := os.Getenv(EnvDataDir); d != "" {
		return d
	}
	return store.DefaultDir()
}

// completeStore 打开补全所用的数据目录。补全时不执行 PersistentPreRunE，数据目录在这里按同样的规则确定。
func (a *app) completeStore(cmd *cobra.Command) *store.Store {
	dir := a.dataDir
	if f := cmd.Flags().Lookup("data-dir"); f != nil && f.Changed {
		dir = f.Value.String()
	}
	if dir == "" {
		dir = defaultDataDir()
	}
	st, err := store.Open(dir)
	if err != nil {
		return nil
	}
	return st
}

// objectNames 列出某类对象的名称，说明为备注（节点另注明角色，通知渠道为类型）。
func (a *app) objectNames(cmd *cobra.Command, kind object) []cobra.Completion {
	st := a.completeStore(cmd)
	if st == nil {
		return nil
	}
	var out []cobra.Completion
	add := func(id string, desc ...string) {
		var parts []string
		for _, d := range desc {
			if d = strings.Join(strings.Fields(d), " "); d != "" {
				parts = append(parts, d)
			}
		}
		if len(parts) == 0 {
			out = append(out, id)
			return
		}
		out = append(out, cobra.CompletionWithDesc(id, strings.Join(parts, "：")))
	}
	switch kind {
	case objSlot:
		slots, _ := st.Slots()
		for _, s := range slots {
			add(s.ID, s.Note)
		}
	case objNode, objLanding, objTransit:
		nodes, _ := st.Nodes()
		for _, n := range nodes {
			if (kind == objLanding && n.Role != model.RoleLanding) || (kind == objTransit && n.Role != model.RoleTransit) {
				continue
			}
			add(n.ID, roleText[n.Role], n.Note)
		}
	case objGateway:
		gws, _ := st.Gateways()
		for _, g := range gws {
			add(g.ID, g.Note)
		}
	case objSub:
		subs, _ := st.Subs()
		for _, s := range subs {
			add(s.ID, s.Note)
		}
	case objNotify:
		n, _ := st.Notify()
		for _, t := range n.Targets {
			label, _ := model.LabelOf(model.NotifyKinds, t.Kind)
			add(t.ID, label)
		}
	}
	return out
}

var roleText = map[string]string{model.RoleLanding: "落地", model.RoleTransit: "中转"}

// completeArgs 补全位置参数：第 i 个位置参数为 kinds[i] 类的对象；多出的位置参数不补全。
func (a *app) completeArgs(kinds ...object) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) >= len(kinds) {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return a.objectNames(cmd, kinds[len(args)]), cobra.ShellCompDirectiveNoFileComp
	}
}

// completeFiles 补全第一个位置参数为文件，其后不补全。
func completeFiles(_ *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return nil, cobra.ShellCompDirectiveDefault
}

// words 补全固定的几个取值；每项写成 "取值\t说明"。
func words(items ...string) cobra.CompletionFunc {
	return func(_ *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return items, cobra.ShellCompDirectiveNoFileComp
	}
}

// completeEnter 补全 enter 与 claude 的 [槽位] [目录]：输入像路径（含 /，或以 . 或 ~ 开头）时补全目录，
// 否则补全槽位；-- 之后是槽内执行的命令，不补全。
// 补全时 cobra 为了计数会在参数末尾另加 -- 解析一次，ArgsLenAtDash 因而不可靠，这里直接看原始的命令行。
func (a *app) completeEnter(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	if n := len(a.args); n > 0 && slices.Contains(a.args[:n-1], "--") {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	isPath := func(s string) bool {
		return strings.Contains(s, "/") || strings.HasPrefix(s, ".") || strings.HasPrefix(s, "~")
	}
	switch {
	case len(args) == 0 && !isPath(toComplete):
		return a.objectNames(cmd, objSlot), cobra.ShellCompDirectiveNoFileComp
	case len(args) == 0, len(args) == 1 && !isPath(args[0]):
		return nil, cobra.ShellCompDirectiveFilterDirs
	}
	return nil, cobra.ShellCompDirectiveNoFileComp
}

// completeMountTargets 补全 slot unmount：先是槽位，再是该槽位已挂载的 worker 内路径（说明为宿主目录）。
func (a *app) completeMountTargets(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	if len(args) != 1 {
		return a.completeArgs(objSlot)(cmd, args, toComplete)
	}
	st := a.completeStore(cmd)
	if st == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	sl, err := st.Slot(args[0])
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var out []cobra.Completion
	for _, m := range sl.Mounts {
		out = append(out, cobra.CompletionWithDesc(m.Target, m.Source))
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

// completeSubcommands 补全 help 的参数：已给出的命令之下的子命令。
func completeSubcommands(cmd *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
	c, rest, err := cmd.Root().Find(args)
	if err != nil || len(rest) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var out []cobra.Completion
	for _, s := range c.Commands() {
		if s.IsAvailableCommand() {
			out = append(out, cobra.CompletionWithDesc(s.Name(), s.Short))
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

// ---- 参数的取值 ----

// valueKindKey 标注参数取值的类型。参数取值的补全按参数名统一规定（见 flagValues）；
// 同名而含义不同的参数用 valueKind 标注，按标注的类型补全。
const valueKindKey = "cc-cluster/value"

func valueKind(fs *pflag.FlagSet, name, kind string) {
	_ = fs.SetAnnotation(name, valueKindKey, []string{kind})
}

// flagValues 返回参数取值的补全；未列出的参数不补全，也不列出文件。
func (a *app) flagValues(f *pflag.Flag) cobra.CompletionFunc {
	kind := f.Name
	if v := f.Annotations[valueKindKey]; len(v) > 0 {
		kind = v[0]
	}
	objects := func(o object) cobra.CompletionFunc {
		return func(cmd *cobra.Command, _ []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
			return a.objectNames(cmd, o), cobra.ShellCompDirectiveNoFileComp
		}
	}
	fixed := func(items ...string) cobra.CompletionFunc {
		return cobra.FixedCompletions(items, cobra.ShellCompDirectiveNoFileComp)
	}
	switch kind {
	case "landing":
		return objects(objLanding)
	case "transit", "backup":
		return objects(objTransit)
	case "gateway":
		return objects(objGateway)
	case "sub":
		return objects(objSub)
	case "subref":
		// 订阅:节点名：只补全到“订阅:”，节点名常含空格与 emoji，各 shell 的转义不一致，不补全。
		return func(cmd *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
			if strings.Contains(toComplete, ":") {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			var out []cobra.Completion
			for _, c := range a.objectNames(cmd, objSub) {
				id, desc, _ := strings.Cut(c, "\t")
				out = append(out, cobra.CompletionWithDesc(id+":", desc))
			}
			return out, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
		}
	case "role":
		return fixed(cobra.CompletionWithDesc(model.RoleTransit, "中转"), cobra.CompletionWithDesc(model.RoleLanding, "落地"))
	case "kind":
		var items []string
		for _, k := range model.NotifyKinds {
			items = append(items, cobra.CompletionWithDesc(k.ID, k.Label))
		}
		return fixed(items...)
	case "tmux-mode":
		return fixed(model.TmuxRead+"\t只读", model.TmuxConfirm+"\t执行前确认", model.TmuxOpen+"\t完全开放")
	case "shell-type":
		return fixed("bash", "zsh", "fish")
	case "log-level":
		return fixed("silent", "error", "warning", "info", "debug")
	case "file", "url-file", "password-file", "secret-file":
		return cobra.FixedCompletions(nil, cobra.ShellCompDirectiveDefault)
	case "mount", "data-dir":
		return cobra.FixedCompletions(nil, cobra.ShellCompDirectiveFilterDirs)
	}
	return cobra.NoFileCompletions
}

// registerFlagValues 为各命令中取值的参数登记补全。cobra 把登记的内容放在全局的表中，
// 所以只在执行补全时登记，其余时候不登记。
func (a *app) registerFlagValues(c *cobra.Command) {
	register := func(f *pflag.Flag) {
		if f.NoOptDefVal != "" {
			return // 开关类的参数不取值
		}
		if _, ok := c.GetFlagCompletionFunc(f.Name); !ok {
			_ = c.RegisterFlagCompletionFunc(f.Name, a.flagValues(f))
		}
	}
	c.Flags().VisitAll(register)
	c.PersistentFlags().VisitAll(register)
	for _, s := range c.Commands() {
		a.registerFlagValues(s)
	}
}

// isCompletion 判断这次执行是否为 shell 取补全的候选。shell 调用时 __complete 在最前，
// 这里也接受写在 --data-dir 之后的。
func isCompletion(args []string) bool {
	return slices.Contains(args, cobra.ShellCompRequestCmd) || slices.Contains(args, cobra.ShellCompNoDescRequestCmd)
}
