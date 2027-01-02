---
title: "键盘快捷键"
description: "LeapMux 在 macOS、Windows 和 Linux 上的快捷键、网页浏览器保留的按键、发送消息的按键，以及如何更改快捷键。"
type: docs
weight: 2
llms_full: false
source_blob: 6af37bc80679d85141ba7e480330f8ec51f7787f
---

本页列出 LeapMux 的键盘快捷键，并介绍如何更改它们。LeapMux 中的按钮或菜单项也会显示其当前的快捷键。

## 先了解这些快捷键 {#learn-these-first}

| 要执行的操作 | macOS | Windows / Linux |
| --- | --- | --- |
| 打开新的智能体 | `⌘N` | `Ctrl+N` |
| 打开新的终端 | `⌘T` | `Ctrl+T` |
| 在任意标签页上方打开或关闭快捷 shell | ``⌃` `` | ``Ctrl+` `` |
| 跳转到下一个需要您处理的标签页 | `⌘J` | `Ctrl+J` |
| 搜索标签页、文件和命令 | `⌘K` | `Ctrl+K` |
| 发送消息，智能体工作时也可以使用 | `⌘Enter` | `Ctrl+Enter` |
| 将 tile 拆分为两列 | `⇧⌘\` | `Ctrl+Shift+\` |

在 macOS 上，`⌘` 是 Command，`⇧` 是 Shift，`⌥` 是 Option，`⌃` 是 Control。

## 网页浏览器保留的按键 {#keys-that-a-web-browser-keeps-for-itself}

在网页浏览器中使用 LeapMux 时，浏览器会自行处理某些按键，而不会将它们传递给 LeapMux。具体是哪些按键取决于浏览器。Chrome 和 Edge 会保留以下所有按键：

| 按键 | 浏览器执行的操作 | 在 LeapMux 中的替代方式 |
| --- | --- | --- |
| `⌘N` / `Ctrl+N` | 打开浏览器窗口 | 标签栏中的 **New Agent** 按钮 |
| `⌘T` / `Ctrl+T` | 打开浏览器标签页 | 标签栏中的 **New Terminal** 按钮 |
| `⌘W` / `Ctrl+W` | 关闭显示 LeapMux 的浏览器标签页 | LeapMux 标签页上的 **×** |
| `⇧⌘T` / `Ctrl+Shift+T` | 重新打开浏览器标签页 | 标签页右键菜单中的 **Reopen Closed Tab** |
| `⇧⌘N` / `Ctrl+Shift+N` | 打开无痕窗口 | 标签页右键菜单中的 **Reopen Closed Tab** |
| `Ctrl+PageUp`、`Ctrl+PageDown`（Windows 和 Linux） | 切换浏览器标签页 | `Ctrl+Shift+[`、`Ctrl+Shift+]` |

如需使用所有快捷键，请选择以下任一方式：

- 使用 LeapMux Desktop。
- 在 Chrome 或 Edge 中，通过浏览器菜单将 LeapMux 安装为应用。在已安装应用的窗口中，浏览器会将这些按键传递给 LeapMux。
- [为相应命令指定其他按键](#change-a-shortcut)。

## 使用命令面板查找任意内容 {#find-anything-with-the-command-palette}

命令面板是一个搜索框，可以查找您能够打开的所有内容。按 `⌘K` / `Ctrl+K`，或快速连按两次 `Shift`。即使焦点在终端或浏览器标签页中，打开命令面板的快捷键也会优先生效。在终端中也可以连按两次 Shift 打开命令面板。

输入几个字母，使用 `↑` 和 `↓` 选择条目，然后按 `Enter`。命令面板会搜索以下内容：

- 所有工作空间中等待您处理的审批请求和问题。选择条目会打开相应的标签页并显示该请求，但绝不会代您回应。
- 您最近的导航历史记录，紧接在等待您处理的审批请求和问题下方。
- 您的工作空间和已打开的标签页，包括第九个之后的标签页。
- 当前分支更改的文件。
- [共享记忆](/docs/workspace/shared-memory/)的条目，至少输入一个词后才会显示。
- 目标智能体的技能和命令。
- 目标智能体或草稿的[设置](/docs/agents/chat/#change-the-settings-during-a-session)，至少输入一个字母后才会显示。`opus` 或 `xhigh` 会直接找到选项。`model` 会找到 **Switch Model…**，选择它会打开模型列表。按 `Esc` 可从该列表返回搜索。
- LeapMux 的命令。条目还会显示该命令的快捷键。

使用前缀开始搜索以缩小列表范围：

- `/` 仅搜索目标智能体的技能、命令和设置。点击 **Change…** 可以选择其他目标智能体或草稿。按 `Enter` 可在 composer 中准备技能，按 `⌘Enter` / `Ctrl+Enter`（或点击 **Run**）可立即运行技能或将其加入队列。当前智能体空闲且其 composer 为空时，`/compact` 和 `/clear` 等内置命令在按 `Enter` 后会立即运行。
- `>` 仅搜索 LeapMux 的命令和目标智能体的设置。
- `@` 仅搜索工作空间、标签页、共享记忆和分支中更改的文件。

如果其他工具也使用连按两次 `Shift` 的操作，请打开 **Preferences → Keyboard Shortcuts**，然后关闭 **Open the command palette with Shift Shift**。此更改只影响您当前使用的设备。

## 发送消息 {#send-a-message}

composer 是聊天下方的消息输入框。采用默认设置时，它使用以下按键：

| 按键 | 作用 |
| --- | --- |
| `⌘Enter` / `Ctrl+Enter` | 发送消息。智能体工作时，消息会插入正在运行的轮次。 |
| `⌥⌘Enter` / `Ctrl+Alt+Enter` | 将消息发送到队列。智能体会等正在运行的轮次结束后再读取该消息。 |
| `Enter` | 换行。 |

composer 的 **+** 菜单中有两个开关可以更改这些按键。第一个开关在 macOS 上是 **Send with ⌘⏎**，在 Windows 和 Linux 上是 **Send with Ctrl+⏎**。第二个开关是 **Send and Steer**，它决定主按键是否将消息插入正在运行的轮次。

| Send with ⌘⏎ | Send and Steer | 插入正在运行的轮次 | 加入队列 | 换行 |
| --- | --- | --- | --- | --- |
| 开启 | 开启 | `⌘Enter` / `Ctrl+Enter` | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `Enter` |
| 开启 | 关闭 | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `⌘Enter` / `Ctrl+Enter` | `Enter` |
| 关闭 | 开启 | `Enter` | `⌥Enter` / `Alt+Enter` | `Shift+Enter` |
| 关闭 | 关闭 | `⌥Enter` / `Alt+Enter` | `Enter` | `Shift+Enter` |

**Send** 按钮的作用与主按键相同。

有时，智能体无法在轮次中读取消息。如果 **Send and Steer** 已开启，消息会在队列中等待。如果已关闭，带有 `⌥` / `Alt` 的按键与 [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer) 的作用相同，智能体接下来就会读取该消息。

### 立即发送等待中的消息 {#send-a-waiting-message-now}

composer 为空时，`⌘Enter` / `Ctrl+Enter` 作用于队列。它会恢复已暂停的队列，还会将智能体当前可以接收的第一条消息插入正在运行的轮次。如果该消息显示 [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer) 而不是 **Steer**，该按键的作用与该按钮相同。

如果队列正在等待您重新登录智能体，同一按键会打开 **Recover Login** 对话框。它不会在该对话框中确认任何内容。

## 所有默认快捷键 {#all-default-shortcuts}

对于 **Preferences → Keyboard Shortcuts** 中列出的操作，下面使用其中显示的名称。“Unbound”表示在您为该操作指定按键之前，它没有按键。

{{< table-filter placeholder="按操作、按键或分类筛选快捷键…" class="lm-table-filter--shortcuts" >}}

### 应用与工作空间 {#app-and-workspaces}

| 操作 | macOS | Windows / Linux | 备注 |
| --- | --- | --- | --- |
| Open Preferences（打开偏好设置） | `⌘,` | `Ctrl+,` | |
| Open Usage（打开用量） | `⌘U` | `Ctrl+U` | 在 Windows 和 Linux 上，如果终端获得焦点，则由终端接收此按键。 |
| Command Palette（命令面板） | `⌘K` | `Ctrl+K` | [搜索标签页、文件和命令](#find-anything-with-the-command-palette)。连按两次 `Shift` 的作用相同。 |
| Search Everywhere…（全局搜索） | `⇧⌘F` | `Ctrl+Shift+F` | 打开[全局搜索](/docs/workspace/search/)。在 Windows 和 Linux 上，如果终端获得焦点，`Ctrl+Shift+F` 会改为用于终端内查找。可展开的启动器会使用此按键切换完整视图。 |
| Find in Active Pane（在当前窗格中查找） | `⌘F` | `Ctrl+F` | 在当前聊天、文件、artifact 或终端中打开 [Find 栏](/docs/workspace/search/#find-inside-one-tab)。在 Windows 和 Linux 上，如果终端获得焦点，则由终端接收 `Ctrl+F`。 |
| Next Search Result（下一个搜索结果） | `F4` | `F4` | 跳转到全局搜索中的下一个结果。 |
| Previous Search Result（上一个搜索结果） | `⇧F4` | `Shift+F4` | 跳转到全局搜索中的上一个结果。 |
| New Workspace（新建工作空间） | `⌥⌘N` | `Ctrl+Alt+N` | 打开启动器。打开第一个标签页时会创建工作空间。 |
| New Scratch Agent（在 Scratch 文件夹中新建智能体） | Unbound | Unbound | 以 [Scratch 文件夹](/docs/agents/start-an-agent/#work-without-a-project)打开启动器。 |
| New Scratch Terminal（在 Scratch 文件夹中新建终端） | Unbound | Unbound | 与上一项相同，但用于新建终端。 |
| New Automation…（新建自动化） | Unbound | Unbound | 打开用于创建新[自动化](/docs/automations/)的表单。 |
| Open Side Chats（打开侧边聊天） | Unbound | Unbound | 打开您的[侧边聊天](/docs/agents/side-chats/#find-a-side-chat-again)列表。 |
| Open Memory（打开记忆） | Unbound | Unbound | 打开[共享记忆](/docs/workspace/shared-memory/)。 |
| 关闭菜单、搜索或对话框 | `Esc` | `Esc` | 每次关闭其中一个。无法更改此按键。 |

### 标签页 {#tabs}

| 操作 | macOS | Windows / Linux | 备注 |
| --- | --- | --- | --- |
| New Agent（新建智能体） | `⌘N` | `Ctrl+N` | 以[当前标签页的文件夹](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)打开启动器。 |
| New Terminal（新建终端） | `⌘T` | `Ctrl+T` | 与上一项相同，但用于新建终端。 |
| Configure Browser Tab（配置浏览器标签页） | `⇧⌘B` | `Ctrl+Shift+B` | 打开用于新建浏览器标签页的表单。 |
| Configure Computer Tab（配置电脑标签页） | `⇧⌘U` | `Ctrl+Shift+U` | 打开用于新建[电脑标签页](/docs/workspace/computer/)的表单。 |
| Close Active Tab（关闭当前标签页） | `⌘W` | `Ctrl+W` | |
| Reopen Closed Tab（重新打开已关闭的标签页） | `⇧⌘T` 或 `⇧⌘N` | `Ctrl+Shift+T` 或 `Ctrl+Shift+N` | |
| Switch to Tab 1 到 9（切换到第 1 到 9 个标签页） | `⌘1` 到 `⌘9` | `Ctrl+1` 到 `Ctrl+9`，或 `Alt+1` 到 `Alt+9` | 按获得焦点的 tile 中显示的顺序对标签页计数，包括草稿。数字小键盘上的数字在此处无效。 |
| Previous Tab（上一个标签页） | `⇧⌘[` 或 `⌘PageUp` | `Ctrl+Shift+[` 或 `Ctrl+PageUp` | 在 LeapMux Desktop 中，`Ctrl+Shift+Tab` 也可以切换到上一个标签页。 |
| Next Tab（下一个标签页） | `⇧⌘]` 或 `⌘PageDown` | `Ctrl+Shift+]` 或 `Ctrl+PageDown` | 在 LeapMux Desktop 中，`Ctrl+Tab` 也可以切换到下一个标签页。 |
| Jump to Next Tab Needing Attention（跳转到下一个需要处理的标签页） | `⌘J` | `Ctrl+J` | 在所有工作空间中查找。问题和审批请求优先。在 Windows 或 Linux 上，如果焦点在终端中，请按 `Ctrl+Shift+J`。 |
| Toggle Floating Tab（切换标签页的浮动状态） | Unbound | Unbound | 将标签页移到浮动窗口中，或移回主窗口。 |
| Locate Active Tab（定位当前标签页） | Unbound | Unbound | 在侧边栏中显示当前标签页。 |
| Toggle Pin Tab（切换标签页的固定状态） | Unbound | Unbound | 固定或取消固定当前标签页。 |

### 导航 {#navigation}

| 操作 | macOS | Windows / Linux | 备注 |
| --- | --- | --- | --- |
| Go Back（后退） | `⌘[`、`⌘←`、`⌃-` 或 `BrowserBack` | `Alt+←` 或 `BrowserBack` | 在访问过的标签页、工作空间和标签页内的位置中后退一步。在 macOS 上，`⌘←` 在文本字段、编辑器和终端之外有效。 |
| Go Forward（前进） | `⌘]`、`⌘→`、`⌃⇧-` 或 `BrowserForward` | `Alt+→` 或 `BrowserForward` | 在导航历史记录中前进一步。在 macOS 上，`⌘→` 在文本字段、编辑器和终端之外有效。 |
| Show Navigation History…（显示导航历史记录） | Unbound | Unbound | 打开导航历史记录列表。如需用鼠标打开，请在标题栏中右键点击或按住 **Go Back** 或 **Go Forward**。 |

`BrowserBack` 和 `BrowserForward` 在所有情况下都有效，但在 Firefox 中运行 LeapMux 时除外。鼠标的后退和前进按键在所有平台上都有效。在 Windows 和 Linux 上，`Ctrl+[` 和 `Ctrl+]` 会直接传递给获得焦点的终端。如需了解导航历史记录恢复的内容，请参阅[后退与前进导航](/docs/workspace/tabs/#navigate-back-and-forward)。

### 启动器 {#launcher}

以下按键适用于启动器，即用于打开智能体、终端、浏览器标签页或电脑标签页的表单。

| 操作 | macOS | Windows / Linux | 备注 |
| --- | --- | --- | --- |
| 打开标签页 | `⌘Enter` | `Ctrl+Enter` | |
| 打开标签页，并让启动器保持打开 | `⌥⌘Enter` | `Ctrl+Alt+Enter` | 适用于智能体和终端。标签页在后台打开。 |
| 在终端的第一条命令中换行 | `⇧Enter` | `Shift+Enter` | |
| Refresh New Tab（刷新新标签页） | `⌘R` 或 `F5` | `Ctrl+R` 或 `F5` | 更新机器、智能体、模型、分支和文件。 |
| Toggle Launcher Full View（切换启动器完整视图） | `⇧⌘F` | `Ctrl+Shift+F` | 放大较小 tile 中的启动器。 |
| 关闭启动器 | `Esc` | `Esc` | 如果您输入了内容，LeapMux 会显示 **Undo**，持续几秒钟。 |

### 布局与视图 {#layout-and-view}

| 操作 | macOS | Windows / Linux | 备注 |
| --- | --- | --- | --- |
| Split Tile Horizontally（水平拆分 tile） | `⌘\` | `Ctrl+\` | 拆分为两行。 |
| Split Tile Vertically（垂直拆分 tile） | `⇧⌘\` | `Ctrl+Shift+\` | 拆分为两列。 |
| Toggle Left Sidebar（显示或隐藏左侧边栏） | `⌥⌘[` | `Ctrl+Alt+[` | |
| Toggle Right Sidebar（显示或隐藏右侧边栏） | `⌥⌘]` | `Ctrl+Alt+]` | |
| Toggle Overview（显示或隐藏概览） | `⇧⌘O` | `Ctrl+Shift+O` | 显示正在工作的智能体、需要处理的条目和活动摘要。 |
| Scroll Active Tab Up One Page（将当前标签页向上滚动一页） | `⌥PageUp` | `Alt+PageUp` | 适用于智能体标签页和终端标签页。 |
| Scroll Active Tab Down One Page（将当前标签页向下滚动一页） | `⌥PageDown` | `Alt+PageDown` | 适用于智能体标签页和终端标签页。 |

### 标签栏与工作空间列表 {#tab-bar-and-workspace-list}

当标签栏获得焦点，或左侧边栏中的某一行获得焦点时，可以使用以下按键。这些按键无法更改。

| 焦点位置 | 按键 | 作用 |
| --- | --- | --- |
| 标签页 | `←`、`→`、`Home`、`End` | 将焦点移到另一个标签页。按 `Enter` 打开该标签页。 |
| 标签页 | `Delete` | 关闭该标签页。 |
| 工作空间 | `Space`、`→`、`←` | 展开或折叠其标签页列表。 |
| 侧边栏中的工作空间、checkout、文件夹或标签页 | `⌥↑` / `Alt+↑`、`⌥↓` / `Alt+↓` | 在[手动顺序](/docs/workspace/workspaces/#arrange-the-rows)中将该行向上或向下移动一位。 |
| 工作空间 | `F2` | 重命名该工作空间。 |
| 工作空间 | `Shift+F10` | 打开该工作空间的菜单。 |

### 文件 {#files}

| 操作 | macOS | Windows / Linux | 备注 |
| --- | --- | --- | --- |
| Refresh Directory Tree（刷新目录树） | `⌘R` 或 `F5` | `Ctrl+R` 或 `F5` | 如果浏览器标签页获得焦点，则由它接收这些按键。如果终端获得焦点，则由终端接收 `F5`；在 Windows 和 Linux 上，终端还会接收 `Ctrl+R`。 |
| Toggle Hidden Files（切换隐藏文件的显示） | `⇧⌘H` | `Ctrl+Shift+H` | 显示或隐藏名称以点开头的文件。 |

### 聊天 {#chat}

| 操作 | macOS | Windows / Linux | 备注 |
| --- | --- | --- | --- |
| Insert Emoji（插入表情符号） | `⇧⌘.` | `Ctrl+Shift+.` | 在聊天或智能体草稿中打开[选择器](/docs/agents/chat/#send-a-message)。也可以在命令面板中选择 **Insert Emoji**，或从斜杠命令的补全列表中选择 `/emoji`。 |
| Insert Unicode Character（插入 Unicode 字符） | `⌥⌘.` | `Ctrl+Alt+.` | 打开同一个选择器并切换到 **Unicode**。也可以在命令面板中选择 **Insert Unicode Character**，或从斜杠命令的补全列表中选择 `/unicode`。 |
| Resume Queue and Steer or Preempt（恢复队列并引导或抢占） | `⌘Enter` | `Ctrl+Enter` | 仅在 composer 为空时有效。 |
| Go to Previous Prompt（转到上一条提示词） | `⌥⌘↑` | `Ctrl+Alt+↑` | |
| Go to Next Prompt（转到下一条提示词） | `⌥⌘↓` | `Ctrl+Alt+↓` | |
| Go to Previous Landmark That Needs You（转到上一个需要您处理的标记点） | `⌥⇧⌘↑` | `Ctrl+Alt+Shift+↑` | 等待您处理、已停止或已失败的轮次。 |
| Go to Next Landmark That Needs You（转到下一个需要您处理的标记点） | `⌥⇧⌘↓` | `Ctrl+Alt+Shift+↓` | |
| Go to Next Error（转到下一个错误） | `⌥⌘E` | `Ctrl+Alt+E` | |
| Toggle Chat Outline（显示或隐藏聊天大纲） | `⌘O` | `Ctrl+O` | |
| Go Back in Chat（在聊天中返回） | `⌥⌘B` | `Ctrl+Alt+B` | 返回在聊天中开始跳转之前的位置。 |
| Send Message（发送消息） | Unbound | Unbound | 再添加一个用于发送消息的按键。 |

### 终端 {#terminal}

| 操作 | macOS | Windows / Linux | 备注 |
| --- | --- | --- | --- |
| Toggle Quake Terminal（打开或关闭 Quake 终端） | ``⌃` `` | ``Ctrl+` `` | 在 macOS 上同样使用 Control，因为 macOS 使用 ``⌘` `` 切换窗口。 |
| Find in Terminal（在终端中查找） | `⌘F` | `Ctrl+Shift+F` | 打开终端的 Find 栏。在 Windows 和 Linux 上，`Ctrl+F` 保留给 shell 使用。 |
| Open Quake Terminal（打开 Quake 终端） | Unbound | Unbound | |
| Close Quake Terminal（关闭 Quake 终端） | Unbound | Unbound | |
| Send Ctrl+K to Terminal（向终端发送 Ctrl+K） | | `Ctrl+Shift+K` | 将 `Ctrl+K` 发送给终端中运行的程序。在 macOS 上，直接按 `Ctrl+K`。 |
| Go to Line Start（转到行首） | `⌘←` | | |
| Go to Line End（转到行尾） | `⌘→` | | |
| Go to Previous Word（转到上一个单词） | `⌥←` | | |
| Go to Next Word（转到下一个单词） | `⌥→` | | |

