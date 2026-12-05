---
title: "CLI Guide"
description: "Drive LeapMux from scripts, CI jobs, or coding agents: authenticate, select targets, wait for agents and terminals without polling, stream events, and open Worker tunnels."
type: docs
weight: 9
---

The `leapmux` CLI (also available as `lmx`) drives any running LeapMux instance from a shell, a CI pipeline, or another coding agent. It manages workspaces, tabs, layouts, coding agents, terminals, files, git worktrees, live events, and Worker TCP tunnels over the same end-to-end encrypted (E2EE) channels used by the web and desktop apps.

For every command's complete argument and flag table, see the **[Control Command Reference](/docs/reference/commands/)**. For Hub administration (`leapmux admin`), see [Admin CLI](/docs/admin/admin-cli/); for offline recovery (`leapmux recover`), see [Recovery](/docs/admin/recover/).

## Which automation tool should I use?

| Goal | Recommended tool | Why |
| --- | --- | --- |
| Run a quick action or inspect state | Standard `leapmux <group> <cmd>` | Short aliases, `--json`/`--quiet`, and automatic Hub or tab discovery. |
| Send a prompt and get a structured, retry-safe answer | `leapmux agent send --wait --output-schema --request-id` | Event-driven wait with automatic schema validation retries and idempotent deduplication. |
| Run shell commands and wait for output or exit | `leapmux terminal open/run/wait --regex\|--change\|--exit` | Zero-polling waits over live output streams with offset tracking (`--after-offset`). |
| React to activity across workspaces without missing events | `leapmux events --checkpoint <file>` | Unified Hub + Worker event stream with durable replay across disconnects. |
| Let coding agents orchestrate other agents automatically | [Agent Skills](/docs/using/agent-skills/) (`leapmux skill install --all`) | Curated playbooks for parallel delegation, cross-provider review, councils, and handoffs. |
| Call an advanced unary protobuf procedure directly | `leapmux rpc <service/method> [json]` | Direct JSON access to any Hub or Worker unary RPC (bypasses CLI safety guards). |

## Connecting and authenticating

The same CLI commands run both **outside LeapMux** (on your laptop or in CI) and **inside any Worker-spawned agent or terminal tab**:

1. **Hub resolution order:** `--hub <url|socket>` → tab local socket (`LEAPMUX_CONTROL_SOCK`) → `LEAPMUX_HUB` → saved context (`leapmux context use`) or default logged-in Hub (`leapmux auth use`) → auto-discovered local `solo`, `dev`, or standalone Hub socket.
2. **Sign in once outside a tab:**

```bash
# Browser PKCE login (opens a loopback callback on 127.0.0.1)
leapmux auth login --hub https://leapmux.example.com

# Headless, SSH, or Unix/named-pipe socket login
leapmux auth login --hub https://leapmux.example.com --device-code

# Narrow or administrative scopes (admin scopes and worker:setup require explicit requests)
leapmux auth login --hub https://leapmux.example.com --scope "file:read git:read"
```

