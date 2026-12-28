# 通知（可选）

槽位的出口变更、无法连接，或 Claude Code 的后台会话等待确认、完成或失败等情况发生时，向指定的渠道发送一条通知。不配置渠道时不发送。

通知由本机直接发出，不经过任何槽位的出口。渠道的地址与密钥保存在数据目录的 `notify.json` 中（权限 0600），保存后不再显示，也不写入日志与操作记录。

## 通知的事件

| 事件 | 标识 | 触发条件 |
| --- | --- | --- |
| 出口变更并已自动断网 | `exit-changed` | 持续检测发现槽位的出口与接线时不同，已为该槽位断网并保持；或开机自动恢复时，槽位的出口与上次核对过的不同，未接线 |
| 连续多轮无法连接 | `unreachable` | 槽位连续若干轮检测无法连接（默认 3 轮，持续检测默认每 2 分钟一轮） |
| 恢复连接 | `recovered` | 发出“无法连接”的通知之后，槽位恢复连接 |
| 宿主重启后槽位未能恢复 | `restore-failed` | 开机自动恢复（`service install`）重试结束后，仍有槽位未接线 |
| 订阅自动刷新失败 | `sub-failed` | 远程订阅的自动刷新由成功转为失败；持续失败时不重复通知 |
| 后台会话等待确认 | `session-blocked` | 槽位中 Claude Code 的后台会话由执行中转为等待确认 |
| 后台会话完成或失败 | `session-ended` | 槽位中 Claude Code 的后台会话完成或失败；手动停止的不通知 |
| 有新版本 | `update` | 发布了新版本；同一个版本只通知一次 |

- 同一轮检测中多个槽位出现同一种情况时，合并为一条通知。
- “出口变更”与“无法连接”的通知未能送达时（推送服务出错、本机断网），下一轮检测时重发，送达后不再重复。其余事件只发送一次。
- 通知在运行持续检测的进程中发出：网页界面（`cc-cluster web`，或 `service install` 安装的服务）与 `cc-cluster watch`。两者均未运行时不检测，也不通知。
- 后台会话的状态每 30 秒读取一次，只读取 HOME 中有后台会话记录的槽位。网页界面启动时已处于等待确认或已结束的会话不通知；停止或重建 worker 时被中断的会话不通知。等待确认的后台会话同时列入总览的“需要关注”。
- 通知的内容默认只包含槽位名称与宿主的主机名。为渠道开启“通知内容包含出口 IP”后，出口变更的通知中给出变更前后的地址；开启“通知内容包含会话名称与目录”后，后台会话的通知中逐个给出会话名称与所在目录，否则只给出槽位与数量。会话名称取自任务内容，可能含有项目信息。
- 每次发送的结果写入操作记录（“系统”页），失败时附原因。

## 渠道

在网页的“系统”页“通知”一栏添加，或使用命令行。添加后点击“发送测试”确认能够收到。

| 类型 | `--kind` | 地址 | 密钥 |
| --- | --- | --- | --- |
| 通用 Webhook | `webhook` | 接收通知的 HTTP(S) 地址 | 选填：访问令牌，以 `Authorization: Bearer` 发送 |
| Telegram | `telegram` | 选填：接口地址，默认为 `https://api.telegram.org`；本机无法直接访问时填写反向代理的地址 | 必填：bot token；另需 `--chat` 指定 chat ID |
| Bark | `bark` | `https://api.day.app/<设备 key>`，自建服务器同理 | 不使用 |
| ntfy | `ntfy` | `https://ntfy.sh/<主题>`，自建服务器同理 | 选填：访问令牌 |
| 企业微信群机器人 | `wecom` | 群机器人的 Webhook 地址 | 不使用 |
| 飞书自定义机器人 | `feishu` | 机器人的 Webhook 地址 | 选填：签名密钥（开启了签名校验时） |
| 钉钉自定义机器人 | `dingtalk` | 机器人的 Webhook 地址 | 选填：加签密钥（开启了加签时） |

- 飞书与钉钉的机器人使用“自定义关键词”校验时，将关键词设为 `cc-cluster`：每条通知的标题均以该词开头。使用 IP 白名单时，填写本机的公网出口地址。
- 通用 Webhook 收到的是 `POST` 请求，内容为 JSON：

  ```json
  {"event": "unreachable", "title": "cc-cluster：槽位无法连接", "text": "槽位 work 已连续 3 轮检测无法连接，当前无网络；出口恢复后自动恢复。（宿主：myhost）", "time": "2026-01-02T03:04:05Z", "source": "cc-cluster"}
  ```

  响应的状态码为 2xx 即视为送达；不跟随重定向。测试消息的 `event` 为 `test`。
- 请求使用环境变量 `HTTPS_PROXY`、`HTTP_PROXY` 指定的代理（如有）。

## 命令行

地址与密钥通常包含令牌，不通过命令行参数传递：写入文件后用 `--url-file`、`--secret-file` 指定；在终端中未指定时会询问，输入不显示。

```sh
cc-cluster notify add phone --kind bark --url-file bark.url
cc-cluster notify add ops --kind telegram --chat 123456789 --secret-file bot.token
cc-cluster notify add team --kind feishu --url-file feishu.url --secret-file feishu.secret \
  --events exit-changed,unreachable,recovered            # 只通知列出的事件；不指定时通知全部
cc-cluster notify add hook --kind webhook --url-file hook.url --with-ip   # 通知内容包含出口 IP
cc-cluster notify add me --kind bark --url-file bark.url --events session-blocked,session-ended --with-session
                                   # 只通知后台会话，内容包含会话名称与目录

cc-cluster notify list             # 列出渠道：类型、服务器、事件；不显示地址中的路径与密钥
cc-cluster notify test phone       # 发送测试消息
cc-cluster notify rounds 6         # 槽位连续 6 轮检测无法连接后通知
cc-cluster notify rm phone
```

修改已有渠道的事件等设置，在网页的“系统”页进行；命令行中先 `notify rm` 再 `notify add`。修改时地址与密钥留空表示不修改；更换地址时须重新填写密钥，已保存的密钥只用于原地址。
