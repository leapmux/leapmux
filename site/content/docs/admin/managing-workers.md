---
title: "Managing Workers"
description: "Administrator guide to LeapMux Workers: outbound connectivity, atomic registration, Worker state files, health and reconnects, deregistration, TOFU key pinning, and admin CLI controls."
type: docs
weight: 7
---

A **Worker** is the long-running daemon that hosts coding agents, terminals, and file access on a machine holding your repositories — a laptop, a workstation, or a remote build server. It connects *out* to a Hub over a single persistent WebSocket. This guide covers Worker connectivity, registration, data files, health and reconnects, deregistration, trust-on-first-use (TOFU) key pinning, and administrator CLI commands.

For day-to-day sidebar controls, choosing which Worker hosts a new tab, and desktop app port-forward or SOCKS5 tunnels, see [Workspaces](/docs/using/workspaces/) and [CLI Guide](/docs/using/cli-guide/). In `solo` mode, LeapMux runs and auto-registers a bundled Worker automatically; see [Running LeapMux](/docs/admin/running-leapmux/).

## How a Worker reaches a Hub

A Worker always **dials the Hub** — nothing ever connects *to* the Worker:

- Workers need **no inbound ports** and operate behind NAT, home routers, and corporate firewalls.
- Only the Hub needs a reachable address (see [Reverse Proxy](/docs/admin/reverse-proxy/)).

You supply the Hub URL once during registration:

```bash
leapmux daemon worker register --hub https://hub.example.com --registration-key <key>
```

In scripts, pass `--registration-key-stdin` in place of `--registration-key <key>`. Supply one key through a private pipe or file and close the input. This keeps the key out of process arguments. The command refuses interactive terminal input for this flag.

Supported `--hub` URL forms:

| Form | Example | When to use |
| --- | --- | --- |
| `http://` / `https://` | `https://hub.example.com` | Remote or networked Hub (standard team setup). |
| `unix:<socket-path>` | `unix:/run/leapmux/hub.sock` | Hub on the same machine over a Unix domain socket (Unix/macOS). |
| `npipe:<pipe-name>` | `npipe:leapmux-hub` | Hub on the same machine over a Windows named pipe (Windows). |

