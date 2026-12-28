# 宿主 tmux 桥接（可选）

需要使槽内的 Claude Code 操作宿主上的程序（EDA、GDB 等）时，按槽位开启。

> **经桥接执行的命令在宿主上运行**：使用当前用户的权限与宿主网络，不经过该槽位的出口，手动断网对其无效。请只为需要的槽位开启。

## 准备镜像

槽内的 tmux 作为客户端连接宿主上的 tmux，两者的版本必须相同，否则无法连接。发布的 worker 镜像使用 Debian 自带的版本（可用 `docker run --rm <镜像> tmux -V` 查看）；与宿主的 `tmux -V`（需 3.0 及以上）不同时，请在本机构建镜像，并让需要桥接的槽位使用它：

```sh
git clone https://github.com/sheyestherrr/cc-cluster.git
make -C cc-cluster image-worker                                   # 按宿主的 tmux 版本编译，得到 cc-cluster-worker:dev
cc-cluster slot add work … --image cc-cluster-worker:dev --tmux-bridge
```

已有的槽位更换镜像：执行 `slot set <槽位> --image …`，再执行 `slot up <槽位> --recreate`（HOME 与身份保留）。

## 开启与使用

```sh
cc-cluster tmux work --on                  # 或在创建时使用 slot add … --tmux-bridge
cc-cluster slot up work --recreate         # 重建 worker 后生效
cc-cluster claude work                     # 启动时自动加载名为 tmux 的 MCP 服务器
cc-cluster tmux work                       # 在另一个终端接入同一个 tmux，用于观察或接管
cc-cluster tmux work --log                 # 查看桥接记录
cc-cluster tmux work --kill                # 结束宿主 tmux，并终止其中的程序
```

每个槽位在宿主上有一个专用的 tmux，槽内经 [tmux-mcp](https://github.com/bnomei/tmux-mcp) 操作它，默认不开放结束 session / window / pane 的工具（可用 `--tools` 修改）。

## 权限

开启时用 `--mode` 指定（`slot add` 中为 `--tmux-mode`，网页在新建槽位时选择），修改后执行 `slot up <槽位> --recreate` 生效：

| 权限 | `--mode` | 说明 |
|---|---|---|
| 只读 | `read` | 只提供列出 session / window / pane、查看 pane 内容与缓冲区的工具；禁止 Claude 用 Bash 调用 `tmux` |
| 执行前确认 | `confirm` | 提供工具范围内的全部工具；查看类以外的每次操作（执行或中断命令、输入按键或文字、新建或调整 window 与 pane、写缓冲区）在 Claude Code 中询问，跳过权限的模式（`--dangerously-skip-permissions`）下同样询问；询问中“不再询问”的选项不生效，选择后仍会询问，并在项目的 `.claude/settings.local.json` 中留下一条允许规则；以非交互方式运行（`claude -p`）时无法询问，这些操作被拒绝；禁止 Claude 用 Bash 调用 `tmux`。新开启时的默认值 |
| 完全开放 | `open` | 提供工具范围内的全部工具，调用前不额外询问 |

权限由写入 worker 的 tmux-mcp 配置与 Claude Code 托管设置（`/etc/claude-code/managed-settings.d/`）实现，二者属于容器内的 root，槽内的用户与项目的设置无法覆盖。权限与工具范围只约束槽内的 Claude Code，用于防止误操作，**不是安全边界**：该 tmux 的 socket 挂载在槽内，槽内的其他程序仍可直接连接它。

在此之前开启桥接的槽位为“完全开放”，升级后不变。

## 桥接记录

Claude Code 经桥接进行的查看以外的每次操作，在调用结束后记下时间、工具、pane、命令或按键，以及是否失败。用 `cc-cluster tmux <槽位> --log`（`-n` 指定条数）或网页中槽位详情的“运维”页查看。

- 记录由槽内 Claude Code 的托管钩子写在该槽位的 socket 目录中，槽内可以修改，只作记录。
- 只记录经 tmux-mcp 的调用；在 Claude Code 中拒绝执行的操作不记录，人接入宿主 tmux 后的输入也不记录。
- 超过 1 MB 时换下旧的一份，至多保留两份。
- 在此之前开启桥接的槽位，重建 worker 后开始记录。

宿主升级 tmux 后需重新执行 `make image-worker` 与 `slot up --recreate`（客户端与 server 的版本必须一致）。macOS 上不可用。
