---
title: "Security & Authentication"
description: "LeapMux trust model, what the Hub sees, solo-mode boundaries, session elevation, CLI step-up, passkeys, OAuth security, app and delegation tokens, rate limits, and revocation."
type: docs
weight: 10
---

This page defines the LeapMux trust model and authentication architecture: what the Hub can and cannot see, how solo mode differs from a multi-user Hub, how session elevation and CLI step-up protect sensitive actions, and how passkeys, OAuth flows, app tokens, delegation tokens, bot protection, and credential revocation work.

For cryptographic primitives, hybrid post-quantum `Noise_NK` handshakes, and Worker key storage, see [Cryptography & Key Architecture](/docs/admin/cryptography/). For at-rest database encryption, key rotation, and backups, see [Encryption & Data](/docs/admin/encryption-and-data/).

## Trust model and boundaries

LeapMux separates **control-plane metadata** (owned by the Hub) from **session content** (end-to-end encrypted between Frontend and Worker):

- **The Hub is trusted for identity.** End-to-end encryption (E2EE) protects agent chats, tool outputs, terminal I/O, and files from a Hub that only observes its database, logs, and relayed traffic.
- **Browser vs. Desktop code trust.** A browser runs the Frontend served by the Hub, so it trusts the Hub for client code. LeapMux Desktop runs its bundled Frontend in both Solo and Distributed modes, so a remote Hub cannot serve it modified code.
- **What E2EE does not prevent.** Because the Worker relies on the Hub to authenticate callers, E2EE does not protect against a compromised or malicious Hub, an administrator who resets your password, your identity provider, or anyone holding a stolen session cookie.
- **Additional folders and scratch folders.** Adding an extra folder asks the coding-agent provider for access to that directory; the provider still controls approval and write access, and an unrestricted process can reach beyond selected folders. Scratch folders remain on the Worker after tab and workspace deletion, so treat their contents like other local files.

```mermaid
flowchart LR
    Frontend["Frontend (Browser / Desktop)"]
    Hub["Hub (Identity + E2EE Relay)"]
    Worker["Worker (Daemon + Static Keys)"]

    Frontend <-->|"HTTPS + Ciphertext"| Hub
    Hub <-->|"WSS + Ciphertext"| Worker
    Frontend -.->|"Noise_NK E2EE channel (opaque to Hub)"| Worker
```

| Path | Protocol | Protection |
| --- | --- | --- |
| Frontend → Hub | ConnectRPC over HTTPS | Transport TLS terminated by your reverse proxy |
| Frontend → Worker | Hybrid post-quantum `Noise_NK` relayed over `/ws/channel` | End-to-end encrypted; an observing Hub cannot decrypt |
| Worker → Hub | ConnectRPC + outbound WebSocket (`/ws/worker`) | Transport TLS; channel payloads stay inside the E2EE tunnel |

### What the Hub can and cannot see

| An observing Hub **can** see | An observing Hub **cannot** see |
| --- | --- |
| Account metadata (usernames, emails, password hashes, session IDs, session IPs and user agents, passkey metadata) | Agent chat transcripts, prompts, tool arguments, or tool outputs |
| Workspace titles, custom sidebar sections, workspace pin membership (opaque pin ID and Worker ID), tab types, hosting Worker IDs, layout geometry, and timestamps | Terminal I/O, shell history, or PTY state (the Worker verifies ownership and checkout identity locally before using a pinned private path) |
| File tab display mode, view mode, and diff base (revealing staged/unstaged status) | File contents or diffs |
| Worker registration records (Worker ID, online status, last-seen time, encryption mode, pinned public keys) | Worker hostname, OS, or filesystem paths (exchanged only inside the E2EE channel) |
| Account preferences and active presence (active workspace, client, timing) | Any plaintext inside Frontend↔Worker channels |
| Channel transport metadata (channel ID, correlation ID, ciphertext size, timing) | — |

Traffic analysis (message timing, sizes, and active Worker mappings) remains visible to the Hub host. Choose workspace titles that do not reveal private paths. Separately, `leapmux auth login` labels CLI credentials with `user@host` by default; pass `--device-name` to choose another label. Step-up verification always sends the default `user@host` label regardless of the `--device-name` chosen at login.

