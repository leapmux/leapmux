---
title: "LeapMux and cmux"
description: "Compare LeapMux with cmux, the native Mac app for terminals, agent chats, and browser tabs: platforms, remote machines, and when each one is the better choice."
weight: 4
---

cmux is a native Mac app that holds terminals, agent chats, and Chromium browser tabs. LeapMux does a similar job in another way: it is a server with a web interface, and it runs on macOS, Linux, and Windows.

This page describes cmux NEXT, the version that cmux.com offers as the main download. It is in preview and changes each day. The older version is cmux classic, and it differs in several points. The statements about cmux describe what its site, its documentation, and its repository said on {{< compare-checked >}}.

## The main difference

cmux puts everything into one app on your Mac. Any agent runs in its own terminal. An agent that speaks the Agent Client Protocol (ACP) can also run as a chat that shows its tool calls and diffs. cmux draws a ring around each pane that needs attention. An assistant named Chief can start agents and watch them.

LeapMux separates the interface from the machines. The same interface runs in the desktop app and in any browser. The agents run on your computer, on SSH hosts, or on machines behind NAT that connect out to a relay server that you host. LeapMux shows one chat interface for every agent that it supports.

Both tools create Git worktrees, set up a remote machine over SSH, and show browser tabs that agents can control. In both, agents can keep running after you close the window.

## How the concepts map

{{< compare-table tool="cmux" >}}

## Choose cmux when

- You work on a Mac, and you want a native app. cmux is written in Swift on a Rust core, and it reads your Ghostty configuration.
- You want browser tabs on your Mac with Chrome extensions and with the cookies of your own Chrome. LeapMux runs its browser on the machine of the agent, and it imports no cookies.
- You want to see at once which pane needs you. cmux draws a ring around it. LeapMux puts a dot on the tab, and the left sidebar lists the tabs that wait for you.
- You want the vendor to host the machines that run your agents. cmux sells cloud machines, and LeapMux hosts nothing.
- You want an iPhone app. The app of cmux is in beta. LeapMux has no phone app, and it works in the browser of a phone.
- You need an open-source license. The cmux app uses GPL 3.0 or later. LeapMux is [source-available](/docs/reference/legal/).

## Choose LeapMux when

- You work on Linux or Windows, or you want the full interface in a browser. The cmux app needs a Mac. The terminal program `cmux-tui` runs on macOS and Linux and has a web frontend. The site of cmux also lists Windows, but we found no Windows build of it.
- Your agents run on a machine behind NAT, and you want to reach it from any browser through a relay that you host. The cmux app reaches your machines over SSH or Tailscale. The separate program `cmux-tui` can also use Iroh, or an encrypted relay that you build and host.
- You want to host every server part without a commercial license. Most of the server software of cmux uses BUSL 1.1, which requires one for production use, also when you host it yourself. LeapMux allows internal use in a company.
- You want several people on one server, each with their own sign-in and private workspaces.
- You want approvals to be on for a new agent. A new chat in cmux starts with full access, and one setting changes that. LeapMux never turns approvals off by itself, but [a few agents](/docs/agents/permissions/#what-a-new-agent-can-do), such as Pi, never ask.
- You want to know what works for each of the {{< agent-provider-count >}} supported agents before you start. A passing end-to-end test backs each cell of the [Agent Feature Matrix](/docs/reference/agent-feature-matrix/).

## Use both

Keep cmux as your terminal, and use the `leapmux` command in a cmux pane to start and control agents on your LeapMux machines. The command works in any terminal. [Use the Command Line](/docs/cli/cli-guide/) shows how to install it and sign in.

## Move from cmux

LeapMux opens the worktrees of cmux as they are, because they are ordinary Git worktrees. [Move from tmux or Another Tool](/docs/getting-started/migrating/) has the steps.
