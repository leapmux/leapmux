---
title: "Encryption and Data"
description: "Which data LeapMux stores on the Hub, on a Worker, and in the browser, what it encrypts, how to protect the key file, and how to rotate the keys."
type: docs
weight: 4
---

This page lists the data that LeapMux stores on a disk, states how each part is protected, and shows how to change the keys of a Hub. For data on its way through the Hub, see [Trust Model](/docs/security/trust-model/).

## Where data is stored

### On the Hub

The Hub stores its data in one database. By default, this is the file `hub.db` in its data directory. The Hub encrypts a part of the data. The key is in a separate file, `encryption.key`. So the encryption helps when somebody copies the database alone. It does not help when somebody copies the complete data directory.

**Encrypted with `encryption.key`:**

- Password hashes, public keys of passkeys, and account preferences
- The IP address and the browser of each session
- The history of layout changes
- Sign-in providers with their client secrets, and registered apps
- The names and permissions of app credentials
- All settings of the Hub

The Hub hashes a password with Argon2id before it encrypts the hash.

**Sealed by your machines,** so the Hub cannot open it, also not with `encryption.key`. The Hub deletes it after {{< duration account-store-retention >}}, [with one exception](/docs/security/trust-model/#how-leapmux-protects-workspace-titles):

- Each change of a workspace title or of the [shared memory](/docs/workspace/shared-memory/), until each of your machines has it
- A complete copy for a machine that waits for one, with all titles, all entries, and their earlier versions

[How LeapMux protects workspace titles](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) states the limits of this encryption.

**Stored only as a digest,** so nobody can read the secret back. The digest is HMAC-SHA256 with the pepper from `encryption.key`:

- Session secrets, app credentials, delegation tokens, and authorization codes
- Worker credentials and registration keys
- Secrets of confidential apps

**Not encrypted,** because the Hub searches, sorts, or checks these values:

- Usernames, display names, email addresses, and identities at linked providers
- IDs, times, counters, and public keys of Workers
- The current layout: the type, the Worker, and the place of each tab, the view of file and artifact tabs, and the size of tiles and windows
- The ID and the version number of each title and each object of the shared memory. They stay without a time limit, also after a deletion.

Device codes, codes of new Workers, and unfinished sign-ins exist only in memory, and a restart of the Hub ends them.

Two secrets that work only once have a digest without the pepper (SHA-256): the link for account recovery, and a registration key that a Worker already used. Both are long random values.

### On a Worker

| Data | File | Protection |
| --- | --- | --- |
| Conversations, side chats with the text that you selected and the steps behind each answer, terminal output, artifacts, worktree records, usage, the list of SSH machines, the titles of **all** your workspaces, and the complete shared memory | `worker.db` in the data directory | Not encrypted. Only the account of the Worker can read the file (mode `0600`). |
| The key of the Worker and its Hub credential | `credentials.json` in the data directory | Not encrypted, mode `0600`. Treat it as a password. |
| The same secrets, while a registration is not complete | `pending-registration.json` in the state directory | Not encrypted, mode `0600`. LeapMux deletes the file when the registration is complete, or when the Hub refuses the registration. |

The Worker deletes a [side chat](/docs/agents/side-chats/#find-a-side-chat-again) 30 days after its last question.

Conversations, side chats, and terminal output can contain source code and passwords. Turn on the disk encryption of the operating system on every Worker. Every Worker also holds the titles and the shared memory of your whole account, as [Where LeapMux keeps the memory and the titles](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles) describes.

A machine on which LeapMux started a Worker over SSH stores the same files below `~/.local/share/leapmux/ssh-worker/`. The list of SSH machines holds addresses, options, and the paths of key files. It never holds a private key, a passphrase, or a password.

### On your computer

| Data | Place | Protection |
| --- | --- | --- |
| The sign-in of the `leapmux` command | One file for each Hub in the [state directory of the command](/docs/reference/cli-reference/) | Not encrypted, mode `0600`. Treat it as a password. |
| SSH passwords and passphrases that you chose to save in LeapMux Desktop | The password store of the operating system: macOS Keychain, Windows Credential Manager, or Secret Service on Linux | Protected by the operating system. Without such a store, LeapMux saves nothing. |
| The SSH machines that the `leapmux` command uses without a Hub | `ssh-hosts.json` in the [configuration directory of the command](/docs/reference/cli-reference/) | Not encrypted, mode `0600`. It holds no key and no password. |
| Settings of LeapMux Desktop, and an index of the saved SSH passwords | Two JSON files with mode `0600` | Not encrypted. They hold no password and no text of an SSH prompt. |
| The [log files of LeapMux Desktop](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is) | The folder `desktop/logs` in the [state folder](/docs/reference/cli-reference/#files-and-directories) | Not encrypted, mode `0600`. LeapMux writes no password, no token, and no text of a chat to them. |

### In the browser

Your web browser and LeapMux Desktop keep data so that the app opens fast. This data is not encrypted. Each account has its own data.

| Data | How long it stays without use |
| --- | --- |
| Messages and code that you viewed | 7 days, or until your session ends or another account signs in |
| Unsent messages | 7 days |
| Titles of tabs and workspaces, the repositories of your workspaces, closed tabs, drafts of new tabs, names of Workers, folders that you opened, and usage numbers | 30 days |
| The keys of your Workers, and the settings of this browser | 1 year |

When your session ends or another account signs in, LeapMux deletes the messages and the code that you viewed. The other entries stay until their time has passed. LeapMux can delete data only while it is open. In a browser in which you never open LeapMux again, everything therefore stays longer.

### Delete the data when you log out

When you choose **Log Out…**, LeapMux asks what happens to the data that stays. Turn on **Also delete this data from this browser** before you leave a shared computer. In LeapMux Desktop, the checkbox is **Also delete this data from this app**.

- **What LeapMux deletes:** every entry of your account in the table, except the last row. You cannot get an unsent message back.
- **What stays:** the keys of your Workers, because they protect your next connection, and the settings of this browser. If you pinned or unpinned a checkout and the Hub did not confirm it yet, that change stays too. The data of other accounts and of other Hubs does not change.
- **Your other browser tabs:** every other tab of this browser with the same account signs out and deletes its data too.
- **If the deletion fails:** LeapMux signs you out all the same, and a message says that the data is still there.

With **Don't ask again**, LeapMux applies your choice to every later sign-out on this device. To change it, open **Preferences → Advanced → When you log out**.

LeapMux asks only when you choose to sign out. A session that expires, or that you end from another device, deletes only the messages and the code that you viewed.

To delete the keys of your Workers and the settings too, clear the site data of the Hub in the browser. For LeapMux Desktop, delete the folders of its window, which [Remove](/docs/getting-started/installation/#remove) lists.

## The key file of the Hub

`encryption.key` is a text file with two kinds of secrets:

- **Encryption keys,** each with a version number. The Hub encrypts new data with the highest version. It keeps older versions to read older data.
- **The pepper,** one secret for all digests of credentials.

```text
1:<key 1, in Base64>
2:<key 2, in Base64>
# HMAC pepper for Hub credential digests (regenerate via: leapmux recover encryption-key rotate-pepper)
pepper:<pepper, in Base64>
```

The Hub creates the file at its first start, in its data directory, with mode `0600`. In solo and dev mode, that is the `hub/` directory inside the data directory. To store the file in another place, set `encryption_key_path` in the config file. The environment variable `LEAPMUX_HUB_ENCRYPTION_KEY_PATH` and, for `leapmux daemon hub`, the flag `--encryption-key-path` do the same. Prefer the config file: the [recovery commands](/docs/self-hosting/recover/) read it, and they have no such flag.

{{< callout type="warning" >}}
Whoever has `encryption.key` and the database can read everything that the Hub encrypts. Whoever loses `encryption.key` loses this data permanently. Store a copy of both, together, in a safe place. [Upgrade, Back Up, and Remove](/docs/self-hosting/upgrade-backup-remove/) has the commands.
{{< /callout >}}

LeapMux encrypts with XChaCha20-Poly1305. Each encrypted value is tied to its table, column, and row, so nobody can move it to another place in the database without detection.

## Rotate the encryption key

Rotate the key when your security rules require it, or when a person who could read the file leaves. Users notice only the two short restarts: sessions, Workers, and credentials continue to work. The old key can still read each copy of the database from before the rotation.

Run the commands on the Hub host as the account that runs the Hub. [Select the Hub](/docs/self-hosting/recover/#select-the-hub) shows whether you must add `--config` or `--data-dir` to each `leapmux recover` command. In solo mode, you always add `--data-dir`, and you restart with `leapmux daemon solo restart`, or quit LeapMux Desktop and open it again.

{{% steps %}}

### Generate a new active key version

```bash
leapmux recover encryption-key rotate
```

The command prints the new version number, for example `Added encryption key version 2.`

### Restart the Hub

```bash
leapmux daemon hub restart
```

The Hub reads the key file only at its start. Do not skip this step. If you do the next step first, the running Hub cannot read the data that the next step writes, and requests fail until you restart it.

### Re-encrypt existing persistent rows

```bash
leapmux recover encryption-key reencrypt
```

The command moves all data from older versions to the new one. If it stops in the middle, run it again. It continues with the rest.

### Remove the retired key version (optional)

```bash
leapmux recover encryption-key remove 1
leapmux daemon hub restart
```

The command refuses to remove a version that still protects data. An older backup still needs the old key, so keep the `encryption.key` of that backup beside its database.

{{% /steps %}}

## End every credential at once

Rotate the pepper when somebody could have copied `encryption.key` or the database. Every digest becomes invalid, so every credential ends.

{{< callout type="warning" >}}
You cannot undo this. After the restart, every browser is signed out, every Worker is refused, and every app credential, delegation token, app secret, and registration key is invalid.
{{< /callout >}}

```bash
leapmux recover encryption-key rotate-pepper --yes
leapmux daemon hub restart
```

Then bring everything back:

1. Sign in again, in the browser and with `leapmux auth login`, and tell your users to do the same. Passwords and passkeys still work.
2. Register each Worker again. Remove its old entry with `leapmux admin worker deregister <worker>`, and stop the Worker. When an account has only this machine, add `--remove-only-copy`. Its workspace titles and its shared memory come back with the machine, so keep its `worker.db`. Delete `credentials.json` on its machine, and [register it again](/docs/machines/outbound-worker/). It gets a new ID. The Worker of solo mode and of LeapMux Desktop does this by itself.
3. Issue new tokens for your scripts with [`leapmux admin api-token issue`](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script).
4. Register each confidential app again, because its secret is invalid.

If somebody could have copied the key file, also [rotate the encryption key](#rotate-the-encryption-key). A new pepper does not change what the old encryption key can read.

## If you lost the key file

The Hub never starts with a missing or a wrong key when its database already holds encrypted data. It also never creates a new key file for such a database. [Fix Sign-in and Data Problems](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore) shows the messages and what to do.

- **You have a backup:** Restore `encryption.key` and the database from the same backup.
- **You have no copy of the key:** The encrypted data is lost. Move the old database away, start the Hub with an empty one, create the accounts again, and register each Worker again.

## Related

- [Upgrade, Back Up, and Remove](/docs/self-hosting/upgrade-backup-remove/) has the commands for a backup and a restore.
- [Recover Access](/docs/self-hosting/recover/) lists every offline command and how it finds the Hub.
- [End Access](/docs/security/end-access/) shows how to end one credential instead of all.
