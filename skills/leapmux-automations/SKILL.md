---
name: leapmux-automations
description: Create, change, test, pause, or explain LeapMux Automations for recurring tasks and problem checks. Activate when the user asks for something that repeats or reacts to a condition — such as "every morning", "each Monday", "whenever CI fails", "watch this and fix it", "keep the dependencies current", or "change, pause, or explain an automation". Do not activate for a single delayed message (`leapmux agent send --at`) or one-off work that belongs to the present task.
user-invocable: true
argument-hint: "<schedule, check to watch, or automation to create, change, pause, or diagnose>"
---

# LeapMux Automations

An Automation starts an agent or runs a terminal command on a schedule, when a check finds a problem, or on a webhook. Each Automation lives on one Worker and has its own workspace. Each run opens a tab.

## 1. Is an Automation right?

| The user wants | Do this |
|---|---|
| Something that repeats, or that reacts to a problem | An Automation. It outlives you. |
| One message or one look later | `leapmux agent send self "<text>" --at <time>` |
| Something in this session only | Do it yourself |

## 2. Look first

Run `leapmux automation list` and `leapmux role list --dir <working_dir> --json` before you create anything. Change an existing Automation that fits, and do not write a second one for the same purpose. Checking roles inspects both account roles and repository roles in `.leapmux/conf/roles.yaml`:

- If the user requested a role, use that role. If it does not exist, report that and list the available roles instead of substituting another one.
- Otherwise, match an existing role whose `"When to use it"` (`when`) description fits the task.

```sh
leapmux automation list
leapmux automation list --worker <worker> --json
leapmux role list --dir <working_dir> --json
```

## 3. The event

A webhook event starts a run from outside LeapMux. Choose a Doorbell for an
empty request to an online Worker. Choose a sealed mailbox when you need to
send a body or deliver while the Worker is offline. The Hub holds sealed
events for up to 24 hours.

Set the event's signing secret with `leapmux automation webhook secret set`
using protected standard input, or use `rotate` to generate a secret. The
Worker stores the secret outside the Automation file. Check delivery results
with `leapmux automation webhook deliveries`.

Use `leapmux automation fire` for a Doorbell. Use `fire --seal` to submit a
sealed event, or run `leapmux automation relay` beside the producer. Connect
to the Worker once to establish its key pin before sealing while it is offline.

An Automation needs 1 to 20 events. Each event is a **time**, a **check**, or a **webhook**:

