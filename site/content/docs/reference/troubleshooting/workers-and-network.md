---
title: "Workers & Network"
description: "Fixes for Worker registration, offline Workers, TOFU public-key mismatches, reverse proxies, WebSockets, client IP forwarding, and cookies."
type: docs
weight: 2
---

Fixes for Worker registration, Hub connectivity, trust-on-first-use (TOFU) key mismatches, and reverse-proxy networking.

## Workers won't connect or stay offline

A Worker always dials *outbound* to the Hub over one bidirectional stream. Its online status reflects whether that stream is connected; there is no separate approval queue. See [Managing Workers](/docs/admin/managing-workers/).

### Worker is unregistered

**Symptom**
`leapmux daemon worker start`, `restart`, or `run` fails with ``worker is unregistered: run `leapmux daemon worker register` first``.

**Cause**
The Worker's `--data-dir` contains no saved credentials, or the command used a different `--data-dir` / `--config` than the registration command.

**Fix**
Register the Worker once with `leapmux daemon worker register --hub <url> --registration-key <key>`, or pass the `--data-dir` / `--config` that holds the registration.

### Registration key invalid or already used

**Symptom**
`leapmux daemon worker register` fails immediately because the Hub rejected the registration key.

**Cause**
Registration keys are single-use (consumed atomically) and expire after 5 minutes. The key expired, was revoked, or was already used by another Worker.

**Fix**
Generate a fresh key in the Hub's **Register worker** dialog, abandon the refused `pending-registration.json` attempt (see [Managing Workers](/docs/admin/managing-workers/)), and run `leapmux daemon worker register` again. To inspect or revoke active CLI-minted keys, use `leapmux admin worker reg-key list` and `leapmux admin worker reg-key revoke <reg-key>` (see [Admin CLI](/docs/admin/admin-cli/)).

### Pending registration already exists

**Symptom**
`leapmux daemon worker register` fails and reports a pending registration for a Hub.

**Cause**
An earlier registration attempt with another key or Hub did not finish, and the Hub may already have committed it.

**Fix**
If the earlier command may have succeeded, re-run that exact command to finish it. Otherwise abandon the pending registration as documented in [Managing Workers](/docs/admin/managing-workers/), then run `register` with the new key.

### Worker is already registered

**Symptom**
`leapmux daemon worker register` refuses because the Worker is already registered.

**Cause**
`credentials.json` already exists in `--data-dir`. LeapMux refuses to avoid wasting a fresh key on an already registered Worker.

**Fix**
Start the Worker with `leapmux daemon worker start`. To move it to another Hub or register a fresh identity, stop it, run `leapmux daemon worker deregister`, and then register again.

### Worker command rejects `--hub` or `--registration-key`

**Symptom**
`start`, `restart`, or `run` rejects `--hub` or `--registration-key`.

**Cause**
Only `leapmux daemon worker register` accepts those flags. Runtime commands always connect to the Hub URL saved in `credentials.json`.

**Fix**
Remove the flag. To change the Hub URL, deregister the Worker and register it against the new Hub URL.

### Worker runs but stays offline

**Symptom**
The Worker process is running, but never shows an online dot in the sidebar or the **Worker** dropdown says **"No workers online"**.

**Cause and fix** — check in order:

| Cause | How to verify | Fix |
|---|---|---|
| Wrong Hub URL | Check `leapmux daemon worker status` and `logs` | Deregister and re-register with the correct `--hub` URL (use the public `https://` URL behind a reverse proxy; local Workers accept `unix:<path>` or `npipe:<name>`). |
| Hub unreachable from Worker host | Run `curl https://hub.example.com/` from the Worker host | Bind the Hub to a reachable interface (`:4327` for `hub`/`dev`; `solo` defaults to `127.0.0.1:4327`). |
| Outbound firewall / NAT block | Test outbound TCP/TLS to the Hub port | Workers need only outbound access to the Hub; allow egress to the Hub port. |
| Registered to a different Hub or account | Run `leapmux admin worker list` on the Hub | Workers belong to the Hub and account that minted their registration key. Re-register with a key minted by the right account on the right Hub. |
| Worker was deregistered or deleted | Check Worker logs for deletion notice | A standalone Worker clears its local state and exits. Register it again with a fresh key. |

A Worker reconnects automatically with exponential backoff after transient outages or Hub restarts. Restart the Worker with `leapmux daemon worker restart` to reconnect immediately.

### Repeated HTTP 401 or 403 on reconnect

**Symptom**
The Worker stays offline and logs `HTTP 401` (or `HTTP 403` behind a proxy) on every reconnect attempt. After five `HTTP 401` refusals in a row, the Worker logs a remediation hint.

