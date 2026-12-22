---
title: "Usage"
description: "Reference for leapmux usage commands: inspect token usage, estimated costs, subscription quotas, and sessions."
type: docs
weight: 12
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

The commands on this page also take the [flags of every command](/docs/reference/commands/#flags-of-every-command). [Use the Command Line](/docs/cli/cli-guide/) explains how to sign in, select a target, and read the output.

## `leapmux usage`

Inspect AI agent token usage, estimated costs, subscription quotas, and sessions across online Workers.

Running `leapmux usage` without a subcommand runs `leapmux usage overview`. Omit `--worker` to aggregate across all online Workers; unreachable or offline Workers degrade gracefully with a warning.

```text
leapmux usage [flags]
```

| Flag | Description |
|---|---|
| `--model string` | filter by model ID (comma-separated) |
| `--workspace string` | filter by workspace hint or directory name |

_Common: `--worker`, `--scope`, `--provider`, `--range` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Show aggregated token usage and estimated cost across all online Workers for the last 7 days.
leapmux usage

# Show 30-day Claude usage as JSON.
leapmux usage --range 30d --provider claude --json
```

### `leapmux usage overview`

Aggregate token buckets, estimated costs, cache hit rate, and turn counts across online Workers.

Omit `--worker` to query all online Workers concurrently. When multiple Workers share session history on a shared filesystem, overlapping events are deduplicated automatically.

_Aliases: `summary`._

```text
leapmux usage overview [flags]
```

| Flag | Description |
|---|---|
| `--model string` | filter by model ID (comma-separated) |
| `--workspace string` | filter by workspace hint or directory name |

_Common: `--worker`, `--scope`, `--provider`, `--range` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux usage overview

# Filter usage to one Worker and a custom date range.
leapmux usage overview --worker name:build-box --range 2026-04-01..2026-04-15

# Show only LeapMux-launched agent activity for Claude as JSON.
leapmux usage overview --provider claude --scope leapmux --json
```

### `leapmux usage limits`

Show subscription quota windows, credit balances, active burning tabs, and scheduled usage-limit retries across online Workers.

Cross-Worker subscription quotas for the same provider account and bucket are deduplicated so percentages are never summed or double-counted.

_Aliases: `quotas`._

```text
leapmux usage limits [flags]
```

| Flag | Description |
|---|---|
| `--refresh` | trigger a live quota refresh across online Workers |

_Common: `--worker`, `--provider` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux usage limits

# Trigger a live quota refresh across online Workers.
leapmux usage limits --refresh

# Inspect Claude subscription limits as JSON.
leapmux usage limits --provider claude --json
```

### `leapmux usage sessions`

List AI agent sessions across online Workers, sorted by most recent activity.

Shared sessions seen by multiple Workers are deduplicated by provider and session ID.

```text
leapmux usage sessions [flags]
```

| Flag | Description |
|---|---|
| `--model string` | filter by model ID (comma-separated) |
| `--workspace string` | filter by workspace hint or directory name |
| `--search string` | filter sessions by title, model, workspace, or session ID |
| `--limit int` | maximum number of sessions to return (default: 50) |

_Common: `--worker`, `--scope`, `--provider`, `--range` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux usage sessions

# List the 20 most recent Claude sessions from the last 30 days.
leapmux usage sessions --provider claude --range 30d --limit 20

# Search sessions in one workspace as JSON.
leapmux usage sessions --workspace leapmux --search auth --json
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `--worker string` | read only this Worker (default: every online Worker): an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" |
| `--scope string` | activity scope (one of: all, leapmux; default: all) |
| `--provider string` | filter by agent provider (comma-separated, such as claude, codex) |
| `--range string` | time range: today, 7d, 30d, 90d, or YYYY-MM-DD..YYYY-MM-DD (default: 7d) |
