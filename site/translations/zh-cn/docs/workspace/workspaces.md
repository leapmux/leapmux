---
title: "管理 workspace"
description: "创建 workspace，查找需要您处理的标签页，固定仓库，归档或删除旧的工作内容，并在多台设备上使用同一个 workspace。"
type: docs
weight: 1
source_blob: 8d789a90ea428a14855089d5b122dea2c3912cd6
---

一个 **workspace** 包含一项工作的所有标签页，例如一项新功能或一次缺陷修复。本页介绍如何创建 workspace、如何在其中查找标签页，以及如何归档或删除旧的工作内容。

界面一次显示一个 workspace。其他 workspace 中的智能体和终端会继续运行。每个 workspace 都属于您的账户，无法与他人共享。

## 创建 workspace {#create-a-workspace}

1. 在左侧边栏中，打开 **Workspaces** 旁的 **`⋯`** 菜单。
2. 选择 **New Workspace…**，或按 `⌥⌘N` / `Ctrl+Alt+N`。
3. 保留建议的标题，或输入自己的标题。[Hub](/docs/getting-started/how-it-works/) 可以读取标题，因此请勿在其中填写机密信息或不宜公开的路径。
4. 点击 **Create**。

新的 workspace 随即打开，并显示 launcher。您可以在这个表单中[打开第一个标签页](/docs/workspace/open-a-tab/)。

{{< screenshot src="workspace-section-menu" alt="Workspaces 分区的菜单，其中有 New Workspace、New Workspace In 下的四个仓库、Filter Workspaces、Sort By、Collapse All、Expand All 和 Locate Active Tab" caption="Workspaces 旁的菜单。" >}}

还有两种更快捷的方式：

