---
title: "Close and Delete Worktrees"
description: "Decide what happens to the work when you close the last tab of a Git worktree, delete a worktree without losing commits, and clean up old worktrees."
type: docs
weight: 5
---

This page shows what you can lose when you close or delete a [worktree](/docs/workspace/worktrees-and-branches/), and how to find and delete the ones that you do not need any more.

## Close the last tab of a checkout

LeapMux asks what to do with the work when you close the last tab of a worktree. It opens the **Close last tab** dialog.

{{< screenshot src="close-last-tab-dialog" alt="Close last tab dialog of a worktree with uncommitted changes, the checkbox for a forced deletion, the checkbox Pin checkout in this workspace, and the buttons Cancel, Commit and Push, Force Delete Worktree, and Close Anyway" caption="The dialog shows what you can lose before you close the tab." >}}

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

When you close a tab with child tabs, the **Close tabs** dialog lists each worktree that loses its last tab. It keeps every worktree, unless you choose **Delete Worktree** or **Force delete** for it.

The tab closes without the **Close last tab** dialog in these cases. The files and the branch stay on disk:

- The machine is offline.
- The tab started in a subfolder of the checkout, not in its top folder.
- The main checkout has no uncommitted changes, and LeapMux cannot count the unpushed commits, because the repository has no fetched branches of `origin`.

## Delete a worktree

{{< tip-of-the-day >}}
Before you delete a worktree, push its branch. The deletion removes the folder and the branch, and commits that exist nowhere else are lost.
{{< /tip-of-the-day >}}

{{< callout type="warning" >}}
The deletion also removes the files that Git ignores, such as `.env`, and LeapMux does not warn you about them. Commits that no other branch and no remote holds are lost.
{{< /callout >}}

1. Open the **`⋯`** menu of the worktree in the left sidebar, and choose **Delete Worktree…**.
2. Read what the dialog shows: the uncommitted changes, the commits that are not pushed, and the tabs that close.
3. Click **Delete Worktree**, and click it again to confirm.

LeapMux closes the tabs of the worktree, and then deletes the folder and its branch.

### When the worktree has uncommitted changes

LeapMux does not delete uncommitted work without your confirmation. It asks for the same confirmation when the worktree holds a submodule or another Git repository, and when it could not check all files.

{{< screenshot src="delete-branch-dialog" alt="Delete worktree dialog with uncommitted changes, a warning that force delete is required, a checkbox to confirm it, and the buttons Cancel, Commit and Push, Close Tabs, Keep Worktree, and Force Delete Worktree" caption="LeapMux deletes uncommitted work only after you select the checkbox." >}}

Choose one of these:

- **Commit and Push** saves the work. You can then delete the worktree without force.
- **Close Tabs, Keep Worktree** closes the tabs and keeps the folder.
- **Force Delete Worktree** deletes the folder with all that is in it. Before you click it, select **Force delete worktree and discard uncommitted or uninspected contents**. You cannot undo this.

## Clean up old worktrees

{{< tip-of-the-day >}}
Run `leapmux worktree list` in a terminal tab to find the worktrees that you forgot, and `leapmux worktree remove` to delete one.
{{< /tip-of-the-day >}}

LeapMux does not delete old worktrees by itself. A worktree stays on disk after you close its tabs with **Close Anyway**, and after you delete its workspace. The sidebar shows only the worktrees that have a tab or a pin.

To delete one old worktree in the app:

1. Click **New terminal**, and choose the folder of the repository.
2. Click the button that shows the branch and the Git mode, and choose **Use Existing Worktree**.
3. Choose the worktree in the list, and click **Open Terminal**.
4. Close the tab, and click **Delete Worktree** in the dialog twice.

To check and delete several worktrees, use the commands. Open a terminal tab in the repository, and list its worktrees:

```sh
leapmux worktree list
```

Then check a worktree, and remove it. Replace the example path with a path from the list:

```sh
leapmux worktree inspect ~/code/shop-worktrees/fix-login
leapmux worktree remove ~/code/shop-worktrees/fix-login
```

`inspect` shows the uncommitted changes and the commits that are not pushed. `remove` deletes the folder and its branch. It refuses, and changes nothing, in these cases:

- A tab uses the worktree. A tab of an archived workspace also counts.
- The worktree has uncommitted changes.
- The branch is not merged into its upstream branch. If it has no upstream branch, `remove` compares it with the branch of the main checkout. A branch that you merged as a squash commit can look as if it is not merged.

Add `--keep-branch` to delete only the folder. Add `--force` to delete the worktree and its branch, together with all work in them. See [`leapmux worktree remove`](/docs/reference/commands/git-and-files/#leapmux-worktree-remove).

## If something goes wrong

### LeapMux cannot delete the worktree

The dialog shows the reason. A forced deletion does not help in these cases:

| Reason | What to do |
| --- | --- |
| The worktree is locked. | Run `git worktree unlock <path>`. |
| It contains another worktree. | Delete the inner worktree first. |
| An agent uses it as an additional folder. | Close that agent. |
| It has no branch (detached HEAD). | Choose **Switch to Branch…** first. |
| LeapMux does not track it. | Open a terminal in its top folder, and try again. |

### The worktree is still there after the deletion

LeapMux checks the worktree again after the tabs close. If an agent made a commit or changed a file in the meantime, LeapMux keeps the worktree and shows the reason. Follow [Clean up old worktrees](#clean-up-old-worktrees).

### The connection failed during a push or a deletion

LeapMux cannot know if Git completed the work. Look at the remote branch or at the folder before you try again.

## Related

- [Worktrees and Branches](/docs/workspace/worktrees-and-branches/): create a worktree, and commit and push the work.
- [Archive or delete a workspace](/docs/workspace/workspaces/#archive-or-delete-a-workspace): what a workspace keeps on the disk.
- [Git and file commands](/docs/reference/commands/git-and-files/): inspect and remove worktrees from a script.
