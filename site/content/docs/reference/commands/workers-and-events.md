---
title: "Workers & Events"
description: "Reference for leapmux worker, ssh, tunnel, events, notify, and notification commands."
type: docs
weight: 7
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

The commands on this page also take the [flags of every command](/docs/reference/commands/#flags-of-every-command). [Use the Command Line](/docs/cli/cli-guide/) explains how to sign in, select a target, and read the output.

## `leapmux worker`

List Workers, open shells, read what they report, and register new ones.

Aliases: `wk`.

### `leapmux worker list`

List your Workers with their names.

_Aliases: `ls`._

```text
leapmux worker list [flags]
```

```sh
leapmux worker list
```

### `leapmux worker get`

Show what the Hub knows about a Worker (default: the Worker of this tab).

```text
leapmux worker get [worker] [flags]
```

_Common: `[worker]` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worker get
leapmux worker get name:build-box
```

### `leapmux worker info`

Show what an online Worker reports about itself. keep_runs is how many finished runs of each Automation stay there, and 0 means every run.

```text
leapmux worker info [worker] [flags]
```

_Common: `[worker]` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worker info
```

### `leapmux worker ping`

Measure end-to-end encrypted round-trip latency to an online Worker.

```text
leapmux worker ping [worker] [flags]
```

_Common: `[worker]` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worker ping
leapmux worker ping name:build-box
```

### `leapmux worker shell`

Open a new terminal tab in a Worker user's home directory and attach to it interactively over the encrypted Worker channel.

By default, the tab closes automatically when the remote shell exits, and this command exits with the remote shell's exit status. Pass `--keep` to leave the tab and its scrollback open in LeapMux after exit.

Press Ctrl-] (ASCII 0x1d, or the key set by `--detach`) to detach cleanly without closing the remote shell. LeapMux prints the command to re-attach later.

Outside a LeapMux tab, `--workspace` defaults to your CLI context workspace, else the first active workspace on the Hub; if you have no active workspaces, LeapMux creates one whose title is the name of the working folder.

_Aliases: `sh` · Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux worker shell [worker] [flags]
```

**Shell**

| Flag | Description |
|---|---|
| `--dir string` | working directory of the terminal: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: the home directory of the Worker's user) |
| `--start-dir string` | directory the shell starts in (default: `--dir`) |
| `--shell string` | shell to start (default: the Worker's default shell) |
| `--command string` | evaluate this command in the original shell after startup |
| `--title string` | tab title (default: the Worker picks one) |

**Session**

| Flag | Description |
|---|---|
| `--detach string` | key sequence that detaches without closing the remote shell (e.g. ctrl-], ctrl-b, ctrl-a) (default: ctrl-]) |
| `--keep` | keep the terminal tab open after the shell exits |

**Placement**

| Flag | Description |
|---|---|
| `--workspace string` | workspace for the new tab (default: current tab, CLI context, first active workspace, or a new workspace) |
| `--tile string` | tile for the new tab (default: current tab's tile, else the workspace's first tile) |
| `--focus` | reveal and focus the new tab in open LeapMux windows |
| `--no-focus` | keep the new tab in the background without focusing it |

_Common: `[worker]` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Open an interactive shell on your default Worker.
leapmux worker shell

# Open a shell on a specific Worker by name.
leapmux worker shell name:gpu-box

# Start in a specific directory and run a command after startup.
leapmux worker shell name:gpu-box --dir '~/src/app' --command 'git status'

# Keep the tab open in LeapMux after the shell exits.
leapmux worker shell --keep
```

### `leapmux worker exec`

Run one program on a Worker without a terminal, and exit with its exit status.

Select the Worker with the optional first argument, with `--ssh`, or omit it to use the default Worker. Write the program and its arguments after "--". By default, the Worker starts the program directly. Pass `--shell` (or --shell=&lt;shell&gt;) with a single command string after "--" to evaluate shell syntax on the Worker. Your own shell handles a redirection of the output on this machine.

The text output passes both output streams through as they are. With `--json`, the command prints records: each output record holds base64 data, and exit_code of the last record is the exit status of the program. The command itself then exits 1 for every program that failed.

A LeapMux failure also exits with a status, such as 7. To tell it from the exit status of the program, pass `--status-file` and read the file.

On Unix, cleanup covers only the command and its observed descendants. When the connection breaks or you cancel the command, the Worker stops the program right away. Check the Worker before you run the command again.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux worker exec [worker] [flags] -- <program> [arg...]
```

