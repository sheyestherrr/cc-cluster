# 命令行

网页界面的全部功能均可通过命令行完成；进入槽位只能在命令行中进行。各命令与子命令均可加 `-h` 查看全部参数。按 Tab 可补全命令、参数与槽位等对象的名称，见[命令补全](#命令补全)。

数据目录默认为 `~/.cc-cluster`，可用环境变量 `CC_CLUSTER_DATA` 或参数 `--data-dir 目录` 指定其他目录。

- [快速开始](#快速开始)
- [订阅](#订阅)
- [日常使用](#日常使用)
- [出口的两种来源](#出口的两种来源)
- [命令速查](#命令速查)
- [命令补全](#命令补全)
- [备份与迁移](#备份与迁移)
- [名称与备注](#名称与备注)

## 快速开始

以下假设已有一个落地（SOCKS5 或 HTTP 代理）和一份订阅（Clash 格式或通用的 base64 订阅）。没有落地时见[出口的两种来源](#出口的两种来源)；没有订阅时可不使用中转。

```sh
# 1. 添加落地。密码保存在文件中，不出现在命令行参数中
cc-cluster node add home-jp --role landing --type socks5 \
    --server 198.51.100.20 --port 1080 --username u --password-file ./pw.txt

# 2. 导入订阅，选择一个可连通落地的节点作为中转
cc-cluster sub add air --url-file ./sub.url            # 订阅地址同样保存在文件中
cc-cluster sub test air --landing home-jp --speed 5    # 经落地测试整条链路，并测试延迟最低的 5 个节点的速度
cc-cluster node add hk --role transit --sub air --landing home-jp   # 自动选用可连通落地、综合推荐的节点

# 3. 创建网关与槽位
cc-cluster gateway add main --transit hk
cc-cluster slot add work --gateway main --landing home-jp --memory 8g --cpus 4

# 4. 启动：应用网关配置 → 检查链路 → 探测出口 → 启动 worker → 接线 → 在 worker 侧复测出口
cc-cluster slot up work
cc-cluster status

# 5. 在项目目录中进入槽位
cd ~/projects/foo
cc-cluster claude work         # 首次使用时询问是否在槽内安装 Claude Code
```

`slot up` 输出的出口地址应为落地的地址。两次探测结果不一致，或与落地设置的预期出口不符时，槽位不会接线。

**不使用中转**：`slot add` 不指定 `--gateway`，槽位经不带中转的网关 `direct` 直连出口；该网关不存在时自动创建。也可以手动创建不带中转的网关：`cc-cluster gateway add solo`（不带 `--transit`）。已有的网关可用 `gateway unset-transit` 去掉中转，见下文的“加上或去掉中转”。

**其他协议的节点**：`node add … --file 片段.yaml`，内容为一个代理的 Mihomo 片段（JSON 或 YAML），可从 Mihomo 配置的 `proxies` 列表中复制一项；`name` 与 `udp` 由管理器设置。网页的“添加节点”另可直接粘贴一条分享链接。

**与 cc-cluster 在同一台机器上的节点**：服务器可以写 `127.0.0.1` 或 `localhost`。网关与测试在容器中运行，此时经宿主在出口网络上的地址连接该节点，所以代理须监听所有地址（`0.0.0.0`），宿主的防火墙须允许来自 Docker 网络的连接。Docker Desktop 中不支持这种写法，请改填宿主的局域网地址。

**出口地址**：出口可以是 IPv4 或 IPv6，探测地址给出哪一种就记哪一种；`--expect-exit-ip` 两种都可以填写。

## 订阅

订阅提供一批节点；从中选择并添加的节点才供槽位使用。订阅有两种来源：

```sh
cc-cluster sub add air --url-file ./sub.url     # 远程订阅：提供地址，之后可刷新
cc-cluster sub add mine --file ./links.txt      # 本地订阅：直接提供内容；--file - 从标准输入读取

cc-cluster sub set air --every 12h              # 远程订阅每 12 小时自动刷新；--every off 关闭
cc-cluster sub show mine > ./links.txt          # 输出本地订阅的内容（远程订阅输出地址）
cc-cluster sub set mine --file ./links.txt      # 用修改后的内容替换全部内容
cc-cluster sub set mine --file ./more.txt --append    # 向本地订阅追加内容
cc-cluster sub set air --url-file ./new.url     # 更换地址；已添加的节点按名称或配置匹配后随之更新
cc-cluster sub disable air                      # 停用：不自动刷新、不参加定期测试，节点不出现在节点池中；sub enable 恢复
```

- 停用的订阅仍可手动刷新与测试，已从它添加的节点不受影响；`sub list` 的“状态”一栏标出已停用。网页的订阅列表中可直接切换“启用”，或在“编辑”面板中修改。
- 内容可以是 Clash（Mihomo）配置，也可以是每行一个的分享链接或其 base64 编码：`ss://`、`vmess://`、`vless://`、`trojan://`、`hysteria2://`、`socks5://`、`http(s)://`。无法识别的行将跳过，并给出行数；暂不支持 sing-box 的 JSON 配置。
- VLESS + REALITY 的服务端要求 X25519MLKEM768 时（Xray v26.9.9 及以上），在分享链接的 `#` 之前加上 `&support-x25519mlkem768=true`，`fp` 须为 `chrome`、`firefox`、`safari` 之一，或省略（等同 `chrome`），其他指纹不携带该算法。使用 Mihomo 配置或片段时，在 `reality-opts` 中设置 `support-x25519mlkem768: true`，并将 `client-fingerprint` 设为上述三种指纹之一。旧版服务端可能与该算法不兼容，因此默认不开启。
- 订阅地址与本地订阅的内容保存在数据目录中（权限 0600），不写入操作记录。`sub show` 将其输出到终端；网页在修改订阅来源时显示，可直接编辑。base64 编码的内容保存时已解码，显示为分享链接。
- 自动刷新在 `cc-cluster web` 或 `cc-cluster watch` 运行期间进行，随持续检测的周期执行；间隔最短 10 分钟。刷新失败时节点保持不变，原因显示在 `sub list` 的状态一栏。
- 订阅中的节点仅名称变更而配置未变时，取自该节点的节点随之改名；配置有变更的节点随之更新，正在使用时的处理与[修改节点](#修改节点)相同。

### 测试延迟与速度

只按延迟选择会选到慢的线路，因此另可测试下载速度，并按综合推荐排序：

```sh
cc-cluster sub test air                         # 测试全部节点的延迟
cc-cluster sub test air --speed 5               # 测试全部节点的延迟后，测试延迟最低的 5 个节点的速度
cc-cluster sub test air --name "香港 01"        # 只测试该节点的延迟与速度，可重复指定
cc-cluster sub test air --landing home-jp --speed 5   # 经落地测试整条链路：选择中转时使用
cc-cluster sub nodes air --landing home-jp      # 查看已保存的结果，按综合推荐排序
cc-cluster sub auto-test 6h                     # 每 6 小时定期测试一次各订阅全部节点的延迟；off 关闭，不带参数时显示当前设置
cc-cluster node test --landing home-jp --speed  # 经落地测试已添加的中转，再测试延迟最低的 5 个的速度
```

- **测试的对象是使用时的整条线路**：选择中转时经落地测试（节点 → 落地 → 测速地址），以订阅中的节点作为出口时测试节点自身。两种结果分别保存，订阅刷新后配置未变的节点保留结果。已添加的中转经落地的结果保存在中转节点上，落地或中转的配置变更后作废；`node test` 可用 `--transit` 只测指定的中转（可重复指定），`--gateway` 使用该网关的出口网络与连通性地址。网页的“新建网关”与“更换中转”对话框中可经落地同时测试已添加的中转与所选订阅中的节点。
- **定期测试**：`cc-cluster web` 或 `cc-cluster watch` 运行期间，按设置的间隔（默认 1 小时，最短 30 分钟）测试各订阅全部节点自身的延迟，每轮持续检测至多测试一个订阅，先测上次测试最早的；出口 IP 每个节点每天至多取一次。每个节点每次约几 KB，计入节点的流量，不需要时可用 `sub auto-test off` 关闭。定期测试失败时写入操作记录，成功时不写。每个节点记录上次测试的时间与连续失败的次数（可用时清零），不可用时记录原因（超时或连接失败）；网页的“节点池”页汇总全部订阅的节点。
- **延迟**：经线路向 `https://www.gstatic.com/generate_204`（`--url` 指定其他地址）连续请求两次，取第二次的耗时。第二次请求使用第一次建立的连接，耗时约为经整条线路的一个往返，不含连接节点与目标的过程；目标关闭了连接、第二次请求失败时，取第一次的耗时。每次显示最近一次的结果，不取平均。
- **速度**：下载测速文件，按首字节之后的时间计算，不含握手。每个节点最多下载 50 MB、最长 10 秒，逐个进行；一次最多测试 10 个节点，不提供全部节点的速度测试。
- **出口 IP**：测试节点自身时，经测通的节点各访问一次 `https://www.cloudflare.com/cdn-cgi/trace`，取得出口 IP（IPv4 或 IPv6）与所在国家，每个节点约几百字节；提示项不取。`sub test`、`sub nodes` 与网页的节点表显示出口 IP，而不是服务器地址（网页中服务器地址见悬停提示），出口所在国家显示在“地区”一栏。经落地测试时出口是落地的，不取。
- **测速地址**：默认为 Cloudflare（`https://speed.cloudflare.com/__down?bytes=50000000`），返回错误或无法连接时改用 CacheFly（`https://cachefly.cachefly.net/50mb.test`）重测一次；`--speed-url` 指定其他地址，指定后不再改用其他地址。两者均无法访问时显示“测速地址无法访问”，与速度慢分开显示。
- **综合推荐**：按估计耗时 = 4 × 延迟 + 1 MB ÷ 速度从小到大排序，最小者标为“推荐”；未测试速度的节点按延迟排在其后。4 个往返近似一次 TLS 连接加一次请求，1 MB 代表一次较大的响应：延迟相近时由速度决定，速度均足够时由延迟决定。`node add --sub` 未指定 `--name` 时选用推荐的中转，没有速度结果时选用延迟最低的。
- **限制**：结果只反映测试时本机经该线路到测速地址的情况，随时段变化；超过 24 小时的结果标为“结果较旧”。测速地址是第三方服务，经节点（或落地）的出口访问。备用中转的自动切换仍只看是否可用，不按速度切换。

### 出口预评估

选用节点作为出口之前，可先查看其出口 IP、时区与第三方评估：

```sh
cc-cluster sub report air --name "日本 01"      # 订阅中的节点：本机经一次性容器直连该节点
cc-cluster node report home-jp                  # 已添加的落地：无需先启动槽位
```

- 在一次性容器中经该节点访问出口探测地址，得到出口 IP、时区、国家与运营商，再经该出口查询两家第三方评估（与启动槽位时的出口评估相同）。不需要网关或槽位，测完即删除容器。
- 已添加的落地：使用该落地的槽位在运行时经其链路查询；否则用一次性容器，该落地被带中转的网关使用时先经该网关的主用中转，否则由本机直连。落地尚未设置时区时，按探测到的时区设置。
- 同时经该节点加载 3 次 hCaptcha 的脚本（`js.hcaptcha.com`），结果为正常、不稳定或无法加载。登录 claude.ai 的页面需要这个脚本，加载不到时登录失败。检查不访问 claude.ai，也不能预知登录时是否要求人机验证；只反映检查时的情况，时断时续的节点可能恰好全部成功。启动槽位时，同一出口 24 小时内全部成功过的不重复检查。
- 第三方评估按出口 IP 保存 24 小时（只取到一家时为 1 小时），期间同一 IP 不重复查询，启动槽位时也沿用。
- 订阅中的节点评估后 24 小时内添加为落地（含作为槽位的出口），沿用评估结果；未指定 `--tz` 时采用探测到的时区。
- 探测到出口后用同一探测地址再测两次。先后得到不同地址时，提示“出口地址不固定”，网页上标为“地址不固定”：这类节点每次连接可能换一个出口地址，无法保证槽内账号的出口 IP 一致，不适合作为槽位的出口。

## 日常使用

```sh
cc-cluster enter work [目录]       # 进入槽位的 shell；目录默认为当前目录，不在挂载范围内时询问是否挂载；当前目录不能挂载（例如主目录）时进入第一个挂载目录
cc-cluster claude work [目录]      # 同上，并直接启动 Claude Code
cc-cluster status                  # 网关与各槽位的状态
cc-cluster slot stop work          # 停止 worker，保留 HOME 与身份
cc-cluster slot up work            # 再次启动；worker 或网关重启后也需执行，以重新接线
cc-cluster up                      # 宿主或 Docker 重启后：重新启动此前已就绪的全部槽位
cc-cluster forward work 3000       # 将本机 127.0.0.1:3000 转发到槽内的 127.0.0.1:3000，按 Ctrl-C 停止；3000:8080 可另选宿主端口
cc-cluster slot sessions work      # 列出槽内的 Claude Code 会话：后台会话与交互式会话
cc-cluster slot set work --memory 8g --cpus 4     # 修改已有槽位的配置（限额、时区、镜像、出口、网关），slot up 后生效

cc-cluster slot hold work --reason "出口异常"     # 立即断网并保持
cc-cluster slot release work && cc-cluster slot up work

cc-cluster slot rm work            # 删除槽位；加 --purge 时同时删除 HOME 与身份
cc-cluster                         # 不带参数：列出槽位，选择后启动 Claude Code 或打开终端；保存每个目录上次的选择
cc-cluster panel                   # 交互式菜单
```

槽内的路径与宿主相同：在 `/data/projects/foo` 下进入，槽内的当前目录也是该路径。

**安装 Claude Code**：槽内尚未安装时，`enter`、`claude` 先询问是否安装，再选择安装方式：npm（默认，`npm install -g @anthropic-ai/claude-code`）或官方安装脚本（`curl -fsSL https://claude.ai/install.sh | bash`）。两种方式安装的是同一个程序，经该槽位的出口下载，装在槽位的 HOME 中（`~/.local/bin/claude`），之后由 Claude Code 自行更新。槽内的用户无权写入 `/usr/local`，用 npm 安装时先将槽内 npm 的全局安装目录设为 `~/.local`（写入槽位 HOME 中的 `.npmrc`），此后槽内的 `npm install -g` 也安装到这里。

**关闭终端与后台会话**：关闭终端（关闭窗口、SSH 断开）时，`enter`、`claude` 在槽内启动的程序随之结束，与普通终端相同；Claude Code 的对话记录保存在槽位的 HOME 中，可在 Claude Code 中用 `/resume` 继续。

- 要在关闭终端后继续运行，在 Claude Code 中于输入框为空时按 `←`，或输入 `/bg`，将当前会话转入后台；也可在槽内执行 `claude --bg "任务"` 直接启动后台会话。后台会话由 Claude Code 的后台服务运行，worker 停止前一直保留。
- 再次执行 `cc-cluster claude` 时，该目录有后台会话则先列出，可选择新建会话、附加到其中一个，或打开 agent view（`claude agents`）。也可直接附加：`cc-cluster claude <槽位> <目录> -- attach <ID>`。`slot sessions <槽位>` 列出槽内的后台会话与交互式会话及其 ID，后台会话附有最新结果（取自 Claude Code 的会话记录）。停止后台会话：`cc-cluster slot exec <槽位> -- claude stop <ID>`，对话记录保留，之后可再附加；把已结束的从列表中移除：`cc-cluster slot exec <槽位> -- claude rm <ID>`，对话记录保留，可用 `/resume` 继续。网页界面在槽位详情的“运维”页签中列出各会话的任务与最新结果，可停止运行中的会话、移除已结束的会话。
- 停止或重建 worker 会中断正在执行的后台会话与交互式会话，以及网页终端中的程序；有终端时，`slot stop`、`slot up --recreate` 与面板先列出将中断的会话并询问（网页终端中的 shell 从 worker 与本机运行的网页界面读取），网页界面在确认对话框中写明。worker 再次启动后，被中断的后台会话显示为失败，附加时从对话记录恢复。
- 网页界面的“终端”页中的终端由网页界面持有：关闭页面时其中的程序继续运行；在网页中关闭终端时，其中的程序随之结束，与关闭本机终端相同。网页界面停止或重启时，程序由槽内的 dtach 继续运行，网页界面再次启动后重新连接，画面由程序重绘，此前的输出不再显示；worker 的镜像中没有 dtach（自定义镜像，或尚未更新的旧镜像）时，程序随网页界面停止而结束。

**在脚本中执行**：不在终端中运行时（脚本、管道），`enter` / `claude` 带命令或参数执行（例如 `cc-cluster claude work -- -p "…"`）与 `slot exec` 的退出码即槽内命令的退出码，管理器不另外输出；管理器自身出错时退出码为 1（用法错误为 2），并在 stderr 输出“错误：…”。这些命令不设时限。

**持续检测**：`cc-cluster watch` 默认每 2 分钟检测一次各槽位的连通性与出口（`--interval` 可改）；出口地址变更时将该槽位断网并保持，需执行 `slot release` 后重新 `slot up`。运行期间同时按设置自动刷新订阅、定期测试订阅节点、在槽位接线后[自检](#槽内自检)，并每 30 秒读取各槽位后台会话的状态，用于[通知](notify.md)。网页界面运行期间自动进行，间隔由 `web --watch` 指定（0 表示不检测，也不读取后台会话的状态、不自动自检）；`watch --once` 仅检测一次。

**流量与连接**：`cc-cluster traffic` 列出各槽位的当前速率与最近 24 小时的流量；`cc-cluster traffic work` 列出该槽位的当前连接与这段时间内访问过的目标。

- 只显示连接层的信息：目标的域名与端口、上下行流量、时长。HTTPS 的路径与内容已加密，无法查看，也不做解密。
- 历史（每五分钟一段的流量、持续检测的结果、已结束的连接）在 `cc-cluster web` 或 `cc-cluster watch` 运行期间记录，保存在数据目录的 `history/` 下，保留 30 天。两者均未运行的时段没有记录。网页界面默认在后台运行；不使用网页界面时，请保持 `cc-cluster watch` 运行。
- 连接每十秒采样一次，持续时间更短的连接可能未被记录；流量取自网卡的计数，不受此影响。
- `history/` 中包含各槽位访问过的域名，文件仅当前用户可读；不需要保留时可删除该目录。

**备用中转**：主用中转不可用时，自动切换到预先指定的备用中转，出口不变。

```sh
cc-cluster gateway add main --transit hk --backup sg       # 创建时指定备用中转
cc-cluster gateway set-transit main sg hk                  # 在线更换：第一个为主用，其余为备用
```

`set-transit` 先验证每个中转均可连通该网关各槽位的落地，无法连通时不更换（`--skip-check` 跳过验证）。

**加上或去掉中转**：已有的网关可在有无中转之间切换，无需另建网关、迁移槽位，出口不变。

```sh
cc-cluster gateway set-transit solo hk        # 为不经中转的网关加上中转
cc-cluster gateway unset-transit main         # 去掉中转（连同备用中转），各槽位直连自己的出口
```

- `unset-transit` 先验证网关能否直连各槽位的落地，无法连接时不去掉（`--skip-check` 跳过验证）：有的落地只接受来自中转的连接。
- 网关运行时立即生效，并重新核对已接线槽位的出口。
- 网关上的槽位使用多个不同的出口时，不经中转后槽内 TXT、SRV 等类型的域名查询失败，按域名访问不受影响。
- 不经中转的槽位所用的网关（`direct`、`direct-2` 等）不能加中转；槽位需要经中转时，用 `slot set <槽位> --gateway <网关>` 改用带中转的网关。

### 槽内自检

`cc-cluster slot check <槽位>` 在 worker 的位置逐项检查隔离与出口，约需 5～15 秒；网页界面中为槽位详情“概况”页签的“运行自检”。槽位须已就绪。只检查，不改变槽位的状态：有未通过的项时，是否断网（`slot hold`）由使用者决定。

槽位接线后，`cc-cluster web` 或 `cc-cluster watch` 运行期间会在后台自动自检一次（约 15 秒内开始），操作记录中注明“接线后自动运行”；网页界面在槽位卡片与总览上标出未通过的项。`auto-check off` 关闭，`auto-check on` 开启（默认开启）；网页界面中为“系统”页的“槽位接线后自动自检”。网页界面以 `--watch 0` 运行时不自动自检，“系统”页注明这一点并给出改为进行的命令。

每项的结果为通过、未通过或未验证（未取得足以判断的证据）；有未通过的项时退出码为 1。

| 项 | 检查的内容 |
| --- | --- |
| 网卡与路由 | 除回环外只有接到网关的 `eth0`，默认路由经网关 |
| 路由只进核心 | 在网关中用 `ip route get` 询问内核：从该槽位的网卡进入、发往公网、宿主、常见的局域网地址、云主机元数据服务（`169.254.169.254`）与同一网关上其他槽位的包，均只进入核心的 TUN 网卡 |
| 私网与宿主 | 从 worker 连接上述地址的 80 端口，均未得到应答 |
| UDP | 向公网的 NTP 服务器（`162.159.200.1`）发出的 UDP 未收到应答 |
| DNS | 系统解析与直接查询 `8.8.8.8`、`223.5.5.5` 均只得到 `100.64.0.0/10` 中的映射地址，查询未到达外部 |
| IPv6 | 已关闭，没有 IPv6 地址 |
| 出口 | 经 worker 的网络探测到的出口与启动时核对的相同 |
| 时区与语言 | worker 当前的时区偏移与出口所在地的时区相同；同时列出 `TZ` 与 `LANG` |

- 出口一项经该槽位的出口访问探测地址，与启动槽位时相同。其余各项发出的请求应由网关的核心拦截或直接应答，不离开网关；离开了即为未通过。
- 最近一次的结果保存在数据目录中，重新启动槽位（重新接线）后清除。

### 修改节点

```sh
cc-cluster node set home-jp --password-file ./new-pw.txt          # 落地换密码：只改这一项，其余沿用
cc-cluster node set home-jp --server 198.51.100.21 --expect-exit-ip 198.51.100.21
cc-cluster node set hk --sub air --name "节点名"                   # 改为订阅中的另一个节点
cc-cluster node set home-jp --tz Asia/Tokyo
```

- 可修改连接、首跳地址（`--connect-ipv4`）、时区、语言与预期出口。连接可整体替换（`--sub` 与 `--name`、`--file`），也可只改 `--type`、`--server`、`--port`、`--username`、`--password-file` 中给出的项。名称不能修改，备注用 `node note` 修改；角色只在节点未被使用时可以修改。
- 落地的连接改变时，使用它的槽位先撤线再保存；之后已就绪的槽位重新接线并核对出口，出口与之前相同则恢复，不同则保持撤线，确认使用新的出口后执行 `slot up`。
- 中转的连接改变时，先验证它可连通各网关上槽位的落地，无法连通时不修改（`--skip-check` 跳过验证）；保存后运行中的网关重新应用配置，已就绪的槽位重新核对出口。
- 只改时区、语言或预期出口时，使用该落地的槽位在 `slot up` 后生效；提示 worker 与当前配置不一致时加 `--recreate`。
- 取自订阅的节点改用 `--file` 或手动填写的连接后，不再随订阅刷新。槽位专用的出口节点 `<槽位>-exit` 的连接与角色随槽位的出口设置，用 `slot set <槽位> --sub 订阅:节点名` 更换。

## 出口的两种来源

槽位的出口是已添加的落地（`--landing`），或订阅中的一个节点（`--sub 订阅:节点名`）；线路由网关决定（`--gateway`，未指定时不经中转）。两者可以任意组合，规则不同，目的均为避免出口自行变更：

| | 落地 | 订阅中的节点 |
| --- | --- | --- |
| 出口地址 | 落地的地址 | 选定的节点，通常多人共用 |
| 登记方式 | 先用 `node add` 添加，可供多个槽位使用 | 登记为该槽位专用的出口节点 `<槽位>-exit`；槽位改用其他出口或被删除时一并删除 |
| 落地 / 节点无法连接 | **断网**，不会改由中转直接出站 | **断网** |
| 自动切换 | 仅在指定的备用**中转**之间切换，出口不变 | 不切换节点；更换节点用 `slot set <槽位> --sub 订阅:节点名` |
| 出口地址变更 | 持续检测发现后自动断网并保持 | 同左 |

以订阅中的节点为出口：

```sh
cc-cluster sub nodes air                                   # 查看订阅中的节点，按综合推荐排序
cc-cluster slot add research --sub "air:节点名" && cc-cluster slot up research
```

多个槽位选择同一个订阅节点时，各自登记一份，出口地址相同，按同一出口计入接线上限；需要多个槽位长期共用时，用 `node add --sub` 添加为落地后以 `--landing` 选用。`--direct` 是 `--sub` 的旧写法，仍可使用。

出口地址不固定的节点（每次连接可能换一个出口地址）不能作为槽位的出口：启动时 worker 侧与链路探测到的出口不同即撤线；链路复测的地址也在变化时，报错为“出口地址不固定”，需更换出口。选用前可用 `sub report` 查看，见[出口预评估](#出口预评估)。

## 命令速查

| 命令 | 作用 |
| --- | --- |
| `init` / `doctor` / `version` | 初始化数据目录 / 检查运行环境 / 显示版本 |
| `sub add\|list\|nodes\|note\|show\|set\|enable\|disable\|test\|auto-test\|report\|refresh\|rm` | 订阅：远程订阅地址，或本地的订阅内容与分享链接；`show` 输出地址或内容，`set` 修改来源与自动刷新，`enable` / `disable` 启用或停用，`auto-test` 设置定期测试，`report` 评估节点的出口 |
| `node add\|list\|note\|set\|resolve\|report\|test\|rm` | 代理节点（中转 / 落地）；`set` [修改节点](#修改节点)，`report` 重新查询落地出口的第三方评估并检查 hCaptcha，无需先启动槽位；`test` 经落地测试已添加的中转 |
| `gateway add\|list\|note\|set-transit\|unset-transit\|up\|down\|rm` | 网关；`set-transit` 加上或更换中转，`unset-transit` 去掉中转 |
| `slot add\|list\|note\|set\|up\|stop\|hold\|release\|rm\|exec\|enter\|mounts\|mount\|unmount\|sessions\|check` | 槽位；`set` 修改已有槽位的配置，`mount` / `unmount` 增删挂载的目录，`sessions` 列出槽内的 Claude Code 会话，`check` [槽内自检](#槽内自检) |
| `enter` / `claude` / `tmux` | 进入槽位 / 直接启动 Claude Code / [宿主 tmux 桥接](tmux-bridge.md)：开关与权限（`--on --mode`）、桥接记录（`--log`） |
| `forward <槽位> <端口>[:<宿主端口>]` | 将宿主 `127.0.0.1` 上的端口转发到槽内的 `127.0.0.1` |
| `status` / `traffic` / `watch` / `web` / `panel` | 状态 / 流量与连接 / 持续检测 / 网页界面 / 交互式菜单 |
| `up` / `service install\|uninstall\|status` | 宿主重启后恢复此前已就绪的槽位 / 开机自动运行（systemd 用户服务） |
| `render <网关>` | 预览网关的核心配置（默认隐藏凭据） |
| `notify add\|list\|test\|rm\|rounds` | [通知渠道](notify.md)：出口变更、槽位无法连接、后台会话等待确认等情况发生时发送通知 |
| `browser [on\|off\|start\|stop\|clear]` | [槽位浏览器](browser.md)：开启或关闭，启动、停止槽位的浏览器，清除其数据；画面在网页界面中查看 |
| `exit-report [on\|off]` | 启动槽位时是否查询出口 IP 的第三方评估并检查 hCaptcha |
| `auto-check [on\|off]` | 槽位接线后是否自动运行[槽内自检](#槽内自检) |
| `images [--gateway-image 镜像] [--worker-image 镜像]` | 查看或更换网关镜像与默认的 worker 镜像；运行中的容器重建后生效 |
| `images prune [--yes]` | 删除不再使用的旧版本镜像 |
| `update [--check] [--version 版本] [--images]` | 更新 `cc-cluster` 至最新或指定的版本 |
| `export [--with-home] <文件>` / `import [--name 前缀] <文件>` | [备份与迁移](#备份与迁移)：导出为一个文件 / 恢复到新的数据目录 |
| `completion install\|bash\|zsh\|fish` | [命令补全](#命令补全)：为当前 shell 启用 / 输出补全脚本 |

`init` 的参数：`--gateway-image`、`--worker-image` 指定两个镜像（发布版默认为与自身版本相同的发布镜像，源码构建的版本默认为本机构建的 `cc-cluster-gateway:dev` 与 `cc-cluster-worker:dev`）；`--name` 为容器名前缀，默认为 `cc-<用户名>`，容器名为 `cc-<用户名>-w-<槽位>`、`cc-<用户名>-gw-<网关>`，同一台机器上的多个用户不会重名；同一用户使用多个数据目录时，请为每个目录指定不同的前缀。

`web`：默认在后台启动网页界面并输出地址，日志写入数据目录的 `web.log`；同一数据目录只运行一个实例，重复执行只输出现有的地址；二进制更新后再次执行，会将运行中的旧版本重启为新版本（沿用原来的端口与选项），以 `--foreground` 运行的除外。`web stop` 停止；`--foreground` 在前台运行（由 systemd 等管理时使用）。`--port` 指定端口（默认 7878；未指定且被占用时自动改用后面的空闲端口，指定后只使用该端口）。访问令牌保存在数据目录的 `web.token` 中，固定不变；需要更换时删除该文件并重启。网页界面停止或重启时，网页终端中的程序继续运行，再次启动后重新连接（见[日常使用](#日常使用)中的“关闭终端与后台会话”）。在终端中用 `enter`、`claude` 或不带参数的 `cc-cluster` 进入槽位时，网页界面未运行则自动启动。

`forward`：worker 没有任何网络入口，槽内启动的开发服务器、需要浏览器回调到 `localhost` 的登录流程，从宿主无法直接访问。`forward <槽位> <端口>` 在宿主的 `127.0.0.1` 上监听同一端口，每个连接经 `docker exec` 接到槽内的 `127.0.0.1:<端口>`，命令结束时转发停止。只监听本机地址，不改变 worker 的网络，槽位的出口不受影响。网页的槽位详情“运维”页签中也可开启，此时转发随网页界面或槽位的停止而结束。槽内的服务须监听 `127.0.0.1` 或 `0.0.0.0`；worker 镜像中需要有 bash（发布的镜像已包含）。

`up`：宿主或 Docker 重启后，重新启动此前已就绪、现未接线的槽位，逐个输出结果。用 `slot stop` 停止的和手动断网的槽位不在其内；配置待应用的槽位仍处于接线状态，不作处理。启动的流程与 `slot up` 相同（探测链路、核对出口），出口不符时不接线。槽位的配置自上次启动以来未改动的，出口还须与上次核对过的相同：不同则不接线，开机自动恢复时以“出口变更”通知，确认使用新的出口后执行 `slot up <槽位>`。手动执行 `slot up` 时不作此比较，出口与上次不同时输出提醒。

`service`：开机自动运行，仅支持使用 systemd 的 Linux，不需要 root。

- `service install [--port 端口] [--name 名称]`：安装并启动一个 systemd 用户服务，运行 `cc-cluster web --foreground --restore`：网页界面、持续检测、流量记录与订阅刷新随之常驻，启动时恢复此前已就绪的槽位（Docker 或网络尚未就绪时每 30 秒重试，至多 10 次）。后台已在运行的网页界面先停止，改由服务运行，访问令牌不变。单元文件位于 `~/.config/systemd/user/<名称>.service`，日志用 `journalctl --user -u <名称>` 查看。
- 当前用户未开启 linger 时，开机后需该用户登录服务才会启动；安装时给出提示，开启的命令为 `sudo loginctl enable-linger <用户名>`。
- `service uninstall [--name 名称]`：停止并移除该服务，开机后不再自动运行；槽位与网关不受影响。之后需要网页界面时执行 `cc-cluster web`。
- `service status [--name 名称]`：显示是否已安装、是否开机自动运行与当前状态。网页界面中，“系统”页的“开机自动运行”按数据目录查找已安装的服务并显示其状态；未安装时给出安装命令，未开启 linger 时给出开启的命令。网页不代为安装。
- 名称默认为 `cc-cluster`；同一用户使用多个数据目录时，为每个目录指定不同的 `--name`。`cc-cluster update` 更新后自动重启该服务。

`update`：从 GitHub Releases 下载与本机系统和架构对应的安装包，验证 `SHA256SUMS` 中的校验和，解出其中的 `cc-cluster` 并运行 `version` 确认版本，然后原子替换当前的二进制文件。任一步骤失败，原文件保持不变。更新只替换这一个文件：槽位、节点、订阅与设置不变，运行中的容器不受影响。后台运行的网页界面会自动重启为新版本，端口、令牌与启动选项不变；以 `--foreground` 运行的（例如由 systemd 管理）需手动重启。

- `--check`：仅显示当前版本、最新版本与更新说明，不安装。不能与 `--version` 同时使用。
- `--version v0.0.3`：安装指定版本，可用于回退到旧版本。
- `--images`：同时将镜像设置更新至该版本使用的镜像。镜像只在其内容有改动的版本中更新，因此镜像的版本号可能早于 `cc-cluster` 的版本号；镜像设置的版本介于两者之间时，镜像内容相同，不修改设置。两个镜像均拉取成功后才修改设置；只更新本项目发布的镜像，自定义的镜像不变。更新后，运行中的槽位显示“配置待应用”，其持续检测暂停，将网关停止后重新启动并重建 worker 后恢复，建议在槽位空闲时进行。不带此参数时不修改镜像设置；镜像设置比该版本使用的镜像旧时给出提示。

`images prune`：每次 `update --images` 后，旧版本的镜像仍留在本机。该命令列出本项目发布的、版本比当前设置旧的网关镜像与 worker 镜像，确认后删除；`--yes` 不询问。网页界面中为“系统”页的“清理旧版本镜像”，`doctor` 报告可删除的数量。

- 不删除各槽位单独指定的镜像，以及本机任何容器（含已停止的）在用的镜像。运行中的网关与 worker 仍使用旧版本时，先将网关停止后重新启动、重建 worker，再执行清理。
- 当前的镜像设置不是本项目发布的版本（自己构建或别处来的镜像）时无法判断新旧，不删除这一类镜像。
- 同一台机器上另有数据目录、其网关已停止时，它使用的旧版本镜像也会被删除；再次启动该网关前需重新拉取（执行 `docker pull <镜像>` 或 `cc-cluster update --images`）。
- 列出的大小含与其他镜像共享的层，实际释放的空间可能更少。

源码构建的二进制不支持自动更新（`update --check` 仍可用）。二进制所在的目录需可写；安装在系统目录时，请以有权限的用户执行。网页界面每 6 小时检查一次新版本，结果只保存在内存中；启动网页界面时设置环境变量 `CC_CLUSTER_NO_UPDATE_CHECK=1` 可关闭自动检查，此时只在点击“检查更新”时检查。

`slot add` 的常用参数：`--memory 8g`、`--cpus 4`、`--mount 宿主目录[:容器路径[:ro]]`、`--tz Asia/Tokyo`、`--user`（槽内的用户名，默认为 `user`）、`--hostname`、`--env 名=值`、`--fake-dmi`、`--fake-proc`、`--git-readonly`（见下文“.git 只读”）、`--tmux-bridge` 与 `--tmux-mode`（见[宿主 tmux 桥接](tmux-bridge.md)）。

`slot set <槽位>`：修改已有槽位的配置，HOME、身份与名称不变。可修改的项：`--landing`（改用落地作为出口）、`--sub 订阅:节点名`（改用订阅中的节点作为出口）、`--gateway`（网关；`--gateway ""` 表示不经中转）、`--image`、`--memory`、`--cpus`、`--pids`、`--tz`、`--lang`、`--fake-dmi`、`--fake-proc`、`--git-readonly`；只修改指定的项，`--memory 0`、`--cpus 0` 表示不限，`--fake-dmi=false` 表示关闭。修改只写入配置，执行 `slot up <槽位>` 后生效；提示 worker 与当前配置不一致时加 `--recreate`（重建 worker，槽内正在运行的程序将中断）。

- 更换出口或网关时，槽位立即撤线，槽内无网络，重新启动并通过出口核对后恢复。更换出口后出口 IP 改变，槽内已登录的账号将从新的地址访问。
- 更换网关时，槽位在新网关的地址池中重新分配网段。
- 改用订阅中的节点时登记为该槽位专用的出口节点 `<槽位>-exit`（已有时替换为新的节点）；改回落地时删除该节点。
- 用户名与主机名属于槽位的身份，创建后不可修改。

`slot mount <槽位> <宿主目录>` 添加一个挂载的目录（槽内路径相同），`slot unmount <槽位> <槽内路径>` 移除，均在重建 worker 后生效。网页的槽位详情中，“更换出口”在“概况”与“运维”页签，其余配置与挂载的增删在“环境与挂载”页签。

宿主目录可以是绝对路径、相对路径（按当前目录解析，仅限命令行）或以 `~/` 开头的路径（运行 cc-cluster 的用户的主目录；网页中填写与 `--mount=~/…` 这类不经 shell 展开的写法同样适用）。不支持 `~用户名`。

挂载的限制：不能挂载主目录、数据目录、Docker socket，或包含它们的上级目录，也不能挂载数据目录内的任何目录；符号链接按其实际指向的位置判断。每次启动槽位时重新检查，不符合的挂载用 `slot unmount` 去掉后再启动。每个挂载在槽内的 `~` 下有同名的快捷方式；`~` 中已有同名文件时不创建。

**.git 只读。** 读写挂载的项目中，槽内可以改写 `.git/hooks` 与 `.git/config`（`core.hooksPath`、`core.fsmonitor`、过滤器等），之后在宿主上对该项目执行 `git status`、`git commit` 等命令时，其中的命令以宿主用户的权限运行。`slot add --git-readonly`（已有槽位用 `slot set <槽位> --git-readonly`，网页中为新建槽位与“修改配置”中的“.git 只读”）将每个读写挂载的目录本身及其下一级目录中的 `.git` 再以只读方式挂载，默认关闭。

- 代价是槽内无法提交，也无法执行 `git fetch`、切换分支等写入 `.git` 的操作；这些操作在宿主上进行。
- Claude Code 的后台会话默认先在 `.claude/worktrees/` 中新建工作树再修改文件，这一步要写 `.git`。开启后，worker 每次启动时在容器内写入 Claude Code 的托管设置（`/etc/claude-code/managed-settings.d/worktree.json`，`worktree.bgIsolation` 为 `none`），后台会话直接修改项目的工作副本；同一项目中同时运行的多个后台会话会修改同一份文件。
- 只包括创建 worker 时已存在的 `.git`。之后新建或克隆的仓库、更深层级的仓库不受保护，重建 worker（`slot up <槽位> --recreate`）后前者受保护。
- `Makefile`、`package.json` 中的脚本、`.envrc`、编辑器的任务配置等同样可能在宿主上执行，不在保护范围内；在宿主上运行或加载前请检查槽内的改动。
- 开关的改变在重建 worker 后生效。

## 命令补全

启用后，按 Tab 补全子命令、参数名，以及参数位置上的槽位、节点、网关、订阅等对象的名称；有多个候选时按两次 Tab 列出，并显示各项的说明或备注。补全只读取数据目录，不连接 Docker。

安装脚本在最后为当前 shell 启用命令补全；也可随时手动执行：

```sh
cc-cluster completion install                # 为当前 shell 启用；shell 取自环境变量 SHELL
cc-cluster completion install --shell zsh    # 指定 shell：bash、zsh 或 fish
cc-cluster completion install --yes          # 不询问，直接修改启动文件
```

各 shell 的处理：

- **bash**：补全脚本写入 `~/.local/share/bash-completion/completions/cc-cluster`（设置了 `BASH_COMPLETION_USER_DIR` 或 `XDG_DATA_HOME` 时随之改变），由 bash-completion 在首次补全时加载。bash 的补全需要 bash-completion，未安装时给出提醒；安装命令：Debian、Ubuntu 为 `sudo apt install bash-completion`，RHEL、Rocky、Fedora 为 `sudo dnf install bash-completion`，macOS 为 `brew install bash-completion@2`。
- **zsh**：在 `~/.zshrc`（设置了 `ZDOTDIR` 时为 `$ZDOTDIR/.zshrc`）中加入两行：补全系统尚未初始化时执行 `compinit`，然后加载 `cc-cluster completion zsh` 的输出。
- **fish**：补全脚本写入 `~/.config/fish/completions/cc-cluster.fish`。

`cc-cluster` 所在的目录（默认为 `~/.local/bin`）不在 `PATH` 中时，同时在启动文件中将它加入 `PATH`：bash 为 `~/.bashrc`，zsh 为 `~/.zshrc`，fish 为 `~/.config/fish/conf.d/cc-cluster.fish`。

修改启动文件前先列出要加入的内容并询问，直接按回车即写入；回答“否”或不在终端中运行时不修改，只输出这些内容，可自行加入。加入的内容位于以下两行之间，再次执行时整段替换，不会重复添加：

```sh
# >>> cc-cluster >>>
…
# <<< cc-cluster <<<
```

- 安装时不启用命令补全、也不修改启动文件：设置环境变量 `CC_CLUSTER_NO_COMPLETION=1`，此时 `cc-cluster` 所在的目录不在 `PATH` 中时只给出提示。
- `cc-cluster update` 不修改启动文件；检测到当前 shell 未启用命令补全时，提示执行 `cc-cluster completion install`。
- 停用：删除启动文件中的这一段，以及上面写入的补全脚本，然后新开终端。
- 自行加载补全时，用 `cc-cluster completion bash`、`zsh` 或 `fish` 输出对应的补全脚本。

## 备份与迁移

```sh
cc-cluster export backup.tar.gz                # 设置、节点、订阅、网关、通知渠道、槽位与身份
cc-cluster export --with-home full.tar.gz      # 同时导出各槽位的 HOME（含登录状态，文件可能很大）
cc-cluster --data-dir ~/cc-new import full.tar.gz    # 恢复到新的数据目录（须不存在或为空）
```

- **导出文件未加密**，包含节点与订阅的凭据、通知渠道的地址；带 `--with-home` 时还有各槽位的登录状态。文件权限为 0600；经网络传输或存放到其他位置前请自行加密（例如 `gpg -c`、`age`）。导出文件不能放在数据目录之内，已存在的文件不覆盖。
- 网页界面中，“系统”页的“备份与迁移”经确认后由浏览器下载导出文件，可选包含各槽位的 HOME；含 HOME 时边生成边下载，中途出错时浏览器将下载标为失败。导入只在命令行中进行。每次导出（命令行与网页）都记入操作记录。
- 运行期的内容不导出：各槽位的应用记录与检测结果、操作记录、历史、网页界面的令牌与日志。这些内容属于原机器上的容器。
- 带 `--with-home` 导出时，运行中的槽位仍在写入 HOME，导出的内容可能不一致；需要一致的备份时先执行 `slot stop`。无法读取的文件将被列出，此时命令以失败结束，其余内容仍在导出文件中。
- `import` 只恢复到新的数据目录，不与已有的数据合并。导入时把各槽位的用户 ID 改为当前用户（与导入的文件一致），并列出本机不存在的挂载目录。导出文件由更高版本的 `cc-cluster` 创建时，需先执行 `cc-cluster update`。请仅导入自己导出的文件。
- 导入后执行 `cc-cluster doctor` 检查运行环境（两个镜像需已拉取到本机），再用 `slot up` 启动槽位；首次启动会探测链路并核对出口。不带 HOME 导入的槽位需重新安装并登录 Claude Code。
- **请勿在两台机器上同时使用同一个槽位**：两处的身份与出口相同。
- 在同一台机器上迁移：原数据目录的容器仍在时，导入的目录与原目录使用相同的容器名前缀，`doctor` 的“数据目录与容器”一项会指出挂载着原目录的槽位。原目录不再使用时，对这些槽位执行 `slot up <槽位> --recreate`；两个目录需同时使用时，导入时加 `--name <前缀>` 指定不同的前缀。
- 仅移动或重命名数据目录（不经导出导入）时同样适用：`doctor` 指出的槽位重建 worker 后使用新的路径。

## 名称与备注

订阅、节点、网关、槽位的名称（ID）只能包含小写字母、数字和连字符，以字母或数字开头，最长 31 个字符。名称直接用于容器名、主机名、数据目录的文件名和核心配置，因此只接受这些位置均支持的字符；包含下划线或大写字母时，报错中给出可用的写法。中文、下划线、空格或说明文字请写在备注中：

```sh
cc-cluster node add kr-home-lg --role landing --note "韩国家宽_LG" …   # 添加时指定
cc-cluster node note kr-home-lg 韩国家宽 LG 备用                       # 之后修改；不带内容时清除备注
```

备注最长 64 个字符，显示在各 `list`、`status` 和网页界面中，仅用于展示：可随时修改，不影响运行中的槽位。`sub`、`gateway`、`slot` 的用法相同。

## 在脚本与 agent 中使用

命令行可由脚本或运行在宿主上的 agent 调用。`cc-cluster` 只在宿主上运行：槽内没有这个命令，也无法访问 Docker，槽内的 Claude Code 不能管理槽位。

### 运行方式

- **数据目录**：用 `--data-dir` 或环境变量 `CC_CLUSTER_DATA` 指定，未指定时为 `~/.cc-cluster`。
- **非交互**：标准输入与标准输出不都是终端时，命令不询问。
  - 需要确认的操作不执行并报错，说明需要加的参数：`tmux <槽位> --kill` 与 `images prune` 需加 `--yes`；`enter`、`claude` 的目录不在挂载范围内时，加 `--yes` 挂载该目录并重建 worker，或用 `--mount` 指定挂载的目录。
  - `completion install` 不带 `--yes` 时只列出要写入的内容，不修改启动文件。
  - `slot stop`、`slot up --recreate` 不列出将中断的会话与网页终端中的 shell，直接执行。
  - 不带参数的 `cc-cluster` 输出帮助，退出码为 2；`panel` 报错退出。
  - `claude` 在槽内尚未安装 Claude Code 时报错，不安装。
- **输出**：结果写到标准输出，提醒与进度写到标准错误，出错时标准错误中为“错误：…”。输出供人阅读：表格以空格对齐，列宽随内容变化，文字可能随版本调整；目前没有 JSON 等机器可读的格式。
- **退出码**：0 为成功，1 为出错，2 为用法错误。`slot exec` 以及带命令或参数的 `enter`、`claude` 的退出码即槽内命令的退出码；`slot check` 有未通过的项时为 1。
- **时限**：一般命令以 10 分钟为限；`enter`、`claude`、`slot exec` 不设时限；`watch`、`forward`、`web --foreground` 持续运行，收到 SIGINT 或 SIGTERM 时结束。
- **并发**：修改配置或容器的命令经数据目录中的锁依次执行，后发起的等待前一个结束。
- **凭据**：节点的密码、订阅地址、通知渠道的地址与密钥从文件读取（`--password-file`、`--url-file`、`--secret-file`），不要写在命令行参数中。

### 在槽内执行命令

```sh
cc-cluster slot exec work -- git status                          # 槽位须已就绪；命令结束后一并输出
cc-cluster enter work /data/projects/shop -- make test          # 槽位未就绪时先启动；输出随命令进行
cc-cluster claude work /data/projects/shop -- -p "总结最近的改动"   # 以非交互方式运行 Claude Code
```

`slot exec` 不传入标准输入；`enter` 与 `claude` 传入标准输入，可经管道提供输入。`enter` 与 `claude` 在槽位已手动断网时报错，不解除断网。

### 命令的影响

| 影响 | 命令 |
| --- | --- |
| 只读 | `status`、`version`、`doctor`、`slot list`、`node list`、`gateway list`、`sub list`、`notify list`、`sub nodes`、`slot mounts`、`slot sessions`、`traffic`、`render`（默认隐藏凭据）、`service status`、`tmux <槽位> --log`、`tmux <槽位> --socket`、`completion bash\|zsh\|fish`；不带参数的 `exit-report`、`auto-check`、`images`、`sub auto-test`、`notify rounds` |
| 访问外部地址，不改变槽位 | `slot check`（经出口探测，结果写入数据目录）、`sub test`、`sub report`、`node test`、`node report`、`notify test`（发送测试消息）、`update --check`；`sub add`、`sub set`、`sub refresh` 下载远程订阅 |
| 只修改配置，执行 `slot up` 等之后生效 | `init`、各对象的 `add` 与 `note`、`sub enable\|disable`、`node resolve`、`slot set`（更换出口或网关除外）、`slot mount\|unmount`、`tmux <槽位> --on\|--off`；带参数的 `exit-report`、`auto-check`、`images`、`sub auto-test`、`notify rounds` |
| 启动或接线 | `slot up`、`up`、`gateway up`、`slot release`（只解除手动断网的标记），以及槽位未就绪时的 `enter`、`claude` |
| 使槽位断网或中断槽内的程序 | `slot stop`、`slot hold`、`slot up --recreate`、`slot rm`、`slot set`（更换出口或网关时立即撤线）、`node set`（落地的连接改变时，使用它的槽位先撤线；中转的连接改变时，网关重新应用配置）、`sub set`、`sub refresh`（取自订阅且正在使用的节点，连接改变时与 `node set` 相同）、`gateway down --force`、`gateway set-transit\|unset-transit`（网关运行时立即生效）、`watch`（发现出口变更时断网并保持，含 `--once`）、带 `--yes` 挂载目录的 `enter`、`claude`（重建 worker） |
| 删除数据 | `slot rm --purge`（HOME 与身份，不可恢复）、`node rm`、`sub rm`、`gateway rm`、`notify rm`、`images prune`；节点、网关仍被使用时拒绝删除 |
| 输出凭据 | `sub show`（订阅地址或内容，含令牌或节点密码）、`render --show-secrets`、`export`（导出文件含节点与订阅的凭据，带 `--with-home` 时含登录状态） |
| 修改宿主或在宿主上执行 | `update`（替换二进制文件，重启后台的网页界面与服务）、`service install\|uninstall`、`completion install --yes`（修改 shell 的启动文件）、`web`、`web stop`、`forward`（监听宿主 `127.0.0.1` 上的端口）、`tmux <槽位> --kill`（结束宿主 tmux 中的程序）、`import`（写入新的数据目录）；开启[宿主 tmux 桥接](tmux-bridge.md)后，槽内的 Claude Code 可在宿主上执行命令 |

操作记录（网页界面的“系统”页）记下各修改操作的时间、对象与结果，不含凭据。
