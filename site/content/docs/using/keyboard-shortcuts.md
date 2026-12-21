---
title: "Keyboard Shortcuts"
description: "Default keyboard shortcuts for workspaces, tabs, splits, terminals, and coding agents in LeapMux, plus account-synced customization in Preferences."
type: docs
weight: 13
---

You can open agents and terminals, switch tabs, split panes, toggle the Quake terminal, and steer the agent input queue without leaving the keyboard. Most workspace shortcuts can be remapped in **Preferences → Keyboard Shortcuts** (except `Esc`, fixed Markdown editor keys, and core desktop shortcuts like Zoom, Web Inspector, and Quit), and custom bindings sync automatically across your devices.

{{< callout >}}
Tooltips and dropdown menus always display your active binding automatically (for example, `New Agent (⌘N)` on macOS or `New Agent (Ctrl+N)` on Windows and Linux).
{{< /callout >}}

## Default keyboard shortcuts

{{< tip-of-the-day >}}
Press [[cmd:app.nextAttentionTab]] to cycle through tabs needing attention across all active workspaces.
{{< /tip-of-the-day >}}

{{< table-filter placeholder="Filter shortcuts by action, key, or section..." class="lm-table-filter--shortcuts" >}}

On macOS, modifiers use Apple symbols: `⌘` (Command), `⌃` (Control), `⌥` (Option), `⇧` (Shift), and `Esc` (Escape), with `Enter` for the Return key. On Windows and Linux, modifiers use `Ctrl`, `Alt`, and `Shift` joined with `+`.

### App & workspaces

{{< tip-of-the-day >}}
Press [[cmd:app.newWorkspaceDialog]] for New Workspace; `Esc` dismisses search, menus, and dialogs one layer at a time.
{{< /tip-of-the-day >}}

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Open Preferences | `⌘,` | `Ctrl+,` | Works anywhere in a workspace; also in the macOS desktop menu bar. |
| Open Usage | `⌘U` | `Ctrl+U` | Opens or focuses the Usage tab in the active workspace (`⌘U` stays active in macOS terminals; `Ctrl+U` yields to shell line-kill in focused terminals on Windows and Linux). |
| New Workspace Dialog | `⌥⌘N` | `Ctrl+Alt+N` | Active when no dialog is open. |
| Close menu or dialog | `Esc` | `Esc` | Closes one layer at a time: clears search or closes an open menu before closing the dialog underneath. |

### Tabs

{{< tip-of-the-day >}}
Jump to tile tabs with [[cmd:app.switchToTab1]]–[[cmd:app.switchToTab9]], or cycle tabs with [[cmd:app.previousTab]] and [[cmd:app.nextTab]].
{{< /tip-of-the-day >}}

