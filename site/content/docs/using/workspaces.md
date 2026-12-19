---
title: "Workspaces"
description: "Create, organize, archive, delete, and sync workspaces across devices in LeapMux."
type: docs
weight: 1
---

A **workspace** is the top-level container you work inside. It holds a tiling layout of coding agent, terminal, browser, file, image, artifact, and Artifacts Library tabs. Each Worker-backed tab runs on a Worker (machine) in a working directory, usually on its own git branch or worktree. Workspaces persist across restarts and sync live across every browser and desktop app where you sign in.

For how workspaces relate to Hubs, Workers, tiles, and tabs, see [Concepts & Topologies](/docs/getting-started/concepts/). For everything inside a workspace — tabs, splits, grids, and floating windows — see [Tabs & Layout](/docs/using/tabs-and-layout/).

## What a workspace holds

{{< tip-of-the-day >}}
Agents and terminals in other non-archived workspaces keep running in the background whenever you switch workspaces.
{{< /tip-of-the-day >}}

- You view one workspace at a time, while all other non-archived workspaces remain live in the background.
- Workspaces are strictly owner-only: only your account can view, edit, or delete them.
- Agent transcripts, terminal sessions, and files stay on the Worker. The Hub can read workspace titles and layout metadata, including the Worker and opaque ID of a pin. Your client retrieves the pinned path from the Worker over an encrypted channel. See [Security & Authentication](/docs/admin/security-and-auth/).

## Creating a workspace

{{< tip-of-the-day >}}
Keep private paths out of workspace titles — the Hub can read workspace titles while E2EE hides chats, terminals, and files.
{{< /tip-of-the-day >}}

{{< screenshot src="new-workspace-dialog" alt="New workspace with the title and destination section" caption="Create the workspace before choosing what to run." >}}

When no workspace is open, LeapMux shows the **New tab** launcher directly on the canvas — launching an agent, terminal, or browser tab automatically creates a new workspace with a generated three-word name. To create a named workspace up front, open the **New workspace** dialog in one of three ways:

1. Open the **`⋯`** actions menu on any non-archived workspace section header (such as **In progress**) and choose **New workspace...**.
2. Open that same **`⋯`** menu and pick a repository under **New workspace in** to pre-fill the Worker, path, and last-used git mode for a recent repository.
3. Press `⌥⌘N` / `Ctrl+Alt+N` when no dialog is open.

Keep the suggested title or enter a nonblank title. Choose **Create** to add an empty workspace to the selected section. The title is visible to the Hub. Keep private paths and prompts out of it.

You can do this with no Worker online. Type a draft while you connect a Worker. A recent repository supplies a private starting location for the launcher. You can also choose to pin it. LeapMux waits for you to confirm the launch before starting a process.

If the Hub does not confirm creation, retry the same request. Check the workspace list before abandoning an uncertain request. The first attempt might already have succeeded.

If the Hub confirms creation but the layout has not arrived, choose **Retry load**. LeapMux asks for the same workspace again. You can launch a tab when its layout appears.

### Pin a checkout or folder

{{< tip-of-the-day >}}
Pin a checkout from its sidebar `⋯` menu to keep New tab here and Inspect changes ready even after its last tab closes.
{{< /tip-of-the-day >}}

Choose **Pin checkout** or **Pin folder** from the location's menu. A pin keeps the row available after its last tab closes. Use **New tab here** to start from that exact location. Choose **Inspect changes** to check a pinned checkout without starting an agent. Pins grant no filesystem access to agents.

{{< screenshot src="checkout-pins" alt="Pinned checkout in the workspace sidebar with its location actions" caption="A pin keeps the checkout in this workspace when you close its last tab." >}}

If the Worker disconnects, the row may show its last known path. A new client shows **Pinned location · Worker offline**. Reconnect and choose **Retry**. If the folder was replaced, check the replacement and pin it explicitly. **Unpin** removes the shortcut even when the Worker is offline. It leaves files and running tabs alone.

The Worker checks the directory's identity each time it resolves the pin. On filesystems without a directory creation time, it relies on the file ID. If the filesystem reuses that ID after deletion, the Worker may be unable to distinguish a replacement at the same path.

Use **Retry pin change** when the Hub has not confirmed an edit. A second device can add another pin independently. Unpinning removes the pins you saw when you chose the action.

## Organizing workspaces in the sidebar

{{< tip-of-the-day >}}
Create custom sidebar sections from any section’s `⋯` menu, and double-click or press `F2` to rename a workspace.
{{< /tip-of-the-day >}}

{{< screenshot src="sidebar-workspaces" alt="LeapMux left sidebar showing workspaces, git worktree branch groups, Claude Code, Codex, and Antigravity tabs, Archived section, and connected Workers" caption="The left sidebar groups workspaces into collapsible sections and organizes each workspace's tabs by repository and git branch." >}}

