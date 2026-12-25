---
title: "管理工作空间"
description: "创建工作空间，在侧边栏中查找标签页，固定工作空间和文件夹，归档或删除旧的工作内容，并在多台设备上使用同一个工作空间。"
type: docs
weight: 1
source_blob: 4a20132d64bcd1e250c2cd20ca33e906d27292d6
---

一个**工作空间**包含一项工作的所有标签页，例如一项新功能或一次缺陷修复。其中的标签页可以使用您任意机器上的任意文件夹。本页介绍如何创建工作空间、如何在其中查找标签页，以及如何归档或删除旧的工作内容。

界面一次显示一个工作空间。其他工作空间中的智能体和终端会继续运行。每个工作空间都属于您的账户，无法与他人共享。只有您的设备和您的 Worker 持有工作空间标题的密钥。这能提供哪些保护，请参阅[信任模型](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)。

## 创建工作空间 {#create-a-workspace}

如需创建工作空间，只需打开其第一个标签页。该标签页打开时，LeapMux 会创建工作空间。

1. 在左侧边栏中，点击 **In Progress** 旁的 **New Workspace**（**+**），或按 `⌥⌘N` / `Ctrl+Alt+N`。启动器会打开，其标题为 **Start Working**。启动器是用于打开标签页的表单。
2. 选择机器和文件夹，然后[打开第一个标签页](/docs/workspace/open-a-tab/)。

{{< screenshot src="workspace-launcher" alt="标题为 Start Working 的启动器，其中有机器、文件夹和 Scratch 按钮、发给智能体的消息，以及一条提示，说明第一个标签页会在新的工作空间中打开" caption="第一个标签页会在新的工作空间中打开。" >}}

新的工作空间随即打开，侧边栏会显示其标题。LeapMux 会按以下顺序查找，并使用找到的第一项作为标题：

1. 您发给智能体的消息的开头
2. 终端的第一条命令
3. 新 worktree 的分支
4. 文件夹的名称

如需更改标题，请双击标题。如果您在打开标签页之前转到其他工作空间，LeapMux 不会创建工作空间，但会保留您在启动器中输入的文本。

**Workspaces** 旁的 **`⋯`** 菜单提供了更多创建方式：

