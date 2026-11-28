# 更新记录 / Changelog

每个版本一段，新的在上面。版本号是 `v主.次.修订`；预发布写成 `v0.1.0-alpha.1`、`v1.0.0-rc.1`。

One section per release, newest first. Versions follow `vMAJOR.MINOR.PATCH`; pre-releases look like `v0.1.0-alpha.1` or `v1.0.0-rc.1`.

## v0.0.6

宿主重启后的恢复、端口转发、修改已有槽位、通知，以及备份与迁移。

- **宿主重启后恢复槽位**：`cc-cluster up` 重新启动此前已就绪、现未接线的槽位，网页的“槽位”页在这种情况下显示“恢复接线”。手动停止（包括升级前停止的）与手动断网的槽位不在其内。
- **开机自动运行**：`cc-cluster service install` 安装一个 systemd 用户服务（不需要 root），开机后运行网页界面并恢复槽位；`service uninstall` 移除，`service status` 查看。仅支持使用 systemd 的 Linux。
- **端口转发**：`cc-cluster forward <槽位> <端口>`，或在槽位详情的“运维”页签开启，将本机 `127.0.0.1` 上的端口转发到槽内，用于在浏览器中访问槽内的开发服务器或完成回调到 `localhost` 的登录。仅监听本机地址，槽位的出口不受影响。
- **修改已有的槽位**：`cc-cluster slot set <槽位>` 修改落地、网关、镜像、资源上限与时区，`slot mount` / `slot unmount` 增删挂载的目录；网页的入口在槽位详情的“环境与挂载”页签。HOME、身份与名称不变。更换落地或网关时槽位立即撤线，重新启动并通过出口核对后恢复。
- **通知**：出口变更并已自动断网、连续多轮无法连接、恢复连接、宿主重启后槽位未能恢复、订阅自动刷新失败、有新版本时，向指定的渠道发送通知。支持通用 Webhook、Telegram、Bark、ntfy，以及企业微信、飞书、钉钉的群机器人；在网页的“系统”页或用 `cc-cluster notify` 配置。通知由本机直接发出，不经过槽位的出口；内容默认不含出口 IP。见 `docs/notify.md`。
- **备份与迁移**：`cc-cluster export [--with-home] <文件>` 将设置、节点、订阅、网关、通知渠道、槽位与身份导出为一个文件，`cc-cluster import <文件>` 恢复到新的数据目录。导出文件未加密，包含凭据，权限为 0600。
- `doctor` 新增“数据目录与容器”一项：数据目录迁移或改名后，指出仍挂载着原路径、需要重建 worker 的槽位。

升级：执行 `cc-cluster update`。镜像的内容与 v0.0.5 相同，无需更新镜像。

---

Recovery after a host reboot, port forwarding, editing existing slots, notifications, and backup and migration.

- **Restore slots after a host reboot**: `cc-cluster up` restarts the slots that were ready before and are no longer wired; the 槽位 (slots) page shows a 恢复接线 (restore) button in that situation. Slots you stopped yourself (including those stopped before upgrading) or put on hold are left alone.
- **Start at boot**: `cc-cluster service install` installs a systemd user service (no root needed) that runs the web UI and restores the slots after boot; `service uninstall` removes it and `service status` shows it. Linux with systemd only.
- **Port forwarding**: `cc-cluster forward <slot> <port>`, or the 运维 (operations) tab of a slot, forwards a port on the host's `127.0.0.1` into the slot, so you can open a dev server running in the slot or finish a login that calls back to `localhost`. It listens on the loopback address only and does not affect the slot's egress.
- **Edit an existing slot**: `cc-cluster slot set <slot>` changes the landing node, gateway, image, resource limits and time zone, and `slot mount` / `slot unmount` add or remove mounted directories; in the web UI this is on the 环境与挂载 (environment and mounts) tab. HOME, identity and name stay the same. Changing the landing node or gateway disconnects the slot at once; it comes back after you start it again and the exit is verified.
- **Notifications**: get a message when an exit changes and the slot is cut off, a slot stays unreachable for several rounds, it recovers, slots fail to come back after a reboot, a subscription refresh fails, or a new version is out. Supported channels: generic webhook, Telegram, Bark, ntfy, and the group bots of WeCom, Feishu and DingTalk; configure them on the 系统 (system) page or with `cc-cluster notify`. Notifications are sent directly from the host, never through a slot's egress, and leave out the exit IP unless you opt in. See `docs/notify.md`.
- **Backup and migration**: `cc-cluster export [--with-home] <file>` writes the settings, nodes, subscriptions, gateways, notification channels, slots and identities to one file, and `cc-cluster import <file>` restores it into a new data directory. The file is not encrypted, contains credentials, and is created with mode 0600.
- `doctor` has a new check, 数据目录与容器 (data directory and containers): after the data directory is moved or renamed, it lists the slots whose workers still mount the old path and need to be recreated.