The left sidebar organizes workspaces into collapsible **sections**. Three built-in sections structure your active work:

- **Needs attention** — appears automatically above **In progress** whenever any active workspace has an agent waiting on a permission/question/plan prompt, an error or exited terminal, or a completed root turn (and hides again once everything is addressed). Click any item to jump straight to that tab across workspaces, dismiss completed items individually or with **Clear done**, or press `⇧⌘A` / `Ctrl+Shift+A` to cycle through tabs needing attention.
- **In progress** — expanded by default; holds new workspaces unless you create them in a custom section.
- **Archived** — collapsed by default; holds read-only archived workspaces.

Inside each workspace, the sidebar groups root tabs under uniform **Place** headers — git checkouts (`<repo> / <branch>`), non-git folders (`~/dir`), standalone viewers (**Viewers**), and pending or offline tabs. Every checkout header carries branch actions and the **Repository** menu directly; workspace-wide **Collapse all groups** and **Expand all groups** live in the workspace menu.

Click any section header to collapse or expand it. Collapse state persists across reloads.

### Section header actions menu (`⋯`)

{{< tip-of-the-day >}}
Click a section’s `⋯` menu to filter or sort workspaces, reveal the active workspace, or start from a recent repo.
{{< /tip-of-the-day >}}

{{< screenshot src="workspace-section-menu" alt="LeapMux In progress section header actions menu showing New workspace, New workspace in recent repositories, Filter workspaces, Sort by, Collapse all, Expand all, Reveal active workspace, and New section" caption="Click the ⋯ actions button on any workspace section header to create, filter, sort, collapse, or organize workspaces." >}}

Every workspace section header — including **Archived** — has a **`⋯`** actions menu:

| Action | Availability | What it does |
| --- | --- | --- |
| **New workspace...** | Non-archived sections | Opens the **New workspace** dialog targeting this section. |
| **New workspace in** | Non-archived sections with recent repositories | Suggests a repository for the launcher after title confirmation. |
| **Filter workspaces** | All sections | Shows or hides a per-section filter input to narrow visible workspaces by title. |
| **Sort by** | All sections | Sets the sort criterion and direction (ascending or descending) for workspace sections. |
| **Collapse all** / **Expand all** | All non-empty sections | Collapses or expands every workspace tab tree in the section. |
| **Reveal active workspace** | Section holding the active workspace | Expands the section and scrolls the active workspace into view. |
| **Unarchive all** | Non-empty **Archived** section | Moves every archived workspace back to **In progress**. |
| **Empty archive...** | Non-empty **Archived** section | Permanently deletes every archived workspace after confirmation. |
| **New section...** | All sections | Creates a custom section to group related workspaces (for example, by project or sprint). |
| **Rename section...** | Custom sections | Renames a custom section. |
| **Delete section...** | Custom sections | Deletes a custom section after confirmation, moving its workspaces back to **In progress**. |

### Workspace rows and tab trees

{{< tip-of-the-day >}}
Click a tab inside an inactive workspace to jump straight to it, or drag a workspace onto Archived to freeze it.
{{< /tip-of-the-day >}}

The number in parentheses counts all open tabs in the workspace, including child tabs in collapsed groups. A workspace with no tabs or pins shows **Empty**. A workspace with only pins shows **No tabs**. Only rows with children have a disclosure button. The title selects the workspace independently of that button.

- **Click** a row to switch to that workspace.
- **Double-click** an active (non-archived) workspace row to rename it inline.
- Press **Space** to toggle disclosure, **Right** to expand or enter the tree, and **Left** to return or collapse it. Use **F2** to rename and **Shift+F10** for the menu.
- **Drag** a workspace row to reorder it or move it into another section. Dragging into **Archived** opens the archive confirmation dialog.

Clicking a tab inside an inactive workspace switches to that workspace and activates the tab.
Hover over a tab and click **⋯** to open its menu, or right-click the tab. On a touch screen, press and hold the tab.
In a non-archived workspace, double-click an agent or terminal tab to rename it inline. Middle-click a tab or click **×** to close it.

## Renaming, moving, archiving, and deleting

{{< tip-of-the-day >}}
Archive a workspace to stop processes while keeping transcripts read-only; Delete removes the workspace for good.
{{< /tip-of-the-day >}}

{{< screenshot src="workspace-context-menu" alt="LeapMux workspace context menu in the left sidebar showing repository paths and Rename, Archive, and Delete actions" caption="Open a workspace's context menu to rename, move between sections, archive, or delete it." >}}

Open a workspace row's **`⋯`** context menu (or right-click the row) to manage it:

