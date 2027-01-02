---
title: "加密与数据"
description: "LeapMux 在 Hub、Worker 和浏览器中存储哪些数据、加密其中的哪些内容，以及如何保护密钥文件和轮换密钥。"
type: docs
weight: 4
source_blob: 7fc4881b03a9e63333c25204230eb345c296287b
---

本页列出 LeapMux 存储在磁盘上的数据，说明各部分的保护方式，并介绍如何更改 Hub 的密钥。有关经由 Hub 传输的数据，请参阅[信任模型](/docs/security/trust-model/)。

## 数据的存储位置 {#where-data-is-stored}

### 在 Hub 上 {#on-the-hub}

Hub 将数据存储在一个数据库中。默认情况下，该数据库是其数据目录中的 `hub.db` 文件。Hub 会加密其中的一部分数据。密钥保存在单独的文件 `encryption.key` 中。因此，如果有人只复制了数据库，加密可以起到保护作用。如果有人复制了整个数据目录，加密则起不到保护作用。

**使用 `encryption.key` 加密：**

- 密码哈希、通行密钥的公钥，以及账户偏好设置
- 每个会话的 IP 地址和浏览器
- 布局更改的历史记录
- 登录提供方及其客户端密钥，以及已注册的应用
- 应用凭据的名称和权限
- Hub 的所有设置

Hub 先使用 Argon2id 对密码进行哈希处理，然后再加密得到的哈希。

**由您的机器加密，**\ 因此 Hub 无法解密，即使使用 `encryption.key` 也不行。Hub 会在 {{< duration account-store-retention >}}后删除这些数据，[但有一种例外情况](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)：

- 工作空间标题或[共享记忆](/docs/workspace/shared-memory/)的每项更改，直到您的每台机器都已收到
- 供正在等待副本的机器使用的完整副本，包含所有标题、所有条目，以及它们以前的版本

有关这种加密的限制，请参阅 [LeapMux 如何保护工作空间标题](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)。

**仅以摘要形式存储，**\ 因此任何人都无法从中还原机密信息。该摘要是使用 `encryption.key` 中的 pepper（附加在哈希计算中的机密值）计算的 HMAC-SHA256：

- 会话机密信息、应用凭据、委派令牌和授权码
- Worker 凭据和注册密钥
- Confidential 应用的客户端密钥

**不加密，**\ 因为 Hub 需要搜索、排序或检查这些值：

- 用户名、显示名称、电子邮件地址，以及在已关联登录提供方处的身份标识
- ID、时间、计数器，以及 Worker 的公钥
- 当前布局：每个标签页的类型、Worker 和位置，文件标签页和 artifact 标签页的视图，以及 tile 和窗口的大小
- 每个标题以及共享记忆中每个对象的 ID 和版本号。这些数据的保留没有时间限制，对象删除后也会保留。

设备代码、新 Worker 的验证码和未完成的登录仅存在于内存中，Hub 重启后即失效。

有两种只能使用一次的机密信息，其摘要是不使用 pepper 的 SHA-256 摘要：账户恢复链接，以及 Worker 已经使用过的注册密钥。两者都是很长的随机值。

### 在 Worker 上 {#on-a-worker}

| 数据 | 文件 | 保护方式 |
| --- | --- | --- |
| 对话、侧边聊天（包括您选中的文本和每个回答背后的步骤）、终端输出、artifact、worktree 记录、用量、SSH 机器列表、您**所有**工作空间的标题，以及完整的共享记忆 | 数据目录中的 `worker.db` | 未加密。只有 Worker 的账户可以读取该文件（权限 `0600`）。 |
| Worker 的密钥及其 Hub 凭据 | 数据目录中的 `credentials.json` | 未加密，权限 `0600`。请将其视同密码。 |
| 注册尚未完成时的上述机密信息 | 状态目录中的 `pending-registration.json` | 未加密，权限 `0600`。注册完成后，或 Hub 拒绝注册时，LeapMux 会删除该文件。 |

