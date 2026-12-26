---
title: "需要您处理的标签页"
description: "查找任意工作空间中等待您处理的智能体，直接在侧边栏中回应，处理有关共享记忆的问题，并通过提示音得知轮次已结束。"
type: docs
weight: 4
source_blob: 41b4c8deae10f8690a37ffd834ee7034423d9d23
---

需要您处理的标签页会列在左侧边栏的 **Workspaces** 标题正下方。本页介绍如何读懂该列表、如何在其中回应智能体，以及如何暂时隐藏某个条目。

## 读懂列表 {#read-the-list}

该列表涵盖所有未归档的工作空间，最紧急的条目排在最前面：

1. 正在等待权限、回答或计划批准的智能体。
2. 有关[共享记忆](#answer-a-question-about-the-memory)的问题。在这些问题等待回答期间，智能体会继续工作。
3. 错误，以及已结束的终端。
4. 已完成的轮次，以及终端中的新活动。轮次是指智能体从收到您的消息到给出最后一条回复所做的工作。

点击某个条目可以转到其标签页，按 `⇧⌘A` / `Ctrl+Shift+A` 可以转到下一个。列表最多显示四个条目。点击 **Show N More** 可以查看其余条目。

如果标签页正显示在您的屏幕上，列表不会显示其错误或动态。列表也不会显示[子标签页](/docs/workspace/open-a-tab/#open-a-child-tab)已完成的轮次。

点击 **Workspaces** 旁的铃铛可以隐藏或显示列表。列表为空时，铃铛会消失。

## 回应智能体 {#answer-an-agent}

请求权限的条目会显示相应的命令或文件。点击 **Allow** 或 **Deny** 即可回应。点击 **Allow** 旁的箭头可以打开菜单。其中的选项都会先允许该操作，再更改会话的权限模式。各个按钮的作用请参阅[在侧边栏中回应](/docs/agents/permissions/#answer-from-the-sidebar)。

对于问题或计划，请点击相应的条目，然后在聊天中回应。

## 回答有关记忆的问题 {#answer-a-question-about-the-memory}

在共享记忆的 **Smart** 模式下，智能体会在添加面向所有智能体或某个角色的记忆条目之前，以及在更改您已确认的记忆条目之前，先询问您。列表中的该问题会显示新的文本；如果是更改，还会显示当前的文本。

- **Allow** 会保存更改，**Deny** 会拒绝更改。
- **Allow** 旁的箭头还提供两个选项。**Edit Before Allowing…** 可以让您先修改文本。**Allow for This Workspace Only** 只为该工作空间的智能体保存该文本，其他所有智能体的记忆保持不变。
- 如需查看智能体询问的原因，或在拒绝时说明原因，请点击列表中的该问题。

LeapMux 自身还会询问两件事：当 `AGENTS.md` 已包含某个已确认的记忆条目时，是否保留该条目；当某个仓库的远程仓库发生更改时，是否保留该仓库的记忆。如需减少这类问题，请参阅[决定智能体可以更改的内容](/docs/workspace/shared-memory/#decide-what-agents-may-change)。

## 隐藏或移除条目 {#hide-or-remove-an-item}

- 闹钟图标 **Snooze for 30 Minutes** 会将请求隐藏 30 分钟。旁边的箭头还提供 **2 Hours** 和 **Until Tomorrow at 9:00** 两个选项。如果标签页中有新的动态，该条目会提前重新出现。智能体不知道您延后了请求，仍会等待您的回应。
- **×** 用于移除不需要回应的条目。请求或问题会一直保留在列表中，直到有人作出回应或智能体将其取消。
- **Clear Done** 会从列表中移除已完成的轮次和新活动。您使用 **Snooze** 隐藏的条目仍会重新出现。只有当列表中的条目超过四个时，该按钮才会出现。

## 查看尚未审查的内容 {#see-what-you-did-not-review}

如果有三个或更多工作空间包含您尚未[标记为已查看](/docs/guides/review-a-change/)的更改，**In Progress** 下方会出现一条提示，说明您尚未审查的行数。点击该提示并选择一个工作空间，即可打开其中已更改文件的列表。[已固定的工作空间](/docs/workspace/workspaces/#find-your-way-in-the-sidebar)不计算在内。

## 轮次结束时播放提示音 {#hear-when-a-turn-ends}

当智能体完成轮次、等待您回应或退出时，LeapMux 会播放提示音。可以在 **Preferences → Notifications → Turn-end sound** 中更改提示音。如果 **Workspaces** 旁的铃铛带有斜线，则表示提示音已关闭。

只有您最后使用的窗口会播放提示音。网页浏览器中的每个标签页和每个桌面应用窗口都算作一个窗口，无论其中显示哪个工作空间。如需让某台设备保持静音，请在该设备上执行以下步骤：

1. 打开 **Preferences → Notifications**。
2. 点击 **Turn-end sound** 旁的 **Account default**，然后选择 **Override on This Device**。如果不执行此步骤，您接下来的选择会应用于所有设备。
3. 选择 **None**。

## 使用命令行 {#use-the-command-line}

输出列表，将某个标签页的条目隐藏 2 小时，或移除该条目：

```sh
leapmux tab list --attention
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

有关记忆的问题有单独的命令：`leapmux memory requests` 会列出这些问题，`leapmux memory approve <change>`、`deny` 和 `snooze` 用于回答或隐藏某个问题。

`leapmux tab list --attention` 还会列出子标签页已完成的轮次，这些轮次不会显示在侧边栏中。

## 相关页面 {#related}

- [权限与审批](/docs/agents/permissions/)：决定智能体询问您的频率。
- [管理工作空间](/docs/workspace/workspaces/)：在侧边栏中查找标签页，并按仓库对工作空间分组。
- [键盘快捷键](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)：使用命令面板查找审批请求、标签页或文件。
