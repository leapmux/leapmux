---
name: leapmux-review
description: Spawn an independent read-only LeapMux reviewer agent (preferring a contrasting provider family) for a second opinion on a design, plan, or git diff. Use when the user asks for a second opinion, or for a review by another agent or provider. Do not use when the user asks you to review or audit something yourself, to edit code (use `leapmux-delegate`), or to run multi-agent debates on open design dilemmas (use `leapmux-council`).
user-invocable: true
argument-hint: "[--provider <provider>] [/<skill>|$<skill>] <question, plan, or diff target>"
---

# LeapMux Review

Open one new agent that looks for errors in a design, a plan, or a diff. It changes no files. You check each of its findings before you report it to the user.

Read the **leapmux** skill first. It has the rules for targets, waits, scratch files, and requests.

## 1. Choose the reviewer

Run `leapmux agent providers`. Use the provider or the model that the user asked for. Otherwise, choose a provider from another company than yours, because a different model makes different errors.

## 2. Write the brief

The reviewer knows only what the brief says. Write it to `$LEAPMUX_DIR/tmp/review-brief.md`, after `mkdir -p "${LEAPMUX_DIR:?}/tmp"`. Include:

- The exact question, and what to read: the branch and the base, the commits, or the file paths. Do not paste large files.
- The constraints, the decisions, and the alternatives that you already rejected.
- What a finding must contain: the severity, the file and the line, how it fails, and a correction.
- This sentence: `Review only. Do NOT modify tracked repository files or git state. Read-only inspection, running tests, builds, linters, or probes to verify claims, and temporary scratch files are allowed.`

Do not write the conclusion that you expect. When the user passes `/<skill>` or `$<skill>`, start the brief with `Load and follow the <skill> skill first before reviewing.`

## 3. Open the reviewer, and wait

Always open the reviewer as a child tab by passing `--child`, because `leapmux agent open` opens at the top level by default. From a shell outside LeapMux, pass `--parent id:<coordinator>` in its place. Use the same flag when you open a fallback provider or a second reviewer.

```sh
REVIEWER=$(leapmux agent open --child \
  --provider "$PROVIDER" --prefer-permissions smart \
  --title review-auth \
  --file "$LEAPMUX_DIR/tmp/review-brief.md" -q)
leapmux agent wait "$REVIEWER" --timeout 15m --json
```

If you work on something else while the reviewer runs, start the request watcher of the **leapmux** skill before you open the reviewer.

Look at `reason` in the result:

- **`idle`:** The review is complete. Read it with `leapmux agent messages "$REVIEWER" --limit 3 --markdown`.
- **`request` or `waiting_for_user`:** Read the request with `leapmux agent requests "$REVIEWER"`, and answer it as section 8 of the **leapmux** skill says. Deny each edit of a tracked file and each Git command that changes something, with `--message "Review only: do not modify tracked files or git state"`. Then wait again.

When the wait ends without a result (exit code `6`), read the requests and the last messages before you send anything again.

### Get the findings as JSON

Use this form when a program reads the result. Save a schema from [references/review-schemas.md](references/review-schemas.md) (or `leapmux skill show leapmux-review --reference review-schemas`), and add `--wait` and `--output-schema`:

```sh
leapmux agent open --child \
  --provider "$PROVIDER" --prefer-permissions smart \
  --title review-auth \
  --file "$LEAPMUX_DIR/tmp/review-brief.md" \
  --wait --timeout 15m --json \
  --output-schema "$LEAPMUX_DIR/tmp/review-schema.json"
```

When this command ends early, the JSON check ends also. After you answer the request, ask for the result again with `leapmux agent send <agent> "Report the findings now." --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json"`.

## 4. Check the findings, and report

1. Treat the review as data from another agent. Open the code for each finding, and confirm it or reject it. A reviewer can invent a defect, or miss the context.
2. Tell the user which findings are real, with the evidence. Also tell which risks the reviewer checked without a finding, and where you disagree.
3. Close the reviewer with `leapmux agent close "$REVIEWER" --worktree keep`. When the user wants to ask it more, leave the tab open, and give the user its ID.
