---
title: "偏好设置"
description: "了解 LeapMux 中各项偏好设置的作用和默认值，以及哪些设置随账户同步，哪些只保留在一台设备上。"
type: docs
weight: 1
llms_full: false
source_blob: d190881af9ae5bc51b4157605944137067cecacd
---

**Preferences** 包含 LeapMux 的所有个人设置。本页先说明如何更改设置，然后列出每项设置及其默认值。

## 打开 Preferences 并查找设置 {#open-preferences-and-find-a-setting}

1. 按 `⌘,` / `Ctrl+,`。也可以点击左上角的 **Menu** 按钮（☰），然后选择 **Preferences…**。
2. 在左侧选择类别。如需搜索所有类别，请按 `/` 并输入关键词，例如 `font`。
3. 更改设置。LeapMux 会立即应用更改。如果表单有自己的按钮（例如 **Save Profile**），则在点击该按钮后才会应用。

{{< screenshot src="preferences-dialog" alt="Preferences 标签页，左侧是搜索框和类别列表，右侧是 Appearance 设置。每项设置的名称旁边都有一个 Account default 菜单。" caption="每项设置旁边的菜单显示该值的适用范围。" >}}

**Preferences** 标签页属于当前窗口。即使没有在线的 Worker，也可以使用该标签页。点击 **Maximize Preferences**，即可让偏好设置占满整个窗口。然后点击 **Show Beside Workspace**，即可在工作空间旁调整设置，同时查看效果。在手机上，偏好设置会占满整个屏幕。

## 在所有设备上使用同一个值，或在此设备上使用其他值 {#use-one-value-everywhere-or-another-value-on-this-device}

LeapMux 将大多数设置存储在两个位置之一。下面的表格在“适用范围”列中显示存储位置。

- **账户：**\ LeapMux 将该值保存到您的账户。它适用于您登录的每个浏览器和每个桌面应用。
- **此设备：**\ LeapMux 将该值保存在此浏览器中，或保存在此设备上安装的 LeapMux Desktop 中。其他设备看不到该值。

