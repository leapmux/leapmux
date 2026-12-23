---
title: "智能体功能矩阵"
description: "在一张表格中对比 LeapMux 支持的编程智能体：每个智能体支持和不支持哪些功能，以及 LeapMux 通过哪个命令找到它。"
type: docs
weight: 3
llms_full: false
source_blob: 105dbbc500b5620ce576660348150ee8dfc22b0e
---

本页说明 LeapMux 的哪些功能适用于各个编程智能体。LeapMux 可以运行 {{< agent-provider-count >}} 种编程智能体，每一种都有聊天界面，并在工作时显示其工具调用。

{{< agent-logos >}}

如果只想查看某一个智能体，请打开它的页面，例如 [Claude Code](/agents/claude-code/) 或 [Codex](/agents/codex/)。每个页面都介绍设置步骤、新智能体的权限模式以及该智能体的限制。[支持的智能体](/agents/)列出了所有智能体。

## 如何阅读矩阵 {#how-to-read-the-matrix}

- 每个单元格中的符号表示该功能是否可用。第一张表格上方的图例说明了各个符号的含义。
- 点击功能的名称，即可阅读表格下方的定义。
- 点击 `†`，即可阅读有关该智能体或该智能体某项功能的说明。

每个单元格中的支持情况由 LeapMux 的维护者标注，并由自动化端到端测试验证。如果某项限制只存在于智能体的特定版本，说明会注明该版本。

## 功能矩阵 {#feature-matrix}

{{< matrix >}}

## LeapMux 查找的命令 {#commands-that-leapmux-looks-for}

如果运行智能体的机器上有以下某个命令，LeapMux 就会在 launcher 中列出对应的智能体。每个智能体都链接到各自的页面。

{{< agent-commands >}}

LeapMux 通过您的登录 shell 查找命令，因此在 shell 配置文件中设置的命令也有效。如果某个智能体没有出现，请参阅[解决智能体与终端问题](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher)。
