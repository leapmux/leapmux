# Delegated Agent Brief Template & Recovery Checklist

Write one file per delegated agent and pass it with `leapmux agent open --child --no-focus --prefer-permissions smart --file <path>`.

From an external shell, use `--parent id:<coordinator>` in place of `--child`. Record the returned tab ID.

## Brief Template

```markdown
## Owned Scope
- Edit only: `<exact directories or files>`
- Do NOT modify: `<shared or other-agent files>`

## Goal
<Concrete user outcome and invariants to preserve>

## Context
- Base branch: `<branch>`
- Relevant entry points to read first: `<paths>`
- Constraints / decisions already made: `<constraints>`

## Verification Required Before Reporting Done
Run these exact commands and include their results:
1. `<targeted test command>`
2. `<lint or typecheck command>`

## Output Format
Report:
1. Files changed and why
2. Verification commands run and exact pass/fail results
3. Any blockers or assumptions needing coordinator review

## Reaching the Coordinator
- If a question blocks you, send it with `leapmux agent send parent "..." --steer`, then end your turn. The answer arrives as your next message.
- If a provider permission request or question pauses your turn, the coordinator's watcher alerts it. Continue once the coordinator resolves the request.
- A fact that the coordinator needs before you finish: run `leapmux agent send parent "..." --steer`, and continue. Without `--steer`, the coordinator reads it only after its own turn ends.
```

## Stall and Failure Triage Checklist

When `leapmux agent wait` returns exit code `6` (timeout or closed) or an agent stops making progress:

1. Check live status: `leapmux agent tree` (or `leapmux agent list --parent self`)
2. Check pending prompts: `leapmux agent requests <agent>`
3. Read recent output: `leapmux agent messages <agent> --limit 5 --markdown`
4. Decide the next step (acting by explicit `<handle>` from `agent requests`, then resuming `agent wait` on remaining active IDs):
   - Safe in-scope permission (owned slice, tests/builds/probes, temp/gitignored files, benign contextual fetches) → `leapmux agent approve <agent> <handle>`
   - Edit to tracked files outside owned slice → `leapmux agent deny <agent> <handle> --message "..."`
   - Pending question you can answer → `leapmux agent answer <agent> <handle> ...`
   - Destructive, irreversible, secret-touching, or external-mutating permission → escalate to the user
   - Agent wandered off scope → `leapmux agent send <agent> "..." --steer`
   - Provider failed to start → close the failed tab (`leapmux agent close <agent>`) and relaunch on an available provider from `leapmux agent providers` with `--child` (or `--parent id:<coordinator>`)
