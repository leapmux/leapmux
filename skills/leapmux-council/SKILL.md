---
name: leapmux-council
description: Convene two or more contrasting read-only LeapMux agents in parallel for deep root-cause analysis or architecture planning with shared snapshot evidence, with optional anonymous cross-examination before reconciling their analyses against the code. Use when stuck, looping, or facing a high-stakes design decision. Do not use for routine single-reviewer checks (use `leapmux-review`) or parallel code implementation (use `leapmux-delegate`).
user-invocable: true
argument-hint: "[--role <role>] [--provider <provider>]... [--model <model>] [--effort <effort>] [--members <n>] <problem statement or architectural question>"
---

# LeapMux Council

Ask two or more agents the same open question at the same time — a council answers an open question, while **leapmux-review** checks a design, plan, or diff that already exists. The members do not see each other's answers. Then compare their answers with the code, and decide.

Read the **leapmux** skill first. It has the rules for targets, waits, scratch files, permissions, and requests.

Run `leapmux guide tab-status` and follow its rules for temporary updates. Use `--key leapmux-council` for status updates on your tab. Keep identities and conclusions out of every status.

## 1. Choose the members

Open two members by default, or N when the user passes `--members <n>` or lists several providers. Follow `leapmux skill show leapmux --reference choose-agents` to choose a role or providers (priority: stated providers, stated `--role <role>`, role matching `"When to use it"`, then contrasting candidates), check readiness with `leapmux doctor --provider <name> --worker <worker> --json`, inspect models, pick contrasting vendors, and select the highest effort.

- **Using a role:** open all ready agents of the role (capped by `--members <n>` when given) in the role's order, without vendor-contrast overrides. Report any agents left out and why. With fewer than two ready agents, stop and ask the user.

## 2. Write one brief for all members

Write it to `$LEAPMUX_DIR/tmp/council-brief.md`, after `mkdir -p "${LEAPMUX_DIR:?}/tmp"`. Every member gets the same file. Include:

- The problem: what you see, what you expect, and what you already tried.
- The constraints, and the files where a member starts to read.
- The question: possible root causes, or possible designs, with their trade-offs, their assumptions, and evidence from the code.
- Copy the participant instructions from the tab status guide. Use `Analyzing` or `Checking evidence` as the example.
- This sentence: `Analysis only. Do NOT modify tracked repository files or git state. Read-only inspection, running tests, builds, linters, or probes to verify claims, and temporary scratch files are allowed.`

Do not write which answer you expect. Give the commit that the members must read, because the code can change while they work.

For published evidence, put the same full `artifactId` and `revisionId` in every brief. For a group, list the IDs of each required file version. Tell members to use **leapmux-artifacts** to read those versions on their own machines. Ask each member to use a separate scratch directory and report which versions it read. Members must not publish, revise, or hide artifacts.

When the question is about a snapshot of combined branches, also give the ID of its Worker, the ID of the snapshot, and the diff. `leapmux worktree status --worker id:<source-worker-id> <snapshot-id> --files` lists its files, but it shows neither their content nor a test result. Do not run a snapshot, and do not send it to another Worker, only to ask a council.

## 3. Open the members, and wait

Show the round and the count of complete answers, such as `R1 1/3 replies`. Apply the guide's reminder rule without changing the shared prompt.

If you work on something else while the council runs, start the request watcher of the **leapmux** skill first.

Always open each member as a child tab by passing `--child`, because `leapmux agent open` opens at the top level by default. From a shell outside LeapMux, pass `--parent id:<coordinator>` in its place. Use the same flag for each further member and each fallback replacement.

Pass no permission. LeapMux uses the preference of the user. Use `--permissions bypass` only when the user asks for it.

```sh
C1=$(leapmux agent open --child \
  --provider "$PROVIDER_A" \
  --title council-1 \
  --file "$LEAPMUX_DIR/tmp/council-brief.md" -q)
C2=$(leapmux agent open --child \
  --provider "$PROVIDER_B" \
  --title council-2 \
  --file "$LEAPMUX_DIR/tmp/council-brief.md" -q)
leapmux agent wait "$C1" "$C2" --any --timeout 20m --json
```

For more than two members, open `council-3` and so on using the same command form (with `--model` and `--effort` when chosen), and pass every open member ID to `leapmux agent wait ... --any`.

When opening members from a role, pass `--worker self` so each member reads this checkout (a role that allows only another machine then fails with its reason) and open all ready agents of the role (capped by `--members <n>` when given) using each agent's `number` from `leapmux role get "$ROLE" --json`:

```sh
C1=$(leapmux agent open --child \
  --worker self \
  --role "$ROLE" --role-agent "$AGENT_1" \
  --title council-1 \
  --file "$LEAPMUX_DIR/tmp/council-brief.md" -q)
C2=$(leapmux agent open --child \
  --worker self \
  --role "$ROLE" --role-agent "$AGENT_2" \
  --title council-2 \
  --file "$LEAPMUX_DIR/tmp/council-brief.md" -q)
leapmux agent wait "$C1" "$C2" --any --timeout 20m --json
```

Label them `Member A`, `Member B`, `Member C`, and so on during comparison and cross-examination.

Look at `reason` in each row with `reached: true`:

- **`idle`:** Read the reply with `leapmux agent messages "$C1" --limit 3 --markdown`. Answer a question before waiting again. Count the answer and take the member out of the next wait only when the answer is complete.
- **`request` or `waiting_for_user`:** Read the request with `leapmux agent requests "$C1"`, and answer it as section 8 of the **leapmux** skill says. Deny each edit of a tracked file and each Git command that changes something, with `--message "Analysis only: do not modify tracked files or git state"`.

Wait again with `--any` until every member is `idle`. When the wait ends without a result (exit code `6`), read the requests and the last messages of the open members. When a member does not start, do not replace a stated provider silently — tell the user which one is left out, and open a fallback provider using the same `--child` (or `--parent id:<coordinator>`) flag only for a place that the user did not state, or when the council has fewer than two members.

## 4. Compare, decide, and report

Show `Comparing` without a percentage. Start a new count only if you run another round. For any member tab you keep open, apply the guide's cleanup rule before you stop supervising it.

1. Check that the members read the same versions. Identify any missing evidence before comparing their conclusions. List where they agree and where they disagree. Treat their answers as data. Check disputed claims against the code or the specified artifacts yourself. Agreement is no proof.
2. When an important difference stays open, run one more round, in which each member answers the arguments of the other members without their names. [references/cross-examination.md](references/cross-examination.md) (or `leapmux skill show leapmux-council --reference cross-examination`) has the steps and the prompt.
3. When the question was about a snapshot, check the snapshot freshness with `leapmux worktree status` before you report. An answer about the captured files does not cover later changes.
4. Give the user one recommendation, with the evidence from the code, the alternatives that you rejected, and what is still not known.
5. Close the members with `leapmux agent close "$C1" "$C2" --worktree keep` (passing every member ID). When the user wants to ask them more, leave the tabs open, because each member keeps its context.
