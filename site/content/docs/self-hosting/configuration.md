---
title: "Configuration"
description: "Set the options of a LeapMux Hub or Worker, see which value wins, and choose the listen addresses, the trusted proxies, the database, and the limits."
type: docs
weight: 5
---

This guide shows where to set an option of a Hub or a Worker, and which value wins when you set it twice. Then it helps you to choose the addresses, the database, and the limits of a Hub. [Configuration Reference](/docs/self-hosting/configuration-reference/) lists every option.

If you use LeapMux on one computer only, you need no configuration.

## Two places for options

| | Startup options | Hub settings |
| --- | --- | --- |
| Examples | Listen addresses, data directory, database, all options of a Worker | Public address, sign-up, email, trusted proxies, limits |
| Where they are | Config file, environment variables, and flags | The database of the Hub |
| How you change them | Edit the file, and restart | **Preferences → Administration**, or `leapmux admin settings` |
| When a change applies | After the restart | Immediately, with [two exceptions](/docs/self-hosting/configuration-reference/#hub-settings) |

## Set a startup option

1. Create the config file of the mode, or open it. The mode is `hub`, `worker`, `solo`, or `dev`:

   ```text
   ~/.config/leapmux/<mode>/<mode>.yaml
   ```

2. Add the option, for example in `~/.config/leapmux/hub/hub.yaml`:

   ```yaml
   log_level: debug
   ```

3. Restart LeapMux. For `worker`, `solo`, and `dev`, a restart ends the running agents and shells, so check that nothing important runs.

   ```bash
   leapmux daemon hub restart
   ```

4. Check the result. The line `Readiness` says `ready`.

   ```bash
   leapmux daemon hub status
   ```

LeapMux gives no message about a key that it does not know. If an option has no effect, check its spelling first.

On Windows, the file is `%APPDATA%\leapmux\<mode>\<mode>.yaml`. [CLI Reference](/docs/reference/cli-reference/) lists the location of every file.

### Use another file or another data directory

Pass `--config <path>` to use a file in another place. The data directory does not move with the file. Set it with `data_dir` in the file, or with `--data-dir`.

The data directory identifies the instance. Pass the same `--config` or `--data-dir` to every later command, such as `status`, `logs`, and `restart`. Run these commands as the same OS account too. With `sudo`, the default directory is the one of `root`, so the command finds another instance or none.

`leapmux recover` uses a config file only when you give it with `--config`. If your file changes the data directory, the database, or the place of the key file, pass `--config`, also for the default file. [Select the Hub](/docs/self-hosting/recover/#select-the-hub) explains the reason.

## Which value wins

If you set an option in several places, LeapMux uses the first of these values:

1. The flag, such as `--log-level debug`
2. The environment variable, such as `LEAPMUX_HUB_LOG_LEVEL=debug`
3. The config file
4. The default

Two rules surprise many administrators:

- **A background service remembers its flags.** When you pass a flag to `leapmux daemon hub start` or `restart`, LeapMux saves it. The flag then wins over the config file at every later start. Prefer the config file for a service. [Run as a Service](/docs/self-hosting/services/) shows how to change saved flags.
- **A background service does not see the variables of your shell.** Give it a file with `--environment-file`. See [Run as a Service](/docs/self-hosting/services/).

## Example: a Hub with PostgreSQL

This Hub accepts connections from its own machine only, because a [reverse proxy](/docs/self-hosting/reverse-proxy/) with HTTPS is in front of it. Run the commands with the account that runs the Hub.

1. Create the config file, and allow only this account to read it, because it will hold a password:

   ```bash
   mkdir -p ~/.config/leapmux/hub
   touch ~/.config/leapmux/hub/hub.yaml
   chmod 600 ~/.config/leapmux/hub/hub.yaml
   ```

2. Open the file in an editor, and add these lines. Replace the password and the host of the database. If the password has a special character, write it as in a URL, for example `%40` for `@`.

   ```yaml
   listen:
     - "127.0.0.1:4327"
   storage:
     type: postgres
     postgres:
       dsn: "postgres://leapmux:<password>@db.internal:5432/leapmux?sslmode=require"
   ```

3. Create the administrator. Without `--config`, this command creates the account in a new SQLite database and not in PostgreSQL:

   ```bash
   leapmux recover create-admin alice --config ~/.config/leapmux/hub/hub.yaml
   ```

4. Start the Hub. It reads the default file without a flag:

   ```bash
   leapmux daemon hub start --startup=boot
   ```

The Hub still keeps its key file, `encryption.key`, in the data directory on this machine. [Back it up](/docs/self-hosting/upgrade-backup-remove/) together with the database.

[Production Checklist](/docs/self-hosting/production-checklist/) lists the other steps for a team. For Docker, see [Run in a Container](/docs/self-hosting/containers/).

## Example: a Worker on a small machine

```yaml
# ~/.config/leapmux/worker/worker.yaml
agent_startup_concurrency: 1
browser_enabled: false
```

After a restart, this Worker starts its agents one after another, so that they do not fill the memory at the same time. It opens no browser tabs. The address of the Hub is not in this file, because [the registration](/docs/machines/outbound-worker/) saves it.

## Listen addresses

`listen` is the list of the addresses that the Hub listens on. An entry is a TCP address, or a local socket for programs on the same machine.

```yaml
listen:
  - "127.0.0.1:4327"
  - "unix:/home/leapmux/hub.sock"
```

| Mode | Default address | Who must sign in |
| --- | --- | --- |
| `hub`, `dev` | `:4327`, which is every network of the machine | Everybody |
| `solo` | `127.0.0.1:4327`, which is this computer only | Everybody in a web browser, after you set a password |

- **Your list replaces the default.** With `listen: ["127.0.0.1:8080"]`, the Hub does not listen on port 4327.
- **The Hub always has a local socket.** If your list has none, LeapMux adds its default socket. A list with only a socket turns TCP off.
- **The local socket of `solo` needs no sign-in,** but only the OS account that runs LeapMux can use it. In `hub` and `dev`, a program must sign in there too.
- **When you choose another socket,** the `leapmux` command does not find it by itself. Pass `--hub unix:/home/leapmux/hub.sock`. The directory of the socket must exist. On Windows, a socket is a named pipe: `npipe:<name>`.
- **If LeapMux reports "the default local socket of the Hub … is … bytes",** the path of the socket is too long for the system. Set the variable `LEAPMUX_RUNTIME_DIR` to a shorter directory.

To see the addresses in use, run `leapmux admin network status`.

In `solo`, you can add addresses in the app without a restart. See [Use a Phone or Another Computer](/docs/machines/phone-and-other-devices/).

## Trusted reverse proxies

Behind a reverse proxy, every connection comes from the proxy. The proxy tells the Hub the real address of the user in a header. Any client can send such a header, so the Hub ignores it until you say which proxies to trust.

If your proxy writes the header `Forwarded` and not `X-Forwarded-For`, [select that header](#how-the-hub-reads-the-headers) before you add the proxy. Otherwise the Hub reads an `X-Forwarded-For` that the client wrote, and a client can choose its own address.

Add the address of the proxy in **Preferences → Administration → Network Access → Trusted reverse proxies**, or with a command:

```bash
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

The Hub then uses the real address for its rate limits and in the list of sessions. It also knows that the user came over HTTPS, and it sets secure cookies. Everybody whose sign-in has no secure cookie yet must then sign in again. So set the public address first, in [the order of the proxy page](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies).

You can write an entry in these forms:

| Form | Example |
| --- | --- |
| One address | `192.0.2.10`, `2001:db8::10` |
| A network | `192.168.0.0/24`, `2001:db8::/64` |
| A range | `192.168.0.1-192.168.0.100`, or shorter `192.168.0.1-100` |
| A provider | `cloudflare`, `cloudfront` |

The list has at most 32 entries, and two entries must not overlap.

{{< callout type="warning" >}}
`cloudflare` and `cloudfront` trust every customer of that provider, not only your account. Allow connections to your server only from your own distribution, or turn on authenticated origin requests at the provider.
{{< /callout >}}

The address ranges of the two providers are part of LeapMux. LeapMux does not download new ones, so add a missing address yourself.

### How the Hub reads the headers

- The Hub reads only the header that `trusted_proxy_header` selects. The default is `X-Forwarded-For` together with `X-Forwarded-Proto`, which most proxies write.
- If your proxy writes `Forwarded` instead, select it in **Preferences → Administration → Network Access → Header of the trusted proxies**, or with `leapmux admin settings set trusted_proxy_header forwarded`. Do this before you add the address of the proxy. Your proxy must replace this header. Otherwise a client can choose its own address.
- The Hub reads the list of addresses from right to left and takes the first address that you do not trust.
- If the header is malformed, or if you trust every address in it, the Hub does not know the address of the user. It never tries the other header.

## Choose a database

`storage.type` selects the database of the Hub. LeapMux creates and updates the tables when the Hub starts. No command moves the data from one type to another, so choose before you invite people.

| `storage.type` | Choose it when |
| --- | --- |
| `sqlite` (default) | You run the Hub on one server. It needs no other program. |
| `postgres` | You want an external database, for example with managed backups. This is the best choice for a team. |
| `mysql` | Your team already runs MySQL. |
| `cockroachdb`, `yugabytedb`, `tidb` | Your team already runs this database. TiDB needs [more preparation](/docs/self-hosting/configuration-reference/#mysql-and-tidb). |

[Configuration Reference](/docs/self-hosting/configuration-reference/#storage-backends) shows the form of each database address.

{{< callout type="warning" >}}
**Run only one Hub for each database.** A second Hub refuses to start, also with PostgreSQL. An external database gives you better backups, but no second Hub for more load.
{{< /callout >}}

[After a crash](/docs/self-hosting/services/#after-a-crash), wait 30 seconds before you start the Hub again. The modes `solo` and `dev` wait by themselves.

## Limits for each user

The setting `limits` protects the Hub against one user who opens too much. Most teams never reach the defaults.

- **`max_connections_per_user`** is `32`. An open window of the web app uses two connections, for any number of Workers. The default is therefore enough for 16 windows. Running `leapmux` commands and tunnels count too. A window that shows a browser tab or a Computer tab opens one more connection for the video. The Hub counts these connections separately, with the same limit. When a user reaches a limit, the Hub refuses the next connection of that kind and keeps the open ones.
- **`max_workers_per_user`** is `64`. A machine that LeapMux connects to over SSH counts too. A user at the limit cannot add another machine.

This command allows 64 connections. `0` turns a limit off.

```bash
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

The Hub also limits the memory that slow connections can use. It chooses the amount by itself, and [Memory for slow connections](/docs/self-hosting/configuration-reference/#memory-for-slow-connections) explains when to change it.

## Related

- [Configuration Reference](/docs/self-hosting/configuration-reference/): every key, flag, and setting.
- [Reverse Proxy](/docs/self-hosting/reverse-proxy/): HTTPS in front of the Hub, with tested files.
- [Run as a Service](/docs/self-hosting/services/): start, stop, and change a background service.
- [Trust Model](/docs/security/trust-model/): what the Hub can see.
