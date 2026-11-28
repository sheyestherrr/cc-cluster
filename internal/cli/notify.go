package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/sheyestherrr/cc-cluster/internal/model"
)

// cmdNotify 管理通知渠道：出口变更、槽位无法连接等情况发生时，把一条消息发到这些渠道。
func (a *app) cmdNotify(ctx context.Context, args []string) error {
	sub, rest, err := a.subcommand("notify", "add|list|test|rm|rounds", args)
	if err != nil {
		return err
	}
	switch sub {
	case "add":
		return a.notifyAdd(ctx, rest)
	case "list":
		return a.notifyList(ctx, rest)
	case "test":
		return a.notifyTest(ctx, rest)
	case "rm":
		return a.notifyRemove(ctx, rest)
	default:
		return a.notifyRounds(ctx, rest)
	}
}

func notifyKindList() string {
	ids := make([]string, len(model.NotifyKinds))
	for i, k := range model.NotifyKinds {
		ids[i] = k.ID
	}
	return strings.Join(ids, "、")
}

func notifyEventList() string {
	items := make([]string, len(model.NotifyEvents))
	for i, e := range model.NotifyEvents {
		items[i] = fmt.Sprintf("%s（%s）", e.ID, e.Label)
	}
	return strings.Join(items, "、")
}

func (a *app) notifyAdd(ctx context.Context, args []string) error {
	fs := a.newFlags("notify add", "notify add <名称> --kind 类型 [--url-file 文件] [--secret-file 文件] [--chat ID] [--events 事件,…] [--with-ip]")
	kind := fs.String("kind", "", "渠道的类型："+notifyKindList())
	urlFile := fs.String("url-file", "", "保存推送地址的文件（地址通常包含密钥，不通过命令行参数传递）；Telegram 选填，默认使用官方接口")
	secretFile := fs.String("secret-file", "", "保存密钥的文件：Telegram 的 bot token（必填）；通用 Webhook 与 ntfy 的访问令牌、飞书的签名密钥、钉钉的加签密钥（选填）")
	chat := fs.String("chat", "", "Telegram 的 chat ID")
	events := fs.String("events", "", "只通知列出的事件，以逗号分隔；不指定时通知全部。可用的事件："+notifyEventList())
	withIP := fs.Bool("with-ip", false, "通知内容包含出口 IP")
	id, err := parseWithID(fs, args)
	if err != nil {
		return err
	}
	if fs.NArg() > 0 || *kind == "" {
		fs.Usage()
		return errUsage
	}
	n := model.Notifier{ID: id, Kind: *kind, Chat: *chat, WithIP: *withIP}
	if _, ok := model.LabelOf(model.NotifyKinds, n.Kind); !ok {
		return fmt.Errorf("通知渠道的类型 %q 无效，可用的类型：%s", n.Kind, notifyKindList())
	}
	for _, e := range strings.Split(*events, ",") {
		if e = strings.TrimSpace(e); e != "" {
			n.Events = append(n.Events, e)
		}
	}
	read := func(file string) (string, error) {
		b, err := os.ReadFile(file)
		return strings.TrimSpace(string(b)), err
	}
	// 地址与密钥：从文件读取；在终端里没有给出文件时询问，输入不显示。
	if *urlFile != "" {
		if n.URL, err = read(*urlFile); err != nil {
			return err
		}
	} else if n.Kind != model.NotifyTelegram {
		if !a.interactive {
			return errors.New("请用 --url-file 指定保存推送地址的文件")
		}
		if n.URL, err = a.askSecret("推送地址"); err != nil {
			return err
		}
	}
	secretUse := map[string]string{
		model.NotifyTelegram: "bot token",
		model.NotifyWebhook:  "访问令牌（选填，直接回车跳过）",
		model.NotifyNtfy:     "访问令牌（选填，直接回车跳过）",
		model.NotifyFeishu:   "签名密钥（选填，未开启签名校验时直接回车跳过）",
		model.NotifyDingTalk: "加签密钥（选填，未开启加签时直接回车跳过）",
	}
	if *secretFile != "" {
		if n.Secret, err = read(*secretFile); err != nil {
			return err
		}
	} else if use, ok := secretUse[n.Kind]; ok && a.interactive {
		if n.Secret, err = a.askSecret(use); err != nil {
			return err
		}
	}
	if err := n.Validate(); err != nil {
		return err
	}
	eng, _, err := a.open(ctx, false)
	if err != nil {
		return err
	}
	if err := eng.AddNotifier(n); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "已添加通知渠道 %s。执行 notify test %s 发送测试消息\n", id, id)
	return nil
}

// notifyHost 是渠道地址中可以显示的部分：只有主机，不含路径与参数。
func notifyHost(n model.Notifier) string {
	if n.URL == "" {
		return "官方接口"
	}
	u, err := url.Parse(n.URL)
	if err != nil {
		return ""
	}
	return u.Host
}

func (a *app) notifyList(ctx context.Context, args []string) error {
	fs := a.newFlags("notify list", "notify list")
	if err := parse(fs, args); err != nil {
		return err
	}
	eng, _, err := a.open(ctx, false)
	if err != nil {
		return err
	}
	cfg, err := eng.NotifyConfig()
	if err != nil {
		return err
	}
	if len(cfg.Targets) == 0 {
		fmt.Fprintln(a.out, "暂无通知渠道。执行 notify add <名称> --kind <类型> 添加")
		return nil
	}
	w := a.table()
	fmt.Fprintln(w, "名称\t类型\t服务器\t事件\t包含出口 IP")
	for _, t := range cfg.Targets {
		kind, _ := model.LabelOf(model.NotifyKinds, t.Kind)
		events := "全部"
		if len(t.Events) > 0 {
			events = strings.Join(t.Events, ",")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", t.ID, kind, notifyHost(t), events, yesNo(t.WithIP))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "槽位连续 %d 轮检测无法连接后发送通知；可用 notify rounds <轮数> 修改\n", cfg.Rounds())
	return nil
}

func (a *app) notifyTest(ctx context.Context, args []string) error {
	fs := a.newFlags("notify test", "notify test <名称>")
	id, err := parseWithID(fs, args)
	if err != nil {
		return err
	}
	eng, _, err := a.open(ctx, false)
	if err != nil {
		return err
	}
	if err := eng.TestNotifier(ctx, id); err != nil {
		return fmt.Errorf("通知渠道 %s 发送失败：%w", id, err)
	}
	fmt.Fprintf(a.out, "已向通知渠道 %s 发送测试消息\n", id)
	return nil
}

func (a *app) notifyRemove(ctx context.Context, args []string) error {
	fs := a.newFlags("notify rm", "notify rm <名称>")
	id, err := parseWithID(fs, args)
	if err != nil {
		return err
	}
	eng, _, err := a.open(ctx, false)
	if err != nil {
		return err
	}
	if err := eng.RemoveNotifier(id); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "已删除通知渠道 %s\n", id)
	return nil
}

func (a *app) notifyRounds(ctx context.Context, args []string) error {
	fs := a.newFlags("notify rounds", "notify rounds <轮数>    槽位连续几轮检测无法连接后通知")
	if err := parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return errUsage
	}
	rounds, err := strconv.Atoi(fs.Arg(0))
	if err != nil {
		return fmt.Errorf("轮数 %q 无效：须为整数", fs.Arg(0))
	}
	eng, _, err := a.open(ctx, false)
	if err != nil {
		return err
	}
	if err := eng.SetNotifyRounds(rounds); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "已设置：槽位连续 %d 轮检测无法连接后发送通知\n", rounds)
	return nil
}
