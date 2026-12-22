---
title: "LeapMux and Herdr"
description: "Compare LeapMux with Herdr, the open-source app and multiplexer for coding agents: chat or terminal, relay or SSH, and when each one is the better choice."
weight: 3
---

Herdr is a set of open-source programs for coding agents that run in terminals. The Herdr app is a native desktop app. Herdr TUI is an older, separate program that runs inside a terminal. LeapMux does a similar job in another way: it speaks the protocol of each agent, and it reaches machines behind NAT through a relay that you host.

The statements about Herdr on this page describe what its site, its documentation, and its repositories said on {{< compare-checked >}}.

## The main difference

Herdr runs each agent in a real terminal and keeps the interface of the agent as it is. It reaches other machines over SSH, with no account and no relay. An agent can rewrite the layout, the panels, and the menus of the Herdr app.

LeapMux shows one chat interface for every agent, with the diff of each edit and the approval prompts of the agents that have them. It also connects to other machines over SSH without an account. When a machine is behind NAT, the machine connects out to a relay server that you host. The traffic through the relay is end-to-end encrypted, and the [Trust Model](/docs/security/trust-model/) states what the relay can still see.

Both tools set up an SSH host for you, and both keep the agents running there when your computer sleeps.

## How the concepts map

{{< compare-table tool="herdr" >}}

## Choose Herdr when

- You want each agent in its own terminal interface, unchanged.
- You want an app for iPhone, iPad, or Android, with a list of the agents that need you and with dictation. LeapMux has no phone app, and it works in the browser of a phone.
- You want the phone to connect straight to each machine over SSH, with no server between them. A phone reaches LeapMux through the web address of your LeapMux server.
- You want to change the client itself, through layouts and mods that an agent writes, or through plugins of Herdr TUI.
- You need an open-source license. Herdr uses the Apache 2.0 license, and LeapMux is [source-available](/docs/reference/legal/).

## Choose LeapMux when

- You want one chat interface for {{< agent-provider-count >}} agents, with diffs that you can quote to the agent.
- Your agents run on a machine behind NAT, and you do not want to open an SSH port on it.
- You want the full interface in a browser, with nothing to install on the computer in front of you.
- You want several people on one server, each with their own sign-in and private workspaces.
- You want browser tabs that you and an agent control together, and reports that stay as [artifacts](/docs/workspace/artifacts/).
- You want a script that requires a JSON schema for the reply of an agent. Both tools have commands that wait for an agent and print JSON.
- You want no usage reports. The Herdr app sends one anonymous report a day unless you turn it off, and LeapMux sends none.

## Move from Herdr

LeapMux opens the worktrees of Herdr as they are, because they are ordinary Git worktrees. [Move from tmux or Another Tool](/docs/getting-started/migrating/) has the steps.
