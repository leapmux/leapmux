---
title: "关闭与删除 worktree"
description: "决定在关闭 Git worktree 的最后一个标签页时如何处理其中的工作成果，删除 worktree 而不丢失提交，并清理旧的 worktree。"
type: docs
weight: 7
source_blob: 81431f5cca5adf4ce63f7e7f82e0adbf4ec0aa90
---

本页说明关闭或删除 [worktree](/docs/workspace/worktrees-and-branches/) 时可能丢失的内容，以及如何查找并删除不再需要的 worktree。

## 关闭 checkout 的最后一个标签页 {#close-the-last-tab-of-a-checkout}

关闭 worktree 的最后一个标签页时，LeapMux 会询问如何处理其中的工作成果，并打开 **Close Last Tab** 对话框。

{{< screenshot src="close-last-tab-dialog" alt="包含未提交更改的 worktree 的 Close Last Tab 对话框，其中有用于强制删除的复选框、Pin checkout in this workspace 复选框，以及 Cancel、Commit and Push、Force Delete Worktree 和 Close Anyway 按钮" caption="在关闭标签页之前，对话框会显示可能丢失的内容。" >}}

对于主 checkout，只有在关闭某个分支的最后一个标签页，并且满足以下任一条件时，才会打开该对话框：

- checkout 中有未提交的更改。
- 分支上有未推送的提交。
- 上游分支已不存在。
- LeapMux 未能检查全部文件，例如在稀疏检出（sparse checkout）中。