| Flag | Description |
|---|---|
| `--dir string` | working directory on the Worker: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: the home directory of its user) |
| `--env string` | set an environment variable of the program, as KEY=VALUE (repeatable) |
| `--shell string` | run the command string in a shell on the Worker (pass `--shell` for the Worker's default shell, or --shell=&lt;shell&gt; to pick one) |
| `-i, --stdin` | forward standard input and close it at EOF |
| `--status-file string` | write the result of the program, or the LeapMux failure, to this new local file |
| `--timeout duration` | stop the program after this long, at most 24h; 0 sets no limit (default: 0s) |

_Common: `[worker]` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worker exec -- uname -m
leapmux worker exec self -- uname -m
leapmux worker exec --shell -- 'cd web && npm test'
leapmux worker exec name:build --stdin -- gzip -c < data > data.gz
leapmux worker exec --ssh build -- uname -m
```

### `leapmux worker rename`

Rename a Worker.

_Mutates state._

```text
leapmux worker rename <worker> <name> [flags]
```

_Common: `<worker>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worker rename self "Work Laptop"
leapmux worker rename name:old-box "GPU Box"
leapmux worker rename ssh:gpu-box "GPU Box"
```

### `leapmux worker set`

Change how many finished runs of each Automation stay on a Worker. LeapMux deletes an older run with its folder, and files that Git ignores go with their worktree. The line of the run stays in the list.

A failed and a stopped run stay in any case. A run with a pinned tab, and one to whose agent you wrote, stay also, and they do not count.

When the new number deletes runs now, the command says how many, and it needs `--force`. An agent cannot use this command.

_Mutates state._

```text
leapmux worker set <worker> [flags]
```

| Flag | Description |
|---|---|
| `--keep-runs string` | how many finished runs of each Automation stay: 1 to 1000, or all (required) |
| `--force` | change the setting also when it deletes runs now |
| `--dry-run` | only count the runs that the new number deletes |

_Common: `<worker>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worker set self --keep-runs 20
leapmux worker set name:mac-mini --keep-runs all

# Only count the runs that the number deletes.
leapmux worker set self --keep-runs 5 --dry-run
```

### `leapmux worker deregister`

Remove a Worker from your account. The removed Worker gets no later change of the workspace titles and of the shared memory.

The command refuses the only machine that holds the workspace titles and the shared memory. The database stays on the machine, so its copy counts again when you register it again.

_Aliases: `rm` · Mutates state._

```text
leapmux worker deregister <worker> [flags]
```

| Flag | Description |
|---|---|
| `--remove-only-copy` | remove the Worker although no other machine holds the workspace titles and the shared memory; both are then lost |

_Common: `<worker>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux worker deregister name:old-box

# Remove the last machine, and lose the workspace titles and the shared memory.
leapmux worker deregister name:old-box --remove-only-copy
```

### `leapmux worker email-instructions`

Email the command that registers a new Worker to your verified email address.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux worker email-instructions [flags]
```

| Flag | Description |
|---|---|
| `--command string` | custom registration command for the email: one line of at most 4096 characters |

```sh
leapmux worker email-instructions
```

### `leapmux worker key`

Create, extend, and revoke registration keys for new Workers.

#### `leapmux worker key create`

Create a registration key for a new Worker, and print it. The key works once, and it expires after five minutes. On the new machine, pass it on the standard input of `leapmux daemon worker register --registration-key-stdin`.

The Hub can ask you to prove your identity in a browser before it creates a key. A script cannot give this proof, so run this command once yourself before the script runs.

A key is for a script. When a person registers the machine, run `leapmux daemon worker register` without a key, and approve its code in the app.

_Aliases: `new` · Mutates state._

```text
leapmux worker key create [flags]
```

```sh
leapmux worker key create

# Keep the key in a variable of a script.
K=$(leapmux worker key create --json | jq -r .data.key)
```

#### `leapmux worker key extend`

Renew a registration key, so that it expires five minutes from now. The Hub accepts the renewal only while less than two minutes remain. It cannot renew a key that expired: create a new one.

_Mutates state._

```text
leapmux worker key extend <key> [flags]
```

```sh
leapmux worker key extend lmx_reg_...
```

#### `leapmux worker key revoke`

Revoke an unused registration key immediately.

_Aliases: `rm` · Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux worker key revoke <key> [flags]
```

```sh
leapmux worker key revoke lmx_reg_...
```

### `leapmux worker pins`

Inspect and reset the Worker keys that this machine trusts.

#### `leapmux worker pins list`

List the Worker keys that this machine pinned for the Hub.

_Aliases: `ls`._

```text
leapmux worker pins list [flags]
```

```sh
leapmux worker pins list
```

#### `leapmux worker pins get`

Show the pinned key of one Worker.

```text
leapmux worker pins get <worker> [flags]
```

| Argument | Description |
|---|---|
| `<worker>` | A Worker id, a unique prefix of 4 or more characters of one, or "id:&lt;id&gt;", as `leapmux worker pins list` prints it. |

```sh
leapmux worker pins get 5f2c9a1d
```

#### `leapmux worker pins remove`

Forget a Worker's pinned key, so the next connection pins it again.

_Aliases: `rm` · Mutates state._

```text
leapmux worker pins remove <worker> [flags]
```

| Argument | Description |
|---|---|
| `<worker>` | A Worker id, a unique prefix of 4 or more characters of one, or "id:&lt;id&gt;", as `leapmux worker pins list` prints it. |

```sh
# Forget the key of a Worker that was reinstalled.
leapmux worker pins remove 5f2c9a1d
```

## `leapmux ssh`

Connect and manage machines over SSH, without a LeapMux installation on them.

### `leapmux ssh list`

List configured SSH hosts and their connection state.

_Aliases: `ls`._

```text
leapmux ssh list [flags]
```

```sh
leapmux ssh list
leapmux ssh list --json
```

### `leapmux ssh get`

Show configuration and live status for one SSH host.

```text
leapmux ssh get <host> [flags]
```

_Common: `<host>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux ssh get gpu-box
```

### `leapmux ssh connect`

Connect an SSH host as a LeapMux Worker, and start the Worker there when none runs.

_Mutates state._

```text
leapmux ssh connect <target> [flags]
```

| Argument | Description |
|---|---|
| `<target>` | SSH config alias, user@host[:port], or ssh://user@host[:port] |

**Connection**

| Flag | Description |
|---|---|
| `--name string` | optional display name for the SSH host and Worker |
| `--user string` | override SSH username |
| `--port int` | override SSH port (1-65535) |
| `--identity string` | path to SSH private key file |
| `--proxy-jump string` | SSH ProxyJump host specification |
| `--forward-agent` | forward local SSH agent (-o ForwardAgent=yes; remote agents inherit local SSH keys) |
| `--ssh-option string` | additional safe OpenSSH -o Key=Value option; repeat for multiple (repeatable) |

**Provisioning**

| Flag | Description |
|---|---|
| `--remote-dir string` | remote directory for Worker state and cached binaries |
| `--binary-source string` | binary provisioning source: auto, upload, download, existing (one of: auto, upload, download, existing; default: auto) |
| `--worker-binary string` | local Worker binary to upload (CLI local fallback / ssh bridge only; rejected when routing through a gateway Worker) |
| `--transport string` | connection transport: auto, bridge, direct (one of: auto, bridge, direct; default: auto) |

**Wait**

| Flag | Description |
|---|---|
| `--auto-connect` | automatically reconnect this SSH host when LeapMux starts |
| `--no-wait` | start connecting asynchronously without waiting for the Worker to come online |
| `--timeout duration` | maximum time to wait for the SSH connection and the start of the Worker (default: 3m0s) |

_Common: `--trust-host-key` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux ssh connect gpu-box

# Connect with an explicit display name and jump host.
leapmux ssh connect alice@10.0.0.42 --name gpu-box --proxy-jump bastion

# Trust an unknown host key non-interactively on first contact.
leapmux ssh connect gpu-box --trust-host-key
```

### `leapmux ssh disconnect`

Disconnect an SSH host bridge (remote Worker tabs survive unless `--stop-worker` is set).

_Mutates state._

```text
leapmux ssh disconnect <host> [flags]
```

| Flag | Description |
|---|---|
| `--stop-worker` | stop the remote Worker daemon (ends remote agents and terminals) |

_Common: `<host>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux ssh disconnect gpu-box

# Also stop the remote Worker daemon.
leapmux ssh disconnect gpu-box --stop-worker
```

### `leapmux ssh reconnect`

Reconnect a saved SSH host.

_Mutates state._

```text
leapmux ssh reconnect <host> [flags]
```

| Flag | Description |
|---|---|
| `--no-wait` | start reconnecting asynchronously without waiting for the Worker to come online |
| `--timeout duration` | maximum time to wait for SSH reconnection (default: 3m0s) |

_Common: `<host>`, `--trust-host-key` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux ssh reconnect gpu-box
```

### `leapmux ssh update`

Update the remote LeapMux binary and restart the detached SSH Worker.

_Mutates state._

```text
leapmux ssh update <host> [flags]
```

| Flag | Description |
|---|---|
| `--restart-only` | restart the remote Worker daemon without refreshing its binary |
| `--worker-binary string` | local Worker binary to upload (CLI local fallback only; rejected when routing through a gateway Worker) |
| `--no-wait` | start updating asynchronously without waiting for the Worker to come online |
| `--timeout duration` | maximum time to wait for binary refresh and Worker restart (default: 3m0s) |

_Common: `<host>`, `--trust-host-key` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux ssh update gpu-box

# Restart the remote Worker without re-downloading or re-uploading its binary.
leapmux ssh update gpu-box --restart-only

# Upload a cross-compiled Linux binary directly in zero-gateway mode.
leapmux ssh update gpu-box --worker-binary ./leapmux-linux-amd64
```

### `leapmux ssh remove`

Remove a saved SSH host, and deregister its Worker. As `leapmux worker deregister` does, the command refuses the only machine that holds the workspace titles and the shared memory.

_Aliases: `rm` · Mutates state._

```text
leapmux ssh remove <host> [flags]
```

| Flag | Description |
|---|---|
| `--keep-worker` | keep the linked LeapMux Worker registration on the Hub |
| `--stop-worker` | stop the remote Worker daemon before removing |
| `--remove-only-copy` | remove the Worker although no other machine holds the workspace titles and the shared memory; both are then lost |

_Common: `<host>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux ssh remove gpu-box

# Remove the SSH host entry while keeping the registered Worker.
leapmux ssh remove gpu-box --keep-worker
```

### `leapmux ssh test`

Test SSH connectivity, host key status, remote platform, and detected agents.

```text
leapmux ssh test <target> [flags]
```

| Argument | Description |
|---|---|
| `<target>` | saved SSH host or raw SSH target (alias, user@host[:port], or ssh://...) |

| Flag | Description |
|---|---|
| `--user string` | override SSH username |
| `--port int` | override SSH port (1-65535) |
| `--identity string` | path to SSH private key file |
| `--proxy-jump string` | SSH ProxyJump host specification |
| `--timeout duration` | maximum time to wait for the SSH probe (default: 1m30s) |

_Common: `--trust-host-key` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux ssh test gpu-box
leapmux ssh test alice@10.0.0.42:2222 --json
```

### `leapmux ssh config`

Inspect hosts discovered from ~/.ssh/config.

#### `leapmux ssh config list`

List hosts discovered from ~/.ssh/config.

_Aliases: `ls`._

```text
leapmux ssh config list [flags]
```

```sh
leapmux ssh config list
```

### `leapmux ssh trust`

Verify and trust an unknown SSH host key in known_hosts (refuses changed keys).

_Mutates state._

```text
leapmux ssh trust <target-or-host> [flags]
```

| Argument | Description |
|---|---|
| `<target-or-host>` | saved SSH host or raw SSH target |

| Flag | Description |
|---|---|
| `--user string` | override SSH username |
| `--port int` | override SSH port (1-65535) |
| `--identity string` | path to SSH private key file |
| `--proxy-jump string` | SSH ProxyJump host specification |
| `--yes` | skip interactive confirmation prompt for an unknown host key |

```sh
leapmux ssh trust gpu-box
leapmux ssh trust gpu-box --yes
```

### `leapmux ssh bridge`

Run a foreground SSH bridge for a Distributed Hub (exits cleanly on Ctrl-C).

_Mutates state._

```text
leapmux ssh bridge <target> [flags]
```

| Argument | Description |
|---|---|
| `<target>` | SSH config alias, user@host[:port], or ssh://user@host[:port] |

**Connection**

| Flag | Description |
|---|---|
| `--user string` | override SSH username |
| `--port int` | override SSH port (1-65535) |
| `--identity string` | path to SSH private key file |
| `--proxy-jump string` | SSH ProxyJump host specification |
| `--forward-agent` | forward local SSH agent (-o ForwardAgent=yes) |
| `--ssh-option string` | additional safe OpenSSH -o Key=Value option; repeat for multiple (repeatable) |

**Provisioning**

| Flag | Description |
|---|---|
| `--remote-dir string` | remote directory for Worker state and cached binaries |
| `--binary-source string` | binary provisioning source: auto, upload, download, existing (one of: auto, upload, download, existing; default: auto) |
| `--worker-binary string` | local Worker binary to upload (overrides same-arch auto-upload) |

_Common: `--trust-host-key` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux ssh bridge gpu-box
leapmux ssh bridge alice@10.0.0.42 --proxy-jump bastion
```

## `leapmux tunnel`

Forward TCP ports or connect stdio to a host on a Worker over E2EE.

Aliases: `tun`.

### `leapmux tunnel forward`

Listen on a local TCP address and forward every accepted connection to &lt;target-host&gt;:&lt;target-port&gt; on a Worker's network. Outside a LeapMux tab, each connection reaches that Worker through a Noise_NK end-to-end encrypted channel.

The spec is [bind-addr:]&lt;local-port&gt;:&lt;target-host&gt;:&lt;target-port&gt;. When bind-addr is omitted, the listener binds 127.0.0.1. Pass local port 0 to let the OS pick a free port. Press Ctrl-C to stop forwarding.

Inside a LeapMux tab, the tab's Worker carries the tunnel, the listener opens on that Worker's machine, and bind-addr must be a loopback IP address. For a tunnel to another Worker, the tab's Worker opens a dedicated end-to-end encrypted channel to that Worker. A tunnel to the tab's own Worker, the default, opens no channel: that Worker dials the target directly. The Workers section of the UI lists the tunnel.

_Aliases: `fwd` · Does not support `-q` / `--quiet`._

```text
leapmux tunnel forward <spec> [flags]
```

| Argument | Description |
|---|---|
| `<spec>` | Port forward specification: "[bind:]&lt;local-port&gt;:&lt;target-host&gt;:&lt;target-port&gt;" (for example "5432:127.0.0.1:5432", or "0.0.0.0:8080:localhost:3000" outside a LeapMux tab). |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Forward local port 5432 to Postgres on a remote Worker.
leapmux tunnel forward 5432:127.0.0.1:5432 --worker name:db-box

# Outside a LeapMux tab, bind on all interfaces and forward to a dev server.
leapmux tunnel forward 0.0.0.0:8080:localhost:3000 --worker name:dev-box
```

### `leapmux tunnel connect`

Dial &lt;host&gt;:&lt;port&gt; from a Worker, and bridge stdin and stdout directly to the TCP stream. Useful with "ssh -o ProxyCommand='leapmux tunnel connect %h:%p `--worker` &lt;name&gt;'". Outside a LeapMux tab, the stream reaches that Worker through a Noise_NK end-to-end encrypted channel.

Inside a LeapMux tab, the tab's Worker carries the tunnel, and the Workers section of the UI lists it. For a tunnel to another Worker, the tab's Worker opens a dedicated end-to-end encrypted channel to that Worker. A tunnel to the tab's own Worker, the default, opens no channel: that Worker dials the target directly.

_Aliases: `nc` · Does not support `-q` / `--quiet`._

```text
leapmux tunnel connect <target> [flags]
```

| Argument | Description |
|---|---|
| `<target>` | Target address in "&lt;host&gt;:&lt;port&gt;" form (for example "127.0.0.1:22" or "[::1]:8080"). |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Use as an SSH ProxyCommand to reach a remote Worker behind NAT.
ssh -o ProxyCommand="leapmux tunnel connect %h:%p --worker name:build-box" user@127.0.0.1
```

## `leapmux events`

Print what happens in your workspaces as it happens: tabs that open, close and move, what each agent does and asks, what each terminal reports, and the health of the stream itself. Each line is the local time, the kind, the ids, and a summary; `--json` prints one {"data": …} envelope per line instead, with the full ids and a field for each fact. Ctrl-C ends the stream with exit status 0.

The stream watches every workspace, or the one that `--workspace` selects. A tab that opens while the stream runs joins it, and a tab that closes leaves it. With `--tab`, the stream watches that tab only and follows its moves between workspaces. If `--workspace` also selects a workspace, the stream ends when the tab leaves it. The stream also ends when the selected tab closes or the selected workspace is deleted.

An Automation needs no tab. With `--kind` automation, or one of its kinds, the stream watches every online Worker. Without `--kind`, it prints the events of the Automations only for the Workers that it watches anyway.

The first stream.ready line reports the sources that the stream watches and which of them can deliver. Read the state that you need after it, such as `leapmux agent list`. A new run without `--checkpoint` starts from the present.

Use `--tab` with `--checkpoint` to resume the retained events of one agent or terminal. The command saves its position after writing each selected event. Reuse the same file and `--kind` selection on the next run. A record can appear again if the process stops after writing its line and before saving its cursor. Use journal_id, tab_stream_id and sequence to deduplicate. The Worker reports gaps when it cannot supply retained history. A replayed agent request has a request_instance that correlates it with its end. It has a request handle only while that exact instance still needs an answer. With `--checkpoint`, `--limit` counts only the printed non-stream events. A `--tab` checkpoint follows the tab across workspace moves and does not take `--workspace`. After the Worker retires an agent or terminal, resume with its full ID and the same checkpoint. The stream exits after stream.retired confirms the final Worker position. Closing a subagent transcript keeps its history open. A terminal's shell can also exit while its tab stays open.

Use `--checkpoint` without `--tab` or `--workspace` to resume account events when `--kind` selects Worker event families (or when `--kind` is omitted). The checkpoint stores a separate position for each selected Worker event family and for the Hub layout when selected. A membership change can leave a gap in Worker history. The stream reports the gap before recording the new inventory. When `--kind` selects only Hub layout kinds, such as workspace.created or tab.opened, an unscoped `--checkpoint` uses a Hub-wide layout checkpoint. workspace.renamed, tab.renamed, tab.status and the kinds of the Automations come from a Worker and have no replay, so `--checkpoint` does not print them.

Use `--workspace` with `--checkpoint` to resume that workspace's committed Hub events. Resume with the same scope and kinds. For a deleted workspace, pass its full ID. The command exits after it reaches the final layout position. The Hub retains tabs that opened, moved, or closed between runs.

In a stream without `--checkpoint`, when the Hub or a Worker cannot deliver, it prints stream.unavailable and retries. When the source delivers again, it prints stream.gap with the kinds that it may have lost, then each change of an agent's activity and status, and of the tabs and workspaces, that happened during the gap, marked as reconciled. `--kind` does not hide these lines: a stream event that it does not select prints on stderr.

Kinds:

- workspace.created: a workspace was created
- workspace.renamed: a workspace has a new title
- workspace.archived: a workspace was archived; its tabs stop, and they print no tab.closed
- workspace.unarchived: a workspace left the archive
- workspace.deleted: a workspace was deleted
- tab.opened: a tab opened, or it moved into the workspace that `--workspace` selects
- tab.closed: a tab closed
- tab.moved: a tab moved to another workspace
- tab.renamed: a tab was renamed on its Worker
- tab.status: the status beside the title of a tab was set or cleared
- agent.activity: an agent became idle, working or waiting for the user
- agent.status: the status of an agent's process changed to starting, active, inactive or startup_failed
- agent.turn_end: an agent ended a turn
- agent.request: an agent asks a question or a permission; agent approve, deny and answer take its request
- agent.request_ended: a request of an agent was answered or withdrawn
- agent.todos: an agent's to-do list changed
- agent.background_tasks: an agent's background tasks changed
- agent.goal: an agent's standing goal was set, paused, resumed, or cleared
- agent.queue: an agent's queued input changed
- terminal.status: the status of a terminal's shell changed to starting, ready or startup_failed, or to exited without a terminal.exit
- terminal.title: a program set the title of a terminal
- terminal.bell: a terminal rang its bell
- terminal.notification: a program in a terminal asked for a desktop notification
- terminal.progress: a program in a terminal reported its progress
- terminal.exit: a terminal's shell exited, with its exit code
- automation.created: somebody created an Automation
- automation.run_started: a run of an Automation started
- automation.run_ended: a run of an Automation ended, with its status
- automation.check_failed: a check of an Automation failed several times in a row, so nobody knows whether there is a problem
- automation.condition_failed: the condition of an Automation failed, so no run started
- notification.created: a Worker published a notification, such as one that leapmux notify sent
- notification.cleared: a notification was cleared on a Worker
- stream.ready: the stream watches every source of its scope
- stream.unavailable: the Hub, a Worker, or a Worker for one tab cannot deliver events; retrying says whether the stream tries again
- stream.gap: a source delivers again; events of the kinds in lost, between since and time, may be lost
- stream.heartbeat: the stream runs; only `--heartbeat` prints it
- stream.retired: the Worker finished the checkpointed tab's event history

_Aliases: `ev` · Does not support `-q` / `--quiet`._

```text
leapmux events [flags]
```

**Scope**

| Flag | Description |
|---|---|
| `--workspace string` | watch only this workspace: an id, a prefix, "title:&lt;title&gt;" or "self" (default: every workspace) |
| `--tab string` | watch only this tab: an id, a prefix, "id:&lt;id&gt;", "title:&lt;title&gt;" or "self" |
| `--kind string` | print only this kind of event, or every kind of this family, such as "agent"; repeat it, or separate the values with commas (default: every kind) (one of: workspace, tab, agent, terminal, automation, notification, stream, workspace.created, workspace.renamed, workspace.archived, workspace.unarchived, workspace.deleted, tab.opened, tab.closed, tab.moved, tab.renamed, tab.status, agent.activity, agent.status, agent.turn_end, agent.request, agent.request_ended, agent.todos, agent.background_tasks, agent.goal, agent.queue, terminal.status, terminal.title, terminal.bell, terminal.notification, terminal.progress, terminal.exit, automation.created, automation.run_started, automation.run_ended, automation.check_failed, automation.condition_failed, notification.created, notification.cleared, stream.ready, stream.unavailable, stream.gap, stream.heartbeat, stream.retired; repeatable) |

**Stream**

| Flag | Description |
|---|---|
| `-n, --limit int` | end the stream after this many events; 0 runs without a limit |
| `--timeout duration` | stop the stream cleanly after this long, such as 30s or 5m; 0 runs without a limit (default: 0s) |
| `--snapshot` | print stream.ready and exit; with `--checkpoint`, print the events since the saved position first; this flag prints no current state |
| `--heartbeat duration` | print a stream.heartbeat event at this interval, such as 30s; 0 prints none (default: 0s) |
| `--reconnect` | reconnect automatically if the Hub or a Worker disconnects (default: true) |

**Checkpoint**

| Flag | Description |
|---|---|
| `--checkpoint string` | save and resume retained events for a tab, workspace, or account |

```sh
leapmux events

# Print the turn ends and the requests of the agents in this workspace, as JSON.
leapmux events --workspace self --kind agent.turn_end --kind agent.request --json

# Wait for the next request of any agent, and print it.
leapmux events --kind agent.request --limit 1 --json

# Watch every terminal, with a heartbeat that shows the stream runs.
leapmux events --kind terminal --heartbeat 30s

# Watch a single terminal as it moves between workspaces.
leapmux events --tab 87a19d5f --kind terminal --json

# Resume one terminal's event history across CLI runs.
leapmux events --tab 87a19d5f --checkpoint "$LEAPMUX_DIR/tmp/terminal-events.json" --json

# Resume permission and question events for one agent.
leapmux events --tab 87a19d5f --checkpoint "$LEAPMUX_DIR/tmp/agent-events.json" --kind agent.request,agent.request_ended --json

# Resume terminal events from every Worker in the account.
leapmux events --checkpoint "$LEAPMUX_DIR/tmp/account-events.json" --kind terminal --json
```

## `leapmux notify`

Show a notification in every LeapMux window that you have open. Each window shows a message with the title and the body for a short time. While a window is hidden, it also shows a desktop notification, when "Desktop notifications" is on in Preferences.

The Worker identifies the sending tab when the command runs inside one. Use `--tab` or `--workspace` to attach a destination the user can open.

With `--tab`, the notification goes through the destination's Worker. For other notifications, the command uses the sending tab's Worker. Outside a tab, pass `--worker`. A window hears a Worker while one of your tabs runs there.

The command returns the notification ID. Use "notification list" to read the Worker's recent notifications, and "notification clear" to remove one by ID. A window that connects later does not show an old notification.

The Worker refuses a title or a body that is too long, and states the limit.

_Mutates state._

```text
leapmux notify <title> [flags]
```

| Argument | Description |
|---|---|
| `<title>` | A short title, such as "Tests passed". |

| Flag | Description |
|---|---|
| `--body string` | more text below the title ("-" reads stdin) |
| `--tab string` | open this tab from the notification |
| `--workspace string` | open this workspace from the notification |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux notify "Tests passed"

# Say what failed, with the last lines of the log.
tail -n 5 build.log | leapmux notify "Build failed" --body -

# Notify through another Worker from outside a tab.
leapmux notify "Deploy finished" --body "v1.4.2 is live" --worker name:build-box

# Attach the deployment terminal.
leapmux notify "Deploy finished" --tab title:Deployment
```

## `leapmux notification`

Send, list and clear recent Worker notifications.

Aliases: `notif`.

### `leapmux notification send`

Show a notification in every LeapMux window that you have open. Each window shows a message with the title and the body for a short time. While a window is hidden, it also shows a desktop notification, when "Desktop notifications" is on in Preferences.

The Worker identifies the sending tab when the command runs inside one. Use `--tab` or `--workspace` to attach a destination the user can open.

With `--tab`, the notification goes through the destination's Worker. For other notifications, the command uses the sending tab's Worker. Outside a tab, pass `--worker`. A window hears a Worker while one of your tabs runs there.

The command returns the notification ID. Use "notification list" to read the Worker's recent notifications, and "notification clear" to remove one by ID. A window that connects later does not show an old notification.

The Worker refuses a title or a body that is too long, and states the limit.

_Mutates state._

```text
leapmux notification send <title> [flags]
```

| Argument | Description |
|---|---|
| `<title>` | A short title, such as "Tests passed". |

| Flag | Description |
|---|---|
| `--body string` | more text below the title ("-" reads stdin) |
| `--tab string` | open this tab from the notification |
| `--workspace string` | open this workspace from the notification |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux notification send "Tests passed"

# Say what failed, with the last lines of the log.
tail -n 5 build.log | leapmux notification send "Build failed" --body -

# Notify through another Worker from outside a tab.
leapmux notification send "Deploy finished" --body "v1.4.2 is live" --worker name:build-box

# Attach the deployment terminal.
leapmux notification send "Deploy finished" --tab title:Deployment
```

### `leapmux notification list`

List the recent notifications on a Worker.

_Aliases: `ls`._

```text
leapmux notification list [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux notification list --worker name:build-box
```

### `leapmux notification clear`

Remove one or more notifications from a Worker and from the open LeapMux windows.

_Aliases: `rm` · Mutates state._

```text
leapmux notification clear [notification-id]... [flags]
```

| Argument | Description |
|---|---|
| `[notification-id]...` | One or more IDs returned by notify or notification list (or pass `--all`). |

| Flag | Description |
|---|---|
| `--all` | clear every recent notification on the Worker |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux notification clear 7fe1879a7fe1879a7fe1879a7fe1879a7fe1879a7fe1879a --worker name:build-box

# Clear every recent notification on the Worker.
leapmux notification clear --all --worker name:build-box
```

### `leapmux notification push`

List, test, and remove Web Push subscriptions on a Worker.

#### `leapmux notification push list`

List Web Push subscriptions registered on a Worker.

_Aliases: `ls`._

```text
leapmux notification push list [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux notification push list --worker name:mac-studio
```

#### `leapmux notification push test`

Send a test Web Push alert to a registered subscription.

_Mutates state._

```text
leapmux notification push test <subscription> [flags]
```

| Argument | Description |
|---|---|
| `<subscription>` | The Web Push subscription ID, or a unique prefix of at least 4 characters. |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux notification push test sub-1234 --worker name:mac-studio
```

#### `leapmux notification push remove`

Remove a Web Push subscription from a Worker.

_Aliases: `rm`, `delete` · Mutates state._

```text
leapmux notification push remove <subscription> [flags]
```

| Argument | Description |
|---|---|
| `<subscription>` | The Web Push subscription ID, or a unique prefix of at least 4 characters. |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux notification push remove sub-1234 --worker name:mac-studio
```

### `leapmux notification channel`

Manage account-wide Slack, Discord, and Telegram notification channels.

#### `leapmux notification channel list`

List account-wide messaging notification channels.

_Aliases: `ls`._

```text
leapmux notification channel list [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux notification channel list
```

#### `leapmux notification channel create`

Create an account-wide Slack, Discord, or Telegram notification channel.

_Aliases: `new` · Mutates state._

```text
leapmux notification channel create [flags]
```

**Channel**

| Flag | Description |
|---|---|
| `--platform string` | messaging platform: slack, discord, or telegram (required) |
| `--name string` | display name for this channel (required) |
| `--target string` | the Slack channel ID, Discord channel ID, or Telegram chat ID (required) |
| `--preferred-worker string` | preferred online Worker to hold the inbound listener (default: automatic) |
| `--enabled` | enable this channel immediately (default: true) |

**Credentials &amp; Access**

| Flag | Description |
|---|---|
| `--bot-token string` | bot token ("-" reads from standard input; required) |
| `--app-token string` | the Slack app-level token xapp-... ("-" reads from standard input; required for Slack) |
| `--allowed-user string` | external user ID allowed to answer prompts (repeatable or comma-separated) (repeatable) |

**Routing**

| Flag | Description |
|---|---|
| `--prompts` | send alerts for agent prompts and questions (default: true) |
| `--automation-failures` | send alerts for Automation failures (default: true) |
| `--notify` | send alerts for leapmux notify commands (default: true) |
| `--turn-errors` | send alerts for agent turn errors (default: true) |
| `--command-preview` | include command previews in prompt alerts |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Create a Telegram channel.
leapmux notification channel create --platform telegram --name "Ops Bot" --target 84729103 --bot-token "$TELEGRAM_BOT_TOKEN" --allowed-user 42

# Create a Slack Socket Mode channel.
leapmux notification channel create --platform slack --name "#agent-alerts" --target C08AGENT --bot-token "$SLACK_BOT_TOKEN" --app-token "$SLACK_APP_TOKEN" --allowed-user U01TRUSTIN
```

#### `leapmux notification channel update`

Update an account-wide messaging notification channel.

_Mutates state._

```text
leapmux notification channel update <channel> [flags]
```

**Channel**

| Flag | Description |
|---|---|
| `--name string` | new display name |
| `--target string` | new target channel or chat ID |
| `--preferred-worker string` | preferred online Worker ("auto" or "" clears preference) |
| `--enabled` | enable or disable this channel (default: true) |

**Credentials &amp; Access**

| Flag | Description |
|---|---|
| `--bot-token string` | new bot token ("-" reads from standard input; omit to keep existing) |
| `--app-token string` | new Slack app-level token ("-" reads from standard input; omit to keep existing) |
| `--allowed-user string` | replace allowed external user IDs (repeatable or comma-separated) (repeatable) |
| `--clear-allowed-users` | remove all allowed external user IDs (disables action buttons) |

**Routing**

| Flag | Description |
|---|---|
| `--prompts` | send alerts for agent prompts and questions (default: true) |
| `--automation-failures` | send alerts for Automation failures (default: true) |
| `--notify` | send alerts for leapmux notify commands (default: true) |
| `--turn-errors` | send alerts for agent turn errors (default: true) |
| `--command-preview` | include command previews in prompt alerts |

_Common: `<channel>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux notification channel update "#agent-alerts" --preferred-worker name:mac-studio
leapmux notification channel update "Ops Bot" --enabled=false
```

#### `leapmux notification channel test`

Send a test message to a messaging notification channel.

_Mutates state._

```text
leapmux notification channel test <channel> [flags]
```

_Common: `<channel>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux notification channel test "#agent-alerts"
```

#### `leapmux notification channel delete`

Delete an account-wide messaging notification channel.

_Aliases: `rm` · Mutates state._

```text
leapmux notification channel delete <channel> [flags]
```

_Common: `<channel>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux notification channel delete "#agent-alerts"
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `<worker>` | A Worker id, a unique prefix of 4 or more characters of one, "id:&lt;id&gt;" for an id or id prefix, "name:&lt;name&gt;" or a bare case-insensitive Worker name, "ssh:&lt;target&gt;" for an SSH host, or "self" for the Worker of the tab that runs this command. |
| `<host>` | SSH host ID, unique ID prefix, display name, or target |
| `--trust-host-key` | trust an unknown host key on first contact (never bypasses a changed host key) |
| `--worker string` | Worker: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" (default: $LEAPMUX_CONTROL_WORKER_ID) |
| `<channel>` | The channel ID, unique prefix, or display name. |
