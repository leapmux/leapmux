---
title: "LeapMux and T3 Code"
description: "Compare LeapMux with T3 Code, the open-source interface for coding agents: what each one adds, and when each one is the better choice."
weight: 5
---

T3 Code is an open-source interface for coding agents. A T3 Code server runs on the machine that holds your code, and a desktop app, a web app, and phone apps show the same threads. LeapMux has the same shape, with two differences: you host the relay yourself, and an observing relay forwards end-to-end encrypted ciphertext without reading session content.

The statements about T3 Code on this page describe what its site, its documentation, and its repository said on {{< compare-checked >}}.

## The main difference

T3 Code is built around one conversation at a time. Each task is a thread, and the thread can have its own git worktree, terminals, a preview browser, and the pull request that it produces. For access from another device, it offers T3 Connect, a service of its vendor that needs an account and links your devices through a Cloudflare tunnel. Its documentation states no end-to-end encryption between your device and your machine.

LeapMux is built around many agents on one screen. Tabs tile into splits, grids, and floating windows, and the layout follows you to each device. The machines that run agents dial out to a relay that you host. Your app and each machine set up an end-to-end encrypted channel, so an observing relay forwards ciphertext only (it still handles sign-in and sees metadata such as workspace titles and timing).

## How the concepts map

{{< compare-table tool="t3-code" >}}

## Choose T3 Code when

- You want native apps for iOS and Android, with push alerts when an agent finishes or needs an answer. LeapMux has no native phone app, and its interface works in a phone browser.
- You want remote access with nothing to host. T3 Connect needs an account, and it is free for up to three machines.
- You want to review, merge, and track pull requests and issues in the same app as your agents.
- You want to switch the agent provider in the middle of one thread (for example from Claude to Codex in the same conversation). LeapMux supports mid-session model switching and agent-to-agent handoffs into new tabs, while each tab stays tied to one provider.
- You build web or mobile apps, and you want live iOS and Android device simulators or local browser cookie import beside the conversation. Both T3 Code and LeapMux offer embedded agent-driven browser tabs.
- You want to migrate a live thread with its unpushed commits and uncommitted edits across machines, or expose your server as a remote OAuth MCP endpoint.
- You need an open-source license. T3 Code uses the MIT license, and LeapMux is source-available under FSL-1.1-ALv2.

## Choose LeapMux when

- You want a relay that you host yourself where an observing relay cannot read your chats, your terminal output, or your files.
- You want many agents on one screen, in a tiling layout that is the same on each device.
- You want several people on one relay server, each with private workspaces and their own sign-in. One T3 Code server acts as one operating system user.
- You want a support matrix for {{< agent-provider-count >}} agents that an automated test suite produces, plus versioned interactive artifacts.
- You want a new session to start in a safe approval mode. A new T3 Code thread starts with full access by default.

## Move from T3 Code

A T3 Code worktree is an ordinary git worktree, so LeapMux opens it as it is. Open the **Agent launcher** and pick the directory of a worktree. When the agent CLI kept its conversation in its usual place, the launcher lists it under **Resume an existing session**.

See [Migrating to LeapMux](/docs/recipes/migrating/) for each step in detail.
