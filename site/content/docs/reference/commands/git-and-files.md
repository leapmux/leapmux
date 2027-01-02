---
title: "Git & Files"
description: "Reference for leapmux git, worktree, and file commands."
type: docs
weight: 6
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

The commands on this page also take the [flags of every command](/docs/reference/commands/#flags-of-every-command). [Use the Command Line](/docs/cli/cli-guide/) explains how to sign in, select a target, and read the output.

## `leapmux git`

Read and change the git state of a directory on a Worker.

### `leapmux git status`

Show the branch and the changed files of a working tree.

_Does not support `-q` / `--quiet`._

```text
leapmux git status [flags]
```

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git status
leapmux git status --dir '~/src/app' --worker name:build-box
```

### `leapmux git read`

Print a file as the last commit, the index, or the merge base holds it. The path is the file's absolute path on the Worker; the Worker finds its repository.

The merge base is the last commit that the branch and its base branch share. It holds the file as it was before the changes of the branch.

_Aliases: `cat` · Does not support `-q` / `--quiet`._

```text
leapmux git read <path> [flags]
```

| Flag | Description |
|---|---|
| `--ref string` | the version to read (one of: head, staged, merge_base; default: head) |

_Common: `--base`, `--limit`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git read ~/src/app/main.go
leapmux git read ~/src/app/main.go --ref staged
leapmux git read ~/src/app/main.go --ref merge_base --base release/1.4
```

### `leapmux git checkout`

Check out a branch.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux git checkout <branch> [flags]
```

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git checkout main

# Check out a remote branch.
leapmux git checkout origin/feature
```

### `leapmux git branch`

List, create, inspect and delete branches.

#### `leapmux git branch list`

List the branches of a repository.

_Aliases: `ls`._

```text
leapmux git branch list [flags]
```

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git branch list
```

#### `leapmux git branch create`

Create a branch and check it out.

_Aliases: `new` · Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux git branch create <name> [flags]
```

| Flag | Description |
|---|---|
| `--base string` | the branch to start from (default: the current branch) |

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git branch create fix-login --base main
```

#### `leapmux git branch delete`

Delete a local branch.

The command refuses to delete a branch with commits that no other local branch, no tag, and no remote-tracking ref holds. It also refuses when the Worker cannot count these commits. A squash merge makes a new commit, so it does not save the commits of the branch. `--force` deletes such a branch, and its commits are lost.

The result gives the commit ID that the branch had, and the command that restores the branch. Git removes the commits some time after the deletion.

When you delete the current branch, the Worker first checks out the branch that `--switch-to` gives, or else main or master.

_Aliases: `rm` · Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux git branch delete <name> [flags]
```

| Flag | Description |
|---|---|
| `--switch-to string` | the branch to check out before deleting the current branch (default: keep HEAD if deleting another branch, else main/master) |
| `--force` | delete the branch also when this loses commits that no other ref holds |

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git branch delete fix-login

# Delete the current branch and switch to develop.
leapmux git branch delete fix-login --switch-to develop

# Delete a branch after a squash merge.
leapmux git branch delete fix-login --force
```

#### `leapmux git branch inspect`

Check whether the current branch or worktree has uncommitted or unpushed work before deletion.

unpushed_commits compares the branch with its remote. lost_commits counts the commits that the deletion loses, because no other local branch, no tag, and no remote-tracking ref holds them. This count needs no remote. The deletion needs `--force` when lost_commits has a value, or when commit_loss_reason says that the Worker could not count the commits.

_Does not support `-q` / `--quiet`._

```text
leapmux git branch inspect [flags]
```

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git branch inspect
```

### `leapmux git push`

Push the current branch. When the working tree has changes, the Worker first commits all of them, new files included, with the message "WIP". To choose the message yourself, run `leapmux git commit` first.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux git push [flags]
```

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git push
```

### `leapmux git diff`

Show the unstaged changes of a working tree. `--staged` shows the staged changes.

`--base` shows every change of the branch, committed or not. It compares with the merge base, which is the last commit that the branch and the base share. So a commit that only the base has does not appear as a change that the branch undoes. `--exact-base` compares with the base itself.

_Does not support `-q` / `--quiet`._

```text
leapmux git diff [path]... [flags]
```

| Flag | Description |
|---|---|
| `--staged` | show staged changes (`--cached`) |
| `--base string` | compare with the merge base of the branch and this ref (such as main or HEAD~1) |
| `--exact-base` | compare with `--base` itself, not with the merge base |

_Common: `--dir`, `--worker`, `--limit` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git diff
leapmux git diff --staged
leapmux git diff --base main backend/cmd/leapmux
```

### `leapmux git review`

Review the changes of a branch, and send comments to an agent.

#### `leapmux git review status`

List every file that differs between the branch and its base: committed changes, uncommitted changes, and untracked files. The column VIEWED says "viewed" for a file that you marked and that did not change after it, "changed" for a file that changed after the mark, and "no" for every other file.

The unreviewed lines are the added and deleted lines of the files that are not viewed.

_Does not support `-q` / `--quiet`._

```text
leapmux git review status [flags]
```

_Common: `--dir`, `--worker`, `--base` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git review status
leapmux git review status --base release/1.4
```

#### `leapmux git review mark`

Mark changed files as viewed. A mark holds for the content that the file has now: after the next change, "git review status" shows the file as "changed", and "git review diff" shows what changed.

_Mutates state._

```text
leapmux git review mark <path>... [flags]
```

| Argument | Description |
|---|---|
| `<path>...` | The file's path on the Worker: absolute, or relative to `--dir`. |

_Common: `--dir`, `--worker`, `--base` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git review mark src/login.ts src/session.ts
```

#### `leapmux git review unmark`

Remove the viewed mark of files.

_Mutates state._

```text
leapmux git review unmark <path>... [flags]
```

| Argument | Description |
|---|---|
| `<path>...` | The file's path on the Worker: absolute, or relative to `--dir`. |

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git review unmark src/login.ts
```

#### `leapmux git review diff`

Show what changed in files after you viewed them.

_Does not support `-q` / `--quiet`._

```text
leapmux git review diff [path]... [flags]
```

| Argument | Description |
|---|---|
| `[path]...` | The file's path on the Worker: absolute, or relative to `--dir`. Without a path, the command takes each viewed file that changed. |

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git review diff
leapmux git review diff src/login.ts
```

#### `leapmux git review comment`

Write, list and delete the review comments that you did not send yet.

##### `leapmux git review comment create`

Write a comment on lines of a file, to send it later.

_Aliases: `new` · Mutates state._

```text
leapmux git review comment create <location> <text> [flags]
```

| Argument | Description |
|---|---|
| `<location>` | The lines: "&lt;path&gt;:&lt;line&gt;" or "&lt;path&gt;:&lt;line&gt;-&lt;line&gt;". The path is absolute on the Worker, or relative to `--dir`. |
| `<text>` | The comment, or "-" to read standard input. |

| Flag | Description |
|---|---|
| `--side string` | the version that has these lines: the working file ("new") or the merge base ("old") (one of: old, new; default: new) |

_Common: `--dir`, `--worker`, `--base` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git review comment create src/login.ts:42-44 "Check the state parameter first."

# Comment on a line that the branch deleted.
leapmux git review comment create src/login.ts:17 "Why is this gone?" --side old
```

##### `leapmux git review comment list`

List the comments that you did not send yet.

_Aliases: `ls`._

```text
leapmux git review comment list [flags]
```

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git review comment list
```

##### `leapmux git review comment delete`

Delete comments that you did not send yet.

_Aliases: `rm` · Mutates state._

```text
leapmux git review comment delete <comment>... [flags]
```

| Argument | Description |
|---|---|
| `<comment>...` | The comment's id, as "git review comment list" prints it, or a unique prefix of it. |

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git review comment delete 7Hq2mXc9
```

#### `leapmux git review send`

Send every comment that you wrote on the branch to an agent, in one message, and then delete the comments. The agent reads the message during its present turn when its provider allows that, and after the turn otherwise.

_Mutates state._

```text
leapmux git review send <agent> [flags]
```

| Argument | Description |
|---|---|
| `<agent>` | An agent id, a unique prefix of 4 or more characters of one, "id:&lt;id&gt;" for an id or id prefix, "title:&lt;title&gt;" or a bare case-insensitive title, "parent" for the calling agent's parent, or "self" for the agent tab that runs this command. |

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git review send 87a19d5f
```

### `leapmux git log`

Show recent commits of a repository.

```text
leapmux git log [flags]
```

| Flag | Description |
|---|---|
| `-n, --limit int` | maximum number of commits to show (max 200) (default: 20) |
| `--ref string` | starting ref (default: HEAD) |

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git log
leapmux git log -n 10 --ref main
```

### `leapmux git commit`

Create a git commit in a working tree.

_Mutates state._

```text
leapmux git commit [flags]
```

| Flag | Description |
|---|---|
| `-m, --message string` | commit message (required) |
| `-a, --all` | stage all modified and untracked files (git add -A) before committing |

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git commit -m "Fix timeout handling"
leapmux git commit -a -m "Checkpoint changes"
```

## `leapmux worktree`

Compare, verify and manage Git worktrees on a Worker.

Aliases: `wt`.

### `leapmux worktree list`

List the worktrees of a repository.

_Aliases: `ls`._

```text
leapmux worktree list [flags]
```

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree list
```

### `leapmux worktree get`

Use a bare path, path:&lt;path&gt;, branch:&lt;branch&gt;, or self (the default). The Worker matches the attached branch in the repository selected by `--dir`. A local tab can supply the repository directory for a branch on the same Worker. An explicit path can select its own repository. Use self to find the calling local tab's checkout.

```text
leapmux worktree get [selector] [flags]
```

| Flag | Description |
|---|---|
| `--dir string` | repository directory on the selected Worker: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree get
leapmux worktree get branch:feature/login
leapmux worktree get /path/to/worktree
```

### `leapmux worktree create`

Create a new linked git worktree on a new branch.

_Aliases: `new` · Mutates state._

```text
leapmux worktree create <branch> [flags]
```

| Flag | Description |
|---|---|
| `--dir string` | repository directory on the Worker: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |
| `--base string` | branch or commit that the new branch starts from (default: the current branch) |
| `--path string` | path of the new worktree on the Worker (default: &lt;parent&gt;/&lt;repository&gt;-worktrees/&lt;branch&gt;, beside the main checkout) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree create feat/cli-v2
leapmux worktree create feat/cli-v2 --base main --path ~/wt/cli-v2
```

### `leapmux worktree remove`

Remove a linked worktree, and delete the local branch that it had checked out. `--keep-branch` keeps the branch.

The command refuses to lose work, and then changes nothing:

- Commits that no other local branch, no tag, and no remote-tracking ref holds. A squash merge makes a new commit, so it does not save the commits of the branch. The rule also holds for a worktree with a detached HEAD. `--keep-branch` does not help there, because no branch holds the commits.
- Uncommitted changes, an initialized submodule, a nested Git checkout, or a Git filter that the Worker could not inspect.

`--force` removes the worktree and its branch also in these cases, and this work is lost. A locked worktree needs "git worktree unlock" first, also with `--force`.

The result gives the commit ID that the branch or the detached HEAD had, and the command that restores it. Git removes the commits some time after the deletion.

_Aliases: `rm`, `delete` · Mutates state._

```text
leapmux worktree remove <path> [flags]
```

| Flag | Description |
|---|---|
| `--force` | remove the worktree and its branch also when this loses uncommitted changes, or commits that no other ref holds |
| `--keep-branch` | keep the local branch that the worktree had checked out |
| `--dir string` | repository directory when resolving a branch:&lt;branch&gt; selector: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree remove ~/wt/cli-v2
leapmux worktree remove ~/wt/cli-v2 --force
leapmux worktree remove ~/wt/cli-v2 --keep-branch
```

### `leapmux worktree inspect`

Check whether a worktree is locked, dirty, or has unpushed commits before removal.

unpushed_commits compares the branch with its remote. lost_commits counts the commits that the deletion loses, because no other local branch, no tag, and no remote-tracking ref holds them. This count needs no remote. The deletion needs `--force` when lost_commits has a value, or when commit_loss_reason says that the Worker could not count the commits.

_Does not support `-q` / `--quiet`._

```text
leapmux worktree inspect [path] [flags]
```

| Flag | Description |
|---|---|
| `--verbose` | show processes, TCP listeners and GitHub pull request checks |

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree inspect
leapmux worktree inspect ~/wt/cli-v2
```

### `leapmux worktree overlap`

Find the files that two or more checkouts of one repository change, or check which checkouts already change a path that you plan to edit.

Select a checkout with branch:&lt;name&gt;, path:&lt;absolute path&gt;, or self. Without a selector, the command compares every checkout of the repository. The default base is origin/HEAD.

`--follow` reports each later change until Ctrl-C. When the connection breaks, the Worker keeps no history of the changes in between. The command then prints the present state, marked as reconciled.

_Does not support `-q` / `--quiet`._

```text
leapmux worktree overlap [selector...] [flags]
```

| Flag | Description |
|---|---|
| `--dir string` | absolute path of the repository on the source Worker (default: $LEAPMUX_CONTROL_WORKING_DIR) |
| `--base string` | base commit or ref for the comparison |
| `--path string` | check a planned path or glob, relative to the top of the repository (repeatable) |
| `--check-merge` | simulate pairwise merges of tracked changes |
| `-f, --follow` | report meaningful changes until interrupted |
| `--fail-on string` | exit 1 on a finding (one of: overlap, conflict) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree overlap --base main --path 'src/**'
leapmux worktree overlap branch:api branch:cli --check-merge --follow
```

### `leapmux worktree preview`

Merge the selected checkouts in the order of the arguments, and save the result as a snapshot on the Worker. The command changes no branch, no index, and no file of the checkouts. When a merge conflicts, it saves no snapshot and shows the checkout that conflicts.

A checkout with uncommitted changes needs a decision. `--committed` leaves the changes out. `--working` includes the changes of tracked files, and `--include-untracked` adds one new file.

Test a snapshot with `leapmux worktree verify --snapshot <snapshot>`. The Worker keeps a snapshot for 24 hours.

_Mutates state._

```text
leapmux worktree preview <selector>... [flags]
```

| Flag | Description |
|---|---|
| `--dir string` | absolute path of the repository on the source Worker (default: $LEAPMUX_CONTROL_WORKING_DIR) |
| `--base string` | base commit or ref for the comparison |
| `--working` | include the uncommitted changes of tracked files, and the new files that are staged |
| `--committed` | use the last commit of each checkout, and leave uncommitted changes out |
| `--include-untracked string` | with `--working`, also include this new file, which is neither staged nor committed; give its path from the top of the repository (repeatable) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree preview --base main branch:api branch:cli
```

### `leapmux worktree verify`

Run a command in a temporary checkout of a snapshot, which holds the combined changes of several checkouts.

Give a saved snapshot with `--snapshot`. Or give `--base` and the checkouts in their merge order, and the command saves a snapshot first.

The command runs on the Worker that holds the snapshot. To run it on another Worker, pass `--on` once for each Worker, with `--allow-transfer`, which sends the snapshot to them. `--dry-run` checks the access to each Worker and shows what it would send.

The temporary checkout is no sandbox: run only programs that you trust.

Ctrl-C ends the output, and the run continues. `leapmux worktree status <run>` shows it again. A second command with the same request ID and the same inputs prints the first run and starts nothing.

Every Worker must accept the start within 15 minutes, which includes the transfer and the checkout. The CLI sends the snapshot in requests of at most 64 KiB, one after the other, so a large snapshot needs a fast connection.

_Mutates state._

```text
leapmux worktree verify [selector...] [flags] -- <program> [arg...]
```

**Source**

| Flag | Description |
|---|---|
| `--dir string` | absolute path of the repository on the source Worker (default: $LEAPMUX_CONTROL_WORKING_DIR) |
| `--base string` | base commit or ref for the comparison |
| `--working` | include the uncommitted changes of tracked files, and the new files that are staged |
| `--committed` | use the last commit of each checkout, and leave uncommitted changes out |
| `--include-untracked string` | with `--working`, also include this new file, which is neither staged nor committed; give its path from the top of the repository (repeatable) |
| `--snapshot string` | saved snapshot ID |
| `--require-current` | fail when a source checkout changed after the snapshot, before or after the run |

**Execution**

| Flag | Description |
|---|---|
| `--request-id string` | an id of your choice that makes a retry safe: a second run with the same id and the same arguments creates nothing new |
| `--on string` | run the command on this Worker, in place of the source Worker (repeatable) |
| `--allow-transfer` | allow the command to send the whole snapshot to the Workers of `--on` |
| `--detach` | return the run ID after submission |
| `--dry-run` | check target access and show what would transfer without running the command |
| `--timeout duration` | stop the command on each Worker after this long, at most 24h; 0 uses 24h (default: 0s) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree verify --base main branch:api branch:cli -- npm test
```

### `leapmux worktree status`

Show a snapshot, or a verification run with the result of each Worker.

The result also states whether the source checkouts still match the snapshot, and whether each Worker cleaned up. On Unix, a cleanup covers the temporary checkout, the command, and its observed descendants. A child process that detached itself can continue to run. When a cleanup is unconfirmed, inspect the Worker before you run the command again. `leapmux worktree forget` refuses such a run.

_Does not support `-q` / `--quiet`._

```text
leapmux worktree status <id> [flags]
```

| Flag | Description |
|---|---|
| `--files` | show the full snapshot manifest |
| `--logs` | include retained command output |
| `--on string` | show output for this execution Worker |
| `-f, --follow` | wait for completion and return the run verdict |
| `--timeout duration` | limit the wait without cancelling execution (default: 0s) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree status r_ABCDEFGH --follow --logs
```

### `leapmux worktree cancel`

Stop a verification run on all its Workers.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux worktree cancel <id> [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree cancel r_ABCDEFGH
```

### `leapmux worktree forget`

Remove an inactive snapshot or run and its retained data.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux worktree forget <id> [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree forget r_ABCDEFGH
```

## `leapmux file`

List, read, search, glob, and open files on a Worker.

### `leapmux file list`

List a directory (default: the working directory of this tab).

_Aliases: `ls`._

```text
leapmux file list [path] [flags]
```

| Flag | Description |
|---|---|
| `--max-depth int` | merge a chain of directories that each hold one directory, up to this depth |
| `--dirs-only` | list only directories |
| `--from-root string` | also list every directory from this ancestor down to &lt;path&gt; |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux file list
leapmux file list ~/src/app

# List only the directories, and every directory from the home directory down.
leapmux file list ~/src/app --dirs-only --from-root ~
```

### `leapmux file read`

Print a file.

_Aliases: `cat` · Does not support `-q` / `--quiet`._

```text
leapmux file read <path> [flags]
```

| Flag | Description |
|---|---|
| `--offset int` | the byte to start at |

_Common: `--limit`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux file read ~/src/app/go.mod

# Read 4 KiB from byte 1024.
leapmux file read ~/src/app/log.txt --offset 1024 --limit 4096
```

### `leapmux file stat`

Show a file's size, time and permissions.

```text
leapmux file stat <path> [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux file stat ~/src/app/go.mod
```

### `leapmux file roots`

List the filesystem roots of a Worker.

```text
leapmux file roots [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux file roots
```

### `leapmux file open`

Open a file in a new tab.

_Mutates state._

```text
leapmux file open <path> [flags]
```

**Display**

| Flag | Description |
|---|---|
| `--display-mode string` | how a document shows at first (one of: render, source, split) |
| `--view-mode string` | which version of the file shows at first (one of: working, head, staged, unified_diff, split_diff, merge_base) |
| `--diff-base string` | which versions a diff view compares at first (one of: head_vs_working, head_vs_staged, merge_base_vs_working, merge_base_vs_head) |

**Git &amp; Directory**

| Flag | Description |
|---|---|
| `--dir string` | the git context of the tab; outside a LeapMux tab, the directory of the file: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |

**Placement**

| Flag | Description |
|---|---|
| `--workspace string` | workspace of the new tab (default: the workspace of this tab); the tab lands on its first tile unless `--tile` says otherwise |
| `--tile string` | tile of the new tab (default: the tile of this tab) |
| `--first` | put the new tab first in manual workspace order. Pinned tabs stay first |
| `--last` | put the new tab last in manual workspace order. Pinned tabs stay first |
| `--before string` | put the new tab before this tab in manual workspace order. Pinned tabs stay first |
| `--after string` | put the new tab after this tab in manual workspace order. Pinned tabs stay first |
| `--child` | open under the tab that ran the command |
| `--parent string` | open under this tab |
| `--top-level` | open without a parent tab |
| `--attention string` | notification policy for the new tab (default: delegated with `--child` or `--parent`, normal otherwise) (one of: normal, delegated, muted) |
| `--focus` | show the new tab in the open LeapMux windows (default: on in an interactive terminal, off in an agent tab, in CI, and in a script; $LEAPMUX_FOCUS_NEW overrides this) |
| `--no-focus` | keep the new tab in the background |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux file open ~/src/app/README.md

# Open a file as a unified diff.
leapmux file open ~/src/app/main.go --view-mode unified_diff

# Compare the last commit with the staged copy.
leapmux file open ~/src/app/main.go --view-mode unified_diff --diff-base head_vs_staged
```

### `leapmux file set`

Change a file tab's display mode, view mode, or diff base.

_Mutates state._

```text
leapmux file set <tab> [flags]
```

| Argument | Description |
|---|---|
| `<tab>` | A tab id, a unique prefix of 4 or more characters of one, "id:&lt;id&gt;" for an id or id prefix, "title:&lt;title&gt;" or a bare case-insensitive title, "parent" for the calling agent's parent, or "self" for the tab that runs this command. |

| Flag | Description |
|---|---|
| `--display-mode string` | how the document renders (one of: render, source, split) |
| `--view-mode string` | which version or diff view of the file shows (one of: working, head, staged, unified_diff, split_diff, merge_base) |
| `--diff-base string` | which versions a diff view compares (one of: head_vs_working, head_vs_staged, merge_base_vs_working, merge_base_vs_head) |
| `--workspace string` | narrow target lookup to this workspace (an id, a prefix, "title:&lt;title&gt;" or "self") |

```sh
leapmux file set 11aa22bb --view-mode unified_diff --diff-base head_vs_staged
leapmux file set 11aa22bb --display-mode split
```

### `leapmux file put`

Copy a file or a directory from this machine to a Worker.

Select the Worker with `--worker` or `--ssh`. The remote path is an absolute path, and it is the exact destination or source: a trailing slash adds no directory. Use "-" as the local path to read from or write to a pipe.

A directory needs `--recursive` and a destination that does not exist. The command refuses links and special files.

`--overwrite` replaces an existing file. The command makes a final check of the destination and then replaces it. An entry that another program puts there after the final check is lost. The command never follows a symbolic link.

One transfer holds at most 2 GiB and 100,000 entries. Transfers that take more than a few seconds report progress on stderr unless `--quiet` is set.

_Mutates state._

```text
leapmux file put <local> <remote> [flags]
```

| Flag | Description |
|---|---|
| `--worker string` | the Worker to transfer with, required without `--ssh`: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" |
| `-r, --recursive` | copy a directory including nested files |
| `--overwrite` | allow replacement at the destination if the final check finds a regular file |
| `--mkdir` | create missing parent directories |
| `--dry-run` | check both paths without publishing files |

```sh
leapmux file put --worker name:build ./input /srv/input
```

### `leapmux file get`

Copy a file or a directory from a Worker to this machine.

Select the Worker with `--worker` or `--ssh`. The remote path is an absolute path, and it is the exact destination or source: a trailing slash adds no directory. Use "-" as the local path to read from or write to a pipe.

A directory needs `--recursive` and a destination that does not exist. The command refuses links and special files.

`--overwrite` replaces an existing file. The command makes a final check of the destination and then replaces it. An entry that another program puts there after the final check is lost. The command never follows a symbolic link.

One transfer holds at most 2 GiB and 100,000 entries. Transfers that take more than a few seconds report progress on stderr unless `--quiet` is set.

_Mutates state._

```text
leapmux file get <remote> <local> [flags]
```

| Flag | Description |
|---|---|
| `--worker string` | the Worker to transfer with, required without `--ssh`: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" |
| `-r, --recursive` | copy a directory including nested files |
| `--overwrite` | allow replacement at the destination if the final check finds a regular file |
| `--mkdir` | create missing parent directories |
| `--dry-run` | check both paths without publishing files |

```sh
leapmux file get --worker name:build /srv/result ./result
```

### `leapmux file search`

Search text files under [path] (default: the working directory of this tab) directly on the Worker over E2EE. Respects .gitignore by default and skips binary files automatically.

_Aliases: `grep`._

```text
leapmux file search <pattern> [path] [flags]
```

**Scope**

| Flag | Description |
|---|---|
| `--glob string` | restrict matches to paths matching this glob (such as "**/*.go") |
| `--no-ignore` | do not skip files excluded by .gitignore |
| `--hidden` | search hidden dotfiles and dot-directories |

**Match**

| Flag | Description |
|---|---|
| `--regex` | treat &lt;pattern&gt; as an RE2 regular expression |
| `-i, --ignore-case` | match case-insensitively |
| `--exhaustive` | bypass scan limits for thorough search |
| `-n, --limit int` | maximum number of matching lines to return (max 1000) (default: 100) |

**Output**

| Flag | Description |
|---|---|
| `-C, --context int` | number of surrounding context lines to include |
| `-l, --files-with-matches` | print only matching file paths |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux file search "NewLeaf" /path/to/repo/backend/internal/cli
leapmux file search "TODO|FIXME" --regex --glob "**/*.go" -i
```

### `leapmux file glob`

List relative file paths under [path] (default: the working directory of this tab) matching &lt;pattern&gt; (supports *, ?, [...], and ** multi-directory globs).

_Aliases: `find`._

```text
leapmux file glob <pattern> [path] [flags]
```

| Flag | Description |
|---|---|
| `-n, --limit int` | maximum number of paths to return (max 2000) (default: 200) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux file glob "**/*.go"
leapmux file glob "*.proto" /path/to/repo/proto/leapmux/v1
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `--dir string` | a directory inside the git working tree: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |
| `--worker string` | Worker: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" (default: $LEAPMUX_CONTROL_WORKER_ID) |
| `--base string` | the base branch (default: the default branch of origin, else main or master) |
| `--limit int` | the most bytes to read (0 reads the default of 1024 KiB) |
