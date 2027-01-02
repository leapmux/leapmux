---
title: "Admin"
description: "Reference for leapmux admin commands: administer Hub users, sessions, settings, and tokens."
type: docs
weight: 10
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

The commands on this page also take the [flags of every command](/docs/reference/commands/#flags-of-every-command). [Use the Command Line](/docs/cli/cli-guide/) explains how to sign in, select a target, and read the output.

## `leapmux admin`

Administer the Hub; needs an administrator's login (offline repair: `leapmux recover`).

### `leapmux admin settings`

Read and change the Hub's settings: sign-in policy, SMTP, timeouts, limits.

#### `leapmux admin settings list`

List every setting with its effective value.

_Aliases: `ls`._

```text
leapmux admin settings list [flags]
```

```sh
leapmux admin settings list
```

#### `leapmux admin settings get`

Show one setting, its value and its shape.

```text
leapmux admin settings get <key> [flags]
```

_Common: `<key>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin settings get session_duration_seconds
```

#### `leapmux admin settings set`

Set the public value of a setting from JSON or a bare value.

_Mutates state._

```text
leapmux admin settings set <key> <value> [flags]
```

| Argument | Description |
|---|---|
| `<value>` | A JSON value. A word that is not JSON is stored as a string. |

_Common: `<key>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin settings set signup_enabled false

# Set two fields of a setting that holds a document.
leapmux admin settings set smtp '{"host":"smtp.example.com","port":587}'
```

#### `leapmux admin settings set-secret`

Set the secret fields of a setting; the Hub stores them encrypted.

_Mutates state._

```text
leapmux admin settings set-secret <key> <json> [flags]
```

| Argument | Description |
|---|---|
| `<json>` | A JSON object of the secret fields, such as {"password":"..."}. |

_Common: `<key>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin settings set-secret smtp '{"password":"..."}'
```

#### `leapmux admin settings reset`

Restore the default value of a setting.

_Mutates state._

```text
leapmux admin settings reset <key> [flags]
```

_Common: `<key>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin settings reset session_duration_seconds
```

### `leapmux admin user`

Manage users.

#### `leapmux admin user list`

List users.

_Aliases: `ls`._

```text
leapmux admin user list [flags]
```

| Flag | Description |
|---|---|
| `--limit int` | page size (default: 50) |
| `--cursor string` | the cursor that the previous page printed |
| `--query string` | search query (empty = list all) |

```sh
leapmux admin user list

# Search by name or email.
leapmux admin user list --query alice
```

#### `leapmux admin user get`

Show a user.

```text
leapmux admin user get <user> [flags]
```

_Common: `<user>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin user get alice

# Select a user by id.
leapmux admin user get id:Ab3dE9
```

#### `leapmux admin user create`

Create a user.

_Aliases: `new` · Mutates state._

```text
leapmux admin user create <username> [flags]
```

| Flag | Description |
|---|---|
| `--password string` | password (prompted for when omitted, so it stays out of the shell history) |
| `--display-name string` | display name |
| `--email string` | email address |
| `--email-verified` | mark email as verified |
| `--admin` | grant admin privileges |

```sh
leapmux admin user create alice --email alice@example.com
```

#### `leapmux admin user update`

Change a user's name, email or verification.

_Mutates state._

```text
leapmux admin user update <user> [flags]
```

| Flag | Description |
|---|---|
| `--display-name string` | new display name |
| `--email string` | new email address |
| `--email-verified string` | mark email as verified (one of: true, false) |
| `--clear-pending-email` | clear any in-flight email verification (token + attempt counter) |

_Common: `<user>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin user update alice --display-name "Alice Kim"
```

#### `leapmux admin user delete`

Delete a user.

_Aliases: `rm` · Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux admin user delete <user> [flags]
```

| Flag | Description |
|---|---|
| `--force` | required to delete an admin user |

_Common: `<user>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin user delete alice
```

#### `leapmux admin user grant-admin`

Make a user an administrator.

_Mutates state._

```text
leapmux admin user grant-admin <user> [flags]
```

_Common: `<user>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin user grant-admin alice
```

#### `leapmux admin user revoke-admin`

Take a user's administrator access away.

_Mutates state._

```text
leapmux admin user revoke-admin <user> [flags]
```

| Flag | Description |
|---|---|
| `--force` | required to remove your own administrator access |

_Common: `<user>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin user revoke-admin alice
```

#### `leapmux admin user reset-password`

Set a user's password and revoke every credential they hold.

_Mutates state._

```text
leapmux admin user reset-password <user> [flags]
```

| Flag | Description |
|---|---|
| `--password string` | new password (prompted for when omitted, so it stays out of the shell history) |

_Common: `<user>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Prompt for the new password.
leapmux admin user reset-password alice
```

### `leapmux admin session`

List and revoke sign-in sessions.

#### `leapmux admin session list`

List active sessions, optionally filtered to one user.

_Aliases: `ls`._

```text
leapmux admin session list [flags]
```

| Flag | Description |
|---|---|
| `--limit int` | page size (default: 50) |
| `--cursor string` | the cursor that the previous page printed |

_Common: `--user` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin session list

# List one user's active sessions.
leapmux admin session list --user alice
```

#### `leapmux admin session revoke`

Revoke a session.

_Mutates state._

```text
leapmux admin session revoke <session> [flags]
```

| Argument | Description |
|---|---|
| `<session>` | A session id or unique prefix, as `leapmux admin session list` prints it. |

```sh
leapmux admin session revoke 4f1aC2
```

#### `leapmux admin session revoke-user`

End every session, API token, and delegation token of a user.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux admin session revoke-user <user> [flags]
```

_Common: `<user>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin session revoke-user alice
```

#### `leapmux admin session purge-expired`

Delete every expired session.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux admin session purge-expired [flags]
```

```sh
leapmux admin session purge-expired
```

### `leapmux admin worker`

Manage the Workers of every user.

#### `leapmux admin worker list`

List the Workers of every user.

_Aliases: `ls`._

```text
leapmux admin worker list [flags]
```

| Flag | Description |
|---|---|
| `--limit int` | page size (default: 50) |
| `--cursor string` | the cursor that the previous page printed |
| `--status string` | list the Workers with this registration status; an active Worker is registered, and it can be offline (one of: active, deleted, all; default: active) |

_Common: `--user` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin worker list

# Include the Workers that are gone.
leapmux admin worker list --status all
```

#### `leapmux admin worker get`

Show a Worker of any user.

```text
leapmux admin worker get <worker> [flags]
```

| Argument | Description |
|---|---|
| `<worker>` | A Worker id or unique prefix of 4 or more characters, as `leapmux admin worker list` prints it. |

```sh
leapmux admin worker get 5f2c9a1d
```

#### `leapmux admin worker deregister`

Remove a Worker from the account of its user. The command refuses the only machine that holds the workspace titles and the shared memory of this user.

_Mutates state._

```text
leapmux admin worker deregister <worker> [flags]
```

| Argument | Description |
|---|---|
| `<worker>` | A Worker id or unique prefix of 4 or more characters, as `leapmux admin worker list` prints it. |

| Flag | Description |
|---|---|
| `--remove-only-copy` | remove the Worker although no other machine holds the workspace titles and the shared memory; both are then lost |

```sh
leapmux admin worker deregister 5f2c9a1d
```

#### `leapmux admin worker reg-key`

Manage Worker registration keys.

##### `leapmux admin worker reg-key list`

List Worker registration keys.

_Aliases: `ls`._

```text
leapmux admin worker reg-key list [flags]
```

| Flag | Description |
|---|---|
| `--limit int` | page size (default: 50) |
| `--cursor string` | the cursor that the previous page printed |
| `--include-expired` | include revoked or expired keys (forensics; default shows only live keys) |

```sh
leapmux admin worker reg-key list
```

##### `leapmux admin worker reg-key revoke`

Revoke a Worker registration key.

_Mutates state._

```text
leapmux admin worker reg-key revoke <reg-key> [flags]
```

| Argument | Description |
|---|---|
| `<reg-key>` | A registration key id or unique prefix, as `leapmux admin worker reg-key list` prints it. |

```sh
leapmux admin worker reg-key revoke 9Zt4Kp
```

##### `leapmux admin worker reg-key purge-expired`

Delete every expired or revoked registration key.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux admin worker reg-key purge-expired [flags]
```

```sh
leapmux admin worker reg-key purge-expired
```

### `leapmux admin app`

Manage app registrations: what a consent screen authorizes.

#### `leapmux admin app list`

List app registrations.

_Aliases: `ls`._

```text
leapmux admin app list [flags]
```

| Flag | Description |
|---|---|
| `--limit int` | page size (default: 50) |
| `--cursor string` | the cursor that the previous page printed |
| `--include-revoked` | include retired apps |

```sh
leapmux admin app list
```

#### `leapmux admin app register`

Register an app; the Hub shows its secret once.

_Mutates state._

```text
leapmux admin app register <name> [flags]
```

| Flag | Description |
|---|---|
| `--uri string` | the app's home page |
| `--redirect-uri string` | comma-separated addresses the authorization may return to (required for the authorization_code grant) |
| `--scope string` | space-separated permissions this app may ask for, from: account:read, account:write, admin:apps, admin:read, admin:settings, admin:users, admin:workers, agent:read, agent:write, artifact:read, artifact:write, automation:deposit, automation:fire, automation:read, automation:write, browser:read, browser:write, computer:admin, computer:read, computer:write, file:read, file:write, git:read, git:write, memory:read, memory:write, terminal:read, terminal:write, tunnel:open, worker:admin, worker:exec, worker:read, worker:setup, workspace:read, workspace:write (required) |
| `--grant-type string` | comma-separated OAuth grant types; empty takes the RFC 7591 default of authorization_code and refresh_token |
| `--type string` | public (a binary a user holds; PKCE protects it) or confidential (a server that can keep a secret) (one of: public, confidential; default: public) |
| `--visibility string` | hub-wide (every account may authorize it; administrators only) or private (yours alone) (one of: hub-wide, private; default: hub-wide) |
| `--allow-elevation` | let this app run the step-up stage, which is what a sensitive change needs |

```sh
leapmux admin app register "Release bot" --scope "workspace:read" --redirect-uri http://127.0.0.1/callback
```

#### `leapmux admin app update`

Change the editable fields of an app.

_Mutates state._

```text
leapmux admin app update <app> [flags]
```

| Flag | Description |
|---|---|
| `--name string` | new app name |
| `--uri string` | new home page |
| `--redirect-uri string` | replace the redirect list (comma-separated) |
| `--scope string` | replace the permission ceiling; space-separated permissions this app may ask for, from: account:read, account:write, admin:apps, admin:read, admin:settings, admin:users, admin:workers, agent:read, agent:write, artifact:read, artifact:write, automation:deposit, automation:fire, automation:read, automation:write, browser:read, browser:write, computer:admin, computer:read, computer:write, file:read, file:write, git:read, git:write, memory:read, memory:write, terminal:read, terminal:write, tunnel:open, worker:admin, worker:exec, worker:read, worker:setup, workspace:read, workspace:write |
| `--grant-type string` | replace the grant-type list (comma-separated) |

_Common: `<app>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin app update lmx_app_x1y2 --name "Release bot 2"
```

#### `leapmux admin app verify`

Vouch for an app, so that its consent screen stops warning.

_Mutates state._

```text
leapmux admin app verify <app> [flags]
```

_Common: `<app>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin app verify lmx_app_x1y2
```

#### `leapmux admin app unverify`

Withdraw a vouch for an app.

_Mutates state._

```text
leapmux admin app unverify <app> [flags]
```

_Common: `<app>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin app unverify lmx_app_x1y2
```

#### `leapmux admin app allow-elevation`

Let an app ask a user to prove a factor again.

_Mutates state._

```text
leapmux admin app allow-elevation <app> [flags]
```

_Common: `<app>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin app allow-elevation lmx_app_x1y2
```

#### `leapmux admin app deny-elevation`

Take that permission away; every open elevation ends at the next call.

_Mutates state._

```text
leapmux admin app deny-elevation <app> [flags]
```

_Common: `<app>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin app deny-elevation lmx_app_x1y2
```

#### `leapmux admin app revoke`

Retire an app and revoke every credential it holds.

_Mutates state._

```text
leapmux admin app revoke <app> [flags]
```

_Common: `<app>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin app revoke lmx_app_x1y2
```

#### `leapmux admin app delete`

Delete an app that never held a credential.

_Aliases: `rm` · Mutates state._

```text
leapmux admin app delete <app> [flags]
```

_Common: `<app>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin app delete lmx_app_x1y2
```

### `leapmux admin idp`

Manage the OAuth and OIDC providers that users sign in with.

#### `leapmux admin idp add`

Add an OAuth or OIDC sign-in provider.

_Mutates state._

```text
leapmux admin idp add [flags]
```

**Provider**

| Flag | Description |
|---|---|
| `--type string` | provider type (one of: apple, github, google, oidc; required) |
| `--name string` | display name (defaults to the preset name) |
| `--issuer-url string` | OIDC issuer URL |

**Credentials**

| Flag | Description |
|---|---|
| `--client-id string` | OAuth client ID |
| `--client-secret string` | OAuth client secret |

**Behavior**

| Flag | Description |
|---|---|
| `--scopes string` | space-separated scopes |
| `--trust-email string` | trust verified provider emails (required for generic OIDC) (one of: true, false) |
| `--response-mode string` | OAuth callback response mode (defaults to form_post for apple, query otherwise) (one of: query, form_post) |

```sh
leapmux admin idp add --type github --client-id Iv1.abc --client-secret s3cr3t
```

#### `leapmux admin idp list`

List the sign-in providers.

_Aliases: `ls`._

```text
leapmux admin idp list [flags]
```

```sh
leapmux admin idp list
```

#### `leapmux admin idp remove`

Remove a sign-in provider.

_Aliases: `rm` · Mutates state._

```text
leapmux admin idp remove <idp> [flags]
```

| Flag | Description |
|---|---|
| `--force` | required to remove a provider that is the last login method of an account |

_Common: `<idp>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin idp remove 3hKd9s
```

#### `leapmux admin idp enable`

Enable a sign-in provider.

_Mutates state._

```text
leapmux admin idp enable <idp> [flags]
```

_Common: `<idp>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin idp enable 3hKd9s
```

#### `leapmux admin idp disable`

Disable a sign-in provider.

_Mutates state._

```text
leapmux admin idp disable <idp> [flags]
```

_Common: `<idp>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin idp disable 3hKd9s
```

#### `leapmux admin idp rotate-secret`

Replace a sign-in provider's client secret without removing linked users.

_Mutates state._

```text
leapmux admin idp rotate-secret <idp> [flags]
```

| Flag | Description |
|---|---|
| `--client-secret string` | new OAuth client secret (required) |

_Common: `<idp>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin idp rotate-secret 3hKd9s --client-secret new-s3cr3t
```

### `leapmux admin captcha`

Manage the bot protection: ALTCHA, reCAPTCHA v3 or Turnstile (a solo Hub never asks).

#### `leapmux admin captcha get`

Show the captcha configuration in effect.

_Does not support `-q` / `--quiet`._

```text
leapmux admin captcha get [flags]
```

```sh
leapmux admin captcha get
```

#### `leapmux admin captcha set`

Change the captcha settings, or switch the provider.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux admin captcha set [flags]
```

**Provider**

| Flag | Description |
|---|---|
| `--provider string` | provider alias; omit to tune the active provider (one of: altcha, recaptcha_v3, turnstile) |

**ALTCHA**

| Flag | Description |
|---|---|
| `--algorithm string` | ALTCHA algorithm (one of: ARGON2ID, PBKDF2/SHA-256, PBKDF2/SHA-384, PBKDF2/SHA-512, SCRYPT, SHA-256, SHA-384, SHA-512) |
| `--cost int` | algorithm cost parameter; 0 restores the default |
| `--memory-cost int` | algorithm memory cost; 0 restores the default |
| `--parallelism int` | algorithm parallelism; 0 restores the default |
| `--expires int` | challenge expiry seconds; 0 restores the default |

**External Providers**

| Flag | Description |
|---|---|
| `--site-key string` | provider site key |
| `--secret string` | provider secret (stored encrypted) |
| `--min-score number` | recaptcha_v3 minimum score (0 &lt; v &lt;= 1); 0 restores the default |

```sh
leapmux admin captcha set --provider turnstile --site-key 0x4AAA --secret s3cr3t
```

#### `leapmux admin captcha enable`

Turn captcha verification on.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux admin captcha enable [flags]
```

```sh
leapmux admin captcha enable
```

#### `leapmux admin captcha disable`

Turn captcha verification off; the honeypot check stays.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux admin captcha disable [flags]
```

```sh
leapmux admin captcha disable
```

#### `leapmux admin captcha reset`

Restore the captcha defaults of every provider, or of one.

_Mutates state._

```text
leapmux admin captcha reset [flags]
```

| Flag | Description |
|---|---|
| `--provider string` | reset one provider's row (omit = all captcha settings) (one of: altcha, recaptcha_v3, turnstile) |

```sh
leapmux admin captcha reset

# Reset one provider.
leapmux admin captcha reset --provider altcha
```

### `leapmux admin rate-limit`

Manage the rate limit of each user operation.

#### `leapmux admin rate-limit list`

List the rate limits of every operation.

_Aliases: `ls`._

```text
leapmux admin rate-limit list [flags]
```

```sh
leapmux admin rate-limit list
```

#### `leapmux admin rate-limit set`

Change the rate limit of an operation.

_Mutates state._

```text
leapmux admin rate-limit set <operation> [flags]
```

| Flag | Description |
|---|---|
| `--max-attempts int` | allowed failed attempts (or admitted requests for anonymous/setup limits) per window (1-1000); 0 restores the default |
| `--window int` | window seconds (60-86400); 0 restores the default |

_Common: `<operation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin rate-limit set elevation --max-attempts 5 --window 900
```

#### `leapmux admin rate-limit enable`

Turn on the rate limit of an operation.

_Mutates state._

```text
leapmux admin rate-limit enable <operation> [flags]
```

_Common: `<operation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin rate-limit enable elevation
```

#### `leapmux admin rate-limit disable`

Turn off the rate limit of an operation.

_Mutates state._

```text
leapmux admin rate-limit disable <operation> [flags]
```

_Common: `<operation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin rate-limit disable elevation
```

#### `leapmux admin rate-limit reset`

Restore the default rate limit of an operation.

_Mutates state._

```text
leapmux admin rate-limit reset <operation> [flags]
```

_Common: `<operation>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin rate-limit reset elevation
```

### `leapmux admin api-token`

Manage durable API tokens for scripts and integrations.

#### `leapmux admin api-token list`

List API tokens.

_Aliases: `ls`._

```text
leapmux admin api-token list [flags]
```

| Flag | Description |
|---|---|
| `--limit int` | page size (default: 50) |
| `--cursor string` | the cursor that the previous page printed |
| `--client-id string` | filter by app (empty = all apps) |
| `--include-revoked` | include revoked tokens (forensics; default lists live tokens only) |

_Common: `--user` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin api-token list

# List one user's tokens.
leapmux admin api-token list --user alice
```

#### `leapmux admin api-token issue`

Issue an API token that &lt;user&gt; owns.

_Mutates state._

```text
leapmux admin api-token issue <user> [flags]
```

| Flag | Description |
|---|---|
| `--client-id string` | the app this credential belongs to (empty = the built-in service-account registration) |
| `--installation-name string` | human-visible name for this installation, e.g. ci-runner-3 (required) |
| `--ttl int` | lifetime of the token in seconds, without renewal. With 0, a token from a CLI that signed in lives as long as that sign-in, up to one year. A token from a local solo instance without a sign-in then renews itself, with one hour of access at a time |
| `--scope string` | space- or comma-separated permissions, e.g. "file:read git:read" (omitting this flag excludes admin:* and worker:setup) |

_Common: `<user>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin api-token issue ci-bot --installation-name ci-runner-3 --scope "workspace:read"
```

#### `leapmux admin api-token revoke`

Revoke an API token.

_Mutates state._

```text
leapmux admin api-token revoke <token> [flags]
```

| Argument | Description |
|---|---|
| `<token>` | A token id or unique prefix, as the list command of this group prints it. |

```sh
leapmux admin api-token revoke 7Qx2Lm
```

### `leapmux admin delegation-token`

Manage the delegation tokens that Workers mint.

#### `leapmux admin delegation-token list`

List the delegation tokens that Workers minted.

_Aliases: `ls`._

```text
leapmux admin delegation-token list [flags]
```

| Flag | Description |
|---|---|
| `--limit int` | page size (default: 50) |
| `--cursor string` | the cursor that the previous page printed |
| `--include-revoked` | include revoked tokens (forensics; default lists live tokens only) |

_Common: `--user` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux admin delegation-token list
```

#### `leapmux admin delegation-token revoke`

Revoke a delegation token.

_Mutates state._

```text
leapmux admin delegation-token revoke <token> [flags]
```

| Argument | Description |
|---|---|
| `<token>` | A token id or unique prefix, as the list command of this group prints it. |

```sh
leapmux admin delegation-token revoke 7Qx2Lm
```

### `leapmux admin network`

Inspect the Hub's live TCP listeners, IPC sockets, and host network interfaces.

#### `leapmux admin network status`

Show the Hub's live TCP listeners, local IPC endpoints, and machine interfaces.

_Does not support `-q` / `--quiet`._

```text
leapmux admin network status [flags]
```

```sh
leapmux admin network status
leapmux admin network status --json
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `<key>` | A setting key, as `leapmux admin settings list` prints it. |
| `<user>` | A username, "id:&lt;id&gt;" for a user id, or "username:&lt;name&gt;". |
| `--user string` | filter by user: username, "id:&lt;id&gt;", "username:&lt;name&gt;", or user ID prefix (omit for all users) |
| `<app>` | An app's client id or unique prefix, as `leapmux admin app list` prints it. |
| `<idp>` | A sign-in provider id or unique prefix, as `leapmux admin idp list` prints it. |
| `<operation>` | One of: captcha, elevation, email_change, login_anonymous, oauth_anonymous, solo_password_setup, worker_approval, worker_registration. |