{{< tip-of-the-day >}}
Press [[cmd:app.refreshNewTab]] on the New Tab view to refresh Workers, the selected agent's models, the Worker's shell list, Git branches, and the Files sidebar.
{{< /tip-of-the-day >}}

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| New Agent | `⌘N` | `Ctrl+N` | Shows the Agent launcher (or switches an open draft to Agent mode). |
| New Terminal | `⌘T` | `Ctrl+T` | Shows the Terminal launcher with an optional initial command (or switches an open draft to Terminal mode). For an instant shell without leaving your current tab, use ``⌃` `` / ``Ctrl+` `` ([Quake terminal](/docs/using/terminals/#quake-terminal)). |
| Close Active Tab | `⌘W` | `Ctrl+W` | Closes the displayed tab or local draft. |
| Reopen Closed Tab | `⇧⌘T` or `⇧⌘N` | `Ctrl+Shift+T` or `Ctrl+Shift+N` | Reopens the most recently closed tab or dirty draft in the active workspace (up to 20 entries per workspace). |
| Configure Browser Tab | `⇧⌘B` | `Ctrl+Shift+B` | Shows the Browser launcher (or switches an open draft to Browser mode). |
| Refresh New Tab | `⌘R` or `F5` | `Ctrl+R` or `F5` | Refreshes Workers, providers, the selected provider's models, the Worker's cached shell list (restart the Worker to detect newly installed shells), Git info, and the Files sidebar while a New Tab draft is active. Inactive inside focused Browser tabs (`⌘R` stays active in macOS terminals; `Ctrl+R` on Windows/Linux and `F5` on all platforms are inactive in focused terminals). |
| Toggle Floating Tab | `⇧⌘O` | `Ctrl+Shift+O` | Pops the active tab into a floating window, or docks a focused floating tab back into the main canvas. |
| Switch to Tab 1–9 | `⌘1`–`⌘9` or `⌥1`–`⌥9` | `Ctrl+1`–`Ctrl+9` or `Alt+1`–`Alt+9` | Selects the Nth visible tab in the focused tile. |
| Previous Tab | `⌘[` or `⌘PageUp` | `Ctrl+[` or `Ctrl+PageUp` | Wraps through tabs in the focused tile. |
| Next Tab | `⌘]` or `⌘PageDown` | `Ctrl+]` or `Ctrl+PageDown` | Wraps through tabs in the focused tile. |
| Locate Active Tab | Unassigned | Unassigned | Reveals the active tab in the sidebar. Assign a shortcut in Preferences. |
| Jump to Next Tab Needing Attention | `⇧⌘A` | `Ctrl+Shift+A` | Cycles through tabs in the **Needs attention** queue across workspaces, starting with waiting prompts. |

Without an active workspace, Agent, Terminal, and Browser shortcuts switch the welcome **New tab** launcher's mode; launching a tab creates a workspace automatically. Inside an open draft, `⌘Enter` / `Ctrl+Enter` submits the active mode (Agent, Terminal, or Browser), and `⌥⌘Enter` / `Ctrl+Alt+Enter` launches an Agent or Terminal tab in the background while keeping the draft open (**Keep draft**). Tab numbers and previous or next navigation include local drafts in displayed order.
### Layout & view

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Split Tile Horizontally | `⌘\` | `Ctrl+\` | Inserts a horizontal divider (stacked panes) in the focused tile. |
| Split Tile Vertically | `⇧⌘\` | `Ctrl+Shift+\` | Inserts a vertical divider (side-by-side panes) in the focused tile. |
| Toggle Left Sidebar | `⇧⌘[` | `Ctrl+Shift+[` | Collapses or expands the Workspaces and Workers sidebar. |
| Toggle Right Sidebar | `⇧⌘]` | `Ctrl+Shift+]` | Collapses or expands the Files sidebar. |
| Toggle Launcher Full View | `⇧⌘F` | `Ctrl+Shift+F` | Expands or collapses the center Full view overlay while a draft tab is active in a multi-tile layout. |
| Scroll Active Tab Up One Page | `⌥PageUp` | `Alt+PageUp` | Pages up in the active agent chat or terminal. |
| Scroll Active Tab Down One Page | `⌥PageDown` | `Alt+PageDown` | Pages down in the active agent chat or terminal. |

### Files

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Refresh Directory Tree | `⌘R` or `F5` | `Ctrl+R` or `F5` | Reloads git status and directory listings in the Files sidebar (inactive inside focused Browser tabs, inside focused terminals on Windows/Linux for `Ctrl+R`, and inside focused terminals on all platforms for `F5`; runs **Refresh New Tab** while a New Tab draft is active). |
| Toggle Hidden Files | `⇧⌘H` | `Ctrl+Shift+H` | Shows or hides dotfiles in the Files sidebar. |

### Chat & input queue

{{< tip-of-the-day >}}
Step across chat prompts with [[cmd:chat.previousPrompt]] / [[cmd:chat.nextPrompt]], or jump to turns needing you with [[cmd:chat.previousAttention]] / [[cmd:chat.nextAttention]].
{{< /tip-of-the-day >}}

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Resume Queue and Steer or Preempt | `⌘Enter` | `Ctrl+Enter` | Active in an agent tab when the composer is empty and no dialog or terminal is focused. |
| Send Message | Unbound | Unbound | Active only while the chat composer input is focused; bind a custom chord in Preferences if desired. |
| Go to Previous Prompt | `⌥⌘↑` | `Ctrl+Alt+↑` | Jumps to the previous prompt in the active agent tab. |
| Go to Next Prompt | `⌥⌘↓` | `Ctrl+Alt+↓` | Jumps to the next prompt in the active agent tab. |
| Go to Previous Landmark That Needs You | `⌥⇧⌘↑` | `Ctrl+Alt+Shift+↑` | Jumps to the previous finished turn waiting for you, interrupted turn, failed turn, or agent error in the active agent tab. |
| Go to Next Landmark That Needs You | `⌥⇧⌘↓` | `Ctrl+Alt+Shift+↓` | Jumps to the next finished turn waiting for you, interrupted turn, failed turn, or agent error in the active agent tab. |
| Go to Next Error | `⌥⌘E` | `Ctrl+Alt+E` | Jumps to the next error in the active agent tab (wraps around). |
| Toggle Chat Outline | `⌥⌘O` | `Ctrl+Alt+O` | Opens or closes the searchable transcript outline in the active agent tab. |
| Go Back in Chat | `⌥⌘B` | `Ctrl+Alt+B` | Returns to the scroll position before the last landmark jump. |

{{< callout type="info" >}}
**Windows AltGr layouts:** On a keyboard layout that types characters with `AltGr`, `Ctrl+Alt+E`, `Ctrl+Alt+O`, and `Ctrl+Alt+B` also fire for `AltGr+E`, `AltGr+O`, and `AltGr+B` because Windows reports `AltGr` as `Ctrl+Alt`. Give those three commands other chords in **Preferences → Keyboard Shortcuts** — see [Customizing shortcuts](#customizing-shortcuts).
{{< /callout >}}

With an empty composer, `⌘Enter` / `Ctrl+Enter` takes the first offered **Steer** or **Preempt** action, including an eligible question answer. It can also resume an ordinary pause. If no action is offered and the Worker reports a login issue, the shortcut opens **Recover login** directly. An advance that reports a new issue can also open the review while the same writable tab remains focused.

A login pause without a current process proposal waits for a refresh. Opening the review alone never resumes, steers or preempts held input. Check the selected scope and explicitly choose **Recover Login** to proceed.

When the composer has text, an attachment, or a pending prompt, `⌘Enter` / `Ctrl+Enter` submits the composer instead.

### Send keys and Send and steer

{{< tip-of-the-day >}}
By default, [[key:$mod+Enter]] steers into a running turn and [[key:$mod+Alt+Enter]] adds to the queue.
{{< /tip-of-the-day >}}

The composer has two send keys: the primary one, and the same key with `⌥` / `Alt` added. **Send with ⌘↩** and **Send and steer** in the composer's **+** menu decide what each one does:

| Send and steer | Send with ⌘↩ | Sends and steers into the running turn | Sends to the queue |
| --- | --- | --- | --- |
| On (default) | On (default) | `⌘Enter` / `Ctrl+Enter` | `⌥⌘Enter` / `Ctrl+Alt+Enter` |
| Off | On | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `⌘Enter` / `Ctrl+Enter` |
| On | Off | `Enter` | `⌥Enter` / `Alt+Enter` |
| Off | Off | `⌥Enter` / `Alt+Enter` | `Enter` |

The **Send** button does what the primary key does. A message that the running turn cannot take waits in the queue, as an ordinary send does: when no turn runs, when the queue is paused, or when the message has a schedule. With **Send and steer** on, neither key preempts, because a preemption interrupts the running turn: for an agent that can only preempt, the message waits in the queue. With **Send and steer** off, the key with `⌥` / `Alt` added sends and preempts for such an agent. See [Coding Agents](/docs/using/coding-agents/#input-queue-scheduling-and-steering) for queue controls and [Transcript Navigation](/docs/using/transcript-navigation/) for the scroll rail, outline, and episode header navigation pill.

### Terminal

{{< tip-of-the-day >}}
In macOS terminals, [[cmd:terminal.lineStart]] / [[cmd:terminal.lineEnd]] jump to line start or end and [[cmd:terminal.wordLeft]] / [[cmd:terminal.wordRight]] move by word.
{{< /tip-of-the-day >}}

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Toggle Quake Terminal | ``⌃` `` | ``Ctrl+` `` | Slides the per-directory Quake terminal open or shut from any tab. |

The Quake binding uses `Ctrl` on macOS as well because macOS reserves ``⌘` `` for switching app windows. Two unbound actions — **Open Quake Terminal** and **Close Quake Terminal** — let you assign separate open and close keys in Preferences.

When a terminal is focused on **macOS**, four extra bindings send standard shell navigation sequences:

| Action | macOS |
| --- | --- |
| Go to Line Start | `⌘←` |
| Go to Line End | `⌘→` |
| Go to Previous Word | `⌥←` |
| Go to Next Word | `⌥→` |

### Browser

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Select Element | `⇧⌘E` | `Ctrl+Shift+E` | Active while a browser tab holds the focus. Starts the element picker, or stops it while it runs. `Esc` also stops it. |

### Desktop app only

These bindings apply only in **LeapMux Desktop**:

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Open in External App | `⇧⌘E` | `Ctrl+Shift+E` | Opens the active tab's local directory in your chosen editor or file manager (solo mode only). While a browser tab holds the focus, the same keys run **Select Element** instead. |
| Open Web Inspector | `⌥⌘I` or `F12` | `Ctrl+Alt+I` or `F12` | Works on every desktop screen. |
| Zoom In | `⌘=` or `⌘Num+` | `Ctrl+=` or `Ctrl+Num+` | Works on every desktop screen. |
| Zoom Out | `⌘-` or `⌘Num-` | `Ctrl+-` or `Ctrl+Num-` | Works on every desktop screen. |
| Actual Size | `⌘0` or `⌘Num0` | `Ctrl+0` or `Ctrl+Num0` | Resets desktop zoom to 100%. |
| Quit Application | `⌘Q` | `Ctrl+Q` | Works on every desktop screen. |

In **LeapMux Desktop** solo mode, `⇧⌘E` / `Ctrl+Shift+E` (or the **Open In …** title-bar button) opens the active tab's directory in your preferred editor or file manager when the tab belongs to the bundled Worker. Use the chevron beside the button to switch detected editors or click **Refresh app list**. Workspace, repository, and branch menus in the left sidebar expose the same **Reveal in file manager** and **Open in …** actions.

## Chat editor keys

{{< tip-of-the-day >}}
The chat composer formats Markdown as you type — press [[key:$mod+e]] for inline code and `Tab` / `Shift+Tab` to indent lists.
{{< /tip-of-the-day >}}

Inside the chat composer, Enter behavior follows your **Enter key behavior** setting (toggle from the composer **[+]** menu or **Preferences → Chat & Composer**):

| Mode | Send message | Insert newline |
| --- | --- | --- |
| **`⌘Enter` / `Ctrl+Enter` sends** (default) | `⌘Enter` / `Ctrl+Enter` | `Enter` |
| **Enter sends** | `Enter` | `Shift+Enter` |

Built-in Markdown editor keys stay fixed: `Tab` and `Shift+Tab` indent or outdent lists and headings, `Backspace` lifts blockquotes and code blocks, `⌘E` / `Ctrl+E` toggles inline code, and `Shift+Tab` toggles plan mode on supported providers.

## Customizing shortcuts

{{< tip-of-the-day >}}
Remap shortcuts or record two-step key chords in Preferences → Keyboard Shortcuts — custom bindings sync across devices.
{{< /tip-of-the-day >}}

{{< screenshot src="preferences-keyboard-shortcuts" alt="LeapMux Preferences Keyboard Shortcuts panel listing commands, active key bindings, and Default or Custom sources" caption="Remap any workspace command in Preferences → Keyboard Shortcuts with conflict checking and account sync." >}}

Open **Preferences → Keyboard Shortcuts** (`⌘,` / `Ctrl+,`) to remap any workspace command:

- **Record a binding:** Click a shortcut cell and press your key combination, or press two combinations in sequence for a two-step chord.
- **Conflict checking:** LeapMux refuses bindings that conflict in the same context and identifies the conflicting command.
- **Unbind or reset:** Clear a binding to unbind it, or click **Reset** on any **Custom** row to restore its default.
- **Sync:** Up to 200 custom bindings sync immediately across all of your signed-in browsers and desktop apps.

`Esc` stays reserved for dismissing menus and dialogs, and core desktop shortcuts (Zoom, Web Inspector, Quit) stay fixed. On macOS Desktop, remapping **Open Preferences** to a single keystroke updates the native menu bar automatically.

{{< callout type="warning" >}}
**Chords cannot become macOS menu accelerators.** Binding **Open Preferences** to a two-step chord (such as `$mod+k $mod+s`) still works as a workspace shortcut, but the accelerator is omitted from the macOS native menu bar item.
{{< /callout >}}

### Scripting keybindings (`keybindings` JSON and `when` contexts)

Preferences writes custom bindings to the account-level `keybindings` setting, which you can also manage via `leapmux settings set keybindings '<json>'`. The value is a JSON array of up to 200 objects (`command`, `key`, and optional `when`; an empty `key` unbinds the command, and omitting `when` inherits the command's default clause):

```json
[
  { "command": "app.newAgent", "key": "$mod+Alt+a" },
  { "command": "app.closeActiveTab", "key": "" },
  { "command": "app.toggleHiddenFiles", "key": "$mod+k $mod+h" }
]
```

**Available `when` context keys** (supports `||`, `&&`, `!`, parentheses, `==`/`!=`, strings, and `true`/`false`): `isDesktop`, `platform` (`"mac"`, `"windows"`, `"linux"`), `dialogOpen`, `sidebarVisible`, `activeTabType` (`"agent"`, `"terminal"`, `"file"`, `"image"`, `"browser"`, `"artifact"`, `"artifacts"`, `"usage"`), `draftTabActive`, `launcherExpandable`, `inputFocused`, `editorFocused`, `chatInputFocused`, `chatInputEmpty`, `terminalFocused`, `browserFocused` (the page of a browser tab holds the keyboard focus), and `browserPaneFocused` (any part of a browser tab, such as its toolbar or its page, holds the keyboard focus).

**Bindable workspace command IDs:**

| Command ID | Action |
| --- | --- |
| `app.newAgent`, `app.newTerminal`, `app.closeActiveTab`, `app.reopenClosedTab` | New Agent, New Terminal, Close Active Tab, Reopen Closed Tab |
| `app.configureBrowserTab`, `app.newWorkspaceDialog`, `app.openUsage` | Configure Browser Tab, New Workspace Dialog, Open Usage |
| `app.toggleFloatingTab`, `app.toggleLauncherFullView`, `app.openPreferences`, `app.openInExternalApp` | Toggle Floating Tab, Toggle Launcher Full View, Open Preferences, Open in External App |
| `app.refreshNewTab`, `app.refreshDirectoryTree`, `app.toggleHiddenFiles` | Refresh New Tab, Refresh Directory Tree, Toggle Hidden Files |
| `app.switchToTab1` … `app.switchToTab9` | Switch to Tab 1–9 |
| `app.previousTab`, `app.nextTab`, `app.nextAttentionTab` | Previous / Next Tab, Jump to Next Tab Needing Attention |
| `app.scrollActiveTabPageUp`, `app.scrollActiveTabPageDown` | Scroll Active Tab Up / Down One Page |
| `app.splitTileHorizontal`, `app.splitTileVertical` | Split Tile Horizontally / Vertically |
| `app.toggleLeftSidebar`, `app.toggleRightSidebar` | Toggle Left / Right Sidebar |
| `chat.sendMessage`, `chat.advanceInputQueue` | Send Message, Resume Queue and Steer or Preempt |
| `chat.previousPrompt`, `chat.nextPrompt` | Go to Previous / Next Prompt |
| `chat.previousAttention`, `chat.nextAttention` | Go to Previous / Next Landmark That Needs You |
| `chat.nextError`, `chat.toggleOutline`, `chat.navigateBack` | Go to Next Error, Toggle Chat Outline, Go Back in Chat |
| `terminal.toggleQuake`, `terminal.openQuake`, `terminal.closeQuake` | Toggle / Open / Close Quake Terminal |
| `terminal.lineStart`, `terminal.lineEnd`, `terminal.wordLeft`, `terminal.wordRight` | Go to Line Start / End, Previous / Next Word (macOS) |
| `browser.selectElement` | Select Element |

## Keyboard layouts and input methods

- **Layout-independent:** Shortcuts match physical key positions rather than printed characters, so bindings like ``⌃` `` / ``Ctrl+` `` and `⌥⌘N` work consistently across non-US layouts.
- **Safe while typing:** Unmodified single-letter bindings never fire inside text inputs, while modifier shortcuts and function keys (`F1`–`F12`) remain active.
- **Input Method Editor (IME) safe:** Shortcuts pause automatically while composing CJK or other IME text, and confirming an IME composition never sends a chat prompt.

## Related chapters

- [Settings & Preferences](/docs/using/settings/) — full Preferences dialog and account-vs-device sync.
- [Tabs & Layout](/docs/using/tabs-and-layout/) — tabs, splits, grids, floating windows, and sidebars.
- [Coding Agents](/docs/using/coding-agents/) — input queue steering, preemption, and plan mode.
- [Terminals](/docs/using/terminals/) — terminal tabs and the Quake terminal.
