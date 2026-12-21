---
title: "File Browser"
description: "Browse the active tab's working directory on any Worker with live git status, syntax-highlighted previews, Markdown and image viewers, and inline diffs."
type: docs
weight: 9
---

LeapMux includes a git-aware file browser and read-only file viewer in the right sidebar's **Files** section. It displays the directory tree of the active tab's working directory with live git status colors and diff-stat badges. Click any file to open it as a tab, inspect its contents or inline diffs against `HEAD` or the staging index, and quote lines directly into your agent chat.

All directory listings, file reads, and git metadata come directly from the Worker hosting the active tab over the end-to-end encrypted (E2EE) channel, so the Hub never sees your paths or file contents. See [Security & Authentication](/docs/admin/security-and-auth/).

{{< callout type="info" >}}
The file viewer is strictly read-only. You can inspect, quote, mention, and download files, while edits happen through your coding agents and terminals.
{{< /callout >}}

## The Files section

{{< tip-of-the-day >}}
Toggle dotfiles in the Files sidebar with [[cmd:app.toggleHiddenFiles]] and refresh Git status with [[cmd:app.refreshDirectoryTree]].
{{< /tip-of-the-day >}}

{{< screenshot src="file-browser-diff" alt="LeapMux file browser with Changed git filter and inline syntax-highlighted unified diff viewer" caption="The right-hand Files sidebar filters modified files and opens unified or split diffs beside your agents." >}}

**Files** follows the active tab. For an agent with additional folders, use the root selector to switch **Files** and **Diff** together. This changes what you inspect in this tab. The agent's primary folder, terminal location and Git actions stay the same.

During worktree creation the panel shows **Starting…** until the directory exists. A draft without a confirmed location shows **Choose a folder**. After choosing a folder in a draft, click **Refresh** in **Files** to load Git changes. Git status can run repository filters, so browsing a folder alone does not request it. Use **Inspect changes** on a pinned checkout to view files without opening a process.

### Header controls

{{< tip-of-the-day >}}
Use Locate active file in the Files header to jump to an open tab’s file, or Sort by Last modified, Size, or Type.
{{< /tip-of-the-day >}}

| Button | When shown | What it does |
| --- | --- | --- |
| **Tree view** / **Flat list** | When a git filter is active | Switches between the nested tree and a flat list of repo-relative changed paths. |
| **Locate active file** | When a file tab is active | Scrolls to and highlights the active file in the tree. |
| **Collapse all** | Always | Collapses every expanded directory except the root. |
| **Show hidden files** / **Hide hidden files** | Always | Toggles dotfiles and OS-hidden entries (`⌘⇧H` / `Ctrl+Shift+H`). |
| **Sort by** | Always | Picks sort criterion (**Name**, **Last modified**, **Size**, or **Type**) and direction. Directories always stay above files. |
| **Refresh** | Always | Reloads git status and expanded directories (`⌘R` / `Ctrl+R`, or `F5`). |

Hidden-file visibility and sort order persist per Worker and working directory. Directories are lazy-loaded on expand, fold single-child chains (such as `src/main/java`), and refresh automatically when an agent finishes a turn. Directories with more than 256 entries truncate to the first 256 names and display an inline truncation notice.

### File and folder context menu

{{< tip-of-the-day >}}
Use a file’s `⋯` menu for Mention in chat (`@`-mention), or a folder’s `⋯` menu for Open a terminal tab here.
{{< /tip-of-the-day >}}

{{< screenshot src="file-context-menu" alt="LeapMux file context menu in the Files sidebar showing file metadata and actions including Open as child, Mention in chat, and Copy path" caption="The file context menu lets you open the file as a child tab, mention it in chat, copy its path, or download it." >}}

Open the **`⋯`** menu on any row (or in the file viewer header) for quick actions:

- **Size & Modified** — shows entry metadata; clicking the block copies path, size, and timestamp as JSON.
- **Mention in chat** — inserts an `@`-mention inline in a writable agent’s draft. It prefers a visible agent on the same Worker and checkout, then falls back to the most recently used writable agent. Hover over the action to see which agent will receive the mention.
- **Open a terminal tab here** — (directories only) opens a terminal tab rooted in that directory.
- **Copy path** / **Copy relative path** — copies the full or workspace-relative path.
- **Download** (web) or **Save as...** / **Save to Downloads** (desktop app) — saves files to your local machine.

## Git status, badges, and filters

{{< tip-of-the-day >}}
Switch the Files sidebar to Changed, Staged, or Unstaged and toggle Flat list to review edits without folder noise.
{{< /tip-of-the-day >}}

Inside a git repository, LeapMux overlays live git status onto icons and adds diff-stat badges (`+N -M *U` for added lines, deleted lines, and untracked file count, aggregated upward to parent folders and the root):

| Status | Icon color | Meaning |
| --- | --- | --- |
| Conflict / unmerged | Red | Merge conflict in the file. |
| Untracked | Green | New file not yet tracked by git. |
| Staged only | Green | Staged changes with no further unstaged edits. |
| Modified / unstaged | Amber | Unstaged edits in the working copy. |
| Changed directory | Dimmed amber | Contains one or more changed descendants. |

Four filter tabs appear above the tree: **All**, **Changed**, **Staged**, and **Unstaged**. Choosing a filtered tab hides unchanged directories and lets you switch to **Flat list**.

Opening a file from a git filter picks its initial viewer mode automatically:

- From **Staged** → inline diff (`HEAD` vs. staged copy).
- From **Changed** or **Unstaged** → inline diff (`HEAD` vs. working copy).
- From **All** → plain working-copy view.

## Viewing files

{{< tip-of-the-day >}}
Select lines in any read-only file tab and click Quote to insert the exact snippet and line range into chat.
{{< /tip-of-the-day >}}

To retrieve files from a closed Scratch agent, select its Worker in **Agent**, open the folder picker and choose **Previous Scratch Folders**, select the retained path and open the tab. Use **Files** to browse the folder or save files.
Use **Open as child…** in a file's context menu to choose its parent tab. Open the same file under a different parent or in a different diff mode when you want a separate tab.

