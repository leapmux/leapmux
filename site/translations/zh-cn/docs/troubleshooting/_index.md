---
title: "故障排查"
description: "根据屏幕上看到的现象，执行一项不会更改任何内容的检查，然后前往包含解决方法的页面。本页还说明日志的位置，以及如何报告问题。"
type: docs
weight: 10
sidebar:
  open: false
source_blob: 4a317fad0aa19db18c8896a0ec578f22e352d60f
---

在下面的表格中找到您看到的现象，并执行旁边列出的检查。然后点击该现象，打开对应的解决方法。这些检查都不会更改您的部署。

## 最常见的问题 {#the-most-frequent-problems}

以下检查不需要 `leapmux` 命令。

| 现象 | 首先检查 |
| --- | --- |
| [启动器显示“No agents available”，或者缺少您的智能体](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | 在 LeapMux 中打开终端标签页，并在其中启动您的智能体，例如运行 `claude`。 |
| [关闭窗口后，智能体停止运行](/docs/troubleshooting/desktop-app/#my-agents-stopped-when-i-closed-the-window) | **Preferences → Desktop** 中的 **Menu bar icon**（macOS）或 **Tray icon** 是否已开启？ |
| [发送消息后，智能体没有任何动作](/docs/troubleshooting/agents-and-terminals/#my-message-waits-and-the-agent-does-nothing) | 查看 composer（聊天的消息输入框）上方。智能体是否在向您提问，或者队列是否已暂停？ |
| [**Workers** 分区中的机器显示红点](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline) | 这台机器是否已开机、未处于睡眠状态，并已连接到网络？ |
| [LeapMux Desktop 无法连接](/docs/troubleshooting/desktop-app/) | 阅读 **Connect** 按钮下方的消息。 |

## 找到对应的页面 {#find-the-right-page}

```mermaid
flowchart TD
  Open{"LeapMux 能打开吗？"}
  Open -- "不能，桌面应用无法打开" --> Desktop["LeapMux Desktop"]
  Open -- "不能，网页无法打开" --> Services["服务与容器"]
  Open -- "无法登录" --> Auth["登录与数据"]
  Open -- "能" --> Machine{"机器是否已连接？"}
  Machine -- "否" --> Network["机器与网络"]
  Machine -- "是" --> What{"哪个部分无法正常工作？"}
  What -- "智能体或终端" --> Agents["智能体与终端"]
  What -- "artifact 或其预览" --> Artifacts["Artifact"]

  click Desktop "/docs/troubleshooting/desktop-app/"
  click Services "/docs/troubleshooting/services-and-containers/"
  click Auth "/docs/troubleshooting/auth-and-data/"
  click Network "/docs/troubleshooting/workers-and-network/"
  click Agents "/docs/troubleshooting/agents-and-terminals/"
  click Artifacts "/docs/troubleshooting/artifacts/"
```

在左侧边栏的 **Workers** 分区中，绿点表示该机器已连接。

## 确定要检查哪台机器 {#know-which-machine-to-check}

LeapMux 由三个部分组成，它们可以分别在三台不同的电脑上运行。只有在正确的电脑上执行检查，检查才有用。

| 组成部分 | 作用 | 运行位置 |
| --- | --- | --- |
| 应用 | 显示您的标签页 | 您面前的电脑或手机 |
| Worker | 运行您的智能体和终端 | 存放代码的机器 |
| Hub | 连接应用与 Worker，并保存您的账户 | 服务器 |

以 Solo 模式使用 LeapMux Desktop，或者使用 `leapmux up` 时，这三个部分都在同一台电脑上运行。

如果您已有 [`leapmux` 命令](/docs/cli/cli-guide/)，请先在您面前的电脑上运行 `leapmux doctor`。它会检查 Hub、您的登录状态、各台机器的密钥，以及每台已连接的机器。LeapMux 的终端标签页中已经提供该命令，但 LeapMux Desktop 的 `.AppImage` 版本除外。

`leapmux doctor` 可能会输出“no local daemon running”。如果您使用 LeapMux Desktop，或者 Hub 在另一台电脑上运行，这属于正常情况。

## LeapMux Desktop {#leapmux-desktop}

在运行该应用的电脑上执行以下检查。所有解决方法请参阅[解决 LeapMux Desktop 问题](/docs/troubleshooting/desktop-app/)。

| 现象 | 首先检查 |
| --- | --- |
| [应用无法打开](/docs/troubleshooting/desktop-app/#leapmux-desktop-does-not-open) | 在 macOS 和 Linux 上，从终端启动应用，并阅读其输出。 |
| [无法点击 **Connect**，并且应用要求授予“完全磁盘访问权限”](/docs/troubleshooting/desktop-app/#the-start-screen-asks-for-full-disk-access-macos) | 打开“系统设置”→“隐私与安全”→“完全磁盘访问权限”（Full Disk Access）。其中的 LeapMux Desktop 是否已开启？ |
| [“the data directory is in use by another instance”](/docs/troubleshooting/desktop-app/#the-start-screen-says-the-data-directory-is-in-use-by-another-instance) | `leapmux daemon solo status` |
| [“cannot reach Hub”](/docs/troubleshooting/desktop-app/#the-start-screen-says-cannot-reach-hub) | 在网页浏览器中打开同一地址。 |
| [应用打开时连接了错误的 Hub](/docs/troubleshooting/desktop-app/#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub) | 在登录页面上，查看“Hub:”后面的地址。 |
| [Linux 上没有托盘图标](/docs/troubleshooting/desktop-app/#the-tray-icon-does-not-appear-on-linux) | 阅读 **Preferences → Desktop** 中 **Tray icon** 下方的消息。 |
| [您自己的终端找不到 `leapmux`](/docs/troubleshooting/desktop-app/#a-terminal-says-that-leapmux-is-not-found) | 在 macOS 上，查看 **Preferences → Developer Tools** 中的 **Terminal** 列。这台电脑的开关是否已开启？ |

## 智能体与终端 {#agents-and-terminals}

所有解决方法请参阅[解决智能体与终端问题](/docs/troubleshooting/agents-and-terminals/)。

| 现象 | 首先检查 | 检查位置 |
| --- | --- | --- |
| [启动器中缺少某个智能体](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | `leapmux agent providers --worker name:<worker>` | 任意一台已登录的电脑 |
| [智能体无法启动](/docs/troubleshooting/agents-and-terminals/#the-agent-fails-to-start) | 在终端标签页中启动同一智能体，并阅读其错误信息。 | 运行该智能体的机器 |
| [发送给 ZCode 的第一条消息失败](/docs/troubleshooting/agents-and-terminals/#the-first-message-to-zcode-fails) | 打开 ZCode 桌面应用。您是否已在其中登录？ | 运行该智能体的机器 |
| [命令或 API 密钥在您的终端中可用，但在智能体中不可用](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent) | 在 LeapMux 的新终端标签页中运行该命令。 | 运行该智能体的机器 |
| [标签页消失了](/docs/workspace/tabs/#a-tab-is-gone) | 打开标签栏的箭头菜单。能否点击 **Reopen Closed Tab**？ | 应用 |
| [终端不接受输入，并显示“Press Enter to restart”](/docs/troubleshooting/agents-and-terminals/#a-terminal-takes-no-input-and-shows-press-enter-to-restart) | shell 已结束。查看该消息上方的输出内容。 | 应用 |
| [启动器中缺少您的 shell](/docs/troubleshooting/agents-and-terminals/#my-shell-does-not-appear-in-the-launcher) | `leapmux terminal shells --worker name:<worker>` | 任意一台已登录的电脑 |
| [`leapmux` 提示“no Hub selected”](/docs/troubleshooting/agents-and-terminals/#leapmux-says-no-hub-selected) | `leapmux whoami` | 出现该错误的标签页或终端 |
| [“This Worker cannot run a browser”](/docs/self-hosting/worker-browser/) | 阅读标签页中该消息下方的原因。 | 应用 |

## 机器与网络 {#machines-and-network}

所有解决方法请参阅[解决机器与网络问题](/docs/troubleshooting/workers-and-network/)。

如果某台机器离线，请按以下顺序执行检查。请将 `https://hub.example.com` 替换为您的 Hub 的地址。

1. 在任意一台已登录的电脑上，`leapmux worker list` 会显示 Hub 能看到哪些机器。
2. 在该机器上，`leapmux daemon worker status` 会显示 Worker 是否正在运行，以及是否已注册。
3. 在该机器上，`leapmux daemon worker logs -n 100` 会显示它无法连接的原因。
4. 在该机器上，`curl -sI https://hub.example.com/` 会显示 Hub 是否有响应。

如果该机器是通过 SSH 添加的，请在一台已登录的电脑上运行 `leapmux ssh list`，以代替第二项和第三项检查。然后请参阅[机器无法通过 SSH 连接](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh)。

| 现象 | 首先检查 | 检查位置 |
| --- | --- | --- |
| [Hub 拒绝注册密钥](/docs/machines/outbound-worker/#when-registration-fails) | `leapmux admin worker reg-key list` | 管理员的电脑 |
| [“Worker public key changed”](/docs/troubleshooting/workers-and-network/#leapmux-says-worker-public-key-changed) | `leapmux worker pins list` | 显示该消息的电脑 |
| [“SSH host key changed”](/docs/machines/ssh-hosts/#ssh-host-key-changed) | `ssh-keygen -l -F <host>` 会输出旧密钥。 | 发起 SSH 连接的电脑 |
| [某台机器显示“Connection interrupted”](/docs/troubleshooting/workers-and-network/#a-machine-is-online-but-says-connection-interrupted) | 这台电脑是否曾进入睡眠状态，或者更换过网络？ | 应用 |
| [机器的日志中出现 HTTP 401 或 403](/docs/troubleshooting/workers-and-network/#http-401-or-http-403) | `leapmux daemon worker status` | 该机器 |
| [页面可以加载，但终端始终为空](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect) | `leapmux daemon hub logs -n 100` | 服务器 |
| [Hub 在代理后面时，需要反复登录](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy) | `leapmux admin settings get public_url` | 管理员的电脑 |
| [所有会话都显示代理的地址](/docs/troubleshooting/workers-and-network/#all-sessions-show-the-address-of-the-proxy) | 查看 **Preferences → Administration → Network Access** 中的受信任的代理。 | 应用（以管理员身份） |

## 登录与数据 {#sign-in-and-data}

所有解决方法请参阅[解决登录与数据问题](/docs/troubleshooting/auth-and-data/)。

| 现象 | 首先检查 | 检查位置 |
| --- | --- | --- |
| [Hub 拒绝您的密码](/docs/troubleshooting/auth-and-data/#the-hub-refuses-my-password) | `leapmux admin user get <user>` | 管理员的电脑 |
| [LeapMux 要求创建首个管理员](/docs/troubleshooting/auth-and-data/#leapmux-asks-me-to-create-the-first-administrator) | 这是新的 Hub 吗？如果不是，则说明 Hub 启动时使用了空的数据目录。 | 服务器 |
| [登录页面没有 **Sign Up** 链接](/docs/troubleshooting/auth-and-data/#i-cannot-create-an-account) | `leapmux admin settings get signup_enabled` | 管理员的电脑 |
| [无法使用通行密钥](/docs/troubleshooting/auth-and-data/#the-passkey-option-is-missing-or-disabled) | Hub 的地址是否使用 HTTPS，并且使用主机名而不是 IP 地址？ | 应用 |
| [浏览器没有显示您的通行密钥](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey) | 通行密钥是在这台设备上，还是在另一台设备上？ | 浏览器 |
| [通过登录提供方登录失败，或者缺少其按钮](/docs/troubleshooting/auth-and-data/#a-sign-in-with-github-google-or-another-provider-fails) | `leapmux admin idp list` | 管理员的电脑 |
| [命令或应用报告 `permission_denied`](/docs/troubleshooting/auth-and-data/#an-app-or-a-command-has-no-permission) | `leapmux auth status` | 运行该命令的电脑 |
| [应用报告 `invalid_grant`](/docs/troubleshooting/auth-and-data/#an-app-lost-its-access-invalid_grant) | `leapmux auth credentials` | 任意一台已登录的电脑 |
| [重启后，您的工作空间消失](/docs/troubleshooting/auth-and-data/#my-workspaces-and-accounts-are-gone-after-a-restart) | `leapmux daemon hub status`，或者使用 `docker inspect <container>` 查看卷 | 服务器 |
| [还原备份后，Hub 无法启动](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore) | `leapmux daemon hub logs -n 100` | 服务器 |
| [浏览器或应用的本地存储已损坏](/docs/troubleshooting/auth-and-data/#local-browser-or-app-storage-is-corrupted) | 打开 **Menu → Troubleshooting…** 并重置本地存储。 | 应用 |

## 服务与容器 {#services-and-containers}

在运行服务或容器的电脑上执行以下检查。`<mode>` 为 `solo`、`hub`、`worker` 或 `dev`。所有解决方法请参阅[解决服务与容器问题](/docs/troubleshooting/services-and-containers/)。

| 现象 | 首先检查 |
| --- | --- |
| [“Startup wait expired”](/docs/troubleshooting/services-and-containers/#startup-wait-expired) | `leapmux daemon <mode> status` |
| [“Shutdown could not be confirmed.”](/docs/troubleshooting/services-and-containers/#shutdown-could-not-be-confirmed) | `leapmux daemon <mode> status` |
| [电脑重启或 LeapMux 崩溃后，LeapMux 没有运行](/docs/troubleshooting/services-and-containers/#leapmux-does-not-run-after-a-reboot-or-a-crash) | `leapmux daemon <mode> status` |
| [更改 Windows 密码后，服务无法启动](/docs/troubleshooting/services-and-containers/#windows-refuses-the-password) | `leapmux daemon <mode> status` |
| [“the data directory … belongs to …”](/docs/troubleshooting/services-and-containers/#the-data-directory--belongs-to-) | `leapmux daemon <mode> status --data-dir <path>` |
| [端口 4327 已被占用](/docs/troubleshooting/services-and-containers/#address-already-in-use) | 在 macOS 和 Linux 上运行 `sudo lsof -nP -iTCP:4327`，在 Windows 上运行 `netstat -ano` |
| [另一台电脑或手机无法打开 LeapMux](/docs/troubleshooting/services-and-containers/#another-computer-cannot-open-leapmux) | `leapmux daemon <mode> status` 会显示地址。包含 `127.0.0.1` 的地址只能在同一台电脑上使用。 |
| [容器立即停止，或者无法写入数据](/docs/troubleshooting/services-and-containers/#a-container-stops-immediately) | `docker logs <container>` |

## Artifact {#artifacts}

所有解决方法请参阅[解决 artifact 问题](/docs/troubleshooting/artifacts/)。

| 现象 | 首先检查 | 检查位置 |
| --- | --- | --- |
| [智能体无法发布 artifact](/docs/troubleshooting/artifacts/#an-agent-or-a-terminal-cannot-publish-an-artifact) | `leapmux whoami` | 同一机器上的终端标签页 |
| [CSV 或 TSV 表格显示错误](/docs/troubleshooting/artifacts/#a-table-shows-an-error-instead-of-rows) | 查看消息中的记录编号。 | 应用 |
| [“Cannot open the artifact link”](/docs/troubleshooting/artifacts/#a-revision-link-does-not-open) | 您是否已使用创建该链接的账户登录？ | 应用 |
| [HTML 预览始终为静态](/docs/troubleshooting/artifacts/#an-html-preview-stays-static-or-does-not-run) | 阅读预览上方的消息。 | 应用 |

## 让智能体查找原因 {#ask-an-agent-to-find-the-cause}

LeapMux 中的智能体可以为您执行这些检查。在出现问题的机器上打开一个智能体，然后发送以下提示词，并在最后一行描述问题。

{{< copy-prompt label="让编程智能体诊断 LeapMux" >}}
阅读 https://leapmux.dev/docs/troubleshooting/index.md 并找出 LeapMux 未按预期工作的原因。只运行读取信息的命令，不要更改任何内容。告诉我原因、依据和解决方法。问题是：
{{< /copy-prompt >}}

## 查找日志 {#find-the-logs}

| 运行的部分 | 如何读取日志 |
| --- | --- |
| LeapMux Desktop | 点击 **Menu** 按钮（☰），选择 **About LeapMux Desktop…**，然后点击 **Open Log Folder**。[如果应用无法打开](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is)，请自行打开该文件夹。 |
| `leapmux up` | `leapmux daemon solo logs` |
| Worker | `leapmux daemon worker logs` |
| Hub | `leapmux daemon hub logs` |
| 容器 | `docker logs <container>` |

在运行相应部分的电脑上执行命令。添加 `-n 500` 可以显示更多行，添加 `-f` 可以实时查看新增的行。`leapmux up`、Worker 和 Hub 的日志文件位于 `~/.local/state/leapmux/<mode>/logs/`，在 Windows 上则位于 `%LOCALAPPDATA%\leapmux\state\<mode>\logs`。

如果从后台服务的日志中看不出问题的原因，请让 LeapMux 写入更详细的信息。此时，Worker 的日志还会包含您的聊天文本和文件内容，因此请勿公开该日志。在以下步骤中，`<mode>` 为 `solo`、`hub` 或 `worker`：

1. 等待该电脑上的智能体和终端完成工作，因为第 3 步中的重启会使它们停止。重启 Hub 不会停止任何智能体。
2. 将 `log_level: debug` 这一行添加到[配置文件](/docs/self-hosting/configuration/#set-a-startup-option) `~/.config/leapmux/<mode>/<mode>.yaml`。如果该文件不存在，请创建它。
3. 运行 `leapmux daemon <mode> restart`。
4. 重复之前的操作，然后再次阅读日志。
5. 删除这一行，并再次重启。否则，LeapMux 会继续写入调试日志。

## 报告问题 {#report-a-problem}

[在 GitHub 上提交 issue](https://github.com/leapmux/leapmux/issues)，并提供以下信息：

1. 您执行的操作、预期的结果，以及实际发生的情况。请复制完整的消息原文。
2. 版本。运行 `leapmux version`，或者点击 **Menu** 按钮（☰）并选择 **About LeapMux Desktop…**；在网页浏览器中则选择 **About…**。
3. 您的操作系统，以及运行 LeapMux 的方式：LeapMux Desktop、`leapmux up`、容器，或您自己的 Hub。
4. 出现问题时的那部分日志。

请先删除密码、令牌和私有路径，因为任何人都可以阅读 issue。
