---
title: "Glossary"
description: "Short, alphabetical definitions of the terms used throughout the LeapMux manual, each linking to the chapter that covers it in depth."
type: docs
weight: 7
---

Short, alphabetical definitions of terms used throughout the LeapMux manual. Each entry links to the chapter that covers the topic in depth.

## A

### Active client (presence)

The client connection that owns the turn-end notification sound for a workspace. The role follows your most recent input and broadcasts over your account's event stream. When an agent finishes a turn, only the active client plays the sound; if no client is active, every connected client plays it. See [Workspaces — Live sync across devices](/docs/using/workspaces/#live-sync-across-devices).

### Agent

A coding agent — one of {{< agent-provider-count >}} supported coding-agent CLIs hosted by LeapMux on a Worker, one process per agent tab. You chat with it, inspect inline tool calls and diffs, adjust its model and reasoning effort, and resume it across restarts. See [Coding Agents](/docs/using/coding-agents/) and [Supported Agents](/docs/reference/supported-agents/).

### Agent Skill

A curated `SKILL.md` playbook bundled with LeapMux (such as `leapmux`, `leapmux-artifacts`, `leapmux-delegate`, `leapmux-review`, `leapmux-council`, `leapmux-handoff`, and `leapmux-help`) that teaches coding agents how to drive the `leapmux` CLI and publish artifacts. See [Agent Skills](/docs/using/agent-skills/).

### App

A program that requests access to an account on a LeapMux Hub. Every app has a registration on the Hub defining its display name, allowed redirect URIs, and permission ceiling. A private app is visible only to its registering user; a hub-wide app is visible to every user. The `leapmux` control CLI is a built-in app. See [App Authorization](/docs/admin/app-authorization/) and [Accounts & Connected Apps](/docs/using/accounts-and-apps/).

### App credential

One OAuth token pair held by a **connection**: a short-lived access token and a rotating refresh token. An app holds one credential per machine, labeled by its **installation name**, so revoking one laptop leaves other machines active. Revoke individual credentials under **Preferences → Apps → Connected apps**. See [Accounts & Connected Apps](/docs/using/accounts-and-apps/) and [Security & Authentication](/docs/admin/security-and-auth/).

### App registration

The Hub's record of an **app**: its display name, redirect URIs, permission ceiling, verification state, and whether it may request **step-up** elevation. The Hub evaluates the permission ceiling and elevation setting on every request, so tightening either applies immediately to existing credentials. Manage registrations under **Preferences → Apps**. See [App Authorization](/docs/admin/app-authorization/).

### Artifact

A versioned visual, report, table, diagram, image, PDF, HTML preview, or binary file stored in a Worker's local SQLite database and opened in an **Artifact** tab or browsed in the **Artifacts Library**. See [Interactive Artifacts](/docs/using/interactive-artifacts/).

## B

### Browser tab

A workspace tab displaying a live web page rendered by Chromium on a Worker (reaching that Worker's `localhost` directly, or another Worker's network via a **Network Worker**), controllable by you or by a coding agent via `leapmux browser`. See [Browser Tabs](/docs/using/browser/).

## C

### Channel (E2EE)

The end-to-end encrypted (E2EE) connection between your browser (or CLI) and a single Worker, multiplexed over one WebSocket and relayed — never decrypted — by the Hub. One channel is opened per Worker and shared across all agent transcripts, terminal streams, and file requests on that Worker. The client periodically rotates transport keys in-band without closing the channel, or opens a fresh handshake when a key epoch expires. See [Encryption & Data](/docs/admin/encryption-and-data/) and [Cryptography & Key Architecture](/docs/admin/cryptography/).

### Connection (app authorization)

One account's active authorization of an **app** across all machines where it runs. It starts at the **consent screen** and ends when you click **Disconnect** under **Preferences → Apps → Connected apps**, which revokes all **app credentials** under that connection at once. See [Accounts & Connected Apps](/docs/using/accounts-and-apps/).

### Consent screen

The Hub page displayed when an app requests access. It shows the app's name, warns when no administrator has verified it, and describes every requested permission in plain language (for example, *Open and control your terminal sessions, including running arbitrary commands*). Approving requires a recently proven factor. See [Accounts & Connected Apps](/docs/using/accounts-and-apps/).

### Control CLI

`leapmux` (and its short alias `lmx`): the command-line tool for driving a running Hub and its Workers from scripts or inside spawned tabs — managing workspaces, tabs, agents, terminals, layouts, files, git, and live events. External shells sign in with `leapmux auth login` or auto-discover a local `solo`, `dev`, or standalone `hub` socket; spawned tabs receive credentials automatically via `LEAPMUX_CONTROL_*` environment variables. See [CLI Guide](/docs/using/cli-guide/).

