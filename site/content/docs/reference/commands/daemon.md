---
title: "Daemon"
description: "Reference for leapmux up, down, and daemon: start, stop, and configure LeapMux as a service on this computer, with every flag."
type: docs
weight: 15
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

Run these commands on the computer that runs LeapMux, because they act on that computer only. They take the output flags of the [flags of every command](/docs/reference/commands/#flags-of-every-command), but not `--hub`, `--ssh`, or `--via-worker`. Only `daemon worker register` has a `--hub` flag, for the Hub to register with. [Run as a Service](/docs/self-hosting/services/) explains how to start LeapMux at login or at boot. The [Configuration Reference](/docs/self-hosting/configuration-reference/) gives the YAML key and the environment variable of each flag.

## `leapmux up`

Start LeapMux on this computer in the background (same as daemon solo start).

On macOS, the command offers Full Disk Access for the service and optional Computer Use. Press Enter while waiting to skip a permission. With `--yes`, over SSH, or without a terminal, the permission setup prints a hint without opening Settings. Use status to check permissions and daemon worker computer enable to turn on Computer Use after declining.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux up [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/solo/solo.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/solo) |
| `--storage-sqlite-max-conns int` | SQLite maximum open connections (default: 4) |

_Common: `--listen`, `--dev-frontend`, `--log-level`, `--storage-sqlite-cache-size`, `--storage-sqlite-mmap-size`, `--encryption-mode`, `--use-login-shell`, `--accept-worker-calls`, `--max-incomplete-chunked`, `--agent-startup-concurrency`, `--model-catalog-refresh`, `--model-catalog-url`, `--browser-enabled`, `--browser-executable`, `--browser-download`, `--browser-idle-timeout`, `--browser-max-sessions`, `--browser-no-sandbox`, `--browser-window`, `--timeout`, `--startup`, `--yes`, `--environment-file` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux up

# Start at login without a prompt.
leapmux up --startup login --yes
```

## `leapmux down`

Stop LeapMux on this computer, with its agents and terminals (same as daemon solo stop).

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux down [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/solo/solo.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/solo) |
| `--timeout duration` | maximum wait for the operation, such as 30s, 5m, or 1d (default: 3m) |

```sh
leapmux down
```

## `leapmux daemon`

Manage local LeapMux services (solo, hub, worker, dev).

### `leapmux daemon solo`

Run Hub + Worker locally for single-user use.

#### `leapmux daemon solo start`

Start as a background service and wait until it is ready.

On macOS, the command offers Full Disk Access for the service and optional Computer Use. Press Enter while waiting to skip a permission. With `--yes`, over SSH, or without a terminal, the permission setup prints a hint without opening Settings. Use status to check permissions and daemon worker computer enable to turn on Computer Use after declining.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon solo start [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/solo/solo.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/solo) |
| `--storage-sqlite-max-conns int` | SQLite maximum open connections (default: 4) |

_Common: `--listen`, `--dev-frontend`, `--log-level`, `--storage-sqlite-cache-size`, `--storage-sqlite-mmap-size`, `--encryption-mode`, `--use-login-shell`, `--accept-worker-calls`, `--max-incomplete-chunked`, `--agent-startup-concurrency`, `--model-catalog-refresh`, `--model-catalog-url`, `--browser-enabled`, `--browser-executable`, `--browser-download`, `--browser-idle-timeout`, `--browser-max-sessions`, `--browser-no-sandbox`, `--browser-window`, `--timeout`, `--startup`, `--yes`, `--environment-file` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon solo start

# Start at computer start, under this account, without a prompt.
leapmux daemon solo start --startup boot --yes
```

#### `leapmux daemon solo stop`

Stop the instance and wait until its shutdown completes.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon solo stop [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/solo/solo.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/solo) |
| `--timeout duration` | maximum wait for the operation, such as 30s, 5m, or 1d (default: 3m) |

```sh
leapmux daemon solo stop
```

#### `leapmux daemon solo restart`

Stop the instance and start it again (it gets the login or boot service authorization before stopping).

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon solo restart [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/solo/solo.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/solo) |
| `--storage-sqlite-max-conns int` | SQLite maximum open connections (default: 4) |
| `--timeout duration` | maximum wait for the operation, such as 30s, 5m, or 1d (default: 4m) |

_Common: `--listen`, `--dev-frontend`, `--log-level`, `--storage-sqlite-cache-size`, `--storage-sqlite-mmap-size`, `--encryption-mode`, `--use-login-shell`, `--accept-worker-calls`, `--max-incomplete-chunked`, `--agent-startup-concurrency`, `--model-catalog-refresh`, `--model-catalog-url`, `--browser-enabled`, `--browser-executable`, `--browser-download`, `--browser-idle-timeout`, `--browser-max-sessions`, `--browser-no-sandbox`, `--browser-window`, `--startup`, `--yes`, `--environment-file` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon solo restart
```

#### `leapmux daemon solo status`

Report the process state, readiness, registration, and diagnostics.

_Does not support `-q` / `--quiet`._

```text
leapmux daemon solo status [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/solo/solo.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/solo) |
| `--timeout duration` | maximum wait for the operation, such as 30s, 5m, or 1d (default: 3s) |

```sh
leapmux daemon solo status

# Read the status from a script.
leapmux daemon solo status --json
```

#### `leapmux daemon solo logs`

Show or follow the diagnostic logs of the instance.

_Does not support `-q` / `--quiet`._

```text
leapmux daemon solo logs [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/solo/solo.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/solo) |
| `-f, --follow` | follow new log lines until interrupted |

_Common: `-n, --lines` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon solo logs

# Follow new log lines as they arrive.
leapmux daemon solo logs -f -n 50
```

#### `leapmux daemon solo enable`

Install the service for startup at login or boot, without starting it.

On macOS, the command offers Full Disk Access for the service and optional Computer Use. Press Enter while waiting to skip a permission. With `--yes`, over SSH, or without a terminal, the permission setup prints a hint without opening Settings. Use status to check permissions and daemon worker computer enable to turn on Computer Use after declining.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon solo enable [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/solo/solo.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/solo) |
| `--storage-sqlite-max-conns int` | SQLite maximum open connections (default: 4) |

_Common: `--listen`, `--dev-frontend`, `--log-level`, `--storage-sqlite-cache-size`, `--storage-sqlite-mmap-size`, `--encryption-mode`, `--use-login-shell`, `--accept-worker-calls`, `--max-incomplete-chunked`, `--agent-startup-concurrency`, `--model-catalog-refresh`, `--model-catalog-url`, `--browser-enabled`, `--browser-executable`, `--browser-download`, `--browser-idle-timeout`, `--browser-max-sessions`, `--browser-no-sandbox`, `--browser-window`, `--startup`, `--yes`, `--environment-file` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon solo enable
```

#### `leapmux daemon solo disable`

Remove the service (requires a stopped instance).

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon solo disable [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/solo/solo.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/solo) |

```sh
leapmux daemon solo disable
```

#### `leapmux daemon solo run`

Run Hub + Worker in the foreground, for a container (never installs a service).

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon solo run [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/solo/solo.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/solo) |
| `--storage-sqlite-max-conns int` | SQLite maximum open connections (default: 4) |

_Common: `--listen`, `--dev-frontend`, `--log-level`, `--storage-sqlite-cache-size`, `--storage-sqlite-mmap-size`, `--encryption-mode`, `--use-login-shell`, `--accept-worker-calls`, `--max-incomplete-chunked`, `--agent-startup-concurrency`, `--model-catalog-refresh`, `--model-catalog-url`, `--browser-enabled`, `--browser-executable`, `--browser-download`, `--browser-idle-timeout`, `--browser-max-sessions`, `--browser-no-sandbox`, `--browser-window` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Run in the foreground of a container.
leapmux daemon solo run --data-dir /data
```

### `leapmux daemon hub`

Run the Hub service.

#### `leapmux daemon hub start`

Start as a background service and wait until it is ready.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon hub start [flags]
```

**Common options**

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/hub/hub.yaml) |

**Server options**

| Flag | Description |
|---|---|
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/hub) |

**SQLite storage options**

| Flag | Description |
|---|---|
| `--storage-sqlite-max-conns int` | SQLite maximum open connections (default: 4) |

**PostgreSQL storage options**

| Flag | Description |
|---|---|
| `--storage-postgres-dsn string` | PostgreSQL connection string |

**CockroachDB storage options**

| Flag | Description |
|---|---|
| `--storage-cockroachdb-dsn string` | CockroachDB connection string |

**YugabyteDB storage options**

| Flag | Description |
|---|---|
| `--storage-yugabytedb-dsn string` | YugabyteDB connection string |

**MySQL storage options**

| Flag | Description |
|---|---|
| `--storage-mysql-dsn string` | MySQL connection string |
| `--storage-mysql-max-conns int` | MySQL maximum open connections (default: 25) |
| `--storage-mysql-max-idle-conns int` | MySQL maximum idle connections (default: 5) |

**TiDB storage options**

| Flag | Description |
|---|---|
| `--storage-tidb-dsn string` | TiDB connection string |
| `--storage-tidb-max-conns int` | TiDB maximum open connections (default: 25) |
| `--storage-tidb-max-idle-conns int` | TiDB maximum idle connections (default: 5) |

_Common: `--listen`, `--encryption-key-path`, `--dev-frontend`, `--log-level`, `--storage-type`, `--storage-sqlite-path`, `--storage-sqlite-cache-size`, `--storage-sqlite-mmap-size`, `--storage-postgres-max-conns`, `--storage-postgres-min-conns`, `--storage-postgres-conn-max-lifetime`, `--storage-postgres-max-conn-idle-time`, `--storage-postgres-health-check-period`, `--storage-cockroachdb-max-conns`, `--storage-cockroachdb-min-conns`, `--storage-cockroachdb-conn-max-lifetime`, `--storage-cockroachdb-max-conn-idle-time`, `--storage-cockroachdb-health-check-period`, `--storage-yugabytedb-max-conns`, `--storage-yugabytedb-min-conns`, `--storage-yugabytedb-conn-max-lifetime`, `--storage-yugabytedb-max-conn-idle-time`, `--storage-yugabytedb-health-check-period`, `--storage-mysql-conn-max-lifetime`, `--storage-mysql-conn-max-idle-time`, `--storage-tidb-conn-max-lifetime`, `--storage-tidb-conn-max-idle-time`, `--timeout`, `--startup`, `--yes`, `--environment-file` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon hub start

# Start at computer start, under this account, without a prompt.
leapmux daemon hub start --startup boot --yes
```

#### `leapmux daemon hub stop`

Stop the instance and wait until its shutdown completes.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon hub stop [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/hub/hub.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/hub) |
| `--timeout duration` | maximum wait for the operation, such as 30s, 5m, or 1d (default: 3m) |

```sh
leapmux daemon hub stop
```

#### `leapmux daemon hub restart`

Stop the instance and start it again (it gets the login or boot service authorization before stopping).

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon hub restart [flags]
```

| Flag | Description |
|---|---|
| `--timeout duration` | maximum wait for the operation, such as 30s, 5m, or 1d (default: 4m) |

**Common options**

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/hub/hub.yaml) |

**Server options**

| Flag | Description |
|---|---|
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/hub) |

**SQLite storage options**

| Flag | Description |
|---|---|
| `--storage-sqlite-max-conns int` | SQLite maximum open connections (default: 4) |

**PostgreSQL storage options**

| Flag | Description |
|---|---|
| `--storage-postgres-dsn string` | PostgreSQL connection string |

**CockroachDB storage options**

| Flag | Description |
|---|---|
| `--storage-cockroachdb-dsn string` | CockroachDB connection string |

**YugabyteDB storage options**

| Flag | Description |
|---|---|
| `--storage-yugabytedb-dsn string` | YugabyteDB connection string |

**MySQL storage options**

| Flag | Description |
|---|---|
| `--storage-mysql-dsn string` | MySQL connection string |
| `--storage-mysql-max-conns int` | MySQL maximum open connections (default: 25) |
| `--storage-mysql-max-idle-conns int` | MySQL maximum idle connections (default: 5) |

**TiDB storage options**

| Flag | Description |
|---|---|
| `--storage-tidb-dsn string` | TiDB connection string |
| `--storage-tidb-max-conns int` | TiDB maximum open connections (default: 25) |
| `--storage-tidb-max-idle-conns int` | TiDB maximum idle connections (default: 5) |

_Common: `--listen`, `--encryption-key-path`, `--dev-frontend`, `--log-level`, `--storage-type`, `--storage-sqlite-path`, `--storage-sqlite-cache-size`, `--storage-sqlite-mmap-size`, `--storage-postgres-max-conns`, `--storage-postgres-min-conns`, `--storage-postgres-conn-max-lifetime`, `--storage-postgres-max-conn-idle-time`, `--storage-postgres-health-check-period`, `--storage-cockroachdb-max-conns`, `--storage-cockroachdb-min-conns`, `--storage-cockroachdb-conn-max-lifetime`, `--storage-cockroachdb-max-conn-idle-time`, `--storage-cockroachdb-health-check-period`, `--storage-yugabytedb-max-conns`, `--storage-yugabytedb-min-conns`, `--storage-yugabytedb-conn-max-lifetime`, `--storage-yugabytedb-max-conn-idle-time`, `--storage-yugabytedb-health-check-period`, `--storage-mysql-conn-max-lifetime`, `--storage-mysql-conn-max-idle-time`, `--storage-tidb-conn-max-lifetime`, `--storage-tidb-conn-max-idle-time`, `--startup`, `--yes`, `--environment-file` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon hub restart
```

#### `leapmux daemon hub status`

Report the process state, readiness, registration, and diagnostics.

_Does not support `-q` / `--quiet`._

```text
leapmux daemon hub status [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/hub/hub.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/hub) |
| `--timeout duration` | maximum wait for the operation, such as 30s, 5m, or 1d (default: 3s) |

```sh
leapmux daemon hub status

# Read the status from a script.
leapmux daemon hub status --json
```

#### `leapmux daemon hub logs`

Show or follow the diagnostic logs of the instance.

_Does not support `-q` / `--quiet`._

```text
leapmux daemon hub logs [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/hub/hub.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/hub) |
| `-f, --follow` | follow new log lines until interrupted |

_Common: `-n, --lines` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon hub logs

# Follow new log lines as they arrive.
leapmux daemon hub logs -f -n 50
```

#### `leapmux daemon hub enable`

Install the service for startup at login or boot, without starting it.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon hub enable [flags]
```

**Common options**

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/hub/hub.yaml) |

