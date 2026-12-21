---
title: "Install, Desktop & Services"
description: "Fixes for LeapMux installation, Desktop app launcher, macOS Full Disk Access, background OS services, Docker containers, ports, and reaching the UI."
type: docs
weight: 1
---

Fixes for installing LeapMux, launching the Desktop app, running background OS services, running Docker containers, and binding ports.

## Desktop launcher & macOS permissions

### macOS Full Disk Access required

**Symptom**
Selecting **Solo** in LeapMux Desktop on macOS shows a **Full Disk Access Required** card instead of opening a workspace.

**Cause**
Solo mode runs a local Worker that browses directories inside your home folder. macOS blocks access to protected folders until you grant Full Disk Access to LeapMux Desktop. Distributed mode connects to a remote Hub and does not require Full Disk Access unless you enable **Run local Worker on this device** in **Preferences → Desktop** (which also needs Full Disk Access to read protected folders on your Mac and displays a reminder banner with an **Open Settings** button when missing).

**Fix**
Click **Open System Settings** on the card, enable **LeapMux Desktop** under **Privacy & Security → Full Disk Access**, and wait a few seconds. The app detects the permission change and restarts itself. See [Installation](/docs/getting-started/installation/).

### Desktop CLI symlink missing on macOS

**Symptom**
Running `leapmux` in a terminal prints `command not found` after installing LeapMux Desktop.

**Cause**
On macOS, LeapMux Desktop installs `leapmux` and `lmx` into `~/.local/bin` only after you turn on **Terminal** in **Preferences → Developer tools** (or accept the first-run **Set Up** prompt) and open a new shell so `~/.local/bin` is on your `PATH`. (On Linux, the `.deb` package installs `/usr/bin/leapmux` automatically, and on Windows, the `.msi` installer installs `cli\leapmux.exe` and adds it to your user `PATH`; only the Linux `.AppImage` bundles no CLI binary.)

