---
title: "SSH Hosts"
description: "Connect remote Linux and macOS machines to LeapMux over SSH with zero remote pre-install, from the Web UI, LeapMux Desktop, or the CLI."
type: docs
weight: 13
---

LeapMux lets you run coding agents, terminals, file browsing, git worktrees, and TCP tunnels on any remote Linux or macOS machine that you can reach over SSH. You do not need to install LeapMux on the remote machine first.

When you connect an SSH host, LeapMux opens an OpenSSH session, installs a matching Worker binary in the remote user's home directory, starts a detached remote Worker, and relays the Worker's Hub connection over an **SSH bridge**. All browser and CLI traffic to the remote Worker stays end-to-end encrypted (`Noise_NK`), just like a manually registered Worker.

## Where OpenSSH runs

LeapMux runs the `ssh` client where your SSH keys live, depending on your deployment mode:

| Setup | Where `ssh` runs | Saved SSH host records |
| --- | --- | --- |
| **Local `solo` or `dev` Hub** (Web UI, Desktop Solo, CLI) | Hub process on your workstation (`--ssh-enabled=true` by default) | Encrypted in the Hub database |
| **LeapMux Desktop → Remote Hub** (`--ssh-enabled=false`) | Local Desktop sidecar on your workstation | Stored locally on your workstation (`0600`) |
| **CLI → Remote Hub** (`--ssh-enabled=false`) | Local `leapmux` CLI on your workstation | Stored in `<ConfigDir>/ssh-hosts.json` (`0600`) |
| **Remote `hub` with `--ssh-enabled=true`** | Hub server (administrators only) | Encrypted in the Hub database |
| **CLI without a running Hub** (`--ssh <target>`) | Temporary local in-process Hub started for that command | Ephemeral; cleaned up on command exit |

{{< callout type="info" >}}
A web browser cannot launch local `ssh` processes. When you connect to a remote multi-user Hub whose `--ssh-enabled` flag is `false`, use **LeapMux Desktop** or the `leapmux` CLI on your workstation to manage SSH hosts.
{{< /callout >}}

## Connect an SSH host in the UI

{{% steps %}}

### Open the Connect SSH host dialog

Open the **Workers** section in the left sidebar and click the terminal-link icon (**Connect SSH host**). You can also open **Register worker** and click **Connect over SSH instead...**, or select **+ Connect SSH host...** at the bottom of any **Worker** selector in **New Workspace**, **New Agent**, or **New Terminal**.

### Pick a host or enter a target

LeapMux reads your OpenSSH config (`~/.ssh/config`, following `Include` directives) and lists concrete host aliases in the **From ~/.ssh/config** picker. Pick an alias, or type a target directly (`gpu-box`, `alice@10.0.0.42`, `alice@10.0.0.42:2222`, or `ssh://alice@10.0.0.42:2222`).

Expand **Advanced options** to set a custom display name, username, port, identity file, `ProxyJump` hop, remote data directory, binary provisioning source, transport mode (`auto`, `SSH bridge`, or `direct`), auto-connect on startup, or SSH agent forwarding (`ForwardAgent`).

### Test, verify the host key, and connect

Click **Test connection** to verify SSH reachability, remote OS and architecture, and host-key trust before connecting, or click **Connect** directly.

On first contact with an unknown host, LeapMux opens the **Verify SSH host key** dialog showing the host, key type, and SHA-256 fingerprint. Confirm the fingerprint against your server and click **Trust & connect** to record the key in your OpenSSH `known_hosts` file and finish connecting.

Once connected, the host appears in the **Workers** sidebar with a green status dot and an **SSH** badge. Use it everywhere you use a normal Worker: workspaces, coding agents, terminals, file browser, git diff and worktrees, and desktop tunnels.

{{% /steps %}}

## Manage SSH hosts from the CLI

Use `leapmux ssh` to inspect, connect, disconnect, and remove SSH hosts:

