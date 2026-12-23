---
title: "对比"
description: "LeapMux 与 tmux、Orca、Herdr、cmux、T3 Code 和 Paseo 的对比：每款工具是什么、可以运行多少种智能体，以及在什么情况下更适合选择它。"
breadcrumbs: false
cascade:
  type: docs
source_blob: 324ea5122a03ff9993096acada021f8e87c87197
---

可以并行运行编程智能体的工具有多款，LeapMux 是其中之一。本部分将它与另外六款进行对比。每个页面都会说明在什么情况下更适合选择另一款工具。

{{< cards >}}
  {{< card link="/compare/tmux/" title="LeapMux 与 tmux" icon="terminal" subtitle="终端复用器，许多人在其中运行智能体。" >}}
  {{< card link="/compare/orca/" title="LeapMux 与 Orca" icon="view-grid" subtitle="开源桌面应用，在 Git worktree 中并行运行智能体。" >}}
  {{< card link="/compare/herdr/" title="LeapMux 与 Herdr" icon="collection" subtitle="开源应用和终端复用器，面向在终端中运行的智能体。" >}}
  {{< card link="/compare/cmux/" title="LeapMux 与 cmux" icon="desktop-computer" subtitle="原生 Mac 应用，集终端、智能体聊天和浏览器标签页于一体。" >}}
  {{< card link="/compare/t3-code/" title="LeapMux 与 T3 Code" icon="chat-alt-2" subtitle="开源的智能体界面，支持桌面、Web 和手机。" >}}
  {{< card link="/compare/paseo/" title="LeapMux 与 Paseo" icon="device-mobile" subtitle="开源的智能体环境，支持桌面、Web 和手机。" >}}
{{< /cards >}}

## 简要结论 {#the-short-answer}

如果智能体运行在您自己的机器上，其中一些机器位于 NAT 之后，并且您希望自行托管中继服务器，请选择 **LeapMux**。如果多人共用一台服务器，每个人各自登录并拥有私有的 workspace，也适合选择 LeapMux。

在以下情况下，更适合选择其他工具：

- **需要开源许可证。**\ 这六款工具的应用都采用开源许可证。LeapMux 则是源码可用（source-available）。
- **需要原生手机应用。**\ Orca、Herdr、cmux、T3 Code 和 Paseo 都有手机应用，其中 Orca 和 cmux 的应用处于 Beta 阶段。LeapMux 可以在手机浏览器中使用。
- **希望在智能体旁边内置拉取请求功能和编辑器。**\ Orca、T3 Code 和 Paseo 两者都有。LeapMux 两者都没有：拉取请求由智能体或 `gh` 创建。
- **希望为每个新 worktree 运行设置脚本。**\ Orca、T3 Code 和 Paseo 会运行这种脚本。Orca 和 Paseo 还会复制被 Git 忽略的文件，例如 `.env`。LeapMux 仅根据 Git 中的内容创建 worktree。
- **需要拥有庞大社区的成熟产品。**\ LeapMux 是预发布软件，并且经常变化。

## 支持的智能体种类 {#the-number-of-agents}

LeapMux 为 {{< agent-provider-count >}} 种智能体提供聊天视图，[智能体功能矩阵](/docs/reference/agent-feature-matrix/)中的每个单元格都由自动化端到端测试验证。其他任何命令行智能体都可以在终端标签页中运行。有些工具支持更多智能体：

- Orca 可以配置 42 种智能体，并为其中 20 种提供结构化聊天。
- Paseo 内置 11 种智能体，并提供一个目录，其中至少有 37 种支持 Agent Client Protocol（ACP）的智能体。
- T3 Code 内置 9 种智能体，并可以运行 ACP 注册表中的任何智能体。
- Herdr、cmux 和 `tmux` 可以在终端中运行任何智能体。Herdr 的终端应用会显示 27 种智能体的状态，cmux 则以聊天形式显示支持 ACP 的智能体。

## 各款工具简介 {#what-each-tool-is}

{{< compare-table >}}

关于其他工具的说明，均转述自它们各自的网站、文档和仓库截至 {{< compare-checked >}} 的内容。这些产品会不断变化，因此请在做出决定之前查看它们的网站。

## 后续步骤 {#next-steps}

- [快速入门](/docs/getting-started/quick-start/)：大约 5 分钟即可让两个智能体并排运行起来。
- [从 tmux 或其他工具迁移](/docs/getting-started/migrating/)：将现有工作一并迁移过来。
- [信任模型](/docs/security/trust-model/)：了解中继服务器能看到什么、看不到什么。
