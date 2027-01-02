---
title: "Search"
description: "Search chats, code, artifacts, shared memory, draft review comments, and Automations across your machines, or find text inside any open tab."
type: docs
weight: 15
---

LeapMux indexes your chats, artifacts, and workspace code on each Worker, and searches shared memory, draft review comments, and Automations directly on each Worker. This page explains how to open Global Search, dock the search panel beside your tiles, find text inside one tab, write query filters, and manage the local indexes.

## Open Global Search

Press `⇧⌘F` on macOS or `Ctrl+Shift+F` on Windows and Linux to open **Global Search**. On Windows and Linux, a focused terminal uses `Ctrl+Shift+F` for terminal find instead.

You can also open **Global Search** in two other ways:

- Open the [command palette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) (`⇧⌘P` / `Ctrl+Shift+P`), type any text, and select **Search Everything for “…”**.
- On a phone or narrow screen, tap the **Search** button in the top bar.

**Global Search** starts in the **This workspace** scope. Switch the scope pill to **Everywhere** to search across all workspaces and online Workers.

- Use the domain tabs (**All**, **Chats**, **Files**, **Artifacts**, **Memory**, **Reviews**, **Automations**) to focus on one kind of result. **Chats** includes earlier failover attempts of open tabs labeled **Earlier attempt**, and **Reviews** matches draft comments across files, diffs, quotes, artifacts, chats, terminals, and attachment filenames.
- Filter by Worker or switch between **Best match** and **Newest** with the menus beside the scope pill.
- Use `↑` and `↓` to move through results and inspect the preview pane.
- Press `Enter` to open the selected hit. Press `⌘Enter` / `Ctrl+Enter` or click **Dock Search** to move the results into a docked panel beside your tiles.

### Compare searches

Click **Open in Tab** in Global Search or in the docked panel to copy the query and its filters to a Search tab. Repeat with another query and put the tabs in separate tiles. Each tab keeps its own results and selection. Reloading the window clears the queries and results.

### Dock Search beside your tiles

The docked **Search** panel stays local to the current window and does not change the layout on your other devices.

- Drag the divider beside the docked panel to resize it.
- Click **Previous** and **Next** (or press `Shift+F4` and `F4`) to step through results while keeping the active file, chat, or artifact open beside the list.
- Click **Close** to hide the docked panel.

## Find inside one tab

Press `⌘F` on macOS or `Ctrl+F` on Windows and Linux to open the in-pane **Find** bar in the active tab. On Windows and Linux, a focused terminal receives `Ctrl+F` directly; press `Ctrl+Shift+F` to open **Find** in that terminal.

Each tab type keeps its own Find bar and match toggles (**Case**, **Whole Word**, and **Regex**):

- **Chats:** Searches the full transcript on the Worker, including messages that have not loaded into the scroll view yet and collapsed tool outputs. Match ticks appear on the scroll rail, and clicking **Search Everywhere** hands your query to **Global Search**.
- **Files:** Searches the full file on the Worker and highlights visible matches. For files larger than 1 MiB, jumping to a distant match loads a line-numbered window around that match without downloading the entire file.
- **Artifacts:** Searches rendered previews and text or code source views, including valid UTF-8 text stored in binary artifacts. Opening a historical version from **Global Search** keeps that exact version pinned instead of jumping to the latest version.
- **Terminals:** Searches the scrollback and visible buffer of the active terminal without taking focus away from the Find input.

## Query syntax

Plain words match across all indexed domains. Add operators to narrow the query:

| Operator | Example | What it matches |
| --- | --- | --- |
| `"..."` | `"connection refused"` | Exact phrase |
| `-term` | `oauth -mock` | Excludes documents that contain `term` |
| `type:` | `type:chat`, `type:code`, `type:artifact` | One domain (`chat`, `code`, `artifact`, `memory`, `review`, `automation`) |
| `in:` / `part:` | `in:tool_output`, `part:prompt` | Specific parts of a chat transcript (`prompt`, `reply`, `thinking`, `plan`, `tool_call`, `tool_output`, `error`, `notification`) |
| `is:closed` | `retryDelay is:closed` | Includes closed agent transcripts kept during the 7-day retention window |
| `is:archived` | `migration is:archived` | Includes archived workspaces and tabs |
| `versions:all` | `design versions:all` | Searches all historical versions of artifacts, not only the latest version |
| `path:` | `path:backend/internal/` | Files matching that path or glob pattern |
| `lang:` | `lang:go` | Files written in that language |

To narrow results to one Worker, use the **All Workers** menu beside the scope pill. Words with stray colons such as `http://localhost:4327` or `std::vector` stay literal search terms.

### Multilingual and code search

LeapMux tokenizes and stems text in nine languages: English, German, Spanish, French, Portuguese, Korean, Japanese, Simplified Chinese, and Traditional Chinese. It also splits camelCase and snake_case identifiers, so a query for `retry` matches `retryDelay` and `retry_delay`, and mixed queries such as `연결 retryDelay` work without extra syntax.

## Manage indexes and privacy

Each Worker builds and stores its own local search indexes (`search.db` and `search-code.db`) in its data directory. The Hub never sees your search queries, results, or index contents. See [Trust Model](/docs/security/trust-model/) for the storage and erasure guarantees.

Open **Preferences → Search** to inspect index status, adjust per-Worker disk quotas, pause or resume background indexing, forget an indexed folder, rebuild an index, or clear all local search data on a Worker.

You can run the same searches and index controls from the command line with `leapmux search`. See the [search commands](/docs/reference/commands/search/).
