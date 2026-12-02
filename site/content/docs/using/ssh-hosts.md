---
title: "SSH Hosts"
description: "Connect remote Linux and macOS machines to LeapMux over SSH with zero remote pre-install, from the Web UI, LeapMux Desktop, or the CLI."
type: docs
weight: 13
---

LeapMux lets you run coding agents, terminals, file browsing, git worktrees, and TCP tunnels on any remote Linux or macOS machine that you can reach over SSH. You do not need to install LeapMux on the remote machine first.

When you connect an SSH host, LeapMux opens an OpenSSH session, installs a matching Worker binary in the remote user's home directory, starts a detached remote Worker, and relays the Worker's Hub connection over an **SSH bridge**. All browser and CLI traffic to the remote Worker stays end-to-end encrypted (`Noise_NK`), just like a manually registered Worker.

## Where OpenSSH runs

The LeapMux Hub never runs `ssh` and never stores SSH host records. Every SSH host record and OpenSSH process lives on an online SSH-capable **gateway Worker** (reached over end-to-end encrypted `Noise_NK` channels) or in your local `leapmux` CLI:

| Setup | Where `ssh` runs | Saved SSH host records |
| --- | --- | --- |
| **Local `solo` or `dev`** (Web UI, Desktop Solo, CLI) | Bundled local Worker (`--ssh-enabled=true` by default) | Stored in the bundled Worker's SQLite `worker.db` |
| **LeapMux Desktop → Remote Hub** | Opt-in local Worker on your workstation (**Preferences → Desktop → Run local Worker on this device**) | Stored in your per-account local Worker's SQLite `worker.db` |
| **Web UI or CLI → Remote Hub with a standalone Worker** | Any online Worker with `--ssh-enabled=true` (select with **Connect via Worker** or `--via-worker`) | Stored in that gateway Worker's SQLite `worker.db` |
| **CLI → Remote Hub (no online gateway Worker)** | Local `leapmux` CLI on your workstation | Stored in `<ConfigDir>/ssh-hosts.json` (`0600`) |
| **CLI without a running Hub** (`--ssh <target>`) | Local `leapmux` CLI bridging to a temporary in-process Hub | Isolated temp file; cleaned up on command exit |

{{< callout type="info" >}}
A web browser cannot launch local `ssh` processes. When you connect to a remote Hub without an online gateway Worker, enable **Run local Worker on this device** in **LeapMux Desktop** (inline from **Connect SSH host** or under **Preferences → Desktop**), register and start a standalone Worker (`leapmux daemon worker register` then `leapmux daemon worker start`), or bridge from the `leapmux` CLI (`leapmux auth login --hub <url>` then `leapmux ssh bridge <host>`).
{{< /callout >}}

## Connect an SSH host in the UI

{{% steps %}}

### Open the Connect SSH host dialog

Open the **Workers** section in the left sidebar and click the terminal-link icon (**Connect SSH host**). You can also open **Register worker** and click **Connect over SSH instead...** (when a gateway Worker is online or on LeapMux Desktop), or select **+ Connect SSH host...** at the bottom of any **Worker** selector in **New Workspace**, **New Agent**, or **New Terminal**.

If no SSH-capable Worker is online, the dialog guides you directly from where you are:

- **LeapMux Desktop (Distributed mode):** click **Run local Worker on this device** right inside **Connect SSH host** (or in **New Workspace**, **New Agent**, **New Terminal**, or **Register worker**). Once the local Worker connects, the dialog transitions straight into the form without leaving your current flow.
- **Web browser:** click **Register a worker...** to open **Register worker** (when a gateway Worker connects, click **Continue to SSH** to return straight to the SSH form), or expand **Or bridge a single host from the CLI** to copy `leapmux auth login --hub <url>` and `leapmux ssh bridge <host>`.

### Pick a gateway Worker and host

When two or more online SSH-capable Workers exist, select which gateway runs OpenSSH in **Connect via Worker**. LeapMux reads OpenSSH config (`~/.ssh/config`, following `Include` directives) on the selected gateway Worker and lists concrete host aliases in **From ~/.ssh/config**. Pick an alias, or type a target directly (`gpu-box`, `alice@10.0.0.42`, `alice@10.0.0.42:2222`, or `ssh://alice@10.0.0.42:2222`).

Set an optional **Display name**, or expand **Advanced options** to configure username, port, identity file, `ProxyJump` hop, remote data directory, binary provisioning source, transport mode (`auto`, `SSH bridge`, or `direct`), auto-connect on startup, or SSH agent forwarding (`ForwardAgent`).

### Test, verify the host key, and connect

Click **Test connection** to verify SSH reachability, remote OS and architecture, and host-key trust before connecting, or click **Save & connect** directly.

On first contact with an unknown host, LeapMux opens the **Verify SSH host key** dialog showing the host, key type, and SHA-256 fingerprint. Confirm the fingerprint against your server and click **Trust & connect** to record the key in the gateway Worker's OpenSSH `known_hosts` file and finish connecting.

