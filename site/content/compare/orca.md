---
title: "LeapMux and Orca"
description: "Compare LeapMux with Orca, the open-source desktop app for parallel coding agents: remote machines, agents, relays, and when each one is the better choice."
weight: 2
---

Orca is an open-source desktop app that runs several coding agents side by side, each in its own Git worktree. LeapMux does the same job. The main difference is the relay: with LeapMux you host it yourself, and it connects machines behind NAT to the desktop app and to any browser.

The statements about Orca on this page describe what its site, its documentation, and its repository said on {{< compare-checked >}}.

## The main difference

Orca puts more of the development work into one app. It has a code editor, notes on diff lines, pull requests, issues, plugins, and bots that take jobs from chat apps. It has phone apps, and a web client that you pair with your own Orca server.

LeapMux stays closer to the agents and the machines. On one computer it needs no separate server. For machines behind NAT, you host a relay server, and each machine connects out to it. The traffic between your screen and the machine is end-to-end encrypted with a hybrid post-quantum handshake. The [Trust Model](/docs/security/trust-model/) states what the relay can and cannot see.

Both tools run agents on your computer, set up a remote machine over SSH, and show browser tabs that agents can control.

## How the concepts map

{{< compare-table tool="orca" >}}

## Choose Orca when

- You want more agents. Orca sets up 42 agents and has a structured chat for 20 of them. LeapMux supports {{< agent-provider-count >}} agents.
- You want iOS and Android apps, with push notifications and dictation. The apps of Orca are in beta. LeapMux has no phone app, and it works in the browser of a phone.
- You want bots that take jobs from Slack, Discord, Telegram, GitHub, or Linear, or from a webhook. LeapMux has scheduled and check-driven [Automations](/docs/automations/), but no chat integrations or webhooks.
- You want an editor, notes on diff lines, pull requests, or plugins in the same app.
- You want a new worktree to run a setup script, or to receive ignored files such as `.env`. LeapMux creates the worktree from Git only.
- You need an open-source license. Orca uses the MIT license, and LeapMux is [source-available](/docs/reference/legal/).
- You want a released product with a large community. LeapMux is pre-release software.

## Choose LeapMux when

- Your agents run on a machine behind NAT, and you want to reach it from any browser without a VPN. Orca also has a web client, but it needs a network path to the Orca server, such as Tailscale.
- You want to host the relay yourself. Orca also has an end-to-end encrypted relay. Orca runs it, it needs an Orca account, and only the phone app uses it.
- Your agents run on SSH hosts, and you want the same chat there as on your own computer. In Orca, a chat on an SSH host is a view of the agent's terminal, not its structured chat.
- You want approvals to be on for a new agent. Orca starts most agents without approval prompts, and one setting changes that. LeapMux never turns approvals off by itself, but [a few agents](/docs/agents/permissions/#what-a-new-agent-can-do), such as Pi, never ask.
- You want several people on one server, each with their own sign-in and private workspaces.
- You want no usage reports. Orca sends product usage events unless you turn them off, and LeapMux sends none.
- You want to know what works for each agent before you start. A passing end-to-end test backs each cell of the [Agent Feature Matrix](/docs/reference/agent-feature-matrix/).

## Move from Orca

LeapMux opens the worktrees of Orca as they are, because they are ordinary Git worktrees. [Move from tmux or Another Tool](/docs/getting-started/migrating/) has the steps.
