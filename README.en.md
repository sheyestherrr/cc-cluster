# cc-cluster

[![Release](https://img.shields.io/github/v/release/sheyestherrr/cc-cluster?include_prereleases)](https://github.com/sheyestherrr/cc-cluster/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[中文](README.md) | English

Run several independent "slots" for Claude Code on one machine. Each slot is a Docker container with its own HOME, username, hostname and machine-id, and a **fixed proxy exit**. A local web UI manages them.

![Overview](docs/images/overview.png)

- **No network by default.** A slot's container starts with `--network none`; all of its traffic is forwarded transparently by a gateway container to the exit you bound to it. If the gateway, the proxy core or the chain breaks, the slot has no network. It never falls back to a direct connection.
- **No visible proxy inside the container.** There are no `HTTPS_PROXY`-style variables and no TUN device, and programs that ignore proxy variables are covered too.
- **Docker is the only requirement.** It does not touch the host's iptables or nft rules and does not depend on a particular kernel. A normal user in the `docker` group is enough.
- **Two commands to remember.** `cc-cluster web` opens the web UI for configuration; `cc-cluster` in a project directory picks a slot and takes you into it. The full CLI is there for scripts, agents and machines without a browser.

> Docker shares the host kernel. Separate configuration and resource limits are not the same as separate physical machines, and nothing here guarantees that accounts cannot be linked. Decide for yourself whether that is enough for your use.

The web UI and the CLI output are in Chinese.

## Contents

- [Install](#install)
- [Getting started](#getting-started)
- [Screenshots](#screenshots)
- [How it works](#how-it-works)
- [Documentation](#documentation)
- [Things to know](#things-to-know)
- [License and credits](#license-and-credits)

## Install

**Requirements**: Linux and Docker (the current user must be able to run `docker` directly).

```sh
curl -fsSL https://raw.githubusercontent.com/sheyestherrr/cc-cluster/master/scripts/install.sh | sh
```

The script downloads `cc-cluster` for your platform into `~/.local/bin` (verifying its checksum), pulls the gateway and worker images, and initialises the data directory `~/.cc-cluster`. It needs no root and changes no system settings. If the data directory already exists, it only updates the binary and leaves the data directory unchanged. You can [read the script](scripts/install.sh) first. Install and run it as a normal user who can run docker directly: slots run as the user who runs cc-cluster, so slots cannot be created when it runs as root.

Finally, the script enables [tab completion](docs/cli.md#命令补全) (Chinese) for your current shell. Before changing a shell startup file (such as `~/.zshrc`, or to add `~/.local/bin` to `PATH`), it shows the lines to add and asks first. You can also enable it later with `cc-cluster completion install`.

Then check that this machine can run it (no external addresses are contacted):

```sh
cc-cluster doctor
```

<details>
<summary>Customising the install, or installing by hand</summary>

The script reads these environment variables:

| Variable | Purpose | Default |
| --- | --- | --- |
| `CC_CLUSTER_VERSION` | Version to install, e.g. `v0.0.1` | latest release |
| `CC_CLUSTER_BIN_DIR` | Where to put the binary | `~/.local/bin` |
| `CC_CLUSTER_DATA` | Data directory | `~/.cc-cluster` |
| `CC_CLUSTER_NO_INIT` | Set to `1` to skip initialising the data directory | |
| `CC_CLUSTER_NO_COMPLETION` | Set to `1` to skip tab completion and leave shell startup files unchanged | |

Installing by hand is the same steps:

```sh
# Linux amd64 shown; Releases also has arm64 and macOS builds.
# V is the latest release; to install another version, set V=vX.Y.Z instead.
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

cc-cluster completion install    # enable tab completion (optional)
```

</details>

**Data directory.** Slot HOMEs, identities and node configuration live in `~/.cc-cluster` by default. To put it elsewhere, set `CC_CLUSTER_DATA=/some/dir` or pass `--data-dir` each time. To back it up or move it to another directory or machine, export it to a single file with `cc-cluster export` (in the web UI, "备份与迁移" (Backup and migration) on the "系统" (System) page) and restore it with `cc-cluster import`; see the [CLI documentation](docs/cli.md#备份与迁移) (Chinese).

**Upgrading.** Run `cc-cluster update`. It downloads the new release, verifies its checksum and replaces only the `cc-cluster` binary: slots, nodes, subscriptions and settings are unchanged, running containers are not affected, and a web UI running in the background is restarted on the new version. The web UI shows the current version at the top of the sidebar, with an indicator dot when a newer version is available; click it to see the latest version and the release notes. `cc-cluster update --check` only checks for updates. See [CHANGELOG.md](CHANGELOG.md) for what changed in each version.

Images are not updated by default; the current ones keep working. To update them, run `cc-cluster update --images`: it pulls the new images first and changes the image setting only if the pulls succeed. Running slots then show "配置待应用" (pending) and their continuous exit checks pause; in the web UI, stop and start each gateway and use "重建 worker" (recreate worker) on each slot to apply the change. HOME and identity are kept. Do this when the slots are idle.

v0.0.2 and earlier have no `update` command: run the install command once more to upgrade (it only updates the binary and does not change the image setting), and use `cc-cluster update` from then on.

## Getting started

### 1. Configure in the web UI

```sh
cc-cluster web
```

This starts the web UI in the background and prints a local address carrying an access token. Open it in a browser.

- **Running it again** does not start a second instance; it prints the same address. Stop it with `cc-cluster web stop`.
- **The token is fixed.** After opening the tokenised address once, the same browser can use `http://127.0.0.1:7878` directly.
- **It listens on `127.0.0.1` only.** From another machine, forward the port first: `ssh -L 7878:127.0.0.1:7878 <host>`.
- **The port** defaults to 7878. If it is taken (for example by another user on the same machine) the next free port is used, so go by the printed address.
- The background process also runs the continuous exit checks, records traffic and refreshes subscriptions, so leave it running. After a reboot, run the command again (entering a slot also starts it); to have it start at boot, run `cc-cluster service install`. "开机自动运行" (Start at boot) on the "系统" (System) page shows whether this is set up.

On first use, the "开始使用" (Getting started) card at the top of the overview lists three steps: add an exit, create a slot, open a terminal. Each step's button opens the matching dialog. The card disappears once all three are done (a slot has Claude Code installed) or after you click "不再显示" (Don't show again).

Four steps in the UI get you a working slot:

1. **节点与网关 → 添加节点** (Nodes & gateways → Add node): add your landing node, which is the slot's exit. Enter a SOCKS5 or HTTP proxy by hand, paste a share link, pick a node from a subscription, or paste a Mihomo fragment.
2. **订阅管理 → 添加订阅** (Subscriptions → Add, optional): enter a subscription URL or paste share links, then test latency and download speed. Skip this if you do not want a transit hop.
3. **节点与网关 → 新建网关** (New gateway, optional): choose the transit (you can add one from a subscription in the dialog and set backup transits; each transit's whole line can be tested through the landing for latency and speed). Skip this if you do not want a transit hop: choose "不经中转" (no transit) when creating the slot and the gateway it needs is created automatically.
4. **槽位 → 新建槽位 → 创建并启动** (Slots → New slot → Create and start): choose the exit (an added landing node, or a subscription node) and the route (no transit, or through a gateway's transit); you can evaluate the exit on the spot. Starting probes the chain and the exit, and the slot is only wired up if that passes. The exit address shown on the card should be the exit you chose. To save the configuration only, choose "仅创建" (Create only) and click "启动" (Start) on the slot later.

If you have no landing node of your own, a new slot can use a subscription node as its exit. That node is registered for that slot alone and is removed when the slot switches to another exit or is deleted. To share one exit between several slots, add it as a landing node first.

To create a slot with settings close to an existing one, choose "以此为模板新建…" (New from this template) in that slot's card menu. The dialog is prefilled with its project directories, route, resource limits, read-only .git, host bridge and similar settings. Choose the name and the exit again; the identity (user name, host name, MAC address and so on) is generated anew.

The "批量操作" (Bulk actions, …) menu in the header of the 槽位 (Slots) page starts all stopped slots or stops all running ones. Slots are handled one at a time, and a failure does not stop the rest; before stopping, the confirmation lists the sessions that will be interrupted in each slot. Slots on hold must be released first and are not included in "全部启动" (Start all).

### 2. Work in the terminal

In a terminal on the host, run `cc-cluster` in a project directory (you can also use the 终端 (Terminal) page of the web UI; see [Screenshots](#screenshots)):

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

It lists the slots with their state and exit, asks which one, then whether to start Claude Code or a shell. A stopped slot is started first. The last choice is remembered per directory, so next time two Enter presses take you in. The first time Claude Code is started in a slot you are asked whether to install it.

Closing the terminal ends the programs it started inside the slot. To keep Claude Code running after you close the terminal, press `←` or type `/bg` in Claude Code to send the session to the background; the next time you enter from that directory you can attach to it. The "运维" (Operations) tab of the slot detail lists each background session with its task and latest result; you can stop a running session or remove a finished one from the list. The conversation is kept either way and can be continued with `/resume`.

Paths inside the slot are the same as on the host, and each mount also has a shortcut of the same name under `~` (with `/home/you/project` mounted, `cd ~/project` works inside the slot). If the current directory is not mounted yet you are asked which level to mount. Your whole home directory cannot be mounted; mount specific project directories.

Every step above has a command as well (for example `cc-cluster claude work` enters slot `work` directly), meant for scripts and agents. See the [CLI documentation](docs/cli.md) (Chinese).

## Screenshots

**Slots**: one card per slot showing state, exit and current rate.

![Slots](docs/images/slots.png)

**Slot detail**: traffic over time, current connections and destinations. This is connection-level data (host, port, bytes), not the contents of HTTPS traffic. While the slot is running, the header shows the worker's CPU and memory usage below the live traffic (updated every 5 seconds; memory excludes reclaimable file cache). "更换出口" (Change exit; in the card menu and on the "概况" (Overview) and "运维" (Operations) tabs of the detail) changes the exit (a landing node or a subscription node) and the route. The two kinds of exit can be swapped either way without stopping the slot or putting it on hold first: after saving, the slot is disconnected, "重新探测并接线" (Probe and wire again) runs, and the slot comes back once the exit check passes. On the "环境与挂载" (Environment and mounts) tab you can change the remaining configuration, such as resource limits and time zone, and add or remove mounted directories; the changes apply once the slot is wired again.

![Slot traffic and connections](docs/images/slot-traffic.png)

**Terminal** (终端): run Claude Code or a shell in a ready slot ("打开终端" (Open terminal) in a slot card's menu or the slot detail, or the 终端 page). Several terminals can be open at once, one per tab; if the directory has background sessions you can attach to one of them. If Claude Code is not installed in the slot yet, choose an install method and it is installed in the terminal first. The tools on the right of the tab bar search the output (Ctrl+Shift+F), change the font size (saved in the browser), and enter focus mode (Ctrl+Shift+Enter), where the terminal fills the window. "上传文件" (Upload files; you can also drag files onto the terminal or paste a screenshot into it) writes files to `~/uploads/` in the slot's HOME and pastes their paths into the terminal, so Claude Code can read the image or file. Each file can be up to 100 MB; a number is appended when the name is taken, and uploaded files are never deleted automatically.

The terminal is held by the web UI: closing the page, hiding it or losing the network does not stop the program inside, and reopening shows the output produced in between (the most recent 512 KB if there is more). Closing the terminal in the web page ends its program, just like closing a local terminal. When the web UI stops, or restarts after an update, the program keeps running under dtach inside the slot and the web UI reconnects when it starts again; the program redraws the screen and earlier output is not shown. If the worker image has no dtach (a custom image, or an old image not yet updated), the programs end when the web UI stops; to keep a Claude Code session, first press `←` or type `/bg` in it to send it to the background.

**Slot browser** (optional): on the 终端 (Terminal) page, open a browser that goes online through the slot's exit, for signing in to Claude and other sites. Sign-in state is kept in the slot, and the browser can be stopped at any time to free memory. It is off by default; turn it on on the 系统 (System) page. See [Slot browser](docs/browser.md) (Chinese).

**Nodes and gateways**: landing nodes show where the exit is and third-party assessments of that IP. "修改…" (Edit) in a node's menu changes its connection, time zone and expected exit: after a change such as a new password for a landing node is saved, the slots using it are disconnected and checked again, and come back automatically if the exit is unchanged.

![Nodes and gateways](docs/images/network.png)

**Subscriptions**: remote subscriptions or pasted share links, listed in a table with the source domain, auto-refresh interval, available nodes, status, and last update time. Click a subscription to view its nodes; “编辑” (Edit) opens a side panel for the note, source, and auto-refresh, where the source shows the current URL or content for direct editing. A disabled subscription is not refreshed automatically, is skipped by scheduled tests, and is hidden from the node pool; it can still be refreshed and tested manually. In a subscription's node list, filter by region and protocol, test latency and download speed (sorted by an overall recommendation that weighs both), and register nodes as transit or landing. A latency test also fetches each node's exit IP and location; the table shows the exit IP, with the server address in the tooltip. When choosing a transit, select a landing first so the whole node → landing path is tested. A speed test downloads at most 50 MB per node; see the [CLI documentation](docs/cli.md#测试延迟与速度) for the rules and limitations.

![Subscription](docs/images/subscription.png)

**Node pool** (节点池): every node from all subscriptions in one table with its exit IP, region, latency, speed, last test time, consecutive failures and status (usable, unusable, untested); filter by subscription, region, protocol, exit IP and status, and sort by latency or speed. "测试速度" (Test speed) tests the speed of up to 10 usable nodes with the lowest latency in the current filter, downloading at most 50 MB per node, and asks for confirmation first. Click a node to open its details, where you can test its latency or speed, evaluate its exit, or register it as a node. While the web UI or `cc-cluster watch` is running, the latency of every subscription's nodes is tested once an hour by default, and each node's exit IP is fetched at most once a day; change the interval or turn it off on this page or the System page. Scheduled tests reach the test URL through each node and count toward the node's traffic.

![Node pool](docs/images/pool.png)

The data in the screenshots is made up. A recent browser is required (Chrome 111, Firefox 128, Safari 16.4 or later).

## How it works

```
 slot work     (no network) ──┐
 slot research (no network) ──┼─ veth ─▶ gateway container (Mihomo TUN) ─▶ transit (optional) ─▶ landing ─▶ Internet
 slot frontend (no network) ──┘           exit chosen by source address                        one exit per slot
```

| Term | Meaning |
| --- | --- |
| **Slot** | A working environment: a worker container plus its HOME, identity and exit |
| **Landing** | An exit node you add yourself; websites see its address. Usually your own fixed-IP proxy. A slot's exit can also be a subscription node |
| **Transit** | A first hop shared by several slots, usually from a subscription. Optional |
| **Gateway** | The container that forwards traffic for slots. Several slots can share one |
| **Route** (线路) | The path from the slot to its exit: no transit, or through a gateway's transit |

The exit does not change behind your back. If the landing node is unreachable the slot has no network; it does not leave through the transit instead. If the continuous check sees the exit address change, it cuts that slot off and holds it. If the exit differs from last time when slots are restored automatically after a host restart, the slot is not wired either.

To confirm that the isolation works, click "运行自检" (Run self-check) on the "概况" (Overview) tab of the slot detail (on the command line, `cc-cluster slot check <slot>`). From the worker's position it checks network interfaces and routes, routes reaching only the core, private networks and the host, UDP, DNS, IPv6, the exit, and time zone and language; each item is reported as passed, failed or not verified, with the evidence. After a slot is wired, the check also runs once in the background while the web UI is running; failed items are flagged on the slot card and under "需要关注" (Needs attention) on the overview. You can turn this off on the "系统" (System) page (on the command line, `cc-cluster auto-check off`).

## Documentation

These documents are in Chinese.

| Document | Contents |
| --- | --- |
| [CLI](docs/cli.md) | All commands: quick start, subscriptions, daily use, the two kinds of exit, backup transits, traffic and connections, backup and migration, names and notes |
| [Host tmux bridge](docs/tmux-bridge.md) | Let Claude Code inside a slot drive programs on the host (optional) |
| [Slot browser](docs/browser.md) | Sign in to Claude and other sites through a slot's exit (optional) |
| [Notifications](docs/notify.md) | Send a notification when an exit changes, a slot becomes unreachable and so on: webhook, Telegram, Bark, ntfy, WeCom, Feishu, DingTalk (optional) |

## Things to know

- **Re-wire after a restart.** When a worker or gateway container restarts, its link is not restored automatically; until then the slot has no network. After the host or Docker restarts, run `cc-cluster up` (or click "恢复接线" (Restore) on the 槽位 (Slots) page) to restart the slots that were ready before; slots you stopped or put on hold yourself are left alone. After `cc-cluster service install`, the web UI starts at boot and restores the slots; see the [CLI documentation](docs/cli.md).
- **Ports inside a slot cannot be reached from the host directly.** To open a dev server running in a slot in your browser, or to finish a login that calls back to `localhost`, turn on port forwarding on the "运维" (Operations) tab of the slot, or run `cc-cluster forward <slot> <port>`.
- **Notifications are available for problems.** By default problems are only shown in the web UI. Once you add a notification channel on the 系统 (System) page, a notification is sent when an exit changes, a slot becomes unreachable, a subscription refresh fails, or a Claude Code background session is waiting for confirmation, finishes or fails; see [Notifications](docs/notify.md).
- **TCP and DNS only.** UDP and ping do not work.
- **Time zone.** If the landing node has no time zone set, the first start sets it from the detected exit location and it is not changed afterwards. If that cannot be determined, `America/Los_Angeles` is used with a warning. You can also set it on the landing node or the slot.
- **DNS is resolved on the landing side.** Inside a slot, names resolve to mapped addresses in `100.64.0.0/10`; the real resolution is done by the landing node, so the resolver seen from outside is where the landing node is.
- **Exit assessment.** Starting a slot queries third-party services once, through that slot's chain, for their view of the exit IP (datacentre, proxy and abuse flags). It is for display only and failure does not affect use. You can also assess an exit before using it: on a landing's detail page, or via 评估出口 (Assess exit) in a subscription node's menu, this host reaches the node through a disposable container and runs the query. Results are kept per exit IP for 24 hours and carry over when the node is added as a landing. These are database opinions, not the verdict of any particular service. The assessment also loads the hCaptcha script three times through that exit, because signing in to claude.ai needs it: you are warned if it loads unreliably or not at all, and the slot still starts. The check does not contact claude.ai and cannot tell whether signing in will ask for human verification. Turn the automatic query at slot start off on the 系统 (System) page.
- **A landing node serves at most 5 slots at a time.**
- **Slots sharing a gateway are affected together.** If the gateway's core crashes, all its slots lose network; a supervisor restarts the core and the slots recover automatically.
- **History is recorded only while the background service runs.** Traffic curves, the check timeline and connection records are written while the web UI (`cc-cluster web`, in the background by default) or `cc-cluster watch` is running. They are kept for 30 days under `history/` in the data directory and include the hosts each slot connected to. Delete that directory if you do not want them.
- **Claude Code is installed in the slot's own HOME** and persists with it. Installation and updates go out through that slot's exit.
- **Login uses your own browser.** When logging in to Claude Code inside a slot, the authorisation step happens in the browser where you open the link, over that machine's network, not through the slot's exit. Claude Code's own traffic afterwards goes through the slot's exit.
- **Hardware information.** There is no `/.dockerenv` inside a slot and DMI is masked by default. When creating a slot you can additionally override the machine model and the CPU and memory shown in `/proc` (`/proc/stat` still shows the host's core count).
- **Membership of the docker group is equivalent to root on the host.** A user who can run docker directly can start a container that mounts any host directory and read or write the host as root. cc-cluster needs this permission; add only trusted users to the docker group.
- **A mounted project with write access can be used to run code on the host.** From inside a slot, `.git/hooks` and `.git/config` in a mounted project can be changed, and the commands in them then run with the host user's permissions the next time you run `git` on that project on the host. The same applies to scripts in `Makefile` and `package.json`, `.envrc`, and editor task configuration. You can turn on ".git 只读" (.git read-only; `--git-readonly` on the command line) when creating or editing a slot, at the cost of not being able to commit inside the slot; see the [CLI documentation](docs/cli.md). For other files, review the changes made in the slot before running or loading them on the host.
- **Credentials.** Node passwords are not shown again once saved. Subscription URLs and the content of local subscriptions are shown only when you edit a subscription's source (`sub show` on the command line). On the command line, credentials are read from files and never appear in arguments. The data directory is mode 0700 and contains these credentials; back it up and store it with care.
- **Where it has been run.** Used for real on RHEL 8.6 and Ubuntu with real subscriptions and residential landing nodes, including installing Claude Code in a slot, logging in and daily use, and the host tmux bridge. The macOS binaries are only known to compile; they have not been run. Hosts with SELinux container labelling enabled have not been tried. Every push also runs the unit tests and an end-to-end test with fake nodes on GitHub Actions.

## License and credits

Released under the [MIT License](LICENSE). This repository provides the release archives, user documentation and install script; it does not contain the source code.

- Special thanks to [Resin](https://github.com/Resinat/Resin) (MIT): the web UI's layout, colours, fonts and styles come from its frontend, and the overview, card-plus-detail pages and the subscription and node tables follow its design. The share-link parser is adapted from its subscription parser. The files taken, the changes and the full licence are in [web/NOTICE.md](web/NOTICE.md) and [internal/subscription/NOTICE.md](internal/subscription/NOTICE.md).
- The frontend build configuration and the behaviour of a few base components come from [Claude-Hydra](https://github.com/jin-yu-liu/Claude-Hydra) (MIT), which also informed the original UI skeleton and subscription import. See [web/NOTICE.md](web/NOTICE.md).
- Flag graphics are from [country-flag-icons](https://gitlab.com/catamphetamine/country-flag-icons) (MIT), charts use [recharts](https://github.com/recharts/recharts) (MIT), and the fonts are Sora and Manrope (SIL OFL 1.1).
- The gateway core is [Mihomo](https://github.com/MetaCubeX/mihomo).
- The host bridge uses [tmux-mcp](https://github.com/bnomei/tmux-mcp) (MIT), installed in the worker image through npm. The [tmux](https://github.com/tmux/tmux) (ISC) in the image comes from the distribution's package, or is built from the official source when you build the image locally. This repository contains none of their code.
- The package selection of the default worker image follows Claude Code's official dev container; the Dockerfile is written from scratch.

The `licenses/` directory in each release archive carries the licence notices for third-party code shipped with the binary.
