---
title: "Tiles and Floating Windows"
description: "Put an agent, its diff, and a terminal side by side: split a tile, make a grid, float a tab above the others, and hide the sidebars."
type: docs
weight: 5
---

A tile is an area of the window with its own tab bar, and it shows one tab at a time. This page shows how to divide the window into several tiles, and how to float a tab above them, so that you see several tabs at once.

LeapMux keeps the layout of each workspace. It shows the same layout on [all your devices](/docs/workspace/workspaces/#use-a-workspace-on-several-devices), except on a phone, which shows one tile at a time.

{{< screenshot src="tabs-tiling-layout" alt="A workspace with three tiles: a coding agent on the left, a file diff at the top right, and a terminal at the bottom right" caption="An agent, the diff of its change, and a terminal in three tiles." >}}

## Put two tabs side by side

{{< tip-of-the-day >}}
After you split a tile with [[cmd:app.splitTileVertical]] or [[cmd:app.splitTileHorizontal]], right-click a tab and choose Move to Tile.
{{< /tip-of-the-day >}}

1. Click **Split Vertically** at the right end of the tab bar. A new tile opens on the right, with the text "No tabs in this tile."
2. Right-click a tab and choose **Move to Tile**. Select the empty tile. To open a new tab there instead, click the tile. It then shows the launcher, which is the form that opens a tab.

The name of a split describes the dividing line:

| Button | Result | Shortcut |
| --- | --- | --- |
| **Split Vertically** | Two tiles side by side | `⇧⌘\` / `Ctrl+Shift+\` |
| **Split Horizontally** | Two tiles, one above the other | `⌘\` / `Ctrl+\` |

The tabs of the old tile stay in the left or the upper tile. You can split a tile again, up to three levels deep. After that, the tile has no split buttons. A floating window has no such limit.

{{< video-clip src="tiling-floating-layout" alt="Animated walkthrough of splitting a tile side by side and then top and bottom, choosing Move to Tile for two file tabs, popping the agent tab out into a floating window, moving the window to the lower right and making it translucent, docking the tab again with Move to Tile, and running the tests in the Quake terminal" caption="Split the tiles, move tabs into them, and float the agent above them." >}}

A tile that is less than 172 pixels wide has one **`…`** button in place of the others. Its menu opens a new tab, splits or closes the tile, and holds **Make a 2×2 Grid**. It has no command to pop out a tab. Press `⇧⌘O` / `Ctrl+Shift+O` for that.

## Change the size of a tile

Drag the line between two tiles. A tile keeps at least 5% of the space that it shares with its neighbors.

## Make a grid

A grid divides a tile into rows and columns in one step.

1. Click **Make Grid** at the right end of the tab bar.
2. Click the cell that gives the size, for example 2 × 2. For a larger grid, type the number of rows and columns, up to 20 each, and click **Create**.

{{< screenshot src="tile-grid-popover" alt="Grid picker of 6 by 9 cells with 3 by 4 cells selected, and two boxes for rows and columns with a Create button" caption="Select the size with the mouse, or type the rows and the columns." >}}

The tabs of the old tile move to the upper left cell. The other cells are empty.

## Close a tile

{{< tip-of-the-day >}}
Click Move Tabs when you close a tile, and its tabs move to the tile beside it.
{{< /tip-of-the-day >}}

1. Click **Close Tile** at the right end of the tab bar. A grid has one **Close Grid** button, in its upper right cell. It closes the whole grid.
2. If the tile has tabs, the **Close Tabs** dialog opens. Choose what happens to them:
   - **Move Tabs** keeps the tabs. They move to the tile beside it, or to the one tile that replaces the grid.
   - **Close N Tabs** closes the tabs. This stops their agents and shells.

You cannot close the last tile of a workspace.

## Float a tab above the tiles

{{< tip-of-the-day >}}
Press [[cmd:app.toggleFloatingTab]] to float a tab above your tiles. Scroll on its title bar to make the window transparent.
{{< /tip-of-the-day >}}

A floating window shows a tab above the tiles, inside the window of LeapMux.

{{< screenshot src="floating-window" alt="A workspace with three tiles and a transparent floating terminal window above the lower right corner" caption="A floating terminal above the tiles. You can read the text behind it." >}}

1. Select the tab.
2. Click **Pop Out to Floating Window** at the right end of the tab bar, or press `⇧⌘O` / `Ctrl+Shift+O`.

To put the tab back, click **Pop In to Main Window**, or press the same keys again while the floating window has the focus.

| To | Do this |
| --- | --- |
| Move the window | Drag its title bar. The window snaps to a near border. |
| Change its size | Drag an edge or a corner |
| Make it transparent | Scroll with the mouse wheel on its title bar, down to 20% opacity |
| Show several tabs in it | Choose **Move to Tile** in each tab’s menu and select the window, or split the window |
| Close it | Click **×** in its title bar. If it has tabs, you choose between **Move Tabs** and **Close N Tabs**. |

When you move the last tab out of a single-tile window, LeapMux closes the window if it stays empty and has no draft. If another tab arrives during the move, the window stays open.

## Use the launcher in a small tile

An empty tile shows the launcher when you click the tile. A small tile has no space for the form, so it shows only the buttons **Agent**, **Terminal**, and **Browser**. A very small tile, or a tile whose form you already started to fill in, shows one button: **New Tab** or **Resume Draft**. Click a button, and LeapMux opens the form over all tiles. Press `Esc` or click **Exit Full View** to go back to the tile.

To use the large form in any tile, press `⇧⌘F` / `Ctrl+Shift+F`.

## Show or hide the sidebars

{{< tip-of-the-day >}}
Press [[cmd:app.toggleLeftSidebar]] and [[cmd:app.toggleRightSidebar]] to hide the sidebars and give the space to your tiles.
{{< /tip-of-the-day >}}

The left sidebar holds your workspaces and your Workers. The right sidebar holds the files, the artifacts, and the background tasks of the current tab.

- **Hide or show:** Press `⇧⌘[` / `Ctrl+Shift+[` for the left sidebar, and `⇧⌘]` / `Ctrl+Shift+]` for the right one. The two sidebar buttons in the title bar do the same.
- **Change the width:** Drag the border of the sidebar.

LeapMux also hides the sidebars when they need more than half of the window. They come back when the window is wide enough.

## Layout on a phone

A window that is less than 768 pixels wide shows one tile at a time. It has no splits, no grids, and no floating windows. The layout of the workspace does not change, so a larger window still shows all tiles.

Swipe right to open the left sidebar, and swipe left to open the right one. See [Use a Phone or Another Computer](/docs/machines/phone-and-other-devices/).

{{< video-clip src="phone-agent" alt="Animated walkthrough of LeapMux in a phone browser: an agent asks which jitter strategy to use, the user answers with two taps, and the agent edits the code, builds the module, and ends its answer with a diagram of the backoff" caption="Answer an agent with two taps on a phone." >}}

## Related

- [Tabs](/docs/workspace/tabs/): move, close, and reopen a tab.
- [Terminals](/docs/workspace/terminals/#quake-terminal): show a shell above your tiles with one key.
- [Layout commands](/docs/reference/commands/layout-and-windows/): split tiles and move windows from a script.