- **Move to** — moves the workspace into **In progress** or any custom section without dragging.
- **Rename** — edits the title inline (`Enter` or click away to save, `Esc` to cancel). Archived workspaces cannot be renamed.
- **Archive** / **Unarchive** — freezes a workspace and moves it to **Archived**, or restores it to **In progress**.
- **Delete** — permanently removes the workspace after confirmation.

### Archiving a workspace

Archiving freezes a workspace as a read-only record without deleting its transcripts or layout:

- **Processes stop cleanly.** Archiving pauses agent input queues, cancels in-flight startups, stops every running agent and terminal process in that workspace, and closes any [Quake terminal](/docs/using/terminals/#quake-terminal) whose working directory has no remaining active tabs in other workspaces.
- **Read-only view.** While archived, you can inspect transcripts and layouts, but you cannot rename the workspace, open or close tabs, change branches, or edit the layout.
- **Unarchiving.** Choose **Unarchive** (or **Unarchive all** from the **Archived** section menu) to return the workspace to **In progress**, re-enable editing, and let its agents resume.

### Deleting a workspace

{{< callout type="warning" >}}
Deleting a workspace permanently removes the workspace, its pins, and its tabs, and cannot be undone. Use **Archive** when you want to stop running processes while keeping transcripts and layout history intact.
{{< /callout >}}

Confirming **Delete** removes the workspace, its pins, and its tabs. An offline Worker retires its tabs when it reconnects. Linked checkouts and Scratch folders stay on disk; use the reviewed [worktree deletion](/docs/using/worktrees-and-branches/#deleting-a-branch-or-worktree) action to remove a checkout.

## Switching workspaces

{{< tip-of-the-day >}}
Switch workspaces without losing typed composer or New Tab drafts — LeapMux restores your last active workspace on reload.
{{< /tip-of-the-day >}}

Select a workspace title to switch. A local draft keeps its text across switches and reloads. Archiving keeps pins and draft text but prevents launch. After deletion, recovered draft text stays available across reloads until you copy or discard it.

Your browser remembers the last active workspace per account and restores it on reload. If that workspace was deleted from another device, LeapMux falls back to your first non-archived workspace.

## Live sync across devices

{{< tip-of-the-day >}}
Workspaces sync layouts live across devices while focus and drafts stay local, and only your active window plays turn-end sounds.
{{< /tip-of-the-day >}}

LeapMux keeps every open workspace in sync across all browsers and desktop apps signed in to your account. Open the same workspace on a laptop and a phone, or in two browser windows, and structural changes stay aligned automatically with no toggle or manual sync step.

{{< callout type="info" >}}
**Solo Desktop** binds only to a local socket by default. To sync across a second device, enable **Network access** in [Configuration Guide](/docs/admin/configuration/) or connect LeapMux Desktop to a remote Hub in Distributed mode.
{{< /callout >}}

### What syncs and what stays local

| Syncs across your clients | Stays local to each client |
| --- | --- |
| Workspace creation, renaming, sections, archiving, deletion, and pin membership | Which workspace, tile, or tab is focused, plus launch drafts and pending launch controls |
| Tiling splits, grids, divider ratios, and tab order | Draft text typed into a chat composer before sending |
| Floating window position, size, opacity, and inner layout | Floating window stacking order (front-to-back) |
| Tab titles, file paths, and image tab references (over E2EE Worker channels) | Whether a Quake terminal panel is currently slid open |

If two clients edit the same layout property at the same moment, the latest change wins automatically with no merge prompt.

### Active client and turn-end sound

LeapMux tracks one presence signal per workspace: which client you most recently interacted with. When a coding agent finishes a turn, only that active client plays the turn-end sound so alerts do not ring on every open device simultaneously. All tabs and windows of one browser profile share a single login session and count as one client.

To mute a specific device regardless of focus, set **Turn-end sound** to **None** under **Preferences → Notifications** (see [Settings & Preferences](/docs/using/settings/)). LeapMux has no other presence features (no remote cursors, typing indicators, or viewer avatars).

### Sync troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| Layout changes do not appear on another device | Different workspaces selected, Solo Desktop has no network listener, or a lost connection | Confirm both clients point to the same Hub and workspace; reload the stale client. |
| Multiple devices play the turn-end sound | Presence has not settled after reconnect | Click inside the client you want active, or set **Turn-end sound** to **None** on secondary devices. |

For deeper diagnostics, see [Troubleshooting](/docs/reference/troubleshooting/).

## Related chapters

- [Coding Agents](/docs/using/coding-agents/) — open, chat with, and steer agents inside your workspaces.
- [Tabs & Layout](/docs/using/tabs-and-layout/) — splits, grids, floating windows, and tab management.
- [Worktrees & Branches](/docs/using/worktrees-and-branches/) — isolate each agent in its own git checkout.
- [CLI Guide](/docs/using/cli-guide/) — create, archive, and inspect workspaces from scripts.
