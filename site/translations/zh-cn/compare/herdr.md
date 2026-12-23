---
title: "LeapMux 与 Herdr"
description: "比较 LeapMux 与 Herdr（面向编程智能体的开源应用和复用器）：聊天还是终端，中继服务器还是 SSH，以及各自更适合的情况。"
weight: 3
source_blob: 136d56d0c3b2e8554c47a2eb33e291105f50d33e
---

Herdr 是一组开源程序，面向在终端中运行的编程智能体。Herdr 应用是原生桌面应用。Herdr TUI 是一款更早的独立程序，在终端内运行。LeapMux 以另一种方式完成类似的工作：它使用每个智能体自己的协议，并通过您托管的中继服务器访问位于 NAT 之后的机器。

本页关于 Herdr 的说明，均依据其网站、文档和仓库截至 {{< compare-checked >}} 的内容。

## 主要区别 {#the-main-difference}

Herdr 在真实的终端中运行每个智能体，并原样保留智能体的界面。它通过 SSH 访问其他机器，既不需要账户，也不需要中继服务器。智能体可以改写 Herdr 应用的布局、面板和菜单。

LeapMux 为每个智能体提供统一的聊天界面，其中包含每次编辑的差异，以及智能体的审批请求（如果该智能体支持）。它同样可以通过 SSH 连接其他机器，无需账户。如果机器位于 NAT 之后，则由该机器主动向外连接到您托管的中继服务器。经过中继服务器的流量采用端到端加密，[信任模型](/docs/security/trust-model/)说明了中继服务器仍能看到哪些内容。

两款工具都会为您设置 SSH 主机，并且在您的电脑睡眠时，都能让智能体在该主机上继续运行。

## 概念对照 {#how-the-concepts-map}

{{< compare-table tool="herdr" >}}

## 适合选择 Herdr 的情况 {#choose-herdr-when}

- 您希望每个智能体都使用自己的终端界面，不做任何改动。
- 您需要适用于 iPhone、iPad 或 Android 的应用，其中有需要您处理的智能体列表，并支持语音听写。LeapMux 没有手机应用，但可以在手机浏览器中使用。
- 您希望手机通过 SSH 直接连接每台机器，中间不经过任何服务器。手机需要通过 LeapMux 服务器的网址访问 LeapMux。
- 您希望改动客户端本身：可以让智能体编写布局和 mod，也可以使用 Herdr TUI 的插件。
- 您需要开源许可证。Herdr 采用 Apache 2.0 许可证，LeapMux 则是[源码可用（source-available）](/docs/reference/legal/)。

## 适合选择 LeapMux 的情况 {#choose-leapmux-when}

- 您希望通过统一的聊天界面使用 {{< agent-provider-count >}} 种智能体，还可以引用差异中的内容并发送给智能体。
- 智能体运行在位于 NAT 之后的机器上，而您不希望在该机器上开放 SSH 端口。
- 您希望在浏览器中使用完整界面，无需在面前的电脑上安装任何软件。
- 您希望多人共用一台服务器，每个人各自登录并拥有私有的 workspace。
- 您需要由您和智能体共同控制的浏览器标签页，以及作为 [artifact](/docs/workspace/artifacts/) 保留下来的报告。
- 您希望在脚本中要求智能体的回复符合 JSON schema。两款工具都有可以等待智能体并输出 JSON 的命令。
- 您不希望发送使用情况报告。Herdr 应用每天会发送一份匿名报告，除非您关闭此功能；LeapMux 不发送任何报告。

## 从 Herdr 迁移 {#move-from-herdr}

LeapMux 可以直接打开 Herdr 的 worktree，因为它们就是普通的 Git worktree。具体步骤请参阅[从 tmux 或其他工具迁移](/docs/getting-started/migrating/)。
