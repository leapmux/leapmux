---
title: "SSH Hosts"
description: "Connect reachable Linux and Apple Silicon macOS machines to LeapMux over SSH with no remote LeapMux pre-install, from the Web UI, LeapMux Desktop, or the CLI."
type: docs
weight: 10
---

Already have SSH access to a remote devbox or GPU server? Connect it from the **Workers** sidebar with no LeapMux pre-install on the remote host. LeapMux runs OpenSSH from an online **gateway Worker** (your local Solo or Desktop Worker, or a standalone Worker that holds your `~/.ssh/config` and keys), installs a matching Worker binary in the remote user's home directory, and relays the remote Worker's Hub connection over an **SSH bridge**.

The Hub never runs `ssh` and never stores SSH host records or SSH credentials. Once connected, the SSH-hosted Worker behaves like any other Worker: your agents, terminals, file diffs, git worktrees, and TCP tunnels run on the remote machine over end-to-end encrypted (`Noise_NK`) channels.

{{< video-clip src="remote-workers-ssh" alt="Animated walkthrough showing an existing outbound Worker in the sidebar, opening Connect SSH host, picking an SSH config alias, verifying its SHA-256 fingerprint, seeing the connected SSH Worker badge appear, and opening a remote terminal running git status" caption="Connect a remote machine from your SSH config, verify its host key, and launch live remote shells alongside your other Workers." >}}

## Before you start

| Requirement | Details |
| --- | --- |
| **Supported remote platforms** | `linux/amd64`, `linux/arm64`, and Apple Silicon macOS (`darwin/arm64`). Intel macOS (`darwin/amd64`) and Windows remote hosts are unsupported over SSH — register Windows or Intel macOS machines manually with [Managing Workers](/docs/admin/managing-workers/). |
| **Reachable SSH service** | Your gateway Worker (or local `leapmux` CLI) must reach the remote host over OpenSSH (`ssh` on `PATH`), directly or via `ProxyJump`. For a devbox behind NAT with no reachable SSH port, use [Connect a Remote Devbox Behind NAT](/docs/recipes/remote-devbox/). |
| **Non-interactive authentication** | LeapMux always invokes OpenSSH with `BatchMode=yes`. Password, keyboard-interactive OTP, and uncached passphrase prompts fail; use key-based authentication (with `ssh-agent` running for passphrase-protected keys). |
| **Remote directory permissions** | The remote data directory (`~/.local/share/leapmux/ssh-worker` by default) must be writable and mounted without `noexec`, unless you set **Binary source** to `Existing` and provide `leapmux` on `PATH` or `~/.local/bin/leapmux`. |
| **Coding-agent CLIs** | Install and sign in to your coding-agent CLIs (for example `claude`, `codex`, or `agy`) on the remote machine, because agents execute there. |

## Connect an SSH host in the UI

