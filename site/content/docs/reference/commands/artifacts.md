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

`--group` puts the new artifact into an existing artifact group. To publish several related files at once, run `leapmux artifact group publish`.

_Mutates state._

```text
leapmux artifact publish [file] [flags]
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
| `--title string` | title of the artifact (default: the "# " heading that a Markdown document starts with, or else the file name) |
| `--summary string` | short description of the artifact |
| `--file-name string` | file name that a download of the artifact suggests |
| `--no-card` | publish without a card in the chat |

**Group**

| Flag | Description |
|---|---|
| `--group string` | full ID of the artifact group that receives the new artifact |
| `--group-path string` | name of the new artifact inside `--group` (default: the file name) |

_Common: `--request-id` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux artifact publish plan.md --json
leapmux artifact publish --kind csv --input timings.csv --request-id timings-1 --json
leapmux artifact publish --group g1 --group-path checkout.png screenshot.png
```

### `leapmux artifact revise`

Publish a new revision of an artifact. Run this command where `leapmux artifact publish` runs, and give the source in the same way.

The new revision becomes the next version of the same artifact, also when another tab on this Worker published it. `--fork` creates a new artifact at version 1 instead, and the result states its ID. A revision from a tab in an archived workspace cannot be the base, with or without `--fork`. Run `leapmux artifact publish` in that case.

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
| `--title string` | title of the artifact (default: the "# " heading that a Markdown document starts with, or else the file name) |
| `--summary string` | short description of the artifact |
| `--file-name string` | file name that a download of the artifact suggests |
| `--fork` | publish a new artifact that starts from this one, instead of its next version |

**Source**

| Flag | Description |
|---|---|
| `--base-revision string` | ID of the revision that the new one replaces (default: the newest revision) |
| `--source-message string` | find the artifact in the chat message with this full ID |
| `--source-tab string` | find the artifact in the artifact tab with this full ID |

_Common: `--request-id` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux artifact revise a1 updated-plan.md --json
leapmux artifact revise a1 --base-revision r1 --source-message m1 --input report.html --request-id run-2 --json

# Keep the original artifact, and publish the changed file as a new one.
leapmux artifact revise a1 --fork alternative-plan.md
```

### `leapmux artifact get`

Download the original bytes of an artifact, by default of its newest revision.

`--output` saves them to a file, and replaces a file that exists there. Without it, the command writes the raw bytes to standard output, also with `--json`. To see the details of an artifact, run `leapmux artifact list --json`.

The command searches all online Workers by default. It looks in the Artifacts Library unless `--source-message` or `--source-tab` gives another place.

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
leapmux artifact get a1 --worker name:build-box --output report.md
leapmux artifact get a1 --revision r1 --source-message m1 --output ci-report.html
```

### `leapmux artifact list`

List artifacts from all online Workers, newest first. An artifact group takes one row, whose KIND states the number of artifacts in it. `leapmux artifact group get` shows its content. `--flat` lists every artifact instead, and no group.

```text
leapmux artifact list [flags]
```

