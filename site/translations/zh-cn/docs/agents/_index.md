---
title: "智能体"
description: "在 LeapMux 中使用编程智能体：启动智能体、与其聊天、将消息加入队列、处理审批请求、重启或分叉智能体，以及查看其费用。"
type: docs
weight: 3
sidebar:
  open: false
source_blob: 38c0fcf488f4e4eb8fbda05614fd6d0da57c37a8
---

智能体标签页运行的是编程智能体（例如 Claude Code 或 Codex）本身的命令行程序。LeapMux 会显示它的对话、工具调用和提问。智能体使用您的机器上已有的安装和登录信息。

LeapMux 支持 {{< agent-provider-count >}} 种智能体。[智能体页面](/agents/)介绍如何设置每种智能体，以及哪些功能适用于它。

{{< cards >}}
  {{< card link="/docs/agents/start-an-agent/" title="启动智能体" icon="play" subtitle="选择文件夹、智能体和模型，然后发送第一条消息。" >}}
  {{< card link="/docs/agents/chat/" title="与智能体聊天" icon="chat" subtitle="发送文件、停止智能体、查看其工作过程，以及更改模型。" >}}
  {{< card link="/docs/agents/side-chats/" title="在侧边聊天中提问" icon="question-mark-circle" subtitle="就代码或回复提问，而对话保持不变。" >}}
  {{< card link="/docs/agents/input-queue/" title="消息排队、定时发送与引导智能体" icon="clock" subtitle="在智能体工作时发送消息，可以立即发送，也可以稍后发送。" >}}
  {{< card link="/docs/agents/permissions/" title="权限与审批" icon="shield-check" subtitle="了解智能体为什么会询问您，以及如何让它多问或少问。" >}}
  {{< card link="/docs/agents/restart-and-fork/" title="重启、恢复与分叉" icon="refresh" subtitle="加载新版本、继续旧会话，或尝试另一个方向。" >}}
  {{< card link="/docs/agents/transcript-navigation/" title="在长聊天中定位" icon="view-list" subtitle="跳转到某条提示词、某个错误或第一条新消息。" >}}
  {{< card link="/docs/agents/usage/" title="用量与限额" icon="chart-bar" subtitle="查看 token 用量、费用和各个套餐的限额。" >}}
  {{< card link="/docs/agents/hermes-gateway/" title="重启 Hermes 网关" icon="server" subtitle="重启运行 Hermes 标签页的服务。" >}}
{{< /cards >}}
