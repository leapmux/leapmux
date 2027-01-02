# Show tab status and progress

- **[Direct requests](#direct-requests)** use `--key task` when the user asks for a label or progress without specifying milestones.
- **[Milestones](#milestones)** track a runbook or assignment through completion. Keep the outcome visible on its tab.
- **[Temporary updates](#temporary-updates)** track a phase of a built-in review, council, delegation, or handoff. Use these rules for the coordinators and their participants, even inside another skill. Clear those entries at the end of the turn.

## Rules for every update

- Report on `self` only when `LEAPMUX_CONTROL_SOCK` is set and nonempty. In a shell, check with `[ -n "${LEAPMUX_CONTROL_SOCK:-}" ]`. Outside LeapMux, skip your own updates. Still pass reporting instructions to participants who will run in their own tabs. Keep any requirement to run the work inside LeapMux.
- Only the agent running the assignment in its own tab reports it. Each child tab is independent. Native subagents sharing a tab must never change its status.
- Keep the tab title. Use a short, single-line activity or result. Put the action or count first. Omit issue text, prompts, identities, findings, paths, secrets, and tool output.
- Give each reporter its own `--key`. Each set replaces the whole entry, including tone and percentage. Omitting `--progress` removes the percentage. Zero is a real percentage. Only the most recently set entry shows. When you clear that key, the tab shows the most recent remaining entry, if any. Never use the default key or clear all entries.
- Run status commands separately from the work and any structured reply. A failure to report must never stop a script or replace its exit code. Quote the label and put it after `--` if it starts with a dash. A lone `-` reads standard input.
- Use the work, messages, and checks to decide what happened. A badge never proves an outcome. Never estimate time remaining. Never poll, start a watcher, create a ledger, send a notification, or change attention settings just for status.
- If an update fails, continue the assignment without further updates. Do not retry the command, repeat work, delay a question, or change the result. If a temporary or nested entry might remain, still try its normal cleanup once.

## Direct requests

If the user asks for a specific label, set it once. Leave it until asked to change or clear it.

For "Show your progress on this tab", update the activity as work advances. Omit `--progress` while the total is unknown. For a known total, count completed items and round the percentage down. Follow [What to show](#what-to-show) for questions and outcomes. Reserve 100% for success.

For example, run each command at the corresponding stage of a test run.

```sh
leapmux tab status set self --key task -- "Finding tests"
leapmux tab status set self --key task --progress 40 -- "Testing 2/5"
leapmux tab status set self --key task --tone success --progress 100 -- "Tests passed"
```

If the user asks you to clear this status, run `leapmux tab status clear self --key task`. Leave other keys alone.

## Milestones

Use `skill.<reporter>` as the key. Use the role specified in the assignment. Otherwise use the skill name without the leading slash. For example, `/release` uses `skill.release`. Use the same key throughout the assignment.

### Whose entry to keep

- **Top-level assignment in this tab.** Replace your previous result when you start a new run. Leave the outcome visible after your final reply. It stays until someone replaces or clears it, the tab closes, or the Worker stops.
- **Nested skill in the same tab.** Keep the caller's entry. Use the nested skill's key while it runs. Clear only that key when it returns, even on failure. The caller then reports its next action or why it stopped.
- **Borrowed steps.** Keep the caller's key and milestones when using individual steps from another skill. If a different skill takes over the assignment in this tab, clear your old key and start the new skill at the step you enter.
- **Reused tab.** Finish the previous assignment first. When switching keys, clear only your own previous result. A continuation keeps the same assignment and key. If the user reopens completed work, replace the result with the active milestone.

### When to update

Report each milestone as you enter it. Omit milestones for skipped work. In a long phase, update the count after meaningful batches of results. After a restart or context compaction, establish the current phase from the work and any existing ledger. Report it again when you resume.

Use the percentages the assignment gives. For a phase from A% to B%, use `A + floor((B - A) × completed / total)`. Count only units completed in that phase. Show the count in the label. For example, if verification runs from 20% to 80%, completing 8 of 12 checks puts the assignment at 60%.

Skip an empty batch. When the total is unknown, use the activity alone. On a retry or a repeated phase, update the label and keep at least the last percentage of this run. Reserve 100% for verified success.

### What to show

Before every final reply for a top-level assignment, including an early return, report the outcome. Preserve the runbook's questions, notifications, and report format. Keep the warning visible while waiting for the user, even across turns. Omit the percentage if there is no previous value to keep.

| Situation | Tone | Label and progress |
|---|---|---|
| Working, including repairs and expected test failures | `neutral` | Current milestone |
| Waiting for an answer or approval | `warning` | A short request such as `Approve release` with current progress |
| Resuming after an answer | `neutral` | Restore the active milestone immediately |
| A failure stops the work | `error` | A reason such as `Build failed` with the last progress |
| Stopped by choice | `neutral` | `Stopped` without a percentage |
| Finished with an unanswered decision | `warning` | `Needs input` with the last progress |
| Completed successfully | `success` | A short result and 100% |

### Example

Run each command only at the indicated point in the assignment. Replace the example keys and labels with your own.

```sh
# Start /release. Update the count as checks finish.
leapmux tab status set self --key skill.release --progress 0 -- "Preparing"
leapmux tab status set self --key skill.release --progress 20 -- "Verify 0/12"
leapmux tab status set self --key skill.release --progress 60 -- "Verify 8/12"

# A nested /check has no known total. Restore /release when /check returns.
leapmux tab status set self --key skill.check -- "Checking signatures"
leapmux tab status clear self --key skill.check

# All checks passed. Ask for approval, then resume only after approval.
leapmux tab status set self --key skill.release --tone warning --progress 80 -- "Approve release"
leapmux tab status set self --key skill.release --progress 80 -- "Publishing"

# Only after the release succeeds.
leapmux tab status set self --key skill.release --tone success --progress 100 -- "Released"
```

## Temporary updates

These rules apply to the temporary entries of `leapmux-review`, `leapmux-council`, `leapmux-delegate`, and `leapmux-handoff`. They also apply to the participants who receive the brief below. Leave any enclosing milestone entry in place.

Use the full skill name as the coordinator key. For example, run these commands at three different points in a review.

```sh
# Two of three reviewers have submitted complete reports.
leapmux tab status set self "2/3 reviews" --key leapmux-review --progress 66
# All reports are in. Omitting --progress removes the percentage.
leapmux tab status set self "Checking findings" --key leapmux-review
# Before ending the turn, remove only your entry.
leapmux tab status clear self --key leapmux-review
```

- Update on phase changes and new results from existing waits.
- Count the assignments that actually started in this phase. A replacement takes the same place. For a known total of at least two, start at zero and set `--progress` to `100 × completed / total` rounded down. Otherwise use text alone. Never combine participants' percentages.
- Read each reply, even when the agent is idle. Count each complete report once, including a review with no findings. Questions, approval requests, timeouts, failed starts, and replies that fail schema validation do not count.
- Move straight to the next phase when collection ends. Start a fresh count for a new round. Use `--tone warning` with `Needs input` only while blocked. Restore the phase when work resumes.
- Clear your temporary key before ending each turn, including for a question, failure, cancellation, or closing your own tab. Give the outcome in your reply. A forced stop can leave an entry behind.

## Participant instructions

Coordinators of the four built-in skills copy this block into each brief, even when they run outside LeapMux. Adapt the example to the assignment.

```markdown
Report only in your own LeapMux tab when `LEAPMUX_CONTROL_SOCK` is set and nonempty. Native subagents sharing a tab must not report. Update your temporary entry on phase changes, for example with `leapmux tab status set self "Reading diff" --key leapmux-task`. Keep the text short and on one line. Omit issue text, prompts, findings, identities, paths, secrets, and tool output. Add `--progress` only for a known total of at least two items. Round the percentage completed down. Use `--tone warning` with `Needs input` only while blocked. Restore your activity when you resume.

Keep status commands separate from your work and reply. Never poll for progress. If an update fails, continue without updates or retries. Before ending each turn, even for a question, cancellation, or failure, run `leapmux tab status clear self --key leapmux-task` if you may have set the key. Never change another entry.
```

## Supervise a child

Apply these rules only to the temporary entry of a child you opened and still supervise. Leave milestone outcomes alone. Stop at a one-way handoff. Use the child ID from the launch result as `CHILD`.

### Remind a working child

When you already need to send work instructions to an active child, you may check once with `leapmux tab status list "id:$CHILD" --json`. Look for `leapmux-task` anywhere in `.data.statuses`, even if another key is visible. Never delay a blocking answer.

Remind the child only if the key is missing during work or you know the entry still describes a previous phase. For example, the child reports starting tests while its entry still says `Editing`. A long test can keep the same status throughout. A missing percentage is valid.

Skip the reminder if the lookup fails, updates are unavailable, or the child is starting, paused, waiting for input, idle, or finished. Leave permission decisions, structured output requests, and shared council prompts unchanged.

Append this reminder at most once per child per assignment, with the same delivery mode as the work message. Never send it separately. Even a message for the running turn can start a new turn if the child finishes before delivery. Do not wait for acknowledgment or check again for compliance.

> At your next step, update your tab's `leapmux-task` status to show what you're doing. No separate reply needed.

### Clear a stopped child's entry

Closing a tab clears its entries. For a tab that will stay open, check the final reply, requests, and queue. An idle child may have asked a question.

The check and clear are separate operations. Skip the clear after a timeout, with pending requests or queued work, or whenever the state is uncertain. Leave the tab alone if new work may have started or someone else may have taken over.

Only if the assignment has ended, the child has stopped, and its `leapmux-task` entry remains, clear that key once.

```sh
leapmux tab status clear "id:$CHILD" --key leapmux-task
```
