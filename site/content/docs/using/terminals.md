---
title: "Terminals"
description: "Run interactive shell terminals and per-directory Quake terminals on any Worker in LeapMux, with automatic remote control and reconnect persistence."
type: docs
weight: 7
---

LeapMux gives you full interactive shell terminals running on any Worker and streamed into your browser or desktop app over the same end-to-end encrypted (E2EE) channel as your coding agents. Terminal tabs tile, float, move across workspaces, survive page refreshes, and automatically configure the `leapmux` control CLI inside every shell.

For tiling and tab management, see [Tabs & Layout](/docs/using/tabs-and-layout/). For git worktree creation, see [Worktrees & Branches](/docs/using/worktrees-and-branches/).

## How LeapMux terminals work

{{< tip-of-the-day >}}
Every LeapMux terminal comes with the `leapmux` (`lmx`) CLI pre-authenticated on its Worker — run `lmx` commands inside with no extra login.
{{< /tip-of-the-day >}}

{{< screenshot src="terminal-pane" alt="LeapMux integrated PTY terminal running git status and go test with colored output" caption="Integrated PTY terminals run full interactive shells on the Worker alongside your agents." >}}

When you open a terminal, the Worker spawns your chosen shell inside a real pseudo-terminal (PTY) on the Worker machine — right beside your code and repositories — and streams it to an xterm.js view supporting 256-color output, mouse events, and full-screen terminal user interfaces (TUIs) like `vim`, `htop`, and `tmux`.

Every spawned shell receives:

- `TERM=xterm-256color` for full color support.
- Automatic `LEAPMUX_CONTROL_*` environment variables for calling `leapmux` without logging in (see [Automatic remote control](#automatic-remote-control)).
- A dedicated process group so closing the tab terminates the shell and all of its child processes cleanly.

New terminals receive a generated title (`Terminal <Name>`) that updates automatically when programs emit standard window-title escape sequences. You can also double-click the tab to rename it manually, or run `leapmux tab rename`.

## Opening a terminal

{{< tip-of-the-day >}}
Press [[cmd:app.newTerminal]] to open the Terminal launcher, optionally type an initial command, and press Enter.
{{< /tip-of-the-day >}}

For an instant shell in the active tab's directory without opening the launcher, press ``⌃` `` / ``Ctrl+` `` to slide down the [Quake terminal](#quake-terminal), click the terminal icon in the tab bar, or pick a specific shell from the menu beside **+**.

Click **+** and choose **Terminal**, or press `⌘T` / `Ctrl+T`. Choose a Worker, a shell, and a working folder from the context chip bar, and optionally type an initial command to run once the interactive shell finishes loading its startup files. Expand **Options** to set a custom title or choose a parent tab. Review any Git action, then press `Enter` (or `⌘Enter` / `Ctrl+Enter`, or click **Open terminal** / **Run in terminal**); use `Shift+Enter` for a multi-line command. Check **Keep draft** (or press `⌥⌘Enter` / `Ctrl+Alt+Enter`) to launch multiple terminals in the background while keeping the draft open. Changing directories inside the shell leaves its launch checkout unchanged.

{{< screenshot src="new-terminal-dialog" alt="Terminal launcher with a Worker, shell, working folder, and initial command input" caption="Review the directory and shell, optionally type an initial command, and press Enter to launch." >}}

| Field | What it does |
| --- | --- |
| **Worker** | Selects which online Worker hosts the shell. |
| **Shell** | Picks any shell discovered by the Worker at startup, with a refresh button to retry loading the list after an error or Worker restart (detecting newly installed shells requires restarting the Worker). |
| **Folder** | Picks a Pinned or Recent folder, browses the Worker's filesystem, or accepts a typed path with **Go to home directory**, hidden-files toggle, and a Windows drive selector. |
| **Git options** | Appears inside git repositories to switch branches or launch in a new or existing linked worktree. |
| **Initial command** | Optional command evaluated inside the interactive shell after its startup files run. Leave empty and press `Enter` for a fresh prompt. |
| **Options** | Holds parent placement and custom tab title (pre-filled with a random `Terminal <Name>`). |

To open terminals from scripts or agents, use `leapmux terminal open` (including `--command` to run an initial command inside the interactive shell after startup files load). See [CLI Guide](/docs/using/cli-guide/) and [Control Command Reference — Terminals](/docs/reference/commands/terminals/).

## Shell discovery and default shell

Each Worker builds its shell list by putting its default shell first, then scanning `PATH` for `sh`, `bash`, `zsh`, `fish`, `nu` (or `nushell`), `elvish`, `pwsh`, and `powershell`. Shells invoked in distinct modes (such as `sh` vs. `bash`) appear as separate entries.

To offer a fixed list instead of the `PATH` scan, set `LEAPMUX_SHELLS` in the Worker's environment. List the shells in order, separated by `:` (`;` on Windows), as `PATH` separates its directories. The Worker offers an absolute path as it is, and looks up a name on `PATH`. The default shell still comes first: `LEAPMUX_SHELLS=/bin/bash:fish` offers the default shell, then `/bin/bash`, then the `fish` on `PATH`.

When you do not pick a specific shell, the Worker selects its default in this order:

1. `LEAPMUX_DEFAULT_SHELL` (name on `PATH` or absolute path)
2. `SHELL`
3. Platform default: macOS login shell from `dscl` (fallback `/bin/zsh`), Linux shell from `/etc/passwd` (fallback `/bin/sh`), Windows `pwsh` then `powershell`

The Worker launches each shell with its interactive login flags (`-i -l` for most POSIX shells, `-Login` for `pwsh`, `/D` for `cmd`, `-l` for `csh`/`tcsh`, and no login flag for classic Windows PowerShell 5.1).

## Using the terminal

{{< tip-of-the-day >}}
Selecting terminal text copies automatically, and [[cmd:app.scrollActiveTabPageUp]] pages back through scrollback.
{{< /tip-of-the-day >}}

- **Copy and paste:** Selecting text automatically copies it to your clipboard (copy-on-select); paste with your system shortcut.
- **Scrollback and resizing:** Scroll with the mouse or trackpad, or page with `⌥PageUp` / `Alt+PageUp` and `⌥PageDown` / `Alt+PageDown`. Resizing a tile automatically resizes the PTY on the Worker. On macOS, line and word navigation keys (`⌘←`, `⌘→`, `⌥←`, `⌥→`) send standard shell movement sequences; see [Keyboard Shortcuts](/docs/using/keyboard-shortcuts/#terminal).
- **Themes and fonts:** Terminals use your monospace font stack (defaulting to bundled **Hack NF**) and default to **Default (Dimidium)** in **Dark** mode, or can follow your app theme (**Match UI**) or use another palette and renderer. Configure appearance and renderer backend in [Settings & Preferences](/docs/using/settings/#appearance).
- **Status indicators:** Tabs show a spinner while starting (including git worktree setup), a faded label when the Worker disconnects, a faded struck-through label after the shell exits, and a notification dot when a background terminal rings the bell.

## Quake terminal

{{< tip-of-the-day >}}
Slide open a persistent Quake terminal shared across tabs in the active folder with [[cmd:terminal.toggleQuake]].
{{< /tip-of-the-day >}}

{{< screenshot src="quake-terminal" alt="LeapMux translucent Quake terminal sliding down from the top over tiled agent and diff panes running git diff --stat" caption="Press ⌃` / Ctrl+` from any tab to slide down a translucent Quake terminal bound to that tab's working directory." >}}

A **Quake terminal** slides over the center canvas without changing your tile layout. It is keyed to the active tab's **(Worker, working directory)** pair, so any agent, terminal, browser, file, or image tab in that directory shares the same persistent shell.

- **Toggle:** Press ``⌃` `` / ``Ctrl+` `` (using `Control` on macOS as well, since macOS reserves ``⌘` `` for app windows). The binding follows the physical key below `Esc` across keyboard layouts; on Japanese (JIS) keyboards where that key triggers input-method switching, remap it in **Preferences → Keyboard Shortcuts**. Unbound **Open Quake Terminal** and **Close Quake Terminal** actions are also available to bind separately.
- **Shared shell, per-device visibility:** Every device signed in to your account attaches to the same running shell and scrollback for that directory, while whether the panel is currently slid open stays local to each screen.
- **Lifecycle:** The shell keeps running while hidden and survives page refreshes. It closes only when you exit the shell (`exit` or `Ctrl+D`) or when no active (non-archived) tabs remain in that directory across all workspaces. When it ends, the panel retracts and the next toggle starts a fresh shell.
- **Position, size, and animation:** Configure Quake panel placement, size, and slide duration — along with shared terminal font size and background opacity — under **Preferences → Terminal** (see [Settings & Preferences](/docs/using/settings/#terminal)).
- **CLI control:** Run `leapmux terminal quake open`, `close`, or `toggle` to control the panel from scripts (`--dir` defaults to `$LEAPMUX_CONTROL_WORKING_DIR`).

## Persistence, exit, and restart

Live shells keep running on the Worker across browser reloads, workspace switches, and temporary disconnects; reconnecting replays the preserved screen so full-screen apps redraw cleanly. If the Worker itself restarts, the running shell cannot survive, but the tab keeps its final preserved screen so you can see where you left off.

When a shell exits, LeapMux appends an exit notice with the exit code (also readable via `leapmux terminal get` and `leapmux terminal wait --exit`). On an exited terminal tab, press **`Enter`** to start a fresh shell in the same working directory with newly minted remote-control credentials while preserving prior output above the new prompt, or press **`Ctrl+D`** to close the tab.

## Automatic remote control

{{< callout type="info" >}}
Remote control requires no checkbox or setup. Every terminal LeapMux spawns is automatically configured for the `leapmux` CLI whenever Worker remote control is enabled.
{{< /callout >}}

The Worker injects `LEAPMUX_CONTROL_*` environment variables — including `LEAPMUX_CONTROL_CLI` pointing at the Worker's matching `leapmux` binary — and strips any inherited parent variables so nested terminals always target themselves. For the complete environment variable table and CLI version-matching rules, see [CLI Guide — Inside a managed tab](/docs/using/cli-guide/#inside-a-managed-tab).

One intentional difference applies inside a **Quake terminal**: because a Quake terminal belongs to a directory rather than a single tab, it receives `LEAPMUX_CONTROL_TERMINAL_ID`, `LEAPMUX_CONTROL_WORKING_DIR`, and `LEAPMUX_CONTROL_WORKER_ID`, and omits `LEAPMUX_CONTROL_TAB_ID` and `LEAPMUX_CONTROL_TAB_TYPE`. Commands targeting the Quake terminal itself (`leapmux terminal get`, `leapmux terminal quake close`, `leapmux git status`) work with no arguments, while commands targeting a specific tab or agent require an explicit target argument instead of `self`.

From outside a terminal, scripts and agents can run commands (`leapmux terminal run`), send keys (`leapmux terminal send --key`), read rendered text (`leapmux terminal read`), and wait without polling (`leapmux terminal wait`). See [CLI Guide](/docs/using/cli-guide/) and [Control Command Reference — Terminals](/docs/reference/commands/terminals/).

## Closing a terminal

Closing a terminal tab removes it from your layout and stops the shell and its child process tree on the Worker. Closing a busy terminal triggers the two-click **Close tab** confirmation (see [Tabs & Layout](/docs/using/tabs-and-layout/#closing-tabs)), and closing the last tab on a worktree or dirty branch opens the **Close last tab** dialog (see [Worktrees & Branches](/docs/using/worktrees-and-branches/#dirty-worktree-protection-when-closing-tabs)).

## Related chapters

- [CLI Guide](/docs/using/cli-guide/) — `LEAPMUX_CONTROL_*` variables, zero-polling terminal waits, and remote control.
- [Settings & Preferences](/docs/using/settings/) — terminal themes, renderer backend, fonts, and Quake settings.
- [Keyboard Shortcuts](/docs/using/keyboard-shortcuts/) — terminal navigation, scrollback, and Quake bindings.
- [Worktrees & Branches](/docs/using/worktrees-and-branches/) — opening terminals in git worktrees.
