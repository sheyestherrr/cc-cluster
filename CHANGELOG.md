# 更新记录 / Changelog

每个版本一段，新的在上面。版本号是 `v主.次.修订`；预发布写成 `v0.1.0-alpha.1`、`v1.0.0-rc.1`。

One section per release, newest first. Versions follow `vMAJOR.MINOR.PATCH`; pre-releases look like `v0.1.0-alpha.1` or `v1.0.0-rc.1`.

## v0.0.15

每个槽位可打开一个浏览器，登录 Claude 时授权也经过该槽位的出口；出口评估增加 hCaptcha 检查；点击弹窗以外的区域可关闭弹窗。

- **槽位浏览器**（可选，默认关闭）：在“终端”页打开一个经该槽位出口上网的 Chromium，画面显示在网页界面中，与终端以页签切换。在终端中运行 `claude`，复制授权地址到浏览器中登录，再将授权码粘贴回终端；也可直接在其中使用 claude.ai。
  - 登录状态保存在槽位中，各槽位互不相通，槽内的程序不能直接读取，也不包含在导出文件中。
  - 登录 claude.ai 后占用的内存约 1.3 GB。“停止浏览器”或关闭页签即停止并释放内存，10 分钟没有页面显示画面时自动停止，登录状态均保留。槽位菜单中的“清除浏览器数据”删除登录状态。
  - 网络与槽位相同：手动断网或网关停止时，浏览器同时断网，不会改用宿主的网络。
  - 该镜像关闭了 Chromium 自身的沙箱，请仅用于登录与访问可信的网站。能否登录仍取决于出口 IP。
  - 命令行为 `cc-cluster browser`。用法与限制见[槽位浏览器](https://github.com/sheyestherrr/cc-cluster/blob/master/docs/browser.md)。
- **hCaptcha 检查**：登录 claude.ai 需要加载 hCaptcha 的脚本，加载失败时提示 `missing_client_attestation`。评估出口时经该出口请求该脚本 3 次，结果为“正常”“不稳定”或“无法加载”，显示在出口评估与 `sub report`、`node report`、`slot up` 的输出中。仅作提醒，不影响启动槽位；只请求该脚本，不访问 claude.ai。结果为“正常”不代表一定能够登录。
- **弹窗**：点击弹窗以外的区域即可关闭；内容修改过时先询问是否放弃修改，按 Esc 相同。

升级：

1. 执行 `cc-cluster update`。本版本未修改网关与 worker 镜像，由 v0.0.14 升级时不需要更新镜像，也不需要重建槽位。
2. 需要使用槽位浏览器时，在“系统”页开启，并按页面显示的命令拉取浏览器镜像（下载约 700 MB，占用磁盘约 2.9 GB）。

---

Each slot can open a browser, so that authorization also goes through the slot's exit when signing in to Claude; exit reports gain an hCaptcha check; dialogs close when you click outside them.

- **Slot browser** (optional, off by default): open a Chromium that goes online through the slot's exit on the 终端 (Terminal) page. It is shown in the web UI, in a tab next to the terminals. Run `claude` in a terminal, copy the authorization URL into the browser and sign in, then paste the code back into the terminal; you can also use claude.ai in it directly.
  - Sign-in state is kept in the slot and is separate for each slot. Programs in the slot cannot read it directly, and it is not included in exports.
  - It uses about 1.3 GB of memory once signed in to claude.ai. 停止浏览器 (stop browser) or closing the tab stops it and frees the memory, and it stops automatically after 10 minutes without a page showing it; sign-in state is kept in each case. 清除浏览器数据 (clear browser data) in the slot menu deletes the sign-in state.
  - It shares the slot's network: when the slot is manually disconnected or its gateway stops, the browser is offline too and does not fall back to the host's network.
  - The image turns off Chromium's own sandbox, so use it only to sign in and to visit sites you trust. Whether signing in succeeds still depends on the exit IP.
  - The command is `cc-cluster browser`. See [Slot browser](https://github.com/sheyestherrr/cc-cluster/blob/master/docs/browser.md) (Chinese) for usage and limits.
- **hCaptcha check**: signing in to claude.ai needs the hCaptcha script, and fails with `missing_client_attestation` when it cannot be loaded. Evaluating an exit now requests that script 3 times through the exit and reports 正常 (normal), 不稳定 (unstable) or 无法加载 (cannot be loaded) in the exit report and in the output of `sub report`, `node report` and `slot up`. It is only a reminder and does not affect starting slots; it requests only this script and does not visit claude.ai. A normal result does not guarantee that signing in will succeed.
- **Dialogs**: click outside a dialog to close it; if you have changed its contents, it asks before discarding them, and Esc does the same.

To upgrade:

1. Run `cc-cluster update`. This release does not change the gateway and worker images; when upgrading from v0.0.14 there is no need to update the images or recreate slots.
2. To use the slot browser, turn it on on the 系统 (System) page and pull the browser image with the command shown there (about 700 MB to download, about 2.9 GB on disk).

## v0.0.14

VLESS + REALITY 的分享链接可开启 X25519MLKEM768，用于连接 Xray v26.9.9 及以上的服务端；网关的 Mihomo 升级至 v1.19.36。

- **REALITY 与 X25519MLKEM768**：Xray v26.9.9 及以上的 REALITY 服务端拒绝不携带 X25519MLKEM768 的客户端，而 Mihomo 默认不发送该算法。在 `vless://` 链接的 `#` 之前加上 `&support-x25519mlkem768=true` 即可开启。旧版服务端可能与该算法不兼容，因此默认不开启。
- **VLESS 加密**：分享链接中 `mlkem768x25519plus` 格式的 `encryption` 参数此前被忽略，现写入节点配置。
- **Mihomo**：由 v1.19.33 升级至 v1.19.36。`firefox` 与 `safari` 指纹改为较新的浏览器版本，与 `chrome` 同样携带 X25519MLKEM768；`ios`、`edge` 等指纹仍不携带。
- **宿主 tmux 桥接**：worker 镜像中的 tmux-mcp 更新至 1.0.0。其新增的 `cancel-command`（中断命令）在“执行前确认”下需要询问，并写入桥接记录；`inspect-pane`（查看窗格）归入查看类，只读权限下可用。
- **安装脚本**：以 `CC_CLUSTER_DATA` 指定数据目录时，更新镜像的提示与安装完成后的“后续步骤”中，命令均带上 `--data-dir`。

升级：

1. 执行 `cc-cluster update`。此后使用 `chrome` 指纹的节点即可开启 X25519MLKEM768，不需要更新镜像。已添加的节点不会自动开启，请在订阅中修改链接，或重新添加节点。已开启宿主 tmux 桥接的槽位显示“配置待应用”，重建 worker 后生效。
2. 本版本修改了网关镜像，worker 镜像随之重新构建。需要使用 `firefox`、`safari` 指纹或新版 tmux-mcp 时，在槽位空闲时执行 `cc-cluster update --images`，然后将各网关停止后重新启动，并重建各槽位的 worker：命令行为 `cc-cluster gateway down <网关> --force`、`cc-cluster gateway up <网关>`、`cc-cluster slot up <槽位> --recreate`，网页中为网关的停止与启动、槽位的“重建 worker 并接线”。槽位的 HOME（含已安装的 Claude Code）与身份保留。之后可执行 `cc-cluster images prune` 删除旧版本的镜像。

---

VLESS + REALITY share links can turn on X25519MLKEM768 to connect to servers running Xray v26.9.9 or later, and the gateway's Mihomo is upgraded to v1.19.36.

- **REALITY and X25519MLKEM768**: REALITY servers on Xray v26.9.9 or later reject clients that do not offer X25519MLKEM768, and Mihomo does not send it by default. Add `&support-x25519mlkem768=true` before the `#` of a `vless://` link to turn it on. It is off by default because older servers may be incompatible with it.
- **VLESS encryption**: the `encryption` parameter of share links in the `mlkem768x25519plus` format was ignored and is now written to the node configuration.
- **Mihomo**: upgraded from v1.19.33 to v1.19.36. The `firefox` and `safari` fingerprints move to newer browser versions and, like `chrome`, now offer X25519MLKEM768; `ios`, `edge` and the other fingerprints still do not.
- **Host tmux bridge**: tmux-mcp in the worker image is updated to 1.0.0. Its new `cancel-command` tool (interrupt a command) asks first under 执行前确认 (confirm before running) and is written to the bridge log; `inspect-pane` (view a pane) counts as a viewing tool and is available with the read-only permission.
- **Install script**: when the data directory is given by `CC_CLUSTER_DATA`, the commands in the image update hint and in the next steps after installation include `--data-dir`.

To upgrade:

1. Run `cc-cluster update`. Nodes with the `chrome` fingerprint can then turn on X25519MLKEM768 without an image update. It is not turned on for existing nodes; edit the link in the subscription, or add the node again. Slots with the host tmux bridge enabled show 配置待应用 (configuration pending) until their worker is recreated.
2. This release changes the gateway image, and the worker image is rebuilt with it. To use the `firefox` or `safari` fingerprint or the new tmux-mcp, run `cc-cluster update --images` while the slots are idle, then stop and start each gateway and recreate each slot's worker: `cc-cluster gateway down <gateway> --force`, `cc-cluster gateway up <gateway>` and `cc-cluster slot up <slot> --recreate` on the command line, or stop and start the gateway and use 重建 worker 并接线 (recreate worker and connect) for the slot in the web UI. Slot HOMEs (including installed Claude Code) and identities are kept. Then run `cc-cluster images prune` to delete the old images.

## v0.0.13

Claude Code 的后台会话在等待确认或结束时发送通知，并可在网页中停止与移除；网页终端中的程序在网页界面重启后继续运行，网页终端可上传文件、在输出中搜索；槽位接线后自动自检；网页中可导出设置、批量启动与停止槽位、以已有槽位为模板新建，并显示开机自动运行的状态与 worker 的资源占用。

- **后台会话的通知**：网页界面与 `watch` 运行期间，每 30 秒读取各槽位中 Claude Code 的后台会话；会话由执行中转为等待确认，或完成、失败时发送通知，对应新增的事件 `session-blocked`、`session-ended`，同一轮合并为一条。通知默认只给出槽位与数量；为渠道开启“通知内容包含会话名称与目录”（`notify add --with-session`）后逐个给出会话名称与目录，会话名称取自任务内容，会发给推送服务。等待确认的会话同时列入总览的“需要关注”。
- **在网页中管理后台会话**：槽位详情“运维”页签的会话列表包括已结束的后台会话。运行中的可以停止（先确认），已结束的可以从列表中移除，对话记录均保留。各后台会话下方显示任务与最新结果。`slot sessions` 增加“最新结果”一列。
- **网页终端不中断**：网页终端中的程序改由 worker 中的 dtach 持有。网页界面停止或重启后程序继续运行，网页界面再次启动后重新连接，页面随之恢复；此前的输出不保留。需要本版本的 worker 镜像，见“升级”；worker 中没有 dtach 时，程序仍在网页界面停止时结束。
- **网页终端**：可在输出中搜索（Ctrl+Shift+F），字号可在 10 至 22 之间调整（保存在浏览器中），专注模式（Ctrl+Shift+Enter）使终端铺满窗口。
- **上传文件**：网页终端的“上传文件”、将文件拖入终端或在终端中粘贴截图，均将文件写入槽位 HOME 下的 `~/uploads/`，并把路径粘贴进当前终端，供 Claude Code 读取。单个文件最大 100 MB，重名时在名称后加序号。
- **接线后自动自检**：槽位接线后，网页界面或 `watch` 运行期间在后台运行一次槽内自检，有未通过的项时在槽位卡片与总览的“需要关注”中标出。默认开启；在“系统”页的“槽位接线后自动自检”或用 `cc-cluster auto-check on|off` 开关。网页界面以 `--watch 0` 运行时不自动自检，“系统”页注明这一点并给出改为进行的命令。
- **以已有槽位为模板新建**：槽位卡片菜单中的“以此为模板新建…”填入该槽位的项目目录、线路、资源上限、机型与 /proc 的显示方式、.git 只读与宿主桥接。名称与出口不复制，身份重新生成。
- **批量启动与停止**：“槽位”页的“批量操作”菜单可启动全部已停止的槽位、停止全部运行中的槽位。逐个进行，某个失败时继续其余的，结束后汇总失败的个数；手动断网的槽位不在“全部启动”之内。
- **worker 的资源占用**：槽位运行时，槽位详情的页头在实时流量下方显示 worker 的 CPU（按核数）与内存占用及上限，每 5 秒更新。
- **开机自动运行的状态**：“系统”页显示为本数据目录安装的 systemd 用户服务是否开机启用、当前状态，以及网页界面是否由该服务运行；未安装时给出安装命令，未开启 linger 时给出开启的命令。
- **在网页中导出**：“系统”页的“备份与迁移”可导出设置，可选包含各槽位的 HOME，由浏览器下载。导入仍用 `cc-cluster import`。
- **节点池**：显示速度，可按速度排序；“测试速度”测试当前筛选结果中延迟最低的至多 10 个可用节点，开始前确认（每个节点最多下载 50 MB）。
- **开始使用**：没有出口、没有槽位或尚未在槽位中安装 Claude Code 时，总览页顶部依次列出添加出口、新建槽位、打开终端三步，可选择不再显示。
- **网页加载**：各页面按需加载，主包由约 1000 KB 降至约 290 KB。网页服务以 gzip 发送脚本、样式等文本文件，文件名带内容哈希的文件由浏览器长期缓存。
- **文档**：英文 README 补齐至与中文版一致。

升级：

1. 执行 `cc-cluster update`。
2. 本版本的 worker 镜像加入了 dtach；网关镜像随之重新构建，内容未改动，核心仍为 Mihomo v1.19.33。要让网页终端中的程序在网页界面停止或重启后继续运行，在槽位空闲时执行 `cc-cluster update --images`，再重建各槽位的 worker：命令行为 `cc-cluster slot up <槽位> --recreate`，网页中为槽位的“重建 worker 并接线”。槽位的 HOME（含已安装的 Claude Code）与身份保留，已有网关无需重启。之后可执行 `cc-cluster images prune` 删除旧版本的镜像。不更新镜像时其余功能不受影响，网页终端中的程序仍在网页界面停止时结束。
3. 未指定事件的通知渠道（接收全部事件）此后也会收到后台会话的通知。不需要时在“系统”页修改该渠道的事件；命令行中先 `notify rm`，再 `notify add --events …`。

---

Claude Code background sessions send notifications when they wait for confirmation or end, and can be stopped and removed in the web UI; programs in web terminals keep running when the web UI restarts, and web terminals can upload files and search their output; slots run a self-check after they are connected; the web UI can export the settings, start and stop slots in bulk, create a slot from an existing one, and shows the boot service status and the worker's resource usage.

- **Background session notifications**: while the web UI or `watch` runs, the Claude Code background sessions in each slot are read every 30 seconds; when a session changes from running to waiting for confirmation, or completes or fails, a notification is sent for the new events `session-blocked` and `session-ended`, merged into one per round. By default a notification gives only the slot and the count; with 通知内容包含会话名称与目录 (include session names and directories, `notify add --with-session`) enabled for a channel, it lists each session's name and directory. Session names come from the task text and are sent to the push service. Sessions waiting for confirmation are also listed under 需要关注 (needs attention) on the overview.
- **Managing background sessions in the web UI**: the session list on the 运维 (operations) tab of the slot details includes ended background sessions. Running ones can be stopped (after confirmation), and ended ones removed from the list; conversation transcripts are kept in both cases. Each background session shows its task and latest result. `slot sessions` gains a 最新结果 (latest result) column.
- **Web terminals survive restarts**: programs in web terminals are now held by dtach in the worker. They keep running when the web UI stops or restarts; when the web UI starts again it reconnects to them and the page follows. Earlier output is not kept. This needs this release's worker image (see the upgrade steps); without dtach in the worker, programs still end when the web UI stops.
- **Web terminals**: search the output (Ctrl+Shift+F), adjust the font size from 10 to 22 (saved in the browser), and use focus mode (Ctrl+Shift+Enter) to fill the window with the terminal.
- **Uploading files**: 上传文件 (upload files) in the web terminal, dragging files into the terminal, or pasting a screenshot into it writes the files to `~/uploads/` in the slot's HOME and pastes the path into the current terminal for Claude Code to read. Each file can be up to 100 MB; a number is appended to duplicate names.
- **Self-check after connecting**: after a slot is connected, the slot self-check runs once in the background while the web UI or `watch` runs, and failed items are flagged on the slot card and under 需要关注 (needs attention) on the overview. It is on by default; switch it with 槽位接线后自动自检 (self-check after connecting) on the 系统 (system) page or with `cc-cluster auto-check on|off`. A web UI running with `--watch 0` does not run it; the 系统 (system) page says so and gives the commands to turn it on.
- **New slot from an existing one**: 以此为模板新建… (new from this template) in the slot card menu fills in the slot's project directory, route, resource limits, machine model and /proc display, read-only .git and host bridge. The name and exit are not copied, and a new identity is generated.
- **Bulk start and stop**: the 批量操作 (bulk actions) menu on the 槽位 (slots) page starts all stopped slots or stops all running ones, one at a time; if one fails the rest continue, and the number of failures is summarized at the end. Manually disconnected slots are not included in 全部启动 (start all).
- **Worker resource usage**: while a slot runs, the header of the slot details shows the worker's CPU (in cores) and memory usage with their limits below the live traffic, updated every 5 seconds.
- **Boot service status**: the 系统 (system) page shows whether the systemd user service installed for this data directory is enabled at boot, its current state, and whether the web UI is run by it; if it is not installed, the install command is given, and if linger is off, the command to turn it on.
- **Export in the web UI**: 备份与迁移 (backup and migration) on the 系统 (system) page exports the settings, optionally with each slot's HOME, as a browser download. Importing still uses `cc-cluster import`.
- **Node pool**: shows speeds and can sort by speed; 测试速度 (test speed) tests up to 10 available nodes with the lowest latency in the current filter, after confirmation (up to 50 MB downloaded per node).
- **Getting started**: when there is no exit, no slot, or no slot with Claude Code installed, the top of the overview lists three steps: add an exit, create a slot, open a terminal. It can be hidden.
- **Web UI loading**: pages load on demand, and the main bundle drops from about 1000 KB to about 290 KB. The web server sends scripts, styles and other text files with gzip, and the browser caches files with a content hash in their name for a long time.
- **Docs**: the English README now matches the Chinese one.

To upgrade:

1. Run `cc-cluster update`.
2. This release adds dtach to the worker image; the gateway image is rebuilt with unchanged content, and the core is still Mihomo v1.19.33. To keep programs in web terminals running when the web UI stops or restarts, run `cc-cluster update --images` while the slots are idle, then recreate each slot's worker: `cc-cluster slot up <slot> --recreate` on the command line, or 重建 worker 并接线 (recreate worker and connect) for the slot in the web UI. Slot HOMEs (including installed Claude Code) and identities are kept, and existing gateways need no restart. Then run `cc-cluster images prune` to delete the old images. If you do not update the images, everything else works, and programs in web terminals still end when the web UI stops.
3. Notification channels without an event list (which receive all events) now also receive the background session notifications. If you do not want them, change the channel's events on the 系统 (system) page; on the command line, run `notify rm` and then `notify add --events …`.

## v0.0.12

镜像只在其内容有改动的版本中更新；新建槽位时可直接启动，停止或重建 worker 前的确认计入网页终端中的 shell，槽位详情中的链路改为竖排。

- **镜像版本**：镜像只在其内容有改动的版本中构建。其余版本使用最近一次改动镜像的版本的镜像，GHCR 上这些镜像同时带有本版本的标签。`init` 默认使用的镜像，以及 `update` 与网页提示更新镜像的依据，均改为该版本使用的镜像；镜像未改动时不再提示更新镜像。
- **`update --images`**：镜像设置的版本介于该版本使用的镜像与 `cc-cluster` 的版本之间时，镜像内容相同，不修改设置。
- **新建槽位**：网页中新建槽位对话框的主按钮改为“创建并启动”：创建后探测链路与出口，通过后为槽位接线。“仅创建”只保存配置，之后在槽位上点击“启动”。
- **停止前的确认**：停止或重建 worker 前的确认计入网页终端中的 shell。网页的确认对话框，以及有终端时 `slot stop`、`slot up --recreate` 与面板的询问，均列出将中断的 shell 数量；命令行从本机运行的网页界面读取。
- **槽位详情**：“概况”页签中的链路改为每站一行，自上而下排列。网关的状态与“不经中转”“配置待更新”标签并入网关一站；订阅节点作出口时，在该站标出“多人共用”。“出口评估”与“链路”两栏不再等高。
- **桥接记录**：工具参数按字段逐项显示，例如“名称 build · 会话 $0”。

升级：执行 `cc-cluster update`。本版本没有修改镜像，不需要执行 `update --images`，已有槽位无需重建 worker。

---

Images are now updated only in releases that change them; a new slot can be started on creation, the confirmation before stopping or recreating a worker counts shells in web terminals, and the chain in the slot details is laid out vertically.

- **Image version**: images are built only in releases that change them. Other releases use the images of the latest release that changed them, and on GHCR those images also carry this release's tag. The images `init` uses by default, and the basis on which `update` and the web UI suggest an image update, are now the images of the release; no image update is suggested when the images are unchanged.
- **`update --images`**: when the version of the image setting lies between the images of the release and the `cc-cluster` version, the images are the same and the setting is left unchanged.
- **New slot**: the main button of the new-slot dialog in the web UI is now 创建并启动 (create and start): after creation the chain and exit are probed, and the slot is connected once they pass. 仅创建 (create only) saves the configuration; click 启动 (start) on the slot afterwards.
- **Confirmation before stopping**: the confirmation before stopping or recreating a worker counts shells in web terminals. The web UI's confirmation dialog, and with a terminal the prompts of `slot stop`, `slot up --recreate` and the panel, list the number of shells that will be interrupted; the command line reads them from the web UI running on this machine.
- **Slot details**: the chain on the 概况 (overview) tab shows one hop per row, from top to bottom. The gateway's state and the 不经中转 (no transit) and 配置待更新 (configuration pending) tags move into the gateway hop; a subscription node used as the exit is marked 多人共用 (shared) there. The 出口评估 (exit assessment) and 链路 (chain) panels no longer stretch to equal height.
- **Bridge log**: tool arguments are shown field by field, for example 名称 build · 会话 $0 (name build · session $0).

To upgrade: run `cc-cluster update`. This release does not change the images, so `update --images` is not needed and existing slots need no recreation.

## v0.0.11

网页界面新增终端：在已就绪的槽位中运行 Claude Code 或 shell，关闭页面或网络中断后其中的程序继续运行，重新打开后接续显示。

- **网页终端**：在槽位卡片的菜单、槽位详情中选择“打开终端”，或在侧栏的“终端”页中打开：选择目录（挂载的项目或 HOME 之内）与程序（Claude Code 或 shell）。可同时打开多个终端（至多 16 个），以页签切换。该目录有 Claude Code 的后台会话时，可选择附加到其中一个；槽位详情“运维”页签的会话列表中也可选择“在网页中附加”。槽内尚未安装 Claude Code 时，选择安装方式（npm 或官方安装脚本）后先在终端中安装。开启宿主桥接的槽位，与 `cc-cluster claude` 相同可使用桥接。
- **断线与重新打开**：终端由网页界面持有。关闭页面、页面隐藏或网络中断时，其中的程序继续运行；重新打开或恢复连接后显示这期间的输出，较多时显示最近的 512 KB 并重绘画面。同一个终端可在多个页面中同时查看。
- **结束**：在网页中关闭终端，或网页界面停止、更新后重启时，其中的程序随之结束，与关闭本机终端相同。要保留 Claude Code 的会话，先在其中按 `←` 或输入 `/bg` 转入后台。
- **连接**：终端经 WebSocket 连接，连接前以访问令牌换取 30 秒内有效的一次性票据，并核对来源页面；网页界面仍只监听本机地址。
- 槽位菜单与详情中的“进入命令”（显示在本机终端中执行的命令）改为“打开终端”。

升级：执行 `cc-cluster update`。本版本没有修改镜像，不需要执行 `update --images`，已有槽位无需重建 worker。

---

The web UI gains terminals: run Claude Code or a shell in a ready slot; the programs keep running after the page closes or the network drops, and the output continues when you reopen it.

- **Web terminal**: choose 打开终端 (open terminal) in a slot card's menu or the slot details, or open one on the 终端 (terminal) page in the sidebar, then pick a directory (within a mounted project or HOME) and a program (Claude Code or a shell). Several terminals (up to 16) can be open at once, switched with tabs. If the directory has Claude Code background sessions, you can attach to one of them; the session list on the 运维 (operations) tab of the slot details also offers 在网页中附加 (attach in the web UI). If Claude Code is not yet installed in the slot, choose an install method (npm or the official install script) and it is installed in the terminal first. In slots with the host tmux bridge enabled, the bridge is available as with `cc-cluster claude`.
- **Disconnecting and reopening**: terminals are held by the web UI. When the page closes, is hidden, or the network drops, the programs keep running; on reopening or reconnecting, the output produced in the meantime is shown, or the latest 512 KB followed by a redraw if there is more. The same terminal can be viewed in several pages at once.
- **Ending**: closing a terminal in the web UI, or stopping the web UI or its restart after an update, ends its programs, as closing a local terminal does. To keep a Claude Code session, first move it to the background with `←` or `/bg`.
- **Connection**: terminals connect over WebSocket with a one-time ticket, valid for 30 seconds, obtained with the access token, and the requesting page's origin is checked; the web UI still listens only on the local address.
- 进入命令 (enter command) in the slot menu and details, which showed the command to run in a local terminal, is replaced by 打开终端 (open terminal).

To upgrade: run `cc-cluster update`. This release does not change the images, so `update --images` is not needed and existing slots need no recreation.

## v0.0.10

Claude Code 的会话可在关闭终端后继续运行并再次附加，新增槽内自检，宿主桥接分为三种权限并写下桥接记录，宿主重启后恢复时核对出口，持续检测的默认间隔改为 2 分钟。

- **行为变化：关闭终端**：关闭终端（关闭窗口、SSH 断开）时，`enter`、`claude` 在槽内启动的程序随之结束，与普通终端相同。此前 Claude Code 在无人看管的情况下继续执行当前任务，之后留在槽内，无法再进入。要在关闭终端后继续运行，在 Claude Code 中于输入框为空时按 `←` 或输入 `/bg`，将会话转入后台。
- **Claude Code 的后台会话**：执行 `cc-cluster claude` 时，该目录有后台会话则先列出，可选择新建会话、附加到其中一个，或打开 agent view（`claude agents`）。`cc-cluster slot sessions <槽位>` 与网页中槽位详情的“运维”页签列出槽内的后台会话与交互式会话。有终端时，`slot stop`、`slot up --recreate` 与面板在将中断正在执行的会话时先列出并询问，网页在确认对话框中写明。开启“.git 只读”的槽位中，后台会话直接修改项目的工作副本，不另建工作树（另建工作树需要写 `.git`，会失败）。
- **槽内自检**：`cc-cluster slot check <槽位>` 或网页中槽位详情“概况”页签的“运行自检”，在 worker 的位置逐项检查网卡与路由、路由只进核心、私网与宿主、UDP、DNS、IPv6、出口、时区与语言，每项给出通过、未通过或未验证，以及依据。只检查，不改变槽位的状态；有未通过的项时命令的退出码为 1。
- **恢复时核对出口**：宿主重启后恢复槽位（`cc-cluster up`、开机自动恢复、网页的“恢复接线”）时，配置自上次启动以来未改动的槽位，出口须与上次核对过的相同，否则不接线；开机自动恢复时以“出口变更”通知。确认使用新的出口后执行 `slot up <槽位>`。手动启动槽位时不作此比较，出口与上次不同时给出提醒。
- **宿主桥接的权限**：分为只读（只提供查看类工具）、执行前确认（查看类以外的每次操作在 Claude Code 中询问，跳过权限的模式下同样询问；以非交互方式运行时这些操作被拒绝）与完全开放。用 `cc-cluster tmux <槽位> --on --mode read|confirm|open`、`slot add --tmux-mode` 或网页新建槽位时的“桥接权限”指定，新开启的桥接默认为执行前确认。只读与执行前确认同时禁止 Claude 用 Bash 调用 `tmux`。权限只约束槽内的 Claude Code，不是安全边界。此前已开启桥接的槽位仍为完全开放。
- **桥接记录**：Claude Code 经桥接进行的查看以外的每次操作，记下时间、工具、pane、命令或按键，以及是否失败；用 `cc-cluster tmux <槽位> --log` 或网页中槽位详情的“运维”页签查看。此前已开启桥接的槽位在重建 worker 后开始记录。
- **持续检测**：默认间隔由 5 分钟改为 2 分钟：出口变更后更早断网，连续 3 轮无法连接的通知由约 15 分钟后提前到约 6 分钟后。后台运行的网页界面在更新后重新启动时改用新的默认值；此前以 `--watch 5m` 明确指定的同样改为 2 分钟，需要时重新指定。
- **文档**：命令行文档增加“在脚本与 agent 中使用”一节：非交互运行的方式、在槽内执行命令，以及各命令的影响（只读、使槽位断网或中断槽内的程序、删除数据等）。
- 修复：没有终端时（脚本、管道），`enter`、`claude` 与 `slot exec` 受 10 分钟时限，超时后槽内的命令被中断，例如经较慢的出口执行 `npm install`。现与面板、网页一样不设时限。

升级：

1. 执行 `cc-cluster update`。本版本没有修改镜像，不需要执行 `update --images`，已有槽位无需重建 worker。
2. 已开启桥接的槽位要使用权限与桥接记录时，执行 `cc-cluster tmux <槽位> --on --mode confirm`（或 `read`、`open`），再执行 `cc-cluster slot up <槽位> --recreate`。
3. 依赖关闭终端后 Claude Code 继续运行的，改为先将会话转入后台（`←` 或 `/bg`）。

---

Claude Code sessions can keep running after the terminal closes and be attached again, slots gain a self-check, the host tmux bridge gets three permission levels and a call log, restoring after a host reboot checks the exit, and continuous checks run every 2 minutes by default.

- **Behavior change: closing the terminal**: when the terminal closes (window closed, SSH disconnected), the programs that `enter` and `claude` started in the slot end with it, as in an ordinary terminal. Previously Claude Code carried on with its current task unattended and then stayed in the slot with no way to return to it. To keep a session running after closing the terminal, press `←` with an empty prompt or type `/bg` in Claude Code to move it to the background.
- **Claude Code background sessions**: `cc-cluster claude` first lists the directory's background sessions, if any, and offers to start a new session, attach to one of them, or open agent view (`claude agents`). `cc-cluster slot sessions <slot>` and the 运维 (operations) tab of the slot details in the web UI list the slot's background and interactive sessions. With a terminal, `slot stop`, `slot up --recreate` and the panel list the running sessions that would be interrupted and ask first; the web UI states them in the confirmation dialog. In slots with read-only .git, background sessions edit the project's working copy directly instead of creating a worktree, which needs to write `.git` and would fail.
- **Slot self-check**: `cc-cluster slot check <slot>`, or 运行自检 (run self-check) on the 概况 (overview) tab of the slot details, checks from the worker's position: interface and routes, routing only into the core, private networks and the host, UDP, DNS, IPv6, exit, and time zone and language. Each item is passed, failed or unverified, with its evidence. It only checks and does not change the slot's state; the command exits with 1 if any item failed.
- **Exit check on restore**: when slots are restored after a host reboot (`cc-cluster up`, automatic restore at boot, or 恢复接线 (restore connections) in the web UI), a slot whose configuration has not changed since its last start must have the same exit as last verified, or it is not connected; automatic restore at boot sends an 出口变更 (exit changed) notification. After accepting the new exit, run `slot up <slot>`. Starting a slot manually does not compare, but warns if the exit differs from last time.
- **Bridge permissions**: the host tmux bridge has three permission levels: 只读 (read-only; viewing tools only), 执行前确认 (confirm first; every operation other than viewing is asked in Claude Code, also in the skip-permissions mode, and is denied in non-interactive runs) and 完全开放 (open). Set it with `cc-cluster tmux <slot> --on --mode read|confirm|open`, `slot add --tmux-mode`, or 桥接权限 (bridge permission) when creating a slot in the web UI; newly enabled bridges default to confirm first. Read-only and confirm first also stop Claude from running `tmux` through Bash. The permission only constrains Claude Code in the slot and is not a security boundary. Slots that already had the bridge enabled stay open.
- **Bridge log**: every operation other than viewing that Claude Code performs through the bridge is recorded with the time, tool, pane, command or keys, and whether it failed; view it with `cc-cluster tmux <slot> --log` or on the 运维 (operations) tab of the slot details. Slots that already had the bridge enabled start recording after the worker is recreated.
- **Continuous checks**: the default interval changes from 5 to 2 minutes, so a slot is cut off sooner after its exit changes, and the notification after 3 consecutive unreachable rounds comes after about 6 minutes instead of about 15. A background web UI uses the new default when it restarts after the update; this includes one started with an explicit `--watch 5m`, so specify it again if you want 5 minutes.
- **Docs**: the command-line docs add a section on use in scripts and by agents: running non-interactively, running commands in a slot, and the effect of each command (read-only, cutting off the slot's network or interrupting its programs, deleting data, etc.).
- Fix: without a terminal (scripts, pipes), `enter`, `claude` and `slot exec` were subject to a 10-minute limit that interrupted the command in the slot, for example `npm install` over a slow exit. Like the panel and the web UI, they now have no time limit.

To upgrade:

1. Run `cc-cluster update`. This release does not change the images, so `update --images` is not needed and existing slots need no recreation.
2. To use the permissions and the bridge log on a slot that already has the bridge enabled, run `cc-cluster tmux <slot> --on --mode confirm` (or `read`, `open`), then `cc-cluster slot up <slot> --recreate`.
3. If you relied on Claude Code continuing after the terminal closes, move the session to the background first (`←` or `/bg`).

## v0.0.9

命令行改用新的参数解析并支持 Tab 补全，网关可加上或去掉中转，worker 镜像由 1.84 GB 减至 1.07 GB，槽内安装 Claude Code 时可选用 npm，新增旧版本镜像的清理与“.git 只读”选项。

- **不兼容：命令行的写法**：长参数只接受双横线的写法，`-data-dir`、`-yes` 这类单横线的写法不再有效，请改为 `--data-dir`、`--yes`（文档与安装脚本原本均为双横线）。位置参数多于用法时报错，不再忽略多出的部分。其他变化：`--data-dir` 可以写在命令之后；只用于归类的命令（如 `slot`、`node`）不带子命令时显示帮助，退出码为 0；`slot exec <槽位>` 之后的内容原样作为命令，命令自身的选项不必写在 `--` 之后。
- **命令补全**：按 Tab 补全子命令、参数名，以及槽位、节点、网关、订阅、通知渠道的名称，候选附说明或备注。`cc-cluster completion install` 为当前 shell（bash、zsh、fish）启用，修改启动文件前先列出内容并询问；安装脚本在最后执行这一步，设置 `CC_CLUSTER_NO_COMPLETION=1` 时跳过。
- **网关加上或去掉中转**：`cc-cluster gateway unset-transit <网关>` 去掉中转（连同备用中转），各槽位直连自己的出口；去掉前验证网关能直连各槽位的落地，无法连接时不去掉（`--skip-check` 跳过验证）。`gateway set-transit` 也可为不带中转的网关加上中转，自动创建的 `direct`、`direct-N` 网关除外。网页中，不带中转的网关详情显示“设置中转”，“更换中转”对话框可选“不经中转”。两者均在线生效，之后重新核对已就绪槽位的出口。
- **worker 镜像**：底包改为 `node:24-bookworm-slim`，另装编译原生模块所需的 build-essential 与 python3，大小由 1.84 GB 减至 1.07 GB（未压缩）。不再包含 MySQL、PostgreSQL、ImageMagick 等库的开发头文件，ImageMagick、mercurial、subversion 与手册页（`man`）；需要时以发布的 worker 镜像为基础另建镜像，用 `slot set <槽位> --image` 指定。
- **安装 Claude Code**：槽内首次安装时选择安装方式：npm（默认）或官方安装脚本，两者安装的是同一个程序。用 npm 安装时，槽内 npm 的全局安装目录设为 `~/.local`。已安装的槽位不受影响。
- **清理旧版本镜像**：`cc-cluster images prune` 或网页“系统”页的“清理旧版本镜像”，确认后删除本项目发布的、版本比当前设置旧的网关镜像与 worker 镜像。各槽位单独指定的与本机任何容器（含已停止的）在用的镜像不删除。`cc-cluster doctor` 报告可删除的数量，`update --images` 成功后提示清理。同一台机器上另有数据目录、其网关已停止时，它使用的旧版本镜像也会被删除。
- **.git 只读**：读写挂载的项目中，槽内可以改写 `.git/hooks` 与 `.git/config`，之后在宿主上执行 `git` 时，其中配置的命令以宿主用户的权限运行。按槽位的“.git 只读”（`slot add --git-readonly`、`slot set <槽位> --git-readonly`，网页中为新建槽位与“修改配置”中的开关）将每个读写挂载的目录本身及其下一级目录中已存在的 `.git` 再以只读方式挂载，默认关闭；开启后槽内无法提交。已有槽位在重建 worker 后生效。
- **说明**：README 的“注意事项”增加两条：docker 组的权限相当于宿主的 root；读写挂载的项目可被用来在宿主上执行代码。
- 修复：worker 的 `/tmp`、`/var/tmp` 不能执行程序，`go test`、`go run` 等因此失败。二者原是内存中的 tmpfs（Docker 默认不允许在其中执行程序），现改用镜像自带的目录：可以执行，文件在磁盘上，不再计入槽位的内存限额，重建 worker 时清空。已有槽位在重建 worker 后生效，此前不要求重建。

升级：

1. 执行 `cc-cluster update`。从 v0.0.8 更新时不提示启用命令补全，请执行 `cc-cluster completion install`。
2. 在槽位空闲时执行 `cc-cluster update --images`，然后将各网关停止后重新启动，并重建各槽位的 worker：命令行为 `cc-cluster gateway down <网关> --force`、`cc-cluster gateway up <网关>`、`cc-cluster slot up <槽位> --recreate`，网页中为网关的停止与启动、槽位的“重建 worker 并接线”。槽位的 HOME（含已安装的 Claude Code）与身份保留。之后可执行 `cc-cluster images prune` 删除旧版本的镜像。不更新镜像时可继续使用 v0.0.8 的镜像，已有槽位无需重建，`/tmp` 的修复在下次重建 worker 时生效。
3. 将脚本中单横线的长参数改为双横线。

---

The command line moves to a new argument parser and gains Tab completion, gateways can add or remove their transit, the worker image shrinks from 1.84 GB to 1.07 GB, Claude Code can be installed in a slot with npm, and old images can be cleaned up and `.git` mounted read-only.

- **Breaking: command-line syntax**: long flags only accept the double-dash form; single-dash forms such as `-data-dir` and `-yes` no longer work, use `--data-dir` and `--yes` instead (the docs and install script already use double dashes). Extra positional arguments are now an error instead of being ignored. Also: `--data-dir` may come after the command; grouping commands such as `slot` and `node` show help and exit 0 when run without a subcommand; everything after `slot exec <slot>` is passed through as the command, so its own options no longer need to follow `--`.
- **Shell completion**: Tab completes subcommands, flag names, and the names of slots, nodes, gateways, subscriptions and notification channels, with descriptions or notes. `cc-cluster completion install` enables it for the current shell (bash, zsh, fish), listing what will be added to the startup file and asking first; the install script runs it at the end and skips it when `CC_CLUSTER_NO_COMPLETION=1` is set.
- **Add or remove a gateway's transit**: `cc-cluster gateway unset-transit <gateway>` removes the transit (including backups) so each slot connects to its exit directly; it first checks that the gateway can reach every slot's landing directly and refuses if not (`--skip-check` skips the check). `gateway set-transit` can now also add a transit to a gateway without one, except the automatically created `direct` and `direct-N` gateways. In the web UI, a gateway without a transit shows 设置中转 (set transit), and the 更换中转 (change transit) dialog offers 不经中转 (no transit). Both take effect online and then recheck the exits of ready slots.
- **Worker image**: the base is now `node:24-bookworm-slim` plus build-essential and python3 for building native modules, reducing the size from 1.84 GB to 1.07 GB (uncompressed). Development headers for MySQL, PostgreSQL, ImageMagick and other libraries, ImageMagick itself, mercurial, subversion and man pages (`man`) are no longer included; if you need them, build an image on top of the released worker image and set it with `slot set <slot> --image`.
- **Installing Claude Code**: the first install in a slot asks for the method: npm (default) or the official install script; both install the same program. With npm, the slot's npm global prefix is set to `~/.local`. Slots that already have Claude Code are unaffected.
- **Clean up old images**: `cc-cluster images prune` or 清理旧版本镜像 (clean up old images) on the 系统 (system) page deletes, after confirmation, released gateway and worker images older than the current setting. Images set for individual slots or used by any container on the host (including stopped ones) are kept. `cc-cluster doctor` reports how many can be deleted, and `update --images` suggests the cleanup when it succeeds. If another data directory on the same host has a stopped gateway, the old image it uses is deleted too.
- **Read-only .git**: in a project mounted read-write, the slot can rewrite `.git/hooks` and `.git/config`, and commands configured there run with the host user's privileges the next time `git` runs on the host. The per-slot .git 只读 (read-only .git) option (`slot add --git-readonly`, `slot set <slot> --git-readonly`, or the switch when creating a slot and in 修改配置 (edit configuration) in the web UI) mounts the existing `.git` in each read-write mount and in its immediate subdirectories again as read-only. It is off by default; when on, commits cannot be made in the slot. For existing slots it takes effect after the worker is recreated.
- **Docs**: the README's notes add two items: membership in the docker group is equivalent to root on the host, and projects mounted read-write can be used to run code on the host.
- Fix: programs could not be run from `/tmp` and `/var/tmp` in a worker, which broke `go test`, `go run` and the like. Both were in-memory tmpfs mounts (Docker mounts tmpfs with execution disabled by default); they now use the image's own directories: executable, on disk, no longer counted against the slot's memory limit, and cleared when the worker is recreated. Existing slots get the fix after the worker is recreated; recreation is not required before then.

To upgrade:

1. Run `cc-cluster update`. Updating from v0.0.8 does not suggest enabling completion, so run `cc-cluster completion install`.
2. While the slots are idle, run `cc-cluster update --images`, then stop and start each gateway and recreate each slot's worker: `cc-cluster gateway down <gateway> --force`, `cc-cluster gateway up <gateway>` and `cc-cluster slot up <slot> --recreate` on the command line, or stopping and starting the gateway and 重建 worker 并接线 (recreate worker and connect) for each slot in the web UI. Slot HOMEs (including installed Claude Code) and identities are kept. Then run `cc-cluster images prune` to delete the old images. You can keep using the v0.0.8 images if you do not update them; existing slots then need no recreation, and the `/tmp` fix applies the next time the worker is recreated.
3. Change single-dash long flags in your scripts to double dashes.

## v0.0.8

订阅列表改为表格、订阅可停用，操作结果统一以提示条显示，延迟改为在已建立的连接上计时，以及 root 用户与 `~/` 挂载目录的报错修复。

- **订阅列表**：订阅页改为表格，显示来源的域名、自动刷新、可用 / 全部节点数、状态、上次检查与上次更新，可按名称、备注、域名搜索，按启用状态筛选。点击行进入订阅的节点列表；“编辑”在右侧打开面板，在其中修改备注、来源、自动刷新与启用，或立即刷新、删除。添加订阅时可设置自动刷新。
- **停用订阅**：`cc-cluster sub disable <订阅>` 或网页列表中的“启用”开关。停用的订阅不自动刷新、不参加定期测试，节点不出现在节点池中；仍可手动刷新与测试，已从它添加的节点不受影响。`sub enable` 恢复。
- **订阅的节点列表**：筛选、排序与测试合为一行；不可用的节点一律显示，排在最后；订阅附带的剩余流量、到期时间等信息改在页头以标签显示，不再列入表中。
- **延迟的口径**：订阅节点的延迟改为在已建立的连接上再请求一次的耗时，约为经整条线路的一个往返，不再包含建立连接与 TLS 握手的时间。数值比之前小，不宜与之前的结果直接比较。
- **提示条**：操作的成功、失败与警告统一显示在页面顶部居中的提示条中，自动消失，指针悬停时暂停；附带的命令输出默认收起。对话框的报错固定显示在按钮上方，正文较长时不再被滚出可见区域。
- **挂载目录**：网页与 `slot add --mount`、`slot mount` 中可用 `~/` 表示运行 cc-cluster 的用户的主目录。
- 修复：以 root 运行时，新建槽位的报错写明当前的 UID/GID 与处理办法（改用能直接运行 docker 的普通用户）；`cc-cluster doctor` 增加“运行用户”一项，`cc-cluster web` 启动时即给出提示。

升级：执行 `cc-cluster update`。镜像的内容与 v0.0.7 相同，无需更新镜像。

---

Subscriptions are listed in a table and can be disabled, operation results appear as toasts, delays are measured on an established connection, and the errors for running as root and for `~/` mount paths are fixed.

- **Subscription list**: the subscriptions page is now a table showing the source's domain, auto refresh, usable / total nodes, status, last check and last update; search by name, note or domain, and filter by enabled state. Click a row to open the subscription's nodes; 编辑 (edit) opens a panel on the right to change the note, source, auto refresh and enabled state, or to refresh now or delete. Auto refresh can be set when adding a subscription.
- **Disable subscriptions**: `cc-cluster sub disable <subscription>` or the 启用 (enabled) switch in the list. A disabled subscription is not refreshed automatically or included in scheduled tests, and its nodes do not appear in the node pool; manual refreshes and tests still work, and nodes already added from it are unaffected. `sub enable` turns it back on.
- **Subscription nodes**: filters, sorting and tests fit in one row; unusable nodes are always shown, sorted last; remaining traffic, expiry and similar information provided by the subscription is shown as tags in the page header instead of table rows.
- **Delay**: a subscription node's delay is now the time of one more request on the already established connection, about one round trip through the whole chain, without connection setup and the TLS handshake. Values are lower than before and should not be compared directly with earlier results.
- **Toasts**: success, failure and warning messages appear as toasts at the top center of the page, disappear on their own and pause while the pointer is over them; attached command output is collapsed by default. Dialog errors stay above the buttons and no longer scroll out of view in long dialogs.
- **Mount paths**: `~/` stands for the home directory of the user running cc-cluster, in the web UI and in `slot add --mount` and `slot mount`.
- Fixes: when run as root, the error on creating a slot states the current UID/GID and what to do (use a regular user that can run docker directly); `cc-cluster doctor` adds a 运行用户 (running user) check, and `cc-cluster web` points it out at startup.

To upgrade: run `cc-cluster update`. The images are identical to v0.0.7, so there is no need to update them.

## v0.0.7

节点池与定期测试、订阅节点的速度测试与出口预评估、更换槽位的出口、修改节点，以及对同机节点和 IPv6 出口的支持。

- **节点池**：网页新增“节点池”页，汇总全部订阅中的节点，可按订阅、地区、出口 IP 与状态（可用、不可用、未测试）筛选，显示延迟、上次测试的时间与连续失败的次数，可逐个测试；点击节点在右侧打开详情。
- **定期测试**：`cc-cluster web` 或 `cc-cluster watch` 运行期间，默认每小时测试一次各订阅全部节点的延迟，每轮至多测试一个订阅；出口 IP 每个节点每天至多取一次。间隔在“节点池”页、“系统”页或用 `cc-cluster sub auto-test` 设置，`sub auto-test off` 关闭。节点不可用时记录原因（超时或连接失败）。
- **速度测试与综合推荐**：`sub test <订阅> --speed 5` 在测试延迟后测试延迟最低的 5 个节点的下载速度；`sub nodes` 与网页的订阅页按延迟与速度综合排序，并标出“推荐”。加 `--landing` 经落地测试整条链路，用于选择中转。
- **出口 IP**：测试订阅节点自身的延迟时一并取得出口 IP 与所在国家，订阅页与节点池显示出口 IP，而不是服务器地址。
- **出口预评估**：选用节点前在一次性容器中评估出口：`cc-cluster sub report <订阅> --name <节点>`，或网页订阅页与节点详情中的“评估出口”；`node report` 不再需要先启动槽位。出口地址不固定（每次连接可能换一个地址）的节点会被标出；这类节点不能作为槽位的出口，启动时报错“出口地址不固定”。
- **更换槽位的出口**：槽位的出口可在已添加的落地与订阅中的节点之间更换：`slot set <槽位> --landing <落地>` 或 `--sub 订阅:节点名`，网页的入口是槽位页的“更换出口”。`slot add --sub` 新建以订阅节点为出口的槽位，`--gateway` 可省略（不经中转）；`--direct` 是 `--sub` 的旧写法，仍可使用。
- **修改节点**：`cc-cluster node set` 或网页节点详情中的“修改…”可修改连接、首跳地址、时区、语言与预期出口。落地的连接改变时，使用它的槽位先撤线，出口经核对与之前相同后恢复；订阅刷新改变了使用中节点的配置时同样处理。
- **测试中转**：`cc-cluster node test --landing <落地>` 经落地测试已添加的中转；网页的“新建网关”与“更换中转”对话框中可经落地同时测试已添加的中转与订阅中的节点，并可从订阅直接添加中转、设置备用。
- **添加节点**：网页的“添加节点”可粘贴一条分享链接，或从订阅中选择；`node add --file` 的 Mihomo 片段可使用 YAML 格式。
- **查看与编辑订阅的来源**：`cc-cluster sub show` 输出订阅地址或本地订阅的内容，`sub set` 更换地址，或替换、追加内容；网页中在“修改来源…”里直接编辑。
- **同机的节点与 IPv6 出口**：服务器为本机回环地址（`127.0.0.1`、`::1`、`localhost`）的节点，网关与测试容器改经宿主在出口网络上的地址连接；Docker Desktop 不支持这种连接，报错提示改填宿主的地址。出口探测与预期出口支持 IPv6。
- 修复：测试延迟时一条线路不返回，不再使全部结果丢失；端口转发的连接在应答传完后不再挂起；不在终端中运行时，`slot exec` 与带命令的 `enter` / `claude` 的退出码即槽内命令的退出码；在对话框中打开的对话框提交时，不再一并提交外层的表单。

升级：执行 `cc-cluster update`。镜像的内容与 v0.0.6 相同，无需更新镜像。定期测试默认开启，会使用各订阅节点少量的流量（每个节点每次约几 KB）；不需要时执行 `cc-cluster sub auto-test off`。

---

Node pool and scheduled tests, speed tests and exit pre-evaluation for subscription nodes, changing a slot's exit, editing nodes, and support for nodes on the same host and IPv6 exits.

- **Node pool**: a new 节点池 (node pool) page lists the nodes of all subscriptions. Filter them by subscription, region, exit IP and status (可用 usable, 不可用 unusable, 未测试 untested), see the delay, the time of the last test and the number of consecutive failures, and test nodes one at a time; click a node to open its details on the right.
- **Scheduled tests**: while `cc-cluster web` or `cc-cluster watch` is running, the delay of every node in each subscription is tested once an hour by default, at most one subscription per round; exit IPs are fetched at most once a day per node. Set the interval on the node pool or 系统 (system) page or with `cc-cluster sub auto-test`; `sub auto-test off` turns it off. For an unusable node the cause (timeout or connection failure) is recorded.
- **Speed tests and recommendation**: `sub test <subscription> --speed 5` measures the download speed of the 5 nodes with the lowest delay after testing delays; `sub nodes` and the subscriptions page rank nodes by delay and speed combined and mark the best one 推荐 (recommended). With `--landing`, the whole chain through the landing node is tested, for choosing a transit.
- **Exit IPs**: testing a subscription node's own delay also fetches its exit IP and country; the subscriptions and node pool pages show the exit IP instead of the server address.
- **Exit pre-evaluation**: evaluate a node's exit in a one-off container before using it, with `cc-cluster sub report <subscription> --name <node>` or 评估出口 (evaluate exit) on the subscriptions page and in node details; `node report` no longer needs a running slot. Nodes whose exit address is not fixed (it may change on every connection) are flagged; they cannot serve as a slot's exit, and starting such a slot fails with 出口地址不固定 (exit address not fixed).
- **Change a slot's exit**: a slot's exit can be switched between an added landing node and a node from a subscription, with `slot set <slot> --landing <landing>` or `--sub subscription:node`, or 更换出口 (change exit) on the slots page. `slot add --sub` creates a slot that exits through a subscription node, and `--gateway` may be left out (no transit); `--direct`, the old spelling of `--sub`, still works.
- **Edit nodes**: `cc-cluster node set` or 修改… (edit) in node details changes the connection, first-hop address, time zone, language and expected exit. When a landing node's connection changes, the slots using it are disconnected first and restored once their exit is verified to be the same as before; the same applies when a subscription refresh changes a node in use.
- **Test transits**: `cc-cluster node test --landing <landing>` tests added transits through a landing node; the 新建网关 (new gateway) and 更换中转 (change transit) dialogs test added transits and subscription nodes through a landing node, and can add a transit from a subscription and set backups on the spot.
- **Add nodes**: the 添加节点 (add node) dialog accepts a share link or a node picked from a subscription; the Mihomo snippet for `node add --file` may be written in YAML.
- **View and edit subscription sources**: `cc-cluster sub show` prints a subscription's URL or the content of a local subscription, and `sub set` replaces the URL or replaces or appends to the content; in the web UI, edit it directly under 修改来源… (edit source).
- **Nodes on the same host and IPv6 exits**: for nodes whose server is a loopback address (`127.0.0.1`, `::1`, `localhost`), the gateway and test containers connect through the host's address on the egress network instead. Docker Desktop does not support this, and the error asks you to enter the host's address. Exit probes and expected exits accept IPv6.
- Fixes: one line that never answers no longer loses all delay results; port-forwarded connections no longer hang after the response is complete; when not run in a terminal, `slot exec` and `enter` / `claude` with a command exit with the command's exit code; submitting a dialog opened from another dialog no longer submits the outer form as well.

To upgrade: run `cc-cluster update`. The images are identical to v0.0.6, so there is no need to update them. Scheduled tests are on by default and use a little of each subscription node's traffic (a few KB per node per test); turn them off with `cc-cluster sub auto-test off` if you don't need them.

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
