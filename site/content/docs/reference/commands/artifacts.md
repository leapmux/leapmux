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

Run this command during the active turn in a LeapMux agent tab. The command uses the tab's local control socket and token. It rejects `--hub`, `--ssh`, and `--via-worker`.

`--kind` defines how the Worker reads the source bytes. `--format` defines how the command prints the publication receipt.

_Mutates state._

```text
leapmux artifact publish [flags]
```

| Flag | Description |
|---|---|
| `--kind string` | source format (required for publish, inherited for revise) (one of: report, html, mermaid, carousel, table, chart, image, binary, csv, tsv, markdown; required) |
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

Pass exactly one of `--source-message` and `--source-tab` to identify the base. The Worker requires an exact source message from the current agent's transcript on this local route. Use `--source-tab` to identify the exact base when the current agent also has that revision in its transcript.

Run this command during the active turn in a LeapMux agent tab. The command uses the tab's local control socket and token. It rejects `--hub`, `--ssh`, and `--via-worker`. `--kind` defines the source format and defaults to the base kind. `--format` defines how the command prints the publication receipt.

_Mutates state._

```text
leapmux artifact revise <artifact> [flags]
```

| Flag | Description |
|---|---|
| `--kind string` | source format (required for publish, inherited for revise) (one of: report, html, mermaid, carousel, table, chart, image, binary, csv, tsv, markdown) |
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

Pass exactly one of `--source-message` and `--source-tab`. A read from an agent tab requires an exact occurrence of the revision in that agent's transcript. Use `--source-tab` to select the exact saved revision when the agent has that occurrence. A direct owner session can use the saved tab to read any version in its artifact family.

The command reads every page of the source before writing any bytes. A successful `--output` path replaces that file. Use `--output` - for raw bytes on stdout.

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
