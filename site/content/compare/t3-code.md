---
title: "LeapMux and T3 Code"
description: "Compare LeapMux with T3 Code, the open-source interface for coding agents: remote access, encryption, layout, and when each one is the better choice."
weight: 5
---

T3 Code is an open-source interface for coding agents. A T3 Code server runs on the machine that holds your code, and a desktop app, a web app, and phone apps show the same threads. LeapMux has a similar shape. The main difference is the way to your machine from outside: you host the LeapMux relay yourself, and the traffic through it is end-to-end encrypted.

The statements about T3 Code on this page describe what its site, its documentation, and its repository said on {{< compare-checked >}}.

## The main difference

T3 Code is built around one conversation at a time. Each task is a thread, and a thread can have its own Git worktree, terminals, a browser, and the pull request that it produces. For access from another device, T3 Code offers T3 Connect. This service of its vendor needs an account and uses a Cloudflare tunnel. The documentation of T3 Connect describes the encryption of each network connection, and not encryption from your device to your machine. Without T3 Connect, T3 Code works over a LAN, Tailscale, or SSH.

LeapMux is built around many agents on one screen. Tabs share the window in split tiles, grids, and floating windows. On one computer it needs no separate server. For access from outside, you host a relay server, and each machine connects out to it. Your app and the machine set up an end-to-end encrypted channel through the relay. The [Trust Model](/docs/security/trust-model/) states what the relay can still see.

Both tools set up an SSH host for you, and both stream browser tabs from the machine of the agent to your device.

## How the concepts map

{{< compare-table tool="t3-code" >}}

## Choose T3 Code when

- You want native apps for iOS and Android, with an alert when an agent finishes or needs an answer. LeapMux has no phone app, and it works in the browser of a phone.
- You want remote access with nothing to host. T3 Connect needs an account, and it is free for up to three machines.
- You want to review and merge pull requests, and to manage issues, in the same app as your agents.
- You want an agent that LeapMux does not support. T3 Code has 9 built-in agents and also runs agents from the ACP registry. LeapMux supports {{< agent-provider-count >}} agents.
- You want to change the agent in the middle of a conversation, for example from Claude to Codex. In LeapMux, each tab keeps its agent, and you hand the work over to a new tab.
- You want to move a conversation to another machine together with its uncommitted changes.
- You want a new worktree to run a setup script. LeapMux creates the worktree from Git only.
- You build mobile apps, and you want device simulators beside the conversation.
- You need an open-source license. T3 Code uses the MIT license, and LeapMux is [source-available](/docs/reference/legal/).

## Choose LeapMux when

- Your agents run on a machine behind NAT, and you want to host the relay yourself, with end-to-end encryption between your app and that machine. With T3 Code, you use the T3 Connect service of its vendor, or a VPN such as Tailscale.
- You want many agents on one screen, side by side and in floating windows.
- You want several people on one server, each with their own sign-in and private workspaces. T3 Code can share one thread with a guest, who needs no account. This is an experimental feature, and the link works for 24 hours.
- You want approvals to be on for a new agent. A new thread in T3 Code starts with full access, and one setting changes that. LeapMux never turns approvals off by itself, but [a few agents](/docs/agents/permissions/#what-a-new-agent-can-do), such as Pi, never ask.
- You want no usage reports. T3 Code sends usage events unless you turn them off, and LeapMux sends none.
- You want to know what works for each agent before you start. A passing end-to-end test backs each cell of the [Agent Feature Matrix](/docs/reference/agent-feature-matrix/).

## Move from T3 Code

LeapMux opens the worktrees of T3 Code as they are, because they are ordinary Git worktrees. [Move from tmux or Another Tool](/docs/getting-started/migrating/) has the steps.
