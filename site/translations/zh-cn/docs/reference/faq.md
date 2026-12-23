---
title: "常见问题"
description: "关于 LeapMux 常见问题的简短解答：费用、订阅、遥测数据、支持的电脑和智能体、worktree、手机、其他机器以及数据。"
type: docs
weight: 5
source_blob: 2a92f1816cbad3f3908517138c62c29758efb96b
---

本页简要解答常见问题。每个解答都链接到包含详细信息的页面。

## 费用、许可证与隐私 {#cost-license-and-privacy}

### LeapMux 会使用我的 Claude 或 ChatGPT 订阅吗？ {#does-leapmux-use-my-claude-or-chatgpt-subscription}

会。LeapMux 运行的是您已安装并登录的智能体程序，因此订阅或 API 密钥都可以照常使用。LeapMux 本身没有订阅服务，也不出售 token。所需的准备工作请参阅[启动智能体](/docs/agents/start-an-agent/)。

### LeapMux 是免费的吗？它采用什么许可证？ {#is-leapmux-free-and-what-is-its-license}

LeapMux 是免费的，在公司内部用于工作也同样免费。其许可证 FSL-1.1-ALv2 属于源码可用（source-available），而不是开源。不得在与 LeapMux 竞争的商业产品中向他人提供 LeapMux。每个版本在 2 年后转为采用 Apache 2.0 许可证。许可证的说明请参阅[法律信息](/docs/reference/legal/)。

### LeapMux 会发送遥测数据吗？ {#does-leapmux-send-telemetry}

不会。该软件不会向项目方发送任何使用情况报告、分析数据或崩溃报告。[隐私](/privacy/)页面列出了某些功能向其他公司发送的少量请求。

### Hub 能读取我的代码或聊天吗？ {#can-the-hub-read-my-code-or-my-chats}

Hub 是在您的应用与智能体所在机器之间传递消息的服务器。这些消息经过端到端加密，因此，如果 Hub 只是被动监听这些消息，就无法读取其内容。但被他人控制的 Hub 能以您的身份执行操作，原因请参阅[信任模型](/docs/security/trust-model/)。

## 安装与设置 {#install-and-set-up}

### 我需要服务器吗？ {#do-i-need-a-server}

不需要。LeapMux Desktop 可以在一台电脑上运行所有组成部分。如果有多人使用 LeapMux，或者您必须在自己的电脑关机时使用一台无法通过 SSH 访问的机器，服务器就能派上用场。请参阅[选择部署方式](/docs/getting-started/choose-a-setup/)。

### 哪些电脑可以运行 LeapMux？ {#which-computers-can-run-leapmux}

LeapMux 可以在搭载 Apple 芯片的 Mac 上运行，也可以在 Windows 和 Linux 上运行。搭载 Intel 处理器的 Mac 没有可用的下载版本。[安装 LeapMux](/docs/getting-started/installation/) 列出了支持的系统和处理器。

### 我应该使用桌面应用还是浏览器？ {#should-i-use-the-desktop-app-or-a-browser}

两者显示相同的界面。在您自己的电脑上使用桌面应用无需登录，而浏览器可以在任何设备上使用。如果您的 Hub 由他人运行，则桌面应用更安全，因为[它不运行来自该 Hub 的任何代码](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from)。

### LeapMux 与 tmux 等工具相比有何不同？ {#how-does-leapmux-compare-with-tmux-and-other-tools}

`tmux` 显示每个智能体的终端。LeapMux 显示聊天以及每次编辑的差异，并且可以为每个智能体提供单独的 Git worktree。[对比](/compare/)介绍了六种工具，并说明各自更适合哪些情况。

### 哪些编程智能体可以与 LeapMux 配合使用？ {#which-coding-agents-work-with-leapmux}

LeapMux 为 {{< agent-provider-count >}} 种智能体提供聊天视图。其他任何智能体都可以在终端标签页中运行。[智能体功能矩阵](/docs/reference/agent-feature-matrix/)说明各项功能适用于哪些智能体。

{{< agent-logos >}}

