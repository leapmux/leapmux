# Computer Use Commands (`leapmux computer` / `cu`)

Use `leapmux computer` (alias `cu`) to observe and interact with an authorized visible desktop session on a Worker.

Once you have control, send several commands in one call. In the Save As dialog of Notepad, replace `e2` and `e3` with the file name and Save refs. Choose a folder that exists. The batch stops at the first failure.

```sh
printf '%s\n' 'fill e2 "C:\\Work\\Receipt.txt"' 'click e3' 'wait --window Receipt' | leapmux computer run --expect-app "Notepad"
```

In PowerShell, pipe the same lines as an array of strings. The double quotes and doubled backslashes reach the batch parser.

```powershell
'fill e2 "C:\\Work\\Receipt.txt"', 'click e3', 'wait --window Receipt' | leapmux computer run --expect-app "Notepad"
```

Each action inherits `--expect-app` and `--expect-window` unless the line sets its own check. A wait for a window or an app reports the focused window if the wait expires.

On Windows, `leapmux computer app open 'Microsoft.WindowsAlarms_8wekyb3d8bbwe!App'` opens Clock if installed. To open Settings, run `leapmux computer press Win+r`. Wait for the Run dialog. Then run `leapmux computer type ms-settings:about` and `leapmux computer press Enter`.

Computer Use starts disabled (`OFF`) on every Worker, for a physical and for a virtual desktop. Only the local user of the Worker machine can enable it. On a Mac, the user can do so on the start screen of LeapMux Desktop or during service setup. The user can also run `leapmux daemon worker computer enable --mode observe` or `leapmux daemon worker computer enable --mode control`. On macOS, the local user must also give `LeapMux Computer Use.app` the permission to record the screen and the permission to control all applications. The name of the second one differs between the versions of macOS: Accessibility until macOS 26, Device Control and Data Access in 27.0 to 27.2, and System & App Protection Override since 27.3. `leapmux doctor --computer` prints the steps for the macOS of the Worker. Give them to the user as they are. When macOS asks LeapMux Computer Use for direct access to the screen during authorized control, click **Allow** and continue.

On Windows, Computer Use needs a signed-in desktop. Use LeapMux Desktop, login startup, or a foreground Worker with `leapmux daemon solo run` or `leapmux daemon worker run`. Boot startup has no desktop.

On Linux, `leapmux computer open` starts an isolated desktop by default. `--mode virtual` needs a Linux Worker with `sway` or `Xvfb`, and fails on every other Worker. Physical Wayland sessions are unavailable. Never switch to another session to work around that limit.

A virtual desktop starts empty. `leapmux computer app open <app>` opens an installed application on it, and `leapmux computer app run -- <program> [arguments]` starts any other program, such as the one that you build. It ends with the desktop. On a physical Linux desktop, a program that you start this way stays. Applications on a virtual desktop have their own settings, without the sign-ins of the user. A snap does not start on a virtual desktop. Firefox and Chromium are snaps on Ubuntu, so use another package there, such as Google Chrome. To give Firefox a profile of your own there, run `leapmux computer app run -- env -u XRE_PROFILE_PATH firefox --profile <dir>`.

## Get control first

`leapmux computer open` and `leapmux computer status` print `controller=`.

**On a virtual desktop, act at once.** Nobody sits in front of it (`controller=nobody`), so your first action takes control. Wait for a user only in these cases, where an action exits with code `5`:

- A user has control (`controller=viewer`).
- You asked for help with `handoff`, and no user handed control back yet.
- The session is paused (`status=awaiting_handback`).

**On a physical desktop, a user must give you control first.** The person at the machine has it (`controller=local`). You can read the desktop, but each action exits with code `5`. So tell the user to click **Resume Agent** in the tab, and wait:

```sh
leapmux computer open --mode physical
leapmux computer wait --agent-control --timeout 2m
```

- `leapmux computer open` binds the tab to the agent that runs it. A tab that a terminal opens has no bound agent, and no agent can act in it. A user must select one in **To:**, or you run `leapmux computer bind self --tab <tab>`. This command also takes a tab from another agent that works in it, so bind such a tab only when the user asks for it.
- When somebody selects another agent for your tab, you lose control at once, and each action exits with code `5`. Do not take the tab back: open your own with `leapmux computer open`, and take this one with `bind self` only when the user asks for it. The new agent follows the two rules above, as for a new tab.
- Without `--tab`, a command uses the newest Computer tab that your tab opened or that is bound to your tab. When there is none, it exits with code `4`.
- You lose control when you send no request for 5 minutes. On a virtual desktop, your next action takes it again. On a physical one, ask the user to click **Resume Agent** again.
- After a user had control, and after each pause, take a new snapshot or screenshot before you act. When you read the screen before that, each action exits with code `5` until you do.

