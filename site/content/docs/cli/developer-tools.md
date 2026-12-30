---
title: "Set Up Developer Tools"
description: "Install the leapmux command, its shell completion, and the Agent Skills on each of your machines, in the app or with leapmux setup, and repair or remove them."
type: docs
weight: 2
---

The developer tools are the `leapmux` command for your own terminal, and the Agent Skills for your agents. This page shows how to install, repair, and remove them. LeapMux installs them for your account on a machine:

| Switch | Installs | Where |
| --- | --- | --- |
| **Terminal** | `leapmux`, `lmx`, and completion for Bash, Zsh, Fish, PowerShell, Nushell, and Elvish | `~/.local/bin`. On Windows: `%LOCALAPPDATA%\leapmux\data\bin` |
| **Coding agents** | The [Agent Skills](/docs/cli/agent-skills/) | `~/.agents/skills`, and the folders of the agents that LeapMux finds, such as `~/.claude/skills` |

On macOS and Linux, LeapMux installs both commands as symbolic links. `lmx` points to `leapmux` in the same folder. LeapMux Desktop and a Worker running under the same operating system account share both links. When both use the same build, either can start without changing which copy of `leapmux` your shell runs.

## Install them in the app

{{< tip-of-the-day >}}
Turn on the switches in Preferences → Developer Tools, or run `leapmux setup`, to use `leapmux`, its shell completion, and the Agent Skills everywhere.
{{< /tip-of-the-day >}}

LeapMux checks machines as they connect. By default, a banner appears if either switch is off or the tools need a repair. This includes missing or outdated files. LeapMux skips offline machines and machines it cannot reach.

Choose **Review…** to see the affected machine in **Preferences → Developer Tools**. When LeapMux Desktop offers **Set Up**, it can turn on the missing tools on this computer in one step. You can [turn off setup reminders](/docs/preferences/settings/#developer-tools) without changing the tools.

1. Open **Preferences → Developer Tools**. The list shows your Workers, which are the machines that run agents for you. LeapMux Desktop also shows the computer that you use.
2. Turn on **Terminal**, **Coding agents**, or both for a machine. With several machines, **Turn On Terminal for All** and **Turn On Coding Agents for All** do this for all of them.
3. Open a new terminal window on that machine, and run `leapmux --version`.

{{< screenshot src="preferences-devtools" alt="The Developer Tools page with one row for a Linux machine and one row for a Windows machine. Each row has the switches Terminal and Coding agents, and the Windows row shows 1 issue and the button Fix (1)." caption="One row for each machine. The button Fix appears when a switch is on and something needs a repair." >}}

- **Repair:** **Fix** repairs one switch, and **Fix All** repairs everything. A number on the button tells you how many files LeapMux replaces. It saves a copy of each one first, and **Changes** lists the copies.
- **Update:** LeapMux Desktop and each Worker update their own tools at startup. When **Coding agents** is on, they update the skills that LeapMux manages and keep any copies you edited. If you install another agent later, click **Fix** to add the skills to the folder of that agent.
- **Remove:** Turn a switch off. LeapMux removes its files, and keeps the ones that you changed.
- **Shell startup:** LeapMux adds one line to the startup file of your shell. To see it, open the row of a machine, and choose **Show Startup Line**. If you delete the line, LeapMux adds it again only when you choose **Add It Back**. For Fish, LeapMux adds files instead.

## Install them from a shell

`leapmux setup` does the same on the computer where you run it. It shows its plan and asks you before it changes something:

```sh
leapmux setup
```

- Add `terminal` or `agents` to set up only one of them, and `--off` to remove them.
- `--dry-run` only shows the plan, and `--yes` skips the question.
- `--force` also replaces files that you changed. It saves copies first.
- `leapmux setup status` shows what is on and what needs a repair.

To set up other Workers, use the switches in the app. `leapmux setup --worker name:build-box` does it from a shell, but it needs a separate sign-in with `--scope "worker:setup"`. That sign-in replaces your normal one, so sign in again without `--scope` afterwards.

The [command reference](/docs/reference/commands/devtools/) lists every flag. To load the completion yourself, use the script that `leapmux completion <shell>` prints.

## If something goes wrong

- **On Windows, the switch Terminal reports another `leapmux` program:** LeapMux does not replace a program that it did not install. Move that program away, and turn the switch on again.
- **Your shell does not find `leapmux`:** Open a new terminal window. If it still does not, run `leapmux setup status` in a terminal tab in LeapMux.

## Related

- [Use the Command Line](/docs/cli/cli-guide/): sign in, and run your first commands.
- [Agent Skills](/docs/cli/agent-skills/): what your agents can do with the skills.