Once connected, the host appears in the **Workers** sidebar with a green status dot and an **SSH** badge. When more than one gateway Worker exists, LeapMux labels SSH hosts with `via <gateway>` in the sidebar, context menu, and Worker selector. Use the connected SSH Worker everywhere you use a normal Worker: workspaces, coding agents, terminals, file browser, git diff and worktrees, and desktop tunnels.

{{% /steps %}}

## Manage SSH hosts from the CLI

Use `leapmux ssh` to inspect, connect, disconnect, and remove SSH hosts. The CLI routes commands over E2EE to your online SSH gateway Worker automatically when one gateway (or one auto-registered local gateway) is online. Pass `--via-worker <worker>` to pick a specific gateway Worker when multiple gateways are online:

```bash
# List concrete aliases from ~/.ssh/config on your gateway Worker
leapmux ssh config list

# Test SSH reachability and print the remote platform and host-key status
leapmux ssh test gpu-box

# Record an unknown host key in known_hosts (interactive prompt, or --yes)
leapmux ssh trust gpu-box

# Connect and wait until the remote Worker is online
leapmux ssh connect gpu-box --name "GPU Box" --auto-connect

# Target a specific gateway Worker when multiple gateways are online
leapmux ssh connect gpu-box --via-worker name:workstation

# List saved SSH hosts or inspect one host
leapmux ssh list
leapmux ssh get gpu-box

# Disconnect the SSH bridge while keeping remote agents and terminals running
leapmux ssh disconnect gpu-box

# Reconnect and re-attach to the running remote tabs
leapmux ssh reconnect gpu-box

# Remove a saved SSH host record (add --stop-worker to stop the remote daemon)
leapmux ssh remove gpu-box
```

### Run any CLI command against an SSH host

Pass `--ssh <target>` or `--worker ssh:<target>` to any control command. LeapMux reuses the linked online Worker if the SSH host is already connected, or connects and bootstraps it automatically when needed:

```bash
# Inspect files and git status on a remote host
leapmux file list /srv/app --ssh gpu-box
leapmux git status --dir /srv/app --ssh gpu-box

# Launch a coding agent or shell terminal and wait for completion
leapmux agent open --ssh gpu-box --provider claude --dir /srv/app --message "Summarize failing tests" --wait
leapmux terminal open --ssh gpu-box --dir /srv/app --command "make test; exit" --wait --exit

# Forward a remote TCP port over the encrypted Worker channel
leapmux tunnel forward 5432:127.0.0.1:5432 --ssh gpu-box

# Target an SSH host via the worker selector form
leapmux worker info ssh:gpu-box
leapmux worker ping ssh:gpu-box
```

To set a default SSH host for a shell session or outside a tab, set `LEAPMUX_SSH=gpu-box` or run `leapmux context use --ssh gpu-box`. Clear the saved default with `leapmux context clear --field ssh`.

### Run against an SSH host without a Hub (standalone mode)

If no LeapMux Hub is running, `leapmux` can still run commands over `--ssh <target>`. Read commands, `file`, `git`, `worktree`, `tunnel`, `skill`, `worker`, `rpc`, and `--wait` runs (`agent open --wait`, `terminal open --wait`) automatically start an in-process local Hub for the duration of the command:

- The temporary Hub listens only on a private local IPC socket — it opens no TCP port.
- The remote Worker stores its state under `~/.local/share/leapmux/ssh-worker/ephemeral/<run-id>/`, leaving any persistent remote Worker state untouched.
- When the command exits, LeapMux stops the ephemeral Worker and deletes its ephemeral directory on the remote host.

Commands that create persistent tabs without `--wait` (such as `leapmux agent open --ssh gpu-box` without `--wait`) refuse standalone mode and instruct you to start a Hub with `leapmux up` or pass `--wait`.

### Keep an SSH bridge running without a gateway Worker (`ssh bridge`)

When you use the CLI against a remote Hub without an online SSH-capable gateway Worker, your workstation owns the OpenSSH connection. For long-lived sessions where multiple CLI commands or browser tabs share one SSH host, start a foreground SSH bridge on your workstation:

```bash
leapmux ssh bridge gpu-box
```

The command bootstraps the remote Worker if needed, holds the SSH bridge open until you press `Ctrl+C`, and disconnects cleanly without stopping running remote tabs.

## Zero-install Worker provisioning

During `connect`, LeapMux probes the remote host over OpenSSH (`uname -s`, `uname -m`, writable home directory, `exec` capability, and download tools) and provisions a matching `leapmux` binary into `~/.local/share/leapmux/ssh-worker/bin/<version>/leapmux` (or your custom `--remote-dir`). Remote Workers started over SSH default to `--ssh-enabled=false` so they do not act as recursive SSH gateways unless explicitly configured.

With `--binary-source=auto` (the default), LeapMux tries these sources in order:

