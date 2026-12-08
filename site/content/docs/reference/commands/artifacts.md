---
title: "Artifacts"
description: "Reference for leapmux artifact commands for publication, revisions, downloads, and saved tabs."
type: docs
weight: 11
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

Every command on this page also takes the [flags of every command](/docs/reference/commands/#flags-of-every-command). See [CLI Guide](/docs/using/cli-guide/) for target selection, output formatting, and authentication.

## Common arguments and flags

These selectors and flags repeat across commands on this page.

| Selector / Flag | Description |
|---|---|
| `--worker string` | worker: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" (default: $LEAPMUX_CONTROL_WORKER_ID) |

## `leapmux artifact`

Publish, download, and manage saved artifacts.

### `leapmux artifact publish`

Run this command during an active turn in a LeapMux agent tab or inside a workspace terminal tab (quake terminals are not supported). The command uses the tab's local control socket and token and rejects `--hub`, `--ssh`, and `--via-worker`.

Pass either a positional [file] path or `--input` (use `--input` - for stdin). `--kind` is inferred from common file extensions when omitted and required for stdin or unknown extensions. `--request-id` is auto-generated when omitted.

_Mutates state._

```text
leapmux artifact publish [file] [flags]
```

| Flag | Description |
|---|---|
| `--kind string` | source format (inferred from file extension on publish, inherited on revise) (one of: report, html, mermaid, carousel, table, chart, image, binary, csv, tsv, markdown, svg, pdf) |
| `--input string` | read source bytes from this path, or use - for stdin |
| `--request-id string` | publication request ID to reuse for an exact retry (auto-generated when omitted) |
| `--title string` | title for the artifact |
| `--summary string` | short description of the artifact |
| `--file-name string` | filename to suggest when downloading the source |
| `--media-type string` | media type of the source bytes |

```sh
leapmux artifact publish plan.md --json
leapmux artifact publish --kind csv --input timings.csv --request-id timings-1 --json
```

### `leapmux artifact revise`

Publish a new revision from an active agent turn or workspace terminal tab. Omit `--source-message` and `--source-tab` to address the artifact through the Worker's Artifacts Library. Omit `--base-revision` to resolve the current head revision automatically before publishing.

Pass either a positional [file] path or `--input` (use `--input` - for stdin). `--kind` defaults to the base kind and `--request-id` is auto-generated when omitted.

_Mutates state._

```text
leapmux artifact revise <artifact> [file] [flags]
```

| Flag | Description |
|---|---|
| `--kind string` | source format (inferred from file extension on publish, inherited on revise) (one of: report, html, mermaid, carousel, table, chart, image, binary, csv, tsv, markdown, svg, pdf) |
| `--input string` | read source bytes from this path, or use - for stdin |
| `--request-id string` | publication request ID to reuse for an exact retry (auto-generated when omitted) |
| `--title string` | title for the artifact |
| `--summary string` | short description of the artifact |
| `--file-name string` | filename to suggest when downloading the source |
| `--media-type string` | media type of the source bytes |
| `--base-revision string` | exact base revision ID (defaults to current head) |
| `--source-message string` | exact source message ID |
| `--source-tab string` | exact saved artifact tab ID |

```sh
leapmux artifact revise a1 updated-plan.md --json
leapmux artifact revise a1 --base-revision r1 --source-message m1 --input report.json --request-id run-2 --json
```

### `leapmux artifact get`

Download the original bytes of an artifact. Omit `--revision` to resolve and download the latest head revision. Omit `--source-message` and `--source-tab` to address the artifact through the Worker's Artifacts Library.

The command reads every page of the source before writing any bytes. A successful `--output` path replaces that file. Use `--output` - for raw bytes on stdout.

```text
leapmux artifact get <artifact> [flags]
```

| Flag | Description |
|---|---|
| `--revision string` | exact revision ID (defaults to current head) |
| `--output string` | replace this file after verifying the bytes, or use - for stdout (default: -) |
| `--source-message string` | exact source message ID |
| `--source-tab string` | exact saved artifact tab ID |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux artifact get a1 --output report.md
leapmux artifact get a1 --revision r1 --source-message m1 --output ci-report.json
```

### `leapmux artifact list`

List non-hidden artifacts on the target Worker. Use `--all` to include soft-hidden artifacts, `--kind` to filter by kind, and `--query` to search titles, summaries, filenames, and paths.

```text
leapmux artifact list [flags]
```

| Flag | Description |
|---|---|
| `--kind string` | filter by artifact kind (repeatable or comma-separated) (one of: report, html, mermaid, carousel, table, chart, image, binary, csv, tsv, markdown, svg, pdf; repeatable) |
| `--query string` | case-insensitive substring search across title, summary, filename, and path |
| `--limit int` | maximum number of artifacts to return (1-100) (default: 50) |
| `--cursor string` | pagination cursor from a previous list call |
| `--all` | include artifacts soft-hidden from the Artifacts Library |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux artifact list
leapmux artifact list --kind markdown,svg --query design --json
```

### `leapmux artifact hide`

Soft-hide an artifact from the Artifacts Library without deleting its stored bytes or breaking existing chat links. Pass `--undo` to restore it to the library.

_Mutates state._

```text
leapmux artifact hide <artifact> [flags]
```

| Flag | Description |
|---|---|
| `--undo` | restore a hidden artifact to the Artifacts Library |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux artifact hide a1
leapmux artifact hide a1 --undo
```

### `leapmux artifact report-schema`

Print the JSON Schema for artifact reports.

_Does not support `-q` / `--quiet`._

```text
leapmux artifact report-schema [flags]
```

```sh
leapmux artifact report-schema
```

### `leapmux artifact close-view`

Close the saved tab through a direct Hub session. The command rejects `--ssh` and `--via-worker`.

_Mutates state._

```text
leapmux artifact close-view [flags]
```

| Flag | Description |
|---|---|
| `--worker-id string` | exact Worker ID from the artifact viewer (required) |
| `--tab-id string` | exact artifact tab ID from the viewer (required) |

```sh
leapmux artifact close-view --worker-id w1 --tab-id t1
```
