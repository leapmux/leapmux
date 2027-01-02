---
title: "配置"
description: "设置 LeapMux Hub 或 Worker 的选项，了解哪个值生效，并选择监听地址、受信任的代理、数据库和限制。"
type: docs
weight: 5
source_blob: 8ca55e31618f440387447d85ec989b11df88478f
---

本指南介绍在哪里设置 Hub 或 Worker 的选项，以及重复设置同一选项时哪个值生效。随后，本指南帮助您为 Hub 选择地址、数据库和限制。[配置参考](/docs/self-hosting/configuration-reference/)列出了所有选项。

如果只在单台电脑上使用 LeapMux，则无需任何配置。

## 设置选项的两个位置 {#two-places-for-options}

| | 启动选项 | Hub 设置 |
| --- | --- | --- |
| 示例 | 监听地址、数据目录、数据库、Worker 的所有选项 | 公开地址、账户注册、电子邮件、受信任的代理、限制 |
| 存储位置 | 配置文件、环境变量和标志 | Hub 的数据库 |
| 更改方式 | 编辑文件，然后重启 | **Preferences → Administration** 或 `leapmux admin settings` |
| 更改何时生效 | 重启后 | 立即生效，但有[两个例外](/docs/self-hosting/configuration-reference/#hub-settings) |

## 设置启动选项 {#set-a-startup-option}

1. 创建或打开相应模式的配置文件。模式为 `hub`、`worker`、`solo` 或 `dev`：

   ```text
   ~/.config/leapmux/<mode>/<mode>.yaml
   ```

2. 添加选项，例如在 `~/.config/leapmux/hub/hub.yaml` 中添加：

   ```yaml
   log_level: debug
   ```

3. 重启 LeapMux。对于 `worker`、`solo` 和 `dev`，重启会终止正在运行的智能体和 shell，因此请先确认没有重要的任务正在运行。

   ```bash
   leapmux daemon hub restart
   ```

4. 确认结果。`Readiness` 一行应显示 `ready`。

   ```bash
   leapmux daemon hub status
   ```

LeapMux 不会对无法识别的键给出任何提示。如果某个选项不起作用，请先检查其拼写。

在 Windows 上，该文件为 `%APPDATA%\leapmux\<mode>\<mode>.yaml`。[CLI 参考](/docs/reference/cli-reference/)列出了每个文件的位置。

### 使用其他文件或其他数据目录 {#use-another-file-or-another-data-directory}

如需使用其他位置的文件，请传入 `--config <path>`。数据目录不会随该文件移动。请在文件中使用 `data_dir`，或使用 `--data-dir` 设置数据目录。

数据目录用于标识实例。之后的每个命令（例如 `status`、`logs` 和 `restart`）都要传入相同的 `--config` 或 `--data-dir`。还要以同一个操作系统账户运行这些命令。使用 `sudo` 时，默认目录是 `root` 的目录，因此命令会找到另一个实例，或者找不到任何实例。

`leapmux recover` 只有在您通过 `--config` 指定配置文件时才会使用它。如果您的配置文件更改了数据目录、数据库或密钥文件的位置，请传入 `--config`，即使是默认文件也不例外。[选择 Hub](/docs/self-hosting/recover/#select-the-hub) 说明了原因。

## 哪个值生效 {#which-value-wins}

如果在多个位置设置了同一选项，LeapMux 会使用以下各项中第一个存在的值：

1. 标志，例如 `--log-level debug`
2. 环境变量，例如 `LEAPMUX_HUB_LOG_LEVEL=debug`
3. 配置文件
4. 默认值

以下两条规则常常出乎管理员的意料：

- **后台服务会记住其标志。**\ 向 `leapmux daemon hub start` 或 `restart` 传入标志时，LeapMux 会保存该标志。此后每次启动时，该标志都优先于配置文件。对于服务，请优先使用配置文件。[作为服务运行](/docs/self-hosting/services/)介绍如何更改已保存的标志。
- **后台服务看不到您的 shell 中的变量。**\ 请通过 `--environment-file` 为其提供文件。请参阅[作为服务运行](/docs/self-hosting/services/)。

## 示例：使用 PostgreSQL 的 Hub {#example-a-hub-with-postgresql}

此 Hub 只接受来自本机的连接，因为它前面有一个提供 HTTPS 的[反向代理](/docs/self-hosting/reverse-proxy/)。请使用运行 Hub 的账户执行这些命令。

1. 创建配置文件，并且只允许该账户读取，因为文件中将包含密码：

   ```bash
   mkdir -p ~/.config/leapmux/hub
   touch ~/.config/leapmux/hub/hub.yaml
   chmod 600 ~/.config/leapmux/hub/hub.yaml
   ```

2. 在编辑器中打开该文件，并添加以下各行。替换其中的密码和数据库主机。如果密码包含特殊字符，请按照 URL 中的形式书写，例如用 `%40` 表示 `@`。

   ```yaml
   listen:
     - "127.0.0.1:4327"
   storage:
     type: postgres
     postgres:
       dsn: "postgres://leapmux:<password>@db.internal:5432/leapmux?sslmode=require"
   ```

3. 创建管理员。如果不使用 `--config`，此命令会在新的 SQLite 数据库中创建账户，而不是在 PostgreSQL 中创建：

   ```bash
   leapmux recover create-admin alice --config ~/.config/leapmux/hub/hub.yaml
   ```

4. 启动 Hub。它无需标志即可读取默认文件：

   ```bash
   leapmux daemon hub start --startup=boot
   ```

Hub 仍会将其密钥文件 `encryption.key` 保存在这台机器的数据目录中。请将其与数据库[一起备份](/docs/self-hosting/upgrade-backup-remove/)。

[生产环境检查清单](/docs/self-hosting/production-checklist/)列出了供团队使用时的其他步骤。如果使用 Docker，请参阅[在容器中运行](/docs/self-hosting/containers/)。

## 示例：低配机器上的 Worker {#example-a-worker-on-a-small-machine}

```yaml
# ~/.config/leapmux/worker/worker.yaml
agent_startup_concurrency: 1
browser_enabled: false
```

重启后，此 Worker 会逐个启动智能体，避免它们同时占满内存。它不会打开浏览器标签页。该文件中没有 Hub 的地址，因为地址由[注册过程](/docs/machines/outbound-worker/)保存。

## 监听地址 {#listen-addresses}

`listen` 是 Hub 监听的地址列表。每一项可以是 TCP 地址，也可以是供同一台机器上的程序使用的本地套接字。

```yaml
listen:
  - "127.0.0.1:4327"
  - "unix:/home/leapmux/hub.sock"
```

| 模式 | 默认地址 | 谁必须登录 |
| --- | --- | --- |
| `hub`、`dev` | `:4327`，即机器的所有网络 | 所有人 |
| `solo` | `127.0.0.1:4327`，即仅限这台电脑 | 设置密码后，所有使用网页浏览器的人 |

- **您的列表会替换默认值。**\ 设置 `listen: ["127.0.0.1:8080"]` 后，Hub 不会监听端口 4327。
- **Hub 始终有一个本地套接字。**\ 如果您的列表中没有本地套接字，LeapMux 会添加其默认套接字。只包含套接字的列表会关闭 TCP。
- **`solo` 的本地套接字无需登录，**\ 但只有运行 LeapMux 的操作系统账户可以使用它。在 `hub` 和 `dev` 中，程序通过本地套接字连接时也必须登录。
- **如果选择其他套接字，**\ `leapmux` 命令无法自行找到它。请传入 `--hub unix:/home/leapmux/hub.sock`。套接字所在的目录必须存在。在 Windows 上，套接字是命名管道：`npipe:<name>`。
- **如果 LeapMux 报告“the default local socket of the Hub … is … bytes”，**\ 说明套接字的路径超出了系统允许的长度。请将变量 `LEAPMUX_RUNTIME_DIR` 设置为路径更短的目录。

如需查看正在使用的地址，请运行 `leapmux admin network status`。

在 `solo` 中，可以在应用中添加地址，且无需重启。请参阅[使用手机或其他电脑](/docs/machines/phone-and-other-devices/)。

## 受信任的反向代理 {#trusted-reverse-proxies}

使用反向代理时，所有连接都来自代理。代理通过标头将用户的真实地址告知 Hub。任何客户端都可以发送这样的标头，因此在您指明信任哪些代理之前，Hub 会忽略该标头。

如果您的代理写入的标头是 `Forwarded`，而不是 `X-Forwarded-For`，请先[选择该标头](#how-the-hub-reads-the-headers)，再添加代理。否则，Hub 会读取由客户端写入的 `X-Forwarded-For`，这样客户端就可以自行指定地址。

在 **Preferences → Administration → Network Access → Trusted reverse proxies** 中添加代理的地址，或使用命令添加：

```bash
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

此后，Hub 会在速率限制和会话列表中使用真实地址。它还能得知用户是通过 HTTPS 访问的，并设置安全 Cookie。此时，登录状态尚未使用安全 Cookie 的所有人都必须重新登录。因此，请按照[反向代理页面中的顺序](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies)先设置公开地址。

列表项可以采用以下形式：

| 形式 | 示例 |
| --- | --- |
| 单个地址 | `192.0.2.10`、`2001:db8::10` |
| 网络 | `192.168.0.0/24`、`2001:db8::/64` |
| 范围 | `192.168.0.1-192.168.0.100`，或简写为 `192.168.0.1-100` |
| 提供方 | `cloudflare`、`cloudfront` |

列表最多包含 32 项，并且任意两项不得重叠。

{{< callout type="warning" >}}
`cloudflare` 和 `cloudfront` 会信任该提供方的所有客户，而不仅仅是您的账户。请只允许来自您自己的 CDN 分配（distribution）的连接访问服务器，或在提供方处启用经过身份验证的回源请求。
{{< /callout >}}

这两个提供方的地址范围内置于 LeapMux 中。LeapMux 不会下载新的地址范围，因此请自行添加缺少的地址。

### Hub 如何读取标头 {#how-the-hub-reads-the-headers}

- Hub 只读取 `trusted_proxy_header` 选定的标头。默认值为 `X-Forwarded-For` 和 `X-Forwarded-Proto`，大多数代理都会写入这两个标头。
- 如果您的代理写入的是 `Forwarded`，请在 **Preferences → Administration → Network Access → Header of the trusted proxies** 中选择它，或运行 `leapmux admin settings set trusted_proxy_header forwarded`。请先完成此操作，再添加代理的地址。您的代理必须覆盖客户端发来的同名标头。否则，客户端可以自行指定地址。
- Hub 从右向左读取地址列表，并采用第一个不受信任的地址。
- 如果标头格式错误，或者您信任其中的所有地址，Hub 就无法得知用户的地址。它绝不会尝试读取另一种标头。

## 选择数据库 {#choose-a-database}

`storage.type` 用于选择 Hub 的数据库。Hub 启动时，LeapMux 会创建和更新数据表。没有任何命令可以将数据从一种类型迁移到另一种类型，因此请在邀请其他人之前做出选择。

| `storage.type` | 适用情况 |
| --- | --- |
| `sqlite`（默认） | 在单台服务器上运行 Hub。SQLite 不需要其他程序。 |
| `postgres` | 需要外部数据库，例如带有托管备份的数据库。这是团队的最佳选择。 |
| `mysql` | 团队已经在运行 MySQL。 |
| `cockroachdb`、`yugabytedb`、`tidb` | 团队已经在运行该数据库。TiDB 需要[更多准备工作](/docs/self-hosting/configuration-reference/#mysql-and-tidb)。 |

[配置参考](/docs/self-hosting/configuration-reference/#storage-backends)说明了每种数据库地址的格式。

{{< callout type="warning" >}}
**每个数据库只能运行一个 Hub。**\ 第二个 Hub 会拒绝启动，使用 PostgreSQL 时也是如此。外部数据库可以提供更好的备份，但不能通过增加第二个 Hub 来承载更多负载。
{{< /callout >}}

[崩溃之后](/docs/self-hosting/services/#after-a-crash)，请等待 30 秒再重新启动 Hub。`solo` 和 `dev` 模式会自行等待。

## 每个用户的限制 {#limits-for-each-user}

`limits` 设置可以保护 Hub，防止单个用户占用过多资源。大多数团队永远不会达到默认上限。

- **`max_connections_per_user`** 为 `32`。Web 应用的每个打开的窗口使用两个连接，与 Worker 的数量无关。因此，默认值足够 16 个窗口使用。正在运行的 `leapmux` 命令和隧道也会计算在内。显示浏览器标签页或电脑标签页的窗口会为视频再打开一个连接。Hub 会单独计算这类连接，上限相同。用户达到某个上限后，Hub 会拒绝该类的下一个连接，并保留已打开的连接。
- **`max_workers_per_user`** 为 `64`。LeapMux 通过 SSH 连接的机器也会计算在内。达到上限的用户无法再添加机器。

以下命令允许 64 个连接。`0` 会关闭相应的限制。

```bash
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

Hub 还会限制慢速连接可以使用的内存。Hub 会自行确定内存量，[慢速连接的内存](/docs/self-hosting/configuration-reference/#memory-for-slow-connections)说明了何时需要更改。

## 相关页面 {#related}

- [配置参考](/docs/self-hosting/configuration-reference/)：所有键、标志和设置。
- [反向代理](/docs/self-hosting/reverse-proxy/)：在 Hub 前面提供 HTTPS，附经过测试的文件。
- [作为服务运行](/docs/self-hosting/services/)：启动、停止和更改后台服务。
- [信任模型](/docs/security/trust-model/)：Hub 能够看到哪些内容。
