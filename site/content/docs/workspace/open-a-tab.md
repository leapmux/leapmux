---
title: "Open a Tab"
description: "Open an agent, a terminal, or a web page in a new tab: use the launcher, choose the folder, group a tab under its parent, and find a draft again."
type: docs
weight: 2
---

A new agent, terminal, or web page starts in a tab of its own. This page shows how to open one, in which folder it starts, and how to keep a helper tab under its parent.

To close, reopen, or move a tab that is open, see [Tabs](/docs/workspace/tabs/).

## Use the launcher

{{< tip-of-the-day >}}
Double-click an empty part of the tab bar to open the launcher.
{{< /tip-of-the-day >}}

1. In the tab bar of a tile, click **New Agent**, **New Terminal**, **New Browser**, or **New Computer**. The **launcher** opens in the tile. The launcher is the form that starts a tab.
2. Fill in the form.
3. Click the button of the form, for example **Open Terminal**. The new tab replaces the form.

In the manual order, a new tab follows the tab you opened it from when both are unpinned and belong to the same list. Otherwise it goes last in its list. An [automatic sort](/docs/workspace/workspaces/#arrange-the-rows) can put it elsewhere.

A narrow tile and a phone have one **+** button in place of the four buttons. Click it, and choose **Agent**, **Terminal**, **Browser**, or **Computer** in the launcher.

{{< screenshot src="tab-bar-more-menu" alt="Narrow tile with one + button and an open menu that lists agents, terminals with three shells, Browser, Side Chats, Reopen Closed Tab, and two Advanced options" caption="A narrow tile with the + button and the open arrow menu." >}}

The arrow beside the buttons opens a menu. Choose an agent or a shell there to start it at once, in the folder of the current tab.

The shortcut for an agent is `⌘N` / `Ctrl+N`, and for a terminal `⌘T` / `Ctrl+T`. In a web browser, use the buttons, because most browsers [keep these keys for themselves](/docs/preferences/keyboard-shortcuts/#keys-that-a-web-browser-keeps-for-itself).

To open a tab like one that you have, right-click its tab and choose **New Tab with Same Settings**:

- For an agent, LeapMux starts a new conversation with the same agent, folder, model, effort, and permissions. To keep the conversation too, use [**Fork Agent…**](/docs/agents/restart-and-fork/).
- For a terminal, LeapMux starts the same shell in the same folder. It does not run the first command again.

### The folder of a new tab

The place where you open a tab decides its machine and its folder:

| Where you open the tab | Where it starts |
| --- | --- |
| The tab bar, or a shortcut such as `⌘N` / `Ctrl+N` | In the folder of the current tab of that tile |
| The menu of a tab | In the folder of that tab |
| The menu of a checkout in the left sidebar | In the top folder of the checkout |
| The menu of a folder | In that folder |
| An empty tile, or a tab without a folder, such as **Usage** | In the folder that you chose last in the launcher on that machine |

A terminal from the menu of a folder starts its shell in that folder, but the tab itself keeps the folder of the tab that you opened it from. So **New Agent** from this terminal starts in the folder of the tab, not in the folder of the shell.

The launcher shows the folder, so you can choose another one before the start. When the current tab is in a worktree, the new tab starts in the same worktree with **Use Current State**.

When the folder of the current tab is gone, the launcher shows the folder that you chose last on that machine. When the machine is offline, the launcher selects a machine that is online and shows the folder that you chose last there. If you did not choose a folder yet, it shows your home folder.

LeapMux remembers only a folder that you choose in the launcher. A tab that starts in the folder of another tab does not change it.

## Open a child tab

{{< tip-of-the-day >}}
Right-click an agent and choose New Child Tab… to keep a helper agent or a terminal under it in the sidebar.
{{< /tip-of-the-day >}}

A child tab is a tab that the sidebar shows under its parent. Use it for a helper of a longer task, such as a reviewer or a test run. A child tab can use another machine, repository, or branch than its parent.

1. Right-click the tab of an agent or a terminal. On a touch screen, press and hold it.
2. Choose **New Child Tab…**.
3. In the launcher, choose **Agent**, **Terminal**, or **File**, and open the tab.

To change the group of a tab that is open, use the same menu:

- **Make Child Tab…** puts the tab under a parent. You can also drag the sidebar row onto the middle of an agent or a terminal. Use the edges to [change the order](/docs/workspace/tabs/#move-a-tab).
- **Change Tab Parent…** selects another parent.
- **Move to Top Level** removes the tab from its parent.

Only an agent or a terminal can be a parent. A child tab that you open in the app uses **Normal** notifications. A child tab that an agent or a script opens with `--child` or `--parent` starts in **Delegated to Parent** mode, so its parent handles its alerts until you take over or the parent stops (see [Tabs](/docs/workspace/tabs/#tab-notifications)). When you move a child tab to the top level or to another workspace without its parent, a delegated tab returns to **Normal**.

When you close a parent, LeapMux closes all its child tabs too. The **Close Tabs** dialog lists them first, with the work that stops. To keep a child tab open, move it to the top level before you close the parent.

## Drafts

A draft is a tab that you did not start yet. When you type in the launcher and go to another tab, LeapMux keeps the draft in the tab bar. A dot marks a draft with changes.

- Drafts stay in this browser for up to 30 days, also after a reload. Other devices do not show them.
- A file that you attached to a draft does not stay after a reload.
- If you typed something for an agent and then open a terminal, LeapMux keeps the unused text as a closed draft. Click **Restore** in the message, or use [**Reopen Closed Tab**](/docs/workspace/tabs/#reopen-a-closed-tab).
- `Esc` closes the draft. **Undo** and **Reopen Closed Tab** bring back a draft with changes.

If you close a tile with drafts that you edited, LeapMux asks what to do with them. Choose **Move Drafts to Surviving Tile** to keep them.

You can keep typing while the Hub checks a layout change. Only a launch that needs the new tile waits for confirmation. You can open a tab in another unchanged tile.

If the Hub refuses the change, the draft returns to its original tile with your edits. If LeapMux cannot confirm where to open the tab, check the tile before you click **Use This Tile** and start the tab.

## If LeapMux did not confirm that a tab opened

The connection can fail while a tab opens. The agent or the shell can then run although you see no tab, so do not start it a second time. Open the launcher, find **Pending launches**, and click **Retry Same Launch**. LeapMux asks for the result of the first launch, and does not send your message or your command again.

## Related

- [Start an Agent](/docs/agents/start-an-agent/): the fields of the launcher for an agent.
- [Tabs](/docs/workspace/tabs/): switch between tabs, and close, reopen, or move them.
- [Workspace and tab commands](/docs/reference/commands/workspaces-and-tabs/): open a tab from a script.
