---
title: "Tabs"
description: "Open, switch, rename, close, reopen, and move the tabs of a workspace, group a tab under its parent, and find a tab that is gone."
type: docs
weight: 2
---

A tab holds one agent, one terminal, one web page, or one file. This page shows how to open, close, reopen, and move the tabs of a workspace.

Tabs sit in tiles. A tile is a rectangular area of the window with its own tab bar, and it shows one tab at a time. To see several tabs at once, [split the tile](/docs/workspace/layout/).

## Open a tab

{{< tip-of-the-day >}}
Double-click an empty part of the tab bar to open the launcher.
{{< /tip-of-the-day >}}

1. In the tab bar of a tile, click **New agent**, **New terminal**, or **New browser**. The **launcher** opens in the tile. The launcher is the form that starts a tab.
2. Fill in the form.
3. Click the button of the form, for example **Open Terminal**. The new tab replaces the form.

A narrow tile and a phone have one **+** button in place of the three buttons. Click it, and choose **Agent**, **Terminal**, or **Browser** in the launcher.

{{< screenshot src="tab-bar-more-menu" alt="Narrow tile with one + button and an open menu that lists agents, terminals with three shells, Browser, Reopen closed tab, and two Advanced options" caption="A narrow tile with the + button and the open arrow menu." >}}

The arrow beside the buttons opens a menu. Choose an agent or a shell there to start it at once, in the folder of the current tab.