**Server options**

| Flag | Description |
|---|---|
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/hub) |

**SQLite storage options**

| Flag | Description |
|---|---|
| `--storage-sqlite-max-conns int` | SQLite maximum open connections (default: 4) |

**PostgreSQL storage options**

| Flag | Description |
|---|---|
| `--storage-postgres-dsn string` | PostgreSQL connection string |

**CockroachDB storage options**

| Flag | Description |
|---|---|
| `--storage-cockroachdb-dsn string` | CockroachDB connection string |

**YugabyteDB storage options**

| Flag | Description |
|---|---|
| `--storage-yugabytedb-dsn string` | YugabyteDB connection string |

**MySQL storage options**

| Flag | Description |
|---|---|
| `--storage-mysql-dsn string` | MySQL connection string |
| `--storage-mysql-max-conns int` | MySQL maximum open connections (default: 25) |
| `--storage-mysql-max-idle-conns int` | MySQL maximum idle connections (default: 5) |

**TiDB storage options**

| Flag | Description |
|---|---|
| `--storage-tidb-dsn string` | TiDB connection string |
| `--storage-tidb-max-conns int` | TiDB maximum open connections (default: 25) |
| `--storage-tidb-max-idle-conns int` | TiDB maximum idle connections (default: 5) |

_Common: `--listen`, `--encryption-key-path`, `--dev-frontend`, `--log-level`, `--storage-type`, `--storage-sqlite-path`, `--storage-sqlite-cache-size`, `--storage-sqlite-mmap-size`, `--storage-postgres-max-conns`, `--storage-postgres-min-conns`, `--storage-postgres-conn-max-lifetime`, `--storage-postgres-max-conn-idle-time`, `--storage-postgres-health-check-period`, `--storage-cockroachdb-max-conns`, `--storage-cockroachdb-min-conns`, `--storage-cockroachdb-conn-max-lifetime`, `--storage-cockroachdb-max-conn-idle-time`, `--storage-cockroachdb-health-check-period`, `--storage-yugabytedb-max-conns`, `--storage-yugabytedb-min-conns`, `--storage-yugabytedb-conn-max-lifetime`, `--storage-yugabytedb-max-conn-idle-time`, `--storage-yugabytedb-health-check-period`, `--storage-mysql-conn-max-lifetime`, `--storage-mysql-conn-max-idle-time`, `--storage-tidb-conn-max-lifetime`, `--storage-tidb-conn-max-idle-time`, `--startup`, `--yes`, `--environment-file` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon hub enable
```

#### `leapmux daemon hub disable`

Remove the service (requires a stopped instance).

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon hub disable [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/hub/hub.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/hub) |

```sh
leapmux daemon hub disable
```

#### `leapmux daemon hub run`

Run the Hub in the foreground, for a container (never installs a service).

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon hub run [flags]
```

