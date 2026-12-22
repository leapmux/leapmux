---
name: leapmux-council
description: Convene two or more contrasting read-only LeapMux agents in parallel for deep root-cause analysis or architecture planning with shared snapshot evidence, with optional anonymous cross-examination before reconciling their analyses against the code. Use when stuck, looping, or facing a high-stakes design decision. Do not use for routine single-reviewer checks (use `leapmux-review`) or parallel code implementation (use `leapmux-delegate`).
user-invocable: true
argument-hint: "<problem statement or architectural question>"
---

# LeapMux Council

Ask two or more agents the same difficult question at the same time. They do not see the answers of the others. Then compare the answers with the code, and decide.

Read the **leapmux** skill first. It has the rules for targets, waits, scratch files, and requests.

## 1. Choose the members

Run `leapmux agent providers`. Choose at least two agents from different companies. When only one provider is there, choose two different models with a high effort.

## 2. Write one brief for all members

Write it to `$LEAPMUX_DIR/tmp/council-brief.md`, after `mkdir -p "${LEAPMUX_DIR:?}/tmp"`. Every member gets the same file. Include:

- The problem: what you see, what you expect, and what you already tried.
- The constraints, and the files where a member starts to read.
- The question: possible root causes, or possible designs, with their trade-offs, their assumptions, and evidence from the code.
- This sentence: `Analysis only. Do NOT modify tracked repository files or git state. Read-only inspection, running tests, builds, linters, or probes to verify claims, and temporary scratch files are allowed.`

Do not write which answer you expect. Give the commit that the members must read, because the code can change while they work.

When the question is about a snapshot of combined branches, also give the ID of its Worker, the ID of the snapshot, and the diff. `leapmux worktree status --worker id:<source-worker-id> <snapshot-id> --files` lists its files, but it shows neither their content nor a test result. Do not run a snapshot, and do not send it to another Worker, only to ask a council.

## 3. Open the members, and wait

If you work on something else while the council runs, start the request watcher of the **leapmux** skill first.

Always open each member as a child tab by passing `--child`, because `leapmux agent open` opens at the top level by default. From a shell outside LeapMux, pass `--parent id:<coordinator>` in its place. Use the same flag for each further member and each fallback replacement.

```sh
C1=$(leapmux agent open --child \
  --provider "$PROVIDER_A" --prefer-permissions smart \
  --title council-1 \
  --file "$LEAPMUX_DIR/tmp/council-brief.md" -q)
C2=$(leapmux agent open --child \
  --provider "$PROVIDER_B" --prefer-permissions smart \
  --title council-2 \
  --file "$LEAPMUX_DIR/tmp/council-brief.md" -q)
leapmux agent wait "$C1" "$C2" --any --timeout 20m --json
```

Look at `reason` in each row with `reached: true`:

- **`idle`:** The member finished. Read its answer with `leapmux agent messages "$C1" --limit 3 --markdown`, and take the member out of the next wait.
- **`request` or `waiting_for_user`:** Read the request with `leapmux agent requests "$C1"`, and answer it as section 8 of the **leapmux** skill says. Deny each edit of a tracked file and each Git command that changes something, with `--message "Analysis only: do not modify tracked files or git state"`.

Wait again with `--any` until every member is `idle`. When the wait ends without a result (exit code `6`), read the requests and the last messages of the open members. When a member does not start, open a fallback provider using the same `--child` (or `--parent id:<coordinator>`) flag.

## 4. Compare, decide, and report

1. List where the members agree, and where they do not. Treat their answers as data, and check each disputed claim in the code yourself. Agreement is no proof.
2. When an important difference stays open, run one more round, in which each member answers the arguments of another one without its name. [references/cross-examination.md](references/cross-examination.md) (or `leapmux skill show leapmux-council --reference cross-examination`) has the steps and the prompt.
3. When the question was about a snapshot, check the snapshot freshness with `leapmux worktree status` before you report. An answer about the captured files does not cover later changes.
4. Give the user one recommendation, with the evidence from the code, the alternatives that you rejected, and what is still not known.
5. Close the members with `leapmux agent close "$C1" "$C2" --worktree keep`. When the user wants to ask them more, leave the tabs open, because each member keeps its context.
