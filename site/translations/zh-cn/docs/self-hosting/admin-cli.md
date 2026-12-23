---
title: "管理运行中的 Hub"
description: "LeapMux Hub 管理员使用 leapmux admin 完成的任务：更改设置、创建账户、重置密码、终止访问，以及为脚本颁发令牌。"
type: docs
weight: 11
source_blob: 3ed0e788b9a1e3a7cdcc1988ed019591c998b275
---

本页介绍管理员的常见任务。所有任务都使用 `leapmux admin`，该命令可以从任意电脑管理运行中的 Hub。

应用中可以完成其中一部分任务：**Preferences → Administration** 用于更改 Hub 的设置及其[面向整个 Hub 的应用](/docs/self-hosting/app-authorization/)。管理账户、会话、其他人的 Worker、令牌和登录提供方时，需要使用本页中的命令。

如果 Hub 无法启动，或者没有任何管理员能够登录，请改用[恢复访问权限](/docs/self-hosting/recover/)中的方法。如需在新的 Hub 上创建首个管理员，请参阅[创建首个管理员](/docs/self-hosting/recover/#create-the-first-administrator)。

## 登录 {#sign-in}

在以 Solo 模式运行 LeapMux 的电脑上，请跳过本节。在这样的电脑上运行这些命令无需登录。

{{< callout type="warning" >}}
新的登录会覆盖之前为同一 Hub 保存的登录信息及其权限。如果登录时只请求 `admin:` 权限，其他 `leapmux` 命令将无法继续使用。因此，请按照此处的说明，将管理员的登录信息保存在单独的文件夹中。
{{< /callout >}}

1. 在 LeapMux 之外的 shell 中创建第二个命令，使其拥有独立的设置和登录信息。如需长期保留，将这一行添加到 shell 的启动文件中：

   ```bash
   alias leapmux-admin='LEAPMUX_CONTROL_CONFIG_DIR=~/.leapmux-admin leapmux'
   ```

2. 使用所需的权限登录。网页浏览器会打开，请在其中确认：

   ```bash
   leapmux-admin auth login --hub https://hub.example.com \
     --scope "admin:read admin:settings admin:users admin:workers admin:apps"
   ```

3. 确认结果：

   ```bash
   leapmux-admin admin user list
   ```

   第一条管理命令会再次打开浏览器，因为管理操作需要[权限提升](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)。在其中点击 **Verify**。随后，该命令会输出账户列表。

在没有网页浏览器的电脑上，为步骤 2 的命令添加 `--device-code`。该命令随后会输出一个地址和一个代码，供您在另一台设备的浏览器中使用。

本页其余部分使用 `leapmux admin` 的写法。如果您创建了第二个命令，请改用 `leapmux-admin admin`。

`leapmux admin` 拒绝在 LeapMux 的标签页中运行，以免智能体意外管理 Hub。请勿将管理员的登录信息保存在运行智能体的账户下，因为智能体可以读取该账户的文件。

## 更改设置 {#change-a-setting}

```bash
leapmux admin settings list
leapmux admin settings get smtp
leapmux admin settings set signup_enabled true
```

包含多个字段的设置使用 JSON。`set` 只更改您写出的字段：

```bash
leapmux admin settings set smtp '{"host": "smtp.example.com", "from_address": "leapmux@example.com"}'
```

使用 `set-secret` 提供机密信息。Hub 会将其加密，之后任何命令都不会再次显示它：

```bash
leapmux admin settings set-secret smtp '{"password": "<password>"}'
```

`leapmux admin settings reset <key>` 会恢复默认值。每个命令的输出都会说明更改是立即生效（`hot`），还是在重启后生效（`restart`）。[配置参考](/docs/self-hosting/configuration-reference/)列出了所有键。

## 创建账户 {#create-an-account}

```bash
leapmux admin user create alice --email alice@example.com
```

该命令会要求输入密码。将此密码告知该用户，并要求其在 **Preferences → Account** 中更改密码。

- 如果 Hub 可以发送电子邮件，请在确定该地址正确时添加 `--email-verified`。否则，该用户必须在首次登录时确认地址。
- 如需再创建一个管理员，请添加 `--admin`。

用户也可以不使用此密码，而是通过 GitHub 等[登录提供方](/docs/self-hosting/sign-in-providers/)登录。

## 更改账户 {#change-an-account}

```bash
leapmux admin user get alice
leapmux admin user update alice --display-name "Alice Kim"
leapmux admin user grant-admin alice
leapmux admin user revoke-admin alice
```

Hub 始终至少保留一个管理员，并拒绝移除最后一个管理员。如需移除您自己的管理员权限，请添加 `--force`。

## 重置密码 {#reset-a-password}

{{< callout type="warning" >}}
此操作会使该用户的所有会话和所有应用凭据失效，并删除其所有通行密钥。如果重置的是您自己的密码，您自己也会退出登录。
{{< /callout >}}

```bash
leapmux admin user reset-password alice
```

该命令会要求输入新密码。该用户的 Worker 会保持连接，因为它们使用各自的凭据。

## 终止访问 {#end-access}

| 任务 | 命令 |
| --- | --- |
| 终止一个会话 | `leapmux admin session revoke <session>` |
| 撤销某个用户的所有会话和应用凭据 | `leapmux admin session revoke-user alice` |
| 撤销一个应用凭据或服务令牌 | `leapmux admin api-token revoke <token>` |
| 撤销一个委派令牌，即某个 Worker 上的标签页所使用的凭据 | `leapmux admin delegation-token revoke <token>` |
| 移除一个 Worker | `leapmux admin worker deregister <worker>` |
| 作废一个未使用的注册密钥 | `leapmux admin worker reg-key revoke <key>` |
| 删除一个账户 | `leapmux admin user delete alice` |

使用同一组中的 `list` 命令查找 ID，例如 `leapmux admin session list --user alice`。

`user delete` 还会删除该用户的 workspace，并从 Hub 中移除该用户的所有 Worker。这些机器上的文件会保留。如需删除管理员，请添加 `--force`。

如果设备被盗，请按照[设备被盗后](/docs/security/end-access/#a-device-was-stolen)中的说明操作。

## 为脚本颁发令牌 {#issue-a-token-for-a-script}

脚本（例如 CI 作业）无法通过浏览器登录。管理员可以使用 `leapmux admin api-token issue` 为其颁发令牌。

“通过 CI 运行智能体”中的[创建令牌](/docs/guides/run-in-ci/#1-create-a-token)一节列出了所需命令。更改账户、名称和权限后，这些命令适用于任何脚本。这些命令使用单独的登录信息，因为 `leapmux-admin` 只有 `admin:` 权限，而使用某个登录信息颁发的令牌，其权限不能超出该登录信息本身的权限。

请遵守以下规则：

- **账户：**\ 令牌只能访问其所属账户的 Worker 和 workspace。`ci-bot` 这样的新账户没有 Worker，因此其令牌无法访问任何内容。请先使用该账户注册一个 Worker。
- **有效期：**\ 务必设置 `--ttl`，即以秒为单位的有效期。令牌不会自行续期。更改该账户的密码会使令牌失效。如果不设置 `--ttl`，令牌的有效期等于您自己的登录还能持续的最长时间，且最长不超过 {{< duration absolute-cap >}}。只有在 Solo 模式下，未设置 `--ttl` 的令牌有效期才是 {{< duration access-token >}}，并附带一个用于 [OAuth API](/docs/reference/oauth-api/#refresh-a-token) 的刷新令牌。
- **权限：**\ 只授予脚本所需的权限。[应用授权](/docs/self-hosting/app-authorization/)说明了每项权限。如果不设置 `--scope`，令牌将获得除 `admin:` 权限和 `worker:setup` 之外的所有权限。
- **使用：**\ 脚本通过 `leapmux auth login --hub <url> --with-token` 登录。该命令从标准输入读取令牌。
- **终止：**\ 脚本不得运行 `leapmux auth logout`，因为该命令会在 Hub 上撤销此令牌。
- **管理：**\ 不要在脚本中使用 `leapmux admin` 命令。这些命令需要权限提升，而权限提升必须由人在浏览器中确认。Hub 拒绝所有服务令牌执行其中[六个命令](/docs/security/authentication/#elevation-on-the-command-line)。

如果 Hub 可以发送电子邮件，每次颁发新令牌时，账户所有者都会收到一封邮件。

## 查看 Worker 和网络 {#look-at-workers-and-the-network}

```bash
leapmux admin worker list
leapmux admin network status
```

- `worker list` 显示所有用户的 Worker。状态 `active` 表示 Worker 已注册。`ONLINE` 列显示 Worker 当前是否已连接，`LAST SEEN` 列显示其上次连接的时间。
- `network status` 显示 Hub 监听的每个地址、该地址的来源，以及 Hub 无法打开该地址时的错误。

## 更改人机验证和速率限制 {#change-the-captcha-and-the-rate-limits}

```bash
leapmux admin captcha get
leapmux admin captcha set --provider turnstile --site-key <site-key> --secret <secret>
leapmux admin captcha disable
```

`--provider` 接受 `altcha`（默认值）、`recaptcha_v3` 和 `turnstile`。更改提供方也会启用人机验证。如果省略 `--provider`，`set` 会更改当前提供方的配置，而不会启用人机验证。

```bash
leapmux admin rate-limit list
leapmux admin rate-limit set login_anonymous --max-attempts 5 --window 900
```

`set` 不会启用您已关闭的限制。如需启用，请使用 `leapmux admin rate-limit enable <operation>`。[配置参考](/docs/self-hosting/configuration-reference/)说明了每项限制统计的内容。

## ID 的写法 {#how-to-write-an-id}

- **用户：**\ 用户名、ID，或 ID 开头的至少 4 个字符。`username:<name>` 只按用户名匹配，`id:<id>` 只按 ID 匹配。
- **应用、登录提供方或 API 令牌：**\ ID、ID 开头的至少 4 个字符，或名称。
- **Worker、会话、注册密钥或委派令牌：**\ ID，或 ID 开头的至少 4 个字符。此处不能使用名称。

## 相关页面 {#related}

- [`leapmux admin`](/docs/reference/commands/admin/) 列出了所有命令和标志。
- [恢复访问权限](/docs/self-hosting/recover/)中的命令无需 Hub 处于运行状态。
- [登录与权限提升](/docs/security/authentication/)说明了命令为什么会打开浏览器。
- [管理 Worker](/docs/self-hosting/managing-workers/) 介绍如何通过脚本注册 Worker，以及如何移除 Worker。
