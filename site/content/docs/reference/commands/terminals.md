---
title: "Terminals"
description: "Reference for leapmux terminal commands: open, type into, read, resize, and manage terminals."
type: docs
weight: 2
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

The commands on this page also take the [flags of every command](/docs/reference/commands/#flags-of-every-command). [Use the Command Line](/docs/cli/cli-guide/) explains how to sign in, select a target, and read the output.

## `leapmux terminal`

Open, type into, read and resize terminals.

Aliases: `term`.

### `leapmux terminal list`

List your terminals.

_Aliases: `ls`._

```text
leapmux terminal list [flags]
```

| Flag | Description |
|---|---|
| `--workspace string` | list only the terminals of this workspace (an id, a prefix, "title:&lt;title&gt;" or "self") |
| `--worker string` | list only the terminals hosted by this Worker (an id, a prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self") |
| `--state string` | list only the terminals in this status (one of: starting, ready, startup_failed, exited) |

```sh
leapmux terminal list
```

### `leapmux terminal get`

Show a terminal's status, size and directory (default: this terminal).

```text
leapmux terminal get [terminal] [flags]
```

_Common: `[terminal]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal get
leapmux terminal get 4cbb3f34
```

### `leapmux terminal open`

Open a new terminal in a new tab. Without `--workspace` and `--tile`, the new tab opens beside the tab that runs leapmux.

`--command` runs a command in the original interactive shell after its startup files run. On Unix, use Bash, zsh, fish, sh, Dash, Elvish, Nushell, Xonsh, or Yash. PowerShell also works. If Elvish has a startup file, its directory must allow the Worker to create a temporary link. The Worker reports a startup failure if the shell cannot acknowledge the handoff. A restart of the terminal does not run it again. If the Worker stops after claiming the command, recovery reports an unverified outcome without running it again. The command is the value of `--command`, or "-" to read it from stdin. Read its output with "terminal read", or wait for it with "terminal wait".

_Mutates state._

```text
leapmux terminal open [flags]
```

**Terminal**

| Flag | Description |
|---|---|
| `--command string` | evaluate this command in the original shell after startup ("-" reads stdin) |
| `--shell string` | shell to start (default: the Worker's default shell) |
| `--start-dir string` | directory the shell starts in (default: `--dir`) |
| `--title string` | tab title (default: the Worker picks one) |

**Wait**

| Flag | Description |
|---|---|
| `--wait` | wait after opening until `--exit`, `--text`, `--regex`, or `--change` holds |
| `--scrollback` | also search the retained scrollback from before the wait |

**Git &amp; Directory**

| Flag | Description |
|---|---|
| `--dir string` | working directory of the terminal: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |
| `--scratch` | create a new retained Scratch folder on the Worker |
| `--worktree string` | create a git worktree on this new branch and start in it |
| `--use-worktree string` | start in an existing git worktree by path, path:&lt;path&gt;, or branch:&lt;branch&gt; |
| `--checkout string` | check out this existing branch first |
| `--new-branch string` | create this branch and check it out first |
| `--base string` | the branch that `--worktree` or `--new-branch` starts from (default: the current branch) |

**Placement**

| Flag | Description |
|---|---|
| `--workspace string` | workspace of the new tab (default: the workspace of this tab); the tab lands on its first tile unless `--tile` says otherwise |
| `--tile string` | tile of the new tab (default: the tile of this tab) |
| `--first` | put the new tab first in manual workspace order. Pinned tabs stay first |
| `--last` | put the new tab last in manual workspace order. Pinned tabs stay first |
| `--before string` | put the new tab before this tab in manual workspace order. Pinned tabs stay first |
| `--after string` | put the new tab after this tab in manual workspace order. Pinned tabs stay first |
| `--child` | open under the tab that ran the command |
| `--parent string` | open under this tab |
| `--top-level` | open without a parent tab |
| `--attention string` | notification policy for the new tab (default: delegated with `--child` or `--parent`, normal otherwise) (one of: normal, delegated, muted) |
| `--focus` | show the new tab in the open LeapMux windows (default: on in an interactive terminal, off in an agent tab, in CI, and in a script; $LEAPMUX_FOCUS_NEW overrides this) |
| `--no-focus` | keep the new tab in the background |

_Common: `--exit`, `--text`, `--regex`, `--change`, `--timeout`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Open a terminal beside this tab and keep its id.
T=$(leapmux terminal open -q)

# Open a terminal in a new git worktree.
leapmux terminal open --worktree try-fix --dir ~/src/app

# Open a terminal in a new scratch folder.
leapmux terminal open --scratch

# Run the tests in a new terminal and wait until its shell exits.
leapmux terminal open --command 'make test; exit' --wait --exit
```

### `leapmux terminal send`

Type text into a terminal, then press keys. The text reaches the shell as it is, with no Enter added: add `--key` enter, or use "terminal run". The text is the second argument, "-" to read it from stdin, or `--file`. A text that starts with "-" needs "--" before it.

`--key` presses a key after the text. Repeat it to press several keys in order. The Worker encodes each key for the modes that the program in the terminal enabled, as the browser does, so "up" moves the cursor in a shell and in a full-screen program alike. A modifier on a cursor, editing or function key takes xterm's encoding, such as ESC [1;5D for ctrl-left. Key names: enter, tab, escape or esc, backspace, space, up, down, right, left, home, end, insert, delete, pageup, pagedown, f1 to f12, or one printable ASCII character, after any of ctrl-, alt- and shift-, such as ctrl-c, alt-b, shift-tab or ctrl-left; the names are case-insensitive, and a character keeps its case.

`--paste` sends the text as the browser sends a paste: each line ending becomes a carriage return, and when the program enabled bracketed paste, the text arrives between the paste markers, so the program inserts it instead of running each line. A paste end marker inside the text is removed, so the text cannot end its own paste.

The text and the keys travel in one request, so no other input can arrive between them.

_Mutates state._

```text
leapmux terminal send <terminal> [text] [flags]
```

| Argument | Description |
|---|---|
| `[text]` | The text, or "-" to read it from standard input. |

| Flag | Description |
|---|---|
| `--file string` | read the bytes from this file ("-" reads stdin) |
| `--key string` | press this key after the text, such as enter, ctrl-c or up; repeat it to press several keys in order (repeatable) |
| `--paste` | send the text as a paste, between bracketed-paste markers when the program enabled them |

_Common: `<terminal>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal send 4cbb3f34 $'make test\n'

# Stop the program in the foreground.
leapmux terminal send 4cbb3f34 --key ctrl-c

# Choose the second entry of a menu.
leapmux terminal send 4cbb3f34 --key down --key enter

# Paste a file into the program, as the browser pastes it.
leapmux terminal send 4cbb3f34 --paste --file snippet.py

# Type the bytes of a file, such as escape sequences.
leapmux terminal send 4cbb3f34 --file keys.bin
```

### `leapmux terminal run`

Run a command in a terminal: send the command line and press Enter, in one request, so no other input can arrive between them. The command is the second argument, "-" to read it from stdin, or `--file`. The line endings at its end are dropped, because the command presses Enter itself.

The command line arrives as a paste, as `terminal send --paste` sends it. A line editor that enabled bracketed paste therefore inserts it as it is: an abbreviation, an automatic closing bracket or a vi key binding cannot change it. A program without bracketed paste reads it as typed text. To type the command key by key in any case, run "terminal send &lt;terminal&gt; &lt;command&gt; `--key` enter".

By default the command returns as soon as the input is written. Pass `--wait` with `--exit`, `--text`, `--regex`, or `--change` to wait until that condition holds, or read output later with "terminal read".

`--text` and `--regex` look only at the output that follows the command line. The text that the terminal showed before does not count, and the command line does not count either, although the terminal shows it. You can therefore end each command with the same marker, such as "; echo DONE". When another program still runs in the terminal, its output counts too. The same applies to a program that draws an old text again, such as a full-screen program after a resize.

_Mutates state._

```text
leapmux terminal run <terminal> [command] [flags]
```

| Argument | Description |
|---|---|
| `[command]` | The command line, or "-" to read it from standard input. |

| Flag | Description |
|---|---|
| `--file string` | read the command line from this file ("-" reads stdin) |
| `--request-id string` | an id of your choice that makes a retry safe: a second run with the same id and the same arguments creates nothing new |
| `--wait` | wait after running until `--exit`, `--text`, `--regex`, or `--change` holds |
| `--after-offset int` | with `--change`, return immediately if screen_end_offset already exceeds this byte offset |

_Common: `<terminal>`, `--exit`, `--text`, `--regex`, `--change`, `--timeout`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal run 4cbb3f34 'make test'

# Run the command line that stdin holds.
echo 'go test ./...' | leapmux terminal run 4cbb3f34 -

# Run the tests, and wait for the line that the last command prints.
leapmux terminal run 4cbb3f34 'make test; echo DONE' --wait --regex '^DONE$' --timeout 10m
```

### `leapmux terminal read`

Print what a terminal shows, as plain text. The CLI replays the bytes that the Worker retains through a terminal emulator and applies recorded size changes in order. The emulator is a Go port of xterm.js, which the browser uses. Colors and other attributes do not print.

Each row loses its trailing blanks, and the empty rows at the end of the screen do not print, so a short output does not end in empty lines.

`--scrollback` also prints the lines above the screen: at most 1000, as in the browser, and only those that the bytes the Worker retains still hold. A full-screen program on the alternate screen has no scrollback, as in the browser, so `--scrollback` adds nothing there. `--lines` N keeps the last N lines of what the command prints otherwise.

`--json` adds the cursor, whose row and column count from 0 at the top left of the screen, and alternate_screen, which is true while a full-screen program uses the alternate screen. `--raw` prints the retained bytes as they are, with their escape sequences, so that "less -R" shows them.

_Aliases: `cat`._

```text
leapmux terminal read [terminal] [flags]
```

| Flag | Description |
|---|---|
| `-n, --lines int` | print only the last N lines |
| `--scrollback` | also print the lines above the screen |
| `--raw` | print the retained bytes as they are, with their escape sequences |
| `-f, --follow` | stream live output until Ctrl-C or shell exit |

_Common: `[terminal]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal read 4cbb3f34

# Print the last 200 lines, the scrollback included.
leapmux terminal read 4cbb3f34 --scrollback --lines 200

# Page through the retained bytes with their colors.
leapmux terminal read 4cbb3f34 --raw | less -R

# Follow live terminal output until Ctrl-C or shell exit.
leapmux terminal read 4cbb3f34 --follow
```

### `leapmux terminal attach`

Attach this terminal interactively to a LeapMux terminal over the encrypted Worker channel. Keystrokes travel straight to the remote PTY, output streams live to stdout, and local window resizes forward automatically.

Press Ctrl-] (ASCII 0x1d, or the key set by `--detach`) to detach cleanly without closing the remote shell.

To open a new terminal on a Worker and attach immediately in one step, use `leapmux worker shell`.

_Does not support `-q` / `--quiet`._

```text
leapmux terminal attach [terminal] [flags]
```

| Flag | Description |
|---|---|
| `--detach string` | key sequence that detaches without closing the remote shell (e.g. ctrl-], ctrl-b, ctrl-a) (default: ctrl-]) |

