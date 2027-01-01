---
title: "Agents"
description: "Work with coding agents in LeapMux: start one, chat with it, queue messages, answer its approval prompts, restart or fork it, and read its costs."
type: docs
weight: 3
sidebar:
  open: false
---

An agent tab runs the real command-line program of a coding agent, such as Claude Code or Codex. LeapMux shows its conversation, its tool calls, and its questions. The agent uses the installation and the sign-in that it already has on your machine.

LeapMux supports {{< agent-provider-count >}} agents. The [agent pages](/agents/) show how to set up each one and what works with it.

{{< cards >}}
  {{< card link="/docs/agents/start-an-agent/" title="Start an Agent" icon="play" subtitle="Choose the folder, the agent, and the model, and send the first message." >}}
  {{< card link="/docs/agents/chat/" title="Chat with an Agent" icon="chat" subtitle="Send files, stop the agent, read its work, and change its model." >}}
  {{< card link="/docs/agents/side-chats/" title="Ask in a Side Chat" icon="question-mark-circle" subtitle="Ask about code or a reply, and keep the conversation as it is." >}}
  {{< card link="/docs/agents/input-queue/" title="Queue, Schedule, and Steer Messages" icon="clock" subtitle="Send messages while the agent works, now or later." >}}
  {{< card link="/docs/agents/permissions/" title="Permissions and Approvals" icon="shield-check" subtitle="Learn why an agent asks you, and make it ask more or less." >}}
  {{< card link="/docs/agents/restart-and-fork/" title="Restart, Resume, and Fork" icon="refresh" subtitle="Load a new version, continue an old session, or try another direction." >}}
  {{< card link="/docs/agents/transcript-navigation/" title="Find a Place in a Long Chat" icon="view-list" subtitle="Jump to a prompt, an error, or the first new message." >}}
  {{< card link="/docs/agents/usage/" title="Usage and Limits" icon="chart-bar" subtitle="See your tokens, your costs, and the limits of your plans." >}}
  {{< card link="/docs/agents/hermes-gateway/" title="Restart the Hermes Gateway" icon="server" subtitle="Restart the service that runs your Hermes tabs." >}}
{{< /cards >}}
