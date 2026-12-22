---
title: "SSH Hosts"
description: "Connect reachable Linux and Apple Silicon macOS machines to LeapMux over SSH with no remote LeapMux pre-install, from the web app, LeapMux Desktop, or the CLI."
type: docs
weight: 13
---

Already have SSH access to a remote devbox or GPU server? Connect it from the **Workers** sidebar with no LeapMux pre-install on the remote host. LeapMux runs OpenSSH from an online **gateway Worker** (your local Solo or Desktop Worker, or a standalone Worker that holds your `~/.ssh/config` and keys), installs a matching Worker binary in the remote user's home directory, and relays the remote Worker's Hub connection over an **SSH bridge**.

The Hub never runs `ssh` and never stores SSH host records or SSH credentials. Once connected, the SSH-hosted Worker behaves like any other Worker: your agents, terminals, file diffs, git worktrees, and TCP tunnels run on the remote machine over end-to-end encrypted (`Noise_NK`) channels.

{{< video-clip src="remote-workers-ssh" alt="Animated walkthrough showing an existing outbound Worker in the sidebar, opening Connect SSH host, picking a Linux machine from the SSH config, verifying its SHA-256 fingerprint, watching LeapMux upload and start a Worker there, and opening a terminal on it that runs uname and git status" caption="Connect a remote machine from your SSH config, verify its host key, and launch live remote shells alongside your other Workers." >}}

## Before you start

