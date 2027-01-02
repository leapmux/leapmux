---
title: "Preferences"
description: "Every setting in LeapMux Preferences: what it does, its default value, and whether it follows your account or stays on one device."
type: docs
weight: 1
llms_full: false
---

**Preferences** holds every personal setting of LeapMux. This page explains how to change a setting, and then lists each one with its default.

## Open Preferences and find a setting

{{< tip-of-the-day >}}
Press [[cmd:app.openPreferences]] to open Preferences, then press `/` to search every setting by name.
{{< /tip-of-the-day >}}

1. Press `⌘,` / `Ctrl+,`. You can also open the **Menu** button (☰) at the top left and choose **Preferences…**.
2. Choose a category on the left. To search all categories, press `/` and type a word, such as `font`.
3. Change the setting. LeapMux applies the change at once. A form with its own button, such as **Save Profile**, waits for that button.

{{< screenshot src="preferences-dialog" alt="The Preferences tab with the search box and the list of categories on the left, and the Appearance settings on the right. Each setting has an Account default menu beside its name." caption="The menu beside each setting shows where the value applies." >}}

The **Preferences** tab belongs to this window. It stays available when no Worker is online. Click **Maximize Preferences** to use the whole window, then **Show Beside Workspace** to see the effect of a setting beside your work. On a phone, Preferences fills the screen.

## Use one value everywhere, or another value on this device

{{< tip-of-the-day >}}
To give one device its own theme or font size, open the Account default menu beside the setting in Preferences and choose Override on This Device.
{{< /tip-of-the-day >}}

LeapMux stores most settings in one of two places. The tables below show the place in the column "Applies to".

- **Account:** LeapMux saves the value to your account. It applies in every browser and every desktop app where you sign in.
- **This device:** LeapMux saves the value in this browser, or in this installation of LeapMux Desktop. No other device sees it.

