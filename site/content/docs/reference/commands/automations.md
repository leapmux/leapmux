---
title: "Automations"
description: "Use leapmux automation to create, test, run, pause, and restore Automations that start agents or terminal commands."
type: docs
weight: 14
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

These commands take the output flags of the [flags of every command](/docs/reference/commands/#flags-of-every-command), but not `--hub`, `--ssh`, or `--via-worker`. In a tab, they act as this tab, so the rules for an agent hold.

## `leapmux automation`

Run agents or terminal commands on a schedule, a failed check, or a webhook.

### `leapmux automation webhook`

Manage external Automation events.

#### `leapmux automation webhook secret`

Set, rotate, or clear a mailbox signing secret.

##### `leapmux automation webhook secret set`

Read the signing secret from standard input.

_Mutates state._

```text
leapmux automation webhook secret set <automation> [flags]
```

| Flag | Description |
|---|---|
| `--event string` | the exact mailbox event ID |

_Common: `<automation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation webhook secret set Deploy --event event-id
```

##### `leapmux automation webhook secret rotate`

Generate a new signing secret and show it once.

_Mutates state._

```text
leapmux automation webhook secret rotate <automation> [flags]
```

| Flag | Description |
|---|---|
| `--event string` | the exact mailbox event ID |

_Common: `<automation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation webhook secret rotate Deploy --event event-id
```

##### `leapmux automation webhook secret clear`

Clear the signing secret on the Worker.

_Mutates state._

```text
leapmux automation webhook secret clear <automation> [flags]
```

| Flag | Description |
|---|---|
| `--event string` | the exact mailbox event ID |

_Common: `<automation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation webhook secret clear Deploy --event event-id
```

#### `leapmux automation webhook deliveries`

List the recorded webhook deliveries.

```text
leapmux automation webhook deliveries <automation> [flags]
```

_Common: `<automation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation webhook deliveries Deploy
```

### `leapmux automation fire`

Ring a Doorbell or send a sealed webhook event.

_Mutates state._

```text
leapmux automation fire <automation> [flags]
```

| Argument | Description |
|---|---|
| `<automation>` | An Automation selector, or its exact ID with `--seal`. |

| Flag | Description |
|---|---|
| `--event string` | the exact webhook event ID |
| `--seal` | seal the raw payload to the Worker's pinned keys and deposit it in its mailbox |
| `--payload string` | read the raw body from this file, or - for standard input |
| `--signature string` | the producer's signature header value |
| `--delivery-id string` | the producer's delivery ID |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation fire Deploy
leapmux automation fire automation-id --worker worker-id --event event-id --seal --payload event.json
```

### `leapmux automation relay`

Accept webhook requests and deposit sealed events.

_Mutates state._

```text
leapmux automation relay [flags]
```

| Flag | Description |
|---|---|
| `--automation string` | the exact Automation ID |
| `--event string` | the exact sealed mailbox event ID |
| `--listen string` | address for incoming webhook requests (default: 127.0.0.1:8877) |
| `--signature-header string` | read the producer's signature from this header |
| `--delivery-id-header string` | read the producer's delivery ID from this header (default: X-GitHub-Delivery) |
| `--ingress-token-env string` | environment variable that holds the bearer required for incoming requests |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation relay --worker worker-id --automation automation-id --event event-id
```

### `leapmux automation list`

List your Automations on every online machine: the state, the next time, the runs that wait, failed, or hold back others, and the changes of agents. An Automation that an agent deleted stands only in the list of `--deleted`, until you dismiss it. "automation restore" brings it back.

_Aliases: `ls`._

```text
leapmux automation list [flags]
```

| Flag | Description |
|---|---|
| `--worker string` | read only this Worker (default: every online Worker): an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" |
| `--deleted` | list the Automations that an agent deleted, and that you did not dismiss |

```sh
leapmux automation list

# List the ones that an agent deleted.
leapmux automation list --deleted
```

### `leapmux automation get`

Show an Automation: each event with its next time, the commands, the agent, the instruction, and the Automations that its runs created. The command also prints the cumulative changes since version 1 (when more than one version exists) and each change by an agent since you last dismissed the news, with every value before and after it, and the number that "automation restore" takes. Pass `--all-versions` to fetch every earlier version when more than 20 changes exist.

```text
leapmux automation get <automation> [flags]
```

| Flag | Description |
|---|---|
| `--all-versions` | fetch every earlier version when more than 20 changes exist |

_Common: `<automation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation get "Watch payments-api"

# Show every earlier version when more than 20 changes exist.
leapmux automation get "Watch payments-api" --all-versions
```

### `leapmux automation create`

Create an Automation from a file in YAML or JSON. It is active at once. The command fails when the machine has an Automation with this name.

The keys of the file:

- name: the name, which is also the title of its workspace.
- machine: the Worker. Without it, the one of `--worker`, of the tab, of `leapmux context use`, or the only one.
- agent: the choices of an agent tab of `leapmux workspace apply`. worktree and new_branch hold a branch prefix here, because each run adds the date and the time.
- events: 1 to 20 events. Each one starts its own run. An event is a time, a check, or a webhook:
- time: "daily 09:00", "weekdays 09:00", "mon,thu 14:00", or five fields of cron. Also zone, missed (run-once or skip), and random_delay (up to 60m).
- check: a command that finds a problem, with a title. Also shell and every.
- webhook: an external trigger with mode ("doorbell" or "mailbox"). A mailbox webhook also accepts signature_header, max_runs_per_hour, and dedup_window_seconds.
- only_if: a command that runs before each run, and only_if_shell.
- instruction: the task of each agent run.
- terminal: use this instead of agent and instruction to run a command. Set command, optionally shell, and the same folder or Git settings as for an agent. Exit code zero means success. LeapMux never adds event text to the command.
- stop_after: the time limit of a run (default: 2h).
- notify_when_done: true tells you when a run ends.
- tidies_memory: true tidies up the shared memory. Its agent can change the entries of every level except the workspaces when the run looks at them, and read the committed files of your repositories on this machine.

Write each command on the lines below "command: |", "check: |" or "only_if: |". In one line, YAML drops a "!" at the start and cuts everything after " #".

The exit code of a check decides:

- 0: no problem.
- 1 to 125: a problem starts a run.
- 126 or more: the check could not look.

Only agent runs receive the output of the check. Do not use a command that prints text from strangers, such as titles of public issues.

The condition only_if has other codes. 0: the run starts. 1: no run starts. Another code is an error.

A slash command at the start of the instruction does not run. The agent reads it as text, and it can use the skill by itself.

_Aliases: `new` · Mutates state._

```text
leapmux automation create <file> [flags]
```

| Argument | Description |
|---|---|
| `<file>` | The file in YAML or JSON, or "-" to read it from standard input. |

| Flag | Description |
|---|---|
| `--dry-run` | check the file, and print the next start of each time, without a change |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation create watch.yaml

# Check the file, and print the next start of each time.
leapmux automation create watch.yaml --dry-run

# Create one from standard input.
printf '%s\n' '{"name": "Disk", "agent": {"scratch": true}, "events": [{"time": "daily 09:00"}], "instruction": "Tell me how full the disk is."}' | leapmux automation create -
```

### `leapmux automation apply`

Create the Automation of a file, or change the one with this name on the same machine. `leapmux automation create --help` explains the keys of the file, and `leapmux automation export` writes the file of an Automation.

An event keeps its state when its kind and its title stay the same. A run that works keeps the earlier version. When an agent uses this command, Needs Attention shows you the change.

The exit code of a check decides:

- 0: no problem.
- 1 to 125: a problem starts a run.
- 126 or more: the check could not look.

Only agent runs receive the output of the check. Do not use a command that prints text from strangers, such as titles of public issues.

The condition only_if has other codes. 0: the run starts. 1: no run starts. Another code is an error.

A slash command at the start of the instruction does not run. The agent reads it as text, and it can use the skill by itself.

_Mutates state._

```text
leapmux automation apply <file> [flags]
```

| Argument | Description |
|---|---|
| `<file>` | The file in YAML or JSON, or "-" to read it from standard input. |

| Flag | Description |
|---|---|
| `--dry-run` | check the file, and print the next start of each time, without a change |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation apply watch.yaml
leapmux automation apply watch.yaml --dry-run
```

### `leapmux automation export`

Write the file of an Automation, for "automation apply".

```text
leapmux automation export <automation> [flags]
```

| Flag | Description |
|---|---|
| `--output string` | write the file here (default: standard output) |

_Common: `<automation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation export "Watch payments-api" --output watch.yaml
```

### `leapmux automation rename`

Give an Automation and its workspace another name.

_Mutates state._

```text
leapmux automation rename <automation> <name> [flags]
```

| Argument | Description |
|---|---|
| `<name>` | The new name. |

_Common: `<automation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation rename 3kf82m1q "Watch the payments"
```

### `leapmux automation test`

Run each check and the condition once, as LeapMux does. The command prints the output of each one, and it says whether a run would start. It starts no run and stores nothing.

```text
leapmux automation test [automation] [flags]
```

| Flag | Description |
|---|---|
| `--file string` | test the commands of this file, or of stdin with "-" |

_Common: `[automation]`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation test --file watch.yaml
leapmux automation test "Watch payments-api"
```

### `leapmux automation run`

Start a run now, without its events and without the condition. Only agent runs accept text. The agent gets the text as data, beside the instruction. While a run that you started still works, its agent gets the text as your message, and no new run starts. An agent cannot start an Automation whose run led to its work.

_Mutates state._

```text
leapmux automation run <automation> [flags]
```

| Flag | Description |
|---|---|
| `--text string` | the text for the agent, at most 16 KB |
| `--file string` | read the text from this file, or from stdin with "-" |

_Common: `<automation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation run "Watch payments-api"
leapmux automation run 3kf82m1q --text "Look at the build of yesterday."
git log -5 | leapmux automation run 3kf82m1q --file -
```

### `leapmux automation runs`

List the runs of an Automation, the newest first: what started each one, how it ended, the agents that it opened, and when its program closes. A line without a run says why an event started none.

LeapMux deletes old finished runs. A run says why it stays: its tab is pinned, its folder is pinned, its tab is in another workspace, or you wrote to its agent. To keep a run, use leapmux tab pin.

```text
leapmux automation runs <automation> [flags]
```

| Flag | Description |
|---|---|
| `--run string` | show only this run, with each text from its first to its last line |
| `--limit int` | how many lines to list, at most 200 (default: 20) |
| `--before string` | list the lines before this run |

_Common: `<automation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation runs "Watch payments-api"

# Show one run with its complete output.
leapmux automation runs 3kf82m1q --run 8f2k3m1q
```

### `leapmux automation stop`

Stop a run and the agents that it opened, and keep its tabs.

_Mutates state._

```text
leapmux automation stop <run> [flags]
```

| Argument | Description |
|---|---|
| `<run>` | The id of the run, as "automation runs" prints it, or a unique prefix of at least 4 characters. |

```sh
leapmux automation stop 8f2k3m1q
```

### `leapmux automation pause`

Pause an Automation. No event starts a run any more. A run that works goes on until it is done, and "automation run" still works.

_Mutates state._

```text
leapmux automation pause <automation> [flags]
```

_Common: `<automation>`, `--family` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation pause "Watch payments-api"
leapmux automation pause 3kf82m1q --family
```

### `leapmux automation resume`

Resume an Automation. A time from the pause starts nothing. A check looks at once, so a problem that is still there starts a run.

With `--event`, end the pause of one event after 3 runs without a solution, or try a check again that failed. With `--condition`, ask the condition again for each run that it stopped. Both wait until LeapMux handled the event. An agent cannot use them for an Automation whose run led to its work.

_Mutates state._

```text
leapmux automation resume <automation> [flags]
```

| Flag | Description |
|---|---|
| `--event string` | handle only this event at once: its title, its id, or a unique prefix of its id |
| `--condition` | ask the condition again for each run that it stopped |

_Common: `<automation>`, `--family` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation resume "Watch payments-api"
leapmux automation resume 3kf82m1q --event "The disk is more than 90 % full"
leapmux automation resume 3kf82m1q --condition
```

### `leapmux automation delete`

Delete an Automation. Its runs stop, and its workspace goes with every tab, also with the pinned ones. The worktrees and the scratch folders of the runs stay, except with `--delete-scratch`, which an agent cannot use. The command waits until everything is gone, which can take minutes.

After a deletion by an agent, you can bring the Automation back with "automation restore". Your own deletion is final.

_Aliases: `rm` · Mutates state._

```text
leapmux automation delete <automation> [flags]
```

| Flag | Description |
|---|---|
| `--delete-scratch` | also delete the scratch folders of the runs of this Automation, with every file in them, but not the ones of its family |

_Common: `<automation>`, `--family` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation delete "Watch payments-api"

# Also delete the scratch folders of its runs, with every file in them.
leapmux automation delete 3kf82m1q --delete-scratch
```

### `leapmux automation restore`

Bring back a version of an Automation from before a change by an agent, with its state "active" or "paused". `leapmux automation get` lists the versions with their numbers. Without `--version`, the command takes the version before the first change that you did not dismiss.

An Automation that an agent deleted comes back with a new workspace, and without its old runs. `leapmux automation list --deleted` lists such Automations.

After your restore, the earlier versions are gone. `leapmux automation dismiss` deletes them also.

_Mutates state._

```text
leapmux automation restore <automation> [flags]
```

| Flag | Description |
|---|---|
| `--version int` | the number of the version, as automation get prints it (default: 1, the oldest one) |

_Common: `<automation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation restore "Watch payments-api"
leapmux automation restore 3kf82m1q --version 2
```

### `leapmux automation dismiss`

Remove the news about an Automation that an agent created, changed, or deleted. This also deletes its earlier versions, so "automation restore" cannot bring one back any more. The next change of an agent shows the Automation again. An agent cannot use this command.

_Mutates state._

```text
leapmux automation dismiss <automation> [flags]
```

| Flag | Description |
|---|---|
| `--run string` | dismiss the failure or the time limit of this run, and the ones of the runs that ended before it |
| `--condition` | dismiss the error of the condition |

_Common: `<automation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation dismiss "Watch payments-api"
leapmux automation dismiss 3kf82m1q --run 8f2k3m1q
```

### `leapmux automation snooze`

Hide each present entry of an Automation in Needs Attention. The entries return after the time, and a later one shows. An agent cannot use this command.

_Mutates state._

```text
leapmux automation snooze <automation> [flags]
```

| Flag | Description |
|---|---|
| `--duration duration` | how long to hide the entries, at most 7 days (default: 30m0s) |
| `--off` | show the entries again now |

_Common: `<automation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux automation snooze "Watch payments-api" --duration 2h
leapmux automation snooze 3kf82m1q --off
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `<automation>` | The name of the Automation, its id, or a unique prefix of its id with at least 4 characters. Write "title:&lt;name&gt;" for a name that looks like an id. |
| `--worker string` | Worker: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" (default: $LEAPMUX_CONTROL_WORKER_ID) |
| `--family` | also each Automation that the runs of this one created, also through others, on every online machine |
