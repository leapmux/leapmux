---
title: "Close and Delete Worktrees"
description: "Decide what happens to the work when you close the last tab of a Git worktree, delete a worktree without losing commits, and clean up old worktrees."
type: docs
weight: 7
---

This page shows what you can lose when you close or delete a [worktree](/docs/workspace/worktrees-and-branches/), and how to find and delete the ones that you do not need any more.

## Close the last tab of a checkout

LeapMux asks what to do with the work when you close the last tab of a worktree. It opens the **Close Last Tab** dialog.

{{< screenshot src="close-last-tab-dialog" alt="Close Last Tab dialog of a worktree with uncommitted changes, the checkbox for a forced deletion, the checkbox Pin checkout in this workspace, and the buttons Cancel, Commit and Push, Force Delete Worktree, and Close Anyway" caption="The dialog shows what you can lose before you close the tab." >}}

For the main checkout, the dialog opens only when you close the last tab of a branch and one of these is true:

- The checkout has uncommitted changes.
- The branch has commits that are not pushed.
- The upstream branch does not exist any more.
- LeapMux could not check all files, for example in a sparse checkout.

| Button | What it does |
| --- | --- |
| **Cancel** | Keeps the tab open. |
| **Commit and Push** or **Push** | Saves the work on `origin`. The dialog stays open. |
| **Close Anyway** | Closes the tab. The files and the branch stay on disk. |
| **Delete Worktree** or **Force Delete Worktree** | Closes the tab, and deletes the folder and its branch. The [next section](#delete-a-worktree) says what you lose. |

**Close Anyway** and the delete button need a second click. Select **Pin checkout in this workspace** to keep the row in the sidebar after the tab closes.

When you close a tab with child tabs, the **Close Tabs** dialog lists each worktree that loses its last tab. It keeps every worktree, unless you choose **Delete Worktree** or **Force Delete** for it.

The tab closes without the **Close Last Tab** dialog in these cases. The files and the branch stay on disk:

- The machine is offline.
- The tab started in a subfolder of the checkout, not in its top folder.
- The main checkout has no uncommitted changes, and LeapMux cannot count the unpushed commits, because the repository has no fetched branches of `origin`.

## Delete a worktree

{{< tip-of-the-day >}}
Push the branch before you delete a worktree. The remote then holds the commits, so the deletion does not lose them.
{{< /tip-of-the-day >}}

{{< callout type="warning" >}}
The deletion also removes the files that Git ignores, such as `.env`, and LeapMux does not warn you about them.
{{< /callout >}}

1. Open the **`⋯`** menu of the worktree in the left sidebar, and choose **Delete Worktree…**.
2. Read what the dialog shows: the uncommitted changes, the commits that you can lose, and the tabs that close.
3. Click **Delete Worktree**, and click it again to confirm.

LeapMux closes the tabs of the worktree, stops each [side chat](/docs/agents/side-chats/) that still answers there, and then deletes the folder and its branch.

### When you can lose work

When the deletion can lose work, the dialog lists the reasons, and you must select a checkbox before you can delete the worktree. This happens in these cases:

- The worktree has uncommitted changes.
- The branch has commits that no other local branch, no tag, and no remote-tracking branch holds. A squash merge makes a new commit, so it does not save the commits of the branch.
- The worktree holds a submodule or another Git repository.
- LeapMux could not check all files, or it could not check the commits.

{{< screenshot src="delete-branch-dialog" alt="Delete Worktree dialog with uncommitted changes, a warning that force delete is required, a checkbox to confirm it, and the buttons Cancel, “Commit and Push”, “Close Tabs, Keep Worktree”, and “Force Delete Worktree”" caption="LeapMux deletes the work only after you select the checkbox." >}}

Choose one of these:

- **Commit and Push** or **Push** saves the work on `origin`. You can then delete the worktree without force.
- **Close Tabs, Keep Worktree** closes the tabs and keeps the folder.
- **Force Delete Worktree** deletes the folder with all that is in it, and the branch. Before you click it, select the checkbox that states what you lose. You cannot get back a change that you did not commit.

### Get a deleted branch back

After a deletion, a message shows the ID of the last commit of the branch. You can restore the branch and its commits with that ID:

1. Click **Copy Commit ID** in the message before it closes.
2. Run `git branch <branch> <commit-id>` in the repository.

This works until Git removes the commits, some time after the deletion.

## Clean up old worktrees

{{< tip-of-the-day >}}
Run `leapmux worktree list` in a terminal tab to find the worktrees that you forgot, and `leapmux worktree remove` to delete one.
{{< /tip-of-the-day >}}

LeapMux does not delete old worktrees from your own tabs by itself. A worktree stays on disk after you close its tabs with **Close Anyway**, and after you delete its workspace. The sidebar shows only the worktrees that have a tab or a pin. For [Automation runs](/docs/automations/runs/#cleanup-of-old-runs), automatic cleanup keeps any worktree with changed or new files or unique commits, and deletes clean worktrees together with files that Git ignores, including plans and ledgers in `.leapmux`.

To delete one old worktree in the app:

1. Click **New Terminal**, and choose the folder of the repository.
2. Click the button that shows the branch and the Git mode, and choose **Use Existing Worktree**.
3. Choose the worktree in the list, and click **Open Terminal**.
4. Close the tab, and click **Delete Worktree** in the dialog twice. If the button says **Force Delete Worktree**, [you can lose work](#when-you-can-lose-work).

To check and delete several worktrees, use the commands. Open a terminal tab in the repository, and list its worktrees:

```sh
leapmux worktree list
```

Then check a worktree, and remove it. Replace the example path with a path from the list:

```sh
leapmux worktree inspect ~/code/shop-worktrees/fix-login
leapmux worktree remove ~/code/shop-worktrees/fix-login
```

`inspect` shows the uncommitted changes, the commits that are not pushed, and the commits that the deletion loses. `remove` deletes the folder and its branch. It refuses, and changes nothing, in these cases:

- A tab uses the worktree. A tab of an archived workspace also counts.
- The worktree has uncommitted changes.
- The branch has commits that no other local branch, no tag, and no remote-tracking branch holds. A squash merge makes a new commit, so it does not save the commits of the branch.

Add `--keep-branch` to delete only the folder. Add `--force` to delete the worktree and its branch, together with all work in them. `remove` prints the commit ID that the branch had, and the command that restores the branch. This works until Git removes the commits, some time after the deletion. See [`leapmux worktree remove`](/docs/reference/commands/git-and-files/#leapmux-worktree-remove).

## If something goes wrong

### LeapMux cannot delete the worktree

The dialog shows the reason. A forced deletion does not help in these cases:

| Reason | What to do |
| --- | --- |
| A tab that the deletion closes is pinned. | [Unpin the tab](/docs/workspace/tabs/#pin-a-tab) first. |
| The worktree is locked. | Run `git worktree unlock <path>`. |
| It contains another worktree. | Delete the inner worktree first. |
| An agent uses it as an additional folder. | Close that agent. |
| It has no branch (detached HEAD). | Choose **Switch to Branch…** first. |
| LeapMux does not track it. | Open a terminal in its top folder, and try again. |

### The worktree is still there after the deletion

LeapMux checks the worktree again after the tabs close. If an agent made a commit or changed a file in the meantime, LeapMux keeps the worktree and shows the reason. LeapMux also keeps the worktree when a side chat in the folder does not stop within 10 seconds. Follow [Clean up old worktrees](#clean-up-old-worktrees).

If too many approvals are open, the Worker can refuse a new review. Finish an active review or let it expire. Then request a new review.

Leave the files in the linked worktree's Git administrative directory intact. The Worker uses `leapmux/worktree-id` to recognize the worktree you selected. Each `leapmux/removal-<digest>-<suffix>` file identifies one removal. The Worker can prepare a removal without registering the worktree for a tab.

If the Worker resumes an interrupted cancellation after the worktree is gone, it leaves any remaining branch in place. Inspect the branch before you decide whether to delete it.

### The connection failed during a push or a deletion

LeapMux cannot know if Git completed the work. Look at the remote branch or at the folder before you try again.

## Related

- [Worktrees and Branches](/docs/workspace/worktrees-and-branches/): create a worktree, and commit and push the work.
- [Archive or Delete a Workspace](/docs/workspace/archive-and-delete/): what a workspace keeps on the disk.
- [Git and file commands](/docs/reference/commands/git-and-files/): inspect and remove worktrees from a script.