**Cause**
Either the Hub has no record of the Worker's token (deleted more than 7 days ago, registered to another Hub, or restored from an older database backup), or a proxy in front of the Hub is returning `401` / `403`. The Worker keeps `credentials.json` so a proxy mistake or backup rollback does not destroy its identity.

**Fix**
Check the saved Hub URL with `leapmux daemon worker status` and verify your reverse proxy does not intercept `/ws/worker`. If the Hub genuinely no longer knows the Worker, stop the Worker, delete `<data-dir>/credentials.json`, and register it again.

### Hub refused Worker public keys

**Symptom**
The Worker logs that the Hub refused its public keys (or that its registered keypair is missing or unusable) and stops.

**Cause**
The Hub pins every Worker's public keys at registration and rejects any connection presenting different keys.

**Fix**
- **Standalone Worker:** run `leapmux daemon worker stop`, then `leapmux daemon worker deregister`, then register again with a new key.
- **Auto-registered Worker (`solo`, `dev`, Desktop app):** restart the app. At startup it detects the mismatch, retires the old Worker, and registers a fresh one (with a new Worker ID).

### Sidebar shows Worker disconnected

**Symptom**
The Worker is running on its host (or shows online in `leapmux worker list`), but its **Workers** sidebar dot shows disconnected or a tab shows **Connection interrupted**.

**Cause**
The sidebar dot reflects whether the Hub currently sees the Worker online. A stale offline dot means the browser's user-events stream missed an update after sleep or a network drop, or the Worker's WebSocket stream to the Hub disconnected. (A green dot alongside **Connection interrupted** means the Hub sees the Worker online while your client is retrying its E2EE channel subscription.)

**Fix**
Click **Refresh status** (or **Retry connection**) in the **Workers** sidebar to fetch fresh Worker status from the Hub and retry waiting subscriptions. If the Worker stays offline in `leapmux worker list`, inspect `leapmux daemon worker status` and `logs` on the Worker host and bring the Worker process back online.

## Worker public key changed

The browser blocks Worker traffic when the live public keys differ from the stored pin.

{{< screenshot src="worker-key-mismatch" alt="Worker public key changed dialog showing the expected and announced full public keys and SHA-256 digests" caption="Compare the announced key and digest with the Worker console before accepting." >}}

Choose **Reject** while you investigate. On the Worker host, find `public_key_hex` and `key_sha256` in the `worker initialized` record. Compare them with the announced key and digest in the dialog. Reload the browser page, or restart LeapMux Desktop, and reopen the Worker to show the comparison again. Choose **Accept** and confirm when both values match. The replacement commits after the Worker proves its key. A stopped desktop tunnel can retry directly with **Verify Worker key**.

The CLI and sibling Workers report a `presented` SHA-256 digest when they refuse a changed key. Compare it with `key_sha256` in the `worker initialized` record for the same `worker_id` on the target host. Run the remove command only after the digests match.

For a direct CLI connection, run these commands on the machine that made the connection. Use the same Hub as the refused connection.

```sh
leapmux worker pins list
leapmux worker pins get <worker>
leapmux worker pins remove <worker>
```

For a sibling Worker connection, run these commands on the initiating Worker host. Select its instance with `--data-dir` or `--config` when needed. Use the full ID from the list for `<worker-id>`.

```sh
leapmux daemon worker cross-worker-pins list
leapmux daemon worker cross-worker-pins get <worker-id>
leapmux daemon worker cross-worker-pins remove <worker-id>
```

## SSH hosts and gateways

When an SSH host fails to connect, check whether the error occurred on the **gateway Worker** (the machine running `ssh`, such as your laptop in Solo/Desktop mode or a standalone gateway) or on the **remote SSH host**:

