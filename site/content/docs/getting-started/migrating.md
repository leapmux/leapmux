---
title: "Move from tmux or Another Tool"
description: "Move your agents, shells, and scripts from tmux to LeapMux in six steps, look up your daily tmux tasks, and take worktrees from Orca, Herdr, or Paseo with you."
type: docs
weight: 6
---

This page moves the work that you do in `tmux` to LeapMux, one session at a time. You can keep `tmux` open while you do it. If you use Orca, Herdr, cmux, T3 Code, or Paseo, go to [Move from another tool](#move-from-another-tool).

## Before you start

- Install and open LeapMux. The [Quick Start](/docs/getting-started/quick-start/) shows how, and it explains the parts of the window.
- Know which `tmux` sessions you have. `tmux ls` prints them.

These are the words that change:

| tmux | LeapMux |
| --- | --- |
| Session | Workspace |
| Window | Tab |
| Pane | Tile, which holds one or more tabs |
| Server | The LeapMux app or service, which keeps your agents and shells running |

The biggest change is how you see an agent. In `tmux` you see the terminal of the agent. In LeapMux you see a chat with the diff of each edit. LeapMux has this chat for {{< agent-provider-count >}} [supported agents](/agents/), and any other agent runs in a terminal tab as before.

## Move your work

{{< tip-of-the-day >}}
Did you start a Claude Code or Codex session in another terminal? End it there, open the agent launcher, click Options, and pick the session under Resume an existing session.
{{< /tip-of-the-day >}}

{{% steps %}}

### Open the launcher

Press `⌥⌘N` / `Ctrl+Alt+N`, or click **New Workspace** (**+**) beside **Workspaces** in the left sidebar. The launcher opens, which is the form that opens a tab. LeapMux creates a workspace for the first tab that you open there.

### End the agent in tmux

Let the agent finish its turn, and then quit it in `tmux`. The agent keeps the conversation on disk. Do not run one conversation in two programs at the same time, because this can damage it.

### Continue the conversation in LeapMux

1. In the launcher, keep **Agent** selected. Below the message box, select the agent that you used in `tmux`.
2. Click the folder button above the message box, select the folder in which you ran the agent, and click **Use Folder**.
3. Click **Options**.
4. Select your conversation under **Resume an existing session**.
5. Type a message such as `What did we do last?`, and click **Send**.

The agent answers from the earlier conversation. The chat can start without the old messages, but the agent still remembers them.

The left sidebar shows the new workspace. Double-click its title, and type the name of your `tmux` session.

### Open your shells

On the tab bar, click **New Terminal**, select a folder, and click **Open Terminal**. A shell opens in a new tab. Start your server or your log viewer there.

### Arrange the tiles

Click **Split Vertically** at the right of the tab bar for two tiles side by side, or **Split Horizontally** for one above the other. The new tile is empty. Right-click a tab, choose **Move to Tile**, and select the empty tile. You can also click the tile and open a new tab in it.

### Close the old session

When everything runs in LeapMux, close the `tmux` session. This command stops every program that still runs in it:

```bash
tmux kill-session -t <session>
```

{{% /steps %}}

A `tmux` server keeps your programs running after you detach. To get the same with LeapMux, read [What Stops and What Keeps Running](/docs/machines/keep-agents-running/) before you close the window for the first time.

## Your daily tmux tasks

`prefix` is the prefix key of `tmux`, which is `Ctrl+B` by default. Each shortcut shows macOS first and then Windows and Linux. The commands run in a terminal tab of LeapMux, and `leapmux tree` prints the ID of each workspace, tile, and tab. One command is for your own terminal program, outside LeapMux: `leapmux terminal attach` shows a terminal of LeapMux there.

| Task | tmux | LeapMux app | Command |
| --- | --- | --- | --- |
| Start a session | `tmux new -s api` | `⌥⌘N` / `Ctrl+Alt+N` | `leapmux workspace create api` |
| List what runs | `tmux ls` | The left sidebar | `leapmux tree` |
| Leave, and let it run | `prefix d` | Close the window, after you read [what keeps running](/docs/machines/keep-agents-running/) | `Ctrl+]` leaves `leapmux terminal attach` |
| Come back | `tmux attach -t api` | Open LeapMux, and click the workspace | `leapmux terminal attach <terminal>` |
| Open a window with a shell | `prefix c` | `⌘T` / `Ctrl+T` | `leapmux terminal open` |
| Go to the next window | `prefix n` | `⌘]` / `Ctrl+]` | `leapmux tab reveal <tab>` |
| Split side by side | `prefix %` | `⇧⌘\` / `Ctrl+Shift+\` | `leapmux tile split <tile>` |
| Split one above the other | `prefix "` | `⌘\` / `Ctrl+\` | `leapmux tile split <tile> --direction horizontal` |
| Rename a window | `prefix ,` | Double-click the tab | `leapmux tab rename <tab> <title>` |
| Scroll back | `prefix [` | Scroll, or `⌥PageUp` / `Alt+PageUp` | `leapmux terminal read <terminal> --scrollback` |
| Close a pane | `prefix x` | `⌘W` / `Ctrl+W` | `leapmux tab close <tab>` |
| Open a shell for one moment | `tmux display-popup` | ``⌃` `` / ``Ctrl+` `` | `leapmux terminal quake open` |
| Find the pane that needs you | A bell mark on the window | `⇧⌘A` / `Ctrl+Shift+A` | `leapmux tree --attention` |

A web browser keeps some of these shortcuts for itself, such as the one for a new tab. [Keyboard Shortcuts](/docs/preferences/keyboard-shortcuts/) lists them all and shows how to change one.

In a terminal tab on Windows and Linux, `Ctrl+]` goes to the next tab, so it does not leave `leapmux terminal attach`. If you run that command in a terminal tab, add `--detach ctrl-b`. Then `Ctrl+B` leaves it.

Some parts of `tmux` have no counterpart in LeapMux:

- LeapMux has no prefix key, and it does not read `.tmux.conf`.
- A tile has no zoom. Press `⇧⌘O` / `Ctrl+Shift+O` to show a tab in a floating window over the tiles.
- You cannot type into several terminals at once.

## Replace your scripts

A script for `tmux` types into a pane, waits for some time, and reads the screen. A `leapmux` command waits for the result itself. Run these examples in a terminal tab of LeapMux, where the command is ready to use. [Use the Command Line](/docs/cli/cli-guide/) explains how to get it in other terminals. The `.AppImage` package for Linux has no `leapmux` command, so also [install the command](/docs/getting-started/installation/#install-the-leapmux-command).

This `tmux` script runs the tests in a pane and always waits 60 seconds:

```bash
tmux send-keys -t api 'make test; echo DONE' Enter
sleep 60
tmux capture-pane -p -t api
```

This is the same work in LeapMux. The second command returns when the terminal shows `DONE`, and it fails after 10 minutes:

```bash
T=$(leapmux terminal open -q)
leapmux terminal run "$T" 'make test; echo DONE' --wait --regex '^DONE$' --timeout 10m
leapmux terminal read "$T" --scrollback
```

An agent needs no terminal. Replace `<agent>` with the title or the ID of its tab. The command prints the reply when the agent finishes:

```bash
leapmux agent send <agent> 'Run the tests and fix the first failure' --wait
```

## Move from another tool

The worktrees of Orca, Herdr, cmux, T3 Code, and Paseo are ordinary Git worktrees. LeapMux can open them where they are.

{{< callout type="warning" >}}
Do not delete or archive the task in the old tool before you finish. Orca and Paseo then delete its worktree, and Orca also deletes the branch.
{{< /callout >}}

1. Run `git worktree list` in your repository. It prints the folder of each worktree.
2. End the agent in the old tool.
3. In LeapMux, click **New Agent** in the tab bar, and select the folder of the worktree.
4. Click **Options**, and look for the conversation under **Resume an existing session**. It is there when the agent saved the conversation in its usual place. Otherwise, start a new conversation.

These points differ for each tool:

- **Orca:** A workspace in Orca is one worktree. A workspace in LeapMux can hold tabs from several worktrees and repositories. LeapMux runs no setup script from `orca.yaml`, so ask the agent to install the dependencies.
- **Herdr:** A space or a workspace becomes a workspace, and a pane becomes a tile. An agent becomes a chat. To keep its terminal interface, start it in a terminal tab.
- **cmux:** Turn off "Clean Up Agent Worktrees" in the settings of cmux first. It removes the worktrees of finished agents, and it is on by default. In scripts, `leapmux agent send --wait` replaces `cmux chat send`.
- **T3 Code:** A thread becomes an agent tab. LeapMux runs no setup script from `t3.json`.
- **Paseo:** A session becomes an agent tab. LeapMux runs no setup hook from `paseo.json` and copies none of the files that `.worktreeinclude` lists.

The [Compare](/compare/) pages describe each tool in detail, and state when it is the better choice.

## Let your agent do it

Paste this prompt into the coding agent that you use now:

{{< copy-prompt label="Ask your coding agent to plan the move" >}}
Read https://leapmux.dev/agent-guide.md. Then look at my Git repositories, my installed coding-agent CLIs, and my tmux or worktree scripts. Recommend a LeapMux setup, help me install it, and tell me how each of my scripts looks with the leapmux command. Change nothing before I agree.
{{< /copy-prompt >}}

## Next steps

- [Run agents in parallel](/docs/guides/parallel-agents/) — split one task over several agents and worktrees.
- [Add a machine over SSH](/docs/machines/ssh-hosts/) — replace `ssh` and a remote `tmux` session.
- [Keyboard Shortcuts](/docs/preferences/keyboard-shortcuts/) — learn the first shortcuts, and change the rest.
