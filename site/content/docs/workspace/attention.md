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
2. Questions about the [shared memory](#answer-a-question-about-the-memory). The agents continue to work while these wait.
3. Errors, and terminals that ended.
4. Completed turns, and new activity in terminals. A turn is the work of an agent from your message to its last reply.

Click an item to go to its tab, or press `⇧⌘A` / `Ctrl+Shift+A` for the next one. The list shows at most four items. Click **Show N More** to see the rest.

The list does not show an error or an update of a tab that is on your screen. It also does not show the completed turns of a [child tab](/docs/workspace/open-a-tab/#open-a-child-tab).

Click the bell beside **Workspaces** to hide or show the list. The bell disappears when the list is empty.

## Answer an agent

An item for a permission shows the command or the file. Click **Allow** or **Deny** to answer it. The arrow beside **Allow** opens a menu. Its entries allow the action, and then change the permission mode of the session. [Answer from the sidebar](/docs/agents/permissions/#answer-from-the-sidebar) explains each button.

For a question or a plan, click the item, and answer in the chat.

## Answer a question about the memory

In the mode **Smart** of the memory, an agent asks you before it adds an entry for every agent or for a role, and before it changes an entry that you confirmed. The item shows the new text, and for a change also the present one.

- **Allow** saves the change, and **Deny** refuses it.
- The arrow beside **Allow** has two more choices. **Edit Before Allowing…** lets you correct the text first. **Allow for This Workspace Only** saves the text for the agents of this workspace, and every other agent keeps what it has.
- To see why the agent asks, or to deny with a reason, click the item.

LeapMux itself asks about two more things: whether to keep a confirmed entry that `AGENTS.md` holds now, and whether to keep the memory of a repository whose remote changed. [Decide what agents may change](/docs/workspace/shared-memory/#decide-what-agents-may-change) shows how to get fewer of these questions.

## Hide or remove an item

{{< tip-of-the-day >}}
Click the alarm clock on an approval prompt that you cannot answer now. The item returns after 30 minutes.
{{< /tip-of-the-day >}}

- The alarm clock, **Snooze for 30 Minutes**, hides a request for 30 minutes. The arrow beside it offers **2 Hours** and **Until Tomorrow at 9:00** also. The item returns earlier when something new happens in the tab. The agent does not notice the snooze, and it still waits for your answer.
- **×** removes an item that asks nothing. A request or a question stays in the list until somebody answers it, or until the agent cancels it.
- **Clear Done** removes the completed turns and the new activity from the list. An item that you hid with **Snooze** still returns. The button appears when the list has more than four items.

## See what you did not review

When three or more workspaces have changes that you did not [mark as viewed](/docs/guides/review-a-change/), a note below **In Progress** says how many lines you still have to review. Click the note, and choose a workspace to open the list of its changed files. A [pinned workspace](/docs/workspace/workspaces/#find-your-way-in-the-sidebar) does not count.

## Hear when a turn ends

{{< tip-of-the-day >}}
LeapMux plays the turn-end sound only in the window that you used last, so your other devices stay quiet.
{{< /tip-of-the-day >}}

LeapMux plays a sound when an agent finishes a turn, waits for your answer, or exits. **Preferences → Notifications → Turn-end sound** changes the sound. A crossed-out bell beside **Workspaces** means that the sound is off.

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

The questions about the memory have commands of their own: `leapmux memory requests` lists them, and `leapmux memory approve <change>`, `deny`, and `snooze` answer or hide one.

`leapmux tab list --attention` also lists the completed turns of child tabs. The sidebar does not show these turns.

## Related

- [Permissions and Approvals](/docs/agents/permissions/): decide how often an agent asks you.
- [Workspaces](/docs/workspace/workspaces/): find a tab in the sidebar, and group your workspaces by repository.
- [Keyboard Shortcuts](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): find an approval prompt, a tab, or a file with the command palette.
