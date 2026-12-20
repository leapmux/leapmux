---
title: "CLI Guide"
description: "Drive LeapMux from scripts, CI jobs, or coding agents: authenticate, select targets, wait for agents and terminals without polling, stream events, and open Worker tunnels."
type: docs
weight: 11
---

The `leapmux` CLI (also available as `lmx`) drives any running LeapMux instance from a shell, a CI pipeline, or another coding agent. It manages workspaces, tabs, layouts, coding agents, terminals, files, git worktrees, live events, and Worker TCP tunnels over the same end-to-end encrypted (E2EE) channels used by the web and desktop apps.

For every command's complete argument and flag table, see the **[Control Command Reference](/docs/reference/commands/)**. For Hub administration (`leapmux admin`), see [Admin CLI](/docs/admin/admin-cli/); for offline recovery (`leapmux recover`), see [Recovery](/docs/admin/recover/).

## Which automation tool should I use?

| Goal | Recommended tool | Why |
| --- | --- | --- |
| Run a quick action or inspect state | Standard `leapmux <group> <cmd>` | Short aliases, `--json`/`--quiet`, and automatic Hub or tab discovery. |
| Send a prompt and get a structured, retry-safe answer | `leapmux agent send --wait --output-schema --request-id` | Event-driven wait with automatic schema validation retries and idempotent deduplication. |
| Check parallel work | `leapmux worktree overlap`, `preview`, `verify` | [Check shared edits and verify an isolated candidate](/docs/recipes/parallel-agents/). |
| Run one remote process | `leapmux worker exec self -- uname -m` | Preserves separate byte streams and the child exit status. Use a new `--status-file` to distinguish transport errors. |
| Transfer files | `leapmux file put` or `leapmux file get` | Use an absolute Worker path and an exact destination. A directory needs `-r` and a new destination. |
| Run interactive commands and wait for output or exit | `leapmux terminal open/run/wait --regex\|--change\|--exit` | Zero-polling waits over live output streams with offset tracking (`--after-offset`). |
| Open or drive a page on a Worker | [`leapmux browser`](/docs/using/browser/#how-agents-use-a-browser-tab) | Read page snapshots, use element refs, and take screenshots. |
| React to activity across workspaces without missing events | `leapmux events --checkpoint <file>` | Unified Hub + Worker event stream with durable replay across disconnects. |
| Let coding agents orchestrate other agents automatically | [Agent Skills](/docs/using/agent-skills/) (`leapmux skill install --all`) | Curated playbooks for parallel delegation, cross-provider review, councils, and handoffs. |
| Call an advanced unary protobuf procedure directly | `leapmux rpc <service/method> [json]` | Direct JSON access to any Hub or Worker unary RPC (bypasses CLI safety guards). |

## Connecting and authenticating

The same CLI commands run both **outside LeapMux** (on your laptop or in CI) and **inside any Worker-spawned agent or terminal tab**:

1. **Hub resolution order:** `--hub <url|socket>` → tab local socket (`LEAPMUX_CONTROL_SOCK`) → `LEAPMUX_HUB` → saved context (`leapmux context use`) or default logged-in Hub (`leapmux auth use`) → auto-discovered local `solo`, `dev`, or standalone Hub socket, unless `LEAPMUX_CONTROL_CONFIG_DIR` or `LEAPMUX_CONTROL_STATE_DIR` is set.
2. **Sign in once outside a tab:**

```bash
# Browser PKCE login (opens a loopback callback on 127.0.0.1)
leapmux auth login --hub https://leapmux.example.com

# Headless, SSH, or Unix/named-pipe socket login
leapmux auth login --hub https://leapmux.example.com --device-code

# Narrow or administrative scopes (admin scopes and worker:setup require explicit requests)
leapmux auth login --hub https://leapmux.example.com --scope "file:read git:read"

# An API token that an administrator issued, read from standard input (for CI)
leapmux auth login --hub https://leapmux.example.com --with-token < token.txt
```

Pass `--device-name` to label the machine in [Connected Apps](/docs/using/accounts-and-apps/#connected-apps). Access tokens renew automatically for up to {{< duration absolute-cap >}} (with a sliding {{< duration refresh-token >}} refresh window); check status or sign out with `leapmux auth status`, `auth list`, `auth use`, `auth credentials`, and `auth logout`.

- **Solo mode over local IPC:** Commands talking to a local `solo` socket need no login. TCP connections require a normal login once the `solo` password is set.
- **Persistent defaults:** Save default `--hub`, `--worker`, `--ssh`, `--workspace`, and `--provider` outside a tab with `leapmux context use` (inspect with `context show`, reset with `context clear`). Run `leapmux doctor` to verify daemons, connectivity, credentials, OpenSSH availability, configured SSH hosts, and online Workers.
- **Credential storage:** Stored one file per Hub (`credentials/<scheme>_<host>.json`, mode `0600`) under the first matching location: `LEAPMUX_CONTROL_STATE_DIR`, `LEAPMUX_CONTROL_CONFIG_DIR`, `$XDG_STATE_HOME/leapmux/control`, `~/.local/state/leapmux/control` (Unix/macOS), or `%LOCALAPPDATA%\leapmux\state\control` (Windows). Set `LEAPMUX_CONTROL_CONFIG_DIR` (or `LEAPMUX_CONTROL_STATE_DIR`) in CI to isolate job credentials. Either variable also turns off the discovery of local Hubs, so pass `--hub` or set `LEAPMUX_HUB` with it.

## Command syntax, aliases, and completions

{{< tip-of-the-day >}}
Type shorter `leapmux` CLI commands with built-in aliases like `lmx`, `ag`, `term`, `ws`, `wt`, and `br`.
{{< /tip-of-the-day >}}

Every command uses `leapmux <group> <command> [args] [flags]`. Place values starting with `-` after `--`.

- **Canonical aliases:** `lmx`, `ag`, `term`, `ws`, `wt`, `wk`, `win`, `ev`, `notif`, `ctx`, `tun`, `pref`/`prefs`, `q`, `req`, `msg`, `skills`, `overview`/`ps`, `grep`/`find`, `fwd`/`nc`, `ls`, `rm`, `mv`, `cat`. Use full names or canonical aliases in scripts rather than ad-hoc prefixes.
- **Self-documentation:** Every command supports `--help`. Agents can inspect bundled guidance with `leapmux guide` and the machine-readable schema with `leapmux commands --json`.
- **Shell completion:** Run `leapmux completion <bash|zsh|fish|powershell|elvish|nushell>` for command, flag, and live target ID completion.

## Set up developer tools

{{< tip-of-the-day >}}
Run `leapmux setup` or use Preferences → Developer tools to install `leapmux`, completions, and Agent Skills.
{{< /tip-of-the-day >}}

The CLI and bundled Agent Skills already work inside LeapMux tabs. Open **Preferences → Developer tools** to use them in other terminals and coding agents.

- **Terminal** installs `leapmux` and `lmx` in `~/.local/bin` on macOS and Linux or `%LOCALAPPDATA%\LeapMux\bin` on Windows. It sets up PATH and completions for detected shells. Bash, Zsh, PowerShell, Nushell and Elvish use startup lines. Fish uses drop-in files.
- **Coding agents** installs the bundled skills in `~/.agents/skills` and detected agent folders such as `~/.claude/skills`.

Desktop lists this computer once, even when it also runs a Worker. A browser lists your Workers. To set up the computer running the browser, [install the standalone CLI](/docs/getting-started/installation/#standalone-binary) and run `leapmux setup`.

### In Preferences and Desktop

Desktop offers **Set up** and **Not now** once on a fresh account. **Set up** turns on the available capabilities that are still off. Choose **Details** to inspect the result. Use Preferences to change an existing installation.

{{< screenshot src="preferences-devtools" alt="Developer tools showing Terminal and Coding agents for Linux and Windows Workers" caption="Use the switches for setup and Fix for an enabled capability that needs attention." >}}

1. Turn on either switch for a single machine. With two or more eligible machines, **Turn on Terminal for all** and **Turn on Coding agents for all** enable only the machines where that switch is off.
2. Select a machine to see each command and its path. Choose **Show startup line** to inspect the shell configuration. If you removed the line, LeapMux leaves it out until you select **Add it back**, include it in a repair or use `--force`.
3. Choose **Fix** to repair one capability or **Fix all** to repair all available items. A number on **Fix** counts replacements. Confirm once to back up and replace those files.
4. Open **Changes** to copy the affected paths and backup paths. Turn a switch off to remove the managed files for that capability. LeapMux keeps edited skills and customized startup lines.

On Windows, LeapMux checks the recorded file identity and contents before removing an executable. If a running command must move aside, LeapMux checks it again during a later successful setup or startup. To replace an external copy, move it aside yourself and turn Terminal on again.

### From the CLI

Run `leapmux setup` on this computer (prints a short summary and asks to proceed unless `--yes` or `--dry-run` is passed), or inspect current state with `leapmux setup status`:

```sh
leapmux setup status
leapmux setup --dry-run
leapmux setup --yes
leapmux setup terminal --off --yes
```

Pass `terminal` or `agents` to target a single capability, and `--force` to replace a conflicting CLI link or locally edited skill (LeapMux saves a timestamped backup first). For a raw completion script without editing shell startup files, run `leapmux completion <bash|zsh|fish|powershell|elvish|nushell>`. [Developer tools command reference](/docs/reference/commands/devtools/)

To configure remote Workers, sign in to their Hub as the Worker owner and request `worker:setup` explicitly (add `file:read` if you also want `leapmux skill diff`). A new login replaces the credential’s previous scopes, so include any other permissions you need:

```sh
leapmux auth login --hub https://hub.example.com --scope "worker:setup"
leapmux setup --hub https://hub.example.com --worker name:build-box --worker name:studio --yes
leapmux setup --hub https://hub.example.com --all-workers --yes
```

The CLI summarizes changes and backups for each destination. Use `--json` for individual `paths` and `backup_path` values. If a connection drops, check `leapmux setup status` on the same destination before deciding what still needs to change. Status also shows the backup folder.

## Selecting targets

{{< tip-of-the-day >}}
Target tabs by 4-char ID prefix, `self`, `parent`, or `children`, and pass `--child` to nest newly opened tabs.
{{< /tip-of-the-day >}}

Commands accept targets (`<agent>`, `<terminal>`, `<tab>`, `<workspace>`, `<worker>`) in several forms:

| Selector | Example | Matches |
| --- | --- | --- |
| Full ID or unique prefix (4+ chars) | `87a1` | Exact ID match (checked first) or single matching prefix. |
| `id:<id>` | `id:87a1`, `id:self` | Exact ID (any length) or unique ID prefix (4+ chars), never matching titles or names. |
| `title:<title>` / `name:<name>` | `"title:Release"`, `name:build-box` | Exact tab or workspace title, or exact Worker name. |
| `ssh:<target>` | `ssh:gpu-box`, `ssh:alice@10.0.0.42:2222` | Remote SSH host resolved to its managed Worker (bootstraps automatically when needed). |
| Bare title or Worker name | `reviewer` | Case-insensitive match across tab/workspace titles and Worker names. |
| `self` | `self` | The calling tab, tile, workspace, or Worker inside a managed tab. |
| `parent` / `children` | `parent`, `children` | Inside an agent tab: the spawning parent agent (`parent`) or all direct child agents (`children`) — both provider subagents and agents opened or forked by this tab (`spawned_by_agent_id`) — on `agent wait`, `agent requests`, `agent interrupt`, `agent restart`, and `agent close`. |

Read-only commands default to `self` inside a tab; mutating commands require an explicit target. Tab-opening commands (`agent open`, `terminal open`, `file open`) default `--workspace`, `--tile`, `--worker`, and `--dir` to the calling tab's context. Pass `--workspace <ws>` to narrow ambiguous tab lookups.

New tabs and forks open at the top level by default. Inside a managed tab, pass
`--child` with `agent open`, `agent fork`, `terminal open`, or `file open` to use that tab as the parent. Pass `--parent id:<tab>` to choose a
parent explicitly, including from an external shell. The parent supplies the default workspace (you can choose another Worker or directory for the child). LeapMux uses the calling or fork
source tile in that workspace when available, then the parent's tile. An
explicit workspace, tile, or relative anchor must be in the parent's workspace. `--top-level` conflicts with either child flag.
Use `leapmux tab set-parent <tab> <parent>` to attach an open tab, or
`leapmux tab set-parent <tab> --top-level` to detach it. Workspace `tree` shows these links; agent lineage selectors continue to follow the agent's execution history.

Use `leapmux agent restart 87a19d5f 54cba291` to replace two processes in place. Supply one or more explicit selectors. Both targets must own independent processes. A `children` selection containing a provider-managed subagent fails before any restart. Hermes uses the shared gateway review in the app.

## Targeting remote SSH hosts

Worker-scoped control commands can target a reachable Linux (`amd64`/`arm64`) or Apple Silicon macOS (`arm64`) machine over SSH without pre-installing LeapMux on that machine. See [SSH Hosts](/docs/using/ssh-hosts/) for UI setup, architecture, provisioning, and host-key verification.

- **Global flag:** Pass `--ssh <target>` to a Worker-scoped command (`leapmux file list /srv/app --ssh gpu-box`, `leapmux git status --dir /srv/app --ssh alice@10.0.0.42`, `leapmux agent open --ssh gpu-box --provider claude --wait`).
- **Worker selector:** Pass `--worker ssh:<target>` or use `ssh:<target>` as a positional Worker argument (`leapmux worker ping ssh:gpu-box`). Combining `--ssh` with any non-`ssh:` `--worker` (or with a different `ssh:` target) fails with exit code `2`.
- **Environment and context defaults:** Set `LEAPMUX_SSH=<target>` in your shell or save a default with `leapmux context use --ssh <target>` (`leapmux context clear --field ssh` clears it). An explicit `--worker` overrides an ambient SSH default.
- **Host-key trust in scripts:** Only `leapmux ssh connect`, `reconnect`, `test`, and `bridge` accept `--trust-host-key`. Before running general `--ssh <target>` commands non-interactively, verify and record the key once with `leapmux ssh trust <target> --yes`.

How `--ssh <target>` executes depends on your environment:

| Execution mode | Trigger condition | Where `ssh` runs | Saved state | Transport & command scope |
| --- | --- | --- | --- | --- |
| **Gateway Worker** | Hub has an online SSH-capable Worker (`--via-worker` selects one if several are online) | Gateway Worker | Gateway `worker.db` | Auto uses SSH bridge; supports all Worker-scoped and `leapmux ssh` commands |
| **Zero-gateway CLI** | Remote Hub has no online SSH gateway | Local `leapmux` CLI | `<ConfigDir>/ssh-hosts.json` (`0600`) | `ssh connect`/`reconnect` force **Direct** under `--transport auto` and reject `--transport bridge` (exit `2`); run `leapmux ssh bridge <target>` for a foreground bridge; pass `--stop-worker` to `ssh disconnect` |
| **Standalone no-Hub** | Outside a tab with `--ssh <target>`, no `--hub`, no `--via-worker`, and zero stored Hub credentials | Local `leapmux` CLI (starts a temporary private local Hub) | Ephemeral remote dir (`~/.local/share/leapmux/ssh-worker/ephemeral/<run-id>/`, deleted on exit) | Supports `file` (except `open`/`set`), `git`, `worktree` (except saved integrations), `worker exec`, `tunnel`, read-only/dry-run `skill` commands, `worker list\|get\|info\|ping`, Worker `rpc`, and `--wait` launches (`agent open --wait`, `terminal open --wait`). The CLI refuses Hub-persistent commands (`tree`, `workspace *`, `tab *`, `agent list`, `ssh *`, `agent open` without `--wait`, and `setup`/skill writes) |
| **Inside a managed tab** | `LEAPMUX_CONTROL_SOCK` is set | Existing gateway Worker | Existing Hub/gateway state | Resolves `--ssh` only against already-connected SSH hosts; only `leapmux ssh list` and `leapmux ssh get` run, and the CLI refuses every other `leapmux ssh` subcommand (including `test` and `config list`) |

For GitHub.com pull request and check details in `leapmux worktree inspect --verbose`, set `LEAPMUX_WORKTREE_GH_CONFIG_DIR` on the Worker to an absolute GitHub CLI profile directory that you authorize for these lookups. The Worker ignores ambient GitHub token variables. Without a profile, the lookup uses an empty configuration.

## Verify the same inputs remotely

Set `SOURCE_WORKER` to the ID of the Worker that created the snapshot, `SNAP` to the snapshot ID, and `EXECUTION_WORKER` to the destination Worker ID. The source owns the snapshot and run records. A tab on the source Worker can supply the source implicitly. Snapshots normally expire after 24 hours.

Review the complete manifest before authorizing transfer to a trusted machine. A dry run sends no candidate bytes. The command runs with the execution account's permissions.

```sh
leapmux worktree status --worker "id:$SOURCE_WORKER" "$SNAP" --files
leapmux worktree verify --worker "id:$SOURCE_WORKER" --snapshot "$SNAP" \
  --on "id:$EXECUTION_WORKER" --dry-run -- task lint-backend
leapmux worktree verify --worker "id:$SOURCE_WORKER" --snapshot "$SNAP" \
  --on "id:$EXECUTION_WORKER" --allow-transfer -- task lint-backend
```

The CLI relays the same candidate to each target in chunks of up to 64 KiB. Both the pack and the total file contents must fit within 2 GiB each. Each target must accept its start request within 15 minutes of reservation. All targets must finish preparation before the first command starts. Keep the CLI connected until submission finishes, even with `--detach`.

A large pack can miss that deadline on a high-latency link. For example, a 1 GiB pack takes at least 16,384 reads and 16,384 writes per target. At 30 ms per round trip that takes more than 16 minutes, even before checkout. Increasing `--timeout` only extends the command's execution time.

Ctrl-C detaches from a verification run. Set `RUN` to the recorded run ID. Use the same source Worker to resume watching or to cancel the run.

```sh
leapmux worktree status --worker "id:$SOURCE_WORKER" "$RUN" --follow
leapmux worktree cancel --worker "id:$SOURCE_WORKER" "$RUN"
```

Check target outcomes and freshness separately. A lost response does not establish that a command failed to start. Repeating the same `--request-id` and inputs retrieves an existing run without starting or resuming dispatch. A `reserved` result confirms the source saved the run. It does not confirm launch. If submission stopped, check every target and cancel the reservation before using a new ID. Investigate unknown results before trying again.

### Interpret cleanup and remote exit status

On Unix, `cleanup=complete` covers removal of the disposable checkout and cleanup of the command and its observed descendants. A child that detaches and closes both output streams between observations can keep running. Avoid commands that start daemons. If cleanup is `unconfirmed`, inspect the execution Worker. LeapMux refuses to forget a run while process exit remains unconfirmed.

For `worker exec`, the child exit code describes the invoked command. The raw streams preserve the program's bytes. Use `--status-file` with a fresh path to separate a child exit from a transport failure. If a tab or relay loses the start reply while the shared connection survives, the Worker requests termination after 60 seconds without activity.

### Transfer limits

`file put` and `file get` accept a single file or a directory archive of up to 2 GiB. A directory can contain at most 100,000 entries, and archive headers count toward the size limit. Both endpoints need staging space. A dry run can read and stage the entire source, including stdin. If the final acknowledgement is lost, inspect the exact destination before retrying. With `--overwrite`, the final check requires a regular file if the destination exists. A concurrent replacement after that check can itself be replaced. LeapMux never follows that link.

## Output, exit codes, and safety guards

{{< tip-of-the-day >}}
In CLI scripts, pass `-q` for bare IDs or `--json` for structured output; exit code `5` signals a safety guard and `7` a retryable outage.
{{< /tip-of-the-day >}}

- **Output formats:** Default text prints aligned tables (8-character IDs; `-w`/`--wide` shows full IDs, `--no-header` omits headers, `--fields` selects columns). Use `--json` (or `--format json`) for `{"data": ...}` / `{"error": {...}}` envelopes, `--format ndjson` for unwrapped JSON lines, `--format tsv` for tab-separated output, or `-q`/`--quiet` for bare IDs (do not combine `-q` with `--json`/`--format`).
- **Exit codes:**

| Exit | Error codes | Meaning |
| --- | --- | --- |
| `0` | — | Success (`events` also exits `0` on Ctrl-C). |
| `1` | `invalid_argument`, `conflict`, `internal`, `version_mismatch` | Request rejected by Hub/Worker or runtime error. |
| `2` | `usage` | Bad CLI syntax, missing/invalid argument before dialing. |
| `3` | `not_logged_in`, `permission_denied` | Missing credential or insufficient OAuth scope. |
| `4` | `not_found`, `ambiguous_target` | Target missing or matched multiple objects. |
| `5` | `self_target_refused`, `tab_busy_refused`, `agent_waiting`, `browser_refused` | Safety guard refused the action, or a pending prompt blocked `agent send --wait`. For `browser_refused`, the Worker refused a `leapmux browser` command, and the message gives the reason (see [Browser Tabs](/docs/using/browser/)). |
| `6` | `timeout` (or unmet wait) | Wait timed out, closed, or settled with an interrupted/failed outcome. |
| `7` | `worker_offline`, `unavailable` | Transient connectivity outage; safe to retry. A `leapmux browser` command also exits `7` while the Worker downloads its browser, and when the Worker cannot run one. The message gives the reason. |
| `8` | — | Local daemon is stopped (`leapmux daemon <mode> status`). |
| `130` | — | Interrupted by `SIGINT`. |

- **Safety guards:** Three guards prevent accidental data loss and print their override flag on refusal:
  - **Self-target** (`--allow-self`) — blocks closing or deleting the tab, tile, window, or workspace running the command.
  - **Busy tab** (`--allow-busy`) — blocks closing an active agent turn, running terminal process, or workspace with busy tabs or dirty worktrees.
  - **Last worktree tab** — requires an explicit choice when closing the last tab on a Git worktree or dirty branch. Use `--worktree keep|push|discard` where a single tab supports those choices.

For `agent restart`, use `--allow-busy` only to authorize interrupting work, including subagents and pending prompts. Restarting the caller also requires `--allow-self`. The caller goes last and may exit before it receives the result.

The CLI checks every target first and stops at the first execution failure. An earlier success stands. Check the reported completed, failed and unattempted IDs before making another request. If a reply is lost, inspect the tab before trying again. A successful result can include `identity_pending` when the next message must verify the session, and `paused_child_ids` for queues that still need review before Resume.

Closing a parent checks its full subtree across Workers, including descendants
in other tiles. Use `--worktree keep` for a cascade. Use separate Git commands
for the checkouts you intend to push or remove. A committed close removes the
tabs from the layout. Worker teardown can still be pending and is reported
separately.

`workspace delete` retires all tabs the workspace owns at deletion time,
including arrivals after the safety check. The response reports pending Hub
retirement and pending or failed Worker teardown.

## Event-driven waits, schemas, and safe retries

{{< tip-of-the-day >}}
Pass `--request-id` on `agent send`, `open`, `fork`, or `terminal run` to make retries idempotent.
{{< /tip-of-the-day >}}

### Agent waits and structured outputs

`agent wait` and `agent send --wait` subscribe directly to Worker state over the encrypted stream without polling:

```bash
# Run two agents in parallel and wait for either to finish or ask for input
A=$(leapmux agent open --provider claude --message "Fix auth tests" -q)
B=$(leapmux agent open --provider codex --message "Update release notes" -q)
leapmux agent wait "$A" "$B" --any --timeout 30m --json

# After handling requests and finishing both tasks, request a validated reply
leapmux agent send "$A" "Review the diff and report findings" \
  --wait \
  --output-schema review-schema.json \
  --schema-retries 3 \
  --request-id "review-$(date +%F)" \
  --timeout 15m
```

- **Wait conditions.** By default, `agent wait` accepts `settled` or `request`. An explicit `--until` replaces both defaults. Repeat it to accept alternatives. Use `--until settled` for `idle` or `waiting_for_user`, or select one activity state with `--until idle`, `--until working`, or `--until waiting_for_user`. Use `--until request` for requests alone.
- **Wait results.** Use `--any` to return on the first match. For each row with `reached: true`, check `reason` first. A ready request takes precedence over activity in the same snapshot. The agent can still be working or already idle. With `--json`, `requests` includes each handle (`id`), `kind`, and `blocking` flag. Inspect `leapmux agent requests <agent>` before answering. An unanswered request matches again.
- **Targets.** Calling `agent wait` on `self` fails with `usage`. Run `leapmux agent tree` to inspect parent-child agent and subagent hierarchies and find subagent IDs.
- **Created agent IDs with `--wait`:** `agent open --wait -q` and `agent fork --wait -q` print the created agent ID on stdout (in text mode, they print a short ID notice on stderr before waiting).
- **Turn correlation:** Providers that emit native turn IDs correlate `agent send --wait` replies directly to the submitted input; other providers correlate by turn boundaries. Unmet waits print current state and exit `6`.
- **JSON Schema (`--output-schema`):** Accepts a file path, inline JSON, or `-` (stdin) alongside `--wait`. If a reply fails validation, the CLI automatically asks the agent to fix the schema errors up to `--schema-retries` times (default `2`, max `10`).
- **Idempotent retries (`--request-id`):** Supported by `agent send`, `agent open`, `agent fork`, and `terminal run`. Repeating the same request ID with identical arguments returns the original result instead of duplicating work (and fails with `conflict` if arguments change). For a known agent's input, inspect status with `leapmux agent request-status <agent> <request-id>`. Use an absolute RFC 3339 timestamp with `--at` to preserve the scheduled time across retries.
- **Uncertain agent launch:** Run the receipt's `leapmux agent launch-status id:<attempt> --worker id:<worker>` command first. This looks up the original attempt even if a parent, anchor, or fork source has moved or closed. `unknown` means the Worker cannot confirm the result and the original request can still arrive. Use the receipt's retry command only for an unknown attempt with recoverable inputs. It keeps the original request ID, Worker, and placement, and checks the reconstructed request before sending. A launch that read stdin, a prompt file, or attachments may have a status-only receipt.
- **Launches in standalone no-Hub mode:** A command in standalone no-Hub mode starts a temporary Hub and closes it when the command exits. Its receipt gives no command, because no later command reaches that Hub. An uncertain launch reports the attempted agent ID, and no later command can check or repeat that launch.
- **Forking agents (`agent fork`):** By default, `leapmux agent fork <agent>` performs a native conversation-history fork when the provider supports it, cloning both the provider session history and the Worker transcript so the forked tab preserves context and prompt cache. Pass `--fresh` to clone only provider, model, options, and working directory into a clean empty session without copying history.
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

{{< tip-of-the-day >}}
Send toast alerts with `leapmux notify` or show a live progress badge on any tab with `leapmux tab status set`.
{{< /tip-of-the-day >}}

- **`leapmux events`** merges Hub workspace/tab lifecycle events with live Worker agent and terminal events. Filter with `--kind` (`agent`, `terminal`, `workspace`, `tab`, or specific kinds like `agent.request`), scope with `--workspace` or `--tab`, take a one-shot view with `--snapshot`, or pass **`--checkpoint <file>`** to replay missed events after disconnects (the stream emits `stream.gap` if retained history expired and `stream.retired` when a closed tab finishes draining).
- **Notifying the user:** Push toasts with `leapmux notify "<title>" [--body <text|->] [--tab <tab>]` (an empty title fails with `usage` / exit `2`; titles over 256 bytes or bodies over 4,096 bytes fail with `invalid_argument`), jump windows to a tab with `leapmux tab reveal <tab>`, or display a live tab progress badge with `leapmux tab status set self "Running tests" --progress 40 --tone neutral|success|warning|error`.

## Inside a managed tab

{{< tip-of-the-day >}}
Write per-repo scratch files to `"${LEAPMUX_DIR:?}/tmp"` so Git ignores them and `/tmp` stays clean.
{{< /tip-of-the-day >}}

To publish a report or file during an agent turn, use the scoped `leapmux artifact publish` command from the current agent tab. The [artifact guide](/docs/using/interactive-artifacts/#publish-from-an-agent-or-workspace-terminal-shell) shows a report and explains how to retry it. See the [artifact command reference](/docs/reference/commands/artifacts/) for flags and exact revision downloads.

Whenever remote control is enabled on a Worker, every spawned agent and terminal automatically receives these `LEAPMUX_CONTROL_*` environment variables (parent variables are stripped first so child tabs always target themselves):

| Variable | When present | Meaning |
| --- | --- | --- |
| `LEAPMUX_CONTROL_SOCK` | Always | Local IPC socket the CLI connects to. |
| `LEAPMUX_CONTROL_TOKEN` | Always | Per-process bearer token scoped to this user and tab. |
| `LEAPMUX_CONTROL_USER_ID` | Always | Authenticated user ID (informational). |
| `LEAPMUX_CONTROL_WORKER_ID` | Always | Host Worker (`self` for Workers; default for `--worker`). |
| `LEAPMUX_CONTROL_TAB_ID` | Non-Quake tabs | Tab ID (`self` for tabs, agents, and terminals). |
| `LEAPMUX_CONTROL_TAB_TYPE` | Non-Quake tabs | `agent` or `terminal`. |
| `LEAPMUX_CONTROL_TERMINAL_ID` | Terminals only | Terminal ID (sole ID inside a Quake terminal). |
| `LEAPMUX_CONTROL_WORKING_DIR` | When known | Working directory at spawn (default for `--dir`). |
| `LEAPMUX_CONTROL_AGENT_PROVIDER` | Agents only | Agent provider (default for `--provider`). |
| `LEAPMUX_CONTROL_CLI` | When Worker bundles/links a CLI | Path to the Worker's matching `leapmux` executable. |

{{< callout type="info" >}}
Workers with remote control disabled omit these variables, and Linux `.AppImage` builds do not bundle a linked CLI binary for `LEAPMUX_CONTROL_CLI`. Inside any managed tab, the CLI refuses `leapmux admin ...` to prevent agents from performing Hub administration.
{{< /callout >}}

Every spawned agent and terminal also receives `LEAPMUX_DIR`, whether remote control is on or off. [Repository-local files](#repository-local-files) explains what it holds.

The Worker prepends its linked `leapmux`/`lmx` directory onto `PATH`, and newer `leapmux` binaries automatically hand off control commands to `$LEAPMUX_CONTROL_CLI` so commands match the Worker's protocol version. Local commands skip handoff. These include `daemon`, `up`, `down`, `recover`, `commands`, `version`, bare `help`, `context`, `guide`, `auth list|use`, and the raw `completion <shell>` generator. Setup and skill commands that target the local account also run locally. A Worker selector routes supported commands to that Worker. Set `LEAPMUX_NO_CONTROL_HANDOFF=1` to disable handoff. Workspace and tile IDs resolve dynamically from `LEAPMUX_CONTROL_TAB_ID`, so moving a tab never breaks scripts.

### Repository-local files

`LEAPMUX_DIR` holds the tab's `.leapmux` directory: at the Git toplevel, or in the working directory outside a repository. A linked worktree has its own. Like the `LEAPMUX_CONTROL_*` variables, `LEAPMUX_DIR` never passes from a parent tab to a child.

The directory keeps files that belong with the repository but not in its commits:

| Directory | Holds | Excluded from Git |
| --- | --- | --- |
| `plans` | LeapMux's copy of each agent's plan | Yes |
| `uploads` | Attachments that LeapMux writes to disk for an agent | Yes |
| `ledgers` | Working notes that agents keep across a long task | Yes |
| `tmp` | Briefs, JSON schemas, event checkpoints, and other scratch files | Yes |
| `conf` | Reserved for repository settings that a team commits | No |

LeapMux adds `.leapmux/plans/`, `.leapmux/ledgers/`, `.leapmux/uploads/`, and `.leapmux/tmp/` to `.git/info/exclude` when it starts an agent or a terminal in a Git repository, and when it creates a worktree. The CLI adds them when it reads or writes a file under one of them, also in a shell outside LeapMux.

Write a scratch file under `tmp`, then pass its path:

```bash
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat <<'EOF' > "$LEAPMUX_DIR/tmp/brief.md"
Review the changes in src/auth and list each risk.
EOF
A=$(leapmux agent open --provider claude --file "$LEAPMUX_DIR/tmp/brief.md" -q)
```

- **Empty variable:** `${LEAPMUX_DIR:?}` stops the command when the variable is unset or empty. Without it, `"$LEAPMUX_DIR/tmp"` becomes `/tmp`, which every process on the machine shares.
- **Outside LeapMux:** in another shell or a CI job, run `export LEAPMUX_DIR="$(git rev-parse --show-toplevel)/.leapmux"` first.
- **Paths for another agent:** give the expanded path, never `$LEAPMUX_DIR`, because an agent in another worktree has its own. A `--file` argument is safe, because the CLI reads the file in your shell.

## Worker connections, key pins, and tunnels

{{< tip-of-the-day >}}
Reach SSH on a Worker behind NAT using `ssh -o ProxyCommand="leapmux tunnel connect %h:%p --worker <w>"`.
{{< /tip-of-the-day >}}

Each Worker dials out to your Hub over WebSocket and establishes end-to-end encrypted channels; the CLI and browser verify each Worker's identity using trust-on-first-use (TOFU) key pinning.

- **Managing CLI key pins.** Use `leapmux worker pins list`, `get <worker>`, and `remove <worker>`. The CLI refuses a changed key. Before removing an old pin, confirm that the CLI's `presented` SHA-256 digest matches `key_sha256` in the `worker initialized` record for the same `worker_id`. The next proved open records the key. [Managing Workers](/docs/admin/managing-workers/#tofu-key-pinning) explains how to compare the full public key in the browser.
- **Desktop app tunnels:** In **LeapMux Desktop**, right-click any online Worker you own in the left sidebar and choose **Add tunnel...** (or **Delete all desktop tunnels...**) to open a loopback **Port forwarding** rule (maps a local loopback port to a target host/port reachable from the Worker) or a local **SOCKS5** proxy (default `127.0.0.1:1080`, dialing destinations through the Worker). Desktop tunnels share the browser's trusted Worker key pin and stop immediately if the key changes.
- **CLI tunnels (distinct from an SSH bridge):** `leapmux tunnel` forwards your own TCP ports or pipes stdio through an already connected Worker's encrypted channel (whereas `leapmux ssh bridge` carries a remote Worker's Hub connection over OpenSSH). You can even use `leapmux tunnel connect` as an OpenSSH `ProxyCommand` to reach an SSH server on a Worker behind NAT.

{{< callout type="warning" >}}
`leapmux tunnel forward` listens on the machine that runs it. Running it inside an agent or terminal tab binds the port on the tab's Worker rather than your laptop.

By default, the CLI opens tunnels through the tab's control socket. The tab's Worker carries those tunnels, and `tunnel forward` must bind to a loopback IP address. Each tunnel ends when its tab closes. The **Workers** section of the sidebar lists it under the Worker that it reaches, where **Stop...** ends it.

Pass `--hub <url>` (or run the command from your local shell) to open a tunnel through a direct Hub connection. For a remote Hub, the CLI uses the credentials that `leapmux auth login --hub <url>` stores on the machine running the command.
{{< /callout >}}

```bash
# Forward local port 5432 to Postgres on a remote Worker (run on your laptop)
leapmux tunnel forward 5432:127.0.0.1:5432 --worker name:db-box

# Reach SSH on a Worker behind NAT via ProxyCommand
ssh -o ProxyCommand="leapmux tunnel connect %h:%p --worker name:build-box" user@127.0.0.1
```

## Direct unary RPC (`leapmux rpc`)

For low-level scripting, `leapmux rpc <procedure> [request-json|-]` invokes any unary Hub or Worker protobuf procedure directly using JSON input and output:

```bash
leapmux rpc leapmux.v1.WorkspaceService/ListTabs '{"workspace_ids":["'"$WS"'"]}'
leapmux rpc leapmux.v1.WorkerAgentService/ListAgents '{"tab_ids":["'"$A"'"]}' --worker self --json
```

Worker procedures require an explicit `--worker` flag, the CLI refuses streaming procedures (use `events`, `layout watch`, or `agent messages --follow`), and inside a managed tab the tab socket relays only an allowlisted subset of Hub procedures (`leapmux rpc --help` lists them). `leapmux rpc` bypasses CLI safety guards while still enforcing Hub and Worker authorization.

## Related chapters

- [Control Command Reference](/docs/reference/commands/) — complete flag and subcommand reference by topic.
- [SSH Hosts](/docs/using/ssh-hosts/) — connect remote machines over SSH without pre-installing a Worker.
- [Agent Skills](/docs/using/agent-skills/) — curated multi-agent `SKILL.md` playbooks.
- [Managing Workers](/docs/admin/managing-workers/) — registering Workers and comparing public keys.
- [Security & Authentication](/docs/admin/security-and-auth/) — encryption, OAuth scopes, and TOFU trust model.