**Common options**

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/hub/hub.yaml) |

**Server options**

| Flag | Description |
|---|---|
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/hub) |

**SQLite storage options**

| Flag | Description |
|---|---|
| `--storage-sqlite-max-conns int` | SQLite maximum open connections (default: 4) |

**PostgreSQL storage options**

| Flag | Description |
|---|---|
| `--storage-postgres-dsn string` | PostgreSQL connection string |

**CockroachDB storage options**

| Flag | Description |
|---|---|
| `--storage-cockroachdb-dsn string` | CockroachDB connection string |

**YugabyteDB storage options**

| Flag | Description |
|---|---|
| `--storage-yugabytedb-dsn string` | YugabyteDB connection string |

**MySQL storage options**

| Flag | Description |
|---|---|
| `--storage-mysql-dsn string` | MySQL connection string |
| `--storage-mysql-max-conns int` | MySQL maximum open connections (default: 25) |
| `--storage-mysql-max-idle-conns int` | MySQL maximum idle connections (default: 5) |

**TiDB storage options**

| Flag | Description |
|---|---|
| `--storage-tidb-dsn string` | TiDB connection string |
| `--storage-tidb-max-conns int` | TiDB maximum open connections (default: 25) |
| `--storage-tidb-max-idle-conns int` | TiDB maximum idle connections (default: 5) |

_Common: `--listen`, `--encryption-key-path`, `--dev-frontend`, `--log-level`, `--storage-type`, `--storage-sqlite-path`, `--storage-sqlite-cache-size`, `--storage-sqlite-mmap-size`, `--storage-postgres-max-conns`, `--storage-postgres-min-conns`, `--storage-postgres-conn-max-lifetime`, `--storage-postgres-max-conn-idle-time`, `--storage-postgres-health-check-period`, `--storage-cockroachdb-max-conns`, `--storage-cockroachdb-min-conns`, `--storage-cockroachdb-conn-max-lifetime`, `--storage-cockroachdb-max-conn-idle-time`, `--storage-cockroachdb-health-check-period`, `--storage-yugabytedb-max-conns`, `--storage-yugabytedb-min-conns`, `--storage-yugabytedb-conn-max-lifetime`, `--storage-yugabytedb-max-conn-idle-time`, `--storage-yugabytedb-health-check-period`, `--storage-mysql-conn-max-lifetime`, `--storage-mysql-conn-max-idle-time`, `--storage-tidb-conn-max-lifetime`, `--storage-tidb-conn-max-idle-time` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Run in the foreground of a container.
leapmux daemon hub run --data-dir /data
```

### `leapmux daemon worker`

Run a Worker connected to a Hub.

#### `leapmux daemon worker start`

Start as a background service and wait until it is ready.

On macOS, the command offers Full Disk Access for the service and optional Computer Use. Press Enter while waiting to skip a permission. With `--yes`, over SSH, or without a terminal, the permission setup prints a hint without opening Settings. Use status to check permissions and daemon worker computer enable to turn on Computer Use after declining.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon worker start [flags]
```

**Worker options**

| Flag | Description |
|---|---|
| `--name string` | Worker display name (default: hostname) |

**Model catalog options**

