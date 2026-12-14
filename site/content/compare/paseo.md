---
title: "LeapMux and Paseo"
description: "Compare LeapMux with Paseo, the open-source development environment for coding agents: what each one adds, and when each one is the better choice."
weight: 6
---

Paseo is an open-source development environment for coding agents. A daemon runs on the machine that holds your code, and a desktop app, a web app, phone apps, and a CLI connect to it. Of the tools on these pages, Paseo is the closest to LeapMux: both keep the agents on machines that you choose, and both offer a relay that carries end-to-end encrypted traffic.

The statements about Paseo on this page describe what its site, its documentation, and its repositories said on {{< compare-checked >}}.

## The main difference

Paseo's interactive daemon is made for one person and that person's machines: one daemon acts as one operating system user with scoped permissions, and its hosted `Noise_NK` end-to-end encrypted relay needs no account (the Elixir relay is also open source). A separate component, Paseo Hub, adds multi-user organizations and async triggers from GitHub, Linear, Slack, and Discord. Around the agents, Paseo adds an editable file panel, inline diff review threads, pull requests, an Electron desktop-only browser panel, local voice mode, and daemon-synced plugins.

LeapMux runs one self-hosted relay server for one person or a team, where each person signs in to private interactive workspaces and each machine registers once. LeapMux stays closer to the agents and review outputs themselves: its file viewer is read-only and it has no plugin system, while it adds remote-hosted Chromium browser tabs that work in any browser or on mobile, versioned interactive artifacts, synced tiling grids, and an automated test suite across {{< agent-provider-count >}} agents.

## How the concepts map

{{< compare-table tool="paseo" >}}

## Choose Paseo when

- You want native apps for iOS and Android, with voice input and push notifications. LeapMux has no native phone app, and its interface works in a phone browser.
- You want nothing to operate. The Paseo desktop app includes the daemon, and the relay that Paseo hosts needs no account.
- You want an inline code editor, line-level diff review threads, and pull request views in the same window as the agent.
- You want agents that start from GitHub, Linear, Slack, Discord, cron schedules, or Paseo Hub, or you want daemon-synced plugins or a TypeScript SDK.
- You need an open-source license. Paseo uses the Apache 2.0 license, and LeapMux is source-available under FSL-1.1-ALv2.

## Choose LeapMux when

- You want to host the relay yourself as the normal setup, with no vendor server in the default path.
- You want several people on one relay server with private interactive workspaces and their own sign-in (passkeys or OAuth/OIDC).
- You want a hybrid post-quantum key exchange (`Noise_NK` with ML-KEM-1024 and SLH-DSA). Paseo uses classical X25519 `Noise_NK` with no post-quantum handshake.
- You want remote-hosted Chromium browser tabs that work from any browser or phone (Paseo's browser panel requires its Electron desktop app), plus versioned interactive artifacts.
- You want a support matrix for {{< agent-provider-count >}} agents that an automated test suite produces, and tabs that tile into splits, grids, and floating windows across devices.

## Move from Paseo

A Paseo worktree is an ordinary git worktree, so LeapMux opens it as it is. Open the **Agent launcher** and pick the directory of a worktree. When the agent CLI kept its conversation in its usual place, the launcher lists it under **Resume an existing session**.

See [Migrating to LeapMux](/docs/recipes/migrating/) for each step in detail.