## Observation Hierarchy

Use `leapmux computer snapshot -i` for common interactive roles. Add `--within e5` to inspect a subtree. Use the full snapshot for custom controls. With `leapmux computer click e5 --diff`, `+` means appeared, `-` disappeared and `~` changed. The next snapshot supplies the new refs.

Use `leapmux computer find Email --offscreen` for a field outside the visible area. A ref marked `offscreen` requests native scrolling before input. If the application does not support scrolling to an element or creates the field only when visible, scroll manually and search again.

In a batch, use `fill --name Parcel "Blue crate"` followed by `click --role button --name Submit`. LeapMux looks up each visible label when the line runs. An exact label wins over a partial match. If several match, choose a ref from the reply. The same options work with `read`, `dblclick`, `hover` and `scroll`.

Use `leapmux computer find Amber --role ListItem --wait 5s` to get the first matching result with its refs. A partial result can omit other matches. Drag between refs with `leapmux computer drag e1 e2`, or mix targets as in `leapmux computer drag e1 --to-name Archive`.


Always prefer structured accessibility reads over screenshots:

1. **Accessibility snapshot:** `leapmux computer snapshot` lists visible controls with element refs (`e1`, `e2`, …). Use `leapmux computer find "<text>" [--role button]` to search by the name or the value of an element, or `leapmux computer find --role link` for each element with a role. The search also finds elements for which a snapshot has no room. Both can leave out an element that is scrolled out of view, most often on Linux. Try `--offscreen` before scrolling manually. When `truncated` is true, more elements can match: raise `--limit` (at most 200) or give a longer text. Use `leapmux computer read <ref>` to inspect bounds. When the output ends with `note:` (`notice` in the JSON), follow it: it says why elements are missing, and what helps. A ref stays valid only until the next `snapshot` or `find`. A ref follows its element, also when it moves. When a command says that the element is gone or has another name, search for it again. When it says that a window or a list covers the element, close that one first. When a snapshot says that it is incomplete because the application prepares its web content, take another one after 3 seconds. The first snapshot in Chrome or an Electron application turns on its list of elements until that application ends, and can take 2 seconds more.
2. **Windows & apps:** `leapmux computer windows` and `leapmux computer apps` identify the focused application and window IDs.
3. **On-device OCR:** `leapmux computer ocr` lists the visible text, one line for each ref, in each language of the manual. Use it when an application exposes a limited accessibility tree. To click a part of a line, give the ref and the text: `leapmux computer click "e12:Save As"`. When `truncated` is true, the time was over before the last line, so a text that is absent, or an empty result, says nothing. Make the window smaller, and try again.
4. **Screenshots & shot-indexed coordinates:** `leapmux computer screenshot` saves a PNG (or `--jpeg`) and prints its `shot_id`. When clicking by pixel coordinates instead of an element ref, pass `--shot <shot_id>` so the companion maps the coordinates back to the exact display geometry and scale factor captured in that shot. A coordinate can start with `-`, because a display can lie to the left of the primary one or above it. An old `shot_id` expires: take a new screenshot.

```sh
leapmux computer click 420,180 --shot s3-12 --expect-app "Settings"
```

Use `leapmux computer wait --app "System Settings" --focused` before typing. Without `--focused` a visible background window also matches. On Linux, `leapmux computer app run --wait-focused -- kate file.txt` waits for a focused application whose name or ID contains the program name. For a wrapper, use a separate wait for the actual application.

Use `leapmux computer find Dark --context` to see the parent, location and matching text. Use `leapmux computer read e5 --value` for the value at the last inspection. An empty line means an empty value. A protected or missing value prints `value unavailable`.

Use `leapmux computer ocr --region 100,150,720,400 --plain` for the text of a dialog. Omit `--plain` to keep the clickable refs and desktop coordinates. The four numbers are the left edge, top edge, width and height.

## When an application shows no elements

