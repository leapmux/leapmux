---
title: "需要您处理的标签页"
description: "查找任意工作空间中等待您处理的智能体，直接在侧边栏中回应，处理有关共享记忆的问题，并通过提示音得知轮次已结束。"
type: docs
weight: 4
source_blob: 9a24adf6b8e5947f399cff3d330224dc9c8b234e
---

需要您处理的标签页会列在左侧边栏的 **Workspaces** 标题正下方。本页介绍如何读懂该列表、如何在其中回应智能体，以及如何暂时隐藏某个条目。

## 读懂列表 {#read-the-list}

该列表涵盖所有未归档的工作空间，最紧急的条目排在最前面：

1. 正在等待权限、回答或计划批准的智能体。
2. 有关[共享记忆](#review-changes-to-memory-roles-and-launch-defaults)的问题（远程仓库变更，以及已进入 `AGENTS.md` 的已确认条目）、[自动化提醒](/docs/automations/runs/#notifications-and-attention)，以及自动化、角色、指令、记忆设置、启动默认值和高影响记忆条目的更改后审查卡片。在这些问题、提醒和卡片等待处理期间，智能体会继续工作。
3. 错误，以及已结束的终端。
4. 已完成的轮次、设置为 **Tell Me** 的已完成自动化运行，以及终端中的新活动。轮次是指智能体从收到您的消息到给出最后一条回复所做的工作。

点击某个条目可以转到其标签页，按 `⇧⌘A` / `Ctrl+Shift+A` 可以转到下一个。列表最多显示四个条目。点击 **Show N More** 可以查看其余条目。

如果标签页正显示在您的屏幕上，列表不会显示其错误或动态。列表也会跳过[已静音和已委派的标签页](/docs/workspace/tabs/#tab-notifications)，但以下情况除外：已委派的子标签页有待回应的审批请求或待回答的问题且其父标签页停止或持续空闲时，或[自动化运行](/docs/automations/runs/#notifications-and-attention)正在等待您的回答时。

点击 **Workspaces** 旁的铃铛可以隐藏或显示列表。列表为空时，铃铛会消失。

## 回应智能体 {#answer-an-agent}

请求权限的条目会显示相应的命令或文件。点击 **Allow** 或 **Deny** 即可回应。点击 **Allow** 旁的箭头可以打开菜单。其中的选项都会先允许该操作，再更改会话的权限模式。各个按钮的作用请参阅[在侧边栏中回应](/docs/agents/permissions/#answer-from-the-sidebar)。

如果文本过长而无法在列表中完整显示，**Allow** 的位置会显示 **Review…**。如果智能体要更改文件，则始终显示该按钮。点击该按钮会打开一个对话框，其中显示完整的文本或更改的内容，您可以在其中允许或拒绝该操作。

对于问题或计划，请点击相应的条目，然后在聊天中回应。

## 审查对记忆、角色和启动默认值的更改 {#review-changes-to-memory-roles-and-launch-defaults}

当智能体创建、编辑或删除角色、编辑指令、更改记忆设置、更改[启动默认值](/docs/agents/permissions/#launch-defaults)，或更改高影响记忆条目（**You**、**Role**、**Confirmed**、移入 **You** 或 **Role** 的条目，或已删除分支的整理更改）时，更改会立即生效，并在这里显示审查卡片，即使在共享记忆已关闭时也是如此。这些卡片与自动化采用相同的更改后审查模式：

- **Review…** 会打开一个对话框，显示当前状态、自第 1 版以来的累计更改，以及每个早期版本及其各自的 **Restore** 按钮。
- **Restore**（存在多个早期版本时显示为 **Restore…**）可还原到早期版本。还原 **Deleted Role** 会同时还原该角色以及随它一并删除的所有条目。
- **Delete** 会删除新创建的条目或角色（如果新角色已有条目或后续编辑，则会先打开 **Review…**）。
- **×**（Dismiss）会清除卡片并保留当前状态；**Snooze** 会将卡片隐藏至截止时间，或隐藏至智能体再次编辑同一目标。只有您才能关闭或延后卡片。
- 如果卡片选择了 **Bypass** 或无需询问即可运行的智能体，侧边栏和 **Review…** 中都会显示琥珀色警告。

{{< screenshot src="launch-defaults-approval-dialog" alt="已更改的 Launch defaults 的审查对话框，显示 Bypass 警告，New agent tabs、Agents that an agent opens 和 New automations 的当前默认值表，带 Restore 的 Earlier versions，以及 Dismiss" caption="Review… 中的 Changed Launch Defaults 会显示 Bypass 警告、当前默认值和各版本的 Restore。" >}}

共享记忆开启时，LeapMux 还会在这里提出两个更改前问题：当默认分支上的 `AGENTS.md` 已包含某个已确认的条目时，是否删除该条目（**Keep** / **Delete**）；当某个仓库的 Git 远程仓库发生更改时，是否保留该仓库的记忆（**Start Empty** / **Review…**）。请参阅[审查智能体的更改](/docs/workspace/shared-memory/#review-what-agents-change)。

## 隐藏或移除条目 {#hide-or-remove-an-item}

- 闹钟图标 **Snooze for 30 Minutes** 会将请求隐藏 30 分钟。旁边的箭头还提供 **2 Hours** 和 **Until Tomorrow at 9:00** 两个选项。如果标签页中有新的动态，该条目会提前重新出现。智能体不知道您延后了请求，仍会等待您的回应。
- **×** 用于移除不需要回应的条目。请求或问题会一直保留在列表中，直到有人作出回应或智能体将其取消。
- **Clear Done** 会从列表中移除已完成的轮次和新活动。您使用 **Snooze** 隐藏的条目仍会重新出现。当列表中的条目超过四个、至少包含一个已完成的轮次，且列表处于展开状态，或折叠的其余条目仅包含已完成的轮次时，该按钮才会出现。

## 查看尚未审查的内容 {#see-what-you-did-not-review}

如果有三个或更多工作空间包含您尚未[标记为已查看](/docs/guides/review-a-change/)的更改，**In Progress** 下方会出现一条提示，说明您尚未审查的行数。点击该提示并选择一个工作空间，即可打开其中已更改文件的列表。[已固定的工作空间](/docs/workspace/workspaces/#find-your-way-in-the-sidebar)不计算在内。

## 轮次结束时播放提示音 {#hear-when-a-turn-ends}

当智能体完成轮次、等待您回应或退出时，LeapMux 会播放提示音。[已静音的标签页](/docs/workspace/tabs/#tab-notifications)不会播放提示音，已委派的标签页只有在其审批请求或问题需要您回应时才会播放提示音。可以在 **Preferences → Notifications → Turn-end sound** 中更改提示音。如果 **Workspaces** 旁的铃铛带有斜线，则表示提示音已关闭。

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

有关记忆的审查卡片和问题有单独的命令：`leapmux memory notices` 会列出活动中的审查卡片；`leapmux memory dismiss <notice>`、`revert <notice>` 和 `snooze <notice>` 用于处理卡片；`leapmux role restore <role>` 用于还原角色及其被删除的条目；`leapmux memory requests`、`approve`、`deny` 和 `snooze` 用于处理远程仓库变更和文件匹配问题。

`leapmux tab list --attention` 还会列出[已静音和已委派的标签页](/docs/workspace/tabs/#tab-notifications)，侧边栏中的列表会跳过这些标签页。添加 `--json` 可以查看每个标签页的通知模式。

## 相关页面 {#related}

- [权限与审批](/docs/agents/permissions/)：决定智能体询问您的频率。
- [管理工作空间](/docs/workspace/workspaces/)：在侧边栏中查找标签页，并按仓库对工作空间分组。
- [键盘快捷键](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)：使用命令面板查找审批请求、标签页或文件。