- **Time:** a schedule such as `daily 09:00`, `weekdays 09:00`, `mon 09:00`, `mon,thu 14:30`, or a 5-field cron expression. Set `zone` (IANA name such as `UTC` or `Asia/Seoul`, otherwise the Worker's zone), optional `random_delay` (`0` to `60m`), and `missed` (`run-once` default, or `skip`).
- **Check:** a command that runs every `every` interval (default `10m`), optionally in a specific `shell`, with a short `title`.
- **Webhook:** an external trigger with `mode` (`doorbell` or `mailbox`), optional `signature_header` (sealed mailbox only), `max_runs_per_hour`, and `dedup_window_seconds`.

Several events mean **OR**: each event starts its own run. Combine conditions with **AND** inside one command using `&&`.

**Overlapping runs:** While a run is working, its own check waits until the run ends and then waits 30 minutes before checking again; an overlapping time schedule records `Skipped` and advances to the next planned time instead of queuing. When runs share a folder (no `worktree` and not `scratch: true`), only one run of the Automation works at a time, so other events wait (checks) or record `Skipped` (schedules). With `worktree` or `scratch: true`, other events of the same Automation keep running in parallel.

**`only_if` (optional):** one command for the whole Automation that runs directly before each run (except `leapmux automation run`). Its exit codes are the **opposite** of a check:

| Command | Exit `0` | Exit `1` | Exit `2`..`125` | Exit `126`+ |
|---|---|---|---|---|
| `check` | No problem | Problem: start a run | Problem: start a run | Could not look (error) |
| `only_if` | Condition met: start the run | Condition not met: skip | Condition failed (error) | Condition failed (error) |

## 4. A good check

Read [references/checks.md](references/checks.md) (or run `leapmux skill show leapmux-automations --reference checks`) for tested multi-shell check commands and three complete YAML files.

Every check command must obey these rules:

- **Distinguish "no answer" from "a problem":** exit `0` for no problem, `1` to `125` for a problem, and `126` or more when the check could not look. **A command that asks another machine must end with `exit 126` when it gets no answer.** Otherwise a network drop or expired sign-in wakes an agent at night.
- **Print what the agent needs:** print what is wrong, where it happened, and a link. Only an agent run receives the last 4 KB of output.
- **Prevent repeat runs while a fix waits:** while a problem stays, the next run starts 30 minutes after the last one, and LeapMux pauses the event after 3 runs. **When the fix waits for the user, such as in a pull request, the check must count that open pull request as "no problem" (`exit 0`).**
- **Use a YAML block scalar:** write the command behind `check: |` on the lines below it. In a single-line YAML string, YAML drops a leading `!` and cuts everything after ` #`.
- **Test before saving:** run `leapmux automation test --file <path>` and confirm the exit code and output before you save.

Also keep each check fast, read-only, free of secrets in its text, and free of untrusted text from strangers (such as titles of public issues).

## 5. Choose a terminal command or agent instructions

For a fixed shell command, use `terminal` instead of `agent` and `instruction`. Set `command`, an optional `shell`, and the folder and Git settings in `terminal`. The command runs with the user’s account. LeapMux does not insert check output or webhook data. Exit code 0 means success. The run tab keeps the output. Use `automation run` without text to start it by hand.

For agent runs, write the task in `instruction`.

Nobody watches an Automation run while it works, so the instruction must stand on its own:

- State the goal and how the agent knows it is done.
- Never write a slash command as the task, because slash commands do not execute in an Automation prompt. Name the skill the agent must use instead.
- State what the agent may do outside the local checkout (push, open a pull request, comment, deploy): **only what the user said.** When the user did not specify external actions, ask before creating the Automation — do not guess. Lasting user rules can live in the **You** level of shared memory, which every agent reads.
- Say what to do when nothing needs work: end at once.
- Say what to do when it cannot solve the problem, and when to ask or notify the user (`leapmux notify`). **Quiet** (`notify_when_done: false`) is the default, so the user does not hear when a run finishes unless you set `notify_when_done: true` or the agent runs `leapmux notify`.
- Tell the agent to commit anything that must survive, because cleanup deletes old runs together with their worktrees, scratch folders, and Git-ignored files.
- Remind the agent that an earlier run may already have started the same work, so it should check for an existing branch or pull request first.

## 6. The launch

- Pick a Worker (`machine`) that stays online when the Automation runs.
- Choose `working_dir` (with `worktree: <branch-prefix>` and `base_branch` so each run gets an isolated worktree) or `scratch: true` when no repository is needed.
- When an existing role fits, set `role` inside `agent:` and **omit `provider`, `model`, `effort`, `permissions`, and `permission_mode`** unless the user asked to override them, so the role supplies them (and **New automations** launch defaults fill anything the role leaves unset).
- When no role fits, omit `role` as well as `provider`, `model`, `effort`, `permissions`, and `permission_mode` so LeapMux applies the **New automations** launch defaults (`leapmux agent defaults --context new-automations`). **Bypass only when the user says so.**
- Create a new role (`leapmux role create` or `.leapmux/conf/roles.yaml`) only when the user asks for one or when several Automations share the same standing rules. Do not create a single-use role for one Automation.

## 7. The order of the work

1. Write the Automation YAML to a scratch file under `$LEAPMUX_DIR/tmp/`.
2. Test every check and `only_if` command with `leapmux automation test --file "$FILE"`.
3. Show the user the test output (and ask if external actions such as push or pull request creation were unspecified).
4. Create the Automation with `leapmux automation create "$FILE"`.
5. Report in chat:
   - The Automation name
   - The terminal command or the agent and its role (if any)
   - When it runs next
   - What it may do (including permissions and external actions)
   - Each check or `only_if` command
   - How to pause it (`leapmux automation pause "<name>"` or in the sidebar)

## 8. Change an existing one

Export first, edit only what the user asked for, test, and apply:

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
FILE="$LEAPMUX_DIR/tmp/automation.yaml"
leapmux automation export "<name>" --output "$FILE"
# Edit only the requested fields in "$FILE"
leapmux automation test --file "$FILE"
leapmux automation apply "$FILE"
```

- Change only what the user asked for, and state the difference in chat. Every agent change takes effect immediately, and the user can restore the earlier version in Needs Attention or with `leapmux automation restore`.
- If `automation apply` fails with a conflict, export the Automation again, re-apply the edit, and retry.
- A run that is already working keeps the old version until it ends.
- A changed schedule applies from the next due time onward.
- `leapmux automation pause`, `resume`, and `delete` act immediately, including on Automations the user created.

## 9. When it does not work

| Sign | Likely cause | Command |
|---|---|---|
| No run started | Automation is paused, or Worker was offline | `leapmux automation get "<name>"` and `leapmux automation runs "<name>"` |
| Run says `Skipped` | Another run was active, or a tidying run had fewer than 10 changed entries | `leapmux automation runs "<name>"` |
| Run says `Condition not met` | `only_if` exited with `1` | `leapmux automation test "<name>"` |
| Check failed | Check command exited `126`+ or timed out | `leapmux automation test "<name>"` or `leapmux automation resume "<name>" --event "<event>"` |
| Event paused after 3 runs | Check kept exiting `1`..`125` across 3 consecutive runs | Fix the cause (or count open pull requests as `0`), then `leapmux automation resume "<name>" --event "<event>"` |
| Condition failed | `only_if` exited with `2` or higher | `leapmux automation test "<name>"`, then `leapmux automation resume "<name>" --condition` |
| Run waits for an answer | Agent asked a question or permission prompt | `leapmux automation runs "<name>"`, then inspect the run tab |
| Machine was off | `missed: skip` skipped the missed schedule, or Worker has not reconnected | `leapmux worker list` and `leapmux automation get "<name>"` |
