---
title: "LeapMux 与 Paseo"
description: "比较 LeapMux 与 Paseo（面向编程智能体的开源环境）：账户、中继服务器、SSH、智能体，以及各自更适合的情况。"
weight: 6
source_blob: e79b0caf241fb407aa574742f53db92066fa140a
---

Paseo 是一款面向编程智能体的开源开发环境。它的守护进程在存放代码的机器上运行，桌面应用、Web 应用、手机应用和命令行都连接到该守护进程。在这些页面介绍的工具中，Paseo 与 LeapMux 最为接近：两者都让智能体在您选择的机器上运行，并且都有承载端到端加密流量的中继服务器。

本页关于 Paseo 的说明，均依据其网站、文档和仓库截至 {{< compare-checked >}} 的内容。

## 主要区别 {#the-main-difference}

Paseo 将您的设备连接到一个或多个守护进程。一个守护进程可以包含多个账户，您还可以邀请队友并限制其权限。同一守护进程的所有账户共享其工作空间。独立程序 Paseo Hub 可以由 GitHub、Linear、Slack、Discord、定时计划和 webhook 触发，启动智能体。Paseo 还提供编辑器、差异评论、拉取请求、语音和插件。

在单台电脑上使用，或者连接可以通过 SSH 访问的机器时，LeapMux 都不需要单独的服务器。对于位于 NAT 之后的机器，或者需要多人使用时，您需要托管一台服务器。您的设备和运行智能体的机器都连接到该服务器，每个人各自登录并拥有私有的工作空间。LeapMux 有文件查看器，但没有编辑器，也没有插件。它提供在网页浏览器中同样可用的浏览器标签页、保存的报告和浮动窗口。

两款工具都不发送使用情况报告。

## 概念对照 {#how-the-concepts-map}

{{< compare-table tool="paseo" >}}

## 适合选择 Paseo 的情况 {#choose-paseo-when}

- 您需要更多种类的智能体可供选择。Paseo 内置 11 种智能体，提供至少包含 37 种 ACP 智能体的目录，并支持自定义提供方。LeapMux 支持 {{< agent-provider-count >}} 种智能体。
- 您需要支持语音输入和推送通知的 iOS 与 Android 原生应用。LeapMux 没有手机应用，但可以在手机浏览器中使用。
- 您希望无需托管任何服务即可远程访问。Paseo 官方运营着一台不需要账户的中继服务器。
- 您希望队友可以查看和使用相同的工作空间。LeapMux 的工作空间始终是私有的。
- 您希望智能体所在的窗口提供编辑器、差异评论和拉取请求功能。
- 您希望由 GitHub、Linear、Slack 或 Discord 触发智能体，或者需要插件或 TypeScript SDK。LeapMux 在您的机器上提供按计划和按检查触发的[自动化](/docs/automations/)，但没有 webhook 或聊天集成。
- 您希望创建新 worktree 时运行设置脚本，或者自动复制被 Git 忽略的文件，例如 `.env`。LeapMux 仅根据 Git 中的内容创建 worktree。
- 您需要开源许可证。Paseo 采用 Apache 2.0 许可证，LeapMux 则是[源码可用（source-available）](/docs/reference/legal/)。

## 适合选择 LeapMux 的情况 {#choose-leapmux-when}

- 您希望将自行托管的中继服务器作为访问 NAT 之后机器的常规方式。Paseo 也可以使用您托管的中继服务器，但其默认中继服务器由 Paseo 官方运营。新安装的 Paseo 默认不启用中继服务器。
- 您希望多人共用一台服务器，每个人拥有私有的工作空间和各自的登录方式，例如通行密钥或公司的登录系统。
- 您希望通过 SSH 添加机器，而无需事先在该机器上安装该工具。使用 SSH 时，Paseo 要求您已在该机器上安装并启动守护进程。
- 您希望在网页浏览器或手机上使用由您和智能体共同控制的浏览器标签页。Paseo 的浏览器标签页仅能在其桌面应用中使用。
- 您希望密钥交换也能抵御未来的量子计算机。LeapMux 使用混合后量子握手，Paseo 的中继服务器使用 X25519。详细信息请参阅[密码学](/docs/security/cryptography/)。
- 您希望在开始之前了解每个智能体可以使用哪些功能。[智能体功能矩阵](/docs/reference/agent-feature-matrix/)中的每个单元格都由一项已通过的端到端测试验证。

## 从 Paseo 迁移 {#move-from-paseo}

LeapMux 可以直接打开 Paseo 的 worktree，因为它们就是普通的 Git worktree。具体步骤请参阅[从 tmux 或其他工具迁移](/docs/getting-started/migrating/)。