The last two settings under [Usage](#usage) are different. LeapMux stores them on your machines, although Preferences shows **This device** beside them.

You can also give an account setting a different value on one device:

1. Click **Account default** beside the setting.
2. Choose **Override on This Device**.
3. Change the value.

The setting now shows **Overridden on this device**. To use the value of your account again, click **Reset** below the setting.

The categories **Account**, **Apps**, **Agents**, **Memory**, and **Keyboard Shortcuts** always apply to the whole account. You cannot override them on one device.

When you delete the site data of a browser, you also delete the values of that device. The values of your account stay.

## Account and Apps

**Account** holds your profile, email address, password, and passkeys. **Apps** lists the programs that can use your account. [Account and Connected Apps](/docs/preferences/account/) explains both.

## Appearance

{{< tip-of-the-day >}}
The app, terminals, and code can each use a different color theme. Set all three in Preferences → Appearance.
{{< /tip-of-the-day >}}

| Setting | Applies to | Default | What it does |
| --- | --- | --- | --- |
| **Theme** | Account | **Default**, **System** | Sets the colors of the app, and whether the app is light, dark, or follows your system. |
| **Terminal theme** | Account | **Default (Dimidium)**, **Dark** | Sets the colors of terminals. **Match UI** follows the theme of the app. |
| **Syntax theme** | Account | **Match UI** | Sets the colors of code in chats, diffs, and files. |
| **Diff view** | Account | **Unified** | Shows a diff as one column (**Unified**) or two columns (**Side by side**), in a chat and in a file tab that you open. A file tab that is already open keeps its layout. |
| **Compact indentation** | Account | Off | Indents each level of the trees in the sidebars by 8 pixels instead of 16, so that long titles get more room. |
| **Custom UI fonts** | Account | Off | Uses your own fonts for the app. |
| **UI font stack** | Account | Empty | Lists those fonts. It appears when **Custom UI fonts** is on. |
| **Custom monospace fonts** | Account | Off | Uses your own fonts for terminals and code. |
| **Monospace font stack** | Account | Empty | Lists those fonts. It appears when **Custom monospace fonts** is on. |

LeapMux uses the first font of a list that your device has. Drag a font to change its place in the list, and double-click a font to edit its name. A list can hold 32 fonts.

After your monospace fonts, LeapMux tries its bundled **Hack NF** font. The icons of a Nerd Font therefore show correctly without any setup.

## Notifications

{{< tip-of-the-day >}}
Turn on Desktop notifications in Preferences → Notifications on each device where you want to see `leapmux notify` messages and terminal alerts.
{{< /tip-of-the-day >}}

| Setting | Applies to | Default | What it does |
| --- | --- | --- | --- |
| **Turn-end sound** | Account | **Ding dong** | Plays a sound when an agent finishes a turn, waits for your answer, or exits. |
| **Turn-end volume** | Account | 100% | Sets the volume of that sound. |
| **Desktop notifications** | This device | Off | Shows notifications of your operating system. LeapMux asks for the permission when you turn it on. |
| **Web Push** | This device (per Worker) | Off | Sends encrypted browser push notifications directly from each subscribed Worker while LeapMux is closed. |
| **Messaging channels** | Account | None | Connects Slack, Discord, or Telegram bots to receive alerts and answer non-secret approval prompts and questions remotely. |

LeapMux does not play the sound every time:

- Only the window that you used last plays it. Your other devices stay quiet.
- LeapMux plays it at most once per minute.
- A turn in which the agent used no tool makes no sound. A subagent or a muted tab makes no sound. A delegated tab makes no sound on turn end, and rings only when a pending question or approval escalates to you because its parent stops or stays idle (see [Tab notifications](/docs/workspace/tabs/#tab-notifications)).

With **Desktop notifications** on, two things show a notification:

- A terminal alert (OSC 9, 777, or 99) shows one when that terminal is not on the screen and its notification mode is **Normal**. A terminal bell does not.
- The command `leapmux notify` shows one while the LeapMux window is hidden, unless the sending tab is **Muted**.

With **Desktop notifications** off, LeapMux shows these messages in its own window.

With **Web Push** on for a Worker, that Worker sends RFC 8291 encrypted push notifications directly to your browser's push service whenever an approval prompt, question, failed Automation, turn error, or `leapmux notify` occurs, even when LeapMux is closed on that device. Clicking a push notification focuses or opens the exact LeapMux tab. Subscribe or unsubscribe per Worker in **Preferences → Notifications**, or manage subscriptions with `leapmux notification push list`, `test`, and `remove`.

With **Messaging channels**, your Workers share the sealed channel configuration across your account. Click **Add Channel…** to connect Slack (Socket Mode with `xoxb-` and `xapp-` tokens), Discord (Gateway bot token), or Telegram (long-polling bot token and chat ID), choose which events route to the channel, and list the platform user IDs allowed to approve or deny approval prompts. One online Worker holds the active Hub listener lease for each channel at a time, using your optional **Preferred listener Worker** when online and failing over automatically when it disconnects. Requests that ask for a secret send a link only without approve or deny buttons. Manage channels in the app or with `leapmux notification channel list`, `create`, `update`, `test`, and `delete`.

{{< screenshot src="preferences-notifications" alt="The Notifications panel in Preferences showing Turn-end sound, Desktop notifications, Web Push per-Worker subscriptions, and account-wide Messaging channels" caption="Configure per-Worker Web Push subscriptions and account-wide Slack, Discord, or Telegram messaging channels." >}}

## Chat & Composer

{{< tip-of-the-day >}}
Do you prefer `Enter` to send a message? Change Enter key behavior in Preferences → Chat & Composer.
{{< /tip-of-the-day >}}

The composer is the message box below a chat.

| Setting | Applies to | Default | What it does |
| --- | --- | --- | --- |
| **Expand agent thoughts** | Account | On | Shows the thoughts of an agent open instead of folded. |
| **Show hidden messages** | Account | Off | Shows the internal messages that LeapMux normally hides. |
| **Enter key behavior** | This device | `⌘Enter` / `Ctrl+Enter` sends | Chooses the key that sends a message. |
| **Send and steer** | Account | On | Sends a message into the running turn instead of into the queue. |
| **Composer status bar** | Account | On | Shows the branch, the model, the effort, and the mode below the composer. |

[Keyboard Shortcuts](/docs/preferences/keyboard-shortcuts/#send-a-message) shows what each key does for each choice.

You can also change these settings where you use them:

- **Expand Agent Thoughts** and **Show Hidden Messages** are in the tab bar. Click the arrow beside the new-tab buttons (**More Options**) and look under **Advanced**.
- The other three are in the **+** menu of the composer. There, **Enter key behavior** is **Send with ⌘⏎** on macOS and **Send with Ctrl+⏎** on Windows and Linux, and **Composer status bar** is **Show Status Bar**.

## Agents

This category sets your default agent, model, effort, and permissions for new agents and checks whether each coding agent can start on your machines.

{{< screenshot src="preferences-agents" alt="The Agents panel in Preferences showing Launch defaults at the top with rows for New agent tabs, Agents that an agent opens, and New automations, followed by Agents on your Workers with an online machine and an offline machine" caption="Set launch defaults at the top, and expand an online machine below to check its installed agents." >}}

### Launch defaults

**Launch defaults** sets the starting agent, model, effort, and permissions for new agents across all your machines. Your machines store these values in the shared account store, so one machine must be online to change them. See [Launch defaults](/docs/agents/permissions/#launch-defaults).

| Setting | Default | What it does |
| --- | --- | --- |
| **New agent tabs** | **Smart** permissions | Sets the default agent, model, effort, and permissions for agents that you open from the launcher or with `leapmux agent open`. |
| **Agents that an agent opens** | **Smart** permissions | Sets the defaults for child agents and reviewers that another agent opens. |
| **New automations** | **Smart** permissions | Pre-fills the agent, model, effort, and permissions in the **New Automation** form. Existing Automations do not change. |

Each row offers an optional agent and model picker, an optional effort chip (enabled once an agent is chosen), and **Agent’s Default**, **Smart**, or **Bypass** permissions. When two or more machines are online, **Models from** lets you inspect models from another machine. Programs without a **Smart** mode start in their own default when **Smart** is selected.

### Agents on your Workers

- Expand an online machine to check its installed agents, or click **Check All** to check every online machine.
- Each agent row shows its readiness, version, shell alias or executable paths, sign-in state, relevant environment variables, available models, and a hint when something blocks it.
- If an agent needs you to sign in, click **Run in Terminal** beside its command to open the program on that Worker. The terminal opens in a floating window beside Preferences, and the status checks again automatically when the command finishes.
- Click **Check Again** on a machine or on one agent to re-run the check, or **Copy Report** to copy a redacted report without the machine name.

A check starts the program of each agent and stops it again without sending a message to a model. A check of Hermes can start its gateway, which then stays running.

## Memory

These settings control the [shared memory](/docs/workspace/shared-memory/) of your agents. Your machines keep them, so one machine must be online to change them. They apply to the whole account.

| Setting | Default | What it does |
| --- | --- | --- |
| **Shared memory** | Off | Gives the agents in LeapMux one memory. Claude Code, Codex, and Muse Code then start without their own memories in LeapMux. |
| **Agent memories** | | Imports the notes that the agent programs keep on your machines, or an exported file. |
| **Where LeapMux keeps it** | | Shows each machine, and whether its copy is up to date. |
| **Entries** | | Opens the memory. |

## Search

These controls manage the local [search indexes](/docs/workspace/search/) on each of your Workers. Each Worker stores its own disposable index files and enforces its own quotas.

| Control | Default | What it does |
| --- | --- | --- |
| **Docs (MiB)** | 512 MiB | Sets the maximum disk budget for indexed chats and artifacts on that Worker. |
| **Code (MiB)** | 1024 MiB | Sets the maximum disk budget for indexed workspace code roots on that Worker. |
| **Save Quotas** | | Applies the updated disk budgets on that Worker. |
| **Pause Indexing** / **Resume Indexing** | Running | Pauses or resumes background indexing on that Worker. Deletions continue to scrub while paused. |
| **Rebuild Index** | | Rebuilds the Worker's document and code indexes from source data. |
| **Forget** | | Removes one indexed code root and deletes its cached code entries on that Worker. |
| **Clear Search Data…** | | Asks for confirmation, then deletes all indexed search data on that Worker. |

## Developer Tools

This category installs two things on each of your machines:

- **Terminal:** the `leapmux` command and shell completion, for your own terminals. The terminals in LeapMux have the command without this switch.
- **Coding agents:** the [Agent Skills](/docs/cli/agent-skills/), which teach your agents to use LeapMux. They work in LeapMux tabs and in your own terminals.

**Show setup reminders** is on by default for your account. LeapMux shows a banner when a connected machine needs setup or repair. Click × on the banner to pause or turn off reminders.

When you choose **Review…** or confirm a dismissal, the current banner closes in your other connected browsers and desktop apps on the same account. This leaves their device settings unchanged. A new session checks for reminders again.

- **Remind Me Later** hides the banner on this device for 24 hours, even if you reload the page or restart the app. It leaves the switch unchanged.
- **Turn Off on This Device** changes only this device.
- **Turn Off for Account** changes the account default and clears the override on this device. Other devices keep their overrides.

If you turn off reminders, turn **Show setup reminders** back on to restore them.

Expand a connected Worker and click **Run in Terminal** beside `leapmux setup` to review the changes on that machine. The terminal opens in a floating window beside Preferences, and the status checks again automatically when the command finishes.

A dot beside **Developer Tools** means that something on a machine needs a repair. Open the category to see it. [Set Up Developer Tools](/docs/cli/developer-tools/) explains the setup and the repairs.

## Terminal

{{< tip-of-the-day >}}
Set the font size and the background opacity for all terminals, including the Quake terminal, in Preferences → Terminal.
{{< /tip-of-the-day >}}

| Setting | Applies to | Default | What it does |
| --- | --- | --- | --- |
| **Terminal font size** | Account | 14 px | Sets the text size of all terminals, from 6 to 100 px. |
| **Terminal background opacity** | Account | 0.9 | Sets how much the background covers, from 0.05 to 1. The text stays solid. |
| **See-through terminals** | Account | On | Shows the windows and the wallpaper behind LeapMux through terminal tabs. LeapMux Desktop only. |
| **Quake terminal position** | Account | **Top** | Sets the edge from which the Quake terminal opens. |
| **Quake terminal size** | Account | 65% | Sets how much of the middle area the Quake terminal covers, from 20% to 100%. |
| **Quake terminal animation** | Account | 200 ms | Sets how long it takes to open or close, from 0 to 2000 ms. |
| **Terminal renderer** | This device | **Auto** | Chooses how the app draws terminal text: with the graphics processor (**WebGL**), or as text of the page (**DOM**). |

With **See-through terminals** on, **Terminal background opacity** sets how much you see through a terminal tab. Lower it to see more, or set it to 1 to make the background solid. The background colors that a program gives its text, such as in a status line or a diff, stay solid. A web browser cannot show what is behind its window, so the setting appears only in LeapMux Desktop. On Linux, it appears on Wayland, and on X11 if a compositor runs when LeapMux Desktop starts. A compositor is the program that combines the windows into one picture.

The [Quake terminal](/docs/workspace/terminals/) is the shell that you open and close over any tab with ``⌃` `` / ``Ctrl+` ``. It opens without an animation when your system asks for reduced motion.

**Auto** uses WebGL, except in LeapMux Desktop on Linux, where it uses DOM. A change applies to a terminal when it opens, so reload the page to change the open terminals.

## Desktop

{{< tip-of-the-day >}}
To keep your agents running when you close the window, turn on the tray icon or the menu bar icon in Preferences → Desktop.
{{< /tip-of-the-day >}}

This category appears only in LeapMux Desktop.

| Setting | Applies to | Default | What it does |
| --- | --- | --- | --- |
| **Menu bar icon** (macOS), **Tray icon** (Windows and Linux) | Account | Off | Shows an icon, and keeps LeapMux available when no window is open. |
| **When you close the window** | Account | **Hide to the menu bar** or **Hide to the tray** | Hides the window, or quits LeapMux. It appears when the icon is on. |
| **When you minimize the window** | Account | **Keep in the Dock** or **Keep in the taskbar** | Chooses where the window goes. It appears when the icon is on. |
| **Start at login** | Account | Off | Starts LeapMux when you sign in to the computer. |
| **Window at login** | Account | **Show the window** | Shows or hides the window at that start. Without the icon, a hidden window starts minimized. It appears when **Start at login** is on. |
| **Run local Worker on this device** | This device | Off | Runs agents and terminals on this computer while you use a remote Hub. It appears in distributed mode only. |
| **Let agents on your other machines use this computer** | This device | On | Lets the agents and terminals on your other machines use the local Worker of this computer. It appears in distributed mode only. |
| **Interactive SSH authentication** | This device | On | Lets LeapMux ask for passphrases, passwords, and security keys. |

{{< callout type="warning" >}}
While the icon is off, closing the window quits LeapMux. The agents and terminals that LeapMux Desktop runs on this computer then stop. See [What Stops and What Keeps Running](/docs/machines/keep-agents-running/).
{{< /callout >}}

### Run agents on this computer while you use a remote Hub

A Worker is the program that runs your agents and terminals on a machine. In distributed mode, LeapMux Desktop connects to a Hub on another machine and runs no agents by itself. To use this computer too:

1. Open **Preferences → Desktop**.
2. Turn on **Run local Worker on this device**. LeapMux can ask you to [prove your identity](/docs/security/authentication/#why-leapmux-asks-for-your-password-again) first.
3. On macOS, if the local Worker needs access to protected folders, click **Open Settings** and [grant Full Disk Access](/docs/getting-started/operating-system-permissions/#full-disk-access) to **LeapMux Desktop**. Then quit LeapMux Desktop and open it again.

The status beside the switch shows when the Worker is connected. This computer then appears in the **Workers** section of the sidebar.

The local Worker stops when you turn off the switch, log out of LeapMux, switch the mode, or quit LeapMux Desktop. LeapMux asks first when an agent or a terminal still works, or when a [side chat](/docs/agents/side-chats/) still answers. **Stop Worker…** in the menu of the Worker also turns off the switch.

While the local Worker runs, the agents and terminals on your other machines can use this computer too. They can read your files here, open terminals, and start agents. To refuse them, turn off **Let agents on your other machines use this computer**. The change applies immediately, and the agents on this computer keep running. You can also change this setting before you turn on the local Worker. [Refuse your other Workers](/docs/self-hosting/managing-workers/#refuse-your-other-workers) lists what the setting does not prevent.

### Choose how long LeapMux keeps an SSH key unlocked

These settings belong to **Interactive SSH authentication**. They apply when you [add a machine over SSH](/docs/machines/ssh-hosts/) from this computer.

| Setting | Applies to | Default | What it does |
| --- | --- | --- | --- |
| **Idle timeout** | This device | 4 hours | Locks a key that no connected machine used for this time. You can choose 15 minutes, 1 hour, 4 hours, or until you quit. |
| **Maximum key lifetime** | This device | 12 hours | Locks a key after this time, even when a machine uses it. You can choose 4, 8, or 12 hours, or until you quit. |
| **Lock on sleep or screen lock** | This device | Off | Locks all keys when the computer sleeps or its screen locks. |

The same rules apply to a password that you typed. A connected machine stays connected when its key locks, and LeapMux asks again at the next connection.

**Lock Now** locks all keys immediately. It does not delete a password that you saved in the password store of your operating system.

The dialogs in which LeapMux asks for a passphrase or a password need OpenSSH 8.5 or newer. **Diagnostics** shows the version that LeapMux found.

## Files & Applications

| Setting | Applies to | Default | What it does |
| --- | --- | --- | --- |
| **Preferred application** | This device | Empty | Sets the editor or file manager that opens your folders. LeapMux Desktop only. |
| **Reveal after download** | This device | On | Shows a downloaded file in your file manager. LeapMux Desktop only. |
| **Hidden files in directory picker** | Account | On | Shows files that start with a dot when you choose a folder. |
| **Confirm before opening untrusted links** | Account | On | Asks before opening links whose text does not match the address or that use unencrypted `http`. Non-`http(s)` schemes stay blocked. |
| **Trusted link domains** | Account | Common developer domains | Opens `https` links to listed domains directly without asking. Wildcards (`*.example.com`) match subdomains only. Use **Reset to Defaults** to restore the initial list or **Clear List** to prompt on every untrusted link. |

### Open a folder in your editor

{{< tip-of-the-day >}}
In LeapMux Desktop, press [[cmd:app.openInExternalApp]] to open the folder of the current tab in your editor.
{{< /tip-of-the-day >}}

1. Click **Open In…** in the title bar.
2. Choose an application. LeapMux opens the folder of the current tab in it, and remembers your choice as **Preferred application**.

From now on, the button shows the name of that application. Click it, or press `⇧⌘E` / `Ctrl+Shift+E`, to open the folder of the current tab.

- To use another application, click the arrow beside the button and choose one.
- After you install an application, click **Refresh App List** in the same menu.
- If you press the shortcut before you choose an application, LeapMux uses the first editor that it finds.
- The field **Preferred application** takes an ID, such as `vscode`.

The tab must run on this computer. LeapMux Desktop cannot open a folder of another machine.

## Usage

These settings control the **Usage** section of the sidebar and the Usage tab. [Usage and Limits](/docs/agents/usage/) explains the numbers.

| Setting | Applies to | Default | What it does |
| --- | --- | --- | --- |
| **Usage section in the sidebar** | This device | On | Shows the **Usage** section in the sidebar. |
| **Quota pace mode** | This device | **Workday (Mon–Fri)** | Compares your use of a limit with an even pace over weekdays, or over all days. |
| **Redact account identifiers** | This device | Off | Hides emails, organizations, and folder names in the Usage views and exports. |
| **Worker history retention & local CLI scanning** | One machine | 92 days, no scanning | Sets how long a machine keeps its usage history, and which agent histories it reads. |
| **Model pricing overrides** | Your online machines | None | Sets your own price for a model, in USD per million tokens, or uses the price of another model. |

To change the settings for the history of a machine:

1. Choose the machine.
2. Enter the number of days. `0` keeps the history without a limit.
3. Select the agents whose own history LeapMux may read. LeapMux then also counts the work that you did outside LeapMux.
4. Click **Save Worker**. To use the same values everywhere, click **Apply to All Online Workers** instead.

A machine that is offline does not get the change. LeapMux tells you which machines it skipped.

## Keyboard Shortcuts

This category changes the keys of the commands in LeapMux. See [Keyboard Shortcuts](/docs/preferences/keyboard-shortcuts/) for the defaults and for the steps.

## Advanced

| Setting | Applies to | Default | What it does |
| --- | --- | --- | --- |
| **Debug logging** | Account | Off | Writes detailed messages to the console of the browser or of LeapMux Desktop. |
| **When you log out** | This device | **Ask** | Keeps or deletes the data of your account on this device when you log out, such as unsent messages and closed tabs, or asks you each time. |
| **Trusted Worker keys** | This device | Empty | Lists the machines whose keys this device trusts, with the SHA-256 value of each key. |
| **Reset all browser overrides** | This device | None | Removes your overrides on this device, and returns the settings of this browser or app to their defaults. |

**When you log out** appears only where you sign in, so not in LeapMux Desktop in solo mode. The checkbox **Don't ask again** in the **Log Out** dialog changes it too. [Encryption and Data](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out) lists what LeapMux deletes and what stays.

Remove a key from **Trusted Worker keys** only when you know why it changed. See [Your Machines (Workers)](/docs/machines/workers/).

**Reset Overrides** does not change these values:

- The values of your account
- Your trusted keys
- **Run local Worker on this device**, **Let agents on your other machines use this computer**, and **Interactive SSH authentication** in LeapMux Desktop
- The values that LeapMux stores on your machines

## Administration

The **Administration** categories change the Hub, which is the server part of LeapMux, for everybody who uses it. Only an administrator sees them.

- **LeapMux Desktop in solo mode:** You are the administrator, and the categories are always unlocked.
- **A web browser, or a Hub on another machine:** Click **Unlock Administration…** and confirm your identity. LeapMux locks the categories again when that confirmation ends. With `leapmux up`, you are the administrator.

Which category you need depends on your task:

- To open LeapMux on your phone, you need only **Network Access**. See [Use a Phone or Another Computer](/docs/machines/phone-and-other-devices/).
- For all other categories, see [Configuration](/docs/self-hosting/configuration/).

## Change a setting from a script

`leapmux settings list` prints your account settings. `leapmux settings set <key> <value>` changes one. The [command reference](/docs/reference/commands/auth-and-session/) lists these commands. A setting that applies to this device has no command.