Worker 会在最后一次提问的 30 天后删除[侧边聊天](/docs/agents/side-chats/#find-a-side-chat-again)。

对话、侧边聊天和终端输出可能包含源代码和密码。请在每个 Worker 上启用操作系统的磁盘加密功能。每个 Worker 还保存您整个账户的工作空间标题和共享记忆，具体请参阅[记忆与标题的存储位置](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)。

如果 LeapMux 通过 SSH 在某台机器上启动了 Worker，该机器会将相同的文件存储在 `~/.local/share/leapmux/ssh-worker/` 下。SSH 机器列表包含地址、选项和密钥文件的路径，但绝不包含私钥、密码短语或密码。

### 在您的电脑上 {#on-your-computer}

| 数据 | 位置 | 保护方式 |
| --- | --- | --- |
| `leapmux` 命令的登录信息 | [该命令的状态目录](/docs/reference/cli-reference/)中，每个 Hub 一个文件 | 未加密，权限 `0600`。请将其视同密码。 |
| 您选择在 LeapMux Desktop 中保存的 SSH 密码和密码短语 | 操作系统的密码存储区：macOS 钥匙串（Keychain）、Windows 凭据管理器（Credential Manager），或 Linux 上的 Secret Service | 由操作系统保护。如果没有此类密码存储区，LeapMux 不会保存任何内容。 |
| `leapmux` 命令不通过 Hub 使用的 SSH 机器 | [该命令的配置目录](/docs/reference/cli-reference/)中的 `ssh-hosts.json` | 未加密，权限 `0600`。其中不包含密钥和密码。 |
| LeapMux Desktop 的设置，以及已保存的 SSH 密码的索引 | 两个权限为 `0600` 的 JSON 文件 | 未加密。其中不包含密码，也不包含 SSH 认证提示的文本。 |
| [LeapMux Desktop 的日志文件](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is) | [状态目录](/docs/reference/cli-reference/#files-and-directories)中的 `desktop/logs` 文件夹 | 未加密，权限 `0600`。LeapMux 不会在其中写入密码、令牌或聊天文本。 |

### 在浏览器中 {#in-the-browser}

您的网页浏览器和 LeapMux Desktop 会保留一些数据，以便快速打开应用。这些数据未加密。每个账户的数据彼此独立。

| 数据 | 未使用时的保留时长 |
| --- | --- |
| 您查看过的消息和代码 | 7 天，或直到您的会话结束或有其他账户登录 |
| 您编写但未发送的消息 | 7 天 |
| 标签页和工作空间的标题、工作空间所用的仓库、已关闭的标签页、新标签页的草稿、Worker 名称、您打开过的文件夹，以及用量数据 | 30 天 |
| 您的 Worker 的密钥，以及此浏览器的设置 | 1 年 |

当您的会话结束或有其他账户登录时，LeapMux 会删除您查看过的消息和代码。其他条目会一直保留到期满。只有在 LeapMux 处于打开状态时，它才能删除数据。因此，如果您不再使用某个浏览器打开 LeapMux，其中的所有数据都会保留更长时间。

### 退出登录时删除数据 {#delete-the-data-when-you-log-out}

选择 **Log Out…** 时，LeapMux 会询问如何处理仍然保留的数据。离开共用的电脑之前，请选中 **Also delete this data from this browser**。在 LeapMux Desktop 中，该复选框为 **Also delete this data from this app**。

- **LeapMux 删除的内容：**\ 上表中属于您账户的所有条目，最后一行除外。未发送的消息删除后无法找回。
- **保留的内容：**\ 您的 Worker 的密钥（因为它们会保护您的下一次连接），以及此浏览器的设置。如果您固定了某个 checkout 或取消了固定，而 Hub 尚未确认该操作，这项更改也会保留。其他账户和其他 Hub 的数据保持不变。
- **浏览器中的其他标签页：**\ 在此浏览器中，登录了同一账户的所有其他标签页也会退出登录，并删除各自的数据。
- **删除失败时：**\ LeapMux 仍会让您退出登录，并显示一条消息，说明数据仍然存在。

如果选中 **Don't ask again**，LeapMux 会将您的选择应用于此设备上以后的每次退出登录。如需更改，请打开 **Preferences → Advanced → When you log out**。

只有当您主动退出登录时，LeapMux 才会询问。如果会话过期，或者您从另一台设备结束了会话，则只会删除您查看过的消息和代码。

如需将您的 Worker 的密钥和此浏览器的设置也一并删除，请在浏览器中清除 Hub 的网站数据。对于 LeapMux Desktop，请删除其窗口用于保存数据的文件夹。这些文件夹的列表请参阅[卸载](/docs/getting-started/installation/#remove)。

## Hub 的密钥文件 {#the-key-file-of-the-hub}

`encryption.key` 是一个文本文件，包含两类机密信息：

- **加密密钥：**\ 每个密钥都有版本号。Hub 使用最高版本加密新数据，并保留较旧的版本以读取旧数据。
- **Pepper：**\ 用于计算所有凭据摘要的一项机密信息。

```text
1:<key 1, in Base64>
2:<key 2, in Base64>
# HMAC pepper for Hub credential digests (regenerate via: leapmux recover encryption-key rotate-pepper)
pepper:<pepper, in Base64>
```

Hub 在首次启动时会在其数据目录中创建该文件，权限为 `0600`。在 Solo 模式和 dev 模式下，该位置是数据目录中的 `hub/` 目录。如需将该文件存储在其他位置，请在配置文件中设置 `encryption_key_path`。环境变量 `LEAPMUX_HUB_ENCRYPTION_KEY_PATH` 以及 `leapmux daemon hub` 的 `--encryption-key-path` 标志具有相同的作用。建议使用配置文件：[恢复命令](/docs/self-hosting/recover/)会读取配置文件，而这些命令没有该标志。

{{< callout type="warning" >}}
任何同时持有 `encryption.key` 和数据库的人，都能读取 Hub 加密的所有内容。一旦丢失 `encryption.key`，这些数据就会永久丢失。请将两者的副本一起存放在安全的位置。相关命令请参阅[升级、备份与移除](/docs/self-hosting/upgrade-backup-remove/)。
{{< /callout >}}

LeapMux 使用 XChaCha20-Poly1305 进行加密。每个加密值都与其所在的表、列和行绑定，因此任何人将其移动到数据库中的其他位置都会被检测到。

## 轮换加密密钥 {#rotate-the-encryption-key}

如果您的安全规定要求轮换密钥，或者能够读取该文件的人员离开，请轮换密钥。用户只会注意到两次短暂的重启：会话、Worker 和凭据会继续有效。旧密钥仍然可以读取轮换之前的每一份数据库副本。

请在 Hub 主机上，以运行 Hub 的账户执行以下命令。[选择 Hub](/docs/self-hosting/recover/#select-the-hub) 说明了是否必须为每个 `leapmux recover` 命令添加 `--config` 或 `--data-dir`。在 Solo 模式下，始终需要添加 `--data-dir`，并使用 `leapmux daemon solo restart` 重启，或者退出 LeapMux Desktop 后重新打开。

{{% steps %}}

### 生成新的活动密钥版本 {#generate-a-new-active-key-version}

```bash
leapmux recover encryption-key rotate
```

该命令会输出新的版本号，例如 `Added encryption key version 2.`。

### 重启 Hub {#restart-the-hub}

```bash
leapmux daemon hub restart
```

Hub 仅在启动时读取密钥文件。请勿跳过此步骤。如果先执行下一步，运行中的 Hub 将无法读取下一步写入的数据，并且在您重启 Hub 之前，请求会失败。

### 重新加密现有的持久化数据 {#re-encrypt-existing-persistent-rows}

```bash
leapmux recover encryption-key reencrypt
```

该命令会将所有数据从旧版本迁移到新版本。如果命令中途停止，请再次运行，它会继续处理剩余的数据。

### 移除已停用的密钥版本（可选） {#remove-the-retired-key-version-optional}

```bash
leapmux recover encryption-key remove 1
leapmux daemon hub restart
```

如果某个版本仍在保护数据，该命令会拒绝移除它。较旧的备份仍然需要旧密钥，因此请将该备份的 `encryption.key` 与其数据库保存在一起。

{{% /steps %}}

## 一次性使所有凭据失效 {#end-every-credential-at-once}

如果有人可能复制了 `encryption.key` 或数据库，请轮换 pepper。所有摘要都会失效，因此所有凭据也会失效。

{{< callout type="warning" >}}
此操作无法撤销。重启后，所有浏览器都会退出登录，所有 Worker 都会被拒绝，所有应用凭据、委派令牌、应用的客户端密钥和注册密钥都会失效。
{{< /callout >}}

```bash
leapmux recover encryption-key rotate-pepper --yes
leapmux daemon hub restart
```

然后恢复所有访问：

1. 在浏览器中重新登录，再运行 `leapmux auth login` 重新登录，并通知用户执行相同的操作。密码和通行密钥仍然有效。
2. 重新注册每个 Worker。使用 `leapmux admin worker deregister <worker>` 移除其旧条目，并停止该 Worker。如果某个账户只有这一台机器，请添加 `--remove-only-copy`。该账户的工作空间标题和共享记忆会随该机器一起恢复，因此请保留其 `worker.db`。删除该机器上的 `credentials.json`，然后[重新注册](/docs/machines/outbound-worker/)。该 Worker 会获得新的 ID。Solo 模式和 LeapMux Desktop 的 Worker 会自动完成此操作。
3. 使用 [`leapmux admin api-token issue`](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script) 为您的脚本颁发新令牌。
4. 重新注册每个 Confidential 应用，因为其客户端密钥已失效。

如果有人可能复制了密钥文件，还应[轮换加密密钥](#rotate-the-encryption-key)。新的 pepper 不会改变旧加密密钥能够读取的内容。

## 如果丢失了密钥文件 {#if-you-lost-the-key-file}

如果数据库中已有加密数据，则在密钥缺失或错误时，Hub 绝不会启动，也绝不会为此类数据库创建新的密钥文件。有关相应的消息和处理方法，请参阅[解决登录与数据问题](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore)。

- **如果有备份：**\ 从同一份备份中还原 `encryption.key` 和数据库。
- **如果没有密钥的副本：**\ 加密的数据已经丢失。将旧数据库移走，使用空数据库启动 Hub，重新创建账户，并重新注册每个 Worker。

## 相关页面 {#related}

- [升级、备份与移除](/docs/self-hosting/upgrade-backup-remove/)：提供用于备份和还原的命令。
- [恢复访问权限](/docs/self-hosting/recover/)：列出每个离线命令，以及命令查找 Hub 的方式。
- [撤销访问权限](/docs/security/end-access/)：介绍如何使单个凭据失效，而不是使所有凭据失效。