In **Desktop Solo** or `leapmux up`, your bundled local Worker is already online and ready to run OpenSSH. If you are on a remote Hub with no online SSH-capable Worker yet, see [If no SSH gateway is online](#if-no-ssh-gateway-is-online) below.

{{% steps %}}

### Open Connect SSH host

Open the **Workers** section in the left sidebar and click the terminal (`>_`) icon (**Connect SSH host**). You can also open **Register worker** and click **Connect over SSH instead...** (available when an SSH gateway Worker is online or in LeapMux Desktop Distributed mode), or choose **+ Connect SSH host...** at the bottom of any **Worker** selector in **New workspace**, **New agent**, or **New terminal**.

### Pick a gateway Worker and host

{{< screenshot src="ssh-host-dialog" alt="LeapMux Connect SSH host dialog listing aliases discovered from ~/.ssh/config and showing a green Test connection result with remote platform and detected coding agents" caption="Pick an alias discovered from your gateway Worker's ~/.ssh/config, run Test connection to check platform and installed agents, and save or connect." >}}

When two or more online SSH-capable Workers exist, select which one runs OpenSSH in **Connect via Worker** (it uses that Worker's `~/.ssh/config`, keys, and network reachability).

Pick a discovered alias under **From ~/.ssh/config**, or type a target directly (`gpu-box`, `alice@10.0.0.42`, `alice@10.0.0.42:2222`, or `ssh://alice@10.0.0.42:2222`). Leave **Display name (optional)** empty to use the alias or target, type a label, or click the refresh button next to the label to generate a random name.

- Click **Test connection** to check SSH reachability, remote OS and architecture, installed `leapmux` version, and detected coding agents without connecting.
- Click **Save** to store the SSH host record for later without connecting now.
- Click **Save & connect** to save the record and start the remote Worker immediately.

### Verify the server host key

{{< screenshot src="ssh-host-key-verify" alt="LeapMux Verify SSH host key dialog displaying the remote host, ssh-ed25519 key type, SHA-256 fingerprint, and Cancel and Trust & connect buttons" caption="On first contact with an unknown host, confirm the SHA-256 fingerprint out of band before trusting it in known_hosts." >}}

On first contact with an unknown host, LeapMux pauses and opens **Verify SSH host key** with the host, key type, and `SHA256:` fingerprint. Confirm the fingerprint against your server administrator or cloud console, then click **Trust & connect** to record that exact fingerprint in the gateway Worker's OpenSSH `known_hosts` file and finish connecting.

When **Verify SSH host key** opens during **Test connection**, the button reads **Trust & test** — clicking it records the key and re-runs the connection test while leaving the form open.

### Use the remote Worker

{{< screenshot src="workers-sidebar-ssh" alt="LeapMux Workers sidebar showing Local, outbound gpu-devbox, connected SSH Worker ml-train with an SSH badge, and offline staging-box with an Unknown host key status and inline Verify key button" caption="Connected SSH hosts appear in the Workers sidebar with a green dot and SSH badge; saved hosts awaiting verification show an inline Verify key action." >}}

Once connected, the host appears in the **Workers** sidebar with a green status dot and an **SSH** badge. Saved hosts that are offline or awaiting trust stay visible with status labels (**SSH disconnected**, **Unknown host key** with **Verify key**, or **Host key changed**).

When multiple gateways exist, LeapMux disambiguates SSH hosts with `via <gateway>` in the sidebar and on offline **SAVED SSH HOSTS** in the **Worker** selector, and shows `Gateway: <name>` in the row's context menu.

{{< screenshot src="worker-selector-ssh" alt="LeapMux Worker selector dropdown in New workspace listing online Workers including ml-train with an SSH badge, offline SAVED SSH HOSTS with an inline Connect button, and + Connect SSH host... at the bottom" caption="Pick a connected SSH Worker in New workspace, New agent, or New terminal, or connect an offline saved SSH host inline." >}}

Select the connected SSH Worker in **New workspace**, **New agent**, or **New terminal** — or click **Connect** beside an offline entry under **SAVED SSH HOSTS** to wake and select it inline.

{{% /steps %}}

## If no SSH gateway is online

A web browser cannot spawn local `ssh` processes, and the Hub never runs OpenSSH. Where `ssh` runs depends on your setup:

| Setup | Where `ssh` runs | How to start |
| --- | --- | --- |
| **Desktop Solo or `leapmux up`** | Bundled local Worker on your workstation | Ready out of the box — open **Workers → Connect SSH host**. |
| **LeapMux Desktop → Remote Hub** | Opt-in local Worker on your workstation | Click **Run local Worker on this device** inside **Connect SSH host**, **New workspace**, **New agent**, or **New terminal** (or **Use this computer instead? → Run local Worker** in **Register worker**, or toggle it in **Preferences → Desktop**). Once connected, **Connect SSH host** transitions straight into the form. |
| **Web browser → Remote Hub** | An online standalone Worker with `--ssh-enabled=true`, or a foreground `leapmux ssh bridge` on your workstation | Click **Register a worker...** in **Connect SSH host** and install a standalone Worker on a machine that holds your SSH keys (click **Continue to SSH** once it connects), or expand **Or bridge a single host from the CLI** to copy `leapmux auth login --hub <url>` and `leapmux ssh bridge <host>`. |

{{< screenshot src="ssh-setup-desktop" alt="LeapMux Connect SSH host dialog in Desktop Distributed mode with zero online Workers, showing the Run local Worker on this device card, consent text, Register another machine button, and Desktop settings button" caption="In LeapMux Desktop Distributed mode with no online gateway Worker, enable the local Worker inline without leaving Connect SSH host." >}}

{{< callout type="info" >}}
**Gateway lifetime matters for bridged hosts.** Closing **LeapMux Desktop** in Solo mode (when the tray icon is off) or quitting / signing out in Distributed mode stops the local Worker and disconnects its SSH bridges. Your remote agents and shells keep running on the remote host, but remain unreachable until the gateway comes back online.
{{< /callout >}}

## How SSH hosts work

```mermaid
flowchart LR
  FE["Frontend or CLI"]
  Hub["Hub (Identity and Ciphertext Relay)"]
  GW["Gateway Worker (Runs OpenSSH, Stores SSH Hosts)"]
  Remote["Remote Host (Detached Worker)"]

  FE <-->|"HTTPS / WebSocket"| Hub
  Hub <-->|"Outbound WebSocket + Bridged Hub Link"| GW
  GW <-->|"OpenSSH Session (SSH Bridge)"| Remote
  FE -. "End-to-End Encrypted Noise_NK (Chats, PTY, Files, TCP Tunnels)" .-> Remote
```

Do not confuse an **SSH bridge** with a **Worker TCP tunnel**:

- An **SSH bridge** is LeapMux's internal transport that carries the remote Worker's Hub connection back over OpenSSH so the remote host needs zero outbound access to the Hub.
- A **Worker TCP tunnel** (`leapmux tunnel forward`, `leapmux tunnel connect`, or LeapMux Desktop **Add tunnel...**) forwards your own TCP services (such as PostgreSQL, Jupyter, or a dev server) inside an already connected Worker's encrypted channel. See [CLI Guide — Worker connections, key pins, and tunnels](/docs/using/cli-guide/#worker-connections-key-pins-and-tunnels).

## Disconnect, reconnect, and remove

The remote Worker runs as a detached daemon under `~/.local/share/leapmux/ssh-worker/hubs/<host-key>/` (isolated per account and SSH host record). Each connected SSH host counts as a registered Worker toward `limits.max_workers_per_user`.

If your laptop sleeps or the network drops, a supervised SSH bridge reconnects automatically with exponential backoff (`1s` to `60s`, `±20%` jitter) while remote agents and terminals stay alive. Reconnect stops on permanent errors such as authentication failure or a changed host key.

{{< callout type="warning" >}}
**Removing an SSH host deregisters its linked Worker by default.** When the remote Worker is connected, deregistration tells it to exit and ends its running remote agents and terminals — even if **Stop remote Worker daemon** is unchecked. Clear **Deregister linked LeapMux Worker** in the UI (or pass `--keep-worker` in the CLI) if you want to remove only the saved SSH entry.
{{< /callout >}}

| Action | UI | CLI | SSH bridge | Remote agents & shells | Hub Worker record |
| --- | --- | --- | --- | --- | --- |
| **Disconnect** | Context menu → **Disconnect SSH** | `leapmux ssh disconnect <host>` *(requires `--stop-worker` in zero-gateway CLI mode)* | Closed *(no bridge in Direct mode)* | Keep running | Kept (appears offline unless Direct) |
| **Disconnect & stop daemon** | — | `leapmux ssh disconnect <host> --stop-worker` | Closed | Terminated | Kept (offline) |
| **Reconnect** | Context menu → **Connect SSH** / **Reconnect SSH** | `leapmux ssh reconnect <host>` | Re-opened | Re-attached live | Reused |
| **Remove (default)** | Context menu → **Remove SSH host...** (default checkboxes) | `leapmux ssh remove <host>` | Closed | Terminated if online; orphaned if disconnected | Deregistered |
| **Remove & force-stop** | Check **Stop remote Worker daemon (ends remote agents/shells)** | `leapmux ssh remove <host> --stop-worker` | Closed | Terminated over SSH | Deregistered |
| **Remove record only** | Clear **Deregister linked LeapMux Worker** | `leapmux ssh remove <host> --keep-worker` | Closed | Keep running | Kept |

## Advanced options

Expand **Advanced options** in **Connect SSH host** to customize the OpenSSH connection and bootstrap settings:

| UI field | CLI flag | Default | Effect |
| --- | --- | --- | --- |
| **Username** | `--user` | From `~/.ssh/config` or local user | Overrides the remote SSH login username. |
| **Port** | `--port` | `22` (or `~/.ssh/config`) | Overrides the SSH port (`1`–`65535`). |
| **Identity file** | `--identity` | From `~/.ssh/config` / `ssh-agent` | Private key path. Gateway Workers restrict custom paths to `~/.ssh` (symlinks resolved before every `ssh` call). |
| **ProxyJump** | `--proxy-jump` | From `~/.ssh/config` | Bastion jump host (`user@bastion[:port]`). |
| **Remote data directory** | `--remote-dir` | `~/.local/share/leapmux/ssh-worker` | Remote directory for cached binaries and detached Worker state. |
| **Transport mode** | `--transport` | `Auto` | Selects `Auto`, `SSH bridge`, or `Direct` (see [Transport modes](#transport-modes)). |
| **Binary source** | `--binary-source` | `Auto` | Controls how LeapMux obtains the remote `leapmux` binary (see [Zero-install Worker binary provisioning](#zero-install-worker-binary-provisioning)). |
| **Auto-connect when LeapMux starts** | `--auto-connect` | Off | Automatically connects this SSH host when the gateway Worker starts and receives its owner identity (at sign-in for Desktop's local Worker). |
| **Forward local SSH agent (agents inherit SSH keys)** | `--forward-agent` | Off (`ForwardAgent=no`) | Forwards the gateway's SSH agent (`-o ForwardAgent=yes`). Enable only on trusted hosts. |
| *(CLI only)* | `--ssh-option Key=Value` | — | Repeatable safe OpenSSH `-o` option from the strict allowlist (preserved if already set when editing in the UI). |

### Transport modes

| Mode | With a gateway Worker | Zero-gateway CLI (`ssh connect`) | Zero-gateway CLI (`ssh bridge`) | Remote must reach Hub URL? | Survives gateway exit? |
| --- | --- | --- | --- | --- | --- |
| **Auto** | Uses **SSH bridge** | Forces **Direct** | Uses foreground **SSH bridge** | Gateway: No · Zero-gateway `connect`: Yes | Gateway: No · Zero-gateway `connect`: Yes |
| **SSH bridge** | Framed OpenSSH stdio bridge | Refused (exit `2`; use `leapmux ssh bridge`) | Foreground OpenSSH bridge until `Ctrl+C` | No | No |
| **Direct** | Remote Worker dials the Hub's HTTP(S) URL directly after bootstrap (no SSH liveness supervision) | Remote Worker dials Hub's HTTP(S) URL directly | Not applicable | Yes | Yes |

{{< callout type="info" >}}
**Direct mode requires a reachable HTTP(S) Hub URL.** Desktop Solo listens only on local IPC, so **Direct** is refused there. In Solo daemon mode, the default `127.0.0.1:4327` listener points back at the remote host itself — use **Auto** or **SSH bridge** unless you configure a reachable `public_url`.
{{< /callout >}}

### Zero-install Worker binary provisioning

During `connect`, LeapMux probes the remote host over OpenSSH (`uname -s`, `uname -m`, writable data directory, `exec` capability, and download tools) and obtains a matching `leapmux` binary into `<remote-dir>/bin/<version>/leapmux` in this order:

| Step | Source | `auto` | `upload` | `download` | `existing` | Notes |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | **Override binary** (`LEAPMUX_SSH_WORKER_BINARY` / `--worker-binary`) | Yes | Yes | Yes | No | Checks ELF/Mach-O header against remote platform, then uploads over SSH. |
| 2 | **Cached remote binary** (`<remote-dir>/bin/`) | Yes | Yes | Yes | No | Reuses a matching version already cached on the remote host. |
| 3 | **Existing binary on remote `PATH` or `~/.local/bin/leapmux`** | Yes | No | No | Yes | Only mode supported when `<remote-dir>` is mounted `noexec`. |
| 4 | **Same-platform local upload** | Yes | Yes | No | No | Uploads the gateway's own `leapmux` binary over SSH (`gzip` compressed when available); works on air-gapped hosts of the same OS/arch. |
| 5 | **Remote HTTPS release download** | Yes | No | Yes | No | Remote host downloads from the HTTPS release index (`curl`/`wget` + `tar`) and verifies SHA-256 (HTTP URLs are refused). |
| 6 | **Gateway HTTPS download + SSH upload** | Yes | Yes | No | No | Gateway downloads and verifies the platform release locally into its cache, then uploads over SSH (supports cross-platform remote hosts without remote internet access). |

SSH-bootstrapped remote Workers always start with `--ssh-enabled=false` on the command line so they never act as recursive SSH gateways. For operator release-mirror overrides (`LEAPMUX_RELEASES_URL`, `LEAPMUX_CHANNEL`, `LEAPMUX_SSH_WORKER_BINARY`) and gateway `--ssh-enabled` policy, see [Managing Workers — SSH-hosted Workers](/docs/admin/managing-workers/#ssh-hosted-workers).

## Manage SSH hosts from the CLI

`leapmux ssh` routes commands over E2EE to your online SSH gateway Worker automatically when exactly one gateway (or exactly one auto-registered local gateway) is online. Pass `--via-worker <worker>` to pick a specific gateway when multiple gateways are online, or use `leapmux ssh bridge <host>` when no gateway Worker is online on a remote Hub:

```bash
# Discover aliases from ~/.ssh/config on your gateway Worker
leapmux ssh config list

# Test reachability, platform, existing leapmux binary, and detected agents
leapmux ssh test gpu-box

# Verify and record an unknown host key in known_hosts (interactive prompt, or --yes)
leapmux ssh trust gpu-box

# Connect and wait until the remote Worker is online
leapmux ssh connect gpu-box --name "GPU Box" --auto-connect

# List, inspect, disconnect, reconnect, or remove saved SSH hosts
leapmux ssh list
leapmux ssh get gpu-box
leapmux ssh disconnect gpu-box
leapmux ssh reconnect gpu-box
leapmux ssh remove gpu-box --keep-worker

# Hold a foreground SSH bridge against a remote Hub with no gateway Worker
leapmux ssh bridge gpu-box
```

You can also target any Worker-scoped control command directly with `--ssh <target>` or `--worker ssh:<target>` (`leapmux file list /srv/app --ssh gpu-box`, `leapmux agent open --ssh gpu-box --provider claude --wait`, `leapmux tunnel forward 5432:127.0.0.1:5432 --ssh gpu-box`). See [CLI Guide — Targeting remote SSH hosts](/docs/using/cli-guide/#targeting-remote-ssh-hosts) for targeting defaults (`LEAPMUX_SSH`, `context use --ssh`), standalone no-Hub eligibility, and in-tab limits, and [Workers & Events Command Reference](/docs/reference/commands/workers-and-events/#leapmux-ssh) for every flag.

## Host-key verification and security

LeapMux delegates SSH authentication and host-key checks to OpenSSH (`BatchMode=yes`), honors `StrictHostKeyChecking` from the gateway's `~/.ssh/config`, and blocks `StrictHostKeyChecking` and `UserKnownHostsFile` in `--ssh-option`:

| Gateway `StrictHostKeyChecking` | Unknown host key | Changed host key |
| --- | --- | --- |
| `ask` / `yes` *(default)* | Refuses silent connect. UI shows **Verify SSH host key** and pins the exact displayed fingerprint; CLI prompts on a TTY or directs you to `leapmux ssh trust <target>`. | Refuses connection; neither the UI nor `--trust-host-key` bypasses it. |
| `accept-new` | OpenSSH trusts and records new keys automatically in `known_hosts`. | Refuses connection. |
| `no` / `off` | Skips host-key check for that matching host block (for example ephemeral cloud hosts) without weakening other hosts or jump hops. | Skips host-key check for that matching host block. |

{{< screenshot src="ssh-host-key-changed" alt="LeapMux SSH host key changed refusal dialog displaying a red warning banner, presented key fingerprint, gateway ssh-keygen -R removal command, and Close button" caption="When a host presents a key that differs from known_hosts, LeapMux refuses the connection with no bypass option." >}}

When a host key changes, verify the new fingerprint independently with the server administrator before running `ssh-keygen -R <host>` **on the gateway machine** (pass `-f <file>` if using a custom `UserKnownHostsFile` or `LEAPMUX_SSH_KNOWN_HOSTS`). Note that `ProxyJump` bastion keys cannot be trusted through LeapMux's host-key dialog — trust the bastion directly in OpenSSH on the gateway first.

LeapMux stores **zero SSH secrets** in `ssh_hosts` (only connection settings and file paths; OpenSSH keeps private keys and `known_hosts` on the gateway). Every SSH host still passes **two independent TOFU checks**: OpenSSH host-key verification (`SHA256:` in `known_hosts`) and LeapMux's `Noise_NK` Worker-key pin (4-word fingerprint in IndexedDB or `pins.json`). For the dual-TOFU sequence diagram, SSH bridge allowlist, `extra_ssh_options` policy, and blast-radius threat model, see [Security & Authentication — SSH hosts and gateways](/docs/admin/security-and-auth/#ssh-hosts-and-gateways).

## Related chapters

- [CLI Guide](/docs/using/cli-guide/#targeting-remote-ssh-hosts) — `--ssh` targeting, standalone mode, in-tab rules, and Worker TCP tunnels.
- [Workers & Events Command Reference](/docs/reference/commands/workers-and-events/#leapmux-ssh) — complete flag tables for `leapmux ssh`.
- [Connect a Remote Devbox Behind NAT](/docs/recipes/remote-devbox/) — register an outbound Worker when inbound SSH is blocked.
- [Managing Workers](/docs/admin/managing-workers/#ssh-hosted-workers) — `--ssh-enabled` gateway capability policy and release-mirror overrides.
- [Security & Authentication](/docs/admin/security-and-auth/#ssh-hosts-and-gateways) — dual-TOFU trust model, bridge allowlist, and threat boundaries.
- [Troubleshooting — SSH hosts and gateways](/docs/reference/troubleshooting/workers-and-network/#ssh-hosts-and-gateways) — fixes for changed host keys, `BatchMode` auth failures, `noexec`, and unsupported platforms.
