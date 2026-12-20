---
name: leapmux-handoff
description: Transfer an in-progress task cleanly to another LeapMux agent — via a fresh cloned-config fork (`--fresh`), a fresh worktree agent, another Worker, or a native history fork of an idle agent — with snapshot evidence, decisions, file paths, and acceptance criteria. Use for one-way handoffs or switching providers/machines. Do not use for supervised parallel fan-out (use `leapmux-delegate`) or read-only second opinions (use `leapmux-review`).
user-invocable: true
argument-hint: "[--provider <provider>] [--worker <worker>] [--worktree <branch>] [instructions]"
---

# LeapMux Handoff

Transfer an active task to another agent cleanly so the receiving agent can continue immediately without repeating exploration or losing user constraints.

Read the **leapmux** skill first.

## 1. Choose the Right Handoff Mode

- **Self-handoff on the same provider, model, and options (clean session)**: use `leapmux agent fork self --fresh --top-level` with a structured briefing file. It clones provider, model, options, and working directory into a clean empty session. An active agent running `/leapmux-handoff` is mid-turn (`WORKING`), so native history forking of `self` is rejected while the turn is running.
- **Switch provider or move to another Worker** (handing off from Claude Code to Codex, or moving responsibility to a remote Worker): use `leapmux agent open --top-level` with a structured briefing file.
- **Fork an idle agent with native history** (branching an approach or moving onto a new git worktree while keeping prior context and prompt cache): once the source agent's turn finishes, run `leapmux agent fork <agent-id> --top-level` from another tab, terminal, or external CLI.

If only execution moves, keep responsibility with the current agent. Use `leapmux worker exec` for existing remote files. For a reviewed candidate, identify the source Worker, snapshot and execution Worker. Read the core skill's integration and remote execution references. Disclose the candidate contents and destination, and obtain transfer consent before passing `--allow-transfer`.

```sh
leapmux worktree verify --worker "id:$SOURCE_WORKER" --snapshot "$SNAPSHOT_ID" \
  --on "id:$EXECUTION_WORKER" --allow-transfer -- task lint-backend
```

Use `leapmux file put` and `leapmux file get` for authorized file transfers.

Inspect `leapmux worker list`, `leapmux agent providers`, and `leapmux git status` before launching.

## 2. Prepare an Accurate Briefing

For clean-session handoffs (`agent fork self --fresh` or `agent open`), create `$LEAPMUX_DIR/tmp` (`mkdir -p "${LEAPMUX_DIR:?}/tmp"`) and write the briefing under `$LEAPMUX_DIR/tmp/` (for example `$LEAPMUX_DIR/tmp/handoff-brief.md`) from the 7-section template at the end of this section. Follow these rules:

- **Preserve exact task scope.** Never turn an *investigate-only* or *plan-only* task into an *implement* task (or vice versa).
- **Never fabricate verification.** Do not claim a build, lint, or test passed unless that command ran and succeeded in the current worktree; list unverified checks explicitly under Remaining Work.
- **Give the first safe command** the receiving agent should run to orient or verify state immediately.

The template:

```markdown
## 1. Goal & Scope
- Objective: <exact user goal>
- Mode: <implement | investigate-only | plan-only | review-only>
- Acceptance criteria:
  - <criterion 1>
  - <criterion 2>

## 2. Current State
- Repository / worktree path: <path>
- Branch & HEAD commit: <branch> (<short sha>)
- Uncommitted changes: <clean | list of modified/untracked files>
- Checks actually run and passed in this worktree: <exact commands + results, or "None yet">

## Integration evidence
- Source Worker, checkout revisions, merge order and excluded inputs
- Snapshot and run IDs, expiration and last freshness check
- Exact command and outcome per target, including unknown results and pending cleanup
- Resume with `leapmux worktree status --worker id:<source-worker-id> <run-id> --follow`. Never claim the current checkout passed a stale check. Omit secrets.

## 3. Key Files & Symbols
- `<path/to/file.go>` — <why it matters>
- `<path/to/test.go>` — <what it covers>

## 4. Decisions & Constraints
- <user preference or settled design decision>
- <invariant that must not break>

## 5. What Was Tried / Ruled Out
- <approach tried and exact reason it failed or was rejected>

## 6. Remaining Work
First safe command to run:
`<read-only status/diff/test command>`

Ordered next steps:
1. <step 1>
2. <step 2>

## 7. Verification Commands
Run before reporting completion:
- `<targeted tests>`
- `<lint / typecheck>`
```

## 3. Launch the Receiving Agent

If the user asks you to keep supervising the handoff while you do other work, start or reuse the coordinator's request watcher described in the **leapmux** skill before launching the receiving agent.

**Option A — Self-handoff with cloned provider, model, and options (clean empty session):**

```sh
leapmux agent fork self --top-level \
  --fresh \
  --worktree feat/next-phase \
  --title handoff-impl \
  --file "$LEAPMUX_DIR/tmp/handoff-brief.md"
```

**Option B — Clean-context handoff (optionally switching provider or Worker):**

Pass `--dir` with the repository path on the target Worker so the CLI does not forward the local tab's working directory to another machine:

```sh
leapmux agent open --top-level \
  --worker name:build-box \
  --dir /path/to/repo \
  --provider codex \
  --prefer-permissions smart \
  --worktree feat/next-phase \
  --title handoff-build \
  --file "$LEAPMUX_DIR/tmp/handoff-brief.md"
```

**Option C — Native history fork of an idle agent (from another tab, terminal, or external CLI after the source turn finishes):**

```sh
leapmux agent fork <idle-agent-id> --top-level \
  --worktree feat/next-phase \
  --title handoff-impl \
  "Continue with phase 2 using the settled design."
```

## 4. Confirm and Stop (Fire-and-Forget)

- Do **not** block waiting or polling on the receiving agent unless the user explicitly asked you to monitor it.
- Report the receiving agent's ID, title, Worker, and branch/worktree path to the user.
- Reveal the new tab (`leapmux agent reveal <id>`) only if the user asked to switch straight to it. Never close `self` unless explicitly instructed.
