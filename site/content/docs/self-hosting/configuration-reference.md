---
title: "Configuration Reference"
description: "Every key, flag, and environment variable of the LeapMux Hub and Worker, every Hub setting with its limits, the health endpoints, and all metrics."
type: docs
weight: 14
llms_full: false
---

This page lists every option of the LeapMux Hub and Worker, with its default and its limits. [Configuration](/docs/self-hosting/configuration/) explains where to set an option and which value wins.

A script can read the same tables as JSON from [`/config-reference.json`](/config-reference.json).

{{< table-filter placeholder="Filter by key, flag, or metric..." >}}

## How to read the tables

- **Config key:** The key in the YAML config file. A key with a dot is nested, so `storage.type` is `type` below `storage`.
- **CLI flag:** The flag of [`leapmux daemon <mode> start`](/docs/reference/commands/daemon/).
- **Environment variable:** The key in capital letters, with a prefix. For `hub`, `solo`, and `dev`, the prefix is `LEAPMUX_HUB_`, so `log_level` is `LEAPMUX_HUB_LOG_LEVEL`. For a Worker, the prefix is `LEAPMUX_WORKER_`. A key with a dot has no environment variable. `LEAPMUX_HUB_LISTEN` takes several addresses with commas between them.

### Durations

A key such as `agent_startup_timeout` takes a number with a unit: `30s`, `1h30m`, or `2d12h`. The units are `ns`, `us`, `ms`, `s`, `m`, `h`, `d`, and `w`. A number without a unit is a number of seconds.

The settings in the Hub database, such as `timeouts`, take a plain number of seconds.

## Hub configuration

The modes `hub`, `solo`, and `dev` read these options.

### Server options

