---
title: "LeapMux and cmux"
description: "Compare LeapMux with cmux, the native macOS terminal for coding agents: what each one adds, and when each one is the better choice."
weight: 4
---

cmux is a native macOS terminal for coding agents. It is built on the terminal engine of Ghostty, and it adds vertical tabs, notifications, split panes, and an embedded browser. LeapMux does a similar job with a different shape: it is a server and a web interface first, and it runs on macOS, Linux, and Windows.

The statements about cmux on this page describe what its site, its documentation, and its repository said on {{< compare-checked >}}.

## The main difference

cmux is a terminal first. Each agent runs in it as it runs in any terminal, and cmux adds workspaces, notification rings, an embedded macOS WebKit browser, and a CLI around it. It has also added an early `agent-chat` view and `cmux-tui` for Linux, Windows, and web. It has no built-in git worktrees, so you script your own worktree workflow.

LeapMux speaks the native protocol of each agent. It shows one chat interface with the diff of each edit, permission prompts, remote-hosted Chromium browser tabs, and versioned interactive artifacts, and it creates a git worktree for a tab when you ask for one. The machines that run agents can be anywhere, and the same interface runs in the desktop app and in any browser.

## How the concepts map

{{< compare-table tool="cmux" >}}

## Choose cmux when

- You work on a Mac, and you want a native app. cmux is built with Swift and AppKit, and not with a web runtime.
- You want each agent in its own terminal interface, unchanged, for any agent that runs in a terminal.
- You want a colored notification ring drawn around each terminal pane that needs attention. LeapMux highlights tabs that need attention in the sidebar's **Needs attention** list and cycles through them with a keyboard shortcut (`⇧⌘A` / `Ctrl+Shift+A`).
- You want an embedded macOS WebKit browser that imports cookies and logins directly from your existing desktop browsers. LeapMux runs remote-hosted Chromium browser tabs that work from any browser or remote machine, without importing your local browser profile.
- You want the vendor to host the machines that run your agents. cmux sells Cloud VMs, and LeapMux hosts nothing.

## Choose LeapMux when

- You work on Linux or Windows, or you want the full graphical workspace in a browser. The cmux desktop app runs on macOS only; `cmux-tui` adds Linux, Windows, and a web frontend.
- You want to self-host the relay server for personal or internal company use without a commercial license. cmux's server and relay components use BUSL 1.1, which requires a commercial license for production self-hosting; LeapMux's FSL-1.1-ALv2 permits free internal self-hosting and converts to Apache 2.0 after two years.
- You want one chat interface for {{< agent-provider-count >}} agents, with diffs, permission prompts, versioned interactive artifacts, and a support matrix that an automated test suite produces.
- You want each agent in its own git worktree without a script.
- Your agents run on machines that you own behind NAT, and you want post-quantum end-to-end encryption and multi-user accounts on one relay server.

## Use both

The `leapmux` command-line client also works outside LeapMux, after you sign in once. You can therefore keep cmux as your terminal on a Mac, and run `leapmux` commands in a cmux pane to start and control agents on your LeapMux machines. See the [CLI Guide](/docs/using/cli-guide/).

## Move from cmux

1. Let LeapMux create your worktrees. Pick **Create new worktree** in the **Agent launcher** in place of a custom command in `cmux.json`.
2. Resume a conversation that you started in cmux. Open the **Agent launcher**, pick the same directory and agent, and select the conversation under **Resume an existing session**.
3. Replace `cmux send` scripts with `leapmux` commands such as `leapmux agent send --wait`.

See [Migrating to LeapMux](/docs/recipes/migrating/) for each step in detail.
