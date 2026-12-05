# cc-cluster

[![检查](https://github.com/sheyestherrr/cc-cluster/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/sheyestherrr/cc-cluster/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/sheyestherrr/cc-cluster?include_prereleases)](https://github.com/sheyestherrr/cc-cluster/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

中文 | [English](README.en.md)

在一台机器上为 Claude Code 运行多个相互独立的“工作槽位”：每个槽位是一个 Docker 容器，有独立的 HOME、用户名、hostname、machine-id 和一个**固定的代理出口**，通过本机的网页界面管理。

![总览看板](docs/images/overview.png)

- **默认无网络。** 槽位的容器以 `--network none` 启动，全部流量由网关容器透明转发至该槽位绑定的出口。网关、核心或链路发生故障时，槽位断网，不会改为直连。
- **容器内没有代理的痕迹。** 没有 `HTTPS_PROXY` 等变量，没有 TUN 网卡；不读取代理变量的程序同样被接管。
- **只需要 Docker。** 不修改宿主的 iptables / nft，不依赖特定的内核版本，docker 组中的普通用户即可使用。
- **常用命令只有两个。** `cc-cluster web` 启动网页界面，用于配置；在项目目录中执行 `cc-cluster`，选择槽位后进入。完整的命令行用于脚本、agent 和无浏览器的环境。

> Docker 共享宿主内核。独立的配置与资源限额不等于物理机级的隔离，也不能保证账号之间不被关联；请自行评估是否满足需求。

## 目录

- [安装](#安装)
- [开始使用](#开始使用)
- [界面一览](#界面一览)
- [工作原理](#工作原理)
- [文档](#文档)
- [注意事项](#注意事项)
- [许可与致谢](#许可与致谢)

## 安装

**要求**：Linux、Docker（当前用户可直接运行 `docker`）。

```sh
curl -fsSL https://raw.githubusercontent.com/sheyestherrr/cc-cluster/master/scripts/install.sh | sh
```

脚本下载对应平台的 `cc-cluster` 到 `~/.local/bin`（验证校验和），拉取网关与 worker 两个镜像，并初始化数据目录 `~/.cc-cluster`。不需要 root，不修改系统设置；数据目录已存在时只更新二进制，不修改数据目录。可先[查看脚本内容](scripts/install.sh)。请以能直接运行 docker 的普通用户安装和运行：槽位以运行 cc-cluster 的用户的身份运行，以 root 运行时无法创建槽位。

脚本最后为当前 shell 启用[命令补全](docs/cli.md#命令补全)；需要修改 shell 的启动文件（例如 `~/.zshrc`，或将 `~/.local/bin` 加入 `PATH`）时，先列出要加入的内容并询问。之后也可执行 `cc-cluster completion install` 启用。

安装后检查本机的运行环境（不访问外部地址）：

```sh
cc-cluster doctor
```

<details>
<summary>安装选项与手动安装</summary>

脚本支持以下环境变量：

| 变量 | 作用 | 默认值 |
| --- | --- | --- |
| `CC_CLUSTER_VERSION` | 安装的版本，如 `v0.0.1` | 最新正式版 |
| `CC_CLUSTER_BIN_DIR` | 二进制的安装目录 | `~/.local/bin` |
| `CC_CLUSTER_DATA` | 数据目录 | `~/.cc-cluster` |
| `CC_CLUSTER_NO_INIT` | 设为 `1` 时不初始化数据目录 | |
| `CC_CLUSTER_NO_COMPLETION` | 设为 `1` 时不启用命令补全，也不修改 shell 的启动文件 | |

手动安装的步骤相同：

```sh
# 以 Linux amd64 为例；Releases 中另有 arm64 与 macOS 的安装包。
# V 取最新正式版的版本号；安装其他版本时改为 V=vX.Y.Z
V=$(curl -fsSL -o /dev/null -w '%{url_effective}' https://github.com/sheyestherrr/cc-cluster/releases/latest); V=${V##*/}
curl -LO https://github.com/sheyestherrr/cc-cluster/releases/download/$V/cc-cluster_${V}_linux_amd64.tar.gz
curl -LO https://github.com/sheyestherrr/cc-cluster/releases/download/$V/SHA256SUMS
sha256sum --check --ignore-missing SHA256SUMS
tar -xzf cc-cluster_${V}_linux_amd64.tar.gz
install -m 0755 cc-cluster_${V}_linux_amd64/cc-cluster ~/.local/bin/

docker pull ghcr.io/sheyestherrr/cc-cluster-gateway:$V
docker pull ghcr.io/sheyestherrr/cc-cluster-worker:$V

cc-cluster init \
  --gateway-image ghcr.io/sheyestherrr/cc-cluster-gateway:$V \
  --worker-image ghcr.io/sheyestherrr/cc-cluster-worker:$V

cc-cluster completion install    # 启用命令补全（可选）
```

各版本的变更见 [CHANGELOG.md](CHANGELOG.md)。

</details>

**数据目录**保存槽位的 HOME、身份与节点配置，默认为 `~/.cc-cluster`；可用环境变量 `CC_CLUSTER_DATA` 或参数 `--data-dir` 指定其他目录。备份，或迁移到其他目录、其他机器时，用 `cc-cluster export` 导出为一个文件（网页界面中为“系统”页的“备份与迁移”），再用 `cc-cluster import` 恢复，见[命令行文档](docs/cli.md#备份与迁移)。

**升级**：执行 `cc-cluster update`。它下载新版本并验证校验和，然后只替换 `cc-cluster` 二进制文件：槽位、节点、订阅与设置不变，运行中的容器不受影响，后台运行的网页界面自动重启为新版本。网页侧栏左上角显示当前版本，有新版本时版本号旁出现提示点；点击版本号可查看最新版本与更新说明。`cc-cluster update --check` 仅检查，不安装。各版本的变更见 [CHANGELOG.md](CHANGELOG.md)。

镜像默认不随 `cc-cluster` 更新，现有镜像可继续使用。镜像只在其内容有改动的版本中更新；镜像设置比新的 `cc-cluster` 使用的镜像旧时，更新后给出提示。需要更新镜像时执行 `cc-cluster update --images`：先拉取新版本的镜像，成功后再修改镜像设置。此后运行中的槽位显示“配置待应用”，其持续检测暂停；在网页中将网关停止后重新启动，并对槽位执行“重建 worker”后生效（HOME 与身份保留）。建议在槽位空闲时进行。

v0.0.2 及更早的版本没有 `update` 命令，请重新运行安装命令完成升级（只更新二进制，不修改镜像设置），之后使用 `cc-cluster update`。

## 开始使用

### 1. 在网页界面中配置

```sh
cc-cluster web
```

该命令在后台启动网页界面，并输出带访问令牌的本机地址，请在浏览器中打开。

- **重复执行**不会启动第二个实例，只再次输出同一地址。停止：`cc-cluster web stop`。
- **令牌固定不变**：用带令牌的地址打开一次后，同一浏览器可直接访问 `http://127.0.0.1:7878`。
- **只监听 `127.0.0.1`**：从其他机器访问时，先建立 SSH 端口转发：`ssh -L 7878:127.0.0.1:7878 <主机>`。
- **端口**默认为 7878；被占用时（例如同一台机器上的其他用户也在使用）自动改用后面的空闲端口，以输出的地址为准。
- 网页界面运行期间还执行持续检测、记录流量并定时刷新订阅，建议保持运行。机器重启后需重新执行（进入槽位时也会自动启动）；需要开机自动运行时执行 `cc-cluster service install`，“系统”页的“开机自动运行”显示是否已设置。

第一次打开时，总览页顶部的“开始使用”按顺序列出三步：添加出口、新建槽位、打开终端，各步的按钮直接打开对应的对话框；三步完成（有槽位已安装 Claude Code）或选择“不再显示”后不再出现。

在界面中完成以下四步，即可得到一个可用的槽位：

1. **节点与网关 → 添加节点**：添加落地，即槽位的出口。节点可手动填写 SOCKS5 或 HTTP 代理，也可粘贴分享链接、从订阅中选择或粘贴 Mihomo 片段。
2. **订阅管理 → 添加订阅**（可选）：填写订阅地址，或粘贴分享链接，并测试延迟与速度。不使用中转时可跳过。
3. **节点与网关 → 新建网关**（可选）：选择中转（可在对话框中从订阅添加，并设置备用中转；可经落地测试各中转整条线路的延迟与速度）。不使用中转时可跳过，新建槽位时选择“不经中转”即可，所需的网关自动创建。
4. **槽位 → 新建槽位 → 创建并启动**：选择出口（已添加的落地，或订阅中的节点）与线路（不经中转，或经某个网关的中转），可就地评估出口。启动时探测链路与出口，通过后才接线；卡片上显示的出口地址应为所选出口的地址。只想保存配置时选“仅创建”，之后在槽位上点击“启动”。

没有落地时，可在新建槽位时以订阅中的一个节点为出口。该节点登记为该槽位专用，槽位改用其他出口或被删除时一并删除；需要多个槽位共用同一出口时，先将其添加为落地。

新建与已有槽位设置相近的槽位时，在该槽位的卡片菜单中选择“以此为模板新建…”：对话框中预先填入它的项目目录、线路、资源上限、.git 只读与宿主桥接等设置；名称与出口需重新选择，身份（用户名、主机名、MAC 等）重新生成。

“槽位”页页头的“批量操作”菜单（…）中可全部启动已停止的槽位，或全部停止运行中的槽位：逐个进行，某个失败时继续处理其余的；停止前的确认列出各槽位将中断的会话。手动断网的槽位须先解除，不在“全部启动”之内。

### 2. 在终端中使用

在本机终端中，于项目目录执行 `cc-cluster`（也可在网页界面的“终端”页中使用，见[界面一览](#界面一览)）：

```console
$ cd ~/projects/shop
$ cc-cluster
当前目录 /home/you/projects/shop

  1)  work      已接线  日本 东京      主力，上次使用
  2)  research  已接线  美国 洛杉矶
  3)  spare     已停止  落地 home-gb   选择后先启动
  w)  网页界面（管理槽位、节点、订阅）
  q)  退出

请选择 [1]:
进入方式：1) Claude  2) 终端 [1]:
```

每个目录上次的选择会被保存，下次按两次回车即可进入。首次在槽位中启动 Claude Code 时询问是否安装。

关闭终端时，槽内由它启动的程序随之结束。要让 Claude Code 在关闭终端后继续运行，在 Claude Code 中按 `←` 或输入 `/bg`，将会话转入后台；再次在该目录进入时，可选择附加到它。槽位详情的“运维”页签列出各后台会话的任务与最新结果，可停止运行中的会话，或将已结束的从列表中移除；对话记录均保留，可用 `/resume` 继续。

槽内的路径与宿主相同，`~` 下另有同名的快捷方式（挂载 `/home/you/project` 后，槽内可用 `cd ~/project` 进入）；当前目录不在挂载范围内时询问是否挂载。主目录不能整个挂载，请挂载具体的项目目录。

以上各步均有对应的命令（例如 `cc-cluster claude work` 直接进入槽位 work），可用于脚本和 agent，见[命令行文档](docs/cli.md)。

## 界面一览

**槽位**：每个槽位一张卡片，显示状态、出口与当前速率。

![槽位](docs/images/slots.png)

**槽位详情**：流量趋势、当前连接与访问过的目标。只显示连接层的信息（域名、端口、流量），不包含 HTTPS 的内容。槽位运行时，页头在实时流量下方显示 worker 的 CPU 与内存占用（每 5 秒更新，内存不含可回收的文件缓存）。“更换出口”（卡片菜单，详情的“概况”与“运维”页签）用于更换出口（落地或订阅中的节点）与线路，两种出口可以互换，无需先停止或断网：保存后槽位自动撤线，执行“重新探测并接线”并通过出口核对后恢复。“环境与挂载”页签中可修改资源上限、时区等其余配置并增删挂载的目录，重新接线后生效。

![槽位的流量与连接](docs/images/slot-traffic.png)

**终端**：在已就绪的槽位中运行 Claude Code 或 shell（槽位卡片的菜单或详情中的“打开终端”，或“终端”页），可同时打开多个，以页签切换；该目录有后台会话时，可选择附加到其中一个。槽内尚未安装 Claude Code 时，选择安装方式后先在终端中安装。页签栏右侧可在输出中搜索（Ctrl+Shift+F）、调整字号（保存在浏览器中），或进入专注模式（Ctrl+Shift+Enter），使终端铺满窗口。“上传文件”（也可将文件拖入终端，或在终端中粘贴截图）将文件写入槽位 HOME 下的 `~/uploads/`，完成后把路径粘贴进终端，Claude Code 据此读取图片或文件；单个文件最大 100 MB，重名时在名称后加序号，上传的文件不会自动删除。终端由网页界面持有：关闭页面、页面隐藏或网络中断时，其中的程序继续运行，重新打开后显示这期间的输出（较多时显示最近的 512 KB）。在网页中关闭终端时，其中的程序随之结束，与关闭本机终端相同。网页界面停止或更新后重启时，程序由槽内的 dtach 继续运行，网页界面再次启动后重新连接；画面由程序重绘，此前的输出不再显示。worker 的镜像中没有 dtach（自定义镜像，或尚未更新的旧镜像）时，程序随网页界面停止而结束；要保留 Claude Code 的会话，先在其中按 `←` 或输入 `/bg` 转入后台。

**节点与网关**：落地显示出口所在地与第三方对该 IP 的评估。节点菜单中的“修改…”用于修改连接、时区与预期出口：落地换密码等修改保存后，使用它的槽位先撤线再重新核对，出口不变则自动恢复。

![节点与网关](docs/images/network.png)

**订阅管理**：远程订阅或粘贴的分享链接，以表格列出来源的域名、自动刷新的间隔、可用节点数、状态与上次更新的时间。点击订阅查看其中的节点；“编辑”在右侧面板中修改备注、来源与自动刷新，来源显示现有的地址或内容，可直接编辑。停用的订阅不自动刷新、不参加定期测试，节点不出现在节点池中，仍可手动刷新与测试。在订阅的节点列表中可按地区与协议筛选，测试延迟与下载速度并按综合推荐排序，将选中的节点添加为中转或落地。测试延迟时同时取得各节点的出口 IP 与所在地，表中显示出口 IP，服务器地址见悬停提示。选择中转时先指定落地，测试的是“节点 → 落地”的整条链路。测试速度时每个节点最多下载 50 MB，规则与限制见[命令行文档](docs/cli.md#测试延迟与速度)。

![订阅管理](docs/images/subscription.png)

**节点池**：全部订阅中的节点在一张表中，显示出口 IP、地区、延迟、速度、上次测试时间、连续失败次数与状态（可用、不可用、未测试），可按订阅、地区、协议、出口 IP 与状态筛选，按延迟或速度排序。“测试速度”测试当前筛选结果中延迟最低的至多 10 个可用节点的速度，每个节点最多下载 50 MB，开始前确认。点击节点打开详情，可单独测试延迟或速度、评估出口，或添加为节点。网页界面或 `cc-cluster watch` 运行期间，默认每小时定期测试一次各订阅全部节点的延迟，出口 IP 每个节点每天至多取一次；间隔可在本页或“系统”页修改，也可关闭。定期测试经各节点访问测试地址，计入节点的流量。

![节点池](docs/images/pool.png)

截图中为演示数据。需要较新的浏览器（Chrome 111、Firefox 128、Safari 16.4 及以上）。

## 工作原理

```
 槽位 work    （没有网络）──┐
 槽位 research（没有网络）──┼─ veth ─▶ 网关容器（Mihomo TUN）─▶ 中转（可选）─▶ 落地 ─▶ 互联网
 槽位 frontend（没有网络）──┘            按来源地址选出口                    每个槽位各自的出口
```

| 术语 | 含义 |
| --- | --- |
| **槽位**（slot） | 一个工作环境：worker 容器及其 HOME、身份与出口 |
| **落地**（landing） | 自己添加的出口节点，目标网站看到的是它的地址；通常是自有的固定 IP 代理。槽位的出口也可以是订阅中的节点 |
| **中转**（transit） | 多个槽位共用的第一跳，通常取自订阅；可选 |
| **网关**（gateway） | 为槽位转发流量的容器，可由多个槽位共用 |
| **线路** | 槽位到出口经过的路径：不经中转，或经某个网关的中转 |

出口不会自行变更：落地无法连接时槽位断网，不会改由中转直接出站；持续检测发现出口地址变更时，将该槽位断网并保持；宿主重启后自动恢复时出口与上次不同，也不接线。

需要确认隔离是否生效时，在槽位详情的“概况”页签中点击“运行自检”（命令行为 `cc-cluster slot check <槽位>`）：在 worker 的位置逐项检查网卡与路由、路由只进核心、私网与宿主、UDP、DNS、IPv6、出口、时区与语言，每项给出通过、未通过或未验证，以及依据。槽位接线后，网页界面运行期间会在后台自动自检一次，有未通过的项时在槽位卡片与总览的“需要关注”中标出；可在“系统”页关闭（命令行为 `cc-cluster auto-check off`）。

## 文档

| 文档 | 内容 |
| --- | --- |
| [命令行](docs/cli.md) | 全部命令：快速开始、订阅、日常使用、出口的两种来源、备用中转、流量与连接、备份与迁移、名称与备注 |
| [宿主 tmux 桥接](docs/tmux-bridge.md) | 使槽内的 Claude Code 可操作宿主上的程序（可选；权限分为只读、执行前确认与完全开放） |
| [通知](docs/notify.md) | 出口变更、槽位无法连接、后台会话等待确认等情况发生时发送通知：Webhook、Telegram、Bark、ntfy、企业微信、飞书、钉钉（可选） |
| [架构说明](ARCHITECTURE.md) | 接线、路由、故障时的行为等原理 |
| [从源码构建与开发](docs/development.md) | 构建、测试、目录结构、分支约定 |

## 注意事项

- **重启后需重新接线。** worker 或网关容器重启后不会自动接线，在此之前该槽位无网络。宿主或 Docker 重启后，执行 `cc-cluster up`（或在“槽位”页点击“恢复接线”）重新启动此前已就绪的槽位；手动停止或手动断网的不在其内。执行 `cc-cluster service install` 后，开机时自动运行网页界面并恢复槽位，见[命令行文档](docs/cli.md)。
- **只代理 TCP 与 DNS。** 不支持 UDP 与 ping。
- **槽内的端口从宿主无法直接访问。** 需要在浏览器中打开槽内的开发服务器，或完成回调到 `localhost` 的登录时，在槽位详情的“运维”页签开启端口转发，或执行 `cc-cluster forward <槽位> <端口>`。
- **时区。** 落地未设置时区时，首次启动按出口所在地设置，之后不再自动变更；无法探测时暂用 `America/Los_Angeles` 并给出提醒。也可为落地或槽位指定时区。
- **域名解析在落地一侧。** 槽内解析域名得到的是 `100.64.0.0/10` 中的映射地址，实际的解析由落地完成，外部看到的解析器位于落地所在地。
- **出口评估。** 启动槽位时经该槽位的链路向第三方接口查询一次出口 IP 的评估（机房、代理、滥用标记），仅用于展示，查询失败不影响使用。选用之前也可评估：在落地的详情页，或订阅页节点的“更多”菜单中选择“评估出口”，由本机经一次性容器连接该节点查询，同一出口 IP 的结果保存 24 小时，添加为落地后沿用。评估结果来自各第三方数据库，不代表任何具体服务的判断。可在“系统”页关闭启动槽位时的自动查询。
- **一个落地最多同时供 5 个槽位使用。**
- **共用网关的槽位同时受影响。** 网关的核心崩溃时，该网关上的槽位同时断网；监督脚本重启核心后自动恢复。
- **历史仅在后台服务运行期间记录。** 流量曲线、检测时间线与连接记录在网页界面（`cc-cluster web`，默认在后台运行）或 `cc-cluster watch` 运行期间记录，保存在数据目录的 `history/` 下，保留 30 天；其中包含各槽位访问过的域名，不需要保留时可删除该目录。
- **出口变更等情况可发送通知。** 默认仅在网页中显示；在“系统”页添加通知渠道后，出口变更、槽位无法连接、订阅刷新失败、Claude Code 的后台会话等待确认、完成或失败等情况发生时发送通知，见[通知](docs/notify.md)。
- **Claude Code 安装在槽位的 HOME 中**，随 HOME 保留；安装与更新的访问均经该槽位的出口发出。
- **登录在浏览器中完成。** 在槽内登录 Claude Code 时，授权步骤在打开链接的浏览器中完成，使用该浏览器所在机器的网络，不经过槽位的出口；此后 Claude Code 自身的访问均经该槽位的出口发出。
- **硬件信息。** 槽内没有 `/.dockerenv`，DMI 默认屏蔽为空；新建槽位时可另行覆盖机型以及 `/proc` 中的 CPU、内存显示（`/proc/stat` 仍为宿主的核数）。
- **docker 组的权限相当于宿主的 root。** 能直接运行 docker 的用户可以启动挂载宿主任意目录的容器，以 root 身份读写宿主。cc-cluster 需要这一权限；请只将可信的用户加入 docker 组。
- **读写挂载的项目可被用来在宿主上执行代码。** 槽内可以改写挂载的项目中的 `.git/hooks`、`.git/config`，之后在宿主上对该项目执行 `git` 命令时，其中的命令以宿主用户的权限运行；`Makefile`、`package.json` 中的脚本、`.envrc` 与编辑器的任务配置同理。新建槽位或修改配置时可开启“.git 只读”（命令行为 `--git-readonly`），代价是槽内无法提交，见[命令行文档](docs/cli.md)；其余文件在宿主上运行或加载前请检查槽内的改动。
- **凭据。** 节点密码保存后不再显示；订阅地址与本地订阅的内容仅在修改订阅来源时显示（命令行为 `sub show`）。命令行从文件读取凭据，不出现在参数中。数据目录的权限为 0700，其中包含这些凭据，请妥善备份与保管。
- **已验证的环境。** 已在 RHEL 8.6 与 Ubuntu 上使用真实的订阅与家宽落地实际运行，包括在槽内安装 Claude Code、登录账号后日常使用以及宿主 tmux 桥接。macOS 的二进制仅确认可以编译，未实际运行；启用 SELinux 容器标签的宿主未经测试。每次推送均在 GitHub Actions 上运行单元测试和仅使用模拟节点的端到端测试。

## 许可与致谢

本项目以 [MIT 许可](LICENSE)发布。

- 特别感谢 [Resin](https://github.com/Resinat/Resin)（MIT）：网页界面的版面、配色、字体和样式取自它的前端，总览、卡片加详情页、订阅与节点表都是照它的做法安排的；分享链接的解析也改写自它的订阅解析器。取用的文件、改动和许可全文见 [web/NOTICE.md](web/NOTICE.md) 与 [internal/subscription/NOTICE.md](internal/subscription/NOTICE.md)。
- 前端的构建配置和几个基础组件的行为沿用自 [Claude-Hydra](https://github.com/jin-yu-liu/Claude-Hydra)（MIT），界面最初的骨架和订阅导入的做法也参考了它，见 [web/NOTICE.md](web/NOTICE.md)。
- 国旗图形来自 [country-flag-icons](https://gitlab.com/catamphetamine/country-flag-icons)（MIT），图表用 [recharts](https://github.com/recharts/recharts)（MIT），字体是 Sora 与 Manrope（SIL OFL 1.1）。
- 网关核心是 [Mihomo](https://github.com/MetaCubeX/mihomo)。
- 宿主桥接使用 [tmux-mcp](https://github.com/bnomei/tmux-mcp)（MIT），由 worker 镜像经 npm 安装；镜像里的 [tmux](https://github.com/tmux/tmux)（ISC）来自发行版的软件包，本机构建时改为从官方源码包编译。本仓库不含它们的代码。
- 默认 worker 镜像的软件包选择参考了 Claude Code 官方的开发容器，Dockerfile 为重新编写。

发布包的 `licenses/` 目录里附有随二进制分发的第三方代码的许可说明。
