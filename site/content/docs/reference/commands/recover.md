---
title: "Recover"
description: "Reference for leapmux recover: create an administrator, reset a password, rotate encryption keys, and migrate the Hub database offline."
type: docs
weight: 15
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

Run these commands on the computer that runs LeapMux, because they act on that computer only. They take the output flags of the [flags of every command](/docs/reference/commands/#flags-of-every-command), but not `--hub`, `--ssh`, or `--via-worker`. They open the database and the key file of the Hub directly. Read [Recover Access](/docs/self-hosting/recover/) first. It states which commands need a stopped Hub.

## `leapmux recover`

Repair a Hub without signing in (opens its database directly).

### `leapmux recover create-admin`

Create the initial administrator (refuses once any admin exists).

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux recover create-admin <username> [flags]
```

| Argument | Description |
|---|---|
| `<username>` | The username of the new administrator. |

| Flag | Description |
|---|---|
| `--password string` | password; a terminal prompt asks for it when this flag is absent |
| `--password-stdin` | read one password from a pipe or file on standard input |
| `--display-name string` | display name; the username when this flag is absent |

_Common: `--data-dir`, `--config` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Create the first administrator; the command prompts for the password.
leapmux recover create-admin alice
```

### `leapmux recover reset-password`

Reset a user's password and revoke all their sessions.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux recover reset-password <user> [flags]
```

| Argument | Description |
|---|---|
| `<user>` | A username, "id:&lt;id&gt;" for a user id, or "username:&lt;name&gt;". |

| Flag | Description |
|---|---|
| `--password string` | new password; a terminal prompt asks for it when this flag is absent |

_Common: `--data-dir`, `--config` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Reset the password of alice; the command prompts for the new password.
leapmux recover reset-password alice

# Select the user by id.
leapmux recover reset-password id:0193c0de-7a1b-7c2d-8e3f-4a5b6c7d8e9f
```

### `leapmux recover encryption-key`

Manage encryption keys.

#### `leapmux recover encryption-key rotate`

Generate and add a new encryption key version.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux recover encryption-key rotate [flags]
```

_Common: `--data-dir`, `--config` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux recover encryption-key rotate
```

#### `leapmux recover encryption-key remove`

Remove an old encryption key version.

_Aliases: `rm` · Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux recover encryption-key remove <version> [flags]
```

| Argument | Description |
|---|---|
| `<version>` | The key version to remove, from 1 to 4294967295. The active version cannot be removed. |

_Common: `--data-dir`, `--config` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Remove version 1 after reencrypt moved every encrypted row to a later version.
leapmux recover encryption-key remove 1
```

#### `leapmux recover encryption-key reencrypt`

Re-encrypt all encrypted rows with the active key.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux recover encryption-key reencrypt [flags]
```

_Common: `--data-dir`, `--config` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Run it after rotate and a restart of the Hub.
leapmux recover encryption-key reencrypt
```

#### `leapmux recover encryption-key rotate-pepper`

Rotate the token pepper. After the Hub restarts, the rotation has these effects:

- Signs out every session.
- Invalidates every Worker auth token.
- Invalidates API and delegation tokens and confidential app secrets.
- Invalidates live registration keys, pending device codes, and pending OAuth authorization codes.

The encryption key ring stays unchanged.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux recover encryption-key rotate-pepper [flags]
```

| Flag | Description |
|---|---|
| `--yes` | confirm the effects of the rotation, which the command help lists |

_Common: `--data-dir`, `--config` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux recover encryption-key rotate-pepper --yes
```

### `leapmux recover db`

Database utilities.

#### `leapmux recover db path`

Print the path of the SQLite database of the Hub. A Hub on PostgreSQL or MySQL keeps its data on that server instead.

_Does not support `-q` / `--quiet`._

```text
leapmux recover db path [flags]
```

_Common: `--data-dir`, `--config` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux recover db path
```

#### `leapmux recover db migrate`

Migrate the schema of the database to the latest version, or to the version that `--to` gives.

An older version can delete data, and version 0 deletes every table. Make a backup first, and confirm such a migration with `--yes`. Without `--yes`, the command refuses it and changes nothing.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux recover db migrate [flags]
```

| Flag | Description |
|---|---|
| `--to int` | the schema version to migrate to; an older version can delete data, and 0 deletes every table (default: the latest version) |
| `--yes` | confirm a migration to an older version, which can delete data |

_Common: `--data-dir`, `--config` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux recover db migrate

# Migrate a Hub whose config file selects PostgreSQL.
leapmux recover db migrate --config /etc/leapmux/hub.yaml
```

#### `leapmux recover db version`

Show current schema version.

_Does not support `-q` / `--quiet`._

```text
leapmux recover db version [flags]
```

_Common: `--data-dir`, `--config` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux recover db version
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `--data-dir string` | data directory of the Hub; for a solo or dev instance, this is the directory hub/ inside its data directory (default: the data_dir of `--config`, or ~/.local/share/leapmux/hub without `--config`) |
| `--config string` | config file whose storage settings select the database, for a Hub on PostgreSQL or MySQL; without it, the command opens the SQLite database in `--data-dir`, and stops when the default config file selects another one |