The Worker saves the Hub URL and credentials in `<data_dir>/credentials.json` and reconnects to that URL on every subsequent start. Only `daemon worker register` accepts `--hub`; to move a Worker to another Hub, [register it again](#register-a-worker-again).

## How registration works

LeapMux has no separate approval queue after a Worker connects. Presenting a valid single-use registration key authorizes and activates the Worker in one atomic transaction:

```mermaid
sequenceDiagram
    participant U as User / Admin (web app)
    participant H as Hub (reachable address)
    participant W as Worker (behind NAT / firewall)

    U->>H: 1. Mint single-use registration key
    U->>W: 2. Copy --registration-key
    W->>H: 3. Dial out with key and static public keys
    H-->>W: 4. Validate and consume key atomically (active Worker)
```

## Register a Worker

{{% steps %}}

### Mint a registration key

{{< screenshot src="register-worker-dialog" alt="LeapMux Register worker dialog showing POSIX and PowerShell shell switcher, registration and start commands, and copy buttons" caption="The Register worker dialog mints a single-use registration key and provides copy-ready POSIX or PowerShell commands." >}}

1. In the web app sidebar, click **+** on the **Workers** header (or run `leapmux worker key create`).
2. Select **POSIX** (macOS/Linux) or **PowerShell** (Windows) and copy the registration and start commands.
3. Keep the **Register worker** dialog open until registration completes. Keys live for 5 minutes and auto-extend while the dialog stays open; closing the dialog revokes the key.

When email (SMTP) is enabled on a Distributed Hub, the dialog also shows **Send Email** to deliver the commands to a remote machine (disabled until your email address is verified; the key still expires if you close the dialog before registering).

### Run the registration command on the Worker host

```bash
leapmux daemon worker register --hub https://hub.example.com --registration-key <key>
```

The command generates the Worker's long-term identity keypairs, registers them with the Hub, and writes `<data_dir>/credentials.json` (mode `0600`). It retries transient network failures for up to 5 minutes (`--timeout`) and fails immediately if the Hub rejects the key.

### Start the Worker service

```bash
leapmux daemon worker start
```

The first `start` configures login or boot startup; see [Starting and Stopping](/docs/admin/starting-and-stopping/). In Docker, run the Worker container against the same volumes instead; see [Running a Worker container](/docs/admin/running-leapmux/#running-hub-dev-and-worker-containers).

{{% /steps %}}

### Handling interrupted or refused registrations

If `daemon worker register` stops before completing (Ctrl+C or timeout), run the exact same command with the same `--hub`, `--registration-key`, and `--data-dir`. While unfinished, `<state_dir>/pending-registration.json` (mode `0600`) preserves the key and private identity material so retrying completes the same Worker without consuming the key twice.

| Error | Cause | Resolution |
| --- | --- | --- |
| Key is invalid or already consumed | Key was used, revoked, or expired. | Mint a new key, delete `<state_dir>/pending-registration.json`, and register again. |
| Account reached `max_workers_per_user` | Account hit its live Worker limit. | Deregister an unused Worker or raise `limits.max_workers_per_user`. |
| Pending registration for another Hub/key exists | Earlier attempt did not finish. | Re-run the earlier command to finish it, or check the Hub's **Workers** list and delete `pending-registration.json` before starting fresh. |
| Worker is already registered | `credentials.json` already exists. | Run `leapmux daemon worker start`, or [register it again](#register-a-worker-again). |

### Auto-registered Workers (`solo` and `dev`)

`solo` and `dev` modes auto-register their bundled local Worker without a registration key (in `dev`, after `/setup` completes). The Hub refuses to deregister an auto-registered Worker while it is connected; if its local `credentials.json` is lost, you can deregister the offline entry so the next launch registers a fresh Worker ID.

## Files in the Worker data and state directories

`--data-dir` defaults to `~/.local/share/leapmux/worker` (with matching state in `~/.local/state/leapmux/worker`). A relative path resolves against the directory of the config file, whether the file exists or not:

| File | Contents | Secret | Back up |
| --- | --- | --- | --- |
| `<data_dir>/credentials.json` | Hub URL, Worker ID, Hub auth token, and private E2EE identity keys (mode `0600`) | Yes | Yes |
| `<state_dir>/pending-registration.json` | Present only during an incomplete registration (mode `0600`) | Yes | Until registration finishes |
| `<data_dir>/worker.db` | Local SQLite database holding agent transcripts and terminal state | No | To retain local history |

The `<data_dir>/lifecycle/` directory holds the storage lock and ownership marker, while `<state_dir>/` holds saved service settings, TOFU pins (`cross-worker-pins.json`), and recent startup logs (`logs/`) — do not edit them directly.

## Register a Worker again

To move a Worker to a new Hub or replace its identity, deregister it first (when the old Hub still knows it) and register fresh. Re-registering generates a new Worker ID, so clients pin it cleanly as a new Worker without triggering a key-change warning:

```bash
leapmux daemon worker stop
leapmux daemon worker deregister
leapmux daemon worker register --hub https://hub.example.com --registration-key <new-key>
leapmux daemon worker start
```

If the old Hub no longer exists or purged the Worker, stop the Worker, delete `<data_dir>/credentials.json`, and run `daemon worker register`.

## Health, pings, and auto-reconnect

Worker **online** status reflects whether the Hub currently holds an open WebSocket stream to that Worker. The Hub probes each stream every 10 seconds (10-second timeout) and disconnects after two consecutive missed pings; the Worker also drops the stream if it receives no pings for 30 seconds.

After any transient drop (Hub restart, brief network outage, sleep), a registered Worker reconnects with exponential backoff:

| Property | Value |
| --- | --- |
| Initial retry interval | 1 second |
| Maximum interval | 180 seconds |
| Backoff multiplier | 2.0 |
| Jitter | ±20% |
| Backoff reset | Connection stays up ≥ 30 seconds |

During a graceful shutdown, the Hub suggests a delay that the Worker normally honors once before resuming normal backoff. A manual **Reconnect** for the local Desktop Worker can interrupt that delay too.

The dot in **Workers** shows whether the Hub sees the Worker online. A green dot can appear alongside **Connection interrupted** if this client is waiting to retry a subscription.

| Action | What happens |
| --- | --- |
| **Refresh Status** | Fetch the Worker list and retry this client’s waiting subscriptions for the Worker. An external daemon must connect outbound. Start it on its machine if it stopped. |
| **Retry Connection** | Retry this client’s waiting subscriptions to an online Worker and refresh the list. Other connections stay open. |
| **Reconnect** for a local Worker | In Distributed mode, skip the current retry delay for the running local Worker on this device. A connection attempt already in progress continues. |
| **Retry Local Worker** | After a local startup failure, check the saved preference and try to start the Worker only if it is still enabled. This leaves the preference unchanged. |

When the Hub reports an offline Worker online again, this client retries any waiting subscriptions for it. For a saved SSH host, see [Disconnect, reconnect, and remove](/docs/using/ssh-hosts/#disconnect-reconnect-and-remove).

{{< callout type="info" >}}
**Revocation vs. transient errors:** If the Hub reports that the Worker was deregistered or deleted, a standalone Worker clears its local credentials and exits. If the Hub refuses the Worker's pinned public keys, the Worker stops and keeps its state. For other refusals (such as proxy `401`/`403` errors), the Worker keeps retrying.
{{< /callout >}}

## Stop or restart one Worker

Open the registered Worker’s menu in **Workers**. As its owner, choose **Restart Worker…** or **Stop Worker…**. Review the affected tabs across all workspaces. Cancel if any work must continue. You cannot exclude a tab. A changed sample requires a fresh review. Work that starts during shutdown can also stop.

Agents, shells and browser sessions can end. Registration, saved credentials, key pins, tabs and saved history remain. Restarting a gateway interrupts its SSH bridges. Work on the remote hosts can continue. Restarting the remote Worker itself ends that work. **Restart Hermes Gateway…** controls a separate service.

A standalone restart loads the installed executable under the same unprivileged supervisor. A disconnected channel alone cannot establish that the process exited. LeapMux confirms a restart only after the matching replacement reconnects. If the result is unconfirmed, check status and logs on the host before another request.

While the supervisor still owns the instance between attempts, `leapmux daemon worker status` reports `starting` and exits with code zero. If the previous attempt failed, the diagnostics identify that failure and include its log excerpt when available. Check status again to see whether a replacement started or the supervisor exited.

| Worker | Availability and recovery |
| --- | --- |
| Login or boot service | Stop leaves automatic startup configured. Run `leapmux daemon worker start` on the host with the same selectors, or wait for the next eligible login or boot. |
| Foreground | Stop ends the command. Run the original command again. An external manager may restart it automatically. |
| Official container | Use the container manager to stop or change images. |
| Durable SSH | Verify the live Worker and gateway. Use [Connect SSH](/docs/using/ssh-hosts/#disconnect-reconnect-and-remove) to resume after Stop. |
| Desktop Distributed | Stop on the owning device only. Re-enable it in **Preferences → Desktop**. Restart Desktop to replace its process. |
| Solo, Desktop Solo or Dev | Manage the combined instance separately. The Hub shares its process with the Worker. |

If the Worker is offline, privileged, temporary or cannot be verified, use the host controls or restore a verified connection first. A saved SSH host alone cannot authorize a Worker operation.

## Restarting a Hermes gateway

**A gateway restart affects every served profile.** It can stop chats, bots and jobs outside LeapMux. Other clients may need to reconnect. On Linux, the service's shared cleanup can also stop commands and service processes left by other exited Hermes gateways under the same OS account. The warning identifies the selected Workers with that cleanup.

As the owner of an online Worker, choose **Restart Hermes Gateway…** in its **Workers** menu or from a Hermes tab. A tab must have a verified live connection to that service. If the tab failed to connect, use the Worker menu to check the service directly.

1. Review **This Worker**. The Worker menu can verify a gateway even when no LeapMux tab is attached. An empty list of verified tabs says nothing about external clients.
2. Choose **All Workers** to include your other online Workers with verified connected Hermes tabs. This requirement also applies to the originating Worker. Two Workers that reach the same gateway share one entry.
3. Expand **View affected gateways** to see the Worker routes, services, profiles and verified tabs. The list starts collapsed. You can exclude entire gateways in **All Workers**. If another gateway becomes unavailable, uncheck it to continue with the remaining gateways. Choose **Check Again** to include it or use another Worker for that gateway. Each selected gateway includes every profile, even profiles without a visible tab.
4. Check the impact and cleanup warnings above the list. **Restart Gateway** or **Restart N Gateways** confirms the displayed selection and cleanup in one step. A review expires after 60 seconds. Use **Check Again** if the review expires or a connection changes.

LeapMux requires a verified `hermes-gateway.service` user unit on Linux or an installed `ai.hermes.gateway` LaunchAgent on macOS. It refuses unmanaged services. On macOS 26 the loaded restart policy may be unavailable, in which case verification fails. LeapMux leaves the service configuration intact.

A busy gateway or one whose activity cannot be verified receives no restart signal. New work can delay replacement. **Ready** means a replacement serves the reviewed profiles. Check each client and reconnect any tab that needs it. **Dismiss** leaves an accepted operation running. Use **View Results** to see its outcome.

If the connection drops after approval, restart may still happen. LeapMux reports **Unconfirmed**, leaves subsequent gateways **Not attempted** and never retries automatically. Check the service and its clients on the indicated Worker before making a new decision.

## Deregistering a Worker

Deregistering tells the Hub to forget the Worker and terminate every active workspace tab and terminal running on it.

{{< screenshot src="worker-context-menu" alt="LeapMux Workers sidebar context menu for gpu-devbox showing Restart Worker, Stop Worker and Deregister" caption="Stop or restart a Worker without deregistering it. Deregister removes the registration." >}}

- **From the web app:** open the Worker's context menu and select **Deregister...** (for SSH-hosted Workers, this action is replaced by **Remove SSH host...**, which deregisters the linked Worker by default unless you clear **Deregister linked LeapMux Worker**).
- **As an administrator over RPC:**

```bash
leapmux admin worker deregister <worker>
```

- **From the Worker host:**

```bash
leapmux daemon worker stop
leapmux daemon worker deregister
```

Deregistration immediately marks the Worker `deleted` and rejects its bearer token on every Hub endpoint. An online standalone Worker receives a `DEREGISTER` instruction, clears `credentials.json`, and exits while keeping `worker.db`. An offline Worker that reconnects within the 7-day soft-delete retention window receives `worker_deleted`, clears `credentials.json`, and exits without ever holding a usable token. Run `leapmux daemon worker disable` afterward if you want to remove the OS service.

## TOFU key pinning

Each Worker generates a composite P-521, ML-KEM-1024, and SLH-DSA identity during registration. The Hub associates the bundle with the Worker ID. Browser and Desktop clients automatically pin it after the first successful signed handshake and encrypted Ping.

The `worker initialized` record on the Worker console prints the full key as `public_key_hex` and its SHA-256 digest as `key_sha256`.

{{< screenshot src="worker-key-mismatch" alt="Worker public key changed dialog showing the expected and announced full public keys and SHA-256 digests" caption="Compare the announced key and digest with the Worker console before accepting." >}}

If the browser presents a changed key, choose **Reject** until you can check the Worker host. Compare the announced key and SHA-256 digest with the console record. Reload the browser page, or restart LeapMux Desktop, and reopen the Worker to show the comparison again. Choose **Accept** and confirm only when both values match. The pin changes after the Worker proves the key. A stopped desktop tunnel can retry directly with **Verify Worker Key**.

The CLI and sibling Workers refuse an unexpected key. Compare the `presented` SHA-256 digest in the refusal with `key_sha256` for the same `worker_id` on the target Worker's console. Remove the old pin only after the digests match. The client pins the new key after a successful signed handshake and encrypted Ping.

| Pin store | List pinned Workers | Inspect a stored pin | Remove a stale pin after verification |
| --- | --- | --- | --- |
| Direct CLI on the machine that made the connection | `leapmux worker pins list` | `leapmux worker pins get <worker>` | `leapmux worker pins remove <worker>` |
| Sibling pins on the initiating Worker host | `leapmux daemon worker cross-worker-pins list` | `leapmux daemon worker cross-worker-pins get <worker-id>` | `leapmux daemon worker cross-worker-pins remove <worker-id>` |

For the direct CLI, use the same Hub as the refused connection. Pass `--hub <url>` when it used a different Hub from your CLI default. For sibling pins, select the initiating Worker instance with `--data-dir` or `--config` when needed. Use the full ID from the list for `<worker-id>`. Manage browser and Desktop pins under **Preferences → Advanced → Trusted worker keys**.

See [Cryptography & Key Architecture](/docs/admin/cryptography/#pinning-verification-and-audit) for trust stores and tunnel admission. SSH-hosted Workers also use OpenSSH host-key verification through the gateway's `known_hosts` file.

## Administrator CLI reference

Administrators manage all Workers and registration keys on a running Hub with `leapmux admin worker`:

| Command | Purpose |
| --- | --- |
| `leapmux admin worker list` | List Workers. Filters: `--user` (username, `username:<name>`, `id:<id>`, or unique 4+ character ID prefix), `--status` (`active`, `deleted`, `all`; default `active`). |
| `leapmux admin worker get <worker>` | Inspect one Worker's details (includes soft-deleted entries for audit). |
| `leapmux admin worker deregister <worker>` | Force-deregister a Worker. |
| `leapmux admin worker reg-key list` | List live registration keys (`--include-expired` includes revoked/expired keys). |
| `leapmux admin worker reg-key revoke <reg-key>` | Revoke a live registration key. |
| `leapmux admin worker reg-key purge-expired` | Hard-delete expired or revoked registration keys. |

`leapmux admin` deliberately has no `reg-key create`: registration keys are minted only by the owning user (via the **Register worker** dialog or `leapmux worker key create`).

## Tunnels (desktop app)

In **LeapMux Desktop**, right-click any online Worker you own in the sidebar and choose **Add tunnel...** (or **Delete all desktop tunnels...** on any Worker that has active desktop tunnels) to reach TCP services through that Worker's encrypted channel:

- **Port forwarding:** maps a local loopback port to a target address and port reachable from the Worker. `targetAddr` defaults to `127.0.0.1`, `bindPort` defaults to `targetPort`, and valid ports are `1`–`65535`.
- **SOCKS5:** exposes a local SOCKS5 listener (default `127.0.0.1:1080`) that dials destinations from the Worker's network.

Security invariants for desktop tunnels:

- **Loopback bind only:** The bind address must be a loopback address (`127.0.0.1` or `::1`) because the local tunnel listener is unauthenticated. Non-loopback bind addresses such as `0.0.0.0` are rejected.
- **Sign-out teardown:** In Distributed mode, signing out immediately terminates all active desktop tunnels.
- **Shared key pin:** Desktop tunnels share the account's browser Worker key pin and stop before dialing if the Worker's key changes (see [Cryptography & Key Architecture — Tunnel key trust](/docs/admin/cryptography/#tunnel-key-trust)).

## Tunnels from a tab

A process in an agent or terminal tab can open a tunnel with `leapmux tunnel forward` or `leapmux tunnel connect`. The tab's Worker carries the tunnel:

- **To another Worker:** The tab's Worker opens a dedicated end-to-end encrypted channel to that Worker, which dials the target.
- **To the tab's own Worker:** The tab's Worker dials the target directly and opens no channel. A command without `--worker` reaches this Worker.

The **Workers** section lists each such tunnel under the Worker that it reaches, with the tab that opened it and its target. Right-click the row and choose **Stop...** to end the tunnel. A tunnel from a tab also ends when its command ends or its tab closes.

## SSH-hosted Workers

You can also connect reachable Linux (`amd64`/`arm64`) and Apple Silicon macOS (`arm64`) machines over SSH without installing LeapMux beforehand. An online SSH-capable **gateway Worker** probes the remote platform over OpenSSH, provisions a matching Worker binary into the remote user's data directory, and connects the remote Worker to the Hub through an encrypted SSH bridge (or directly to the Hub's HTTP(S) URL when configured in Direct mode). The Hub never runs OpenSSH and never stores SSH host records or credentials. See [SSH Hosts](/docs/using/ssh-hosts/) for end-user setup steps, transport modes, and host-key verification.

{{< video-clip src="remote-workers-ssh" alt="Animated walkthrough showing an existing outbound Worker in the sidebar, opening Connect SSH host, picking a Linux machine from the SSH config, verifying its SHA-256 fingerprint, watching LeapMux upload and start a Worker there, and opening a terminal on it that runs uname and git status" caption="Connect SSH hosts directly from the Workers sidebar alongside standalone outbound Workers." >}}

### Worker SSH gateway capability (`--ssh-enabled`)

Whether a Worker can act as an SSH gateway depends on its Worker kind:

| Worker kind | SSH gateway capability | Configurable? |
| --- | --- | --- |
| **Standalone Worker** (`leapmux daemon worker`) | Enabled by default (`true`) | Yes — disable with `--ssh-enabled=false`, `ssh_enabled: false` in `worker.yaml`, or `LEAPMUX_WORKER_SSH_ENABLED=false`. |
| **Solo / Dev bundled Worker** | Always enabled (`true`) | Fixed at startup (no disable flag). |
| **Desktop Distributed local Worker** | Always enabled (`true`) | Fixed while the local Worker is turned on. |
| **SSH-bootstrapped remote Worker** | Always disabled (`false`) | Fixed (`--ssh-enabled=false` is passed on the command line so SSH targets never act as recursive gateways). |

Standalone Workers configured with `--ssh-enabled=false` advertise SSH support as disabled and refuse SSH discovery, probe, and connection RPCs.

### Operator provisioning environment overrides

On any gateway Worker (or the local CLI in zero-gateway mode), operators can control where SSH bootstrap obtains remote binaries and OpenSSH configuration:

| Environment variable | Purpose |
| --- | --- |
| `LEAPMUX_SSH_WORKER_BINARY` | Local `leapmux` executable uploaded first after checking its ELF or Mach-O header against the remote platform (useful for air-gapped or custom builds). |
| `LEAPMUX_RELEASES_URL` | Custom HTTPS releases base URL (default `https://leapmux.dev/releases`; HTTP URLs are always refused). |
| `LEAPMUX_CHANNEL` | Release index channel: `default`, `stable`, or `prerelease` (defaults to `prerelease` for `-dev` builds and `default` for release builds). |
| `LEAPMUX_SSH_CONFIG` | Custom OpenSSH config path read instead of `~/.ssh/config`. |
| `LEAPMUX_SSH_KNOWN_HOSTS` | Custom OpenSSH `UserKnownHostsFile` path used for host-key checks and trust writes. |

## See also

- [SSH Hosts](/docs/using/ssh-hosts/) — connect remote machines over SSH with zero pre-install.

- [Running LeapMux](/docs/admin/running-leapmux/) — run modes, bundled Workers, and Docker containers.
- [Starting and Stopping](/docs/admin/starting-and-stopping/) — running Workers as login or boot OS services.
- [Configuration Reference](/docs/admin/configuration-reference/#worker-configuration) — Worker flags, environment variables, and SQLite tuning.
- [Security & Authentication](/docs/admin/security-and-auth/) and [Cryptography & Key Architecture](/docs/admin/cryptography/) — E2EE protocol, encryption modes, and trust model.
- [Workspaces](/docs/using/workspaces/) and [CLI Guide](/docs/using/cli-guide/) — end-user Worker selection, desktop tunnels, and CLI pin commands.
