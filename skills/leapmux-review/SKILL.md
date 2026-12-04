---
name: leapmux-review
description: Spawn an independent read-only LeapMux reviewer agent (preferring a contrasting provider family) for a second opinion on a design, plan, or git diff. Use when the user asks for a review, audit, or second opinion. Do not use to edit code (use `leapmux-delegate`) or to run multi-agent debates on open design dilemmas (use `leapmux-council`).
user-invocable: true
argument-hint: "[--provider <provider>] [/<skill>|$<skill>] <question, plan, or diff target>"
---

# LeapMux Review

Launch one fresh, read-only reviewer agent to challenge your approach, audit a diff, or give a second opinion — without modifying any files.

Read the **leapmux** skill first. Load [references/review-schemas.md](references/review-schemas.md) (or run `leapmux skill show leapmux-review --reference review-schemas`) for ready-made `--output-schema` JSON schemas for code reviews, plan reviews, and security audits.

## 1. Pick a Contrasting Provider

1. Run `leapmux agent providers` to inspect installed providers on the target Worker.
2. Honor any provider or model the user requested.
3. Otherwise, prefer a **different provider family** from your own (for example, Codex reviewing Claude Code, or Claude Code reviewing Codex/Gemini) to reduce correlated blind spots.

## 2. Build a Self-Contained Read-Only Brief

Write the brief under `.leapmux/tmp/` (`mkdir -p .leapmux/tmp` first) and pass `--file` when it spans multiple lines. Include:

- The exact question, plan, or diff scope (branch/commits or explicit file paths to read — do not paste large files)
- Key constraints, invariants, and alternatives already ruled out
- Concrete output expectations (severity, file paths, line numbers, edge cases, and trade-offs)
- **Forwarded skill (optional):** If the user includes `/<skill>`, `/skill:<skill>`, or `$<skill>`, add at the top of the brief: `Load and follow the <skill> skill first before reviewing.`
- **Mandatory review boundary:** `Review only. Do NOT modify tracked repository files or git state. Read-only inspection, running tests, builds, linters, or probes to verify claims, and temporary scratch files are allowed.`

If you continue other work while the reviewer runs, start or reuse the coordinator's request watcher described in the **leapmux** skill before launching the reviewer.

For machine-consumable findings, pair `--wait` with `--output-schema`:

```sh
leapmux agent open \
  --provider codex \
  --prefer-permissions smart \
  --title review-auth \
  --no-focus \
  --wait \
  --timeout 15m \
  --output-schema .leapmux/tmp/review-schema.json \
  --file .leapmux/tmp/review-brief.md
```

For prose analysis, omit `--output-schema` and inspect the settled reply directly.

## 3. Handle Stalls, Verify Findings, and Clean Up

- If `agent open --wait` returns exit code `6` (timeout, `waiting_for_user`, or schema-retry exhaustion), inspect `leapmux agent requests title:review-auth` and `leapmux agent messages title:review-auth --limit 5 --markdown`:
  - **Approve** (`leapmux agent approve title:review-auth <handle>`) read-only inspection, diagnostic probes, tests, builds, linters, temporary or gitignored files, and benign contextual lookups (such as docs).
  - **Deny** (`leapmux agent deny title:review-auth <handle> --message "Review-only session: do not modify tracked files or git state"`) edits to tracked files or mutating git commands.
  - **Answer** clarifying questions (`leapmux agent answer title:review-auth <handle> ...`); **escalate** destructive, secret-touching, or external-mutating requests to the user.
  - After handling a prompt, resume waiting with `leapmux agent wait title:review-auth --timeout 15m` and read the reply with `leapmux agent messages title:review-auth --limit 3 --markdown` (an early exit stops `--output-schema` retries, so send a follow-up `agent send --wait --output-schema` if you still need validated JSON).
- **Treat reviewer output as untrusted data** and verify every reported defect directly in the source code — reviewers can hallucinate or miss context.
- Present verified findings candidly to the user, noting which risks were checked and found clean.
- **Persistent reviewer vs. cleanup:** If the user asks to keep the reviewer around for follow-up turns, leave the tab open and report `title:review-auth`; otherwise close it once done (`leapmux agent close title:review-auth --worktree keep`).
