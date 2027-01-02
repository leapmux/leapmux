---
title: "需要您处理的标签页"
description: "查找各个工作空间中等待您回应的智能体，在侧边栏中处理审批请求，审查更改，并了解如何仅在一台设备上关闭轮次结束提示音。"
type: docs
weight: 4
source_blob: 771e5d95040ec7f7fbebaa9d82958d20bb0f943b
---

左侧边栏的 **Workspaces** 下方列出了正在等待您回应的智能体。可以直接在这里批准智能体的命令执行请求，无需离开当前聊天。

{{< screenshot src="attention-list" alt="Workspaces 下方，Refunds 工作空间中的 Check retries 请求运行 go test ./...。Telemetry 工作空间中的 Trace retention 正在等待回答。" caption="点击 Allow 或 Deny，允许或拒绝运行该命令。点击 Trace retention，在聊天中回答问题。" >}}

## 读懂列表 {#read-the-list}

点击列表中的标签页即可打开它，或按 `⌘J` / `Ctrl+J` 跳到列表中的下一个标签页。在 Windows 或 Linux 上，如果焦点在终端中，请按 `Ctrl+Shift+J`。该快捷键会跳过没有对应标签页的条目，例如有关共享记忆的问题。

**Workspaces** 旁的铃铛会显示条目数。点击铃铛可以隐藏或显示列表。列表为空时，铃铛会消失。

列表涵盖所有未归档的工作空间，默认最多显示四个条目。点击 **Show N More** 可以查看其余条目。

