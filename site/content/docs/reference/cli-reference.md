---
title: "CLI Reference"
description: "Quick-lookup reference for the leapmux (lmx) CLI: command trees, daemon modes and flags, Hub resolution order, offline recovery, developer tools setup, and environment variables."
type: docs
weight: 1
---

Quick-lookup reference for `leapmux` (short alias `lmx`): command trees, daemon lifecycle (`up`, `down`, `daemon <solo|hub|worker|dev>`), Hub resolution order, `version`, `recover`, `commands`, developer tools, environment variables, and file locations.

For task guides, see [Running LeapMux](/docs/admin/running-leapmux/), [Starting and Stopping](/docs/admin/starting-and-stopping/), [Configuration Reference](/docs/admin/configuration-reference/), [Recovery](/docs/admin/recover/), and [CLI Guide](/docs/using/cli-guide/).

## Command trees

`leapmux` ships as one binary with four command trees:

| Tree | Purpose | Runs on | Auth | Reference |
|---|---|---|---|---|
| `up`, `down`, `daemon <solo\|hub\|worker\|dev>` | Manage local OS services or foreground daemons | Host | None (`worker register` takes a key) | [Starting and Stopping](/docs/admin/starting-and-stopping/) |
| Control (`agent`, `terminal`, `workspace`, `file`, `git`, …) | Drive a Hub and Workers over RPC | Any machine, scripts, or tabs | `auth login`, solo IPC, or tab token | [Control Command Reference](/docs/reference/commands/) |
| `admin` | Online Hub admin (users, sessions, settings, apps, Workers) | External shell (refuses in tab) | Admin login + step-up | [Admin CLI](/docs/admin/admin-cli/) |
| `recover` | Offline recovery (admin, passwords, keys, DB) | Hub host (no running Hub required) | Local Hub data dir + config | [Recovery](/docs/admin/recover/) |

### Disambiguating Worker deregistration commands

| Command | Target | Where to run | Effect |
|---|---|---|---|
| `leapmux daemon worker deregister` | Local Worker in `--data-dir` | Worker host, **stopped** | Deletes Worker on Hub and removes `credentials.json` (keeps `worker.db`) |
| `leapmux worker deregister <worker>` | Your own Worker | Anywhere with user login | Deletes Worker record on Hub over RPC |
| `leapmux admin worker deregister <worker>` | Any user's Worker | External shell, **admin** login | Deletes Worker record on Hub over RPC |

## Hub resolution order

Control commands and `leapmux admin` resolve the Hub in this order:

| Priority | Source | Notes |
|---|---|---|
| 1 | `--hub <url>` | Always wins, even inside a tab. |
| 2 | `LEAPMUX_CONTROL_SOCK` | Worker-injected local inter-process communication (IPC) socket inside a tab (with `LEAPMUX_CONTROL_TOKEN`). |
| 3 | `LEAPMUX_HUB` | Environment variable for external shells and scripts. |
| 4 | `context.json` | Default set via `leapmux context use --hub <url>` or `leapmux auth use <url>`. |
| 5 | Stored credential default | Used when only one stored credential exists. |
| 6 | Local auto-discovery | Live local `solo`, `dev`, or standalone `hub` IPC socket (checked in that order) when no credential file exists. The CLI selects the data directory of each mode as `leapmux daemon <mode> status` does without flags: from the default config file of the mode, its environment variables, and its defaults. Setting `LEAPMUX_CONTROL_CONFIG_DIR` or `LEAPMUX_CONTROL_STATE_DIR` turns it off. |

## Top-level command groups and global flags

Run `leapmux --help` or `leapmux help <command>` for live usage. Unambiguous command prefixes work interactively, though scripts should use full names or documented aliases (`ag`, `term`, `ws`, `ls`, `rm`, `mv`).

