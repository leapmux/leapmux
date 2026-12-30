---
title: "Tabs That Need You"
description: "Find the agent that waits for you in any workspace, answer it from the sidebar, decide about the shared memory, and hear when a turn ends."
type: docs
weight: 4
---

LeapMux lists the tabs that need you directly below the **Workspaces** heading in the left sidebar. This page shows how to read the list, how to answer an agent from it, and how to hide an item for some time.

## Read the list

{{< tip-of-the-day >}}
Press [[cmd:app.nextAttentionTab]] to go to the next tab that needs you, in any workspace.
{{< /tip-of-the-day >}}

The list covers all your workspaces that are not archived. It shows the most urgent items first:

1. Agents that wait for a permission, an answer, or the approval of a plan.
2. Questions about the [shared memory](#review-changes-to-memory-roles-and-launch-defaults) (changed remotes and confirmed entries now in `AGENTS.md`), [Automation alerts](/docs/automations/runs/#notifications-and-attention), and post-change review cards for Automations, roles, instructions, memory settings, launch defaults, and high-impact memory entries. The agents continue to work while these wait.
3. Errors, and terminals that ended.
4. Completed turns, finished Automation runs set to **Tell Me**, and new activity in terminals. A turn is the work of an agent from your message to its last reply.

Click an item to go to its tab, or press `⇧⌘A` / `Ctrl+Shift+A` for the next one. The list shows at most four items. Click **Show N More** to see the rest.

The list does not show an error or an update of a tab that is on your screen. It also skips [muted and delegated tabs](/docs/workspace/tabs/#tab-notifications), except when a delegated child waits for an approval prompt or a question and its parent stops or stays idle, or when an [Automation run](/docs/automations/runs/#notifications-and-attention) waits for your answer.

Click the bell beside **Workspaces** to hide or show the list. The bell disappears when the list is empty.

## Answer an agent

An item for a permission shows the command or the file. Click **Allow** or **Deny** to answer it. The arrow beside **Allow** opens a menu. Its entries allow the action, and then change the permission mode of the session. [Answer from the sidebar](/docs/agents/permissions/#answer-from-the-sidebar) explains each button.

**Review…** stands in the place of **Allow** when the text is too long for the list, and always when the agent wants to change a file. It opens a dialog with the whole text or with the change. You allow or deny the action there.

For a question or a plan, click the item, and answer in the chat.

## Review changes to memory, roles, and launch defaults

When an agent creates, edits, or deletes a role, edits instructions, changes memory settings, changes [launch defaults](/docs/agents/permissions/#launch-defaults), or changes a high-impact memory entry (**You**, **Role**, **Confirmed**, a move into **You** or a **Role**, or a gone-branch tidying change), the change applies right away and posts a review card here, even while the shared memory is off. These cards share the same post-change review model as Automations:

- **Review…** opens a dialog with the current state, cumulative changes since version 1, and every earlier version with its own **Restore** button.
- **Restore** (or **Restore…** when more than one earlier version exists) reverts to an earlier version. Restoring a **Deleted Role** restores both the role and every entry deleted with it.
- **Delete** deletes a newly created entry or role (opening **Review…** first when a new role already has entries or follow-up edits).
- **×** (Dismiss) clears the card and keeps the current state; **Snooze** hides the card until its deadline or until an agent edits the same target again. Only you can dismiss or snooze a card.
- Cards that select **Bypass** or an agent that runs without asking show an amber warning in the sidebar and in **Review…**.

{{< screenshot src="launch-defaults-approval-dialog" alt="The review dialog for changed Launch defaults, showing the Bypass warning, the current defaults table for New agent tabs, Agents that an agent opens, and New automations, Earlier versions with Restore, and Dismiss." caption="Changed Launch Defaults in Review… shows the Bypass warning, current defaults, and per-version Restore." >}}

LeapMux also asks two pre-change questions here when the shared memory is on: whether to delete a confirmed entry that `AGENTS.md` on the default branch now holds (**Keep** / **Delete**), and whether to keep the memory of a repository whose Git remote changed (**Start Empty** / **Review…**). See [Review what agents change](/docs/workspace/shared-memory/#review-what-agents-change).

## Hide or remove an item

{{< tip-of-the-day >}}
Click the alarm clock on an approval prompt that you cannot answer now. The item returns after 30 minutes.
{{< /tip-of-the-day >}}

- The alarm clock, **Snooze for 30 Minutes**, hides a request for 30 minutes. The arrow beside it offers **2 Hours** and **Until Tomorrow at 9:00** also. The item returns earlier when something new happens in the tab. The agent does not notice the snooze, and it still waits for your answer.
- **×** removes an item that asks nothing. A request or a question stays in the list until somebody answers it, or until the agent cancels it.
- **Clear Done** removes the completed turns and the new activity from the list. An item that you hid with **Snooze** still returns. The button appears when the list has more than four items, includes at least one completed turn, and is either expanded or has only completed turns in the overflow.

## See what you did not review

When three or more workspaces have changes that you did not [mark as viewed](/docs/guides/review-a-change/), a note below **In Progress** says how many lines you still have to review. Click the note, and choose a workspace to open the list of its changed files. A [pinned workspace](/docs/workspace/workspaces/#find-your-way-in-the-sidebar) does not count.

## Hear when a turn ends

{{< tip-of-the-day >}}
LeapMux plays the turn-end sound only in the window that you used last, so your other devices stay quiet.
{{< /tip-of-the-day >}}

LeapMux plays a sound when an agent finishes a turn, waits for your answer, or exits. A [muted tab](/docs/workspace/tabs/#tab-notifications) makes no sound, and a delegated tab makes one only when its prompt needs you. **Preferences → Notifications → Turn-end sound** changes the sound. A crossed-out bell beside **Workspaces** means that the sound is off.

Only the window that you used last plays the sound. Each browser tab and each desktop window counts as one window, whatever workspace it shows. To keep one device quiet, do these steps on that device:

1. Open **Preferences → Notifications**.
2. Click **Account default** beside **Turn-end sound**, and choose **Override on This Device**. Without this step, your next choice applies to all your devices.
3. Choose **None**.

## Use the command line

Print the list, hide the item of a tab for two hours, or remove the item:

```sh
leapmux tab list --attention
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

The review cards and questions about the memory have commands of their own: `leapmux memory notices` lists active review cards, `leapmux memory dismiss <notice>`, `revert <notice>`, and `snooze <notice>` act on them, `leapmux role restore <role>` restores a role and its deleted entries, and `leapmux memory requests`, `approve`, `deny`, and `snooze` handle remote-change and file-match questions.

`leapmux tab list --attention` also lists [muted and delegated tabs](/docs/workspace/tabs/#tab-notifications), which the list in the sidebar skips. Add `--json` to see the mode of each tab.

## Related

- [Permissions and Approvals](/docs/agents/permissions/): decide how often an agent asks you.
- [Workspaces](/docs/workspace/workspaces/): find a tab in the sidebar, and group your workspaces by repository.
- [Keyboard Shortcuts](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): find an approval prompt, a tab, or a file with the command palette.
