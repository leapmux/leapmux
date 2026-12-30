---
title: "Create an Automation"
description: "Create an Automation in LeapMux: set its schedule or check, add a random delay or an Only if condition, choose Quiet or Tell Me, and run it from the CLI."
type: docs
weight: 1
---

An Automation starts a coding agent on one of your machines on a schedule, when a check command fails, or when you start it yourself. This page shows how to create one and how its options work.

## Before you begin

You need:

- An online machine (Worker) with the agent program installed and signed in.
- A folder for the agent, or **Scratch** for a fresh empty folder on each run.

## Create one in the app

1. Open the **`⋯`** menu beside **Workspaces** in the left sidebar and choose **New Automation…**, or run **New Automation…** from the [command palette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette).
2. Enter a **Name** for the Automation. LeapMux creates a workspace with this name when you save.
3. Under **Starts on**, add one or more events:
   - **Time:** a schedule such as `weekdays 09:00` or `0 */6 * * *`, a time zone, a **Start** delay, and what to do if the machine was off (**Missed**).
   - **Check:** a command and how often to run it. See [Checks and Conditions](/docs/automations/checks/).
4. Under **Each run starts**, choose the machine, the folder, the Git mode, the role, the agent, and the permissions.
   - For **Create New Worktree** and **Create New Branch**, enter a **Branch prefix**. Each run creates a unique branch that starts with this prefix.
   - A new Automation starts with your [launch defaults](/docs/agents/permissions/#launch-defaults) for new Automations (agent, model, effort, and permissions). You can change them in the form.
   - A role can come from your account or from `.leapmux/conf/roles.yaml` in the repository. Each run reads `.leapmux/conf/roles.yaml` from the Automation's working folder, not from the new worktree it creates.
5. Write the task in the instruction box. A slash command at the start of the instruction does not run as a command.
6. Click **Change…** beside **Run Options** to set a condition, a time limit, or notifications.
7. Click **Create Automation**.

{{< screenshot src="automation-form" alt="The Automation dialog with Name and Starts on events at the top, and Each run starts with machine, folder, Scratch, Git mode, Branch prefix, Base branch, and instruction below" caption="The Automation form: Name and Starts on events at the top, and Each run starts below." >}}

To edit an Automation later, open the **`⋯`** menu of its workspace in the sidebar and choose **Edit…**. To start a run immediately without waiting for an event, choose **Run Now** or **Run Now with Text…** in the same menu.

## Combine schedules, checks, and conditions

An Automation can have more than one event under **Starts on**, and it can also have one **Only if** command under **Run Options**.

| What you want | How to write it |
| --- | --- |
| Start when any one of several events fires (**OR**) | Add several events under **Starts on**. Each event starts its own run. |
| Start only when two checks or conditions are both true (**AND**) | Combine them with `&&` in one check command or in **Only if**. |

With **Create New Worktree** or **Scratch**, separate events of the same Automation can run in parallel, while a single event never overlaps itself. In a shared folder, only one run works at a time. See [Overlapping runs](/docs/automations/runs/#overlapping-runs) for how checks, schedules, and **Run Now** behave while a run is working.

### Spread runs with Start (random delay)

In a time event, **Start** sets a random delay window after the scheduled time, such as **Up to 15 Minutes Later**. LeapMux picks a random moment inside that window for each run so that schedules on the hour do not all hit an external service at once.

### Control runs with Only if

**Only if** is a command that runs before each scheduled or check-triggered run. Exit code `0` lets the run start, `1` skips the run, and `2` or higher is an error.

- A condition runs before each run, so for a check event it can run at each interval.
- **Run Now** does not ask the condition. It starts the run directly.
- [Checks and Conditions](/docs/automations/checks/) shows how to write an **Only if** command without hiding errors.

## Choose Quiet or Tell Me

Under **Run Options**, **When a run ends** controls what happens when a run finishes without a problem:

- **Quiet** (default): a finished run does not appear in [Tabs That Need You](/docs/workspace/attention/) and plays no turn-end sound. The agent can still notify you with `leapmux notify`.
- **Tell Me**: a finished run appears in **Tabs That Need You** and plays the turn-end sound.

In both modes, a question, an approval prompt, a failure, and a run that hits its time limit still reach you. See [Runs, Cleanup, and Changes by Agents](/docs/automations/runs/#notifications-and-attention).

## Create and test from the command line

Write an Automation as a YAML file, test its check commands without creating a run, and save it on the Worker:

```sh
leapmux automation test --file ci-watch.yaml
leapmux automation create ci-watch.yaml
leapmux automation run "Watch CI on main"
```

Use `leapmux automation apply ci-watch.yaml` to update an existing Automation from the same file, or `leapmux automation export <automation>` to write an existing Automation to YAML. An agent with the [`leapmux-automations` skill](/docs/cli/agent-skills/) can also write, test, and save Automations for you.

See [Automation commands](/docs/reference/commands/automations/) for every command and flag.

## Related

- [Checks and Conditions](/docs/automations/checks/): exit codes, shells, output limits, and tested examples.
- [Runs, Cleanup, and Changes by Agents](/docs/automations/runs/): run lifecycle, worktree cleanup, and restoring agent edits.
- [Shared Memory and Roles](/docs/workspace/shared-memory/#tidy-up-regularly): create an Automation that keeps the shared memory tidy.