**Fix**
Open **Preferences → Developer tools** in LeapMux Desktop on macOS, turn on **Terminal**, and open a new shell (see [Set up developer tools](/docs/using/cli-guide/#set-up-developer-tools)), or install the standalone `leapmux` binary from the [Download page](/download/).

## Background service

These entries apply to instances managed with `leapmux daemon <mode> start` (or `leapmux up`). Run `leapmux daemon <mode> status` with the instance's `--data-dir` or `--config` to inspect process state, the last failure, and the log path. See [Starting and Stopping](/docs/admin/starting-and-stopping/).

### Startup wait expired

**Symptom**
`start` or `restart` prints `Startup wait expired` and notes that startup may continue.

**Cause**
LeapMux did not become ready within `--timeout` (60 seconds by default). First-run database migrations or a slow external database can exceed 60 seconds while the service continues starting.

**Fix**
Run `leapmux daemon <mode> status` until the instance reports `running` or `failed`. Pass a longer `--timeout` (for example `--timeout 3m`) for slow initial starts.

### Login startup fails on headless Linux

**Symptom**
`start` fails and reports that login startup requires an active desktop session or recommends boot startup.

**Cause**
On Linux, `--startup=login` attaches to a graphical user session. An SSH shell does not have one.

**Fix**
Use boot startup, which runs even when nobody is logged in:

```bash
leapmux daemon hub start --startup=boot
```

Linux checks for a graphical session before stopping the old instance. Boot startup requires `sudo` to start even an installed unit, and to install or remove it. The service runs as your account.

### Script fails on noninteractive setup

**Symptom**
`start` or `enable` fails in a script and reports that noninteractive setup requires `--startup=login` or `--startup=boot` and `--yes`.

**Cause**
The first `start` prompts interactively for startup timing and configuration consent.

**Fix**
Pass both flags explicitly:

```bash
leapmux daemon worker start --startup=boot --yes
```

`--yes` cannot supply an account password, grant a logon right or approve elevation. Prepare OS permissions separately. If authorization fails before shutdown, the old instance stays up. If a grant expires after shutdown begins, the noninteractive command can fail and leave the instance stopped. Check status before starting it again.

### Service fails after Windows password change

**Symptom**
`start` or `status` reports that Windows rejected the account password as incorrect or expired.

**Cause**
Windows stores a copy of your account password to launch the scheduled task or service, and that stored password is now stale.

**Fix**
Check `status` first. Stop a running instance before repair. Run `leapmux daemon <mode> enable` and enter your new Windows password when prompted. Approve the required batch or service logon right if appropriate. Start the same instance. An unchanged definition alone cannot establish that Windows still accepts its saved password.

### Service definition missing or modified

**Symptom**
`status` reports that the native OS service definition is missing or differs from the saved configuration.

**Cause**
An external cleanup tool or manual edit modified or removed the launchd, systemd, or Windows service definition.

**Fix**
Run `leapmux daemon <mode> enable` to rewrite the native service entry from the saved configuration.

### Shutdown could not be confirmed

**Symptom**
`stop` prints `Shutdown could not be confirmed.`

**Cause**
The instance did not finish closing databases and stopping agents within `--timeout` (3 minutes by default).

**Fix**
Run `leapmux daemon <mode> status` and `leapmux daemon <mode> logs` with the original `--config` and `--data-dir`. A timeout ends the wait. Shutdown can continue. Verify which instance is running before retrying. If shutdown finished and startup failed, correct the reported cause and run `start` with the same selectors.

### Command refuses while instance is running

**Symptom**
`start` says the instance is already running, or `disable` / `daemon worker deregister` refuses because the instance is running.

**Cause**
`start` only starts stopped instances, and `disable` and `daemon worker deregister` modify state that a running process holds.

**Fix**
Use `leapmux daemon <mode> restart` to restart a running instance. Run `leapmux daemon <mode> stop` before `disable` or `daemon worker deregister`.

### Data directory belongs to another instance

**Symptom**
A daemon command fails and reports that the data directory belongs to another `hub`, `worker`, `solo`, or `dev` instance.

**Cause**
Each data directory belongs to one mode and one operating-system account. Conflicts occur when two modes share a directory, another user runs against the directory, or a `hub` or `worker` subdirectory is separated from its parent `solo` or `dev` directory.

**Fix**
Give each instance its own `--data-dir`, pass the matching `--data-dir` or `--config` to every command, and run the instance under the account that created it. Moving a complete data directory to a new path is supported; see [Starting and Stopping](/docs/admin/starting-and-stopping/).

## Docker

For full container usage, see [Running LeapMux](/docs/admin/running-leapmux/).

### Container exits immediately

**Symptom**
The container exits immediately with an error stating that `LEAPMUX_MODE` must be `hub`, `worker`, `dev`, or `solo`.

**Cause**
The container entrypoint requires `LEAPMUX_MODE` to choose which daemon mode to run.

**Fix**
Set `LEAPMUX_MODE` explicitly:

```bash
docker run -p 4327:4327 -e LEAPMUX_MODE=hub \
  -v leapmux-config:/home/leapmux/.config/leapmux \
  -v leapmux-data:/home/leapmux/.local/share/leapmux \
  -v leapmux-state:/home/leapmux/.local/state/leapmux \
  ghcr.io/leapmux/leapmux:latest
```

{{< callout type="info" >}}
Use `LEAPMUX_MODE=dev` (not `solo`) for an all-in-one container reachable from your host. `solo` binds `127.0.0.1:4327` inside the container unless you override `listen` to `:4327` in `/home/leapmux/.config/leapmux/solo/solo.yaml`, whereas `dev` binds `:4327` by default.
{{< /callout >}}

### Worker container is unregistered

**Symptom**
A `LEAPMUX_MODE=worker` container exits with ``worker is unregistered: run `leapmux daemon worker register` first``.

**Cause**
The container runs `leapmux daemon worker run`, which never registers automatically. The data volume has no saved credentials under `/home/leapmux/.local/share/leapmux/worker`.

**Fix**
Run the one-shot registration container from [Running LeapMux](/docs/admin/running-leapmux/) against the same volumes, then start the Worker container again. Inspect a running Worker container with:

```bash
docker exec <container> leapmux daemon worker status
```

In a container that starts as root and switches with `LEAPMUX_UID` or `LEAPMUX_GID`, add `--user leapmux` after `docker exec`. `docker exec` runs as root there, and the files of LeapMux belong to the `leapmux` account.

### Container cannot write its data directory

**Symptom**
The container exits with `error: UID <uid> cannot write <path>`, with `Permission denied`, or with an error that a directory `belongs to account "<uid>", not this account`.

**Cause**
The container runs LeapMux as a non-root account, and another account owns a directory that you mount at `/home/leapmux/.config/leapmux` or `/home/leapmux/.local/share/leapmux`. This happens in two cases:

- A host directory belongs to your host account, and the container runs as UID 1000.
- Another UID used the volume before. LeapMux binds each data directory to the UID that created it.

**Fix**
For a host directory, choose one:

- Start the container as root with `LEAPMUX_UID` and `LEAPMUX_GID` set to the IDs of the directory's owner.
- Give UID 1000 the directory on the host, such as `sudo chown -R 1000:1000 <host-directory>`. This works only for a directory that holds no LeapMux files yet.

For a volume or a host directory that another UID used, run the container under that UID again, or start with new volumes. A change of owner does not help, because LeapMux binds its files to the UID that created them.

See [Choosing the container user](/docs/admin/running-leapmux/#choosing-the-container-user).

### Storage env vars are ignored

**Symptom**
Setting `LEAPMUX_HUB_STORAGE_TYPE=postgres` still starts the Hub with SQLite.

**Cause**
`LEAPMUX_HUB_*` environment variables map only top-level keys and do not translate underscores into nested dots (`storage.type`, `storage.postgres.dsn`).

**Fix**
Configure external storage in `/home/leapmux/.config/leapmux/hub/hub.yaml` in a container, or in `~/.config/leapmux/hub/hub.yaml` on a host (or via `--storage-type` and `--storage-postgres-dsn` flags):

```yaml
storage:
  type: postgres
  postgres:
    dsn: postgres://user:password@db:5432/leapmux?sslmode=require
```

See [Configuration Reference](/docs/admin/configuration-reference/).

## Ports, listen address, and reaching the UI

### Port 4327 already in use

**Symptom**
`hub`, `solo`, or `dev` fails to start because port `4327` is already bound.

**Cause**
Another process — often an earlier LeapMux instance — holds port `4327`.

**Fix**
Stop the conflicting process, or restart LeapMux on another port (the service persists the new flag):

```bash
leapmux daemon hub restart --listen :4400
```

In `solo` mode, keep a loopback address such as `--listen 127.0.0.1:4400`. In Docker, remap the published host port instead (`-p 4400:4327`).

### Connection refused from another machine

**Symptom**
A browser on another host gets connection refused or times out when connecting to the Hub.

**Cause**
`solo` mode binds `127.0.0.1:4327` (loopback only) by default.

**Fix**
- For single-user local use, open `http://127.0.0.1:4327` on the same machine.
- For multi-user or remote access, run `hub` or `dev` mode (both bind `:4327` with real authentication).
- If you expose `solo` mode intentionally, set the `solo` password first, add the listen address under **Preferences → Administration → Network access**, and restrict access with a firewall, VPN, or SSH tunnel. See [Security & Authentication](/docs/admin/security-and-auth/).

### Blank UI in source development

**Symptom**
The browser loads a blank page or missing assets when running LeapMux built from source.

**Cause**
Development builds reverse-proxy the UI to a separate Frontend dev server configured with `--dev-frontend`. If that server is not running, no UI assets are served.

**Fix**
Start both processes with `task dev` or `task dev-solo`, or verify that your Frontend dev server is running at the `--dev-frontend` URL. Release binaries and Docker images bundle the built Frontend and never need `--dev-frontend`.
