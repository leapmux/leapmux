# Coordinate edits in one repository

Check the selected Worker and repository before partitioning work. Use the same base as the planned integration. Without selectors, overlap scans all checkouts of the repository. Repeat a quoted repository-relative pattern for each proposed area. These examples use the calling tab's Worker and repository. In an external shell, pass `--worker id:<source-worker-id>` and `--dir <absolute-worker-repo-path>` to each command.

```sh
leapmux worktree overlap --base main --path 'src/api/**' --path README.md --json
leapmux worktree overlap --base main branch:api branch:cli --check-merge
leapmux worktree inspect branch:api --verbose
```

A proposed path matches even one checkout. Without a filter, a shared path has edits in two or more checkouts. A tab ID indicates association, not proof of who edited a file. A path check reserves nothing. Keep assignments disjoint even if the paths have no changes yet. Inspect each implicated diff. Coordinate a shared function or conflicting edit with the agent that owns it. Two unrelated edits to one document rarely require intervention.

For a long parallel task, keep one observer per repository and selected group. This is separate from the coordinator's request watcher.

```sh
leapmux worktree overlap --base main branch:api branch:cli --check-merge --follow --json
```

For a script use `--fail-on overlap` or `--fail-on conflict`. Exit 1 reports a matching finding. The conflict check includes tracked edits and reports excluded untracked paths. A missing checkout, partial coverage, changed base or disconnected Worker needs inspection. After a gap, use the reconciled view. There is no retained path history. Restart on a new base deliberately. Pairwise results do not establish that all branches integrate in order.

Use `--verbose` on inspection only when process, TCP or GitHub details matter. For a GitHub.com origin it runs the GitHub CLI with an isolated profile. A Worker operator can set `LEAPMUX_WORKTREE_GH_CONFIG_DIR` to an absolute directory containing an explicitly authorized GitHub CLI profile. The command ignores ambient GitHub token variables. Missing permissions or tools can leave fields unavailable.
