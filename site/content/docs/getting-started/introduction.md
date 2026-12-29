---
title: "What LeapMux Is"
description: "LeapMux runs many coding agents side by side on your own computers. Learn what it gives you, what it is not, and what you need before you start."
type: docs
weight: 1
---

LeapMux runs several coding agents side by side on computers that you own. You drive all of them from one window: the desktop app, or a web browser.

{{< screenshot src="hero-workspace" alt="The LeapMux window: a list of workspaces on the left, the chat of an agent and a diff in the middle, a terminal below the diff, and the changed files on the right" caption="One workspace with several agents, a diff, terminals, and the changed files." >}}

## The problem that it solves

One coding agent in a terminal works well. With three or four, the agents overwrite each other's files, and you forget which terminal belongs to which branch. You also miss the agent that waits for your answer. After a restart, you set up everything again.

## What you get

- **One interface for {{< agent-provider-count >}} agents:** Claude Code, Codex, OpenCode, and [the other supported agents](/agents/) share one chat, with diffs, questions, and approvals in the same places.
- **A folder and a branch for each agent:** LeapMux can start each agent in a git worktree, which is a second folder of the same repository.
- **Your tools beside the chat:** Terminals, diffs, browser tabs, and saved reports open in tiles that you arrange.
- **Work that comes back:** After a restart, your tabs, your layout, and your conversations are still there.
- **All your machines in one window:** An agent can also run on a server or on another computer, and you can answer it from your phone. The traffic between you and your agents is end-to-end encrypted.
- **Automations and command line:** Schedule agents or start them when a check fails with [Automations](/docs/automations/), or drive agents from scripts and CI with the `leapmux` command.

## What LeapMux is not

- **Not an AI model or a subscription:** LeapMux runs the agents that you installed and signed in to, with your own subscriptions and API keys.
- **Not a cloud service:** LeapMux keeps your code and your chats on your own computers, and it sends no telemetry. Your agents still talk to their model providers, as they do in a terminal.
- **Not a shared editor:** A team can use one LeapMux server, but each person sees only their own workspaces.
- **Not a sandbox:** An agent has the same access to your computer as it has in your terminal. A worktree separates the files of two agents, but it does not restrict them.

## What to expect

- The computer that runs an agent must stay awake while the agent works.
- You need Git to give each agent its own worktree. Without Git, an agent still works in any folder.
- LeapMux is pre-release software. Commands and settings can change from one version to the next.

## Let your coding agent set it up

If a coding agent already works in your terminal, it can set up LeapMux for you. Give it this prompt:

{{< copy-prompt label="Ask your coding agent to set up LeapMux" >}}
Read https://leapmux.dev/agent-guide.md and help me choose the right LeapMux setup mode for my machine, install it, and start my first parallel coding-agent session.
{{< /copy-prompt >}}

## Next steps

- [Quick Start](/docs/getting-started/quick-start/): install LeapMux and run two agents in about five minutes.
- [Move from tmux or Another Tool](/docs/getting-started/migrating/): find the LeapMux way to do what you do today.
