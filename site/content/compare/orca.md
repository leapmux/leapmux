---
title: "LeapMux and Orca"
description: "Compare LeapMux with Orca, the open-source desktop app for parallel coding agents: what each one adds, and when each one is the better choice."
weight: 2
---

Orca is an open-source desktop app that runs several coding agents side by side, each in its own git worktree. LeapMux does the same job with a different shape: the agents run on machines that you choose, and you reach them from a desktop app or a browser through a relay that you host.

The statements about Orca on this page describe what its site and documentation said in November 2026.

## The main difference

Orca is a desktop app first. It adds a phone app, bots that take jobs from Slack, Linear, and GitHub, an embedded browser, and plugins.

LeapMux is a server and a web interface first. Its relay forwards end-to-end encrypted traffic that it cannot read, the machines that run agents open no inbound port, and the same interface runs in the desktop app and in any browser.

## How the concepts map

{{< compare-table tool="orca" >}}

## Choose Orca when

- You want a native phone app. LeapMux has none, and its interface works in a phone browser.
- You want bots that start work from a Slack message, a Linear issue, or a GitHub issue.
- You want an embedded browser that your agents drive, or a plugin system.
- You need an open-source license. Orca uses the MIT license, and LeapMux is source-available under FSL-1.1-ALv2.
- You want a released product with a large user community. LeapMux is pre-release software.

## Choose LeapMux when

- You want to host the relay yourself, and you want a relay that cannot read your chats, your terminal output, or your files.
- Your agents run on a devbox or a GPU server behind NAT, and you want no open inbound port on it.
- You want the full interface in a browser, with nothing to install on the machine that you sit at.
- You want one chat interface for {{< agent-provider-count >}} agents, with a support matrix that an automated test suite produces.
- You want several people on one relay server, each with private workspaces and their own sign-in.

## Move from Orca

Your worktrees are ordinary git worktrees, so LeapMux opens them as they are. Open **New agent...** and pick the directory of a worktree. When the agent CLI kept its conversation in its usual place, the dialog lists it under **Resume an existing session**.

See [Migrating from tmux, Orca, or Conductor](/docs/recipes/migrating/) for each step in detail.
