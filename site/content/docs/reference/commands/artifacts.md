---
title: "Artifacts"
description: "Reference for leapmux artifact commands for publication, revisions, downloads, and saved tabs."
type: docs
weight: 11
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

The commands on this page also take the [flags of every command](/docs/reference/commands/#flags-of-every-command). [Use the Command Line](/docs/cli/cli-guide/) explains how to sign in, select a target, and read the output.

## `leapmux artifact`

Publish, download, and manage saved artifacts.

### `leapmux artifact publish`

Publish a file as an artifact, which the user opens in a tab of its own.

Run this command in an agent tab during a turn, or in a terminal tab. The Quake terminal cannot publish. The command acts as the tab that runs it, so it refuses `--hub`, `--ssh`, and `--via-worker`.

Give the source as [file] or with `--input`. "-" as the path of `--input` reads from a pipe. The file extension selects the kind. For a pipe or an unknown extension, pass `--kind`.

_Mutates state._

```text
leapmux artifact publish [file] [flags]
```

| Flag | Description |
|---|---|
| `--kind string` | source format (default: the file extension decides for publish, and the base revision for revise) (one of: html, mermaid, carousel, table, chart, image, binary, csv, tsv, markdown, svg, pdf) |
| `--input string` | path of the source, or "-" to read from standard input |
| `--request-id string` | an id of your choice that makes a retry safe: a second run with the same id and the same content publishes nothing new |
| `--title string` | title of the artifact (default: the "# " heading that a Markdown document starts with, or else the file name) |
| `--summary string` | short description of the artifact |
| `--file-name string` | file name that a download of the artifact suggests |
| `--media-type string` | media type of the source bytes |

```sh
leapmux artifact publish plan.md --json
leapmux artifact publish --kind csv --input timings.csv --request-id timings-1 --json
```

### `leapmux artifact revise`

Publish a new revision of an artifact. Run this command where `leapmux artifact publish` runs, and give the source in the same way.

A revision joins an artifact only when the same agent or the same terminal published that artifact. For another artifact, the command creates a new artifact with its own ID, which the result states.

The new revision keeps the kind of the base revision, but not its title and its summary. Without `--base-revision`, the base is the newest revision. With it, the command fails when a newer revision exists. The command finds the artifact in the Artifacts Library, unless `--source-message` or `--source-tab` gives another place.

_Mutates state._

```text
leapmux artifact revise <artifact> [file] [flags]
```

**Input**

| Flag | Description |
|---|---|
| `--kind string` | source format (default: the file extension decides for publish, and the base revision for revise) (one of: html, mermaid, carousel, table, chart, image, binary, csv, tsv, markdown, svg, pdf) |
| `--input string` | path of the source, or "-" to read from standard input |
| `--media-type string` | media type of the source bytes |

**Publication**

| Flag | Description |
|---|---|
| `--request-id string` | an id of your choice that makes a retry safe: a second run with the same id and the same content publishes nothing new |
| `--title string` | title of the artifact (default: the "# " heading that a Markdown document starts with, or else the file name) |
| `--summary string` | short description of the artifact |
| `--file-name string` | file name that a download of the artifact suggests |

**Source**

| Flag | Description |
|---|---|
| `--base-revision string` | ID of the revision that the new one replaces (default: the newest revision) |
| `--source-message string` | find the artifact in the chat message with this full ID |
| `--source-tab string` | find the artifact in the artifact tab with this full ID |

```sh
leapmux artifact revise a1 updated-plan.md --json
leapmux artifact revise a1 --base-revision r1 --source-message m1 --input report.html --request-id run-2 --json
```

### `leapmux artifact get`

Download the original bytes of an artifact, by default of its newest revision.

`--output` saves them to a file, and replaces a file that exists there. Without it, the command writes the raw bytes to standard output, also with `--json`. To see the details of an artifact, run `leapmux artifact list --json`.

The command finds the artifact in the Artifacts Library, unless `--source-message` or `--source-tab` gives another place.

```text
leapmux artifact get <artifact> [flags]
```

| Flag | Description |
|---|---|
| `--revision string` | full ID of the revision (default: the newest one) |
| `--output string` | file to write, or "-" for standard output (default: -) |
| `--source-message string` | find the artifact in the chat message with this full ID |
| `--source-tab string` | find the artifact in the artifact tab with this full ID |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux artifact get a1 --output report.md
leapmux artifact get a1 --revision r1 --source-message m1 --output ci-report.html
```

### `leapmux artifact list`

List the artifacts in the Artifacts Library of a Worker.

```text
leapmux artifact list [flags]
```

| Flag | Description |
|---|---|
| `--kind string` | filter by artifact kind (repeatable or comma-separated) (one of: html, mermaid, carousel, table, chart, image, binary, csv, tsv, markdown, svg, pdf; repeatable) |
| `--query string` | keep only the artifacts whose title, summary, file name, or path holds this text, in any letter case |
| `--limit int` | maximum number of artifacts to return (1-100) (default: 50) |
| `--cursor string` | pagination cursor from a previous list call |
| `--all` | also list the artifacts that `leapmux artifact hide` removed from the library |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux artifact list
leapmux artifact list --kind markdown,svg --query design --json
```

### `leapmux artifact hide`

Take an artifact out of the Artifacts Library. The cards in chats still open it. `--undo` puts it back into the library.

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

### `leapmux artifact close-view`

Close one artifact tab. The command needs your own sign-in (`leapmux auth login`), also inside a tab in LeapMux, and it refuses `--ssh` and `--via-worker`.

_Mutates state._

```text
leapmux artifact close-view [flags]
```

| Flag | Description |
|---|---|
| `--worker-id string` | full ID of the Worker that holds the artifact (required) |
| `--tab-id string` | full ID of the artifact tab, as `leapmux tab list --json` prints it (required) |

```sh
leapmux artifact close-view --worker-id w1 --tab-id t1
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `--worker string` | Worker: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" (default: $LEAPMUX_CONTROL_WORKER_ID) |