_Common: `[terminal]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal attach 4cbb3f34

# Attach with Ctrl-b as the detach key.
leapmux terminal attach 4cbb3f34 --detach ctrl-b
```

### `leapmux terminal ps`

List foreground and background processes running inside one or more terminals.

```text
leapmux terminal ps [terminal...] [flags]
```

| Flag | Description |
|---|---|
| `--all` | inspect every open terminal instead of a single target |
| `--workspace string` | inspect terminals in this workspace (implies `--all` when no targets are given) |

_Common: `[terminal]...` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal ps
leapmux terminal ps 4cbb3f34

# Inspect every terminal in the workspace.
leapmux terminal ps --all
```

### `leapmux terminal wait`

Wait until a terminal meets one condition, then print what met it:

- `--exit` waits until the shell of the terminal ends, and prints its exit code.
- `--text` waits until a line of the terminal holds the text.
- `--regex` waits until a line of the terminal matches the regular expression, in RE2 syntax.
- `--change` waits until the visible screen text changes (event-driven over the live Worker output stream, with no polling), and prints the updated screen. Pass `--after-offset` with screen_end_offset from a prior `terminal read --json` or `terminal wait --change --json` to return immediately if the terminal already produced output since that offset.

The CLI replays the output of the terminal through the emulator of "terminal read", so a line is the text that the terminal shows: an escape sequence, or a text that arrives in two parts, cannot break a match. The match is per line. A line that the terminal wraps at its width counts as one line, and it loses its trailing blanks, as "terminal read" prints it, so ^ and $ match at its ends. The command prints the line that matched. When several lines match at once, it prints the lowest one.

The text that the screen shows when the wait begins counts, so a wait for a text that the terminal already shows ends at once. Each line that appears later counts too, even one that scrolls off the screen before the CLI reads it. The wait follows size changes and applies them in order after reconnect. Use `--scrollback` to include the retained history from before the wait. To wait for the output of a new command only, start the command with `terminal run --wait`, which skips the text from before the command.

The command exits 0 when the condition holds. It exits 6 when the wait ended without it: `--timeout` passed, the shell ended before the terminal showed the text, or the shell failed to start. `--json` prints the status of the terminal in each case, and the exit code of the shell once it ended.

`--exit` ends at once for a shell that ended before the wait began, and prints its exit code, which the Worker keeps. When the Worker holds no record of the code, because it was killed while the shell ran, the command prints no exit code, says so on stderr, and still exits 0. `--exit` refuses the terminal that runs the command, because its shell cannot end while the wait runs in it.

`leapmux events --kind terminal` prints the bells, the titles, the notifications, the progress reports and the exits of terminals as they happen.

```text
leapmux terminal wait <terminal> [flags]
```

| Flag | Description |
|---|---|
| `--after-offset int` | with `--change`, return immediately if screen_end_offset already exceeds this byte offset |
| `--scrollback` | also search the retained scrollback from before the wait |

_Common: `<terminal>`, `--exit`, `--text`, `--regex`, `--change`, `--timeout`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Wait until the shell ends, and keep its exit code.
CODE=$(leapmux terminal wait 4cbb3f34 --exit)

# Wait until a server reports that it listens, for 2 minutes at most.
leapmux terminal wait 4cbb3f34 --text 'Listening on' --timeout 2m

# Look for a completed build in the terminal's retained output.
leapmux terminal wait 4cbb3f34 --text 'Build complete' --scrollback
```

