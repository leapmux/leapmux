---
title: "Wait for Agents, Terminals, and Events"
description: "Continue a script when an agent replies, asks a question, or finishes, when a terminal command ends, or when any event happens in your workspaces."
type: docs
weight: 3
---

A script must often wait: for the reply of an agent, for the end of a build, or for a question. The commands on this page wait without a `sleep` loop, because LeapMux tells the command when something happens.

| You wait for | Use |
| --- | --- |
| The reply to one message | [`leapmux agent send --wait`](#ask-an-agent-and-wait-for-the-reply) |
| Several agents that work at the same time | [`leapmux agent wait`](#wait-for-several-agents) |
| A program in a terminal tab | [`leapmux terminal wait`](#wait-for-a-terminal) |
| A program without a terminal, and its exit code | [`leapmux worker exec`](/docs/cli/remote-commands/) |
| Any event in your workspaces | [`leapmux events`](#follow-events) |

The examples run in a tab in LeapMux. In your own terminal, first [choose where new tabs open](/docs/cli/cli-guide/#where-a-new-tab-opens). Replace `npm test` with the command of your project.

## Ask an agent and wait for the reply

1. Start an agent, and keep its ID:

   ```sh
   A=$(leapmux agent open --provider claude -q)
   ```

2. Send a message, and wait:

   ```sh
   leapmux agent send "$A" "Run npm test. Which tests fail, and why?" --wait --timeout 10m
   ```

If the agent already works when you send the message, the message waits in the queue until the running turn ends. The command prints the last reply of the agent. With `--all`, it prints every reply. Always give a `--timeout`, because the command waits without a limit otherwise.

The exit code tells the script what happened:

| Exit code | What happened | What to do |
| --- | --- | --- |
| 0 | The agent finished its turn, and the reply is on standard output. | Continue. |
| 5 | The agent already waited for an answer, so the command did not send your message. | Answer the agent, and send the message again. |
| 6 | The time ended, the agent asks you something, or its turn failed. | Do not send the message again. Look at `leapmux agent requests "$A"` and `leapmux agent messages "$A"`. |

`leapmux agent open --wait "Run npm test."` does both steps in one command. With `-q`, it prints the ID of the agent instead of the reply, after the wait ends.

### Get the reply as JSON

{{< tip-of-the-day >}}
Add `--output-schema` to `leapmux agent send --wait` to get a reply that a script can read. The agent corrects a reply that does not match.
{{< /tip-of-the-day >}}

A script cannot rely on free text. Give the command a [JSON Schema](https://json-schema.org/), and it accepts only a reply that matches:

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/tests.schema.json" <<'JSON'
{
  "type": "object",
  "required": ["passed", "failures"],
  "properties": {
    "passed": { "type": "boolean" },
    "failures": { "type": "array", "items": { "type": "string" } }
  }
}
JSON

leapmux agent send "$A" "Run npm test, and report the result." \
  --wait --timeout 10m --output-schema "$LEAPMUX_DIR/tmp/tests.schema.json" \
  > "$LEAPMUX_DIR/tmp/tests.json" &&
  jq -r '.failures[]' "$LEAPMUX_DIR/tmp/tests.json"
```

If a reply does not match, the command sends the errors to the agent and waits for a new reply, at most two times. `--schema-retries` changes this number, up to 10. If no reply matches, the command exits with 6.

`$LEAPMUX_DIR` is [a folder for such files](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir) that LeapMux sets in each tab.

## Wait for several agents

{{< tip-of-the-day >}}
Run `leapmux agent wait` with `--any` to continue as soon as the first of several agents finishes or asks a question.
{{< /tip-of-the-day >}}

Start the agents with their tasks, and wait for the first one that needs you:

```sh
A=$(leapmux agent open --provider claude --message "Fix the failing login test" -q)
B=$(leapmux agent open --provider codex --message "Update docs/login.md" -q)
leapmux agent wait "$A" "$B" --any --timeout 30m
```

```text
AGENT     STATE             REACHED  REASON   REQUESTS
87a19d5f  waiting_for_user  true     request  3kQ9xZ1b
5c2e0b91  working           false    -        -
```

Look at **REASON** in each row with `true`:

- **`idle`:** The agent finished. Read its reply with `leapmux agent messages <agent>`, and leave it out of the next wait.
- **`request`** or **`waiting_for_user`:** The agent asks you something. Show it with `leapmux agent requests <agent>`. Answer it with `leapmux agent approve`, `leapmux agent deny`, or `leapmux agent answer`, and wait again. Until you answer, the next wait ends at once for the same request.

Without `--any`, the command waits until each agent reached one of these states. To wait for one state only, add `--until`, for example `--until idle`. [`leapmux agent wait`](/docs/reference/commands/agents/#leapmux-agent-wait) lists the states.

In an agent tab, `leapmux agent wait children` waits for all agents that this agent started. An agent cannot wait for itself.

## Wait for a terminal

{{< tip-of-the-day >}}
Wait for a line such as "Listening on" with `leapmux terminal wait` and its flag `--text`, so that a script starts its next step when a server is ready.
{{< /tip-of-the-day >}}

Use a terminal tab when you want to watch the program, or when the program needs a screen. Open one first:

```sh
T=$(leapmux terminal open -q)
```

Each wait below exits with 6 when its `--timeout` ends first.

### Wait for a line of text

This command starts a dev server and ends when a line holds `Local:`. The server continues to run:

```sh
leapmux terminal run "$T" 'npm run dev' --wait --text 'Local:' --timeout 1m
```

The wait looks only at the output that follows your command. It skips the text that the terminal showed before, and it skips the command line itself. You can therefore run the same command again, or end each command with the same marker, such as `echo DONE`. `--regex` takes a pattern, such as `'^Local:'`.

If another program still runs in the terminal, its output counts too.

To look also at the text that a terminal already shows, use `leapmux terminal wait "$T" --text 'Local:'`.

### Wait for the end of a program

The command must end the shell with `exit`. The wait then prints the exit code of the program:

```sh
T2=$(leapmux terminal open --command 'npm test; exit' -q)
CODE=$(leapmux terminal wait "$T2" --exit --timeout 15m)
echo "npm test ended with ${CODE:-unknown}"
leapmux terminal close "$T2" --worktree keep
```

The exit code of `terminal wait` itself is 0 when the shell ended, also when the tests failed. A script must therefore check `$CODE`. If you do not need a tab, use [`leapmux worker exec`](/docs/cli/remote-commands/#run-a-program), which returns the exit code of the program.

### Wait until the screen changes

Use this for a program that you control with single keys. This example types `h`, which shows the help of many dev servers. The offset makes sure that you do not miss output that comes before the wait starts:

```sh
OFFSET=$(leapmux terminal read "$T" --json | jq -r .data.screen_end_offset)
leapmux terminal send "$T" "h" --key enter
leapmux terminal wait "$T" --change --after-offset "$OFFSET" --timeout 30s
```

## Follow events

`leapmux events` prints one line for each thing that happens: a tab opens, an agent ends its turn or asks a question, a program in a terminal ends. It runs until you press `Ctrl+C`.

```sh
leapmux events --kind agent.turn_end,agent.request
```

- `--kind` selects events by name, or a family such as `agent`, `terminal`, or `automation` (`automation.created`, `automation.run_started`, `automation.run_ended`, `automation.check_failed`, `automation.condition_failed`). [`leapmux events`](/docs/reference/commands/workers-and-events/#leapmux-events) lists all of them.
- `--workspace` limits the events to one workspace, also an archived one. `--tab` limits them to one tab.
- `--limit 1` ends the command after the first event that `--kind` selects, and `--timeout` ends it after a time.
- `--json` prints one line of JSON for each event. The fields are in `.data`, such as `.data.kind`, `.data.tab_id`, and `.data.summary`.
- Events with a name such as `stream.ready` or `stream.gap` report the connection itself. With `--kind`, they go to standard error, so that your script reads only the events that it selected.

`leapmux events` shows changes only. To read the present state, use `leapmux tree` or `leapmux agent list`.

### Continue after an interruption

{{< tip-of-the-day >}}
Add `--checkpoint <file>` to `leapmux events`. When your script starts again, it gets the events that it missed.
{{< /tip-of-the-day >}}

With `--checkpoint`, the command saves its position in a file. The next run with the same file and the same `--kind` starts there and prints what happened in between:

```sh
leapmux events --kind agent.request --json \
  --checkpoint "${LEAPMUX_DIR:?}/tmp/requests.json"
```

- Add `--snapshot` to print the missed events and then exit. This is useful for a script that runs at fixed times.
- LeapMux keeps the events of agents and terminals for 7 days, and at most 4,096 for each tab. If your script stops for longer, it can lose events. The command then reports `stream.gap`.
- An event can come twice if the script stops while the command saves its position. The fields `journal_id`, `tab_stream_id`, and `sequence` are the same in both.

## Repeat a command safely

{{< tip-of-the-day >}}
Add your own `--request-id` to `leapmux agent send` or `leapmux agent open` in a script. You can then run the command again without a second message or a second agent.
{{< /tip-of-the-day >}}

When the connection ends during a command, you do not know if the agent has your message. With `--request-id`, you can run the same command again. LeapMux then returns the result of the first run, and sends nothing twice:

```sh
leapmux agent send "$A" "Write the release notes" --wait --timeout 10m \
  --request-id "release-notes-1.4"
```

This works for `agent send`, `agent open`, `agent fork`, and `terminal run`. Three rules apply:

- Use a new ID for each new message. The same ID with another text fails with `conflict`.
- Repeat the command when it failed with exit code 7. The Hub or the machine was not available, and a new try can succeed.
- For a message that you schedule with `--at`, give an absolute time, such as `2026-12-24T09:00:00Z`. A relative time such as `+10m` is different in each run.

Without `--request-id`, LeapMux chooses an ID and prints it in the error message. `leapmux agent request-status <agent> <request-id>` shows what happened to a message.

## If something goes wrong

### An agent possibly did not start

When the connection ends while `agent open` or `agent fork` runs, the message shows a command to check the start:

1. Run the command `leapmux agent launch-status …` from the message.
2. If it prints `ready`, the agent exists. If it prints `pending`, the agent still starts. If it prints `refused`, the agent did not start, and the output gives the reason.
3. If it prints `unknown`, the machine knows nothing about the request yet, but the request can still arrive. Run the retry command from the message. It uses the same request ID, so that no second agent starts.

The message shows no retry command when you used `--file`, `--attach`, `--output-schema`, or standard input. Check the status again a little later in that case.

### The wait ends at once

- **`leapmux agent wait`:** An agent already matches. For example, it still waits for the answer to a question.
- **`--text` of `leapmux terminal wait`:** The screen already shows the text. To wait for the output of a new command only, start the command with [`leapmux terminal run --wait`](#wait-for-a-line-of-text).

## Related

- [Commands Inside a Tab](/docs/cli/inside-a-tab/): notify the user, and show the progress on a tab.
- [CLI Reference](/docs/reference/cli-reference/#exit-codes): all exit codes and what to do.
- [Run Agents from CI](/docs/guides/run-in-ci/): a complete job.
