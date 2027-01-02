---
name: leapmux-delegate
description: Split an engineering task across parallel LeapMux agents in isolated git worktrees, wait without polling, check overlap, verify a combined snapshot, and integrate or clean up their results. Use when work decomposes into disjoint code edits across multiple LeapMux agents. Do not use for trivial single-file changes, local read-only research that native subagents handle, one-way handoffs (use `leapmux-handoff`), or read-only reviews (use `leapmux-review`).
user-invocable: true
argument-hint: "[--provider <provider>] <task or work breakdown>"
---

# LeapMux Delegate

You are the coordinator. Split the task, give each part to an agent in its own Git worktree, answer their questions, and test the combined result before you merge it.

Read the **leapmux** skill first. It has the rules for targets, messages, waits, scratch files, permissions, and the removal of a worktree. This skill does not repeat them.

Run `leapmux guide tab-status` and follow its rules for temporary updates. Use `--key leapmux-delegate` for status updates on your tab. Show `Splitting task` while you divide the work.

## 1. Split the task

1. Look at the present state:

   ```sh
   leapmux worker list
   leapmux agent providers --json
   leapmux git status
   ```

   To honor a provider, model, or effort that the user states and verify readiness before opening tabs, follow steps 1 and 3 of `leapmux skill show leapmux --reference choose-agents`. A role that fits the work gives the agent its instructions, its program, and its permissions.

2. Split the task into parts that share no file. Two agents must never edit the same file at the same time. When two parts need the same file, give both parts to one agent, or do the shared change yourself first.
3. Check that nobody edits these files now. Repeat `--path` for each area, and use the branch that you will merge into as the base:

   ```sh
   leapmux worktree overlap --base main --path 'src/parser/**' --path 'docs/cli/**' --json
   ```

   When the result says that the coverage is not complete, find the missing checkout before you say that the parts are independent. The worktree coordination reference of the **leapmux** skill explains the result.

Agents on another Worker need `--worker <worker>` and the absolute path of the repository there, as `--dir`. Run the check once for each Worker.

## 2. Write one brief for each agent

Give agents who need the same published input the same `artifactId` and `revisionId`. Choose the version once, before you open the agents. For a group, specify the versions of the files each agent needs. See **leapmux-artifacts**.

An agent knows only what its brief says. Write each brief under `$LEAPMUX_DIR/tmp/` from this template:

```markdown
## Owned Scope
- Edit only: `<exact directories or files>`
- Do NOT modify: `<shared files, and the files of other agents>`

## Goal
<What the user gets, and what must stay true>

## Context
- Base branch: `<branch>`
- Read first: `<paths>`
- Published input, if any: <purpose>, artifactId `<full ID>`, revisionId `<full ID>`
- Use leapmux-artifacts to read that version in your own scratch directory. Report a missing version to the coordinator.
- Decisions already made: `<constraints>`

## Verification Required Before Reporting Done
Run these exact commands, and report their results:
1. `<targeted test command>`
2. `<lint or type check command>`

Commit your work on your branch.

## Output Format
Report:
1. The files that you changed, and why
2. Each check that you ran, with its exact result
3. For each result you published, its artifactId and revisionId. For a group, include the groupId and the IDs of the required files.
4. Open problems and assumptions

## Tab status
<Insert the participant instructions from the tab status guide. Use Editing or Testing as the example.>

## Reaching the Coordinator
- When a question blocks you, send it with `leapmux agent send parent "..."`, and end your turn. The answer arrives as your next message.
- When the coordinator must know a fact before you finish, send it the same way, and continue. Do not pass `--queue`, because the coordinator then reads it only after its own turn ends.
- When a permission prompt pauses you, wait. The coordinator sees it.
```

## 3. Open the agents

If you work on something else while the agents run, start the request watcher of the **leapmux** skill first.

Always open each delegated agent as a child tab by passing `--child`, because `leapmux agent open` opens at the top level by default. From a shell outside LeapMux, pass `--parent id:<coordinator>` in its place. Use the same flag for each further agent and each fallback replacement.

Pass no permission. LeapMux uses the preference of the user. Use `--permissions bypass` only when the user asks for it.

```sh
OPEN1=$(leapmux agent open --child \
  --provider "$PROVIDER" \
  --worktree feat/parser-fix --base main \
  --title parser-fix \
  --file "$LEAPMUX_DIR/tmp/brief-parser-fix.md" --json)

OPEN2=$(leapmux agent open --child \
  --provider "$PROVIDER" \
  --worktree feat/cli-docs --base main \
  --title cli-docs \
  --file "$LEAPMUX_DIR/tmp/brief-cli-docs.md" --json)

A1=$(jq -er '.data.id' <<< "$OPEN1")
A2=$(jq -er '.data.id' <<< "$OPEN2")
W1=$(jq -er '.data.worker_id' <<< "$OPEN1")
```

