---
title: "Quick Start"
description: "Go from zero to your first parallel coding-agent session in under five minutes: launch LeapMux in solo mode, open two agents in isolated git worktrees, and inspect their diffs alongside a terminal."
type: docs
weight: 3
---

Run your first parallel coding-agent session in under five minutes. You will launch LeapMux in **solo mode**, open two agents in isolated git worktrees on the same repository, and verify their work in an integrated terminal.

## Before you begin

In LeapMux, a **Hub** stores workspaces and layouts, and a **Worker** runs coding agents and terminals on the machine that holds your code. **Solo mode** starts both on your local machine with no separate server setup.

You can create an empty workspace before a Worker connects. The next steps use your local Worker to launch two agents.
Install at least one supported coding-agent command-line interface (CLI) on your machine (for example `claude` or `codex`) and confirm that your shell resolves it on `PATH`, an alias, or a shell function. Check [Supported Agents](/docs/reference/supported-agents/) for the full provider roster.

## Run your first parallel session

{{< tip-of-the-day >}}
Enable Tray icon (or Menu bar icon on macOS) in Preferences → Desktop so closing the Solo Desktop window keeps agents running.
{{< /tip-of-the-day >}}

{{% steps %}}

### Launch LeapMux in solo mode

Solo mode runs a Hub and a Worker together in one local process. Pick the launch method that matches your installation:

{{< tabs >}}
{{< tab name="Desktop App" selected=true >}}
1. Open **LeapMux Desktop** (see [Installation](/docs/getting-started/installation/#desktop-app) for download steps and macOS Full Disk Access setup).
2. In the **LeapMux** launcher, choose **Solo** and click **Connect**.

The desktop app connects to its local service over inter-process communication (IPC) with no login required, and remembers your choice next time. To connect to a remote Hub later, open the app menu and choose **Switch mode...**.
{{< /tab >}}

{{< tab name="CLI / Browser" >}}
If you installed the standalone `leapmux` binary, start solo mode as a background service:

```bash
leapmux up
```

`leapmux up` is a shortcut for `leapmux daemon solo start`. On the first run, LeapMux asks whether to start automatically at login or boot. Open **`http://127.0.0.1:4327`** in your browser and set a password for the single `solo` account; subsequent browser visits require that password.

For custom listen addresses, data directories, and daemon options, see [Running LeapMux](/docs/admin/running-leapmux/) and [Security & Authentication](/docs/admin/security-and-auth/).
{{< /tab >}}
{{< /tabs >}}

### Create a workspace and start your first agent

The LeapMux window has four areas: the **titlebar** at the top, the **left sidebar** (workspaces under **Workspaces** and **Archived**, plus **Workers**), the **center tiling area** for tabs, and the **right sidebar** for the git-aware **Files** browser and diff viewer.

1. On first launch with no workspace, you can start right from the welcome **New tab** launcher (which creates a workspace automatically), or open the **`⋯` actions menu** on **Workspaces** in the left sidebar and choose **New workspace...** to name one up front.
2. If creating a named workspace, keep the suggested title or type your own, then click **Create**. Your workspace opens with an empty tile showing the launcher.
3. In **Agent**, choose an installed provider and model in the composer footer, and select the Worker in the context bar above. If no Worker is available, use the setup controls in the tile.
4. Choose your repository and click **Use Folder**. Under **Git options**, choose **Create new worktree** and enter a branch such as `feat/refactor-parser`.
5. Click **Open Without Sending** (or enter a first prompt and click **Send**). LeapMux creates the worktree and opens your first agent there.

{{< screenshot src="workspace-section-menu" alt="LeapMux Workspaces section header actions menu showing New workspace, New workspace in recent repositories, Filter Workspaces and Sort By" caption="Click the ⋯ menu on Workspaces to create a new workspace or jump straight into a recent repository." >}}

{{< screenshot src="new-workspace-dialog" alt="New workspace with a suggested title" caption="Confirm the workspace title first. Choose a Worker in the empty tile." >}}

### Open a second agent and a shell terminal side by side

1. Click **+** on the tab bar. Choose the same repository in **Agent**. Choose **Create new worktree**, enter a second branch such as `feat/add-tests`, and click **Open Without Sending**.
2. Drag the second tab to the right edge of the center pane (or use the tile split menu) so both agents sit side by side.
3. Click **+** and choose **Terminal**. Select either worktree and click **Open Terminal**. Split the terminal below the agents to run tests or check `git status`.

{{< screenshot src="tab-bar-more-menu" alt="Menu beside the New tab button with provider and shell choices" caption="Use the arrow beside + for quick actions and more options." >}}

Because each agent runs in its own linked worktree and branch, their edits never collide. See [Worktrees & Branches](/docs/using/worktrees-and-branches/) for every git mode.

### Send prompts, tune settings, and inspect diffs

1. Type a focused prompt into each agent's composer and press **Send** — for example, ask one agent to refactor a module and the other to add unit tests.
2. Adjust settings mid-session from the status-bar chips below the composer or from the composer's **`[+]`** menu. Available chips depend on the provider — such as branch, model, reasoning effort, and provider-specific modes like **Permission Mode** in Claude Code.
3. Answer permission prompts or clarifying questions inline in the control banner above the composer. Click **Interrupt** to stop a turn early.
4. Watch changed files appear in the right-hand **Files** sidebar and click any file to inspect its inline diff.

{{< video-clip src="review-and-fix" alt="Animated walkthrough of reviewing an agent's diff beside its chat: the reviewer drags down the line numbers of three lines that end in a signature comparison, quotes them into the agent's composer with a note, and the agent fixes the comparison and builds the module while the diff follows the file and an outline marks the changed lines" caption="Drag down the line numbers in a diff, quote the lines to the agent with a note, and watch the diff follow the fix." >}}

{{% /steps %}}

{{< callout type="info" >}}
**Persistence and sync in Solo Desktop:** By default, closing the **LeapMux Desktop** window quits the app and stops the embedded sidecar's live processes. Enable **Tray icon** / **Menu bar icon** in **Preferences → Desktop** if you want closing the window to hide LeapMux to the tray while live agents and terminals keep running. When you relaunch after quitting, your workspace layout, agent transcripts, and last terminal screens return (press **Enter** in a terminal to start a fresh shell). For background persistence across app quits or logouts, run `leapmux up` (`leapmux daemon solo start`) or Distributed mode. For live cross-device layout sync, enable **Network access** in Solo mode or connect your devices to a Distributed Hub.
{{< /callout >}}

## Where to go next

- [Concepts & Topologies](/docs/getting-started/concepts/) — decide when to move from Solo Desktop to Solo Daemon or a Distributed Hub with remote Workers.
- [Run Parallel Coding Agents](/docs/recipes/parallel-agents/) — fan out across three agents with the `/leapmux-delegate` skill.
- [Worktrees & Branches](/docs/using/worktrees-and-branches/) — learn branch checkout modes, pushing, and dirty-worktree protection on close.
- [Keyboard Shortcuts](/docs/using/keyboard-shortcuts/) — navigate splits, tabs, and workspaces without leaving the keyboard.
- [CLI Guide](/docs/using/cli-guide/) — script agents, terminals, and worktrees from your shell.
