---
title: "LeapMux and Herdr"
description: "Compare LeapMux with Herdr, the open-source app and terminal multiplexer for coding agents: what each one adds, and when each one is the better choice."
weight: 3
---

Herdr is a set of open-source programs for coding agents that run in terminals. The Herdr app is a native desktop app, and Herdr TUI is the terminal multiplexer that came first. LeapMux does a similar job with a different shape: it speaks the protocol of each agent, connects directly to SSH hosts with nothing pre-installed, and reaches machines behind NAT through a relay that you host.

The statements about Herdr on this page describe what its site, its documentation, and its repositories said on {{< compare-checked >}}.

## The main difference

Herdr runs each agent in a real terminal, and it does not wrap the interface of the agent. It reaches other machines over SSH, with no account and no relay. Its app has no fixed interface: an agent can rewrite its layout, its panels, and its menus.

LeapMux shows one chat interface for every agent, with the diff of each edit and each permission prompt. In Solo mode it connects to remote servers over SSH with no account and no relay, bootstrapping itself over the SSH link. When a machine sits behind NAT or several devices share access, that machine dials out to a relay that you host; an observing relay forwards end-to-end encrypted traffic and cannot read session content (it still handles sign-in and sees metadata such as workspace titles and timing). The same interface runs in the desktop app and in any browser.

## How the concepts map

{{< compare-table tool="herdr" >}}

## Choose Herdr when

- You want each agent in its own terminal interface, unchanged, and SSH is how you already reach your machines.
- You want a native app for iPhone, iPad, or Android, with an inbox of every agent and dictation. LeapMux has no native phone app, and its interface works in a phone browser.
- You want direct SSH with no account and no relay server. Both Herdr (`herdr` / `herdr-core`) and LeapMux run a persistent remote process on each SSH host; LeapMux also adds an optional self-hosted relay for behind-NAT or multi-device access.
- You want to reshape the client itself, through layouts and mods that an agent writes, or through the plugins of Herdr TUI.
- You need an open-source license. Herdr uses the Apache 2.0 license, and LeapMux is source-available under FSL-1.1-ALv2.

## Choose LeapMux when

- You want one chat interface for {{< agent-provider-count >}} agents, with diffs and permission prompts, and a support matrix that an automated test suite produces.
- Your agents run on a machine behind NAT, and you do not want to open an SSH port on it.
- You want the full interface in a browser, with nothing to install on the machine that you sit at.
- You want several people on one relay server, each with private workspaces and their own sign-in.
- You want to script agents with commands that wait for a result and return JSON.

## Move from Herdr

A Herdr worktree is an ordinary git worktree, so LeapMux opens it as it is. Open the **Agent launcher** and pick the directory of a worktree. When the agent CLI kept its conversation in its usual place, the launcher lists it under **Resume an existing session**.

See [Migrating to LeapMux](/docs/recipes/migrating/) for each step in detail.
