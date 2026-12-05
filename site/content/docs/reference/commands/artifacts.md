---
title: "Artifacts"
description: "Reference for leapmux artifact commands for publication, revisions, downloads, and saved tabs."
type: docs
weight: 9
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

Every command on this page also takes the [flags of every command](/docs/reference/commands/#flags-of-every-command). See [CLI Guide](/docs/using/cli-guide/) for target selection, output formatting, and authentication.

## `leapmux artifact`

Publish, download, and manage saved artifacts.

### `leapmux artifact publish`

Publish an artifact in the current agent turn.

_Mutates state._

```text
leapmux artifact publish [flags]
```

| Flag | Description |
|---|---|
| `--kind string` | source format (required for publish, inherited for revise) (one of: report, html, mermaid, carousel, table, chart, image, binary, csv, tsv; required) |
| `--input string` | read source bytes from this path, or use - for stdin (required) |
| `--request-id string` | publication request ID to reuse for an exact retry (required) |
| `--title string` | title for the artifact |
| `--summary string` | short description of the artifact |
| `--file-name string` | filename to suggest when downloading the source |
| `--media-type string` | media type of the source bytes |

```sh
leapmux artifact publish --kind csv --input timings.csv --request-id timings-1 --json
```

### `leapmux artifact revise`

Publish a revision from an exact base in the current agent turn.

_Mutates state._

```text
leapmux artifact revise <artifact> [flags]
```

| Flag | Description |
|---|---|
| `--kind string` | source format (required for publish, inherited for revise) (one of: report, html, mermaid, carousel, table, chart, image, binary, csv, tsv) |
| `--input string` | read source bytes from this path, or use - for stdin (required) |
| `--request-id string` | publication request ID to reuse for an exact retry (required) |
| `--title string` | title for the artifact |
| `--summary string` | short description of the artifact |
| `--file-name string` | filename to suggest when downloading the source |
| `--media-type string` | media type of the source bytes |
| `--base-revision string` | exact base revision ID (required) |
| `--source-message string` | exact source message ID |
| `--source-tab string` | exact saved artifact tab ID |

```sh
leapmux artifact revise a1 --base-revision r1 --source-message m1 --input report.json --request-id run-2 --json
```

### `leapmux artifact get`

Download the original bytes of an exact artifact revision.

```text
leapmux artifact get <artifact> [flags]
```

| Flag | Description |
|---|---|
| `--revision string` | exact revision ID (required) |
| `--output string` | replace this file after verifying the bytes, or use - for stdout (default: -) |
| `--source-message string` | exact source message ID |
| `--source-tab string` | exact saved artifact tab ID |
| `--worker string` | worker: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" (default: $LEAPMUX_CONTROL_WORKER_ID) |

```sh
leapmux artifact get a1 --revision r1 --source-message m1 --output ci-report.json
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

Close a saved artifact tab by exact Worker and tab IDs.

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