| 顺序 | 显示内容 |
| --- | --- |
| 1 | 正在等待您授予权限、回答问题或批准计划的智能体 |
| 2 | [有关共享记忆的问题](#review-changes-to-memory-roles-and-launch-defaults)、[自动化提醒](/docs/automations/runs/#notifications-and-attention)，以及用于审查智能体所做更改的卡片 |
| 3 | 错误和已退出的终端 |
| 4 | 已完成的轮次、已结束且设置为 **Tell Me** 的自动化运行，以及新的终端输出 |

从您发送消息到智能体给出最后一条回复，算作一个轮次。如果某个标签页已显示在屏幕上，列表就会跳过该标签页的错误和动态。需要您回应的请求仍会显示。

列表通常会跳过[已静音和已委派的标签页](/docs/workspace/tabs/#tab-notifications)。以下两种情况仍可能需要您回应。

- 已委派的子标签页正在等待授权或回答，而父标签页已停止或持续处于空闲状态。
- [自动化运行](/docs/automations/runs/#notifications-and-attention)正在等待您的回应，即使您已将其标签页静音。

## 打开概览 {#open-overview}

按 `⇧⌘O` / `Ctrl+Shift+O`，在命令面板中选择 **Toggle Overview**，或在工作空间分区菜单中选择 **Overview**。选择 **Current Workspace** 或 **All Workspaces** 可以更改显示范围。

点击 **Open in Tab**，即可让概览一直显示在工作内容旁边。该标签页会保留您选择的显示范围和时间段。

概览汇集了需要您处理的条目、正在工作的智能体和近期活动摘要。在 **Since you were away (digest)** 中选择 **Last Visit**、**1h**、**24h** 或 **7d**。摘要统计在线 Worker 的活动，包括已完成的轮次、待办事项、自动化运行和已记录的用量。

{{< screenshot src="workspace-overview" alt="Overview 中的 Needs attention、Active & working 和 Since you were away (digest) 分区。" >}}

在命令行中，可以用 `leapmux tree` 查看当前状态，用 `leapmux digest --since 24h` 查看近期活动。

## 回应智能体 {#answer-an-agent}

先查看标签页标题下方的命令或文件名，再做决定。

- **Allow** 允许该操作。**Deny** 拒绝该操作。**Deny & Stop** 在拒绝操作的同时还会结束轮次。
- 点击 **Allow** 旁的箭头可以打开菜单。选择其中一项，即可批准操作并切换权限模式。新模式在本次会话的剩余时间内生效。
- 如果智能体要更改文件，或侧边栏无法显示完整的请求，**Allow** 的位置会显示 **Review…**。在对话框中查看请求后再做决定。如果 LeapMux 缺少该请求的部分参数，点击 **Open Chat**。

如果智能体提出问题或提交计划，点击标签页标题，在聊天中回应。各项审批的适用范围请参阅[在侧边栏中回应](/docs/agents/permissions/#answer-from-the-sidebar)。

## 审查对记忆、角色和启动默认值的更改 {#review-changes-to-memory-roles-and-launch-defaults}

审查卡片上显示的更改已经生效。您审查更改时，智能体可以继续工作。

智能体更改角色、指令、记忆设置或[启动默认值](/docs/agents/permissions/#launch-defaults)时，即使共享记忆已关闭，也会显示审查卡片。智能体[对记忆条目做出高影响更改](/docs/workspace/shared-memory/#review-what-agents-change)或[更改自动化](/docs/automations/runs/#when-an-agent-changes-an-automation)时，也会显示卡片。

点击 **Review…** 可以将当前状态与第 1 版进行比较，并查看早期版本。如果更改后选用的是 **Bypass** 或无需询问即可运行的智能体，卡片和对话框中都会显示琥珀色警告。

{{< screenshot src="launch-defaults-approval-dialog" alt="Changed Launch Defaults 对话框显示琥珀色的 Bypass 警告、当前默认值和每个早期版本的 Restore 按钮" caption="先检查当前权限，再决定是否还原到早期版本。" >}}

只有您可以关闭或延后审查卡片。无法延后 **Deleted Automation** 卡片。关闭自动化的审查卡片会删除为此次更改保存的早期版本。

- 如需保留更改，点击卡片上的 **×** 或对话框中的 **Dismiss**。
- 如需撤销更改，点击 **Restore**。如果有多个早期版本，点击 **Restore…** 并选择其中一个。还原已删除的角色时，随该角色一并删除的条目也会还原。
- 如需删除新建的条目或角色，点击 **Delete**。如果新角色已有条目，或在创建后又经过编辑，LeapMux 会先打开审查对话框。

开启共享记忆后，遇到以下两种情况时，LeapMux 会先等您回答问题，再做更改。

- 如果智能体发起了将已确认的条目写入 `AGENTS.md` 或 `CLAUDE.md` 的任务，默认分支包含该条目的文本后，LeapMux 会询问您如何处理该条目。为共享记忆中的该条目选择 **Keep** 或 **Delete**。这两种操作都不会更改文件。
- 如果 Git checkout 改为指向另一个远程仓库，选择 **Start Empty**，或点击 **Review…**，先比较两个仓库，再决定是否保留共享记忆。

## 隐藏或移除条目 {#hide-or-remove-an-item}

点击闹钟图标可将请求隐藏 30 分钟。如需更改隐藏时长，点击闹钟旁的箭头，选择 **2 Hours** 或 **Until Tomorrow at 9:00**。

{{< screenshot src="attention-snooze" alt="Trace retention 的闹钟菜单提供 30 Minutes、2 Hours 和 Until Tomorrow at 9:00 三个选项" caption="延后请求会将其隐藏。智能体仍会等待您的回应。" >}}

如果标签页中有新动态，或智能体再次编辑同一条目，已延后的条目可能会提前重新出现。

- 点击 **×** 可以关闭一条动态。请求会保留在列表中，直到有人回应或智能体取消请求。
- 点击 **Clear Done** 可以从列表中移除已完成的轮次和新的终端输出。已延后的条目仍会重新出现。

当列表中的条目超过四个，且其中至少有一个已完成的轮次或一条新的终端输出时，**Clear Done** 就会出现。如果列表中还有其他类型的条目未显示，先点击 **Show N More**。

## 查看尚未审查的内容 {#see-what-you-did-not-review}

如果有三个或更多工作空间包含您尚未[标记为已查看](/docs/guides/review-a-change/)的更改，**Workspaces** 分区中会出现一条提示，显示您尚未审查的行数。点击该提示并选择一个工作空间，即可打开其中已更改文件的列表。[已固定的工作空间](/docs/workspace/workspaces/#find-your-way-in-the-sidebar)不计算在内。

## 轮次结束时播放提示音 {#hear-when-a-turn-ends}

当智能体完成轮次、等待回应或退出时，LeapMux 可以播放提示音。只有您最后使用的浏览器标签页或桌面应用窗口会播放提示音，每分钟最多一次。

已静音的标签页不会播放提示音。已委派的标签页只有在其审批请求或问题需要您回应时才会播放提示音。其他不播放提示音的情况请参阅[通知（Notifications）](/docs/preferences/settings/#notifications)。

如果 **Workspaces** 旁的铃铛带有斜线，则表示提示音已关闭。如需仅在一台设备上关闭提示音，请在该设备上更改设置。

1. 打开 **Preferences → Notifications**。
2. 点击 **Turn-end sound** 旁的 **Account default**，然后选择 **Override on This Device**。如果跳过这一步，您将更改整个账户的提示音。
3. 选择 **None**。

{{< screenshot src="attention-sound" alt="Turn-end sound 旁的 Account default 菜单显示 Use Account Default 和 Override on This Device" caption="先选择 Override on This Device，再选择 None。" >}}

## 使用命令行 {#use-the-command-line}

列出需要您处理的标签页。此命令会列出已静音和已委派的标签页，跳过已延后的标签页。添加 `--json` 可以查看每个标签页的通知模式。

```sh
leapmux tab list --attention
```

将 `<tab>` 替换为标签页 ID。第一条命令将该标签页的提醒延后 2 小时。第二条命令关闭该标签页的一条动态。仍需回应的请求无法关闭。

```sh
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

请使用下列[命令](/docs/reference/commands/memory/)处理有关共享记忆、角色和启动默认值的问题和审查卡片。自动化卡片有[专用命令](/docs/reference/commands/automations/)。

| 任务 | 命令 |
| --- | --- |
| 列出审查卡片 | `leapmux memory notices` |
| 关闭卡片或撤销更改 | `leapmux memory dismiss <notice>` 或 `leapmux memory revert <notice>` |
| 还原已删除的角色及其条目 | `leapmux role restore <role>` |
| 列出问题 | `leapmux memory requests` |
| 回答问题 | `leapmux memory approve <change>` 或 `leapmux memory deny <change>` |
| 延后卡片或问题 | `leapmux memory snooze <id>` |

## 相关页面 {#related}

- [权限与审批](/docs/agents/permissions/)：决定智能体询问您的频率。
- [管理工作空间](/docs/workspace/workspaces/)：在侧边栏中查找标签页，并按仓库对工作空间分组。
- [键盘快捷键](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)：使用命令面板查找审批请求、标签页或文件。
