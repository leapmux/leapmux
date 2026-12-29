# Coordinate edits in one repository

Use this reference when several agents edit the same repository. `leapmux worktree overlap` shows which checkouts change the same files, before the work starts and while it runs.

The examples use the Worker and the repository of your tab. From a shell outside LeapMux, or for another Worker, add `--worker id:<worker>` and `--dir <absolute repository path on that Worker>` to each command.

## Before you assign the work

Give each planned area as a quoted pattern, relative to the top of the repository:

```sh
leapmux worktree overlap --base main --path 'src/api/**' --path README.md --json
```

The result lists each checkout that already changes a file in these areas. Without a branch, the command looks at every checkout of the repository.

- Pass the base that you will integrate into. The default is `origin/HEAD`.
- Read the diff of each checkout in the result before you assign that area.
- The check reserves nothing. Give each agent files that no other agent owns, also when nobody changed them yet.
- A tab ID in the result shows that a tab uses the checkout. It does not prove which agent wrote a change.

## While the agents work

Compare the checkouts of your agents, and test whether they merge:

```sh
leapmux worktree overlap --base main branch:api branch:cli --check-merge
```

Without `--path`, the command lists the files that two or more checkouts change. Two unrelated edits of one document rarely need an action. For the same function, or for a merge conflict, tell the agent that owns the file.

For a long task, follow the changes. Start one observer for each repository, and stop it when your supervision ends:

```sh
leapmux worktree overlap --base main branch:api branch:cli --check-merge --follow --json
```

This is not the request watcher of the `leapmux` skill. You can need both.

## In a script

`--fail-on overlap` or `--fail-on conflict` exits `1` when the command finds one. Only exit code `0` means that it found none:

- **`7`:** The coverage is not complete.
- **`5`, with `--fail-on conflict`:** The command could not test each merge, for example because a checkout has a new file that Git does not track.

## Read the result carefully

- `--check-merge` includes the uncommitted changes of tracked files. It lists new files that Git does not track, but it does not merge them.
- It compares the checkouts in pairs. Only `leapmux worktree preview` shows whether all branches merge in order.
- When the coverage is not complete, a checkout is missing or the Worker could not read it. Solve this before you say that the work is independent.
- When the base branch moved, the result says so. Start the command again with the new base.
- After a lost connection, `--follow` prints the present state. It does not keep the changes in between.

## Look at one checkout

```sh
leapmux worktree inspect branch:api
leapmux worktree inspect branch:api --verbose
```

`--verbose` adds the processes, the open TCP ports, and the checks of the GitHub pull request. For the pull request, the Worker runs the GitHub CLI with an empty profile of its own, and ignores the GitHub tokens in the environment. The person who runs the Worker can give it a profile with `LEAPMUX_WORKTREE_GH_CONFIG_DIR`, an absolute path. Without one, the pull request fields can stay empty. (An Automation check command uses the machine's normal `gh` sign-in instead.)
