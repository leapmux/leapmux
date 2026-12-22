---
title: "Recover Access"
description: "Create the first administrator of a LeapMux Hub, reset a password when nobody can sign in, and repair the keys or the database with leapmux recover."
type: docs
weight: 13
---

`leapmux recover` repairs a Hub without a sign-in. Use it to create the first administrator, or when no administrator can sign in. While the Hub runs and an administrator can sign in, use [`leapmux admin`](/docs/self-hosting/admin-cli/) instead.

The commands open the database and the key file directly. Run them on the Hub host, with the operating system account that runs the Hub. Everybody who can use this account controls the Hub, so restrict the access to it.

## Select the Hub

Each command must find the correct database. This depends on how the Hub runs:

| The Hub | Add to each command |
| --- | --- |
| `leapmux daemon hub` with the default data directory and the default database, SQLite | Nothing |
| `leapmux daemon hub` with a config file that sets `data_dir`, `storage`, or `encryption_key_path` | `--config <file>` |
| `leapmux daemon hub` with its own `--data-dir` | The same `--data-dir` |
| `leapmux up`, or LeapMux Desktop in solo mode | `--data-dir ~/.local/share/leapmux/solo/hub` |
| `leapmux daemon dev` | `--data-dir ~/.local/share/leapmux/dev/hub` |

- **Without `--config`,** a command opens `hub.db` and `encryption.key` in the data directory. It stops when the default config file, such as `~/.config/leapmux/hub/hub.yaml`, or a `LEAPMUX_HUB_` variable selects another database, key file, or data directory. The message contains the exact command to run instead. A config file that sets only other options, such as `listen`, stops no command.
- **With `--config`,** a command reads the file and the `LEAPMUX_HUB_` variables, as the Hub does. This is the only way to reach a Hub on PostgreSQL, MySQL, or another database server. For solo and dev mode, add `--data-dir` too, because the Hub has its files in `hub/`.

A command does not know a config file in another place, or the storage flags that you gave to `leapmux daemon hub start`. Give it that file with `--config`, or write the flags into a config file first.

{{< callout type="warning" >}}
In solo and dev mode, the Hub keeps its files in the directory `hub/` inside the data directory.

The directory above it, without `/hub`, is the wrong place. A command stops there, and its message contains the exact command to run instead.
{{< /callout >}}

## Create the first administrator

Do this on a new Hub before other people can reach it. Otherwise, the first person who opens the Hub becomes the administrator.

```bash
leapmux recover create-admin alice
```

The command asks for a password, and prints `Created administrator "alice"` with the database that holds the account. It works before the first start of the Hub, and also while the Hub runs. Then sign in with this account in the browser.

- In a script, give the password on standard input with `--password-stdin`. A password in `--password` is visible to other users of the machine.
- The command refuses to run when an administrator exists. Create other accounts with [`leapmux admin user create`](/docs/self-hosting/admin-cli/#create-an-account).

## Reset a password

{{< callout type="warning" >}}
This deletes every passkey of the account, and it ends every session and every app credential.
{{< /callout >}}

```bash
leapmux recover reset-password alice
```

The command asks for the new password. You do not need to stop the Hub. A running Hub ends the old sessions within a few seconds.

The account of solo mode has the name `solo`:

```bash
leapmux recover reset-password solo --data-dir ~/.local/share/leapmux/solo/hub
```

## All commands

| Command | The Hub can run | What it does |
| --- | --- | --- |
| `create-admin <username>` | Yes | Creates the first administrator. |
| `reset-password <user>` | Yes | Sets a new password, and ends all access of the account. |
| `encryption-key rotate` | Yes. Restart it after the command. | Adds a new key version to `encryption.key`. |
| `encryption-key reencrypt` | Yes, but only after the restart that follows `rotate` | Moves all data to the newest key version. |
| `encryption-key remove <version>` | Yes. Restart it after the command. | Removes an old key version that protects no data. |
| `encryption-key rotate-pepper --yes` | Yes. The effect starts with the next restart. | Makes every credential on the Hub invalid. |
| `db path` | Yes | Prints the path of the SQLite file. It prints this path also when the Hub uses another database. |
| `db version` | Yes | Prints the current and the newest version of the database schema. |
| `db migrate` | Stop it first | Updates the schema to the newest version. The Hub does this itself at each start, so you rarely need this command. |

[Rotate the encryption key](/docs/security/encryption-and-data/#rotate-the-encryption-key) and [End every credential at once](/docs/security/encryption-and-data/#end-every-credential-at-once) have the complete procedures for the key commands. [`leapmux recover`](/docs/reference/commands/recover/) lists every flag.

{{< callout type="warning" >}}
`leapmux recover db migrate --to <version>` with an older version goes back to that schema and can delete data. `--to 0` deletes every table. The command refuses both until you add `--yes`. Make a [backup](/docs/self-hosting/upgrade-backup-remove/) first.
{{< /callout >}}

## If something goes wrong

- **`... selects the ..., but this command would use the ...`:** The Hub uses another database than this command. Run the command that the hint shows.
- **`encryption key file ... is missing, but the database already contains encrypted data`:** `create-admin` never creates a new key for an existing database. [Restore the key file](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore).
- **`no encryption key file at ...`:** The command looks in the wrong directory, or the Hub never started. Check the directory in [Select the Hub](#select-the-hub).
- **`verify keyring`:** The key file does not belong to this database. See [The Hub does not start after a restore](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore).
- **`an administrator already exists`:** Use `reset-password` for that administrator.

## Related

- [Administer a Running Hub](/docs/self-hosting/admin-cli/) has the everyday tasks.
- [Encryption and Data](/docs/security/encryption-and-data/) explains the key file.
- [Fix Sign-in and Data Problems](/docs/troubleshooting/auth-and-data/) helps with a failed sign-in.
