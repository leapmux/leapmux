# Verify an ordered integration

Use this reference to test the combined result of several branches before you merge them. The steps change no branch, no index, and no file of the checkouts:

1. `leapmux worktree preview` merges the branches in order, and saves the result as a snapshot.
2. `leapmux worktree verify` runs a command in a temporary checkout of the snapshot.

## Test on the Worker that holds the branches

Set these values first:

- `SOURCE_WORKER`: the ID of the Worker that holds the checkouts. In a tab on that Worker, omit `--worker`.
- `REPO`: the absolute path of the repository on that Worker. In a tab in the repository, omit `--dir`.

Replace `main`, the branches, and `npm test` with the base, the branches in their merge order, and the checks of the project.

```sh
SNAP=$(leapmux worktree preview --worker "id:$SOURCE_WORKER" --dir "$REPO" --base main branch:api branch:cli -q)
leapmux worktree status --worker "id:$SOURCE_WORKER" "$SNAP" --files
leapmux worktree verify --worker "id:$SOURCE_WORKER" --snapshot "$SNAP" --require-current -- npm test
```

`--require-current` fails when a source checkout changed after the preview. The temporary checkout is no sandbox. Run only the checks of the project, or a command that the user gave.

**When `preview` saves no snapshot**, stop, and look at the step in its result:

- **A merge conflict:** give the conflict to the agent that owns the file, and preview again.
- **A checkout with uncommitted changes:** pass `--committed` when the changes do not belong to the result, and report what the snapshot leaves out. Pass `--working` to include the changes of tracked files, and `--include-untracked <path>` once for each new file. Do not stage a file only to avoid this choice.

The snapshot has no Git history and no tags. Use a normal checkout for a check that needs them.

## Test on another Worker

This sends the combined files to another machine. Look at the list of files, the size, and possible secrets first. Then ask the user for authorization.

Set `TARGET` to the ID of the other Worker, and `REQUEST` to a new ID of your choice. The dry run sends no file.

```sh
leapmux worktree verify --worker "id:$SOURCE_WORKER" --snapshot "$SNAP" \
  --on "id:$TARGET" --dry-run -- npm test
RUN=$(leapmux worktree verify --worker "id:$SOURCE_WORKER" --snapshot "$SNAP" \
  --on "id:$TARGET" --allow-transfer --detach --request-id "$REQUEST" -q -- npm test)
leapmux worktree status --worker "id:$SOURCE_WORKER" "$RUN" --follow --json
```

Repeat `--on` for more Workers. Keep the CLI connected until the command returns the run ID. These limits hold:

- Each Worker must accept the start within 15 minutes, which includes the transfer and the checkout. A longer `--timeout` does not change this.
- The CLI reads the snapshot from the source Worker and sends it to the other one, at most 64 KiB in each request. A snapshot of 1 GiB needs at least 32,768 requests for each Worker. When one request takes 30 ms, the transfer does not finish in 15 minutes.
- The files of a snapshot, and its transfer, can each hold at most 2 GiB.

## Read the result

Report these together: the source Worker, the snapshot ID, the run ID, the exact command, and the result of each Worker.

- **A result covers only its snapshot.** The status shows whether the source checkouts still match it. When they do not, a passed run proves only the old state. Preview and verify again when the task needs the present one.
- **A passed verification permits nothing else.** It does not authorize a merge, a push, or the removal of a checkout.

## If something goes wrong

- **The connection ended, or you pressed Ctrl-C:** the run continues. Look at it with `leapmux worktree status --worker "id:$SOURCE_WORKER" "$RUN" --follow`, and add `--logs` for the output of the command.
- **You did not get the run ID:** run the same command again with the same `--request-id`. It prints the run that exists, and starts nothing. Never start a second run with a new ID to see what happened.
- **The state is `reserved`:** the command did not start on every Worker, and a repeated request does not start it. Check each Worker. Cancel the run, confirm the cancellation, and then start a new one with a new request ID.
- **The outcome is unknown, or the cleanup is not confirmed:** look at the Worker before you run something again. On Unix, the cleanup covers the temporary checkout, the command, and the child processes that the Worker observed. A process that detached itself can continue.

`leapmux worktree cancel --worker "id:$SOURCE_WORKER" "$RUN"` stops a run that you may stop. The Worker keeps a snapshot for 24 hours. `leapmux worktree forget --worker "id:$SOURCE_WORKER" "$RUN"` removes a record earlier. Use it only for a run that ended, and only when the user wants it.
