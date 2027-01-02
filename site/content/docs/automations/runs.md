---
title: "Runs, Cleanup, and Changes by Agents"
description: "How Automation runs work: time limits, notifications, worktree and branch cleanup, folder trust, and restoring changes that an agent made to an Automation."
type: docs
weight: 3
---

Each time an Automation starts, LeapMux opens a run in the Automation's workspace. This page explains what belongs to a run, how cleanup treats its files and branches, how notifications work, and how to review or undo changes that an agent made to an Automation.

## Inspect runs

In the left sidebar, each Automation has its own workspace row. Open the **`⋯`** menu of the workspace and choose **Show Runs…** (or click **Show Runs** on an Automation card in [Tabs That Need You](/docs/workspace/attention/)) to open the **Runs** view of the Automation tab.

{{< screenshot src="automations-in-the-sidebar" alt="The left sidebar with an Automation workspace row, its run tabs, and an Automation alert card under Workspaces" caption="Each Automation has its own workspace in the sidebar and alerts under Workspaces." >}}

If the workspace has no tabs, click its name to open the Automation tab. Even before the first run, **Runs** shows the schedule and the next run or check. Click **Run Now** to start a run.

Open **Configuration** to edit the Automation and **Versions** to compare changes. Open a run to see its chat or terminal output in a separate tab. Closing the Automation tab leaves the schedule and active runs alone.

{{< screenshot src="automation-workspace" alt="The schedule and next run of Review Dependabot PRs in the Automation tab" caption="Selecting the workspace does not start a run." >}}

{{< screenshot src="automation-runs" alt="The Runs view listing recent runs with their state, elapsed time, and buttons to open, stop, pause, or run now" caption="Inspect recent runs, pause or resume the Automation, or start a run now." >}}

The clock badge on the main tab in the sidebar and in the **Runs** view shows how long ago the run started. Hover over it for the exact time.

Each row shows the state of the run, what started it (a schedule, a check, a webhook event, or a manual start), how long it ran, and any folder or branch that cleanup kept. You can also list and inspect runs with `leapmux automation runs <automation>`, and inspect accepted, rejected, deduplicated, or rate-limited webhook events with `leapmux automation webhook deliveries <automation>`.

## What belongs to a run, and when it ends

A terminal run opens one terminal tab. Exit code 0 means success. Any other exit code means failure. **Open** shows the terminal output without running the command again. To repeat the command, choose **Run Now**.

An agent run owns its main agent tab and every agent or terminal tab that it opens on the same Worker, directly or through another child tab. An agent that a run opens on another machine runs on its own and does not belong to the run.

