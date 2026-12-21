# Verify an ordered integration

Review each diff. Use one source Worker and an explicit base. Supply checkout paths in merge order. A preview saves a private, history-free candidate without updating the source refs, indexes or files. A disposable checkout cannot restrict the effects of a command, so run only the project's own checks, such as its lint and test targets, or a command that the user gave.

Set `SOURCE_WORKER` to the source Worker ID and `REPO` to the absolute repository path on that Worker. A tab on the source Worker can supply `--worker` implicitly. A tab in the source repository can also supply `--dir`.

```sh
SNAP=$(leapmux worktree preview --worker "id:$SOURCE_WORKER" --dir "$REPO" --base main branch:api branch:cli -q)
leapmux worktree status --worker "id:$SOURCE_WORKER" "$SNAP" --files
leapmux worktree verify --worker "id:$SOURCE_WORKER" --snapshot "$SNAP" --require-current -- task lint-backend
```

Stop if preview fails. For conflicts, inspect the reported step before assigning a correction. For dirty work, choose `--committed` only when the goal excludes local edits. Use `--working` for final tracked contents including staged additions. Add each intended new file with `--include-untracked` and a literal repository-relative path. Never stage changes solely to work around ambiguity. Report excluded inputs. A synthetic root commit lacks tags and history. Use a normal checkout for checks that require them.

For a remote run, inspect the manifest, size, included secrets and resolved target IDs. Obtain authorization before sending source or executing remotely. Set `TARGET` to an execution Worker ID and `REQUEST` to a unique request ID. The dry run sends no candidate bytes.

```sh
leapmux worktree verify --worker "id:$SOURCE_WORKER" --snapshot "$SNAP" \
  --on "id:$TARGET" --dry-run -- task lint-backend
RUN=$(leapmux worktree verify --worker "id:$SOURCE_WORKER" --snapshot "$SNAP" \
  --on "id:$TARGET" --allow-transfer --detach --request-id "$REQUEST" -q -- task lint-backend)
leapmux worktree status --worker "id:$SOURCE_WORKER" "$RUN" --follow --json
```

Keep the CLI connected through submission. Every target must accept its start request within 15 minutes of reservation, including transfer and checkout time. The pack and the total file contents each have a 2 GiB limit. The CLI relays up to 64 KiB per request. A 1 GiB pack needs at least 32,768 round trips per target, so 30 ms per request exceeds the launch window. The execution timeout does not extend this window.

Repeat `--on` for more targets. Record the source Worker, snapshot, request and run IDs, exact commands and per-target outcomes. Run just the checks the project requires. Keep input freshness separate from results. A passed run with stale inputs proves only the old candidate. Repeat capture and checks if the task requires current results.

Ctrl-C detaches the observer. Reconnect with the same run ID and source Worker. Check logs with `leapmux worktree status --worker "id:$SOURCE_WORKER" "$RUN" --logs`. Never submit a second command because a response was lost. Use the same request ID and inputs to retrieve the saved run. A retry of an existing request never resumes dispatch. If the result is `reserved`, check every target and confirm cancellation before submitting a new request ID. Unknown outcomes need investigation. Cancel only an authorized run with `leapmux worktree cancel --worker "id:$SOURCE_WORKER" "$RUN"`. Check each target and cleanup separately. On Unix, complete cleanup covers the checkout, the command and its observed descendants. An unobserved detached process can survive. Investigate unconfirmed cleanup on the execution Worker before retrying. Retained snapshots normally expire after 24 hours. Use `leapmux worktree forget --worker "id:$SOURCE_WORKER" "$RUN"` only for an inactive record the user wants removed. Verification never authorizes branch promotion or checkout removal.
