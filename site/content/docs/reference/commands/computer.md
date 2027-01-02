---
title: "Computer"
description: "Reference for leapmux computer commands: inspect, act on, record, and manage authorized Computer Use tabs on opted-in Workers."
type: docs
weight: 18
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

The commands on this page also take the [flags of every command](/docs/reference/commands/#flags-of-every-command). [Use the Command Line](/docs/cli/cli-guide/) explains how to sign in, select a target, and read the output.

## `leapmux computer`

Open, observe, and control authorized desktop sessions in Computer tabs on a Worker.

Aliases: `cu`.

### `leapmux computer open`

Open a new Computer tab on a Worker in physical or virtual session mode. Both modes require local opt-in on the host Worker (`leapmux daemon worker computer enable`).

The agent of a virtual desktop takes control with its first action, and it needs no user for that. On a physical desktop, the local user has control first: the agent can act after a user clicks "Resume Agent" in the tab. "controller" in the output says which of the two applies.

_Mutates state._

```text
leapmux computer open [flags]
```

| Flag | Description |
|---|---|
| `--mode string` | session mode: physical or virtual (default: virtual on Linux, physical elsewhere) (one of: physical, virtual) |
| `--display string` | initial display id |
| `--bind string` | agent tab id to bind to this Computer tab (default: the calling agent tab) |
| `--focus` | reveal and focus the Computer tab in open LeapMux windows |
| `--after string` | put the new Computer tab after this tab in manual workspace order |
| `--tile string` | tile of the new tab (default: the tile of this tab) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer open

# Open a Linux isolated virtual desktop tab.
leapmux computer open --mode virtual
```

### `leapmux computer list`

List active Computer sessions on a Worker.

_Aliases: `ls`._

```text
leapmux computer list [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer list
```

### `leapmux computer status`

Show the status and availability of a Computer session or Worker.

"controller" says who has control:

- "agent": the agent of the tab.
- "viewer": a user, in a view of the tab.
- "local": the person at the machine. Only a physical desktop has this value. An agent can act after a user gives it control.
- "nobody": nobody. Only a virtual desktop has this value. The agent of the tab takes control with its next action, unless it asked a user for help with "handoff".

```text
leapmux computer status [flags]
```

| Flag | Description |
|---|---|
| `--availability` | show Worker Computer Use availability without addressing a session tab |

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer status
leapmux computer status --tab 4cbb3f34
```

### `leapmux computer close`

Close a Computer tab and stop its session.

An agent can close a tab that it controls. Without `--force`, the command refuses while the tab records, because the close deletes the recording. It also refuses while another agent or the user has control, and during Private Entry. An agent cannot use `--force` to end what the user does.

_Aliases: `rm` · Mutates state._

```text
leapmux computer close [flags]
```

| Flag | Description |
|---|---|
| `--force` | close the tab also while it records, or while another agent or the user uses it |

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer close
leapmux computer close --tab 4cbb3f34 --force
```

### `leapmux computer displays`

List the displays available to a Computer session.

```text
leapmux computer displays [flags]
```

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer displays
```

### `leapmux computer bind`

Bind a Computer tab to an agent tab.

The present agent loses control at once. The session and a recording continue. On a physical desktop, the new agent can act after a user clicks "Resume Agent" in the tab. On a virtual desktop, it takes control with its first action. A paused session stays paused.

While a user has control, is in Private Entry, or records, no agent can run this command. When the user runs it then, the user keeps control.

_Mutates state._

```text
leapmux computer bind <agent> [flags]
```

| Argument | Description |
|---|---|
| `<agent>` | Agent tab target (id, prefix, or self). |

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer bind self --tab 4cbb3f34
```

### `leapmux computer unbind`

Remove the agent of a Computer tab. The agent loses control at once, and the session continues. No agent can act in the tab until somebody binds one to it.

_Mutates state._

```text
leapmux computer unbind [flags]
```

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer unbind --tab 4cbb3f34
```

### `leapmux computer snapshot`

Print the accessibility tree of the Computer session with element refs.

_Does not support `-q` / `--quiet`._

```text
leapmux computer snapshot [flags]
```

| Flag | Description |
|---|---|
| `-i, --interactive` | list visible controls with common interactive roles |
| `--within string` | show this ref and its descendants in the focused window |

_Common: `--tab`, `--display`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer snapshot
leapmux computer snapshot --display main
```

### `leapmux computer find`

Find accessibility elements by a text, by their role, or by both.

The search covers the focused window, also the elements for which a snapshot has no room. It never finds the value of a password field.

```text
leapmux computer find [text] [flags]
```

| Argument | Description |
|---|---|
| `[text]` | A part of the name or of the value of an element. The case does not matter. Omit it to find each element with the `--role`. |

| Flag | Description |
|---|---|
| `--role string` | keep only elements with this accessibility role; "button" also matches "AXButton" and "push button" |
| `--offscreen` | include controls outside the viewport and reveal them on use if the application supports native scrolling |
| `--context` | show the parent, position and matching text |
| `--wait duration` | wait for a matching element, at most 2m (default: 0s) |
| `--limit int` | maximum number of matching elements to return, at most 200 (default: 20) |

_Common: `--tab`, `--display`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer find "Run Tests"
leapmux computer find Save --role button
leapmux computer find --role link --limit 50
```

### `leapmux computer read`

Read the accessibility properties and bounds of one element ref.

_Does not support `-q` / `--quiet`._

```text
leapmux computer read [ref] [flags]
```

| Argument | Description |
|---|---|
| `[ref]` | An element ref from snapshot, find, or ocr, such as "e1" or "@e1". |

| Flag | Description |
|---|---|
| `--value` | print the readable value, including an empty value |

_Common: `--tab`, `--name`, `--role`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer read e1
```

### `leapmux computer screenshot`

Capture a screenshot of the Computer session, save it to disk, and print its path and shot id.

```text
leapmux computer screenshot [flags]
```

| Flag | Description |
|---|---|
| `--jpeg` | save a JPEG instead of a PNG |
| `--out string` | file path to write (default: a new file under .leapmux/tmp/computer/) |

_Common: `--tab`, `--display`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer screenshot
leapmux computer screenshot --jpeg --out screen.jpg
```

### `leapmux computer ocr`

Run on-device OCR on the current display of a Computer session.

_Does not support `-q` / `--quiet`._

```text
leapmux computer ocr [flags]
```

| Flag | Description |
|---|---|
| `--region string` | recognize only x,y,width,height in desktop coordinates |
| `--plain` | print one line per block without refs, places or confidence scores |

_Common: `--tab`, `--display`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer ocr
```

### `leapmux computer apps`

List running applications visible to a Computer session.

```text
leapmux computer apps [flags]
```

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer apps
```

### `leapmux computer windows`

List visible windows of a Computer session.

```text
leapmux computer windows [flags]
```

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer windows
```

### `leapmux computer clipboard`

Read or write the clipboard of a Computer session.

#### `leapmux computer clipboard read`

Read plain text from the Computer session clipboard.

_Does not support `-q` / `--quiet`._

```text
leapmux computer clipboard read [flags]
```

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer clipboard read
```

#### `leapmux computer clipboard write`

Write plain text to the Computer session clipboard (never logs or echoes input text).

_Mutates state._

```text
leapmux computer clipboard write [text] [flags]
```

| Argument | Description |
|---|---|
| `[text]` | Text to copy to the clipboard. Omit when passing `--stdin`. |

| Flag | Description |
|---|---|
| `--stdin` | read clipboard text from standard input instead of an argument |

_Common: `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer clipboard write "build-123"
```

### `leapmux computer pick`

Identify the element at &lt;x&gt;,&lt;y&gt;.

```text
leapmux computer pick <point> [flags]
```

| Argument | Description |
|---|---|
| `<point>` | Coordinates "&lt;x&gt;,&lt;y&gt;" of the desktop. |

_Common: `--tab`, `--display`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer pick 120,90
```

### `leapmux computer audit`

Print the Worker's redacted Computer Use audit log.

```text
leapmux computer audit [flags]
```

| Flag | Description |
|---|---|
| `--limit int` | maximum number of audit entries to return (default: 50) |
| `--before-seq int` | return entries with sequence number below this value |
| `--tab string` | only the entries of this computer tab, and those that concern no tab: an id, a unique id prefix, "id:&lt;id&gt;", or "title:&lt;title&gt;" (default: every tab of the Worker) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer audit
leapmux computer audit --tab 4cbb3f34 --limit 25
```

### `leapmux computer click`

Click a UI element or coordinate.

To fill and click in one batch, use `leapmux computer run`. In the Notepad Save As dialog, replace e2 and e3 with the file name and Save refs.

`printf '%s\n' 'fill e2 "C:\\Work\\Receipt.txt"' 'click e3' 'wait --window Receipt' | leapmux computer run --expect-app "Notepad"`

_Mutates state._

```text
leapmux computer click [target] [flags]
```

_Common: `[target]`, `--name`, `--role`, `--button`, `--modifiers`, `--shot`, `--coord-space`, `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer click e1
```

### `leapmux computer dblclick`

Double-click a UI element or coordinate.

_Mutates state._

```text
leapmux computer dblclick [target] [flags]
```

_Common: `[target]`, `--name`, `--role`, `--button`, `--modifiers`, `--shot`, `--coord-space`, `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer dblclick e1
```

### `leapmux computer hover`

Move the pointer over a UI element or coordinate.

_Mutates state._

```text
leapmux computer hover [target] [flags]
```

_Common: `[target]`, `--name`, `--role`, `--shot`, `--coord-space`, `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer hover e1
```

### `leapmux computer move`

Move the pointer to &lt;x&gt;,&lt;y&gt;.

_Mutates state._

```text
leapmux computer move <point> [flags]
```

| Argument | Description |
|---|---|
| `<point>` | Coordinates "&lt;x&gt;,&lt;y&gt;" (optionally with `--shot` &lt;id&gt;). |

_Common: `--shot`, `--coord-space`, `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer move 320,240
```

### `leapmux computer drag`

Press at &lt;from&gt;, drag to &lt;to&gt;, and release.

_Mutates state._

```text
leapmux computer drag [from] [to] [flags]
```

| Argument | Description |
|---|---|
| `[from]` | Start ref or point. Omit with `--from-name`. |
| `[to]` | End ref or point. Omit with `--to-name`. |

| Flag | Description |
|---|---|
| `--from-name string` | select a visible control by label, preferring an exact match |
| `--from-role string` | restrict the label to this accessibility role, as in find |
| `--to-name string` | select a visible control by label, preferring an exact match |
| `--to-role string` | restrict the label to this accessibility role, as in find |

_Common: `--button`, `--modifiers`, `--shot`, `--coord-space`, `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer drag 100,100 300,200
leapmux computer drag e1 e2
leapmux computer drag --from-name Amber --to-name Sent
```

### `leapmux computer scroll`

Scroll by &lt;dx&gt;,&lt;dy&gt; at the current pointer or `--at` target.

_Mutates state._

```text
leapmux computer scroll <delta> [flags]
```

| Argument | Description |
|---|---|
| `<delta>` | Distance "&lt;dx&gt;,&lt;dy&gt;" in pixels of the desktop, such as "0,240". A positive value scrolls right and down. Linux turns the wheel only once for each 40 pixels, so use at least 40 there. |

| Flag | Description |
|---|---|
| `--at string` | optional target to scroll at: a ref, a part of a line such as e5:Inbox, or a &lt;x&gt;,&lt;y&gt; point |

_Common: `--name`, `--role`, `--shot`, `--coord-space`, `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Scroll down.
leapmux computer scroll 0,240

# Scroll up in a list.
leapmux computer scroll 0,-240 --at e5
```

### `leapmux computer fill`

Focus a text field by ref and set its text (never logs or echoes input text).

To fill and click in one batch, use `leapmux computer run`. In the Notepad Save As dialog, replace e2 and e3 with the file name and Save refs.

`printf '%s\n' 'fill e2 "C:\\Work\\Receipt.txt"' 'click e3' 'wait --window Receipt' | leapmux computer run --expect-app "Notepad"`

_Mutates state._

```text
leapmux computer fill [ref] [text] [flags]
```

| Argument | Description |
|---|---|
| `[ref]` | An element ref from snapshot, such as "e2". |
| `[text]` | Text to enter. Use YYYY-MM-DD, YYYY-MM, HH:MM or YYYY-MM-DDTHH:MM only on a verified browser field. Other layouts need individual keys. Omit with `--stdin`. |

| Flag | Description |
|---|---|
| `--stdin` | read text from standard input instead of an argument |

_Common: `--name`, `--role`, `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer fill e2 "hello world"
```

### `leapmux computer type`

Type text into the focused element (never logs or echoes input text).

_Mutates state._

```text
leapmux computer type [text] [flags]
```

| Argument | Description |
|---|---|
| `[text]` | Text to type. Omit when passing `--stdin`. |

| Flag | Description |
|---|---|
| `--stdin` | read text from standard input instead of an argument |

_Common: `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer type "hello"
```

### `leapmux computer press`

Press a key or key chord.

_Mutates state._

```text
leapmux computer press <key> [flags]
```

| Argument | Description |
|---|---|
| `<key>` | Key name such as "Enter", "Tab", "Escape", or "s", or a chord such as "Ctrl+S". |

_Common: `--modifiers`, `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer press Enter
leapmux computer press Ctrl+S
leapmux computer press s --modifiers meta
```

### `leapmux computer menu`

Activate an application menu item (separate levels with "&gt;", e.g. "File&gt;Save").

_Mutates state._

```text
leapmux computer menu <path> [flags]
```

| Argument | Description |
|---|---|
| `<path>` | Menu path separated by "&gt;", such as "File&gt;Save". |

_Common: `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer menu "File>Save"
```

### `leapmux computer app`

Open, run, focus, or quit an application in the Computer session.

#### `leapmux computer app open`

Launch or open an application.

_Mutates state._

```text
leapmux computer app open <app> [flags]
```

| Argument | Description |
|---|---|
| `<app>` | Application name or bundle/desktop id. |

_Common: `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer app open TextEdit

# Open Clock on Windows if installed.
leapmux computer app open 'Microsoft.WindowsAlarms_8wekyb3d8bbwe!App'
```

#### `leapmux computer app run`

Run a program on the desktop of the Computer session. macOS and Windows refuse it.

The program starts in your home directory on the Worker, so give an absolute path for a program that is not on PATH. The command returns when the program opens a window, and after 2 seconds at the latest. LeapMux keeps no output of the program.

On a virtual desktop, the program has its own empty settings and ends with the desktop. On a physical desktop, it has your settings and keeps running.

_Mutates state._

```text
leapmux computer app run [flags] -- <program> [arg...]
```

| Argument | Description |
|---|---|
| `<program>` | Program on the Worker: a name on PATH, or an absolute path. |
| `[arg]...` | Argument of the program. The log of the Worker holds only the name of the program. |

| Flag | Description |
|---|---|
| `--wait-focused` | wait for the program name in the focused application name or ID on Linux |
| `--timeout duration` | limit `--wait-focused` to this duration, at most 2m (default: 30s) |

_Common: `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer app run -- gnome-calculator
leapmux computer app run -- "$PWD/target/debug/myapp" --demo

# Keep the output of the program.
leapmux computer app run -- sh -c 'exec myapp > /tmp/myapp.log 2>&1'
```

#### `leapmux computer app focus`

Bring an application to the front.

_Mutates state._

```text
leapmux computer app focus <app> [flags]
```

| Argument | Description |
|---|---|
| `<app>` | Application name or bundle/desktop id. |

_Common: `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer app focus TextEdit
```

#### `leapmux computer app quit`

Quit an application gracefully.

_Mutates state._

```text
leapmux computer app quit <app> [flags]
```

| Argument | Description |
|---|---|
| `<app>` | Application name or bundle/desktop id. |

_Common: `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer app quit TextEdit
```

### `leapmux computer window`

Focus, move, resize, or close a window in the Computer session.

#### `leapmux computer window focus`

Focus a window by id.

_Mutates state._

```text
leapmux computer window focus <window-id> [flags]
```

| Argument | Description |
|---|---|
| `<window-id>` | Window id from `leapmux computer windows`. |

_Common: `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer window focus w1
```

#### `leapmux computer window move`

Move a window to &lt;x&gt;,&lt;y&gt;.

_Mutates state._

```text
leapmux computer window move <window-id> <point> [flags]
```

| Argument | Description |
|---|---|
| `<window-id>` | Window id from `leapmux computer windows`. |
| `<point>` | Target top-left coordinates "&lt;x&gt;,&lt;y&gt;". |

_Common: `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer window move w1 100,80
```

#### `leapmux computer window resize`

Resize a window to &lt;w&gt;x&lt;h&gt;.

_Mutates state._

```text
leapmux computer window resize <window-id> <size> [flags]
```

| Argument | Description |
|---|---|
| `<window-id>` | Window id from `leapmux computer windows`. |
| `<size>` | Target size "&lt;w&gt;x&lt;h&gt;", such as "1280x800". |

_Common: `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer window resize w1 1280x800
```

#### `leapmux computer window close`

Close a window by id.

_Mutates state._

```text
leapmux computer window close <window-id> [flags]
```

| Argument | Description |
|---|---|
| `<window-id>` | Window id from `leapmux computer windows`. |

_Common: `--tab`, `--expect-app`, `--expect-window`, `--generation`, `--diff`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer window close w1
```

### `leapmux computer handoff`

Pause agent control and ask the user for a step, such as a sign-in. Do not read the screen until control returns.

_Mutates state._

```text
leapmux computer handoff <reason> [flags]
```

| Argument | Description |
|---|---|
| `<reason>` | What the human should do, such as "Complete login and hand control back". |

| Flag | Description |
|---|---|
| `--wait` | wait until the human explicitly hands control back to the agent |
| `--timeout duration` | with `--wait`, stop waiting after this long (at most 2m) (default: 2m0s) |

_Common: `--tab`, `--generation`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer handoff "Sign in and approve the prompt, then hand back" --wait --timeout 2m
```

### `leapmux computer record`

Start or stop recording a Computer session.

#### `leapmux computer record start`

Start recording a Computer session.

_Mutates state._

```text
leapmux computer record start [flags]
```

_Common: `--tab`, `--generation`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer record start
```

#### `leapmux computer record stop`

Stop recording a Computer session.

_Mutates state._

```text
leapmux computer record stop [flags]
```

_Common: `--tab`, `--generation`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer record stop
```

### `leapmux computer wait`

Wait until a condition holds in the Computer session, or until the timeout passes.

Give exactly one condition. When the timeout passes first, wait exits with code 6. `--agent-control` waits until the agent can act: after a user gave it control, or at once when nobody controls a virtual desktop. After a handoff, it always waits for the user.

_Does not support `-q` / `--quiet`._

```text
leapmux computer wait [flags]
```

| Flag | Description |
|---|---|
| `--focused` | require the matching `--app` or `--window` to have keyboard focus |

**Condition**

| Flag | Description |
|---|---|
| `--text string` | wait until the name or the value of an accessibility element contains this text |
| `--text-gone string` | wait until no accessibility element contains this text |
| `--ocr string` | wait until OCR output contains this text |
| `--app string` | wait until a visible window belongs to this application |
| `--window string` | wait until a visible window title contains this text |
| `--agent-control` | wait until the agent can act, for example after a user gave it control |
| `--delay-ms int` | wait this many milliseconds |
| `--timeout duration` | stop waiting after this long (at most 2m) (default: 30s) |

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux computer wait --text "Build succeeded"
leapmux computer wait --window "Settings" --timeout 30s
leapmux computer wait --agent-control --timeout 2m
```

### `leapmux computer run`

Run computer commands from standard input, one per line, until one fails.

Each line is a computer command without `leapmux computer`, using full command names such as "click e1". Empty lines and lines starting with "#" are skipped. Every line is validated before the first line runs. Execution stops at the first failing line and exits with that line's exit code.

_Mutates state._

```text
leapmux computer run [flags]
```

| Flag | Description |
|---|---|
| `--expect-app string` | apply `--expect-app` to every action line that does not set its own |
| `--expect-window string` | apply `--expect-window` to every action line that does not set its own |

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# In the Notepad Save As dialog, replace e2 and e3 with the file name and Save refs.
printf '%s\n' 'fill e2 "C:\\Work\\Receipt.txt"' 'click e3' 'wait --window Receipt' | leapmux computer run --expect-app "Notepad"

# Run a sequence of steps and stop immediately on failure.
printf '%s\n' 'click e1' 'wait --text "Saved"' | leapmux computer run
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `--name string` | select a visible control by label, preferring an exact match |
| `--role string` | restrict the label to this accessibility role, as in find |
| `--diff` | show only controls that appeared, disappeared or changed |
| `[target]` | Give a ref from snapshot or ocr such as "e5" or "@e5", a part of a line from ocr such as "e5:Save As", or "&lt;x&gt;,&lt;y&gt;" coordinates (combine with `--shot` &lt;id&gt; for shot-indexed coordinates). |
| `--button string` | mouse button: left, right, or middle (one of: left, right, middle; default: left) |
| `--modifiers string` | modifier keys to hold, joined by "," or "+", such as "meta,shift" |

**Target**

| Argument or flag | Description |
|---|---|
| `--worker string` | Worker: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" (default: $LEAPMUX_CONTROL_WORKER_ID) |
| `--tab string` | computer tab: an id, a unique id prefix, "id:&lt;id&gt;", or "title:&lt;title&gt;" (default: the newest computer tab that this tab opened or that is bound to it) |
| `--display string` | display id to inspect (default: the session's active display) |
| `--shot string` | shot id of an earlier screenshot, whose pixels the coordinates count |
| `--coord-space string` | coordinate space of the coordinates: shot, logical, or normalized (default: shot with `--shot`, and logical without it) (one of: shot, logical, normalized) |

**Guard**

| Argument or flag | Description |
|---|---|
| `--expect-app string` | refuse the action unless the focused application matches this name or id |
| `--expect-window string` | refuse the action unless the focused window title contains this text |
| `--generation int` | expected nonzero session generation (default: fetch the current generation before acting) |
