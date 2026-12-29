---
title: "Fix Agent and Terminal Problems"
description: "Fix an agent that is missing, does not start, or does not answer, a terminal that ended, a missing shell, and the \"no Hub selected\" error in a tab."
type: docs
weight: 2
---

This page helps when an agent or a terminal does not start, does not answer, or behaves in another way than in your own shell. Do each check on the machine that runs the agent. The fastest way is a terminal tab of LeapMux on that machine, except where a step asks for your own terminal.

## My agent does not appear in the launcher

{{< tip-of-the-day >}}
When you install a new agent, open the agent menu of the launcher, and click the refresh button beside the search field. LeapMux then looks for the command again.
{{< /tip-of-the-day >}}

The menu for the agent and the model shows **No agents available**, or it does not list an agent that you installed. When it shows **Agents unavailable**, LeapMux could not ask the machine: check that the machine is online.

LeapMux lists an agent only when the login shell of the machine finds the command of that agent. On Windows, this shell is PowerShell by default, so LeapMux does not find an agent that you installed only in WSL. Install such an agent in Windows too. The [agent feature matrix](/docs/reference/agent-feature-matrix/#commands-that-leapmux-looks-for) lists the command of each agent.

1. Open **Preferences → Agents** (or choose **Check Agents…** in the menu of the machine in **Workers**) and expand the machine to see its login shell, `PATH`, found executables, and hint. From the command line, run `leapmux doctor --provider <provider>` (or `leapmux doctor --provider all`).
2. In the launcher, look at the first button above the message box. It must show the machine where you installed the agent.
3. Open a terminal tab on that machine, and run the command of the agent, for example `claude --version`.
4. If the shell does not find the command, install the agent there. If the agent is installed, add its directory to `PATH` in your shell profile, such as `~/.zshrc` or `~/.bashrc`.
5. In the launcher, open the menu for the agent and the model, and click **Refresh Agents and Models**.

The menu now lists the agent. `leapmux agent providers` prints the same list.

If it does not, check these causes:

- **An alias or a wrapper:** An alias, a function, or a script can stand for the command. It must run the agent in the foreground, pass on every argument, leave the standard input and output to the agent, and return its exit status.
- **Command Prompt on Windows:** LeapMux cannot start an agent through Command Prompt. If you set `LEAPMUX_DEFAULT_SHELL` to it, remove the variable, or set it to PowerShell, for the process that runs LeapMux.
- **An uncommon shell:** LeapMux reads the profiles of Bash, Zsh, Fish, POSIX sh, Dash, BusyBox ash, posh, Ksh 93, mksh, Csh, Tcsh, Elvish, Nushell, Xonsh, Yash, Windows PowerShell 5.1, and PowerShell 7. Use a current release of Nushell.
- **No login shell:** The option `use_login_shell` is on by default. When it is off, LeapMux does not read a login profile. [Configuration Reference](/docs/self-hosting/configuration-reference/) describes it.
- **ZCode:** LeapMux also looks for the ZCode desktop app. [ZCode in LeapMux](/agents/zcode/) explains how to set another location.

## The agent fails to start

The tab shows a message such as **Claude Code failed to start**, with an error below it.

1. Open **Preferences → Agents** (or choose **Check Agents…** in the menu of the machine in **Workers**), or run `leapmux doctor --provider <provider>` from the command line, to see the readiness state, sign-in state, error, and hint.
2. Read the error. In most cases, it comes from the agent itself.
3. Open a terminal tab on the same machine and in the same folder, and start the agent there, for example with `claude`.
4. Correct what the agent reports. The usual causes are an expired sign-in and a folder that no longer exists.
5. Go back to the tab of the agent, and choose **Restart Agent…** below the error.

The tab keeps its chat and its settings. [Restart, Resume, and Fork](/docs/agents/restart-and-fork/) describes what to do when the agent cannot continue the conversation.

If the Worker reports that the selected Git worktree changed, preserve your files. Check the checkout path and the branch you selected. The Worker checks `leapmux/worktree-id` in the worktree's Git administrative directory. If the file is missing or its contents changed, the Worker refuses to restart the tab. After you verify the checkout, open it in a new tab.

If a scratch folder disappears from the list, keep the old folder. A missing or changed marker prevents the Worker from verifying it. Create a [new scratch folder](/docs/agents/start-an-agent/#work-without-a-project). Copy your files, including any plans and uploads you need, without replacing the new folder's `.leapmux/scratch-token`. Clearing only `.leapmux/tmp` leaves the token intact.

A missing [`scratch-base-id`](/docs/self-hosting/managing-workers/#files-of-a-worker) can hide registered scratch folders from the list. An empty list alone cannot tell you whether folders were registered.

Only move the base aside if you know the Worker stopped before writing the marker on its first scratch allocation and no later allocation succeeded. Stop the Worker. Move the entire `scratch` directory aside and preserve its contents. Start the Worker and create a scratch folder again.

### The start takes longer than five minutes

LeapMux stops an agent that is not ready after five minutes. Give a slow machine more time. The new limit applies after a restart, and **a restart ends every shell and every agent turn on that machine**.

For LeapMux Desktop and `leapmux up`, open **Preferences → Administration → Limits & Timeouts**, and set **Agent startup timeout** to `600` seconds. Then restart LeapMux.

For a Worker that runs as its own service, run this command on its machine, in your own terminal:

```sh
leapmux daemon worker restart --agent-startup-timeout 10m
```

## The first message to ZCode fails

ZCode reports that no model provider is configured, or that LeapMux holds no credential. ZCode then has no sign-in that LeapMux can use on this machine.

1. Open the ZCode desktop app on the machine that runs the agent.
2. Sign in, and send one message there.
3. In LeapMux, choose **Restart Agent…** in the menu of the tab.

## A command or an API key works in my terminal, but not in an agent

LeapMux starts each agent through your login shell. The agent therefore gets the variables of your shell profile. It does not get a variable that you set in one terminal window only.

1. Put the variable into your shell profile, for example `export MY_API_KEY=...` in `~/.zshrc`.
2. Open a new terminal tab in LeapMux, and run `printenv MY_API_KEY`. The shell prints the value.
3. Choose **Restart Agent…** in the menu of the agent's tab. The new process reads the profile again.

## My message waits, and the agent does nothing

Look above the composer. It shows one of these reasons:

- **An approval prompt or a question is open.** The agent waits for your answer. The next message goes out after the turn ends.
- **Queue paused because the agent was interrupted.** You or another agent interrupted it, and LeapMux pauses the queue after each interrupt. Click **Resume** to send the messages that wait.
- **Queue paused because LeapMux restarted while the agent worked.** The agent does not repeat the turn that the restart ended. Click **Resume**, and send a message such as "Continue where you stopped".
- **Queue paused because the agent stopped.** Read the error in the chat, restart the agent, and click **Resume**.
- **Queue paused because an input may not have reached the agent.** Read the last messages of the chat before you click **Retry**, because a retry can send the message twice.

[Queue, Schedule, and Steer Messages](/docs/agents/input-queue/) explains each state of the queue.

## The agent restarts after I change a setting

This is normal. Most settings apply to the running agent, but each agent has a few that need a new process. LeapMux then restarts the agent in the same tab, and the conversation continues. If the new process does not start, see [The agent fails to start](#the-agent-fails-to-start).

## I cannot copy an image from the chat

Open LeapMux over HTTPS or on localhost. Allow the browser to write to the clipboard. If the browser cannot copy the image, click **Download Image**. If the download fails, check that the browser allows downloads and that the destination has enough free space.

## A terminal takes no input and shows "Press Enter to restart"

The last line of the terminal is one of these:

```text
[Terminal process exited (0) - Press Enter to restart or Ctrl+D to close]
[Worker disconnected - Press Enter to restart or Ctrl+D to close]
```

The first line means that the shell ended, for example after `exit`. The second line means that LeapMux stopped or restarted on that machine. The old output stays on the screen.

Press **Enter** to start a new shell in the same directory. Press `Ctrl+D` to close the tab.

## My shell does not appear in the launcher

The launcher does not list a shell that you installed, or it shows **No shells available**.

LeapMux looks for `sh`, `bash`, `zsh`, `fish`, `nu`, `elvish`, `pwsh`, and `powershell` on the `PATH`, and it adds your default shell. It does this once and keeps the result until it restarts.

- **A shell that you installed now:** Restart LeapMux on that machine. This ends its running shells and agent turns.
- **Another shell:** Set `LEAPMUX_DEFAULT_SHELL` to the name or the path of the shell in the environment of the process that runs LeapMux.
- **Your own list:** Set `LEAPMUX_SHELLS` in the same environment. LeapMux then offers the shells of this list and your default shell. Separate the entries as in `PATH`.

## `leapmux` says "no Hub selected"

The command prints this error:

```text
error: not_logged_in: no Hub selected
```

**In a tab of LeapMux**, the command gets its connection from two variables, `LEAPMUX_CONTROL_SOCK` and `LEAPMUX_CONTROL_TOKEN`. The error means that they are missing.

1. Run `env | grep LEAPMUX_CONTROL`. The command prints several lines when the variables are there.
2. If it prints nothing, a script or a nested shell removed them. Open a new terminal tab, and run the command there.
3. If the new tab has no variables either, LeapMux could not create the connection for its tabs. [Troubleshooting](/docs/troubleshooting/) shows where the log of that machine is, and the log states the reason. On macOS and Linux, the usual reasons are the permissions of the data directory and a path that is too long.

**In your own terminal**, sign in once:

```sh
leapmux auth login --hub https://hub.example.com
```

Replace the address with the one that you open in your browser. Add `--device-code` on a machine without a browser. [Use the Command Line](/docs/cli/cli-guide/) has the details.

## Related

- [Supported Agents](/agents/) — the setup steps and the limits of each agent.
- [Permissions and Approvals](/docs/agents/permissions/) — why an agent asks, or why it does not.
- [What Stops and What Keeps Running](/docs/machines/keep-agents-running/) — what ends when the computer restarts or sleeps, or when you log out of it.
- [Troubleshooting](/docs/troubleshooting/) — the other symptoms, and what to attach to a report.