| Flag | Description |
|---|---|
| `--model-catalog-refresh` | let this Worker download the prices and the context windows of the models once a day; without it, the ones that came with this version of LeapMux apply (default: true) |
| `--model-catalog-url string` | the address that this Worker downloads the model catalog from (default: https://leapmux.dev/models/model-catalog.json.gz) |

**Browser options**

| Flag | Description |
|---|---|
| `--browser-enabled` | allow browser tabs on this Worker (default: true) |
| `--browser-executable string` | the browser to run for browser tabs (default: the pinned Chrome for Testing) |
| `--browser-download` | download the pinned Chrome for Testing when it is not in the LeapMux cache directory yet; a browser that you installed yourself does not count (default: true) |
| `--browser-idle-timeout duration` | stop the browser when no browser tab is used for this long, such as 30s, 5m, or 1d (default: 15m) |
| `--browser-max-sessions int` | maximum browser tabs that run at once (0 = 16) (default: 16) |
| `--browser-no-sandbox` | run the browser without its sandbox, which a container that runs the Worker as root needs; an exploit of a page then runs as the Worker's user |
| `--browser-window string` | give each page of the browser a window on this machine's display, hidden until the user opens it: auto, on, or off (auto is off for a standalone Worker) (default: auto) |

**Timeout and limit options**

| Flag | Description |
|---|---|
| `--max-incomplete-chunked int` | maximum in-flight chunked sequences per channel (0 = 4) |
| `--agent-startup-concurrency int` | how many agents to bring back at once after a restart (0 = 4, or the CPU count when that is lower); it never delays an agent you start yourself |

_Common: `--config`, `--data-dir`, `--log-level`, `--encryption-mode`, `--use-login-shell`, `--ssh-enabled`, `--accept-worker-calls`, `--max-message-size`, `--agent-startup-timeout`, `--api-timeout`, `--db-max-conns`, `--db-cache-size`, `--db-mmap-size`, `--timeout`, `--startup`, `--yes`, `--environment-file` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker start

# Start at computer start, under this account, without a prompt.
leapmux daemon worker start --startup boot --yes
```

#### `leapmux daemon worker stop`

Stop the instance and wait until its shutdown completes.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon worker stop [flags]
```

| Flag | Description |
|---|---|
| `--timeout duration` | maximum wait for the operation, such as 30s, 5m, or 1d (default: 3m) |

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker stop
```

#### `leapmux daemon worker restart`

Stop the instance and start it again (it gets the login or boot service authorization before stopping).

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon worker restart [flags]
```

| Flag | Description |
|---|---|
| `--timeout duration` | maximum wait for the operation, such as 30s, 5m, or 1d (default: 4m) |

**Worker options**

| Flag | Description |
|---|---|
| `--name string` | Worker display name (default: hostname) |

**Model catalog options**

| Flag | Description |
|---|---|
| `--model-catalog-refresh` | let this Worker download the prices and the context windows of the models once a day; without it, the ones that came with this version of LeapMux apply (default: true) |
| `--model-catalog-url string` | the address that this Worker downloads the model catalog from (default: https://leapmux.dev/models/model-catalog.json.gz) |

**Browser options**

| Flag | Description |
|---|---|
| `--browser-enabled` | allow browser tabs on this Worker (default: true) |
| `--browser-executable string` | the browser to run for browser tabs (default: the pinned Chrome for Testing) |
| `--browser-download` | download the pinned Chrome for Testing when it is not in the LeapMux cache directory yet; a browser that you installed yourself does not count (default: true) |
| `--browser-idle-timeout duration` | stop the browser when no browser tab is used for this long, such as 30s, 5m, or 1d (default: 15m) |
| `--browser-max-sessions int` | maximum browser tabs that run at once (0 = 16) (default: 16) |
| `--browser-no-sandbox` | run the browser without its sandbox, which a container that runs the Worker as root needs; an exploit of a page then runs as the Worker's user |
| `--browser-window string` | give each page of the browser a window on this machine's display, hidden until the user opens it: auto, on, or off (auto is off for a standalone Worker) (default: auto) |

**Timeout and limit options**

| Flag | Description |
|---|---|
| `--max-incomplete-chunked int` | maximum in-flight chunked sequences per channel (0 = 4) |
| `--agent-startup-concurrency int` | how many agents to bring back at once after a restart (0 = 4, or the CPU count when that is lower); it never delays an agent you start yourself |

_Common: `--config`, `--data-dir`, `--log-level`, `--encryption-mode`, `--use-login-shell`, `--ssh-enabled`, `--accept-worker-calls`, `--max-message-size`, `--agent-startup-timeout`, `--api-timeout`, `--db-max-conns`, `--db-cache-size`, `--db-mmap-size`, `--startup`, `--yes`, `--environment-file` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker restart
```

#### `leapmux daemon worker status`

Report the process state, readiness, registration, and diagnostics.

_Does not support `-q` / `--quiet`._

```text
leapmux daemon worker status [flags]
```

| Flag | Description |
|---|---|
| `--timeout duration` | maximum wait for the operation, such as 30s, 5m, or 1d (default: 3s) |

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker status

# Read the status from a script.
leapmux daemon worker status --json
```

#### `leapmux daemon worker logs`

Show or follow the diagnostic logs of the instance.

_Does not support `-q` / `--quiet`._

```text
leapmux daemon worker logs [flags]
```

| Flag | Description |
|---|---|
| `-f, --follow` | follow new log lines until interrupted |

_Common: `--config`, `--data-dir`, `-n, --lines` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker logs

# Follow new log lines as they arrive.
leapmux daemon worker logs -f -n 50
```

#### `leapmux daemon worker enable`

Install the service for startup at login or boot, without starting it.

On macOS, the command offers Full Disk Access for the service and optional Computer Use. Press Enter while waiting to skip a permission. With `--yes`, over SSH, or without a terminal, the permission setup prints a hint without opening Settings. Use status to check permissions and daemon worker computer enable to turn on Computer Use after declining.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon worker enable [flags]
```

**Worker options**

| Flag | Description |
|---|---|
| `--name string` | Worker display name (default: hostname) |

**Model catalog options**

| Flag | Description |
|---|---|
| `--model-catalog-refresh` | let this Worker download the prices and the context windows of the models once a day; without it, the ones that came with this version of LeapMux apply (default: true) |
| `--model-catalog-url string` | the address that this Worker downloads the model catalog from (default: https://leapmux.dev/models/model-catalog.json.gz) |

**Browser options**

| Flag | Description |
|---|---|
| `--browser-enabled` | allow browser tabs on this Worker (default: true) |
| `--browser-executable string` | the browser to run for browser tabs (default: the pinned Chrome for Testing) |
| `--browser-download` | download the pinned Chrome for Testing when it is not in the LeapMux cache directory yet; a browser that you installed yourself does not count (default: true) |
| `--browser-idle-timeout duration` | stop the browser when no browser tab is used for this long, such as 30s, 5m, or 1d (default: 15m) |
| `--browser-max-sessions int` | maximum browser tabs that run at once (0 = 16) (default: 16) |
| `--browser-no-sandbox` | run the browser without its sandbox, which a container that runs the Worker as root needs; an exploit of a page then runs as the Worker's user |
| `--browser-window string` | give each page of the browser a window on this machine's display, hidden until the user opens it: auto, on, or off (auto is off for a standalone Worker) (default: auto) |

**Timeout and limit options**

| Flag | Description |
|---|---|
| `--max-incomplete-chunked int` | maximum in-flight chunked sequences per channel (0 = 4) |
| `--agent-startup-concurrency int` | how many agents to bring back at once after a restart (0 = 4, or the CPU count when that is lower); it never delays an agent you start yourself |

_Common: `--config`, `--data-dir`, `--log-level`, `--encryption-mode`, `--use-login-shell`, `--ssh-enabled`, `--accept-worker-calls`, `--max-message-size`, `--agent-startup-timeout`, `--api-timeout`, `--db-max-conns`, `--db-cache-size`, `--db-mmap-size`, `--startup`, `--yes`, `--environment-file` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker enable
```

#### `leapmux daemon worker disable`

Remove the service (requires a stopped instance).

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon worker disable [flags]
```

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker disable
```

#### `leapmux daemon worker run`

Run a registered Worker in the foreground, for a container (never installs a service).

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon worker run [flags]
```

**Worker options**

| Flag | Description |
|---|---|
| `--name string` | Worker display name (default: hostname) |

**Model catalog options**

| Flag | Description |
|---|---|
| `--model-catalog-refresh` | let this Worker download the prices and the context windows of the models once a day; without it, the ones that came with this version of LeapMux apply (default: true) |
| `--model-catalog-url string` | the address that this Worker downloads the model catalog from (default: https://leapmux.dev/models/model-catalog.json.gz) |

**Browser options**

| Flag | Description |
|---|---|
| `--browser-enabled` | allow browser tabs on this Worker (default: true) |
| `--browser-executable string` | the browser to run for browser tabs (default: the pinned Chrome for Testing) |
| `--browser-download` | download the pinned Chrome for Testing when it is not in the LeapMux cache directory yet; a browser that you installed yourself does not count (default: true) |
| `--browser-idle-timeout duration` | stop the browser when no browser tab is used for this long, such as 30s, 5m, or 1d (default: 15m) |
| `--browser-max-sessions int` | maximum browser tabs that run at once (0 = 16) (default: 16) |
| `--browser-no-sandbox` | run the browser without its sandbox, which a container that runs the Worker as root needs; an exploit of a page then runs as the Worker's user |
| `--browser-window string` | give each page of the browser a window on this machine's display, hidden until the user opens it: auto, on, or off (auto is off for a standalone Worker) (default: auto) |

**Timeout and limit options**

| Flag | Description |
|---|---|
| `--max-incomplete-chunked int` | maximum in-flight chunked sequences per channel (0 = 4) |
| `--agent-startup-concurrency int` | how many agents to bring back at once after a restart (0 = 4, or the CPU count when that is lower); it never delays an agent you start yourself |

_Common: `--config`, `--data-dir`, `--log-level`, `--encryption-mode`, `--use-login-shell`, `--ssh-enabled`, `--accept-worker-calls`, `--max-message-size`, `--agent-startup-timeout`, `--api-timeout`, `--db-max-conns`, `--db-cache-size`, `--db-mmap-size` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Run in the foreground of a container.
leapmux daemon worker run --data-dir /data
```

#### `leapmux daemon worker register`

Register with a Hub and save the credentials (never starts the Worker).

The command prints an address and a code. Open the address in a browser, and approve the code. The Worker then belongs to the account that approved it. The command waits until you decide, for at most ten minutes.

A script can register without an approval: create a key with `leapmux worker key create`, and pass it with `--registration-key-stdin`. The Hub can ask you to prove your identity in a browser before it creates a key.

The command saves an attempt record before it uses the key. When the command fails or stops after that, run the same command again: it finishes a registration that the Hub accepted. When the command stops before the approval, the next run shows a new code.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon worker register [flags]
```

| Flag | Description |
|---|---|
| `--hub string` | URL of the Hub to register with: http[s]://..., unix:&lt;socket-path&gt;, or npipe:&lt;pipe-name&gt; (required) |
| `--name string` | Worker display name (default: hostname) |
| `--icon string` | Worker icon ID, such as os:linux, os:ubuntu, platform:docker, or lucide:rocket (default: OS icon) |
| `--icon-color string` | Worker icon color: "red", "orange", "amber", "lime", "green", "mint", "teal", "sky", "blue", "indigo", "magenta", "rose", "neutral" (default: random color except neutral) |
| `--timeout duration` | maximum wait for the Hub, such as 30s, 5m, or 1d (default: 5m) |
| `--registration-key-stdin` | read one registration key from a pipe or file on standard input |

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Register this machine, and approve it in the browser.
leapmux daemon worker register --hub https://hub.example.com

# Register with an explicit display name.
leapmux daemon worker register --hub https://hub.example.com --name "GPU Box"

# Register an instance in a data directory of its own.
leapmux daemon worker register --hub unix:/run/leapmux/hub.sock --data-dir /srv/leapmux-worker

# Register from a script, with a key from a file.
leapmux daemon worker register --hub https://hub.example.com --registration-key-stdin < registration.key
```

#### `leapmux daemon worker deregister`

Remove this Worker's registration, keeping the Worker database.

The Worker must be stopped. The Hub deletes the Worker first, and only then does the command remove the saved credentials, so a failed request leaves the registration usable.

The command refuses the only machine that holds the workspace titles and the shared memory. The database stays, so its copy counts again when you register this Worker again.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon worker deregister [flags]
```

| Flag | Description |
|---|---|
| `--timeout duration` | maximum wait for the Hub, such as 30s, 5m, or 1d (default: 30s) |
| `--remove-only-copy` | remove the Worker although no other machine holds the workspace titles and the shared memory; both are then lost |

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker deregister

# Deregister an instance in a data directory of its own.
leapmux daemon worker deregister --data-dir /srv/leapmux-worker
```

#### `leapmux daemon worker cross-worker-pins`

List and remove the keys this Worker pinned for its sibling Workers.

##### `leapmux daemon worker cross-worker-pins list`

List the pinned keys of every sibling Worker.

_Aliases: `ls`._

```text
leapmux daemon worker cross-worker-pins list [flags]
```

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker cross-worker-pins list
```

##### `leapmux daemon worker cross-worker-pins get`

Print the pinned keys of one sibling Worker.

```text
leapmux daemon worker cross-worker-pins get <worker-id> [flags]
```

| Argument | Description |
|---|---|
| `<worker-id>` | The full id of the sibling Worker, as `leapmux daemon worker cross-worker-pins list` prints it. |

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker cross-worker-pins get 0193c0de-7a1b-7c2d-8e3f-4a5b6c7d8e9f
```

##### `leapmux daemon worker cross-worker-pins remove`

Remove the pinned keys of one sibling Worker.

_Aliases: `rm` · Mutates state._

```text
leapmux daemon worker cross-worker-pins remove <worker-id> [flags]
```

| Argument | Description |
|---|---|
| `<worker-id>` | The full id of the sibling Worker, as `leapmux daemon worker cross-worker-pins list` prints it. |

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker cross-worker-pins remove 0193c0de-7a1b-7c2d-8e3f-4a5b6c7d8e9f
```

#### `leapmux daemon worker browser`

Install and check the browser that this Worker runs for browser tabs.

##### `leapmux daemon worker browser install`

Download the pinned Chrome for Testing of this platform, verify its SHA-256, and print the path of its executable. An install that is already there downloads nothing.

Without `--dir`, the browser goes into the LeapMux cache directory (~/.cache/leapmux/browser/chrome, or $XDG_CACHE_HOME/leapmux/browser/chrome), where every local Worker finds it, and the install removes each older version that no process runs. With `--dir`, it goes into that directory, and nothing else there is removed; pass the printed path to `--browser-executable`.

Chrome for Testing has no build for Alpine Linux; install Alpine's chromium package there instead.

_Mutates state._

```text
leapmux daemon worker browser install [flags]
```

| Flag | Description |
|---|---|
| `--dir string` | the directory to install into, instead of the LeapMux cache directory; nothing else in it is removed |
| `--link string` | a path to make a symbolic link to the installed executable; an existing link there moves to it |

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker browser install

# Install into a directory of your choice, and link the executable onto PATH.
leapmux daemon worker browser install --dir /opt/leapmux/browser --link /usr/local/bin/leapmux-browser
```

##### `leapmux daemon worker browser deps`

Print, one per line, the packages of this system that provide the libraries that Chrome for Testing needs: each entry of the deb.deps file beside its executable, under its own name or, as Ubuntu 24.04 and later name it, with a t64 suffix, whichever apt-cache knows. An entry that no package provides goes to standard error.

Without `--exe`, it reads the pinned Chrome for Testing in the LeapMux cache directory. It prints nothing outside Linux, without apt-cache, or for an executable that has no deb.deps file, such as a distribution's Chromium.

```text
leapmux daemon worker browser deps [flags]
```

| Flag | Description |
|---|---|
| `--exe string` | the executable of Chrome for Testing (default: the one in the LeapMux cache directory) |

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker browser deps

# Install the packages that a browser of install --dir needs.
sudo apt-get install --no-install-recommends $(leapmux daemon worker browser deps --exe /usr/local/bin/leapmux-browser)
```

##### `leapmux daemon worker browser check`

Start the browser headless over the pipe, as the Worker does for a browser tab, and print the version that it reports. A browser that cannot start fails the command with the message that a browser tab would show.

Without `--exe`, it starts the browser that the Worker runs: browser_executable of the config file or LEAPMUX_WORKER_BROWSER_EXECUTABLE, or else the pinned Chrome for Testing in the LeapMux cache directory. It downloads nothing. browser_no_sandbox of the config file or LEAPMUX_WORKER_BROWSER_NO_SANDBOX applies as it does to the Worker.

With `--stray-traffic`, it also loads a loopback page through the egress proxy of a browser tab and waits 10 seconds, and fails when the browser connects anywhere else by itself.

```text
leapmux daemon worker browser check [flags]
```

| Flag | Description |
|---|---|
| `--exe string` | the browser executable to start (default: the browser that the Worker runs) |
| `--stray-traffic` | also fail when the browser connects anywhere but a loopback page by itself |

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker browser check

# Check a browser, and that it sends no traffic of its own.
leapmux daemon worker browser check --exe /usr/local/bin/leapmux-browser --stray-traffic
```

##### `leapmux daemon worker browser setup`

Prepare the browser on the Worker machine. On Debian and Ubuntu, review the system packages and AppArmor profile before sudo runs. Without a terminal or if you decline, the command prints the steps. A profile also lets other programs placed at its matching browser paths create user namespaces.

Use `--dir` for an installation made with browser install `--dir`. An explicit browser executable in the Worker settings is checked without changing it.

_Mutates state._

```text
leapmux daemon worker browser setup [flags]
```

| Flag | Description |
|---|---|
| `--dir string` | the directory used with browser install `--dir` |

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker browser setup
```

#### `leapmux daemon worker computer`

Install, check, and opt in or out of Computer Use on this Worker.

##### `leapmux daemon worker computer install`

Install or verify the leapmux-computer-use companion binary.

_Mutates state._

```text
leapmux daemon worker computer install [flags]
```

| Flag | Description |
|---|---|
| `--dir string` | target directory for leapmux-computer-use (default: LeapMux cache directory, where each Worker looks) |
| `--source string` | copy an existing local leapmux-computer-use executable into the target directory |
| `--url string` | optional verified download URL for a pinned leapmux-computer-use binary (requires `--sha256`) |
| `--sha256 string` | expected SHA-256 hex digest for `--url` |
| `--bzip2` | decompress `--url` payload as bzip2 |
| `--systemd-user-unit` | on Linux, write the per-user graphical session unit without starting or enabling it |
| `--launch-agent` | on macOS, write a per-user Aqua LaunchAgent plist for the staged companion app |
| `--launch-agent-dir string` | override LaunchAgents directory for `--launch-agent` (default: ~/Library/LaunchAgents) |

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker computer install
leapmux daemon worker computer install --source ./target/release/leapmux-computer-use
```

##### `leapmux daemon worker computer check`

Check local leapmux-computer-use availability, opt-in policy, and host prerequisites.

```text
leapmux daemon worker computer check [flags]
```

| Flag | Description |
|---|---|
| `--yes` | on Linux, skip the optional keyboard access prompt without changing group membership |

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker computer check
```

##### `leapmux daemon worker computer enable`

Opt this host Worker in to Computer Use.

With "observe", an agent can see the desktop and read its text. With "control", an agent can also use the mouse and the keyboard. This has no exception for a prompt of the system: an agent with control can answer password and administrator prompts, and it can unlock the screen when it knows the password.

_Mutates state._

```text
leapmux daemon worker computer enable [flags]
```

| Flag | Description |
|---|---|
| `--yes` | on Linux, skip the optional keyboard access prompt without changing group membership |
| `--mode string` | local opt-in mode: observe or control (default: the saved mode, or control when Computer Use is off) (one of: observe, control) |
| `--allow-openh264-download` | allow on-demand download of Cisco's pinned OpenH264 library on Linux when no hardware encoder is available (pass --allow-openh264-download=false to disable and stay on JPEG fallback) (default: true) |

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker computer enable --mode control
leapmux daemon worker computer enable --mode observe
leapmux daemon worker computer enable --mode control --allow-openh264-download=false
```

##### `leapmux daemon worker computer disable`

Turn Computer Use off in each Worker on this machine, and end its sessions.

With `--data-dir`, the command changes only that Worker.

The command exits with 1 when a Worker does not take the change, or when it cannot find out whether another Worker runs. Computer Use can then still be on. The command changes the other Workers also in this case, and it shows what failed and what to do.

_Mutates state._

```text
leapmux daemon worker computer disable [flags]
```

_Common: `--config`, `--data-dir` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon worker computer disable
```

### `leapmux daemon dev`

Run Hub + Worker for development.

#### `leapmux daemon dev start`

Start as a background service and wait until it is ready.

On macOS, the command offers Full Disk Access for the service and optional Computer Use. Press Enter while waiting to skip a permission. With `--yes`, over SSH, or without a terminal, the permission setup prints a hint without opening Settings. Use status to check permissions and daemon worker computer enable to turn on Computer Use after declining.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon dev start [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/dev/dev.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/dev) |
| `--storage-sqlite-max-conns int` | SQLite maximum open connections (default: 4) |

_Common: `--listen`, `--dev-frontend`, `--log-level`, `--storage-sqlite-cache-size`, `--storage-sqlite-mmap-size`, `--encryption-mode`, `--use-login-shell`, `--accept-worker-calls`, `--max-incomplete-chunked`, `--agent-startup-concurrency`, `--model-catalog-refresh`, `--model-catalog-url`, `--browser-enabled`, `--browser-executable`, `--browser-download`, `--browser-idle-timeout`, `--browser-max-sessions`, `--browser-no-sandbox`, `--browser-window`, `--timeout`, `--startup`, `--yes`, `--environment-file` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon dev start

# Start at computer start, under this account, without a prompt.
leapmux daemon dev start --startup boot --yes
```

#### `leapmux daemon dev stop`

Stop the instance and wait until its shutdown completes.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon dev stop [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/dev/dev.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/dev) |
| `--timeout duration` | maximum wait for the operation, such as 30s, 5m, or 1d (default: 3m) |

```sh
leapmux daemon dev stop
```

#### `leapmux daemon dev restart`

Stop the instance and start it again (it gets the login or boot service authorization before stopping).

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon dev restart [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/dev/dev.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/dev) |
| `--storage-sqlite-max-conns int` | SQLite maximum open connections (default: 4) |
| `--timeout duration` | maximum wait for the operation, such as 30s, 5m, or 1d (default: 4m) |

_Common: `--listen`, `--dev-frontend`, `--log-level`, `--storage-sqlite-cache-size`, `--storage-sqlite-mmap-size`, `--encryption-mode`, `--use-login-shell`, `--accept-worker-calls`, `--max-incomplete-chunked`, `--agent-startup-concurrency`, `--model-catalog-refresh`, `--model-catalog-url`, `--browser-enabled`, `--browser-executable`, `--browser-download`, `--browser-idle-timeout`, `--browser-max-sessions`, `--browser-no-sandbox`, `--browser-window`, `--startup`, `--yes`, `--environment-file` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon dev restart
```

#### `leapmux daemon dev status`

Report the process state, readiness, registration, and diagnostics.

_Does not support `-q` / `--quiet`._

```text
leapmux daemon dev status [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/dev/dev.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/dev) |
| `--timeout duration` | maximum wait for the operation, such as 30s, 5m, or 1d (default: 3s) |

```sh
leapmux daemon dev status

# Read the status from a script.
leapmux daemon dev status --json
```

#### `leapmux daemon dev logs`

Show or follow the diagnostic logs of the instance.

_Does not support `-q` / `--quiet`._

```text
leapmux daemon dev logs [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/dev/dev.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/dev) |
| `-f, --follow` | follow new log lines until interrupted |

_Common: `-n, --lines` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon dev logs

# Follow new log lines as they arrive.
leapmux daemon dev logs -f -n 50
```

#### `leapmux daemon dev enable`

Install the service for startup at login or boot, without starting it.

On macOS, the command offers Full Disk Access for the service and optional Computer Use. Press Enter while waiting to skip a permission. With `--yes`, over SSH, or without a terminal, the permission setup prints a hint without opening Settings. Use status to check permissions and daemon worker computer enable to turn on Computer Use after declining.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon dev enable [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/dev/dev.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/dev) |
| `--storage-sqlite-max-conns int` | SQLite maximum open connections (default: 4) |

_Common: `--listen`, `--dev-frontend`, `--log-level`, `--storage-sqlite-cache-size`, `--storage-sqlite-mmap-size`, `--encryption-mode`, `--use-login-shell`, `--accept-worker-calls`, `--max-incomplete-chunked`, `--agent-startup-concurrency`, `--model-catalog-refresh`, `--model-catalog-url`, `--browser-enabled`, `--browser-executable`, `--browser-download`, `--browser-idle-timeout`, `--browser-max-sessions`, `--browser-no-sandbox`, `--browser-window`, `--startup`, `--yes`, `--environment-file` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux daemon dev enable
```

#### `leapmux daemon dev disable`

Remove the service (requires a stopped instance).

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon dev disable [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/dev/dev.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/dev) |

```sh
leapmux daemon dev disable
```

#### `leapmux daemon dev run`

Run Hub + Worker for development in the foreground, for a container (never installs a service).

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux daemon dev run [flags]
```

| Flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/dev/dev.yaml) |
| `--data-dir string` | data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/dev) |
| `--storage-sqlite-max-conns int` | SQLite maximum open connections (default: 4) |

_Common: `--listen`, `--dev-frontend`, `--log-level`, `--storage-sqlite-cache-size`, `--storage-sqlite-mmap-size`, `--encryption-mode`, `--use-login-shell`, `--accept-worker-calls`, `--max-incomplete-chunked`, `--agent-startup-concurrency`, `--model-catalog-refresh`, `--model-catalog-url`, `--browser-enabled`, `--browser-executable`, `--browser-download`, `--browser-idle-timeout`, `--browser-max-sessions`, `--browser-no-sandbox`, `--browser-window` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Run in the foreground of a container.
leapmux daemon dev run --data-dir /data
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `--timeout duration` | maximum wait for the operation, such as 30s, 5m, or 1d (default: 1m) |
| `--startup string` | login starts the service when you sign in. Boot starts it when the computer starts. On Windows, login runs on your desktop without a password and ends at sign-out. Boot requires your Windows password and runs without a desktop (default: the saved choice, or else a question) (one of: login, boot) |
| `--yes` | apply the service configuration without a question |
| `--environment-file string` | absolute path of a YAML file with a map of environment variables for the service |
| `-n, --lines int` | number of trailing log lines to print (0 = all) (default: 100) |

**Server options**

| Argument or flag | Description |
|---|---|
| `--listen string` | address that the Hub listens on, in place of the default: a TCP address (':4327', '127.0.0.1:4327') or a local socket ('unix:&lt;path&gt;', 'npipe:&lt;name&gt;'). Without a local socket in the list, the Hub also listens on its default one, which the leapmux command uses. LEAPMUX_HUB_LISTEN takes the same addresses, separated by commas (repeatable) |
| `--dev-frontend string` | frontend dev server URL for local development reverse proxy |
| `--log-level string` | log level (debug, info, warn, error) (default: info) |
| `--encryption-mode string` | encryption mode (post-quantum) (default: post-quantum) |
| `--use-login-shell` | wrap each agent invocation in the user's login shell (default: true) |
| `--accept-worker-calls` | let the agents and terminals on your other Workers use this Worker (default: true) |
| `--encryption-key-path string` | path to encryption key ring file (default: {data_dir}/encryption.key) |

**SQLite storage options**

| Argument or flag | Description |
|---|---|
| `--storage-sqlite-cache-size int` | SQLite page cache size (positive = pages, negative = KiB, e.g. -65536 = 64 MiB) |
| `--storage-sqlite-mmap-size int` | SQLite memory-mapped I/O size in bytes (0 = disabled) |
| `--storage-sqlite-path string` | SQLite database file path (default: {data_dir}/hub.db) |

**Timeout and limit options**

| Argument or flag | Description |
|---|---|
| `--max-incomplete-chunked int` | maximum in-flight chunked sequences per channel for the embedded Worker (0 = 4) |
| `--agent-startup-concurrency int` | how many agents the embedded Worker brings back at once after a restart (0 = 4, or the CPU count when that is lower) |
| `--max-message-size int` | maximum application payload size in bytes (0 = 16 MiB default); reassembled ceiling is this plus 64 KiB headroom |
| `--agent-startup-timeout duration` | longest time that the start of an agent can take, such as 30s, 5m, or 1d (default: 5m) |
| `--api-timeout duration` | longest wait for the answer of an agent to one request, such as 30s, 5m, or 1d (default: 10s) |

**Model catalog options**

| Argument or flag | Description |
|---|---|
| `--model-catalog-refresh` | let the embedded Worker download the prices and the context windows of the models once a day; without it, the ones that came with this version of LeapMux apply (default: true) |
| `--model-catalog-url string` | the address that the embedded Worker downloads the model catalog from (default: https://leapmux.dev/models/model-catalog.json.gz) |

**Browser options**

| Argument or flag | Description |
|---|---|
| `--browser-enabled` | allow browser tabs on the embedded Worker (default: true) |
| `--browser-executable string` | the browser that the embedded Worker runs for browser tabs (default: the pinned Chrome for Testing) |
| `--browser-download` | let the embedded Worker download the pinned Chrome for Testing when it is not in the LeapMux cache directory yet; a browser that you installed yourself does not count (default: true) |
| `--browser-idle-timeout duration` | stop the embedded Worker's browser when no browser tab is used for this long, such as 30s, 5m, or 1d (default: 15m) |
| `--browser-max-sessions int` | maximum browser tabs that run at once on the embedded Worker (0 = 16) (default: 16) |
| `--browser-no-sandbox` | run the embedded Worker's browser without its sandbox, which a container that runs as root needs; an exploit of a page then runs as this user |
| `--browser-window string` | give each page of the embedded Worker's browser a window on this machine's display, hidden until the user opens it: auto, on, or off (auto is on) (default: auto) |

**Storage common options**

| Argument or flag | Description |
|---|---|
| `--storage-type string` | storage backend type (sqlite, postgres, mysql, cockroachdb, yugabytedb, tidb) |

**PostgreSQL storage options**

| Argument or flag | Description |
|---|---|
| `--storage-postgres-max-conns int` | PostgreSQL maximum open connections (default: 25) |
| `--storage-postgres-min-conns int` | PostgreSQL minimum pool connections kept alive (default: 5) |
| `--storage-postgres-conn-max-lifetime duration` | PostgreSQL connection max lifetime, such as 30s, 5m, or 1d (default: 1h) |
| `--storage-postgres-max-conn-idle-time duration` | PostgreSQL max idle time per connection, such as 30s, 5m, or 1d (default: 5m) |
| `--storage-postgres-health-check-period duration` | PostgreSQL pool health check period, such as 30s, 5m, or 1d (default: 30s) |

**CockroachDB storage options**

| Argument or flag | Description |
|---|---|
| `--storage-cockroachdb-max-conns int` | CockroachDB maximum open connections (default: 25) |
| `--storage-cockroachdb-min-conns int` | CockroachDB minimum pool connections kept alive (default: 5) |
| `--storage-cockroachdb-conn-max-lifetime duration` | CockroachDB connection max lifetime, such as 30s, 5m, or 1d (default: 1h) |
| `--storage-cockroachdb-max-conn-idle-time duration` | CockroachDB max idle time per connection, such as 30s, 5m, or 1d (default: 5m) |
| `--storage-cockroachdb-health-check-period duration` | CockroachDB pool health check period, such as 30s, 5m, or 1d (default: 30s) |

**YugabyteDB storage options**

| Argument or flag | Description |
|---|---|
| `--storage-yugabytedb-max-conns int` | YugabyteDB maximum open connections (default: 25) |
| `--storage-yugabytedb-min-conns int` | YugabyteDB minimum pool connections kept alive (default: 5) |
| `--storage-yugabytedb-conn-max-lifetime duration` | YugabyteDB connection max lifetime, such as 30s, 5m, or 1d (default: 1h) |
| `--storage-yugabytedb-max-conn-idle-time duration` | YugabyteDB max idle time per connection, such as 30s, 5m, or 1d (default: 5m) |
| `--storage-yugabytedb-health-check-period duration` | YugabyteDB pool health check period, such as 30s, 5m, or 1d (default: 30s) |

**MySQL storage options**

| Argument or flag | Description |
|---|---|
| `--storage-mysql-conn-max-lifetime duration` | MySQL connection max lifetime, such as 30s, 5m, or 1d (default: 1h) |
| `--storage-mysql-conn-max-idle-time duration` | MySQL max idle time per connection, such as 30s, 5m, or 1d (default: 5m) |

**TiDB storage options**

| Argument or flag | Description |
|---|---|
| `--storage-tidb-conn-max-lifetime duration` | TiDB connection max lifetime, such as 30s, 5m, or 1d (default: 1h) |
| `--storage-tidb-conn-max-idle-time duration` | TiDB max idle time per connection, such as 30s, 5m, or 1d (default: 5m) |

**Common options**

| Argument or flag | Description |
|---|---|
| `--config string` | path to config file (default: ~/.config/leapmux/worker/worker.yaml) |

**Worker options**

| Argument or flag | Description |
|---|---|
| `--data-dir string` | data directory, which LEAPMUX_WORKER_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file (default: ~/.local/share/leapmux/worker) |
| `--ssh-enabled` | allow this Worker to supervise remote SSH hosts (default: true) |

**SQLite database options**

| Argument or flag | Description |
|---|---|
| `--db-max-conns int` | maximum number of open database connections (default: 4) |
| `--db-cache-size int` | SQLite page cache size (positive = pages, negative = KiB, e.g. -65536 = 64 MiB; 0 = default) |
| `--db-mmap-size int` | SQLite memory-mapped I/O size in bytes (0 = disabled) |