- **在仓库中：**\ 在 **New Workspace In** 下选择仓库。启动器随即打开并选定该文件夹，同时采用您上次在那里使用的 [Git 模式](/docs/workspace/worktrees-and-branches/#the-five-git-modes)。该菜单会列出已打开标签页正在使用的仓库，最多八个。
- **没有项目时：**\ 选择 **New Scratch Agent** 或 **New Scratch Terminal**。启动器随即使用 [Scratch 文件夹](/docs/agents/start-an-agent/#work-without-a-project)。**In Progress** 旁的盒子图标按钮与 **New Scratch Agent** 的作用相同。当侧边栏较宽时（例如在手机上），此按钮显示 **+ Scratch**。

{{< screenshot src="workspace-section-menu" alt="Workspaces 分区的菜单，其中有 New Workspace、New Scratch Agent、New Scratch Terminal、New Workspace In 下的四个仓库、Filter Workspaces、Sort By、Collapse All、Expand All 和 Locate Active Tab" caption="Workspaces 旁的菜单。" >}}

## 在侧边栏中定位 {#find-your-way-in-the-sidebar}

侧边栏在 **Pinned** 下显示已固定的工作空间，在 **In Progress** 下显示其他工作空间。在每个工作空间下方，侧边栏按位置对标签页分组：

- **checkout** 是仓库的一个工作副本。其所在的行显示仓库和分支，例如 `payments-api · main`。
- 不使用 Git 的**文件夹**显示其路径。
- **Scratch 文件夹**显示 `Scratch` 及其所在机器的名称。
- **Viewers** 包含不属于任何文件夹的标签页，例如图片。

许多工作空间只有一个位置。此时，工作空间所在的行还会显示该位置，例如 `Fix the login · fix-login`，标签页则直接列在这一行下方。如果位置与标题的文字相同，则只显示一次。

{{< screenshot src="sidebar-workspaces" alt="左侧边栏，其中有三个工作空间（一个已展开，包含三个 checkout 及其标签页）、Archived 分区、两个 Worker 和 Usage 分区" caption="每个工作空间都会在仓库和分支下方列出使用它们的标签页。" >}}

对勾标记表示您正在查看的标签页。工作空间行末尾的数字是其中已打开标签页的数量。

| 目的 | 操作 |
| --- | --- |
| 转到某个工作空间 | 点击其标题 |
| 转到任意工作空间中的标签页 | 点击该标签页 |
| 按名称查找工作空间或标签页 | 按 `⇧⌘P` / `Ctrl+Shift+P` 打开[命令面板](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) |
| 在侧边栏中显示当前标签页 | 点击 **Workspaces** 旁的十字准星图标 |
| 在侧边栏中显示标签栏上的其他标签页 | 右键点击该标签页，然后选择 **Locate in Sidebar** |
| 重命名工作空间 | 双击其标题 |
| 让工作空间始终显示在顶部 | 在其菜单中选择 **Pin Workspace** |
| 打开某一行的菜单 | 点击 **`⋯`**，或右键点击该行 |
| 隐藏暂时不需要的工作空间 | 在 **Workspaces** 的菜单中选择 **Filter Workspaces**，然后输入标题的一部分 |
| 更改顺序 | 在 **Workspaces** 的菜单中选择 **Sort By** |

**Workspaces** 标题下方的列表汇集了所有工作空间中[需要您处理的标签页](/docs/workspace/attention/)。

如需按自己的顺序排列工作空间，请保持 **Sort By → Manual** 并拖动行。启用筛选器或其他排序方式时，无法将行拖到其他位置。已固定的工作空间始终位于其他工作空间上方。

## 固定仓库或文件夹 {#pin-a-repository-or-a-folder}

只有在有标签页使用某个 checkout 时，侧边栏才会显示它。固定 checkout 后，即使关闭其最后一个标签页，对应的行也会保留。

1. 在侧边栏中打开 checkout 或文件夹的 **`⋯`** 菜单。
2. 选择 **Pin Checkout** 或 **Pin Folder**。该行随即显示图钉。

{{< screenshot src="checkout-pins" alt="已固定 checkout 的侧边栏菜单，其中有 New Tab Here、Inspect Changes、Unpin，以及分支和 worktree 命令" caption="已固定 checkout 的菜单。" >}}

已固定 checkout 的菜单包含以下命令：

- **New Tab Here** 会打开用于此位置的启动器。每一行都有此命令。
- **Inspect Changes** 会在 **Files** 分区中显示该 checkout 中已更改的文件。使用此命令无需打开任何标签页。
- **Unpin** 会取消固定。它不会更改任何文件，也不会关闭任何标签页。

切换分支后，已固定的 checkout 仍保持固定。固定不会授予智能体访问该文件夹的权限。

## 将 checkout 移到单独的工作空间 {#move-a-checkout-to-its-own-workspace}

如果一个工作空间中包含两项工作，可以将其中一个 checkout 移到单独的工作空间。在侧边栏中打开该 checkout 的 **`⋯`** 菜单，然后选择以下命令之一：

- **Move Checkout to New Workspace** 会将该 checkout 的所有标签页移到新的工作空间，并打开该工作空间。新工作空间的标题为分支名称；如果 checkout 位于默认分支，或不在任何分支上，则为仓库文件夹的名称。
- **Archive Checkout Tabs…** 也会移动这些标签页，然后归档新的工作空间。这些标签页中的智能体和终端会停止。

只有当工作空间在其他位置也有标签页时，菜单才会显示这些命令。如果 LeapMux 无法移动某个标签页，会显示一条消息，说明有多少个标签页未移动。此时，新的工作空间会打开，并且 LeapMux 不会将其归档。

在命令行中，`leapmux workspace move-checkout <workspace> <path>` 会移动 checkout 的标签页。添加 `--archive` 可以归档新的工作空间。

## 归档或删除工作空间 {#archive-or-delete-a-workspace}

如果希望保留工作空间的对话记录，请归档该工作空间。如果不再需要对话记录，请删除该工作空间。

| | **Archive** | **Delete** |
| --- | --- | --- |
| 正在运行的智能体和终端 | 停止 | 停止 |
| 标签页、对话记录和布局 | 保留，只读 | 被删除 |
| 文件、分支和 worktree | 保留在磁盘上 | 保留在磁盘上，您选择删除的 Scratch 文件夹除外 |
| 恢复方式 | **Unarchive** | 无 |

{{< callout type="warning" >}}
工作空间的删除操作无法撤销。
{{< /callout >}}

1. 打开该工作空间的 **`⋯`** 菜单。
2. 选择 **Archive** 或 **Delete**。
3. 在对话框中确认。

如果要删除的工作空间使用了 [Scratch 文件夹](/docs/agents/start-an-agent/#work-without-a-project)，对话框中会有一个复选框，用于同时删除该文件夹。如果选中，删除工作空间时会一并删除该文件夹中的所有文件，且无法撤销。如果文件夹所在的机器处于离线状态，则不会显示该复选框。

您也可以将工作空间拖到 **Archived** 分区上。随后会打开相同的对话框。

如果某台机器此时处于离线状态，其智能体和终端会在机器重新连接后停止。

已归档的工作空间会移到 **Archived** 分区。您可以阅读其对话记录，但无法发送消息、打开标签页或更改分支。

如需继续工作，请在该工作空间的菜单中选择 **Unarchive**。LeapMux 会重新启动其中的智能体，并恢复它们的队列。因归档而停止的轮次不会继续，因此请告诉智能体继续工作。如需在终端中启动新的 shell，请在其中按 `Enter`。

**Archived** 旁的 **`⋯`** 菜单还有两个命令。**Unarchive All** 会恢复所有已归档的工作空间。**Empty Archive…** 会删除所有已归档的工作空间。

删除工作空间后，其 worktree 仍会留在磁盘上。如需移除这些 worktree，请参阅[清理旧的 worktree](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees)。如需了解其他会停止智能体的事件，请参阅[哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)。

## 在多台设备上使用工作空间 {#use-a-workspace-on-several-devices}

只要使用您的账户登录同一个 Hub，每个浏览器和每个 LeapMux Desktop 都会显示相同的工作空间。在一台设备上所做的更改会立即显示在其他设备上。如果两台设备同时更改同一内容，则保留较晚的更改。

| 所有设备上相同 | 每台设备各自独立 |
| --- | --- |
| 工作空间及其标题、顺序和固定状态 | 您正在查看的工作空间、tile 和标签页 |
| 标签页及其标题 | 已输入但未发送的文本 |
| Tile 及其大小，以及浮动窗口 | [草稿](/docs/workspace/open-a-tab/#drafts)，以及已关闭标签页的列表 |
| 智能体、终端及其输出 | 侧边栏的排序方式、筛选器和已折叠的分组 |

如需在手机或其他电脑上打开这台电脑的工作空间，请参阅[使用手机或其他电脑](/docs/machines/phone-and-other-devices/)。

只有您最后使用的窗口会[播放轮次结束提示音](/docs/workspace/attention/#hear-when-a-turn-ends)。

## 如果出现问题 {#if-something-goes-wrong}

### LeapMux 未确认新的工作空间 {#leapmux-did-not-confirm-the-new-workspace}

LeapMux 创建工作空间时，与 Hub 的连接可能会中断。此时，启动器会显示错误，并保留您输入的文本。请再次启动该标签页。如果工作空间已经存在，LeapMux 会直接使用它，因此不会创建第二个工作空间。

如果工作空间打开后没有布局，请点击 **Retry Load**。

### 某一行显示“Locked workspace” {#a-row-shows-locked-workspace}

此设备没有用于解密标题的密钥。您仍然可以打开该工作空间，并使用其中的标签页。如需了解如何获取密钥，请参阅[设备无法读取标题](/docs/preferences/account/#a-device-cannot-read-the-titles)。

### 已固定的位置显示警告 {#a-pinned-location-shows-a-warning}

将鼠标指针停留在该行上，可以查看保存的路径和原因。然后使用该行的菜单。

| 标签 | 含义 | 处理方法 |
| --- | --- | --- |
| **Missing** | 文件夹不在保存的路径中。 | 将文件夹放回原处，然后选择 **Retry**。 |
| **Inaccessible** | LeapMux 无法读取该文件夹。 | 修正权限，然后选择 **Retry**。 |
| **Replaced** | 该路径中是另一个文件夹或仓库。 | 在那里打开标签页，固定新的行，并取消固定旧的行。 |

即使机器处于离线状态，也可以取消固定对应的行。如果工作空间显示 **Retry Pin Change** 按钮，则说明 Hub 未确认您上次的固定或取消固定操作。点击该按钮可以重新发送。

### 另一台设备未显示更改 {#a-second-device-does-not-show-a-change}

1. 确认两台设备使用相同的 Hub 和相同的账户。
2. 确认两台设备显示相同的工作空间。
3. 在显示旧状态的设备上，重新加载页面或重启 LeapMux Desktop。

## 相关页面 {#related}

- [标签页](/docs/workspace/tabs/)：关闭、重新打开和移动工作空间中的标签页。
- [Worktree 与分支](/docs/workspace/worktrees-and-branches/)：为每个智能体提供单独的仓库副本。
- [工作空间与标签页命令](/docs/reference/commands/workspaces-and-tabs/)：通过脚本创建、归档和导出工作空间。
