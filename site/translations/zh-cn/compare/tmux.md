---
title: "LeapMux 与 tmux"
description: "从运行编程智能体的角度比较 LeapMux 与 tmux：带有聊天界面、差异视图和 worktree 的 workspace，还是纯终端，以及各自更适合的情况。"
weight: 1
source_blob: f1944155640dbb3441fe8fbc8124641e67c80365
---

`tmux` 是一款终端复用器。它让 shell 在机器上持续运行，许多人会在它的窗格中分别运行各个编程智能体。LeapMux 是面向编程智能体的 workspace，为每个智能体提供聊天界面，并支持差异查看和 Git worktree。

本页关于 `tmux` 的说明，均依据其手册和仓库截至 {{< compare-checked >}} 的内容。

## 主要区别 {#the-main-difference}

`tmux` 显示每个程序的终端，但并不知道该程序是什么。它可以标记响铃的窗口。如果智能体通过 OSC 7501 协议报告状态，开发版还可以显示 `blocked` 等状态。

LeapMux 使用每个智能体的原生协议。因此，它可以显示聊天界面、每次编辑的差异，以及智能体的审批请求（如果该智能体支持）。它知道智能体是在工作还是在等待您，并会列出正在等待的智能体。

## 概念对照 {#how-the-concepts-map}

{{< compare-table tool="tmux" >}}

有关日常使用的按键和命令，请参阅[日常 tmux 任务](/docs/getting-started/migrating/#your-daily-tmux-tasks)。

## 适合选择 tmux 的情况 {#choose-tmux-when}

- 您需要一款小巧的工具，几乎任何 Unix 机器都可以安装，不需要应用，也不需要网页。
- 您通过 SSH 在终端中工作，并且不需要其他任何功能。
- 您只运行一两个智能体，它们自己的终端界面已经足够。
- 您需要一款多年来一直稳定的工具。LeapMux 是预发布软件。
- 您需要宽松的开源许可证。`tmux` 采用 ISC 许可证，LeapMux 则是[源码可用（source-available）](/docs/reference/legal/)。

## 适合选择 LeapMux 的情况 {#choose-leapmux-when}

- 您运行多个智能体，却弄不清哪一个正在等待您。
- 您希望 LeapMux 为每个智能体创建 Git worktree，并在删除未提交的更改之前发出警告。
- 您希望在统一的界面中查看每个智能体产生的差异，还可以引用差异中的行并发送给智能体。
- 智能体运行在位于 NAT 之后的机器上，而您不希望开放 SSH 端口。
- 您希望通过浏览器访问智能体，在手机上也可以访问。
- 您希望脚本能够等待智能体，并以 JSON 格式读取其回复，而不是从屏幕上读取。

## 同时使用两者 {#use-both}

可以在 LeapMux 的终端标签页中启动 `tmux`，因为该标签页是一个完整的终端。使用 `tmux` 会话运行耗时较长的 shell 任务，并在 LeapMux 标签页中运行智能体。

## 从 tmux 迁移 {#move-from-tmux}

具体步骤请参阅[从 tmux 或其他工具迁移](/docs/getting-started/migrating/)。您在 `tmux` 中与智能体开始的对话可以继续进行。
