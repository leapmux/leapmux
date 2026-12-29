---
title: "Worktree 与分支"
description: "为每个智能体提供单独的 Git worktree，做好 worktree 的准备工作，切换或创建分支，并提交和推送成果。"
type: docs
weight: 6
source_blob: f5c95fe26b11ecc63e531e559457159f073246e5
---

在同一个文件夹中工作的两个智能体会相互覆盖文件。本页介绍如何为每个智能体提供单独的 Git worktree、如何更改分支，以及如何推送工作成果。工作完成后，请参阅[关闭与删除 worktree](/docs/workspace/close-and-delete-worktrees/)。

**worktree** 是另外一个文件夹，其中有仓库文件的单独副本，并使用自己的分支。同一仓库的所有 worktree 共享同一份历史记录，因此可以照常合并分支。克隆仓库时创建的文件夹是**主 checkout**。

## 为智能体提供单独的 worktree {#give-an-agent-its-own-worktree}

您需要一个至少包含一个提交的 Git 仓库。

1. 点击[标签栏](/docs/workspace/open-a-tab/)中的 **New Agent**。这会打开启动器，即用于新建标签页的表单。
2. 选择仓库的顶层文件夹。启动器最初显示[当前标签页的文件夹](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)。对于子文件夹，它不会显示 Git 按钮。
3. 点击显示分支和 **Use Current State** 的按钮，然后选择 **Create New Worktree**。
4. 保留建议的 **Branch name**，或输入自己的名称。新分支从 **Base branch** 的最后一个提交开始。
5. 输入消息，然后启动智能体。

左侧边栏会显示新的一行，其中有仓库和新分支。智能体的标签页位于该行下方。

{{< screenshot src="launcher-git-options" alt="用于智能体的启动器，其中 Git 按钮显示 main 和 Use Current State，按钮的菜单已打开，列出五种 Git 模式" caption="启动器的 Git 按钮显示分支和 Git 模式。" >}}

{{< callout type="warning" >}}
启动器最初使用 **Use Current State**，该模式不会创建 worktree。以这种方式在同一个文件夹中启动的两个智能体会共用文件、分支和已暂存的更改。从 worktree 中智能体的标签页启动第二个智能体时，也是如此。
{{< /callout >}}

LeapMux 会将 worktree 放在仓库旁边，位于名称以 `-worktrees` 结尾的文件夹中：

```text
~/code/shop/                      the main checkout
~/code/shop-worktrees/fix-login/  the worktree of the branch fix-login
```

worktree 用于隔离文件，不会限制智能体在机器上可以执行的操作。如需限制这些操作，请参阅[权限](/docs/agents/permissions/)。

## 准备新的 worktree {#prepare-a-new-worktree}

新的 worktree 只包含基准分支最后一个提交中的文件。其中没有您未提交的更改，也没有被 Git 忽略的文件，例如 `.env`、`node_modules` 和构建输出。

LeapMux 不会复制这些文件，也不会运行任何设置命令。运行项目之前，请在终端中复制文件并安装依赖项，或者先将以下消息发送给智能体：

{{< copy-prompt label="发给新 worktree 中智能体的第一条消息" >}}
此文件夹是一个新的 Git worktree。请从主 checkout 复制 .env 文件，主 checkout 可以通过“git worktree list”找到。然后安装项目的依赖项。
{{< /copy-prompt >}}

## 五种 Git 模式 {#the-five-git-modes}

用于智能体的启动器和用于终端的启动器具有相同的 Git 模式：

| 模式 | 标签页在哪里打开 | 未提交的更改会怎样 |
| --- | --- | --- |
| **Use Current State** | 在该文件夹中，使用其当前分支 | 新标签页可以看到这些更改。 |
| **Switch to Branch** | 在该文件夹中，使用另一个分支 | Git 会保留这些更改，或者拒绝切换。 |
| **Create New Branch** | 在该文件夹中，使用新分支 | 这些更改会移到新分支。 |
| **Create New Worktree** | 在新文件夹中，使用新分支 | 这些更改留在原文件夹中。 |
| **Use Existing Worktree** | 在已有的 worktree 中 | 这些更改留在原文件夹中。新标签页看到的是该 worktree 中的更改。 |