Clicking a file opens it as a tab in the focused tile (or activates the existing tab if already open on that Worker). File tab paths sync across your devices over the encrypted Worker channel; see [Workspaces](/docs/using/workspaces/#live-sync-across-devices).

A visible file tab checks for edits and replacements while its Worker is online. Checks resume when you return to the tab or the Worker reconnects. If a file disappears or becomes unreadable, leave the tab open. The viewer tries again and shows the file once it can read it.

Each pane keeps its horizontal and vertical scroll offsets. If the new content is shorter or narrower, the viewer stops at the new edge. An edit above the viewport can change which line you see. A new line or fragment link takes priority over the saved position.

Images keep their zoom setting and pan when the same file changes. **Fit** recalculates the scale for the new dimensions. Select **Fit** to center the image again. An image embedded in a chat message stays on that message’s copy. An image opened from an absolute file path follows the file on disk.

| Content type | How it displays |
| --- | --- |
| **Text & code** | Line-numbered, syntax-highlighted view up to **1 MiB** (larger files show the first 1 MiB with a truncation notice). Syntax highlighting is skipped for files exceeding **1,000 lines or 20,000 characters** (such as minified bundles), while keeping plain text readable. |
| **Markdown** (`.md`, `.markdown`, `.mdx`) | Top-right toggle between **Rendered**, **Side-by-side** (with synchronized scrolling), and **Source**. |
| **Images** (`.png`, `.jpg`, `.jpeg`, `.gif`, `.bmp`, `.webp`, `.svg`, `.ico`, `.avif`) | Zoomable viewer (25%–500%, fit to view, actual size, continuous Ctrl+wheel zoom, checkerboard behind transparency) up to **5.25 MiB** (`5,505,024` bytes). SVGs also offer **Rendered / Side-by-side / Source**. |
| **Binary or oversize** | Fallback card with **Download** / **Save** actions and an optional **Show Anyway** 16-byte offset/hex/ASCII inspector (hidden for empty files). |

{{< screenshot src="file-viewer-markdown" alt="LeapMux file viewer displaying README.md in side-by-side mode with rendered Markdown beside syntax-highlighted source and the Rendered, Side-by-side, and Source toggle" caption="Markdown and SVG files offer a top-right toggle between Rendered, Side-by-side, and Source views." >}}

### Quoting selections into chat

Highlight any lines in a text or source view to reveal a floating toolbar with **Quote** (inserts the selected lines and line range into the active agent's composer) and **Copy**.

### HTML previews

{{< tip-of-the-day >}}
Open any `.html` file in the file viewer to see its static Preview (or click Run Preview) across Working, Head, or Staged copies.
{{< /tip-of-the-day >}}

Open a `.html` or `.htm` file to open its static **Preview** (at most **10 MiB**), or switch to **Source**. Select **Run Preview** to start a supported script.

When the viewer detects a change, it stops the script and removes its edits. The replacement opens in static **Preview** unless you chose **Source**. Select **Run Preview** again to run the new script. **Preview** and **Source** keep separate scroll positions. Files above the preview limit open in **Source** with a truncation warning.

**Head** and **Staged** show the selected Git version. You can download its exact bytes when the HTML file is at most **10 MiB**. **Working** reads or downloads the current file.

For full Chromium rendering, select the globe (**Open in offline Browser tab**) beside **Preview** and **Source**. Preview warnings and errors also offer this action. LeapMux opens a snapshot of the selected version without saving an artifact. The tab runs scripts automatically and blocks network access. Later file edits do not change the snapshot.

This action requires an unarchived workspace and a complete, nonempty HTML file of at most **10 MiB**. Use [Interactive Artifacts](/docs/using/interactive-artifacts/) to save a separate revision that can outlive changes to the file.

## Inline diffs

{{< tip-of-the-day >}}
When a file has both staged and unstaged edits, toggle vs Working and vs Staged directly in the diff toolbar.
{{< /tip-of-the-day >}}

{{< screenshot src="file-browser-split-diff" alt="LeapMux file viewer in Split diff mode displaying the HEAD, Working, Unified, Split, vs Working, and vs Staged toolbar beside the Files sidebar" caption="Switch between HEAD, Working, Unified, and Split diffs, or toggle vs Working and vs Staged when a file has both staged and unstaged edits." >}}

When a file has git changes, the viewer toolbar offers four views: **HEAD**, **Working**, **Unified**, and **Side by side** (shown as **Split** in the toolbar).

When a file has both staged and unstaged changes, an extra sub-toggle lets you choose:

- **vs Working** — compares `HEAD` against the on-disk working copy.
- **vs Staged** — compares `HEAD` against the staged index copy.

Binary diffs display a one-line status summary (for example, `Binary file logo.png was added in the working copy.`), and files missing at a revision show `File does not exist at this ref`.

For text diffs, the viewer checks both sides of the selected comparison, even when the Git status badge stays the same. When the displayed text matches on both sides, the comparison stays open and reports equal text. A later edit updates that comparison. **Unified** and **Split** remember a separate position for each comparison. The viewer centers the first change only when there is no saved position. A truncated diff compares only the displayed prefixes.

{{< callout type="info" >}}
Your default diff style (**Unified** or **Side by side**) is controlled in **Preferences → Appearance → Diff view** (see [Settings & Preferences](/docs/using/settings/#appearance)).
{{< /callout >}}

## Related chapters

- [Worktrees & Branches](/docs/using/worktrees-and-branches/) — switch branches, create worktrees, and push changes.
- [Coding Agents](/docs/using/coding-agents/) — quote code spans and `@`-mention files in chat.
- [Tabs & Layout](/docs/using/tabs-and-layout/) — tile, split, and float file tabs alongside agents.
- [Keyboard Shortcuts](/docs/using/keyboard-shortcuts/) — customize `⌘⇧H` / `Ctrl+Shift+H` and `⌘R` / `Ctrl+R`.