Some applications on Linux build their list of elements only when a program asks for it. LeapMux asks when you take a snapshot or search, so most applications need nothing from you. Some applications decide at their start. You then see one frame for the complete window, or "No matching elements":

| Application | It already runs | Start it with |
|---|---|---|
| Google Chrome, Visual Studio Code, Obsidian. Other applications based on Chromium or Electron should behave the same | Nothing to do | `leapmux computer app open <app>` |
| Firefox | Start it again | `leapmux computer app open firefox`, or the variable `GNOME_ACCESSIBILITY=1` |
| Kate and other Qt applications | Start them again when they show no elements | `leapmux computer app open <app>`, or the variable `QT_LINUX_ACCESSIBILITY_ALWAYS_ON=1` |

- **`app open` and `app run`** set both variables by themselves. To start a program from a shell, set the variable there: `GNOME_ACCESSIBILITY=1 firefox`.
- **An application that already runs can hold unsaved work.** Close it with `leapmux computer app quit <app>`, so that it can ask about unsaved changes itself, and then start it again. When you see unsaved work, ask the user.
- **The editor of Visual Studio Code** can have the name "The editor is not accessible at this time" in place of the name of the file. A click on that element still puts the cursor into the editor.
- **Do not use the option `--force-renderer-accessibility`.** LeapMux does not need it, and Visual Studio Code saves it and keeps its screen reader mode for each later start.
- **On a virtual desktop with `Xvfb`,** an open list of Firefox takes only keys: open it with a click, and then use the arrow keys and Enter.
- **When nothing helps,** use `leapmux computer ocr` and `leapmux computer screenshot`, and click by position with `--shot`.

## Guards, Control Leases, Prompts, and Secrets

- **Target guards:** Pass `--expect-app <name>` and/or `--expect-window <title>` on mutating commands. The companion checks the focused window right before each action. It refuses the action with exit code `5` when another window has the focus.
- **Results of an action:** `none` means that the screen did not change shortly after the action. `unverified` means that the action did not fail, but LeapMux could not confirm its result, for example because a field shows another text after `fill`. Read its `note:` (`error_message` in the JSON), and look at the screen before you continue. After `type`, it can mean that the order of the characters is not confirmed, so check the text. An input method such as Pinyin also takes the letters of `type`.
- A `fill` reports `confirmed` only when LeapMux reads the requested text in the target field. A change in the picture alone cannot confirm it. LeapMux never reads a password field.
- **Terminal input.** Start at a fresh prompt and take a screenshot to check the entire command before pressing Enter.
- **Dates and times.** Use ISO input such as `2027-01-15`, `14:30`, `2027-01-15T14:30` or `2027-01`. LeapMux accepts only tested combinations of browser, field and part order. It reads the complete result after input. Use individual keys for a layout it cannot verify. After an error, check the reported value before you act. When `fill` leaves the field unchanged, click each part in the order shown, use `press` for each digit, then run `press Tab` and check the result.
- **Code and other text with several lines:** an editor can indent typed lines by itself, so `type` and `fill` can give another text. Write the text with `leapmux computer clipboard write`, click into the editor, and paste it.
- **Session generations:** A pause, a failover, and the end of Private Entry increment `session_generation`. A handoff, a takeover, and another agent for the tab keep it, and the Worker then refuses your actions because you do not have control. The CLI fetches the current nonzero generation before sending writes; stale generations are refused with exit code `5`.
- **Sign-ins, passwords, and prompts of the system:** LeapMux does not pause for a password field, a permission prompt (Windows UAC, Linux Polkit, macOS), or a lock screen, and your input reaches them. Ask the user for a sign-in, and never type a password, a passkey, or a code that the user did not give you for this purpose. Answer a permission prompt only when it belongs to the task of the user. When you are not sure, ask. To ask, hand control over:

```sh
leapmux computer handoff "Sign in, then hand control back" --wait --timeout 2m
```

  After a handoff, do not read the screen until the user hands control back: no snapshot, screenshot, or `ocr`. You could see a user name, a code, or an account page. `--wait` also works when the session is paused already, but the user then does not see your message.