## D

### Delegation token

A credential a Worker mints for an agent or terminal running inside one of its tabs so that process can call `leapmux` without a login. It acts as the Worker owner, reaches only that owner's Workers, and cannot elevate. It expires {{< duration access-token >}} after its mint or its last renewal. The Worker renews it in place, with the same secret, for as long as a process in one of its tabs uses it, and revokes it when the last tab that uses it closes. See [Security & Authentication](/docs/admin/security-and-auth/).

### Desktop local Worker

On the owning Desktop device, **Stop Worker…** turns off **Run local Worker on this device** for this Hub account after one review. It locks SSH credentials and disconnects bridges. Re-enable it in **Preferences → Desktop** to reuse the registration. Restart Desktop to replace the process that hosts this Worker. The Preferences switch, mode switch and quit prompts remain separate.

An opt-in Worker embedded inside **LeapMux Desktop** in Distributed mode (**Preferences → Desktop → Run local Worker on this device**, or enabled inline from zero-Worker dialogs). It runs for your signed-in account in an isolated per-Hub, per-user directory, always enables SSH gateway support, and stops when you turn it off, sign out, or quit Desktop. See [Settings & Preferences](/docs/using/settings/#desktop) and [SSH Hosts](/docs/using/ssh-hosts/).

### Distributed mode

Running the Hub and one or more Workers as separate processes — typically the Hub on a shared server and Workers on developer machines — instead of a single all-in-one `solo` process. Traffic between clients and Workers is end-to-end encrypted while the Hub relays ciphertext. Contrast with **solo mode**. See [Running LeapMux](/docs/admin/running-leapmux/) and [Security & Authentication](/docs/admin/security-and-auth/).

## E

### Effort (reasoning level)

A per-agent setting that controls how much reasoning the model applies. Available tiers depend on the model. A new agent runs the level that the provider's own configuration sets, and `auto` runs the model's own default level instead. Change effort mid-session from the composer's Effort chip or **[+]** menu. See [Coding Agents](/docs/using/coding-agents/).

## F

### Floating window

A tab popped out of the main tiled layout into a movable, resizable overlay with adjustable opacity. A floating window contains its own tiling tree (supporting splits and grids with no depth limit) and can be popped back into the main layout with `⌘⇧O` / `Ctrl+Shift+O`. See [Tabs & Layout](/docs/using/tabs-and-layout/).

### Frontend

The web interface — running in your browser or bundled inside LeapMux Desktop — that renders workspaces, tiling layouts, agent chats, terminals, and the file browser. Workers hold authoritative agent and terminal state while the browser caches rendered messages locally in IndexedDB. One of the three core components alongside the **Hub** and **Worker**. See [Concepts & Topologies](/docs/getting-started/concepts/).

## G

### Gateway Worker

Any online SSH-capable Worker (such as your bundled Solo Worker, Desktop local Worker, or a standalone Worker with `--ssh-enabled=true`) that runs OpenSSH on your behalf using its `~/.ssh/config` and SSH keys, stores your saved SSH host records in its local `worker.db`, and supervises SSH bridges to remote hosts. See [SSH Hosts](/docs/using/ssh-hosts/).

### Grid

A tile divided into a fixed `rows × cols` matrix of panes (up to 20 × 20) with draggable resize handles between rows and columns. Creating a grid moves existing tabs into the top-left cell; the grid close button lives on the top-right cell and closes the entire grid. Contrast with a **split** (two panes). See [Tabs & Layout](/docs/using/tabs-and-layout/).

## H

### Hub

The central service (`leapmux daemon hub start`) that authenticates users, stores accounts, workspaces, and tiling layouts, issues Worker registration keys, and relays end-to-end encrypted traffic between Frontends and Workers. Its default listen port is `4327`. See [Concepts & Topologies](/docs/getting-started/concepts/) and [Running LeapMux](/docs/admin/running-leapmux/).

## I

### Input queue

The Worker-owned queue that holds every input sent to an agent — messages, attachments, slash commands, plan executions, and permission answers. It survives page reloads, reconnects, and Worker restarts, and stays synchronized across all devices. You can reorder, edit, delete, schedule, pause, retry, and **steer** queued items. See [Coding Agents](/docs/using/coding-agents/).

### Installation name

The per-machine label attached to an **app credential** — for example, *Alice's MacBook*. Because an app holds one credential per machine, the installation name lets you distinguish machines in **Preferences → Apps → Connected apps**. See [Accounts & Connected Apps](/docs/using/accounts-and-apps/).

## N

### Network Worker

An optional second Worker selected in the Browser launcher (**Reach the network of**) or via `leapmux browser open --network <worker>` that sends every HTTP/TCP connection for a browser tab while another Worker renders Chromium. See [Browser Tabs — Use another Worker's network](/docs/using/browser/#use-another-workers-network).

## P

### Permission (scope)

A specific capability an app may request, such as `file:read` or `terminal:write`. A grant only ever **narrows** what the owning account can already do — `admin:users` on a non-admin account grants no admin access. Both the Hub and the Worker enforce scopes. See [App Authorization](/docs/admin/app-authorization/).

### Permission mode

A per-agent setting that controls when the agent asks for approval before acting — such as Claude Code Auto Mode, Muse Auto-review, or a provider's bypass mode. Change it from the composer's mode chip or **[+]** menu, which also offers **Smart permissions** and **Bypass permissions** shortcuts where supported. See [Coding Agents](/docs/using/coding-agents/).

### Place

A flat grouping header inside a workspace in the left sidebar that groups root tabs by git checkout (`<repo> / <branch>`), non-git folder (`~/dir`), standalone viewers (**Viewers**), or pending/offline tabs. See [Workspaces](/docs/using/workspaces/#organizing-workspaces-in-the-sidebar).

### Post-quantum encryption

The E2EE mode `post-quantum` uses signed hybrid Noise with P-521, ML-KEM-1024, and SLH-DSA-SHAKE-256f. Configure the mode on a Worker with `--encryption-mode`. See [Cryptography & Key Architecture](/docs/admin/cryptography/).

### Presence

See **Active client (presence)**.

### PTY

A pseudo-terminal — the operating-system primitive backing each LeapMux terminal tab. Every PTY runs a real shell on the Worker; its I/O stays encrypted end-to-end and never reaches the Hub in plaintext. See [Terminals](/docs/using/terminals/).

## Q

### Quake terminal

A drop-down shell overlay scoped to one working directory, toggled with ``Ctrl+` `` (or `Ctrl` plus the key under `Esc`) from any tab. One shell is shared per `(Worker, working directory)` across all tabs in that directory and across your devices, while visibility stays per-device. It closes when you exit the shell or close the last tab in that directory. See [Terminals](/docs/using/terminals/#quake-terminal).

## R

### Registration key

A short-lived, single-use secret (5-minute lifetime) minted in the Hub's **Register worker** dialog and passed to `leapmux daemon worker register --registration-key`. Possessing a valid key authorizes the Worker immediately with no separate approval queue. See [Managing Workers](/docs/admin/managing-workers/).

## S

### Scratch folder

A fresh empty directory created on a Worker from the launcher's **Use Scratch Folder** option for quick experiments outside a Git repository. Files stay on the Worker after closing the tab or deleting the workspace. See [Coding Agents — Scratch folders](/docs/using/coding-agents/#scratch-folders).

### Session (agent session)

The persistent conversation history and runtime state of a coding agent stored in the Worker's local database so it survives browser reloads, reconnects, and Worker restarts. Distinct from a user login session in [Accounts & Connected Apps](/docs/using/accounts-and-apps/). See [Coding Agents](/docs/using/coding-agents/).

### Service

An OS background service entry (launchd on macOS, systemd on Linux, or Task Scheduler / Service Control Manager on Windows) created by `leapmux daemon <mode> start` or `enable` to run LeapMux automatically at login or boot. See [Starting and Stopping](/docs/admin/starting-and-stopping/).

### Solo mode

The single-user mode (`leapmux up` or `leapmux daemon solo start`) that runs a Hub and a Worker in one process for one account (`solo`). Local IPC requires no credential, while TCP requires first-password setup and login thereafter. Its bundled Worker supports connecting reachable remote machines over SSH. Contrast with **distributed mode**. See [Running LeapMux](/docs/admin/running-leapmux/) and [SSH Hosts](/docs/using/ssh-hosts/).

### SSH bridge

LeapMux's internal OpenSSH stdio transport that relays an **SSH-hosted Worker**'s Hub connection back through its **gateway Worker** (or a foreground `leapmux ssh bridge` CLI process) so the remote machine needs zero outbound access to the Hub. Distinct from a **Worker TCP tunnel** (`leapmux tunnel forward|connect` or Desktop **Add tunnel...**), which carries user TCP traffic inside an existing encrypted Worker channel. See [SSH Hosts](/docs/using/ssh-hosts/).

### SSH host

A reachable Linux (`amd64`/`arm64`) or Apple Silicon macOS (`arm64`) machine configured in LeapMux for zero-preinstall connection over OpenSSH, or its saved configuration record on a gateway Worker or local CLI. See [SSH Hosts](/docs/using/ssh-hosts/).

### SSH-hosted Worker

A detached LeapMux Worker automatically provisioned and started on a remote host over OpenSSH. It registers with the Hub like any other Worker, runs with `--ssh-enabled=false` (never acting as a recursive gateway), and keeps agents and terminals alive on the remote host across SSH disconnects. See [SSH Hosts](/docs/using/ssh-hosts/).

### Steering

Delivering an **input queue** item into an agent's currently running turn rather than waiting for the turn to end. The steered item moves ahead of the items that wait for the turn to end, and those items still follow when the turn ends. Trigger steering with a queue row's **Steer** button, with the send key while **Send and steer** is on (the default), or by pressing `⌘Enter` / `Ctrl+Enter` on an empty composer while the provider supports mid-turn steering. A paused queue holds every item: no steer goes through a pause. See [Coding Agents](/docs/using/coding-agents/).

### Step-up

A verification ceremony that proves a factor (password or passkey) and opens an elevation window of {{< duration elevation-window >}} on an existing session or app credential without issuing a new token:

- Browsers verify directly on the Hub.
- Distributed-mode Desktop sessions and browser-issued CLI credentials use a local loopback ceremony (`GET /oauth/authorize?step_up=...`).
- Device-code and admin-issued credentials call `POST /oauth/step-up` and approve on `/oauth/device`.

See [Security & Authentication](/docs/admin/security-and-auth/).

## T

### Tab

One piece of content inside a tile. LeapMux has seven tab types:

- **Agent** — a coding-agent chat.
- **Terminal** — an interactive shell (PTY).
- **Browser** — a live web page that a browser on the Worker renders, which you and your agents can use.
- **File** — a file viewer or git diff.
- **Image** — an image returned by a tool call, opened for zoom and pan.
- **Artifact** — a viewer for a saved revision of a report, diagram, chart, table, or file.
- **Artifacts Library** — a full-tab sortable catalog of saved artifacts with multi-select hide and restore.

Open Agent, Terminal, and Browser tabs from the tab bar. Open File tabs from the Files sidebar, Image tabs from chat tool results, and Artifact or Artifacts Library tabs from the Artifacts sidebar or chat artifact links. Double-click an Agent or Terminal tab to rename it. Close tabs with **X** or middle-click, and drag tabs between tiles and workspaces. See [Tabs & Layout](/docs/using/tabs-and-layout/), [Browser Tabs](/docs/using/browser/), and [Interactive Artifacts](/docs/using/interactive-artifacts/).

### Tile (leaf / split / grid)

A rectangular pane in a workspace's recursive tiling layout. A **leaf** tile shows a tab bar and its active tab, and can turn into a **split** (two panes) or a **grid** (`rows × cols`), nested up to depth 3 in the main layout. The last remaining tile in a workspace cannot be closed. See [Tabs & Layout](/docs/using/tabs-and-layout/).

### TOFU (trust on first use)

The key-pinning model used in two separate layers of LeapMux:

- **Worker `Noise_NK` pinning.** A client automatically stores the full public bundle after its first successful proof. Compare a changed key and its SHA-256 digest with the Worker console.
- **OpenSSH host-key TOFU (SSH hosts):** On first SSH contact, the gateway Worker prompts **Verify SSH host key** with the remote server's `SHA256:` fingerprint before recording it in `known_hosts`, and refuses changed keys (**"SSH host key changed"**) until you verify out of band and clear the old entry on the gateway with `ssh-keygen -R`.

See [Managing Workers](/docs/admin/managing-workers/#tofu-key-pinning) and [Security & Authentication](/docs/admin/security-and-auth/#ssh-hosts-and-gateways).

## W

### Worker

The execution process on a machine holding your repositories that hosts coding agents, terminals, file browsing, and git operations, keeping agent transcripts and terminal state in its local SQLite database. Workers run as a bundled Solo/Dev Worker, a **Desktop local Worker**, a standalone outbound service (`leapmux daemon worker start`, requiring zero open inbound ports), or an **SSH-hosted Worker** provisioned automatically over OpenSSH. See [Concepts & Topologies](/docs/getting-started/concepts/#kinds-of-workers), [SSH Hosts](/docs/using/ssh-hosts/), and [Managing Workers](/docs/admin/managing-workers/).

### Workspace

A container with its own title and tiling layout of tabs, owned privately by its creator. Workspaces appear in the sidebar tree and keep their layout live-synced across devices through the Hub. See [Workspaces](/docs/using/workspaces/).

### Worktree

A separate working directory of a git repository checked out to its own branch so multiple agents can edit the same repository in parallel without overwriting each other's files. Closing the last tab tied to a worktree checks for uncommitted changes before offering cleanup. See [Worktrees & Branches](/docs/using/worktrees-and-branches/).
