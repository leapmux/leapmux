---
title: "Worktrees & Branches"
description: "Run multiple coding agents on one repository without conflicts using git worktrees: choose a branch or worktree, switch or delete branches, push changes, and protect uncommitted work."
type: docs
weight: 5
---

LeapMux is designed to run multiple coding agents on the same repository at the same time. **Git worktrees keep their work isolated**: each agent or terminal can run in its own linked worktree on its own branch with a separate working copy. This chapter covers creating and switching branches or worktrees, deleting them safely, pushing work, and how LeapMux guards against losing uncommitted changes when you close tabs.

For tab contents, see [Coding Agents](/docs/using/coding-agents/) and [Terminals](/docs/using/terminals/). For live git status and inline diffs, see [File Browser](/docs/using/file-browser/).

## Why per-agent worktrees matter

{{< tip-of-the-day >}}
Run parallel agents on one repo in separate linked worktrees (Create new worktree under Git options) so edits never collide.
{{< /tip-of-the-day >}}

A single git checkout has one working directory and one active branch. Two agents sharing it overwrite each other's files, share the same staging index, and disrupt each other whenever one switches branches.

A **linked worktree** attaches a second working directory to the same repository on a separate branch, giving each agent:

- An isolated working copy where file edits stay separate.
- An independent branch for commits and tests.
- Clean teardown when the task finishes, leaving your main checkout untouched.

Worktrees are optional: you can still choose **Use current state** to work directly in your main checkout for quick tasks.

## The Repository → Branch sidebar tree

{{< tip-of-the-day >}}
Use a checkout’s `⋯` menu in the sidebar to switch branches, open a worktree, or launch tabs in that directory.
{{< /tip-of-the-day >}}

{{< screenshot src="sidebar-branch-tree" alt="Workspace sidebar with separate repository and branch labels for each checkout" caption="Each checkout has its own row, including linked worktrees." >}}

A row represents one checkout on one Worker. It identifies the repository and branch together. Two clones of the same repository stay distinct. A detached HEAD shows a short commit ID. A pin follows the checkout when you switch branches. Replacing the directory requires a new pin.

### The branch context menu

{{< screenshot src="branch-context-menu" alt="LeapMux branch context menu in the left sidebar showing Switch to branch, Create new branch, Create new worktree, Delete worktree, and the quick-launch Agents, Terminals, and Browser sections" caption="A branch group's context menu manages branch and worktree actions and launches new agents, terminals, or browser tabs directly in that checkout." >}}

Open a branch group's **`⋯`** menu (or right-click it, or click the branch chip in the agent composer status bar) to act on that checkout:

| Item | What it does |
| --- | --- |
| **Switch to branch...** | Opens the **Change branch** dialog in switch mode. |
| **Create new branch...** | Opens **Change branch** in create-branch mode. |
| **Create new worktree...** | Opens **Change branch** in create-worktree mode. |
| **Delete worktree...** / **Delete branch...** | Opens the delete dialog (labeled **Delete worktree...** for linked worktrees and **Delete branch...** for main-checkout branches). |
| **Agents** / **Terminals** | Quick-launches a provider or shell directly in that checkout, or opens the **Agent launcher** / **Terminal launcher** pre-filled with that branch's Worker and directory. |
| **Browser** | Opens the [Browser launcher](/docs/using/browser/) for the checkout's Worker. |

All branch actions run on the Worker hosting that repository and are disabled while that Worker is offline. **`(no branch)`** rows and rows inside an archived workspace have no branch menu. On a detached-HEAD row, use **Switch to branch...** or **Create new branch...** to attach to a named branch before deleting.

## Choosing a branch or worktree when opening a tab

{{< tip-of-the-day >}}
Create new worktree branches from committed state only (leaving uncommitted edits behind) in `<repo>-worktrees/<branch>`.
{{< /tip-of-the-day >}}

{{< screenshot src="launcher-git-options" alt="Git mode dropdown open from the Agent launcher context bar showing Use current state, Switch to branch, Create new branch, Create new worktree, and Use existing worktree" caption="Open the Git chip in the launcher context bar to pick any of the five Git modes for the primary checkout." >}}

The Agent and Terminal launchers offer five Git modes for the primary checkout. Additional folders keep their current branches. Each agent appears once under its primary location.

| Mode | What it does | Fields |
| --- | --- | --- |
| **Use current state** | Opens in the existing directory and current branch (default). | Shows current branch |
| **Switch to branch** | Checks out an existing local or remote branch in place. | Branch selector (**Local** and **Remote** groups) |
| **Create new branch** | Creates and checks out a new branch in place, keeping any uncommitted files. | **Branch Name**, **Base Branch** |
| **Create new worktree** | Creates a linked worktree on a new branch from committed state only. | **Branch Name**, **Base Branch**, **Worktree path:** preview |
| **Use existing worktree** | Attaches the new tab to an existing linked worktree (`<branch> — <path>`). | Linked worktree selector |