### 如何安装智能体并登录？ {#how-do-i-install-an-agent-and-sign-in}

在运行智能体的机器上安装该智能体的程序。在终端中启动一次并完成登录，LeapMux 会使用该登录信息。[支持的智能体](/agents/)为每种智能体都提供了单独的页面。

### 为什么我的智能体没有出现在 launcher 中？ {#why-does-my-agent-not-appear-in-the-launcher}

LeapMux 在您选择的机器上没有找到该智能体的程序。在该机器上打开新的终端（在 Windows 上使用 PowerShell，而不是 WSL），检查智能体的命令（例如 `claude`）能否运行，然后点击智能体列表搜索框旁边的刷新按钮。其他原因请参阅[解决智能体与终端问题](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher)。

### API 密钥或其他环境变量应该放在哪里？ {#where-do-i-put-an-api-key-or-another-environment-variable}

将其放在运行智能体的机器上的 shell 启动文件中，例如 `~/.zshrc`。LeapMux 通过您的 shell 启动每个智能体，因此新智能体会获得该变量，正在运行的智能体则在您使用 **Restart Agent…** 后获得该变量。如果智能体仍未获得该变量，请参阅[解决智能体与终端问题](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent)。

### 能否为一个智能体使用两个账户或其他 API 端点？ {#can-i-use-two-accounts-or-another-api-endpoint-for-one-agent}

LeapMux 没有相应的设置，因为每个智能体都使用其自身程序的账户和端点。如需使用其他端点，请在该程序的配置中设置，或通过 shell 启动文件中的变量设置。如需同时使用第二个账户，请在[另一台机器](/docs/machines/ssh-hosts/)上运行该智能体。

### 如何更新或卸载 LeapMux？ {#how-do-i-update-or-remove-leapmux}

LeapMux Desktop 不会自动更新。请直接安装新版本以覆盖旧版本；如果是通过 Homebrew 安装的，请运行 `brew upgrade`。[安装 LeapMux](/docs/getting-started/installation/) 提供了各个系统的步骤，也包括卸载步骤。

## 使用智能体 {#work-with-agents}

### 智能体无需询问我即可执行哪些操作？ {#what-can-an-agent-do-without-asking-me}

这取决于智能体及其模式，launcher 会在您启动之前显示该模式。LeapMux 绝不会自行关闭审批，但有些智能体（例如 Pi）没有审批功能。各种模式的说明请参阅[权限与审批](/docs/agents/permissions/)。

### 我的智能体会覆盖彼此的文件吗？ {#do-my-agents-overwrite-each-others-files}

如果它们在同一个文件夹中工作，就有可能互相覆盖文件。在 launcher 中选择 **Create New Worktree**，即可为智能体提供单独的文件和分支。具体方法请参阅 [Worktree 与分支](/docs/workspace/worktrees-and-branches/)。

### 为什么新的 worktree 中没有 `.env` 和 `node_modules`？ {#why-does-my-new-worktree-have-no-env-and-no-node_modules}

新的 worktree 只包含您已提交的文件，LeapMux 不会复制被忽略的文件。请让智能体先复制 `.env` 并安装依赖项。[准备新的 worktree](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree) 提供了一条可以直接粘贴的消息。

### 如何将对更改的评论发送给智能体？ {#how-do-i-send-comments-on-a-change-to-the-agent}

打开差异，选中相应的行，将其引用到消息中并附上说明。具体步骤请参阅[审查更改并发送评论](/docs/guides/review-a-change/)。

### 如何向智能体指出有问题的按钮？ {#how-do-i-show-the-agent-a-broken-button}

在 LeapMux 的浏览器标签页中打开该页面，点选该按钮，然后将其连同说明一起发送给智能体。具体步骤请参阅[点选页面元素并修复](/docs/guides/fix-a-page-element/)。

### 如何创建拉取请求？ {#how-do-i-open-a-pull-request}

LeapMux 没有拉取请求功能。请让智能体创建，或在终端标签页中运行 `gh pr create` 等工具。从差异到拉取请求的过程请参阅[审查更改并发送评论](/docs/guides/review-a-change/)。

