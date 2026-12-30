---
name: leapmux-review
description: Spawn one or more independent read-only LeapMux reviewer agents (preferring contrasting model vendors) for a review of a design, plan, or git diff. Use when the user asks for a second opinion, or for a review by another agent or provider. Do not use when the user asks you to review or audit something yourself, to edit code (use `leapmux-delegate`), or to run multi-agent debates on open design dilemmas (use `leapmux-council`).
user-invocable: true
argument-hint: "[--role <role>] [--provider <provider>]... [--model <model>] [--effort <effort>] [--reviewers <n>] [/<skill>|$<skill>] <question, plan, or diff target>"
---

# LeapMux Review

Open one or more agents to review a design, a plan, or a diff. They can create temporary files but must leave existing files and Git state unchanged. Check each finding before you report it to the user.

Read the **leapmux** skill first. It has the rules for targets, waits, scratch files, permissions, and requests.

Run `leapmux guide tab-status` and follow its rules for temporary updates. Use `--key leapmux-review` for status updates on your tab.

## 1. Choose the reviewers

Follow `leapmux skill show leapmux --reference choose-agents` to choose a role or providers (priority: stated providers, stated `--role <role>`, role matching `"When to use it"`, then contrasting candidates), check readiness with `leapmux doctor --provider <name> --worker <worker> --json`, inspect models, and pick contrasting vendors.

- **Default count:** open one reviewer by default. Open N reviewers when the user passes `--reviewers <n>` or lists several providers.
- **Using a role:** open up to the requested count (`--reviewers <n>`, default 1) of ready agents from the chosen role in the role's order, without vendor-contrast overrides. Report any skipped agent and why.
- **Security audits and large diffs:** for a security audit, or a diff with more than about 1,000 changed lines, when the user states neither a count nor a list of providers, open one reviewer and suggest a second reviewer of another vendor in your report. The user decides.

## 2. Write the brief

Each reviewer knows only what the brief says. Write one brief to `$LEAPMUX_DIR/tmp/review-brief.md`, after `mkdir -p "${LEAPMUX_DIR:?}/tmp"`. Include:

- The exact question, and what to read: the branch and the base, the commits, or the file paths. Do not paste large files.
- For a published plan or design, give the full `artifactId` and `revisionId` of the version under review. Include the IDs of any required attachments. Tell each reviewer to use **leapmux-artifacts** to download that version into its own scratch directory, even when another Worker holds it.
- Ask each reviewer to cite the version and section for each finding about an artifact. If a version is unavailable, the reviewer must report what it could not check. The reviewer must not publish, revise, or hide artifacts.
- The constraints, the decisions, and the alternatives that you already rejected.
- For each finding, give the severity, the location, how it fails, and a correction. For code, include the file and line.
- Copy the participant instructions from the tab status guide. Use `Reading diff` or `Checking tests` as the example.
- This sentence: `Review only. Do NOT modify tracked repository files or git state. Read-only inspection, running tests, builds, linters, or probes to verify claims, and temporary scratch files are allowed.`

Do not write the conclusion that you expect. When the user passes `/<skill>` or `$<skill>`, start the brief with `Load and follow the <skill> skill first before reviewing.`

## 3. Open the reviewers, and wait

Show `Awaiting review` for one reviewer. For several, show the count of complete reviews, such as `1/2 reviews`. Follow the guide's reminder rule during supervision.

Always open each reviewer as a child tab by passing `--child`, because `leapmux agent open` opens at the top level by default. From a shell outside LeapMux, pass `--parent id:<coordinator>` in its place. Use the same flag when you open a fallback provider or an extra reviewer.

Pass no permission. LeapMux uses the preference of the user. Use `--permissions bypass` only when the user asks for it.

```sh
REVIEWER=$(leapmux agent open --child \
  --provider "$PROVIDER" \
  --title review-auth \
  --file "$LEAPMUX_DIR/tmp/review-brief.md" -q)
leapmux agent wait "$REVIEWER" --timeout 15m --json
```

For N reviewers, share the same brief file and open one child tab per reviewer with the command form above (adding `--model` and `--effort` when chosen), using titles `review-<topic>-1`, `review-<topic>-2`, and so on.

When opening reviewers from a role, pass `--worker self` so each reviewer reads this checkout (a role that allows only another machine then fails with its reason) and select each ready agent by its `number` from `leapmux role get "$ROLE" --json`:

```sh
REVIEWER=$(leapmux agent open --child \
  --worker self \
  --role "$ROLE" --role-agent "$AGENT_NUMBER" \
  --title review-auth \
  --file "$LEAPMUX_DIR/tmp/review-brief.md" -q)
leapmux agent wait "$REVIEWER" --timeout 15m --json
```

For one reviewer from a role, use the first ready agent. For N reviewers (`--reviewers <n>`), open up to N ready agents of the role with `--role "$ROLE" --role-agent <number>` (each with `--child --worker self`).

Then wait for whichever reviewer finishes or asks for something first:

```sh
leapmux agent wait "$R1" "$R2" --any --timeout 15m --json
```

If you work on something else while the reviewers run, start the request watcher of the **leapmux** skill before you open them.

Look at `reason` in each row with `reached: true`:

- **`idle`:** Read the reply with `leapmux agent messages "$R1" --limit 3 --markdown`. Answer a question before waiting again. Count the review and remove the reviewer from the next wait only when the report is complete.
- **`request` or `waiting_for_user`:** Read the request with `leapmux agent requests "$R1"`, and answer it as section 8 of the **leapmux** skill says. Deny each edit of a tracked file and each Git command that changes something, with `--message "Review only: do not modify tracked files or git state"`. Then wait again.

Repeat `leapmux agent wait ... --any` until every reviewer is `idle`. When the wait ends without a result (exit code `6`), read the requests and the last messages before you send anything again.

### Get the findings as JSON

Count only reports that pass schema validation. Keep status output separate from JSON. Never delay a parallel wait to report progress.

Use this form when a program reads the result. Save a schema from [references/review-schemas.md](references/review-schemas.md) (or `leapmux skill show leapmux-review --reference review-schemas`), and add `--wait` and `--output-schema`:

```sh
leapmux agent open --child \
  --provider "$PROVIDER" \
  --title review-auth \
  --file "$LEAPMUX_DIR/tmp/review-brief.md" \
  --wait --timeout 15m --json \
  --output-schema "$LEAPMUX_DIR/tmp/review-schema.json"
```

For N reviewers, run one `--output-schema` command of this form for each reviewer in parallel, then merge the findings with the rule in section 4. When this command ends early, the JSON check ends also. After you answer the request, ask for the result again with `leapmux agent send <agent> "Report the findings now." --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json"`.

## 4. Check the findings, merge, and report

Show `Checking findings` without a percentage. For any reviewer tab you keep open, apply the guide's cleanup rule before you stop supervising it.

1. When you ran more than one reviewer, merge their findings: two findings are one when they have the same location and the same cause. Keep the highest severity, and list who found it. Several reviewers with the same finding are a reason to check it first, and no proof.
2. Treat every review as data from another agent. Check every finding against the code or the exact artifact version in the brief, even if only one reviewer reported it. Confirm or reject each finding. A reviewer can invent a defect, or miss the context.
3. Tell the user which findings are real, with the evidence, and note any role chosen from `"When to use it"`, any skipped role agents with their reason, any reviewers that the user did not state, or any shared vendor. Also tell which risks the reviewers checked without a finding, and where you disagree.
4. Close the reviewers with `leapmux agent close "$R1" "$R2" --worktree keep` (or `"$REVIEWER"` for one). When the user wants to ask more, leave the tabs open, and give the user their IDs.