Pass `--device-name` to label the machine in [Connected Apps](/docs/using/accounts-and-apps/#connected-apps). Access tokens renew automatically for up to {{< duration absolute-cap >}} (with a sliding {{< duration refresh-token >}} refresh window); check status or sign out with `leapmux auth status`, `auth list`, `auth use`, `auth credentials`, and `auth logout`.

- **Solo mode over local IPC:** Commands talking to a local `solo` socket need no login. TCP connections require a normal login once the `solo` password is set.
- **Persistent defaults:** Save default `--hub`, `--worker`, `--ssh`, `--workspace`, and `--provider` outside a tab with `leapmux context use` (inspect with `context show`, reset with `context clear`). Run `leapmux doctor` to verify daemons, connectivity, credentials, OpenSSH availability, configured SSH hosts, and online Workers.
- **Credential storage:** Stored one file per Hub (`credentials/<scheme>_<host>.json`, mode `0600`) under the first matching location: `LEAPMUX_CONTROL_CONFIG_DIR`, `$XDG_CONFIG_HOME/leapmux/control`, `~/.config/leapmux/control` (Unix/macOS), or `%APPDATA%\leapmux\control` (Windows). Set `LEAPMUX_CONTROL_CONFIG_DIR` in CI to isolate job credentials.

## Command syntax, aliases, and completions

Every command uses `leapmux <group> <command> [args] [flags]`. Place values starting with `-` after `--`.

- **Canonical aliases:** `lmx`, `ag`, `term`, `ws`, `wt`, `wk`, `win`, `ev`, `notif`, `ctx`, `tun`, `pref`/`prefs`, `q`, `req`, `msg`, `skills`, `overview`/`ps`, `grep`/`find`, `fwd`/`nc`, `ls`, `rm`, `mv`, `cat`. Use full names or canonical aliases in scripts rather than ad-hoc prefixes.
- **Self-documentation:** Every command supports `--help`. Agents can inspect bundled guidance with `leapmux guide` and the machine-readable schema with `leapmux commands --json`.
- **Shell completion:** Run `leapmux completion <bash|zsh|fish|powershell|elvish|nushell>` for command, flag, and live target ID completion.

## Set up developer tools

Open **Preferences → Developer tools** to install the `leapmux` and `lmx` commands, shell completion, or Agent Skills. Desktop can configure this computer and the Workers you own. The browser can configure your Workers. To configure the computer running the browser, [install the standalone CLI](/docs/getting-started/installation/#standalone-binary) and run `leapmux setup --this-computer` in its terminal.

### In Preferences

Desktop also offers setup from the workspace invitation and app menu. If you dismiss the invitation, you can return through Preferences.

{{< screenshot src="preferences-developer-tools" alt="Developer tools with a Linux Worker and a Windows Worker selected" caption="Select the machines you want to configure together." >}}

1. Choose a machine from the machine selector, or choose **Select multiple machines…** to configure several machines together.
2. Choose **Review recommended setup…** to preview the default tools, or toggle CLI directories, detected shells, and Agent Skills directly in place. **Select all** toggles all eligible shells, directories, or skills in a section.
3. Choose whether to update each shell’s startup file. Setup selects eligible edits by default the first time and remembers a previous opt-out. For example, clear **Update zsh startup file** to install only the zsh script, or expand **zsh startup profiles** to choose individual files. Fish loads its script from its completion directory.
4. Choose **Review & Apply…** in the pending-changes bar. Check the account, paths, and proposed edits for each machine in the **Review changes** dialog. Use **Edit selection** to change a choice. Choose **Apply changes** when the review matches what you want. If it contains only a manual system-directory change, choose **Save manual step** instead.

**Mixed** means the current choices differ across the selected machines or eligible profiles. This can happen because of different defaults or a choice someone previously saved. Leave the checkbox untouched to preserve each choice. Two machines can both have startup updates enabled and use different paths.

{{< screenshot src="developer-tools-review" alt="Linux zsh startup edit and Windows CLI install paths, with the PowerShell profile still awaiting confirmation" caption="Each machine resolves its own paths. An unresolved PowerShell profile can wait while the other changes proceed." >}}

In the results dialog, **Verify** checks completion for `leapmux` and `lmx` in fresh shell sessions on that machine. For a manual step, run the displayed command on the indicated machine. If you created a system directory, choose **Refresh status**, then review the command installation again. If you created the reviewed link, choose **Check manual link** when offered.

If Setup cannot identify the startup file, open the intended shell on that machine. For example, run this in the PowerShell host you use:

```powershell
leapmux setup resolve-profile --shell powershell --profile-path $PROFILE.CurrentUserAllHosts
```

If several profiles match, also pass `--profile-id` with the ID from `leapmux setup status`. Review the resolved file before applying the edit.

### From the CLI

Inspect this computer, then preview completion for all its detected shells:

```sh
leapmux setup status --this-computer
leapmux setup --this-computer --completion --all-shells --dry-run
```

For just the local zsh completion script, use `leapmux completion install zsh --this-computer --no-startup-file zsh`. A CLI install directory may still need to be added to your interactive `PATH`. [Developer tools command reference](/docs/reference/commands/developer-tools/)

To configure remote machines, sign in to their Hub as the Worker owner. Request `worker:setup` explicitly. A normal startup-file preview can show the lines Setup proposes to add. Also request `file:read` to compare file or backup contents, or to replace or remove a protected skill file or locally edited managed startup block. A new login replaces the credential’s previous scopes, so include any other permissions you need.

```sh
leapmux auth login --hub https://hub.example.com --scope "worker:setup"
```

Preview zsh completion on both Workers. Check the paths and any exclusions. Apply with the same Hub, Worker and shell selectors:

```sh
leapmux setup --hub https://hub.example.com --worker name:build-box --worker name:studio --completion --shell zsh --dry-run
leapmux setup --hub https://hub.example.com --worker name:build-box --worker name:studio --completion --shell zsh --yes
```

Apply and Resume wait while the Worker stays connected. Canceling ends your wait. A Worker that already started can still finish. If the reply is lost, LeapMux tries to read the saved result for that operation. After reconnecting, check each Worker’s result before starting another setup.

### Repair or recover a setup

Select a single machine to see its file-specific actions. **Resolve conflict…** shows the proposed change. **Keep my copy** preserves the local edit. If you approve a replacement, Apply backs up the original and reports its path. To remove completion or skills, choose **Uninstall completions…** or **Uninstall skills…** under **Maintenance & preferences**.

Use **History** to reopen an operation. In the CLI, `setup history` lists local operations by default. For a Worker, use its Hub and Worker selector:

```sh
leapmux setup history --hub https://hub.example.com --worker name:build-box
leapmux setup result <operation-id> --hub https://hub.example.com --worker name:build-box
```

Use the operation ID for the affected destination. Use `setup resume` when the receipt offers to continue interrupted, approved work. If the connection dropped before the originating CLI learned whether the Worker started, reconnect and use `setup retire` from that CLI. It recovers the existing receipt or prevents the unstarted request from running. Start a fresh review when the destination requests one.

On Windows, Setup updates an existing writable file in place to preserve its access and audit rules. A power loss can leave partial contents until the next LeapMux start. Setup checks the file and verified backup before finishing the write or restoring the original. If it finds an intervening edit or a different file, it keeps that file and reports the conflict in **History**.

## Selecting targets

Use `--child` with `agent open`, `agent fork`, `terminal open`, or `file open` to use the initiating tab as parent. From outside a managed tab, pass `--parent <tab>`. The parent sets the destination workspace unless you supply a destination constraint in the same workspace. You can choose another Worker or directory for the child.

Use `leapmux tab set-parent <tab> <parent>` or `leapmux tab set-parent <tab> --top-level` to change placement. Workspace `tree` shows these links. Agent lineage selectors continue to follow the agent's execution history.

Commands accept targets (`<agent>`, `<terminal>`, `<tab>`, `<workspace>`, `<worker>`) in several forms:

| Selector | Example | Matches |
| --- | --- | --- |
| Full ID or unique prefix (4+ chars) | `87a1` | Exact ID match (checked first) or single matching prefix. |
| `id:<id>` | `id:87a1`, `id:self` | Exact ID (any length) or unique ID prefix (4+ chars), never matching titles or names. |
| `title:<title>` / `name:<name>` | `"title:Release"`, `name:build-box` | Exact tab or workspace title, or exact Worker name. |
| `ssh:<target>` | `ssh:gpu-box`, `ssh:alice@10.0.0.42:2222` | Remote SSH host resolved to its managed Worker (bootstraps automatically when needed). |
| Bare title or Worker name | `reviewer` | Case-insensitive match across tab/workspace titles and Worker names. |
| `self` | `self` | The calling tab, tile, workspace, or Worker inside a managed tab. |
| `parent` / `children` | `parent`, `children` | Inside an agent tab: the spawning parent agent (`parent`) or all direct child agents (`children`) — both provider subagents and agents opened or forked by this tab (`spawned_by_agent_id`) — on `agent wait`, `agent requests`, `agent interrupt`, and `agent close`. |

Read-only commands default to `self` inside a tab; mutating commands require an explicit target. Tab-opening commands (`agent open`, `terminal open`, `file open`) default `--workspace`, `--tile`, `--worker`, and `--dir` to the calling tab's context. Pass `--workspace <ws>` to narrow ambiguous tab lookups.

New tabs and forks open at the top level by default. Inside a managed tab, pass
`--child` to use that tab as the parent. Pass `--parent id:<tab>` to choose a
parent explicitly, including from an external shell. The parent supplies the default workspace. LeapMux uses the calling or fork
source tile in that workspace when available, then the parent's tile. An
explicit workspace, tile, or relative anchor must be in the parent's workspace. `--top-level` conflicts with either child flag.
Use `leapmux tab set-parent <tab> <parent>` to attach an open tab, or
`leapmux tab set-parent <tab> --top-level` to detach it.

## Targeting remote SSH hosts

Worker-scoped control commands can target a reachable Linux (`amd64`/`arm64`) or Apple Silicon macOS (`arm64`) machine over SSH without pre-installing LeapMux on that machine. See [SSH Hosts](/docs/using/ssh-hosts/) for UI setup, architecture, provisioning, and host-key verification.

- **Global flag:** Pass `--ssh <target>` to a Worker-scoped command (`leapmux file list /srv/app --ssh gpu-box`, `leapmux git status --dir /srv/app --ssh alice@10.0.0.42`, `leapmux agent open --ssh gpu-box --provider claude --wait`).
- **Worker selector:** Pass `--worker ssh:<target>` or use `ssh:<target>` as a positional Worker argument (`leapmux worker ping ssh:gpu-box`). Combining `--ssh` with any non-`ssh:` `--worker` (or with a different `ssh:` target) fails with exit code `2`.
- **Environment and context defaults:** Set `LEAPMUX_SSH=<target>` in your shell or save a default with `leapmux context use --ssh <target>` (`leapmux context clear --field ssh` clears it). An explicit `--worker` overrides an ambient SSH default.
- **Host-key trust in scripts:** Only `leapmux ssh connect`, `reconnect`, `test`, and `bridge` accept `--trust-host-key`. Before running general `--ssh <target>` commands non-interactively, verify and record the key once with `leapmux ssh trust <target> --yes`.
- **Zero-gateway CLI mode (remote Hub with no online SSH gateway):** Your local `leapmux` CLI runs OpenSSH and stores records in `<ConfigDir>/ssh-hosts.json` (`0600`). In this mode, `leapmux ssh connect` and `reconnect` force **Direct** transport under `--transport auto` and reject `--transport bridge` with exit `2`; run `leapmux ssh bridge <target>` to hold a foreground SSH bridge until `Ctrl+C`, and pass `--stop-worker` to `leapmux ssh disconnect`.
- **Standalone no-Hub mode:** When you invoke a command outside a tab with `--ssh <target>`, no `--hub`, no `--via-worker`, and **zero stored Hub credentials** on disk, LeapMux starts a temporary in-process local Hub (private IPC socket, no TCP port) and removes the ephemeral remote state (`~/.local/share/leapmux/ssh-worker/ephemeral/<run-id>/`) when the command exits. Supported standalone commands are `file` (except `open`/`set`), `git`, `worktree`, `tunnel`, `skill list`, `skill status`, `skill diff`, `skill install --dry-run`, `skill uninstall --dry-run`, `setup status`, `setup history`, `setup result`, `setup --dry-run`, `completion status`, `completion install --dry-run`, `completion uninstall --dry-run`, `worker list|get|info|ping`, Worker `rpc`, and `--wait` runs (`agent open --wait`, `terminal open --wait`). Commands that require a persistent Hub (`tree`, `workspace *`, `tab *`, `agent list`, `ssh *`, or `agent open` without `--wait`) refuse standalone mode. Setup and skill writes require a persistently registered Worker.
- **Inside a managed tab:** Commands inside a tab resolve `--ssh` only against SSH hosts that are already connected. Only `leapmux ssh list` and `leapmux ssh get` run inside a tab; every other `leapmux ssh` subcommand (including `test` and `config list`) is refused.

## Output, exit codes, and safety guards

- **Output formats:** Default text prints aligned tables (8-character IDs; `-w`/`--wide` shows full IDs, `--no-header` omits headers, `--fields` selects columns). Use `--json` (or `--format json`) for `{"data": ...}` / `{"error": {...}}` envelopes, `--format ndjson` for unwrapped JSON lines, `--format tsv` for tab-separated output, or `-q`/`--quiet` for bare IDs (do not combine `-q` with `--json`/`--format`).
- **Exit codes:**

| Exit | Error codes | Meaning |
| --- | --- | --- |
| `0` | — | Success (`events` also exits `0` on Ctrl-C). |
| `1` | `invalid_argument`, `conflict`, `internal`, `version_mismatch` | Request rejected by Hub/Worker or runtime error. |
| `2` | `usage` | Bad CLI syntax, missing/invalid argument before dialing. |
| `3` | `not_logged_in`, `permission_denied` | Missing credential or insufficient OAuth scope. |
| `4` | `not_found`, `ambiguous_target` | Target missing or matched multiple objects. |
| `5` | `self_target_refused`, `tab_busy_refused`, `agent_waiting` | Safety guard refused the action, or a pending prompt blocked `agent send --wait`. |
| `6` | `timeout` (or unmet wait) | Wait timed out, closed, or settled with an interrupted/failed outcome. |
| `7` | `worker_offline`, `unavailable` | Transient connectivity outage; safe to retry. |
| `8` | — | Local daemon is stopped (`leapmux daemon <mode> status`). |
| `130` | — | Interrupted by `SIGINT`. |

- **Safety guards:** Three guards prevent accidental data loss and print their override flag on refusal:
  - **Self-target** (`--allow-self`) — blocks closing or deleting the tab, tile, window, or workspace running the command.
  - **Busy tab** (`--allow-busy`) — blocks closing an active agent turn, running terminal process, or workspace with busy tabs or dirty worktrees.
  - **Last worktree tab** — requires an explicit choice when closing the last tab on a Git worktree or dirty branch. Use `--worktree keep|push|discard` where a single tab supports those choices.

Closing a parent checks its full subtree across Workers, including descendants
in other tiles. Use `--worktree keep` for a cascade. Use separate Git commands
for the checkouts you intend to push or remove. A committed close removes the
tabs from the layout. Worker teardown can still be pending and is reported
separately.

`workspace delete` retires all tabs the workspace owns at deletion time,
including arrivals after the safety check. The response reports pending Hub
retirement and pending or failed Worker teardown.

## Event-driven waits, schemas, and safe retries

### Agent waits and structured outputs

`agent wait` and `agent send --wait` subscribe directly to Worker state over the encrypted stream without polling:

```bash
# Run two agents in parallel, then wait until both settle
A=$(leapmux agent open --provider claude --message "Fix auth tests" -q)
B=$(leapmux agent open --provider codex --message "Update release notes" -q)
leapmux agent wait "$A" "$B" --timeout 30m

# Request a JSON Schema-validated reply with retry safety
leapmux agent send "$A" "Review the diff and report findings" \
  --wait \
  --output-schema review-schema.json \
  --schema-retries 3 \
  --request-id "review-$(date +%F)" \
  --timeout 15m
```

- **`agent wait` and `agent tree`:** `agent wait` accepts `--until idle|working|waiting_for_user|settled` (repeatable; default `settled`) and `--any` to return when the first listed agent matches. Calling `agent wait` on `self` fails with `usage`. Run `leapmux agent tree` to inspect parent-child agent and subagent hierarchies and find subagent IDs.
- **Created agent IDs with `--wait`:** `agent open --wait -q` and `agent fork --wait -q` print the created agent ID on stdout (in text mode, they print a short ID notice on stderr before waiting).
- **Turn correlation:** Providers that emit native turn IDs correlate `agent send --wait` replies directly to the submitted input; other providers correlate by turn boundaries. Unmet waits print current state and exit `6`.
- **JSON Schema (`--output-schema`):** Accepts a file path, inline JSON, or `-` (stdin) alongside `--wait`. If a reply fails validation, the CLI automatically asks the agent to fix the schema errors up to `--schema-retries` times (default `2`, max `10`).
- **Idempotent retries (`--request-id`):** Supported by `agent send`, `agent open`, `agent fork`, and `terminal run`. Repeating the same request ID with identical arguments returns the original result instead of duplicating work (and fails with `conflict` if arguments change). For a known agent's input, inspect status with `leapmux agent request-status <agent> <request-id>`. Use an absolute RFC 3339 timestamp with `--at` to preserve the scheduled time across retries.
- **Uncertain agent launch:** Run the receipt's `leapmux agent launch-status id:<attempt> --worker id:<worker>` command first. This looks up the original attempt even if a parent, anchor, or fork source has moved or closed. `unknown` means the Worker cannot confirm the result and the original request can still arrive. Use the receipt's retry command only for an unknown attempt with recoverable inputs. It keeps the original request ID, Worker, and placement, and checks the reconstructed request before sending. A launch that read stdin, a prompt file, or attachments may have a status-only receipt.
- **Launches in standalone no-Hub mode:** A command in standalone no-Hub mode starts a temporary Hub and closes it when the command exits. Its receipt names no command, because no later command reaches that Hub. An uncertain launch reports the attempted agent ID, and no later command can check or repeat that launch.
- **Forking agents (`agent fork`):** By default, `leapmux agent fork <agent>` performs a native conversation-history fork when the provider supports it, cloning both the provider session history and the Worker transcript so the forked tab preserves context and prompt cache. Pass `--fresh` to clone only provider, model, options, and working directory into a clean empty session without copying history.
- **Repo-local scratch files (`.leapmux/tmp`):** Store repository-local briefs, JSON schemas, and event checkpoints under `<git toplevel>/.leapmux/tmp/` (part of the `.leapmux/<category>` layout, with `.leapmux/conf` reserved for future repository settings). LeapMux adds `.leapmux/tmp/` to `.git/info/exclude` automatically on worktree creation, `--file` and `--output-schema` reads, checkpoints, and exports.
- **Answering prompts:** Inspect pending permissions, plans, questions, and forms with `leapmux agent requests` and respond with `agent approve`, `agent deny --message`, or `agent answer --option / --field`. An agent cannot answer its own prompts (`usage`).

### Terminal waits

`terminal wait` (also available as `--wait` on `terminal open` and `terminal run`) watches rendered terminal output and exit status without polling:

```bash
T=$(leapmux terminal open -q)
OFFSET=$(leapmux terminal read "$T" --json | jq -r .data.screen_end_offset)
leapmux terminal run "$T" 'make test; echo DONE'
leapmux terminal wait "$T" --regex '^DONE$' --timeout 15m
leapmux terminal wait "$T" --change --after-offset "$OFFSET" --timeout 30s
code=$(leapmux terminal wait "$T" --exit)
```

Use `--text` or `--regex` (RE2, anchored with `^`/`$` to avoid matching echoed commands), `--change` with `--after-offset` to eliminate read-then-wait races, or `--exit` to capture the exit code.

### Resumable event streams and UI notifications

- **`leapmux events`** merges Hub workspace/tab lifecycle events with live Worker agent and terminal events. Filter with `--kind` (`agent`, `terminal`, `workspace`, `tab`, or specific kinds like `agent.request`), scope with `--workspace` or `--tab`, take a one-shot view with `--snapshot`, or pass **`--checkpoint <file>`** to replay missed events after disconnects (the stream emits `stream.gap` if retained history expired and `stream.retired` when a closed tab finishes draining).
- **Notifying the user:** Push toasts with `leapmux notify "<title>" [--body <text|->] [--tab <tab>]` (an empty title fails with `usage` / exit `2`; titles over 256 bytes or bodies over 4,096 bytes fail with `invalid_argument`), jump windows to a tab with `leapmux tab reveal <tab>`, or display a live tab progress badge with `leapmux tab status set self "Running tests" --progress 40 --tone neutral|success|warning|error`.

## Inside a managed tab

To publish a report or file during an agent turn, use the scoped `leapmux artifact publish` command from the current agent tab. The [artifact guide](/docs/using/interactive-artifacts/#publish-from-the-agents-shell) shows a report and explains how to retry it. See the [artifact command reference](/docs/reference/commands/artifacts/) for flags and exact revision downloads.

Whenever remote control is enabled on a Worker, every spawned agent and terminal automatically receives these `LEAPMUX_CONTROL_*` environment variables (parent variables are stripped first so child tabs always target themselves):

| Variable | When present | Meaning |
| --- | --- | --- |
| `LEAPMUX_CONTROL_SOCK` | Always | Local IPC socket the CLI connects to. |
| `LEAPMUX_CONTROL_TOKEN` | Always | Per-process bearer token scoped to this user and tab. |
| `LEAPMUX_CONTROL_USER_ID` | Always | Authenticated user ID (informational). |
| `LEAPMUX_CONTROL_WORKER_ID` | Always | Host Worker (`self` for Workers; default for `--worker`). |
| `LEAPMUX_CONTROL_TAB_ID` | Non-Quake tabs | Tab ID (`self` for tabs, agents, and terminals). |
| `LEAPMUX_CONTROL_TAB_TYPE` | Non-Quake tabs | `agent` or `terminal`. |
| `LEAPMUX_CONTROL_TERMINAL_ID` | Terminals only | Terminal ID (sole ID inside a Quake panel). |
| `LEAPMUX_CONTROL_WORKING_DIR` | When known | Working directory at spawn (default for `--dir`). |
| `LEAPMUX_CONTROL_AGENT_PROVIDER` | Agents only | Agent provider (default for `--provider`). |
| `LEAPMUX_CONTROL_CLI` | When Worker bundles/links a CLI | Path to the Worker's matching `leapmux` executable. |

{{< callout type="info" >}}
Workers with remote control disabled omit these variables, and Linux `.AppImage` builds do not bundle a linked CLI binary for `LEAPMUX_CONTROL_CLI`. Inside any managed tab, `leapmux admin ...` is refused to prevent agents from performing Hub administration.
{{< /callout >}}

The Worker prepends its linked `leapmux`/`lmx` directory onto `PATH`, and newer `leapmux` binaries automatically hand off control commands to `$LEAPMUX_CONTROL_CLI` so commands match the Worker's protocol version. Local commands skip hand-off. These include `daemon`, `up`, `down`, `recover`, `commands`, `version`, bare `help`, `context`, `guide`, `auth list|use`, and the raw `completion <shell>` generator. Setup, completion management, and skill commands that target the local account also run locally. A Worker selector routes supported commands to that Worker. Set `LEAPMUX_NO_CONTROL_HANDOFF=1` to disable hand-off. Workspace and tile IDs resolve dynamically from `LEAPMUX_CONTROL_TAB_ID`, so moving a tab never breaks scripts.

## Worker connections, key pins, and tunnels

Each Worker dials out to your Hub over WebSocket and establishes end-to-end encrypted channels; the CLI and browser verify each Worker's identity using trust-on-first-use (TOFU) key pinning.

- **Managing CLI key pins.** Use `leapmux worker pins list`, `get <worker>`, and `remove <worker>`. The CLI refuses a changed key. Before removing an old pin, confirm that the CLI's `presented` SHA-256 digest matches `key_sha256` in the `worker initialized` record for the same `worker_id`. The next proved open records the key. [Managing Workers](/docs/admin/managing-workers/#tofu-key-pinning) explains how to compare the full public key in the browser.
- **Desktop app tunnels:** In **LeapMux Desktop**, right-click any online Worker you own in the left sidebar and choose **Add tunnel...** (or **Delete all desktop tunnels...**) to open a loopback **Port forwarding** rule (maps a local loopback port to a target host/port reachable from the Worker) or a local **SOCKS5** proxy (default `127.0.0.1:1080`, dialing destinations through the Worker). Desktop tunnels share the browser's trusted Worker key pin and stop immediately if the key changes.
- **CLI tunnels (distinct from an SSH bridge):** `leapmux tunnel` forwards your own TCP ports or pipes stdio through an already connected Worker's encrypted channel (whereas `leapmux ssh bridge` carries a remote Worker's Hub connection over OpenSSH). You can even use `leapmux tunnel connect` as an OpenSSH `ProxyCommand` to reach an SSH server on a Worker behind NAT:

```bash
# Forward local port 5432 to Postgres on a remote Worker
leapmux tunnel forward 5432:127.0.0.1:5432 --worker name:db-box

# Reach SSH on a Worker behind NAT via ProxyCommand
ssh -o ProxyCommand="leapmux tunnel connect %h:%p --worker name:build-box" user@127.0.0.1
```

{{< callout type="warning" >}}
`leapmux tunnel forward` listens on the machine that runs it. Inside an agent or terminal tab, that machine is the tab's Worker.

By default, the CLI opens tunnels through the tab's control socket. The tab's Worker carries those tunnels, and `tunnel forward` must bind to a loopback IP address. Each tunnel ends when its tab closes. The **Workers** section of the sidebar lists it under the Worker that it reaches, where **Stop...** ends it.

Pass `--hub <url>` to open a tunnel through a direct Hub connection. For a remote Hub, the CLI uses the credentials that `leapmux auth login --hub <url>` stores on the machine running the command.
{{< /callout >}}

## Direct unary RPC (`leapmux rpc`)

For low-level scripting, `leapmux rpc <procedure> [request-json|-]` invokes any unary Hub or Worker protobuf procedure directly using JSON input and output:

```bash
leapmux rpc leapmux.v1.WorkspaceService/ListTabs '{"workspace_ids":["'"$WS"'"]}'
leapmux rpc leapmux.v1.WorkerAgentService/ListAgents '{"tab_ids":["'"$A"'"]}' --worker self --json
```

Worker procedures require an explicit `--worker` flag, streaming procedures are unsupported (use `events`, `layout watch`, or `agent messages --follow`), and inside a managed tab only an allowlisted subset of Hub procedures is relayed (`leapmux rpc --help` lists them). `leapmux rpc` bypasses CLI safety guards while still enforcing Hub and Worker authorization.

## Related chapters

- [Control Command Reference](/docs/reference/commands/) — complete flag and subcommand reference by topic.
- [SSH Hosts](/docs/using/ssh-hosts/) — connect remote machines over SSH without pre-installing a Worker.
- [Agent Skills](/docs/using/agent-skills/) — curated multi-agent `SKILL.md` playbooks.
- [Managing Workers](/docs/admin/managing-workers/) — registering Workers and comparing public keys.
- [Security & Authentication](/docs/admin/security-and-auth/) — encryption, OAuth scopes, and TOFU trust model.
