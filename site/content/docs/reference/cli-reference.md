---
title: "CLI Reference"
description: "Look up what holds for every leapmux command: short names, global flags, exit codes, how it finds the Hub, environment variables, and the files it uses."
type: docs
weight: 1
---

This page lists the facts that hold for all `leapmux` commands. For the arguments and flags of one command, use the [Command Reference](/docs/reference/commands/). To learn the command, start with [Use the Command Line](/docs/cli/cli-guide/).

## Top-level command groups and global flags

`leapmux --help` shows the same groups:

| Group | Commands | Reference |
|---|---|---|
| Daily Work | `tree`, `digest`, `search`, `show`, `workspace`, `section`, `tab`, `agent`, `artifact`, `terminal`, `browser`, `computer`, `events`, `notify`, `notification`, `usage`, `memory`, `role`, `automation` | [Workspaces and tabs](/docs/reference/commands/workspaces-and-tabs/), [search](/docs/reference/commands/search/), [agents](/docs/reference/commands/agents/), [artifacts](/docs/reference/commands/artifacts/), [terminals](/docs/reference/commands/terminals/), [browser](/docs/reference/commands/browser/), [computer](/docs/reference/commands/computer/), [events](/docs/reference/commands/workers-and-events/), [usage](/docs/reference/commands/usage/), [shared memory and roles](/docs/reference/commands/memory/), [Automations](/docs/reference/commands/automations/) |
| Files & Git | `file`, `git`, `worktree` | [Git and files](/docs/reference/commands/git-and-files/) |
| Layout & Windows | `tile`, `window`, `layout` | [Layout and windows](/docs/reference/commands/layout-and-windows/) |
| Fleet & Auth | `whoami`, `doctor`, `auth`, `context`, `settings`, `worker`, `ssh`, `tunnel`, `setup` | [Auth and session](/docs/reference/commands/auth-and-session/), [Workers](/docs/reference/commands/workers-and-events/), [developer tools](/docs/reference/commands/devtools/) |
| Admin & Recovery | `admin`, `rpc`, `recover` | [Admin](/docs/reference/commands/admin/), [rpc](/docs/reference/commands/auth-and-session/), [recover](/docs/reference/commands/recover/) |
| Meta | `guide`, `skill`, `version`, `commands`, `completion`, `help` | [Developer tools](/docs/reference/commands/devtools/) |
| Local Daemon | `daemon`, `up`, `down` | [Daemon](/docs/reference/commands/daemon/) |

