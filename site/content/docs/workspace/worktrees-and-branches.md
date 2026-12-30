---
title: "Worktrees and Branches"
description: "Give each agent its own Git worktree, prepare it for work, switch or create a branch, and commit and push the result."
type: docs
weight: 6
---

Two agents that work in the same folder overwrite each other's files. This page shows how to give each agent its own Git worktree, how to change branches, and how to push the work. When the work is done, see [Close and Delete Worktrees](/docs/workspace/close-and-delete-worktrees/).

A **worktree** is a second folder with its own copy of the files of a repository, on its own branch. All worktrees of a repository share one history, so you can merge the branches as usual. The folder that you cloned is the **main checkout**.

## Give an agent its own worktree

{{< tip-of-the-day >}}
Choose Create New Worktree in the launcher when you start a second agent on a repository, so that the agents do not change the same files.
{{< /tip-of-the-day >}}

You need a Git repository with at least one commit.

1. Click **New Agent** in the [tab bar](/docs/workspace/open-a-tab/). This opens the launcher, the form for a new tab.
2. Choose the top folder of the repository. The launcher starts with [the folder of the current tab](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab). For a subfolder, it shows no Git button.
3. Click the button that shows the branch and **Use Current State**, and choose **Create New Worktree**.
4. Keep the suggested **Branch name**, or type your own. The new branch starts from the last commit of the **Base branch**.
5. Write your message, and start the agent.

The left sidebar shows a new row with the repository and the new branch. The tab of the agent is below it.

{{< screenshot src="launcher-git-options" alt="Launcher for an agent with the Git button main, Use Current State, and its menu open, which lists the five Git modes" caption="The Git button of the launcher shows the branch and the Git mode." >}}

{{< callout type="warning" >}}
The launcher starts with **Use Current State**, which creates no worktree. Two agents that you start this way in one folder share the files, the branch, and the staged changes. This is also true for a second agent that you start from the tab of an agent in a worktree.
{{< /callout >}}

LeapMux puts the worktree beside the repository, in a folder with the ending `-worktrees`:

```text
~/code/shop/                      the main checkout
~/code/shop-worktrees/fix-login/  the worktree of the branch fix-login
```

A worktree separates files. It does not limit what an agent can do on the machine. For that, see [Permissions](/docs/agents/permissions/).

## Prepare a new worktree

{{< tip-of-the-day >}}
A new worktree has no `.env` and no `node_modules`. Ask the agent to copy the first and to install the second before it runs the tests.
{{< /tip-of-the-day >}}

A new worktree holds only the files that are in the last commit of the base branch. Your uncommitted changes are missing, and so are the files that Git ignores, such as `.env`, `node_modules`, and build output.

LeapMux does not copy these files, and it runs no setup command. Before you run the project, copy the files and install the dependencies in a terminal, or send this message to the agent first:

{{< copy-prompt label="First message to an agent in a new worktree" >}}
This folder is a new Git worktree. Copy the .env file from the main checkout, which you find with "git worktree list". Then install the dependencies of the project.
{{< /copy-prompt >}}

## The five Git modes

The launcher for an agent and the launcher for a terminal have the same Git modes:

| Mode | Where the tab opens | What happens to your uncommitted changes |
| --- | --- | --- |
| **Use Current State** | In the folder, on its current branch | The new tab sees them. |
| **Switch to Branch** | In the folder, on another branch | Git keeps them, or it refuses the switch. |
| **Create New Branch** | In the folder, on a new branch | They move to the new branch. |
| **Create New Worktree** | In a new folder, on a new branch | They stay in the old folder. |
| **Use Existing Worktree** | In a worktree that you already have | They stay in the old folder. The new tab sees the changes of that worktree. |

**Switch to Branch** and **Create New Branch** change the branch for every tab in that folder. An agent that works there continues with the files of the new branch.

If you give an agent more than one folder, the mode applies only to the first one.

## Change the branch of a checkout

You can change the branch of a folder while its tabs are open.

1. Open the **`⋯`** menu of the checkout in the left sidebar. The branch name below the message box of an agent opens the same menu.
2. Choose **Switch to Branch…**, **Create New Branch…**, or **Create New Worktree…**.
3. Choose the branch, and click **Apply**.

{{< screenshot src="branch-context-menu" alt="Menu of a checkout in the sidebar with New Tab Here, Pin Checkout, Switch to Branch, Create New Branch, Create New Worktree, Mention in Chat, Move Checkout to New Workspace, Archive Checkout Tabs, Delete Worktree, and lists of agents and shells" caption="The menu of a checkout in the left sidebar." >}}

Commit your changes before you switch to another branch. If you do not, Git either refuses the switch or moves the changes to the other branch.

**Create New Worktree…** does not change the open tabs. It opens a new agent or a new terminal in the worktree. Choose which one under **Open as**.

## Commit and push the work

{{< tip-of-the-day >}}
Commit and Push in the Close Last Tab dialog saves all changes as one commit with the message `WIP` and pushes the branch.
{{< /tip-of-the-day >}}

Ask the agent to commit, or run `git` in a terminal tab. LeapMux has no command for a pull request. Ask the agent to open one, or run a tool such as `gh` in a terminal tab.

The dialogs that close the last tab or delete a worktree have a button that saves the work first:

- **Commit and Push** adds all changes, commits them with the message `WIP`, and pushes the branch to `origin`.
- **Push** shows when there is nothing to commit. It pushes the branch to `origin`.

The dialog has none of these buttons in these cases:

- There is nothing to commit, and `origin` already has all commits of the branch.
- The repository has no remote with the name `origin`.
- No tab is open in the checkout.

Git runs on the machine of the checkout and cannot ask you for a password. For a private remote, set up an SSH agent or a Git credential helper there. LeapMux stops a push that takes longer than 60 seconds. Run `git push` in a terminal tab for a large push or a slow remote.

## Delete a branch of the main checkout

When you delete the branch of the main checkout, the folder stays and changes to another branch. Your tabs stay open and continue on that branch.

1. Open the **`⋯`** menu of the main checkout in the left sidebar, and choose **Delete Branch…**.
2. Under **Switch this working directory to:**, choose the branch that the folder uses next.
3. Click **Delete Branch**, and click it again to confirm.

The deletion can lose commits that no other local branch, no tag, and no remote-tracking branch holds. The dialog then shows how many, and the button says **Force Delete Branch**. Push the branch first, or select the checkbox to delete these commits. To restore the branch later, see [Get a deleted branch back](/docs/workspace/close-and-delete-worktrees/#get-a-deleted-branch-back).

## If LeapMux cannot create the worktree

- **The path exists:** A folder with that name is already there. Choose another branch name, or choose **Use Existing Worktree**.
- **The branch exists:** Choose another name. To use a branch that already has a worktree, choose **Use Existing Worktree**.

## Related

- [Close and Delete Worktrees](/docs/workspace/close-and-delete-worktrees/): close the last tab, delete a worktree, and find old ones.
- [Files and Diffs](/docs/workspace/files-and-diffs/): read the changes of a checkout before you commit them.
- [Run agents in parallel](/docs/guides/parallel-agents/): a complete example with one worktree for each agent.
- [Git and file commands](/docs/reference/commands/git-and-files/): create and inspect worktrees from a script.
