---
title: "标签页"
description: "切换、重命名、关闭、重新打开和移动工作空间中的标签页，并找回消失的标签页。"
type: docs
weight: 3
source_blob: 6e6fa239f3be1ef846ae0225719944796c15dd61
---

每个标签页显示一项内容，例如与智能体的对话或一个文件。本页介绍如何在工作空间的标签页之间切换，以及如何关闭、重新打开和移动标签页。如需启动新的标签页，请参阅[打开标签页](/docs/workspace/open-a-tab/)。

标签页位于 tile 中。tile 是窗口中的一个矩形区域，有自己的标签栏，一次显示一个标签页。如需同时查看多个标签页，请[拆分 tile](/docs/workspace/layout/)。

## 标签页的类型 {#types-of-tabs}

| 类型 | 显示的内容 |
| --- | --- |
| 智能体 | [与编程智能体的对话](/docs/agents/chat/) |
| 终端 | [shell](/docs/workspace/terminals/) |
| 浏览器 | [您和智能体使用的实时网页](/docs/workspace/browser/) |
| 电脑 | [您和智能体使用的电脑桌面](/docs/workspace/computer/) |
| 文件 | [文件或其 Git 差异，只读](/docs/workspace/files-and-diffs/) |
| 图片 | 智能体回答中的图片 |
| Artifact | [报告、示意图或文件的一个版本](/docs/workspace/artifacts/) |
| Artifact Group（artifact 分组） | [相关 artifact 的文件夹](/docs/workspace/artifact-groups/) |
| Artifacts Library | [您的所有 artifact](/docs/workspace/artifacts/) |
| 用量 | [token、费用和限额](/docs/agents/usage/)。一个工作空间最多有一个。 |
| Side Chats（侧边聊天） | [您在智能体对话之外提出的问题](/docs/agents/side-chats/#find-a-side-chat-again)。一个工作空间最多有一个。 |
| Memory（共享记忆） | [共享的条目、指令和角色](/docs/workspace/shared-memory/)。一个工作空间最多有一个。 |
| Automation（自动化） | [已保存的自动化的运行记录、配置和版本](/docs/automations/runs/) |
| Previous Attempt（上一次尝试） | [切换智能体之前的对话，只读](/docs/agents/restart-and-fork/#switch-agents-with-failover) |
| Overview（概览） | [正在进行的工作和近期活动](/docs/workspace/attention/#open-overview)。一个工作空间最多有一个。 |
| Search（搜索） | [一次搜索及其结果](/docs/workspace/search/#compare-searches)。可以在不同的 tile 中比较多次搜索的结果。 |

[偏好设置](/docs/preferences/settings/)会在当前窗口的标签页中打开。在宽屏幕上切换工作空间时，偏好设置仍会显示在工作空间旁边。

## 在标签页之间切换 {#switch-between-tabs}

- **在同一个 tile 中：**\ 点击标签页。按 `⇧⌘[` 和 `⇧⌘]` / `Ctrl+Shift+[` 和 `Ctrl+Shift+]` 可以转到上一个和下一个标签页。在 LeapMux Desktop 中，`Ctrl+Shift+Tab` 和 `Ctrl+Tab` 具有相同的作用。
- **按历史记录后退与前进：**\ 在 macOS 上按 `⌘[` 和 `⌘]`，在 Windows 和 Linux 上按 `Alt+←` 和 `Alt+→`，或者使用标题栏中的 **Go Back** 和 **Go Forward**。请参阅[后退与前进导航](#navigate-back-and-forward)。
- **在另一个 tile 或工作空间中：**\ 在左侧边栏中点击标签页。
- **在手机上：**\ 点按顶部当前标签页的名称，可以查看此 tile 的标签页。如需转到其他 tile 的标签页，请打开左侧边栏。

如果标签页太多，标签栏中显示不下，请使用鼠标滚轮滚动标签栏。

标签栏用下划线标出选中的标签页。在侧边栏和手机上的标签页列表中，对勾表示当前标签页。

标签页上的圆点表示有您尚未查看的内容。打开标签页后，圆点会消失。

脚本或智能体可以[在自己的标签页上显示状态](/docs/cli/inside-a-tab/)。如果脚本或智能体报告进度百分比，徽标就会随进度逐渐填满。在手机上，点按标签页名称即可查看进度环所表示的具体百分比。

将指针悬停在标签页标题或状态徽标上，即可查看完整标题、状态和进度。还可以查看该标签页是否已固定，以及有多少个直接子标签页。

在标签栏、标签页列表或侧边栏中，将指针悬停在智能体标签页的图标、标题或状态徽标上。无需切换标签页，即可在 **Agent Info** 中查看会话详情。如果有状态徽标，卡片中也会显示。将指针移入卡片，然后点击所需值旁边的复制按钮。

如果[子标签页](/docs/workspace/open-a-tab/#open-a-child-tab)与父标签页使用不同的 checkout 或文件夹，侧边栏会在子标签页标题前显示分支或文件夹图标。将指针悬停在图标上即可查看位置。在未归档的工作空间中，点击图标即可打开该位置的菜单。

## 后退与前进导航 {#navigate-back-and-forward}

LeapMux 会记录您在各个工作空间、标签页和标签页内的视图中访问过的位置，因此可以在这些位置之间后退和前进。

### 逐步后退与前进 {#step-back-and-forward}

- **键盘：**\ 在 macOS 上按 `⌘[` 和 `⌘]`，在 Windows 和 Linux 上按 `Alt+←` 和 `Alt+→`。在 macOS 上，`⌘←` 和 `⌘→` 在文本字段、编辑器和终端之外也可以后退和前进，`⌃-` 和 `⌃⇧-` 在所有位置都有效。`BrowserBack` 和 `BrowserForward` 实体按键在所有情况下都有效，但在 Firefox 中运行 LeapMux 时除外。
- **鼠标：**\ 点击鼠标上的后退和前进侧键。
- **标题栏和菜单：**\ 点击标题栏中的 **Go Back** 和 **Go Forward**。在 macOS 的 LeapMux Desktop 中，菜单栏的 **Go** 菜单也包含相同的命令。
- **在手机上：**\ 打开左上角菜单以使用 **Go Back**、**Go Forward** 和 **Navigation History…**，或使用标签页列表顶部的 **Go Back** 和 **Go Forward** 箭头。

### 跳转到更早的位置 {#jump-to-an-earlier-place}

在标题栏中右键点击或按住 **Go Back** 或 **Go Forward**，打开 **Navigation History**，然后点击任意访问记录即可直接跳转。前进记录显示在分隔线上方，当前访问记录带有对勾，更早的记录显示在下方。当列表中的访问记录超过 8 条时，顶部会出现筛选框。

{{< screenshot src="navigation-history-popover" alt="标题栏中的 Go Back 和 Go Forward 箭头，旁边是打开的 Navigation History 列表：分隔线上方为 Test shell，带有对勾的当前项为 backoff.go（L12-L16），下方为 Check retries 和 Telemetry" caption="在标题栏中右键点击或按住 Go Back 或 Go Forward，即可跳转到任意最近的访问记录。" >}}

也可以打开[命令面板](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)（按 `⌘K` / `Ctrl+K`，或连按两次 `Shift`），然后在 **Navigation History** 下选择条目，该分区紧接在需要您处理的条目下方。如需通过键盘打开 **Navigation History** 列表，请在 **Preferences → Keyboard Shortcuts** 中为 **Show Navigation History…** 指定快捷键。

{{< screenshot src="command-palette-navigation-history" alt="Command Palette 顶部显示 Navigation History 分区，其中位于 Payments #L12-L16 的 backoff.go 处于高亮状态，其后是 Check retries 和 Telemetry，下方为 Workspaces and tabs 和 Commands" caption="最近的访问记录会显示在命令面板顶部，并附带所属工作空间和标签页内的位置。" >}}

### 历史记录恢复的内容 {#what-history-restores}

- **工作空间、标签页和草稿：**\ 后退或前进会切换工作空间、打开草稿，并将焦点移到您访问过的标签页。如果目标标签页已在另一个拆分 tile 中可见，LeapMux 会将焦点移到该 tile，并在其周围短暂显示高亮边框。
- **标签页内的位置：**\ 历史记录会恢复您在标签页内的位置，包括聊天的滚动位置和跳转位置，文件的路径、选中行、差异和滚动位置，artifact 分组中的文件，用量视图，以及所选的侧边聊天。如果只想返回当前聊天中开始跳转之前的位置，请使用 **Go Back in Chat**（`⌥⌘B` / `Ctrl+Alt+B`）。
- **浏览器标签页：**\ 当[浏览器标签页](/docs/workspace/browser/)获得焦点时，后退或前进会先在该网页自身的历史记录中移动。当网页到达历史记录的起点或终点后，下一次操作会继续在 LeapMux 的历史记录中移动。

### 每个窗口单独保存历史记录 {#local-to-each-window}

每个窗口和每个网页浏览器 profile 都有各自的导航历史记录，不会跨设备同步。LeapMux 在内存中最多保留 100 条访问记录，并在该窗口重新加载页面后保留最近的 50 条访问记录。

## 标签页通知 {#tab-notifications}

右键点击智能体或终端标签页并打开 **Notifications**，即可选择 LeapMux 针对该标签页的提醒方式：

- **Normal：**\ 显示未读圆点、[最新动态列表](/docs/workspace/attention/)中的条目和终端桌面提醒，并播放轮次结束提示音。在应用中打开的标签页（包括子标签页）启动时均采用此模式。
- **Delegated to Parent：**\ 适用于[子标签页](/docs/workspace/open-a-tab/#open-a-child-tab)。在父标签页处于活跃状态期间，屏蔽未读圆点、最新动态列表中的条目、轮次结束提示音和终端桌面提醒。如果子标签页有待回应的审批请求或待回答的问题，且父标签页停止或持续空闲，LeapMux 会将该审批请求或问题显示给您。向该标签页发送消息或在其中输入内容，会将其切换回 **Normal**。将该标签页移到顶层，或者在不移动父标签页的情况下将其移到另一个工作空间，也会将其切换回 **Normal**。
- **Muted：**\ 屏蔽该标签页的所有通知，包括审批请求以及该标签页发出的 `leapmux notify` 消息，直到您再次更改模式。[有关共享记忆、角色或启动默认值的审查卡片或问题](/docs/workspace/attention/#review-changes-to-memory-roles-and-launch-defaults)以及正在等待的[自动化运行](/docs/automations/runs/#notifications-and-attention)仍会显示在列表中，因为只有您能审查或回答它们。

在侧边栏和标签栏中，已静音的标签页会在其标题旁显示带有斜线的铃铛。已委派的标签页在其标题旁会显示返回箭头。

## 重命名标签页 {#rename-a-tab}

双击智能体或终端标签页，输入名称，然后按 `Enter`。其他标签页的名称取自其显示的内容，因此无法重命名。

新的智能体标签页使用自动生成的名称，例如 `Agent Gabe`。智能体保存计划时，标签页会采用计划的标题。LeapMux 从不更改您输入的名称。

## 固定标签页 {#pin-a-tab}

固定标签页可以将其保持在列表最前面，并防止其被关闭。在标签栏或左侧边栏中右键点击标签页，然后选择 **Pin Tab**。也可以在 **Preferences → Keyboard Shortcuts** 中为 **Toggle Pin Tab** 指定快捷键。

- **排序：**\ 在手动顺序下，新固定的标签页会排在同一层级已固定标签页的最后。自动排序仍会在各组标签页内部生效。
- **较窄的 tile：**\ 普通宽度的 tile 会在固定图标旁完整显示标签页标题。仅显示图标的较窄 tile 会同时显示标签页图标和固定图标。
- **关闭保护：**\ 固定的标签页会隐藏 **×**，忽略鼠标中键点击和 `Delete`，并禁用标签页菜单中的 **Close**。如果父标签页、tile、浮动窗口或 worktree 中有固定的标签页，LeapMux 也会拒绝将其关闭。自动执行的[自动化清理](/docs/automations/runs/#cleanup-of-old-runs)会保留其标签页已固定的运行。**Close All Viewers** 会跳过固定的查看器标签页。删除工作空间时，其中固定的标签页也会关闭。
- **移动标签页：**\ 使用 **Move to Tile**、将侧边栏中的该行拖到另一个工作空间，或在关闭 tile 时选择 **Move Tabs**。该标签页在目标 tile 中仍保持固定状态。

如需取消固定标签页，右键点击该标签页并选择 **Unpin Tab**，或按为 **Toggle Pin Tab** 指定的快捷键。之后即可再次关闭该标签页。在手动顺序下，该标签页会移到未固定标签页的最前面。

无法固定或取消固定已归档工作空间中的标签页。请先取消归档该工作空间。

## 关闭标签页 {#close-a-tab}

点击标签页上的 **×**，或使用鼠标中键点击标签页。您也可以按 `⌘W` / `Ctrl+W`，但网页浏览器可能会用此按键关闭它自己的页面。

标签页关闭时，其中的智能体或 shell 会停止。您的文件仍保留在磁盘上。电脑标签页的虚拟桌面会随标签页一起结束。其中的应用程序也会结束，未保存的内容会丢失。

在以下情况下，LeapMux 会先询问您：

| 对话框 | 何时打开 |
| --- | --- |
| **Close Tab** | 智能体仍在工作，或者终端中仍有程序在运行。或者，电脑标签页有虚拟桌面或录制内容。 |
| **Close Last Tab** | 该标签页是某个 worktree 的最后一个标签页，或者是某个分支的最后一个标签页，并且该分支上的工作成果可能会丢失。请参阅[关闭 checkout 的最后一个标签页](/docs/workspace/close-and-delete-worktrees/#close-the-last-tab-of-a-checkout)。 |
| **Close Tabs** | 该标签页有[子标签页](/docs/workspace/open-a-tab/#open-a-child-tab)，或者您要关闭包含标签页的 tile。 |

{{< screenshot src="busy-tab-close-dialog" alt="Close Tab 对话框，文字为“This agent is still working. Closing the tab stops it.”，并有 Cancel 和 Close Anyway 按钮" caption="在停止正在工作的智能体之前，LeapMux 会先询问。" >}}

在前两个对话框中，点击 **Close Anyway** 后还需再点一次确认，以免意外关闭标签页。

无法关闭已归档工作空间中的标签页。请先取消归档该工作空间。

## 重新打开已关闭的标签页 {#reopen-a-closed-tab}

可以使用以下任一方式重新打开上次关闭的标签页：

- 打开标签栏的箭头菜单，然后选择 **Reopen Closed Tab**。
- 右键点击标签页，然后选择 **Reopen Closed Tab**。
- 按 `⇧⌘T` / `Ctrl+Shift+T`。网页浏览器会保留此按键供自己使用，因此请在浏览器中使用菜单。
- 关闭标签页后，会显示一条持续 5 秒的提示消息，点击其中的 **Undo**。只有在未显示对话框而直接关闭标签页时，LeapMux 才会显示此消息。

再次执行此操作，可以重新打开在它之前关闭的标签页。每个浏览器都有自己的列表：每个工作空间最近关闭的 20 个标签页，最多保留 30 天。

| 已关闭的标签页 | 恢复的内容 |
| --- | --- |
| 智能体 | 对话，位于相同的文件夹中 |
| 已结束的[自动化运行](/docs/automations/runs/#what-belongs-to-a-run-and-when-it-ends)的智能体 | 对话。您发送消息后，智能体程序才会启动。 |
| 没有对话的智能体 | 具有相同设置的草稿 |
| 终端 | 相同文件夹中的新 shell，不含旧输出 |
| 浏览器 | 相同的地址 |
| 文件、图片或 artifact | 相同的视图 |
| Artifact 分组 | 该分组的画廊 |
| Memory 或 Overview | 相应的视图，选中项恢复为初始值 |
| Automation | 已保存的自动化的运行记录 |
| Previous Attempt | 原来的对话（如果仍可查看） |
| Search | 新的搜索，查询为空 |
| 带有子标签页的父标签页 | 所有这些标签页，分组不变 |

如果标签页所在的机器处于离线状态，LeapMux 无法重新打开该标签页。如果您在关闭标签页时一并删除了其 worktree，列表中不会包含该标签页。

## 移动标签页 {#move-a-tab}

标签页的顺序由侧边栏决定，从上到下依次排列，包括已折叠分组中的标签页。每个 tile 会按该顺序显示自己的标签页，并将所有已固定的标签页排在最前面。因此，已固定的子标签页在标签栏中可能会排在父标签页之前。手机上的列表也使用相同的顺序。

草稿会留在打开它时所在的标签页旁边。它在侧边栏中没有对应的行。草稿打开标签页后，新标签页会在侧边栏中显示为单独的一行。

| 目的 | 操作 |
| --- | --- |
| 更改顺序 | [为 Tabs 选择 Manual](/docs/workspace/workspaces/#arrange-the-rows)。将侧边栏中的行拖到同一父标签页下或同一位置中另一行的顶部或底部边缘。已固定和未固定的标签页只能在各自范围内调整顺序。 |
| 在列表中一起移动父标签页及其子标签页 | 拖动父标签页。另一个父标签页之后的插入线会显示在该父标签页所有子标签页的下方。 |
| 将标签页设为子标签页 | 将其拖到智能体或终端的中间位置，看到 **Make Child of** 及标题时松开。 |
| 移到其他 tile 或浮动窗口 | 右键点击标签页，选择 **Move to Tile**，然后按位置和当前标签页选择目标。如需添加目标，请先[拆分 tile](/docs/workspace/layout/)。侧边栏中的顺序保持不变。 |
| 移到另一个工作空间 | 将侧边栏中的该行拖到该工作空间上。移动后请检查父标签页关联。 |

在手机上，点按顶部的当前标签页，然后选择 **Arrange in Sidebar**。拖动右侧的拖动手柄。长按标签页可以打开其菜单。使用键盘时，让侧边栏中的某一行获得焦点，然后按 `⌥↑` 或 `⌥↓` / `Alt+↑` 或 `Alt+↓`。按 `Esc` 可以取消拖动。

### 将 checkout 移到单独的工作空间 {#move-a-checkout-to-its-own-workspace}

如果一个工作空间中包含两项工作，可以将其中一个 checkout 移到单独的工作空间。在侧边栏中打开该 checkout 的 **`⋯`** 菜单，然后选择以下命令之一：

- **Move Checkout to New Workspace** 会将该 checkout 的所有标签页移到新的工作空间，并打开该工作空间。新工作空间的标题为分支名称；如果 checkout 位于默认分支，或不在任何分支上，则为仓库文件夹的名称。
- **Archive Checkout Tabs…** 也会移动这些标签页，然后归档新的工作空间。这些标签页中的智能体和终端会停止。

只有当工作空间在其他位置也有标签页时，菜单才会显示这些命令。如果 LeapMux 无法移动某个标签页，会显示一条消息，说明有多少个标签页未移动。此时，新的工作空间会打开，并且 LeapMux 不会将其归档。

在命令行中，`leapmux workspace move-checkout <workspace> <path>` 会移动 checkout 的标签页。添加 `--archive` 可以归档新的工作空间。

## 如果出现问题 {#if-something-goes-wrong}

### 顺序已更改 {#the-order-changed}

在 Hub 确认之前，LeapMux 会先显示移动结果。如果 Hub 拒绝某次移动，LeapMux 会还原顺序，并保留您在此之后进行且仍然适用的移动。如果看到“The order changed”（顺序已更改），请检查各行并重新移动标签页。

如果 Hub 未确认某次移动，请先检查当前顺序再重试。如果是移动 checkout，请检查两个工作空间以及父标签页关联。如果 LeapMux 无法确认全部更改，会让新的工作空间保持打开。

在 LeapMux 检查草稿所在的 tile 期间，您可以继续编辑草稿（请参阅[草稿](/docs/workspace/open-a-tab/#drafts)）。

### 某个位置没有拖动手柄 {#a-location-has-no-grip}

您的设备会通过加密通道向 Worker 查询，以识别每个 checkout 或文件夹。Hub 按 ID 存储顺序，不需要路径。如果 Worker 处于离线状态，您只能移动此设备已知的位置。启动该 Worker 即可识别其他位置。如果固定项仍显示警告，请参阅[已固定的位置显示警告](/docs/workspace/workspaces/#a-pinned-location-shows-a-warning)。

### 标签页消失了 {#a-tab-is-gone}

请按以下顺序检查可能的原因：

1. **标签页在另一个工作空间中。**\ 请在左侧边栏中查看其他工作空间下列出的标签页。
2. **标签页在另一个 tile 或浮动窗口中。**\ 点击侧边栏中该标签页所在的行，即可转到该标签页。
3. **您关闭了标签页。**\ 在关闭该标签页的设备上选择 **Reopen Closed Tab**。如果是智能体或脚本关闭了标签页，则它不在列表中。请在相同的文件夹中启动新的智能体，并[恢复原智能体的会话](/docs/agents/restart-and-fork/)。
4. **工作空间已归档。**\ 请在 **Archived** 分区中查找该工作空间，并取消归档。

### 标签页所在的机器处于离线状态 {#the-machine-of-a-tab-is-offline}

您可以关闭该标签页。此时 LeapMux 不会询问，因为它无法检查智能体或文件。机器重新连接后，智能体或 shell 会停止。

## 相关页面 {#related}

- [Tile 与浮动窗口](/docs/workspace/layout/)：同时查看多个标签页。
- [打开标签页](/docs/workspace/open-a-tab/)：启动器、新标签页的文件夹、子标签页和草稿。
- [工作空间与标签页命令](/docs/reference/commands/workspaces-and-tabs/)：通过脚本移动和关闭标签页。