### `leapmux terminal resize`

Resize a terminal.

_Mutates state._

```text
leapmux terminal resize <terminal> <cols> <rows> [flags]
```

_Common: `<terminal>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal resize 4cbb3f34 120 40
```

### `leapmux terminal restart`

Start a new shell in a terminal whose shell exited. The tab keeps its place.

A terminal whose shell still runs needs `--replace`. It stops that shell, which ends every program that runs in it, and starts a new one in the same tab.

`--shell` starts another shell, for example when the first one cannot start. The terminal keeps it for later restarts. `terminal shells --worker <worker>` lists the shells of a Worker.

_Mutates state._

```text
leapmux terminal restart <terminal> [flags]
```

| Flag | Description |
|---|---|
| `--replace` | stop the running shell before starting a new one in the same tab |
| `--command string` | run this command in the new shell after its startup files, or read it from stdin with - |
| `--shell string` | shell to start, also for later restarts (default: the shell that the terminal has) |
| `--allow-self` | replace this tab's shell even though it ends this command's own process |

_Common: `<terminal>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal restart 4cbb3f34

# Stop the running shell, and start a command in a new one.
leapmux terminal restart 4cbb3f34 --replace --command 'npm run dev'

# Start another shell when the first one cannot start.
leapmux terminal restart 4cbb3f34 --shell /bin/bash
```