| Symptom or error | Check on which machine | Cause | Fix |
| --- | --- | --- | --- |
| **SSH host key changed** | Gateway machine | Remote server's SSH host key differs from `known_hosts` (distinct from **Worker public key changed**). | See [SSH host key changed](#ssh-host-key-changed) below. |
| **Sign-in required** (`AUTH_REQUIRED`) after sleep, app restart, or reconnect | Gateway machine (LeapMux Desktop) | Unattended auto-connect and background reconnects never pop up a password prompt; the session vault locked, expired, or has no eligible saved credential. | Click the inline **Sign in** button on the host row (or **Sign in via SSH** in its context menu) to authenticate. Adjust idle timeout, max lifetime, or **Lock on sleep or screen lock** under **Preferences → Desktop** if needed. |
| `AUTH_FAILED` / password or passphrase prompt rejected | Gateway machine | Standalone gateway Workers, CLI runs, hosts with **Require non-interactive SSH only (`BatchMode=yes`)**, Desktop with **Interactive SSH authentication** turned off, or hosts with OpenSSH older than 8.5 run `BatchMode=yes` and reject interactive prompts (or the entered credential was rejected). | In LeapMux Desktop, confirm **Interactive SSH authentication** is on in **Preferences → Desktop**, clear **Require non-interactive SSH only** on the host, and verify OpenSSH is 8.5 or newer. For non-interactive gateways or CLI runs, configure key-based SSH authentication, load keys in `ssh-agent`, and verify `ssh -o BatchMode=yes <target> true` works on the gateway. |
| Interactive SSH authentication unavailable (OpenSSH < 8.5) | Gateway machine (LeapMux Desktop) | OpenSSH 8.5 or newer is required for `SSH_ASKPASS_REQUIRE=force` (added in 8.4) together with the client-enforced `(<user>@<host>) ` prefix on `keyboard-interactive` prompts (added in 8.5). Older clients fall back to `BatchMode=yes`. | Upgrade OpenSSH on your workstation (`ssh -V` must report `8.5` or newer; on Windows use the built-in System32 OpenSSH client) and click **Refresh** in **Preferences → Desktop**. |
| System or password-manager SSH agent (1Password, Secretive, Bitwarden) not detected | Gateway machine (LeapMux Desktop) | GUI launches do not always inherit shell environment variables (`SSH_AUTH_SOCK`). | Configure `IdentityAgent` in `~/.ssh/config` (click **Open `~/.ssh/config`** in **Connect SSH host**), or export `SSH_AUTH_SOCK` in your login shell profile, then click **Refresh** in **Preferences → Desktop**. |
| OS keyring option (**macOS Keychain** / **Windows Credential Manager** / **Secret Service**) missing from prompt | Gateway machine (LeapMux Desktop) | The OS credential store is unreachable (for example Linux without `secret-tool` and an active D-Bus `org.freedesktop.secrets` service), so LeapMux hides the keyring option instead of writing plaintext fallbacks. | Install and unlock your OS Secret Service (`libsecret-tools` / GNOME Keyring / KWallet on Linux), or use **Use once**, **Until LeapMux quits** (key passphrases), or **This session** (server passwords and PAM challenges). |
| Saved SSH password stopped auto-filling | Gateway machine (LeapMux Desktop) | Saved passwords are pinned to the server's verified `known_hosts` fingerprint, hop tuple, and exact prompt text, and stop auto-filling if any of those change or after a single rejected attempt. | Click **Sign in**, enter the password again, and re-save it if desired; use **Forget saved password** in the host's context menu to clear stale entries. |
| `UNSUPPORTED_PLATFORM` | Remote host | SSH bootstrap supports only `linux/amd64`, `linux/arm64`, and Apple Silicon macOS (`darwin/arm64`). | For Windows hosts, install and register a standalone Worker manually via [Managing Workers](/docs/admin/managing-workers/). Intel macOS (`darwin/amd64`) has no prebuilt binary and requires building from source first. |
| Remote directory mounted `noexec` (`REMOTE_NOEXEC`) | Remote host | The remote data directory cannot execute uploaded or downloaded binaries. | Use a directory that allows execution. If this host has no [promoted executable](/docs/using/ssh-hosts/#zero-install-worker-binary-provisioning), you can instead install `leapmux` on the remote `PATH` or at `~/.local/bin/leapmux` and select **Existing**. Changing the source alone does not override a promotion. |
| `ssh` binary not found on gateway | Gateway machine | OpenSSH client (`ssh`) is missing from the gateway Worker's `PATH`. | Install OpenSSH on the gateway host and restart the Worker service so it inherits the updated `PATH`. |
| **Verify SSH host key** opens with **Trust & connect** disabled (`ProxyJump`) | Gateway machine | The jump/bastion host itself has an unknown key; LeapMux's dialog verifies only the target host handshake. | Run `ssh <bastion>` once on the gateway machine to verify and record the bastion's host key in `known_hosts`, then retry in LeapMux. |
| **Direct** transport refused (`FailedPrecondition`) or remote Worker stays offline in Direct mode | Hub / Gateway | Direct mode requires a Hub HTTP(S) URL reachable from the remote host (unavailable in Desktop Solo IPC-only mode and unreachable on Solo's default `127.0.0.1`). | Switch **Transport mode** to **Auto** or **SSH bridge**, or configure a reachable `public_url` on a networked Hub. |
| Identity file rejected on gateway Worker | Gateway machine | Gateway Workers confine custom `--identity` paths to `~/.ssh` (after resolving symlinks). | Move the key inside `~/.ssh` on the gateway machine, or configure `IdentityFile` in `~/.ssh/config`. |
| Browser shows no online SSH gateway Worker | Workstation or Hub | A browser cannot launch local `ssh` processes. | Enable **Run local Worker on this device** in **LeapMux Desktop**, register a standalone Worker on a machine with your SSH keys, or run `leapmux ssh bridge <host>` from the CLI. |
| `leapmux ... --ssh <host>` fails instead of using standalone no-Hub mode | Local CLI | Standalone mode activates only when the CLI has **zero stored Hub credentials** on disk and the command supports ephemeral execution. | Start your configured Hub (`leapmux up`), pass `--hub`, or use a clean `LEAPMUX_CONTROL_CONFIG_DIR` for standalone one-shot `--ssh` runs. |
| Removing an SSH host ended running remote agents | Remote host | **Remove SSH host...** and `leapmux ssh remove` deregister the linked Worker by default, which causes a connected Worker to exit. | Use **Disconnect SSH** (`leapmux ssh disconnect`) to close the bridge while keeping remote tabs alive, or clear **Deregister linked LeapMux Worker** (`--keep-worker`) when removing only the saved record. |

### SSH host key changed

{{< screenshot src="ssh-host-key-changed" alt="LeapMux SSH host key changed refusal dialog showing a danger alert, presented key fingerprint, gateway ssh-keygen -R removal command, and Close button" caption="LeapMux refuses connections when an SSH server's host key changes, with no in-app bypass." >}}

**Symptom**
**Connect SSH host** or reconnecting a saved SSH host opens **"SSH host key changed"** (or the CLI exits with `permission_denied` and an `ssh-keygen -R` hint).

**Cause**
OpenSSH on the gateway Worker (or local CLI) received a host key that does not match the entry recorded in `known_hosts` — either because the server was rebuilt/re-keyed or because of an interception attempt. This is separate from **"Worker public key changed"**.

**Fix**
1. Verify the presented `SHA256:` fingerprint out of band with your server administrator or cloud console.
2. On the **gateway machine** (the OS user running the gateway Worker, or your workstation in local CLI mode), remove the stale `known_hosts` entry:

   ```bash
   # Default ~/.ssh/known_hosts
   ssh-keygen -R <host-entry-shown-in-dialog>

   # Custom UserKnownHostsFile or LEAPMUX_SSH_KNOWN_HOSTS
   ssh-keygen -f /path/to/known_hosts -R <host-entry-shown-in-dialog>
   ```

3. Retry connecting in LeapMux and confirm the new fingerprint in **Verify SSH host key**.

## Reverse proxies, WebSockets, and tunnels

For verified nginx, Caddy, Traefik, HAProxy, and Apache configurations, see [Reverse Proxy](/docs/admin/reverse-proxy/).

### Worker fails through a reverse proxy

**Symptom**
The web app works, but a Worker fails to stay online or reconnects on a fixed idle interval.

| Worker log | Cause | Fix |
|---|---|---|
| `HTTP 426 Upgrade Required: WebSocket protocol violation` | The proxy strips WebSocket upgrade headers on `/ws/worker`. | Forward `Upgrade` and `Connection` headers on `/ws/`. |
| `disconnected from hub, reconnecting...` (`EOF`) at a fixed idle interval | Proxy idle timeout is shorter than the 10-second ping interval. | Raise the proxy read/idle timeout to at least 60 seconds. |

### Sessions show reverse proxy IP

**Symptom**
Session records show the proxy IP address, or all users behind the proxy share one rate-limit bucket.

**Cause**
The proxy's direct peer address is not listed in `trusted_proxy_ranges`, or the proxy sends a malformed `Forwarded` header (LeapMux does not fall back to `X-Forwarded-For` when `Forwarded` is present).

**Fix**
Add the proxy's address or CIDR range under **Preferences → Administration → Network access → Trusted reverse proxies**, strip client-supplied forwarding headers at the proxy, and fix or remove any malformed `Forwarded` header. See [Configuration Reference](/docs/admin/configuration-reference/).

### Login cookies do not persist behind a proxy

**Symptom**
Signing in succeeds briefly or redirects unexpectedly when the Hub sits behind TLS termination.

**Cause**
The Hub does not terminate TLS directly and needs its external origin (`public_url`) and `secure_cookies` enabled.

**Fix**
Set both Hub settings (`hot` settings apply immediately on commit without restarting):

```bash
leapmux admin settings set public_url "https://hub.example.com"
leapmux admin settings set secure_cookies true
```

`public_url` must be scheme and host only (sub-path mounting such as `https://example.com/leapmux` is rejected). Enabling `secure_cookies` changes the cookie name and signs out existing sessions, so set it once during initial setup.
