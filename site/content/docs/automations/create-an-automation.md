---
title: "Create an Automation"
description: "Create an Automation in LeapMux: set its schedule or check, add a random delay or an Only if condition, choose Quiet or Tell Me, and run it from the CLI."
type: docs
weight: 1
---

Create an Automation to start an agent or run a terminal command on a schedule, after a check, or from a webhook. You can also start a run yourself.

## Before you begin

You need:

- An online machine (Worker). For agent runs, install the agent program and sign in.
- A working folder, or **Scratch** for a fresh empty folder on each run.

## Create one in the app

1. Open the **`⋯`** menu beside **Workspaces** in the left sidebar and choose **New Automation…**, or run **New Automation…** from the [command palette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette).
2. Enter a **Name** for the Automation. LeapMux creates a workspace with this name when you save.
3. Under **Starts on**, add one or more events:
   - **Time:** a schedule such as `weekdays 09:00` or `0 */6 * * *`, a time zone, a **Start** delay, and what to do if the machine was off (**Missed**).
   - **Check:** a command and how often to run it. See [Checks and Conditions](/docs/automations/checks/).
   - **Webhook:** an HTTPS endpoint that starts a run when an external system notifies LeapMux. See [Start from a webhook](#start-from-a-webhook).
4. Under **Each run starts**, choose **Agent** or **Terminal**. Choose the machine, folder, and Git mode.
   - For **Create New Worktree** and **Create New Branch**, enter a **Branch prefix**. Each run creates a unique branch that starts with this prefix.
   - An agent run starts with your [launch defaults](/docs/agents/permissions/#launch-defaults) for new Automations (agent, model, effort, and permissions). You can change them in the form.
   - A role can come from your account or from `.leapmux/conf/roles.yaml` in the repository. Each run reads `.leapmux/conf/roles.yaml` from the Automation's working folder, not from the new worktree it creates.
5. Specify the task.
   - For **Agent**, choose a role, agent, and permissions. Write the instructions in Markdown. A slash command at the start of the instruction does not run as a command.
   - For **Terminal**, select the shell and enter the command. The Worker runs it directly with your operating system account. The shell receives the saved command without check output or webhook text.
6. Click **Change…** beside **Run Options** to set a condition, a time limit, or notifications.
7. Click **Create Automation**.

{{< screenshot src="automation-form" alt="The Automation form with Name and Starts on events at the top, and Each run starts with machine, folder, Scratch, Git mode, Branch prefix, Base branch, and instruction below" caption="The Automation form: Name and Starts on events at the top, and Each run starts below." >}}

To edit an Automation later, open the **`⋯`** menu of its workspace in the sidebar and choose **Edit…**. LeapMux opens **Configuration** in the Automation tab. To start a run immediately without waiting for an event, choose **Run Now** in the same menu. For an agent run, **Run Now with Text…** adds a message.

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

## Start from a webhook

A webhook event starts an Automation when an external script, CI job, or service sends an HTTPS request to the Hub. Choose one of two modes:

| Mode | Scope required | Body | Offline Worker |
| --- | --- | --- | --- |
| **Doorbell** | `automation:fire` | Empty only | Returns `503` |
| **Sealed Mailbox** | `automation:deposit` | End-to-end encrypted payload | Queued on the Hub for up to 24 hours |

{{< screenshot src="automation-webhook" alt="The Automation form showing a Webhook event with Doorbell and Sealed Mailbox modes, endpoint URL, signing secret controls, and rate limit" caption="Configure a Doorbell or Sealed Mailbox webhook event inside Starts on." >}}

- **Doorbell:** Sends an empty notification to wake an online Worker. Use it when the Automation reads the latest state itself (for example, running `gh` or `git fetch`).
- **Sealed Mailbox:** Encrypts the request body and headers to the Worker's public key before sending them to the Hub, so the Hub stores only ciphertext and queues events while the Worker is offline. Each Worker mailbox holds up to 256 pending events or 16 MiB.
- **Signing secret:** Each **Sealed Mailbox** webhook event can verify an HMAC-SHA256 signature on the Worker (Doorbell events carry an empty body and do not use signing secrets). The Worker stores the secret outside the Automation YAML. Manage it in the form or with `leapmux automation webhook secret set`, `rotate`, and `clear`.
- **Rate limits and deduplication:** Set **Max runs per hour** on the event, and send a producer delivery ID header to prevent duplicate runs on retries. Inspect recent deliveries with `leapmux automation webhook deliveries <automation>`.
- **Trigger from a script or relay:** Run `leapmux automation fire` for a Doorbell, `leapmux automation fire --seal` to encrypt and deposit a payload, or `leapmux automation relay` beside an external webhook producer to seal the raw body and signature header to the Worker's pinned public key and forward them to the Hub mailbox for Worker-side verification. Connect to the Worker once while it is online so the CLI pins its public key; you can then seal events even while the Worker is offline.

## Choose Quiet or Tell Me

Under **Run Options**, **When a run ends** controls what happens when a run finishes without a problem:

- **Quiet** (default): a finished run does not appear in [Tabs That Need You](/docs/workspace/attention/) and plays no turn-end sound. The agent can still notify you with `leapmux notify`.
- **Tell Me**: a finished run appears in **Tabs That Need You** and plays the turn-end sound.

In both modes, a question, an approval prompt, a failure, and a run that hits its time limit still reach you. See [Runs, Cleanup, and Changes by Agents](/docs/automations/runs/#notifications-and-attention).

## Create and test from the command line

For a terminal run, use a `terminal` section in place of `agent` and `instruction`. This example runs `git status` each weekday. Replace `/src/api` with your repository folder.

```yaml
name: Repository status
events:
  - time: weekdays 09:00
terminal:
  working_dir: /src/api
  command: |
    git status --short
```

Save the example as `ci-watch.yaml`. Create the Automation and start a run.

```sh
leapmux automation create ci-watch.yaml
leapmux automation run "Repository status"
```

If your file includes checks or an **Only if** condition, use `leapmux automation test --file ci-watch.yaml` to test them without starting a run.

Use `leapmux automation apply ci-watch.yaml` to update an existing Automation from the same file, or `leapmux automation export <automation>` to write an existing Automation to YAML. An agent with the [`leapmux-automations` skill](/docs/cli/agent-skills/) can also write, test, and save Automations for you.

See [Automation commands](/docs/reference/commands/automations/) for every command and flag.

## Related

- [Checks and Conditions](/docs/automations/checks/): exit codes, shells, output limits, and tested examples.
- [Runs, Cleanup, and Changes by Agents](/docs/automations/runs/): run lifecycle, worktree cleanup, and restoring agent edits.
- [Shared Memory and Roles](/docs/workspace/shared-memory/#tidy-up-regularly): create an Automation that keeps the shared memory tidy.