### `leapmux terminal shells`

List the shells that a Worker offers.

```text
leapmux terminal shells [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal shells
```

### `leapmux terminal quake`

Show, hide, inspect, read, and drive the Quake terminal of a directory.

#### `leapmux terminal quake open`

Show the Quake terminal. The command acts in every open LeapMux window of your account that has a tab in the directory.

_Mutates state._

```text
leapmux terminal quake open [flags]
```

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal quake open
leapmux terminal quake open --dir '~/src/app' --worker name:build-box
```

#### `leapmux terminal quake close`

Hide the Quake terminal. The command acts in every open LeapMux window of your account that has a tab in the directory.

_Mutates state._

```text
leapmux terminal quake close [flags]
```

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal quake close
leapmux terminal quake close --dir '~/src/app' --worker name:build-box
```

#### `leapmux terminal quake toggle`

Show the Quake terminal if it is hidden, and hide it otherwise. The command acts in every open LeapMux window of your account that has a tab in the directory.

_Mutates state._

```text
leapmux terminal quake toggle [flags]
```

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal quake toggle
leapmux terminal quake toggle --dir '~/src/app' --worker name:build-box
```

#### `leapmux terminal quake get`

Show the status and details of the Quake terminal for a directory.

```text
leapmux terminal quake get [flags]
```

| Flag | Description |
|---|---|
| `--dir string` | the directory whose Quake terminal to inspect: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal quake get
leapmux terminal quake get --dir '~/src/app' --worker name:build-box
```

