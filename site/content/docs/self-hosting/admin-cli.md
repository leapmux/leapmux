---
title: "Administer a Running Hub"
description: "Tasks for the administrator of a LeapMux Hub with leapmux admin: change settings, create accounts, reset a password, end access, and issue a token for a script."
type: docs
weight: 11
---

This page shows the common tasks of an administrator. All of them use `leapmux admin`, which works on a running Hub from any computer.

The app has a part of these tasks: **Preferences → Administration** changes the settings of the Hub and its [Hub-wide apps](/docs/self-hosting/app-authorization/). Accounts, sessions, Workers of other people, tokens, and sign-in providers need the commands on this page.

If the Hub does not start, or if no administrator can sign in, use [Recover Access](/docs/self-hosting/recover/) instead. To get the first administrator on a new Hub, see [Create the first administrator](/docs/self-hosting/recover/#create-the-first-administrator).

## Sign in

On the computer that runs LeapMux in solo mode, skip this section. The commands need no sign-in there.

{{< callout type="warning" >}}
A new sign-in replaces the saved sign-in for the same Hub, together with its permissions. If you sign in with `admin:` permissions only, your other `leapmux` commands stop working. So keep the administrator sign-in in a folder of its own, as shown here.
{{< /callout >}}

1. In a shell outside LeapMux, make a second command with its own settings and its own sign-in. Add the line to the startup file of your shell to keep it:

   ```bash
   alias leapmux-admin='LEAPMUX_CONTROL_CONFIG_DIR=~/.leapmux-admin leapmux'
   ```

2. Sign in with the permissions that you need. Your web browser opens, and you confirm there:

   ```bash
   leapmux-admin auth login --hub https://hub.example.com \
     --scope "admin:read admin:settings admin:users admin:workers admin:apps"
   ```

3. Check the result:

   ```bash
   leapmux-admin admin user list
   ```

   The first administration command opens your browser again, because administration needs [elevation](/docs/security/authentication/#why-leapmux-asks-for-your-password-again). Click **Verify** there. The command then prints the list of accounts.

On a computer without a web browser, add `--device-code` to step 2. The command then prints an address and a code for a browser on another device.

The rest of this page writes `leapmux admin`. Use `leapmux-admin admin` if you made the second command.

`leapmux admin` refuses to run in a tab in LeapMux, so that an agent does not administer the Hub by accident. Do not save an administrator sign-in under an account that runs agents, because an agent can read the files of that account.

## Change a setting

```bash
leapmux admin settings list
leapmux admin settings get smtp
leapmux admin settings set signup_enabled true
```

A setting with several fields takes JSON. `set` changes only the fields that you write:

```bash
leapmux admin settings set smtp '{"host": "smtp.example.com", "from_address": "leapmux@example.com"}'
```

Give a secret with `set-secret`. The Hub encrypts it, and no command shows it again:

```bash
leapmux admin settings set-secret smtp '{"password": "<password>"}'
```

`leapmux admin settings reset <key>` restores the default value. The answer of each command shows whether the change works immediately (`hot`) or after a restart (`restart`). The [Configuration Reference](/docs/self-hosting/configuration-reference/) lists every key.

## Create an account

```bash
leapmux admin user create alice --email alice@example.com
```

The command asks for a password. Tell the person this password, and ask the person to change it under **Preferences → Account**.

- If the Hub sends email, add `--email-verified` when you know that the address is correct. Otherwise, the person must confirm it at the first sign-in.
- To create another administrator, add `--admin`.

People can also sign in with a [provider](/docs/self-hosting/sign-in-providers/), such as GitHub, instead of this password.

## Change an account

```bash
leapmux admin user get alice
leapmux admin user update alice --display-name "Alice Kim"
leapmux admin user grant-admin alice
leapmux admin user revoke-admin alice
```

A Hub always keeps at least one administrator. It refuses to remove the last one. To remove your own administrator rights, add `--force`.

## Reset a password

{{< callout type="warning" >}}
This ends every session and every app credential of the person, and it deletes every passkey. If you reset your own password, your own sign-in ends too.
{{< /callout >}}

```bash
leapmux admin user reset-password alice
```

The command asks for the new password. The Workers of the person stay connected, because they have credentials of their own.

## End access

| Task | Command |
| --- | --- |
| End one session | `leapmux admin session revoke <session>` |
| End every session and app credential of a person | `leapmux admin session revoke-user alice` |
| End one app credential or service token | `leapmux admin api-token revoke <token>` |
| End a delegation token, the credential of the tabs on one Worker | `leapmux admin delegation-token revoke <token>` |
| Remove a Worker | `leapmux admin worker deregister <worker>` |
| Cancel an unused registration key | `leapmux admin worker reg-key revoke <key>` |
| Delete an account | `leapmux admin user delete alice` |

Find the ID with the command `list` of the same group, for example `leapmux admin session list --user alice`.

`user delete` also deletes the workspaces of the person and removes all of the person's Workers from the Hub. The files on those machines stay. To delete an administrator, add `--force`.

For a theft, follow [A device was stolen](/docs/security/end-access/#a-device-was-stolen).

## Issue a token for a script

A script, such as a CI job, cannot sign in with a browser. An administrator issues a token for it with `leapmux admin api-token issue`.

[Create a token](/docs/guides/run-in-ci/#1-create-a-token) in "Run Agents from CI" has the commands. They work for every script when you change the account, the name, and the permissions. They use a sign-in of their own, because `leapmux-admin` has only `admin:` permissions, and a sign-in cannot issue a token that allows more than itself.

These rules apply:

- **Account:** A token reaches only the Workers and workspaces of its own account. A new account such as `ci-bot` has no Worker, so its token reaches nothing. Register a Worker with that account first.
- **Lifetime:** Always set `--ttl`, the lifetime in seconds. The token does not renew itself. A new password for the account ends it. Without `--ttl`, it lives as long as your own sign-in can still last, up to {{< duration absolute-cap >}}. Only in solo mode, a token without `--ttl` works for {{< duration access-token >}} and has a refresh token for the [OAuth API](/docs/reference/oauth-api/#refresh-a-token).
- **Permissions:** Allow only what the script needs. [App Authorization](/docs/self-hosting/app-authorization/) explains each permission. Without `--scope`, the token gets everything except the `admin:` permissions and `worker:setup`.
- **Use:** The script signs in with `leapmux auth login --hub <url> --with-token`. This command reads the token from standard input.
- **End:** The script must not run `leapmux auth logout`, because this ends the token on the Hub.
- **Administration:** Do not plan `leapmux admin` commands in a script. They need elevation, and a person must confirm that in a browser. The Hub refuses [six of them](/docs/security/authentication/#elevation-on-the-command-line) for every service token.

When the Hub can send email, the owner of the account gets a message about each new token.

## Look at Workers and the network

```bash
leapmux admin worker list
leapmux admin network status
```

- `worker list` shows the Workers of everybody. The status `active` means that the Worker is registered. The column `ONLINE` shows whether it is connected now, and `LAST SEEN` shows the time of its last connection.
- `network status` shows each address that the Hub listens on, where the address comes from, and an error if the Hub could not open it.

## Change the captcha and the rate limits

```bash
leapmux admin captcha get
leapmux admin captcha set --provider turnstile --site-key <site-key> --secret <secret>
leapmux admin captcha disable
```

`--provider` accepts `altcha` (the default), `recaptcha_v3`, and `turnstile`. A change of the provider also turns the captcha on. If you leave out `--provider`, `set` changes the values of the current provider and does not turn the captcha on.

```bash
leapmux admin rate-limit list
leapmux admin rate-limit set login_anonymous --max-attempts 5 --window 900
```

`set` does not turn on a limit that you turned off. Use `leapmux admin rate-limit enable <operation>` for that. The [Configuration Reference](/docs/self-hosting/configuration-reference/) shows what each limit counts.

## How to write an ID

- **A user:** the username, the ID, or the first 4 or more characters of the ID. `username:<name>` and `id:<id>` allow only one of these.
- **An app, a sign-in provider, or an API token:** the ID, the first 4 or more characters of it, or the name.
- **A Worker, a session, a registration key, or a delegation token:** the ID, or the first 4 or more characters of it. A name does not work here.

## Related

- [`leapmux admin`](/docs/reference/commands/admin/) lists every command and flag.
- [Recover Access](/docs/self-hosting/recover/) works without a running Hub.
- [Sign-in and Elevation](/docs/security/authentication/) explains why a command opens the browser.
- [Manage Workers](/docs/self-hosting/managing-workers/) shows how to register a Worker from a script, and how to remove one.
