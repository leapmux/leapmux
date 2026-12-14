---
title: "Concepts & Topologies"
description: "Choose a LeapMux deployment topology and learn how the Hub, Worker, Frontend, workspaces, worktrees, end-to-end encryption, and persistence fit together."
type: docs
weight: 4
---

Every LeapMux setup runs the same three components — **Frontend**, **Hub**, and **Worker** — with the same end-to-end encryption (E2EE). Topologies differ only in where those components run, how you sign in, and how many machines hold your repositories.

## Choose your topology

{{< tip-of-the-day >}}
Want live layout sync across devices in Solo mode? Set a `solo` password and enable Network access in Preferences.
{{< /tip-of-the-day >}}

Start with this decision tree to pick the deployment mode that fits your setup today. You can move from Solo to a Distributed Hub later without relearning the app.

```mermaid
flowchart TD
  Q1{"Single developer or team / cross-device sync?"}
  Q2{"Can your workstation SSH to remote machines?"}
  Q3{"Desktop app or background daemon?"}

  M1["Solo Desktop (local + SSH-hosted remote machines)"]
  M2["Solo Daemon: leapmux up (local + SSH-hosted remote machines)"]
  M3["Distributed Hub + Standalone Workers (behind NAT, 0 inbound ports)"]
  M4["Distributed Hub + Standalone and SSH-Hosted Workers"]

  Q1 -->|"Single developer, personal use"| Q2
  Q2 -->|"Yes, or local only"| Q3
  Q2 -->|"No (devbox behind NAT, no SSH, or Windows)"| M3
  Q3 -->|"Desktop app"| M1
  Q3 -->|"Browser or CLI service"| M2
  Q1 -->|"Team, multi-device sync, or central Hub"| M4
```

### Deployment modes compared

| Mode | Best for | Processes | Network & ports | Login |
| --- | --- | --- | --- | --- |
| **Solo Desktop** | One developer on macOS, Linux, or Windows — local repos plus reachable [SSH hosts](/docs/using/ssh-hosts/) | Bundled Hub + Worker inside **LeapMux Desktop** | Local inter-process communication (IPC) only; no TCP port opened by default | None (local OS user trust) |
| **Solo Daemon** (`leapmux up`) | One developer using a browser, CLI, or persistent local service (local + SSH hosts) | One `leapmux daemon solo` process (Hub + Worker) | Loopback `127.0.0.1:4327` plus local IPC | First browser visit sets the `solo` password |
| **Distributed (Hub + Workers)** | Remote Linux/GPU/Windows devboxes behind NAT, cross-device sync, or a team sharing one Hub | One Hub (`daemon hub`) + standalone Workers (`daemon worker`), opt-in Desktop local Worker, and/or SSH-hosted Workers | Hub listens on `:4327` behind an HTTPS reverse proxy; standalone Workers open zero inbound ports | Passwords, passkeys, OAuth/OIDC, API tokens |
| **Dev** (`leapmux daemon dev`) | All-in-one Docker or remote single-host testing | One process (Hub + Worker) | All interfaces (`:4327`) | Full authentication bootstrapped via `/setup` |

Notes on Solo Desktop:

- By default, closing the **LeapMux Desktop** window quits the app and stops its embedded sidecar's live processes. Enable **Tray icon** / **Menu bar icon** in **Preferences → Desktop** if you want closing the window to hide LeapMux to the tray while live agents and terminals keep running; use **Solo Daemon** (`leapmux up`) or **Distributed** mode when you want agents and shells to keep running across app quits or logouts.
- Cross-device layout sync requires **Network access** enabled in Solo mode or a **Distributed** Hub.
- The Linux `.AppImage` package bundles no `leapmux` CLI. Use the `.deb` package or the standalone binary on Linux if you want the control CLI or Agent Skills.

## The three components

The **Hub** and the **Worker** are roles of one Go binary (`leapmux`). The **Frontend** runs in your web browser or inside **LeapMux Desktop**.

