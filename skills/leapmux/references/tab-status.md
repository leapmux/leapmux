# Tab status

Show the current phase on your own tab. Each participant reports its own activity. Outside a LeapMux tab, skip your own updates but still give participants the instructions below.

## Report the current phase

Use the full skill name as your coordinator key. Keep the tab title. Put the count or the most useful words first because space is short. Use one line. Leave out prompts, findings, identities, paths, and secrets.

For example, run these commands at three different points in a review.

```sh
# Two of three reviewers have submitted complete reports.
leapmux tab status set self "2/3 reviews" --key leapmux-review --progress 66
# All reports are in. Omitting --progress removes the percentage.
leapmux tab status set self "Checking findings" --key leapmux-review
# Before ending the turn, remove only your entry.
leapmux tab status clear self --key leapmux-review
```

- Update on phase changes and new results from existing waits. Never poll, start a progress watcher, send notifications, or change attention settings for status updates. Use requests, replies, and checks to decide what to do.
- Count the assignments that actually started in this phase. A replacement takes the same place. For a known total of at least two, start at zero and set `--progress` to `100 × completed / total` rounded down. Otherwise use text alone. Never combine participants' percentages or estimate time remaining.
- Read each reply, even when the agent is idle. Count each complete report once, including a review with no findings. Questions, approval requests, timeouts, failed starts, and replies that fail schema validation do not count.
- Move straight to the next phase when collection ends. Start a fresh count for a new round. Use `--tone warning` with `Needs input` only while blocked. Restore the phase when work resumes.
- Only the latest entry shows. Clear your key before ending a turn, including for a question, failure, cancellation, or closing your own tab. This reveals any previous entry. Never use the default key or clear all keys. Give the outcome in your reply.
- Run status commands separately from work commands and structured replies. If updates fail, continue the work without further updates. Preserve its result and never repeat a launch because of a status failure. Try to clear your key if a write might have succeeded. A forced stop can leave an entry until someone replaces or clears it, the tab closes, or the Worker stops.

## Participant instructions

Copy this block into each brief. Adapt the example to the assignment.

```markdown
In a LeapMux tab, report your current activity on phase changes with `leapmux tab status set self "Reading diff" --key leapmux-task`. Keep the text short and on one line. Omit prompts, findings, identities, paths, and secrets. Add `--progress` only for a known total of at least two items. Round the percentage completed down. Use `--tone warning` with `Needs input` only while blocked. Restore your activity when you resume.

Keep status commands separate from your work and reply. If an update fails, continue without updates. Before ending each turn, even for a question, cancellation, or failure, run `leapmux tab status clear self --key leapmux-task` if you may have set the key. Never change another entry.
```

## Supervise a child

Apply these rules only to a child you opened and still supervise. Stop at a one-way handoff. Use the child ID from the launch result as `CHILD`.

### Remind a working child

When you already need to send work instructions to an active child, you may check once with `leapmux tab status list "id:$CHILD" --json`. Look for `leapmux-task` anywhere in `.data.statuses`, even if another key is visible. Never delay a blocking answer.

Remind the child only if the key is missing during work or you know the entry still describes a previous phase. For example, the child reports starting tests while its entry still says `Editing`. A long test can keep the same status throughout. A missing percentage is valid.

Skip the reminder if the lookup fails, updates are unavailable, or the child is starting, paused, waiting for input, idle, or finished. Leave permission decisions, structured output requests, and shared council prompts unchanged.

Append this reminder at most once per child per assignment, with the same delivery mode as the work message. Never send it separately. Even `--steer` can start a new turn if the child finishes before delivery. Do not wait for acknowledgment or check again for compliance.

> At your next step, update your tab's `leapmux-task` status to show what you're doing. No separate reply needed.

### Clear a stopped child's entry

Closing a tab clears its entries. For a tab that will stay open, check the final reply, requests, and queue. An idle child may have asked a question.

The check and clear are separate operations. Skip the clear after a timeout, with pending requests or queued work, or whenever the state is uncertain. Leave the tab alone if new work may have started or someone else may have taken over.

Only if the assignment has ended, the child has stopped, and its `leapmux-task` entry remains, clear that key once.

```sh
leapmux tab status clear "id:$CHILD" --key leapmux-task
```
