---
title: "LeapMux 与 cmux"
description: "比较 LeapMux 与 cmux（集终端、智能体聊天和浏览器标签页于一体的原生 Mac 应用）：平台、远程机器，以及各自更适合的情况。"
weight: 4
source_blob: 11ed6bd1b454d5497b9892908938709ee372de9a
---

cmux 是一款原生 Mac 应用，集终端、智能体聊天和 Chromium 浏览器标签页于一体。LeapMux 以另一种方式完成类似的工作：它是带有 Web 界面的服务器，可以在 macOS、Linux 和 Windows 上运行。

本页介绍的是 cmux NEXT，即 cmux.com 作为主要下载项提供的版本。该版本处于预览阶段，每天都在变化。旧版本是 cmux classic，在若干方面有所不同。关于 cmux 的说明，均依据其网站、文档和仓库截至 {{< compare-checked >}} 的内容。

## 主要区别 {#the-main-difference}

cmux 将所有功能集中在 Mac 上的一个应用中。任何智能体都可以在各自的终端中运行。支持 Agent Client Protocol（ACP）的智能体还能以聊天形式运行，并显示工具调用和差异。cmux 会用一圈边框标出每个需要关注的窗格。名为 Chief 的助手可以启动智能体并监视其运行。

LeapMux 将界面与机器分开。桌面应用和任何浏览器中运行的都是同一个界面。智能体可以在您的电脑上、SSH 主机上，或者位于 NAT 之后的机器上运行；其中，NAT 之后的机器会主动向外连接到您托管的中继服务器。LeapMux 为其支持的每个智能体提供统一的聊天界面。

两款工具都可以创建 Git worktree、通过 SSH 设置远程机器，并显示智能体可以控制的浏览器标签页。在这两款工具中，关闭窗口后，智能体都可以继续运行。

## 概念对照 {#how-the-concepts-map}

{{< compare-table tool="cmux" >}}

## 适合选择 cmux 的情况 {#choose-cmux-when}

- 您使用 Mac 工作，并希望使用原生应用。cmux 使用 Swift 编写，核心部分采用 Rust，并会读取您的 Ghostty 配置。
- 您希望 Mac 上的浏览器标签页支持 Chrome 扩展程序，并带有您自己的 Chrome 中的 cookie。LeapMux 在智能体所在的机器上运行浏览器，并且不会导入 cookie。
- 您希望一眼看出哪个窗格需要处理。cmux 会用一圈边框标出该窗格。LeapMux 会在标签页上显示圆点，并在左侧边栏中列出等待您处理的标签页。
- 您希望由厂商托管运行智能体的机器。cmux 销售云端机器，而 LeapMux 不提供任何托管服务。
- 您需要 iPhone 应用。cmux 的应用处于 Beta 阶段。LeapMux 没有手机应用，但可以在手机浏览器中使用。
- 您需要开源许可证。cmux 应用采用 GPL 3.0 或更高版本。LeapMux 则是[源码可用（source-available）](/docs/reference/legal/)。

## 适合选择 LeapMux 的情况 {#choose-leapmux-when}

- 您使用 Linux 或 Windows 工作，或者希望在浏览器中使用完整界面。cmux 应用需要 Mac。终端程序 `cmux-tui` 可以在 macOS 和 Linux 上运行，并带有 Web 界面。cmux 的网站还列出了 Windows，但我们没有找到 Windows 版本。
- 智能体运行在位于 NAT 之后的机器上，而您希望通过自己托管的中继服务器从任何浏览器访问该机器。cmux 应用通过 SSH 或 Tailscale 访问您的机器。独立程序 `cmux-tui` 还可以使用 Iroh，或者由您自行构建和托管的加密中继服务器。
- 您希望无需商业许可证即可托管所有服务器组件。cmux 的大部分服务器软件采用 BUSL 1.1，用于生产环境时必须取得商业许可证，自行托管时也不例外。LeapMux 允许在公司内部使用。
- 您希望多人共用一台服务器，每个人各自登录并拥有私有的 workspace。
- 您希望新智能体启用审批。cmux 中的新聊天以完全访问权限启动，可以通过一项设置更改。LeapMux 从不自行关闭审批，但[少数智能体](/docs/agents/permissions/#what-a-new-agent-can-do)（例如 Pi）从不请求审批。
- 您希望在开始之前了解 {{< agent-provider-count >}} 种受支持的智能体各自可以使用哪些功能。[智能体功能矩阵](/docs/reference/agent-feature-matrix/)中的每个单元格都由一项已通过的端到端测试验证。

## 同时使用两者 {#use-both}

继续将 cmux 用作终端，并在 cmux 窗格中使用 `leapmux` 命令，启动和控制 LeapMux 机器上的智能体。该命令可以在任何终端中使用。[使用命令行](/docs/cli/cli-guide/)介绍了如何安装该命令并登录。

## 从 cmux 迁移 {#move-from-cmux}

LeapMux 可以直接打开 cmux 的 worktree，因为它们就是普通的 Git worktree。具体步骤请参阅[从 tmux 或其他工具迁移](/docs/getting-started/migrating/)。
