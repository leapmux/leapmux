---
title: "Auth & Session"
description: "Reference for leapmux auth, context, settings, whoami, doctor, guide, commands, version, and rpc: sign in, set defaults, and check the CLI."
type: docs
weight: 8
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

The commands that contact a Hub also take the [flags of every command](/docs/reference/commands/#flags-of-every-command). `guide`, `commands`, `context show`, and `context clear` contact no Hub and refuse `--hub`, `--ssh`, and `--via-worker`. `context use` refuses `--via-worker`. [Use the Command Line](/docs/cli/cli-guide/) explains how to sign in, select a target, and read the output.

## `leapmux auth`

Sign this CLI in to a Hub, and manage its credentials.

### `leapmux auth login`

Sign this CLI in to a Hub through a browser, or save an API token.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux auth login [flags]
```

| Flag | Description |
|---|---|
| `--device-name string` | a label for this credential; the account's list of connected apps shows it (default: the operating system) |
| `--device-code` | sign in with a code that you enter on any device with a browser (for SSH and containers) |
| `--scope string` | permissions to ask for, separated by spaces or commas, such as "file:read git:read" (omitting this flag excludes admin:* and worker:setup) |
| `--with-token` | read an API token from standard input and save it, instead of signing in through a browser; the CLI does not renew this token |

```sh
leapmux auth login --hub https://hub.example.com

# Sign in from a machine without a browser.
leapmux auth login --hub https://hub.example.com --device-code

# Save an API token that an administrator issued, such as in CI.
leapmux auth login --hub https://hub.example.com --with-token < token.txt
```

### `leapmux auth logout`

Revoke this CLI's credential for a Hub and delete it.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux auth logout [flags]
```

```sh
leapmux auth logout --hub https://hub.example.com
```

### `leapmux auth list`

List the Hubs that this machine holds a credential for.

_Aliases: `ls`._

```text
leapmux auth list [flags]
```

```sh
leapmux auth list
```

### `leapmux auth use`

Choose the Hub that a command uses without `--hub`.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux auth use <hub> [flags]
```

```sh
leapmux auth use https://hub.example.com
```

### `leapmux auth status`

Show the user, the expiry and the permissions of the Hub's credential.

_Does not support `-q` / `--quiet`._

```text
leapmux auth status [flags]
```

```sh
leapmux auth status
```

### `leapmux auth credentials`

List every credential that can reach your account on the Hub.

```text
leapmux auth credentials [flags]
```

```sh
leapmux auth credentials
```

### `leapmux auth sessions`

List the browsers and desktop apps that are signed in to your account.

```text
leapmux auth sessions [flags]
```

```sh
leapmux auth sessions
```

### `leapmux auth revoke-session`

Sign out one browser or desktop app of your account, such as on a lost laptop.

_Mutates state._

```text
leapmux auth revoke-session <session> [flags]
```

| Argument | Description |
|---|---|
| `<session>` | A session id or unique prefix, as `leapmux auth sessions` prints it. |

```sh
leapmux auth revoke-session 4f1aC2
```

### `leapmux auth change-password`

Change your account password on the Hub (prompts securely when `--password` is omitted).

_Mutates state._

```text
leapmux auth change-password [flags]
```

| Flag | Description |
|---|---|
| `--password string` | new password (prompted for when omitted, so it stays out of shell history) |

```sh
# Prompt for the new password interactively.
leapmux auth change-password
```

## `leapmux context`

Show, set, or clear persistent default Hub, Worker, SSH host, workspace, and provider outside a tab.

Aliases: `ctx`.

### `leapmux context show`

Show the saved CLI defaults.

_Does not support `-q` / `--quiet`._

```text
leapmux context show [flags]
```

```sh
leapmux context show
```

### `leapmux context use`

Save persistent default Hub, Worker, SSH host, workspace, or provider in context.json.

Inside a LeapMux tab, the Hub, the Worker, and the workspace come from the tab environment ($LEAPMUX_CONTROL_SOCK, $LEAPMUX_CONTROL_WORKER_ID, and the workspace derived from $LEAPMUX_CONTROL_TAB_ID), which supersede saved context.json defaults. The saved provider still serves as a fallback in terminal tabs where $LEAPMUX_CONTROL_AGENT_PROVIDER is unset.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux context use [flags]
```

| Flag | Description |
|---|---|
| `--worker string` | default Worker id or name |
| `--workspace string` | default workspace id or title; the command saves the id |
| `--provider string` | default agent provider |

```sh
leapmux context use --worker build-box --workspace "Release 1.4"
leapmux context use --ssh gpu-box
leapmux context use --hub https://hub.example.com --provider claude
```

### `leapmux context clear`

Remove saved CLI defaults (all by default, or specific fields with `--field`).

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux context clear [flags]
```

| Flag | Description |
|---|---|
| `--field string` | clear only this saved default; repeat for more than one (one of: hub, worker, ssh, workspace, provider; repeatable) |

```sh
leapmux context clear

# Clear only the saved default Worker.
leapmux context clear --field worker

# Clear only the saved default SSH host.
leapmux context clear --field ssh
```

## `leapmux settings`

Read and change your account preferences on the Hub.

Aliases: `pref`, `prefs`.

### `leapmux settings list`

List your account settings with their effective values.

_Aliases: `ls`._

```text
leapmux settings list [flags]
```

```sh
leapmux settings list
```

### `leapmux settings get`

Show one account setting, its value, and its schema.

```text
leapmux settings get <key> [flags]
```

_Common: `<key>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux settings get theme
```

### `leapmux settings set`

Update an account setting from JSON or a bare value.

_Mutates state._

```text
leapmux settings set <key> <value> [flags]
```

| Argument | Description |
|---|---|
| `<value>` | The new value, as JSON or as a bare word or number. `leapmux settings get <key>` prints its schema. |

_Common: `<key>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux settings set theme '{"name":"default","mode":"dark"}'

# Set a setting that takes one word.
leapmux settings set diff_view split
```

### `leapmux settings reset`

Reset an account setting back to its default value.

_Mutates state._

```text
leapmux settings reset <key> [flags]
```

_Common: `<key>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux settings reset theme
```

## `leapmux whoami`

Show the identity and tab context that this CLI acts as.

_Does not support `-q` / `--quiet`._

```text
leapmux whoami [flags]
```

```sh
leapmux whoami

# Inside a tab, print the id of this tab.
leapmux whoami --json | jq -r .data.tab_id
```

## `leapmux doctor`

Check local daemons, Hub connectivity, auth, pins, and online Workers.

_Does not support `-q` / `--quiet`._

```text
leapmux doctor [flags]
```

| Flag | Description |
|---|---|
| `--provider string` | check one agent provider (such as codex) or "all" |
| `--computer` | check Computer Use companion, permissions, policy, and hardware encoders on Workers |
| `--worker string` | read only this Worker (default: every online Worker): an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" |
| `--refresh` | ignore cached provider probes of the last minute (requires `--provider`) |

```sh
leapmux doctor

# Inspect diagnostics as JSON.
leapmux doctor --json

# Check one coding agent across your Workers.
leapmux doctor --provider codex

# Check every coding agent on one Worker.
leapmux doctor --provider all --worker self

# Check Computer Use companion, permissions, and hardware encoders across Workers.
leapmux doctor --computer
```

## `leapmux guide`

Print the guide for an agent that drives LeapMux. It is the text of the "leapmux" skill. A topic is one section of this text, or one reference file of the skill.

```text
leapmux guide [topic] [flags]
```

| Argument | Description |
|---|---|
| `[topic]` | a topic ID from `--topics` |

| Flag | Description |
|---|---|
| `--topics` | list the available guide topics |

```sh
leapmux guide
leapmux guide --topics --json
leapmux guide safety
```

## `leapmux commands`

List commands; with `--json`, include arguments, flags and examples.

_Does not support `-q` / `--quiet`._

```text
leapmux commands [prefix...] [flags]
```

| Argument | Description |
|---|---|
| `[prefix]...` | Optional command path prefix to inspect (for example: agent, or agent send). |

| Flag | Description |
|---|---|
| `--depth int` | limit command path depth relative to the prefix (0 prints every depth) |
| `--compact` | omit descriptions, examples, and optional flags for compact agent discovery |

```sh
leapmux commands

# Inspect only the agent command subtree.
leapmux commands agent --json

# Print compact command summaries and required arguments.
leapmux commands --compact --json
```

## `leapmux version`

Print the version of this CLI, and of the Hub and the Worker when connected.

_Does not support `-q` / `--quiet`._

```text
leapmux version [flags]
```

```sh
leapmux version
leapmux version --hub https://hub.example.com
```

## `leapmux rpc`

Call one procedure of the Hub or of a Worker, and print its response. Use it for a call that no other command makes.

The request is protobuf JSON: the second argument, "-" to read it from standard input, or {} when the command line omits it. The command refuses a field that the request type does not declare, before it sends anything. The response prints as protobuf JSON with the field names of the .proto files, indented. `--json` prints it as the data of one envelope instead. A field that holds its default value does not print, as protobuf JSON states.

The command passes the request directly to the Hub or Worker. The receiving service applies its own authorization and validation. Check what the procedure does before calling one that changes state.

The procedures are the methods of the services in proto/leapmux/v1. A procedure of a Hub service runs on the Hub. A procedure of a Worker service needs `--worker`, the Worker that serves the call. A procedure that streams does not run here. `leapmux events` prints the events of agents and terminals, and `leapmux agent messages --follow` prints the messages of an agent.

Inside a LeapMux tab, the socket of the tab relays these Hub procedures alone:

- leapmux.v1.LayoutService/CloseArtifactViewer
- leapmux.v1.LayoutService/ExecuteLayoutCommands
- leapmux.v1.LayoutService/GetLayoutSnapshot
- leapmux.v1.LayoutService/UpdatePresence
- leapmux.v1.SectionService/ListSections
- leapmux.v1.SectionService/MoveSection
- leapmux.v1.SystemService/GetSystemInfo
- leapmux.v1.WorkerManagementService/GetWorker
- leapmux.v1.WorkerManagementService/GetWorkerInventory
- leapmux.v1.WorkerManagementService/GetWorkerPublicKeys
- leapmux.v1.WorkerManagementService/ListWorkers
- leapmux.v1.WorkspaceService/CreateWorkspace
- leapmux.v1.WorkspaceService/DeleteWorkspace
- leapmux.v1.WorkspaceService/GetWorkspace
- leapmux.v1.WorkspaceService/ListArchivedWorkspaces
- leapmux.v1.WorkspaceService/ListTabs
- leapmux.v1.WorkspaceService/ListWorkspaces
- leapmux.v1.WorkspaceService/LocateTab
- leapmux.v1.WorkspaceService/LocateTile
- leapmux.v1.WorkspaceService/MoveWorkspace
- leapmux.v1.WorkspaceService/ReadLayoutEvents
- leapmux.v1.WorkspaceService/SetWorkspacePinned

Pass `--hub` &lt;url&gt; to call another Hub procedure with your own login.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux rpc <procedure> [request] [flags]
```

| Argument | Description |
|---|---|
| `<procedure>` | The procedure, as "&lt;service&gt;/&lt;method&gt;", such as leapmux.v1.WorkspaceService/ListTabs. The "leapmux.v1." prefix and a leading "/" are optional. |
| `[request]` | The request in protobuf JSON, or "-" to read it from standard input. Without it, the request is {}. |

| Flag | Description |
|---|---|
| `--worker string` | the Worker that serves a Worker procedure: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" |

```sh
# List the tabs of one workspace.
leapmux rpc leapmux.v1.WorkspaceService/ListTabs '{"workspace_ids": ["87a19d5f-4838-4e34-9f0f-56130f0a62b1"]}'

# Read one agent from the Worker of this tab.
leapmux rpc leapmux.v1.WorkerAgentService/ListAgents '{"tab_ids": ["4cbb3f34-3c1e-4f0e-9a51-2a6a3b1f0d7e"]}' --worker self

# Send the request that a file holds, and print the response as one JSON envelope.
leapmux rpc WorkerTerminalService/ListAvailableShells - --worker name:build-box --json < request.json
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `<key>` | A setting key, as `leapmux settings list` prints it. |
