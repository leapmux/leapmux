---
title: "在长聊天中定位"
description: "使用顶栏、大纲、滚动轨道和键盘快捷键，在很长的智能体聊天中找到您的提示词、错误和第一条新消息。"
type: docs
weight: 7
source_blob: 4bfc12d18c7a51a4a74ed76be7343c95b973a64f
---

本页介绍如何在长聊天中找到某个位置：您的某条提示词、某个错误，或您尚未看过的第一条消息。所有功能都适用于整个聊天，包括浏览器尚未加载的旧消息。

LeapMux 会标记聊天中的重要位置。被标记的位置称为“标记点”，包括您的提示词和回答、每个轮次的结束位置、错误、子智能体的报告，以及上下文压缩。

{{< video-clip src="transcript-navigation" alt="指针移到滚动轨道上并打开附近位置的列表，点击其中一项跳转，用顶栏的箭头按钮在提示词之间移动，打开大纲，将其筛选为 Needs you，然后用返回按钮回到原位" caption="用滚动轨道跳转，用顶栏在提示词之间移动，筛选大纲，然后返回。" >}}

## 在提示词之间移动 {#move-between-your-prompts}

聊天上方的顶栏显示屏幕上的消息所属的提示词。如果一条提示词之后有多个轮次，顶栏还会显示当前是第几个轮次，例如 `turn 2 of 3`。顶栏右端有三个按钮：

- **Previous Prompt**（向上箭头）和 **Next Prompt**（向下箭头）每次跳转一条提示词。对应的按键分别是 `⌥⌘↑` / `Ctrl+Alt+↑` 和 `⌥⌘↓` / `Ctrl+Alt+↓`。在最后一条提示词之后，向下箭头会移到聊天末尾。
- **Go Back in Chat**（弯曲箭头，`⌥⌘B` / `Ctrl+Alt+B`）返回在聊天中开始跳转之前的位置，而全局 **Go Back**（`⌘[` / `Alt+←`）每次后退一次跳转。有可返回的位置时，**Go Back in Chat** 显示为青绿色。

按 `⌥⌘E` / `Ctrl+Alt+E` 可跳转到下一个错误。[键盘快捷键](/docs/preferences/keyboard-shortcuts/)列出了聊天的所有按键，并说明如何更改这些按键。

## 使用大纲搜索和筛选 {#search-and-filter-with-the-outline}

点击顶栏，或按 `⌥⌘O` / `Ctrl+Alt+O`，即可打开 **Outline**（大纲）。大纲列出您的提示词，最新的排在最前面。点击某一行即可跳转到该位置。

{{< screenshot src="transcript-outline-panel" alt="覆盖在聊天右侧的大纲，其中有 21 条提示词，All、Needs you、Errors 和 Reports 筛选器，Filter prompts 字段，以及显示时间、时长和轮次数的提示词列表" caption="大纲列出每条提示词及其时间、时长和轮次。" >}}

- 如需按文本查找提示词，请在 **Filter prompts** 中输入文本。
- 如需查看某条提示词之后发生了什么，请点击它旁边的箭头。
- 如需只查看某些标记点，请选择筛选器：
  - **Needs you** 显示已完成、已中断和已失败的轮次，以及智能体的错误。
  - **Errors** 显示失败的内容：轮次、单个步骤，以及智能体的错误。
  - **Reports** 显示子智能体的报告。

上下文压缩显示在 **All** 下，位于压缩之前的那条提示词下方。

在手机上和较窄的 tile 中，大纲打开时会占满整个聊天宽度。点按大纲以外的区域即可将其关闭。

## 在消息中的标题间跳转 {#jump-between-headings-in-a-message}

包含两个或更多标题的长 Markdown 消息、计划、报告或内联 Markdown artifact 会在右上角显示一个浮动的 **Show Table of Contents** 按钮。点击该按钮可打开 **Contents** 面板，在滚动该消息时跟踪当前标题，并直接跳转到任意小节。点击 **Minimize Table of Contents** 或按 `Escape` 可再次折叠面板。

## 使用滚动轨道跳转 {#jump-with-the-scroll-rail}

滚动轨道（scroll rail）是聊天的右边缘，在聊天长度超过 tile 时可用。聊天没有滚动时，LeapMux 会隐藏滚动轨道。滚动聊天或将指针移到右边缘时，它就会显示。滚动轨道用小标记呈现整个聊天：

| 标记 | 含义 |
| --- | --- |
| 右侧的方块（青绿色） | 您的提示词和回答。 |
| 左侧的方块 | 已完成（绿色）、已中断（琥珀色）或已失败（红色）的轮次，以及智能体的错误（红色）。 |
| 中间的阴影 | 其他事件，例如子智能体的报告和失败的步骤。 |
| 短线 | 新的一天从此处开始。 |
| 带圆点的青绿色线 | 您上次停止阅读的位置。 |
| 灰色块 | 聊天中当前显示在屏幕上的部分。 |

{{< screenshot src="transcript-scroll-rail-lens" alt="右边缘带有标记的长聊天，指针旁边的列表显示两条提示词和两个已完成的轮次及其时间" caption="指针附近的标记点列表会在滚动轨道旁边打开。" >}}

使用鼠标时：

1. 将指针移到聊天的右边缘。滚动轨道随即出现，并有一个列表显示指针附近的标记点。
2. 点击列表中的某一行即可跳转到该位置。指针位于列表上时，滚轮每次移动一行。

在触摸屏上，或按住鼠标按键时：

1. 在触摸屏上，稍微滚动聊天。滚动轨道随即显示约 1 秒。
2. 按住滚动轨道，然后向上或向下移动。此时聊天还不会滚动。
3. 当许多标记点靠得很近时，请横向移动，远离滚动轨道。列表随即显示 **Fine steps**，此后每次移动的步幅会变小。
4. 松开即可跳转到选中的行。如需留在原处，请在 **Stay here** 上松开。

拖动灰色块可以像普通滚动条一样滚动。

## 从上次停止阅读的位置继续 {#continue-where-you-stopped-reading}

LeapMux 会记住您在每个智能体标签页中读到的位置。如果您在 10 分钟或更长时间后返回，并且有新消息到达，顶栏会显示 **New since** 和时间。点击它即可跳转到第一条新消息。旁边的 **×** 用于移除该标记。

{{< screenshot src="transcript-read-position" alt="聊天的顶栏中有一个显示 New since 和时间的按钮，滚动轨道上有一条青绿色线，第一条新提示词上方有一条带有相同文本的分隔线" caption="顶栏、聊天和滚动轨道上显示相同的标记。" >}}

在聊天和大纲中，会有一条带有相同文本的线将旧消息与新消息分隔开。已归档的工作空间不显示这些标记。

## 使用命令行 {#use-the-command-line}

[`leapmux agent landmarks`](/docs/reference/commands/agents/#leapmux-agent-landmarks) 列出相同的标记点，供脚本使用。[`leapmux agent search`](/docs/reference/commands/agents/#leapmux-agent-search) 搜索聊天的文本。

## 相关页面 {#related}

- [与智能体聊天](/docs/agents/chat/)：聊天中的工具调用、图片和子智能体。
- [Artifact](/docs/workspace/artifacts/)：从已保存的 artifact 回到对应的消息。
- [需要您处理的标签页](/docs/workspace/attention/)：找到任意工作空间中正在等待的智能体。