- **Private Entry:** While a user is in Private Entry, every read, action, and `wait` for something on the screen exits with code `5`. Do not repeat it. `handoff --wait` and `wait --agent-control` continue, and they succeed when the user hands control to you. Without an open handoff, ask the user to tell you when Private Entry ends.
- **Password managers and secrets:** You can see and use every application on the desktop, also a password manager. Do not open, read, or use one unless the user asks you to. `clipboard read` refuses content that its application marked as private. A password without this mark can come back. Never repeat or store a secret.
- **Interruption:** When the system gives no picture or takes no input for a time, for example while the display sleeps, each read and each action exits with code `7`. The session continues by itself, so do not ask for a handback.
- **Scroll:** `scroll` takes a distance in pixels of the desktop. A positive value scrolls right and down. Linux turns the wheel only once for each 40 pixels, so a smaller scroll has no effect until the next one in the same direction.
- **Linux:** When a long `type` stops with an error, the message gives the number of characters that arrived. Continue from there.
- **Programs with administrator rights on Windows:** Windows refuses your input in them. Hand the step to the local user.
- On Linux, screenshots and recordings of a physical desktop show the **control indicator**, and a click on the indicator reaches the application below it.
- **Stop shortcut:** The local user presses `Ctrl+Option+Escape` on macOS, or `Ctrl+Alt+Escape` on Linux and Windows, to stop control of the physical desktop. You cannot press it: LeapMux refuses it as a remote key. Wait for a user to hand control back explicitly.

## Common Commands

| Task | Command |
|---|---|
| Open a Computer tab | `leapmux computer open --mode physical`, `leapmux computer open --mode virtual --display <id>` |
| List sessions / status | `leapmux computer list`, `leapmux computer status` |
| Inspect UI | `leapmux computer snapshot`, `leapmux computer find [text] [--role <role>]`, `leapmux computer read <ref>`, `leapmux computer pick <x,y>` (the element at a point), `leapmux computer ocr`, `leapmux computer screenshot`, `leapmux computer apps`, `leapmux computer windows`, `leapmux computer displays` |
| Act on UI | `leapmux computer click <ref>`, `leapmux computer dblclick <ref>`, `leapmux computer hover <ref>`, `leapmux computer move <x,y>`, `leapmux computer drag <from> <to>`, `leapmux computer scroll <dx,dy>`, `leapmux computer fill <ref> <text>`, `leapmux computer type <text>`, `leapmux computer press <key>` (also a chord such as `Ctrl+S`), `leapmux computer menu <path>` |
| Manage apps & windows | `leapmux computer app open <app>` (a name such as `TextEdit`, or a bundle ID), `leapmux computer app run -- <program> [arguments]` (only on a Linux desktop), `leapmux computer app focus <app>`, `leapmux computer app quit <app>`, `leapmux computer window focus <id>`, `leapmux computer window move <id> <x,y>`, `leapmux computer window resize <id> <w>x<h>`, `leapmux computer window close <id>` |
| Clipboard | `leapmux computer clipboard read`, `leapmux computer clipboard write <text>` |
| Wait without polling | `leapmux computer wait --text <text> --timeout 30s` (also `--text-gone`, `--ocr`, `--app`, `--window`, `--agent-control`, `--delay-ms`) |
| Batch commands | `printf 'click e1\nwait --text Done\n' \| leapmux computer run` |
| Recording | `leapmux computer record start` (fails while a recording runs), `leapmux computer record stop` (cannot stop a recording that the user started) |
| Redacted audit log | `leapmux computer audit --limit 50` (every tab of the Worker), `leapmux computer audit --tab <tab>` |
| Close tab | `leapmux computer close`. Your own control does not stop it. It is refused while the user has control, is in Private Entry, or records, also with `--force`. It needs `--force` while another agent has control, and while the tab records, because the close deletes the recording. |
| Diagnostics | `leapmux doctor --computer` |

## Exit Codes

- `0`: success
- `1`: an unknown or expired `--shot`, or another request that the Worker rejects as malformed
- `2`: invalid arguments or flags
- `3`: missing scope (`computer:read` / `computer:write`) or unauthenticated
- `4`: Computer tab or element ref not found
- `5`: refused by Worker (policy off, a viewer or the local user holds control, awaiting explicit handback, another agent is bound to the tab, stale generation, `--expect-app`/`--expect-window` mismatch, or a close that needs `--force`)
- `6`: `wait` or `handoff --wait` timed out
- `7`: Worker or companion unavailable, or an interruption: the system gives no picture or takes no input for a time, for example while the display sleeps. The session continues by itself, so do not ask for a handback. Repeat the command later. `leapmux computer status` shows the interruption until it ends, and `wait` continues to wait.
