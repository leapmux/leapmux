---
title: "LeapMux and Paseo"
description: "Compare LeapMux with Paseo, the open-source development environment for coding agents: what each one adds, and when each one is the better choice."
weight: 6
---

Paseo is an open-source development environment for coding agents. A daemon runs on the machine that holds your code, and a desktop app, a web app, phone apps, and a CLI connect to it. Of the tools on these pages, Paseo is the closest to LeapMux: both keep the agents on machines that you choose, and both offer a relay that carries end-to-end encrypted traffic.

The statements about Paseo on this page describe what its site, its documentation, and its repositories said on {{< compare-checked >}}.

## The main difference

Paseo is made for one person and that person's machines. One daemon acts as one operating system user, and it has no user accounts. Its relay is a service that Paseo hosts, and it needs no account. The software of that relay is open source also. Around the agents, Paseo adds an editor, a diff review, pull requests, a browser that agents drive, voice input, and plugins.

LeapMux is made for one person or for a team on one relay server that you host. Each person signs in and has private workspaces, and each machine registers with the relay once. LeapMux stays closer to the agents themselves: its file viewer is read-only, it has no plugin system, and it tests the features of each agent in an automated suite.

## How the concepts map

{{< compare-table tool="paseo" >}}

## Choose Paseo when

- You want native apps for iOS and Android, with voice input and push notifications. LeapMux has no native phone app, and its interface works in a phone browser.
- You want nothing to operate. The Paseo desktop app includes the daemon, and the relay that Paseo hosts needs no account.
- You want an editor, a diff review, pull requests, and a browser that agents drive in the same window as the agent.
- You want agents that start from GitHub, Linear, Slack, Discord, or a webhook, or you want plugins or a TypeScript SDK.
- You need an open-source license. Paseo uses the Apache 2.0 license, and LeapMux is source-available under FSL-1.1-ALv2.

## Choose LeapMux when

- You want to host the relay yourself as the normal setup. LeapMux has no hosted relay, so no traffic of yours passes a server of the vendor.
- You want several people on one relay server, each with private workspaces and their own sign-in.
- You want a key exchange that also resists a quantum computer. LeapMux uses a hybrid post-quantum handshake, and the documentation of Paseo states none.
- You want a support matrix for {{< agent-provider-count >}} agents that an automated test suite produces.
- You want tabs that tile into splits, grids, and floating windows, with the same layout on each device.

## Move from Paseo

A Paseo worktree is an ordinary git worktree, so LeapMux opens it as it is. Open **New agent...** and pick the directory of a worktree. When the agent CLI kept its conversation in its usual place, the dialog lists it under **Resume an existing session**.

See [Migrating to LeapMux](/docs/recipes/migrating/) for each step in detail.
