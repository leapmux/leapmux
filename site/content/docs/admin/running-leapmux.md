---
title: "Running LeapMux"
description: "Administrator guide to the solo, hub, worker, and dev modes: capability matrix, launch commands, data directories, Docker, and upgrades."
type: docs
weight: 2
---

Use the `leapmux` command to run a personal workspace, a shared Hub, or a Worker that connects to a Hub. This guide covers choosing a mode, starting it, preserving its data, and running under Docker.

If you want to run LeapMux on your own machine, the desktop app or `solo` mode is all you need. For a shared team service, deploy a `hub` with separate `worker` processes following the [Production Checklist](/docs/admin/production-checklist/). For key-by-key flags and storage backends, see [Configuration Reference](/docs/admin/configuration-reference/).

Start each mode with `leapmux daemon <mode> start` (or `leapmux up` for `solo`), and stop it with `leapmux daemon <mode> stop` (or `leapmux down`). `start` installs and runs LeapMux as a background service of your operating system; see [Starting and Stopping](/docs/admin/starting-and-stopping/). Inside a container, run `leapmux daemon <mode> run` in the foreground instead; see [Running under Docker](#running-under-docker).

## Run modes overview

The modes that accept inbound connections — `solo`, `hub`, and `dev` — all default to TCP port **4327**. A `worker` only connects out to a Hub and listens on no port.

| Mode | What it runs | Default listen | Login required | Data directory |
| --- | --- | --- | --- | --- |
| `solo` | Hub + Worker in one process | `127.0.0.1:4327` (loopback only), plus any added address | Local IPC: no. Network TCP: password setup, then sign-in. | `~/.local/share/leapmux/solo/` |
| `hub` | Hub service only | `:4327` (all interfaces) | Yes — full authentication (including local IPC) | `~/.local/share/leapmux/hub/` |
| `worker` | Worker only (connects out to a Hub) | n/a (no inbound port) | Registers with the Hub via a registration key | `~/.local/share/leapmux/worker/` |
| `dev` | Hub + Worker in one process | `:4327` (all interfaces) | Yes — admin bootstrapped via `/setup` (including local IPC) | `~/.local/share/leapmux/dev/` |

Each mode reads an optional YAML config file from its config directory, for example `~/.config/leapmux/hub/hub.yaml` for the Hub. It keeps its databases, keys, and state in its data directory. Configuration and data live apart, as the XDG Base Directory specification separates them, so a config file in another place does not move the data.

### Mode capability matrix

| Capability | `solo` | `dev` | `hub` |
| --- | --- | --- | --- |
| Bundled in-process Worker | Yes | Yes | No (connect standalone Workers) |
| Multiple user accounts & open sign-up | No (single `solo` account) | Yes (`signup_enabled` on by default) | Yes (`signup_enabled` off by default) |
| External SQL databases (PostgreSQL, MySQL, etc.) | Supported | Supported | Supported |
| Credential-free local IPC (desktop app / CLI) | Yes (OS-account verified) | No | No |
| Dynamic `extra_listen_addresses` panel | Yes | No | No |
| SMTP email, account recovery & captcha | No | Yes | Yes |
| Passkeys & OAuth / OIDC sign-in providers | No | Yes | Yes |
| OAuth 2.1 app authorization | Yes | Yes | Yes |
| Standalone remote Workers can also attach | Yes | Yes | Yes |

{{< callout type="warning" >}}
While the `solo` account has no password, the first TCP caller can claim it by setting that password. Other protected RPCs remain closed. If you bind `solo` to a non-loopback address in that state, LeapMux logs a startup warning. Set the password from a trusted connection first; see [Security & Authentication](/docs/admin/security-and-auth/#solo-mode-a-reduced-threat-model).
{{< /callout >}}

### Reaching a solo Hub from another machine

Set the `solo` account's password and add the network address in **Preferences → Administration → Network access**. The Hub binds that address immediately and on every later start. From then on, every network address asks you to sign in as `solo` — `127.0.0.1` included — while the desktop app over its local socket skips sign-in. See [Network access](/docs/admin/configuration/#network-access).

Session settings apply to solo mode when you sign in over the network. For HTTPS access, follow [Reverse Proxy](/docs/admin/reverse-proxy/). Solo mode keeps one account and one password (no sign-up, passkeys, recovery, or email); switch to `hub` or `dev` mode for multiple users.

## Solo mode

Solo mode runs a personal Hub and Worker with no required configuration. By default, only your machine can connect. Set the first password when you open it in a browser; the desktop app connects over local inter-process communication (IPC) without sign-in.

```bash
leapmux daemon solo start
# Then open http://127.0.0.1:4327
```

Solo mode stores Hub data in `<data_dir>/hub/` and Worker data in `<data_dir>/worker/`. Keep both directories when moving or backing up the installation. You do not register the bundled Worker separately.

Common flags:

| Flag | Default | Meaning |
| --- | --- | --- |
| `--listen` | `127.0.0.1:4327` plus a local socket | Listen address, repeatable: TCP address or local IPC (`unix:`, `npipe:`) |
| `--data-dir` | `~/.local/share/leapmux/solo` | Data directory |
| `--log-level` | `info` | `debug`, `info`, `warn`, `error` |
| `--encryption-mode` | `post-quantum` | `post-quantum` for the bundled Worker |
| `--config` | `~/.config/leapmux/solo/solo.yaml` | Config file path |

For all supported flags and runtime settings, see [Configuration Reference](/docs/admin/configuration-reference/). The desktop app runs solo mode without opening a network port by default; see [Installation](/docs/getting-started/installation/).

## Hub mode

Hub mode runs only the Hub: authentication, workspace management, Worker registration, and the encrypted relay between Frontends and Workers. Workers connect separately (see [Running Workers](#running-workers)). Hub mode binds `:4327` on all interfaces by default and requires authentication on every transport, including local IPC.

```bash
leapmux daemon hub start
```

A fresh Hub has no users and sign-up disabled. Open it in a browser and every path shows `/setup` — the first person to register becomes the administrator (see [Accounts & Connected Apps](/docs/using/accounts-and-apps/)). You can also create the first administrator offline with [`leapmux recover create-admin`](/docs/admin/recover/), which refuses once any administrator exists.

Enable sign-up with `leapmux admin settings set signup_enabled true`, or create accounts with `leapmux admin user create`. Common Hub flags:

| Flag | Default | Meaning |
| --- | --- | --- |
| `--listen` | `:4327` plus a local socket | TCP address or local IPC URL; repeatable |
| `--data-dir` | `~/.local/share/leapmux/hub` | Data directory |
| `--storage-type` | empty (= `sqlite`) | `sqlite`, `postgres`, `mysql`, `cockroachdb`, `yugabytedb`, or `tidb` |
| `--log-level` | `info` | Log level |
| `--config` | `~/.config/leapmux/hub/hub.yaml` | Config file path |

Configure listening addresses and database connections at startup. Change account, email, session, timeout, and per-user limit settings on the running Hub with `leapmux admin settings`:

```bash
leapmux admin settings set signup_enabled true
leapmux admin settings set smtp '{"host":"smtp.example.com","port":587,"from_address":"no-reply@example.com"}'
```

By default, the Hub uses an embedded SQLite database at `<data_dir>/hub.db` and its encryption key ring at `<data_dir>/encryption.key`. For shared deployments, point it at an external database via `storage.type` and the matching DSN; see [Configuration Reference](/docs/admin/configuration-reference/#storage-backends) and [Admin CLI](/docs/admin/admin-cli/#hub-settings). For HTTPS access, place a reverse proxy in front of the Hub; see [Reverse Proxy](/docs/admin/reverse-proxy/).

## Running Workers

A standalone Worker runs as a child of a supervisor. The supervisor retains the foreground command or service identity. A sidebar restart replaces the child under the same account and reloads the installed binary. Stop ends both processes and returns from the foreground command.

Run a Worker on each machine where you want to host agents and terminals. A Worker dials out to the Hub and accepts no inbound connections, so it needs no open port or port forwarding.

Register a Worker once, then start it:

```bash
# 1. Register with a key from the Register worker dialog of the Hub.
leapmux daemon worker register --hub https://hub.example.com --registration-key YOUR_REGISTRATION_KEY

# 2. Start it as a background service.
leapmux daemon worker start
```

Registration saves the Hub URL and Worker credentials in the Worker's data directory, so `start` takes neither `--hub` nor `--registration-key`. See [Register a Worker](/docs/admin/managing-workers/#register-a-worker).

Common Worker flags:

| Flag | Default | Meaning |
| --- | --- | --- |
| `--name` | hostname | Worker display name |
| `--data-dir` | `~/.local/share/leapmux/worker` | Data directory |
| `--encryption-mode` | `post-quantum` | `post-quantum` |
| `--use-login-shell` | `true` | Wrap agent invocation in your login shell |
| `--log-level` | `info` | Log level |
| `--config` | `~/.config/leapmux/worker/worker.yaml` | Config file path |

See [Managing Workers](/docs/admin/managing-workers/) for key pinning, reconnects, and deregistration.

## Dev mode

Use `dev` mode to run a Hub and Worker together with multiple user accounts. It listens on all interfaces, requires sign-in, and enables open sign-up by default unless you override `signup_enabled`. Choose `dev` when you want both services in one process or container with multi-user authentication.

```bash
leapmux daemon dev start
```

Open the Hub in your browser and complete `/setup` to create the first administrator. The bundled Worker registers automatically after setup.

Common dev flags:

| Flag | Default | Meaning |
| --- | --- | --- |
| `--listen` | `:4327` plus a local socket | Listen address, repeatable: TCP or local IPC (`unix:`, `npipe:`) |
| `--data-dir` | `~/.local/share/leapmux/dev` | Data directory |
| `--log-level` | `info` | Log level |
| `--encryption-mode` | `post-quantum` | `post-quantum` for the bundled Worker |
| `--config` | `~/.config/leapmux/dev/dev.yaml` | Config file path |

Like `solo`, `dev` also accepts `--dev-frontend` and the three SQLite tuning flags (`--storage-sqlite-max-conns`, `--storage-sqlite-cache-size`, and `--storage-sqlite-mmap-size`) on the CLI. Configure `storage.type`, `storage.sqlite.path`, or an external database DSN in `dev.yaml` (or `solo.yaml`); see [Configuration Reference](/docs/admin/configuration-reference/).

## Running under Docker

Use the images at `ghcr.io/leapmux/leapmux` to run a Hub, a Worker, or both in one container.

### Image variants and tags

| Variant | Tags | Size | Example |
| --- | --- | --- | --- |
| Alpine (default) | `:<version>`, `:<major>`, `:latest`, `:dev` | about 180 MB | `ghcr.io/leapmux/leapmux:latest` |
| Ubuntu | `:<version>-ubuntu`, `:<major>-ubuntu`, `:latest-ubuntu`, `:dev-ubuntu` | about 380 MB | `ghcr.io/leapmux/leapmux:latest-ubuntu` |
| Alpine with a browser | `:<version>-browser`, `:<major>-browser`, `:latest-browser`, `:dev-browser` | about 1.1 GB | `ghcr.io/leapmux/leapmux:latest-browser` |
| Ubuntu with a browser | `:<version>-ubuntu-browser`, `:<major>-ubuntu-browser`, `:latest-ubuntu-browser`, `:dev-ubuntu-browser` | about 1.3 GB | `ghcr.io/leapmux/leapmux:latest-ubuntu-browser` |

Every variant supports `linux/amd64` and `linux/arm64`. The sizes are those of the unpacked `linux/arm64` images. Pin a specific `:<version>` tag for predictable deployments. `:latest` tracks releases; `:dev` tracks `main`.

### Browser images

A browser tab needs a browser on its Worker. The `-browser` variants hold one, with the system libraries that it needs and the Noto fonts, without which a page shows CJK text and emoji as boxes:

- The Alpine browser image runs Alpine's Chromium, because Chrome for Testing has no build for Alpine.
- The Ubuntu browser image runs the pinned Chrome for Testing, the version that a Worker downloads by itself elsewhere.

Each browser image sets the browser for a standalone Worker and for the bundled Worker of `solo` or `dev` alike (`LEAPMUX_WORKER_BROWSER_EXECUTABLE` and `LEAPMUX_HUB_BROWSER_EXECUTABLE`). Although the image runs LeapMux as the unprivileged `leapmux` user (UID 1000), it disables the browser sandbox (`LEAPMUX_WORKER_BROWSER_NO_SANDBOX` and `LEAPMUX_HUB_BROWSER_NO_SANDBOX`) because default Docker containers lack user namespaces. An exploit of a page therefore runs as `leapmux` inside the container, with the Worker's data and credentials, where the agents already run.

A Worker in a lean image cannot run a browser. Its browser tabs show what to install instead: on Alpine, `apk add chromium`; on Ubuntu, the missing libraries and the `apt-get install` command for them. Use a `-browser` tag to open browser tabs in a container.

### Selecting the mode and volumes

Set `LEAPMUX_MODE` to `hub`, `worker`, `dev`, or `solo`. The container keeps LeapMux's files at the default paths of its account, `leapmux`, with the same layout as on a host. The command of the container runs with the home directory of its account, whatever `HOME` you pass. The image declares `/home/leapmux` as one volume. Mount a named volume or a host directory at `/home/leapmux`, or at each of these paths, so that the files survive the replacement of the container:

| Path | Holds |
| --- | --- |
| `/home/leapmux/.config/leapmux` | The user-editable config file of each mode (`hub/hub.yaml`, `worker/worker.yaml`, …) and CLI preferences (`control/context.json`, `control/ssh-hosts.json`) |
| `/home/leapmux/.local/share/leapmux` | The data directory of each mode, with its databases (`hub.db`, `worker.db`), encryption keys, Worker credentials (`credentials.json`), and developer-tools shell init scripts (`shell/`) |
| `/home/leapmux/.local/state/leapmux` | Logs, service manifests, pending registration state, cross-worker and CLI TOFU pins, CLI credentials, and developer-tools installation identity (`installation-id`) and state (`devtools/`) |
| `/home/leapmux/.cache/leapmux` | Redownloadable Chrome for Testing (`browser/chrome/`) and SSH Worker binaries (`ssh-binaries/`) |

Configure the selected mode through `/home/leapmux/.config/leapmux/<mode>/<mode>.yaml` or its environment variables (`LEAPMUX_HUB_*` or `LEAPMUX_WORKER_*`). The file is optional. Use the YAML file for nested `storage.*` settings; see [Configuration Reference](/docs/admin/configuration-reference/). Keep the data volume even with an external database, because `encryption.key` still lives on disk.

Developer tools also writes files outside these four paths: the command directory (`~/.local/bin` or `~/bin`), the shell startup files, such as `~/.bashrc`, the Elvish init file in `~/.config/elvish/lib`, and the skill directories. A volume at `/home/leapmux` keeps those files too.

### Running Hub, Dev, and Worker containers

Publish port `4327` (or `127.0.0.1:4327:4327` behind a host reverse proxy) for `hub` or `dev`:

```bash
# Run a Hub with separate Workers.
docker run -d --name leapmux-hub --restart unless-stopped \
  -p 127.0.0.1:4327:4327 -e LEAPMUX_MODE=hub \
  -v leapmux-config:/home/leapmux/.config/leapmux \
  -v leapmux-data:/home/leapmux/.local/share/leapmux \
  -v leapmux-state:/home/leapmux/.local/state/leapmux \
  ghcr.io/leapmux/leapmux:latest

# Run a Hub and Worker together.
docker run -d --name leapmux-dev --restart unless-stopped \
  -p 4327:4327 -e LEAPMUX_MODE=dev \
  -v leapmux-config:/home/leapmux/.config/leapmux \
  -v leapmux-data:/home/leapmux/.local/share/leapmux \
  -v leapmux-state:/home/leapmux/.local/state/leapmux \
  ghcr.io/leapmux/leapmux:latest
```

Solo mode binds `127.0.0.1:4327` inside the container by default, so publishing its port does not expose it to the host. Use `dev` when you want a Hub and Worker together in a container that accepts network connections.

For a standalone Worker container, register once in a temporary container, then start the long-lived container on the same volumes. Mount `.local/state/leapmux` on both containers so `pending-registration.json`, cross-worker TOFU pins, CLI credentials, and logs persist across restarts. A command that you give after the image name runs in place of the daemon:

```bash
# 1. Register. Keep the Hub's Register worker dialog open until this finishes.
docker run --rm \
  -v leapmux-worker-config:/home/leapmux/.config/leapmux \
  -v leapmux-worker-data:/home/leapmux/.local/share/leapmux \
  -v leapmux-worker-state:/home/leapmux/.local/state/leapmux \
  ghcr.io/leapmux/leapmux:latest \
  leapmux daemon worker register \
  --hub https://hub.example.com --registration-key YOUR_REGISTRATION_KEY

# 2. Run the Worker with the saved credentials.
docker run -d --name leapmux-worker --restart unless-stopped \
  -e LEAPMUX_MODE=worker \
  -v leapmux-worker-config:/home/leapmux/.config/leapmux \
  -v leapmux-worker-data:/home/leapmux/.local/share/leapmux \
  -v leapmux-worker-state:/home/leapmux/.local/state/leapmux \
  ghcr.io/leapmux/leapmux:latest
```

A sidebar restart in an unprivileged Worker container keeps the same supervisor and image. Stop the container through Docker. The container runs `leapmux daemon <mode> run` in the foreground, and Docker's `--restart unless-stopped` policy restarts it automatically. Do not use `start` or `enable` inside a container.

### Choosing the container user

The image runs LeapMux as `leapmux`, an unprivileged account with UID 1000 and GID 1000. A Worker runs each agent and terminal as the account that runs LeapMux. Use one of the two recommended options below. Do not run LeapMux as root unless an agent must have root: every agent and terminal then has root access to the container and to each directory that you mount.

| Option | Flags | Choose it when |
| --- | --- | --- |
| **Run as a non-root user** (default) | None, or `--user 1000:1000` | Named volumes hold LeapMux's files, or UID 1000 owns the host directories that you mount. |
| **Start as root, then switch** | `--user root -e LEAPMUX_UID=<uid> -e LEAPMUX_GID=<gid>` | You mount host directories that your own host account owns. |
| Run as root (not recommended) | `--user root` | An agent must run as root. |

A command that you give after the image name, such as the Worker registration above, runs as the account that the flags of its own container select. Give that container the same `--user`, `LEAPMUX_UID`, and `LEAPMUX_GID` as the container of the daemon, so that both run as one account. LeapMux binds each data directory to the UID that created it, so a volume belongs to the UID that first used it. To change the UID, start with new volumes.

#### Run as a non-root user

The default user of the image is `leapmux`, so the commands above need no extra flag. A new named volume takes the owner of the image's directory, UID 1000. A host directory that you mount must belong to UID 1000. Otherwise the container stops with `error: UID 1000 cannot write <path>`.

The image gives its user as a number, so Kubernetes can verify `runAsNonRoot: true` without a `runAsUser`.

Another UID, such as `--user 1001:1001`, has no account in the image. Its home directory is then `/`, where it cannot create LeapMux's files. To run under another UID, start as root and switch instead.

#### Start as root, then switch

Use this option to give LeapMux the UID and GID of your host account. Files that agents create in a mounted host directory then belong to your host account:

```bash
docker run -d --name leapmux-dev --restart unless-stopped \
  --user root -e LEAPMUX_UID="$(id -u)" -e LEAPMUX_GID="$(id -g)" \
  -p 4327:4327 -e LEAPMUX_MODE=dev \
  -v leapmux-config:/home/leapmux/.config/leapmux \
  -v leapmux-data:/home/leapmux/.local/share/leapmux \
  -v leapmux-state:/home/leapmux/.local/state/leapmux \
  -v "$HOME/src:/home/leapmux/src" \
  ghcr.io/leapmux/leapmux:latest
```

When the container starts as root and sets `LEAPMUX_UID`, `LEAPMUX_GID`, or both, the startup does these steps:

1. It gives the `leapmux` account these IDs. A variable that you do not set keeps the image's value, 1000. The UID must not belong to another account of the image, such as `nobody` (65534). The GID can belong to another group, such as GID 20, which is `staff` on macOS and `dialout` in the image.
2. It gives the account each file and directory in `/home/leapmux` that another account owns, such as the files that a derived image creates as UID 1000. It leaves each file or directory that you mount inside `/home/leapmux` as it is. It also leaves the mounted LeapMux directories above as they are when they hold files, because LeapMux binds its files to the UID that created them, and it gives the account each of them that is still empty, as a new volume is.
3. It runs the command as `leapmux`, with each supplementary group that the container adds, such as with `--group-add`: the daemon, or the command that you give after the image name.

Before these steps, the startup reads the owner of `/home/leapmux/.local/share/leapmux`. When that directory holds files and another UID owns it, the startup stops with an error and changes nothing, because LeapMux binds its files to the UID that created them. The error states the UID that owns the files and how to start the container as that UID. Otherwise, give the new UID a new volume.

The startup changes `/etc/passwd` and `/etc/group`, so this option needs a writable root file system. It does not work with `--read-only`, or with `readOnlyRootFilesystem` in Kubernetes.

The startup changes the owner of a file in place. Without a volume at `/home/leapmux`, as in Kubernetes, which ignores the volumes that an image declares, the first start copies each such file of the image into the writable layer of the container.

`docker exec` runs as root in this container. LeapMux accepts a local command only from its own account, so pass `--user leapmux`:

```bash
docker exec --user leapmux <container> leapmux daemon worker status
```

#### Run as root

Start the container with `--user root`, and set neither `LEAPMUX_UID` nor `LEAPMUX_GID`. A Worker, dev, or solo container prints a warning at startup, because its agents and terminals then run as root. LeapMux keeps its files in the home directory of root, so mount the volumes at `/root/.config/leapmux` and `/root/.local/share/leapmux`.

#### Restricting the container

The image starts through s6-overlay, whose start helper is a setuid program. Each option needs these flags and capabilities:

| Setting | Requirement |
| --- | --- |
| `--cap-drop ALL` | Also pass `--security-opt no-new-privileges`. In Compose, that is `security_opt: [no-new-privileges:true]`. In Kubernetes, it is `allowPrivilegeEscalation: false`, which the restricted Pod Security Standard requires anyway. Otherwise the container stops with `s6-overlay-suexec: fatal: unable to setgid to root`. |
| `--read-only` with `--cap-drop ALL` | Mount `/run` with `--tmpfs /run:exec,uid=1000,gid=1000`. |
| Run as root | `CHOWN`. |
| Start as root, then switch | `CHOWN`, `SETUID`, and `SETGID`. The Ubuntu variant also needs `DAC_READ_SEARCH`, because its home directory has mode `0750`. The switch also needs a writable root file system (see above). |

#### Extending the image

A derived image installs its packages as root. Switch back to the numeric user at the end, so that Kubernetes can still verify `runAsNonRoot`:

```dockerfile
FROM ghcr.io/leapmux/leapmux:latest
USER root
# Use apt-get with the Ubuntu variant.
RUN apk add --no-cache python3
USER 1000:1000
```

A derived image that wraps the command in its own script must not start the script with `#!/command/with-contenv`. The startup restores the container environment before it runs the command. A second restore after a switch sets `HOME` back to `/root`, where the account cannot create LeapMux's files.

## Upgrading

A Worker restart cannot install a new container image. Recreate the Worker container with the updated image and the same data and state volumes.

{{< callout type="warning" >}}
Back up your Hub database and `encryption.key` together before upgrading. Database migrations run automatically on startup and cannot be rolled back without a backup. See [Encryption & Data](/docs/admin/encryption-and-data/#backup-and-restore).
{{< /callout >}}

LeapMux runs database migrations automatically on startup for both the Hub and each Worker:

- **Docker:** Pull the newer image tag and recreate the container against the same volumes.
- **Standalone `leapmux` binary:** Upgrade with Homebrew (`brew upgrade`), re-run the install script, or download the newer archive from `/download/`, then run `leapmux daemon <mode> restart`.
- **LeapMux Desktop:** Download and install the newer desktop package from `/download/`.

## Checking the version

`leapmux version` is a top-level command only — subcommands do not accept `version` or `--version` (`leapmux daemon hub version` fails). Run `leapmux version` to print the CLI build version together with the connected Hub and Worker versions when reachable, or `leapmux --version` (`-v`) to print the local binary version only:

```bash
leapmux version
leapmux --version
```

## See also

- [Production Checklist](/docs/admin/production-checklist/) — end-to-end team Hub deployment checklist.
- [Starting and Stopping](/docs/admin/starting-and-stopping/) — run LeapMux as an OS service at login or boot.
- [Configuration Guide](/docs/admin/configuration/) and [Configuration Reference](/docs/admin/configuration-reference/) — deployment profiles, listen addresses, storage backends, and all keys.
- [Managing Workers](/docs/admin/managing-workers/) — registration keys, TOFU pinning, and deregistration.
- [Recovery](/docs/admin/recover/) — offline recovery administration.
- [CLI Guide](/docs/using/cli-guide/) and [Admin CLI](/docs/admin/admin-cli/) — controlling workspaces and administering a running Hub.
- [Security & Authentication](/docs/admin/security-and-auth/) — trust boundaries, E2EE, and solo-mode caveats.
