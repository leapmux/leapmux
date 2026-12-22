---
title: "LeapMux and tmux"
description: "Compare LeapMux with tmux for coding agents: a workspace with chats, diffs, and worktrees, or plain terminals, and when each one is the better choice."
weight: 1
---

`tmux` is a terminal multiplexer. It keeps shells alive on a machine, and many people run each coding agent in one of its panes. LeapMux is a workspace for coding agents, with a chat for each agent, diffs, and Git worktrees.

The statements about `tmux` on this page describe what its manual and its repository said on {{< compare-checked >}}.

## The main difference

`tmux` shows the terminal of each program and does not know what the program is. It can mark a window that rings the bell. The development version can also show a state such as `blocked`, when the agent reports it through the OSC 7501 protocol.

LeapMux speaks the native protocol of each agent. It therefore shows a chat, the diff of each edit, and the approval prompts of the agents that have them. It knows whether an agent works or waits for you, and it lists the agents that wait.

## How the concepts map

{{< compare-table tool="tmux" >}}

For the daily keys and commands, see [Your daily tmux tasks](/docs/getting-started/migrating/#your-daily-tmux-tasks).

## Choose tmux when

- You want a small tool that almost every Unix machine can install, with no app and no web page.
- You work in a terminal over SSH, and you want nothing else.
- You run one or two agents, and their own terminal interface is enough.
- You need a tool that has been stable for many years. LeapMux is pre-release software.
- You need a permissive open-source license. `tmux` uses the ISC license, and LeapMux is [source-available](/docs/reference/legal/).

## Choose LeapMux when

- You run several agents, and you lose track of which one waits for you.
- You want LeapMux to create a Git worktree for each agent, and to warn you before it deletes uncommitted work.
- You want to read diffs in one interface for every agent, and to quote lines of a diff to the agent.
- Your agents run on a machine behind NAT, and you do not want to open an SSH port.
- You want to reach your agents from a browser, also on a phone.
- You want scripts that wait for an agent and read its reply as JSON, and not from the screen.

## Use both

You can start `tmux` in a LeapMux terminal tab, because the tab is a full terminal. Keep a `tmux` session for long shell jobs, and run your agents as LeapMux tabs.

## Move from tmux

[Move from tmux or Another Tool](/docs/getting-started/migrating/) has the steps. You can continue a conversation that you started with an agent in `tmux`.
