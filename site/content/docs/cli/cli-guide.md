---
title: "Use the Command Line"
description: "Get the leapmux command, sign in, and control agents, terminals, and files from a shell. Choose a target, read the output, and know what a command refuses."
type: docs
weight: 1
---

The `leapmux` command does in a shell what you do in the app: it starts agents, sends messages, opens terminals, and shows what each of them does. `lmx` is a short name for it.

## Get the command

| Where you want to use it | What you do |
| --- | --- |
| In a tab in LeapMux | Nothing. The command is there, and it is signed in. |
| In your own terminal, with LeapMux Desktop on macOS | Open **Preferences → Developer Tools**, and turn on **Terminal**. See [Set Up Developer Tools](/docs/cli/developer-tools/). |
| In your own terminal, with LeapMux Desktop on Windows or from the `.deb` package | Nothing. The installer added the command. |
| On any other computer | [Install the `leapmux` command](/docs/getting-started/installation/). |

To check that your shell finds the command, run `leapmux --version`.

The `.AppImage` of LeapMux Desktop does not contain the command, so its tabs do not have it either. [Install LeapMux](/docs/getting-started/installation/) shows what to do.

## Sign in

You do not sign in when you use a tab in LeapMux, or when LeapMux runs on the same computer: in LeapMux Desktop in solo mode, or with `leapmux up`.

For a Hub on another machine, sign in once. Replace the address with the address of your Hub:

```sh
leapmux auth login --hub https://hub.example.com
```

Your browser opens and asks you to approve the command. On a machine without a browser, add `--device-code`. The command then prints an address and a code that you can open on another device.

- **How long it lasts:** The sign-in renews itself when you use it. It ends after {{< duration refresh-token >}} without use, and after {{< duration absolute-cap >}} at the latest.
- **What it allows:** Everything that you can do, except the administration of the Hub and the setup of developer tools. To allow less, list the permissions, for example `--scope "file:read git:read"`. [App Authorization](/docs/self-hosting/app-authorization/) explains all of them.
- **One sign-in for each Hub:** A new sign-in to the same Hub ends the old one. To keep both, set the variable `LEAPMUX_CONTROL_CONFIG_DIR` to a new folder in each command that uses the second one.
- **Several Hubs:** `leapmux auth list` shows your sign-ins, `leapmux auth use <url>` selects the default Hub, and `leapmux auth logout` ends a sign-in.

For a job that runs without you, use a token. [Run Agents from CI](/docs/guides/run-in-ci/) shows how.

## Run your first commands

These commands start an agent, give it a task, and close it again. Run them in a tab in LeapMux, or in your own terminal on the computer that runs LeapMux. Start in the folder of a project:

1. Show your workspaces with their tabs:

   ```sh
   leapmux tree
   ```

   ```text
   Workspaces
   └─ workspace 9f3kQ2aB  "Shop"
      └─ tile 5c2e0b91
         ├─ 87a19d5f  agent  claude-code  idle  [main]  "Fix the login"
         └─ 4cbb3f34  terminal  ready  [main]  "Dev server"
   ```

   The eight characters in front of a tab are the start of its ID.