### Naming and worktree paths

{{< tip-of-the-day >}}
Click Generate random name for a quick branch slug, or pick Use existing worktree to attach to a linked worktree.
{{< /tip-of-the-day >}}

- **Branch Name** — enter any valid git branch name, or click **Generate random name** for a three-word slug (such as `brave-amber-otter`). LeapMux validates branch names against standard git ref rules and rejects names already in use.
- **Base Branch** — defaults to the current branch; leaving it empty starts from current `HEAD` (useful on a detached or unborn `HEAD`).
- **Worktree path** — LeapMux places every managed linked worktree in a sibling directory beside the main repository:

```text
<repo-parent>/<repo-dirname>-worktrees/<branch>
```

```mermaid
flowchart TD
  Parent["~/code/"] --> Main["leapmux/ (main checkout)"]
  Parent --> Sibling["leapmux-worktrees/"]
  Sibling --> Fix["fix-login/ (linked worktree)"]
  Sibling --> Search["add-search/ (linked worktree)"]
```

If that directory already exists on disk, the Worker refuses creation. **Create new worktree** starts cleanly from the base branch's committed state — uncommitted edits stay in the source checkout. **Use existing worktree** lists linked worktrees only, preventing accidental adoption of the main repository checkout.

## Changing the branch on a tab

{{< tip-of-the-day >}}
Switching or creating a branch updates existing tabs in place, while Create new worktree opens a separate new tab.
{{< /tip-of-the-day >}}

Check the Worker and checkout path before changing a branch. A pinned checkout keeps its pin when you change branches. If the Worker can no longer verify the checkout, select it again before making changes.
{{< screenshot src="change-branch-dialog" alt="LeapMux Change branch dialog with Create new worktree selected, showing uncommitted changes warning, Branch Name, Base Branch, Worktree path preview, and Open as Agent or Terminal toggle" caption="The Change branch dialog switches branches in place or opens a new agent or terminal tab in a fresh linked worktree." >}}

Choose **Switch to branch...**, **Create new branch...**, or **Create new worktree...** from a branch's **`⋯`** menu (or the composer branch chip) to open **Change branch**.

| Mode | Effect on Apply |
| --- | --- |
| **Switch to branch** | Checks out the selected branch in place and relabels every tab in that group. Existing agents and terminals keep running and read the new branch's files immediately. |
| **Create new branch** | Creates and checks out the new branch in place, carrying uncommitted files and relabeling tabs. |
| **Create new worktree** | Creates a new linked worktree and opens a **new tab** in it (leaving existing tabs untouched). Choose **Open as** (**Agent** or **Terminal**) and pick a provider or shell. |

Switching branches with uncommitted changes can fail or overwrite files; commit or push changes first when the dialog warns of a dirty working tree.

## Branch status indicators and pushing

{{< tip-of-the-day >}}
Use Commit and Push in the Close last tab or Delete dialog to save a quick `WIP` checkpoint commit to `origin`.
{{< /tip-of-the-day >}}

To push, use a live tab you own whose working directory is the checkout or one of its subdirectories. On a pin-only row, choose **New tab here**, select **Terminal**, keep **Use current state** and click **Open Terminal**. Reopen the checkout's menu. Only the tab's working directory qualifies for Push.
Both the **Delete** dialog and the **Close last tab** dialog display a shared **branch status block**:

- **Worktree branch** or **Branch** with its checkout icon and branch name.
- **Directory** showing the checkout path on the Worker (abbreviated with `~`).
- Git state shows uncommitted changes and whether commits are ahead of the upstream or absent from fetched `origin` branches. If the Worker cannot compare commits, the dialog explains why.
- Push status identifies the destination on `origin` and compares its fetched tip with the local branch. The configured upstream can point to a different ref.
- A summary of affected tabs (for example, *2 agents and 1 terminal will be stopped, 1 file will be closed.*).

Both dialogs can offer Push for an attached branch with an `origin` remote.

| Branch state | Button | What it runs |
| --- | --- | --- |
| Uncommitted changes | **Commit and Push** | Stages all changes (`git add -A`), creates a `WIP` commit, and pushes (`git push -u origin <branch>` if no upstream exists). |
| Clean tree whose fetched destination differs, is missing, or is unknown | **Push** | Pushes the branch, setting its upstream if needed. |

Pushes time out after 60 seconds. Use **Commit and Push** as a quick checkpoint before deleting a branch or closing its last tab; you can amend or squash the `WIP` commit later.

## Deleting a branch or worktree

{{< screenshot src="delete-branch-dialog" alt="LeapMux Delete worktree dialog showing branch name, checkout directory, uncommitted diff counts, affected tabs, and Cancel, Commit and Push, Close Tabs, Keep Worktree, and Force Delete Worktree buttons" caption="The Delete worktree dialog summarizes uncommitted changes, unpushed commits, and affected tabs before removal." >}}

