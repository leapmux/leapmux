---
title: "Agent Feature Matrix"
description: "Compare the coding agents of LeapMux in one table: which features work with each agent, which do not, and the command that LeapMux looks for to find it."
type: docs
weight: 3
llms_full: false
---

This page shows which features of LeapMux work with each coding agent. LeapMux runs {{< agent-provider-count >}} coding agents, and every one has a chat and shows its tool calls while it works.

{{< agent-logos >}}

To see one agent only, open its page, such as [Claude Code](/agents/claude-code/) or [Codex](/agents/codex/). Each page has the setup steps, the permission mode of a new agent, and the limits of that agent. [Supported Agents](/agents/) lists all of them.

## How to read the matrix

- A symbol in each cell states whether the feature works. The legend above the first table explains the symbols.
- Click the name of a feature to read its definition below the tables.
- Click a `†` to read a note about that agent, or about that feature of the agent.

The maintainers of LeapMux state the support in each cell, and an automated end-to-end test backs it. A note gives the version of the agent when a limit belongs to that version.

## Feature matrix

{{< matrix >}}

## Commands that LeapMux looks for

{{< tip-of-the-day >}}
Missing an agent in the launcher? Open a new terminal on the machine that runs your agents and type its command. LeapMux lists an agent when that command works there.
{{< /tip-of-the-day >}}

LeapMux lists an agent in the launcher when the machine that runs your agents has one of these commands. Each agent links to its page.

{{< agent-commands >}}

LeapMux looks for the command through your login shell, so a command from your shell profile counts. When an agent does not appear, see [Fix Agent and Terminal Problems](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher).
