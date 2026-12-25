---
title: "Quick Start"
description: "Install LeapMux, and run two coding agents side by side in their own git worktrees in about five minutes. Then review a change and finish the work."
type: docs
weight: 2
---

In about five minutes, you install LeapMux and run two coding agents side by side on one repository. Then you review a change and finish the work. Each agent works in its own folder and on its own branch, so the two agents do not overwrite each other's files.

## Before you begin

You need:

- **A supported computer:** a Mac with Apple silicon, a Windows PC (x64), or a Linux computer (x64 or ARM64).
- **A coding agent that works in your terminal:** Open a new terminal window, and run the command of your agent, such as `claude --version` or `codex --version`. Sign in to the agent there, because LeapMux uses that sign-in and your subscription. On Windows, use PowerShell for this check. LeapMux does not find an agent that you installed only in WSL. See the [supported agents](/agents/).
- **A Git repository:** It is on this computer, and it has at least one commit.

## Run two agents

{{% steps %}}

### Install and open LeapMux

Follow the tab of your operating system. To use a web browser in place of the desktop app, follow the last tab.

LeapMux Desktop opens with a start screen. Keep **Solo** selected there. Solo runs everything on this computer, and it needs no account.

{{< screenshot src="launcher-view" alt="The first screen of LeapMux with the cards Solo and Distributed and the button Connect. Solo is selected." caption="The start screen of LeapMux Desktop." >}}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [Download LeapMux for macOS](/download/#macos), open the `.dmg` file, and drag **LeapMux Desktop** into the Applications folder. If you use Homebrew, run this command instead:

   {{< install-command kind="homebrew-desktop" >}}

2. Open **LeapMux Desktop**. The first time, the start screen also shows the card **Full Disk Access required**. LeapMux needs this permission to read the folders in your home folder.
3. Click **Open System Settings**, and turn on **LeapMux Desktop** in the list. LeapMux then restarts by itself.
4. Click **Connect**.
{{< /tab >}}

{{< tab name="Windows" >}}
1. [Download LeapMux for Windows](/download/#windows), and run the `.msi` file. It needs no administrator rights.
2. The installer has no code signature. If Windows warns about an unknown publisher, you can [check the file](/docs/getting-started/installation/#install-leapmux-desktop). Then click "More info" and "Run anyway".
3. Open **LeapMux Desktop** from the Start menu, and click **Connect**.
{{< /tab >}}

{{< tab name="Linux" >}}
1. On Debian or Ubuntu, [download the `.deb` package](/download/#linux). For another distribution, use the [AppImage](/docs/getting-started/installation/#install-leapmux-desktop).
2. In the folder of the download, install the package:

   ```sh
   sudo apt install ./leapmux-desktop_*.deb
   ```

3. Open **LeapMux Desktop** from the menu of your desktop, and click **Connect**.
{{< /tab >}}

{{< tab name="Web browser" >}}
1. On macOS or Linux, install the `leapmux` command. For Windows, use the [archive](/download/#install-from-an-archive).

   {{< install-command kind="install-script" >}}

2. Start LeapMux:

   ```sh
   leapmux up
   ```

   If your terminal does not find `leapmux`, run `~/.local/bin/leapmux up`.

3. The command asks when LeapMux starts automatically. Press Enter to accept the suggested answer: when you log in, or, on a Linux server without a desktop, when the computer starts.
4. At `Apply this configuration? [y/N]`, type `y`. If you only press Enter, LeapMux does not start. On Windows, LeapMux also asks for the password of your Windows account.
5. When the command prints `Solo started.`, open `http://127.0.0.1:4327` in your browser.
6. Enter a new password twice for the account `solo`, and click **Set Password**.

On a server, `sudo` can ask for your password in step 4. Before step 5, run `ssh -L 4327:127.0.0.1:4327 <user>@<server>` on your own computer, and keep that terminal open. Then open the address in your own browser.
{{< /tab >}}
{{< /tabs >}}

You now see the heading **Start Working** with a form below it. The docs call this form the launcher.

### Start the first agent

In the form, keep **Agent** selected. The row above the message box says where the agent works. The row below it says which agent you use.

{{< screenshot src="quick-start-launcher" alt="The form with the heading Start Working: the repository payments-api is selected, the branch button shows Create New Worktree, the branch name is explore, and the message box holds the message for the agent" caption="The form before you click **Send**." >}}

1. Click the folder button above the message box. It shows the name of your home folder.
2. Click your home folder to open it, and go on to your repository. You can also type the path into the box above the list. Then click **Use Folder**. A branch button appears, such as `main · Use Current State`.
3. Click the branch button, and select **Create New Worktree**.
4. In **Branch name**, replace the suggested name with `explore`.
5. Check the agent below the message box. To use another agent or model, click its name.
6. Type this message, and click **Send**:

   ```text
   Read this repository, and tell me in five sentences what it does. Do not change any file.
   ```

A chat opens, and the agent starts to read files. The left sidebar shows a new workspace, which holds your tabs. Its title is the start of your message. LeapMux chooses the name of the agent, such as `Agent Gabe`.

A worktree is a second folder of the same repository, on its own branch. LeapMux creates it beside your repository, in `<repository>-worktrees/explore`.

Two things can ask for your answer:

- **An approval prompt above the message box:** An agent can ask before it runs a command or changes a file. Click **Allow** or **Deny**. See [Permissions and Approvals](/docs/agents/permissions/).
- **A bar at the top of LeapMux Desktop:** It offers tools for use outside LeapMux. Click **Not Now**. You can [set them up later](/docs/cli/developer-tools/).

### Start the second agent

1. On the tab bar above the chat, click **New Agent** (the icon with the stars). The form opens again with the same repository.
2. Click the branch button, and select **Create New Worktree**.
3. In **Branch name**, replace the suggested name with `readme-fix`.
4. Type this message, and click **Send**:

   ```text
   Improve one unclear sentence in the README file. Do not change any other file, and do not commit.
   ```

The tab bar now holds two tabs. Both agents work at the same time.

### Show both agents side by side

1. At the right end of the tab bar, click **Split Vertically** (the icon with two columns). A new, empty tile opens on the right. A tile is an area of the window with its own tab bar.
2. Drag the tab of the second agent onto the tab bar of the new tile.

{{< screenshot src="quick-start-split" alt="The LeapMux window with two tiles: the first agent describes the repository on the left, and the second agent shows its change of the README file on the right" caption="Two agents on one repository, each with its own tile, folder, and branch." >}}

The message box at the bottom of the window belongs to the chat that you clicked last. The docs call this message box the composer.

### Review the change

1. Wait until the line "Turn ended" shows below the answer of the second agent, and click its chat.
2. In the right sidebar, under **Files**, select **Changed**. The list shows the files that differ from the last commit of this worktree.
3. Click the README file. It opens in a new tab that covers the chat, and the tab shows the old and the new text.

If you want a correction, click the tab of the agent to see the chat again, and send a message. You can also [send lines of the diff with a note](/docs/guides/review-a-change/).

### Finish the work

1. Go back to the tab of the second agent, and send this message:

   ```text
   Commit your change with a clear message.
   ```

2. When "Turn ended" shows again, close the tab of the README file, and then close the tab of the agent. The dialog **Close Last Tab** opens, because no other tab uses this worktree.
3. If the dialog shows **Push**, click it to send the branch to `origin`. The dialog stays open.
4. Click one of these buttons, and click it again to confirm:
   - **Close Anyway** keeps the folder and the branch on your disk.
   - **Delete Worktree** deletes the folder and the branch. If you did not push or merge the branch, you lose its commits.
5. Close the tab of the first agent. That agent changed nothing, so click **Delete Worktree** and confirm.

LeapMux has no button for a pull request. Ask the agent to open one before you close its tab.

### Keep the agents running

{{< tip-of-the-day >}}
Turn on Tray icon (Menu bar icon on macOS) in Preferences → Desktop, and your agents keep running when you close the LeapMux Desktop window.
{{< /tip-of-the-day >}}

Agents work only while LeapMux runs and the computer is awake.

- **In LeapMux Desktop:** LeapMux quits when you close its window, and your agents stop. To keep them running, click the **Menu** button at the top left, and open **Preferences → Desktop**. Turn on **Menu bar icon** on macOS, or **Tray icon** on Windows and Linux.
- **In a web browser:** You can close the browser, and your agents continue. If you chose to start LeapMux when you log in, it stops when you log out of the computer.

When you start LeapMux again, your tabs and conversations come back. [What Stops and What Keeps Running](/docs/machines/keep-agents-running/) lists every case.

{{% /steps %}}

## If something goes wrong

- **Your agent is missing, or you see "No agents available":** Check that the command of the agent works in a new terminal window. Then open the agent menu below the message box, and click the refresh button at the top of the list. [Fix Agent and Terminal Problems](/docs/troubleshooting/agents-and-terminals/) has more checks.
- **No branch button appears:** The folder that you selected is not the top folder of a Git repository. Select the folder that holds `.git`.
- **On a Mac, you cannot click Connect:** LeapMux does not have Full Disk Access yet. Do step 3 of the macOS tab again.
- **An agent cannot build or test your project:** A new worktree holds only the files of your last commit, so it has no `node_modules` folder and no `.env` file. [Prepare a new worktree](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree) shows a message that asks the agent to add them.

## Next steps

- [Run Agents in Parallel](/docs/guides/parallel-agents/): give one larger task to several agents.
- [Review a Change and Send Comments](/docs/guides/review-a-change/): quote lines of a diff to the agent, and push the result.
- [How LeapMux Works](/docs/getting-started/how-it-works/): learn the few terms that the rest of the docs use.
- [Choose a Setup](/docs/getting-started/choose-a-setup/): add another machine, a phone, or a team.
