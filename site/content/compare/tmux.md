---
title: "LeapMux and tmux"
description: "Compare LeapMux with tmux for running coding agents: raw terminals against an agent-aware workspace, and when each one is the better choice."
weight: 1
---

`tmux` is a terminal multiplexer. It keeps shells alive on a machine, and many people run each coding agent in one of its panes. LeapMux is a workspace that is built for coding agents, with a chat view, diffs, and git worktrees.

The statements about `tmux` on this page describe what its documentation said on {{< compare-checked >}}.

## The main difference

`tmux` shows the raw terminal of each agent. It does not know that a pane holds an agent, so it cannot tell you which agent waits for you.

LeapMux speaks the native protocol of each agent. It therefore shows a chat, the diff of each edit, and each permission prompt, and it knows whether an agent works or waits.

## How the concepts map

{{< compare-table tool="tmux" >}}

## Choose tmux when

- You want one tool that almost every Unix machine already has, with no service to run.
- You work in a terminal over SSH, and you want nothing else.
- You run one or two agents, and their own terminal interface is enough.
- You need a tool that has been stable for many years. LeapMux is pre-release software.
- You need a permissive open-source license. LeapMux is source-available under FSL-1.1-ALv2.

## Choose LeapMux when

- You run three or more agents, and you lose track of which pane owns which branch.
- You want each agent in its own git worktree without a script.
- You want to read diffs and answer permission prompts in one interface for every agent.
- Your agents run on a machine behind NAT, and you do not want to open an SSH port.
- You want to reach your agents from a browser, including the browser of a phone.
- You want to script agents with commands that wait for a result and return JSON.

## Use both

A LeapMux terminal tab is a full pseudo-terminal, so you can start `tmux` inside it. You can keep a `tmux` session for long shell jobs and run your agents as LeapMux tabs.

## Move from tmux

1. Let LeapMux create your worktrees. Pick **Create new worktree** in the **Agent launcher** in place of `git worktree add`.
2. Resume a conversation that you started in `tmux`. Open the **Agent launcher**, pick the same directory and agent, and select the conversation under **Resume an existing session**.
3. Replace `tmux send-keys` scripts with `leapmux` commands such as `leapmux agent send --wait`.

See [Migrating to LeapMux](/docs/recipes/migrating/) for each step in detail.