- **Time limit:** **A run stops after** limits how long a run works. The timer pauses while the run waits for your answer to an approval prompt or a question. If you manually pause the agent's queue, the timer continues to run.
- **After a run finishes:** A finished agent run keeps its agent program open for 10 minutes, or until its time limit when that comes first. Then LeapMux stops the program. You can still read the conversation, and a message from you starts the program again in the same conversation.
- **Alarms inside a run:** If an agent schedules a follow-up with its own built-in alarm or background sleep, that alarm runs inside the agent's process and disappears when LeapMux stops the program. Use `leapmux agent send <agent> "<message>" --at <time>` instead: LeapMux stores scheduled messages in the queue and counts a pending scheduled message as active work for the run.
- **Taking over a run:** When you send a message to a run's agent, LeapMux ends the run's time limit, keeps the run's agent program open after the run finishes, and excludes that run from automatic cleanup. After a run ends, **Failover to Another Agent…** in the menu of its tab has the same effect, and the run continues with the new agent. While that run is working, it follows the [overlapping-run rules](#overlapping-runs) below.
- **Reopening a closed tab:** When you close the main tab of an agent run, the run ends. If you [reopen the tab](/docs/workspace/tabs/#reopen-a-closed-tab), it belongs to the same run again, and its agent program starts only when you send a message. After a run ends, the same applies to each agent tab that the run opened, as long as the run's own tab is open.
- **Messages from another agent:** A message that another agent sends to an ended run waits in the queue until you resume it, because only you can continue an ended run.
- **Pinning a tab:** Choosing **Pin Tab** on a run tab keeps that run from automatic cleanup.

## Overlapping runs

What happens while a run is already working depends on what tries to start next and whether runs share a folder:

| What tries to start | Same event or manual run | Different event or manual run, shared folder | Different event or manual run, **Create New Worktree** or **Scratch** |
| --- | --- | --- | --- |
| Check | Waits until the run ends, then waits 30 minutes | Waits, then runs immediately after the run ends | Keeps running on its own interval |
| Time schedule | Records **Skipped** and moves to the next planned time | Records **Skipped** and moves to the next planned time | Starts its own run in parallel |
| **Run Now** | Refuses to start a second manual run | Refuses to start | Starts a manual run in parallel |
| **Run Now with Text…** (agent only) | Queues your text to the working manual run | Refuses to start | Starts a manual run in parallel |

- **Shared folders:** Runs share a folder in every mode except **Create New Worktree** and **Scratch** — that includes **Use Current State**, **Create New Branch**, **Switch to Branch**, **Use Existing Worktree**, and any non-Git folder. Only one run works in a shared folder at a time.
- **Finished runs with an open agent program:** After a run ends, it no longer blocks new runs, even while its agent program is still open. Before the next run starts for the same event or manual run, or for any run in a shared folder, LeapMux stops that open program first.

## Notifications and attention

In [Tabs That Need You](/docs/workspace/attention/):

- A question, an approval prompt, a failed run, and a run that hits its time limit reach you whether the Automation is set to **Quiet** or **Tell Me**.
- A run that waits for your answer shows in **Tabs That Need You** even when its tab is muted.
- A failed run shows on the Automation's own entry, not on the run's tab. That entry clears only when you open the run from the entry, dismiss the entry, send a message to continue the run, close the run's tab, or delete the Automation.
- Three failed runs in a row pause the Automation, and three consecutive unsolved runs pause a check event.
- Three consecutive check errors show an alert in **Tabs That Need You** while the check keeps its interval. An **Only if** error shows an alert immediately without pausing the Automation.

## Cleanup of old runs

Each Worker has a retention setting that controls how many finished runs stay per Automation. Open the **`⋯`** menu of a machine under **Workers** and choose **Automation Runs…** to choose **Keep a number** or **Keep all**.

When cleanup removes an old run, it closes the run's tabs and removes the folders that the run created, with these rules:

- **Uncommitted changes and unique commits stay:** Cleanup keeps a worktree when it has changed or new tracked files, untracked files, or commits that no other local branch, tag, or remote-tracking branch holds. The **Runs** view shows why the folder stayed.
- **Files that Git ignores go with the worktree:** Cleanup deletes ignored files together with a clean worktree without asking, including plans and ledgers in `.leapmux`. A Git clone inside an ignored folder goes too, together with its commits.
- **Branches:** For **Create New Worktree**, cleanup deletes the run's branch when no unique commits would be lost. For **Create New Branch**, cleanup applies the same rule and deletes the run's branch when the checkout is no longer on it and no unique commits would be lost.
- **Scratch folders:** Cleanup deletes a scratch folder created by the run, unless you took over the run, pinned its tab, or chose **Keep** when closing the last tab.
- **Folders that do not belong to the run:** Cleanup never deletes the main checkout, a folder that an agent only selected, or a worktree that an agent created directly with `git worktree add` or `leapmux worktree create`.

## Folder trust for a run

Some agents (GitHub Copilot, Hermes, Grok Build, and ZCode) ask whether to trust each new folder before loading project MCP servers, skills, or hooks. Because each run creates a new worktree or scratch folder, LeapMux never stops a run to ask that question:

- If the run's folder is a worktree of a repository whose top folder you already trusted in that agent program, LeapMux trusts the new worktree in that program automatically.
- Otherwise — including for **Scratch** folders, or when only a subfolder was trusted — LeapMux does not trust the new folder. The run continues without the project parts that require trust, and the runs list shows a notice with the folder to trust once in a normal tab.
- Trusting a run's worktree adds an entry to that agent program's own trust list. Cleanup removes the entry when the program supports removing it; otherwise the entry stays in that program's configuration list afterwards.

## When an agent changes an Automation

An agent in a tab can create, edit, pause, or delete any Automation on your Workers immediately, including Automations that you created.

- Every change by an agent appears in **Tabs That Need You** as **New Automation**, **Changed Automation**, or **Deleted Automation**.
- Click **Review…** (or **Restore…** when a deleted Automation had several versions) to see every changed field, including **Changes since version 1** and **Load Earlier Versions** when an agent edited an Automation many times.
- Click **Restore** — or run `leapmux automation restore <automation>` — to bring back an earlier version or a deleted Automation.
- Click **Show Source** to inspect the Markdown behind an instruction.
- **Acknowledge** clears the alert and deletes earlier versions of the change. Click it to keep the current state.

## Related

- [Create an Automation](/docs/automations/create-an-automation/): configure schedules, checks, and run options.
- [Close and Delete Worktrees](/docs/workspace/close-and-delete-worktrees/): how manual worktree deletion compares with Automation cleanup.
- [Trust Model](/docs/security/trust-model/): what agents can and cannot do with Automations.