The shortcut for an agent is `⌘N` / `Ctrl+N`, and for a terminal `⌘T` / `Ctrl+T`. In a web browser, use the buttons, because most browsers [keep these keys for themselves](/docs/preferences/keyboard-shortcuts/#keys-that-a-web-browser-keeps-for-itself).

To open a tab like one that you have, right-click its tab and choose **New Tab with Same Settings**:

- For an agent, LeapMux starts a new conversation with the same agent, folder, model, effort, and permissions. To keep the conversation too, use [**Fork Agent…**](/docs/agents/restart-and-fork/).
- For a terminal, LeapMux starts the same shell in the same folder. It does not run the first command again.

## Types of tabs

| Type | What it shows |
| --- | --- |
| Agent | [A conversation with a coding agent](/docs/agents/chat/) |
| Terminal | [A shell](/docs/workspace/terminals/) |
| Browser | [A live web page that you and your agents use](/docs/workspace/browser/) |
| File | [A file or its Git diff, read-only](/docs/workspace/files-and-diffs/) |
| Image | An image from the answer of an agent |
| Artifact | [One version of a report, a diagram, or a file](/docs/workspace/artifacts/) |
| Artifacts Library | [All your artifacts](/docs/workspace/artifacts/) |
| Usage | [Tokens, costs, and limits](/docs/agents/usage/). A workspace has at most one. |

## Switch between tabs

- **In the same tile:** Click the tab. The keys `⌘[` and `⌘]` / `Ctrl+[` and `Ctrl+]` go to the previous and the next tab.
- **In another tile or workspace:** Click the tab in the left sidebar.
- **On a phone:** Tap the name of the current tab at the top to see the tabs of this tile. For a tab of another tile, open the left sidebar.

When a tab bar has more tabs than fit, scroll it with the mouse wheel.

A dot on a tab marks something that you did not see yet. The dot disappears when you open the tab. A script or an agent can also show a short status and its progress on a tab (see [Commands Inside a Tab](/docs/cli/inside-a-tab/)).

## Rename a tab

{{< tip-of-the-day >}}
Double-click an agent or a terminal tab to rename it. An agent that saves a plan names its tab after the plan, but only while the tab has its generated name.
{{< /tip-of-the-day >}}

Double-click an agent or a terminal tab, type a name, and press `Enter`. Other tabs take their name from what they show, so you cannot rename them.

A new agent tab has a generated name, such as `Agent Gabe`. When the agent saves a plan, the tab gets the title of the plan. LeapMux never changes a name that you typed.

## Close a tab

{{< tip-of-the-day >}}
Middle-click a tab or press [[cmd:app.closeActiveTab]] to close it. LeapMux asks first when an agent still works or a terminal still runs a program.
{{< /tip-of-the-day >}}

Click **×** on the tab, or middle-click it. You can also press `⌘W` / `Ctrl+W`, but a web browser can use this key to close its own page.

When the tab closes, its agent or its shell stops. Your files stay on disk.

LeapMux asks you first in these cases:

| Dialog | When it opens |
| --- | --- |
| **Close tab** | The agent still works, or the terminal still runs a program. |
| **Close last tab** | The tab is the last one of a worktree, or of a branch with work that you can lose. See [Close the last tab of a checkout](/docs/workspace/close-and-delete-worktrees/#close-the-last-tab-of-a-checkout). |
| **Close tabs** | The tab has child tabs, or you close a tile that has tabs. |

{{< screenshot src="busy-tab-close-dialog" alt="Close tab dialog with the text This agent is still working. Closing the tab stops it. and the buttons Cancel and Close Anyway" caption="LeapMux asks before it stops an agent that works." >}}

In the first two dialogs, **Close Anyway** needs a second click, so that you do not close a tab by accident.

You cannot close a tab of an archived workspace. Unarchive the workspace first.

## Reopen a closed tab

{{< tip-of-the-day >}}
Press [[cmd:app.reopenClosedTab]] to reopen the tab that you closed last. An agent continues its earlier conversation.
{{< /tip-of-the-day >}}

Use one of these ways to reopen the tab that you closed last:

- Open the arrow menu of the tab bar and choose **Reopen closed tab**.
- Right-click a tab and choose **Reopen Closed Tab**.
- Press `⇧⌘T` / `Ctrl+Shift+T`. A web browser keeps this key for itself, so use a menu there.
- Click **Undo** in the message that shows for 5 seconds after you close a tab. LeapMux shows this message only when it closed the tab without a dialog.

Do this again to reopen the tab that you closed before it. Each browser keeps its own list: the last 20 closed tabs of each workspace, for up to 30 days.

| Closed tab | What you get back |
| --- | --- |
| Agent | The conversation, in the same folder |
| Agent without a conversation | A draft with the same settings |
| Terminal | A new shell in the same folder, without the old output |
| Browser | The same address |
| File, image, or artifact | The same view |
| Parent with its child tabs | All of them, in the same group |

LeapMux cannot reopen a tab while its machine is offline. The list does not hold a tab whose worktree you deleted with it.

## Move a tab

{{< tip-of-the-day >}}
Drag a tab onto a workspace in the left sidebar to move it there. An agent continues to work during the move.
{{< /tip-of-the-day >}}

Drag the tab to one of these places:

- **Another tab of the same tile**, to change the order
- **The tab bar of another tile**, to move it to that tile
- **A workspace in the left sidebar**, to move it to that workspace

The middle and the edges of a tile accept no tab. To put a tab beside another one, split the tile first.

## Open a child tab

{{< tip-of-the-day >}}
Right-click an agent and choose New Child Tab… to keep a helper agent or a terminal under it in the sidebar.
{{< /tip-of-the-day >}}

A child tab is a tab that the sidebar shows under its parent. Use it for a helper of a longer task, such as a reviewer or a test run. A child tab can use another machine, repository, or branch than its parent.

1. Right-click the tab of an agent or a terminal. On a touch screen, press and hold it.
2. Choose **New Child Tab…**.
3. In the launcher, choose **Agent**, **Terminal**, or **File**, and open the tab.

To change the group of a tab that is open, use the same menu:

- **Make Child Tab…** puts the tab under a parent. You can also drag the tab in the sidebar onto an agent or a terminal.
- **Change Tab Parent…** selects another parent.
- **Move to Top Level** removes the tab from its parent.

Only an agent or a terminal can be a parent. A child agent makes no turn-end sound. Its requests and its errors still show in the [list of updates](/docs/workspace/workspaces/#see-which-tabs-need-you). When you move a child tab to another workspace without its parent, it becomes a top-level tab.

When you close a parent, LeapMux closes all its child tabs too. The **Close tabs** dialog lists them first, with the work that stops. To keep a child tab open, move it to the top level before you close the parent.

## Drafts

A draft is a tab that you did not start yet. When you type in the launcher and go to another tab, LeapMux keeps the draft in the tab bar. A dot marks a draft with changes.

- Drafts stay in this browser for up to 30 days, also after a reload. Other devices do not show them.
- A file that you attached to a draft does not stay after a reload.
- If you typed something for an agent and then open a terminal, LeapMux keeps the unused text as a closed draft. Click **Restore** in the message, or use **Reopen closed tab**.
- `Esc` closes the draft. **Undo** and **Reopen closed tab** bring back a draft with changes.

If you close a tile with drafts that you edited, LeapMux asks what to do with them. Choose **Move Drafts to Surviving Tile** to keep them.

## If something goes wrong

### A tab is gone

Check these causes in this order:

1. **The tab is in another workspace.** Look for it below the other workspaces in the left sidebar.
2. **The tab is in another tile or in a floating window.** Click the row of the tab in the sidebar to go to it.
3. **You closed the tab.** Choose **Reopen closed tab** on the device where you closed it. If an agent or a script closed the tab, it is not in the list. Start a new agent in the same folder and [resume its session](/docs/agents/restart-and-fork/).
4. **The workspace is archived.** Look for the workspace in the **Archived** section, and unarchive it.

### LeapMux did not confirm that a tab opened

The connection can fail while a tab opens. The agent or the shell can then run although you see no tab, so do not start it a second time. Open the launcher, find **Pending launches**, and click **Retry Same Launch**. LeapMux asks for the result of the first launch, and does not send your message or your command again.

### The machine of a tab is offline

You can close the tab. LeapMux then asks nothing, because it cannot check the agent or the files. The agent or the shell stops when the machine connects again.

## Related

- [Tiles and Floating Windows](/docs/workspace/layout/): see several tabs at the same time.
- [Start an Agent](/docs/agents/start-an-agent/): the fields of the launcher for an agent.
- [Workspace and tab commands](/docs/reference/commands/workspaces-and-tabs/): open, move, and close tabs from a script.
