---
title: "Keyboard Shortcuts"
description: "The LeapMux shortcuts for macOS, Windows, and Linux, the keys that a web browser keeps for itself, the send keys, and how to change a shortcut."
type: docs
weight: 2
llms_full: false
---

This page lists the keyboard shortcuts of LeapMux and shows how to change them. A button or a menu item in LeapMux also shows its current shortcut.

## Learn these first

{{< tip-of-the-day >}}
Press [[cmd:app.nextAttentionTab]] to jump to the next tab that needs you, in any workspace.
{{< /tip-of-the-day >}}

| To do this | macOS | Windows / Linux |
| --- | --- | --- |
| Open a new agent | `⌘N` | `Ctrl+N` |
| Open a new terminal | `⌘T` | `Ctrl+T` |
| Open or close a quick shell over any tab | ``⌃` `` | ``Ctrl+` `` |
| Jump to the next tab that needs you | `⌘J` | `Ctrl+J` |
| Search tabs, files, and commands | `⌘K` | `Ctrl+K` |
| Send a message, also while the agent works | `⌘Enter` | `Ctrl+Enter` |
| Split the tile into two columns | `⇧⌘\` | `Ctrl+Shift+\` |

On macOS, `⌘` is Command, `⇧` is Shift, `⌥` is Option, and `⌃` is Control.

## Keys that a web browser keeps for itself

When you use LeapMux in a web browser, the browser acts on some keys and never passes them to LeapMux. The exact keys depend on the browser. Chrome and Edge keep all of these:

| Key | What the browser does | What to use in LeapMux |
| --- | --- | --- |
| `⌘N` / `Ctrl+N` | Opens a browser window | The **New Agent** button in the tab bar |
| `⌘T` / `Ctrl+T` | Opens a browser tab | The **New Terminal** button in the tab bar |
| `⌘W` / `Ctrl+W` | Closes the browser tab that shows LeapMux | The **×** on the LeapMux tab |
| `⇧⌘T` / `Ctrl+Shift+T` | Reopens a browser tab | **Reopen Closed Tab** in the right-click menu of a tab |
| `⇧⌘N` / `Ctrl+Shift+N` | Opens a private window | **Reopen Closed Tab** in the right-click menu of a tab |
| `Ctrl+PageUp`, `Ctrl+PageDown` (Windows and Linux) | Changes the browser tab | `Ctrl+Shift+[`, `Ctrl+Shift+]` |

To get every shortcut, choose one of these ways:

- Use LeapMux Desktop.
- In Chrome or Edge, install LeapMux as an app from the menu of the browser. The browser passes these keys to LeapMux in the window of an installed app.
- [Give the command another key](#change-a-shortcut).

## Find anything with the command palette

{{< tip-of-the-day >}}
Press `Shift` twice to open the command palette, and type a part of the name of a tab, a file, or a command.
{{< /tip-of-the-day >}}

The command palette is one search field for everything that you can open. Press `⌘K` / `Ctrl+K`, or press `Shift` twice quickly. The shortcut takes priority even in a terminal or a Browser tab. Double Shift also works in a terminal.

Type a few letters, select an entry with `↑` and `↓`, and press `Enter`. The palette searches these things:

- The approval prompts and the questions that wait for you, in every workspace. An entry opens the tab and shows the prompt. It never answers the prompt.
- Your recent navigation history, right below the prompts that need you.
- Your workspaces and open tabs, also the tabs after the ninth one.
- The files that the active branch changes.
- The entries of the [shared memory](/docs/workspace/shared-memory/), after you type at least one word.
- The skills and commands of the target agent.
- The [settings](/docs/agents/chat/#change-the-settings-during-a-session) of the target agent or draft, after you type at least one letter. `opus` or `xhigh` finds the option itself. `model` finds **Switch Model…**, which opens the list of the models. Press `Esc` to return from this list to your search.
- The commands of LeapMux. An entry also shows the shortcut of its command.

Start your search with a prefix to narrow the list:

- `/` searches only skills, commands, and settings of the target agent. Click **Change…** to pick another target agent or draft. Press `Enter` to prepare a skill in the composer, or press `⌘Enter` / `Ctrl+Enter` (or click **Run**) to run or queue it immediately. Built-in commands such as `/compact` and `/clear` run immediately on `Enter` when the active agent is idle and its composer is empty.
- `>` searches only commands of LeapMux and settings of the target agent.
- `@` searches only workspaces, tabs, shared memory, and changed branch files.

If another tool uses two presses of `Shift`, open **Preferences → Keyboard Shortcuts**, and turn off **Open the command palette with Shift Shift**. This changes only the device that you use now.

## Send a message

{{< tip-of-the-day >}}
By default, [[key:$mod+Enter]] sends a message into the running turn, and [[key:$mod+Alt+Enter]] puts it in the queue for later.
{{< /tip-of-the-day >}}

The composer is the message box below a chat. With the default settings, it uses these keys:

| Key | What it does |
| --- | --- |
| `⌘Enter` / `Ctrl+Enter` | Sends the message. While the agent works, the message goes into the running turn. |
| `⌥⌘Enter` / `Ctrl+Alt+Enter` | Sends the message to the queue. The agent reads it after the running turn. |
| `Enter` | Starts a new line. |

Two switches in the **+** menu of the composer change these keys. The first one is **Send with ⌘⏎** on macOS and **Send with Ctrl+⏎** on Windows and Linux. The second one is **Send and Steer**, which decides whether the main key sends into the running turn.

| Send with ⌘⏎ | Send and Steer | Into the running turn | Into the queue | New line |
| --- | --- | --- | --- | --- |
| On | On | `⌘Enter` / `Ctrl+Enter` | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `Enter` |
| On | Off | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `⌘Enter` / `Ctrl+Enter` | `Enter` |
| Off | On | `Enter` | `⌥Enter` / `Alt+Enter` | `Shift+Enter` |
| Off | Off | `⌥Enter` / `Alt+Enter` | `Enter` | `Shift+Enter` |

The **Send** button does the same as the main key.

Sometimes an agent cannot read a message during its turn. While **Send and Steer** is on, the message then waits in the queue. While it is off, the key with `⌥` / `Alt` does the same as [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer), and the agent reads the message next.

### Send a waiting message now

While the composer is empty, `⌘Enter` / `Ctrl+Enter` acts on the queue. It resumes a paused queue. It also puts a message into the running turn: the first message that the agent can take now. If that message shows [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer) and not **Steer**, the key does the same as that button.

When the queue waits for you to sign in to the agent again, the same key opens the dialog **Recover Login**. It confirms nothing in that dialog.

## All default shortcuts

{{< tip-of-the-day >}}
Jump to a tab of the current tile with [[cmd:app.switchToTab1]] to [[cmd:app.switchToTab9]], or step through the tabs with [[cmd:app.previousTab]] and [[cmd:app.nextTab]].
{{< /tip-of-the-day >}}

An action that **Preferences → Keyboard Shortcuts** lists has the same name here. "Unbound" means that the action has no key until you give it one.

{{< table-filter placeholder="Filter shortcuts by action, key, or section..." class="lm-table-filter--shortcuts" >}}

### App and workspaces

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Open Preferences | `⌘,` | `Ctrl+,` | |
| Open Usage | `⌘U` | `Ctrl+U` | On Windows and Linux, a focused terminal gets this key instead. |
| Command Palette | `⌘K` | `Ctrl+K` | [Searches tabs, files, and commands](#find-anything-with-the-command-palette). `Shift` twice does the same. |
| Search Everywhere… | `⇧⌘F` | `Ctrl+Shift+F` | Opens [Global Search](/docs/workspace/search/). On Windows and Linux, a focused terminal uses `Ctrl+Shift+F` for Terminal Find instead. An expandable launcher uses this key to toggle full view. |
| Find in Active Pane | `⌘F` | `Ctrl+F` | Opens the [Find bar](/docs/workspace/search/#find-inside-one-tab) in the active chat, file, artifact, or terminal. On Windows and Linux, a focused terminal gets `Ctrl+F` instead. |
| Next Search Result | `F4` | `F4` | Jumps to the next result in Global Search. |
| Previous Search Result | `⇧F4` | `Shift+F4` | Jumps to the previous result in Global Search. |
| New Workspace | `⌥⌘N` | `Ctrl+Alt+N` | Opens the launcher. The first tab creates the workspace. |
| New Scratch Agent | Unbound | Unbound | Opens the launcher with a [scratch folder](/docs/agents/start-an-agent/#work-without-a-project). |
| New Scratch Terminal | Unbound | Unbound | Does the same for a terminal. |
| New Automation… | Unbound | Unbound | Opens the form to create a new [Automation](/docs/automations/). |
| Open Side Chats | Unbound | Unbound | Opens the list of your [side chats](/docs/agents/side-chats/#find-a-side-chat-again). |
| Open Memory | Unbound | Unbound | Opens the [shared memory](/docs/workspace/shared-memory/). |
| Close a menu, a search, or a dialog | `Esc` | `Esc` | Closes one of them at a time. You cannot change this key. |

### Tabs

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| New Agent | `⌘N` | `Ctrl+N` | Opens the launcher with [the folder of the current tab](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab). |
| New Terminal | `⌘T` | `Ctrl+T` | Does the same for a terminal. |
| Configure Browser Tab | `⇧⌘B` | `Ctrl+Shift+B` | Opens the form for a new browser tab. |
| Configure Computer Tab | `⇧⌘U` | `Ctrl+Shift+U` | Opens the form for a new [Computer tab](/docs/workspace/computer/). |
| Close Active Tab | `⌘W` | `Ctrl+W` | |
| Reopen Closed Tab | `⇧⌘T` or `⇧⌘N` | `Ctrl+Shift+T` or `Ctrl+Shift+N` | |
| Switch to Tab 1 to 9 | `⌘1` to `⌘9` | `Ctrl+1` to `Ctrl+9`, or `Alt+1` to `Alt+9` | Counts tabs in the order shown in the focused tile, including drafts. The digits of the numeric keypad do not work here. |
| Previous Tab | `⇧⌘[` or `⌘PageUp` | `Ctrl+Shift+[` or `Ctrl+PageUp` | In LeapMux Desktop, `Ctrl+Shift+Tab` also steps to the previous tab. |
| Next Tab | `⇧⌘]` or `⌘PageDown` | `Ctrl+Shift+]` or `Ctrl+PageDown` | In LeapMux Desktop, `Ctrl+Tab` also steps to the next tab. |
| Jump to Next Tab Needing Attention | `⌘J` | `Ctrl+J` | Searches all workspaces. Questions and approval prompts come first. In a focused terminal on Windows or Linux, press `Ctrl+Shift+J`. |
| Toggle Floating Tab | Unbound | Unbound | Moves the tab into a floating window, or back into the main window. |
| Locate Active Tab | Unbound | Unbound | Shows the current tab in the sidebar. |
| Toggle Pin Tab | Unbound | Unbound | Pins or unpins the active tab. |

### Navigation

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Go Back | `⌘[`, `⌘←`, `⌃-`, or `BrowserBack` | `Alt+←` or `BrowserBack` | Steps back through visited tabs, workspaces, and places inside tabs. On macOS, `⌘←` works outside text fields, editors, and terminals. |
| Go Forward | `⌘]`, `⌘→`, `⌃⇧-`, or `BrowserForward` | `Alt+→` or `BrowserForward` | Steps forward through navigation history. On macOS, `⌘→` works outside text fields, editors, and terminals. |
| Show Navigation History… | Unbound | Unbound | Opens the navigation history list. Right-click or press and hold **Go Back** or **Go Forward** in the title bar to open it with the mouse. |

`BrowserBack` and `BrowserForward` work everywhere except when running LeapMux in Firefox. Mouse Back and Forward buttons work on every platform. On Windows and Linux, `Ctrl+[` and `Ctrl+]` pass through to a focused terminal. See [Navigate back and forward](/docs/workspace/tabs/#navigate-back-and-forward) for what navigation history restores.

### Launcher

{{< tip-of-the-day >}}
Did you just install an agent or add a branch? Press [[cmd:app.refreshNewTab]] in the launcher to update its lists.
{{< /tip-of-the-day >}}

These keys work in the launcher, the form that opens an agent, a terminal, a browser tab, or a Computer tab.

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Open the tab | `⌘Enter` | `Ctrl+Enter` | |
| Open the tab and keep the launcher open | `⌥⌘Enter` | `Ctrl+Alt+Enter` | For agents and terminals. The tab opens in the background. |
| Start a new line in the first command of a terminal | `⇧Enter` | `Shift+Enter` | |
| Refresh New Tab | `⌘R` or `F5` | `Ctrl+R` or `F5` | Updates the machines, agents, models, branches, and files. |
| Toggle Launcher Full View | `⇧⌘F` | `Ctrl+Shift+F` | Makes the launcher of a small tile larger. |
| Close the launcher | `Esc` | `Esc` | If you typed something, LeapMux shows **Undo** for a few seconds. |

### Layout and view

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Split Tile Horizontally | `⌘\` | `Ctrl+\` | Makes two rows. |
| Split Tile Vertically | `⇧⌘\` | `Ctrl+Shift+\` | Makes two columns. |
| Toggle Left Sidebar | `⌥⌘[` | `Ctrl+Alt+[` | |
| Toggle Right Sidebar | `⌥⌘]` | `Ctrl+Alt+]` | |
| Toggle Overview | `⇧⌘O` | `Ctrl+Shift+O` | Shows working agents, items that need attention, and the digest. |
| Scroll Active Tab Up One Page | `⌥PageUp` | `Alt+PageUp` | For agent and terminal tabs. |
| Scroll Active Tab Down One Page | `⌥PageDown` | `Alt+PageDown` | For agent and terminal tabs. |

### Tab bar and workspace list

These keys work while the tab bar or a row in the left sidebar has the focus. You cannot change them.

| Where the focus is | Key | What it does |
| --- | --- | --- |
| A tab | `←`, `→`, `Home`, `End` | Moves the focus to another tab. `Enter` opens that tab. |
| A tab | `Delete` | Closes the tab. |
| A workspace | `Space`, `→`, `←` | Opens or closes the list of its tabs. |
| A workspace, checkout, folder, or tab in the sidebar | `⌥↑` / `Alt+↑`, `⌥↓` / `Alt+↓` | Moves the row one place up or down in [manual order](/docs/workspace/workspaces/#arrange-the-rows). |
| A workspace | `F2` | Renames the workspace. |
| A workspace | `Shift+F10` | Opens the menu of the workspace. |

### Files

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Refresh Directory Tree | `⌘R` or `F5` | `Ctrl+R` or `F5` | A focused browser tab gets these keys instead. A focused terminal gets `F5`, and `Ctrl+R` on Windows and Linux. |
| Toggle Hidden Files | `⇧⌘H` | `Ctrl+Shift+H` | Shows or hides files that start with a dot. |

### Chat

{{< tip-of-the-day >}}
In a long chat, press [[cmd:chat.previousPrompt]] and [[cmd:chat.nextPrompt]] to step through your own messages.
{{< /tip-of-the-day >}}

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Insert Emoji | `⇧⌘.` | `Ctrl+Shift+.` | Opens the [picker](/docs/agents/chat/#send-a-message) in a chat or agent draft. You can also choose **Insert Emoji** in the Command Palette or select `/emoji` in slash completion. |
| Insert Unicode Character | `⌥⌘.` | `Ctrl+Alt+.` | Opens the same picker on **Unicode**. You can also choose **Insert Unicode Character** in the Command Palette or select `/unicode` in slash completion. |
| Resume Queue and Steer or Preempt | `⌘Enter` | `Ctrl+Enter` | Only while the composer is empty. |
| Go to Previous Prompt | `⌥⌘↑` | `Ctrl+Alt+↑` | |
| Go to Next Prompt | `⌥⌘↓` | `Ctrl+Alt+↓` | |
| Go to Previous Landmark That Needs You | `⌥⇧⌘↑` | `Ctrl+Alt+Shift+↑` | A turn that waits for you, was stopped, or failed. |
| Go to Next Landmark That Needs You | `⌥⇧⌘↓` | `Ctrl+Alt+Shift+↓` | |
| Go to Next Error | `⌥⌘E` | `Ctrl+Alt+E` | |
| Toggle Chat Outline | `⌘O` | `Ctrl+O` | |
| Go Back in Chat | `⌥⌘B` | `Ctrl+Alt+B` | Returns to where you were before you started jumping through the chat. |
| Send Message | Unbound | Unbound | Adds one more key that sends a message. |

### Terminal

{{< tip-of-the-day >}}
In a terminal on macOS, press [[cmd:terminal.lineStart]] and [[cmd:terminal.lineEnd]] to go to the start and the end of the line.
{{< /tip-of-the-day >}}

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Toggle Quake Terminal | ``⌃` `` | ``Ctrl+` `` | Uses Control on macOS too, because macOS uses ``⌘` `` to change windows. |
| Find in Terminal | `⌘F` | `Ctrl+Shift+F` | Opens the terminal Find bar. On Windows and Linux, `Ctrl+F` stays with the shell. |
| Open Quake Terminal | Unbound | Unbound | |
| Close Quake Terminal | Unbound | Unbound | |
| Send Ctrl+K to Terminal | | `Ctrl+Shift+K` | Sends `Ctrl+K` to the program in the terminal. On macOS, press `Ctrl+K` directly. |
| Go to Line Start | `⌘←` | | |
| Go to Line End | `⌘→` | | |
| Go to Previous Word | `⌥←` | | |
| Go to Next Word | `⌥→` | | |