| Component | Responsibility | Runs where | State it holds |
| --- | --- | --- | --- |
| **Frontend** | Renders workspaces, tiling layouts, agent chats, terminals, and the file browser. | Your browser or **LeapMux Desktop**. | Local client cache for fast rendering; see [Encryption & Data](/docs/admin/encryption-and-data/). |
| **Hub** | Handles sign-in, workspace metadata, layout sync, Worker registration, and encrypted traffic relay. | A central Go service (or embedded in Solo). | Central SQL database (SQLite by default, or PostgreSQL, MySQL, CockroachDB, YugabyteDB, TiDB). |
| **Worker** | Runs coding agents, pseudo-terminal (PTY) shells, file browsing, and git operations. | The machine that holds your repositories. | Its own local SQLite database and Worker identity. |

**Your repositories, agent transcripts, and terminal output live on the Worker, never on the Hub.**

The Hub relays encrypted traffic so an observing Hub cannot read agent chats, terminal output, or files. Because the Worker relies on the Hub to authenticate callers, E2EE does not protect against a compromised Hub. In addition, a web browser trusts the Hub for client code, whereas LeapMux Desktop runs its own bundled Frontend. See [Security & Authentication](/docs/admin/security-and-auth/).

### Kinds of Workers

Every Worker runs the same execution engine, but Workers differ in how they start and whether they can act as an **SSH gateway Worker** (a role that runs OpenSSH on your behalf using that machine's `~/.ssh/config` and keys):

| Worker kind | Where it runs | How it joins | Can act as an SSH gateway? | Lifetime |
| --- | --- | --- | --- | --- |
| **Bundled local Worker** | Inside `solo` or `dev` | Auto-registered on startup | Always on | Matches Desktop Solo or `leapmux up` |
| **Desktop local Worker** | Inside **LeapMux Desktop** (Distributed mode) | Opt-in toggle (**Preferences → Desktop** or inline from zero-Worker dialogs) | Always on | Runs while Desktop is open and signed in |
| **Standalone Worker** | Any Linux, macOS, or Windows host (`leapmux daemon worker`) | Single-use registration key | On by default (`--ssh-enabled=true`); configurable | Persistent OS service (login or boot) |
| **SSH-hosted Worker** | Remote `linux/amd64`, `linux/arm64`, or `darwin/arm64` host | Bootstrapped over OpenSSH by a gateway Worker or CLI | Always off (`--ssh-enabled=false`) | Detached daemon on remote host; bridged reachability follows its gateway |
| **Ephemeral CLI Worker** | Remote SSH host (`leapmux ... --ssh` without a Hub) | Temporary in-process local Hub | Always off | Removed automatically when the CLI command exits |

## Two ways to attach a remote machine

{{< tip-of-the-day >}}
Mix tabs from multiple machines in one workspace — tile local, SSH, and standalone Workers side by side.
{{< /tip-of-the-day >}}

LeapMux supports two remote-execution patterns — pick the one that fits your network:

| Criterion | SSH-hosted Worker ([SSH Hosts](/docs/using/ssh-hosts/)) | Standalone outbound Worker ([Remote Devbox](/docs/recipes/remote-devbox/)) |
| --- | --- | --- |
| **Pre-install on remote host** | None — LeapMux uploads or downloads itself over SSH | Install `leapmux`, register once, and start the service |
| **Network requirement** | Your gateway Worker (or CLI) can reach the remote host over SSH | Remote machine dials out to your Hub over HTTPS/WebSocket — **zero open inbound ports** |
| **Works with Solo mode?** | Yes (Desktop Solo and `leapmux up`) | Needs a network-reachable Hub (Distributed or exposed Hub) |
| **Supported remote OS** | `linux/amd64`, `linux/arm64`, `darwin/arm64` | Linux, macOS (Apple Silicon prebuilt; Intel macOS requires building from source), Windows |
| **Stays reachable when your laptop sleeps?** | Only with **Direct** transport to a remote Hub | Yes (runs as an independent OS service) |

In the standalone outbound model — whether one developer with two devboxes behind NAT or a fifty-person team — every Worker **dials out** to the Hub over a persistent WebSocket and reconnects automatically after network drops:

```mermaid
flowchart LR
  FE["Frontend (Desktop App or Browser)"]
  Hub["Hub (HTTPS Reverse Proxy + :4327)"]
  W1["Standalone Worker 1 (Laptop or Devbox, 0 inbound ports)"]
  W2["Standalone Worker N (GPU Box, 0 inbound ports)"]

  FE <-->|"HTTPS / WebSocket"| Hub
  Hub <-->|"Outbound WebSocket (Worker initiates)"| W1
  Hub <-->|"Outbound WebSocket (Worker initiates)"| W2
```

When you open a tab, you choose which Worker hosts it so filesystem and git operations stay local to that machine. You can mix local, standalone outbound, and SSH-hosted Workers on the same Hub and tile their tabs side by side in one workspace. A tab can run only while its hosting Worker is online.

## The object hierarchy

Everything in the LeapMux interface fits into one nested hierarchy:

- **Owner (user account)** — You own every workspace, agent, and terminal you create. Workspaces are strictly owner-only with no cross-user sharing, even on a multi-user Hub. See [Accounts & Connected Apps](/docs/using/accounts-and-apps/).
- **Workspace** — The top-level container for a unit of work, grouped under **In progress** and **Archived** in the left sidebar. See [Workspaces](/docs/using/workspaces/).
- **Tiling layout and floating windows** — Inside a workspace, the center panel arranges panes into **tiles** (a single tab bar and active view), horizontal or vertical **splits**, multi-pane **grids**, and movable **floating windows**. See [Tabs & Layout](/docs/using/tabs-and-layout/).
- **Tab** — Holds an **Agent** chat, a **Terminal** shell, a live **Browser** page, a **File** viewer or git diff, an **Image** viewer, an **Artifact** viewer, or the **Artifacts Library**. Each tab runs on a specific Worker (or reads workspace artifacts from the Hub) and can use its own linked git worktree and branch. Creating a tab saves its placement on the Hub, starts the resource on the Worker, and syncs it to your other open clients.

See [Coding Agents](/docs/using/coding-agents/), [Terminals](/docs/using/terminals/), [Browser Tabs](/docs/using/browser/), [File Browser](/docs/using/file-browser/), [Interactive Artifacts](/docs/using/interactive-artifacts/), and [Worktrees & Branches](/docs/using/worktrees-and-branches/).

## End-to-end encrypted channels

All Frontend-to-Worker traffic is **end-to-end encrypted** with a hybrid post-quantum handshake. The Hub relays ciphertext over WebSockets and cannot decrypt agent conversations, tool calls, terminal I/O, or file contents.

Each Worker keeps a persistent public key bundle. Clients automatically pin it after the first proved channel. If an announcement differs, compare the full key and SHA-256 digest with the Worker console before accepting the change.

For trust boundaries, authentication rules, handshake details, and Hub encryption at rest, see [Security & Authentication](/docs/admin/security-and-auth/), [Cryptography & Key Architecture](/docs/admin/cryptography/), and [Encryption & Data](/docs/admin/encryption-and-data/).

{{< callout type="warning" >}}
If Solo Daemon listens on a non-loopback address before setup completes, another host on that network can claim the `solo` account by setting its first password. Set the password over a trusted connection and restrict network access with a firewall, VPN, or Secure Shell (SSH) tunnel.
{{< /callout >}}

## Persistence and device sync

LeapMux keeps your work intact across disconnects and restarts:

- **Agent sessions** persist in the Worker's local database and re-attach automatically when the Worker reconnects — no manual `--resume`.
- **Terminals** stay attached across disconnects. After a Worker reboot or Solo Desktop quit ends a shell process, LeapMux restores the last screen and starts a fresh shell when you press **Enter**.
- **Workspaces, layouts, tabs, and floating windows** persist on the Hub and sync in near real time across your own windows and devices (in Distributed mode, or in Solo mode when **Network access** is enabled).

The only presence signal LeapMux tracks is which of your own windows is active, so only the window you are looking at plays turn-end notification sounds. See [Workspaces — Live sync across devices](/docs/using/workspaces/#live-sync-across-devices).

## Next steps

- [Installation](/docs/getting-started/installation/) — install the desktop app, standalone binary, or Docker image.
- [Quick Start](/docs/getting-started/quick-start/) — launch Solo mode and run two parallel agents in under five minutes.
- [Connect a Remote Devbox Behind NAT](/docs/recipes/remote-devbox/) — attach a remote Linux or GPU machine behind NAT.
- [Production Checklist](/docs/admin/production-checklist/) — prepare a Distributed Hub for daily team use.
- [Glossary](/docs/reference/glossary/) — look up LeapMux terms.