| 按钮 | 作用 |
| --- | --- |
| **Cancel** | 保持标签页打开。 |
| **Commit and Push** 或 **Push** | 将工作成果保存到 `origin`。对话框保持打开。 |
| **Close Anyway** | 关闭标签页。文件和分支仍保留在磁盘上。 |
| **Delete Worktree** 或 **Force Delete Worktree** | 关闭标签页，并删除文件夹及其分支。[下一节](#delete-a-worktree)说明会丢失哪些内容。 |

**Close Anyway** 和删除按钮需要再次点击才会执行。选择 **Pin checkout in this workspace** 后，即使标签页已关闭，侧边栏中仍会保留对应的行。

关闭带有子标签页的标签页时，**Close Tabs** 对话框会列出每个将失去最后一个标签页的 worktree。除非您为某个 worktree 选择 **Delete Worktree** 或 **Force Delete**，否则所有 worktree 都会保留。

在以下情况下，标签页会直接关闭，不显示 **Close Last Tab** 对话框。文件和分支仍保留在磁盘上：

- 机器处于离线状态。
- 标签页是在 checkout 的子文件夹中启动的，而不是在其顶层文件夹中。
- 主 checkout 中没有未提交的更改，并且 LeapMux 无法统计未推送的提交，因为仓库中没有已获取的 `origin` 分支。

## 删除 worktree {#delete-a-worktree}

{{< callout type="warning" >}}
删除操作还会移除被 Git 忽略的文件，例如 `.env`，并且 LeapMux 不会就这些文件发出警告。
{{< /callout >}}

1. 在左侧边栏中打开该 worktree 的 **`⋯`** 菜单，然后选择 **Delete Worktree…**。
2. 查看对话框中显示的内容：未提交的更改、可能丢失的提交，以及将会关闭的标签页。
3. 点击 **Delete Worktree**，然后再次点击以确认。

LeapMux 会关闭该 worktree 的标签页，停止其中所有仍在回答的[侧边聊天](/docs/agents/side-chats/)，然后删除文件夹及其分支。

### 可能丢失工作成果的情况 {#when-you-can-lose-work}

如果删除操作可能导致工作成果丢失，对话框会列出原因，并且您必须选中一个复选框，才能删除 worktree。以下情况会出现该提示：

- worktree 中有未提交的更改。
- 分支上有一些提交，不包含在任何其他本地分支、标签或远程跟踪分支中。压缩合并（squash merge）会创建一个新提交，因此不会保存该分支的提交。
- worktree 中包含子模块或另一个 Git 仓库。
- LeapMux 未能检查全部文件，或者未能检查提交。

{{< screenshot src="delete-branch-dialog" alt="包含未提交更改的 Delete Worktree 对话框，其中有需要强制删除的警告、用于确认的复选框，以及 Cancel、“Commit and Push”、“Close Tabs, Keep Worktree”和“Force Delete Worktree”按钮" caption="只有在您选中复选框后，LeapMux 才会删除其中的工作成果。" >}}

选择以下操作之一：

- **Commit and Push** 或 **Push** 会将工作成果保存到 `origin`。之后无需强制删除，即可删除该 worktree。
- **Close Tabs, Keep Worktree** 会关闭标签页并保留文件夹。
- **Force Delete Worktree** 会删除文件夹及其中的所有内容，并删除分支。点击之前，请选中说明将丢失哪些内容的复选框。未提交的更改无法找回。

### 找回已删除的分支 {#get-a-deleted-branch-back}

删除后，会有一条提示消息显示该分支最后一个提交的 ID。使用该 ID 可以恢复分支及其提交：

1. 在提示消息关闭之前，点击其中的 **Copy Commit ID**。
2. 在仓库中运行 `git branch <branch> <commit-id>`。

在 Git 移除这些提交之前，此方法一直有效。Git 会在删除分支一段时间后移除它们。

## 清理旧的 worktree {#clean-up-old-worktrees}

LeapMux 不会自行删除您自己打开的标签页所创建的旧 worktree。使用 **Close Anyway** 关闭标签页后，或者删除其所在的工作空间后，worktree 仍会保留在磁盘上。侧边栏只显示有标签页或已固定的 worktree。对于[自动化运行](/docs/automations/runs/#cleanup-of-old-runs)，自动清理会保留包含已更改文件、新增文件或独有提交的 worktree，并将干净的 worktree 连同 Git 忽略的文件（包括 `.leapmux` 中的计划和账本）一起删除。

如需在应用中删除一个旧的 worktree：

1. 点击 **New Terminal**，然后选择仓库的文件夹。
2. 点击显示分支和 Git 模式的按钮，然后选择 **Use Existing Worktree**。
3. 在列表中选择该 worktree，然后点击 **Open Terminal**。
4. 关闭标签页，然后在对话框中点击 **Delete Worktree**，并再次点击以确认。如果按钮显示为 **Force Delete Worktree**，则[可能会丢失工作成果](#when-you-can-lose-work)。

如需检查并删除多个 worktree，请使用命令。在仓库中打开终端标签页，并列出其 worktree：

```sh
leapmux worktree list
```

然后检查某个 worktree，并将其移除。请将示例路径替换为列表中的路径：

```sh
leapmux worktree inspect ~/code/shop-worktrees/fix-login
leapmux worktree remove ~/code/shop-worktrees/fix-login
```

`inspect` 会显示未提交的更改、未推送的提交，以及删除后会丢失的提交。`remove` 会删除文件夹及其分支。在以下情况下，它会拒绝执行，并且不做任何更改：

- 有标签页正在使用该 worktree。已归档工作空间中的标签页也计算在内。
- worktree 中有未提交的更改。
- 分支上有一些提交，不包含在任何其他本地分支、标签或远程跟踪分支中。压缩合并（squash merge）会创建一个新提交，因此不会保存该分支的提交。

添加 `--keep-branch` 可以只删除文件夹。添加 `--force` 会删除 worktree 及其分支，以及其中的所有工作成果。`remove` 会输出该分支原来的提交 ID，以及用于恢复分支的命令。在 Git 移除这些提交之前，此方法一直有效；Git 会在删除分支一段时间后移除它们。请参阅 [`leapmux worktree remove`](/docs/reference/commands/git-and-files/#leapmux-worktree-remove)。

## 如果出现问题 {#if-something-goes-wrong}

### LeapMux 无法删除 worktree {#leapmux-cannot-delete-the-worktree}

对话框会显示原因。在以下情况下，强制删除不起作用：

| 原因 | 处理方法 |
| --- | --- |
| 删除时将关闭的某个标签页已固定。 | 先[取消固定该标签页](/docs/workspace/tabs/#pin-a-tab)。 |
| Worktree 已锁定。 | 运行 `git worktree unlock <path>`。 |
| 其中包含另一个 worktree。 | 先删除内部的 worktree。 |
| 有智能体将其用作附加文件夹。 | 关闭该智能体。 |
| 没有分支（detached HEAD）。 | 先选择 **Switch to Branch…**。 |
| LeapMux 没有跟踪它。 | 在其顶层文件夹中打开终端，然后重试。 |

### 删除后 worktree 仍然存在 {#the-worktree-is-still-there-after-the-deletion}

标签页关闭后，LeapMux 会再次检查 worktree。如果智能体在此期间创建了提交或更改了文件，LeapMux 会保留该 worktree 并显示原因。如果文件夹中的侧边聊天未在 10 秒内停止，LeapMux 也会保留该 worktree。请按照[清理旧的 worktree](#clean-up-old-worktrees) 中的步骤操作。

如果待处理的审批请求过多，Worker 可能会拒绝新的审核请求。先完成一项正在进行的审核，或等它过期，然后再请求新的审核。

不要改动关联 worktree 的 Git 管理目录中的文件。Worker 通过 `leapmux/worktree-id` 识别所选的 worktree。每个 `leapmux/removal-<digest>-<suffix>` 文件标识一次删除操作。即使未为标签页注册该 worktree，Worker 也可以为删除操作做准备。

如果 Worker 恢复之前中断的取消操作时，worktree 已不存在，Worker 会保留仍然存在的分支。先检查分支，再决定是否删除。

### 推送或删除期间连接中断 {#the-connection-failed-during-a-push-or-a-deletion}

LeapMux 无法得知 Git 是否完成了操作。重试之前，请先查看远程分支或文件夹。

## 相关页面 {#related}

- [Worktree 与分支](/docs/workspace/worktrees-and-branches/)：创建 worktree，并提交和推送工作成果。
- [归档或删除工作空间](/docs/workspace/archive-and-delete/)：工作空间会在磁盘上保留哪些内容。
- [Git 与文件命令](/docs/reference/commands/git-and-files/)：通过脚本检查和移除 worktree。