| Flag | Description |
|---|---|
| `--kind string` | filter by artifact kind; comma-separated kinds also work (one of: html, mermaid, carousel, table, chart, image, binary, csv, tsv, markdown, svg, pdf; repeatable) |
| `--query string` | keep only the artifacts whose title, summary, file name, or path holds this text, in any letter case |
| `--limit int` | maximum number of artifacts to return (1-100) (default: 50) |
| `--cursor string` | pagination cursor from a previous list call |
| `--all` | also list the artifacts that `leapmux artifact hide` removed from the library |
| `--flat` | list each artifact of a group in a row of its own, and no groups |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux artifact list
leapmux artifact list --kind markdown,svg --query design --json
```

### `leapmux artifact search`

Full-text search across artifact titles, summaries, rendered content, and optional raw source or historical revisions.

```text
leapmux artifact search <query> [flags]
```

| Flag | Description |
|---|---|
| `--kind string` | filter by artifact kind; comma-separated kinds also work (one of: html, mermaid, carousel, table, chart, image, binary, csv, tsv, markdown, svg, pdf; repeatable) |
| `--versions string` | which revisions to search (one of: latest, all; default: latest) |
| `--include-hidden` | include artifacts hidden from the library |
| `--include-archived` | include artifacts from archived workspaces |
| `--search-source` | also search raw HTML/SVG/JSON source text |
| `-n, --limit int` | maximum number of hits to return (default: 50) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux artifact search "architecture"
leapmux artifact search "latency" --versions all --kind chart,markdown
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

### `leapmux artifact group`

Publish and manage groups of related artifacts.

#### `leapmux artifact group publish`

Publish files as one artifact group. The chat shows one card for the whole group.

Run this command where `leapmux artifact publish` runs. It refuses `--hub`, `--ssh`, and `--via-worker`.

The content of a single directory goes directly into the group. Each directory inside it becomes a subgroup. With several paths, each file goes into the group under its own name, and each directory becomes a subgroup.

The command skips ".git" and every entry that `--exclude` matches. It refuses a symbolic link that leaves the directory. The file extension selects the kind of each artifact, and a file of an unknown kind stays a plain file.

`--manifest` reads a JSON file instead of paths. It lists "items" and nested "subgroups". An item has a "file", which is relative to the manifest, or an "existingArtifactId", which moves an artifact of the library into the group. The optional fields of an item are "path", "kind", "title", "summary", "mediaType", and "fileName".

`--artifact` moves an artifact that exists into the group, with all its versions. It works with and without paths. The artifact takes the path after "=". Without a path, it takes its file name, or its title when it has no file name. When the group already has that name, the artifact gets a number, such as "screenshot-2.png".

_Mutates state._

```text
leapmux artifact group publish [path...] [flags]
```

| Argument | Description |
|---|---|
| `[path]...` | A directory or a file to publish. |

**Input**

| Flag | Description |
|---|---|
| `--manifest string` | path of a JSON manifest that lists the artifacts, or "-" for standard input |
| `--exclude string` | skip each file and directory that matches this pattern, such as "*.log"; comma-separated patterns also work (repeatable) |
| `--artifact string` | move this artifact into the group: a full artifact ID, or &lt;id&gt;=&lt;path in the group&gt; (repeatable) |

**Group**

| Flag | Description |
|---|---|
| `--parent string` | full ID of the group that contains the new group |
| `--path string` | name of the new group inside `--parent` (default: the title) |

**Publication**

| Flag | Description |
|---|---|
| `--title string` | title of the group (default: the name of the only directory) |
| `--summary string` | short description of the group |
| `--no-card` | publish without a card in the chat |

_Common: `--request-id` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux artifact group publish --title "Checkout verification" ./results
leapmux artifact group publish --title "Release notes" notes.md screenshots --exclude "*.tmp" --json
leapmux artifact group publish --manifest group.json --request-id checkout-1 --json
leapmux artifact group publish --title "Login design" --artifact a1 --artifact a2=mockups/login.html
```

#### `leapmux artifact group revise`

Compare files with an artifact group, and publish what changed. Give the files as `leapmux artifact group publish` takes them.

The command matches each file with the artifact at the same path in the group. A file with new content becomes the next version of that artifact. A file at a new path becomes a new artifact. An unchanged file publishes nothing.

An artifact that the input does not list stays in the group. With `--prune`, the command removes it from the group. An open tab and a chat card can still show a removed artifact.

Without paths, `--manifest`, and `--artifact`, the command changes only the title or the summary of the group. It searches all online Workers for the group ID unless you specify `--worker` or `--ssh`. Publish files from a tab on the Worker that holds the group.

_Mutates state._

```text
leapmux artifact group revise <group> [path...] [flags]
```

| Argument | Description |
|---|---|
| `[path]...` | A directory or a file to publish. |

