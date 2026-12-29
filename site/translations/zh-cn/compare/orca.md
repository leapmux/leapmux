---
title: "LeapMux 与 Orca"
description: "比较 LeapMux 与 Orca（并行运行编程智能体的开源桌面应用）：远程机器、智能体、中继服务器，以及各自更适合的情况。"
weight: 2
source_blob: d7e9bab88d689f649e172200c66b512462d342c6
---

Orca 是一款开源桌面应用，可以并排运行多个编程智能体，每个智能体都在各自的 Git worktree 中工作。LeapMux 完成的是同样的工作。主要区别在于中继服务器：使用 LeapMux 时，中继服务器由您自行托管，它将位于 NAT 之后的机器连接到桌面应用和任何浏览器。

本页关于 Orca 的说明，均依据其网站、文档和仓库截至 {{< compare-checked >}} 的内容。

## 主要区别 {#the-main-difference}

Orca 将更多的开发工作集中到一个应用中。它提供代码编辑器、差异行批注、拉取请求、issue、插件，以及从聊天应用接收任务的机器人。它有手机应用，还有可以与您自己的 Orca 服务器配对的 Web 客户端。

LeapMux 更专注于智能体和机器本身。在单台电脑上使用时，它不需要单独的服务器。对于位于 NAT 之后的机器，您需要托管一台中继服务器，每台机器会主动向外连接到该服务器。屏幕与机器之间的流量采用端到端加密，并使用混合后量子握手。[信任模型](/docs/security/trust-model/)说明了中继服务器能看到什么、看不到什么。

两款工具都可以在您的电脑上运行智能体、通过 SSH 设置远程机器，并显示智能体可以控制的浏览器标签页。

## 概念对照 {#how-the-concepts-map}

{{< compare-table tool="orca" >}}

## 适合选择 Orca 的情况 {#choose-orca-when}

- 您需要更多种类的智能体可供选择。Orca 可以配置 42 种智能体，并为其中 20 种提供结构化聊天。LeapMux 支持 {{< agent-provider-count >}} 种智能体。
- 您需要支持推送通知和语音听写的 iOS 与 Android 应用。Orca 的应用处于 Beta 阶段。LeapMux 没有手机应用，但可以在手机浏览器中使用。
- 您需要能够接收任务的机器人，任务可以来自 Slack、Discord、Telegram、GitHub、Linear 或 webhook。LeapMux 提供按计划和按检查触发的[自动化](/docs/automations/)，但没有聊天集成或 webhook。
- 您希望同一个应用提供编辑器、差异行批注、拉取请求功能或插件。
- 您希望创建新 worktree 时运行设置脚本，或者自动复制被 Git 忽略的文件，例如 `.env`。LeapMux 仅根据 Git 中的内容创建 worktree。
- 您需要开源许可证。Orca 采用 MIT 许可证，LeapMux 则是[源码可用（source-available）](/docs/reference/legal/)。
- 您需要已正式发布且拥有庞大社区的产品。LeapMux 是预发布软件。

## 适合选择 LeapMux 的情况 {#choose-leapmux-when}

- 智能体运行在位于 NAT 之后的机器上，而您希望不使用 VPN，就能从任何浏览器访问该机器。Orca 也有 Web 客户端，但它需要一条通往 Orca 服务器的网络路径，例如 Tailscale。
- 您希望自行托管中继服务器。Orca 也有端到端加密的中继服务器，但由 Orca 官方运营，需要 Orca 账户，并且只有手机应用会使用它。
- 智能体运行在 SSH 主机上，而您希望在那里使用与自己电脑上相同的聊天界面。在 Orca 中，SSH 主机上的聊天是智能体终端的视图，而不是结构化聊天。
- 您希望新智能体启用审批。Orca 启动大多数智能体时不启用审批请求，可以通过一项设置更改。LeapMux 从不自行关闭审批，但[少数智能体](/docs/agents/permissions/#what-a-new-agent-can-do)（例如 Pi）从不请求审批。
- 您希望多人共用一台服务器，每个人各自登录并拥有私有的工作空间。
- 您不希望发送使用情况报告。Orca 会发送产品使用事件，除非您关闭此功能；LeapMux 不发送任何报告。
- 您希望在开始之前了解每个智能体可以使用哪些功能。[智能体功能矩阵](/docs/reference/agent-feature-matrix/)中的每个单元格都由一项已通过的端到端测试验证。

## 从 Orca 迁移 {#move-from-orca}

LeapMux 可以直接打开 Orca 的 worktree，因为它们就是普通的 Git worktree。具体步骤请参阅[从 tmux 或其他工具迁移](/docs/getting-started/migrating/)。