To upgrade: run `cc-cluster update`. The images are identical to v0.0.5, so there is no need to update them.

## v0.0.5

安全加固与缺陷修复。

- **挂载的检查更严格**：符号链接按其实际指向的位置判断，指向主目录或数据目录的不能挂载；Docker socket 所在的目录、数据目录内的任何目录不能挂载。每次启动槽位时重新检查。已有的槽位若有不符合的挂载，启动时报错并指出路径，执行 `cc-cluster slot unmount <槽位> <路径>` 去掉后即可启动。
- **网关的出口网络**须为 Docker 网络的名称，不再接受 `host`、`none` 与 `container:<名称>`。
- **下载订阅**时不再跟随从 HTTPS 到 HTTP 的重定向。
- **持续检测更稳定**：后台的持续检测、订阅刷新与流量采样中的一轮出错时只跳过该轮，不再使整个网页进程退出；原因记录在数据目录的 `web.log` 中。
- 内存大小与 CPU 限额不再接受 `nan`、`inf` 与超出范围的数。
- 断网原因须为单行文字，最长 200 个字符。
- 保留 HOME 删除槽位后以相同名称重新登记，不再显示上一次的检测结果。
- 操作记录较长时，总览页的“最近操作”不再变慢。

升级：执行 `cc-cluster update`。镜像的内容与 v0.0.4 相同，无需更新镜像。

---

Security hardening and bug fixes.

- **Stricter mount checks**: symbolic links are judged by where they actually point, so a link to the home directory or the data directory cannot be mounted; neither can a directory that contains the Docker socket, nor anything inside the data directory. Mounts are checked again every time a slot starts. If an existing slot has a mount that no longer passes, starting it fails with the offending path; remove it with `cc-cluster slot unmount <slot> <path>` and start again.
- **A gateway's egress network** must be the name of a Docker network; `host`, `none` and `container:<name>` are no longer accepted.
- **Subscription downloads** no longer follow a redirect from HTTPS to HTTP.
- **More robust watching**: if one round of the background watch, subscription refresh or traffic sampling fails, only that round is skipped instead of the whole web process exiting; the cause is written to `web.log` in the data directory.
- Memory sizes and CPU limits no longer accept `nan`, `inf` or out-of-range numbers.
- A hold reason must be a single line of at most 200 characters.
- Removing a slot while keeping its HOME and adding it again under the same name no longer shows the previous watch result.
- The "最近操作" (recent operations) card on the overview no longer slows down as the operation log grows.

To upgrade: run `cc-cluster update`. The images are identical to v0.0.4, so there is no need to update them.

## v0.0.4

网页界面的交互与显示改进。

- **危险操作需确认**：停止槽位、重建 worker、删除槽位、节点、网关与订阅之前弹出确认。网关的“强制停止”并入“停止”：其上有运行中的槽位时，确认弹窗说明后果。
- **地址栏记录当前页面与打开的对象**：刷新后回到原处，浏览器的前进与后退可用，槽位、节点、订阅的详情页可存为书签。
- **操作的进度与失败说明不随页面切换丢失**：失败的说明保留在页面上，直至手动关闭。
- **弹窗、菜单与表单**：弹窗与菜单可用键盘操作，弹窗打开时页面不再滚动，卡片上的菜单不再被裁切。表单中按 Enter 提交；输入不符合规则时，在输入框下方说明原因。
- **总览看板**：持续检测、节点延迟分布与可用节点数的变化重新排布；最近操作在卡片内滚动，最多显示 30 条；流量与连接数图表的图例移入图框。节点延迟分布与可用节点数的变化显示同一个订阅，不再提供“全部订阅”。
- **显示**：侧栏不再显示容器名前缀，它显示在系统页与标签页标题中；备注与名称同行显示；系统页的镜像只显示名称与标签；窗口较窄时导航改为顶部横排。
- **报错**：网页界面的报错不再给出命令行参数，改为说明界面上的入口。
- 网页界面的字体只保留所需的子集，二进制文件减小约 0.5 MB。

