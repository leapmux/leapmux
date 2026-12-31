---
title: "Search"
description: "Reference for leapmux search commands: search across chats, code, artifacts, shared memory, draft review comments, and automations."
type: docs
weight: 17
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

The commands on this page also take the [flags of every command](/docs/reference/commands/#flags-of-every-command). [Use the Command Line](/docs/cli/cli-guide/) explains how to sign in, select a target, and read the output.

## `leapmux search`

Search across agent transcripts, workspace files, saved artifacts, shared memory, draft review comments, and automations directly on Workers over E2EE.

Inside a LeapMux tab, search defaults to the current workspace; pass `--everywhere` to widen across all online Workers and workspaces. Plaintext never passes through the Hub.

```text
leapmux search [query] [flags]
```

| Argument | Description |
|---|---|
| `[query]` | Query text with optional inline filters (such as type:code, is:closed, /regex/). |

**Scope**

| Flag | Description |
|---|---|
| `--workspace string` | limit search to this workspace |
| `--everywhere` | search across all workspaces and online Workers |
| `--root string` | explicit directory root to search for code; repeat for several (repeatable) |

**Filter**

| Flag | Description |
|---|---|
| `--type string` | domain to search; repeat for several (chat, code, file, artifact, memory, review, automation) (repeatable) |
| `--in string` | transcript part to match; repeat for several (prompt, reply, thinking, plan, tool_call, tool_output, error, notification) (repeatable) |
| `--provider string` | limit chat search to this agent provider (such as claude, codex) |
| `--agent string` | limit search to this agent (id, prefix, title, or "self") |
| `--glob string` | include only files matching this glob (such as "**/*.go") (repeatable) |
| `--exclude-glob string` | exclude files matching this glob (repeatable) |
| `--lang string` | limit code search to this language (such as go, ts) (repeatable) |
| `--kind string` | limit artifact search to this artifact kind (such as markdown, html, binary) (repeatable) |
| `--level string` | limit memory search to this level (such as user, workspace:&lt;id&gt;) (repeatable) |
| `--since string` | include only items at or after this RFC 3339 time or duration (such as 24h) |
| `--before string` | include only items at or before this RFC 3339 time or duration |
| `--include-archived` | include archived workspaces and artifacts |
| `--include-closed` | include retained closed agent transcripts |
| `--include-hidden` | include artifacts hidden from the library |
| `--all-versions` | search all artifact revisions, not only the latest |
| `--all-worktrees` | do not collapse identical hits across linked Git worktrees |
| `--no-ignore` | do not skip files excluded by .gitignore |
| `--hidden` | include hidden dotfiles and dot-directories in code search |

**Match**

| Flag | Description |
|---|---|
| `--regex` | treat query as an RE2 regular expression |
| `--literal` | match query literally without query operators |
| `--case-sensitive` | match case-sensitively |
| `--whole-word` | match whole words only |
| `--exhaustive` | bypass scan caps for thorough code search |
| `--sort string` | result ordering (one of: best, newest, oldest, source; default: best) |
| `-n, --limit int` | maximum number of hits to return (default: 20) |
| `--cursor string` | pagination cursor from a previous search response |

**Output**

| Flag | Description |
|---|---|
| `-C, --context int` | number of surrounding context lines for code matches |
| `--max-bytes int` | truncate serialized output to stay within this byte ceiling |
| `--query-file string` | read query text from a file, or "-" for standard input |
| `--stream` | emit hits incrementally as Workers respond (NDJSON) |
| `--require-complete` | fail with non-zero exit if any Worker fails or coverage is incomplete |
| `--exit-code` | exit with code 1 when zero hits match |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux search "retry backoff"

# Search code and chats across every Worker.
leapmux search "authMiddleware" --type code --type chat --everywhere

# Stream NDJSON hits with a byte ceiling.
leapmux search "timeout" --format ndjson --stream --max-bytes 65536
```

### `leapmux search show`

Fetch and print the full context for a hit locator returned by `leapmux search` (such as chat:&lt;agent&gt;:&lt;seq&gt;, code:&lt;worker&gt;:&lt;path&gt;:&lt;line&gt;, artifact:&lt;id&gt;:&lt;rev&gt;, or memory:&lt;entry_id&gt;).

```text
leapmux search show <locator> [flags]
```

| Flag | Description |
|---|---|
| `--context int` | number of surrounding messages or lines to include (default: 5) |
| `--include-closed` | allow reading a retained closed agent transcript |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux search show chat:87a19d5f:42
leapmux search show memory:8f2k
```

### `leapmux search status`

Inspect local search index status across one or all online Workers.

```text
leapmux search status [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux search status
leapmux search status --worker w1 --json
```

### `leapmux search rebuild`

Manage the disposable search indexes on one or all online Workers.

_Mutates state._

```text
leapmux search rebuild [flags]
```

| Flag | Description |
|---|---|
| `--domain string` | search domain to manage (one of: all, chat, code, artifact; default: all) |
| `--action string` | management action to run (one of: rebuild, pause, resume, clear, forget-root, set-quotas; default: rebuild) |
| `--root string` | canonical root path for `--action` forget-root |
| `--doc-quota-bytes int` | document index quota in bytes for `--action` set-quotas |
| `--code-quota-bytes int` | code index quota in bytes for `--action` set-quotas |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux search rebuild --worker w1

# Pause code indexing on all Workers.
leapmux search rebuild --domain code --action pause
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `--worker string` | read only this Worker (default: every online Worker): an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" |
