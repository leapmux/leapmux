---
title: "配置参考"
description: "LeapMux Hub 和 Worker 的所有配置键、标志和环境变量，所有 Hub 设置及其取值限制，以及健康检查端点。"
type: docs
weight: 14
llms_full: false
source_blob: c829045244fe8a781921801c3a42c64c51cfb353
---

本页列出 LeapMux Hub 和 Worker 的所有选项，以及各选项的默认值和限制。如需了解在哪里设置选项，以及哪个值生效，请参阅[配置](/docs/self-hosting/configuration/)。

脚本可以从 [`/config-reference.json`](/config-reference.json) 以 JSON 格式读取相同的表格。

{{< table-filter placeholder="按配置键或标志筛选..." >}}

## 如何阅读表格 {#how-to-read-the-tables}

- **配置键：**\ YAML 配置文件中的键。带点的键是嵌套键，因此 `storage.type` 就是 `storage` 下的 `type`。
- **CLI 标志：**\ [`leapmux daemon <mode> start`](/docs/reference/commands/daemon/) 的标志。
- **环境变量：**\ 将键改为大写字母并加上前缀。对于 `hub`、`solo` 和 `dev`，前缀是 `LEAPMUX_HUB_`，因此 `log_level` 对应 `LEAPMUX_HUB_LOG_LEVEL`。对于 Worker，前缀是 `LEAPMUX_WORKER_`。带点的键没有对应的环境变量。`LEAPMUX_HUB_LISTEN` 可以包含多个地址，以逗号分隔。

### 时长 {#durations}

`agent_startup_timeout` 等键的值是带单位的数字：`30s`、`1h30m` 或 `2d12h`。可用的单位有 `ns`、`us`、`ms`、`s`、`m`、`h`、`d` 和 `w`。不带单位的数字表示秒数。

Hub 数据库中的设置（例如 `timeouts`）使用不带单位的秒数。

## Hub 配置 {#hub-configuration}

`hub`、`solo` 和 `dev` 模式读取以下选项。

### 服务器选项 {#server-options}