### 如何知道智能体需要我处理？ {#how-do-i-know-that-an-agent-needs-me}

左侧边栏会列出每个等待您处理的标签页，按 `⇧⌘A` / `Ctrl+Shift+A` 可以跳转到下一个。当智能体完成工作或向您提问时，LeapMux 还会播放提示音。它不会向手机发送推送消息。请参阅[管理 workspace](/docs/workspace/workspaces/#see-which-tabs-need-you)。

### 如何移除占满磁盘的旧 worktree？ {#how-do-i-remove-old-worktrees-that-fill-my-disk}

在 LeapMux 终端中，`leapmux worktree list` 会输出仓库的所有 worktree，`leapmux worktree remove <path>` 会删除一个 worktree 及其分支。该命令会拒绝删除未提交的更改，以及不存在于其他任何地方的提交。如需了解如何在应用中操作，请参阅[清理旧的 worktree](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees)。

## 其他设备、机器与用户 {#other-devices-machines-and-people}

### 关闭 LeapMux 或笔记本电脑睡眠后，智能体会继续运行吗？ {#do-my-agents-keep-running-when-i-close-leapmux-or-when-my-laptop-sleeps}

关闭 LeapMux Desktop 的窗口时，其智能体会停止，除非启用了 **Tray icon**（在 Mac 上为 **Menu bar icon**）。运行智能体的电脑睡眠时，智能体会等待，直到电脑被唤醒。[哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)涵盖了所有情况。

### 重启电脑后会恢复哪些内容？ {#what-comes-back-after-i-restart-the-computer}

您的 workspace、标签页和聊天都会恢复，每个智能体会继续其对话。shell 及其中的程序会因重启而终止，但标签页会保留最后的屏幕内容。详细信息请参阅[哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)。

### 可以在手机上使用 LeapMux 吗？ {#can-i-use-leapmux-from-my-phone}

可以，在手机的网页浏览器中使用。手机必须能够访问运行 LeapMux 的电脑，并且您需要先设置密码。具体步骤请参阅[使用手机或其他电脑](/docs/machines/phone-and-other-devices/)。

### 可以使用位于 NAT 或防火墙后面的机器吗？ {#can-i-use-a-machine-behind-nat-or-a-firewall}

可以。该机器会主动向外连接到您托管的 Hub，因此无需在其上开放任何端口。具体步骤请参阅[添加无法通过 SSH 访问的机器](/docs/machines/outbound-worker/)。

### 其他人可以使用我的 LeapMux 吗？ {#can-other-people-use-my-leapmux}

LeapMux Desktop 和 `leapmux up` 只有一个账户，供一个人使用。如果有多人使用，请运行一个 Hub，并为每个人创建账户。他们无法看到彼此的 workspace。请参阅[在自己的服务器上托管 Hub](/docs/guides/host-a-hub/)。

## 数据与问题 {#data-and-problems}

### LeapMux 将我的数据保存在哪里？ {#where-does-leapmux-keep-my-data}

保存在您自己的机器上：在 macOS 和 Linux 上位于 `~/.local/share/leapmux`，在 Windows 上位于 `%LOCALAPPDATA%\leapmux\data`。运行智能体的机器保存聊天和终端输出。各项数据的具体位置请参阅[加密与数据](/docs/security/encryption-and-data/)。

### LeapMux 适合日常工作使用吗？ {#is-leapmux-ready-for-daily-work}

LeapMux 是预发布软件，新版本可能会更改命令和设置。更新之前请备份数据。具体方法请参阅[升级、备份与移除](/docs/self-hosting/upgrade-backup-remove/)。

### 如果某项功能无法正常工作，应该怎么办？ {#what-do-i-do-when-something-does-not-work}

在[故障排查](/docs/troubleshooting/)中查找相应的现象，该页面还说明了日志的位置。如果该页面未能解决问题，请在 [GitHub Issues](https://github.com/leapmux/leapmux/issues) 中报告错误，或在 [GitHub Discussions](https://github.com/leapmux/leapmux/discussions) 中提问。
