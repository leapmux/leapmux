---
title: "Tabs"
description: "Switch, rename, close, reopen, and move the tabs of a workspace, and find a tab that is gone."
type: docs
weight: 3
---

A tab shows one item, such as a conversation with an agent or a file. This page shows how to switch between the tabs of a workspace, and how to close, reopen, and move them. To start a new one, see [Open a Tab](/docs/workspace/open-a-tab/).

Tabs sit in tiles. A tile is a rectangular area of the window with its own tab bar, and it shows one tab at a time. To see several tabs at once, [split the tile](/docs/workspace/layout/).

## Types of tabs

| Type | What it shows |
| --- | --- |
| Agent | [A conversation with a coding agent](/docs/agents/chat/) |
| Terminal | [A shell](/docs/workspace/terminals/) |
| Browser | [A live web page that you and your agents use](/docs/workspace/browser/) |
| Computer | [A desktop that you and your agents use](/docs/workspace/computer/) |
| File | [A file or its Git diff, read-only](/docs/workspace/files-and-diffs/) |
| Image | An image from the answer of an agent |
| Artifact | [One version of a report, a diagram, or a file](/docs/workspace/artifacts/) |
| Artifact Group | [A folder of related artifacts](/docs/workspace/artifact-groups/) |
| Artifacts Library | [All your artifacts](/docs/workspace/artifacts/) |
| Usage | [Tokens, costs, and limits](/docs/agents/usage/). A workspace has at most one. |
| Side Chats | [Your questions beside the conversations of your agents](/docs/agents/side-chats/#find-a-side-chat-again). A workspace has at most one. |
| Memory | [Shared entries, instructions and roles](/docs/workspace/shared-memory/). A workspace has at most one. |
| Automation | [Runs, configuration and versions of a saved Automation](/docs/automations/runs/) |
| Previous Attempt | [The read-only conversation before a switch of agent](/docs/agents/restart-and-fork/#switch-agents-with-failover) |
| Overview | [Work in progress and recent activity](/docs/workspace/attention/#open-overview). A workspace has at most one. |
| Search | [One search and its results](/docs/workspace/search/#compare-searches). You can compare several in different tiles. |

[Preferences](/docs/preferences/settings/) opens in a tab of the current window. It stays beside the workspace when you switch workspaces on a wide screen.

## Switch between tabs

- **In the same tile:** Click the tab. The keys `⇧⌘[` and `⇧⌘]` / `Ctrl+Shift+[` and `Ctrl+Shift+]` go to the previous and the next tab. In LeapMux Desktop, `Ctrl+Shift+Tab` and `Ctrl+Tab` do the same.
- **Back and forward through history:** Press `⌘[` and `⌘]` on macOS, or `Alt+←` and `Alt+→` on Windows and Linux, or use **Go Back** and **Go Forward** in the title bar. See [Navigate back and forward](#navigate-back-and-forward).
- **In another tile or workspace:** Click the tab in the left sidebar.
- **On a phone:** Tap the name of the current tab at the top to see the tabs of this tile. For a tab of another tile, open the left sidebar.

When a tab bar has more tabs than fit, scroll it with the mouse wheel.

The tab bar underlines the selected tab. A checkmark identifies the current tab in the sidebar and in the list on a phone.

A dot on a tab marks something that you did not see yet. The dot disappears when you open the tab.

A script or an agent can [show a status on its tab](/docs/cli/inside-a-tab/). When it reports a percentage, the badge fills as the work progresses. On a phone, tap the tab name to see the percentage that the ring shows.

Hover over a tab title or status badge to see the full title, status, and progress. You can also see whether the tab is pinned and how many direct child tabs it has.

For an agent, hover over its icon, title, or status badge in the tab bar, the tab list, or the sidebar. **Agent Info** shows the session details and any status badge without switching tabs. Move the pointer into the card. Click the copy button next to the value you want.

When a [child tab](/docs/workspace/open-a-tab/#open-a-child-tab) uses a different checkout or folder than its parent, the sidebar shows a branch or folder icon before the child tab’s title. Hover over the icon to see the location. In a workspace that is not archived, click the icon to open the menu for that location.

## Navigate back and forward

LeapMux keeps a back-and-forward trail of the places you visit across workspaces, tabs, and views inside tabs.

### Step back and forward

- **Keyboard:** Press `⌘[` and `⌘]` on macOS, or `Alt+←` and `Alt+→` on Windows and Linux. On macOS, `⌘←` and `⌘→` also step back and forward outside text fields, editors, and terminals, and `⌃-` and `⌃⇧-` work everywhere. Hardware `BrowserBack` and `BrowserForward` keys work everywhere except when running LeapMux in Firefox.
- **Mouse:** Click the Back and Forward side buttons on your mouse.
- **Title bar and menu:** Click **Go Back** and **Go Forward** in the title bar. In LeapMux Desktop on macOS, the **Go** menu in the menu bar holds the same commands.
- **On a phone:** Open the top-left menu for **Go Back**, **Go Forward**, and **Navigation History…**, or use the **Go Back** and **Go Forward** arrows at the top of the tab list.

### Jump to an earlier place

Right-click or press and hold **Go Back** or **Go Forward** in the title bar to open **Navigation History**, then click any visit to jump directly to it. Forward visits appear above the divider, the current visit has a checkmark, and older visits appear below. When the list holds more than 8 visits, a filter field appears at the top.

{{< screenshot src="navigation-history-popover" alt="The title bar with Go Back and Go Forward arrows beside the open Navigation History list showing Test shell above the divider, backoff.go with lines L12-L16 checked as current, and Check retries and Telemetry below." caption="Right-click or press and hold Go Back or Go Forward in the title bar to jump to any recent visit." >}}

You can also open the [command palette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) (`⌘K` / `Ctrl+K` or `Shift` twice) and pick an entry under **Navigation History**, which sits directly below items that need attention. To open the **Navigation History** list from the keyboard, give **Show Navigation History…** a key in **Preferences → Keyboard Shortcuts**.

{{< screenshot src="command-palette-navigation-history" alt="The Command Palette showing the Navigation History section at the top with backoff.go at Payments #L12-L16 highlighted, followed by Check retries and Telemetry, above Workspaces and tabs and Commands." caption="Recent visits appear at the top of the command palette with their workspace and in-tab location." >}}

### What history restores

- **Workspaces, tabs, and drafts:** Stepping back or forward switches workspaces, opens drafts, and focuses the tab you visited. When the target tab is already visible in another split tile, LeapMux focuses that tile and shows a brief highlight ring around it.
- **Locations inside tabs:** History restores your place inside a tab, including chat scroll positions and jumps, file locations (paths, selected lines, diffs, and scroll positions), artifact group files, usage views, and the selected side chat. To return only to where you started jumping inside the current chat, use **Go Back in Chat** (`⌥⌘B` / `Ctrl+Alt+B`).
- **Browser tabs:** While a [browser tab](/docs/workspace/browser/) has focus, stepping back or forward moves through that web page’s own history first. Once the page reaches the start or end of its history, the next step continues through your LeapMux history.

### Local to each window

Navigation history stays local to each window and web browser profile and does not sync across devices. LeapMux keeps up to 100 visits in memory and saves the last 50 visits across page reloads of that window.

## Tab notifications

Right-click an agent or a terminal tab and open **Notifications** to choose how LeapMux alerts you for that tab:

- **Normal:** Shows the unread dot, the [list of updates](/docs/workspace/attention/), the turn-end sound, and desktop alerts for terminals. Tabs that you open in the app start in this mode, including child tabs.
- **Delegated to Parent:** Available on a [child tab](/docs/workspace/open-a-tab/#open-a-child-tab). Suppresses the unread dot, the list of updates, the turn-end sound, and terminal desktop alerts while the parent tab is active. If the child waits for an approval prompt or a question and the parent stops or stays idle, LeapMux surfaces that prompt to you. Sending a message or typing into the tab switches it back to **Normal**. Moving the tab to the top level or to another workspace without its parent also switches it to **Normal**.
- **Muted:** Suppresses every notification for the tab, including approval prompts and `leapmux notify` messages from that tab, until you change the mode again. A [review card or question about shared memory, roles, or launch defaults](/docs/workspace/attention/#review-changes-to-memory-roles-and-launch-defaults) and a waiting [Automation run](/docs/automations/runs/#notifications-and-attention) still show in the list, because only you can review or answer them.

A muted tab shows a crossed-out bell beside its title in the sidebar and in the tab bar. A delegated tab shows a return arrow beside its title.

## Rename a tab

{{< tip-of-the-day >}}
Double-click an agent or a terminal tab to rename it. An agent that saves a plan names its tab after the plan, but only while the tab has its generated name.
{{< /tip-of-the-day >}}

Double-click an agent or a terminal tab, type a name, and press `Enter`. Other tabs take their name from what they show, so you cannot rename them.

A new agent tab has a generated name, such as `Agent Gabe`. When the agent saves a plan, the tab gets the title of the plan. LeapMux never changes a name that you typed.

## Pin a tab

Pin a tab to keep it at the front of its list and protect it from closing. Right-click the tab in the tab bar or the left sidebar and choose **Pin Tab**. You can also give **Toggle Pin Tab** a key in **Preferences → Keyboard Shortcuts**.

- **Ordering:** Pinning a tab puts it last among pinned tabs at the same level in the manual order. An automatic sort still applies within each set of tabs.
- **Narrow tiles:** Normal tiles keep the full tab title beside the pin icon. Narrow icon-only tiles show both the tab icon and the pin icon.
- **Close protection:** Pinned tabs hide **×**, ignore middle-click and `Delete`, and disable **Close** in the tab menu. LeapMux also refuses to close a parent tab, a tile, a floating window, or a worktree while any tab inside it is pinned, and automatic [Automation cleanup](/docs/automations/runs/#cleanup-of-old-runs) keeps a run whose tab is pinned. **Close All Viewers** skips pinned viewer tabs. When you delete a workspace, its pinned tabs close too.
- **Moving tabs:** Use **Move to Tile**, drag the sidebar row to another workspace, or choose **Move Tabs** when you close a tile. The tab stays pinned in the new tile.

To unpin a tab, right-click it and choose **Unpin Tab**, or press your key for **Toggle Pin Tab**. You can close the tab again. In the manual order, it moves to the start of the unpinned tabs.

You cannot pin or unpin a tab of an archived workspace. Unarchive the workspace first.

## Close a tab

{{< tip-of-the-day >}}
Middle-click a tab or press [[cmd:app.closeActiveTab]] to close it. LeapMux asks first when an agent still works or a terminal still runs a program.
{{< /tip-of-the-day >}}

Click **×** on the tab, or middle-click it. You can also press `⌘W` / `Ctrl+W`, but a web browser can use this key to close its own page.

When the tab closes, its agent or its shell stops. Your files stay on disk. The virtual desktop of a Computer tab ends with its tab. Its applications end too, and you lose their unsaved work.

LeapMux asks you first in these cases:

| Dialog | When it opens |
| --- | --- |
| **Close Tab** | The agent still works, or the terminal still runs a program. Or a Computer tab has a virtual desktop or a recording. |
| **Close Last Tab** | The tab is the last one of a worktree, or of a branch with work that you can lose. See [Close the last tab of a checkout](/docs/workspace/close-and-delete-worktrees/#close-the-last-tab-of-a-checkout). |
| **Close Tabs** | The tab has [child tabs](/docs/workspace/open-a-tab/#open-a-child-tab), or you close a tile that has tabs. |

{{< screenshot src="busy-tab-close-dialog" alt="Close Tab dialog with the text This agent is still working. Closing the tab stops it. and the buttons Cancel and Close Anyway" caption="LeapMux asks before it stops an agent that works." >}}

In the first two dialogs, **Close Anyway** needs a second click, so that you do not close a tab by accident.

You cannot close a tab of an archived workspace. Unarchive the workspace first.

## Reopen a closed tab

{{< tip-of-the-day >}}
Press [[cmd:app.reopenClosedTab]] to reopen the tab that you closed last. An agent continues its earlier conversation.
{{< /tip-of-the-day >}}

Use one of these ways to reopen the tab that you closed last:

- Open the arrow menu of the tab bar and choose **Reopen Closed Tab**.
- Right-click a tab and choose **Reopen Closed Tab**.
- Press `⇧⌘T` / `Ctrl+Shift+T`. A web browser keeps this key for itself, so use a menu there.
- Click **Undo** in the message that shows for 5 seconds after you close a tab. LeapMux shows this message only when it closed the tab without a dialog.

Do this again to reopen the tab that you closed before it. Each browser keeps its own list: the last 20 closed tabs of each workspace, for up to 30 days.

| Closed tab | What you get back |
| --- | --- |
| Agent | The conversation, in the same folder |
| Agent of an [Automation run](/docs/automations/runs/#what-belongs-to-a-run-and-when-it-ends) that ended | The conversation. The agent program starts when you send a message. |
| Agent without a conversation | A draft with the same settings |
| Terminal | A new shell in the same folder, without the old output |
| Browser | The same address |
| File, image, or artifact | The same view |
| Artifact group | The gallery of the group |
| Memory or Overview | The view, with its initial selection |
| Automation | The runs of the saved Automation |
| Previous Attempt | The same conversation, if it is still available |
| Search | A new search with an empty query |
| Parent with its child tabs | All of them, in the same group |

LeapMux cannot reopen a tab while its machine is offline. The list does not hold a tab whose worktree you deleted with it.

## Move a tab

{{< tip-of-the-day >}}
Drag an agent’s row onto another workspace in the sidebar to move it while it works.
{{< /tip-of-the-day >}}

The sidebar sets the order. Read it from top to bottom, including the children of closed groups. Each tile shows its own tabs in that order, with all its pinned tabs first. A pinned child can therefore appear before its parent in the tab bar. The list on a phone uses the same order.

Drafts stay beside the tabs where you opened them. They have no sidebar row. When a draft opens a tab, the new tab gets its own row in the sidebar.

| To | Do this |
| --- | --- |
| Change the order | [Choose Manual for Tabs](/docs/workspace/workspaces/#arrange-the-rows). Drag a sidebar row to the top or bottom edge of another row under the same parent or in the same location. Keep pinned and unpinned tabs separate. |
| Move a parent and its children in the list | Drag the parent. The drop line after another parent appears below all of that parent’s children. |
| Make a tab a child | Drop it on the middle of an agent or terminal when you see **Make Child of** and the title. |
| Move to a different tile or floating window | Right-click the tab, choose **Move to Tile**, and select a destination by its position and current tab. To add a destination, [split a tile](/docs/workspace/layout/) first. The sidebar order stays the same. |
| Move to another workspace | Drag the sidebar row onto that workspace. Check the parent links afterward. |

On a phone, tap the current tab at the top and choose **Arrange in Sidebar**. Drag the grip on the right. Press and hold a tab to open its menu. On a keyboard, focus a sidebar row and press `⌥↑` or `⌥↓` / `Alt+↑` or `Alt+↓`. Press `Esc` to cancel a drag.

### Move a checkout to its own workspace

Give a checkout its own workspace when one workspace holds two pieces of work. Open the **`⋯`** menu of the checkout in the sidebar, and choose one of these:

- **Move Checkout to New Workspace** moves all tabs of the checkout to a new workspace and opens it. The title is the branch, or the name of the repository folder when the checkout is on the default branch or on no branch.
- **Archive Checkout Tabs…** moves the tabs too, and then archives the new workspace. The agents and terminals in these tabs stop.

The menu has these commands only when the workspace has tabs in another location also. If LeapMux cannot move a tab, a message says how many tabs did not move. The new workspace then opens, and LeapMux does not archive it.

On the command line, `leapmux workspace move-checkout <workspace> <path>` moves the tabs of a checkout. Add `--archive` to archive the new workspace.

## If something goes wrong

### The order changed

LeapMux shows a move before the Hub confirms it. If the Hub refuses a move, LeapMux restores the order and keeps later moves that still apply. If you see "The order changed", check the rows and move the tab again.

If the Hub did not confirm a move, check the current order before trying again. For a checkout move, check both workspaces and the parent links. LeapMux leaves the new workspace open when it cannot confirm every change.

You can keep editing a draft while LeapMux checks its tile (see [Drafts](/docs/workspace/open-a-tab/#drafts)).

### A location has no grip

Your device asks the Worker over the encrypted channel to identify each checkout or folder. The Hub stores the order by ID and does not need the paths. If the Worker is offline, you can move only locations that this device already knows. Start the Worker to identify the others. For a pin that still shows a warning, see [A pinned location shows a warning](/docs/workspace/workspaces/#a-pinned-location-shows-a-warning).

### A tab is gone

Check these causes in this order:

1. **The tab is in another workspace.** Look for it below the other workspaces in the left sidebar.
2. **The tab is in another tile or in a floating window.** Click the row of the tab in the sidebar to go to it.
3. **You closed the tab.** Choose **Reopen Closed Tab** on the device where you closed it. If an agent or a script closed the tab, it is not in the list. Start a new agent in the same folder and [resume its session](/docs/agents/restart-and-fork/).
4. **The workspace is archived.** Look for the workspace in the **Archived** section, and unarchive it.

### The machine of a tab is offline

You can close the tab. LeapMux then asks nothing, because it cannot check the agent or the files. The agent or the shell stops when the machine connects again.

## Related

- [Tiles and Floating Windows](/docs/workspace/layout/): see several tabs at the same time.
- [Open a Tab](/docs/workspace/open-a-tab/): the launcher, the folder of a new tab, child tabs, and drafts.
- [Workspace and tab commands](/docs/reference/commands/workspaces-and-tabs/): move and close tabs from a script.