| Config key | CLI flag | Default | Meaning |
| --- | --- | --- | --- |
| `listen` | `--listen` (repeatable) | `:4327`, or `127.0.0.1:4327` in `solo` | The addresses that the Hub listens on. See [Listen addresses](/docs/self-hosting/configuration/#listen-addresses). |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/<mode>` | The directory for the database, the keys, and the locks. |
| `encryption_key_path` | `--encryption-key-path` (`hub` only) | `{data_dir}/encryption.key` | The file with the encryption keys and the token pepper. Use an absolute path. |
| `log_level` | `--log-level` | `info` | `debug`, `info`, `warn`, or `error`. |
| `dev_frontend` | `--dev-frontend` | *(empty)* | The URL of a frontend dev server. Only for the development of LeapMux itself. |

- **Relative paths:** A relative `data_dir` starts at the directory of the config file. LeapMux uses `encryption_key_path` and `storage.sqlite.path` exactly as you write them. It does not replace `~` there, so always write an absolute path.
- **`solo` and `dev`:** The Hub uses `<data_dir>/hub/`, and its Worker uses `<data_dir>/worker/`. The database is therefore `<data_dir>/hub/hub.db`, and the key file is `<data_dir>/hub/encryption.key`.
- **`encryption_key_path` in `solo` and `dev`:** Set it in the config file, or with `LEAPMUX_HUB_ENCRYPTION_KEY_PATH`.

### The Worker of `solo` and `dev`

In `solo` and `dev`, the Hub runs a Worker in the same process. This Worker has no config file of its own. Its options are in `solo.yaml` or `dev.yaml`, are flags of `leapmux daemon solo start`, or have the prefix `LEAPMUX_HUB_`.

The column "In solo and dev" of the [Worker tables](#worker-configuration) shows which options this Worker takes. The mode `hub` runs no Worker. It refuses these flags, and it ignores these keys in `hub.yaml`.

### Hub settings

These settings are in the database of the Hub. Change them in **Preferences → Administration**, or with [`leapmux admin settings`](/docs/self-hosting/admin-cli/):

```bash
leapmux admin settings set session_duration_seconds 86400
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

A setting with fields takes a JSON document. Each field that you leave out keeps its value.

Every change applies immediately, except a change of `max_message_size_bytes` or `queue_budget`. These two apply after a restart of the Hub. The `leapmux` command calls the two groups `hot` and `restart`.

| Setting key | Value | Default | Rules |
| --- | --- | --- | --- |
| `public_url` | String | *(empty)* | The address that people open, such as `https://hub.example.com`. Scheme, host, and port only, without a path or a slash at the end. |
| `secure_cookies` | Boolean | `false` | Uses `__Host-` cookies, which a browser accepts over HTTPS only. |
| `trusted_proxy_ranges` | List of strings | `[]` | At most 32 entries. See [Trusted reverse proxies](/docs/self-hosting/configuration/#trusted-reverse-proxies). |
| `extra_listen_addresses` | `{"addresses": [...]}` | *(empty)* | `solo` only. At most 8 addresses with a port, such as `192.168.1.20:4327`, or `*:4327` for all interfaces. No host names. |
| `signup_enabled` | Boolean | `false`, but `true` in `dev` | Lets everybody who reaches the Hub create an account. |
| `session_duration_seconds` | Integer | `604800` (7 days) | A sign-in ends after this time without use. From `300` to `315360000` (10 years). |
| `open_app_registration` | Boolean | `false` | Lets every caller register an OAuth app. See [App Authorization](/docs/self-hosting/app-authorization/). |

- **When you turn on `secure_cookies`:** Everybody who signed in before must sign in again, except a user whose trusted proxy already reported `https`. When you turn it off, everybody stays signed in.
- **When you add an entry to `trusted_proxy_ranges`:** While `secure_cookies` is `false`, everybody who uses LeapMux through that proxy must sign in again, if the proxy reports `https`. When you remove an entry, everybody stays signed in.
- **Without `public_url`:** The Hub builds its links from the first TCP address in `listen`. For `:4327`, `0.0.0.0:4327`, and `[::]:4327`, the host is `localhost`. The scheme is `https` when `secure_cookies` is `true`, or when a trusted proxy reports `https` for the request.
- **In `solo`:** The settings `signup_enabled`, `smtp`, `mail_limits`, `captcha.*`, `rate_limit.elevation`, and `rate_limit.email_change` do not exist, because there is only one account and no email.

### Email settings

| Setting key | Field | Default | Rules |
| --- | --- | --- | --- |
| `smtp` | `host` | *(empty)* | The name of the mail server. |
| `smtp` | `port` | `587` | From `1` to `65535`. |
| `smtp` | `from_address` | *(empty)* | The sender of every email. |
| `smtp` | `username` | *(empty)* | |
| `smtp` | `password` | *(empty)* | A secret. |
| `smtp` | `tls_mode` | `starttls` | `starttls`, `implicit` (port 465), or `none`. |
| `mail_limits` | `failure_cooldown_seconds` | `10` | From `0` to `60`. After a failed email, the account waits this long for the next one. |
| `mail_limits` | `recipient_max` | `10` | From `0` to `1000` emails to one address in the window. `0` means no limit. |
| `mail_limits` | `recipient_window_seconds` | `3600` | From `60` to `86400`. |

- **Email is on when both `host` and `from_address` have a value.** From then on, each user who is not an administrator must verify an email address. This includes the users who signed up before.
- **Set the password with `set-secret`:** `leapmux admin settings set-secret smtp '{"password": "<password>"}'`. The Hub encrypts a secret, and no command shows it again.
- **`tls_mode: none` with a user name** works only for a mail server on `localhost`. For every other server, the Hub refuses it, because the password would cross the network without encryption.
- **`recipient_max`** counts `alice+a@example.com` and `alice+b@example.com` as one address.

### Limits and timeouts

| Setting key | Field | Default | Rules |
| --- | --- | --- | --- |
| `timeouts` | `api_seconds` | `10` | From `1` to `86400`. The longest time for one API request. |
| `timeouts` | `agent_startup_seconds` | `300` | From `1` to `86400`. The longest start of an agent. |
| `limits` | `max_connections_per_user` | `32` | `0` for no limit, or at least `4`. |
| `limits` | `max_workers_per_user` | `64` | `0` for no limit. |
| `max_message_size_bytes` | | `16777216` (16 MiB) | From `65519` to `67108864` (64 MiB). Applies after a restart. |
| `queue_budget` | `relay_bytes` | `0` | `0` for automatic, or from 4 MiB to 8 GiB. Applies after a restart. |
| `queue_budget` | `worker_bytes` | `0` | `0` for automatic, or from 4 MiB to 8 GiB. Applies after a restart. |
| `queue_budget` | `userevents_bytes` | `0` | `0` for automatic, or from about 32 MiB to 8 GiB. Applies after a restart. |

`agent_startup_seconds` applies to the Worker of `solo` and `dev` only, from the next start of that Worker. A standalone Worker uses its own option `agent_startup_timeout`.

[Limits for each user](/docs/self-hosting/configuration/#limits-for-each-user) explains what a connection is.

### Memory for slow connections

The Hub keeps data in memory while a client reads it slowly. The setting `queue_budget` gives each kind of connection its own amount, so that one kind cannot block another. With the value `0`, the amount is a share of the memory that the Hub can use:

| Field | Connections | Share for `0` | When the memory is full |
| --- | --- | --- | --- |
| `relay_bytes` | Web app and desktop app | 12.5% | The Hub closes the channel with the most waiting data. The client opens it again. |
| `worker_bytes` | Workers | 6.25% | The Hub closes the channel with the most waiting data. The client opens it again. |
| `userevents_bytes` | Live updates of workspaces and tabs | 6.25% | The Hub closes the connection that cannot take the update. The client connects again and gets the full state. |

Each share is at most 8 GiB. As its memory, the Hub takes the variable `GOMEMLIMIT`, or else the limit of its container, or else the memory of the machine. It writes the amounts to its log at each start.

Change a value only when a [metric](#outbound-queue-pool-metrics) gives you a reason:

- **`leapmux_sendq_pool_overcommits_total` increases steadily:** There are too many connections for the memory. Raise the value of that pool.
- **`leapmux_sendq_lane_sheds_total` increases steadily:** A program produces output faster than a client can read it, for example a terminal that prints a large file. More memory does not help for long.

```bash
leapmux admin settings set queue_budget '{"relay_bytes": 1073741824}'
leapmux daemon hub restart
```

An account with very many workspaces and tabs can have a state that is too large to send. The limit is 16 MiB, and no setting changes it. The Hub then refuses the connection. Close tabs and delete workspaces of this account.

### Rate limits

Change a rate limit with `leapmux admin rate-limit set <operation>`, for example `leapmux admin rate-limit set elevation --max-attempts 5 --window 900`.

| Setting key | What it counts | For each | Default |
| --- | --- | --- | --- |
| `rate_limit.login_anonymous` | Sign-ins with a wrong password | Client address | 10 in 15 minutes |
| `rate_limit.elevation` | Failed attempts to verify yourself before a sensitive change | User | 5 in 15 minutes |
| `rate_limit.email_change` | Requests that send an email to a new address | User | 6 in 15 minutes |
| `rate_limit.oauth_anonymous` | Requests to the OAuth endpoints without a sign-in | Client address | 600 in 10 minutes |
| `rate_limit.solo_password_setup` | Attempts to set the first password (`solo` only) | Client address | 10 in 15 minutes |

Each of these settings has the fields `enabled` (`true` or `false`), `max_attempts` (from `1` to `1000`), and `window_seconds` (from `60` to `86400`). A correct password sets the count of `rate_limit.login_anonymous` back to zero.

Behind a proxy, all users have the address of the proxy until you set `trusted_proxy_ranges`. They then share one limit.

### Captcha settings

A captcha protects sign-in, sign-up, and account recovery against scripts. Change it with [`leapmux admin captcha`](/docs/self-hosting/admin-cli/), or in **Preferences → Administration**.

| Setting key | Field | Default | Rules |
| --- | --- | --- | --- |
| `captcha.enabled` | | `true` | |
| `captcha.selected` | | `altcha` | `altcha`, `recaptcha_v3`, or `turnstile`. |
| `captcha.altcha` | `algorithm` | `PBKDF2/SHA-256` | `PBKDF2/SHA-256`, `PBKDF2/SHA-384`, `PBKDF2/SHA-512`, `SHA-256`, `SHA-384`, `SHA-512`, `SCRYPT`, or `ARGON2ID`. |
| `captcha.altcha` | `cost` | `10000` | At most `1000000`. The limits depend on the algorithm. |
| `captcha.altcha` | `memory_cost` | `0` | For `SCRYPT` and `ARGON2ID` only. |
| `captcha.altcha` | `parallelism` | `0` | At most `8`. For `SCRYPT` and `ARGON2ID` only. |
| `captcha.altcha` | `challenge_expiry_seconds` | `1200` | From `60` to `86400`. |
| `captcha.altcha` | `hmac_key` | *(empty)* | A secret. The Hub creates this key by itself and signs each captcha with it, so do not set it. |
| `captcha.recaptcha_v3` | `site_key` | *(empty)* | |
| `captcha.recaptcha_v3` | `secret_key` | *(empty)* | A secret. |
| `captcha.recaptcha_v3` | `min_score` | `0.5` | More than `0`, and at most `1`. |
| `captcha.turnstile` | `site_key` | *(empty)* | |
| `captcha.turnstile` | `secret_key` | *(empty)* | A secret. |

- **ALTCHA** is part of LeapMux and contacts no other server. It needs a page with HTTPS. The Hub therefore uses it only when `public_url` is an HTTPS address that other machines can reach, or when `public_url` is empty and `secure_cookies` is `true`. In every other case, the Hub accepts a sign-in without a captcha and writes a warning to its log.
- **reCAPTCHA v3 and Turnstile** need a site key and a secret before you can select them. The Hub asks Google or Cloudflare about each attempt, before it applies the rate limit. A script with many attempts can therefore use up your quota there.

## Worker configuration

The first three columns apply to a standalone Worker (`leapmux daemon worker`). The column "In solo and dev" states whether the [Worker of `solo` and `dev`](#the-worker-of-solo-and-dev) takes the same option, or what to use in its place.

The address of the Hub is not an option. `leapmux daemon worker register` saves it. See [Addresses for `--hub`](/docs/self-hosting/managing-workers/#addresses-for---hub).

### Worker options

| Config key | CLI flag | Default | In solo and dev | Meaning |
| --- | --- | --- | --- | --- |
| `name` | `--name` | The host name | No | The name in the **Workers** list, until the Worker has a saved name. |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/worker` | Server option | The directory for the credentials, the database, and the locks. |
| `log_level` | `--log-level` | `info` | Server option | `debug`, `info`, `warn`, or `error`. |
| `use_login_shell` | `--use-login-shell` | `true` | Yes | Starts each agent in your login shell, so that it gets the environment of that shell. |
| `ssh_enabled` | `--ssh-enabled` | `true` | Always on | Lets users connect to other machines [through this Worker with SSH](/docs/self-hosting/managing-workers/#control-ssh-connections). |
| `encryption_mode` | `--encryption-mode` | `post-quantum` | Yes | The mode of the [end-to-end encryption](/docs/security/cryptography/). There is only one mode. |

`register --name` and a rename in the app save a name. The Worker then ignores `name`, `--name`, and `LEAPMUX_WORKER_NAME`.

### Browser options

These options control the browser of the browser tabs. [Browser Support on a Worker](/docs/self-hosting/worker-browser/) explains them.

| Config key | CLI flag | Default | In solo and dev | Meaning |
| --- | --- | --- | --- | --- |
| `browser_enabled` | `--browser-enabled` | `true` | Yes | Allows browser tabs on this Worker. |
| `browser_executable` | `--browser-executable` | *(empty)* | Yes | The browser to run. Without a value, the Worker runs its own copy of Chrome for Testing. |
| `browser_download` | `--browser-download` | `true` | Yes | Downloads Chrome for Testing when the Worker has no copy of it yet. |
| `browser_idle_timeout` | `--browser-idle-timeout` | `15m` | Yes, but not `0` | Stops the browser when nobody uses a browser tab for this time. `0` means the default. |
| `browser_max_sessions` | `--browser-max-sessions` | `16` | Yes | The highest number of browser tabs. A tab counts from its first use after a start of the Worker until it closes, also when its browser stopped. `0` means 16. |
| `browser_no_sandbox` | `--browser-no-sandbox` | `false` | Yes | Runs the browser without its sandbox. A harmful page can then run commands as the account of the Worker. |
| `browser_window` | `--browser-window` | `auto` | Yes | Offers a window for each page on the display of a Mac: `auto`, `on`, or `off`. `auto` means `on` in `solo` and `dev`, and `off` for a standalone Worker. |

### Timeout and limit options

| Config key | CLI flag | Default | In solo and dev | Meaning |
| --- | --- | --- | --- | --- |
| `agent_startup_timeout` | `--agent-startup-timeout` | `5m` | Hub setting `timeouts` | The longest start of an agent. `0` means the default. |
| `api_timeout` | `--api-timeout` | `10s` | Hub setting `timeouts` | The longest wait for the answer of an agent to one request. `0` means the default. |
| `agent_startup_concurrency` | `--agent-startup-concurrency` | `0` | Yes | How many agents start at the same time after a restart of the Worker. `0` means 4, or the number of CPUs when that is lower. |
| `max_message_size` | `--max-message-size` | `0` | Hub setting `max_message_size_bytes` | The largest message in bytes, from `65519` to `67108864`. `0` means 16 MiB. The lower value of the Hub and the Worker applies. |
| `max_incomplete_chunked` | `--max-incomplete-chunked` | `0` | Yes | How many large messages one channel can receive in parts at the same time. `0` means 4. The Hub sends only one at a time, so you do not need to change it. |

### Worker SQLite options

A Worker keeps the conversations and the terminal output in `<data_dir>/worker.db`. In `solo` and `dev`, the Hub and its Worker both use the `storage.sqlite.*` options.

| Config key | CLI flag | Default | In solo and dev | Meaning |
| --- | --- | --- | --- | --- |
| `db_max_conns` | `--db-max-conns` | `4` | `storage.sqlite.max_conns` | The highest number of open database connections. |
| `db_cache_size` | `--db-cache-size` | `0` | `storage.sqlite.cache_size` | The page cache of SQLite. A positive value is a number of pages. A negative value is in KiB, so `-65536` is 64 MiB. `0` means the default of SQLite. |
| `db_mmap_size` | `--db-mmap-size` | `0` | `storage.sqlite.mmap_size` | The memory-mapped I/O of SQLite in bytes. `0` turns it off. |

## Storage backends

These options select and tune the database of the Hub. [Choose a database](/docs/self-hosting/configuration/#choose-a-database) compares the backends.

- **In `hub`:** Every key has a flag. Replace each dot and each underscore with a hyphen: `storage.postgres.max_conns` is `--storage-postgres-max-conns`.
- **In `solo` and `dev`:** Only `--storage-sqlite-max-conns`, `--storage-sqlite-cache-size`, and `--storage-sqlite-mmap-size` exist. Set every other key in the config file.
- **Environment variables:** None. LeapMux ignores a variable such as `LEAPMUX_HUB_STORAGE_TYPE`.

### Backend

| Config key | CLI flag | Default | Meaning |
| --- | --- | --- | --- |
| `storage.type` | `--storage-type` | `sqlite` | `sqlite`, `postgres`, `mysql`, `cockroachdb`, `yugabytedb`, or `tidb`. |

### SQLite (default)

| Config key | CLI flag | Default | Meaning |
| --- | --- | --- | --- |
| `storage.sqlite.path` | `--storage-sqlite-path` | `{data_dir}/hub.db` | The database file. Use an absolute path. |
| `storage.sqlite.max_conns` | `--storage-sqlite-max-conns` | `4` | The highest number of open connections. |
| `storage.sqlite.cache_size` | `--storage-sqlite-cache-size` | `0` | The page cache. A positive value is a number of pages, and a negative value is in KiB. `0` means the default of SQLite, about 2 MiB. |
| `storage.sqlite.mmap_size` | `--storage-sqlite-mmap-size` | `0` | The memory-mapped I/O in bytes. `0` turns it off. |

While the Hub runs, the files `hub.db-wal` and `hub.db-shm` beside the database are a part of it. See [Upgrade, Back Up, and Remove](/docs/self-hosting/upgrade-backup-remove/) before you copy a database.

### PostgreSQL, CockroachDB, and YugabyteDB

In the keys and the flags, `<name>` is `postgres`, `cockroachdb`, or `yugabytedb`.

| Config key (`storage.<name>.*`) | Default | Meaning |
| --- | --- | --- |
| `dsn` | *(required)* | The address of the database, such as `postgres://user:pass@host:5432/db?sslmode=require`. |
| `max_conns` | `25` | The highest number of open connections. |
| `min_conns` | `5` | The number of connections that stay open without use. |
| `conn_max_lifetime` | `1h` | The longest life of a connection. |
| `max_conn_idle_time` | `5m` | The longest time that a connection stays open without use. |
| `health_check_period` | `30s` | The time between two checks of the connections. |

For the three durations, `0` means the default of the database driver.

### MySQL and TiDB

In the keys and the flags, `<name>` is `mysql` or `tidb`.

| Config key (`storage.<name>.*`) | Default | Meaning |
| --- | --- | --- |
| `dsn` | *(required)* | The address of the database, such as `leapmux:secret@tcp(db.internal:3306)/leapmux?tls=true`. |
| `max_conns` | `25` | The highest number of open connections. |
| `max_idle_conns` | `5` | The highest number of connections that stay open without use. |
| `conn_max_lifetime` | `1h` | The longest life of a connection. |
| `conn_max_idle_time` | `5m` | The longest time that a connection stays open without use. |

For the two durations, `0` means the default of the database driver. LeapMux sets `parseTime` and the time zone UTC itself, so leave them out of the address.

**TiDB** ignores `CHECK` constraints and foreign keys until the global variables `tidb_enable_check_constraint` and `tidb_enable_foreign_key` are `ON`. The Hub turns both on when it connects, which needs the privilege `SYSTEM_VARIABLES_ADMIN`. Without this privilege, the Hub starts, but it writes the error `TiDB does not enforce part of the schema` to its log. In that case, set both variables on the server yourself.

## Health endpoints

The Hub answers `GET` and `HEAD` requests to these paths without a sign-in.

| Path | Answer | Use it for |
| --- | --- | --- |
| `/livez` | `200` while the process runs, also during a start and a shutdown. | A liveness probe |
| `/readyz` | `200` when the Hub can serve users. `503` during a start, during a shutdown, and when the database does not answer within 2 seconds. | A readiness probe, a load balancer, or an uptime check |
| `/version` | The version and the build of the Hub, as JSON. | A check after an upgrade |

The [proxy examples](/docs/self-hosting/reverse-proxy/) also pass these paths to the internet. They show only the state and the version of the Hub.

## Prometheus metrics

The Hub serves its metrics at `/metrics`. This path needs no sign-in, and you cannot turn it off. Read it on the machine of the Hub from `http://127.0.0.1:4327/metrics`, and block it in your [reverse proxy](/docs/self-hosting/reverse-proxy/). A standalone Worker serves no metrics.

### HTTP and RPC metrics

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `leapmux_http_requests_total` | Counter | `method`, `path`, `status` | Total HTTP requests served. |
| `leapmux_http_request_duration_seconds` | Histogram | `method`, `path` | The duration of an HTTP request. |
| `leapmux_rpc_requests_total` | Counter | `service`, `method`, `code` | Total API calls served. |
| `leapmux_rpc_request_duration_seconds` | Histogram | `service`, `method` | The duration of an API call. |

The label `path` holds the real path only for API calls (`/leapmux.v1.…`), `/metrics`, `/livez`, and `/readyz`. For every other path, such as `/ws/channel` or a file of the web app, it is `/static`.

### Runtime and WebSocket activity metrics

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `leapmux_active_workers` | Gauge | — | Workers that are connected now. |
| `leapmux_captcha_verifications_total` | Counter | `provider`, `result` | Checked captchas. `provider` is `unknown` when the Hub could not read its settings. |
| `leapmux_active_agents` | Gauge | — | Always 0 in this version. |
| `leapmux_active_terminals` | Gauge | — | Always 0 in this version. |
| `leapmux_ws_connections_active` | Gauge | — | Always 0 in this version. Use `leapmux_sendq_pool_members`. |
| `leapmux_ws_messages_total` | Counter | — | Always 0 in this version. |

### User-event sync metrics

Each open window of the web app has a connection for user events. The Hub first sends a snapshot of the account over it, and then every change.

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `leapmux_userevents_subscribe_total` | Counter | `mode`, `reason` | Attempts to open such a connection. |
| `leapmux_userevents_subscribe_duration_seconds` | Histogram | `mode` | The time to build the snapshot. |
| `leapmux_userevents_frames_dropped_total` | Counter | `phase`, `bound` | Messages that a connection could not take. The Hub closes that connection, and the client connects again. |

The labels have these values:

- **`mode` and `reason`:**
  - `initial` and `ok`: The Hub sent the snapshot.
  - `initial` and `error`: The snapshot failed.
  - `lightweight` and `no_state`: The client asked for no snapshot.
  - `invalid` and `invalid`: The Hub refused the attempt before it built a snapshot.
- **`phase`:** `bootstrap` for the snapshot, and `live` for a later change.
- **`bound`:** The limit that stopped the message:
  - `frames`: The client is too slow.
  - `bytes`: The shared memory was full at that moment.
  - `capacity`: The message is larger than the whole memory. A valid value of `userevents_bytes` prevents this.

### Outbound queue pool metrics

The Hub keeps the data for slow connections in three pools. The label `pool` is `relay`, `worker`, or `userevents`. See [Memory for slow connections](#memory-for-slow-connections).

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `leapmux_sendq_pool_capacity_bytes` | Gauge | `pool` | The size of the pool. |
| `leapmux_sendq_pool_used_bytes` | Gauge | `pool` | The memory in use. |
| `leapmux_sendq_pool_members` | Gauge | `pool` | The connections that use the pool. |
| `leapmux_sendq_pool_evictions_total` | Counter | `pool` | Connections that the Hub closed to free memory. |
| `leapmux_sendq_pool_overcommits_total` | Counter | `pool` | How often a connection got its minimum although the pool was full. A steady increase means that the pool is too small. |
| `leapmux_sendq_lane_sheds_total` | Counter | `pool` | Channels that the Hub closed to free memory, while their connection stayed open. The client opens the channel again. |
| `leapmux_sendq_giveups_total` | Counter | `pool`, `reason` | Connections that the Hub closed because their queue failed. |

`leapmux_sendq_giveups_total` has two more label values:

- **`reason`:** `stall`, `write_timeout`, or `write_error` for a slow or broken connection, `over_budget` for a connection with too much waiting data, and `pool_pressure` for a full pool.
- **`pool="worker_client"`:** The queue of the Worker in `solo` and `dev`, which runs in the process of the Hub.

### Connection and admission refusal metrics

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `leapmux_connections_refused_total` | Counter | `reason` | Refused connections: `too_many_connections` at the limit of the user, or `credential` for a sign-in that expired or was revoked. |
| `leapmux_worker_admissions_refused_total` | Counter | `stage` | Workers over `max_workers_per_user`: `register` at the registration, or `connect` at the connection. |

## Related

- [Configuration](/docs/self-hosting/configuration/): which value wins, and how to choose addresses, a database, and limits.
- [Administer a Running Hub](/docs/self-hosting/admin-cli/): the commands that change the Hub settings.
- [CLI Reference](/docs/reference/cli-reference/): the variables of the `leapmux` command, and all file locations.
