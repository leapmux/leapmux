---
title: "标签页"
description: "切换、重命名、关闭、重新打开和移动工作空间中的标签页，并找回消失的标签页。"
type: docs
weight: 3
source_blob: a43cf15ec3121e1e00bd300f609b190bb2d5f4c1
---

一个标签页包含一个智能体、一个终端、一个网页或一个文件。本页介绍如何在工作空间的标签页之间切换，以及如何关闭、重新打开和移动标签页。如需启动新的标签页，请参阅[打开标签页](/docs/workspace/open-a-tab/)。

标签页位于 tile 中。tile 是窗口中的一个矩形区域，有自己的标签栏，一次显示一个标签页。如需同时查看多个标签页，请[拆分 tile](/docs/workspace/layout/)。

## 标签页的类型 {#types-of-tabs}

| 类型 | 显示的内容 |
| --- | --- |
| 智能体 | [与编程智能体的对话](/docs/agents/chat/) |
| 终端 | [shell](/docs/workspace/terminals/) |
| 浏览器 | [您和智能体使用的实时网页](/docs/workspace/browser/) |
| 文件 | [文件或其 Git 差异，只读](/docs/workspace/files-and-diffs/) |
| 图片 | 智能体回答中的图片 |
| Artifact | [报告、示意图或文件的一个版本](/docs/workspace/artifacts/) |
| Artifacts Library | [您的所有 artifact](/docs/workspace/artifacts/) |
| 用量 | [token、费用和限额](/docs/agents/usage/)。一个工作空间最多有一个。 |

## 在标签页之间切换 {#switch-between-tabs}

- **在同一个 tile 中：**\ 点击标签页。按 `⌘[` 和 `⌘]` / `Ctrl+[` 和 `Ctrl+]` 可以转到上一个和下一个标签页。
- **在另一个 tile 或工作空间中：**\ 在左侧边栏中点击标签页。
- **在手机上：**\ 点按顶部当前标签页的名称，可以查看此 tile 的标签页。如需转到其他 tile 的标签页，请打开左侧边栏。

如果标签页太多，标签栏中显示不下，请使用鼠标滚轮滚动标签栏。

标签页上的圆点表示有您尚未查看的内容。打开标签页后，圆点会消失。脚本或智能体也可以在标签页上显示简短的状态及其进度（请参阅[标签页内的命令](/docs/cli/inside-a-tab/)）。

## 重命名标签页 {#rename-a-tab}

双击智能体或终端标签页，输入名称，然后按 `Enter`。其他标签页的名称取自其显示的内容，因此无法重命名。

新的智能体标签页使用自动生成的名称，例如 `Agent Gabe`。智能体保存计划时，标签页会采用计划的标题。LeapMux 从不更改您输入的名称。

## 关闭标签页 {#close-a-tab}

点击标签页上的 **×**，或使用鼠标中键点击标签页。您也可以按 `⌘W` / `Ctrl+W`，但网页浏览器可能会用此按键关闭它自己的页面。

标签页关闭时，其中的智能体或 shell 会停止。您的文件仍保留在磁盘上。

在以下情况下，LeapMux 会先询问您：

| 对话框 | 何时打开 |
| --- | --- |
| **Close Tab** | 智能体仍在工作，或者终端中仍有程序在运行。 |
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
| 没有对话的智能体 | 具有相同设置的草稿 |
| 终端 | 相同文件夹中的新 shell，不含旧输出 |
| 浏览器 | 相同的地址 |
| 文件、图片或 artifact | 相同的视图 |
| 带有子标签页的父标签页 | 所有这些标签页，分组不变 |

如果标签页所在的机器处于离线状态，LeapMux 无法重新打开该标签页。如果您在关闭标签页时一并删除了其 worktree，列表中不会包含该标签页。

## 移动标签页 {#move-a-tab}

将标签页拖到以下位置之一：

- **同一 tile 的另一个标签页**，以更改顺序
- **另一个 tile 的标签栏**，以便移到该 tile
- **左侧边栏中的工作空间**，以便移到该工作空间

无法将标签页拖放到 tile 的中间或边缘。如需将标签页放在另一个标签页旁边，请先拆分 tile。

### 将 checkout 移到单独的工作空间 {#move-a-checkout-to-its-own-workspace}

如果一个工作空间中包含两项工作，可以将其中一个 checkout 移到单独的工作空间。在侧边栏中打开该 checkout 的 **`⋯`** 菜单，然后选择以下命令之一：

- **Move Checkout to New Workspace** 会将该 checkout 的所有标签页移到新的工作空间，并打开该工作空间。新工作空间的标题为分支名称；如果 checkout 位于默认分支，或不在任何分支上，则为仓库文件夹的名称。
- **Archive Checkout Tabs…** 也会移动这些标签页，然后归档新的工作空间。这些标签页中的智能体和终端会停止。

只有当工作空间在其他位置也有标签页时，菜单才会显示这些命令。如果 LeapMux 无法移动某个标签页，会显示一条消息，说明有多少个标签页未移动。此时，新的工作空间会打开，并且 LeapMux 不会将其归档。

在命令行中，`leapmux workspace move-checkout <workspace> <path>` 会移动 checkout 的标签页。添加 `--archive` 可以归档新的工作空间。

## 如果出现问题 {#if-something-goes-wrong}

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
