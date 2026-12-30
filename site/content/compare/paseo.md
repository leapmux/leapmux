---
title: "LeapMux and Paseo"
description: "Compare LeapMux with Paseo, the open-source environment for coding agents: accounts, relays, SSH, agents, and when each one is the better choice."
weight: 6
---

Paseo is an open-source development environment for coding agents. A daemon runs on the machine that holds your code. A desktop app, a web app, phone apps, and a command line connect to it. Paseo is the tool on these pages that is closest to LeapMux: both keep the agents on machines that you choose, and both have a relay that carries end-to-end encrypted traffic.

The statements about Paseo on this page describe what its site, its documentation, and its repositories said on {{< compare-checked >}}.

## The main difference

Paseo connects your devices to one or more daemons. A daemon can hold several accounts, and you can invite teammates with limited permissions. All accounts of a daemon share its workspaces. A separate program, Paseo Hub, starts agents from GitHub, Linear, Slack, Discord, schedules, and webhooks. Paseo also has an editor, comments on diffs, pull requests, voice, and plugins.

LeapMux needs no separate server on one computer, or for machines that you reach over SSH. For machines behind NAT, and for several people, you host one server. Your devices and the machines that run agents connect to it, and each person signs in and has private workspaces. LeapMux has a file viewer but no editor, and it has no plugins. It has browser tabs that also work in a web browser, saved reports, and floating windows.

Neither tool sends usage reports.

## How the concepts map

{{< compare-table tool="paseo" >}}

## Choose Paseo when

- You want more agents. Paseo has 11 built-in agents, a catalog of 37 or more ACP agents, and custom providers. LeapMux supports {{< agent-provider-count >}} agents.
- You want native apps for iOS and Android, with voice input and push notifications. LeapMux has no phone app, and it works in the browser of a phone.
- You want remote access with nothing to host. Paseo runs a relay that needs no account.
- You want teammates to see and use the same workspaces. LeapMux workspaces are always private.
- You want an editor, comments on diffs, and pull requests in the same window as the agent.
- You want agents that start from GitHub, Linear, Slack, or Discord, or you want plugins or a TypeScript SDK. LeapMux has scheduled and check-driven [Automations](/docs/automations/) on your machines, but no webhooks or chat integrations.
- You want a new worktree to run a setup script, or to receive ignored files such as `.env`. LeapMux creates the worktree from Git only.
- You need an open-source license. Paseo uses the Apache 2.0 license, and LeapMux is [source-available](/docs/reference/legal/).

## Choose LeapMux when

- You want a relay that you host as the normal way to a machine behind NAT. Paseo can also use a relay that you host, but its default relay is the one that Paseo runs. A new installation of Paseo keeps the relay off.
- You want several people on one server, each with private workspaces and their own sign-in, such as a passkey or the sign-in of your company.
- You want to add a machine over SSH without installing the tool there first. For SSH, Paseo needs a daemon that you installed and started on that machine.
- You want browser tabs in a web browser or on a phone, which you and an agent control together. The browser tabs of Paseo work in its desktop app only.
- You want a key exchange that also protects against future quantum computers. LeapMux uses a hybrid post-quantum handshake, and the relay of Paseo uses X25519. [Cryptography](/docs/security/cryptography/) has the details.
- You want to know what works for each agent before you start. A passing end-to-end test backs each cell of the [Agent Feature Matrix](/docs/reference/agent-feature-matrix/).

## Move from Paseo

LeapMux opens the worktrees of Paseo as they are, because they are ordinary Git worktrees. [Move from tmux or Another Tool](/docs/getting-started/migrating/) has the steps.
