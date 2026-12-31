---
name: leapmux-handoff
description: Transfer an in-progress task cleanly to another LeapMux agent — via a fresh cloned-config fork (`--fresh`), a fresh worktree agent, another Worker, or a native history fork of an idle agent — with snapshot evidence, decisions, file paths, and acceptance criteria. Use for one-way handoffs or switching providers/machines. Do not use for supervised parallel fan-out (use `leapmux-delegate`) or read-only second opinions (use `leapmux-review`).
user-invocable: true
argument-hint: "[--provider <provider>] [--worker <worker>] [--worktree <branch>] [instructions]"
---

# LeapMux Handoff

Give your task to another agent. The new agent must continue at once: it does not explore again, and it does not lose a decision of the user.

Read the **leapmux** skill first. It has the rules for targets, permissions, and scratch files.

Run `leapmux guide tab-status` and follow its rules for temporary updates. Use `--key leapmux-handoff` for status updates on your tab. Use text alone. Clear your key on success or failure, before you stop or close your tab.

## 1. Choose the kind of handoff

| The user wants | Do this |
|---|---|
| A clean session with the same provider, model, and settings, the permission mode included, on your Worker or on another one | `leapmux agent fork self --fresh`, with a brief |
| Another provider in the same tab position, requested by the owner | Prepare the brief and follow [Replace the source in place](#replace-the-source-in-place). |
| Another provider in a new tab, on your Worker or on another one | `leapmux agent open`, with a brief |
| A copy of the conversation | `leapmux agent fork <agent>` of an idle agent, with no brief |

- **You cannot copy your own conversation while you work.** Your turn runs, so `leapmux agent fork self` without `--fresh` fails. The user or another tab can do it after your turn ends.
- **Some providers copy a conversation only into the same directory.** For Antigravity CLI, Command Code, DeepSeek Harness, Hermes, Qoder CLI, and ZCode, a fork with `--worktree` or with another `--dir` fails. Omit both flags, or use `--fresh` with a brief.
- **When only a command must run on another machine,** keep the task. Use `leapmux worker exec`, or `leapmux worktree verify` with `--on`. The remote execution and integration verification references of the **leapmux** skill explain both.

Look at the present state before you write the brief:

```sh
leapmux git status
leapmux agent providers
leapmux worker list
```

When the user states a provider, model, or effort, or before opening another provider on a Worker, follow steps 1 and 3 of `leapmux skill show leapmux --reference choose-agents`. A role that fits the work gives the agent its instructions, its program, and its permissions.

## 2. Write the brief

For a fresh session, show `Writing brief`. For a copy of the conversation, skip the brief and go to section 3.

Write it to `$LEAPMUX_DIR/tmp/handoff-brief.md`, after `mkdir -p "${LEAPMUX_DIR:?}/tmp"`.

- **Keep the scope of the user.** An investigation stays an investigation, and a plan stays a plan. Do not turn it into an implementation.
- **Report only checks that you ran** in this worktree, with their results. List every other check under Remaining Work.
- **Commit, or list the uncommitted changes.** A new worktree starts from a commit, so it does not contain uncommitted changes or untracked files.
- **Published plans and files.** Give the full `artifactId` and `revisionId` of each version the new agent needs, including each approved mockup or screenshot. Include the source Worker if known. Tell the agent to download those versions with **leapmux-artifacts**. This works across Workers without a separate file copy.
- **Unpublished files.** Git does not track scratch files under `$LEAPMUX_DIR`. On the same Worker, give absolute paths in the brief and in the plan's links. These paths work only while your checkout exists. For another Worker, transfer the required files as in [section 3](#3-open-the-new-agent).
- **Give the first command.** It must be safe to run, and show the state.
- Write no secrets.

Use this template, and leave out a section that has no content:

```markdown
## 1. Goal & Scope
- Objective: <exact user goal>
- Mode: <implement | investigate-only | plan-only | review-only>
- Acceptance criteria:
  - <criterion 1>
  - <criterion 2>

## 2. Current State
- Repository or worktree path: <path>
- Branch and HEAD commit: <branch> (<short sha>)
- Uncommitted changes: <clean | list of modified and untracked files>
- Checks that ran and passed in this worktree: <exact commands and results, or "None yet">

### Integration evidence
<Only after `leapmux worktree preview` or `leapmux worktree verify`>
- Source Worker, base, branches in merge order, and what the snapshot excludes
- Snapshot ID and run ID, and when the snapshot expires
- Exact command, and the result of each Worker, with unknown results
- To look at it again: `leapmux worktree status --worker id:<source-worker-id> <run-id>`. A result covers only its snapshot, not the present checkout.

## 3. Key Files & Symbols
- `<path/to/file>` — <why it matters>
- `<path/to/test>` — <what it covers>
- Published input: <purpose>, artifactId `<full ID>`, revisionId `<full ID>`, source Worker `<Worker ID>`
- Read that exact version with leapmux-artifacts. Report any missing input before relying on it.
- Unpublished inputs: <absolute paths accessible to the new agent>

## 4. Decisions & Constraints
- <decision or preference of the user>
- <what must stay true>
- <Insert the participant instructions from the tab status guide for the new agent's own work.>

## 5. What Was Tried / Ruled Out
- <approach, and the exact reason why it failed>

## 6. Remaining Work
First safe command to run:
`<status, diff, or test command that changes nothing>`

Ordered next steps:
1. <step 1>
2. <step 2>

## 7. Verification Commands
Run before you report that the work is complete:
- `<targeted tests>`
- `<lint or type check>`
```

## 3. Open the new agent

### Replace the source in place

Write the brief in section 2. If you are the source agent, give the user the source tab ID, the requested provider, and the brief. Clear your status key and end your turn. The Worker refuses calls from the source and callers that act for it through its descendants or Automation runs.

Ask the Worker owner to apply the handoff from their shell. Another eligible agent acting for that owner can apply it if it has both `agent:write` and `workspace:write` and the user requested the replacement. Pass the brief as the value of `--note`.

```sh
leapmux agent failover <agent> --provider <provider> --note "<brief>"
```

LeapMux keeps the previous transcript and transfers portable queued input. It reports input tied to the previous session as undelivered. After the command succeeds, use section 4.

### Open or fork into a separate tab

Show `Copying files` only during a transfer. Show `Opening agent` when you open or fork the agent.

Open it at the top level with `--top-level`, because it takes over the task and does not report to you.

Pass no permission. LeapMux uses the preference of the user. Use `--permissions bypass` only when the user asks for it.

**Same provider, clean session:**

```sh
leapmux agent fork self --fresh --top-level \
  --worktree feat/next-phase \
  --title handoff-impl \
  --file "$LEAPMUX_DIR/tmp/handoff-brief.md"
```

Omit `--worktree` to continue in the same directory, for example with uncommitted changes. Then stop your own edits, because both agents see the same files.

**Another provider on your Worker:**

```sh
leapmux agent open --top-level \
  --provider codex \
  --worktree feat/next-phase \
  --title handoff-impl \
  --file "$LEAPMUX_DIR/tmp/handoff-brief.md"
```

**Another Worker:** the other machine has its own copy of the repository, so your commits must reach it first. Push your branch only when the user authorized it. Then fetch it there, and start the new worktree from it. Replace `/srv/app` with the absolute path of the repository on that Worker, and `feat/parser` with your branch:

```sh
leapmux agent providers --worker name:build-box
leapmux worker exec name:build-box --dir /srv/app -- git fetch origin
leapmux agent fork self --fresh --top-level \
  --worker name:build-box --dir /srv/app \
  --worktree feat/next-phase --base origin/feat/parser \
  --title handoff-build \
  --file "$LEAPMUX_DIR/tmp/handoff-brief.md"
```

- **Your provider is not in the list, or the user wants another one:** replace `agent fork self --fresh` with `agent open`, and add `--provider codex`.
- **You run with the Bypass preset:** the fork copies it. Add `--permissions smart`, unless the user authorized Bypass on that Worker.

For unpublished files, including attachments that a published plan links by local path, get the user's authorization for the transfer. Follow the remote execution reference of the **leapmux** skill. Copy these files before opening the new agent.

1. Put the unpublished files into one directory, such as `$LEAPMUX_DIR/tmp/handoff-files`.
2. For a local copy of an unpublished plan, update the links to the destination paths, such as `/srv/app/.leapmux/plans/parser/login.png`. For an approved artifact, keep the version intact and map the links to the destination paths in the brief.
3. Copy the directory. The destination must not exist yet:

   ```sh
   leapmux file put --worker name:build-box -r --mkdir \
     "$LEAPMUX_DIR/tmp/handoff-files" /srv/app/.leapmux/plans/parser
   ```

4. Write the new paths into the brief.

**A copy of the conversation,** from another tab or a shell, when the source agent is idle:

```sh
leapmux agent fork <agent> --top-level \
  --title handoff-impl \
  "Continue with phase 2, with the design that we agreed on."
```

## 4. Report, and stop

1. Tell the user the ID, the title, and the Worker of the new agent, and its branch or path.
2. End your work on the task. Do not wait for the new agent, and do not check its progress.

Leave the new tab's status to the new agent. A one-way handoff needs no reminders or cleanup on its tab.

Only when the user asks for it:

- Supervise the new agent. Open it with `--child`, and follow sections 6 and 8 of the **leapmux** skill. Apply the tab status guide's reminder and cleanup rules while supervising it.
- Show its tab with `leapmux agent reveal <id>`.
- Close your own tab.
