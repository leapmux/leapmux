---
title: "Terminals"
description: "Open a shell in a tab, show the Quake terminal above your tabs with one key, start an ended shell again, and choose the shells that LeapMux offers."
type: docs
weight: 9
---

A terminal tab runs a shell on the same machine as your agents. This page shows how to open one, how to show a shell above your tabs with one key, and what happens when a shell ends.

The shell reads your profile files, so it has the prompt, the aliases, and the `PATH` that you know. Programs that use the full screen also work, such as `vim`, `htop`, and `tmux`.

## Open a terminal

{{< tip-of-the-day >}}
Press [[cmd:app.newTerminal]], type a command such as `npm run dev`, and press Enter. LeapMux opens a terminal and runs the command in it.
{{< /tip-of-the-day >}}

1. Click **New Terminal** in the [tab bar](/docs/workspace/open-a-tab/), or press `⌘T` / `Ctrl+T`. The launcher opens.
2. Check the folder, and change it if necessary. The launcher starts with [the folder of the current tab](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab).
3. Type a first command, or leave the box empty.
4. Press `Enter`, or click **Open Terminal** or **Run in Terminal**.

The terminal opens in place of the launcher. When you typed a command, the shell runs it after it reads your profile files. The shell stays open when the command ends.

{{< screenshot src="new-terminal-dialog" alt="Launcher for a terminal with buttons for the Worker, the shell, the folder, Scratch, the Git mode, and Options, the command git status -sb, the checkbox Keep Draft, and the button Run in Terminal" caption="Check the shell and the folder above the box for the first command." >}}

The buttons above the box have these uses:

| Button | Use |
| --- | --- |
| Worker | The machine that runs the shell |
| Shell | Another shell, such as `bash` |
| Folder | The folder in which the shell starts |
| **Scratch** | [A new, empty folder](/docs/agents/start-an-agent/#work-without-a-project) for the shell |
| Git mode | Another branch or [a worktree](/docs/workspace/worktrees-and-branches/) |
| **Options** | A title, or a parent for a [child tab](/docs/workspace/open-a-tab/#open-a-child-tab) |

Press `Shift+Enter` to write a command of several lines. Select **Keep Draft** to open the terminal in the background and keep the form open for the next one.

To open a shell without the form, open the arrow menu of the tab bar and choose a shell under **Terminals**. The shell starts in the folder of the current tab too.

## Quake terminal

{{< tip-of-the-day >}}
Press [[cmd:terminal.toggleQuake]] to show a shell above your tabs, in the folder of the current tab. Press it again to hide the shell. The shell continues to run.
{{< /tip-of-the-day >}}

The Quake terminal is a shell in a panel that slides over your tabs. Use it for a short command, such as `git status`, without a new tab. The name comes from the console of the game Quake.

1. Select a tab. The shell starts in the folder of this tab.
2. Press ``⌃` `` / ``Ctrl+` ``. Use the key below `Esc`, and on a Mac the Control key, not the Command key. The panel opens.
3. Press the same keys to hide the panel.

{{< screenshot src="quake-terminal" alt="Transparent terminal panel that covers the upper part of three tiles and shows the output of git diff --stat" caption="The Quake terminal covers a part of your tiles while you use it." >}}

Each folder has its own Quake terminal. All tabs that work in one folder show the same shell, on all your devices. The keys show or hide the panel only on the device that you use. The commands `leapmux terminal quake open`, `close`, and `toggle` act in every open LeapMux window that has a tab in the folder.

The shell runs while the panel is hidden. It ends when you type `exit`, or when you close or archive the last tab that uses the folder. The next press starts a new shell.

You can set the position, the size, and the speed of the panel in **Preferences → Terminal**.

## Copy, paste, and scroll

{{< tip-of-the-day >}}
Select text in a terminal to copy it. You do not need to press a key.
{{< /tip-of-the-day >}}

- **Copy:** Select the text. LeapMux copies it at once.
- **Paste:** Press `⌘V` / `Ctrl+Shift+V`.
- **Scroll:** Use the mouse wheel, or press `⌥PageUp` and `⌥PageDown` / `Alt+PageUp` and `Alt+PageDown`. A terminal keeps the last 1,000 lines.
- **Rename the tab:** Double-click its name. When a program sets a window title, only the tooltip of the tab shows it.
- **Font and colors:** Set the size of the text and the background in **Preferences → Terminal**, and the color theme in **Preferences → Appearance**.

When you select text with a mouse, a small toolbar opens beside the selection:

- **Quote** and **Paste into Chat** add the text to your draft message for an agent, as a code block.
- **Comment** writes a [draft comment](/docs/guides/review-a-change/) on the text. Send it together with your other comments.
- **Ask in Side Chat…** asks a question about the text in a [side chat](/docs/agents/side-chats/).

{{< screenshot src="terminal-selection" alt="A terminal tab with the output of a failed test. One line is selected, and the small toolbar beside it has five buttons. The last one is Ask in Side Chat." >}}

The toolbar needs a mouse, because a terminal does not accept a selection with a finger. Some programs, such as `vim`, can read the mouse themselves. On Windows and Linux, hold `Shift` to select text in such a program. On macOS, you cannot select text while the program reads the mouse.

{{< screenshot src="terminal-pane" alt="Terminal tab with the output of git status and of go test in color" caption="A terminal tab beside the diff of a file." >}}

A dot on a terminal tab tells you that something happened while you looked at another tab:

- A program rang the bell or sent a notification.
- The shell ended.
- The shell did not start.

## When the shell ends

A shell continues to run when you close the browser, change to another workspace, or lose the connection. LeapMux shows the current screen when you come back. For the events that end a shell, such as a restart of the Worker, see [What Stops and What Keeps Running](/docs/machines/keep-agents-running/).

After the shell ends, the tab stays open and shows the last output with the exit code. The name of the tab is crossed out.

- Press `Enter` to start a new shell in the same folder. LeapMux keeps the old output above it, and it does not run the first command again.
- Press `Ctrl+D` to close the tab.

When you close a terminal tab, LeapMux stops the shell and all programs that it started. LeapMux [asks you first](/docs/workspace/tabs/#close-a-tab) when a program still runs.

## Use the leapmux command in a terminal

{{< tip-of-the-day >}}
Run `leapmux` in a terminal tab to control your workspaces. The command is already signed in, and its short name is `lmx`.
{{< /tip-of-the-day >}}

With the `leapmux` command, you control your workspaces from the shell. Every terminal has it with its own sign-in, except in the `.AppImage` version of LeapMux Desktop. There, [install the command](/docs/getting-started/installation/#install-the-leapmux-command) first. For example, this command shows the status of the tab:

```sh
leapmux tab get
```

A Quake terminal belongs to a folder and not to a tab. A command such as `leapmux tab get` therefore needs a target there. See [Commands Inside a Tab](/docs/cli/inside-a-tab/).

To open terminals, run commands in them, and read their output from a script, see [Wait for Agents, Terminals, and Events](/docs/cli/waits-and-events/) and [the terminal commands](/docs/reference/commands/terminals/).

## Choose the shells that LeapMux offers

The [Worker](/docs/machines/workers/), which is the program that runs your terminals, looks for shells when it starts. It offers your default shell first, and then each of these that it finds on its `PATH`: `sh`, `bash`, `zsh`, `fish`, `nu`, `elvish`, `pwsh`, and `powershell`.

The default shell is the first of these that exists:

1. The value of `LEAPMUX_DEFAULT_SHELL`
2. The value of `SHELL`
3. The login shell of your account, or PowerShell on Windows

To offer another list, set `LEAPMUX_SHELLS` in the environment of the Worker. Separate the shells with `:`, or with `;` on Windows. Each one is a name or a full path. For example, with `LEAPMUX_SHELLS=/bin/bash:fish`, the Worker offers the default shell, `/bin/bash`, and `fish`.

The Worker reads these variables only when it starts. A Worker that runs as a service does not see the variables of your shell. [Run as a Service](/docs/self-hosting/services/) shows how to give it variables.

## If something goes wrong

### A shell is missing from the list

The Worker looks for shells only when it starts, and only on its own `PATH`. Until its next start, open a terminal and type the name of the new shell. To make the Worker look again now, [restart it](/docs/machines/workers/). The restart ends all shells and all running turns on that machine, so wait until their work is complete.

### The key for the Quake terminal does nothing

On a Japanese keyboard, this key can change the input method. Choose another key for **Toggle Quake Terminal** in **Preferences → Keyboard Shortcuts**.

### The name of the tab is faded

The machine is offline, or your device lost the connection. The shell can still run. LeapMux shows its output again when the connection returns.

## Related

- [Start an Agent](/docs/agents/start-an-agent/): how to choose a folder and the other fields of the launcher.
- [Keyboard Shortcuts](/docs/preferences/keyboard-shortcuts/): all keys that work in a terminal.
- [Preferences](/docs/preferences/settings/): fonts, colors, and the Quake terminal.