`up` is short for `daemon solo start`, and `down` is short for `daemon solo stop`. `rpc` calls a procedure of the Hub or of a Worker that has no command of its own. It makes none of the [safety checks](/docs/cli/cli-guide/#what-a-command-refuses) of the other commands.

A program can read the same information: `leapmux commands [prefix] --json` prints each command with its arguments, flags, and examples. `--compact` leaves out the descriptions, the examples, and the optional flags. `leapmux guide` prints a guide for coding agents.

### Global flags

| Flag | Default | What it does |
|---|---|---|
| `--hub <url>` | See [Hub resolution order](#hub-resolution-order) | Uses this Hub |
| `--ssh <target>` | None | Uses this machine [over SSH](/docs/cli/remote-commands/): a saved host, a host of `~/.ssh/config`, `user@host[:port]`, or `ssh://…` |
| `--via-worker <worker>` | Chosen by the command | Selects the Worker that runs `ssh` |
| `--json` | Off | Prints one line of JSON for each result |
| `--format <format>` | `text` | `text`, `json`, `ndjson`, or `tsv` |
| `-q`, `--quiet` | Off | Prints only the IDs, one per line |
| `--fields <names>` | All | Prints only these columns or fields, separated by commas |
| `--no-header` | Off | Leaves out the header line of a table |
| `-w`, `--wide` | Off | Prints full IDs and long values |
| `--color <when>` | `auto` | `auto`, `always`, or `never` |
| `-v`, `--version` | | Prints the version of the program. Only `leapmux` itself takes this flag. |

Do not combine `--quiet` with `--json` or `--format`. A few commands refuse some of these flags. The [Command Reference](/docs/reference/commands/) lists them.

`leapmux version` also prints the version of the Hub and of the Worker.

### Short names

These names stay the same, so a script can use them. A name that you shorten yourself, such as `works` for `workspace`, can match two commands in a later version.

| Short name | Command |
|---|---|
| `lmx` | `leapmux` |
| `ag`, `term`, `br`, `cu` | `agent`, `terminal`, `browser`, `computer` |
| `ws`, `wt`, `wk`, `win` | `workspace`, `worktree`, `worker`, `window` |
| `ev`, `notif`, `tun`, `ctx` | `events`, `notification`, `tunnel`, `context` |
| `pref`, `prefs`, `skills` | `settings`, `settings`, `skill` |
| `overview`, `ps` | `tree` |
| `ls`, `mv`, `cat` | `list`, `move`, `read` |
| `rm` | `close`, `delete`, or `remove`, whichever the group has |
| `new` | `create` |
| `agent req`, `agent msg`, `agent q` | `agent requests`, `agent messages`, `agent queue` |
| `file grep`, `file find` | `file search`, `file glob` |
| `tunnel fwd`, `tunnel nc` | `tunnel forward`, `tunnel connect` |

### Durations

A flag such as `--timeout` takes `ms`, `s`, `m`, and `h`, for example `90s` or `1h30m`. The `daemon` commands and the config files also take `d` and `w`, and there a number without a unit means seconds.

## Exit codes

Every command uses these exit codes. With `--json`, a failed command prints `{"error": …}` to standard output, with the fields `code`, `message`, `hints`, and `retryable`.

| Exit | `code` in the error | Meaning | What to do |
|---|---|---|---|
| 0 | | Success | Continue. |
| 1 | `invalid_argument`, `conflict`, `internal`, `version_mismatch` | The Hub, the Worker, or a check refused the request, or something failed there. | Read the message. For `conflict`, look at the present state. A `--request-id` with a different message also gives `conflict`. |
| 2 | `usage` | The command line is wrong, or a required choice is missing. LeapMux sent nothing. | Correct the command. |
| 3 | `not_logged_in`, `permission_denied` | No valid sign-in, or a missing permission | Sign in again, or use a token with more permissions. |
| 4 | `not_found`, `ambiguous_target` | No object matches, or more than one. | Use the ID. |
| 5 | `self_target_refused`, `tab_busy_refused` | The command would close its own tab or stop running work. | Wait, or pass the flag that the message shows. |
| 5 | `agent_waiting` | The agent waits for an answer, so your message was not sent. | Run `leapmux agent requests`. |
| 5 | `browser_refused` | The Worker refused a `browser` command. | Read the reason in the message. |
| 5 | `computer_refused` | The Worker refused a `computer` command. | Read the reason in the message. |
| 5 | `conflict` | `git branch delete` or `worktree remove`: the deletion would lose commits or uncommitted changes. | Keep the work, or check it and pass `--force`. |
| 5 | `conflict` | `file put` or `file get`: the destination exists. `worker exec`: the status file exists. `worktree preview` or `verify`: a checkout changed, or `--allow-transfer` is missing. `worktree overlap --fail-on conflict`: it could not test each merge. `worktree forget`: the run can still be active. | Choose another file, or decide what the message asks. |
| 6 | `timeout`, `not_found`, `conflict`, or no error | A wait ended before its condition was true. With `not_found`, the tab closed, or somebody removed the message. With `conflict`, no reply matched the schema. | Look at the agent or the terminal. |
| 7 | `worker_offline`, `unavailable` | The Hub or the Worker is not available now. `retryable` is `true`. | Try again later. |
| 7 | | `worktree overlap`, `verify`, or `cancel`: the result does not cover every checkout or machine. | Look at the coverage in the result. |
| 8 | | `daemon <mode> status` only: the service is stopped. | |
| 130 | | You pressed `Ctrl+C`. `leapmux events` exits with 0 in this case. | |

Two commands return other codes:

- `worker exec` exits with the code of the program that it ran. With `--json`, it exits with 1 when the program failed.
- `daemon <mode> status` exits with 0 when the service runs, also when a Worker has no connection to its Hub now. It exits with 1 when the service failed or does not answer.

A `browser` command also exits with 7 while the Worker downloads its browser, and when the Worker has no browser that works.

## Hub resolution order

A command uses the first of these that exists:

| Order | Source | Notes |
|---|---|---|
| 1 | `--hub <url>` | Also in a tab. `browser`, `computer`, `artifact publish`, `artifact revise`, `artifact group publish`, `artifact group revise` with files or a manifest, and `artifact group create` refuse it there, and `admin` does not run in a tab. |
| 2 | The tab | `LEAPMUX_CONTROL_SOCK` connects a command in a tab to its Worker. |
| 3 | `LEAPMUX_HUB` | |
| 4 | The saved Hub | You save it with `leapmux context use --hub <url>` or `leapmux auth use <url>`. |
| 5 | The only sign-in | Used when this computer has exactly one saved sign-in. |
| 6 | LeapMux on this computer | Used only when no sign-in is saved. The command looks for a running `solo`, then `dev`, then `hub`. |

The last source is off when `LEAPMUX_CONTROL_CONFIG_DIR` or `LEAPMUX_CONTROL_STATE_DIR` is set.

If nothing matches, the command fails with "no Hub selected". With `--ssh`, many commands then [work without a Hub](/docs/cli/remote-commands/#without-a-hub).

## Worker resolution order

A command that runs on one Worker uses the first of these:

1. The `<worker>` argument, `--worker`, or `--ssh`
2. `LEAPMUX_SSH`
3. The Worker of the tab
4. The machine that you saved with `leapmux context use --ssh <host>` or `leapmux context use --worker <worker>`
5. Your only online Worker

`file put` and `file get` always need `--worker` or `--ssh`. For `leapmux agent open --role <role>`, if the role is an account role whose agents all allow only one exact Worker and neither `--worker` nor `--ssh` is given, the command uses that Worker (repository roles do not change the selected Worker). Without `--worker` or `--ssh`, `agent search`, `usage`, and [commands that search for artifacts or groups](/docs/workspace/artifacts/#read-from-another-worker) search all your online Workers.

## Local services

`leapmux daemon <mode>` controls LeapMux on this computer. The mode is `solo`, `hub`, `worker`, or `dev`. [Run Modes](/docs/self-hosting/run-modes/) compares them, and [Run as a Service](/docs/self-hosting/services/) explains the steps. The [daemon commands](/docs/reference/commands/daemon/) and the [recover commands](/docs/reference/commands/recover/) have pages with every flag.

| Command | What it does |
|---|---|
| `daemon <mode> start` | Installs the service if it does not exist, starts it, and waits until it is ready |
| `daemon <mode> stop` | Stops the service, and waits until it stopped |
| `daemon <mode> restart` | Stops it and starts it again as a service |
| `daemon <mode> status` | Prints the state, the address, and the last failure |
| `daemon <mode> logs` | Prints the log of the last start. `-f` follows it. |
| `daemon <mode> enable` | Installs the service for the start at login or at boot, and does not start it |
| `daemon <mode> disable` | Removes the service. Stop it first. |
| `daemon <mode> run` | Runs in the foreground without a service, for a container |
| `daemon worker register` | Registers this computer as a Worker and does not start it |
| `daemon worker deregister` | Removes the registration of the stopped Worker on this computer |
| `daemon worker cross-worker-pins` | Lists and removes the keys of other Workers that this Worker saved |
| `daemon worker browser` | Installs and checks the browser for browser tabs |
| `daemon worker computer` | Installs and checks the program for [Computer tabs](/docs/workspace/computer-setup/), and turns Computer Use on or off |

### `status --json`

`leapmux daemon <mode> status --json` prints one line `{"data": <report>}`. A value that is not available is `null`.

| Field | Value |
|---|---|
| `instance_id`, `mode` | Text |
| `execution` | `service` or `foreground` |
| `startup` | `login` or `boot` |
| `configured` | `true` when the service matches its saved settings |
| `process` | `state`, `pid`, and `started_at`. The state is `starting`, `running`, `stopping`, `stopped`, `failed`, or `unresponsive`. |
| `readiness` | `starting`, `ready`, `ready_for_setup`, or `failed` |
| `url` | The address to open in a browser. `null` for a Worker, for a stopped service, and without a TCP address |
| `registration` | `state`, `worker_id`, and `hub_url`. The state is `not_applicable`, `unregistered`, `pending`, `registered`, or `invalid`. |
| `worker_key_sha256` | The [digest of the key](/docs/machines/workers/#when-the-key-of-a-machine-changed) of the Worker, also for the Worker of the modes `solo` and `dev` |
| `connection` | `state` and `last_error`. The state is `not_applicable`, `pending_setup`, `connecting`, `connected`, or `disconnected`. |
| `attempt` | The last start: `id`, `started_at`, `ended_at`, `exit_code`, `error`, and `log_path` |
| `diagnostics` | A list of excerpts from the log, each with `kind`, `title`, `body`, and `source` |

### Three commands that deregister a Worker

| Command | Which Worker | Where you run it |
|---|---|---|
| `leapmux daemon worker deregister` | The Worker of this computer | On that computer, after you stopped the Worker. It also deletes the saved credentials and keeps the conversations. |
| `leapmux worker deregister <worker>` | One of your Workers | Anywhere, with your own sign-in |
| `leapmux admin worker deregister <worker>` | The Worker of any user | Outside a tab, as an administrator |

## Environment variables

### Variables that you set for a command

| Variable | What it does |
|---|---|
| `LEAPMUX_HUB` | The Hub, when no `--hub` is given and the command does not run in a tab |
| `LEAPMUX_SSH` | The SSH machine, when neither `--ssh` nor `--worker` is given |
| `LEAPMUX_CONTROL_CONFIG_DIR` | The folder for [all files of the command](#files-of-the-leapmux-command): the saved defaults, the sign-ins, and the keys |
| `LEAPMUX_CONTROL_STATE_DIR` | The folder for the sign-ins and the keys only |
| `LEAPMUX_CONTROL_NO_PROMPT` | With any value, the command never asks a question and shows no progress animation. It fails when it needs an answer. An agent tab and `CI=true` have the same effect. |
| `LEAPMUX_FOCUS_NEW` | `1` shows each new tab at once, and `0` opens it in the background. `--focus` and `--no-focus` take precedence. |
| `LEAPMUX_NO_CONTROL_HANDOFF` | With any value, `leapmux` in a tab runs each command itself. Without it, another version passes the command on to the version of the tab. |
| `NO_COLOR`, `CLICOLOR_FORCE` | Turn colors off or on when `--color` is `auto` |
| `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `XDG_RUNTIME_DIR` | Move the [folders of LeapMux](#files-and-directories). Each value must be a full path. |
| `LEAPMUX_RUNTIME_DIR` | The folder for sockets. Set a short path when LeapMux reports that the path of a socket is too long. |

**To separate a script from your own sign-in, set only `LEAPMUX_CONTROL_CONFIG_DIR`, to a new folder.** `LEAPMUX_CONTROL_STATE_DIR` is not enough: the command then still reads your own `context.json`. If you saved a Hub there, the command uses that Hub, and not the one of the new sign-in.

### Variables in a tab

LeapMux sets these variables in each agent and terminal. Read them, and do not set them.

| Variable | Set in | Value |
|---|---|---|
| `LEAPMUX_DIR` | All | [The folder for scratch files](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir) |
| `LEAPMUX_CONTROL_SOCK` | All | The socket that `leapmux` connects to |
| `LEAPMUX_CONTROL_TOKEN` | All | The credential of this tab |
| `LEAPMUX_CONTROL_USER_ID` | All | Your user ID |
| `LEAPMUX_CONTROL_WORKER_ID` | All | The Worker of the tab |
| `LEAPMUX_CONTROL_CLI` | All, except with the `.AppImage` | The full path of the `leapmux` that matches the Worker |
| `LEAPMUX_CONTROL_WORKING_DIR` | All | The folder in which the tab started |
| `LEAPMUX_CONTROL_TAB_ID`, `LEAPMUX_CONTROL_TAB_TYPE` | All, except Quake terminals | The ID of the tab, and `agent` or `terminal` |
| `LEAPMUX_CONTROL_TERMINAL_ID` | Terminals | The ID of the terminal |
| `LEAPMUX_CONTROL_AGENT_PROVIDER` | Agents | The agent, which is also the default for `--provider` |

A tab never gets the values of the tab that opened it.

### Variables of a Worker

A Worker reads these variables when it starts. [Run as a Service](/docs/self-hosting/services/) shows how to set variables for a service.

| Variable | What it does |
|---|---|
| `LEAPMUX_DEFAULT_SHELL`, `LEAPMUX_SHELLS` | Select the [shells of terminal tabs](/docs/workspace/terminals/) |
| `LEAPMUX_<AGENT>_DEFAULT_MODEL` | The model of a new agent when you choose none. `<AGENT>` is `CLAUDE`, `CODEX`, `COPILOT`, `ANTIGRAVITY`, `GROK`, `MUSE`, `DEVIN`, `OPENCODE`, `COMMANDCODE`, `PI`, `OHMYPI`, `HERMES`, `ZCODE`, `QODER`, or `DEEPSEEK_HARNESS`. |
| `LEAPMUX_<AGENT>_DEFAULT_EFFORT` | The effort of a new agent when you choose none, for the same agents. For Claude Code, it works only when you also set or choose a model. |
| `LEAPMUX_ZCODE_SCRIPT`, `LEAPMUX_ZCODE_NODE` | The path of `zcode.cjs`, and the Node.js that runs it, when LeapMux does not find ZCode |
| `LEAPMUX_WORKTREE_GH_CONFIG_DIR` | The full path of a folder with a GitHub CLI login. `leapmux worktree inspect --verbose` uses it to read pull requests and their checks. The Worker uses no other GitHub login for this. |

The program that runs `ssh`, which is a Worker or the `leapmux` command, also reads these:

| Variable | What it does |
|---|---|
| `LEAPMUX_SSH_CONFIG` | Another file in place of `~/.ssh/config` |
| `LEAPMUX_SSH_KNOWN_HOSTS` | Another file for the known host keys |
| `LEAPMUX_SSH_WORKER_BINARY` | A `leapmux` program on this computer to copy to the SSH machine |
| `LEAPMUX_RELEASES_URL` | The HTTPS address of the release files. The default is `https://leapmux.dev/releases`. |
| `LEAPMUX_CHANNEL` | `default`, `stable`, or `prerelease`. A development build uses `prerelease`, and a release uses `default`. |

Most options of a Hub or a Worker also have a variable that starts with `LEAPMUX_HUB_` or `LEAPMUX_WORKER_`. An option with a dot in its name, such as `storage.type`, has none. The [Configuration Reference](/docs/self-hosting/configuration-reference/) lists all options. A container also reads [`LEAPMUX_MODE`](/docs/self-hosting/containers/).

## Files and directories

LeapMux keeps its files for your operating system account below five folders:

| Folder | macOS and Linux | Windows | `XDG_*` variable |
|---|---|---|---|
| Config | `~/.config/leapmux` | `%APPDATA%\leapmux` | `$XDG_CONFIG_HOME/leapmux` |
| Data | `~/.local/share/leapmux` | `%LOCALAPPDATA%\leapmux\data` | `$XDG_DATA_HOME/leapmux` |
| State | `~/.local/state/leapmux` | `%LOCALAPPDATA%\leapmux\state` | `$XDG_STATE_HOME/leapmux` |
| Cache | `~/.cache/leapmux` | `%LOCALAPPDATA%\leapmux\cache` | `$XDG_CACHE_HOME/leapmux` |
| Runtime | `/tmp/leapmux-<uid>` | A folder in the temporary folder | `$XDG_RUNTIME_DIR/leapmux` |

### Files of a Hub and a Worker

`<mode>` is `solo`, `hub`, `worker`, or `dev`. `<data>` is the data folder of the mode. In `solo` and `dev`, the data folder and the state folder each contain a folder `hub` and a folder `worker` with the files of these two parts.

| File | What it holds |
|---|---|
| `<config>/<mode>/<mode>.yaml` | Your options. LeapMux also works without this file. |
| `<data>/` | By default, the folder `<mode>` below the data folder of your account. `--data-dir` selects another one. |
| `<data>/hub.db` | The database of a Hub with SQLite |
| `<data>/encryption.key` | The key file of a Hub. Keep it secret. |
| `<data>/worker.db` | The conversations, the queues, and the terminals of a Worker, the titles of all your workspaces, and the shared memory |
| `<data>/credentials.json` | The registration of a Worker, with its private keys. Keep it secret. |
| `<data>/lifecycle/` | Locks and the state of the running service. Do not edit it. |
| `<state>/<mode>/service.yaml` | The saved settings of the service |
| `<state>/<mode>/logs/` | The logs of the current start and the ten before it |
| `<state>/<mode>/pending-registration.json` | A registration that is not complete, with private keys. LeapMux deletes it when the registration succeeds, or when the Hub refuses the registration. |
| `<state>/<mode>/cross-worker-pins.json` | The keys of other Workers that this Worker trusts |
| `<state>/worker-directories/` | Records of where the data directory of each Worker on this computer is. `leapmux daemon worker computer` finds the Workers with them. |
| `<data>/hub.db.setup.lock`, `<data>/worker.db.setup.lock` | Empty files. With them, only one program at a time creates or updates the database. |
| `<runtime>/…/hub.sock`, `endpoints.json` | The local socket of a running service and its addresses |

When you select a data folder outside the data folder of your account, the state is in `<state>/instances/<id>/`. A script must read the state with `status --json` and not from these files.

In solo mode, LeapMux Desktop uses the files of the mode `solo`, but it writes [its own logs](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is) to `<state>/desktop/logs/`.

### Files of the `leapmux` command

| File | What it holds |
|---|---|
| `<config>/control/context.json` | The values that `leapmux context use` saves |
| `<config>/control/ssh-hosts.json` | The SSH machines that the command itself connects |
| `<state>/control/credentials/<hub>.json` | Your sign-in for one Hub. Keep it secret. |
| `<state>/control/<hub>/pins.json` | The keys of the Workers that the command trusts |

`LEAPMUX_CONTROL_CONFIG_DIR` replaces both folders, `<config>/control` and `<state>/control`. `LEAPMUX_CONTROL_STATE_DIR` replaces only `<state>/control`, also when you set both variables.

### Downloads

`<cache>/browser/chrome/` holds the browser for browser tabs, and `<cache>/ssh-binaries/` holds programs for SSH machines. You can delete both. LeapMux downloads them again.

`<cache>/computer/` holds the program for Computer tabs. When you delete it, install it again with `leapmux daemon worker computer install`.

For a backup, read [Upgrade, Back Up, and Remove](/docs/self-hosting/upgrade-backup-remove/).

## Related

- [Command Reference](/docs/reference/commands/): the arguments and flags of each command.
- [Configuration Reference](/docs/self-hosting/configuration-reference/): the options of a Hub and a Worker.
- [Wait for Agents, Terminals, and Events](/docs/cli/waits-and-events/): use the exit codes in a script.
