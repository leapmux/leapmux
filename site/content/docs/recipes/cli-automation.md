---
title: "Automate Agents & Terminals Without Polling"
description: "Script coding agents, interactive shells, and workspace events reliably using --wait, --output-schema, --request-id, terminal wait --change, and event checkpoints."
type: docs
weight: 4
---

Polling `sleep 5` loops wastes tokens, races output, and misses state transitions. Every wait primitive in the `leapmux` command-line interface (CLI) is event-driven over the encrypted Worker stream — no polling and no fragile screen scraping.

## 1. Ask an agent and validate its reply

Use `leapmux agent send --wait` to send a prompt, wait for the turn to settle, and print the agent's reply. Add `--output-schema` to enforce a JSON contract and `--request-id` so retrying after a network drop never sends a duplicate prompt.

The examples keep their input files under `$LEAPMUX_DIR/tmp`. LeapMux sets `LEAPMUX_DIR` in each agent and terminal that it starts. A CI job or another shell sets it to the `.leapmux` directory of the repository first:

```sh
# LeapMux sets LEAPMUX_DIR in each agent and terminal. Elsewhere, use the repository's .leapmux.
export LEAPMUX_DIR="${LEAPMUX_DIR:-$(git rev-parse --show-toplevel)/.leapmux}"
mkdir -p "$LEAPMUX_DIR/tmp"

RESULT=$(leapmux agent send title:ci-triage \
  --file "$LEAPMUX_DIR/tmp/triage-prompt.md" \
  --request-id "ci-run-${BUILD_ID}" \
  --wait \
  --timeout 10m \
  --output-schema "$LEAPMUX_DIR/tmp/triage-schema.json" \
  --schema-retries 2)
```

Branch on the exit code in scripts instead of parsing stderr:

| Exit code | Meaning | Recommended action |
| --- | --- | --- |
| `0` | Command succeeded (reply settled and passed schema validation) | Consume stdout and continue |
| `2` | Usage error (invalid flag, missing argument, or rejected value) | Fix the command line; do not retry |
| `5` | Safety guard refusal, `agent_waiting` (already blocked on a permission prompt), or `browser_refused` (the Worker refused a `leapmux browser` command) | Inspect `leapmux agent requests`, pass the required override flag, or act on the reason that the message gives |
| `6` | Wait timed out, agent stopped at a new prompt, or `--schema-retries` exhausted | Inspect `leapmux agent requests` / `agent messages`, then retry with the same `--request-id` |
| `7` | Hub or Worker unavailable (`worker_offline` / `unavailable`) | Retry after backoff with the same `--request-id` |

## 2. Drive a terminal without `sleep`

Run a command in a live pseudo-terminal (PTY) and wait for a sentinel line in one call:

```sh
T=$(leapmux terminal open --dir ~/src/app --no-focus -q)
leapmux terminal run "$T" 'task test; echo __TESTS_DONE__' \
  --wait \
  --regex '^__TESTS_DONE__$' \
  --timeout 15m
```

When driving an interactive program (such as a REPL, debugger, or text UI), use `--change` to block until the visible screen updates:

```sh
leapmux terminal send "$T" "status" --key enter
leapmux terminal wait "$T" --change --timeout 30s
```

If the program may print output before `terminal wait` starts, capture `screen_end_offset` first and pass `--after-offset` so your script never misses fast output between commands:

```sh
OFFSET=$(leapmux terminal read "$T" --json | jq -r .data.screen_end_offset)
leapmux terminal send "$T" "status" --key enter
leapmux terminal wait "$T" --change --after-offset "$OFFSET" --timeout 30s
```

To run a one-shot command, capture its exact shell exit code, and clean up the exited tab so tabs do not pile up:

```sh
T=$(leapmux terminal open --dir ~/src/app --command 'make build; exit' --no-focus -q)
CODE=$(leapmux terminal wait "$T" --exit --timeout 15m)
leapmux terminal close "$T"
```

## 3. React to live workspace events with checkpoints

{{< tip-of-the-day >}}
Pass `--checkpoint` to `leapmux events --json` so restarts resume from the last cursor and replay missed events.
{{< /tip-of-the-day >}}

Stream structured events across a workspace or your entire account with `leapmux events --json`:

```sh
# Notify or log whenever any agent finishes a turn or requests permission
leapmux events \
  --kind agent.turn_end,agent.request \
  --checkpoint "$LEAPMUX_DIR/tmp/agent-events.cursor.json" \
  --json
```

Passing `--checkpoint` saves the stream cursor to disk after each printed event. When the file lies under one of the excluded `.leapmux` categories (`plans`, `ledgers`, `uploads` or `tmp`) of a Git repository, the CLI adds those categories to `.git/info/exclude`. When your script restarts, the next run resumes from that position and replays retained Worker events without missing requests that arrived while the script was down.

## Prompt an agent to build a script for you

{{< tip-of-the-day >}}
Have your agent inspect live CLI flags with `leapmux commands <prefix> --json` before writing automation scripts.
{{< /tip-of-the-day >}}

{{< copy-prompt label="Ask your coding agent to write a CLI automation script" >}}
Write a bash script using the leapmux CLI (verify flags with `leapmux commands <prefix> --json`, such as `leapmux commands agent --json` and `leapmux commands terminal --json`) that opens a terminal on Worker `name:build-box`, runs `task test`, waits for completion with `terminal run --wait`, closes the temporary terminal, and sends any failing output to agent `title:debugger` using `agent send --wait --request-id`.
{{< /copy-prompt >}}

## Next steps

- [CLI Guide](/docs/using/cli-guide/) — targets, output formats (`--json`, `--format ndjson`, `-q`), safety guards, and every exit code.
- [Control Command Reference](/docs/reference/commands/) — complete flag documentation for `agent`, `terminal`, and `events`.