- **从 launcher 创建：**\ 没有打开的 workspace 时，LeapMux 会在 **Start a Workspace** 标题下显示 launcher。在其中打开标签页。LeapMux 会创建 workspace，并使用三个随机单词作为标题。
- **在仓库中创建：**\ 在同一菜单的 **New Workspace In** 下选择仓库，然后点击 **Create**。launcher 随即打开并选定该文件夹，同时采用您上次在那里使用的 [Git 模式](/docs/workspace/worktrees-and-branches/#the-five-git-modes)。该菜单会列出已打开标签页正在使用的仓库，最多八个。

## 在侧边栏中定位 {#find-your-way-in-the-sidebar}

在每个 workspace 下方，侧边栏按位置对标签页分组：

- **checkout** 是仓库的一个工作副本。其所在的行显示仓库和分支，例如 `payments-api · main`。
- 不使用 Git 的**文件夹**显示其路径。
- **Viewers** 包含不属于任何文件夹的标签页，例如图片。

{{< screenshot src="sidebar-workspaces" alt="左侧边栏，其中有三个 workspace（一个已展开，包含三个 checkout 及其标签页）、Archived 分区、两个 Worker 和 Usage 分区" caption="每个 workspace 都会在仓库和分支下方列出使用它们的标签页。" >}}

对勾标记表示您正在查看的标签页。workspace 行末尾的数字是其中已打开标签页的数量。

| 目的 | 操作 |
| --- | --- |
| 转到某个 workspace | 点击其标题 |
| 转到任意 workspace 中的标签页 | 点击该标签页 |
| 在侧边栏中显示当前标签页 | 点击 **Workspaces** 旁的十字准星图标 |
| 在侧边栏中显示标签栏上的其他标签页 | 右键点击该标签页，然后选择 **Locate in Sidebar** |
| 重命名 workspace | 双击其标题 |
| 打开某一行的菜单 | 点击 **`⋯`**，或右键点击该行 |
| 隐藏暂时不需要的 workspace | 在 **Workspaces** 的菜单中选择 **Filter Workspaces**，然后输入标题的一部分 |
| 更改顺序 | 在 **Workspaces** 的菜单中选择 **Sort By** |

如需按自己的顺序排列 workspace，请保持 **Sort By → Manual** 并拖动行。启用筛选器或其他排序方式时，无法将行拖到其他位置。

## 查看哪些标签页需要您处理 {#see-which-tabs-need-you}

LeapMux 在 **Workspaces** 标题下方显示最新动态列表。该列表涵盖所有未归档的 workspace，最紧急的条目排在最前面：

1. 正在等待权限、回答或计划批准的智能体。
2. 错误，以及已结束的终端。
3. 已完成的轮次，以及终端中的新活动。轮次是指智能体从收到您的消息到给出最后一条回复所做的工作。

点击某个条目可以转到其标签页，按 `⇧⌘A` / `Ctrl+Shift+A` 可以转到下一个。列表显示两个条目。点击 **Show N More** 可以查看其余条目。

请求会一直保留在列表中，直到您作出回应或智能体将其取消。如需移除其他条目，请点击 **×**。当列表中的条目超过两个时，点击 **Clear Done** 可以移除第三组的所有条目。

如果标签页正显示在您的屏幕上，列表不会显示其错误或动态。列表也不会显示[子标签页](/docs/workspace/open-a-tab/#open-a-child-tab)已完成的轮次。

点击 **Workspaces** 旁的铃铛可以隐藏或显示列表。列表为空时，铃铛会消失。带有斜线的铃铛表示轮次结束提示音已关闭。

## 固定仓库或文件夹 {#pin-a-repository-or-a-folder}

只有在有标签页使用某个 checkout 时，侧边栏才会显示它。固定 checkout 后，即使关闭其最后一个标签页，对应的行也会保留。

1. 在侧边栏中打开 checkout 或文件夹的 **`⋯`** 菜单。
2. 选择 **Pin Checkout** 或 **Pin Folder**。该行随即显示图钉。

{{< screenshot src="checkout-pins" alt="已固定 checkout 的侧边栏菜单，其中有 New Tab Here、Inspect Changes、Unpin，以及分支和 worktree 命令" caption="已固定 checkout 的菜单。" >}}

已固定 checkout 的菜单包含以下命令：

- **New Tab Here** 会打开用于此位置的 launcher。每一行都有此命令。
- **Inspect Changes** 会在 **Files** 分区中显示该 checkout 中已更改的文件。使用此命令无需打开任何标签页。
- **Unpin** 会取消固定。它不会更改任何文件，也不会关闭任何标签页。

切换分支后，已固定的 checkout 仍保持固定。固定不会授予智能体访问该文件夹的权限。

您也可以在为仓库创建 workspace 时固定该仓库。请在对话框中选择 **Pin this checkout**。

{{< screenshot src="new-workspace-dialog" alt="New Workspace 对话框，其中有标题 Rate limit middleware、仓库的路径和 Pin this checkout 复选框" caption="只有在菜单中选择了仓库时，对话框才会显示路径和固定选项。" >}}

## 归档或删除 workspace {#archive-or-delete-a-workspace}

如果希望保留 workspace 的对话记录，请归档该 workspace。如果不再需要对话记录，请删除该 workspace。

| | **Archive** | **Delete** |
| --- | --- | --- |
| 正在运行的智能体和终端 | 停止 | 停止 |
| 标签页、对话记录和布局 | 保留，只读 | 被删除 |
| 文件、分支和 worktree | 保留在磁盘上 | 保留在磁盘上 |
| 恢复方式 | **Unarchive** | 无 |

{{< callout type="warning" >}}
workspace 的删除操作无法撤销。
{{< /callout >}}

1. 打开该 workspace 的 **`⋯`** 菜单。
2. 选择 **Archive** 或 **Delete**。
3. 在对话框中确认。

您也可以将 workspace 拖到 **Archived** 分区上。随后会打开相同的对话框。

如果某台机器此时处于离线状态，其智能体和终端会在机器重新连接后停止。

已归档的 workspace 会移到 **Archived** 分区。您可以阅读其对话记录，但无法发送消息、打开标签页或更改分支。

如需继续工作，请在该 workspace 的菜单中选择 **Unarchive**。LeapMux 会重新启动其中的智能体，并恢复它们的队列。因归档而停止的轮次不会继续，因此请告诉智能体继续工作。如需在终端中启动新的 shell，请在其中按 `Enter`。

**Archived** 旁的 **`⋯`** 菜单还有两个命令。**Unarchive All** 会恢复所有已归档的 workspace。**Empty Archive…** 会删除所有已归档的 workspace。

删除 workspace 后，其 worktree 仍会留在磁盘上。如需移除这些 worktree，请参阅[清理旧的 worktree](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees)。如需了解其他会停止智能体的事件，请参阅[哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)。

## 在多台设备上使用 workspace {#use-a-workspace-on-several-devices}

只要使用您的账户登录同一个 Hub，每个浏览器和每个 LeapMux Desktop 都会显示相同的 workspace。在一台设备上所做的更改会立即显示在其他设备上。如果两台设备同时更改同一内容，则保留较晚的更改。

| 所有设备上相同 | 每台设备各自独立 |
| --- | --- |
| Workspace 及其标题、顺序和固定状态 | 您正在查看的 workspace、tile 和标签页 |
| 标签页及其标题 | 已输入但未发送的文本 |
| Tile 及其大小，以及浮动窗口 | [草稿](/docs/workspace/open-a-tab/#drafts)，以及已关闭标签页的列表 |
| 智能体、终端及其输出 | 侧边栏的排序方式、筛选器和已折叠的分组 |

如需在手机或其他电脑上打开这台电脑的 workspace，请参阅[使用手机或其他电脑](/docs/machines/phone-and-other-devices/)。

LeapMux 只在您最后使用的窗口中播放轮次结束提示音。网页浏览器中的每个标签页和每个桌面应用窗口都算作一个窗口，无论其中显示哪个 workspace。如需让某台设备保持静音，请在该设备上执行以下步骤：

1. 打开 **Preferences → Notifications**。
2. 点击 **Turn-end sound** 旁的 **Account default**，然后选择 **Override on This Device**。如果不执行此步骤，您接下来的选择会应用于所有设备。
3. 选择 **None**。

## 如果出现问题 {#if-something-goes-wrong}

### LeapMux 未确认新的 workspace {#leapmux-did-not-confirm-the-new-workspace}

LeapMux 创建 workspace 时，与 Hub 的连接可能会中断。即使对话框显示错误，workspace 也可能已经存在。点击 **Retry Same Creation**。LeapMux 会再次发送相同的请求，因此不会创建第二个 workspace。

如果 workspace 打开后没有布局，请点击 **Retry Load**。

### 已固定的位置显示警告 {#a-pinned-location-shows-a-warning}

将鼠标指针停留在该行上，可以查看保存的路径和原因。然后使用该行的菜单。

| 标签 | 含义 | 处理方法 |
| --- | --- | --- |
| **Missing** | 文件夹不在保存的路径中。 | 将文件夹放回原处，然后选择 **Retry**。 |
| **Inaccessible** | LeapMux 无法读取该文件夹。 | 修正权限，然后选择 **Retry**。 |
| **Replaced** | 该路径中是另一个文件夹或仓库。 | 在那里打开标签页，固定新的行，并取消固定旧的行。 |

即使机器处于离线状态，也可以取消固定对应的行。如果 workspace 显示 **Retry Pin Change** 按钮，则说明 Hub 未确认您上次的固定或取消固定操作。点击该按钮可以重新发送。

### 另一台设备未显示更改 {#a-second-device-does-not-show-a-change}

1. 确认两台设备使用相同的 Hub 和相同的账户。
2. 确认两台设备显示相同的 workspace。
3. 在显示旧状态的设备上，重新加载页面或重启 LeapMux Desktop。

## 相关页面 {#related}

- [标签页](/docs/workspace/tabs/)：关闭、重新打开和移动 workspace 中的标签页。
- [Worktree 与分支](/docs/workspace/worktrees-and-branches/)：为每个智能体提供单独的仓库副本。
- [Workspace 与标签页命令](/docs/reference/commands/workspaces-and-tabs/)：通过脚本创建、归档和导出 workspace。
