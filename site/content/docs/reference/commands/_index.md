---
title: "Command Reference"
description: "Every leapmux command with its arguments, flags, and examples, generated from the binary: agents, terminals, Git, Workers, and services."
type: docs
weight: 2
llms_full: false
sidebar:
  open: false
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

These pages list every `leapmux` command with its arguments, flags, and examples. The binary generates them, so they hold the same text as `leapmux <command> --help`. A program can read it with `leapmux commands <prefix> --json`.

[Use the Command Line](/docs/cli/cli-guide/) explains how to sign in, select a target, and read the output. The [CLI Reference](/docs/reference/cli-reference/) lists the exit codes, the environment variables, and the files.

## Common tasks

| Task | Command |
|---|---|
| Open an agent in a new worktree | `leapmux agent open --provider claude --worktree feat/name --base main` |
| Send a prompt and wait for the reply | `leapmux agent send <agent> "..." --wait` |
| Request structured JSON from an agent | `leapmux agent send <agent> "..." --wait --output-schema schema.json` |
| Wait for any agent to finish or ask for input | `leapmux agent wait <a1> <a2> --any` |
| Answer a pending permission or question prompt | `leapmux agent approve <agent> [request]` / `leapmux agent deny <agent> [request]` / `leapmux agent answer <agent> [request]` |
| Run a command on a Worker and get its exit code | `leapmux worker exec [worker] -- make test` |
| Open an interactive shell on a Worker | `leapmux worker shell [worker]` |
| Inspect git status and diffs on a Worker | `leapmux git status` |
| Print each event, and continue after an interruption | `leapmux events --checkpoint "$LEAPMUX_DIR/tmp/events.ckpt"` |
| Forward a TCP port to a remote Worker | `leapmux tunnel forward 8888:127.0.0.1:8888 --worker name:<worker>` |
| Start LeapMux on this computer | `leapmux up` |

## Flags of every command

Every command takes the output flags in this table, with these exceptions:

- No `--fields`, `--format`, or `--json` for `terminal attach` and `worker shell`.
- No `--fields`, `--no-header`, or `--wide` for `worker exec`.
- A command whose section states "Does not support `-q` / `--quiet`" refuses that flag with exit code 2.

A command that contacts a Hub also takes `--hub`, `--ssh`, and `--via-worker`, with these exceptions:

- `browser` commands inside a tab in LeapMux refuse `--hub`. `artifact publish`, `artifact revise`, `artifact group publish`, `artifact group revise`, and `artifact group create` refuse all three. They act as the tab that runs them.
- The `ssh` commands take the host as an argument, so they refuse `--ssh`.
- `memory`, `role`, and `automation` commands, and `worker set`, refuse all three. In a tab, they act as this tab, so the rules for an agent hold.
- `setup` selects a Worker with `--worker`, so it refuses `--ssh` and `--via-worker`.
- `context use` and `ssh bridge` refuse `--via-worker`.

Commands that act on this computer only, such as `guide`, `context show`, `daemon`, and `recover`, take none of the three.

| Flag | Description |
|---|---|
| `--color string` | when to emit ANSI colors on TTY output (one of: auto, always, never; default: auto) |
| `--fields string` | comma-separated columns or fields to print |
| `--format string` | output format (one of: text, json, ndjson, tsv; default: text) |
| `--hub string` | Hub URL (default: the socket of the tab, else $LEAPMUX_HUB, else the saved Hub, else the only stored credential, else a running local Hub) |
| `--json` | print the result as one JSON envelope per line |
| `--no-header` | omit the header row from table and TSV output |
| `-q, --quiet` | print only the ids of the result, one per line |
| `--ssh string` | use the Worker of this SSH host: a saved host, an alias of ~/.ssh/config, user@host[:port], or ssh://...; LeapMux starts one there when none runs |
| `--via-worker string` | SSH gateway Worker (id, unique prefix, or name:&lt;name&gt;) used to manage or reach SSH hosts |
| `-w, --wide` | do not truncate table columns |

## Command groups

{{< cards >}}
  {{< card link="/docs/reference/commands/agents/" title="Agents" icon="cube" subtitle="Start, message, queue, watch, and configure coding agents." >}}
  {{< card link="/docs/reference/commands/terminals/" title="Terminals" icon="terminal" subtitle="Open, type into, read, resize, and manage shell terminals." >}}
  {{< card link="/docs/reference/commands/browser/" title="Browser" icon="globe-alt" subtitle="Open, read, and act on web pages in browser tabs that a Worker runs." >}}
  {{< card link="/docs/reference/commands/workspaces-and-tabs/" title="Workspaces & Tabs" icon="collection" subtitle="Manage workspaces, sidebar sections, tabs, and the tree overview." >}}
  {{< card link="/docs/reference/commands/layout-and-windows/" title="Layout & Windows" icon="view-grid" subtitle="Split tiles, arrange layouts, and manage floating windows." >}}
  {{< card link="/docs/reference/commands/git-and-files/" title="Git & Files" icon="code" subtitle="Inspect git state, manage worktrees, and browse or search files on a Worker." >}}
  {{< card link="/docs/reference/commands/workers-and-events/" title="Workers & Events" icon="chip" subtitle="Manage Workers, SSH hosts, TCP/stdio tunnels, live event streams, and notifications." >}}
  {{< card link="/docs/reference/commands/auth-and-session/" title="Auth & Session" icon="key" subtitle="Sign in, set CLI context and preferences, run diagnostics, and call RPCs." >}}
  {{< card link="/docs/reference/commands/devtools/" title="Developer tools" icon="code" subtitle="Install CLI commands, shell completion, and Agent Skills." >}}
  {{< card link="/docs/reference/commands/admin/" title="Admin" icon="shield-check" subtitle="Administer Hub users, sessions, settings, OAuth apps, and Workers." >}}
  {{< card link="/docs/reference/commands/artifacts/" title="Artifacts" icon="chart-bar" subtitle="Publish reports and files, download an exact revision, or close a saved view." >}}
  {{< card link="/docs/reference/commands/usage/" title="Usage" icon="chart-bar" subtitle="Inspect AI agent token usage, estimated costs, model prices, subscription quotas, and sessions." >}}
  {{< card link="/docs/reference/commands/memory/" title="Shared Memory" icon="book-open" subtitle="Read, save, and review what your agents share, export or import it, and give your agents roles." >}}
  {{< card link="/docs/reference/commands/automations/" title="Automations" icon="clock" subtitle="Start agents or terminal commands on a schedule, a failed check, or a webhook." >}}
  {{< card link="/docs/reference/commands/daemon/" title="Daemon" icon="server" subtitle="Start, stop, and configure LeapMux as a service on this computer." >}}
  {{< card link="/docs/reference/commands/recover/" title="Recover" icon="shield-check" subtitle="Repair a Hub that nobody can sign in to, and manage its keys and database." >}}
  {{< card link="/docs/reference/commands/search/" title="Search" icon="search" subtitle="Search across chats, code, artifacts, shared memory, reviews, and automations over E2EE." >}}
  {{< card link="/docs/reference/commands/computer/" title="Computer" icon="desktop-computer" subtitle="Inspect, control, record, and manage authorized Computer Use tabs on opted-in Workers." >}}
{{< /cards >}}
