---
title: "Tabs That Need You"
description: "Find waiting agents across workspaces, answer approval prompts in the sidebar, review changes, and silence the turn-end sound on one device."
type: docs
weight: 4
---

Look below **Workspaces** in the left sidebar to see which agents need an answer. You can approve a command there without leaving the chat you are reading.

{{< screenshot src="attention-list" alt="Under Workspaces, Check retries asks to run go test ./... in Refunds. Trace retention needs an answer in Telemetry." caption="Click Allow or Deny for the command. Click Trace retention to answer the question in chat." >}}

## Read the list

{{< tip-of-the-day >}}
Press [[cmd:app.nextAttentionTab]] to go to the next tab that needs you, in any workspace.
{{< /tip-of-the-day >}}

Click a tab in the list to open it, or press `⌘J` / `Ctrl+J` to jump to the next tab in the list. In a focused terminal on Windows or Linux, press `Ctrl+Shift+J`. The shortcut skips items that have no tab, such as questions about shared memory.

The bell beside **Workspaces** shows the number of items. Click the bell to hide or show the list. The bell disappears when the list is empty.

The list covers all unarchived workspaces. It shows up to four items at first. Click **Show N More** to see the rest.

| Order | What appears |
| --- | --- |
| 1 | Agents waiting for permission, an answer, or approval of a plan |
| 2 | [Questions about shared memory](#review-changes-to-memory-roles-and-launch-defaults), [Automation alerts](/docs/automations/runs/#notifications-and-attention), and review cards for changes by agents |
| 3 | Errors and terminals that have exited |
| 4 | Completed turns, finished Automation runs set to **Tell Me**, and new terminal output |

A turn runs from your message to the agent’s last reply. If you can already see a tab, the list skips its errors and updates. Requests for your input still appear.

The list normally skips [muted and delegated tabs](/docs/workspace/tabs/#tab-notifications). You may still need to answer in two cases.

- A delegated child waits for permission or an answer and its parent stops or stays idle.
- An [Automation run](/docs/automations/runs/#notifications-and-attention) waits for your answer, even if you muted its tab.

## Open Overview

Press `⇧⌘O` / `Ctrl+Shift+O`, choose **Toggle Overview** in the command palette, or choose **Overview** in the workspace section menu. Choose **Current Workspace** or **All Workspaces** to change what it shows.

Click **Open in Tab** to keep Overview beside your work. The tab keeps the scope and time interval you selected.

Overview combines the items that need you, the agents that are working, and a digest of recent activity. In **Since you were away (digest)**, choose **Last Visit**, **1h**, **24h**, or **7d**. The digest counts finished turns, to-dos, Automation runs, and recorded usage from online Workers.

{{< screenshot src="workspace-overview" alt="Overview with the Needs attention, Active & working, and Since you were away (digest) sections." >}}

Use `leapmux tree` for live state and `leapmux digest --since 24h` for recent activity from the command line.

## Answer an agent

Read the command or file name below the tab title before you decide.

- **Allow** approves the action. **Deny** refuses it. **Deny & Stop** also ends the turn.
- The arrow beside **Allow** offers ways to approve the action and change the permission mode for the rest of the session.
- **Review…** replaces **Allow** for file changes and when the sidebar cannot show the full request. Inspect the request in the dialog before you decide. If LeapMux lacks some arguments, click **Open Chat**.

For a question or a plan, click the tab title and answer in chat. See [Answer from the sidebar](/docs/agents/permissions/#answer-from-the-sidebar) for the scope of each approval.

## Review changes to memory, roles, and launch defaults

On a review card, the change has already taken effect. The agent can keep working while you review it.

A card appears when an agent changes a role, instructions, memory settings, or [launch defaults](/docs/agents/permissions/#launch-defaults), even when shared memory is off. Cards also appear for [high-impact changes to memory entries](/docs/workspace/shared-memory/#review-what-agents-change) and [changes to Automations](/docs/automations/runs/#when-an-agent-changes-an-automation).

Click **Review…** to compare the current state with version 1 and inspect earlier versions. An amber warning appears on the card and in the dialog if the change selects **Bypass** or an agent that runs without asking.

{{< screenshot src="launch-defaults-approval-dialog" alt="Changed Launch Defaults with an amber Bypass warning, the current defaults, and a Restore button for each earlier version" caption="Check the current permissions before you decide whether to restore an earlier version." >}}

Only you can dismiss or snooze a review card. You cannot snooze a **Deleted Automation** card. Dismissing an Automation review card deletes the earlier versions saved for that change.

- To keep the change, click **×** on the card or **Dismiss** in the dialog.
- To undo a change, click **Restore**. If several earlier versions are available, click **Restore…** and choose one. Restoring a deleted role also brings back the entries deleted with it.
- To remove a new entry or role, click **Delete**. If a new role already has entries or further edits, the review dialog opens first.

When shared memory is on, two questions need your answer before LeapMux makes a change.

- If an agent started the task of adding a confirmed entry to `AGENTS.md` or `CLAUDE.md`, LeapMux asks what to do when the text reaches the default branch. Choose **Keep** or **Delete** for the memory entry. The file stays unchanged.
- If a Git checkout points to a different remote repository, choose **Start Empty** or click **Review…** to compare the repositories before keeping the shared memory.

## Hide or remove an item

{{< tip-of-the-day >}}
Click the alarm clock on an approval prompt that you cannot answer now. The item returns after 30 minutes.
{{< /tip-of-the-day >}}

Click the alarm clock to hide a request for 30 minutes. For a different time, click the arrow beside the clock and choose **2 Hours** or **Until Tomorrow at 9:00**.

{{< screenshot src="attention-snooze" alt="The alarm clock menu for Trace retention offers 30 Minutes, 2 Hours, and Until Tomorrow at 9:00" caption="Snoozing hides the request. The agent still waits for your answer." >}}

A snoozed item can return early if something new happens in the tab or an agent edits the same item again.

- Click **×** to dismiss an update. A request stays until someone answers it or the agent cancels it.
- Click **Clear Done** to remove completed turns and new terminal output. Snoozed items still return.

**Clear Done** appears when the list has more than four items and includes at least one completed turn or new terminal output. If the list hides any other kind of item, click **Show N More** first.

## See what you did not review

When three or more workspaces have changes you have not [marked as viewed](/docs/guides/review-a-change/), a note in **Workspaces** shows the number of unreviewed lines. Click the note, then choose a workspace to see its changed files. [Pinned workspaces](/docs/workspace/workspaces/#find-your-way-in-the-sidebar) do not count.

## Hear when a turn ends

{{< tip-of-the-day >}}
LeapMux plays the turn-end sound only in the window that you used last, so your other devices stay quiet.
{{< /tip-of-the-day >}}

LeapMux can play a sound when an agent finishes a turn, waits for an answer, or exits. Only the browser tab or desktop window you used last plays the sound, at most once per minute.

A muted tab stays silent. A delegated tab makes a sound only when its prompt needs you. See [Notifications](/docs/preferences/settings/#notifications) for the other cases when LeapMux stays quiet.

A crossed-out bell beside **Workspaces** means the sound is off. To silence just one device, change the setting on that device.

1. Open **Preferences → Notifications**.
2. Beside **Turn-end sound**, click **Account default** and choose **Override on This Device**. If you skip this step, you change the sound for the whole account.
3. Choose **None**.

{{< screenshot src="attention-sound" alt="The Account default menu beside Turn-end sound shows Use Account Default and Override on This Device" caption="Choose Override on This Device before you select None." >}}

## Use the command line

List the tabs that need you. The command includes muted and delegated tabs and skips snoozed tabs. Add `--json` to see each tab’s notification mode.

```sh
leapmux tab list --attention
```

Replace `<tab>` with a tab ID. The first command snoozes the tab for two hours. The second dismisses an update. You cannot dismiss a request that still needs an answer.

```sh
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

Use these [commands](/docs/reference/commands/memory/) for questions and review cards about shared memory, roles, and launch defaults. Automation cards have [their own commands](/docs/reference/commands/automations/).

| Task | Command |
| --- | --- |
| List review cards | `leapmux memory notices` |
| Dismiss a card or undo a change | `leapmux memory dismiss <notice>` or `leapmux memory revert <notice>` |
| Restore a deleted role and its entries | `leapmux role restore <role>` |
| List questions | `leapmux memory requests` |
| Answer a question | `leapmux memory approve <change>` or `leapmux memory deny <change>` |
| Snooze a card or question | `leapmux memory snooze <id>` |

## Related

- [Permissions and Approvals](/docs/agents/permissions/): decide how often an agent asks you.
- [Workspaces](/docs/workspace/workspaces/): find a tab in the sidebar, and group your workspaces by repository.
- [Keyboard Shortcuts](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): find an approval prompt, a tab, or a file with the command palette.