升级：执行 `cc-cluster update`。镜像的内容与 v0.0.3 相同，无需更新镜像。

---

Interaction and display improvements in the web UI.

- **Confirmation for destructive actions**: stopping a slot, recreating a worker and deleting a slot, node, gateway or subscription now ask first. The gateway's "强制停止" (force stop) is merged into "停止" (stop): if slots are running on it, the confirmation explains the consequence.
- **The address bar records the current page and the open object**: a reload returns to the same place, the browser's back and forward buttons work, and the detail pages of slots, nodes and subscriptions can be bookmarked.
- **Progress and failure messages survive page switches**: a failure message stays on the page until it is dismissed.
- **Dialogs, menus and forms**: dialogs and menus can be operated from the keyboard, the page no longer scrolls behind an open dialog, and card menus are no longer clipped. Enter submits a form; when a value does not match the rules, the reason is shown below the field.
- **Overview**: the watch timeline, the node delay distribution and the usable-node trend are rearranged; recent operations scroll inside their card and show up to 30 entries; the legends of the traffic and connection charts moved inside the plot. The delay distribution and the usable-node trend always show the same subscription; the "全部订阅" (all subscriptions) option is gone.
- **Display**: the sidebar no longer shows the container name prefix, which now appears on the system page and in the tab title; notes are shown on the same line as names; the system page shows images as name and tag only; in narrow windows the navigation becomes a horizontal bar at the top.
- **Errors**: error messages in the web UI no longer refer to command-line flags and point to the corresponding control in the UI instead.
- The web UI ships only the font subset it needs; the binary is about 0.5 MB smaller.

To upgrade: run `cc-cluster update`. The images are identical to v0.0.3, so there is no need to update them.

## v0.0.3

新增 `cc-cluster update` 命令，用于升级。

- **新增 `cc-cluster update`**：下载新版本并验证校验和，只替换 `cc-cluster` 二进制文件。槽位、节点、订阅与设置不变，运行中的容器不受影响；后台运行的网页界面自动重启为新版本。任一步骤失败，原文件保持不变。`--check` 仅检查更新，`--version` 安装指定版本。
- **网页侧栏显示版本号**：有新版本时版本号旁出现提示点；点击可查看当前版本、最新版本、发布日期、更新说明与更新命令。网页界面每 6 小时自动检查一次，设置 `CC_CLUSTER_NO_UPDATE_CHECK=1` 可关闭。
- **镜像默认不随 `cc-cluster` 更新**：修改镜像设置会使运行中的槽位变为“配置待应用”，因此改为按需更新。`cc-cluster update --images` 先拉取新版本的镜像，成功后再修改镜像设置；将网关停止后重新启动，并对槽位执行“重建 worker”后生效。
- **安装脚本用于升级时不再修改镜像设置**：数据目录已存在时只更新二进制，不拉取镜像。
- 源码构建的 `cc-cluster` 默认使用本机构建的镜像；版本号带提交信息的构建不再视为正式版。
- **界面与命令行文案**：网页界面、命令行的提示与报错统一为简明的书面表述。中转的“候选”改称“备用”；“登记”改为“创建”（槽位、网关）或“添加”（节点、订阅）。仅文字变更，命令与参数不变。

升级：v0.0.2 及更早的版本没有 `update` 命令，请重新运行安装命令；之后使用 `cc-cluster update`。

---

`cc-cluster update` is the new way to upgrade.

- **New `cc-cluster update`**: downloads the new release, verifies its checksum and replaces only the `cc-cluster` binary. Slots, nodes, subscriptions and settings are unchanged, and running containers are not affected; a web UI running in the background is restarted on the new version. If any step fails, the existing binary is left untouched. `--check` only checks for updates; `--version` installs a specific version.
- **Version number in the web UI sidebar**: an indicator dot appears next to it when a newer version is available. Click it to see the current version, the latest version, its release date, the release notes and the update command. The web UI checks every 6 hours; set `CC_CLUSTER_NO_UPDATE_CHECK=1` to disable the automatic check.
- **Images are not updated with `cc-cluster` by default**: changing the image setting puts running slots into "配置待应用" (pending), so it is now opt-in. `cc-cluster update --images` pulls the new images first and changes the setting only if the pulls succeed; then stop and start each gateway and use "重建 worker" (recreate worker) on each slot to apply the change.
- **The install script no longer changes the image setting on upgrade**: if the data directory already exists, it only updates the binary and does not pull images.
- A `cc-cluster` built from source defaults to locally built images; builds whose version carries commit information are no longer treated as releases.
- **Wording**: messages in the web UI and the CLI were rewritten to be concise and consistent. "候选" (candidate) transits are now called "备用" (backup); "登记" (register) is now "创建" (create) for slots and gateways and "添加" (add) for nodes and subscriptions. Text only; commands and flags are unchanged.

