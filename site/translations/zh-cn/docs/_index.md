---
title: "文档"
description: "使用 LeapMux 运行您的第一批编程智能体，然后查找下一项任务所需的页面：添加机器、使用命令行、为团队设置服务器，或解决问题。"
type: docs
weight: 1
toc: false
source_blob: 56233ac8a270b0610918e8db41432e59fecedd96
---

LeapMux 在您自己的电脑上并排运行多个编程智能体，并在桌面应用或网页浏览器中显示它们。如果您是初次使用，请从这里开始：

{{< cards cols="1" >}}
  {{< card link="/docs/getting-started/quick-start/" title="在这台电脑上运行两个智能体" icon="sparkles" subtitle="安装 LeapMux，在同一个仓库中为两个智能体各分配一项任务，然后审查结果。大约需要 5 分钟。" >}}
{{< /cards >}}

## 从任务开始 {#start-from-your-task}

{{< cards >}}
  {{< card link="/docs/getting-started/choose-a-setup/#more-machines" title="添加另一台机器" icon="server" subtitle="在服务器或第二台电脑上运行智能体，支持通过 SSH 连接，也支持位于防火墙之后的机器。" >}}
  {{< card link="/docs/machines/phone-and-other-devices/" title="使用手机或平板电脑" icon="device-mobile" subtitle="在另一台设备的浏览器中打开同一批智能体。" >}}
  {{< card link="/docs/getting-started/migrating/" title="从 tmux 或其他工具迁移" icon="switch-horizontal" subtitle="了解您现在的日常操作在 LeapMux 中如何完成。" >}}
  {{< card link="/docs/cli/cli-guide/" title="使用命令行" icon="terminal" subtitle="通过脚本启动智能体、等待它们完成并读取其回复。" >}}
  {{< card link="/docs/guides/host-a-hub/" title="为团队托管 LeapMux" icon="users" subtitle="设置一台使用 HTTPS 的服务器，并为每个人提供一个账户。" >}}
  {{< card link="/docs/troubleshooting/" title="解决问题" icon="question-mark-circle" subtitle="根据屏幕上显示的内容，了解首先要检查什么。" >}}
{{< /cards >}}

## 所有章节 {#all-sections}

- [开始使用](/docs/getting-started/)：安装 LeapMux，运行第一批智能体，并选择部署方式。
- [指南](/docs/guides/)：从头到尾完成一项任务，例如审查或 CI 作业。
- [智能体](/docs/agents/)：启动智能体、聊天、回答其问题，并跟踪用量。
- [Workspace](/docs/workspace/)：排列标签页和 tile，并使用 worktree、文件、终端和浏览器标签页。
- [机器与设备](/docs/machines/)：添加机器，并了解哪些内容会继续运行。
- [偏好设置与账户](/docs/preferences/)：更改设置、快捷键和登录方式。
- [命令行与技能](/docs/cli/)：使用 `leapmux` 命令，并教会您的智能体使用它。
- [自托管](/docs/self-hosting/)：在服务器上运行 LeapMux，供其他人使用。
- [安全](/docs/security/)：了解加密保护哪些内容，以及不保护哪些内容。
- [故障排查](/docs/troubleshooting/)：查找问题的原因。
- [参考](/docs/reference/)：查找命令、智能体功能或术语。

编程智能体可以读取本文档的 Markdown 版本。请向其提供 [llms.txt](/llms.txt)，该文件列出了所有页面。
