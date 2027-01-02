---
title: "术语表"
description: "从 agent 到 worktree，说明 LeapMux 及其文档中各个术语的含义。每个条目都有简短的定义，并链接到详细说明该术语的页面。"
type: docs
weight: 6
source_blob: ce82ced4e3a4071415c7ea21701a39c1e627d92c
---

本页定义 LeapMux 及其文档中使用的术语。每个条目都链接到包含详细信息的页面。

## A {#a}

### Active client（活跃客户端） {#active-client}

在您的所有设备中，您最后使用的那一个窗口或浏览器标签页。智能体完成轮次时，只有活跃客户端会播放提示音。请参阅[轮次结束时播放提示音](/docs/workspace/attention/#hear-when-a-turn-ends)。

### Agent（智能体） {#agent}

代您编写代码和运行命令的程序，例如 Claude Code 或 Codex。LeapMux 可以运行 {{< agent-provider-count >}} 种不同的智能体，每个智能体都有自己的智能体标签页。LeapMux 使用您在机器上安装的命令来运行智能体。请参阅[与智能体聊天](/docs/agents/chat/)。

### Agent Skill {#agent-skill}

教智能体完成某项任务的说明文件，例如如何将工作拆分给多个智能体。LeapMux 附带一组 Agent Skill。请参阅 [Agent Skills](/docs/cli/agent-skills/)。

### App（应用） {#app}

请求访问您的 LeapMux 账户的程序，例如 `leapmux` 命令或您自己编写的工具。您可以在[授权同意页面](#consent-page)上允许或拒绝它请求的权限。请参阅[账户与已连接的应用](/docs/preferences/account/)。

### App registration（应用注册） {#app-registration}

Hub 上描述一个[应用](#app)的条目，包括应用的名称、可以返回的地址以及可以请求的权限。您自己的应用仅对您可见，管理员注册的面向整个 Hub 的应用对所有人可见。请参阅[应用授权](/docs/self-hosting/app-authorization/)。

### Approval prompt（审批请求） {#approval-prompt}

显示在 composer 上方的消息，智能体通过它询问是否可以执行某项操作，例如运行命令。在您答复之前，智能体会一直等待。请参阅[权限与审批](/docs/agents/permissions/#answer-an-approval-prompt)。

### Artifact {#artifact}

智能体或脚本保存在 LeapMux 中的文档，例如报告、示意图、表格、图片或网页。每次更改都会生成一个新版本。请参阅 [Artifact](/docs/workspace/artifacts/)。

### Artifact group（artifact 分组） {#artifact-group}

由相关 [artifact](#artifact) 组成的文件夹，例如一次测试运行的屏幕截图和报告。它可以包含子分组，其中的每个 artifact 都会保留各自的版本。请参阅 [Artifact 分组](/docs/workspace/artifact-groups/)。

### Automation（自动化） {#automation}

一项周期性任务，在您的某个 Worker 上启动智能体或执行终端命令。每个自动化都有自己的工作空间，并保存其运行列表。请参阅[自动化](/docs/automations/)。

## B {#b}

### Branch prefix（分支前缀） {#branch-prefix}

使用 **Create New Worktree** 或 **Create New Branch** 时，[自动化](#automation)为每次运行生成的分支名称的固定开头部分，例如 `automation/ci`。请参阅[创建自动化](/docs/automations/create-an-automation/)。

### Browser tab（浏览器标签页） {#browser-tab}

显示网页的标签页。浏览器在您的某台机器上运行，因此网页可以来自该机器的 `localhost`，并且您和智能体都可以使用它。请参阅[浏览器标签页](/docs/workspace/browser/)。

## C {#c}

### Channel（通道） {#channel}

您的应用与一个 Worker 之间的加密连接。Hub 会转发其中的数据，但无法读取。请参阅[密码学](/docs/security/cryptography/)。

### Checkout {#checkout}

包含 Git 仓库工作副本的目录。它可以是由 `git clone` 创建的主 checkout，也可以是链接的 [worktree](#worktree)。请参阅 [Worktree 与分支](/docs/workspace/worktrees-and-branches/)。

### Child tab（子标签页） {#child-tab}

从属于另一个标签页的标签页，例如由第一个智能体打开的第二个智能体。侧边栏将其显示在父标签页下方，关闭父标签页时也会关闭子标签页。请参阅[打开标签页](/docs/workspace/open-a-tab/#open-a-child-tab)。

### Composer {#composer}

聊天下方的消息输入框，包括 **+** 菜单、**Send** 按钮和状态栏。请参阅[与智能体聊天](/docs/agents/chat/)。

### Condition（条件） {#condition}

[自动化](#automation)上可选的 **Only if** shell 命令，在每次按计划或由检查触发的运行之前执行。退出码 `0` 允许运行，`1` 跳过运行，`2` 或更高则视为错误。请参阅[检查与条件](/docs/automations/checks/)。

### Connected app（已连接的应用） {#connected-app}

您已允许其使用您账户的[应用](#app)。它在每台运行该应用的机器上都持有单独的凭据，因此可以只终止其中一台机器的访问权限。请参阅[账户与已连接的应用](/docs/preferences/account/#connected-apps)。

### Consent page（授权同意页面） {#consent-page}

Hub 用来显示[应用](#app)所请求内容的页面，带有 **Deny** 和 **Allow** 按钮。请参阅[账户与已连接的应用](/docs/preferences/account/#decide-whether-to-allow-an-app)。

## D {#d}

### Delegation token（委派令牌） {#delegation-token}

`leapmux` 命令使用的凭据，使其无需登录即可在 Worker 的标签页中工作。Worker 为其所有智能体和终端持有一个委派令牌。该令牌在您的所有 Worker 和工作空间上以您的身份执行操作，但不能更改您的账户，也不能管理 Hub 或 Worker。当 Worker 上最后一个智能体或终端关闭时，令牌失效。请参阅[登录与权限提升](/docs/security/authentication/)。

### Distributed mode（Distributed 模式） {#distributed-mode}

LeapMux 的一种运行方式：Hub 在一台电脑上运行，Worker 在其他电脑上运行。与之相对的是 [Solo 模式](#solo-mode)。请参阅[选择部署方式](/docs/getting-started/choose-a-setup/)。

### Draft（草稿） {#draft}

尚未启动的新标签页。LeapMux 会在当前浏览器中保留其文本和选项，最多 30 天。请参阅[打开标签页](/docs/workspace/open-a-tab/#drafts)。

## E {#e}

### Effort（推理强度） {#effort}

决定智能体在行动之前思考多少的设置。可用的级别取决于模型。请参阅[与智能体聊天](/docs/agents/chat/#effort)。

### Elevation（权限提升） {#elevation}

验证身份后的一段时间，时长为 {{< duration elevation-window >}}。在此期间，LeapMux 允许进行敏感操作，例如设置新密码。可以使用密码或通行密钥验证身份。如果账户两者都没有，则需要在其关联的提供方重新登录。这种验证也称为 step-up（额外身份验证）。请参阅[登录与权限提升](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)。

### End-to-end encryption（端到端加密） {#end-to-end-encryption}

从您的应用到您的 Worker 的加密，使两者之间的 Hub 无法读取您的聊天、终端和文件。它使用的算法也能抵御量子计算机的攻击。请参阅[信任模型](/docs/security/trust-model/)。

### Event（事件） {#event}

**Starts on** 下方的定时计划、检查命令或 webhook，用于启动[自动化](#automation)的一次[运行](#run)。同一个自动化上的多个事件按“或”（OR）关系生效。请参阅[创建自动化](/docs/automations/create-an-automation/)。

## F {#f}

### Floating window（浮动窗口） {#floating-window}

LeapMux 内部的窗口，位于 tile 之上，可以移动和调整大小。它包含标签页，也可以有自己的 tile。请参阅 [Tile 与浮动窗口](/docs/workspace/layout/#float-a-tab-above-the-tiles)。

### Frontend {#frontend}

LeapMux 中您所看到的部分：浏览器中的网页，或者 LeapMux Desktop 的窗口。请参阅 [LeapMux 的工作原理](/docs/getting-started/how-it-works/)。

## G {#g}

### Gateway Worker（网关 Worker） {#gateway-worker}

负责建立与另一台机器的 SSH 连接的 Worker。它使用自己所在电脑的 SSH 密钥和 SSH 配置。请参阅[通过 SSH 添加机器](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)。

### Git mode（Git 模式） {#git-mode}

启动器中的选项，决定新标签页在哪里工作：在您选择的文件夹中、在另一个分支上，或者在 [worktree](#worktree) 中。默认选项为 **Use Current State**。请参阅 [Worktree 与分支](/docs/workspace/worktrees-and-branches/#the-five-git-modes)。

### Grid（网格） {#grid}

划分为多行多列的 tile，最多 20 行 20 列。请参阅 [Tile 与浮动窗口](/docs/workspace/layout/#make-a-grid)。

## H {#h}

### Hub {#hub}

将您的浏览器与您的 Worker 连接起来的服务器。它保存账户、工作空间和布局。对于您的聊天、文件、工作空间标题和共享记忆，它只能看到加密后的形式。请参阅 [LeapMux 的工作原理](/docs/getting-started/how-it-works/)。

## I {#i}

### Input queue（输入队列） {#input-queue}

等待智能体处理的消息列表。可以更改消息的顺序、编辑消息、设置定时发送，以及暂停队列。请参阅[消息排队、定时发送与引导智能体](/docs/agents/input-queue/)。

## L {#l}

### Landmark（标记点） {#landmark}

聊天中可以跳转到的位置，例如您的某条消息、某个错误或某个轮次的结尾。请参阅[在长聊天中定位](/docs/agents/transcript-navigation/)。

### Launch defaults（启动默认值） {#launch-defaults}

您在 **Preferences → Agents** 中面向整个账户设置的初始智能体、模型、推理强度和权限，适用于新建智能体标签页、其他智能体打开的智能体以及新自动化。请参阅[启动默认值](/docs/agents/permissions/#launch-defaults)。

### Launcher（启动器） {#launcher}

用于打开智能体、终端或浏览器标签页的表单。可以在其中选择机器、文件夹和各种选项。请参阅[启动智能体](/docs/agents/start-an-agent/)。

### `leapmux` 命令 {#leapmux-command}

LeapMux 的命令行。您在应用中执行的操作，都可以用它在 shell 中完成。它的简称是 `lmx`。LeapMux 的标签页中已自带该命令，但使用 LeapMux Desktop 的 `.AppImage` 文件时除外。请参阅[使用命令行](/docs/cli/cli-guide/)。

### LeapMux Desktop {#leapmux-desktop}

适用于 macOS、Windows 和 Linux 的应用。它可以在您的电脑上运行所有组成部分，也可以连接到另一台电脑上的 Hub。请参阅[安装 LeapMux](/docs/getting-started/installation/)。

### Local Worker（本地 Worker） {#local-worker}

在您使用远程 Hub 时，LeapMux Desktop 可以在您的电脑上运行的 Worker。通过 **Run local Worker on this device** 启用。请参阅[偏好设置](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub)。

## N {#n}

### Network Worker（网络 Worker） {#network-worker}

为浏览器标签页提供网络的第二个 Worker，而浏览器本身在另一个 Worker 上运行。请参阅[浏览器标签页](/docs/workspace/browser/#use-the-network-of-another-machine)。

## P {#p}

### Permission（权限） {#permission}

[应用](#app)可以对您的账户执行的一项操作，例如 `file:read` 或 `terminal:write`。对应的技术术语是 scope。任何权限都不会让应用获得超过您自身的权限。请参阅[应用授权](/docs/self-hosting/app-authorization/#permissions)。

### Permission mode（权限模式） {#permission-mode}

智能体的一项设置，决定它在什么情况下先询问您再行动。每种智能体都有自己的模式。请参阅[权限与审批](/docs/agents/permissions/)。

### Permission preset（权限预设） {#permission-preset}

一次性设定智能体所有权限设置的选项，无论该智能体如何称呼这些设置。例如 **Smart permissions** 和 **Bypass permissions**。请参阅[权限与审批](/docs/agents/permissions/)。

### Pin（固定） {#pin}

将某个对象固定在原位的标记。固定的标签页会保持在列表最前面，取消固定之前无法关闭，请参阅[标签页](/docs/workspace/tabs/#pin-a-tab)。固定的工作空间显示在其他工作空间上方，请参阅[管理工作空间](/docs/workspace/workspaces/#find-your-way-in-the-sidebar)。固定的 checkout 在其最后一个标签页关闭后仍会留在侧边栏中，请参阅[管理工作空间](/docs/workspace/workspaces/#pin-a-repository-or-a-folder)。固定的密钥是您的设备所信任的 Worker 密钥，请参阅[您的机器（Worker）](/docs/machines/workers/)。

### Primary folder（主文件夹） {#primary-folder}

为智能体指定多个文件夹时，智能体启动时所在的文件夹。Git 模式仅适用于该文件夹。请参阅[启动智能体](/docs/agents/start-an-agent/#give-the-agent-more-folders)。

### Provider（提供方） {#provider}

智能体的种类，例如 Claude Code 或 Codex。登录提供方则是另一个概念：它是 GitHub 之类的服务，您可以用该服务的账户登录 Hub。请参阅[智能体功能矩阵](/docs/reference/agent-feature-matrix/)和[登录提供方](/docs/self-hosting/sign-in-providers/)。

### PTY {#pty}

伪终端，操作系统的一个组成部分，使 LeapMux 之类的程序能够运行真正的 shell。每个终端标签页使用一个伪终端。请参阅[终端](/docs/workspace/terminals/)。

## Q {#q}

### Quake terminal（Quake 终端） {#quake-terminal}

可以在任意标签页上方用 ``⌃` `` / ``Ctrl+` `` 打开和关闭的 shell。在一台机器的同一文件夹中工作的所有标签页共用一个 Quake 终端。请参阅[终端](/docs/workspace/terminals/#quake-terminal)。

## R {#r}

### Random delay（随机延迟） {#random-delay}

在[自动化](#automation)事件的计划时间之后设置的可选时间窗口，LeapMux 会在该窗口内为每次运行随机选取一个启动时刻。请参阅[使用 Start（随机延迟）错开运行](/docs/automations/create-an-automation/#spread-runs-with-start-random-delay)。

### Registration key（注册密钥） {#registration-key}

使一台机器无需在浏览器中批准即可加入 Hub 的密钥。它供脚本使用。它只能使用一次，有效期为 {{< duration registration-key-ttl >}}。请参阅[通过脚本注册](/docs/self-hosting/managing-workers/#register-from-a-script)。

### Role（角色） {#role}

您在账户中或仓库的 `.leapmux/conf/roles.yaml` 中为智能体定义的一种职责，例如“Reviewer”（审查者）。它包含指令、可选的 **When to use it** 说明，以及按顺序排列的智能体列表（程序、模型、推理强度、权限、选项、机器和操作系统）。账户角色还拥有角色层级的共享记忆；仓库角色则没有。请参阅[为智能体分配角色](/docs/workspace/shared-memory/#give-an-agent-a-role)。

### Run（运行） {#run}

[自动化](#automation)的一次执行，包括主标签页（智能体或终端）、它在同一 Worker 上打开的所有子标签页，以及它创建的临时 worktree 或 Scratch 文件夹。请参阅[运行、清理与智能体的更改](/docs/automations/runs/)。

## S {#s}

### Scratch folder（Scratch 文件夹） {#scratch-folder}

LeapMux 新建的文件夹，用于在仓库之外进行试验。关闭标签页后，其中的文件仍会保留在机器上，直到您选择删除该文件夹。请参阅[启动智能体](/docs/agents/start-an-agent/#work-without-a-project)。

### Scroll rail（滚动轨道） {#scroll-rail}

长聊天的右侧边缘，用小标记显示各个[标记点](#landmark)。请参阅[在长聊天中定位](/docs/agents/transcript-navigation/#jump-with-the-scroll-rail)。

### Service（服务） {#service}

在您登录系统或电脑启动时，由操作系统自动启动的程序。LeapMux 可以作为服务运行。请参阅[作为服务运行](/docs/self-hosting/services/)。

### Session（会话） {#session}

智能体已保存的对话。它保留在智能体所在的机器上，重启后可以继续。请参阅[重启、恢复与分叉](/docs/agents/restart-and-fork/)。

对于您的账户，会话是指一个浏览器或一台电脑上的 LeapMux Desktop 的登录状态。请参阅[让其他设备退出登录](/docs/preferences/account/#sign-out-another-device)。

### Shared memory（共享记忆） {#shared-memory}

您的所有智能体都会读取的事实和指令，无论智能体来自哪个厂商。一个事实就是一个条目。您的每台机器都保存完整的共享记忆。请参阅[共享记忆与角色](/docs/workspace/shared-memory/)。

### Side chat（侧边聊天） {#side-chat}

向智能体提出的、不会进入其对话的问题，以及相应的回答和追问。请参阅[在侧边聊天中提问](/docs/agents/side-chats/)。

### Snapshot（快照） {#snapshot}

某一时刻保存的状态。对于 worktree，它是您要测试的多个分支合并后的结果，请参阅[合并前验证并行工作](/docs/guides/verify-parallel-work/)。对于浏览器标签页，它是智能体读取的页面文字描述，请参阅[让智能体使用浏览器](/docs/cli/agent-browser/)。

### Solo mode（Solo 模式） {#solo-mode}

LeapMux 供单人使用的运行方式：Hub 和一个 Worker 在同一台电脑上的同一个程序中一起运行。LeapMux Desktop 和 `leapmux up` 都支持这种方式。请参阅[选择部署方式](/docs/getting-started/choose-a-setup/)。

### SSH bridge（SSH 桥接） {#ssh-bridge}

通过 SSH 添加的机器用来访问 Hub 的连接。它在 SSH 连接内部运行，因此该机器无需自行连接到 Hub。请参阅 [SSH 选项与主机密钥](/docs/machines/ssh-options/#transport)。

### SSH host（SSH 主机） {#ssh-host}

LeapMux 通过 SSH 访问的机器。LeapMux 会自动在该机器上安装 Worker。请参阅[通过 SSH 添加机器](/docs/machines/ssh-hosts/)。

### Start screen（启动界面） {#start-screen}

LeapMux Desktop 的第一个界面，用于选择 **Solo** 或 **Distributed**。请参阅[安装 LeapMux](/docs/getting-started/installation/)。

### Steer（引导） {#steer}

将消息发送到智能体正在运行的轮次中，使智能体在该轮次结束之前读到它。请参阅[消息排队、定时发送与引导智能体](/docs/agents/input-queue/)。

### Subagent（子智能体） {#subagent}

智能体为完成部分工作而自行启动的助手。它在该智能体内部运行。您可以阅读它的聊天，对于某些智能体，还可以向它发送消息。请参阅[与智能体聊天](/docs/agents/chat/#follow-goals-to-dos-and-subagents)。

## T {#t}

### Tab（标签页） {#tab}

tile 中的一项内容，共有十种类型：Agent、Terminal、Browser、File、Image、Artifact、Artifact Group、Artifacts Library、Usage 和 Side Chats。请参阅[标签页](/docs/workspace/tabs/)。

### Tile {#tile}

窗口中的一个区域，有自己的标签栏，一次显示一个标签页。可以将一个 tile 拆分为两个 tile 或一个[网格](#grid)。请参阅 [Tile 与浮动窗口](/docs/workspace/layout/)。

### Trust on first use（首次使用即信任） {#trust-on-first-use}

一条规则：您的设备在首次连接时信任机器的密钥，此后拒绝与之不同的密钥。它通常缩写为 TOFU。LeapMux 对 Worker 使用这条规则，SSH 对 SSH 主机使用这条规则。请参阅[您的机器（Worker）](/docs/machines/workers/#when-the-key-of-a-machine-changed)。

### Tunnel（隧道） {#tunnel}

一种连接，让您电脑上的程序能够访问另一台机器上的网络服务，例如数据库或开发服务器。请参阅[访问另一台机器上的服务](/docs/machines/tunnels/)。

### Turn（轮次） {#turn}

智能体从收到您的消息到给出最后一条回复为止所做的工作。请参阅[与智能体聊天](/docs/agents/chat/)。

## W {#w}

### Worker {#worker}

在机器上运行您的智能体和终端的程序。它保存聊天，并读取该机器上的文件。请参阅[您的机器（Worker）](/docs/machines/workers/)。

### Working folder（工作文件夹） {#working-folder}

智能体或终端工作时所在的文件夹。每个标签页都有自己的工作文件夹，因此一个工作空间可以使用多个工作文件夹。请参阅[打开标签页](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)。

### Workspace（工作空间） {#workspace}

用于一项工作的一组标签页，有自己的标题和布局。其中的标签页可以使用您任意机器上的任意文件夹。工作空间的标题由您的 Worker 保存，Hub 无法读取。在您登录的每台设备上，您的工作空间看起来都一样。请参阅[管理工作空间](/docs/workspace/workspaces/)。

### Worktree {#worktree}

同一个 Git 仓库的第二个工作目录，有自己的分支。为每个智能体提供一个 worktree 后，多个智能体可以更改同一个项目，而不会更改彼此的文件。请参阅 [Worktree 与分支](/docs/workspace/worktrees-and-branches/)。
