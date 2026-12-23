---
title: "恢复访问权限"
description: "使用 leapmux recover 创建 LeapMux Hub 的首个管理员，在无人能登录时重置密码，以及修复密钥或数据库。"
type: docs
weight: 13
source_blob: b38231b9c49830d7675716970d54c93ff7bad08c
---

`leapmux recover` 无需登录即可修复 Hub。请使用它创建首个管理员，或在没有任何管理员能够登录时使用它。如果 Hub 正在运行且有管理员能够登录，请改用 [`leapmux admin`](/docs/self-hosting/admin-cli/)。

这些命令会直接打开数据库和密钥文件。请在 Hub 所在的主机上，以运行 Hub 的操作系统账户执行这些命令。任何能够使用该账户的人都可以控制 Hub，因此请限制对该账户的访问。

## 选择 Hub {#select-the-hub}

每个命令都必须找到正确的数据库。这取决于 Hub 的运行方式：

| Hub | 为每个命令添加 |
| --- | --- |
| 使用默认数据目录和默认数据库 SQLite 的 `leapmux daemon hub` | 无需添加 |
| 使用配置文件的 `leapmux daemon hub`，且该文件设置了 `data_dir`、`storage` 或 `encryption_key_path` | `--config <file>` |
| 使用自定义 `--data-dir` 的 `leapmux daemon hub` | 相同的 `--data-dir` |
| `leapmux up`，或 Solo 模式下的 LeapMux Desktop | `--data-dir ~/.local/share/leapmux/solo/hub` |
| `leapmux daemon dev` | `--data-dir ~/.local/share/leapmux/dev/hub` |

- **不使用 `--config` 时，**\ 命令会打开数据目录中的 `hub.db` 和 `encryption.key`。如果默认配置文件（例如 `~/.config/leapmux/hub/hub.yaml`）或 `LEAPMUX_HUB_` 变量指定了其他数据库、密钥文件或数据目录，命令会停止。消息中会给出应改用的完整命令。如果配置文件只设置了 `listen` 等其他选项，则不会导致任何命令停止。
- **使用 `--config` 时，**\ 命令会像 Hub 一样读取该文件和 `LEAPMUX_HUB_` 变量。这是访问使用 PostgreSQL、MySQL 或其他数据库服务器的 Hub 的唯一方式。对于 Solo 模式和 dev 模式，还要添加 `--data-dir`，因为 Hub 的文件位于 `hub/` 中。

命令无法得知位于其他位置的配置文件，也无法得知您传给 `leapmux daemon hub start` 的存储标志。请通过 `--config` 指定该文件，或先将这些标志写入配置文件。

{{< callout type="warning" >}}
在 Solo 模式和 dev 模式下，Hub 将其文件保存在数据目录中的 `hub/` 目录下。

其上一级目录（不带 `/hub`）是错误的位置。如果指定该目录，命令会停止，并在消息中给出应改用的完整命令。
{{< /callout >}}

## 创建首个管理员 {#create-the-first-administrator}

请在其他人能够访问新的 Hub 之前执行此操作。否则，第一个打开 Hub 的人会成为管理员。

```bash
leapmux recover create-admin alice
```

该命令会要求输入密码，并输出 `Created administrator "alice"`，同时注明保存该账户的是哪个数据库。它在 Hub 首次启动之前可用，在 Hub 运行期间也可用。然后在浏览器中使用此账户登录。

- 在脚本中，请使用 `--password-stdin` 通过标准输入提供密码。通过 `--password` 提供的密码对该机器的其他用户可见。
- 如果已存在管理员，该命令会拒绝运行。请使用 [`leapmux admin user create`](/docs/self-hosting/admin-cli/#create-an-account) 创建其他账户。

## 重置密码 {#reset-a-password}

{{< callout type="warning" >}}
此操作会删除该账户的所有通行密钥，终止其所有会话，并使其所有应用凭据失效。
{{< /callout >}}

```bash
leapmux recover reset-password alice
```

该命令会要求输入新密码。无需停止 Hub。运行中的 Hub 会在几秒钟内终止旧会话。

Solo 模式的账户名为 `solo`：

```bash
leapmux recover reset-password solo --data-dir ~/.local/share/leapmux/solo/hub
```

## 所有命令 {#all-commands}

| 命令 | Hub 能否保持运行 | 作用 |
| --- | --- | --- |
| `create-admin <username>` | 能 | 创建首个管理员。 |
| `reset-password <user>` | 能 | 设置新密码，并终止该账户的所有访问。 |
| `encryption-key rotate` | 能。请在执行命令后重启 Hub。 | 向 `encryption.key` 添加新的密钥版本。 |
| `encryption-key reencrypt` | 能，但只能在 `rotate` 之后的那次重启完成后执行 | 将所有数据迁移到最新的密钥版本。 |
| `encryption-key remove <version>` | 能。请在执行命令后重启 Hub。 | 移除不再保护任何数据的旧密钥版本。 |
| `encryption-key rotate-pepper --yes` | 能。从下次重启开始生效。 | 使 Hub 上的所有凭据失效。 |
| `db path` | 能 | 输出 SQLite 文件的路径。即使 Hub 使用其他数据库，也会输出此路径。 |
| `db version` | 能 | 输出数据库架构的当前版本和最新版本。 |
| `db migrate` | 请先停止 Hub | 将架构更新到最新版本。Hub 每次启动时都会自行执行此操作，因此很少需要使用此命令。 |

[轮换加密密钥](/docs/security/encryption-and-data/#rotate-the-encryption-key)和[一次性使所有凭据失效](/docs/security/encryption-and-data/#end-every-credential-at-once)提供了密钥命令的完整步骤。[`leapmux recover`](/docs/reference/commands/recover/) 列出了所有标志。

{{< callout type="warning" >}}
如果在 `leapmux recover db migrate --to <version>` 中指定旧版本，数据库架构会回退到该版本，并可能删除数据。`--to 0` 会删除所有表。除非添加 `--yes`，否则该命令会拒绝执行这两种操作。请先进行[备份](/docs/self-hosting/upgrade-backup-remove/)。
{{< /callout >}}

## 如果出现问题 {#if-something-goes-wrong}

- **`... selects the ..., but this command would use the ...`：**\ Hub 与此命令使用的不是同一个数据库。请运行提示中显示的命令。
- **`encryption key file ... is missing, but the database already contains encrypted data`：**\ `create-admin` 绝不会为现有数据库创建新密钥。请[还原密钥文件](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore)。
- **`no encryption key file at ...`：**\ 命令查找的目录有误，或者 Hub 从未启动过。请对照[选择 Hub](#select-the-hub) 检查目录。
- **`verify keyring`：**\ 密钥文件不属于此数据库。请参阅[还原备份后，Hub 无法启动](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore)。
- **`an administrator already exists`：**\ 请为该管理员使用 `reset-password`。

## 相关页面 {#related}

- [管理运行中的 Hub](/docs/self-hosting/admin-cli/) 介绍日常任务。
- [加密与数据](/docs/security/encryption-and-data/)介绍密钥文件。
- [解决登录与数据问题](/docs/troubleshooting/auth-and-data/)有助于解决登录失败的问题。
