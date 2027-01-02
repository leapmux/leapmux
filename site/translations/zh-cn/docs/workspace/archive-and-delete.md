---
title: "归档或删除工作空间"
description: "归档工作空间以保留其对话记录，或将其删除。了解哪些内容会保留在磁盘上、其共享记忆会如何处理，以及如何恢复工作空间。"
type: docs
weight: 7
source_blob: 049b2ed21e8db546a38b0854c3cdff8d70a651c0
---

工作完成后，可以归档或删除工作空间。本页比较这两种操作，并说明它们各自会保留哪些内容。

## 归档还是删除 {#archive-or-delete}

如果希望保留工作空间的对话记录，请归档该工作空间。如果不再需要对话记录，请删除该工作空间。

| | **Archive** | **Delete** |
| --- | --- | --- |
| 正在运行的智能体和终端 | 停止 | 停止 |
| 标签页、对话记录和布局 | 保留，只读 | 被删除 |
| [侧边聊天](/docs/agents/side-chats/#find-a-side-chat-again) | 保留 | 在最后一次提问后保留 30 天。如需提前删除，请在 **Side Chats** 标签页的 **All** 中删除。 |
| [共享记忆](/docs/workspace/shared-memory/)中的条目 | 保留，但不会提供给任何智能体 | 由您选择 |
| 文件、分支和 worktree | 保留在磁盘上 | 保留在磁盘上，您选择删除的 Scratch 文件夹除外 |
| 恢复方式 | **Unarchive** | 无 |

{{< callout type="warning" >}}
工作空间的删除操作无法撤销。
{{< /callout >}}

1. 打开该工作空间的 **`⋯`** 菜单。
2. 选择 **Archive** 或 **Delete**。
3. 在对话框中确认。

您也可以将工作空间拖到 **Archived** 分区上。随后会打开相同的对话框。

如果某台机器此时处于离线状态，其智能体和终端会在机器重新连接后停止。

## 继续使用已归档的工作空间 {#continue-an-archived-workspace}

已归档的工作空间会移到 **Archived** 分区。您可以阅读其对话记录，但无法发送消息、打开标签页或更改分支。

如需继续工作，请在该工作空间的菜单中选择 **Unarchive**。LeapMux 会重新启动其中的智能体，并恢复它们的队列，但已结束的[自动化运行](/docs/automations/runs/)中的智能体除外，它们会保持停止状态。对于自动化工作空间，取消归档只会解除由归档引起的暂停，其他暂停状态保持不变。因归档而停止的轮次不会继续，因此请告诉智能体继续工作。如需在终端中启动新的 shell，请在其中按 `Enter`。

**Archived** 旁的 **`⋯`** 菜单还有两个命令。**Unarchive All** 会恢复所有已归档的工作空间。**Empty Archive…** 会删除所有已归档的工作空间、删除已归档工作空间拥有的所有自动化，并将这些工作空间在共享记忆中的条目移到 **Deleted** 中。删除单个自动化工作空间同样会删除该自动化，并停止其定时计划和检查。

## 决定一并删除哪些内容 {#decide-what-a-deletion-takes-with-it}

如果工作空间包含以下内容，删除对话框会询问您如何处理它们：

- **工作空间在共享记忆中的条目：**\ 可以将它们移到该工作空间的某个仓库，也可以将它们删除。已删除的条目会在记忆的 **Deleted** 中保留 {{< duration account-store-retention >}}。工作空间的指令会随工作空间一起删除。
- **工作空间的 [Scratch 文件夹](/docs/agents/start-an-agent/#work-without-a-project)：**\ 对话框中有一个复选框，用于同时删除该文件夹。如果选中，该文件夹中的所有文件都会被删除，且无法撤销。删除文件夹还会停止其中所有仍在回答的[侧边聊天](/docs/agents/side-chats/)。如果文件夹所在的机器处于离线状态，则不会显示该复选框。

删除工作空间后，其 worktree 仍会留在磁盘上。如需移除这些 worktree，请参阅[清理旧的 worktree](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees)。

## 使用命令行 {#use-the-command-line}

```sh
leapmux workspace archive <workspace>
leapmux workspace unarchive <workspace>
leapmux workspace delete <workspace>
```

`leapmux workspace delete` 会同时删除工作空间的条目。如需保留其中一些条目，请先使用 `leapmux memory move <entry> --to repository` 移动它们。

## 相关页面 {#related}

- [管理工作空间](/docs/workspace/workspaces/)：创建工作空间，并在侧边栏中找到它。
- [哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)：其他会停止智能体的事件。
- [关闭与删除 worktree](/docs/workspace/close-and-delete-worktrees/)：移除旧工作留下的文件。