Open a branch group's **`⋯`** menu and choose **Delete worktree...** or **Delete branch...**.

### Deleting a linked worktree

**Delete worktree** closes the worktree's tabs and their descendants. After Worker cleanup, LeapMux asks Git to remove the reviewed checkout without force. LeapMux also deletes the worktree's branch while the branch still points at the reviewed commit. Commits that no other branch or remote holds are lost, so push them first to keep them. The dialog closes once LeapMux records the tab close, and the Worker finishes the removal after that. Tabs in a different checkout can close in the same operation while their own files stay on disk.

The Worker checks the selected checkout again before Git runs. A dirty checkout, a changed branch or commit, an open tab, or a nested checkout can block removal. If the checkout changes before confirmation, review it again. If Git refuses removal after the tabs close, LeapMux reports the result for that checkout.

### Deleting a branch on a main checkout

{{< callout type="warning" >}}
Branch deletion runs `git branch -D`. Unmerged, unpushed commits on that branch are permanently lost unless you click **Push** or **Commit and Push** first.
{{< /callout >}}

For a branch in the main checkout, pick a destination under **Switch this working directory to:** before clicking **Delete branch**. The Worker checks out the target branch and force-deletes (`git branch -D`) the old branch while your tabs keep running on the new branch. If there is pushable work, **Commit and Push** (or **Push**) appears beside **Delete branch**. If only one branch exists, **Delete branch** stays disabled until you create another branch.

## Dirty-worktree protection when closing tabs

Whenever you close the **last tab** pointing at a linked worktree — or the last non-worktree tab on a branch with uncommitted changes, unpushed commits, or no remote branch — LeapMux opens the **Close last tab** dialog.

{{< screenshot src="close-last-tab-dialog" alt="LeapMux Close last tab dialog showing dirty worktree branch status, diff stats, and Cancel, Commit and Push, Force Delete Worktree, and Close Anyway buttons" caption="Closing the last tab tied to a worktree or dirty branch opens the Close last tab dialog so you can push, remove the worktree, or keep files on disk." >}}

| Button | Shown when | Effect |
| --- | --- | --- |
| **Cancel** | Always | Keeps the tab open. |
| **Commit and Push** / **Push** | Pushable work exists | Commits (if dirty) and pushes the branch before you decide whether to close or delete. |
| **Delete worktree** | Target is a linked worktree | Closes the tab and schedules the worktree and branch for removal (requires confirmation; disabled with a reason if git refuses removal). LeapMux keeps the worktree and its branch when the checkout gained a commit after the dialog read it. |
| **Close Anyway** | Always | Closes the tab and leaves the worktree and any local git changes on disk (requires confirmation). |

### Edge cases and failure recovery

- **Pinning while closing:** **Close Anyway** keeps the files on disk; select **Pin checkout in this workspace** to keep the sidebar row too. If the pin request is uncertain, choose **Retry Pin Change** or cancel the close (canceling cannot undo a pin that the Hub already accepted). Deleting a pinned checkout marks its row **Missing** until you unpin it.
- **Additional folders blocking removal:** An agent that uses the checkout as an additional folder blocks worktree removal, even with force. Close that agent or reopen it without the extra folder first.
- **Parent-tab subtree closes:** Closing a parent tab checks its full subtree across Workers, groups tabs by checkout, and shows one choice per affected last checkout (**Keep worktree** is selected by default; **Delete worktree** also deletes the checkout's branch). LeapMux reports the confirmed tab-close count and each Git operation result separately.
- **Worker disconnect during removal:** A removal can fail after the tabs close. If the Worker loses contact after starting a Git action, LeapMux reports its outcome as unknown — inspect the checkout or remote branch before retrying.

{{< callout type="info" >}}
If the tab's Worker is offline, LeapMux cannot inspect git state and closes the tab immediately without this dialog. When the Worker reconnects, it finishes retiring the tab and clears its worktree links. The checkout and its branch stay on disk.
{{< /callout >}}

## Where git commands run

{{< tip-of-the-day >}}
Git operations run non-interactively on each Worker, so configure an SSH agent or credential helper on the Worker.
{{< /tip-of-the-day >}}

All git operations run directly on the **Worker** hosting the repository and stream results over the end-to-end encrypted channel. Interactive git credential prompts are disabled so operations never hang waiting for terminal input; configure an SSH agent or git credential helper on the Worker for private remotes.

## Related chapters

- [Tabs & Layout](/docs/using/tabs-and-layout/) — closing tabs, tiles, grids, and busy-tab confirmations.
- [File Browser](/docs/using/file-browser/) — live git status colors, diff badges, and inline diffs.
- [CLI Guide](/docs/using/cli-guide/) — scripting `git`, `worktree`, and `--worktree` close flags.
- [Managing Workers](/docs/admin/managing-workers/) — connecting and choosing Workers.