| Group | Commands | Reference |
|---|---|---|
| Daily Work | `tree`, `workspace`, `section`, `tab`, `agent`, `artifact`, `terminal`, `browser`, `events`, `notify`, `notification`, `usage` | [Workspaces & Tabs](/docs/reference/commands/workspaces-and-tabs/), [Agents](/docs/reference/commands/agents/), [Artifacts](/docs/reference/commands/artifacts/), [Terminals](/docs/reference/commands/terminals/), [Browser](/docs/reference/commands/browser/), [Usage](/docs/reference/commands/usage/) |
| Files & Git | `file`, `git`, `worktree` | [Git & Files](/docs/reference/commands/git-and-files/) |
| Layout & Windows | `tile`, `window`, `layout` | [Layout & Windows](/docs/reference/commands/layout-and-windows/) |
| Fleet & Auth | `whoami`, `doctor`, `auth`, `context`, `settings`, `worker`, `ssh`, `tunnel` | [Auth & Session](/docs/reference/commands/auth-and-session/), [Workers & Events](/docs/reference/commands/workers-and-events/) |
| Admin & Recovery | `admin`, `rpc`, `recover` | [Admin](/docs/reference/commands/admin/), [Recovery](/docs/admin/recover/) |
| Developer tools | `setup`, `completion`, `skill` | [Developer tools commands](/docs/reference/commands/devtools/) |
| Meta | `guide`, `version`, `commands`, `help` | [CLI Guide](/docs/using/cli-guide/) |
| Local Daemon | `daemon`, `up` (`daemon solo start`), `down` (`daemon solo stop`) | [Mode commands](#mode-commands) |

**Global flags** (control commands; see [CLI Guide](/docs/using/cli-guide/) for output schemas):

| Flag | Default | Meaning |
|---|---|---|
| `--hub <url>` | auto | Target Hub URL or local IPC socket. |
| `--ssh <target>` | none | Target an SSH host (saved host, `~/.ssh/config` alias, `user@host[:port]`, or `ssh://...`; auto-bootstraps a remote Worker). |
| `--via-worker <worker>` | auto | SSH gateway Worker (ID, unique prefix, or `name:<name>`) used to manage or reach SSH hosts. |
| `--format <fmt>` | `text` | `text`, `json`, `ndjson`, or `tsv`. |
| `--json` | off | One `{"data": ...}` JSON line per result. |
| `-q`, `--quiet` | off | Bare result IDs, one per line. |
| `--fields <cols>` | all | Comma-separated columns or fields. |
| `--no-header` | off | Omit table/TSV header row. |
| `-w`, `--wide` | off | Do not truncate columns. |
| `--color <mode>` | `auto` | TTY ANSI color: `auto`, `always`, `never`. |
| `-v`, `--version` | — | Binary build version offline (top-level only). |

**Dispatch rules:** Default TCP port for `solo`/`hub`/`dev` is **4327**. `-h`/`--help` works everywhere (exit `0`). Daemon modes require a subcommand before flags (`leapmux daemon solo start --listen ...`). Long flags use `--`; single-letter flags use `-`.

{{< callout type="info" >}}
**Duration formats.** Daemon/config flags accept `ns`, `us`, `ms`, `s`, `m`, `h`, `d`, `w`, combined parts, or bare **seconds**. Control flags (`--timeout`, `--heartbeat`, `--since`) use Go units (`ms`, `s`, `m`, `h`).
{{< /callout >}}

## Mode commands

Every `leapmux daemon <mode>` requires a subcommand. The first eight work in every mode; `daemon worker` adds four Worker commands. Use `run` only in containers.

| Command | Action |
|---|---|
| `daemon <mode> start` | Creates OS service if needed, starts it, waits until ready, prints browser URL. |
| `daemon <mode> stop` | Stops service or foreground process and waits for shutdown. |
| `daemon <mode> restart` | Stops, then starts as a service. |
| `daemon <mode> status` | Reports state, readiness, browser URL, registration, and last failure. |
| `daemon <mode> logs` | Prints or follows (`-f`, `-n`) latest attempt log. |
| `daemon <mode> enable` | Registers OS startup (`login`/`boot`) without starting. |
| `daemon <mode> disable` | Removes OS service (requires stopped instance). |
| `daemon <mode> run` | Foreground process without OS service (containers). |
| `daemon worker register` | Registers Worker and saves credentials without starting. |
| `daemon worker deregister` | Deletes Worker on Hub and removes local credentials (stopped only). |
| `daemon worker cross-worker-pins` | Manages local trust-on-first-use (TOFU) pin store. |
| `daemon worker browser` | Installs, lists the system packages of, and checks the browser of browser tabs. |

`start`, `restart`, `enable`, and `run` accept and persist mode runtime flags. `stop`, `status`, `logs`, and `disable` take only `--data-dir`, `--config`, and the options below:

| Flag | Commands | Default | Meaning |
|---|---|---|---|
| `--data-dir`, `--config` | all | Mode defaults | Select the instance (pass identical values to all commands). |
| `--timeout` | `start`, `restart`, `stop`, `status`, `up`, `down`, `worker register`, `worker deregister` | `60s` (`start`/`up`), `4m` (`restart`), `3m` (`stop`/`down`), `30s` (`deregister`), `3s` (`status`), `5m` (`register`) | Max wait (duration or seconds); action may continue after timeout. |
| `--startup` | `start`, `restart`, `enable`, `up` | Saved or prompt | `login` or `boot`. |
| `--yes` | `start`, `restart`, `enable`, `up` | off | Skip consent prompt (does not choose `--startup`). |
| `--environment-file` | `start`, `restart`, `enable`, `up` | none | YAML env-var map for service (`--environment-file=` clears it). |
| `-f`, `--follow` | `logs` | off | Stream new log lines. |
| `-n`, `--lines` | `logs` | `100` | Trailing lines (`0` = full log). |
| `--json` | `status`, `logs`, `start`, `stop`, `restart`, `enable`, `disable`, `up`, `down`, `worker cross-worker-pins`, `worker browser`, `recover *` | off | One `{"data": ...}` line (per-entry JSON lines for `logs --follow --json`). `worker register`/`deregister` accept `--json` syntactically but print plain text. |

**Exit codes:** `status` exits `0` running (including disconnected Worker or `dev` awaiting `/setup`), `8` stopped, `1` failed/unresponsive, `2` usage. Other mode commands and `recover` print `error: <code>: <message>` on stderr (`{"error": ...}` with `--json`) using the [CLI Guide](/docs/using/cli-guide/) exit codes (`Ctrl+C` exits `130`).

### `status --json`

Prints one `{"data": <report>}` line (`null` when unavailable):

| Field | Shape |
|---|---|
| `instance_id`, `mode`, `startup` | String or `null` |
| `execution` | `foreground`, `service`, or `null` |
| `configured` | Boolean: service matches saved config |
| `process` | `{state, pid, started_at}` (`starting`, `running`, `stopping`, `stopped`, `failed`, `unresponsive`) |
| `readiness` | `starting`, `ready`, `ready_for_setup`, `failed`, or `null` |
| `url` | Startup browser URL (`public_url` or `http://localhost:<port>`); `null` for Workers, IPC-only, or stopped |
| `registration` | `{state, worker_id, hub_url}` (`not_applicable`, `unregistered`, `pending`, `registered`, `invalid`) |
| `connection` | `{state, last_error}` (`not_applicable`, `pending_setup`, `connecting`, `connected`, `disconnected`) |
| `attempt` | `{id, started_at, ended_at, exit_code, error, log_path}` (nullable) |
| `diagnostics` | Array of `{kind, title, body, source}` |

## Daemon mode flags

See [Configuration Reference](/docs/admin/configuration-reference/) for complete key semantics, defaults, and database settings.

### `solo` and `dev`

`solo` (`leapmux up` / `leapmux daemon solo start`) runs a Hub + bundled Worker on loopback with credential-free local IPC and first-password TCP setup. `dev` (`leapmux daemon dev start`) binds `:4327`, defaults `signup_enabled=true`, stores data in `~/.local/share/leapmux/dev/`, and bootstraps the first admin via `/setup` (auto-registering its bundled Worker afterward).

| Flag | Default (`solo` / `dev`) | Meaning |
|---|---|---|
| `--listen` | `127.0.0.1:4327` (`solo`), `:4327` (`dev`) + IPC | Repeatable TCP or IPC (`unix:<path>`, `npipe:<name>`) bind; local IPC added if omitted. |
| `--data-dir` / `--config` | `~/.local/share/leapmux/solo` or `~/.local/share/leapmux/dev`; `~/.config/leapmux/solo/solo.yaml` or `~/.config/leapmux/dev/dev.yaml` | Data dir (`hub/` and `worker/` subdirs) and config file. |
| `--dev-frontend` / `--log-level` | empty / `info` | Dev frontend proxy URL; log level (`debug`, `info`, `warn`, `error`). |
| `--storage-sqlite-max-conns` / `-cache-size` / `-mmap-size` | `4` / `0` / `0` | SQLite pool, page cache (`+` pages / `-` KiB), mmap bytes. |
| `--encryption-mode` / `--use-login-shell` | `post-quantum` / `true` | Bundled Worker E2EE mode and login-shell wrap. |
| `--max-incomplete-chunked` | `0` (`4`) | Max in-flight chunked sequences per channel on bundled Worker. |
| `--agent-startup-concurrency` | `0` (`min(4, CPUs)`) | Concurrent agent restarts on bundled Worker. |
| `--browser-enabled` / `--browser-download` | `true` / `true` | Allow browser tabs on bundled Worker; download the pinned Chrome for Testing when no browser is installed. |
| `--browser-executable` | *(empty → pinned Chrome for Testing)* | The browser that the bundled Worker runs for browser tabs. |
| `--browser-idle-timeout` / `--browser-max-sessions` | `15m` / `16` | Stop the idle bundled browser after this long; maximum browser tabs at once. |
| `--browser-no-sandbox` | `false` | Run the bundled browser without its sandbox (needed in default containers without user namespaces, and in containers running as root). |
| `--browser-window` | `auto` (`on` for the bundled Worker) | Give each page of the bundled browser a window on this computer's display: `auto`, `on`, or `off`. For now, the window works on macOS only. |

Binding `solo` to a non-loopback address logs a warning because the first TCP caller can claim an unset `solo` password. `public_url` also applies in `solo` for startup URLs and **Register worker** commands.

### `hub`

Standalone Hub (`leapmux daemon hub start [flags]`). Policies live in the database via `leapmux admin settings`. `encryption_key_path` has no CLI flag — use YAML or `LEAPMUX_HUB_ENCRYPTION_KEY_PATH` (default `<data-dir>/encryption.key`).

| Flag | Default | Meaning |
|---|---|---|
| `--listen` | `:4327` + IPC | Repeatable TCP or IPC listen address. |
| `--data-dir` / `--config` | `~/.local/share/leapmux/hub`; `~/.config/leapmux/hub/hub.yaml` | Data dir and YAML config path. |
| `--dev-frontend` / `--log-level` | empty / `info` | Frontend proxy URL and log level. |
| `--storage-type` | `sqlite` | `sqlite`, `postgres`, `mysql`, `cockroachdb`, `yugabytedb`, or `tidb`. |
| `--storage-sqlite-path` / `-max-conns` / `-cache-size` / `-mmap-size` | `<data-dir>/hub.db` / `4` / `0` / `0` | SQLite path and tuning. |
| `--storage-postgres-dsn` / `--storage-mysql-dsn` | empty | External DB connection URL (required). |

Shared external pool defaults (`--storage-<name>-*`):

| Family | `max-conns` | `min-conns` | `max-idle-conns` | `conn-max-lifetime` | Idle-time flag | `health-check-period` |
|---|---|---|---|---|---|---|
| Postgres (`postgres`, `cockroachdb`, `yugabytedb`) | `25` | `5` | — | `1h` | `max-conn-idle-time` (`5m`) | `30s` |
| MySQL (`mysql`, `tidb`) | `25` | — | `5` | `1h` | `conn-max-idle-time` (`5m`) | — |

### `worker`

Standalone outbound-only Worker (`daemon worker register` once, then `start`/`restart`/`enable`/`run`). Runtime commands use the saved Hub URL and reject `--hub` and `--registration-key`.

| Flag | Default | Meaning |
|---|---|---|
| `--name` | hostname | Worker display name. |
| `--data-dir` / `--config` | `~/.local/share/leapmux/worker`; `~/.config/leapmux/worker/worker.yaml` | Data dir (`credentials.json`, `worker.db`) and config file. |
| `--encryption-mode` / `--use-login-shell` / `--log-level` | `post-quantum` / `true` / `info` | E2EE mode, login-shell wrap, log level. |
| `--ssh-enabled` | `true` (standalone Workers only) | Allow this standalone Worker to supervise OpenSSH connections and serve SSH host management over E2EE (bundled Solo/Dev and Desktop local Workers always enable SSH; SSH-bootstrapped remote Workers always pass `--ssh-enabled=false`). |
| `--max-incomplete-chunked` | `0` (`4`) | Max in-flight chunked sequences per channel. |
| `--max-message-size` | `0` (`16 MiB`) | Max payload size in bytes. |
| `--agent-startup-timeout` / `--api-timeout` | `5m` / `10s` | Agent startup and JSON-RPC timeouts. |
| `--agent-startup-concurrency` | `0` (`min(4, CPUs)`) | Concurrent agent restorations on restart. |
| `--browser-enabled` / `--browser-download` | `true` / `true` | Allow browser tabs; download the pinned Chrome for Testing when no browser is installed. |
| `--browser-executable` | *(empty → pinned Chrome for Testing)* | The browser that the Worker runs for browser tabs. |
| `--browser-idle-timeout` / `--browser-max-sessions` | `15m` / `16` | Stop the idle browser after this long; maximum browser tabs at once. |
| `--browser-no-sandbox` | `false` | Run the browser without its sandbox (needed in default containers without user namespaces, and in containers running as root). |
| `--browser-window` | `auto` (`off` for a standalone Worker) | Give each page of the browser a window on this computer's display: `auto`, `on`, or `off`. For now, the window works on macOS only. |
| `--db-max-conns` / `--db-cache-size` / `--db-mmap-size` | `4` / `0` / `0` | Worker SQLite pool, page cache, mmap bytes. |

#### `worker register`, `worker deregister`, `worker cross-worker-pins`, and `worker browser`

- **`daemon worker register --hub <url> --registration-key <key> [--name <name>] [--timeout 5m] [--data-dir] [--config]`** — registers and saves credentials without starting. Pass options as flags only (`--hub` accepts `http[s]://`, `unix:`, or `npipe:`), and pass optional `--name` to save the initial display name in `worker.db`. Re-running with identical values resumes an interrupted registration; existing credentials are refused.
- **`daemon worker deregister [--timeout 30s] [--data-dir] [--config]`** — deletes Worker on Hub and removes `credentials.json` (keeps `worker.db`). Stop Worker first; credentials remain if deletion cannot be confirmed.
- **`daemon worker cross-worker-pins <list|get <id>|remove <id>> [--data-dir] [--config]`** — local-only sibling-Worker TOFU pins (no running Worker). `get`/`remove` exit `4` (`not_found`) when absent; `--json` emits `{"data": {"pins": [...]}}` or `{"data": {"removed": "<id>"}}`.
- **`daemon worker browser <install|deps|check> [--data-dir] [--config]`** — local-only commands for the browser of browser tabs (no running Worker):
  - **`install [--dir <dir>] [--link <path>]`** downloads and verifies the pinned Chrome for Testing. Without `--dir`, it installs into the LeapMux cache directory (`~/.cache/leapmux/browser/chrome/`) and removes each older version that no process runs. With `--dir`, it removes nothing. `--link` makes `<path>` a symbolic link to the executable, and `-q` prints the executable alone.
  - **`deps [--exe <path>]`** prints, one per line, the Debian or Ubuntu packages that the `deb.deps` of Chrome for Testing needs, with the `t64` names of Ubuntu 24.04 and later. It prints nothing outside Linux or without `apt-cache`.
  - **`check [--exe <path>] [--stray-traffic]`** starts the browser as the Worker does and prints its version. It exits `7` (`unavailable`) with the message that a browser tab shows when the browser cannot start, and `4` (`not_found`) when no browser is installed; it downloads nothing. `--stray-traffic` also fails when the browser connects anywhere but a loopback page by itself.

## `version`, `recover`, and `commands`

- **`version`:** Top-level `-v`/`--version` prints build info offline (`0.0.1-dev · <commit> · <branch> · <timestamp>`). `leapmux version` also prints connected Hub and host Worker versions.
- **`recover <command> [args] [--data-dir] [--config]`:** Direct-database Hub recovery (no running Hub required; opens `<data-dir>/hub.db` directly, or pass `--config` for Postgres/MySQL). See [Recovery](/docs/admin/recover/):

| Command / Group | Subcommands |
|---|---|
| `create-admin <username>` | Bootstrap first admin (refuses if any admin exists) |
| `reset-password <user>` | Reset password (`<username>`, `username:<name>`, `id:<id>`) |
| `encryption-key` | `rotate`, `remove <version>`, `reencrypt`, `rotate-pepper` |
| `db` | `path`, `migrate`, `version` |

- **`commands [prefix...] [--depth <n>] [--compact] [--json]`:** Print command tree or JSON schema (`--depth 0` = unlimited; `--compact` omits flags, arg help, and examples in JSON).

## Developer tools

| Task | Command |
|---|---|
| Inspect this computer or a Worker | `leapmux setup status` |
| Turn on Terminal and Coding agents | `leapmux setup [--yes]` (or `leapmux setup terminal` / `leapmux setup agents`) |
| Preview changes without writing | `leapmux setup --dry-run` |
| Turn off Terminal or Coding agents | `leapmux setup [terminal\|agents] --off [--yes]` |
| Configure remote Workers | `leapmux setup --worker <worker>` (repeatable) or `leapmux setup --all-workers` |
| Print a shell completion script | `leapmux completion <bash\|zsh\|fish\|powershell\|elvish\|nushell>` |
| Inspect, diff, install, or uninstall Agent Skills | `leapmux skill <list\|show\|status\|diff\|install\|uninstall>` |

Pass `--force` with `leapmux setup` to replace a conflicting CLI link or locally edited skill (backing up the original first). [Set up developer tools](/docs/using/cli-guide/#set-up-developer-tools) · [Complete command reference](/docs/reference/commands/devtools/)

## Environment variables

### Daemon configuration (`LEAPMUX_HUB_*` / `LEAPMUX_WORKER_*`)

Hub modes (`hub`, `solo`, `dev`) read `LEAPMUX_HUB_*`; standalone Workers read `LEAPMUX_WORKER_*` (lowercase suffix = top-level YAML key). Precedence: `defaults < config < env < flags`. Nested `storage.*` keys require YAML or `--storage-*` flags. OS services ignore shell env vars — use `--environment-file`.

| Variable | Config key | Example |
|---|---|---|
| `LEAPMUX_HUB_LISTEN` | Hub `listen` (comma-delimited) | `:4327,unix:/run/leapmux/hub.sock` |
| `LEAPMUX_HUB_DATA_DIR` | Hub `data_dir` | `/var/lib/leapmux/hub` |
| `LEAPMUX_HUB_LOG_LEVEL` | Hub `log_level` | `info` |
| `LEAPMUX_HUB_ENCRYPTION_KEY_PATH` | Hub `encryption_key_path` (no CLI flag) | `/etc/leapmux/encryption.key` |
| `LEAPMUX_WORKER_NAME` | Worker `name` | `build-box-1` |
| `LEAPMUX_WORKER_DATA_DIR` | Worker `data_dir` | `/var/lib/leapmux/worker` |
| `LEAPMUX_HUB_ENCRYPTION_MODE` | Bundled Worker `encryption_mode` in solo or dev | `post-quantum` |
| `LEAPMUX_WORKER_ENCRYPTION_MODE` | Worker `encryption_mode` | `post-quantum` |
| `LEAPMUX_WORKER_SSH_ENABLED` | Worker `ssh_enabled` | `true` |
| `LEAPMUX_WORKER_BROWSER_EXECUTABLE` | Worker `browser_executable` | `/usr/bin/chromium` |
| `LEAPMUX_HUB_BROWSER_EXECUTABLE` | Solo/Dev `browser_executable` (bundled Worker) | `/usr/bin/chromium` |
| `LEAPMUX_WORKER_LOG_LEVEL` | Worker `log_level` | `info` |
| `LEAPMUX_WORKER_AGENT_STARTUP_CONCURRENCY` | Worker `agent_startup_concurrency` | `4` |

### Control CLI (`leapmux`)

**User-set variables:**

| Variable | Meaning |
|---|---|
| `LEAPMUX_HUB` | Hub URL when neither `--hub` nor `LEAPMUX_CONTROL_SOCK` is set. |
| `LEAPMUX_SSH` | Default SSH target when neither `--ssh` nor an explicit `--worker` flag is set. |
| `LEAPMUX_SSH_CONFIG` | Override OpenSSH config path read during SSH host discovery and connections. |
| `LEAPMUX_SSH_KNOWN_HOSTS` | Override OpenSSH `UserKnownHostsFile` path used for SSH host-key verification and trust. |
| `LEAPMUX_SSH_WORKER_BINARY` | Local Worker binary path that preempts cached and downloaded binaries during SSH bootstrap. |
| `LEAPMUX_RELEASES_URL` | Override HTTPS releases base URL used to download remote Worker binaries during SSH bootstrap (default `https://leapmux.dev/releases`; HTTP URLs are refused). |
| `LEAPMUX_CHANNEL` | Release channel selected during SSH bootstrap (`default`, `stable`, or `prerelease`; defaults to `prerelease` for `-dev` builds and `default` for release builds). |
| `LEAPMUX_CONTROL_CONFIG_DIR` | Override CLI config directory (default `$XDG_CONFIG_HOME/leapmux/control`, `%APPDATA%\leapmux\control`, or `~/.config/leapmux/control`). Also isolates CLI state unless `LEAPMUX_CONTROL_STATE_DIR` is set, and turns off local auto-discovery. |
| `LEAPMUX_CONTROL_STATE_DIR` | Override CLI state directory for credentials, TOFU pins, and event locks (default `$XDG_STATE_HOME/leapmux/control`, `%LOCALAPPDATA%\leapmux\state\control`, or `~/.local/state/leapmux/control`). Turns off local auto-discovery. |
| `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `XDG_RUNTIME_DIR` | Standard XDG base directories (absolute paths only). |
| `LEAPMUX_CONTROL_NO_PROMPT` | Disable interactive step-up elevation prompts. |
| `LEAPMUX_NO_CONTROL_HANDOFF` | Disable automatic handoff to `$LEAPMUX_CONTROL_CLI` inside a managed tab when non-empty (for example, `1`). |
| `LEAPMUX_FOCUS_NEW` | Default focus for `agent`/`terminal`/`file open` (`0` = background, `1` = focus). |
| `NO_COLOR`, `CLICOLOR_FORCE` | Disable or force ANSI colors under `--color auto` (`NO_COLOR` also disables TTY spinners). |

**Worker-injected tab variables** (set automatically in spawned tabs; do not set manually):

| Variable | Meaning |
|---|---|
| `LEAPMUX_CONTROL_CLI` | Path to Worker's matching `leapmux` binary for version handoff. |
| `LEAPMUX_CONTROL_SOCK` | Local IPC socket URL (`leapmux admin` refuses when set). |
| `LEAPMUX_CONTROL_TOKEN` | Per-process delegation token for the local IPC socket. |
| `LEAPMUX_CONTROL_USER_ID` | Authenticated user ID (informational). |
| `LEAPMUX_CONTROL_WORKER_ID` | Host Worker ID (`self` for Workers; default `--worker`). |
| `LEAPMUX_CONTROL_TAB_ID` | Spawning tab ID (`self` for tab/agent/terminal targets). |
| `LEAPMUX_CONTROL_TAB_TYPE` | `agent` or `terminal`. |
| `LEAPMUX_CONTROL_TERMINAL_ID` | Current terminal ID (`self` for `terminal`; set alone in Quake terminals). |
| `LEAPMUX_CONTROL_WORKING_DIR` | Working directory at spawn (default `--dir`). |
| `LEAPMUX_CONTROL_AGENT_PROVIDER` | Agent provider in agent tabs (default `--provider`). |
| `LEAPMUX_DIR` | The tab's `.leapmux` directory: at the Git toplevel, or in the working directory outside a repository. Present also without remote control. See [Repository-local files](/docs/using/cli-guide/#repository-local-files). |

## Config and data locations

Missing YAML config files are skipped silently.

| Mode | Config file | Default data directory |
|---|---|---|
| `solo` | `~/.config/leapmux/solo/solo.yaml` | `~/.local/share/leapmux/solo` (`hub/`, `worker/`) |
| `hub` | `~/.config/leapmux/hub/hub.yaml` | `~/.local/share/leapmux/hub` |
| `worker` | `~/.config/leapmux/worker/worker.yaml` | `~/.local/share/leapmux/worker` |
| `dev` | `~/.config/leapmux/dev/dev.yaml` | `~/.local/share/leapmux/dev` (`hub/`, `worker/`) |
| `control` | `<ConfigDir>/context.json`, `ssh-hosts.json` (`0600`) | State in `<StateDir>/`: `credentials/<hub-key>.json` (`0600`), `<hub-key>/pins.json`, `event-locks/` |

**Managed files across XDG roots** (internal schema — use `status --json` in scripts, and see [Managing Workers](/docs/admin/managing-workers/) for backups):

| Path | Mode | Holds |
|---|---|---|
| `<data-dir>/lifecycle/` | every mode | Storage ownership record (`directory.yaml`), storage lock (`data.lock`), live attempt state (`runtime.yaml`, `control.token`), and lifecycle locks (`runtime.lock`, `operation.lock`) — do not edit. |
| `<state-dir>/service.yaml`, `<state-dir>/logs/` | every mode | Saved service settings and last ten start logs (under `~/.local/state/leapmux/<mode>`). |
| `<runtime-dir>/` | every mode | Ephemeral live sockets (`hub.sock`, `control/`) and `endpoints.json` (under `$XDG_RUNTIME_DIR/leapmux/`). |
| `<data-dir>/credentials.json` | `worker` | Hub URL, Worker ID, auth token, private E2EE keys (secret). |
| `<state-dir>/pending-registration.json` | `worker` | Unfinished registration state and private keys (secret; deleted on completion). |
| `<state-dir>/cross-worker-pins.json` | `worker` | TOFU public-key pins for sibling Workers. |
| `<data-dir>/worker.db` | `worker` | Agent transcripts, input queues, terminal state. |
| `~/.cache/leapmux/browser/chrome/`, `~/.cache/leapmux/ssh-binaries/` | `worker`, `ssh` | Redownloadable Chrome for Testing and SSH Worker binaries. |