Then record the checkout of each agent. The later steps need its absolute path:

```sh
CHECKOUT1=$(leapmux agent get "id:$A1" --json | jq -er '.data.working_dir')
CHECKOUT2=$(leapmux agent get "id:$A2" --json | jq -er '.data.working_dir')
```

## 4. Supervise

Show the count of complete reports, such as `1/3 reports`, or `Awaiting report` for one agent. Count each assignment once. Apply the guide's reminder rule only when you already need to send instructions.

Wait for the first agent that finishes or asks for something:

```sh
leapmux agent wait "$A1" "$A2" --any --timeout 20m --json
```

Look at `reason` in each row with `reached: true`:

- **`idle`:** The agent finished its turn. Read its report with `leapmux agent messages "$A1" --limit 3 --markdown`. The report can end with a question. When the work is complete, take the agent out of the next wait.
- **`request` or `waiting_for_user`:** Read the request with `leapmux agent requests "$A1"`, and answer it as section 8 of the **leapmux** skill says. The files in **Owned Scope** decide: approve an edit inside it, and deny an edit outside it, with the reason.

Repeat with the other agents. Meanwhile:

- **An agent leaves its scope, or asks a question in a message:** answer with `leapmux agent send "$A1" "..."`.
- **The wait ends without a result (exit code `6`):** look before you send anything again: `leapmux agent tree`, `leapmux agent requests children`, and the last messages.
- **An agent does not start:** close its tab. Do not replace a stated provider silently — tell the user which one is left out, and open a new tab on another provider with `--child` (or `--parent id:<coordinator>`) only for a place that the user did not state.
- **A long task:** follow the edits of both checkouts, and stop when your supervision ends:

  ```sh
  leapmux worktree overlap --base main "$CHECKOUT1" "$CHECKOUT2" --check-merge --follow --json
  ```

## 5. Check the results

Show `Checking diffs` while you verify reports and `Testing merge` while you test the combination. Show `Awaiting fixes` during corrections. Resume the relevant check when the agent reports back.

Verify each report. Use **leapmux-artifacts** to check the versions the agents reported, including results on other Workers. Read each diff yourself and compare it with the brief:

```sh
leapmux git status --worker "id:$W1" --dir "$CHECKOUT1"
leapmux git diff --worker "id:$W1" --dir "$CHECKOUT1" --base main
```

The diff compares the checkout with the present `main`. It leaves out new files that Git does not track, which `git status` lists. When `main` moved after you opened the agent, the diff also shows the new commits of `main`, in reverse.

Then test the combination, in the order in which you will merge. Replace `npm test` with the checks of the project:

```sh
SNAP=$(leapmux worktree preview --worker "id:$W1" --dir "$CHECKOUT1" --base main "$CHECKOUT1" "$CHECKOUT2" -q)
leapmux worktree verify --worker "id:$W1" --snapshot "$SNAP" --require-current -- npm test
```

Stop at each failure, and give the correction to the agent that owns the file. The integration verification reference of the **leapmux** skill explains conflicts, uncommitted changes, and a lost connection. A snapshot holds checkouts of one Worker only. Review the work of another Worker separately until its branch is on the same Worker.

## 6. Integrate and clean up

Show `Integrating` only during authorized integration. If any child tab must stay open, apply the guide's cleanup rule before you stop supervising it.

1. Merge or cherry-pick only when the user authorized it.
2. Run the checks again on the integrated branch. The resolution of a conflict can change the result.
3. Close the agents, and keep the checkouts:

   ```sh
   leapmux agent close "$A1" "$A2" --worktree keep
   ```

4. Remove each checkout whose work is in the integrated branch:

   ```sh
   leapmux worktree inspect "$CHECKOUT1" --worker "id:$W1"
   leapmux worktree remove "$CHECKOUT1" --worker "id:$W1"
   ```

   The command also deletes the branch. It refuses to delete a commit that no other local branch, tag, or remote-tracking ref holds. After a cherry-pick, pass `--keep-branch`. Pass `--force` only when the user asks for it. Section 8 of the **leapmux** skill gives the full rule.

Report to the user: what each agent changed, the checks that you ran with their results, and what is open.
