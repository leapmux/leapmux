---
title: "LeapMux and cmux"
description: "Compare LeapMux with cmux, the native macOS terminal for coding agents: what each one adds, and when each one is the better choice."
weight: 4
---

cmux is a native macOS terminal for coding agents. It is built on the terminal engine of Ghostty, and it adds vertical tabs, notifications, split panes, and an embedded browser. LeapMux does a similar job with a different shape: it is a server and a web interface first, and it runs on macOS, Linux, and Windows.

The statements about cmux on this page describe what its site, its documentation, and its repository said on {{< compare-checked >}}.

## The main difference

cmux is a terminal. Each agent runs in it as it runs in any terminal, and cmux adds workspaces, notification rings, and a CLI around it. It calls itself a primitive and not a solution: it has no built-in git worktrees, and you script your own workflow.

LeapMux speaks the native protocol of each agent. It shows one chat interface with the diff of each edit and each permission prompt, and it creates a git worktree for a tab when you ask for one. The machines that run agents can be anywhere, and the same interface runs in the desktop app and in any browser.

## How the concepts map

{{< compare-table tool="cmux" >}}

## Choose cmux when

- You work on a Mac, and you want a native app. cmux is built with Swift and AppKit, and not with a web runtime.
- You want each agent in its own terminal interface, unchanged, for any agent that runs in a terminal.
- You want a ring on each pane that needs attention, and a shortcut that jumps to the newest unread one.
- You want an embedded browser that your agents can drive, with your existing logins.
- You want the vendor to host the machines that run your agents. cmux sells Cloud VMs, and LeapMux hosts nothing.

## Choose LeapMux when

- You work on Linux or Windows, or you want the full interface in a browser. The cmux app runs on macOS only. cmux TUI, a separate terminal multiplexer, also runs on Linux and Windows.
- You want one chat interface for {{< agent-provider-count >}} agents, with diffs and permission prompts, and a support matrix that an automated test suite produces.
- You want each agent in its own git worktree without a script.
- Your agents run on machines that you own, behind NAT, and you want to reach them through a relay that you host and that cannot read your traffic.
- You want several people on one relay server, each with private workspaces and their own sign-in.

## Use both

The `leapmux` command-line client also works outside LeapMux, after you sign in once. You can therefore keep cmux as your terminal on a Mac, and run `leapmux` commands in a cmux pane to start and control agents on your LeapMux machines. See the [CLI Guide](/docs/using/cli-guide/).

## Move from cmux

1. Let LeapMux create your worktrees. Pick **Create new worktree** in the **New agent** dialog in place of a custom command in `cmux.json`.
2. Resume a conversation that you started in cmux. Open **New agent...**, pick the same directory and agent, and select the conversation under **Resume an existing session**.
3. Replace `cmux send` scripts with `leapmux` commands such as `leapmux agent send --wait`.

See [Migrating to LeapMux](/docs/recipes/migrating/) for each step in detail.
