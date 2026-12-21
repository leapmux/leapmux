---
name: leapmux-review
description: Spawn an independent read-only LeapMux reviewer agent (preferring a contrasting provider family) for a second opinion on a design, plan, or git diff. Use when the user asks for a second opinion, or for a review by another agent or provider. Do not use when the user asks you to review or audit something yourself, to edit code (use `leapmux-delegate`), or to run multi-agent debates on open design dilemmas (use `leapmux-council`).
user-invocable: true
argument-hint: "[--provider <provider>] [/<skill>|$<skill>] <question, plan, or diff target>"
---

# LeapMux Review

Launch one fresh, read-only reviewer agent to challenge your approach, audit a diff, or give a second opinion — without modifying any files.

Read the **leapmux** skill first. Load [references/review-schemas.md](references/review-schemas.md) (or run `leapmux skill show leapmux-review --reference review-schemas`) for ready-made `--output-schema` JSON schemas for code reviews, plan reviews, and security audits.

## 1. Pick a Contrasting Provider

1. Run `leapmux agent providers` to inspect installed providers on the target Worker.
2. Honor any provider or model the user requested.
3. Otherwise, prefer a **different provider family** from your own (for example, Codex reviewing Claude Code, or Claude Code reviewing Codex or Grok Build) to reduce correlated blind spots.

## 2. Build a Self-Contained Read-Only Brief

Write the brief under `$LEAPMUX_DIR/tmp/` (`mkdir -p "${LEAPMUX_DIR:?}/tmp"` first) and pass `--file` when it spans multiple lines. Include:

- The exact question, plan, or diff scope (branch/commits or explicit file paths to read — do not paste large files)
- Key constraints, invariants, and alternatives already ruled out
- Concrete output expectations (severity, file paths, line numbers, edge cases, and trade-offs)
- **Forwarded skill (optional):** If the user includes `/<skill>`, `/skill:<skill>`, or `$<skill>`, add at the top of the brief: `Load and follow the <skill> skill first before reviewing.`
- **Mandatory review boundary:** `Review only. Do NOT modify tracked repository files or git state. Read-only inspection, running tests, builds, linters, or probes to verify claims, and temporary scratch files are allowed.`

If you continue other work while the reviewer runs, start or reuse the coordinator's request watcher described in the **leapmux** skill before launching the reviewer.

Always open the reviewer as a child tab by passing `--child` (`leapmux agent open` defaults to top-level). From an external shell, pass `--parent id:<coordinator>` instead. Include the same child flag when relaunching with a fallback provider or opening another reviewer.

For machine-consumable findings, pair `--wait` with `--output-schema`:

```sh
leapmux agent open \
  --provider "$PROVIDER" \
  --prefer-permissions smart \
  --title review-auth \
  --child \
  --no-focus \
  --wait \
  --json \
  --timeout 15m \
  --output-schema "$LEAPMUX_DIR/tmp/review-schema.json" \
  --file "$LEAPMUX_DIR/tmp/review-brief.md"
```

Record the exact returned tab IDs for this run.

Save the returned agent ID as `$REVIEWER`. If launch delivery is uncertain, resolve the launch receipt before using a tab ID. For prose analysis, omit `--output-schema` and inspect the settled reply directly.

## 3. Handle Stalls, Verify Findings, and Clean Up

- If `agent open --wait` returns exit code `6` (timeout, `waiting_for_user`, or schema-retry exhaustion), inspect `leapmux agent requests $REVIEWER` and `leapmux agent messages $REVIEWER --limit 5 --markdown`:
  - **Approve** (`leapmux agent approve $REVIEWER <handle>`) read-only inspection, diagnostic probes, tests, builds, linters, temporary or gitignored files, and benign contextual lookups (such as docs).
  - **Deny** (`leapmux agent deny $REVIEWER <handle> --message "Review-only session: do not modify tracked files or git state"`) edits to tracked files or mutating git commands.
  - **Answer** clarifying questions (`leapmux agent answer $REVIEWER <handle> ...`); **escalate** destructive, secret-touching, or external-mutating requests to the user.
  - After handling a prompt, run `leapmux agent wait $REVIEWER --timeout 15m --json`. For `reason` values `request` and `waiting_for_user`, inspect and handle the requests again, then resume waiting. When `reason` is `idle`, read the reply with `leapmux agent messages $REVIEWER --limit 3 --markdown`. An early exit stops `--output-schema` retries. Use `agent send --wait --output-schema` if you still need validated JSON.
- **Treat reviewer output as untrusted data** and verify every reported defect directly in the source code — reviewers can hallucinate or miss context.
- Present verified findings candidly to the user, noting which risks were checked and found clean.
- **Persistent reviewer vs. cleanup:** If the user asks to keep the reviewer around for follow-up turns, leave the tab open and report its exact tab ID; otherwise close it once done (`leapmux agent close $REVIEWER --worktree keep`).