To upgrade: v0.0.2 and earlier have no `update` command, so run the install command once more. After that, use `cc-cluster update`.

## v0.0.2

日常用法收成两条命令：`cc-cluster web` 配置，在项目目录里执行 `cc-cluster` 进槽位干活。

- **`cc-cluster web` 默认在后台运行**：打印地址后立即返回，关掉终端不会停；重复执行只打印同一个地址，升级后再执行会换掉在跑的旧版本。`cc-cluster web stop` 停止，`--foreground` 保留原来的前台方式。
- **访问令牌固定**：存在数据目录里，重启不再变化；浏览器长期记住，用带令牌的地址打开一次之后直接输地址就能进。没有令牌时页面会说明怎么取得链接。
- **不带参数的 `cc-cluster` 改为选槽位**：列出槽位，选一个进去启动 Claude Code 或打开终端，并记住每个目录上次的选择。原来的文字菜单改用 `cc-cluster panel` 打开。
- 在终端里进入槽位时，后台的网页界面（连同持续检测）没在运行会顺手启动。
- 网页界面：各页的标题加粗；侧栏左上角只留放大的 `cc-cluster`，去掉副标题和底部的“只在本机提供服务”；槽位详情里用户名与主机名分开显示。
- 升级后可以更换镜像：新增 `cc-cluster images` 和系统页的“更换镜像”；重新运行安装脚本会自动把数据目录里的发布镜像换成新版本的。运行中的容器重建后才用上新镜像。
- 发布版的 `cc-cluster init` 默认使用与自己同版本的发布镜像，不再是只有从源码构建才有的 `:dev`。

升级：重新运行安装命令。已有的网关停止再启动、槽位“重建 worker”之后才用上新镜像。

---

Everyday use is now two commands: `cc-cluster web` to configure, and `cc-cluster` in a project directory to enter a slot and work.

- **`cc-cluster web` now runs in the background by default**: it prints the address and returns, and survives closing the terminal. Running it again prints the same address; after an upgrade it replaces the old running version. Stop it with `cc-cluster web stop`; `--foreground` keeps the previous behaviour.
- **The access token is now fixed**: it is stored in the data directory and no longer changes on restart. The browser remembers it, so after opening the tokenised address once you can use the bare address. Without a token the page explains how to get the link.
- **Bare `cc-cluster` is now a slot picker**: it lists the slots, enters the chosen one to start Claude Code or a shell, and remembers the last choice per directory. The old text menu moved to `cc-cluster panel`.
- Entering a slot from a terminal starts the background web UI (and with it the continuous checks) if it is not running.
- Web UI: page titles are bold again; the sidebar header shows only a larger `cc-cluster`, without the tagline or the "local only" footer; the slot detail shows username and hostname separately.
- Images can be changed after an upgrade: a new `cc-cluster images` command and a "change images" action on the System page. Re-running the install script switches a data directory that uses the published images to the new version. Running containers pick up the new image once recreated.
- In release builds, `cc-cluster init` defaults to the published images of the same version instead of the source-build-only `:dev` tags.

To upgrade, run the install command again. Existing gateways use the new image after a stop and start, and slots after "重建 worker" (recreate worker).

## v0.0.1

第一个带版本号的发布。此前只有随 `master` 滚动的 `nightly` 构建，现已停用。

### 主要功能

- **槽位**：每个槽位是一个没有自己网络的 Docker 容器，有独立的 HOME、用户名、hostname、machine-id 和 MAC，流量只能经它绑定的网关出去。
- **固定出口**：网关容器里运行 Mihomo，按“中转 → 落地”的链路出网；也支持不带中转的直出槽位。DNS 用 fake-ip，域名在落地一侧解析。
- **持续检测**：定期检查各槽位的连通性与出口，出口变了就给该槽断网并保持。
- **订阅**：远程订阅与直接粘贴的本地订阅，支持 Clash 配置、base64 订阅和分享链接；可定时自动刷新，节点可测延迟。
- **网页界面**：`cc-cluster web` 打开只监听本机的界面，包含总览、槽位、网络（节点与网关）、订阅和系统几页；记录各槽位的流量、连接与检测历史。
- **命令行**：与网页等价的全部操作，另有交互面板、`enter` / `claude`（按当前目录进入槽位）和按槽位开启的宿主 tmux 桥接。
- **一键安装**：`scripts/install.sh` 下载二进制、核对校验和、拉取两个镜像并初始化数据目录。