### Browser tabs

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Select Element | `⇧⌘E` | `Ctrl+Shift+E` | Starts or stops the element picker in a focused browser tab. |

### Computer tabs

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Point & Ask | `⇧⌘E` | `Ctrl+Shift+E` | Starts or stops Point & Ask in a focused [Computer tab](/docs/workspace/computer/). |

### LeapMux Desktop

| Action | macOS | Windows / Linux | Notes |
| --- | --- | --- | --- |
| Open in External App | `⇧⌘E` | `Ctrl+Shift+E` | [Opens the folder of the tab in your editor](/docs/preferences/settings/#open-a-folder-in-your-editor). |
| Zoom In | `⌘=` or `⌘Num+` | `Ctrl+=` or `Ctrl+Num+` | |
| Zoom Out | `⌘-` or `⌘Num-` | `Ctrl+-` or `Ctrl+Num-` | |
| Actual Size | `⌘0` or `⌘Num0` | `Ctrl+0` or `Ctrl+Num0` | |
| Open Web Inspector | `⌥⌘I` or `F12` | `Ctrl+Alt+I` or `F12` | |
| Quit Application | `⌘Q` | `Ctrl+Q` | |

### Text editing in the composer

{{< tip-of-the-day >}}
The composer formats Markdown while you type. Press [[key:$mod+e]] for inline code, and `Tab` to indent a list item. When a format appears and you do not want it, press `Backspace` to get your characters back.
{{< /tip-of-the-day >}}

You cannot change these keys.

| Where the cursor is | Key | What it does |
| --- | --- | --- |
| Any text | `⌘E` / `Ctrl+E` | Turns inline code on or off. |
| Selected text or the cursor in a link | `⇧⌘K` / `Ctrl+Shift+K` | Adds a link to the selection or edits the current link. |
| The edge of inline code | `←`, `→` | Moves the cursor into or out of the code. The position of the cursor shows on which side you type. |
| Any text | `Shift+Tab` | Turns plan mode on or off, when the agent supports it. |
| The end of a format that you just typed, such as bold text or a link | `Backspace`, or `⌘Z` / `Ctrl+Z` | Brings back the characters that you typed. |
| An open autocompletion popup (`/`, `$`, `@`, `:`, `&`) | `↑`, `↓`, `Tab`, `Enter`, `Esc` | Moves through matches, accepts the highlighted item, or closes the popup. When you accept an agent setting, such as `/model opus`, it applies at once. |
| A mention popup with category tabs or an emoji popup | `⌥←`, `⌥→` / `Alt+←`, `Alt+→` | Changes the mention category or emoji skin tone. |
| A selected mention in the composer | `Shift+F10` | Opens the actions for the mention. |
| Right after an auto-replaced emoji (`:laugh:`) or HTML entity (`&middot;`) | `Backspace` | Restores the literal shortcode or entity text in one step. |
| A list item, a quote, or a code block | `Tab` | Adds one level of indentation. |
| The start of a list item or a quote | `Backspace` | Removes one level of indentation. |
| A heading | `Tab` | Makes the heading one level smaller. |
| The start of a heading | `Backspace` | Makes the heading one level larger. A level 1 heading becomes a normal paragraph. |
| A table | `Tab` | Goes to the next cell. In the last cell, it adds a row. |
| An empty list item | `Enter` | Moves the item out of the list by one level. In the middle of a list, this splits the list. |
| The first or last line of a code block, or the first or last row of a table | `↑`, `↓` | Moves the cursor to the text above or below. When no line for text is there, it adds one, which goes away if you leave it empty. |
| An empty code block | `Backspace` | Turns the block into a normal paragraph. |

For emoji and character suggestions (`:` and `&`), press `↑` or `↓` before `Enter` to accept a match. Otherwise, `Enter` keeps its usual function.

## Change a shortcut

{{< tip-of-the-day >}}
You can give each command another key in Preferences → Keyboard Shortcuts. Your shortcuts follow your account to every device.
{{< /tip-of-the-day >}}

1. Open **Preferences → Keyboard Shortcuts**.
2. Find the row of the command, and click its key in the column **Binding**. The button shows **Press Keys…**.
3. Press the new key combination. To cancel, press `Esc`.

LeapMux saves the new shortcut at once, for every device of your account. The column **Source** changes from "Default" to "Custom".

{{< screenshot src="preferences-keyboard-shortcuts" alt="The Keyboard Shortcuts category of Preferences: a table with the columns Command, Binding, and Source" caption="Click a key in the Binding column to change it, the × beside it to remove it, or the + to add another key." >}}

- **To add a second key:** click the **+** after the last key, and press the new combination. The command keeps its other keys.
- **When a command has two keys:** each key has its own button. Your new key replaces only the key that you clicked.
- **To remove a key:** click the **×** beside it. The other keys of the command stay. A command without a key shows "Unbound". Click that button to give the command a key again.
- **To go back:** click **Reset** in the row. The command gets all its default keys again.
- **When another command has the combination:** LeapMux refuses it and shows that command, but only when both commands have the same [condition](#limit-a-shortcut-to-one-situation). When the conditions differ, LeapMux accepts the combination, and the key can still run the other command. Choose another combination in that case.
- **When the combination has no `⌘`, `Ctrl`, `⌥` / `Alt`, or `⇧`:** it does not work while the cursor is in a text field. The keys `F1` to `F12` always work there.

## Use two keys in sequence, or set a condition

The table in Preferences records one combination for each key. To give a command a sequence of two keys, or to [limit a shortcut to one situation](#limit-a-shortcut-to-one-situation), write the setting `keybindings` with the [`leapmux` command](/docs/cli/cli-guide/).

{{< callout type="warning" >}}
`settings set` replaces the complete list of your custom shortcuts. First run `leapmux settings get keybindings --json`, and copy every entry that you want to keep.
{{< /callout >}}

This example gives one command a sequence, adds a second key to another command, and removes the key of a third one:

```bash
leapmux settings set keybindings '[
  { "command": "app.toggleHiddenFiles", "key": "F8 $mod+h" },
  { "command": "app.openPreferences", "key": "$mod+Comma" },
  { "command": "app.openPreferences", "key": "F9" },
  { "command": "app.closeActiveTab", "key": "" }
]'
```

- `command` is an ID from the [table below](#command-ids).
- `key` holds the combination. `$mod` is Command on macOS and Ctrl on Windows and Linux. A space separates the two steps of a sequence. Press the second step within one second.
- The entries of a command replace all its default keys. Write one entry for each key that the command must have, also for a default key that you want to keep. One entry with an empty `key` leaves the command without a key.

Write letters in lower case, and write these keys by name: `Comma`, `Backslash`, `BracketLeft`, `BracketRight`, `ArrowUp`, `PageUp`, `Numpad0` for a digit of the numeric keypad, and `grave` for the key below `Esc`. The list can hold 200 entries. LeapMux ignores an entry for `Escape`.

### Limit a shortcut to one situation

An entry can have a condition in `when`, such as `"when": "activeTabType == \"terminal\" && !dialogOpen"`. Without `when`, the entry uses the default condition of its command. You can use `&&`, `||`, `!`, `==`, `!=`, and parentheses.

| Name | Value |
| --- | --- |
| `activeTabType` | `"agent"`, `"terminal"`, `"browser"`, `"computer"`, `"file"`, `"image"`, `"artifact"`, `"artifact-group"`, `"artifacts"`, or `"usage"` |
| `platform` | `"mac"`, `"windows"`, or `"linux"` |
| `isDesktop` | True in LeapMux Desktop |
| `dialogOpen` | True while a dialog is open |
| `sidebarVisible` | True while the left sidebar is open |
| `draftTabActive` | True while the current tab is a launcher |
| `launcherExpandable` | True while the launcher can open its larger view |
| `inputFocused` | True while the cursor is in any text field |
| `editorFocused` | True while the cursor is in a Markdown editor |
| `chatInputFocused` | True while the cursor is in the composer |
| `chatInputEmpty` | True while the composer is empty |
| `terminalFocused` | True while a terminal has the focus |
| `browserFocused` | True while the page of a browser tab has the focus |
| `browserPaneFocused` | True while any part of a browser tab has the focus, such as its toolbar |
| `computerPaneFocused` | True while any part of a Computer tab has the focus, such as its toolbar |

### Command IDs

| Group | IDs |
| --- | --- |
| App and workspaces | `app.openPreferences`, `app.openUsage`, `app.commandPalette`, `app.openGlobalSearch`, `app.findInPane`, `app.searchNextResult`, `app.searchPreviousResult`, `app.newWorkspace`, `app.newScratchAgent`, `app.newScratchTerminal`, `app.newAutomation` |
| Tabs | `app.newAgent`, `app.newTerminal`, `app.configureBrowserTab`, `app.configureComputerTab`, `app.closeActiveTab`, `app.reopenClosedTab`, `app.switchToTab1` to `app.switchToTab9`, `app.previousTab`, `app.nextTab`, `app.nextAttentionTab`, `app.toggleFloatingTab`, `app.locateActiveTab`, `app.togglePinTab` |
| Navigation | `app.goBack`, `app.goForward`, `app.showNavigationHistory` |
| Launcher | `app.refreshNewTab`, `app.toggleLauncherFullView` |
| Layout and view | `app.splitTileHorizontal`, `app.splitTileVertical`, `app.toggleLeftSidebar`, `app.toggleRightSidebar`, `app.scrollActiveTabPageUp`, `app.scrollActiveTabPageDown` |
| Files | `app.refreshDirectoryTree`, `app.toggleHiddenFiles` |
| Chat | `chat.insertEmoji`, `chat.insertUnicode`, `chat.sendMessage`, `chat.advanceInputQueue`, `chat.previousPrompt`, `chat.nextPrompt`, `chat.previousAttention`, `chat.nextAttention`, `chat.nextError`, `chat.toggleOutline`, `chat.navigateBack` |
| Terminal | `terminal.toggleQuake`, `terminal.openQuake`, `terminal.closeQuake`, `terminal.find`, `terminal.sendCtrlK`, `terminal.lineStart`, `terminal.lineEnd`, `terminal.wordLeft`, `terminal.wordRight` |
| Browser tabs | `browser.selectElement` |
| Computer tabs | `computer.selectElement` |
| LeapMux Desktop | `app.openInExternalApp`, `app.zoomInWebview`, `app.zoomOutWebview`, `app.resetWebviewZoom`, `app.openWebInspector`, `app.quit` |

## If a shortcut does nothing, or runs by accident

- **A web browser took the key.** See [Keys that a web browser keeps for itself](#keys-that-a-web-browser-keeps-for-itself).
- **You pressed `AltGr`.** `AltGr` types a character, such as `€`, so LeapMux runs no shortcut with it. For a shortcut with `Ctrl+Alt`, press `Ctrl` and the left `Alt` key.
- **An input method is active.** LeapMux runs no shortcut while you compose Chinese, Japanese, Korean, or other text. The `Enter` that confirms the text does not send the message.

Shortcuts with a letter or a digit use the position of the key, so they stay in the same place on every keyboard layout. LeapMux shows the letter that a US keyboard has at that position. On a French keyboard, for example, the key `A` shows as `Q`.

## Related

- [Preferences](/docs/preferences/settings/) lists every other setting.
- [Queue, Schedule, and Steer Messages](/docs/agents/input-queue/) explains what happens to a message while the agent works.
- [Terminals](/docs/workspace/terminals/) explains the Quake terminal.