| Flag | Description |
|---|---|
| `--manifest string` | path of a JSON manifest that lists the artifacts, or "-" for standard input |
| `--exclude string` | skip each file and directory that matches this pattern, such as "*.log"; comma-separated patterns also work (repeatable) |
| `--artifact string` | move this artifact into the group: a full artifact ID, or &lt;id&gt;=&lt;path in the group&gt; (repeatable) |
| `--prune` | remove the artifacts and the subgroups that the input does not list |
| `--title string` | new title of the group |
| `--summary string` | short description of the group |
| `--no-card` | publish without a card in the chat |

_Common: `<group>`, `--request-id`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux artifact group revise g1 ./results
leapmux artifact group revise g1 ./results --prune --request-id run-2 --json
leapmux artifact group revise g1 --title "Final results" --worker name:build-box
```

#### `leapmux artifact group create`

Create an empty artifact group. Add artifacts to it later with the `--group` flag of `leapmux artifact publish`, or with `leapmux artifact group revise`.

With `--parent`, the new group is a subgroup of an existing group. Run this command where `leapmux artifact publish` runs. It refuses `--hub`, `--ssh`, and `--via-worker`.

_Aliases: `new` · Mutates state._

```text
leapmux artifact group create [flags]
```

| Flag | Description |
|---|---|
| `--parent string` | full ID of the group that contains the new group |
| `--path string` | name of the new group inside `--parent` (default: the title) |
| `--title string` | title of the group (required) |
| `--summary string` | short description of the group |
| `--no-card` | publish without a card in the chat |

_Common: `--request-id` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux artifact group create --title "Nightly results"
leapmux artifact group create --title "Mobile" --parent g1 --path mobile --json
```

#### `leapmux artifact group get`

Show the artifacts and the subgroups of an artifact group.

With `--output`, the command downloads the group as a ZIP file instead. The file holds the newest version of each artifact in the folders of the group. "-" writes the ZIP file to standard output, also with `--json`. The command writes nothing until the download is complete.

The command searches all online Workers by default. It looks in the Artifacts Library unless `--source-message` or `--source-tab` gives another place.

```text
leapmux artifact group get <group> [flags]
```

| Flag | Description |
|---|---|
| `--output string` | ZIP file to write, or "-" for standard output |
| `--source-message string` | find the group in the chat message with this full ID |
| `--source-tab string` | find the group in the artifact group tab with this full ID |

_Common: `<group>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux artifact group get g1
leapmux artifact group get g1 --output results.zip
```

#### `leapmux artifact group list`

List artifact groups across all online Workers. To see standalone artifacts too, run `leapmux artifact list`.

With `--parent`, the command lists what is directly inside one group: its artifacts and its subgroups.

```text
leapmux artifact group list [flags]
```

| Flag | Description |
|---|---|
| `--parent string` | full ID of the group whose content to list |
| `--query string` | keep only the groups that hold this text in the title, the summary, or the name of an entry, in any letter case |
| `--limit int` | maximum number of groups to return (1-100) (default: 50) |
| `--cursor string` | pagination cursor from a previous list call |
| `--all` | also list what `leapmux artifact group hide` removed from the library |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux artifact group list
leapmux artifact group list --parent g1 --json
```

#### `leapmux artifact group hide`

Take an artifact group, with everything in it, out of the Artifacts Library. The cards in chats still open it. `--undo` puts it back into the library.

_Mutates state._

```text
leapmux artifact group hide <group> [flags]
```

| Flag | Description |
|---|---|
| `--undo` | restore a hidden group to the Artifacts Library |

_Common: `<group>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux artifact group hide g1
leapmux artifact group hide g1 --undo
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `--request-id string` | an id of your choice that makes a retry safe: a second run with the same id and the same content publishes nothing new |
| `--worker string` | read only this Worker (default: every online Worker): an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" |
| `<group>` | The full ID of an artifact group, as `leapmux artifact group list` prints it. |
