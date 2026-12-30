---
title: "LeapMux 是什么"
description: "LeapMux 在您自己的电脑上并排运行多个编程智能体。了解它能做什么、不是什么，以及开始使用前需要准备什么。"
type: docs
weight: 1
source_blob: b73b3fd866497ae93b4ca695c54ba916e0e5a9e3
---

LeapMux 在您自己的电脑上并排运行多个编程智能体。您可以在一个窗口中操作所有智能体，这个窗口可以是桌面应用，也可以是网页浏览器。

{{< screenshot src="hero-workspace" alt="LeapMux 窗口：左侧是工作空间列表，中间是智能体的聊天和差异，差异下方是终端，右侧是已更改的文件" caption="一个工作空间，其中包含多个智能体、差异、终端和已更改的文件" >}}

## LeapMux 要解决的问题 {#the-problem-that-it-solves}

在终端中使用一个编程智能体时，一切都很顺利。使用三四个智能体时，它们会覆盖彼此的文件，您也会忘记哪个终端对应哪个分支，还会错过正在等待您回答的智能体。重启之后，您又要重新设置一切。

## 提供的功能 {#what-you-get}

- **{{< agent-provider-count >}} 种智能体使用同一个界面：**\ Claude Code、Codex、OpenCode 和[其他支持的智能体](/agents/)共用同一种聊天界面，差异、提问和审批都显示在相同的位置。
- **每个智能体都有自己的文件夹和分支：**\ LeapMux 可以在 git worktree 中启动每个智能体。worktree 是同一仓库的另一个文件夹。
- **工具就在聊天旁边：**\ 终端、差异、浏览器标签页和已保存的报告都在 tile 中打开，您可以自行排列这些 tile。
- **工作可以恢复：**\ 重启之后，标签页、布局和对话都还在。
- **在一个窗口中使用所有机器：**\ 智能体也可以在服务器或另一台电脑上运行，您可以用手机回复它。您与智能体之间的通信采用端到端加密。
- **自动化与命令行：**\ 使用[自动化](/docs/automations/)按计划或在检查失败时启动智能体，或使用 `leapmux` 命令从脚本和 CI 中驱动智能体。

## LeapMux 不是什么 {#what-leapmux-is-not}

- **不是 AI 模型，也不是订阅服务：**\ LeapMux 运行您已经安装并登录的智能体，使用的是您自己的订阅和 API 密钥。
- **不是云服务：**\ LeapMux 将您的代码和聊天保留在您自己的电脑上，并且不发送任何遥测数据。您的智能体仍会与其模型提供方通信，这与在终端中使用时相同。
- **不是共享编辑器：**\ 一个团队可以使用同一台 LeapMux 服务器，但每个人只能看到自己的工作空间。
- **不是沙盒：**\ 智能体对您电脑的访问权限与它在终端中的权限相同。worktree 将两个智能体的文件分开，但不会限制智能体的访问范围。

## 使用须知 {#what-to-expect}

- 智能体工作期间，运行它的电脑必须保持唤醒状态。
- 如需为每个智能体提供单独的 worktree，必须安装 Git。没有 Git 时，智能体仍然可以在任何文件夹中工作。
- LeapMux 是预发布软件。命令和设置可能会随版本变化。

## 让编程智能体完成设置 {#let-your-coding-agent-set-it-up}

如果终端中已经有可用的编程智能体，它可以为您设置 LeapMux。请将以下提示词发送给它：

{{< copy-prompt label="让编程智能体设置 LeapMux" >}}
阅读 https://leapmux.dev/agent-guide.md ，帮助我为这台机器选择合适的 LeapMux 部署方式，安装 LeapMux，并启动我的第一个并行编程智能体会话。
{{< /copy-prompt >}}

## 后续步骤 {#next-steps}

- [快速入门](/docs/getting-started/quick-start/)：安装 LeapMux，大约 5 分钟即可让两个智能体运行起来。
- [从 tmux 或其他工具迁移](/docs/getting-started/migrating/)：了解您现在的日常操作在 LeapMux 中如何完成。
