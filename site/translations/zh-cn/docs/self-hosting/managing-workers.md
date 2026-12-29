---
title: "管理 Worker"
description: "通过脚本注册 LeapMux Worker，保护其文件，迁移或移除 Worker，控制其 SSH 连接，并以管理员身份列出所有 Worker。"
type: docs
weight: 7
source_blob: 2e755c7e88789a4cb168115acccdf6bc81e8a9d9
---

本页面向负责运行 Hub 或通过脚本准备机器的人员。本页说明如何通过脚本注册机器、Worker 保存哪些文件、如何迁移或移除 Worker，以及管理员能够看到哪些内容。

Worker 是机器上的 LeapMux 程序，负责在该机器上运行智能体和终端。另有两个页面面向机器的使用者：[添加无法通过 SSH 访问的机器](/docs/machines/outbound-worker/)介绍如何在应用中注册机器，[您的机器（Worker）](/docs/machines/workers/)说明 **Workers** 列表。

以下三点有助于您进行规划：

- **由 Worker 主动连接 Hub。**\ 没有任何程序会连接到 Worker，因此机器无需开放端口。Worker 可以在防火墙后和专用网络中工作。
- **一个 Worker 属于一个账户。**\ 该账户就是使用验证码批准其注册的账户，或创建其注册密钥的账户。其他任何用户都无法使用该 Worker，管理员也不例外。在团队中，每个人注册自己的 Worker。
- **智能体以 Worker 的操作系统账户运行。**\ 它们可以读取和更改该账户能够读取和更改的所有内容。请使用单独的账户：它既不是 `root`，也不能免密码使用 `sudo`。[信任模型](/docs/security/trust-model/#what-an-agent-can-reach)介绍如何检查这一点。

LeapMux Desktop 和 `leapmux up` 自带 Worker，无需注册。

## 通过脚本注册 {#register-from-a-script}

人工注册新机器时，需要在浏览器中批准。脚本则改用注册密钥。机器（此处为 `build-box`）上必须[已安装](/docs/getting-started/installation/) `leapmux` 命令。在您自己的电脑上运行以下命令。请先在该电脑上登录将要使用此 Worker 的账户：

```bash
leapmux worker key create --json | jq -r .data.key \
  | ssh build-box leapmux daemon worker register --hub https://hub.example.com \
      --name build-box --registration-key-stdin
ssh -t build-box leapmux daemon worker start --startup=boot --yes
```

- **第一条命令**会要求您在浏览器中验证身份，除非您最近已经验证过。在无人值守的情况下运行脚本之前，请先运行一次 `leapmux worker key create`，并验证身份。身份验证的有效期为 {{< duration elevation-window >}}，因此，在有效期过后运行的脚本需要您重新验证身份。请参阅[权限提升](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)。
- **密钥**只能使用一次，有效期为 {{< duration registration-key-ttl >}}。`--registration-key-stdin` 从标准输入读取密钥，因此密钥既不会出现在进程列表中，也不会出现在 shell 的历史记录中。没有任何标志可以直接接收密钥本身。
- **最后一条命令**会安装服务并将其启动。`--yes` 用于确认安装服务。在 macOS 和 Linux 上，`sudo` 仍可能要求输入密码，`ssh -t` 使您能够输入密码。
- **如果 `ssh` 在机器上找不到 `leapmux`，**\ 请改用该程序的完整路径。

然后使用 `leapmux worker ping name:build-box` 检查连接。如果第一条命令输出错误，请参阅[注册失败时](/docs/machines/outbound-worker/#when-registration-fails)。

## `--hub` 的地址 {#addresses-for---hub}

| 形式 | 示例 | 用途 |
| --- | --- | --- |
| `https://` 或 `http://` | `https://hub.example.com` | 另一台机器上的 Hub |
| `unix:<path>` | `unix:/run/leapmux/hub.sock` | 同一台 Mac 或 Linux 机器上的 Hub |
| `npipe:<name>` | `npipe:leapmux-hub` | 同一台 Windows 机器上的 Hub |

只有 `register` 接受此标志。日后如需使用其他地址，请[重新注册 Worker](#move-a-worker-to-another-hub)。

## Worker 的文件 {#files-of-a-worker}

Worker 将以下文件保存在其数据目录中，默认为 `~/.local/share/leapmux/worker`：

| 文件 | 内容 | 是否需要保护 | 是否需要备份 |
| --- | --- | --- | --- |
| `credentials.json` | Hub 的地址、Worker 的令牌及其私钥 | 是。持有其副本即可冒充此 Worker。 | 是 |
| `worker.db` | 对话、终端输出、所有工作空间的标题，以及共享记忆，均未加密 | 是。其中可能包含源代码和密码。 | 如需保留历史记录。如果您只有一台机器，该文件也是标题和共享记忆的唯一副本。 |
| `scratch/` | 保留下来的 Scratch 文件夹及其标记文件 | 是。文件夹中可能包含个人文件。 | 与 `worker.db` 和两个标记文件一起备份 |
| `lifecycle/` | 锁 | 请勿更改 | 否 |

将整个 `scratch/` 目录与 `worker.db` 一起备份和还原。保留 Worker 为每个 Scratch 文件夹生成的名称。Worker 根据这个名称在数据库中查找对应的文件夹。它会检查共享文件 `scratch-base-id` 和每个文件夹各自的令牌。令牌保存在对应文件夹的 `.leapmux/scratch-token` 文件中。

例如，使用 `--data-dir /srv/leapmux/worker` 的独立 Worker 会为一个 Scratch 文件夹存储以下文件。在最后一条路径中，Worker 生成的文件夹名称以 `Ab12` 开头。

```text
/srv/leapmux/worker/worker.db
/srv/leapmux/worker/scratch/scratch-base-id
/srv/leapmux/worker/scratch/Ab12Cd34Ef56Gh78Ij90Kl12Mn34Op56Qr78St90Uv12Wx34/.leapmux/scratch-token
```

如果之后初始化 Git，令牌仍会保留在 Scratch 文件夹中。Git 可能会将 `.leapmux/scratch-token` 显示为未跟踪的文件。提交前，先检查已暂存的文件。

状态目录默认为 `~/.local/state/leapmux/worker`，用于存放日志、已保存的服务标志，以及此 Worker 信任的其他 Worker 的密钥。在注册未完成期间，该目录还包含 `pending-registration.json`，其中含有私钥。

如果使用其他数据目录，状态目录则为 `~/.local/state/leapmux/instances/<hash>`。`leapmux daemon worker status` 会输出日志的路径，您可以据此找到该目录。

[升级、备份与移除](/docs/self-hosting/upgrade-backup-remove/)介绍如何进行备份。

## 将 Worker 迁移到其他 Hub {#move-a-worker-to-another-hub}

如需更改 Hub 的地址或为 Worker 更换新密钥，也使用相同的步骤。该 Worker 会成为一个新的 Worker，原有的标签页不会随之迁移。其智能体和 shell 会终止。

在该机器上运行以下命令。第三条命令会输出一个地址。请先打开该地址并[使用验证码批准注册](/docs/machines/outbound-worker/#approve-the-code)，然后再启动 Worker：

```bash
leapmux daemon worker stop
leapmux daemon worker deregister
leapmux daemon worker register --hub https://new-hub.example.com
leapmux daemon worker start
```

如需将共享记忆带到另一个 Hub，请先[将其保存到文件](/docs/workspace/shared-memory/#keep-a-backup)，然后在另一个 Hub 上导入该文件。

`deregister` 必须能够访问旧的 Hub。如果旧的 Hub 已不存在，或者它不识别该 Worker，请删除数据目录中的 `credentials.json`，以代替第二条命令。如果旧的 Hub 仍显示该 Worker，请在旧的 Hub 上也将其移除。

## 移除 Worker {#remove-a-worker}

取消注册 Worker 后，Hub 会终止该 Worker 上运行的所有内容，并立即收回该 Worker 的访问权限。此操作无法撤销。文件 `worker.db` 会保留在机器上，其中包含工作空间标题和[共享记忆](/docs/workspace/shared-memory/)的副本。该机器不会再收到它们的后续更改。

- **在应用中：**\ 在 **Workers** 分区中打开该 Worker 的菜单，然后选择 **Deregister…**。
- **在命令行中**移除您自己的 Worker：运行 `leapmux worker deregister <worker>`。
- **在机器上：**\ 运行 `leapmux daemon worker stop`，然后运行 `leapmux daemon worker deregister`。
- **以管理员身份**移除任意用户的 Worker：运行 `leapmux admin worker deregister <worker>`。

在线的 Worker 会删除其注册信息并退出。离线的 Worker 如果在 7 天内重新连接，会在下一次连接时执行同样的操作。超过该期限后，Hub 不再识别该 Worker，而该 Worker 会[不断尝试连接](/docs/troubleshooting/workers-and-network/#http-401-or-http-403)，直到您将其停止。

如需同时移除后台服务，请在机器上运行 `leapmux daemon worker disable`。

{{< callout type="warning" >}}
如果移除某个账户唯一的机器，该账户会失去工作空间标题和共享记忆。因此，LeapMux 会要求您接受这一后果。在命令行中，请添加 `--remove-only-copy`。
{{< /callout >}}

只要 `worker.db` 仍然存在，就可以恢复这些内容：使用同一账户重新注册同一台机器，该机器会带回自己的副本。如果该机器有尚未发送的更改，应用和命令也会提示。

有两种 Worker 的情况不同：

- **LeapMux 通过 SSH 连接的机器**提供的是 [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove)，而不是 **Deregister…**。
- **LeapMux Desktop 或 `leapmux up` 的 Worker** 在线时没有 **Deregister…**。LeapMux 会自行注册该 Worker。

## 控制 SSH 连接 {#control-ssh-connections}

Worker 可以[通过 SSH](/docs/machines/ssh-hosts/) 连接其他机器。此时，它使用其自身操作系统账户的 SSH 密钥和 SSH 配置。Hub 从不运行 `ssh`，也不存储任何 SSH 密钥或这些机器的列表。

如需在某个 Worker 上禁用此功能，请使用 `--ssh-enabled=false` 启动它，或在其配置文件中写入 `ssh_enabled: false`。

| Worker | 能否连接其他机器 | 能否更改 |
| --- | --- | --- |
| 您注册的 Worker | 能 | 能，使用 `ssh_enabled` |
| `solo` 或 `dev` 的 Worker，以及 LeapMux Desktop 的 Worker | 能 | 不能 |
| LeapMux 通过 SSH 启动的 Worker | 不能 | 不能 |

如需使用其他 SSH 文件，请设置变量 `LEAPMUX_SSH_CONFIG` 和 `LEAPMUX_SSH_KNOWN_HOSTS`。在无法访问互联网的网络中，可以使用 `LEAPMUX_SSH_WORKER_BINARY` 指定由 LeapMux 复制到其他机器的程序。[CLI 参考](/docs/reference/cli-reference/)列出了这些变量。对于后台服务，请将它们写入其[环境文件](/docs/self-hosting/services/)。

## 拒绝您的其他 Worker 发来的命令 {#refuse-your-other-workers}

您的任意一个 Worker 上的智能体和终端，都可以使用您账户中的其他所有 Worker。它们可以在其中读取文件、打开终端和启动智能体。如果必须禁止它们访问某台机器，请在该机器上关闭此功能：

```bash
leapmux daemon worker start --accept-worker-calls=false
```

也可以将 `accept_worker_calls: false` 写入该 Worker 的配置文件；对于 [`solo` 的 Worker](/docs/self-hosting/configuration-reference/#the-worker-of-solo-and-dev)，则写入 `solo.yaml`。

如果是[使用远程 Hub 时由 LeapMux Desktop 在您的电脑上运行的 Worker](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub)，请关闭 **Preferences → Desktop → Let agents on your other machines use this computer**。LeapMux 无需重启即可应用此更改，因此您电脑上的智能体会继续运行。关闭该设置后，LeapMux 会立即终止您的其他 Worker 已打开的隧道和连接。

关闭此选项后，此 Worker 会拒绝其他 Worker 上的智能体或终端向它发送的所有命令，包括隧道请求。如果另一个 Worker 上的浏览器标签页[使用此 Worker 的网络](/docs/workspace/browser/#use-the-network-of-another-machine)，此 Worker 也会拒绝，即使该标签页是您自己打开的。此选项不会阻止以下情况：

- **您自己的使用：**\ 您仍然可以在应用中使用此 Worker，也可以在 LeapMux 之外通过 `leapmux` 命令使用它。
- **使用您自己的登录信息的程序：**\ 此 Worker 无法区分这类程序和您本人。因此，如果某台机器上的智能体不得访问此 Worker，请勿在那台机器上运行 `leapmux auth login`。
- **关闭标签页：**\ 标签页由 Hub 关闭，因此另一个 Worker 上的智能体或终端仍然可以关闭此 Worker 的标签页。该标签页中的智能体或 shell 随即结束。
- **标题和共享记忆：**\ 该机器仍会收到它们，因为账户的每台机器都保存这些内容。因此，另一台机器上的智能体可以保存条目，而这台机器上的智能体会读取并遵循该条目。
- **反方向的访问：**\ 此 Worker 上的智能体仍然可以使用您的其他 Worker。如果也要禁止这种访问，请在那些 Worker 上关闭此选项。

LeapMux 通过 SSH 启动的 Worker 没有此选项。

## Worker 如何保持连接 {#how-a-worker-keeps-its-connection}

Hub 每 10 秒向每个 Worker 发送一次 ping。如果连续两次 ping 没有得到响应，Hub 会关闭连接。如果 30 秒内没有收到 ping，Worker 会关闭连接。

随后，只要 Worker 仍在运行，就会自行重新连接。它在首次尝试前等待 1 秒，每次失败后等待时间加倍，最长 3 分钟。每次等待时间最多可能缩短或延长 20%，以避免大量 Worker 同时连接。在此期间，其智能体会继续工作。

## 查看所有用户的 Worker {#see-the-workers-of-all-users}

管理员可以查看和移除所有 Worker。[以管理员权限登录](/docs/self-hosting/admin-cli/)后，在 LeapMux 之外的 shell 中运行以下命令：

| 命令 | 作用 |
| --- | --- |
| `leapmux admin worker list` | 列出 Worker。添加 `--user alice` 可只列出一个用户的 Worker，添加 `--status all` 可包含已移除的 Worker。 |
| `leapmux admin worker get <worker>` | 显示一个 Worker，也可以是已移除的 Worker。 |
| `leapmux admin worker deregister <worker>` | 移除一个 Worker。 |
| `leapmux admin worker reg-key list` | 列出有效的注册密钥。添加 `--include-expired` 可包含其他密钥。 |
| `leapmux admin worker reg-key revoke <reg-key>` | 使一个密钥失效。 |
| `leapmux admin worker reg-key purge-expired` | 删除已过期和已撤销的密钥。 |

在列表中，状态 `active` 表示 Worker 已注册。`ONLINE` 列显示 Worker 当前是否已连接，`LAST SEEN` 列显示其上次连接的时间。

管理员无法为其他用户创建密钥。每个用户创建自己的密钥。

## 相关页面 {#related}

- [您的机器（Worker）](/docs/machines/workers/)：机器的各种状态、停止与重启，以及密钥发生更改的情况。
- [解决机器与网络问题](/docs/troubleshooting/workers-and-network/)：机器离线的原因。
- [Worker 上的浏览器支持](/docs/self-hosting/worker-browser/)：为使用浏览器标签页准备机器。
- [升级、备份与移除](/docs/self-hosting/upgrade-backup-remove/)：保存 Worker 的文件，以及安装新版本。