## Worker identity and TOFU pinning

Worker key pinning verifies the identity of the machine. A pinned folder in a workspace is a layout shortcut and cannot establish trust in a Worker.

Each Worker generates a persistent composite static keypair at registration, and the Hub pins the public keys permanently to that Worker ID. Clients also verify Worker identity with **trust on first use (TOFU)** pinning:

- **First contact.** The client pins the Worker automatically after the signature and encrypted Ping succeed.
- **Mismatch.** The browser shows the expected and announced full keys and SHA-256 digests. Compare the announced values with the Worker console before approving the change. Desktop tunnels keep the key admitted at Create and stop if the announcement changes.

{{< screenshot src="worker-key-mismatch" alt="Worker public key changed dialog showing the expected and announced full public keys and SHA-256 digests" caption="Compare the announced key and digest with the Worker console before accepting." >}}

See [Managing Workers](/docs/admin/managing-workers/#tofu-key-pinning) for the Worker console fields and the steps to verify a changed key.

## SSH hosts and gateways

When you attach a remote machine over SSH, an online SSH-capable **gateway Worker** (or the local `leapmux` CLI in zero-gateway mode) runs OpenSSH and spawns a detached remote Worker. The Hub never runs `ssh`, never stores SSH host records, and never sees your `~/.ssh/config` or private keys.

### Two independent TOFU checks

Every SSH-hosted Worker passes two independent identity checks with separate verifiers and trust stores:

```mermaid
sequenceDiagram
  participant FE as Browser or CLI
  participant H as Hub
  participant GW as Gateway Worker
  participant SSH as Remote sshd
  participant RW as Remote Worker

  FE->>H: Mint single-use registration key
  FE->>GW: Connect SSH host over E2EE
  Note over GW,SSH: Layer 1 - OpenSSH host-key TOFU (known_hosts, SHA-256)
  GW->>SSH: OpenSSH connect (BatchMode=yes, or Desktop local-grant askpass)
  SSH-->>GW: Server host key (SHA-256)
  alt Key is unknown
    GW-->>FE: Show Verify SSH host key dialog
    FE->>GW: Trust exact displayed fingerprint
  end
  GW->>RW: Probe, provision binary, start SSH bridge and remote Worker
  RW->>H: Register static keys through SSH bridge
  Note over FE,RW: Layer 2 - Worker TOFU pinning
  FE<<->>RW: Hybrid post-quantum Noise_NK handshake (pin on first contact)
```

| Property | Layer 1: OpenSSH host-key TOFU | Layer 2: Worker `Noise_NK` TOFU |
| --- | --- | --- |
| **Protects** | Gateway Worker ↔ remote `sshd` server identity | Browser / CLI ↔ remote Worker identity across the Hub |
| **Verifier** | OpenSSH on the gateway Worker (or local CLI) | Browser, Desktop, CLI, or sibling Worker |
| **Fingerprint format** | `SHA256:<base64>` | Full public key and lowercase hexadecimal SHA-256 digest |
| **Trust store** | OpenSSH `known_hosts` on the gateway (or `LEAPMUX_SSH_KNOWN_HOSTS`) | Browser IndexedDB `leapmux-trust`, CLI `pins.json`, or `cross-worker-pins.json` |
| **First contact** | Explicit prompt (**Verify SSH host key**); pins the exact displayed fingerprint | The client automatically pins the proved bundle |
| **Changed key** | Refused (**SSH host key changed**, no bypass); remove on the gateway with `ssh-keygen -R` (`-f <file>` for custom `known_hosts`) after out-of-band verification | Halts (**Worker public key changed** in browser; hard abort in CLI) |

The Layer 1 column describes OpenSSH's default `StrictHostKeyChecking` policy. A gateway `~/.ssh/config` that sets `accept-new`, `no`, or `off` for a host relaxes these checks for that host, as [Host-key verification and security](/docs/using/ssh-hosts/#host-key-verification-and-security) describes.

### Gateway trust boundaries and hardening

- **Zero stored SSH secrets:** Saved SSH host rows in the gateway Worker's `worker.db` (and local CLI `ssh-hosts.json`, mode `0600`) store connection metadata and identity file paths only — never private key material or passphrases.
- **Owner and scope enforcement:** Managing SSH hosts on a gateway Worker requires the Worker's owning account and `worker:admin` over an end-to-end encrypted channel. Because a web browser trusts the Hub to serve client code, a compromised Hub acting as the Worker's owner could ask an SSH-enabled gateway Worker to invoke OpenSSH using that Worker's usable credentials or agent forwarding. Disable SSH supervision on standalone Workers that do not need it (`--ssh-enabled=false`); see [Managing Workers — Worker SSH gateway capability](/docs/admin/managing-workers/#worker-ssh-gateway-capability---ssh-enabled).
- **Option validation and credential delegation:** LeapMux rejects option injection and command-executing OpenSSH directives (`ProxyCommand`, `LocalCommand`, `KnownHostsCommand`) in LeapMux-supplied fields, and restricts custom `--identity` paths on gateway Workers to `~/.ssh` (symlinks resolved before every `ssh` invocation). `--ssh-option` accepts a strict closed allowlist covering transport, keepalive, crypto, authentication, and `GSSAPIDelegateCredentials`. OpenSSH still reads the gateway user's `~/.ssh/config`.
- **Agent forwarding off by default:** LeapMux passes `ForwardAgent=no` unless **Forward local SSH agent** (`--forward-agent`) is explicitly enabled for a host.
- **SSH bridge isolation:** The framed SSH bridge exposes only allowlisted Worker connector/channel endpoints, delegation-token endpoints, `/ws/userevents`, and registered Hub RPCs authenticated with `lmx_` bearer tokens. It strips `Cookie`, `Origin`, `Forwarded`, `X-Forwarded-*`, `X-Real-IP`, and response `Set-Cookie`, rejects `Connection: Authorization` smuggling, and never grants Solo local-IPC privileges to bridged connections.
- **No recursive gateways:** SSH-bootstrapped remote Workers always launch with `--ssh-enabled=false`, and `BridgeProxy` rejects local-IPC upstream endpoints.

### Interactive SSH authentication in LeapMux Desktop

In **LeapMux Desktop** (Solo mode, or Distributed mode using the local Worker) on **OpenSSH 8.5 or newer**, interactive SSH authentication is enabled by default and can be turned off globally in **Preferences → Desktop** or per host with **Require non-interactive SSH only (`BatchMode=yes`)**. Remote standalone gateway Workers, web browsers, CLI runs, and hosts with OpenSSH older than 8.5 always run `BatchMode=yes` with zero vault or keyring access.

- **Local-only sidecar IPC and single-use grants:** User-initiated **Test Connection** and **Connect** / **Sign In** flows mint a single-use grant (30-second lifetime) directly over the Desktop sidecar IPC channel. Each grant is restricted to one gateway Worker, host record, canonical target, and action (`TEST`, `CONNECT`, or `ADOPT_TEST`). The `SSH_ASKPASS` helper communicates only over a peer-UID-verified local socket (or current-user Windows named pipe) with a 256-bit per-attempt token; prompts and secrets never travel through the Hub or appear in sidecar logs.
- **Strict TOFU separation:** `SSH_ASKPASS_PROMPT=confirm` and host-key prompts are rejected unconditionally before reaching the UI. Unknown host keys always route through **Verify SSH host key** (Layer 1), and changed host keys are refused with no bypass. Layer 2 (`Noise_NK` Worker pinning) remains separate.
- **Conditional `IdentityAgent` and `ForwardAgent` / `AddKeysToAgent` isolation:**
  - When zero keys are unlocked in LeapMux's in-memory session vault, LeapMux leaves your system or password-manager `SSH_AUTH_SOCK` and `IdentityAgent` untouched (for example 1Password, Secretive, Bitwarden, or YubiKey agents).
  - When LeapMux unlocks an encrypted key into its in-memory vault, it interposes a read-only local `HostAgentProxy` via `IdentityAgent` and passes `AddKeysToAgent=no` and `UpdateHostKeys=no`.
  - `HostAgentProxy` inspects OpenSSH `session-bind@openssh.com` `is_forwarding` metadata to hide LeapMux-unlocked keys from forwarded sessions, and points `ForwardAgent` only at the upstream agent when enabled.
- **OS keyring consent pinning and `ssh-keyring-index.json`:**
  - Key passphrases default to **Until LeapMux quits** (in-memory vault) when connecting, and **Use once** during standalone **Test Connection**.
  - Server passwords and recognized single-step or password-step PAM prompts default to **Use once**. One-time codes and hardware PINs never offer saving.
  - Opt-in OS keyring entries (macOS Keychain, Windows Credential Manager, Linux Secret Service) pin Hub scope, owner user ID, host row ID, hop tuple, verified `known_hosts` host-key fingerprint, authentication method, and exact prompt text.
  - Non-secret lookup metadata lives in `ssh-keyring-index.json` (mode `0600`) so **Forget saved password** and host deletion remove only that host's password entries without touching shared key passphrases. LeapMux never falls back to plaintext files when the OS keyring is unavailable.
- **Silent unattended reconnects and vault locking:** Unattended auto-connect and post-sleep reconnects never open a prompt or steal focus. When no unlocked credential or eligible OS keyring entry applies, the host enters **Sign-in required** (`AUTH_REQUIRED`) and stops retrying until you click **Sign In**. The in-memory session vault wipes on **Lock Now**, idle timeout (paused while an active bridge uses the key), wall-clock max lifetime, optional OS sleep or screen lock, sign-out, mode switch, local Worker stop or reset, and app quit.

## Solo mode: a reduced threat model

Solo mode collapses the local inter-process communication (IPC) trust boundary on purpose so the desktop app and local CLI work without sign-in:

- On Linux and macOS, the Unix socket verifies that the connecting peer's OS user ID matches the process effective user ID before serving HTTP.
- On Windows, the named pipe ACL admits only the current user's security identifier (SID).

TCP callers never receive credential-free access. Before a `solo` password is set, TCP callers can only invoke initial solo password setup; the first successful caller sets the password and receives an elevated session atomically.

| Transport | `solo` password | Result |
| --- | --- | --- |
| Local IPC socket | Either | Credential-free `solo` admin (OS-account verified). |
| TCP, any address | Not set | Only initial password setup is open; first caller claims the account. |
| TCP, any address | Set | Full sign-in as `solo` required on `127.0.0.1` and every added address. |

{{< callout type="warning" >}}
Only `solo` mode grants credential-free local IPC. In `hub` and `dev` modes, local IPC requires full authentication. In `solo` mode, always set a password from a trusted connection before binding non-loopback addresses.
{{< /callout >}}

The desktop app disables its in-process Hub TCP listener and uses local IPC only.

## Admin authorization and elevation

How a caller authenticates determines whether it can run sensitive account or Hub administration actions:

- **Solo local IPC:** OS-account verification grants unrestricted `solo` admin access without an elevation ceremony.
- **Browser session:** Requires a recently proven factor (elevation window).
- **Interactive CLI (`leapmux auth login`):** Requires the relevant `admin:*` scope plus browser step-up — loopback redirect for default login, or `/oauth/step-up` and `/oauth/device` approval for `--device-code`.
- **Service-account tokens and third-party OAuth apps:** Can elevate via `/oauth/step-up` for most admin actions when granted the scope, but the Hub refuses them for the five durable-authority user actions.
- **Delegation tokens (agent and terminal tabs):** Can never elevate; the Hub refuses every `leapmux admin` command.

```mermaid
flowchart LR
    Caller["Caller"] --> SoloIPC["Solo Local IPC<br/>(OS-account verified)"]
    Caller --> Browser["Browser Session<br/>(Password / Passkey / IdP)"]
    Caller --> CLILoop["CLI Loopback Credential<br/>(leapmux auth login)"]
    Caller --> CLIDevice["CLI Device-Code Credential<br/>(leapmux auth login --device-code)"]
    Caller --> SvcTok["Service Token or 3rd-Party App<br/>(api-token issue / OAuth app)"]
    Caller --> Deleg["Delegation Token<br/>(Agent / Terminal Tab)"]

    SoloIPC -->|"Unrestricted solo admin"| Allowed["Authorized Action"]
    Browser -->|"Verify factor (elevation window)"| Allowed
    CLILoop -->|"Admin scope + loopback step-up<br/>(/oauth/authorize)"| Allowed
    CLIDevice -->|"Admin scope + browser approval<br/>(/oauth/step-up, /oauth/device)"| Allowed
    SvcTok -->|"Most admin actions:<br/>admin scope + /oauth/step-up"| Allowed
    SvcTok -->|"5 durable-authority user actions<br/>refused"| Denied["Denied"]
    Deleg -->|"Never elevated;<br/>admin commands refused"| Denied
```

## Session elevation

Sensitive account changes, app authorizations, and Hub administration require a **recently proven factor**, not only a live session cookie. Proving a factor elevates the session for **{{< duration elevation-window >}}**, sliding forward on each sensitive write up to a hard cap of **{{< duration elevation-cap >}}** from the original proof. Signing in with a password or passkey starts a window of **{{< duration fresh-authentication-window >}}** under the same rules.

In the browser, elevated sessions show their remaining deadline and an **End Now** button at the top of **Account** and **Administration** panels.

{{< screenshot src="preferences-admin" alt="LeapMux Preferences Administration Network access panel showing verified session banner and Trusted reverse proxies settings" caption="An elevated administrator session displays its verification deadline and End Now button at the top of Administration panels." >}}

### Actions requiring elevation

- Changing or setting a password, changing account email, or unlinking an OAuth provider
- Registering, renaming, removing, or disabling passkeys
- Authorizing an app, registering or editing an app, changing an app's elevation setting, or verifying an app
- All Hub administration procedures (settings, captcha, rate limits, users, sessions, Workers, IdPs, tokens, and network status — including admin reads, which require the window without sliding it)

Access-reducing app actions (**disconnecting** an app, **retiring** a registration, and **deleting** an unused registration) require no elevation so users and administrators can revoke a malicious app immediately.

### How you elevate

| Account authenticators | How you elevate |
| --- | --- |
| Password set | Enter your password. |
| Passkey registered | Authenticate with an existing passkey. |
| Linked OAuth provider only (no password, no passkey) | Re-authenticate at that provider. |
| No password, passkey, or linked provider | Add a first password or passkey within {{< duration fresh-authentication-window >}} of sign-in (requires a verified email or linked provider). |

Provider re-authentication is offered only when an account has neither a password nor a passkey. OAuth and OIDC provider elevation proves only that the browser still holds a live provider session: no OIDC provider reports `auth_time` reliably enough to enforce, and GitHub has no `prompt=login` parameter (LeapMux sends `prompt=select_account` only), so GitHub cannot be asked for fresh credential entry. Add a password or passkey as a real second factor.

### Verifying a command-line credential

CLI credentials cannot prove a factor in the terminal. When an admin or sensitive CLI command needs elevation, `leapmux` initiates a browser step-up ceremony (provided the app registration allows elevation; built-in CLI and service-account apps allow it by default):

- **Loopback ceremony** (default `leapmux auth login` credentials): opens your local browser to `GET /oauth/authorize?step_up=token:<id>`, prompts you to verify your identity if needed, and redeems the authorization code on a loopback listener before retrying the command. Calling `POST /oauth/step-up` with a loopback-issued credential is rejected (`browser_step_up_required`).
- **Device-code ceremony** (`leapmux auth login --device-code` and `leapmux admin api-token issue` credentials): calls `POST /oauth/step-up` and prints a verification URL (`/oauth/device`) and short user code to approve from any elevated browser session.

Key security rules:

- **A credential cannot approve its own step-up.** Only an elevated browser session can approve a browser step-up or `/oauth/device` ceremony, so a stolen CLI credential file cannot self-elevate.
- **Durable-authority user actions require an elevated browser session or interactive CLI credential.** `admin user create`, `reset-password`, `grant-admin`, `revoke-admin`, and `update --email`/`--email-verified` work from an elevated `leapmux auth login` credential (loopback or `--device-code`) that holds `admin:users` scope. Service-account tokens (`api-token issue`) and third-party OAuth apps can elevate for other admin actions, but the Hub refuses them for these five user actions.
- **Desktop Distributed mode** uses the loopback browser step-up flow (`GET /oauth/authorize?step_up=session:<id>`) through your system browser.

### Additional account-change safeguards

- Registering a new passkey always requires a browser (WebAuthn ceremony).
- Changing a password revokes every other session, API token, and delegation token; only the credential performing the change survives.
- Self-service account recovery and `reset-password` delete every passkey on the account. Completing recovery with a passkey also clears the account's existing password. Review and deregister unknown Workers separately after a suspected compromise, because Workers retain their own credentials.

## Passkeys, OAuth, and app credentials

- **Passkeys (WebAuthn):** run automatically in secure contexts (HTTPS or loopback) matching the Hub's published origin (`public_url`, or loopback `listen` addresses). Passkey public keys and metadata are encrypted at rest; ceremony challenges live in Hub memory only.
- **OAuth and OIDC flow binding:** each login sets a short-lived `HttpOnly` nonce cookie bound to that browser (using `SameSite=None; Secure` for cross-site `form_post` callbacks such as Sign in with Apple) to prevent login CSRF. Providers must return a verified email; auto-linking runs only when `--trust-email=true`. See [Sign-in Providers](/docs/admin/sign-in-providers/).
- **App credentials:** `leapmux auth login` mints a scoped access token ({{< duration access-token >}}) backed by a refresh token ({{< duration refresh-token >}}, hard-capped at {{< duration absolute-cap >}}), stored in a mode-`0600` file. Grants only subtract from owner permissions, `admin:*` scopes are opt-in, account authenticators remain outside every grant, and credentials minted by another credential do not renew and never outlive or out-scope their issuer. See [App Authorization](/docs/admin/app-authorization/).

## Delegation tokens and Git safety

- **Delegation tokens:** Workers mint delegation tokens for coding agents and terminals. A delegation token expires {{< duration access-token >}} after its mint or its last renewal. The Worker renews the token in place, with the same secret, for as long as an agent or terminal in one of its tabs uses it, and revokes the token when the last tab that uses it closes. A delegation token carries the Worker owner's identity and is **limited by owner and machine, not by workspace or tab** — an agent in one workspace can reach all of its owner's tabs and Hub workspace inventory, but cannot elevate or run `leapmux admin` commands. Use separate user accounts for hard isolation between projects.
- **Git browsing safety:** when browsing repositories, the Worker disables `core.fsmonitor`, refuses discovered bare repositories (Git 2.38+), disables external diff/textconv helpers on diff probes, and runs `git status` only for open tabs or branch/worktree operations. Agents running inside tabs still invoke Git directly as authorized by the user.

## Bot protection: rate limits and ALTCHA

The Hub guards unauthenticated and sensitive endpoints with proof-of-work captcha and five configurable rate-limit rules (see [Configuration Guide — Bot protection](/docs/admin/configuration/#bot-protection-captcha-and-rate-limits)):

- **Built-in ALTCHA (default):** client-side `PBKDF2/SHA-256` proof-of-work with zero outbound network calls, active automatically when `public_url` uses HTTPS or `secure_cookies` is `true` (honeypot stays active even when captcha is off). External providers (`recaptcha_v3`, `turnstile`) verify online.
- **Rate limits:**
  - `elevation` (per user, default `5/15m`)
  - `email_change` (per user, default `6/15m`, paired with `mail_limits` per recipient)
  - `login_anonymous` (verified client IP, default `10/15m`; active in `solo`, `dev`, and `hub`)
  - `oauth_anonymous` (verified client IP, default `600/10m`; active in `solo`, `dev`, and `hub`)
  - `solo_password_setup` (verified client IP, default `10/15m`; active in `solo`)

IP-keyed limits use the physical TCP peer unless `trusted_proxy_ranges` authorizes a reverse proxy; see [Trusted reverse proxies](/docs/admin/configuration/#trusted-reverse-proxies).

## Credential and device revocation

Open Noise channels never outlive their authorizing credential. The Hub immediately closes affected channels on:

- Sign-out, admin session revocation (`session revoke`, `session revoke-user`), or account deletion
- Password change (sparing only the active session that made the change) or password reset
- API token or delegation token revocation
- Refresh-token reuse outside the 60-second retry window (automatically revokes the credential)
- Token rotation that narrows granted scopes (rotations preserving or widening scope extend channel expiry without dropping connections)

Offline revocations written by `leapmux recover` propagate on the Hub's next revocation sweep.

## Saved artifacts and HTML

The Worker stores artifact revisions and their original source bytes in its local SQLite database. It compresses a snapshot only when compression uses less space. **Download original** restores the exact bytes for that revision.

Retained transcript messages and open artifact tabs hold references to revisions, and confirming a tab close releases that tab's reference. Artifacts published or revised directly through the Artifacts Library, the file viewer, or a workspace terminal tab stay retained in the library until you hide them from the library. The Worker's periodic cleanup deletes an artifact family once its newest revision passes the normal message retention cutoff, no transcript or open view refers to any revision in the family, and any library-retained family has been hidden past the retention cutoff.

The Hub receives tab placement and opaque tab IDs. Artifact titles, source messages, and bytes travel over the authenticated, encrypted Worker channel. A revision link carries its identifier in the URL fragment, which the browser checks after authentication. **Quote** copies an editable excerpt and its context into the Chat draft; sending that draft sends an ordinary chat message.

The HTML preview builds the static document inside an isolated Shadow DOM (`contain: layout paint style; isolation: isolate`) from an allowlisted set of markup and styles. CSS custom properties allow only single-level literal values, `url(...)` and `position: fixed` are blocked everywhere, and no external resources can load. When you select **Run Preview**, a dedicated Web Worker runs supported JavaScript against a virtual document with time, memory, and patch limits. The script updates that projection only through validated attribute and text patches (never `innerHTML`, `src`, `style`, or event-handler attributes), with no network, clipboard, storage, or filesystem access. Closing or hiding the preview stops its runtime. **Download HTML source** exports the original document for use outside the preview. See [Interactive Artifacts](/docs/using/interactive-artifacts/#open-html) for the preview controls.

## Administrator hardening checklist

1. **Protect the Hub host and terminate TLS in front of it** — block `/metrics` at the proxy and configure `public_url`, `secure_cookies`, and `trusted_proxy_ranges` ([Reverse Proxy](/docs/admin/reverse-proxy/)).
2. **Back up `encryption.key` and the database together as an encrypted pair** — see [Encryption & Data](/docs/admin/encryption-and-data/#backup-and-restore).
3. **Treat Worker registration keys and `credentials.json` as secrets** — registration keys activate a Worker immediately; close the dialog when done.
4. **Train users to compare Worker public keys and SHA-256 digests** against the Worker console.
5. **Revoke compromised credentials promptly** via `leapmux admin session`, `api-token`, `delegation-token`, and `worker deregister`.

{{< callout type="info" >}}
**Key lifetimes quick reference:** elevation window **{{< duration elevation-window digits >}}** (cap **{{< duration elevation-cap digits >}}**) · fresh sign-in window **{{< duration fresh-authentication-window digits >}}** · access token **{{< duration access-token digits >}}** · refresh token **{{< duration refresh-token digits >}}** (cap **{{< duration absolute-cap digits >}}**) · OAuth authorization code **{{< duration authorization-code-ttl digits >}}** · device code **{{< duration device-code-ttl digits >}}**.
{{< /callout >}}

## See also

- [Cryptography & Key Architecture](/docs/admin/cryptography/) — `Noise_NK` primitives, transport hardening, in-band rekey, and Worker keypins.
- [Encryption & Data](/docs/admin/encryption-and-data/) — at-rest database encryption, key/pepper rotation, and backups.
- [App Authorization](/docs/admin/app-authorization/) — OAuth 2.1 app scopes, verification, and elevation opt-in.
- [Sign-in Providers](/docs/admin/sign-in-providers/) — GitHub, Google, Sign in with Apple, and OIDC setup.
- [Admin CLI](/docs/admin/admin-cli/) and [Recovery](/docs/admin/recover/) — online and offline administration.
