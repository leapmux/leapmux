---
title: "What Stops and What Keeps Running"
description: "What happens to agents, terminals, and queued messages when you close the window, quit, sleep, or log out, and two ways to keep agents running."
type: docs
weight: 1
---

This page tells you which actions stop your agents and terminals, what comes back afterwards, and how to keep them running.

Agents and terminals run on a computer, not in the window that shows them. They keep running while LeapMux runs on that computer and the computer is awake. By default, closing the window of LeapMux Desktop also quits LeapMux. You can [change that](#keep-agents-running-with-the-tray-icon).

## The window, the app, and the computer

This table is about the agents and terminals on the computer in front of you. In the rows about LeapMux Desktop, the app runs in solo mode, which is **Solo** on its start screen.

| What happens | Agents and terminals | What you can do |
| --- | --- | --- |
| You close a web browser that shows LeapMux | Keep running | |
| You close the window of LeapMux Desktop | Stop | Turn on the [tray icon](#keep-agents-running-with-the-tray-icon) |
| You close the window with the tray icon on | Keep running | |
| You quit LeapMux Desktop, or choose **Switch Mode…** | Stop | Use the [background service](#keep-agents-running-with-leapmux-up) |
| The computer sleeps | Pause until it wakes | [Keep the computer awake](#when-the-computer-sleeps) |
| The computer loses its network | Keep running, but an agent cannot reach its model | Send your message again when the network is back |
| You log out of the computer | Stop | Use the background service with boot startup |
| You restart the computer | Stop | Let the service or the app start by itself |
| You update LeapMux | Stop, because LeapMux restarts | Update when no agent works |

LeapMux Desktop asks before it quits while an agent or a command works, or while a [side chat](/docs/agents/side-chats/) still answers. The dialog lists the tabs with running work and the side chats, and **Quit Anyway** stops them.

Agents on [another machine](#agents-on-another-machine) do not stop when you quit, log out, or restart on this computer.

## Actions in LeapMux

| Action | What stops | How to continue |
| --- | --- | --- |
| **Interrupt** | The current turn. The queue of the agent pauses. | Click **Resume** above the composer |
| **Pause Queue** | Nothing. New messages wait. | Click **Resume Queue** |
| Switch to another tab or workspace | Nothing | |
| Close an agent tab | The agent | Choose **Reopen Closed Tab** in the menu of a tab |
| Close a terminal tab | The shell and its commands | A reopened tab starts a new shell |
| Archive a workspace | Every agent and terminal in it | Unarchive it, and its agents start again |
| Delete a workspace | Every agent and terminal in it, for good. The files stay on the disk. | You cannot undo this |
| **Restart Worker…** | Everything on that machine | The agents start again by themselves |
| **Stop Worker…** | Everything on that machine | [Start the Worker again](/docs/machines/workers/#stop-or-restart-a-machine) |

If the machine is offline when you close a tab, or archive or delete a workspace, the affected agents and terminals stop when it connects again.

Closing a tab can also ask what to do with its worktree. See [Close and Delete Worktrees](/docs/workspace/close-and-delete-worktrees/).

## What comes back after a stop

When LeapMux starts again, it restores your work:

- **Workspaces and layout:** Every workspace, tab, and split returns.
- **Agents:** Each agent starts again and continues the same conversation.
- **A turn that was cut off:** LeapMux does not repeat it, and it pauses the queue of that agent. Click **Resume** above the composer, and send a message such as "Continue where you stopped".
- **Queued messages:** They stay in the queue of the agent. A queue that you paused stays paused.
- **Terminals:** The tab shows its last screen. Press `Enter` to start a new shell. LeapMux does not run the previous command again.
- **Browser tabs:** The tab opens its last address again when you use it. Its other pages and its sign-ins are gone. The same happens when nobody uses a browser tab on that machine for 15 minutes. See [Browser Tabs](/docs/workspace/browser/).
- **Automations:** Schedules and checks resume on the Worker when it starts again. Whether a missed schedule starts a run depends on the Automation's **Missed** setting. See [Automations](/docs/automations/).
- **Files:** A stop changes no file. The work of an agent stays in its folder or worktree.

LeapMux does not start an agent whose last start failed. The tab of the agent shows the error. See [Restart, Resume, and Fork](/docs/agents/restart-and-fork/).

## Keep agents running with the tray icon

{{< tip-of-the-day >}}
Turn on Tray icon (Menu bar icon on macOS) in Preferences → Desktop, so that your agents keep running when you close the window.
{{< /tip-of-the-day >}}

Use this when you work in LeapMux Desktop and want to close its window.

1. Open **Preferences → Desktop**.
2. Turn on **Menu bar icon** on macOS, or **Tray icon** on Windows and Linux.
3. Check that **When you close the window** is set to **Hide to the menu bar** or **Hide to the tray**. This is the default.
4. Close the window. The LeapMux icon stays in the menu bar or the tray, and your agents keep running.

To open the window again, open the menu of the icon, and choose **Show LeapMux**. On Windows, a click on the icon also opens the window. **Quit LeapMux** in the same menu stops your agents.

To start LeapMux when you log in to the computer, also turn on **Start at login**.

On Linux, the tray icon needs the library `libayatana-appindicator3`. Without it, closing the window still quits LeapMux.

## Keep agents running with `leapmux up`

Use this when agents must run without an open app, for example when you work in a web browser, on a phone, or on the command line. `leapmux up` runs LeapMux as a background service of your operating system. It needs the `leapmux` command. See [Installation](/docs/getting-started/installation/).

1. Quit LeapMux Desktop. The app in solo mode and the service use the same data, so only one of them can run at a time. If the app is open, `leapmux up` fails with "the data directory is in use by another instance".
2. Start the service:

   ```bash
   leapmux up
   ```

3. Choose when LeapMux starts:
   - `1` starts LeapMux when you log in. It stops when you log out of the computer.
   - `2` starts LeapMux with the computer. It keeps running while nobody is logged in. On macOS and Linux, LeapMux asks for your `sudo` password. On a Linux machine without a graphical desktop, only this choice works.
4. Type `y` to apply the configuration. On Windows, LeapMux also asks for the password of your Windows account.
5. Open `http://127.0.0.1:4327` in a web browser. On the first visit, set a password for the `solo` account. You see the same workspaces as in the app.

To use LeapMux Desktop with this service, open the app. It can show an error first, because it tries to start LeapMux itself. On the start screen, choose **Distributed**, enter `http://127.0.0.1:4327`, and click **Connect**. Then click **Sign In with Your Browser**, and sign in as `solo`. You can now quit the app at any time, and the agents keep running.

To go back to the app alone, run these commands. Then open the app, and choose **Solo** on the start screen.

```bash
leapmux down
leapmux daemon solo disable
```

The service does not start again by itself after a crash. [Run as a Service](/docs/self-hosting/services/) explains status, logs, and startup in detail.

## When the computer sleeps

A sleeping computer pauses its agents and commands. They continue when the computer wakes. A turn can end with an error, because the connection to the model broke during the sleep. Then send your message again.

LeapMux keeps the computer awake in these cases:

- **An agent works:** during a turn, and while a subagent or a background command of the agent runs. This also holds for a long build that prints nothing.
- **A terminal is active:** while a program in it writes something, or while you type.
- **Somebody uses the desktop of the computer:** while it is on the screen of a viewer in a [Computer tab](/docs/workspace/computer/), while you record it, or while an agent acts on it.

About one minute after the last of this work, the computer can sleep again.

{{< callout type="info" >}}
LeapMux sets no time limit. A background command that never ends, such as a development server, keeps the computer awake until it stops. The same applies to a turn that hangs. Stop them before you leave a laptop on battery.
{{< /callout >}}

The computer can still sleep in these cases:

- You close the lid, or put the computer to sleep yourself.
- An agent waits for your answer. While one subagent waits, the computer can also sleep between the messages of the other subagents.
- A scheduled message or an automatic retry waits for its time.
- Only a [side chat](/docs/agents/side-chats/) answers a question.
- A command in a terminal writes nothing for a minute.
- The computer runs Linux without systemd, or with the GNOME desktop. GNOME decides about sleep by itself.
- A Windows laptop runs on battery. Many laptops then sleep soon after the time in the energy settings, although an agent works.

If the work must continue in such a case, change the energy settings of the computer, or run the agents on a machine that stays awake.

## Agents on another machine

An agent on another machine does not depend on your computer.

| How the machine connects | When your computer sleeps or LeapMux quits |
| --- | --- |
| [Over SSH](/docs/machines/ssh-hosts/) | Its agents keep running. You reach them again when your computer connects again. |
| [With its own connection to a Hub](/docs/machines/outbound-worker/) | Its agents keep running. If the Hub is on a server, you can still reach them from every other device. |

## Related

- [Use a Phone or Another Computer](/docs/machines/phone-and-other-devices/): check on your agents while they run.
- [Queue, Schedule, and Steer Messages](/docs/agents/input-queue/): what happens to a message that waits.
- [Troubleshooting](/docs/troubleshooting/): an agent or a tab did not come back.