2. Start an agent with a title:

   ```sh
   leapmux agent open --provider claude --title tests
   ```

   The agent opens as a tab in the app. In your own terminal, add `--workspace <title>` if you have [more than one workspace](#where-a-new-tab-opens).

3. Send it a message, and wait for the reply:

   ```sh
   leapmux agent send tests "Which test command does this project use?" --wait
   ```

   The command prints the last reply of the agent. If the agent needs your approval first, the command stops with exit code 6. Answer the agent in the app, or with [`leapmux agent approve`](/docs/reference/commands/agents/#leapmux-agent-approve).

4. Close the agent. `--worktree keep` leaves your files and your branch as they are:

   ```sh
   leapmux agent close tests --worktree keep
   ```

`leapmux <command> --help` explains each command with examples, and the [Command Reference](/docs/reference/commands/) holds the same text.

## Choose a target

{{< tip-of-the-day >}}
Select a tab in a `leapmux` command with the first 4 characters of its ID or with its title. In a tab, `self` is the tab itself.
{{< /tip-of-the-day >}}

An argument such as `<agent>`, `<terminal>`, `<workspace>`, or `<worker>` takes one of these forms:

| Form | Example | Selects |
| --- | --- | --- |
| ID, or the start of an ID | `87a1` | The object with this ID. Use at least 4 characters. |
| Title or name | `tests` | The tab, workspace, or Worker with this title or name. Upper and lower case do not matter. |
| `id:`, `title:`, or `name:` | `name:build-box` | Only an ID, the exact title of a tab or a workspace, or the exact name of a Worker. Use this form in a script. |
| `ssh:<host>` | `ssh:gpu-box` | A machine [over SSH](/docs/cli/remote-commands/#use-a-machine-over-ssh) |
| `self` | `self` | In a tab: the tab itself, or its tile, workspace, or Worker |
| `parent`, `children` | `children` | In the tab of an agent: the agent that started it, or the agents that it started |

When a title matches several tabs, the command changes nothing and lists them. Use the ID, or add `--workspace <workspace>`.

### Where a new tab opens

In a tab, a new agent or terminal opens beside it, on the same machine and in the same folder. In your own terminal, tell the command where to open it:

```sh
leapmux agent open --provider claude --workspace Shop --worker name:build-box --dir '~/src/shop'
```

- You can omit `--worker` when only one of your Workers is online, and `--workspace` when you have only one workspace.
- You can omit `--dir` when you use the LeapMux on this computer and give no `--worker`. The tab then opens in the current folder of your shell.
- Put a path that starts with `~` in quotation marks. Without them, your shell replaces `~` with your local home folder, which is wrong on another machine.
- The app switches to the new tab when you type the command yourself. A command from a script or an agent opens it in the background. `--focus` and `--no-focus` change this.

To avoid the same flags in each command, save them with `leapmux context use --worker build-box --workspace Shop`. `leapmux context show` prints the saved values, and `leapmux context clear` removes them. A command in a tab uses the workspace and the machine of the tab instead.

## Read the output

{{< tip-of-the-day >}}
In a script, add `-q` to a `leapmux` command to print only the ID, for example `A=$(leapmux agent open --provider claude -q)`.
{{< /tip-of-the-day >}}

| Flag | Output |
| --- | --- |
| None | Tables and text for people |
| `-q` | Only the IDs, one per line |
| `--json` | One line `{"data": …}`, or `{"error": …}` after a failure |
| `--format ndjson` | JSON without the outer `data`, one object per line |
| `--format tsv` | Columns with tabs between them |

With `--json`, the result and the error both go to standard output. This example prints the titles of all agents that work now:

```sh
leapmux agent list --json | jq -r '.data.agents[] | select(.state == "working") | .title'
```

A script can also use the exit code. The [CLI Reference](/docs/reference/cli-reference/#exit-codes) lists each code and what to do.

## What a command refuses

Five checks protect your work from a wrong command. The error message tells you which flag to add, or which command to run first:

| The command would | Exit code | To do it anyway |
| --- | --- | --- |
| Close the tab, tile, window, or workspace that runs it | 5 | `--allow-self` |
| Close or restart a tab that works | 5 | `--allow-busy` |
| Close a pinned tab, alone or with its parent, tile, or window | 1 | Run `leapmux tab unpin <tab>` first |
| Close the last tab of a worktree, or of a branch with changes that exist nowhere else | 2 | `--worktree keep`, `push`, or `discard` |
| Delete commits that exist nowhere else, or a worktree with uncommitted changes | 5, or 2 for `--worktree discard` | `--force` |

- `keep` leaves the files and the branch as they are. `push` first pushes the last commit of the branch. It does not commit your changes, and they stay in the files. `discard` deletes the worktree and its branch. [Close and Delete Worktrees](/docs/workspace/close-and-delete-worktrees/) explains the choice.
- `git branch delete`, `worktree remove`, and `--worktree discard` print the commit ID that the deleted branch had, and the command that restores the branch.
- When you close a tab, its child tabs close with it, also on other machines. A command that also closes child tabs accepts only `--worktree keep`.

In a tab, a command that only reads uses the tab itself when you give no target. A command that changes an agent, a terminal, a tab, a tile, or a workspace always needs a target.

## If something goes wrong

Run `leapmux doctor`. It checks the local services, the Hub, your sign-in, and your Workers.

- **"no Hub selected":** The command does not know which Hub to use. Pass `--hub <url>`, or sign in. [Hub resolution order](/docs/reference/cli-reference/#hub-resolution-order) lists the places where it looks. In a tab, [a few commands](/docs/cli/inside-a-tab/#what-a-tab-cannot-do) need your own sign-in.
- **The command does not show the LeapMux on your own computer:** After you sign in to a Hub, the command uses that Hub. For your own computer, run the command in a tab there, or sign out of the Hub with `leapmux auth logout`.
- **The command refuses the key of a Worker:** [Check the key](/docs/machines/workers/#when-the-key-of-a-machine-changed) before you accept it.
- **A message that starts with `-` fails as an unknown flag:** Put `--` before it, as in `leapmux agent send tests -- "-v is the verbose flag"`.

## Related

- [Set Up Developer Tools](/docs/cli/developer-tools/): install the command, its completion, and the skills on each machine.
- [Wait for Agents, Terminals, and Events](/docs/cli/waits-and-events/): the next step for a script.
- [Reach a Service on Another Machine](/docs/machines/tunnels/): open a port of another machine with `leapmux tunnel`.
- [CLI Reference](/docs/reference/cli-reference/): short names, exit codes, variables, and files.