| 配置键 | CLI 标志 | 默认值 | 含义 |
| --- | --- | --- | --- |
| `listen` | `--listen`（可多次指定） | `:4327`，在 `solo` 中为 `127.0.0.1:4327` | Hub 监听的地址。请参阅[监听地址](/docs/self-hosting/configuration/#listen-addresses)。 |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/<mode>` | 存放数据库、密钥和锁文件的目录 |
| `encryption_key_path` | `--encryption-key-path`（仅限 `hub`） | `{data_dir}/encryption.key` | 包含加密密钥和令牌 pepper 的文件。请使用绝对路径。 |
| `log_level` | `--log-level` | `info` | `debug`、`info`、`warn` 或 `error` |
| `dev_frontend` | `--dev-frontend` | *（空）* | Web 界面开发服务器的 URL。仅用于开发 LeapMux 本身。 |

- **相对路径：**\ 相对路径形式的 `data_dir` 以配置文件所在的目录为起点。对于 `encryption_key_path` 和 `storage.sqlite.path`，LeapMux 会原样使用您写入的值，不会替换其中的 `~`，因此请始终写绝对路径。
- **`solo` 和 `dev`：**\ Hub 使用 `<data_dir>/hub/`，其 Worker 使用 `<data_dir>/worker/`。因此，数据库是 `<data_dir>/hub/hub.db`，密钥文件是 `<data_dir>/hub/encryption.key`。
- **`solo` 和 `dev` 中的 `encryption_key_path`：**\ 在配置文件中设置，或通过 `LEAPMUX_HUB_ENCRYPTION_KEY_PATH` 设置。

### `solo` 和 `dev` 的 Worker {#the-worker-of-solo-and-dev}

在 `solo` 和 `dev` 中，Hub 会在同一进程内运行一个 Worker。该 Worker 没有自己的配置文件。它的选项可以写在 `solo.yaml` 或 `dev.yaml` 中，可以作为 `leapmux daemon solo start` 的标志传入，也可以通过带 `LEAPMUX_HUB_` 前缀的环境变量设置。

[Worker 表格](#worker-configuration)中的“在 solo 和 dev 中”一列说明该 Worker 接受哪些选项。`hub` 模式不运行 Worker。它会拒绝这些标志，并忽略 `hub.yaml` 中的这些键。

### Hub 设置 {#hub-settings}

这些设置存储在 Hub 的数据库中。可以在 **Preferences → Administration** 中更改，也可以使用 [`leapmux admin settings`](/docs/self-hosting/admin-cli/) 更改：

```bash
leapmux admin settings set session_duration_seconds 86400
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

包含字段的设置接受一个 JSON 文档。未写出的字段保持原值。

除 `max_message_size_bytes` 和 `queue_budget` 外，所有更改都会立即生效。这两项设置的更改在 Hub 重启后生效。`leapmux` 命令将这两组设置分别称为 `hot` 和 `restart`。

| 设置键 | 值 | 默认值 | 规则 |
| --- | --- | --- | --- |
| `public_url` | 字符串 | *（空）* | 用户打开的地址，例如 `https://hub.example.com`。只包含协议、主机和端口，不带路径，末尾也不带斜杠。 |
| `secure_cookies` | 布尔值 | `false` | 对所有地址使用 `__Host-` Cookie。浏览器仅通过 HTTPS 接受这类 Cookie。 |
| `trusted_proxy_ranges` | 字符串列表 | `[]` | 最多 32 个条目。请参阅[受信任的反向代理](/docs/self-hosting/configuration/#trusted-reverse-proxies)。 |
| `trusted_proxy_header` | 字符串 | `x-forwarded` | `x-forwarded` 或 `forwarded`。请参阅 [Hub 如何读取标头](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers)。 |
| `extra_listen_addresses` | `{"addresses": [...]}` | *（空）* | 仅限 `solo`。最多 8 个带端口的地址，例如 `192.168.1.20:4327`，或用 `*:4327` 表示所有网络接口。不能使用主机名。 |
| `signup_enabled` | 布尔值 | `false`，但在 `dev` 中为 `true` | 允许所有能够访问 Hub 的人创建账户。 |
| `session_duration_seconds` | 整数 | `604800`（7 天） | 登录状态在闲置达到此时长后失效。取值范围为 `300` 到 `315360000`（10 年）。 |
| `open_app_registration` | 布尔值 | `false` | 允许任何调用方注册 OAuth 应用。请参阅[应用授权](/docs/self-hosting/app-authorization/)。 |

- **Hub 开始对某个地址使用 `__Host-` Cookie 时，**\ 此前在该地址登录的所有用户都必须重新登录。以下更改可能导致这种情况：
  - 将 `public_url` 设置为以 `https://` 开头的地址。这会影响该地址。
  - 启用 `secure_cookies`。这会影响所有地址。
  - 向 `trusted_proxy_ranges` 添加条目。如果该代理报告 `https`，这会影响通过该代理使用 LeapMux 的所有用户。
- **撤销其中任意一项更改时，**\ 所有用户都会保持登录状态。
- **未设置 `public_url` 时：**\ Hub 使用 `listen` 中的第一个 TCP 地址生成链接。对于 `:4327`、`0.0.0.0:4327` 和 `[::]:4327`，主机为 `localhost`。当 `secure_cookies` 为 `true`，或受信任的代理报告该请求使用 `https` 时，协议为 `https`。但 `leapmux` 命令输出的用于登录、[权限提升](/docs/security/authentication/#elevation-on-the-command-line)或注册新 Worker 的地址例外：其中的主机就是该命令访问 Hub 时使用的主机。
- **在 `solo` 中：**\ 没有 `signup_enabled`、`smtp`、`mail_limits`、`captcha.*`、`rate_limit.captcha`、`rate_limit.elevation`、`rate_limit.email_change` 和 `rate_limit.worker_approval` 这些设置，因为该模式只有一个账户，也没有电子邮件功能。

### 电子邮件设置 {#email-settings}

| 设置键 | 字段 | 默认值 | 规则 |
| --- | --- | --- | --- |
| `smtp` | `host` | *（空）* | 邮件服务器的名称 |
| `smtp` | `port` | `587` | 取值范围为 `1` 到 `65535`。 |
| `smtp` | `from_address` | *（空）* | 所有电子邮件的发件人 |
| `smtp` | `username` | *（空）* | |
| `smtp` | `password` | *（空）* | 机密信息 |
| `smtp` | `tls_mode` | `starttls` | `starttls`、`implicit`（端口 465）或 `none` |
| `mail_limits` | `failure_cooldown_seconds` | `10` | 取值范围为 `0` 到 `60`。一封电子邮件发送失败后，该账户必须等待此时长才能发送下一封。 |
| `mail_limits` | `recipient_max` | `10` | 在时间窗口内向同一地址发送的电子邮件数量，取值范围为 `0` 到 `1000`。`0` 表示不限制。 |
| `mail_limits` | `recipient_window_seconds` | `3600` | 取值范围为 `60` 到 `86400`。 |

- **当 `host` 和 `from_address` 都有值时，电子邮件功能即启用。**\ 此后，每个非管理员用户都必须验证一个电子邮件地址，包括此前已经注册的用户。
- **使用 `set-secret` 设置密码：**\ `leapmux admin settings set-secret smtp '{"password": "<password>"}'`。Hub 会加密机密信息，任何命令都不会再次显示它。
- **将 `tls_mode: none` 与用户名搭配使用**时，邮件服务器只能位于 `localhost`。对于其他任何服务器，Hub 都会拒绝这种设置，因为密码将以未加密的形式通过网络传输。
- **`recipient_max`** 将 `alice+a@example.com` 和 `alice+b@example.com` 视为同一个地址。

### 限制与超时 {#limits-and-timeouts}

| 设置键 | 字段 | 默认值 | 规则 |
| --- | --- | --- | --- |
| `timeouts` | `api_seconds` | `10` | 取值范围为 `1` 到 `86400`。单个 API 请求的最长时间。 |
| `timeouts` | `agent_startup_seconds` | `300` | 取值范围为 `1` 到 `86400`。智能体启动的最长时间。 |
| `limits` | `max_connections_per_user` | `32` | `0` 表示不限制，否则至少为 `4`。Hub 会单独计算视频连接，上限相同。 |
| `limits` | `max_workers_per_user` | `64` | `0` 表示不限制。 |
| `max_message_size_bytes` | | `16777216`（16 MiB） | 取值范围为 `65511` 到 `67108864`（64 MiB）。重启后生效。 |
| `queue_budget` | `relay_bytes` | `0` | `0` 表示自动，否则为 4 MiB 到 8 GiB。重启后生效。 |
| `queue_budget` | `worker_bytes` | `0` | `0` 表示自动，否则为 4 MiB 到 8 GiB。重启后生效。 |
| `queue_budget` | `userevents_bytes` | `0` | `0` 表示自动，否则为约 32 MiB 到 8 GiB。重启后生效。 |

`agent_startup_seconds` 仅适用于 `solo` 和 `dev` 的 Worker，从该 Worker 下次启动时开始生效。独立 Worker 使用自己的选项 `agent_startup_timeout`。

如需了解什么算作一个连接，请参阅[每个用户的限制](/docs/self-hosting/configuration/#limits-for-each-user)。

### 慢速连接的内存 {#memory-for-slow-connections}

当客户端读取数据较慢时，Hub 会将数据保留在内存中。每一类连接都有单独的内存额度，使一类连接不会阻塞另一类。`queue_budget` 设置可以更改其中三项额度。当某个字段为 `0` 时，其额度按 Hub 可用内存的比例计算：

| 字段 | 连接 | 值为 `0` 时的比例 | 内存用满时 |
| --- | --- | --- | --- |
| `relay_bytes` | Web 应用和桌面应用 | 9.375% | Hub 关闭待发送数据最多的通道。客户端会重新打开该通道。 |
| `worker_bytes` | Worker | 6.25% | Hub 关闭待发送数据最多的通道。客户端会重新打开该通道。 |
| `userevents_bytes` | 工作空间和标签页的实时更新 | 6.25% | Hub 关闭无法接收更新的连接。客户端会重新连接并获取完整状态。 |
| 无字段 | 浏览器标签页和电脑标签页的视频，发送到 Web 应用和桌面应用 | 3.125%，且至少为 32 MiB | Hub 关闭待发送数据最多的通道。客户端会重新打开该通道。 |
| 无字段 | 对该视频的请求，发送到 Worker | 始终为 4 MiB | Hub 关闭待发送数据最多的通道。客户端会重新打开该通道。 |

这些额度合计约为内存的 25%。如果内存小于 1 GiB，所占比例会更高，因为每一类连接都需要一个最低额度。只有在数据等待发送期间，Hub 才会使用这些内存。每份额度最多为 8 GiB。在确定可用内存时，Hub 首先采用变量 `GOMEMLIMIT` 的值；如果没有该变量，则采用所在容器的内存限制；如果也没有容器限制，则采用机器的内存。Hub 每次启动时都会将各项额度写入日志。

只有当 [Hub 的日志](/docs/self-hosting/services/#check-status-and-logs)显示有必要时，才应更改这些值：

- **出现大量包含 `"reason":"pool_pressure"` 的行：**\ 连接数量超出了内存的承受能力。`endpoint` 字段会说明是哪一类连接。如果是 `"endpoint":"channel"`，请提高 `relay_bytes`；如果是 `"endpoint":"worker"`，请提高 `worker_bytes`。没有设置可以更改 `channel-media` 和 `worker-media` 的额度。对于 `channel-media`，请为 Hub 提供超过 1 GiB 的内存。`worker-media` 的额度始终为 4 MiB。
- **出现大量包含 `userevents: shared queue memory is full` 或 `"limit":"bytes"` 的行：**\ 用于实时更新的内存太小。请提高 `userevents_bytes`。
- **出现大量包含 `"reason":"over_budget"` 或 `"limit":"frames"` 的行：**\ 客户端读取数据的速度低于数据到达的速度，例如终端正在打印一个大文件时。增加内存只能短暂缓解。

```bash
leapmux admin settings set queue_budget '{"relay_bytes": 1073741824}'
leapmux daemon hub restart
```

如果一个账户的工作空间和标签页非常多，其状态可能会过大而无法发送。上限为 16 MiB，没有任何设置可以更改。此时 Hub 会拒绝连接。请关闭该账户的一些标签页，并删除一些工作空间。

### 速率限制 {#rate-limits}

使用 `leapmux admin rate-limit set <operation>` 更改速率限制，例如 `leapmux admin rate-limit set elevation --max-attempts 5 --window 900`。

| 设置键 | 计数内容 | 计数对象 | 默认值 |
| --- | --- | --- | --- |
| `rate_limit.login_anonymous` | 使用错误密码的登录 | 客户端地址 | 15 分钟内 10 次 |
| `rate_limit.captcha` | 被 reCAPTCHA v3 或 Turnstile 拒绝的人机验证 | 客户端地址 | 15 分钟内 20 次 |
| `rate_limit.elevation` | 进行敏感操作前验证身份时失败的尝试 | 用户 | 15 分钟内 5 次 |
| `rate_limit.email_change` | 会向新地址发送电子邮件的请求 | 用户 | 15 分钟内 6 次 |
| `rate_limit.oauth_anonymous` | 未登录时向 OAuth 端点发送的请求 | 客户端地址 | 10 分钟内 600 次 |
| `rate_limit.solo_password_setup` | 设置首个密码的尝试（仅限 `solo`） | 客户端地址 | 15 分钟内 10 次 |
| `rate_limit.worker_registration` | 请求验证码以注册为 Worker 的机器 | 客户端地址 | 10 分钟内 30 次 |
| `rate_limit.worker_approval` | 在 **Register Worker** 中输入的错误验证码 | 用户 | 15 分钟内 10 次 |

以上每项设置都包含字段 `enabled`（`true` 或 `false`）、`max_attempts`（`1` 到 `1000`）和 `window_seconds`（`60` 到 `86400`）。输入正确的密码后，`rate_limit.login_anonymous` 的计数只会扣除同一用户名的密码错误次数。

如果 Hub 位于代理之后，在您设置 `trusted_proxy_ranges` 之前，所有用户的地址都是代理的地址。此时，他们共用同一个限额。

### 人机验证设置 {#captcha-settings}

人机验证（captcha）可以保护登录、注册和账户恢复，防止脚本攻击。可以使用 [`leapmux admin captcha`](/docs/self-hosting/admin-cli/) 更改，也可以在 **Preferences → Administration** 中更改。

| 设置键 | 字段 | 默认值 | 规则 |
| --- | --- | --- | --- |
| `captcha.enabled` | | `true` | |
| `captcha.selected` | | `altcha` | `altcha`、`recaptcha_v3` 或 `turnstile` |
| `captcha.altcha` | `algorithm` | `PBKDF2/SHA-256` | `PBKDF2/SHA-256`、`PBKDF2/SHA-384`、`PBKDF2/SHA-512`、`SHA-256`、`SHA-384`、`SHA-512`、`SCRYPT` 或 `ARGON2ID` |
| `captcha.altcha` | `cost` | `10000` | 最大为 `1000000`。具体限制取决于算法。 |
| `captcha.altcha` | `memory_cost` | `0` | 仅适用于 `SCRYPT` 和 `ARGON2ID`。 |
| `captcha.altcha` | `parallelism` | `0` | 最大为 `8`。仅适用于 `SCRYPT` 和 `ARGON2ID`。 |
| `captcha.altcha` | `challenge_expiry_seconds` | `1200` | 取值范围为 `60` 到 `86400`。 |
| `captcha.altcha` | `hmac_key` | *（空）* | 机密信息。Hub 会自行创建此密钥，并用它为每次人机验证签名，因此请勿设置。 |
| `captcha.recaptcha_v3` | `site_key` | *（空）* | |
| `captcha.recaptcha_v3` | `secret_key` | *（空）* | 机密信息 |
| `captcha.recaptcha_v3` | `min_score` | `0.5` | 大于 `0`，且最大为 `1`。 |
| `captcha.turnstile` | `site_key` | *（空）* | |
| `captcha.turnstile` | `secret_key` | *（空）* | 机密信息 |

- **ALTCHA** 是 LeapMux 的一部分，不会与任何其他服务器通信。它要求页面使用 HTTPS。因此，只有当 `public_url` 是其他机器可以访问的 HTTPS 地址，或者 `public_url` 为空且 `secure_cookies` 为 `true` 时，Hub 才会使用它。在其他所有情况下，Hub 会接受未经人机验证的登录，并在日志中写入一条警告。
- **reCAPTCHA v3 和 Turnstile** 需要先设置站点密钥（site key）和机密密钥（secret），然后才能选择。对于每次尝试，Hub 都会向 Google 或 Cloudflare 查询。如果所选的服务在 15 分钟内拒绝了来自同一地址的 20 次人机验证，那么在这 15 分钟结束之前，Hub 会直接拒绝来自该地址的所有后续尝试（包括人机验证正确的尝试），不再查询。因此，脚本无法耗尽您在这些服务上的配额。可以通过 `rate_limit.captcha` 更改此限制。

## Worker 配置 {#worker-configuration}

前三列适用于独立 Worker（`leapmux daemon worker`）。“在 solo 和 dev 中”一列说明 [`solo` 和 `dev` 的 Worker](#the-worker-of-solo-and-dev) 是否接受相同的选项，或者应改用什么。

Hub 的地址不是选项，而是由 `leapmux daemon worker register` 保存。请参阅[`--hub` 的地址](/docs/self-hosting/managing-workers/#addresses-for---hub)。

### Worker 选项 {#worker-options}

| 配置键 | CLI 标志 | 默认值 | 在 solo 和 dev 中 | 含义 |
| --- | --- | --- | --- | --- |
| `name` | `--name` | 主机名 | 否 | Worker 没有已保存的名称时，在 **Workers** 列表中显示的名称 |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/worker` | 服务器选项 | 存放凭据、数据库和锁文件的目录 |
| `log_level` | `--log-level` | `info` | 服务器选项 | `debug`、`info`、`warn` 或 `error` |
| `use_login_shell` | `--use-login-shell` | `true` | 是 | 在您的登录 shell 中启动每个智能体，使其获得该 shell 的环境。 |
| `ssh_enabled` | `--ssh-enabled` | `true` | 始终开启 | 允许用户[通过此 Worker 使用 SSH](/docs/self-hosting/managing-workers/#control-ssh-connections) 连接其他机器。 |
| `accept_worker_calls` | `--accept-worker-calls` | `true` | 是 | 允许您的其他 Worker 上的智能体和终端使用此 Worker。请参阅[拒绝您的其他 Worker 发来的命令](/docs/self-hosting/managing-workers/#refuse-your-other-workers)。 |
| `encryption_mode` | `--encryption-mode` | `post-quantum` | 是 | [端到端加密](/docs/security/cryptography/)的模式。只有一种模式。 |

`register --name` 以及在应用中重命名都会保存名称。此后，Worker 会忽略 `name`、`--name` 和 `LEAPMUX_WORKER_NAME`。

### 模型目录选项 {#model-catalog-options}

模型目录列出各个模型的价格和上下文窗口。LeapMux 用它来[估算费用](/docs/agents/usage/#understand-the-cost)，并显示上下文的占用程度。

| 配置键 | CLI 标志 | 默认值 | 在 solo 和 dev 中 | 含义 |
| --- | --- | --- | --- | --- |
| `model_catalog_refresh` | `--model-catalog-refresh` | `true` | 是 | 每天下载一次最新的模型目录。设为 `false` 时，Worker 使用其 LeapMux 版本自带的模型目录。 |
| `model_catalog_url` | `--model-catalog-url` | `https://leapmux.dev/models/model-catalog.json.gz` | 是 | 模型目录的地址，例如您自己服务器上副本的地址 |

### 浏览器选项 {#browser-options}

这些选项控制浏览器标签页所用的浏览器。相关说明请参阅 [Worker 上的浏览器支持](/docs/self-hosting/worker-browser/)。

| 配置键 | CLI 标志 | 默认值 | 在 solo 和 dev 中 | 含义 |
| --- | --- | --- | --- | --- |
| `browser_enabled` | `--browser-enabled` | `true` | 是 | 允许在此 Worker 上使用浏览器标签页。 |
| `browser_executable` | `--browser-executable` | *（空）* | 是 | 要运行的浏览器。如果未设置，Worker 会运行自己的 Chrome for Testing 副本。 |
| `browser_download` | `--browser-download` | `true` | 是 | 当 Worker 还没有 Chrome for Testing 的副本时，自动下载。 |
| `browser_idle_timeout` | `--browser-idle-timeout` | `15m` | 是，但不能为 `0` | 当浏览器标签页无人使用达到此时长时，停止浏览器。`0` 表示使用默认值。 |
| `browser_max_sessions` | `--browser-max-sessions` | `16` | 是 | 浏览器标签页的最大数量。Worker 启动后，标签页从首次使用时开始计入，直到关闭为止，即使其浏览器已停止也计算在内。`0` 表示 16。 |
| `browser_no_sandbox` | `--browser-no-sandbox` | `false` | 是 | 运行浏览器时不使用沙盒。此时，恶意页面能够以 Worker 的账户身份运行命令。 |
| `browser_window` | `--browser-window` | `auto` | 是 | 是否允许在 Mac 的屏幕上为每个页面打开一个窗口：`auto`、`on` 或 `off`。`auto` 在 `solo` 和 `dev` 中表示 `on`，对独立 Worker 则表示 `off`。 |

### 超时与限制选项 {#timeout-and-limit-options}

| 配置键 | CLI 标志 | 默认值 | 在 solo 和 dev 中 | 含义 |
| --- | --- | --- | --- | --- |
| `agent_startup_timeout` | `--agent-startup-timeout` | `5m` | Hub 设置 `timeouts` | 智能体启动的最长时间。`0` 表示使用默认值。 |
| `api_timeout` | `--api-timeout` | `10s` | Hub 设置 `timeouts` | 等待智能体响应单个请求的最长时间。`0` 表示使用默认值。 |
| `agent_startup_concurrency` | `--agent-startup-concurrency` | `0` | 是 | Worker 重启后同时启动的智能体数量。`0` 表示 4；如果 CPU 数量小于 4，则表示 CPU 数量。 |
| `max_message_size` | `--max-message-size` | `0` | Hub 设置 `max_message_size_bytes` | 单条消息的最大字节数，取值范围为 `65511` 到 `67108864`。`0` 表示 16 MiB。以 Hub 和 Worker 中较小的值为准。 |
| `max_incomplete_chunked` | `--max-incomplete-chunked` | `0` | 是 | 一个通道可以同时分段接收的大型消息数量。`0` 表示 4。LeapMux 每次只发送一条，因此无需更改。 |

### Worker 的 SQLite 选项 {#worker-sqlite-options}

Worker 将对话和终端输出保存在 `<data_dir>/worker.db` 中。在 `solo` 和 `dev` 中，Hub 及其 Worker 都使用 `storage.sqlite.*` 选项。

| 配置键 | CLI 标志 | 默认值 | 在 solo 和 dev 中 | 含义 |
| --- | --- | --- | --- | --- |
| `db_max_conns` | `--db-max-conns` | `4` | `storage.sqlite.max_conns` | 最大打开数据库连接数 |
| `db_cache_size` | `--db-cache-size` | `0` | `storage.sqlite.cache_size` | SQLite 的页缓存。正值表示页数。负值以 KiB 为单位，因此 `-65536` 表示 64 MiB。`0` 表示使用 SQLite 的默认值。 |
| `db_mmap_size` | `--db-mmap-size` | `0` | `storage.sqlite.mmap_size` | SQLite 的内存映射 I/O，以字节为单位。`0` 表示关闭。 |

## 存储后端 {#storage-backends}

这些选项用于选择和调优 Hub 的数据库。各种后端的对比请参阅[选择数据库](/docs/self-hosting/configuration/#choose-a-database)。

- **在 `hub` 中：**\ 每个键都有对应的标志。将每个点和每个下划线替换为连字符即可：`storage.postgres.max_conns` 对应 `--storage-postgres-max-conns`。
- **在 `solo` 和 `dev` 中：**\ 只有 `--storage-sqlite-max-conns`、`--storage-sqlite-cache-size` 和 `--storage-sqlite-mmap-size` 这三个标志。其他所有键都要在配置文件中设置。
- **环境变量：**\ 无。LeapMux 会忽略 `LEAPMUX_HUB_STORAGE_TYPE` 之类的变量。

### 后端 {#backend}

| 配置键 | CLI 标志 | 默认值 | 含义 |
| --- | --- | --- | --- |
| `storage.type` | `--storage-type` | `sqlite` | `sqlite`、`postgres`、`mysql`、`cockroachdb`、`yugabytedb` 或 `tidb` |

### SQLite（默认） {#sqlite-default}

| 配置键 | CLI 标志 | 默认值 | 含义 |
| --- | --- | --- | --- |
| `storage.sqlite.path` | `--storage-sqlite-path` | `{data_dir}/hub.db` | 数据库文件。请使用绝对路径。 |
| `storage.sqlite.max_conns` | `--storage-sqlite-max-conns` | `4` | 最大打开连接数 |
| `storage.sqlite.cache_size` | `--storage-sqlite-cache-size` | `0` | 页缓存。正值表示页数，负值以 KiB 为单位。`0` 表示使用 SQLite 的默认值，约 2 MiB。 |
| `storage.sqlite.mmap_size` | `--storage-sqlite-mmap-size` | `0` | 内存映射 I/O，以字节为单位。`0` 表示关闭。 |

Hub 运行期间，数据库旁边的文件 `hub.db-wal` 和 `hub.db-shm` 也是数据库的一部分。复制数据库之前，请先参阅[升级、备份与移除](/docs/self-hosting/upgrade-backup-remove/)。

### PostgreSQL、CockroachDB 和 YugabyteDB {#postgresql-cockroachdb-and-yugabytedb}

在键和标志中，`<name>` 为 `postgres`、`cockroachdb` 或 `yugabytedb`。

| 配置键（`storage.<name>.*`） | 默认值 | 含义 |
| --- | --- | --- |
| `dsn` | *（必填）* | 数据库的地址，例如 `postgres://user:pass@host:5432/db?sslmode=require` |
| `max_conns` | `25` | 最大打开连接数 |
| `min_conns` | `5` | 闲置时仍保持打开的连接数量 |
| `conn_max_lifetime` | `1h` | 连接的最长存续时间 |
| `max_conn_idle_time` | `5m` | 连接在闲置时保持打开的最长时间 |
| `health_check_period` | `30s` | 两次连接检查之间的间隔 |

对于这三个时长，`0` 表示使用数据库驱动程序的默认值。

### MySQL 和 TiDB {#mysql-and-tidb}

在键和标志中，`<name>` 为 `mysql` 或 `tidb`。

| 配置键（`storage.<name>.*`） | 默认值 | 含义 |
| --- | --- | --- |
| `dsn` | *（必填）* | 数据库的地址，例如 `leapmux:secret@tcp(db.internal:3306)/leapmux?tls=true` |
| `max_conns` | `25` | 最大打开连接数 |
| `max_idle_conns` | `5` | 最大空闲连接数 |
| `conn_max_lifetime` | `1h` | 连接的最长存续时间 |
| `conn_max_idle_time` | `5m` | 连接在闲置时保持打开的最长时间 |

对于这两个时长，`0` 表示使用数据库驱动程序的默认值。LeapMux 会自行设置 `parseTime` 和 UTC 时区，因此请勿在地址中包含这两项。

**TiDB** 会忽略 `CHECK` 约束和外键，直到全局变量 `tidb_enable_check_constraint` 和 `tidb_enable_foreign_key` 设为 `ON`。Hub 在连接时会启用这两个变量，这需要 `SYSTEM_VARIABLES_ADMIN` 权限。如果没有该权限，Hub 仍会启动，但会在日志中写入错误 `TiDB does not enforce part of the schema`。在这种情况下，请自行在服务器上设置这两个变量。

## 健康检查端点 {#health-endpoints}

Hub 会响应对以下路径的 `GET` 和 `HEAD` 请求，无需登录。

| 路径 | 响应 | 用途 |
| --- | --- | --- |
| `/livez` | 只要进程在运行就返回 `200`，启动和关闭期间也是如此。 | 存活探针 |
| `/readyz` | 当 Hub 可以为用户提供服务时返回 `200`。启动期间、关闭期间，以及数据库在 2 秒内没有响应时返回 `503`。 | 就绪探针、负载均衡器或可用性监控 |
| `/version` | Hub 的版本和构建信息，格式为 JSON | 升级后的检查 |

[代理示例](/docs/self-hosting/reverse-proxy/)也会将这些路径开放到互联网。它们只显示 Hub 的状态和版本。

## 相关页面 {#related}

- [配置](/docs/self-hosting/configuration/)：哪个值生效，以及如何选择地址、数据库和限制。
- [管理运行中的 Hub](/docs/self-hosting/admin-cli/)：用于更改 Hub 设置的命令。
- [CLI 参考](/docs/reference/cli-reference/)：`leapmux` 命令的变量，以及所有文件的位置。
