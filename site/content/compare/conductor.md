---
title: "LeapMux and Conductor"
description: "Compare LeapMux with Conductor, the Mac app for teams of coding agents: local and cloud workspaces against self-hosted machines, and when each one is the better choice."
weight: 3
---

Conductor is a Mac app that runs several coding agents in parallel, each in its own workspace. It also runs agents in cloud sandboxes that the vendor operates. LeapMux runs agents on machines that you choose, and you reach them from a desktop app or a browser on Linux, Windows, and macOS.

The statements about Conductor on this page describe what its site and documentation said in November 2026.

## The main difference

Conductor gives you the machines. Its cloud starts a sandbox for each agent, and teammates can share one workspace.

LeapMux uses your machines. You register a laptop, a devbox, or a GPU server, and its agents work on the repositories that are already there. The relay between you and that machine forwards end-to-end encrypted traffic that it cannot read.

## How the concepts map

{{< compare-table tool="conductor" >}}

## Choose Conductor when

- You want sandboxes in a cloud that somebody else operates.
- You want teammates in one workspace. A LeapMux workspace belongs to one owner, and nobody else sees it.
- You want native apps for the Mac and the iPhone. LeapMux has no phone app, and its interface works in a phone browser.
- You want a released product. LeapMux is pre-release software.

## Choose LeapMux when

- You work on Linux or Windows, or you want the interface in a browser.
- Your code must stay on machines that you control.
- You want to use an agent CLI outside the set that Conductor supports. LeapMux supports {{< agent-provider-count >}} of them.
- You want to host every part yourself, and to read the source of every part.

## Move from Conductor

A Conductor workspace on your Mac is a git worktree, so LeapMux opens it as it is. Open **New agent...** and pick the directory of the worktree. When the agent CLI kept its conversation in its usual place, the dialog lists it under **Resume an existing session**.

See [Migrating from tmux, Orca, or Conductor](/docs/recipes/migrating/) for each step in detail.