| Requirement | Details |
| --- | --- |
| **Supported remote platforms** | `linux/amd64`, `linux/arm64`, and Apple Silicon macOS (`darwin/arm64`). Intel macOS (`darwin/amd64`) and Windows remote hosts are unsupported over SSH — register Windows machines manually (or build from source on Intel macOS, which has no prebuilt binary) using [Managing Workers](/docs/admin/managing-workers/). |
| **Reachable SSH service** | Your gateway Worker (or local `leapmux` CLI) must reach the remote host over OpenSSH (`ssh` on `PATH`), directly or via `ProxyJump`. For a devbox behind NAT with no reachable SSH port, use [Connect a Remote Devbox Behind NAT](/docs/recipes/remote-devbox/). |
| **Authentication** | In **LeapMux Desktop** (Solo mode, or Distributed mode with the local Worker) on **OpenSSH 8.5 or newer**, **Interactive SSH authentication** is enabled by default. LeapMux prompts for encrypted key passphrases, server passwords, PAM `keyboard-interactive` challenges (including one-time codes), and FIDO2 security-key touches or PINs, and also detects your system or password-manager SSH agent (such as 1Password, Secretive, or Bitwarden). Turn off interactive prompts globally in **Preferences → Desktop** or per host under **Advanced Options** (**Require non-interactive SSH only (`BatchMode=yes`)**). Standalone gateway Workers, CLI runs, and hosts with OpenSSH older than 8.5 always run OpenSSH with `BatchMode=yes` and require key-based authentication. |
| **Remote directory permissions** | The remote data directory (`~/.local/share/leapmux/ssh-worker` by default) must be writable. A `noexec` mount works only with **Existing** and no [promoted executable](#zero-install-worker-binary-provisioning) for this host. Install `leapmux` on the remote `PATH` or at `~/.local/bin/leapmux` in that case. |
| **Coding-agent CLIs** | Install and sign in to your coding-agent CLIs (for example `claude`, `codex`, or `agy`) on the remote machine, because agents execute there. |

## Connect an SSH host in the UI

{{< tip-of-the-day >}}
Run Test Connection in Connect SSH host to check remote OS, architecture, and installed agents before connecting.
{{< /tip-of-the-day >}}

In **Desktop Solo** or `leapmux up`, your bundled local Worker is already online and ready to run OpenSSH. If you are on a remote Hub with no online SSH-capable Worker yet, see [If no SSH gateway is online](#if-no-ssh-gateway-is-online) below.

{{% steps %}}

### Open Connect SSH host

{{< tip-of-the-day >}}
Click the Workers `>_` icon or choose + Connect SSH host… in an Agent or Terminal launcher to connect a remote host.
{{< /tip-of-the-day >}}

Open the **Workers** section in the left sidebar and click the terminal (`>_`) icon (**Connect SSH host**). You can also open **Register worker** and click **Connect over SSH Instead…** (available when an SSH gateway Worker is online or in LeapMux Desktop Distributed mode), or choose **+ Connect SSH host...** at the bottom of any **Worker** selector in the **Agent** or **Terminal** launcher.

### Pick a gateway Worker and host

{{< screenshot src="ssh-host-dialog" alt="LeapMux Connect SSH host dialog listing aliases discovered from ~/.ssh/config and showing a green Test Connection result with remote platform and detected coding agents" caption="Pick an alias discovered from your gateway Worker's ~/.ssh/config, run Test Connection to check platform and installed agents, and save or connect." >}}

When two or more online SSH-capable Workers exist, select which one runs OpenSSH in **Connect via Worker** (it uses that Worker's `~/.ssh/config`, keys, and network reachability).

Pick a discovered alias under **From ~/.ssh/config**, or type a target directly (`gpu-box`, `alice@10.0.0.42`, `alice@10.0.0.42:2222`, or `ssh://alice@10.0.0.42:2222`). Leave **Display name (optional)** empty to use the alias or target, type a label, or click the refresh button next to the label to generate a random name.

- Click **Test Connection** to check SSH reachability, remote OS and architecture, installed `leapmux` version, and detected coding agents without connecting.
- Click **Save** to store the SSH host record for later without connecting now.
- Click **Save & Connect** to save the record and start the remote Worker immediately.

### Verify the server host key

{{< screenshot src="ssh-host-key-verify" alt="LeapMux Verify SSH host key dialog displaying the remote host, ssh-ed25519 key type, SHA-256 fingerprint, and Cancel and Trust & Connect buttons" caption="On first contact with an unknown host, confirm the SHA-256 fingerprint out of band before trusting it in known_hosts." >}}

On first contact with an unknown host, LeapMux pauses and opens **Verify SSH host key** with the host, key type, and `SHA256:` fingerprint. Confirm the fingerprint against your server administrator or cloud console, then click **Trust & Connect** to record the exact OpenSSH key type and Base64 public key in the gateway Worker's `known_hosts` file and finish connecting.

When **Verify SSH host key** opens during **Test Connection**, the button reads **Trust & Test** — clicking it records the key and re-runs the connection test while leaving the form open.

### Use the remote Worker

{{< screenshot src="workers-sidebar-ssh" alt="LeapMux Workers sidebar showing Local, outbound gpu-devbox, connected SSH Worker ml-train with an SSH badge, and offline staging-box with an Unknown host key status and inline Verify Key button" caption="Connected SSH hosts appear in the Workers sidebar with a green dot and SSH badge; saved hosts awaiting verification show an inline Verify Key action." >}}

Once connected, the host appears in the **Workers** sidebar with a green status dot and an **SSH** badge. Saved hosts that are offline or awaiting action stay visible with status labels (**SSH disconnected**, **Sign-in required** with **Sign In**, **Unknown host key** with **Verify Key**, or **Host key changed**).

An amber dot marks a Worker whose build differs from the Hub. The **Workers** sidebar and tabs waiting in the **Workspaces** sidebar show the same status.

| Status | Meaning | Action |
| --- | --- | --- |
| **Update available** | The gateway can install a newer build. | Select **Update** to review the target. |
| **Newer than Hub** | The Worker is newer than the Hub and the gateway has no known newer target. | Select **Details** to compare the builds. |
| **Build mismatch** | The builds differ, but LeapMux cannot confirm an upgrade. | Select **Details** to review the refresh options. |

LeapMux compares semantic versions. For the same development version, it uses the Git commit time to estimate order. Different known branches, dirty changes, or missing or equal commit times can leave the order unknown.

**Restart Worker…** ends remote agents and shells. By default, the gateway reuses the installed executable at its current path without downloading a binary. **Update** opens the same review with **Refresh remote LeapMux binary before restarting** selected.

Selecting Refresh transfers a private temporary copy before the timed review. It can use bandwidth and disk space. Check the actual build. **Downgrade & Restart** installs an older build. Unknown order can also mean a downgrade. LeapMux refuses an unsupported candidate. Cancel removes the staged copy. If cleanup cannot be confirmed, check the remote directory before retrying.

When multiple gateways exist, LeapMux disambiguates SSH hosts with `via <gateway>` in the sidebar and on offline **SAVED SSH HOSTS** in the **Worker** selector, and shows `Gateway: <name>` in the row's context menu.

{{< screenshot src="worker-selector-ssh" alt="Worker menu in the launcher with connected and saved SSH hosts" caption="Select an online Worker or connect a saved SSH host in the launcher." >}}

Create a workspace first. In **Agent** or **Terminal**, choose the connected SSH Worker. For an offline host, select **Connect** under **Saved SSH hosts**. Review the folder on that Worker before launching.

{{% /steps %}}

## If no SSH gateway is online

Restore the gateway before managing a remote Worker, even in Direct mode. Stopping the gateway closes bridges without stopping detached remote processes. Complete SSH sign-in and host-key verification separately. Review the Worker again afterward.

{{< tip-of-the-day >}}
Using the web app with no SSH-capable Worker online? Run `leapmux ssh bridge <host>` on your computer to relay an SSH Worker.
{{< /tip-of-the-day >}}

A web browser cannot spawn local `ssh` processes, and the Hub never runs OpenSSH. Where `ssh` runs depends on your setup:

| Setup | Where `ssh` runs | How to start |
| --- | --- | --- |
| **Desktop Solo or `leapmux up`** | Bundled local Worker on your workstation | Ready with no extra setup — open **Workers → Connect SSH host**. |
| **LeapMux Desktop → Remote Hub** | Opt-in local Worker on your workstation | Click **Run Local Worker on This Device** inside **Connect SSH host**, the **Agent** or **Terminal** launcher (or **Use this computer instead? → Run Local Worker** in **Register worker**, or toggle it in **Preferences → Desktop**). Once connected, **Connect SSH host** transitions straight into the form. |
| **Web browser → Remote Hub** | An online standalone Worker with `--ssh-enabled=true`, or a foreground `leapmux ssh bridge` on your workstation | Click **Register a Worker…** in **Connect SSH host** and install a standalone Worker on a machine that holds your SSH keys (click **Continue to SSH** once it connects), or expand **Or Bridge a Single Host from the CLI** to copy `leapmux auth login --hub <url>` and `leapmux ssh bridge <host>`. |

{{< screenshot src="ssh-setup-desktop" alt="LeapMux Connect SSH host dialog in Desktop Distributed mode with zero online Workers, showing the Run local Worker on this device card, consent text, Register Another Machine… button, and Desktop Settings button" caption="In LeapMux Desktop Distributed mode with no online gateway Worker, enable the local Worker inline without leaving Connect SSH host." >}}

{{< callout type="info" >}}
**Gateway lifetime matters for bridged hosts.** Closing **LeapMux Desktop** in Solo mode (when the tray icon is off) or quitting / signing out in Distributed mode stops the local Worker and disconnects its SSH bridges. Your remote agents and shells keep running on the remote host, but remain unreachable until the gateway comes back online.
{{< /callout >}}

## How SSH hosts work

When you connect an SSH host, traffic flows across three paths:

1. Your Frontend or CLI sends SSH control commands over HTTPS/WebSocket to the Hub, which relays them encrypted to your **gateway Worker**.
2. The gateway Worker runs OpenSSH to bootstrap a detached **remote Worker** and carries that Worker's Hub connection back through a framed **SSH bridge**.
3. Once registered, your Frontend or CLI opens a direct end-to-end encrypted (`Noise_NK`) channel to the remote Worker for chats, terminals, files, and TCP tunnels.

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

**Stop Worker…** stops the reviewed durable Worker and suspends automatic connection even after the gateway restarts. Choose **Connect SSH** to resume. If shutdown is unconfirmed, check the remote process first. Disconnecting a bridge alone leaves remote work running.

{{< tip-of-the-day >}}
Disconnect SSH keeps remote agents running; Remove SSH host stops them too unless you uncheck Deregister linked LeapMux Worker.
{{< /tip-of-the-day >}}

The remote Worker runs as a detached daemon under `~/.local/share/leapmux/ssh-worker/hubs/<host-key>/` (isolated per account and SSH host record). Each connected SSH host counts as a registered Worker toward `limits.max_workers_per_user`.

After sleep or a network interruption, a supervised SSH bridge retries automatically with exponential backoff (1 to 60 seconds, ±20% jitter). Remote agents and shells can keep running while the bridge is down. Background retries never open a password prompt. If the gateway needs credentials, use **Sign In** or **Sign in via SSH** on a local Desktop gateway that allows interactive authentication. For other gateways, configure credentials there. Authentication failure or a changed host key stops automatic retries.

In the **Workers** sidebar, choose the action for the connection that failed.

- Select **Retry Now** during automatic retry or after a temporary error. Select **Reconnect** beside **SSH disconnected** or **Worker offline**.
- If the host still looks connected after a reboot, open its menu and choose **Reconnect SSH**. This replaces the live bridge or the pending connection attempt immediately. In Direct mode, the gateway connects over SSH to check or start the detached Worker, which connects to the Hub itself.
- If the gateway is offline, restore its connection first. **Refresh Status** checks the Hub. It cannot send an SSH command through an offline gateway.

A manual SSH attempt replaces automatic retry. If the machine is still starting or the attempt fails, check the error and try again when the host is ready. Use **Verify Key** to review an unknown or changed host key before connecting.

### When to reset an SSH Worker’s registration

After a reboot or a network outage, use **Reconnect SSH**. An offline Worker can still have a valid registration. Reconnecting lets you return to agents and shells that are still running.

A reset helps when the remote Worker still has its credentials but the Hub no longer has the matching record. For example, restoring the Hub from a backup taken before you registered the Worker can leave the two out of sync. The gateway can reach the machine over SSH, but the Hub no longer recognizes the Worker.

When you connect from the **Workers** sidebar and the Hub reports that the registration is missing, LeapMux asks **Reset SSH Worker registration?**

{{< callout type="warning" >}}
**A reset stops the remote Worker and ends its running agents and shells.** It clears the Worker’s old credentials and tries to register the Worker again. If registration fails, the Worker may stay stopped.
{{< /callout >}}

1. Check that you’re connected to the intended Hub. Verify the host, SSH target and gateway shown in the dialog.
2. Choose **Cancel** if you need to keep work running or you’re unsure why the registration is missing. Cancel leaves the registration unchanged.
3. If you’re ready to stop the Worker and replace its registration, select **Reset Registration**, then **Confirm?**.

LeapMux checks the Hub again. If the Hub finds the registration or the check fails, LeapMux skips the reset. If the registration is still missing, the gateway opens a fresh SSH connection. This can interrupt the existing bridge and prompt for SSH credentials before registration starts.

If you lose the connection before you see the result, check the **Workers** list and the remote Worker’s status before trying again. The reset may already have succeeded.

### Removing an SSH host

{{< callout type="warning" >}}
**Removing an SSH host deregisters its linked Worker by default.** When the remote Worker is connected, deregistration tells it to exit and ends its running remote agents and terminals — even if **Stop remote Worker daemon** is unchecked. Clear **Deregister linked LeapMux Worker** in the UI (or pass `--keep-worker` in the CLI) if you want to remove only the saved SSH entry.
{{< /callout >}}

### What each action does

Direct mode has no SSH bridge.

| Action | UI | CLI | SSH bridge | Remote agents & shells | Hub Worker record |
| --- | --- | --- | --- | --- | --- |
| **Disconnect** | Context menu → **Disconnect SSH** | `leapmux ssh disconnect <host>` *(requires `--stop-worker` in zero-gateway CLI mode)* | Closed *(no bridge in Direct mode)* | Keep running | Kept (appears offline unless Direct) |
| **Disconnect & stop daemon** | — | `leapmux ssh disconnect <host> --stop-worker` | Closed | Terminated | Kept (offline) |
| **Reconnect** | **Retry Now**, **Reconnect**, or menu → **Reconnect SSH** | `leapmux ssh reconnect <host>` | Replaced if present | Reattach to work still running | Reused when valid |
| **Stop Worker** | Menu → **Stop Worker…** | — | Closed | Terminated | Kept with automatic startup suspended |
| **Restart Worker** | Menu → **Restart Worker…** | `leapmux ssh update <host> --restart-only` | UI keeps it when possible. CLI reconnect replaces it. | Terminated | Kept |
| **Update & restart** | Inline **Update** or select Refresh in **Restart Worker…** | `leapmux ssh update <host>` *(add `--restart-only` to skip binary refresh, or `--worker-binary <path>` in zero-gateway mode)* | UI keeps it when possible. CLI reconnect replaces it. | Terminated during restart | Reused (same Worker ID) |
| **Remove (default)** | Context menu → **Remove SSH host...** (default checkboxes) | `leapmux ssh remove <host>` | Closed | Terminated if online; orphaned if disconnected | Deregistered |
| **Remove & force-stop** | Check **Stop remote Worker daemon (ends remote agents/shells)** | `leapmux ssh remove <host> --stop-worker` | Closed | Terminated over SSH | Deregistered |
| **Remove record only** | Clear **Deregister linked LeapMux Worker** | `leapmux ssh remove <host> --keep-worker` | Closed | Keep running | Kept |

## Advanced options

{{< tip-of-the-day >}}
Check Auto-connect when LeapMux starts under Connect SSH host → Advanced Options (or pass `--auto-connect`) to reconnect on startup.
{{< /tip-of-the-day >}}

Expand **Advanced Options** in **Connect SSH host** to customize the OpenSSH connection and bootstrap settings:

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
| **Forward local SSH agent (agents inherit SSH keys)** | `--forward-agent` | Off (`ForwardAgent=no`) | Forwards the gateway's upstream SSH agent (`-o ForwardAgent=yes` or the upstream agent socket). LeapMux-unlocked keys are never forwarded. Enable only on trusted hosts. |
| **Require non-interactive SSH only (`BatchMode=yes`)** | — | Off | Forces OpenSSH `BatchMode=yes` for this host and disables interactive prompts even when **Interactive SSH authentication** is enabled in LeapMux Desktop. |
| *(CLI only)* | `--ssh-option Key=Value` | — | Repeatable safe OpenSSH `-o` option from the strict allowlist (preserved if already set when editing in the UI). |

### Transport modes

| Mode | With a gateway Worker | Zero-gateway CLI (`ssh connect`) | Zero-gateway CLI (`ssh bridge`) | Remote must reach Hub URL? | Survives gateway exit? |
| --- | --- | --- | --- | --- | --- |
| **Auto** | Uses **SSH bridge** | Forces **Direct** | Uses foreground **SSH bridge** | Gateway: No · Zero-gateway `connect`: Yes | Gateway: No · Zero-gateway `connect`: Yes |
| **SSH bridge** | Framed OpenSSH stdio bridge | Refused (exit `2`; use `leapmux ssh bridge`) | Foreground OpenSSH bridge until `Ctrl+C` | No | No |
| **Direct** | Remote Worker dials the Hub's HTTP(S) URL directly after bootstrap (no SSH liveness supervision) | Remote Worker dials Hub's HTTP(S) URL directly | Not applicable | Yes | Yes |

{{< callout type="info" >}}
**Direct mode requires a reachable HTTP(S) Hub URL.** Desktop Solo listens only on local IPC, so the gateway Worker refuses **Direct** mode there. In Solo daemon mode, the default `127.0.0.1:4327` listener points back at the remote host itself — use **Auto** or **SSH bridge** unless you configure a reachable `public_url`.
{{< /callout >}}

### Zero-install Worker binary provisioning

After a reviewed refresh, LeapMux installs the selected executable in a directory specific to this saved host. This is the **promoted executable**. Connect, automatic reconnect, and `leapmux ssh update --restart-only` reuse it even if you change **Binary source** to **Existing** or supply a different override. If the promoted executable is invalid or inaccessible, recovery stops. Check the remote directory permissions and mount options.

To replace a promotion, run `leapmux ssh update <host>` without `--restart-only`. With **Existing**, first update the executable on the remote host. **Existing** does not support a staged refresh from the sidebar. If the installed binary cannot support reviewed shutdown, use the host or CLI controls.

When the host has no promotion, Connect probes the remote platform, directory permissions and download tools over OpenSSH. The table gives the selection order for initial provisioning. Uploads and downloads install the binary at `<remote-dir>/bin/<version>/leapmux`.

| Step | Source | `auto` | `upload` | `download` | `existing` | Notes |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | **Override binary** (`LEAPMUX_SSH_WORKER_BINARY` / `--worker-binary`) | Yes | Yes | Yes | No | Checks ELF/Mach-O header against remote platform, then uploads over SSH. |
| 2 | **Cached remote binary** (`<remote-dir>/bin/`) | Yes | Yes | Yes | No | Reuses a matching version already cached on the remote host. |
| 3 | **Existing binary on remote `PATH` or `~/.local/bin/leapmux`** | Yes | No | No | Yes | On a `noexec` mount, select **Existing** before the first connection. |
| 4 | **Same-platform local upload** | Yes | Yes | No | No | Uploads the gateway's own `leapmux` binary over SSH (`gzip` compressed when available); works on air-gapped hosts of the same OS/arch. |
| 5 | **Remote HTTPS release download** | Yes | No | Yes | No | Remote host downloads from the HTTPS release index (`curl`/`wget` + `tar`) and verifies SHA-256 (HTTP URLs are refused). |
| 6 | **Gateway HTTPS download + SSH upload** | Yes | Yes | No | No | Gateway downloads and verifies the platform release locally into its cache, then uploads over SSH (supports cross-platform remote hosts without remote internet access). |

SSH-bootstrapped remote Workers always start with `--ssh-enabled=false` on the command line so they never act as recursive SSH gateways. For operator release-mirror overrides (`LEAPMUX_RELEASES_URL`, `LEAPMUX_CHANNEL`, `LEAPMUX_SSH_WORKER_BINARY`) and gateway `--ssh-enabled` policy, see [Managing Workers — SSH-hosted Workers](/docs/admin/managing-workers/#ssh-hosted-workers).

## Manage SSH hosts from the CLI

{{< tip-of-the-day >}}
Discover `~/.ssh/config` hosts with `leapmux ssh config list`, or pass `--ssh <target>` to any `leapmux` command to run remotely.
{{< /tip-of-the-day >}}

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

# List, inspect, disconnect, reconnect, update, or remove saved SSH hosts
leapmux ssh list
leapmux ssh get gpu-box
leapmux ssh disconnect gpu-box
leapmux ssh reconnect gpu-box
leapmux ssh update gpu-box
leapmux ssh remove gpu-box --keep-worker

# Hold a foreground SSH bridge against a remote Hub with no gateway Worker
leapmux ssh bridge gpu-box
```

You can also target any Worker-scoped control command directly with `--ssh <target>` or `--worker ssh:<target>` (`leapmux file list /srv/app --ssh gpu-box`, `leapmux agent open --ssh gpu-box --provider claude --wait`, `leapmux tunnel forward 5432:127.0.0.1:5432 --ssh gpu-box`). See [CLI Guide — Targeting remote SSH hosts](/docs/using/cli-guide/#targeting-remote-ssh-hosts) for targeting defaults (`LEAPMUX_SSH`, `context use --ssh`), standalone no-Hub eligibility, and in-tab limits, and [Workers & Events Command Reference](/docs/reference/commands/workers-and-events/#leapmux-ssh) for every flag.

## Host-key verification and security

LeapMux delegates SSH authentication and host-key checks to OpenSSH, honors `StrictHostKeyChecking` from the gateway's `~/.ssh/config`, and blocks `StrictHostKeyChecking` and `UserKnownHostsFile` in `--ssh-option`. Standalone gateway Workers, CLI runs, hosts with OpenSSH older than 8.5, and hosts with interactive authentication disabled always run with `BatchMode=yes`.

In **LeapMux Desktop** (with **Interactive SSH authentication** enabled and OpenSSH 8.5 or newer), user-initiated **Test Connection** and **Connect** / **Sign In** flows use a local-only `SSH_ASKPASS` bridge authorized by a single-use grant from the Desktop sidecar:

- **Strict TOFU separation:** Host-key confirmation prompts never route through `SSH_ASKPASS`. LeapMux rejects `SSH_ASKPASS_PROMPT=confirm` unconditionally, so an unknown host key opens **Verify SSH host key** and a changed host key is refused. The gateway's `StrictHostKeyChecking` can relax both checks, as the table below shows.
- **System and third-party SSH agents:** When no key is unlocked in LeapMux's in-memory session vault, LeapMux leaves your system or password-manager `SSH_AUTH_SOCK` and `IdentityAgent` untouched (for example 1Password, Secretive, Bitwarden, or YubiKey agents). When LeapMux unlocks a passphrase-protected key into its in-memory vault, it interposes a read-only local agent proxy (`IdentityAgent`), passes `AddKeysToAgent=no` and `UpdateHostKeys=no`, and prevents LeapMux-unlocked keys from being used over forwarded agent sessions (`ForwardAgent`).
- **Opt-in OS keyring saving:** Key passphrases default to **Until LeapMux quits** (in-memory vault) when connecting, and **Use once** during standalone **Test Connection**. Server passwords and recognized single-step or password-step PAM prompts default to **Use once**, and offer **This session** for in-memory reuse. One-time codes and hardware PINs never offer saving. When an OS keyring is available, the prompt also offers **macOS Keychain**, **Windows Credential Manager**, or **Secret Service** (omitted when unavailable). Choosing that option stores the secret in your OS keyring (never in `worker.db`) and keeps non-secret metadata in `ssh-keyring-index.json` (mode `0600`), so you can delete a host's saved passwords from the context menu (**Forget saved password**) or by removing the host. Saved passwords require a verified `known_hosts` fingerprint and exact prompt match before auto-fill.

| Gateway `StrictHostKeyChecking` | Unknown host key | Changed host key |
| --- | --- | --- |
| `ask` / `yes` *(default)* | Refuses silent connect. UI shows **Verify SSH host key** and pins the exact displayed fingerprint; CLI prompts on a TTY or directs you to `leapmux ssh trust <target>`. | Refuses connection; neither the UI nor `--trust-host-key` bypasses it. |
| `accept-new` | OpenSSH trusts and records new keys automatically in `known_hosts`. | Refuses connection. |
| `no` / `off` | Skips host-key check for that matching host block (for example ephemeral cloud hosts) without weakening other hosts or jump hops. | Skips host-key check for that matching host block, and LeapMux shows no **Host key changed** status. OpenSSH still turns off password and keyboard-interactive authentication and agent forwarding for that connection, so sign in with a key. |

{{< screenshot src="ssh-host-key-changed" alt="LeapMux SSH host key changed refusal dialog displaying a red warning banner, presented key fingerprint, gateway ssh-keygen -R removal command, and Close button" caption="When a host presents a key that differs from known_hosts, LeapMux refuses the connection with no bypass option." >}}

When a host key changes, verify the new fingerprint independently with the server administrator before running `ssh-keygen -R <host>` **on the gateway machine** (pass `-f <file>` if using a custom `UserKnownHostsFile` or `LEAPMUX_SSH_KNOWN_HOSTS`). `ProxyJump` bastion keys cannot be trusted through LeapMux's host-key dialog — trust the bastion directly in OpenSSH on the gateway first.

LeapMux stores **zero SSH secrets** in `ssh_hosts` (only connection settings and file paths; OpenSSH keeps private keys and `known_hosts` on the gateway, and opt-in saved credentials stay in your OS keyring). Every SSH host still passes **two independent identity checks**: OpenSSH verifies the key type and Base64 public key stored in `known_hosts`, while the UI displays its derived `SHA256:` fingerprint; LeapMux verifies its signed Worker channel and durable key pin. For the dual-TOFU sequence diagram, interactive authentication isolation, SSH bridge allowlist, `extra_ssh_options` policy, and isolation limits, see [Security & Authentication — SSH hosts and gateways](/docs/admin/security-and-auth/#ssh-hosts-and-gateways).

## Related chapters

- [CLI Guide](/docs/using/cli-guide/#targeting-remote-ssh-hosts) — `--ssh` targeting, standalone mode, in-tab rules, and Worker TCP tunnels.
- [Workers & Events Command Reference](/docs/reference/commands/workers-and-events/#leapmux-ssh) — complete flag tables for `leapmux ssh`.
- [Connect a Remote Devbox Behind NAT](/docs/recipes/remote-devbox/) — register an outbound Worker when inbound SSH is blocked.
- [Managing Workers](/docs/admin/managing-workers/#ssh-hosted-workers) — `--ssh-enabled` gateway capability policy and release-mirror overrides.
- [Security & Authentication](/docs/admin/security-and-auth/#ssh-hosts-and-gateways) — dual-TOFU trust model, bridge allowlist, and threat boundaries.
- [Troubleshooting — SSH hosts and gateways](/docs/reference/troubleshooting/workers-and-network/#ssh-hosts-and-gateways) — fixes for changed host keys, `BatchMode` auth failures, `noexec`, and unsupported platforms.
