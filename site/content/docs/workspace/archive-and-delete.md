---
title: "Archive or Delete a Workspace"
description: "Archive a workspace to keep its transcripts, or delete it. See what stays on the disk, what happens with its memory, and how to bring it back."
type: docs
weight: 7
---

Put a workspace away when its work is done. This page compares the archive with the deletion, and shows what each one keeps.

## Archive or delete

{{< tip-of-the-day >}}
Archive a workspace to stop its agents and terminals and still read their transcripts. Unarchive it later to continue.
{{< /tip-of-the-day >}}

Archive a workspace when you want to keep its transcripts. Delete it when you do not need them.

| | **Archive** | **Delete** |
| --- | --- | --- |
| Running agents and terminals | Stop | Stop |
| Tabs, transcripts, and layout | Stay, read-only | Gone |
| [Side chats](/docs/agents/side-chats/#find-a-side-chat-again) | Stay | Stay for 30 days after their last question. Delete them under **All** in the **Side Chats** tab. |
| Entries in the [shared memory](/docs/workspace/shared-memory/) | Stay, but no agent gets them | You choose |
| Files, branches, and worktrees | Stay on disk | Stay on disk, except a scratch folder that you choose to delete |
| Way back | **Unarchive** | None |

{{< callout type="warning" >}}
You cannot undo the deletion of a workspace.
{{< /callout >}}

1. Open the **`⋯`** menu of the workspace.
2. Choose **Archive** or **Delete**.
3. Confirm the dialog.

You can also drag the workspace onto the **Archived** section. The same dialog then opens.

If a machine is offline at that moment, its agents and terminals stop when it connects again.

## Continue an archived workspace

An archived workspace moves to the **Archived** section. You can read its transcripts, but you cannot send a message, open a tab, or change a branch.

To continue the work, choose **Unarchive** in the menu of the workspace. LeapMux starts its agents again and resumes their queues, except for agents of ended [Automation runs](/docs/automations/runs/), which stay stopped. For an Automation workspace, unarchiving ends only the pause that archiving caused; any other pause stays in place. The turn that the archive stopped does not continue, so tell the agent to go on. To start a new shell in a terminal, press `Enter` in it.

The **`⋯`** menu beside **Archived** has two more commands. **Unarchive All** restores every archived workspace. **Empty Archive…** deletes every archived workspace, deletes any Automation owned by an archived workspace, and moves their entries in the shared memory to **Deleted**. Deleting a single Automation workspace also deletes its Automation and stops its schedule and checks.

## Decide what a deletion takes with it

The dialog of a deletion asks about two things, when the workspace has them:

- **Its entries in the shared memory.** Move them to a repository of the workspace, or delete them. Deleted entries stay under **Deleted** in the memory for {{< duration account-store-retention >}}. The instructions of the workspace end with it.
- **Its [scratch folder](/docs/agents/start-an-agent/#work-without-a-project).** A checkbox deletes the folder also. This deletes every file in the folder, and you cannot undo it. The deletion also stops each [side chat](/docs/agents/side-chats/) that still answers in the folder. The checkbox is not there while the machine is offline.

A deleted workspace leaves its worktrees on disk. To remove them, see [Clean up old worktrees](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees).

## Use the command line

```sh
leapmux workspace archive <workspace>
leapmux workspace unarchive <workspace>
leapmux workspace delete <workspace>
```

`leapmux workspace delete` deletes the entries of the workspace also. To keep some of them, move them first with `leapmux memory move <entry> --to repository`.

## Related

- [Workspaces](/docs/workspace/workspaces/): create a workspace, and find it in the sidebar.
- [What Stops and What Keeps Running](/docs/machines/keep-agents-running/): the other events that stop an agent.
- [Close and Delete Worktrees](/docs/workspace/close-and-delete-worktrees/): remove the files of old work.
