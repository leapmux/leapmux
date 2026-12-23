---
title: "Fix LeapMux Desktop Problems"
description: "Fix LeapMux Desktop when Connect stays disabled, the start screen shows an error, agents stop with the window, or the leapmux command is missing."
type: docs
weight: 1
---

This page helps when LeapMux Desktop does not start, does not connect, or stops your agents. You do every check on the computer that shows the problem.

The **start screen** is the first screen of LeapMux Desktop, with the cards **Solo** and **Distributed**.

## The start screen asks for Full Disk Access (macOS)

The start screen shows the card **Full Disk Access required**, and you cannot click **Connect**.

In solo mode, LeapMux Desktop runs your agents on this Mac and shows the folders of your home directory. macOS blocks some of these folders until you give LeapMux Desktop access.

1. On the card, click **Open System Settings**. The page for Full Disk Access opens.
2. Turn on **LeapMux Desktop** in the list.
3. Go back to LeapMux Desktop. It restarts by itself a moment later, and **Connect** works.

You do not need this access for **Distributed**, because your agents then run on other machines. The exception is the setting **Run local Worker on this device**, which also runs agents on this Mac. When the access is missing, **Preferences → Desktop** shows a warning with the button **Open Settings**. After you grant the access, quit LeapMux Desktop and open it again.

## The start screen says "the data directory is in use by another instance"

LeapMux already runs on this computer, usually because you started it with `leapmux up`. LeapMux Desktop in solo mode uses the same data as `leapmux up`, so only one of them can run at a time.

To see the running instance, enter this command in a terminal:

```sh
leapmux daemon solo status
```

Then choose one:

- **Keep the running instance.** Select **Distributed** on the start screen, enter `http://127.0.0.1:4327`, click **Connect**, and sign in. You can also open this address in a web browser. You see the same workspaces.
- **Use LeapMux Desktop.** This stops the agents and terminals of the running instance. Run these two commands, and then click **Connect** again:

  ```sh
  leapmux down
  leapmux daemon solo disable
  ```

  The second command removes the background service. Without it, the service starts again when you log in or when the computer starts, and you see this error again.

When `leapmux daemon solo status` shows no running instance, or you never installed the `leapmux` command, a part of an earlier LeapMux Desktop still runs. Restart the computer.

## The start screen says "cannot reach Hub"

LeapMux Desktop found no Hub at the address that you entered for **Distributed**.

1. Open the same address in a web browser on this computer.
2. If the browser shows no LeapMux page, the Hub does not run, or your network does not reach it. Check your VPN, and ask the person who runs the Hub.
3. If the browser shows the page, compare the two addresses. LeapMux Desktop uses `https://` when you leave out the first part. For a Hub without HTTPS, enter the complete address, such as `http://192.168.1.20:4327`.

## The app opens in the wrong mode, or with the wrong Hub

LeapMux Desktop connects to your last choice when it starts. To choose again, open the **Menu** button (☰) and click **Switch Mode…**. If you see the sign-in page of a Hub, click **Switch Mode…** at its end. The start screen then appears.

Switching the mode stops the agents and terminals that LeapMux Desktop runs on this computer. LeapMux asks first when one of them still works.

## My agents stopped when I closed the window

Closing the window quits LeapMux Desktop, and the agents that it runs stop with it. To prevent this:

1. Open **Preferences → Desktop**.
2. Turn on **Menu bar icon** on macOS, or **Tray icon** on Windows and Linux.

From now on, closing the window only hides it. To see it again, choose **Show LeapMux** in the menu of the icon.

Your conversations are not lost. Open LeapMux Desktop, and select the tab of the agent. LeapMux does not repeat a turn that was cut off. If you see **Resume** above the composer, which is the message box of the chat, click it. Then send a message such as "Continue where you stopped". [What Stops and What Keeps Running](/docs/machines/keep-agents-running/) lists every other case, such as sleep and logout.

## The tray icon does not appear on Linux

**Preferences → Desktop** shows "LeapMux could not create a tray icon on this desktop" below **Tray icon**. Your system has no library for such icons.

1. Install the library. On Debian and Ubuntu, run `sudo apt install libayatana-appindicator3-1`.
2. In **Preferences → Desktop**, turn **Tray icon** off and on again.