### 相对此前 nightly 的变化

- 网页界面换成取自 [Resin](https://github.com/Resinat/Resin)（MIT）的版面与样式：卡片加详情页，只有浅色主题。
- 数据目录默认是 `~/.cc-cluster`，不必再设置 `CC_CLUSTER_DATA`。原来放在别处的，继续用这个环境变量或 `--data-dir` 指过去即可。
- `init` 的默认容器名前缀从 `cc` 改为 `cc-<用户名>`，同一台机器上多个用户的容器不再重名。已有的数据目录保持原来的前缀。
- 新建网关的出口网络默认是 `<前缀>-egress`，每个用户一个，不再共用 `cc-egress`。已有的网关不变。
- `web` 默认端口 7878 被占用时自动往后找空闲端口；同一个数据目录重复执行不会再开一个，只打印现有的地址。
- 槽内用户名默认是 `user`，不再随机挑选；新建槽位时可以改。已有槽位不变。
- 槽内的提示符改为两行：用户名、目录和时间，下一行输入。已有槽位在重建 worker 后生效。
- 每个挂载在槽内的 `~` 下有一个同名的快捷方式；不能再把整个主目录或数据目录挂进槽位（已有的挂载不受影响）。
- 操作记录用中文显示；命令行文档移到 `docs/`。
- 不再发布 `nightly` 构建和 `:nightly` 镜像；安装脚本默认安装最新的正式版。

### 已知的限制

- 各槽位共用宿主内核，内核版本、开机时长、CPU 型号等信息相同；本项目不承诺账号之间不被关联。

---

The first versioned release. Until now there was only a rolling `nightly` build tracking `master`, which is discontinued.

### Highlights

- **Slots**: each slot is a Docker container with no network of its own and a separate HOME, username, hostname, machine-id and MAC. Its traffic can only leave through the gateway it is bound to.
- **Fixed exits**: a gateway container runs Mihomo and routes through a "transit → landing" chain; slots that exit directly without a transit are supported too. DNS uses fake-ip, so names are resolved on the landing side.
- **Continuous checks**: connectivity and the exit address of every slot are checked periodically; if the exit changes, the slot is cut off and held.
- **Subscriptions**: remote subscriptions and pasted local ones, in Clash config, base64 or share-link form, with scheduled refresh and latency tests.
- **Web UI**: `cc-cluster web` serves a localhost-only interface with Overview, Slots, Network (nodes and gateways), Subscriptions and System pages, and records per-slot traffic, connections and check history.
- **CLI**: everything the web UI does, plus an interactive panel, `enter` / `claude` (enter a slot from the current directory) and an opt-in host tmux bridge per slot.
- **One-line install**: `scripts/install.sh` downloads the binary, verifies its checksum, pulls both images and initialises the data directory.

### Changes since the nightly builds

- The web UI now uses the layout and styles of [Resin](https://github.com/Resinat/Resin) (MIT): card grids with detail pages, light theme only.
- The data directory defaults to `~/.cc-cluster`; setting `CC_CLUSTER_DATA` is no longer required. If yours lives elsewhere, keep pointing at it with that variable or `--data-dir`.
- The default container-name prefix for `init` changed from `cc` to `cc-<username>`, so several users on one machine no longer collide. Existing data directories keep their prefix.
- New gateways use `<prefix>-egress` as their egress network, one per user, instead of a shared `cc-egress`. Existing gateways are unchanged.
- `web` moves on to the next free port when the default 7878 is taken, and running it twice for the same data directory prints the existing address instead of starting a second instance.
- The in-slot username defaults to `user` instead of a random name and can be changed when creating a slot. Existing slots are unchanged.
- The in-slot prompt is now two lines: username, directory and time, then the input line. Existing slots pick it up after their worker is recreated.
- Every mount gets a shortcut of the same name under `~` inside the slot. Mounting your whole home directory or the data directory is no longer allowed (existing mounts are unaffected).
- The operation log is shown in Chinese; CLI documentation moved to `docs/`.
- `nightly` builds and `:nightly` images are no longer published; the install script installs the latest release by default.

### Known limitations

- Slots share the host kernel, so kernel version, uptime, CPU model and similar details are identical across slots. This project does not promise that accounts cannot be linked.