```bash
# List concrete aliases from ~/.ssh/config
leapmux ssh config list

# Test SSH reachability and print the remote platform and host-key status
leapmux ssh test gpu-box

# Record an unknown host key in known_hosts (interactive prompt, or --yes)
leapmux ssh trust gpu-box

# Connect and wait until the remote Worker is online
leapmux ssh connect gpu-box --name "GPU Box" --auto-connect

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

### Keep an SSH bridge running against a remote Hub (`ssh bridge`)

When you use the CLI against a remote Hub that has `--ssh-enabled=false`, your workstation owns the OpenSSH connection. For long-lived sessions where multiple CLI commands or browser tabs share one SSH host, start a foreground SSH bridge on your workstation:

```bash
leapmux ssh bridge gpu-box
```

The command bootstraps the remote Worker if needed, holds the SSH bridge open until you press `Ctrl+C`, and disconnects cleanly without stopping running remote tabs.

## Zero-install Worker provisioning

During `connect`, LeapMux probes the remote host over OpenSSH (`uname -s`, `uname -m`, writable home directory, `exec` capability, and download tools) and provisions a matching `leapmux` binary into `~/.local/share/leapmux/ssh-worker/bin/<version>/leapmux` (or your custom `--remote-dir`).

With `--binary-source=auto` (the default), LeapMux tries these sources in order:

1. **Override binary (`LEAPMUX_SSH_WORKER_BINARY` or CLI `--worker-binary`):** uploads the specified local executable after checking its ELF or Mach-O architecture header against the remote platform.
2. **Cached remote binary:** reuses an already cached remote binary whose version matches the Hub.
3. **Existing binary on remote `PATH`:** reuses a compatible `leapmux` binary already installed on the remote host.
4. **Same-platform local upload:** if the local host and remote host share the same OS and CPU architecture, uploads the local `leapmux` binary over SSH (`gzip` compressed when available) — working even on air-gapped remote machines with no internet access.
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

LeapMux delegates SSH authentication and host-key checks directly to OpenSSH (`StrictHostKeyChecking=yes` during normal connections):

- **Trust on first use (TOFU):** an unknown host key never connects silently. The UI displays the fingerprint in **Verify SSH host key**; the CLI prompts on a TTY or instructs you to run `leapmux ssh trust <target>` (or pass `--trust-host-key` for automated scripts).
- **Changed host key:** if a host presents a key that differs from `known_hosts`, LeapMux always refuses the connection and shows the exact `ssh-keygen -R` command to inspect and clear the old entry after out-of-band verification. Neither the UI nor `--trust-host-key` bypasses a changed host key.
- **Strict option validation:** LeapMux rejects option injection in targets, usernames, jump hosts, and extra `-o` options. Only safe transport and keepalive OpenSSH options are permitted; command-executing options such as `ProxyCommand`, `LocalCommand`, and `KnownHostsCommand` are always rejected.
- **Identity file confinement:** Hub-supervised and Desktop-supervised SSH connections restrict custom identity file paths to `~/.ssh` (resolving symlinks before every `ssh` invocation). The `leapmux` CLI permits any local identity file path.
- **Agent forwarding off by default:** LeapMux passes `ForwardAgent=no` unless you explicitly enable **Forward SSH agent** (`--forward-agent`). Enable it only for trusted machines, because remote processes can use your forwarded SSH agent while the bridge is connected.
- **Zero session leakage:** the Hub-side SSH bridge exposes only an allowlist of Worker connector and channel endpoints, strips browser `Cookie` and proxy headers, and never attaches local Solo IPC privileges to bridged connections.

## Related chapters

- [CLI Guide](/docs/using/cli-guide/) — global flags, selectors, waits, and tunnels.
- [Workers & Events Command Reference](/docs/reference/commands/workers-and-events/) — complete flag tables for `leapmux ssh`.
- [Managing Workers](/docs/admin/managing-workers/) — manual Worker registration, `--ssh-enabled` policy, and TOFU key pinning.
- [Configuration Reference](/docs/admin/configuration-reference/) — `ssh_enabled` and `LEAPMUX_HUB_SSH_ENABLED`.
