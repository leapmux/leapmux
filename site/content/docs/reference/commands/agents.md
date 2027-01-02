---
title: "Agents"
description: "Reference for leapmux agent commands: start, message, queue, watch, and configure coding agents."
type: docs
weight: 1
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

The commands on this page also take the [flags of every command](/docs/reference/commands/#flags-of-every-command). [Use the Command Line](/docs/cli/cli-guide/) explains how to sign in, select a target, and read the output.

## `leapmux agent`

Start, message, watch and configure coding agents.

Aliases: `ag`.

### `leapmux agent list`

List your agents with their states.

_Aliases: `ls`._

```text
leapmux agent list [flags]
```

| Flag | Description |
|---|---|
| `--workspace string` | list only the agents of this workspace (an id, a prefix, "title:&lt;title&gt;" or "self") |
| `--worker string` | list only the agents hosted by this Worker (an id, a prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self") |
| `--state string` | list only the agents in this activity state (one of: idle, working, waiting_for_user) |
| `--provider string` | list only the agents of this provider (such as claude, codex) |
| `--parent string` | list only direct child subagents or spawned agents of this parent agent (an id, prefix, title, or "self") |
| `--all` | always show the STATUS column even when every listed agent is active |

```sh
leapmux agent list

# List the agents of the workspace that this tab lives in.
leapmux agent list --workspace self
```

### `leapmux agent get`

Show an agent's state and settings (default: this agent).

```text
leapmux agent get [agent] [flags]
```

| Flag | Description |
|---|---|
| `--options` | include every option group with its choices |

_Common: `[agent]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent get

# Show every option that the agent offers.
leapmux agent get 87a19d5f --options
```

### `leapmux agent open`

Start a new agent in a new tab.

Use `--scratch` to create a separate folder on the Worker. Its files stay there after close. Do not combine it with `--dir`, Git options, `--resume` or `--add-dir`. For a project, use `--dir` for the primary directory and repeat `--add-dir` for up to 32 distinct additional directories. Keep the same order on retry. A changed directory list conflicts with the original request ID.

Check "agent providers" on the target Worker. Some providers must confirm support during startup. Unsupported requests fail without dropping folders. The provider's permission rules still apply to every directory.

For Claude Code, `--model` accepts a family alias or an exact model ID. LeapMux warns when the last model list from the provider on this Worker omits the requested model or when the launch changes the requested effort. Check warnings on stderr or in the warnings array with `--json`. The agent starts asynchronously. Use "agent get" to check its settings after startup.

`--resume` continues an earlier session of the provider in the new tab. "agent sessions" lists the sessions that it takes, for the same `--provider`, `--worker` and `--dir`.

`--permissions` selects a standard permission preset, the same Smart or Bypass setting that the composer menu offers, whatever the provider calls it:

- smart: select the provider's safety-assisted approval policy.
- bypass: skip routine approval prompts. Provider rules still apply.
- default: start with the provider's own default permissions, ignoring any role or launch defaults setting.

The command fails with invalid_argument when the provider offers no such preset, and when `--permission-mode` or `--option` sets one of the preset's axes to another value. "agent providers" lists the presets each provider registers. The agent's session determines which presets can apply.

Without explicit flags or a role setting, LeapMux applies your account launch defaults (`leapmux agent defaults`) for agent, model, effort, and permissions.

`--request-id` makes a retry safe. A second run with the same request id and the same arguments opens no second agent: it prints the agent that the first run opened, and it queues the `--message` no second time. A run with the same request id and other arguments fails with conflict. A retry must reach the same Hub and Worker. A command in standalone no-Hub mode starts a temporary Hub and closes it when the command exits, so no later command can check or repeat its launch.

_Mutates state._

```text
leapmux agent open [prompt] [flags]
```

| Argument | Description |
|---|---|
| `[prompt]` | Optional first message to send to the new agent ("-" reads stdin). Mutually exclusive with `--message` and `--file`. |

**Agent**

| Flag | Description |
|---|---|
| `--provider string` | agent provider. When unset, uses your account launch defaults (`leapmux agent defaults`), the environment variable, or the sole provider on the Worker. Run `leapmux agent providers` to list providers (default: $LEAPMUX_CONTROL_AGENT_PROVIDER) |
| `--model string` | model |
| `--effort string` | reasoning effort |
| `--permission-mode string` | permission mode |
| `--option string` | provider option as key=value. Repeat this flag to set multiple options. Run `agent get --options` to list options (repeatable) |
| `--title string` | tab title (default: the Worker picks one) |
| `--role string` | the role of the agent: its name, its id, or a unique prefix of its id. "none" means no role, also for a fork of an agent with one. The role fills each choice that no flag states. Run `leapmux role list` to list the roles |
| `--no-workspace-memory` | start without the instructions and the entries of the workspace. A fork does what its source does, unless you state the flag, also with =false |
| `--role-agent int` | 1-based index of the agent to start from the role's agent list; requires `--role` and excludes `--provider` |

**Session &amp; Input**

| Flag | Description |
|---|---|
| `-m, --message string` | queue a first message with the agent creation ("-" reads stdin) |
| `--file string` | read the first message from this file ("-" reads stdin) |
| `--attach string` | attach this file to the first message; repeat it for more than one (repeatable) |
| `--resume string` | resume this earlier session of the provider; "agent sessions" lists them |

**Wait**

| Flag | Description |
|---|---|
| `--wait` | wait until the agent settles (and print its reply when a message was sent) |
| `--all` | with `--wait` and a message, print every reply, not only the last one |

**Git &amp; Directory**

| Flag | Description |
|---|---|
| `--dir string` | working directory of the agent: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |
| `--scratch` | create a new retained Scratch folder on the Worker |
| `--add-dir string` | request access to another absolute directory on this Worker (repeat for each directory) (repeatable) |
| `--worktree string` | create a git worktree on this new branch and start in it |
| `--use-worktree string` | start in an existing git worktree by path, path:&lt;path&gt;, or branch:&lt;branch&gt; |
| `--checkout string` | check out this existing branch first |
| `--new-branch string` | create this branch and check it out first |
| `--base string` | the branch that `--worktree` or `--new-branch` starts from (default: the current branch) |

**Placement**

| Flag | Description |
|---|---|
| `--workspace string` | workspace of the new tab (default: the workspace of this tab); the tab lands on its first tile unless `--tile` says otherwise |
| `--tile string` | tile of the new tab (default: the tile of this tab) |
| `--first` | put the new tab first in manual workspace order. Pinned tabs stay first |
| `--last` | put the new tab last in manual workspace order. Pinned tabs stay first |
| `--before string` | put the new tab before this tab in manual workspace order. Pinned tabs stay first |
| `--after string` | put the new tab after this tab in manual workspace order. Pinned tabs stay first |
| `--child` | open under the tab that ran the command |
| `--parent string` | open under this tab |
| `--top-level` | open without a parent tab |
| `--attention string` | notification policy for the new tab (default: delegated with `--child` or `--parent`, normal otherwise) (one of: normal, delegated, muted) |
| `--focus` | show the new tab in the open LeapMux windows (default: on in an interactive terminal, off in an agent tab, in CI, and in a script; $LEAPMUX_FOCUS_NEW overrides this) |
| `--no-focus` | keep the new tab in the background |

_Common: `--permissions`, `--request-id`, `--timeout`, `--output-schema`, `--schema-retries`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent open --scratch
leapmux agent open --dir /src/api --add-dir '/src/ui kit' --add-dir /src/docs

# Start an agent beside this tab and keep its id.
A=$(leapmux agent open --provider claude --message "Run the tests" -q)

# Start a Codex agent with the Bypass permission preset.
leapmux agent open --provider codex --permissions bypass

# Start with the provider's own default permissions.
leapmux agent open --permissions default

# Start an agent with a positional prompt.
leapmux agent open --provider claude "Review the diff"

# Start an agent in a new git worktree.
leapmux agent open --worktree fix-flaky-spec --base main

# Continue an earlier session that "agent sessions" lists.
leapmux agent open --provider claude --resume 4f6c1e0a-9b7d-4c2e-8f3a-2d5b6c7e8f90

# Open an agent that a retry of the same command does not open twice.
leapmux agent open --provider codex --message "Review the diff" --request-id nightly-review-2026-11-19
```

### `leapmux agent send`

Send a message to an agent.

The text is the second argument, "-" to read it from stdin, or `--file`. A message that starts with "-" needs "--" before it, so that a misspelled flag never reaches the agent as text.

The agent reads the message as soon as it can. An idle agent starts a turn with it. A working agent gets it in the running turn, ahead of the messages that wait for the turn to end. When the agent cannot take the message now, the message waits in the agent's input queue and the command still succeeds. "delivery" in the result says why it waits, and the text output also gives the command that delivers it earlier. "agent queue list" shows the queue.

`--queue` keeps the message in the queue until the running turn and the background tasks of the agent end. Use it for new work that must not change the present work. `--wait` and `--at` also queue the message when you give no delivery option, because a reply to a steered message is the end of work that another message started.

`--steer` requires the delivery into the running turn. An idle agent starts a turn with the message. The command fails with conflict when the running turn cannot take the message, for example because the queue is paused, or because the queue still delivers an earlier message. The message then stays in the queue until the queue can deliver it. `--steer` never goes through a pause.

`--preempt` interrupts the running turn, and the agent reads the message next, ahead of the messages that wait. The work that the turn did not finish is lost. An idle agent starts a turn with the message. While the agent compacts its context, `--preempt` does not interrupt the compaction: the command says so on stderr, and the agent reads the message after the compaction. Like `--steer`, `--preempt` never goes through a pause: the command then fails with conflict, and the message stays in the queue. A subagent does not accept it.

A message that a process in an agent tab sends reaches the recipient as that agent's message, not as the user's. The recipient reads it exactly as the sender wrote it, so a slash command in it runs as a command, and LeapMux shows the sender beside it. The Worker states the sender from the tab's own credentials, so no flag sets or hides it. A message that an agent sends to itself, such as a reminder that `--at` holds, reaches it as its own message too. A terminal that an agent opened, or restarted with `--command`, sends as that agent. A message from another terminal, or from outside LeapMux, reaches the agent as the user's.

An agent cannot send a slash command of a provider to itself, or to an agent that opened it, because such a command can change permissions. It can send /clear and /compact.

`--attach` attaches a file, once for each file. A message with an attachment needs no text. The CLI refuses a file that it cannot read, and a message whose text and attachments hold more than 10 MiB together. The Worker infers the type of each file from its name and its content, and it refuses a file that the agent's provider cannot read with invalid_argument. The error states the file.

`--at` holds the message in the queue until a time:

- An RFC 3339 time with its offset, such as 2026-11-20T09:00:00+09:00 or 2026-11-20T00:00:00Z. The CLI assumes no time zone, so a time without an offset fails.
- "+" and a duration from now, such as +10m or +1h30m.

A new schedule must lie in the future. The result states it in UTC.

`--request-id` makes a retry safe. A second run with the same request id, the same agent and the same message queues nothing new, and with `--wait` it prints the reply to the message of the first run. This holds also after someone edited the message in the queue: the retry repeats the message that the first run sent, and the queue keeps the edit. It holds also after someone removed the message from the queue: for 7 days after the removal, a retry queues nothing, and with `--wait` it fails with not_found and exits 6. A run with the same request id and a message other than the first run's fails with conflict, even when its message equals the edited one. A retry of a scheduled message repeats its RFC 3339 timestamp, even after that time has passed. A relative `--at` changes on each run and cannot use `--request-id`.

With `--wait`, a new message to an agent waiting for permission exits 5. An explicit `--request-id` can still match an input the Worker recorded. The command waits until the agent settles and prints the last reply as the transcript shows it, or every reply with `--all`. It exits 6 if the agent waits for permission or `--timeout` passes after the Worker acknowledges the input. The output reports the last confirmed delivery state. The timeout counts from the Worker's enqueue acknowledgment.

_Mutates state._

```text
leapmux agent send <agent> [text] [flags]
```

| Argument | Description |
|---|---|
| `[text]` | The text, or "-" to read it from standard input. |

**Message**

| Flag | Description |
|---|---|
| `--file string` | read the message from this file ("-" reads stdin) |
| `--attach string` | attach this file; repeat it for more than one (repeatable) |
| `--at string` | hold the message until this time: an RFC 3339 time with its offset, or + and a duration from now, such as +10m |
| `--queue` | deliver the message after the agent's running turn and its background tasks |
| `--steer` | deliver the message into the agent's running turn, or fail when the turn cannot take it |
| `--preempt` | interrupt the running turn so that the agent reads this message next |

**Wait**

| Flag | Description |
|---|---|
| `--wait` | wait until the agent settles after the message, then print its last reply |
| `--all` | with `--wait`, print every reply after the message, not only the last one |

_Common: `<agent>`, `--request-id`, `--timeout`, `--output-schema`, `--schema-retries`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent send 87a19d5f "Run the tests"

# Give the agent new work after its present turn.
leapmux agent send 87a19d5f "Then update the changelog" --queue

# Send the contents of a file.
leapmux agent send 87a19d5f --file prompt.md

# Send a message that starts with a dash.
leapmux agent send 87a19d5f -- "-v is the verbose flag"

# Ask a question and print the answer.
leapmux agent send 87a19d5f "Which tests fail?" --wait --timeout 30m

# Attach a screenshot and a log.
leapmux agent send 87a19d5f "Why does the page look like this?" --attach screenshot.png --attach console.log

# Send the message in ten minutes.
leapmux agent send 87a19d5f "Check the deploy" --at +10m

# Send a message that a retry of the same command does not send twice.
leapmux agent send 87a19d5f "Run the release checklist" --request-id release-2026-11-19
```

### `leapmux agent wait`

By default, wait until each agent settles or has a request ready for an answer. Use `--any` to return on the first match. An explicit `--until` replaces both defaults. Repeat `--until` to accept alternatives. Each agent can match a different condition. The initial snapshot counts.

"settled" matches idle or waiting_for_user. An idle agent with an active turn or input ready for dispatch still has work to do and does not match. "request" matches both blocking and non-blocking requests. An unanswered request matches again on the next wait.

STATE shows the last activity. REASON shows the first match for each agent. A ready request takes precedence over activity in the same snapshot, even when the agent is working or idle. Inspect the handles in REQUESTS with `leapmux agent requests <agent>` before answering.

The command prints every target and exits 0 on success. It exits 6 if the timeout expires or closed agents make the wait impossible.

```text
leapmux agent wait <agent>... [flags]
```

| Argument | Description |
|---|---|
| `<agent>...` | An agent id, a unique prefix of 4 or more characters of one, "id:&lt;id&gt;" for an id or id prefix, "title:&lt;title&gt;" or a bare case-insensitive title, or "parent" for the calling agent's parent. |

| Flag | Description |
|---|---|
| `--until string` | a condition to wait for. Repeat to accept alternatives (one of: settled, request, idle, working, waiting_for_user; default: [settled,request]; repeatable) |
| `--any` | end the wait as soon as one agent matches |
| `--timeout duration` | stop waiting after this long, such as 90s or 10m; 0 waits without a limit (default: 0s) |

_Common: `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent wait 87a19d5f

# Wait for activity alone, ignoring non-blocking questions.
leapmux agent wait 87a19d5f --until settled

# Wait for an agent to finish or ask for input.
leapmux agent wait 87a19d5f --until idle --until request

# Wait up to 10 minutes for a request from either agent.
leapmux agent wait 87a19d5f 5c2e0b91 --until request --any --timeout 10m
```

### `leapmux agent requests`

List the requests that agents wait on: permission prompts, plans to approve, questions, MCP elicitation forms and extension dialogs.

Each request prints with its handle. "agent approve", "agent deny" and "agent answer" take the agent and the handle, or a unique prefix of the handle. A request that the agent replaces gets a new handle, so an answer never reaches a request that you did not read.

The text form prints each request in full, with the numbers that `--option` takes. For a call that changes files, it prints each file with its old and its new lines in place of the arguments. It shows the Markdown of a request as plain text: the message and the context of a question, and the message, the description and the field descriptions of a form. A table shows in columns, and a code block or a Mermaid diagram as its source between fences. `--json` prints each prompt as data. It keeps the Markdown, and message_mime_type, context_mime_type, description_mime_type and field_description_mime_type state "text/markdown" beside the Markdown that they name.

_Aliases: `req`._

```text
leapmux agent requests [agent]... [flags]
```

| Argument | Description |
|---|---|
| `[agent]...` | An agent id, a unique prefix of 4 or more characters of one, "id:&lt;id&gt;" for an id or id prefix, "title:&lt;title&gt;" or a bare case-insensitive title, "parent" for the calling agent's parent, or "self" for the agent tab that runs this command. Without one, the command lists the requests of every agent. |

| Flag | Description |
|---|---|
| `--workspace string` | scope listing or target lookup to this workspace (an id, a prefix, "title:&lt;title&gt;" or "self") |

```sh
leapmux agent requests

# List the requests of one agent, as JSON.
leapmux agent requests 87a19d5f --json
```

### `leapmux agent watch-requests`

Run inside a LeapMux agent tab. Watch pending requests from agent tabs that this tab opened or forked, including tabs on other Workers. Start before opening any children. The watch follows new tabs and stays active as requests are answered.

Print each ready request with its handle. Use `--notify` self to also send a steer alert to this tab. A replacement request gets its own alert. Reconnecting checks requests that still need an answer.

One watcher runs per calling tab. A second launch reports the existing watcher and exits. Stop the watcher with Ctrl-C. Closing or relaunching the calling tab also ends the watch.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux agent watch-requests [flags]
```

| Flag | Description |
|---|---|
| `--notify string` | deliver a steer alert to "self" for each request (one of: self) |

```sh
leapmux agent watch-requests --json
leapmux agent watch-requests --notify self
```

### `leapmux agent defaults`

Show or set the account-wide launch defaults used when a new agent or Automation does not state its own agent, model, effort, or permissions and no role provides them.

Three launch contexts are configured independently:

- new-tabs: fresh agent tabs from the launcher and `leapmux agent open`
- opened-by-agents: child or peer agents opened by another agent
- new-automations: pre-filled settings for newly created Automations

Pass no change flags to print all contexts (or filter with `--context`). When changing defaults, pass `--context` for one or more contexts along with `--provider`, `--model`, `--effort`, `--permissions`, or `--reset`. Use "none" to clear `--provider` (which also clears model and effort), `--model`, or `--effort`. When an agent changes defaults, the change applies at once and appears in Needs Attention for review and restore.

_Does not support `-q` / `--quiet`._

```text
leapmux agent defaults [flags]
```

| Flag | Description |
|---|---|
| `--context string` | launch context to show or update (repeat or comma-separate: new-tabs, opened-by-agents, new-automations) (one of: new-tabs, opened-by-agents, new-automations; repeatable) |
| `--provider string` | default agent provider, or "none" to clear agent, model, and effort |
| `--model string` | default model for the default agent, or "none" to clear |
| `--effort string` | default reasoning effort for the default agent, or "none" to clear |
| `--permissions string` | default permissions (default, smart, bypass) (one of: default, smart, bypass) |
| `--reset` | reset targeted context(s) to unset agent, model, and effort with smart permissions |
| `--worker string` | the Worker that answers (id, unique prefix, or name:&lt;name&gt;; default: the Worker of the tab, else the first online one) |

```sh
leapmux agent defaults

# Set Codex with gpt-5.5 and high effort for new tabs.
leapmux agent defaults --context new-tabs --provider codex --model gpt-5.5 --effort high

# Use the agent's own default permissions for agents opened by another agent.
leapmux agent defaults --context opened-by-agents --permissions default

# Clear the default agent for new tabs while keeping its permissions.
leapmux agent defaults --context new-tabs --provider none

# Reset new-automations to unset agent/model/effort and Smart permissions.
leapmux agent defaults --context new-automations --reset
```

### `leapmux agent approve`

Approve a pending request:

- A permission prompt: its one-time approval. Choose another option, such as an approval for the session, with `agent answer --option`. With `--permissions`, the agent then also gets that permission preset.
- A plan: the approval. `--permission-mode` and `--clear-context` set how the agent implements it.
- An MCP elicitation: the accept, with the form's default values. Fill a form with `agent answer --field`.
- A confirm dialog: the confirmation.

When [request] is omitted and the agent has exactly one pending request, it approves that request automatically. A single globally unique request handle also resolves its owning agent automatically.

An agent cannot answer its own requests, or those of an agent that opened it.

_Mutates state._

```text
leapmux agent approve <agent> [request] [flags]
```

| Argument | Description |
|---|---|
| `<agent>` | An agent id, a unique prefix of 4 or more characters of one, "id:&lt;id&gt;" for an id or id prefix, "title:&lt;title&gt;" or a bare case-insensitive title, or "parent" for the calling agent's parent. |

| Flag | Description |
|---|---|
| `--permission-mode string` | with a plan's approval, the permission mode to implement it in (default: the agent's own) |
| `--clear-context` | with a plan's approval, implement it in a fresh context |
| `--permissions string` | a standard permission preset, which the Worker turns into the settings of the agent's provider (one of: smart, bypass) |

_Common: `[request]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent approve 87a19d5f 3kQ9xZ1b

# Approve the agent's sole pending request.
leapmux agent approve 87a19d5f

# Approve a plan, and implement it in a fresh context.
leapmux agent approve 87a19d5f 3kQ9 --permission-mode acceptEdits --clear-context

# Approve a permission prompt, then switch the agent to its Smart permissions.
leapmux agent approve 87a19d5f 3kQ9 --permissions smart
```

### `leapmux agent deny`

Refuse a pending request:

- A permission prompt: its one-time refusal, with `--message` as the reason. Some agents end their turn after a refusal without a reason.
- A plan: the refusal, with `--message` as what to change.
- A question: the refusal to answer, with `--message` as the reason.
- An MCP elicitation: the decline.
- A dialog: the refusal of a confirm dialog, or the cancel of another.

`--attach` adds a file to the refusal of a permission prompt or of a plan, once for each file, with or without `--message`. The Worker saves the files on the machine of the agent and gives the agent their paths. The reason and the files hold at most 10 MiB together.

When [request] is omitted and the agent has exactly one pending request, it refuses that request automatically. A single globally unique request handle also resolves its owning agent automatically.

An agent cannot answer its own requests, or those of an agent that opened it.

_Mutates state._

```text
leapmux agent deny <agent> [request] [flags]
```

| Argument | Description |
|---|---|
| `<agent>` | An agent id, a unique prefix of 4 or more characters of one, "id:&lt;id&gt;" for an id or id prefix, "title:&lt;title&gt;" or a bare case-insensitive title, or "parent" for the calling agent's parent. |

| Flag | Description |
|---|---|
| `-m, --message string` | the reason of the refusal, which the agent reads |
| `--attach string` | attach this file to the refusal; repeat it for more than one (repeatable) |

_Common: `[request]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent deny 87a19d5f 3kQ9xZ1b --message "Run the unit tests only"

# Refuse a plan, and attach the log that explains why.
leapmux agent deny 87a19d5f --message "The migration fails." --attach migrate.log
```

### `leapmux agent answer`

Answer a pending request with any answer that it offers. "agent requests" numbers the options of each request. When [request] is omitted and the agent has exactly one pending request, it answers that request automatically.

- A question: `--option` chooses an option, and `--text` (or a text argument) gives a typed answer. Use `--text` when omitting [request] so the typed text is never parsed as a request handle. A multiple-choice question takes both: the answer then holds the chosen options and the text. With several questions, write each value as "&lt;question&gt;:&lt;value&gt;", such as `--option` 2:1 or `--text` "1:Use the cache". A question that no `--option` answers keeps the options that the agent selected for it, which "agent requests" shows as its default. But a text or a file replaces the default of a question that takes one answer. With no value at all, the command sends the defaults, which must answer every question that needs an answer.
- A permission prompt: `--option` chooses any option, such as an approval for the session. `--message` gives the reason of a refusing option.
- A plan: `--option` chooses one of its choices. `--message` gives what to change, and `--permission-mode` and `--clear-context` apply to an approval.
- An MCP elicitation: `--field` fills the form, once for each field, or once for each value of a list field. A field that "agent requests" lists with a condition takes a value only when the condition holds, and a field that it does not list keeps its default. `--option` chooses an accept choice. The command asks for each secret field at a terminal prompt, and no `--field` takes it.
- An input or editor dialog: `--text` or a text argument.
- A secret dialog, such as a sudo password: the command asks for the secret at a terminal prompt that does not echo it. No argument takes it, because a shell history and a process listing keep each argument.

`--attach` adds a file to the answer of a question, or to the reason of a refusing option or choice, once for each file. A file needs no text beside it. With several questions, write "&lt;question&gt;:&lt;path&gt;", such as `--attach` 2:err.log. The Worker saves the files on the machine of the agent and gives the agent their paths. The texts and the files of one answer hold at most 10 MiB together.

An agent cannot answer its own requests, or those of an agent that opened it.

_Mutates state._

```text
leapmux agent answer <agent> [request] [text]... [flags]
```

| Argument | Description |
|---|---|
| `<agent>` | An agent id, a unique prefix of 4 or more characters of one, "id:&lt;id&gt;" for an id or id prefix, "title:&lt;title&gt;" or a bare case-insensitive title, or "parent" for the calling agent's parent. |
| `[text]...` | A typed answer, or "-" to read it from standard input. With several questions, write "&lt;question&gt;:&lt;text&gt;". |

| Flag | Description |
|---|---|
| `--option string` | an option by its number, or "&lt;question&gt;:&lt;number&gt;" with several questions; repeat it for more than one (repeatable) |
| `--text string` | a typed answer (or "-" to read stdin); repeat for more than one (repeatable) |
| `--field string` | a form field as &lt;name&gt;=&lt;value&gt;; repeat it for more than one (repeatable) |
| `--attach string` | attach this file to the answer, as "&lt;question&gt;:&lt;path&gt;" with several questions; repeat it for more than one (repeatable) |
| `-m, --message string` | the reason of a refusing option or choice, which the agent reads |
| `--permission-mode string` | with a plan's approval, the permission mode to implement it in (default: the agent's own) |
| `--clear-context` | with a plan's approval, implement it in a fresh context |

_Common: `[request]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Choose the second option of a question.
leapmux agent answer 87a19d5f 3kQ9 --option 2

# Choose an option and add typed text without specifying the sole request handle.
leapmux agent answer 87a19d5f --option 1 --text "Also check metrics"

# Answer an agent's sole pending question or input dialog with typed text.
leapmux agent answer 87a19d5f --text "v2.4.0"

# Choose two options of a multiple-choice question, and type one more answer.
leapmux agent answer 87a19d5f 3kQ9 --option 1 --option 3 "Metrics"

# Answer two questions.
leapmux agent answer 87a19d5f 3kQ9 --option 1:2 "2:Use the staging database"

# Answer the second question with a file.
leapmux agent answer 87a19d5f 3kQ9 --option 1:2 --attach 2:schema.sql

# Approve a command for the rest of the session.
leapmux agent answer 87a19d5f 3kQ9 --option 2

# Fill an MCP form.
leapmux agent answer 87a19d5f 3kQ9 --field repository=leapmux --field private=true
```

### `leapmux agent interrupt`

Stop the current turn of one or more agents.

_Mutates state._

```text
leapmux agent interrupt <agent>... [flags]
```

| Flag | Description |
|---|---|
| `--reason string` | a reason that the agent's transcript records |

_Common: `<agent>...`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent interrupt 87a19d5f
```

### `leapmux agent restart`

Stop the process of each agent, and start a new one in the same tab. The new process continues the saved conversation with the present settings.

Select agents that have a process of their own. A subagent shares the process of its parent, so a selection that holds a subagent fails before any restart. A Hermes tab shares a gateway process with other tabs. The owner of the Worker restarts it in the app, with "Restart Hermes Gateway…".

A restart ends the running turn, open prompts, background tasks, and subagents. The command refuses an agent that works, unless you pass `--allow-busy`. It stops at the first failure. When the connection ends, look at the tab before you run the command again. The new process can ask a question at its start: answer it in the app or with `leapmux agent startup`.

_Mutates state._

```text
leapmux agent restart <agent>... [flags]
```

| Flag | Description |
|---|---|
| `--allow-busy` | allow interruption of active work on each selected agent |
| `--allow-self` | restart the calling agent last, even if this ends the command before it receives a reply |

_Common: `<agent>...`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent restart 87a19d5f title:Reviewer
leapmux agent restart self --allow-self --allow-busy
```

### `leapmux agent clear`

Clear an agent's context. The command queues a clear. When the agent reads it, the Worker stops the agent's process and starts the provider again in a fresh session, in the same tab. The transcript keeps the earlier messages.

The clear waits in the agent's input queue behind the inputs before it, and it waits for the current turn to end, so it never cuts off a reply. "agent queue list" shows it, and "agent queue remove" takes it back while it waits. A clear also restarts an agent whose start failed.

A subagent refuses a clear.

_Mutates state._

```text
leapmux agent clear <agent> [flags]
```

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent clear 87a19d5f

# Clear the context, then give the agent its next task.
leapmux agent clear 87a19d5f && leapmux agent send 87a19d5f "Review the diff of the last commit" --queue
```

### `leapmux agent compact`

Ask an agent to compact its context: the provider replaces the conversation so far with a summary, which frees room in the context window. The command queues the request. A provider without a compaction command of its own receives "/compact" as a message.

The request waits in the agent's input queue behind the inputs before it, and it waits for the current turn to end. "agent queue list" shows it, and "agent queue remove" takes it back while it waits.

A subagent refuses a compaction.

_Mutates state._

```text
leapmux agent compact <agent> [flags]
```

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent compact 87a19d5f
```

### `leapmux agent set`

Change an agent's model, effort, permission mode, role or another option.

A running agent gets the instructions and the entries of a new role with its next input. The model and the other choices of the role count only at the start of an agent. "`--role` none" removes the role.

An agent cannot change its own permissions, role or other options, or those of an agent that opened it. It can change its own model and effort, and every setting of another agent. A terminal that an agent opened has the same limits.

_Mutates state._

```text
leapmux agent set <agent> [flags]
```

| Flag | Description |
|---|---|
| `--model string` | model id |
| `--effort string` | effort id |
| `--permission-mode string` | permission mode |
| `--permissions string` | a standard permission preset, which the Worker turns into the settings of the agent's provider (one of: smart, bypass) |
| `--option string` | provider option as key=value. Repeat this flag to set multiple options. Run `agent get --options` to list options (repeatable) |
| `--role string` | the role: its name, its id, or a unique prefix of its id; "none" removes the role |

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent set 87a19d5f --model opus --effort high

# Set an option that only one provider has.
leapmux agent set 87a19d5f --option permission_profile=:workspace

# Select the agent's Bypass permission preset.
leapmux agent set 87a19d5f --permissions bypass
leapmux agent set 87a19d5f --role Reviewer
```

### `leapmux agent messages`

Print an agent's messages, or follow new ones.

A message that another agent sent prints its sender after its source, and `--json` states the sender as sender.

_Aliases: `msg`._

```text
leapmux agent messages [agent] [flags]
```

**Pagination**

| Flag | Description |
|---|---|
| `--anchor string` | page to print (one of: latest, oldest, before, after; default: latest) |
| `--cursor-seq int` | the seq that `--anchor` before or after starts from; the page excludes it |
| `--around int` | center the page around this sequence number |
| `-n, --limit int` | messages per page (default: 50) |
| `-f, --follow` | print new messages as they arrive, until interrupted |

**Display**

| Flag | Description |
|---|---|
| `--raw` | print raw provider JSON payloads in text mode |
| `--full` | do not truncate long message lines in text mode |
| `--markdown` | render messages as Markdown sections |
| `--summary` | append current goal, todos, and active background tasks after the messages |

**Scope**

| Flag | Description |
|---|---|
| `--include-closed` | allow reading retained messages of a closed agent |
| `--worker string` | Worker hosting the agent (id, prefix, or name); helpful with `--include-closed` |

_Common: `[agent]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent messages 87a19d5f

# Print new messages as they arrive, one JSON envelope per line.
leapmux agent messages 87a19d5f --follow --json
```

### `leapmux agent queue`

Inspect, edit, steer, preempt, retry, reorder, pause, and clear an agent's input queue.

Aliases: `q`.

#### `leapmux agent queue list`

List the inputs that wait in an agent's input queue, first to last: the messages that "agent send" sent, the clears and the compactions.

A message that a process in another agent's tab sent is an agent_message. FROM states the agent that sent it, and `--json` states it as sender.

Each input has a state:

- queued: the input waits for its turn.
- dispatching: the agent reads the input now.
- awaiting_echo: the agent took the input into its running turn, and LeapMux waits for the agent to confirm it.
- failed: the input did not reach the agent. The error states why.
- delivery_uncertain: the input may not have reached the agent.

The queue holds while it is paused, while its first input failed or may not have reached the agent, and while LeapMux has its first input open in an editor. The result states a pause and its reason, and the command states each other cause on stderr.

-q prints the id of each input.

_Aliases: `ls`._

```text
leapmux agent queue list [agent] [flags]
```

_Common: `[agent]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent queue list 87a19d5f

# Print the queue as data, with the reorder segment of each input.
leapmux agent queue list 87a19d5f --json
```

#### `leapmux agent queue remove`

Remove one or more inputs from an agent's input queue. The agent never reads them.

An input that the agent already reads stays: the command fails with conflict. A removal also ends an edit of the input that LeapMux has open.

A retry of the `agent send --request-id` run that queued the input queues nothing for 7 days after the removal.

_Aliases: `rm` · Mutates state._

```text
leapmux agent queue remove <agent> <input>... [flags]
```

_Common: `<agent>`, `<input>...`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent queue remove 87a19d5f 3kQ9xZ1b

# Remove two queued inputs in one call.
leapmux agent queue remove 87a19d5f 3kQ9xZ1b 9Lm2Pq7c
```

#### `leapmux agent queue move`

Move an input to another place in an agent's input queue. `--before`, `--after`, `--first` or `--last` gives the place.

An input moves only among the inputs of its reorder segment, as in LeapMux:

- The inputs that the agent reads as soon as it can form one segment, and the inputs that `--at` holds until one time form another. An input never moves past an input of another time.
- An input that the agent already reads is locked. It stays in its place, and the inputs on its two sides form two segments.

`--first` and `--last` mean the first and the last place of the segment. `agent queue list --json` states the segment of each input as reorder_segment.

_Aliases: `mv` · Mutates state._

```text
leapmux agent queue move <agent> <input> [flags]
```

| Flag | Description |
|---|---|
| `--before string` | move the input before this input, as an id or a unique prefix |
| `--after string` | move the input after this input, as an id or a unique prefix |
| `--first` | move the input to the first place of its segment |
| `--last` | move the input to the last place of its segment |

_Common: `<agent>`, `<input>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Move an input before another one.
leapmux agent queue move 87a19d5f 3kQ9xZ1b --before 9Lm2Pq7c

# Make an input the next one that the agent reads.
leapmux agent queue move 87a19d5f 3kQ9xZ1b --first
```

#### `leapmux agent queue get`

Read the full text and metadata of one queued input.

_Does not support `-q` / `--quiet`._

```text
leapmux agent queue get <agent> <input> [flags]
```

_Common: `<agent>`, `<input>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent queue get 87a19d5f 3kQ9xZ1b
```

#### `leapmux agent queue edit`

Replace the text or the schedule of a queued input.

Only the user can edit a queued input, and nobody can edit a message that an agent sent. To change your own message or its time, remove it and send a new one.

_Mutates state._

```text
leapmux agent queue edit <agent> <input> [text] [flags]
```

| Argument | Description |
|---|---|
| `[text]` | Replacement message text, or "-" for stdin. |

| Flag | Description |
|---|---|
| `--file string` | read replacement text from this file ("-" reads stdin) |
| `--at string` | set a new schedule (RFC 3339 with offset, or +duration) |
| `--clear-schedule` | remove the input's scheduled send-not-before time |
| `--takeover` | take over an active edit lease held by another client |

_Common: `<agent>`, `<input>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent queue edit 87a19d5f 3kQ9xZ1b "Run only unit tests"
leapmux agent queue edit 87a19d5f 3kQ9xZ1b --at +15m
```

#### `leapmux agent queue steer`

Inject a queued input into the agent's active turn immediately.

_Mutates state._

```text
leapmux agent queue steer <agent> [input] [flags]
```

| Argument | Description |
|---|---|
| `[input]` | A queued input's id, as "agent queue list" prints it, or a unique prefix of it. When omitted, steers the first steerable input. A steered input moves ahead of the inputs that wait for the turn to end. |

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent queue steer 87a19d5f
leapmux agent queue steer 87a19d5f 3kQ9xZ1b
```

#### `leapmux agent queue preempt`

Interrupt the running turn of an agent, and send a queued input to it next. The work that the turn did not finish is lost. To send the input into the turn instead, run `leapmux agent queue steer`.

While the agent compacts its context, this command does not interrupt the compaction. It says so on stderr, and the agent reads the input next, after the compaction. `leapmux agent queue list --json` states preempts_after_compaction on the input meanwhile. To cancel, remove or edit the input, or pause the queue. A later preemption with another input takes the place of this one.

The command never goes through a pause. When the queue is paused, it fails with conflict: run `leapmux agent queue resume` first. `leapmux agent interrupt` interrupts the turn also, but it pauses the queue. A subagent does not accept a preemption.

_Mutates state._

```text
leapmux agent queue preempt <agent> [input] [flags]
```

| Argument | Description |
|---|---|
| `[input]` | A queued input's id, as "agent queue list" prints it, or a unique prefix of it. When omitted, preempts with the first preemptable input. The input moves ahead of the other waiting inputs and dispatches next. |

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent queue preempt 87a19d5f
leapmux agent queue preempt 87a19d5f 3kQ9xZ1b
```

#### `leapmux agent queue advance`

Resume a paused queue, then steer or preempt with its first eligible input.

_Mutates state._

```text
leapmux agent queue advance <agent> [flags]
```

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent queue advance 87a19d5f
```

#### `leapmux agent queue retry`

Retry a failed or delivery-uncertain queued input.

_Mutates state._

```text
leapmux agent queue retry <agent> [input] [flags]
```

| Argument | Description |
|---|---|
| `[input]` | A queued input's id, as "agent queue list" prints it, or a unique prefix of it. When omitted, retries the failed or uncertain head input. |

| Flag | Description |
|---|---|
| `--confirm-uncertain` | confirm retrying an input whose earlier delivery state was uncertain |

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent queue retry 87a19d5f
leapmux agent queue retry 87a19d5f 3kQ9xZ1b --confirm-uncertain
```

#### `leapmux agent queue clear`

Remove all unlocked inputs waiting in an agent's queue.

_Mutates state._

```text
leapmux agent queue clear <agent> [flags]
```

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent queue clear 87a19d5f
```

#### `leapmux agent queue pause`

Pause an agent's input queue. The agent finishes its current turn, and then reads no queued input until the queue resumes. New inputs still join the queue.

LeapMux pauses a queue by itself too: when somebody interrupts the agent, when the agent stops, when LeapMux restarts while the agent works, and when an input does not reach the agent. "agent queue list" states why a queue is paused.

_Mutates state._

```text
leapmux agent queue pause <agent> [flags]
```

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent queue pause 87a19d5f
```

#### `leapmux agent queue resume`

Resume an agent's input queue, whatever paused it, so that the agent reads the next input when it can.

A failed input keeps its failure. While the first input failed, or while LeapMux has it open in an editor, the queue still holds, and the command says so on stderr. Remove the failed input with "agent queue remove", or retry it with "agent queue retry".

_Mutates state._

```text
leapmux agent queue resume <agent> [flags]
```

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent queue resume 87a19d5f
```

### `leapmux agent goal`

Read, set, pause, resume, or clear an agent's standing session goal.

#### `leapmux agent goal get`

Show an agent's current standing goal (default: this agent).

_Does not support `-q` / `--quiet`._

```text
leapmux agent goal get [agent] [flags]
```

_Common: `[agent]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent goal get
leapmux agent goal get 87a19d5f
```

#### `leapmux agent goal set`

Set a standing session goal on a running agent.

_Mutates state._

```text
leapmux agent goal set <agent> <objective> [flags]
```

| Argument | Description |
|---|---|
| `<objective>` | The standing goal objective text. |

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent goal set 87a19d5f "Fix all failing tests and keep CI green"
```

#### `leapmux agent goal pause`

Pause an agent's active standing goal.

_Mutates state._

```text
leapmux agent goal pause <agent> [flags]
```

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent goal pause 87a19d5f
```

#### `leapmux agent goal resume`

Resume a paused standing goal.

_Mutates state._

```text
leapmux agent goal resume <agent> [flags]
```

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent goal resume 87a19d5f
```

#### `leapmux agent goal clear`

Clear an agent's standing goal.

_Mutates state._

```text
leapmux agent goal clear <agent> [flags]
```

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent goal clear 87a19d5f
```

### `leapmux agent todos`

List an agent's current to-do items (default: this agent).

```text
leapmux agent todos [agent] [flags]
```

_Common: `[agent]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent todos
leapmux agent todos 87a19d5f
```

### `leapmux agent tasks`

List an agent's background tasks and subagent runs (default: this agent).

```text
leapmux agent tasks [agent] [flags]
```

| Flag | Description |
|---|---|
| `--active` | show only running or pending background tasks |

_Common: `[agent]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent tasks
leapmux agent tasks 87a19d5f --active
```

### `leapmux agent usage`

Show an agent's live cost, context usage, rate limits, and running tool (default: this agent).

_Does not support `-q` / `--quiet`._

```text
leapmux agent usage [agent] [flags]
```

_Common: `[agent]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent usage
leapmux agent usage 87a19d5f --json
```

### `leapmux agent tree`

Show an agent and its descendant subagents and spawned agents (default: this agent).

```text
leapmux agent tree [agent] [flags]
```

| Flag | Description |
|---|---|
| `--all` | include finished unopened subagents |

_Common: `[agent]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent tree
leapmux agent tree 87a19d5f

# Include finished unopened subagents.
leapmux agent tree --all
```

### `leapmux agent open-tab`

Open or revive a subagent's transcript as a tab in a workspace.

_Mutates state._

```text
leapmux agent open-tab <subagent> [flags]
```

| Argument | Description |
|---|---|
| `<subagent>` | The subagent id (from "agent tree" or "agent tasks"). |

| Flag | Description |
|---|---|
| `--workspace string` | workspace to open the tab in (default: this tab's workspace, or sole active workspace) |
| `--tile string` | tile to open the tab in (default: the workspace's first tile) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent open-tab 5e9a01bc
leapmux agent open-tab 5e9a01bc --workspace self
```

### `leapmux agent startup`

Respond to a pending agent startup prompt (for example, OS Keychain confirmation).

#### `leapmux agent startup approve`

Proceed with a pending agent startup prompt.

_Mutates state._

```text
leapmux agent startup approve <agent> [flags]
```

| Flag | Description |
|---|---|
| `--prompt-id string` | prompt id to answer (default: the agent's current pending startup prompt) |

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent startup approve 87a19d5f
```

#### `leapmux agent startup cancel`

Cancel a pending agent startup prompt.

_Mutates state._

```text
leapmux agent startup cancel <agent> [flags]
```

| Flag | Description |
|---|---|
| `--prompt-id string` | prompt id to answer (default: the agent's current pending startup prompt) |

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent startup cancel 87a19d5f
```

### `leapmux agent retry-turn`

Stop a slow turn and retry it on the offered faster model.

_Mutates state._

```text
leapmux agent retry-turn <agent> [flags]
```

| Flag | Description |
|---|---|
| `--turn-id string` | turn id from the retry offer (default: auto-read from live session info) |
| `--model string` | model id from the retry offer (default: auto-read from live session info) |

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent retry-turn 87a19d5f
leapmux agent retry-turn 87a19d5f --turn-id turn-1 --model gpt-5-fast
```

### `leapmux agent approve-review`

Record approval for an action denied by the automatic reviewer.

_Mutates state._

```text
leapmux agent approve-review <agent> [flags]
```

| Flag | Description |
|---|---|
| `--message-id string` | transcript message id containing the denied review (required) |
| `--review-id string` | review id within that message (required) |

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent approve-review 87a19d5f --message-id msg-1 --review-id rev-1
```

### `leapmux agent message`

Fetch a single transcript message by sequence number.

_Does not support `-q` / `--quiet`._

```text
leapmux agent message <agent> <seq> [flags]
```

| Argument | Description |
|---|---|
| `<seq>` | Positive message sequence number. |

| Flag | Description |
|---|---|
| `--raw` | print raw provider JSON payload in text mode |

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent message 87a19d5f 42
leapmux agent message self 42 --json
```

### `leapmux agent span`

Fetch all transcript messages belonging to a tool or subagent span.

_Does not support `-q` / `--quiet`._

```text
leapmux agent span <agent> <span-id> [flags]
```

| Argument | Description |
|---|---|
| `<span-id>` | Tool or subagent span id (for example, toolu_01...). |

| Flag | Description |
|---|---|
| `--session-id string` | optional provider session id to disambiguate spans across sessions |
| `--raw` | print raw provider JSON payloads in text mode |

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent span 87a19d5f toolu_01AbCd
```

### `leapmux agent landmarks`

List transcript landmarks (prompts, answers, turn ends, reports, compactions, errors) and sequence limits (default: this agent).

```text
leapmux agent landmarks [agent] [flags]
```

_Common: `[agent]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent landmarks
leapmux agent landmarks 87a19d5f
```

### `leapmux agent export`

Export an agent's complete transcript as Markdown, text, or JSON (default: this agent).

_Does not support `-q` / `--quiet`._

```text
leapmux agent export [agent] [flags]
```

| Flag | Description |
|---|---|
| `--style string` | export style (one of: markdown, text, json; default: markdown) |
| `-o, --output string` | write exported transcript to this file instead of stdout |

_Common: `[agent]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent export 87a19d5f --output transcript.md
leapmux agent export self --style text
```

### `leapmux agent recoveries`

List agents whose input queue is paused waiting for process recovery approval.

```text
leapmux agent recoveries [flags]
```

| Flag | Description |
|---|---|
| `--provider string` | filter recovery targets by agent provider |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent recoveries
leapmux agent recoveries --provider claude
```

### `leapmux agent recover`

Approve process recovery for an agent paused for login or process recovery.

_Mutates state._

```text
leapmux agent recover <agent> [flags]
```

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent recover 87a19d5f
```

### `leapmux agent search`

Search agent conversation transcripts across one or more Workers.

Plaintext transcripts stay on each Worker and are searched locally over E2EE; a Hub that only observes cannot read them. Omit `--worker` and `--agent` to fan out across every online Worker in parallel.

```text
leapmux agent search <query> [flags]
```

**Filter**

| Flag | Description |
|---|---|
| `--agent string` | search only this agent (id, prefix, title, or "self") |
| `--provider string` | search only agents using this provider (such as claude, codex) |
| `--since string` | include only messages at or after this RFC 3339 time or lookback duration (such as 24h, 30m) |
| `--in string` | limit matches to these transcript parts (prompt, reply, thinking, plan, tool_call, tool_output, error, notification) (repeatable) |
| `--include-archived` | include messages from archived workspaces |
| `--include-closed` | include retained messages from closed agents |
| `--workspace string` | search only agents belonging to this workspace |
| `--worker string` | read only this Worker (default: every online Worker): an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" |

**Match**

| Flag | Description |
|---|---|
| `--regex` | treat &lt;query&gt; as an RE2 regular expression |
| `--case-sensitive` | match case-sensitively (default is case-insensitive) |
| `--sort string` | result ordering (one of: best, newest, oldest, source; default: newest) |
| `--cursor string` | pagination cursor from a previous search response |
| `-n, --limit int` | maximum number of hits to return (max 200) (default: 50) |

**Output**

| Flag | Description |
|---|---|
| `--require-complete` | fail with non-zero exit if any Worker fails or is offline |

```sh
leapmux agent search "race condition"
leapmux agent search "v[0-9]+\.[0-9]+" --regex --provider claude --since 24h
leapmux agent search "timeout" --agent 87a19d5f --limit 20
```

### `leapmux agent fork`

Open a new agent tab with a copy of an agent's conversation history and settings.

A copy of the history has these conditions:

- The source agent is idle: it does not work and does not wait for an answer. An agent can therefore fork itself only with `--fresh`.
- The provider can copy a session, and the agent has one.
- Some providers copy the history only into the source directory. They refuse `--worktree` and another `--dir`.

`--fresh` copies only the settings (provider, model, effort, permission mode, provider options, and working directory) into an empty session. It needs none of these conditions, and it also takes another Worker with `--worker`.

The fork requests access to the primary directory only. Repeat `--add-dir` for each additional directory on the target Worker. Use `--fresh` `--scratch` to start with a new folder and no history.

Pass `--worktree` &lt;branch&gt; to fork the agent directly into a fresh git worktree, or override individual settings (`--model`, `--effort`, `--permission-mode`, `--permissions`, `--option`, `--dir`, `--title`).

`--permissions` selects a standard permission preset in place of the source agent's settings for the axes that the preset sets. With `--fresh`, `--permissions` default starts with the provider's own default permissions.

The fork keeps the role of the source agent. `--role` gives it another one, and the choices of that role replace the settings of the source agent.

_Mutates state._

```text
leapmux agent fork <agent> [prompt] [flags]
```

| Argument | Description |
|---|---|
| `[prompt]` | Optional first message to send to the forked agent ("-" reads stdin). Mutually exclusive with `--message` and `--file`. |

**Agent**

| Flag | Description |
|---|---|
| `--model string` | override model id |
| `--effort string` | override reasoning effort |
| `--permission-mode string` | override permission mode |
| `--option string` | override provider option as key=value; repeat for more than one (repeatable) |
| `--title string` | tab title (default: "&lt;source title&gt; (fork)") |
| `--role string` | the role of the agent: its name, its id, or a unique prefix of its id. "none" means no role, also for a fork of an agent with one. The role fills each choice that no flag states. Run `leapmux role list` to list the roles |
| `--no-workspace-memory` | start without the instructions and the entries of the workspace. A fork does what its source does, unless you state the flag, also with =false |

**Session &amp; Input**

| Flag | Description |
|---|---|
| `--fresh` | clone settings into a fresh empty session without copying conversation history |
| `-m, --message string` | queue a first message on the forked agent ("-" reads stdin) |
| `--file string` | read the first message from this file ("-" reads stdin) |
| `--attach string` | attach this file to the first message; repeat for more than one (repeatable) |

**Wait**

| Flag | Description |
|---|---|
| `--wait` | wait until the forked agent settles (and print its reply when a message was sent) |
| `--all` | with `--wait` and a message, print every reply, not only the last one |

**Git &amp; Directory**

| Flag | Description |
|---|---|
| `--dir string` | working directory of the new agent: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: the directory of the source agent) |
| `--scratch` | create a new retained Scratch folder on the Worker |
| `--add-dir string` | request access to another absolute directory on this Worker (repeat for each directory) (repeatable) |
| `--worktree string` | create a git worktree on this new branch and start in it |
| `--use-worktree string` | start in an existing git worktree by path, path:&lt;path&gt;, or branch:&lt;branch&gt; |
| `--checkout string` | check out this existing branch first |
| `--new-branch string` | create this branch and check it out first |
| `--base string` | the branch that `--worktree` or `--new-branch` starts from (default: the current branch) |

**Placement**

| Flag | Description |
|---|---|
| `--workspace string` | workspace of the new tab (default: the workspace of this tab); the tab lands on its first tile unless `--tile` says otherwise |
| `--tile string` | tile of the new tab (default: the tile of this tab) |
| `--first` | put the new tab first in manual workspace order. Pinned tabs stay first |
| `--last` | put the new tab last in manual workspace order. Pinned tabs stay first |
| `--before string` | put the new tab before this tab in manual workspace order. Pinned tabs stay first |
| `--after string` | put the new tab after this tab in manual workspace order. Pinned tabs stay first |
| `--child` | open under the tab that ran the command |
| `--parent string` | open under this tab |
| `--top-level` | open without a parent tab |
| `--attention string` | notification policy for the new tab (default: delegated with `--child` or `--parent`, normal otherwise) (one of: normal, delegated, muted) |
| `--focus` | show the new tab in the open LeapMux windows (default: on in an interactive terminal, off in an agent tab, in CI, and in a script; $LEAPMUX_FOCUS_NEW overrides this) |
| `--no-focus` | keep the new tab in the background |

_Common: `<agent>`, `--permissions`, `--request-id`, `--timeout`, `--output-schema`, `--schema-retries`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent fork 87a19d5f
leapmux agent fork 87a19d5f "Try an alternative implementation" --worktree alt-approach --base main
leapmux agent fork self --fresh --model opus --title reviewer
```

### `leapmux agent request-status`

Inspect the durable Worker state of a previous "agent send" by its `--request-id` (whether explicit or auto-generated).

Reports whether the request is not_found, queued, dispatching, waiting_for_user, in_progress, completed, interrupted, failed, or unproved, together with any replies recorded for that input.

```text
leapmux agent request-status <agent> <request-id> [flags]
```

| Flag | Description |
|---|---|
| `--all` | include every reply message for this request, not only the last one |

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent request-status 87a19d5f release-2026-11-19
leapmux agent request-status 87a19d5f 550e8400-e29b-41d4-a716-446655440000 --json
```

### `leapmux agent launch-status`

Check an exact agent open or fork attempt.

```text
leapmux agent launch-status <attempt-id> [flags]
```

| Argument | Description |
|---|---|
| `<attempt-id>` | The full ID from the launch receipt. |

| Flag | Description |
|---|---|
| `--worker string` | the Worker from the launch receipt (required) |

```sh
leapmux agent launch-status id:019c1234-abcd-7000-8000-0123456789ab --worker id:worker-1234
```

### `leapmux agent providers`

List providers, permission presets, options, and directory capabilities on a Worker.

Pass `--options` to include each provider's models, efforts, and permission modes. Pass `--refresh` with `--options` to probe each listed provider live before printing.

The table columns and corresponding structured output fields describe additional directory support:

- EXTRA DIRS (supports_additional_dirs) applies to `--add-dir` on a fresh launch, including `agent fork --fresh`.
- CHECK AT START (checks_additional_dirs_at_start) means the provider must confirm the grant during startup for a supported launch.
- RESUME DIRS (supports_additional_dirs_on_resume) applies to `--add-dir` with `agent open --resume`.
- FORK DIRS (supports_additional_dirs_on_fork) applies to `--add-dir` when "agent fork" copies the session history.

The Worker refuses unsupported directory operations before publishing a tab. A provider that refuses the grant during startup can leave a published agent ID even though the command exits with an error. Inspect that ID with "agent get" on the same Worker and use the status command from the receipt when it is present. When the receipt includes a replay command, run it as printed to repeat the exact request, including its directory order, on the same Hub and Worker. Replaying an already published attempt keeps its original agent ID.

```text
leapmux agent providers [provider] [flags]
```

| Argument | Description |
|---|---|
| `[provider]` | Optional provider name or alias to inspect (such as codex). |

| Flag | Description |
|---|---|
| `--options` | include each provider's option groups and choices |
| `--refresh` | probe live option groups for each listed provider (requires `--options`) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent providers
leapmux agent providers --worker name:build-box

# Show the models and options of one provider.
leapmux agent providers codex --options

# Probe live options from every installed provider.
leapmux agent providers --options --refresh
```

### `leapmux agent sessions`

List the earlier sessions of a provider in one directory, newest first: the sessions that `agent open --resume` continues with the same `--provider`, `--worker` and `--dir`.

The Worker lists the sessions that LeapMux started and the sessions that the provider's own store holds, such as a session that you started in a terminal. It leaves out each session that an open agent runs, because a second process on one session damages the session. It returns only the newest sessions, up to a limit of its own.

A session's title is empty when the provider stores none.

```text
leapmux agent sessions [flags]
```

| Flag | Description |
|---|---|
| `--provider string` | agent provider; when neither this flag nor the variable gives one, the only provider that the Worker offers (default: $LEAPMUX_CONTROL_AGENT_PROVIDER) |
| `--dir string` | the directory that the sessions ran in: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# List the sessions of this tab's provider in this tab's directory.
leapmux agent sessions

# List the Claude Code sessions of a directory on another Worker.
leapmux agent sessions --provider claude --worker name:build-box --dir '~/src/app'

# Keep the id of the newest session, for agent open --resume.
S=$(leapmux agent sessions --provider claude -q | head -1)
```

### `leapmux agent close`

Close one or more agent tabs and stop their processes. A close of a parent also closes every tab below it. The command refuses the whole close when one of the tabs to close is pinned. Unpin that tab first with `leapmux tab unpin`.

The last tab of a worktree, or of a branch with work that exists nowhere else, needs a decision about the checkout. Without `--worktree`, the command refuses to close it.

- keep: leave the files and the branch as they are. The close of a parent needs this value, and the close of several tabs takes no other one.
- push: push the commits of the branch, and leave the files as they are. It does not commit your changes. To push them too, commit them first.
- discard: delete the worktree and its branch. The command refuses a branch with commits that no other local branch, no tag, and no remote-tracking ref holds. It also refuses a worktree with uncommitted changes, an initialized submodule, a nested checkout, or a Git filter that the Worker could not inspect. `--force` deletes both also in these cases, and this work is lost. The result gives the commit ID that the branch had, and the command that restores the branch.

`--layout-only` removes a tab whose Worker is deregistered, and detaches its direct children.

_Aliases: `rm` · Mutates state._

```text
leapmux agent close <agent>... [flags]
```

| Flag | Description |
|---|---|
| `--worktree string` | what happens to the checkout when this is its last tab; a close that also closes child tabs needs keep; discard deletes the worktree and its branch (one of: keep, push, discard) |
| `--force` | with `--worktree` discard, delete the worktree and its branch also when this loses uncommitted changes, or commits that no other ref holds |
| `--layout-only` | remove one stale tab from the layout after its Worker is deregistered |
| `--allow-busy` | close even if work is in progress or the Worker cannot verify the tab's activity |
| `--allow-self` | close the tab even when it is this tab, which ends this command's own process |

_Common: `<agent>...`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent close 87a19d5f

# Close the last tab of a worktree and keep the worktree.
leapmux agent close 87a19d5f --worktree keep
```

### `leapmux agent rename`

Rename an agent tab.

_Mutates state._

```text
leapmux agent rename <agent> <title> [flags]
```

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent rename self "Release notes"
```

### `leapmux agent reveal`

Show a tab in every LeapMux window that you have open: each window switches to the tab's workspace, and the tab becomes the active tab of its tile, as a click on the tab in the sidebar does.

Nothing stores the reveal. Which tab a window shows stays the window's own state, so a window that you open later shows what it showed before. A window that does not know the tab yet waits about 5 seconds for it, and then ignores the command.

_Mutates state._

```text
leapmux agent reveal <agent> [flags]
```

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent reveal 87a19d5f

# Bring the tab that runs this command into view.
leapmux agent reveal self
```

### `leapmux agent btw`

Ask a read-only question in a side chat without interrupting the agent.

Another provider, model, or effort can answer. The settings of the agent do not change, and the answer uses the plan or the credit of the provider that answers.

The question and its answer appear in Side Chats in the app for 30 days.

```text
leapmux agent btw <agent> <question> [flags]
```

| Flag | Description |
|---|---|
| `--timeout duration` | maximum time for the answer (default: 1m30s) |
| `--provider string` | agent provider that answers (default: the provider of the agent; necessary when that provider cannot answer in a side chat) |
| `--model string` | model that answers (default: the model of the agent, or the default of another provider) |
| `--effort string` | reasoning effort of the answer |

_Common: `<agent>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent btw 87a19d5f "What is this change testing?"

# Let another model answer, and leave the model of the agent as it is.
leapmux agent btw 87a19d5f "Is this lock order safe?" --provider codex --effort high
```

### `leapmux agent failover`

Replace an agent with a different agent in the same tab position.

_Mutates state._

```text
leapmux agent failover <agent> [flags]
```

| Flag | Description |
|---|---|
| `--provider string` | replacement agent |
| `--model string` | model for the replacement |
| `--effort string` | reasoning effort for the replacement |
| `--note string` | handoff note for the replacement |
| `--request-id string` | idempotency key for a repeat of the same failover |

_Common: `<agent>`, `--permissions`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux agent failover 87a19d5f --provider codex --note "Continue the review"
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `<agent>` | An agent id, a unique prefix of 4 or more characters of one, "id:&lt;id&gt;" for an id or id prefix, "title:&lt;title&gt;" or a bare case-insensitive title, "parent" for the calling agent's parent, or "self" for the agent tab that runs this command. |
| `--workspace string` | narrow target lookup to this workspace (an id, a prefix, "title:&lt;title&gt;" or "self") |
| `[request]` | The request's handle, as "agent requests" prints it, or a unique prefix of it. |
| `<input>` | A queued input's id, as "agent queue list" prints it, or a unique prefix of it. |

**Agent**

| Argument or flag | Description |
|---|---|
| `--permissions string` | a standard permission preset (smart, bypass), or default for the provider's own default (one of: smart, bypass, default) |

**Session &amp; Input**

| Argument or flag | Description |
|---|---|
| `--request-id string` | an id of your choice that makes a retry safe: a second run with the same id and the same arguments creates nothing new |

**Wait**

| Argument or flag | Description |
|---|---|
| `--timeout duration` | with `--wait`, stop waiting after this long, such as 90s or 30m; 0 waits without a limit (default: 0s) |
| `--output-schema string` | validate the reply against a JSON Schema (file path, inline JSON object, or "-" for stdin); requires `--wait` |
| `--schema-retries int` | with `--output-schema`, maximum corrective follow-up turns on validation failure (0-10) (default: 2) |

**Placement**

| Argument or flag | Description |
|---|---|
| `--worker string` | Worker: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" (default: $LEAPMUX_CONTROL_WORKER_ID) |
