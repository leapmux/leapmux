---
title: "LeapMux and Orca"
description: "Compare LeapMux with Orca, the open-source desktop app for parallel coding agents: what each one adds, and when each one is the better choice."
weight: 2
---

Orca is an open-source desktop app that runs several coding agents side by side, each in its own git worktree. LeapMux does the same job with a different shape: the agents run on machines that you choose — locally or over SSH with no relay, or behind NAT through a relay that you host — and you reach them from a desktop app or any browser.

The statements about Orca on this page describe what its site and documentation said on {{< compare-checked >}}.

## The main difference

Orca is a desktop app first. It adds native phone apps, a paired web client, bots that take jobs from Slack, Linear, and GitHub, a Monaco editor with inline diff annotations, mobile emulators, and a plugin marketplace.

LeapMux is a self-hosted server and web interface first. An observing relay forwards post-quantum end-to-end encrypted traffic and cannot read session content (it still handles sign-in and sees metadata such as workspace titles and timing), the machines that run agents open no inbound port, and the full workspace — including remote-hosted Chromium browser tabs and versioned interactive artifacts — runs identically in the desktop app and in any browser.

## How the concepts map

{{< compare-table tool="orca" >}}

## Choose Orca when

- You want native iOS and Android apps with push notifications and dictation. LeapMux has no native phone app, and its interface works in a phone browser.
- You want bots that start work from a Slack message, a Linear issue, a GitHub issue, or a schedule.
- You want a built-in Monaco code editor, line-level diff annotations, mobile emulators, or a plugin marketplace.
- You need an open-source license. Orca uses the MIT license, and LeapMux is source-available under FSL-1.1-ALv2.
- You want a released product with a large user community. LeapMux is pre-release software.

## Choose LeapMux when

- You want to host the relay yourself with no vendor account, no telemetry, and a hybrid post-quantum end-to-end encrypted channel. Orca's mobile/web relay is also end-to-end encrypted, but routes through Orca Cloud alongside its bots.
- Your agents run on a headless devbox or GPU server behind NAT, and you want full browser access (including remote-hosted Chromium browser tabs) with nothing installed on the machine that you sit at.
- You want new sessions to start in a safe approval mode by default. Orca launches most agents in full-access (`yolo`) mode by default.
- You want one chat interface for {{< agent-provider-count >}} agents with an automated end-to-end test matrix, plus versioned interactive artifacts.
- You want several people on one relay server, each with private workspaces and their own sign-in.

## Move from Orca

Your worktrees are ordinary git worktrees, so LeapMux opens them as they are. Open the **Agent launcher** and pick the directory of a worktree. When the agent CLI kept its conversation in its usual place, the launcher lists it under **Resume an existing session**.

See [Migrating to LeapMux](/docs/recipes/migrating/) for each step in detail.
