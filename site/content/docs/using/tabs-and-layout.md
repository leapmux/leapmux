---
title: "Tabs & Layout"
description: "Arrange your workspace canvas in LeapMux with agent, terminal, browser, file, image, and artifact tabs. Build splits and grids, pop out floating windows, and switch between desktop and mobile layouts."
type: docs
weight: 6
---

The center of every workspace is a tiling canvas. Divide it into **tiles** (rectangular panes), fill each tile with **tabs**, arrange tiles into splits or grids, or pop any tab out into a draggable **floating window**. Your tiling tree, tabs, and floating window geometry sync live across all of your devices (while active focus and window stacking order stay local). See [Workspaces](/docs/using/workspaces/#live-sync-across-devices) for sync details.

{{< screenshot src="tabs-tiling-layout" alt="LeapMux tiled workspace showing a coding agent chat pane, inline file diff viewer, and integrated terminal side by side" caption="Tiled split panes keep a coding agent chat, an inline diff viewer, and a shell terminal visible together." >}}

## Tabs

{{< tip-of-the-day >}}
Double-click empty space on any tab bar to open a new tab, or double-click any agent or terminal tab to rename it inline.
{{< /tip-of-the-day >}}

LeapMux supports seven tab kinds:

| Tab kind | What it holds | Learn more |
| --- | --- | --- |
| **Agent** | A coding-agent conversation and composer | [Coding Agents](/docs/using/coding-agents/) |
| **Terminal** | A live shell pseudo-terminal (PTY) session | [Terminals](/docs/using/terminals/) |
| **Browser** | A live web page that a browser on the Worker renders, for you and your agents | [Browser Tabs](/docs/using/browser/) |
| **File** | A read-only file viewer or inline git diff | [File Browser](/docs/using/file-browser/) |
| **Image** | A zoomable viewer for inline images opened from agent tool results | [Coding Agents](/docs/using/coding-agents/#images-in-tool-results) |
| **Artifact** | A viewer for one saved revision of a report, diagram, chart, table, or file | [Interactive Artifacts](/docs/using/interactive-artifacts/) |
| **Artifacts Library** | A full-tab sortable catalog of saved artifacts with multi-select hide and restore | [Interactive Artifacts](/docs/using/interactive-artifacts/#browse-the-artifacts-library-and-promote-files) |

Each tile displays a **tab bar** along the top and shows one active tab at a time.

### Opening tabs

{{< tip-of-the-day >}}
Nest a helper tab under an agent with Options → Child tab (or New child tab…), even on another Worker or branch.
{{< /tip-of-the-day >}}

Click **+** or double-click empty tab-bar space to open the launcher in this tile. Choose **Agent**, **Terminal** or **Browser**. The arrow beside **+** opens the menu. A provider or shell button can launch directly when the Worker and folder are known.

To reuse a setup, right-click an agent or terminal in the tab bar or workspace sidebar and choose **New Tab with Same Settings**. On a touch screen, long-press the tab. The new tab opens beside the original on the same Worker and keeps the same parent.

- **Agent** starts a fresh conversation with the same provider, directories, model, effort, permissions, and other saved options. To copy the conversation too, choose **Fork Agent…** instead.
- **Terminal** starts a new shell with the same shell program, working directory, and start directory. It does not rerun the initial command or follow a later `cd`.

To keep the tab and resume its saved conversation, choose [**Restart Agent…**](/docs/using/coding-agents/#restarting-an-agent). Right-click or long-press the tab, or focus it and press `Shift+F10` or the Menu key. Use the arrow keys and Enter to choose the action. Review **This Tab**, **This Worker** or **All Workers**. Nesting a tab does not prevent restart if the agent owns its own process. A provider-managed child shares the root process.

A Hermes root offers the Worker owner **Restart Hermes Gateway…** instead. Review **This Worker** or **All Workers**. [Gateway restart](/docs/admin/managing-workers/#restarting-a-hermes-gateway) affects every served profile.

In **Options**, choose **Child tab** and select a parent agent or terminal. The parent's **New child tab…** action also offers **File**. File, image, artifact and provider-native transcript tabs cannot be parents.

A child can use a different Worker, repository, branch, worktree, or working directory. The workspace sidebar keeps the child nested under its parent and displays an interactive checkout or folder pill on the child row instead of creating a duplicate checkout group. The child keeps its own checkout and tile.

In any active (non-archived) workspace, open tabs from the tile's tab bar or keyboard:

The tab strip includes local drafts. Use the arrow keys, **Home** or **End** to move focus and **Enter** or **Space** to select. **Delete** closes the focused tab. You can also use the numbered tab shortcuts. A draft covers the existing tab without sending keystrokes to its agent, shell or browser.

{{< screenshot src="tab-bar-more-menu" alt="Tab bar with the menu beside the New tab button open" caption="Open a provider or shell directly, or choose a mode to configure the next tab." >}}

### Drafts and pending launches

{{< tip-of-the-day >}}
Lost a launch reply? Open Pending launches in the launcher and choose Retry Same Launch without repeating input.
{{< /tip-of-the-day >}}

Drafts belong to this browser profile and persist across reloads in browser storage. They keep your text and choices when you switch tabs, workspaces, or modes. A draft tab displays a dynamic title (the first line of its prompt, its URL host, or its chosen folder) along with an edited indicator dot once modified. Attached binary files stay in memory and are not persisted across reloads, so LeapMux warns before leaving the page while attachments are unsent. Closing a dirty draft (with **×**, middle-click, or `⌘W` / `Ctrl+W`) discards it immediately and shows a 5-second **Undo** toast; you can also reopen it at any time from the tab bar menu or with `⇧⌘T` / `⇧⌘N` (`Ctrl+Shift+T` / `Ctrl+Shift+N`). Opening a tab can discard edits in its other modes, so review the confirmation first.

A split or grid keeps drafts with the original content. When closing a tile or floating window, move edited drafts to a surviving tile, discard them or cancel. If another device closes the tile, review the new destination before launching.

A lost reply can leave a tab already running. Find **Pending launches** in the launcher and choose **Retry Same Launch** to check the original request without repeating its initial input. Closing a pending draft leaves this option available in the current window. If the tab appears with a startup error, use the recovery controls on that tab.

Use **Open in Tab** on a saved artifact in Chat to inspect that revision in the current tile. An HTML card offers **Source** and **Open Interactive Preview** for the same tab. Use **Message** (tooltip: **Back to Message**) in the artifact tab to return to its exact source when that message is still available.

### Switching, status, and renaming

{{< tip-of-the-day >}}
Default `Agent <Name>` tabs auto-rename from the plan title in plan mode, while names you type stay intact.
{{< /tip-of-the-day >}}

- **Switch by number:** `⌘1`–`⌘9` / `Ctrl+1`–`Ctrl+9` (or `⌥1`–`⌥9` / `Alt+1`–`Alt+9`) jumps to the Nth tab in the focused tile.
- **Cycle tabs:** `⌘[` / `Ctrl+[` (or `⌘PageUp` / `Ctrl+PageUp`) and `⌘]` / `Ctrl+]` (or `⌘PageDown` / `Ctrl+PageDown`) wrap through tabs in the focused tile.
- **Scroll overflow:** Scroll the mouse wheel over a crowded tab bar to scroll horizontally.
- **Activity and custom status:** A small dot marks unseen activity and clears when you activate the tab. Scripts or agents can also attach a short status badge with a progress ring and tone using `leapmux tab status set` (see [CLI Guide](/docs/using/cli-guide/)). Hover a truncated status to read it in full.
- **Renaming:** Double-click an **agent** or **terminal** tab to rename it inline (`Enter` commits, `Esc` cancels). File tabs, image tabs, browser tabs, and tabs inside an archived workspace cannot be renamed. An agent tab still using its auto-generated `Agent <Name>` title is renamed automatically from the plan title when the agent enters plan mode; any name you type manually is preserved.

### Closing tabs

{{< tip-of-the-day >}}
Middle-click any tab or press [[cmd:app.closeActiveTab]] to close it; closing a parent closes all of its descendant tabs.
{{< /tip-of-the-day >}}

Closing a parent closes all of its descendant tabs. The confirmation lists the tabs and running work. It gives each affected last checkout its own choice and selects **Keep worktree** by default. Detach any child subtree you want to keep before you close its parent.

Close a tab by clicking its **×** button, middle-clicking it, or pressing `⌘W` / `Ctrl+W` for the active tab.

{{< callout type="info" >}}
Unarchive a workspace to close or rearrange its tabs.
{{< /callout >}}

Closing a tab can prompt for confirmation in two situations (only one dialog ever opens per close):

- **Worktree or dirty branch (`Close last tab`):** Closing the last tab tied to a linked worktree, or the last non-worktree tab on a branch with uncommitted or unpushed work, opens the **Close last tab** dialog so you can push, delete the worktree, or close while leaving files on disk. See [Worktrees & Branches](/docs/using/worktrees-and-branches/#dirty-worktree-protection-when-closing-tabs).
- **Busy agent or terminal (`Close tab`):** Closing a running agent turn or a terminal with an active foreground process — when not already covered by the **Close last tab** dialog — opens the **Close tab** confirmation dialog. Click **`Close Anyway`** twice to confirm and stop the running process; pressing `Enter` alone does not bypass the two-click guard.

{{< screenshot src="busy-tab-close-dialog" alt="LeapMux Close tab confirmation dialog warning that the Retry jitter agent is still working and offering Cancel and Close Anyway buttons" caption="Closing a tab with a running agent turn or foreground terminal command prompts for confirmation before stopping it." >}}

If a single tab has no descendants and its Worker is offline, LeapMux closes the tab without a Worker activity check. The Worker stops the process when it reconnects. A parent close still shows the subtree confirmation and reports any unavailable checkout reviews.

Closing an artifact or image tab releases that view's reference after the close is confirmed. A retained chat message or another view can still keep the revision available. Neither artifact nor image tabs hold a git worktree reference. See [Saved artifacts and HTML](/docs/admin/security-and-auth/#saved-artifacts-and-html).

### Reopening closed tabs

{{< tip-of-the-day >}}
Press [[cmd:app.reopenClosedTab]] or click Undo on the close toast to reopen recently closed tabs and dirty drafts.
{{< /tip-of-the-day >}}

LeapMux records closed tabs and dirty drafts in a per-workspace stack (up to 20 entries per workspace, persisted per account in browser storage) across every tab kind. Press `⇧⌘T` or `⇧⌘N` (`Ctrl+Shift+T` or `Ctrl+Shift+N`), click **Undo** on the 5-second close toast, or choose **Reopen closed tab** from the tab bar menu or a tab's right-click menu. Subtree or group closes reopen together with parent-child links restored. Tabs whose Git worktree was deleted on close are omitted so LeapMux never attempts to reopen a removed directory. Because web browsers intercept `⇧⌘T` / `Ctrl+Shift+T` (reopen browser tab) and `⇧⌘N` / `Ctrl+Shift+N` (new private/incognito window or undo close window), web users can recover tabs through the **Undo** toast or the tab bar menus.

### Moving and reordering tabs

{{< tip-of-the-day >}}
Click a request, error or update above the workspace list to jump to its tab. Use **×** to dismiss an update. When the queue has more than two items, expand it and use **Clear Done** to dismiss all routine updates.
{{< /tip-of-the-day >}}

Inside each workspace, root tabs group under uniform **Place** headers in the left sidebar (see [Organizing workspaces in the sidebar](/docs/using/workspaces/#organizing-workspaces-in-the-sidebar) for **Place** headers and the **Needs attention** queue). Drag a sidebar tab onto an agent or terminal tab row in the same workspace to attach it, or drop a child tab onto any Place header or the workspace row to move it back to the top level without shifting the tree layout. The context menu offers the same actions, and standalone artifact tabs also offer **Jump to source agent** when their originating agent is still open. Moving tabs across workspaces clears any links whose endpoints move apart.

The sidebar displays child agent tabs in **Background tasks** when their parent is active. Child turn completion stays quiet. Prompts, errors, and working status stay visible.

Drag any tab to reorganize it:

- Drop onto a sibling tab to reorder within a tile.
- Drop onto another tile's tab bar to move it into that pane.
- Drop onto a workspace row in the left sidebar to move it into another workspace.

Moving the active tab promotes another tab in the source tile. Dragging the last tab out of a single-tile floating window closes that empty window automatically.

## Tiling: splits and grids

{{< tip-of-the-day >}}
Press [[cmd:app.splitTileHorizontal]] to split horizontally, [[cmd:app.splitTileVertical]] vertically, or Make grid up to 20 × 20.
{{< /tip-of-the-day >}}

{{< video-clip src="tiling-floating-layout" alt="Animated walkthrough of splitting a tile side by side and then top and bottom, dragging file tabs into the new tiles, popping the agent tab out into a floating window, moving the window to the lower right and making it translucent, docking the tab again by drag, and running the tests in the Quake terminal" caption="Split tiles, drag tabs into them, float the agent tab above the tiles and dock it again, then drop down the Quake terminal to run the tests." >}}

Divide any tile into a two-pane **split** or an **R × C grid**. Splits and grids can nest up to a depth of **3** in the main layout (split and grid buttons disappear once a pane reaches depth 3; floating windows have no depth limit).

### Tile action controls

The right edge of each tile's tab bar shows available layout actions (collapsing into a **`…`** tile menu on narrow panes):

| Button | Shortcut | What it does |
| --- | --- | --- |
| **Pop out** / **Pop in** | `⇧⌘O` / `Ctrl+Shift+O` | Lifts the active tab into a floating window, or docks a focused floating tab back into the main canvas. |
| **Split horizontally** | `⌘\` / `Ctrl+\` | Inserts a horizontal divider (top and bottom stacked panes, 50/50). |
| **Split vertically** | `⇧⌘\` / `Ctrl+Shift+\` | Inserts a vertical divider (left and right side-by-side panes, 50/50). |
| **Make grid** | — | Opens the grid-size picker to divide the tile into rows and columns. |
| **Close tile** / **Close grid** | — | Closes the tile (or closes the whole grid from its top-right anchor cell). |

The direction matches the divider line: **Split vertically** draws a vertical divider for side-by-side panes; **Split horizontally** draws a horizontal divider for stacked panes. Your existing tabs stay in the first pane, and the new pane starts empty.

### Making a grid

{{< screenshot src="tile-grid-popover" alt="LeapMux Make grid popover showing an interactive 3 by 4 cell hover picker and manual row and column inputs" caption="Choose grid dimensions with the hover picker or enter custom row and column counts up to 20 × 20." >}}

Click **Make grid** to pick dimensions up to **20 × 20** using either the interactive 6 × 9 hover picker (also navigable with arrow keys and `Enter`) or the manual **Rows** and **Columns** inputs. Existing tabs move into the top-left cell while the remaining cells start empty. From the narrowest overflow menu, the grid action creates a fixed **2 × 2** grid directly.

### Resizing and closing panes

{{< tip-of-the-day >}}
Drag any pane divider to resize tiles, and choose Move Tabs when closing a tile or grid to rescue all its tabs.
{{< /tip-of-the-day >}}

Drag any divider between panes to resize them; panes cannot shrink below **5%** of their container.

- Closing an empty tile or grid removes it immediately.
- Closing a tile or grid that contains tabs opens the **Close tabs** dialog, which lists every tab that will close. **Move Tabs** keeps them all: a tile's tabs move to the neighboring tile, and a grid's tabs move to a new tile that replaces the grid. **Close N Tabs** closes them, and each tab goes through its normal close checks.
- A workspace always keeps at least one tile; the last remaining tile in the main layout cannot be closed.

## Floating windows

{{< tip-of-the-day >}}
Pop any tab into a floating window with [[cmd:app.toggleFloatingTab]] and scroll over its title bar to adjust opacity.
{{< /tip-of-the-day >}}

{{< screenshot src="floating-window" alt="LeapMux workspace with a semi-transparent floating terminal window hovering over tiled agent, diff viewer, and terminal panes" caption="Floating windows hover above the tiling canvas with adjustable transparency when you scroll on the title bar." >}}

Press `⇧⌘O` / `Ctrl+Shift+O` or click the pop-out button to lift the active tab out of the main layout into a movable, resizable overlay (and press `⇧⌘O` / `Ctrl+Shift+O` again while focused inside it to dock it back).

- **Cascade placement:** New floating windows open at 40% × 50% of the canvas and cascade down-and-right when you open several in a row.
- **Move and snap:** Drag the title bar; edges snap automatically within 15 px of the canvas borders.
- **Resize:** Drag any edge or corner handle (minimum 5% of canvas width and height).
- **Opacity:** Scroll the mouse wheel over the title bar to adjust transparency between 20% and 100% so you can read panes underneath.
- **Nested layouts:** Floating windows support splits and grids inside them with no nesting limit.
- **Close:** Clicking **×** on a non-empty floating window opens the **Close tabs** dialog. **Move Tabs** moves every tab to the first tile of the main layout, and **Close N Tabs** closes them.

## Empty tiles, sidebars, and mobile layout

{{< tip-of-the-day >}}
Toggle left and right sidebars with [[cmd:app.toggleLeftSidebar]] and [[cmd:app.toggleRightSidebar]], or drag their borders.
{{< /tip-of-the-day >}}

A focused empty tile in a writable workspace shows the launcher. Editing adds a local draft to the tab strip or phone tab sheet. In a multi-tile layout, cramped tiles show a compact launcher card and automatically expand into the center **Full view** overlay (`⇧⌘F` / `Ctrl+Shift+F`), which closes with **Exit Full View**, `Esc`, or whenever you navigate away. You can also drag a real tab into an empty tile.

When no workspace is open, the canvas shows the **New tab** welcome launcher with quick links at the bottom (theme switcher, **Appearance**, **Dev Tools**, **Homepage**, **GitHub**, and **About**). Launching a tab from the welcome screen creates a workspace automatically, or press `⌥⌘N` / `Ctrl+Alt+N` to create a named workspace first.

On **desktop**, LeapMux renders three columns: the left Workspaces sidebar (`⇧⌘[` / `Ctrl+Shift+[`), the center tiling canvas, and the right Files sidebar (`⇧⌘]` / `Ctrl+Shift+]`). Drag either sidebar border to resize it. When you shrink the browser window, LeapMux auto-collapses open sidebars if they would occupy more than half the viewport and restores auto-collapsed sidebars when space returns.

On **mobile** and narrow viewports, LeapMux switches to a single-column shell displaying one tile at a time. Splits, grids, and floating windows are desktop-only; top-bar buttons and edge swipes open the Workspaces and Files sidebars as off-canvas drawers.

{{< video-clip src="phone-agent" alt="Animated walkthrough of LeapMux in a phone browser: an agent asks which jitter strategy to use, the user answers with two taps, and the agent edits the code, builds the module, and ends its answer with a diagram of the backoff" caption="Answer an agent's question with two taps, then follow its edit, its build, and the diagram in its answer, all on a phone." >}}

## Related chapters

- [Interactive Artifacts](/docs/using/interactive-artifacts/) explains how **Open in Tab** places a saved revision in the current tile.
- [Keyboard Shortcuts](/docs/using/keyboard-shortcuts/) — complete shortcut table and customization.
- [Workspaces](/docs/using/workspaces/) — archiving, sidebar sections, and live sync across devices.
- [Worktrees & Branches](/docs/using/worktrees-and-branches/) — the **Close last tab** dialog and branch management.
- [CLI Guide](/docs/using/cli-guide/) — scripting tiles, layouts, floating windows, and tab status.