#### `leapmux terminal quake read`

Print what the Quake terminal of a directory shows.

_Aliases: `cat`._

```text
leapmux terminal quake read [flags]
```

| Flag | Description |
|---|---|
| `-n, --lines int` | print only the last N lines |
| `--scrollback` | also print the lines above the screen |
| `--raw` | print the retained bytes as they are, with their escape sequences |
| `-f, --follow` | stream live output until Ctrl-C or shell exit |
| `--dir string` | the directory whose Quake terminal to read: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal quake read
leapmux terminal quake read --lines 50
```

#### `leapmux terminal quake run`

Run a command in the Quake terminal of a directory (starts the Quake terminal if needed).

_Mutates state._

```text
leapmux terminal quake run [command] [flags]
```

| Argument | Description |
|---|---|
| `[command]` | The command line, or "-" to read it from standard input. |

| Flag | Description |
|---|---|
| `--file string` | read the command line from this file ("-" reads stdin) |
| `--dir string` | the directory whose Quake terminal to run in: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal quake run 'go test ./...'
leapmux terminal quake run 'make build' --dir '~/src/app' --worker name:build-box
```

#### `leapmux terminal quake send`

Type text or press keys in the Quake terminal of a directory.

_Mutates state._

```text
leapmux terminal quake send [text] [flags]
```

| Argument | Description |
|---|---|
| `[text]` | The text, or "-" to read it from standard input. |