**Switch to Branch** 和 **Create New Branch** 会更改该文件夹中所有标签页的分支。在其中工作的智能体会继续使用新分支的文件。

如果为智能体提供多个文件夹，该模式只应用于第一个文件夹。

## 更改 checkout 的分支 {#change-the-branch-of-a-checkout}

可以在文件夹的标签页处于打开状态时更改其分支。

1. 在左侧边栏中打开 checkout 的 **`⋯`** 菜单。点击智能体消息输入框下方的分支名称，也会打开同一菜单。
2. 选择 **Switch to Branch…**、**Create New Branch…** 或 **Create New Worktree…**。
3. 选择分支，然后点击 **Apply**。

{{< screenshot src="branch-context-menu" alt="侧边栏中 checkout 的菜单，其中有 New Tab Here、Pin Checkout、Switch to Branch、Create New Branch、Create New Worktree、Mention in Chat、Move Checkout to New Workspace、Archive Checkout Tabs、Delete Worktree，以及智能体和 shell 的列表" caption="左侧边栏中 checkout 的菜单。" >}}

切换到另一个分支之前，请先提交更改。否则，Git 会拒绝切换，或者将更改移到另一个分支。

**Create New Worktree…** 不会更改已打开的标签页。它会在该 worktree 中打开新的智能体或新的终端。请在 **Open as** 下选择打开哪一种。

## 提交并推送工作成果 {#commit-and-push-the-work}

请让智能体提交，或在终端标签页中运行 `git`。LeapMux 没有用于拉取请求的命令。请让智能体创建拉取请求，或在终端标签页中运行 `gh` 之类的工具。

关闭最后一个标签页的对话框和删除 worktree 的对话框中，都有一个可以先保存工作的按钮：

- **Commit and Push** 会添加所有更改，使用消息 `WIP` 提交，并将分支推送到 `origin`。
- **Push** 在没有可提交的内容时显示。它会将分支推送到 `origin`。

在以下情况下，对话框中没有这些按钮：

- 没有可提交的内容，并且 `origin` 已有该分支的所有提交。
- 仓库中没有名为 `origin` 的远程仓库。
- 该 checkout 中没有打开的标签页。

Git 在 checkout 所在的机器上运行，无法向您询问密码。对于私有远程仓库，请在该机器上设置 SSH agent 或 Git 凭据助手。如果推送耗时超过 60 秒，LeapMux 会停止该推送。对于较大的推送或速度较慢的远程仓库，请在终端标签页中运行 `git push`。

## 删除主 checkout 的分支 {#delete-a-branch-of-the-main-checkout}

删除主 checkout 的分支时，文件夹会保留，并切换到另一个分支。标签页会保持打开，并在该分支上继续工作。

1. 在左侧边栏中打开主 checkout 的 **`⋯`** 菜单，然后选择 **Delete Branch…**。
2. 在 **Switch this working directory to:** 下，选择该文件夹接下来使用的分支。
3. 点击 **Delete Branch**，然后再次点击以确认。

删除操作可能会丢失其他本地分支、标签和远程跟踪分支都不包含的提交。此时，对话框会显示这类提交的数量，并且按钮显示为 **Force Delete Branch**。请先推送分支，或者选中复选框以删除这些提交。如需之后恢复该分支，请参阅[找回已删除的分支](/docs/workspace/close-and-delete-worktrees/#get-a-deleted-branch-back)。

## 如果 LeapMux 无法创建 worktree {#if-leapmux-cannot-create-the-worktree}

- **路径已存在：**\ 该位置已有同名的文件夹。请选择其他分支名称，或选择 **Use Existing Worktree**。
- **分支已存在：**\ 请选择其他名称。如需使用已有 worktree 的分支，请选择 **Use Existing Worktree**。

## 相关页面 {#related}

- [关闭与删除 worktree](/docs/workspace/close-and-delete-worktrees/)：关闭最后一个标签页、删除 worktree，并查找旧的 worktree。
- [文件与差异](/docs/workspace/files-and-diffs/)：在提交之前查看 checkout 中的更改。
- [并行运行智能体](/docs/guides/parallel-agents/)：一个完整的示例，每个智能体使用一个 worktree。
- [Git 与文件命令](/docs/reference/commands/git-and-files/)：通过脚本创建和检查 worktree。
