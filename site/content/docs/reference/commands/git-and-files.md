---
title: "Git & Files"
description: "Reference for leapmux git, worktree, and file commands."
type: docs
weight: 6
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

Every command on this page also takes the [flags of every command](/docs/reference/commands/#flags-of-every-command). See [CLI Guide](/docs/using/cli-guide/) for target selection, output formatting, and authentication.

## Common arguments and flags

These selectors and flags repeat across commands on this page.

| Selector / Flag | Description |
|---|---|
| `--dir string` | a directory inside the git working tree (default: $LEAPMUX_CONTROL_WORKING_DIR) |
| `--worker string` | worker: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" (default: $LEAPMUX_CONTROL_WORKER_ID) |
| `--limit int` | the most bytes to read (0 reads the default of 1024 KiB) |

## `leapmux git`

Read and change the git state of a directory on a worker.

### `leapmux git status`

Show the branch and the changed files of a working tree.

_Does not support `-q` / `--quiet`._

```text
leapmux git status [flags]
```

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git status
leapmux git status --dir ~/src/app --worker name:build-box
```

### `leapmux git read`

Print a file as the last commit or the index holds it. The path is the file's absolute path on the worker; the worker finds its repository.

_Aliases: `cat` · Does not support `-q` / `--quiet`._

```text
leapmux git read <path> [flags]
```

| Flag | Description |
|---|---|
| `--ref string` | the version to read (one of: head, staged; default: head) |

_Common: `--limit`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git read ~/src/app/main.go
leapmux git read ~/src/app/main.go --ref staged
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

_Mutates state · Does not support `-q` / `--quiet`._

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

Check out another branch, then delete this one.

_Aliases: `rm` · Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux git branch delete <name> [flags]
```

| Flag | Description |
|---|---|
| `--switch-to string` | the branch to check out before deleting the current branch (default: keep HEAD if deleting another branch, else main/master) |

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git branch delete fix-login

# Delete the current branch and switch to develop.
leapmux git branch delete fix-login --switch-to develop
```

#### `leapmux git branch inspect`

Check whether the current branch or worktree has uncommitted or unpushed work before deletion.

_Does not support `-q` / `--quiet`._

```text
leapmux git branch inspect [flags]
```

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git branch inspect
```

### `leapmux git push`

Push the current branch, with a work-in-progress commit when the tree has changes.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux git push [flags]
```

_Common: `--dir`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git push
```

### `leapmux git diff`

Show unstaged, staged, or base-ref git diff for a working tree.

_Does not support `-q` / `--quiet`._

```text
leapmux git diff [path]... [flags]
```

| Flag | Description |
|---|---|
| `--staged` | show staged changes (`--cached`) |
| `--base string` | diff against this base ref (such as main or HEAD~1) |

_Common: `--dir`, `--worker`, `--limit` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux git diff
leapmux git diff --staged
leapmux git diff --base main backend/cmd/leapmux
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

Use a bare path, path:&lt;path&gt;, branch:&lt;branch&gt;, or self (the default). The worker matches the attached branch in the repository selected by `--dir`. A local tab can supply the repository directory for a branch on the same worker. An explicit path can select its own repository. Use self to find the calling local tab's checkout.

```text
leapmux worktree get [selector] [flags]
```

| Flag | Description |
|---|---|
| `--dir string` | repository directory on the selected worker (default: $LEAPMUX_CONTROL_WORKING_DIR) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree get
leapmux worktree get branch:feature/login
leapmux worktree get /path/to/worktree
```

### `leapmux worktree create`

Create a new linked git worktree on a new branch.

_Mutates state._

```text
leapmux worktree create <branch> [flags]
```

| Flag | Description |
|---|---|
| `--dir string` | repository directory on the worker (default: $LEAPMUX_CONTROL_WORKING_DIR) |
| `--base string` | base branch or commit to branch from (default: current branch) |
| `--path string` | explicit filesystem path for the new worktree (default: worker managed location) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree create feat/cli-v2
leapmux worktree create feat/cli-v2 --base main --path ~/wt/cli-v2
```

### `leapmux worktree remove`

The command removes the worktree and deletes the local branch that the worktree had checked out. It deletes the branch only when the branch's commits are merged into its upstream, or into HEAD when the branch has no upstream. Otherwise it refuses, and changes nothing. `--force` removes a dirty worktree or one with initialized submodules, nested Git checkouts, or uninspected local filters, and deletes an unmerged branch. Locked worktrees still require "git worktree unlock". `--keep-branch` keeps the branch.

_Aliases: `rm`, `delete` · Mutates state._

```text
leapmux worktree remove <path> [flags]
```

| Flag | Description |
|---|---|
| `--force` | remove even if the worktree has modified or untracked files, initialized submodules, nested Git checkouts, or uninspected local filters, and delete its branch even if it is not merged |
| `--keep-branch` | keep the local branch that the worktree had checked out |
| `--dir string` | repository directory when resolving a branch:&lt;branch&gt; selector (default: $LEAPMUX_CONTROL_WORKING_DIR) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree remove ~/wt/cli-v2
leapmux worktree remove ~/wt/cli-v2 --force
leapmux worktree remove ~/wt/cli-v2 --keep-branch
```

### `leapmux worktree inspect`

Check whether a worktree is locked, dirty, or has unpushed commits before removal.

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

Use branch:&lt;name&gt;, path:&lt;absolute path&gt; or self. Omitting selectors inspects every checkout of one repository. The default base is origin/HEAD. With `--follow`, Ctrl-C ends observation. After a gap, inspect the reconciled view.

_Does not support `-q` / `--quiet`._

```text
leapmux worktree overlap [selector...] [flags]
```

| Flag | Description |
|---|---|
| `--dir string` | repository directory on the source Worker (default: $LEAPMUX_CONTROL_WORKING_DIR) |
| `--base string` | base commit or ref for the comparison |
| `--path string` | check a proposed repository-relative path or glob, repeatable (repeatable) |
| `--check-merge` | simulate pairwise merges of tracked changes |
| `-f, --follow` | report meaningful changes until interrupted |
| `--fail-on string` | exit 1 on a finding (one of: overlap, conflict) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree overlap --base main --path 'src/**'
leapmux worktree overlap branch:api branch:cli --check-merge --follow
```

### `leapmux worktree preview`

Save an ordered integration snapshot without moving any source branch.

_Mutates state._

```text
leapmux worktree preview <selector>... [flags]
```

| Flag | Description |
|---|---|
| `--dir string` | repository directory on the source Worker (default: $LEAPMUX_CONTROL_WORKING_DIR) |
| `--base string` | base commit or ref for the comparison |
| `--working` | include final tracked edits and staged additions |
| `--committed` | use committed tips and exclude local edits |
| `--include-untracked string` | include one literal new path with `--working`, repeatable (repeatable) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree preview --base main branch:api branch:cli
```

### `leapmux worktree verify`

Specify `--base` and ordered inputs for a source-only run, or `--snapshot` for a saved candidate. Each `--on` replaces the default source target. Only run trusted programs. The temporary checkout does not sandbox the command. Ctrl-C detaches the viewer. Repeating the same request ID and inputs retrieves the existing run without launching more work. Every target must accept the start request within 15 minutes of reservation. The CLI relays the pack in chunks of up to 64 KiB. Allow time for transfer and checkout on every target.

_Mutates state._

```text
leapmux worktree verify [selector...] [flags] -- <program> [arg...]
```

| Flag | Description |
|---|---|
| `--dir string` | repository directory on the source Worker (default: $LEAPMUX_CONTROL_WORKING_DIR) |
| `--base string` | base commit or ref for the comparison |
| `--working` | include final tracked edits and staged additions |
| `--committed` | use committed tips and exclude local edits |
| `--include-untracked string` | include one literal new path with `--working`, repeatable (repeatable) |
| `--request-id string` | an id of your choice that makes a retry safe: a second run with the same id and the same arguments creates nothing new |
| `--snapshot string` | saved snapshot ID |
| `--on string` | execution Worker, repeatable (repeatable) |
| `--allow-transfer` | authorize sending the full candidate to the selected Workers |
| `--require-current` | require unchanged sources before and after the run |
| `--detach` | return the run ID after submission |
| `--dry-run` | check target access and show what would transfer without running the command |
| `--timeout duration` | execution time per Worker (default and maximum 24h) (default: 0s) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worktree verify --base main branch:api branch:cli -- task lint-backend
```

### `leapmux worktree status`

Check each target and the source freshness separately. On Unix, complete cleanup covers the checkout, the command and its observed descendants. A detached child can escape observation. If cleanup is unconfirmed, inspect the Worker before retrying. LeapMux refuses to forget an unconfirmed run.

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

List, read, search, glob, and open files on a worker.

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

List the filesystem roots of a worker.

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

| Flag | Description |
|---|---|
| `--display-mode string` | how a document shows at first (one of: render, source, split) |
| `--view-mode string` | which version of the file shows at first (one of: working, head, staged, unified_diff, split_diff) |
| `--diff-base string` | base git ref or revision for diff view modes |
| `--dir string` | the git context of the tab; outside a LeapMux tab, the directory of the file (default: $LEAPMUX_CONTROL_WORKING_DIR) |
| `--workspace string` | workspace of the new tab (default: the workspace of this tab); the tab lands on its first tile unless `--tile` says otherwise |
| `--tile string` | tile of the new tab (default: the tile of this tab) |
| `--first` | put the new tab first on the destination tile |
| `--last` | put the new tab last on the destination tile (default) |
| `--before string` | put the new tab right before this tab |
| `--after string` | put the new tab right after this tab |
| `--child` | open under the tab that ran the command |
| `--parent string` | open under this tab |
| `--top-level` | open without a parent tab |
| `--focus` | reveal and focus the new tab in open LeapMux windows |
| `--no-focus` | keep the new tab in the background without focusing it |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux file open ~/src/app/README.md

# Open a file as its staged diff.
leapmux file open ~/src/app/main.go --view-mode unified_diff
```

### `leapmux file set`

Change a file tab's display mode, view mode, or diff base.

_Mutates state._

```text
leapmux file set <tab> [flags]
```

| Argument | Description |
|---|---|
| `<tab>` | A tab id, a unique prefix of 4 or more characters of one, "id:&lt;id&gt;" for an id or id prefix, "title:&lt;title&gt;" or a bare case-insensitive title, or "self" for the tab that runs this command. |

| Flag | Description |
|---|---|
| `--display-mode string` | how the document renders (one of: render, source, split) |
| `--view-mode string` | which version or diff view of the file shows (one of: working, head, staged, unified_diff, split_diff) |
| `--diff-base string` | base git ref or revision for diff view modes |
| `--workspace string` | narrow target lookup to this workspace (an id, a prefix, "title:&lt;title&gt;" or "self") |

```sh
leapmux file set 11aa22bb --view-mode unified_diff --diff-base HEAD
leapmux file set 11aa22bb --display-mode split
```

### `leapmux file put`

Provide an explicit Worker and absolute remote path. Use - for one local byte stream. A directory requires a new destination. Transfer up to 2 GiB per file or archive, including archive headers. A directory can contain up to 100,000 entries. A trailing slash never adds another directory level. If the destination changes after the final check, overwrite can remove the new entry. It never follows a symbolic link.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux file put <local> <remote> [flags]
```

| Flag | Description |
|---|---|
| `-r, --recursive` | copy a directory including nested files |
| `--overwrite` | allow replacement at the destination if the final check finds a regular file |
| `--mkdir` | create missing parent directories |
| `--dry-run` | check both paths without publishing files |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux file put --worker name:build ./input /srv/input
```

### `leapmux file get`

Provide an explicit Worker and absolute remote path. Use - for one local byte stream. A directory requires a new destination. Transfer up to 2 GiB per file or archive, including archive headers. A directory can contain up to 100,000 entries. A trailing slash never adds another directory level. If the destination changes after the final check, overwrite can remove the new entry. It never follows a symbolic link.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux file get <remote> <local> [flags]
```

| Flag | Description |
|---|---|
| `-r, --recursive` | copy a directory including nested files |
| `--overwrite` | allow replacement at the destination if the final check finds a regular file |
| `--mkdir` | create missing parent directories |
| `--dry-run` | check both paths without publishing files |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux file get --worker name:build /srv/result ./result
```

### `leapmux file search`

Search text files under [path] (default: the working directory of this tab) directly on the worker over E2EE. Binary files, .git, and node_modules are skipped automatically.

_Aliases: `grep`._

```text
leapmux file search <pattern> [path] [flags]
```

| Flag | Description |
|---|---|
| `--glob string` | restrict matches to paths matching this glob (such as "**/*.go") |
| `--regex` | treat &lt;pattern&gt; as an RE2 regular expression |
| `-i, --ignore-case` | match case-insensitively |
| `-n, --limit int` | maximum number of matching lines to return (max 1000) (default: 100) |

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