Until the icon appears, closing the window quits LeapMux Desktop.

## The launcher shows "No agents available"

The launcher is the form that opens a tab. LeapMux Desktop does not install agents. It finds the agents that work in your own shell on this computer. On Windows, this shell is PowerShell, so LeapMux does not find an agent that you installed only in WSL.

Open a terminal tab in LeapMux, and start your agent there, for example with `claude`. If this works, click **Refresh Agents and Models** in the agent menu of the launcher. If the shell does not find the command, see [Fix Agent and Terminal Problems](/docs/troubleshooting/agents-and-terminals/).

## A terminal says that `leapmux` is not found

This section is about your own terminal, outside LeapMux. What you do depends on how you installed LeapMux Desktop:

- **macOS:** open **Preferences → Developer Tools**. In the row of this computer, turn on the switch in the column **Terminal**. Then open a new terminal window.
- **Windows, and the `.deb` package on Linux:** the installer adds the command. Open a new terminal window.
- **The `.AppImage` file on Linux:** it does not contain the command, so a terminal tab in LeapMux does not have it either. [Install the `leapmux` command](/docs/getting-started/installation/#install-the-leapmux-command) as well.

## LeapMux Desktop does not open

Start the app from a terminal. On macOS and Linux, it then prints its errors there.

{{< tabs >}}
{{< tab name="macOS" >}}
```sh
"/Applications/LeapMux Desktop.app/Contents/MacOS/LeapMux Desktop"
```
{{< /tab >}}
{{< tab name="Linux" >}}
```sh
leapmux-desktop
```

For the `.AppImage` file, run the file itself. If it prints that it finds no `fusermount`, add the option `--appimage-extract-and-run`.

If the output contains ``version `GLIBC_2.39' not found``, your system is too old for LeapMux Desktop. [Install LeapMux](/docs/getting-started/installation/#install-leapmux-desktop) shows which systems LeapMux Desktop supports, and what to use on an older one.
{{< /tab >}}
{{< tab name="Windows" >}}
On Windows, the app prints nothing in a terminal. Read its [log file](#where-the-log-of-leapmux-desktop-is) instead. Then run the [installer](/download/#windows) again. The app needs Microsoft Edge WebView2, and the installer adds it when it is missing.
{{< /tab >}}
{{< /tabs >}}

Add the output and the [log file](#where-the-log-of-leapmux-desktop-is) to your [report](/docs/troubleshooting/#report-a-problem).

## Where the log of LeapMux Desktop is

LeapMux Desktop writes one log file for each start. In solo mode, the file also holds the messages of the Hub and the Worker that run inside the app.

To open the folder, open the **Menu** button (☰), choose **About LeapMux Desktop…**, and click **Open Log Folder**. The dialog also shows the path of the current file. The start screen shows the same path and button below an error.

When the app does not open, open the folder yourself:

| System | Folder |
| --- | --- |
| macOS and Linux | `~/.local/state/leapmux/desktop/logs` |
| Windows | `%LOCALAPPDATA%\leapmux\state\desktop\logs` |

When you sort the files by name, the newest file is the last one. LeapMux Desktop keeps the files of the current start and of the ten starts before it. For each start, it keeps about 12 MiB, in files that end with `.log`, `.log.1`, and `.log.2`. The file `.log` is the newest of the three.

LeapMux writes no password, no token, and no text of your chats to this file. The file does hold the names of folders and branches, and the addresses of your Hub and your tunnels. It also holds error messages from agents and from Git, and LeapMux cannot check what another program writes. Read the file before you send it to somebody.

### Messages of the window

The log file does not hold the messages of the window itself, such as an error while it draws a chat. The Web Inspector shows them, and only while the app runs.

1. Open the **Menu** button (☰) and choose **Open Web Inspector**. You can also press `⌥⌘I` / `Ctrl+Alt+I`.
2. Select the tab **Console** of the inspector.
3. For more details, turn on **Debug logging** in **Preferences → Advanced**.
4. Repeat the steps that cause the problem, and copy the messages.

If you run LeapMux with `leapmux up` instead, `leapmux daemon solo logs` prints the log.