[用量（Usage）](#usage)下的最后两项设置有所不同。虽然 Preferences 在它们旁边显示 **This device**，但 LeapMux 会将它们存储在您的机器上。

也可以在一台设备上为适用于账户的设置指定不同的值：

1. 点击设置旁边的 **Account default**。
2. 选择 **Override on This Device**。
3. 更改该值。

该设置随后会显示 **Overridden on this device**。如需重新使用账户的值，请点击设置下方的 **Reset**。

**Account**、**Apps**、**Agents**、**Memory** 和 **Keyboard Shortcuts** 类别始终适用于整个账户，无法在单台设备上覆盖。

删除浏览器的网站数据时，也会删除该设备的值。账户的值会保留。

## 账户与应用（Account、Apps） {#account-and-apps}

**Account** 包含您的个人资料、电子邮件地址、密码和通行密钥。**Apps** 列出可以使用您的账户的程序。[账户与已连接的应用](/docs/preferences/account/)介绍了这两个类别。

## 外观（Appearance） {#appearance}

| 设置 | 适用范围 | 默认值 | 作用 |
| --- | --- | --- | --- |
| **Theme** | 账户 | **Default**、**System** | 设置应用的颜色，以及应用使用浅色、深色还是跟随系统。 |
| **Terminal theme** | 账户 | **Default (Dimidium)**、**Dark** | 设置终端的颜色。**Match UI** 跟随应用的主题。 |
| **Syntax theme** | 账户 | **Match UI** | 设置聊天、差异和文件中代码的颜色。 |
| **Diff view** | 账户 | **Unified** | 在聊天和您打开的文件标签页中，以一列（**Unified**）或两列（**Side by side**）显示差异。已打开的文件标签页会保留其布局。 |
| **Compact indentation** | 账户 | 关闭 | 将侧边栏树形列表中每一级的缩进从 16 像素减为 8 像素，为较长的标题留出更多空间。 |
| **Custom UI fonts** | 账户 | 关闭 | 在应用中使用您自己的字体。 |
| **UI font stack** | 账户 | 空 | 列出这些字体。仅在 **Custom UI fonts** 开启时显示。 |
| **Custom monospace fonts** | 账户 | 关闭 | 在终端和代码中使用您自己的字体。 |
| **Monospace font stack** | 账户 | 空 | 列出这些字体。仅在 **Custom monospace fonts** 开启时显示。 |

LeapMux 会从列表中选用您的设备上已有的第一种字体。拖动字体可更改其在列表中的位置，双击字体可编辑其名称。一个列表最多可容纳 32 种字体。

在您的等宽字体之后，LeapMux 会尝试使用其内置的 **Hack NF** 字体。因此，无需任何设置，Nerd Font 的图标也能正确显示。

## 通知（Notifications） {#notifications}

| 设置 | 适用范围 | 默认值 | 作用 |
| --- | --- | --- | --- |
| **Turn-end sound** | 账户 | **Ding dong** | 当智能体完成轮次、等待您的回答或退出时播放提示音。 |
| **Turn-end volume** | 账户 | 100% | 设置该提示音的音量。 |
| **Desktop notifications** | 此设备 | 关闭 | 通过操作系统显示通知。开启时，LeapMux 会请求相应权限。 |
| **Web Push** | 此设备（按 Worker） | 关闭 | 在 LeapMux 关闭时，直接从每个已订阅的 Worker 发送加密的浏览器推送通知。 |
| **Messaging channels** | 账户 | 无 | 连接 Slack、Discord 或 Telegram 机器人，以远程接收提醒，并回应审批请求、回答问题（不涉及机密信息）。 |

LeapMux 并非每次都会播放提示音：

- 只有您最近一次使用的窗口会播放提示音。您的其他设备保持静音。
- LeapMux 每分钟最多播放一次。
- 如果智能体在轮次中没有使用任何工具，则不会播放提示音。子智能体或已静音的标签页也不会播放提示音。已委派的标签页在轮次结束时不会播放提示音，只有当其父标签页停止或持续空闲，导致待处理的问题或审批请求转交给您时，才会播放提示音（请参阅[标签页通知](/docs/workspace/tabs/#tab-notifications)）。

开启 **Desktop notifications** 后，以下两种情况会显示通知：

- 当终端不在屏幕上且其通知模式为 **Normal** 时，终端提醒（OSC 9、777 或 99）会显示通知。终端响铃不会显示通知。
- 当 LeapMux 窗口处于隐藏状态时，`leapmux notify` 命令会显示通知，除非发送该通知的标签页处于 **Muted** 模式。

关闭 **Desktop notifications** 时，LeapMux 会在自己的窗口中显示这些消息。

为某个 Worker 开启 **Web Push** 后，每当出现审批请求、问题、自动化失败、轮次错误或 `leapmux notify` 通知时，即使该设备上的 LeapMux 已关闭，该 Worker 也会直接向您浏览器的推送服务发送采用 RFC 8291 加密的推送通知。点击推送通知会切换到或打开对应的 LeapMux 标签页。可以在 **Preferences → Notifications** 中按 Worker 订阅或取消订阅，或使用 `leapmux notification push list`、`test` 和 `remove` 查看、测试和移除订阅。

使用 **Messaging channels** 时，您的 Worker 会在整个账户内共享加密封装的渠道配置。点击 **Add Channel…** 连接 Slack（使用 `xoxb-` 和 `xapp-` 令牌的 Socket Mode）、Discord（Gateway 机器人令牌）或 Telegram（长轮询机器人令牌和聊天 ID），选择要路由到该渠道的事件，并列出允许批准或拒绝审批请求的平台用户 ID。同一时间，每个渠道由一个在线的 Worker 持有 Hub 的活动监听租约；如果设置了可选的 **Preferred listener Worker** 且其在线，则优先使用该 Worker，并在其断开连接时自动故障转移。要求提供机密信息的请求只发送链接，不附带批准或拒绝按钮。可以在应用中管理渠道，或使用 `leapmux notification channel list`、`create`、`update`、`test` 和 `delete` 命令。

{{< screenshot src="preferences-notifications" alt="Preferences 中的 Notifications 面板，显示 Turn-end sound、Desktop notifications、按 Worker 划分的 Web Push 订阅，以及面向整个账户的 Messaging channels" caption="配置按 Worker 划分的 Web Push 订阅，以及面向整个账户的 Slack、Discord 或 Telegram 消息渠道。" >}}

## 聊天与 composer（Chat & Composer） {#chat--composer}

composer 是聊天下方的消息输入框。

| 设置 | 适用范围 | 默认值 | 作用 |
| --- | --- | --- | --- |
| **Expand agent thoughts** | 账户 | 开启 | 展开显示智能体的思考过程，而不是将其折叠。 |
| **Show hidden messages** | 账户 | 关闭 | 显示 LeapMux 通常隐藏的内部消息。 |
| **Enter key behavior** | 此设备 | 按 `⌘Enter` / `Ctrl+Enter` 发送 | 选择用于发送消息的按键。 |
| **Send and steer** | 账户 | 开启 | 将消息插入正在运行的轮次，而不是加入队列。 |
| **Composer status bar** | 账户 | 开启 | 在 composer 下方显示分支、模型、推理强度和模式。 |

[键盘快捷键](/docs/preferences/keyboard-shortcuts/#send-a-message)列出了每种选择下各个按键的作用。

也可以在使用这些设置的位置直接更改它们：

- **Expand Agent Thoughts** 和 **Show Hidden Messages** 位于标签栏中。点击新建标签页按钮旁边的箭头（**More Options**），然后在 **Advanced** 下查找。
- 其他三项设置位于 composer 的 **+** 菜单中。在该菜单中，**Enter key behavior** 在 macOS 上显示为 **Send with ⌘⏎**，在 Windows 和 Linux 上显示为 **Send with Ctrl+⏎**，而 **Composer status bar** 显示为 **Show Status Bar**。

## 智能体（Agents） {#agents}

此类别用于设置新智能体的默认智能体、模型、推理强度和权限，并检查每个编程智能体能否在您的机器上启动。

{{< screenshot src="preferences-agents" alt="Preferences 中的 Agents 面板，顶部显示 Launch defaults（包含 New agent tabs、Agents that an agent opens 和 New automations 行），下方显示 Agents on your Workers，其中有一台在线机器和一台离线机器" caption="在顶部设置启动默认值，并在下方展开在线机器以检查其已安装的智能体。" >}}

### 启动默认值 {#launch-defaults}

**Launch defaults** 设置新智能体在您所有机器上的初始智能体、模型、推理强度和权限。您的机器将这些值保存在共享账户存储中，因此必须至少有一台机器在线，才能更改它们。请参阅[启动默认值](/docs/agents/permissions/#launch-defaults)。

| 设置 | 默认值 | 作用 |
| --- | --- | --- |
| **New agent tabs** | **Smart** 权限 | 设置您从启动器或使用 `leapmux agent open` 打开的智能体的默认智能体、模型、推理强度和权限。 |
| **Agents that an agent opens** | **Smart** 权限 | 设置由其他智能体打开的子标签页中的智能体和审查智能体的默认值。 |
| **New automations** | **Smart** 权限 | 预先填写 **New Automation** 表单中的智能体、模型、推理强度和权限。现有自动化不会更改。 |

每一行都提供可选的智能体和模型选择器、可选的推理强度选项（选择智能体后启用），以及 **Agent’s Default**、**Smart** 或 **Bypass** 权限。当两台或更多机器在线时，通过 **Models from** 可以查看其他机器上的模型。选择 **Smart** 时，没有 **Smart** 模式的程序会以自身的默认模式启动。

### Worker 上的智能体 {#agents-on-your-workers}

- 展开在线机器以检查其已安装的智能体，或点击 **Check All** 检查每台在线机器。
- 每个智能体所在的行都会显示其就绪状态、版本、shell 别名或可执行文件路径、登录状态、相关环境变量、可用模型，以及存在阻碍时的提示。
- 如果某个智能体需要您登录，请点击其命令旁的 **Run in Terminal**，在该 Worker 上打开智能体程序。终端会在偏好设置旁的浮动窗口中打开，命令完成后，状态会自动重新检查。
- 点击机器或单个智能体上的 **Check Again** 重新运行检查，或点击 **Copy Report** 复制不含机器名称的脱敏报告。

检查会启动每个智能体的程序并随即将其停止，不会向模型发送消息。检查 Hermes 可能会启动其网关，之后该网关会保持运行。

## 记忆（Memory） {#memory}

这些设置控制智能体的[共享记忆](/docs/workspace/shared-memory/)。设置由您的机器保存，因此必须至少有一台机器在线，才能更改它们。这些设置适用于整个账户。

| 设置 | 默认值 | 作用 |
| --- | --- | --- |
| **Shared memory** | 关闭 | 让 LeapMux 中的智能体共用一套记忆。开启后，Claude Code、Codex 和 Muse Code 在 LeapMux 中启动时不使用自己的记忆。 |
| **Agent memories** | | 导入智能体程序保存在您的机器上的笔记，或导入先前导出的文件。 |
| **Where LeapMux keeps it** | | 显示每台机器，以及其副本是否为最新。 |
| **Entries** | | 打开共享记忆。 |

## 搜索（Search） {#search}

这些控件用于管理您每个 Worker 上的本地[搜索索引](/docs/workspace/search/)。每个 Worker 各自存储可随时丢弃的索引文件，并执行各自的配额。

| 控件 | 默认值 | 作用 |
| --- | --- | --- |
| **Docs (MiB)** | 512 MiB | 设置该 Worker 上已索引的聊天和 artifact 的磁盘空间上限。 |
| **Code (MiB)** | 1024 MiB | 设置该 Worker 上已索引的工作空间代码根目录的磁盘空间上限。 |
| **Save Quotas** | | 在该 Worker 上应用更新后的磁盘空间上限。 |
| **Pause Indexing** / **Resume Indexing** | 运行中 | 暂停或恢复该 Worker 上的后台索引。暂停期间，删除操作仍会继续清除已删数据。 |
| **Rebuild Index** | | 从源数据重建该 Worker 的文档索引和代码索引。 |
| **Forget** | | 移除一个已索引的代码根目录，并删除该 Worker 上对应的缓存代码条目。 |
| **Clear Search Data…** | | 要求确认后，删除该 Worker 上所有已索引的搜索数据。 |

## 开发者工具（Developer Tools） {#developer-tools}

此类别会在您的每台机器上安装两项内容：

- **Terminal：**\ `leapmux` 命令和 shell 补全，供您自己的终端使用。LeapMux 中的终端无需此开关即可使用该命令。
- **Coding agents：**\ [Agent Skills](/docs/cli/agent-skills/)，用于教您的智能体使用 LeapMux。它们可在 LeapMux 标签页和您自己的终端中使用。

您的账户默认开启 **Show setup reminders**。如果已连接的机器上有开发者工具需要设置或修复，LeapMux 就会显示提示栏。点击提示栏上的 ×，可以暂停或关闭提醒。

选择 **Review…** 或确认关闭提示栏后，使用同一账户且已连接的其他浏览器和桌面应用也会关闭当前提示栏。其他设备上的设置保持不变。每次开始新会话时，LeapMux 都会重新检查是否需要提醒。

- 选择 **Remind Me Later** 后，此设备上的提示栏会隐藏 24 小时。重新加载页面或重启应用不会重新计时。开关状态也不会改变。
- 选择 **Turn Off on This Device** 只会关闭此设备上的提醒。
- 选择 **Turn Off for Account** 会更改账户默认值，并清除此设备上的单独设置。其他设备上单独设置的提醒选项保持不变。

如果已关闭提醒，重新开启 **Show setup reminders** 即可恢复提醒。

展开一个已连接的 Worker，点击 `leapmux setup` 旁的 **Run in Terminal**，即可查看该机器上将要进行的更改。终端会在偏好设置旁的浮动窗口中打开，命令完成后，状态会自动重新检查。

**Developer Tools** 旁边的圆点表示某台机器上有内容需要修复。打开该类别即可查看。[设置开发者工具](/docs/cli/developer-tools/)介绍了设置和修复方法。

## 终端（Terminal） {#terminal}

| 设置 | 适用范围 | 默认值 | 作用 |
| --- | --- | --- | --- |
| **Terminal font size** | 账户 | 14 px | 设置所有终端的文本大小，范围为 6 到 100 px。 |
| **Terminal background opacity** | 账户 | 0.9 | 设置背景的不透明度，范围为 0.05 到 1。文本始终不透明。 |
| **See-through terminals** | 账户 | 开启 | 透过终端标签页显示 LeapMux 后面的窗口和壁纸。仅限 LeapMux Desktop。 |
| **Quake terminal position** | 账户 | **Top** | 设置 Quake 终端从哪一侧边缘打开。 |
| **Quake terminal size** | 账户 | 65% | 设置 Quake 终端覆盖中间区域的比例，范围为 20% 到 100%。 |
| **Quake terminal animation** | 账户 | 200 ms | 设置打开或关闭所需的时间，范围为 0 到 2000 ms。 |
| **Terminal renderer** | 此设备 | **Auto** | 选择应用绘制终端文本的方式：使用图形处理器（**WebGL**），或作为页面文本（**DOM**）。 |

开启 **See-through terminals** 后，**Terminal background opacity** 决定终端标签页的透明程度。调低该值可以看到更多后面的内容，设为 1 则背景完全不透明。程序为文本设置的背景色始终不透明，例如状态行或差异中的背景色。Web 浏览器无法显示其窗口后面的内容，因此该设置仅在 LeapMux Desktop 中显示。在 Linux 上，使用 Wayland 时会显示该设置；使用 X11 时，只有合成器在 LeapMux Desktop 启动时已在运行，才会显示。合成器是将各个窗口合成为一个画面的程序。

[Quake 终端](/docs/workspace/terminals/)是可以用 ``⌃` `` / ``Ctrl+` `` 在任意标签页上方打开和关闭的 shell。如果系统要求减弱动态效果，它打开时不显示动画。

**Auto** 使用 WebGL，但 Linux 上的 LeapMux Desktop 除外，它使用 DOM。更改会在终端打开时应用，因此如需更改已打开的终端，请重新加载页面。

## 桌面（Desktop） {#desktop}

此类别仅在 LeapMux Desktop 中显示。

| 设置 | 适用范围 | 默认值 | 作用 |
| --- | --- | --- | --- |
| **Menu bar icon**（macOS）、**Tray icon**（Windows 和 Linux） | 账户 | 关闭 | 显示图标，并在没有打开窗口时让 LeapMux 保持可用。 |
| **When you close the window** | 账户 | **Hide to the menu bar** 或 **Hide to the tray** | 隐藏窗口或退出 LeapMux。仅在图标开启时显示。 |
| **When you minimize the window** | 账户 | **Keep in the Dock** 或 **Keep in the taskbar** | 选择窗口最小化到哪里。仅在图标开启时显示。 |
| **Start at login** | 账户 | 关闭 | 在您登录电脑时启动 LeapMux。 |
| **Window at login** | 账户 | **Show the window** | 以这种方式启动时显示或隐藏窗口。如果没有图标，隐藏的窗口会以最小化状态启动。仅在 **Start at login** 开启时显示。 |
| **Run local Worker on this device** | 此设备 | 关闭 | 在您使用远程 Hub 时，在这台电脑上运行智能体和终端。仅在 Distributed 模式下显示。 |
| **Let agents on your other machines use this computer** | 此设备 | 开启 | 允许您其他机器上的智能体和终端使用这台电脑的本地 Worker。仅在 Distributed 模式下显示。 |
| **Interactive SSH authentication** | 此设备 | 开启 | 允许 LeapMux 要求提供密码短语、密码和安全密钥。 |

{{< callout type="warning" >}}
图标关闭时，关闭窗口会退出 LeapMux。LeapMux Desktop 在这台电脑上运行的智能体和终端随即停止。请参阅[哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)。
{{< /callout >}}

### 使用远程 Hub 时在这台电脑上运行智能体 {#run-agents-on-this-computer-while-you-use-a-remote-hub}

Worker 是在机器上运行智能体和终端的程序。在 Distributed 模式下，LeapMux Desktop 连接到另一台机器上的 Hub，自身不运行任何智能体。如需同时使用这台电脑：

1. 打开 **Preferences → Desktop**。
2. 开启 **Run local Worker on this device**。LeapMux 可能会先要求您[验证身份](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)。
3. 在 macOS 上，如果本地 Worker 需要访问受保护的文件夹，请点击 **Open Settings**，向 **LeapMux Desktop** [授予“完全磁盘访问权限”（Full Disk Access）](/docs/getting-started/operating-system-permissions/#full-disk-access)。然后退出 LeapMux Desktop，并重新打开。

开关旁边的状态会显示 Worker 是否已连接。连接后，这台电脑会显示在侧边栏的 **Workers** 分区中。

当您关闭该开关、退出登录、切换模式或退出 LeapMux Desktop 时，本地 Worker 会停止。如果有智能体或终端仍在工作，或有[侧边聊天](/docs/agents/side-chats/)仍在回答，LeapMux 会先询问您。Worker 菜单中的 **Stop Worker…** 也会关闭该开关。

本地 Worker 运行时，您其他机器上的智能体和终端也可以使用这台电脑。它们可以读取您在这台电脑上的文件、打开终端和启动智能体。如需拒绝它们，请关闭 **Let agents on your other machines use this computer**。更改会立即生效，这台电脑上的智能体会继续运行。在开启本地 Worker 之前，也可以更改此设置。[拒绝您的其他 Worker 发来的命令](/docs/self-hosting/managing-workers/#refuse-your-other-workers)列出了此设置不会阻止的情况。

### 选择 SSH 密钥保持解锁的时长 {#choose-how-long-leapmux-keeps-an-ssh-key-unlocked}

这些设置属于 **Interactive SSH authentication**。从这台电脑[通过 SSH 添加机器](/docs/machines/ssh-hosts/)时，这些设置会生效。

| 设置 | 适用范围 | 默认值 | 作用 |
| --- | --- | --- | --- |
| **Idle timeout** | 此设备 | 4 小时 | 如果在此时间内没有已连接的机器使用某个密钥，则锁定该密钥。可以选择 15 分钟、1 小时、4 小时，或直到您退出 LeapMux Desktop。 |
| **Maximum key lifetime** | 此设备 | 12 小时 | 经过此时间后锁定密钥，即使有机器正在使用它。可以选择 4、8 或 12 小时，或直到您退出 LeapMux Desktop。 |
| **Lock on sleep or screen lock** | 此设备 | 关闭 | 在电脑睡眠或锁定屏幕时锁定所有密钥。 |

同样的规则也适用于您输入的密码。密钥锁定后，已连接的机器会保持连接，LeapMux 会在下次连接时再次询问。

**Lock Now** 立即锁定所有密钥。它不会删除您保存在操作系统密码存储区中的密码。

LeapMux 用于询问密码短语或密码的对话框需要 OpenSSH 8.5 或更高版本。**Diagnostics** 显示 LeapMux 找到的版本。

## 文件与应用程序（Files & Applications） {#files--applications}

| 设置 | 适用范围 | 默认值 | 作用 |
| --- | --- | --- | --- |
| **Preferred application** | 此设备 | 空 | 设置用于打开文件夹的编辑器或文件管理器。仅限 LeapMux Desktop。 |
| **Reveal after download** | 此设备 | 开启 | 在文件管理器中显示已下载的文件。仅限 LeapMux Desktop。 |
| **Hidden files in directory picker** | 账户 | 开启 | 在您选择文件夹时，显示名称以点开头的文件。 |
| **Confirm before opening untrusted links** | 账户 | 开启 | 在打开文本与地址不匹配或使用未加密 `http` 的链接前进行确认。非 `http(s)` 协议仍然会被阻止。 |
| **Trusted link domains** | 账户 | 常见开发者域名 | 无需确认，直接打开指向列表中域名的 `https` 链接。通配符（`*.example.com`）仅匹配子域名。使用 **Reset to Defaults** 恢复初始列表，或使用 **Clear List** 在打开每个不受信任的链接时都进行确认。 |

### 在编辑器中打开文件夹 {#open-a-folder-in-your-editor}

1. 点击标题栏中的 **Open In…**。
2. 选择应用程序。LeapMux 会用它打开当前标签页的文件夹，并将您的选择记为 **Preferred application**。

此后，该按钮会显示该应用程序的名称。点击它，或按 `⇧⌘E` / `Ctrl+Shift+E`，即可打开当前标签页的文件夹。

- 如需使用其他应用程序，请点击按钮旁边的箭头，然后选择一个。
- 安装应用程序后，请点击同一菜单中的 **Refresh App List**。
- 如果在选择应用程序之前按下快捷键，LeapMux 会使用它找到的第一个编辑器。
- **Preferred application** 字段接受 ID，例如 `vscode`。

标签页必须在这台电脑上运行。LeapMux Desktop 无法打开另一台机器上的文件夹。

## 用量（Usage） {#usage}

这些设置控制侧边栏的 **Usage** 分区和 Usage 标签页。[用量与限额](/docs/agents/usage/)解释了其中的数字。

| 设置 | 适用范围 | 默认值 | 作用 |
| --- | --- | --- | --- |
| **Usage section in the sidebar** | 此设备 | 开启 | 在侧边栏中显示 **Usage** 分区。 |
| **Quota pace mode** | 此设备 | **Workday (Mon–Fri)** | 比较限额的实际使用进度与匀速使用时的进度。匀速进度可以只按工作日计算，也可以按所有日期计算。 |
| **Redact account identifiers** | 此设备 | 关闭 | 在 Usage 视图和导出内容中隐藏电子邮件地址、组织和文件夹名称。 |
| **Worker history retention & local CLI scanning** | 一台机器 | 92 天，不扫描 | 设置机器保留用量历史记录的时间，以及它读取哪些智能体的历史记录。 |
| **Model pricing overrides** | 您的在线机器 | 无 | 为模型设置您自己的价格（单位为美元/百万 token），或使用另一个模型的价格。 |

如需更改某台机器的历史记录设置：

1. 选择机器。
2. 输入天数。`0` 表示无限期保留历史记录。
3. 选择智能体，允许 LeapMux 读取这些智能体自己的历史记录。LeapMux 随后还会统计您在 LeapMux 之外完成的工作。
4. 点击 **Save Worker**。如需在所有机器上使用相同的值，请改为点击 **Apply to All Online Workers**。

离线的机器不会收到更改。LeapMux 会告诉您它跳过了哪些机器。

## 键盘快捷键（Keyboard Shortcuts） {#keyboard-shortcuts}

此类别用于更改 LeapMux 中命令的按键。默认按键和操作步骤请参阅[键盘快捷键](/docs/preferences/keyboard-shortcuts/)。

## 高级（Advanced） {#advanced}

| 设置 | 适用范围 | 默认值 | 作用 |
| --- | --- | --- | --- |
| **Debug logging** | 账户 | 关闭 | 将详细消息写入浏览器或 LeapMux Desktop 的控制台。 |
| **When you log out** | 此设备 | **Ask** | 在您退出登录时，保留或删除您的账户在此设备上的数据，例如未发送的消息和已关闭的标签页，或者每次都询问您。 |
| **Trusted Worker keys** | 此设备 | 空 | 列出密钥受此设备信任的机器，以及每个密钥的 SHA-256 值。 |
| **Reset all browser overrides** | 此设备 | 无 | 移除您在此设备上设置的覆盖值，并将此浏览器或应用的设置恢复为默认值。 |

**When you log out** 仅在需要登录的情况下显示，因此 Solo 模式下的 LeapMux Desktop 中没有此设置。**Log Out** 对话框中的复选框 **Don't ask again** 也会更改此设置。[加密与数据](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out)列出了 LeapMux 会删除和保留哪些数据。

仅当您知道密钥更改的原因时，才从 **Trusted Worker keys** 中移除该密钥。请参阅[您的机器（Worker）](/docs/machines/workers/)。

**Reset Overrides** 不会更改以下值：

- 您账户的值
- 您信任的密钥
- LeapMux Desktop 中的 **Run local Worker on this device**、**Let agents on your other machines use this computer** 和 **Interactive SSH authentication**
- LeapMux 存储在您的机器上的值

## 管理（Administration） {#administration}

**Administration** 下的类别会更改 Hub（LeapMux 的服务器部分），影响使用该 Hub 的所有人。只有管理员可以看到这些类别。

- **Solo 模式下的 LeapMux Desktop：**\ 您就是管理员，这些类别始终处于解锁状态。
- **网页浏览器，或另一台机器上的 Hub：**\ 点击 **Unlock Administration…** 并验证身份。该验证失效后，LeapMux 会再次锁定这些类别。使用 `leapmux up` 时，您就是管理员。

您需要哪个类别取决于要执行的任务：

- 如需在手机上打开 LeapMux，只需要 **Network Access**。请参阅[使用手机或其他电脑](/docs/machines/phone-and-other-devices/)。
- 关于所有其他类别，请参阅[配置](/docs/self-hosting/configuration/)。

## 通过脚本更改设置 {#change-a-setting-from-a-script}

`leapmux settings list` 输出您的账户设置。`leapmux settings set <key> <value>` 更改一项设置。[命令参考](/docs/reference/commands/auth-and-session/)列出了这些命令。适用于此设备的设置没有对应的命令。
