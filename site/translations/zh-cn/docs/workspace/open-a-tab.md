---
title: "打开标签页"
description: "在新标签页中打开智能体、终端或网页：使用 launcher、选择文件夹、将标签页归入其父标签页，以及找回草稿。"
type: docs
weight: 2
source_blob: 940720a4d07d07cd7f8d2344e27a0c4c5205d058
---

新的智能体、终端或网页都在单独的标签页中启动。本页介绍如何打开标签页、标签页会在哪个文件夹中启动，以及如何将辅助标签页归入其父标签页。

如需关闭、重新打开或移动已打开的标签页，请参阅[标签页](/docs/workspace/tabs/)。

## 使用 launcher {#use-the-launcher}

1. 在 tile 的标签栏中，点击 **New Agent**、**New Terminal** 或 **New Browser**。**launcher** 会在该 tile 中打开。launcher 是用于启动标签页的表单。
2. 填写表单。
3. 点击表单中的按钮，例如 **Open Terminal**。新标签页会取代该表单。

在较窄的 tile 中和手机上，这三个按钮由一个 **+** 按钮代替。点击该按钮，然后在 launcher 中选择 **Agent**、**Terminal** 或 **Browser**。

{{< screenshot src="tab-bar-more-menu" alt="较窄的 tile，带有一个 + 按钮和一个已打开的菜单，其中列出智能体、三种 shell 的终端、Browser、Reopen Closed Tab，以及两个 Advanced 选项" caption="带有 + 按钮的窄 tile，箭头菜单已打开。" >}}

点击按钮旁的箭头可以打开菜单。在其中选择智能体或 shell，即可在当前标签页的文件夹中立即启动。

启动智能体的快捷键是 `⌘N` / `Ctrl+N`，启动终端的快捷键是 `⌘T` / `Ctrl+T`。在网页浏览器中请使用按钮，因为大多数浏览器会[保留这些按键供自己使用](/docs/preferences/keyboard-shortcuts/#keys-that-a-web-browser-keeps-for-itself)。

如需打开与现有标签页相同的标签页，请右键点击该标签页，然后选择 **New Tab with Same Settings**：

- 对于智能体，LeapMux 会使用相同的智能体、文件夹、模型、推理强度和权限开始新的对话。如需同时保留对话，请使用 [**Fork Agent…**](/docs/agents/restart-and-fork/)。
- 对于终端，LeapMux 会在相同的文件夹中启动相同的 shell，但不会再次运行第一条命令。

### 新标签页的文件夹 {#the-folder-of-a-new-tab}

打开标签页的位置决定了它所用的机器和文件夹：

| 打开标签页的位置 | 启动位置 |
| --- | --- |
| 标签栏，或 `⌘N` / `Ctrl+N` 等快捷键 | 该 tile 中当前标签页的文件夹 |
| 标签页的菜单 | 该标签页的文件夹 |
| 左侧边栏中 checkout 的菜单 | 该 checkout 的顶层文件夹 |
| 文件夹的菜单 | 该文件夹 |
| 空的 tile，或没有文件夹的标签页，例如 **Usage** | 您上次在该机器的 launcher 中选择的文件夹 |

从文件夹菜单打开的终端会在该文件夹中启动 shell，但标签页本身仍沿用打开它时所在标签页的文件夹。因此，在此终端中使用 **New Agent** 时，智能体会在标签页的文件夹中启动，而不是在 shell 的文件夹中启动。

launcher 会显示文件夹，因此可以在启动之前选择其他文件夹。如果当前标签页位于某个 worktree 中，新标签页会以 **Use Current State** 模式在同一个 worktree 中启动。

如果当前标签页的文件夹已不存在，launcher 会显示您上次在该机器上选择的文件夹。如果机器处于离线状态，launcher 会选择一台在线的机器，并显示您上次在那台机器上选择的文件夹。如果尚未选择过文件夹，则显示您的主目录。

LeapMux 只会记住您在 launcher 中选择的文件夹。在其他标签页的文件夹中启动的标签页不会改变这一记录。

## 打开子标签页 {#open-a-child-tab}

子标签页是侧边栏中显示在父标签页下方的标签页。可以将其用于较长任务中的辅助工作，例如审查代码或运行测试。子标签页可以使用与父标签页不同的机器、仓库或分支。

1. 右键点击智能体或终端的标签页。在触摸屏上，请长按该标签页。
2. 选择 **New Child Tab…**。
3. 在 launcher 中选择 **Agent**、**Terminal** 或 **File**，然后打开标签页。

如需更改已打开标签页的分组，请使用同一菜单：

- **Make Child Tab…** 将标签页归入某个父标签页。您也可以在侧边栏中将标签页拖到智能体或终端上。
- **Change Tab Parent…** 选择另一个父标签页。
- **Move to Top Level** 将标签页从父标签页中移出。

只有智能体或终端可以作为父标签页。子标签页中的智能体在轮次结束时不会播放提示音，但其请求和错误仍会显示在[最新动态列表](/docs/workspace/workspaces/#see-which-tabs-need-you)中。将子标签页移到另一个 workspace 而不移动其父标签页时，它会成为顶层标签页。

关闭父标签页时，LeapMux 也会关闭其所有子标签页。**Close Tabs** 对话框会先列出这些标签页以及将会停止的工作。如需让某个子标签页保持打开，请在关闭父标签页之前将其移到顶层。

## 草稿 {#drafts}

草稿是尚未启动的标签页。如果您在 launcher 中输入内容后转到其他标签页，LeapMux 会将草稿保留在标签栏中。带有更改的草稿以圆点标记。

- 草稿在此浏览器中最多保留 30 天，重新加载后仍然存在。其他设备不会显示这些草稿。
- 附加到草稿的文件在重新加载后不会保留。
- 如果您为智能体输入了内容，随后却打开了终端，LeapMux 会将未使用的文本保留为已关闭的草稿。点击提示消息中的 **Restore**，或使用 [**Reopen Closed Tab**](/docs/workspace/tabs/#reopen-a-closed-tab)。
- 按 `Esc` 会关闭草稿。使用 **Undo** 和 **Reopen Closed Tab** 可以恢复带有更改的草稿。

如果关闭的 tile 中有您编辑过的草稿，LeapMux 会询问如何处理这些草稿。选择 **Move Drafts to Surviving Tile** 可以保留它们。

## 如果 LeapMux 未确认标签页已打开 {#if-leapmux-did-not-confirm-that-a-tab-opened}

打开标签页时，连接可能会中断。此时，即使您看不到标签页，智能体或 shell 也可能已经在运行，因此请勿再次启动。打开 launcher，找到 **Pending launches**，然后点击 **Retry Same Launch**。LeapMux 会查询第一次启动的结果，而不会再次发送您的消息或命令。

## 相关页面 {#related}

- [启动智能体](/docs/agents/start-an-agent/)：launcher 中适用于智能体的字段。
- [标签页](/docs/workspace/tabs/)：在标签页之间切换，以及关闭、重新打开或移动标签页。
- [Workspace 与标签页命令](/docs/reference/commands/workspaces-and-tabs/)：通过脚本打开标签页。