| Flag | Description |
|---|---|
| `--file string` | read the bytes from this file ("-" reads stdin) |
| `--key string` | press this key after the text, such as enter, ctrl-c or up; repeat it to press several keys in order (repeatable) |
| `--paste` | send the text as a paste, between bracketed-paste markers when the program enabled them |
| `--dir string` | the directory whose Quake terminal to type into: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal quake send --key ctrl-c
leapmux terminal quake send "ls -la" --key enter
```

### `leapmux terminal close`

Close one or more terminal tabs and stop their shells. A close of a parent also closes every tab below it. The command refuses the whole close when one of the tabs to close is pinned. Unpin that tab first with `leapmux tab unpin`.

The last tab of a worktree, or of a branch with work that exists nowhere else, needs a decision about the checkout. Without `--worktree`, the command refuses to close it.

- keep: leave the files and the branch as they are. The close of a parent needs this value, and the close of several tabs takes no other one.
- push: push the commits of the branch, and leave the files as they are. It does not commit your changes. To push them too, commit them first.
- discard: delete the worktree and its branch. The command refuses a branch with commits that no other local branch, no tag, and no remote-tracking ref holds. It also refuses a worktree with uncommitted changes, an initialized submodule, a nested checkout, or a Git filter that the Worker could not inspect. `--force` deletes both also in these cases, and this work is lost. The result gives the commit ID that the branch had, and the command that restores the branch.

`--layout-only` removes a tab whose Worker is deregistered, and detaches its direct children.

_Aliases: `rm` · Mutates state._

```text
leapmux terminal close <terminal>... [flags]
```

| Flag | Description |
|---|---|
| `--worktree string` | what happens to the checkout when this is its last tab; a close that also closes child tabs needs keep; discard deletes the worktree and its branch (one of: keep, push, discard) |
| `--force` | with `--worktree` discard, delete the worktree and its branch also when this loses uncommitted changes, or commits that no other ref holds |
| `--layout-only` | remove one stale tab from the layout after its Worker is deregistered |
| `--allow-busy` | close even if work is in progress or the Worker cannot verify the tab's activity |
| `--allow-self` | close the tab even when it is this tab, which ends this command's own process |

_Common: `<terminal>...`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal close 87a19d5f

# Close the last tab of a worktree and keep the worktree.
leapmux terminal close 87a19d5f --worktree keep
```

### `leapmux terminal rename`

Rename a terminal tab.

_Mutates state._

```text
leapmux terminal rename <terminal> <title> [flags]
```

_Common: `<terminal>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal rename self "Release notes"
```

### `leapmux terminal reveal`

Show a tab in every LeapMux window that you have open: each window switches to the tab's workspace, and the tab becomes the active tab of its tile, as a click on the tab in the sidebar does.

Nothing stores the reveal. Which tab a window shows stays the window's own state, so a window that you open later shows what it showed before. A window that does not know the tab yet waits about 5 seconds for it, and then ignores the command.

_Mutates state._

```text
leapmux terminal reveal <terminal> [flags]
```

_Common: `<terminal>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux terminal reveal 87a19d5f

# Bring the tab that runs this command into view.
leapmux terminal reveal self
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `<terminal>` | A terminal id, a unique prefix of 4 or more characters of one, "id:&lt;id&gt;" for an id or id prefix, "title:&lt;title&gt;" or a bare case-insensitive title, or "self" for the terminal that runs this command. |
| `--workspace string` | narrow target lookup to this workspace (an id, a prefix, "title:&lt;title&gt;" or "self") |
| `--dir string` | the directory whose Quake terminal to act on: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |

**Wait**

| Argument or flag | Description |
|---|---|
| `--exit` | wait until the shell of the terminal ends, and print its exit code |
| `--text string` | wait until a line of the terminal holds this text |
| `--regex string` | wait until a line of the terminal matches this regular expression, in RE2 syntax |
| `--change` | wait until the visible screen text changes, and print the updated screen |
| `--timeout duration` | stop waiting after this long, such as 90s or 10m; 0 waits without a limit (default: 0s) |

**Placement**

| Argument or flag | Description |
|---|---|
| `--worker string` | Worker: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" (default: $LEAPMUX_CONTROL_WORKER_ID) |