1. **Override binary (`LEAPMUX_SSH_WORKER_BINARY` on the gateway Worker, or CLI `--worker-binary` in local fallback / `ssh bridge`):** uploads the specified local executable after checking its ELF or Mach-O architecture header against the remote platform.
2. **Cached remote binary:** reuses an already cached remote binary whose version matches the gateway Worker.
3. **Existing binary on remote `PATH`:** reuses a compatible `leapmux` binary already installed on the remote host.
4. **Same-platform local upload:** if the gateway host and remote host share the same OS and CPU architecture, uploads the gateway's `leapmux` binary over SSH (`gzip` compressed when available) — working even on air-gapped remote machines with no internet access.
5. **Verified HTTPS release download:** downloads the matching platform archive from the HTTPS release index, verifies its SHA-256 checksum, and installs it atomically (HTTP URLs are always refused).

You can override this order with `--binary-source`:

- `auto` — run the waterfall above.
- `upload` — upload a local binary over SSH (ideal for air-gapped hosts).
- `download` — download only from the verified HTTPS release index.
- `existing` — require a matching `leapmux` binary already present on the remote host.

## Disconnect resilience and transport modes

The remote Worker runs as a detached daemon under `~/.local/share/leapmux/ssh-worker/hubs/<hub-hash>/`. Its agents, terminals, and transcripts live in that remote Worker, independent of the SSH process:

- **Laptop sleep or network drop:** the SSH bridge closes, and the Worker appears offline until LeapMux reconnects the SSH bridge automatically with exponential backoff. Running remote agents and terminals stay alive and re-attach when the bridge returns.
- **Explicit disconnect:** **Disconnect SSH** (or `leapmux ssh disconnect <host>`) closes the SSH bridge while keeping the remote Worker and its tabs running. To terminate the remote Worker daemon and its tabs, check **Stop remote Worker daemon** in the **Remove SSH host** dialog, or pass `--stop-worker` to `leapmux ssh disconnect` or `leapmux ssh remove`.
- **Transport modes:**
  - **Auto** (default) — uses the SSH bridge so the remote machine needs zero outbound access to your Hub.
  - **SSH bridge** — forces traffic through the framed OpenSSH stdio bridge (`leapmux _ssh-bridge`).
  - **Direct** — configures the remote Worker to dial the Hub's public URL directly after SSH bootstrap, requiring no long-lived SSH session once started.

## Host-key verification and security model

LeapMux delegates SSH authentication and host-key verification to OpenSSH under `BatchMode=yes`. It honors `StrictHostKeyChecking` from the gateway Worker's `~/.ssh/config`, while blocking `StrictHostKeyChecking` and `UserKnownHostsFile` overrides in `extra_ssh_options`:

- **Default (`ask` / `yes`, Trust on first use):** an unknown host key never connects silently. The UI displays the fingerprint in **Verify SSH host key**; the CLI prompts on a TTY or instructs you to run `leapmux ssh trust <target>` (or pass `--trust-host-key` for automated scripts).
- **Changed host key (`ask`, `yes`, or `accept-new`):** if a host presents a key that differs from `known_hosts`, LeapMux refuses the connection and shows the exact `ssh-keygen -R` command to inspect and clear the old entry after out-of-band verification. Neither the UI nor `--trust-host-key` bypasses a changed host key.
- **`StrictHostKeyChecking accept-new`:** when configured in the gateway's `~/.ssh/config`, OpenSSH automatically trusts and records unknown host keys in `known_hosts` while still refusing changed host keys.
- **`StrictHostKeyChecking no` / `off`:** when configured in the gateway's `~/.ssh/config` (for example, ephemeral cloud hosts paired with `UserKnownHostsFile /dev/null`), LeapMux skips the host-key prompt for that host without weakening strict checking on other hosts or `ProxyJump` hops.
- **Strict option validation:** LeapMux rejects option injection in targets, usernames, jump hosts, and extra `-o` options. Only safe transport and keepalive OpenSSH options are permitted; command-executing options such as `ProxyCommand`, `LocalCommand`, and `KnownHostsCommand` are always rejected.
- **Identity file confinement:** Gateway-Worker-supervised SSH connections always restrict custom identity file paths to `~/.ssh` (resolving symlinks before every `ssh` invocation). Local CLI fallback (`ssh bridge` or zero-gateway mode) permits any local identity file path.
- **Agent forwarding off by default:** LeapMux passes `ForwardAgent=no` unless you explicitly enable **Forward SSH agent** (`--forward-agent`). Enable it only for trusted machines, because remote processes can use your forwarded SSH agent while the bridge is connected.
- **Zero-knowledge Hub and zero session leakage:** SSH host records and OpenSSH processes live only on your gateway Worker and travel over `Noise_NK` E2EE channels. The SSH bridge allowlist exposes only Worker connector and channel endpoints, strips browser `Cookie` and proxy headers, and never attaches local Solo IPC privileges to bridged connections.

## Related chapters

- [CLI Guide](/docs/using/cli-guide/) — global flags, selectors, waits, and tunnels.
- [Workers & Events Command Reference](/docs/reference/commands/workers-and-events/) — complete flag tables for `leapmux ssh`.
- [Managing Workers](/docs/admin/managing-workers/) — manual Worker registration, Worker `--ssh-enabled` gateway policy, and TOFU key pinning.
- [Configuration Reference](/docs/admin/configuration-reference/) — Worker `ssh_enabled` and `LEAPMUX_WORKER_SSH_ENABLED`.
