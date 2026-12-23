---
title: "LeapMux 与 T3 Code"
description: "比较 LeapMux 与 T3 Code（面向编程智能体的开源界面）：远程访问、加密、布局，以及各自更适合的情况。"
weight: 5
source_blob: a226f182c308a3330793bc584a0b74459abf23a0
---

T3 Code 是一款面向编程智能体的开源界面。T3 Code 服务器在存放代码的机器上运行，桌面应用、Web 应用和手机应用显示相同的对话串（thread）。LeapMux 的结构与之类似。主要区别在于从外部访问机器的方式：LeapMux 的中继服务器由您自行托管，经过中继服务器的流量采用端到端加密。

本页关于 T3 Code 的说明，均依据其网站、文档和仓库截至 {{< compare-checked >}} 的内容。

## 主要区别 {#the-main-difference}

T3 Code 围绕“一次专注一个对话”设计。每项任务都是一个对话串，一个对话串可以有自己的 Git worktree、终端、浏览器，以及由它产生的拉取请求。如需从其他设备访问，可以使用 T3 Code 提供的 T3 Connect。这项由其厂商运营的服务需要账户，并使用 Cloudflare 隧道。T3 Connect 的文档说明了每段网络连接的加密方式，但没有说明从您的设备到您的机器之间的加密。不使用 T3 Connect 时，T3 Code 可以通过局域网、Tailscale 或 SSH 工作。

LeapMux 围绕“在一个屏幕上使用多个智能体”设计。标签页通过拆分的 tile、网格和浮动窗口共享窗口空间。在单台电脑上使用时，它不需要单独的服务器。如需从外部访问，您需要托管一台中继服务器，每台机器会主动向外连接到该服务器。您的应用与机器会通过中继服务器建立端到端加密的通道。[信任模型](/docs/security/trust-model/)说明了中继服务器仍能看到哪些内容。

两款工具都会为您设置 SSH 主机，并且都会将浏览器标签页从智能体所在的机器流式传输到您的设备。

## 概念对照 {#how-the-concepts-map}

{{< compare-table tool="t3-code" >}}

## 适合选择 T3 Code 的情况 {#choose-t3-code-when}

- 您需要 iOS 与 Android 原生应用，并在智能体完成工作或需要您回答时收到提醒。LeapMux 没有手机应用，但可以在手机浏览器中使用。
- 您希望无需托管任何服务即可远程访问。T3 Connect 需要账户，最多可免费用于三台机器。
- 您希望在运行智能体的同一个应用中审查和合并拉取请求，并管理 issue。
- 您需要 LeapMux 不支持的智能体。T3 Code 内置 9 种智能体，还可以运行 ACP 注册表中的智能体。LeapMux 支持 {{< agent-provider-count >}} 种智能体。
- 您希望在对话中途更换智能体，例如从 Claude 换成 Codex。在 LeapMux 中，每个标签页的智能体保持不变，您需要将工作移交给新的标签页。
- 您希望将对话连同其未提交的更改一起移到另一台机器。
- 您希望为新 worktree 运行设置脚本。LeapMux 仅根据 Git 中的内容创建 worktree。
- 您开发移动应用，并希望在对话旁边显示设备模拟器。
- 您需要开源许可证。T3 Code 采用 MIT 许可证，LeapMux 则是[源码可用（source-available）](/docs/reference/legal/)。

## 适合选择 LeapMux 的情况 {#choose-leapmux-when}

- 智能体运行在位于 NAT 之后的机器上，而您希望自行托管中继服务器，并在您的应用与该机器之间使用端到端加密。使用 T3 Code 时，则需要其厂商的 T3 Connect 服务，或者 Tailscale 等 VPN。
- 您希望在一个屏幕上使用多个智能体，既可以并排显示，也可以放在浮动窗口中。
- 您希望多人共用一台服务器，每个人各自登录并拥有私有的 workspace。T3 Code 可以将一个对话串分享给访客，访客无需账户。这是一项实验性功能，链接的有效期为 24 小时。
- 您希望新智能体启用审批。T3 Code 中的新对话串以完全访问权限启动，可以通过一项设置更改。LeapMux 从不自行关闭审批，但[少数智能体](/docs/agents/permissions/#what-a-new-agent-can-do)（例如 Pi）从不请求审批。
- 您不希望发送使用情况报告。T3 Code 会发送使用事件，除非您关闭此功能；LeapMux 不发送任何报告。
- 您希望在开始之前了解每个智能体可以使用哪些功能。[智能体功能矩阵](/docs/reference/agent-feature-matrix/)中的每个单元格都由一项已通过的端到端测试验证。

## 从 T3 Code 迁移 {#move-from-t3-code}

LeapMux 可以直接打开 T3 Code 的 worktree，因为它们就是普通的 Git worktree。具体步骤请参阅[从 tmux 或其他工具迁移](/docs/getting-started/migrating/)。
