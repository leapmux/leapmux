---
title: "Verify Parallel Work Before You Merge"
description: "Test the combined changes of several branches in a temporary copy, on this or on another machine. Your branches and your worktrees stay as they are."
type: docs
weight: 5
---

Two branches can each pass their tests and still fail together. For example, one agent renames a function, and the other agent adds a new call to the old name. Git merges both changes without a conflict, and the tests fail on `main`.

This guide shows how to test the combined result first. LeapMux merges the branches in a separate copy and runs your tests there. It does not change your branches, your worktrees, or `main`.

The examples use the branches `rate-limit` and `rate-limit-docs` from [Run Agents in Parallel](/docs/guides/parallel-agents/).

## Before you begin

- Two or more worktrees of one repository. Each branch holds its work in commits.
- A command that tests your project from a fresh copy. The examples use `npm ci && npm test`.
- A repository without submodules. This check does not support them.

## Ask an agent

The app has no button for this check. The fastest way is to ask an agent that works in the repository. Change the names and the command:

```text
Check whether the branches rate-limit and rate-limit-docs work together on top of main. Use leapmux worktree overlap, preview, and verify, and run "npm ci && npm test" on the combined result. Do not merge anything. Tell me what fails and which branch causes it.
```

If you use [`/leapmux-delegate`](/docs/cli/agent-skills/), your agent makes this check by itself before you merge.

## Check it yourself

{{< tip-of-the-day >}}
Before you merge the work of two agents, run `leapmux worktree overlap --check-merge`. It lists the files that both changed and the merge conflicts.
{{< /tip-of-the-day >}}

Open a terminal tab of LeapMux in the main checkout. The commands then use this machine and this repository.

1. Look for files that both branches changed, and for merge conflicts:

   ```sh
   leapmux worktree overlap --base main --check-merge branch:rate-limit branch:rate-limit-docs
   ```

   The command lists the files that both branches changed. The line with both worktrees starts with `clean` or with `conflict`. After a conflict, ask one of the agents to merge the other branch into its own branch, and start again.

2. Combine the branches, and save the result as a snapshot. A snapshot holds the merged files, but no branch and no history. The order of the branches is the order of the merge:

   ```sh
   SNAP=$(leapmux worktree preview --base main branch:rate-limit branch:rate-limit-docs -q)
   ```

   If a worktree has changes without a commit, the command stops. Ask the agent to commit them. You can also add `--committed` to leave them out, or `--working` to include them. `--working` includes a new file only if you add `--include-untracked <path>`.

3. Run your tests on the snapshot:

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --require-current -- sh -c 'npm ci && npm test'
   ```

   LeapMux writes the files to a temporary folder, runs the command there, and deletes the folder. The command prints `passed` and exits with 0, or it prints `failed` with the end of the output of the tests and exits with 1. With `--require-current`, it exits with 5 when a branch changed since step 2.

The temporary folder holds only the files that Git tracks. It has no `node_modules` and no `.env`, so your command must create what it needs. It is not a sandbox: the command runs with your rights.

When the tests pass, merge the branches as usual, and run the tests again on `main`. This matters when `main` got new commits in the meantime, or when a test reads the Git history.

## Check it on another machine

Use this to test on Linux when you work on a Mac, or when your computer is too slow. The other machine must be one of your [Workers](/docs/machines/workers/). It needs no copy of the repository.

1. See what LeapMux would send, and check that the machine is ready. This sends nothing yet:

   ```sh
   leapmux worktree status "$SNAP" --files
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --dry-run -- sh -c 'npm ci && npm test'
   ```

   The first command lists each file. Look for secrets that somebody committed by mistake.

2. Send the snapshot, and run the tests there:

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --allow-transfer -- sh -c 'npm ci && npm test'
   ```

Repeat `--on` to use several machines at the same time. The tests start when all machines are ready.

`Ctrl+C` ends only the output, and the tests continue. At the start, the command prints the ID of the run. Use it to see the result later, or to stop the tests:

```sh
leapmux worktree status <run> --follow
leapmux worktree cancel <run>
```

## If something goes wrong

- **`cleanup unconfirmed` in the result:** LeapMux could not check that the program ended and that the temporary folder is gone. Look at that machine before you run the command again.
- **The connection ends while you start a run:** Use `leapmux worktree status <run>`. If it shows `unknown`, LeapMux cannot tell whether the tests started. Cancel the run, and start a new one.
- **The start takes too long:** Each machine must be ready within 15 minutes, including the transfer. A transfer of 1 GiB over a connection with a delay of 30 ms already exceeds this time. The largest possible size is 2 GiB.
- **The snapshot is gone:** LeapMux deletes a snapshot after 24 hours. Make a new one.
- **Files of Git LFS are missing:** The temporary folder holds the small pointer files only.

## Next steps

- [Review a Change and Send Comments](/docs/guides/review-a-change/) — read the change of each agent before you merge.
- [Run Agents from CI](/docs/guides/run-in-ci/) — test each push without a command.
- [`leapmux worktree verify`](/docs/reference/commands/git-and-files/#leapmux-worktree-verify) — all flags and the output for scripts.