### 浏览器标签页 {#browser-tabs}

| 操作 | macOS | Windows / Linux | 备注 |
| --- | --- | --- | --- |
| Select Element（选择元素） | `⇧⌘E` | `Ctrl+Shift+E` | 在获得焦点的浏览器标签页中启动或停止元素选取器。 |

### 电脑标签页 {#computer-tabs}

| 操作 | macOS | Windows / Linux | 备注 |
| --- | --- | --- | --- |
| Point & Ask | `⇧⌘E` | `Ctrl+Shift+E` | 在获得焦点的[电脑标签页](/docs/workspace/computer/)中启动或停止 Point & Ask。 |

### LeapMux Desktop {#leapmux-desktop}

| 操作 | macOS | Windows / Linux | 备注 |
| --- | --- | --- | --- |
| Open in External App（在外部应用中打开） | `⇧⌘E` | `Ctrl+Shift+E` | [在编辑器中打开标签页的文件夹](/docs/preferences/settings/#open-a-folder-in-your-editor)。 |
| Zoom In（放大） | `⌘=` 或 `⌘Num+` | `Ctrl+=` 或 `Ctrl+Num+` | |
| Zoom Out（缩小） | `⌘-` 或 `⌘Num-` | `Ctrl+-` 或 `Ctrl+Num-` | |
| Actual Size（实际大小） | `⌘0` 或 `⌘Num0` | `Ctrl+0` 或 `Ctrl+Num0` | |
| Open Web Inspector（打开 Web 检查器） | `⌥⌘I` 或 `F12` | `Ctrl+Alt+I` 或 `F12` | |
| Quit Application（退出应用程序） | `⌘Q` | `Ctrl+Q` | |

### 在 composer 中编辑文本 {#text-editing-in-the-composer}

这些按键无法更改。

| 光标位置 | 按键 | 作用 |
| --- | --- | --- |
| 任意文本 | `⌘E` / `Ctrl+E` | 开启或关闭行内代码格式。 |
| 选中了文本或光标位于链接中 | `⇧⌘K` / `Ctrl+Shift+K` | 为选中的文本添加链接，或编辑当前链接。 |
| 行内代码的边缘 | `←`、`→` | 将光标移入或移出代码。光标的位置表明输入的内容在代码内还是代码外。 |
| 任意文本 | `Shift+Tab` | 如果智能体支持，则开启或关闭 Plan 模式。 |
| 刚输入的格式（例如粗体文本或链接）的末尾 | `Backspace`，或 `⌘Z` / `Ctrl+Z` | 撤销格式，恢复您输入的字符。 |
| 打开的自动补全弹窗（`/`、`$`、`@`、`:`、`&`） | `↑`、`↓`、`Tab`、`Enter`、`Esc` | 在匹配项之间移动、接受高亮显示的条目或关闭弹窗。接受智能体的设置（例如 `/model opus`）后，该设置会立即生效。 |
| 带有类别标签页的提及弹窗或表情符号弹窗 | `⌥←`、`⌥→` / `Alt+←`、`Alt+→` | 切换提及类别或表情符号的肤色。 |
| 在 composer 中选中的提及项 | `Shift+F10` | 显示该提及项的可用操作。 |
| 紧接在自动替换的表情符号（`:laugh:`）或 HTML 实体（`&middot;`）之后 | `Backspace` | 一步恢复原始短代码或实体文本。 |
| 列表项、引用或代码块 | `Tab` | 增加一级缩进。 |
| 列表项或引用的开头 | `Backspace` | 减少一级缩进。 |
| 标题 | `Tab` | 将标题降低一级。 |
| 标题的开头 | `Backspace` | 将标题提升一级。一级标题会变为普通段落。 |
| 表格 | `Tab` | 移到下一个单元格。在最后一个单元格中，会添加一行。 |
| 空列表项 | `Enter` | 将该项向列表外移出一级。如果该项位于列表中间，列表会拆分为两个。 |
| 代码块的第一行或最后一行，或者表格的第一行或最后一行 | `↑`、`↓` | 将光标移到上方或下方的文本。如果那里没有可以输入文本的行，则会添加一行；如果光标离开时该行仍为空，该行就会消失。 |
| 空代码块 | `Backspace` | 将代码块转换为普通段落。 |

要接受表情符号或字符的补全建议（`:` 和 `&`），先按 `↑` 或 `↓`，再按 `Enter`。否则，`Enter` 保持原有功能。

## 更改快捷键 {#change-a-shortcut}

1. 打开 **Preferences → Keyboard Shortcuts**。
2. 找到该命令所在的行，然后点击 **Binding** 列中的按键。按钮会显示 **Press Keys…**。
3. 按新的组合键。如需取消，请按 `Esc`。

LeapMux 会立即保存新的快捷键，并应用于您账户的每台设备。**Source** 列会从“Default”变为“Custom”。

{{< screenshot src="preferences-keyboard-shortcuts" alt="Preferences 的 Keyboard Shortcuts 类别：包含 Command、Binding 和 Source 列的表格" caption="点击 Binding 列中的按键可更改它，点击旁边的 × 可移除它，点击 + 可添加另一个按键。" >}}

- **添加第二个按键：**\ 点击最后一个按键后面的 **+**，然后按新的组合键。该命令会保留其他按键。
- **当命令有两个按键时：**\ 每个按键都有自己的按钮。新按键只会取代您点击的那个按键。
- **移除按键：**\ 点击按键旁边的 **×**。该命令的其他按键会保留。没有按键的命令会显示“Unbound”。点击该按钮可重新为命令指定按键。
- **恢复默认值：**\ 点击该行中的 **Reset**。该命令会恢复其所有默认按键。
- **当组合键已被其他命令使用时：**\ LeapMux 会拒绝该组合键并显示占用它的命令，但仅限两个命令具有相同[条件](#limit-a-shortcut-to-one-situation)的情况。如果条件不同，LeapMux 会接受该组合键，而该按键仍可能运行另一个命令。在这种情况下，请选择其他组合键。
- **当组合键不包含 `⌘`、`Ctrl`、`⌥` / `Alt` 或 `⇧` 时：**\ 如果光标位于文本字段中，该组合键不起作用。`F1` 到 `F12` 键在文本字段中始终有效。

## 使用两个连续按键，或设置条件 {#use-two-keys-in-sequence-or-set-a-condition}

Preferences 中的表格为每个按键记录一个组合键。如需为命令指定由两个按键组成的序列，或[让快捷键仅在特定情况下生效](#limit-a-shortcut-to-one-situation)，请使用 [`leapmux` 命令](/docs/cli/cli-guide/)写入 `keybindings` 设置。

{{< callout type="warning" >}}
`settings set` 会替换您的整个自定义快捷键列表。请先运行 `leapmux settings get keybindings --json`，并复制要保留的每个条目。
{{< /callout >}}

以下示例为一个命令指定按键序列，为另一个命令添加第二个按键，并移除第三个命令的按键：

```bash
leapmux settings set keybindings '[
  { "command": "app.toggleHiddenFiles", "key": "F8 $mod+h" },
  { "command": "app.openPreferences", "key": "$mod+Comma" },
  { "command": "app.openPreferences", "key": "F9" },
  { "command": "app.closeActiveTab", "key": "" }
]'
```

- `command` 是[下表](#command-ids)中的 ID。
- `key` 保存组合键。`$mod` 在 macOS 上是 Command，在 Windows 和 Linux 上是 Ctrl。空格用于分隔序列中的两个步骤。请在 1 秒内按下第二步的按键。
- 一个命令的条目会替换其所有默认按键。请为该命令必须具有的每个按键各写一个条目，包括您想保留的默认按键。如果条目的 `key` 为空，该命令将没有按键。

字母使用小写，以下按键使用名称：`Comma`、`Backslash`、`BracketLeft`、`BracketRight`、`ArrowUp`、`PageUp`、表示数字小键盘数字的 `Numpad0`，以及表示 `Esc` 下方按键的 `grave`。列表最多可容纳 200 个条目。LeapMux 会忽略 `Escape` 的条目。

### 让快捷键仅在特定情况下生效 {#limit-a-shortcut-to-one-situation}

条目可以在 `when` 中包含条件，例如 `"when": "activeTabType == \"terminal\" && !dialogOpen"`。如果没有 `when`，该条目会使用其命令的默认条件。可以使用 `&&`、`||`、`!`、`==`、`!=` 和括号。

| 名称 | 值 |
| --- | --- |
| `activeTabType` | `"agent"`、`"terminal"`、`"browser"`、`"computer"`、`"file"`、`"image"`、`"artifact"`、`"artifact-group"`、`"artifacts"` 或 `"usage"` |
| `platform` | `"mac"`、`"windows"` 或 `"linux"` |
| `isDesktop` | 在 LeapMux Desktop 中为 true |
| `dialogOpen` | 对话框打开时为 true |
| `sidebarVisible` | 左侧边栏打开时为 true |
| `draftTabActive` | 当前标签页是启动器时为 true |
| `launcherExpandable` | 启动器可以打开其较大视图时为 true |
| `inputFocused` | 光标位于任意文本字段中时为 true |
| `editorFocused` | 光标位于 Markdown 编辑器中时为 true |
| `chatInputFocused` | 光标位于 composer 中时为 true |
| `chatInputEmpty` | composer 为空时为 true |
| `terminalFocused` | 终端获得焦点时为 true |
| `browserFocused` | 浏览器标签页中的网页获得焦点时为 true |
| `browserPaneFocused` | 浏览器标签页的任意部分（例如工具栏）获得焦点时为 true |
| `computerPaneFocused` | 电脑标签页的任意部分（例如工具栏）获得焦点时为 true |

### 命令 ID {#command-ids}

| 分组 | ID |
| --- | --- |
| 应用与工作空间 | `app.openPreferences`、`app.openUsage`、`app.commandPalette`、`app.openGlobalSearch`、`app.findInPane`、`app.searchNextResult`、`app.searchPreviousResult`、`app.newWorkspace`、`app.newScratchAgent`、`app.newScratchTerminal`、`app.newAutomation` |
| 标签页 | `app.newAgent`、`app.newTerminal`、`app.configureBrowserTab`、`app.configureComputerTab`、`app.closeActiveTab`、`app.reopenClosedTab`、`app.switchToTab1` 到 `app.switchToTab9`、`app.previousTab`、`app.nextTab`、`app.nextAttentionTab`、`app.toggleFloatingTab`、`app.locateActiveTab`、`app.togglePinTab` |
| 导航 | `app.goBack`、`app.goForward`、`app.showNavigationHistory` |
| 启动器 | `app.refreshNewTab`、`app.toggleLauncherFullView` |
| 布局与视图 | `app.splitTileHorizontal`、`app.splitTileVertical`、`app.toggleLeftSidebar`、`app.toggleRightSidebar`、`app.scrollActiveTabPageUp`、`app.scrollActiveTabPageDown` |
| 文件 | `app.refreshDirectoryTree`、`app.toggleHiddenFiles` |
| 聊天 | `chat.insertEmoji`、`chat.insertUnicode`、`chat.sendMessage`、`chat.advanceInputQueue`、`chat.previousPrompt`、`chat.nextPrompt`、`chat.previousAttention`、`chat.nextAttention`、`chat.nextError`、`chat.toggleOutline`、`chat.navigateBack` |
| 终端 | `terminal.toggleQuake`、`terminal.openQuake`、`terminal.closeQuake`、`terminal.find`、`terminal.sendCtrlK`、`terminal.lineStart`、`terminal.lineEnd`、`terminal.wordLeft`、`terminal.wordRight` |
| 浏览器标签页 | `browser.selectElement` |
| 电脑标签页 | `computer.selectElement` |
| LeapMux Desktop | `app.openInExternalApp`、`app.zoomInWebview`、`app.zoomOutWebview`、`app.resetWebviewZoom`、`app.openWebInspector`、`app.quit` |

## 如果快捷键不起作用或被意外触发 {#if-a-shortcut-does-nothing-or-runs-by-accident}

- **网页浏览器占用了该按键。**\ 请参阅[网页浏览器保留的按键](#keys-that-a-web-browser-keeps-for-itself)。
- **您按了 `AltGr`。**\ `AltGr` 用于输入字符，例如 `€`，因此包含它的组合键不会触发 LeapMux 的任何快捷键。对于包含 `Ctrl+Alt` 的快捷键，请按 `Ctrl` 和左侧的 `Alt` 键。
- **正在使用输入法。**\ 当您使用输入法输入中文、日文、韩文或其他文字时，LeapMux 不会触发任何快捷键。用于确认文字的 `Enter` 不会发送消息。

包含字母或数字的快捷键取决于按键的位置，因此在每种键盘布局上都位于相同的位置。LeapMux 显示的是美式键盘在该位置上的字母。例如，在法语键盘上，按键 `A` 会显示为 `Q`。

## 相关页面 {#related}

- [偏好设置](/docs/preferences/settings/)列出了所有其他设置。
- [消息排队、定时发送与引导智能体](/docs/agents/input-queue/)说明智能体工作时如何处理消息。
- [终端](/docs/workspace/terminals/)介绍了 Quake 终端。
