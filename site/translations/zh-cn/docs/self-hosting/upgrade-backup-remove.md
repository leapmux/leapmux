---
title: "升级、备份与移除"
description: "备份和还原 LeapMux Hub 及其 Worker，按正确的顺序安装新版本，退回旧版本，以及彻底移除实例。"
type: docs
weight: 12
source_blob: 26b3275ae658f611a57df798ec4ff713f0c7e036
---

本页介绍如何保存 Hub 的数据、如何安装新版本，以及如何从服务器卸载 LeapMux。对于您自己电脑上的 LeapMux，请参阅安装页面中的[更新](/docs/getting-started/installation/#update)和[卸载](/docs/getting-started/installation/#remove)部分。

示例中的 Hub 作为[服务](/docs/self-hosting/services/)运行，并使用默认目录和 SQLite。请以运行 Hub 的账户登录操作系统，不要以 `root` 身份登录。如果使用 Docker，请参阅[容器部分](#containers)。

如果该账户无法使用 `sudo`（例如按照[在自己的服务器上托管 Hub](/docs/guides/host-a-hub/) 完成部署后），请使用另一个账户运行本页中的每个 `sudo` 命令。还要使用那个账户运行 `sudo reboot`，以代替 `leapmux daemon hub start` 和 `leapmux daemon hub restart`。这样，Hub 会[随服务器一起启动](/docs/self-hosting/services/#everyday-commands)。

## 备份 Hub {#back-up-a-hub}

Hub 的备份包含两个部分，缺少任何一个，另一个就毫无用处：

- **数据库**保存账户、工作空间和设置。
- **`encryption.key`** 是用于解密数据库的密钥。没有它，Hub 无法启动。

可以在 Hub 运行时进行备份。SQLite 的命令行程序可以为正在使用的数据库生成完整副本。请先安装该程序，例如使用 `sudo apt install sqlite3`。

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/hub/hub.db ".backup $HOME/leapmux-backup/hub.db"
cp ~/.local/share/leapmux/hub/encryption.key ~/leapmux-backup/
```

请加密该目录，并将其保存在另一台机器上。任何同时拥有这两个文件的人都可以读取 Hub 加密的所有内容。

{{< callout type="warning" >}}
不要在 Hub 运行时使用 `cp` 复制 `hub.db`。[SQLite 可能仍有更改保存在其他文件中](https://www.sqlite.org/howtocorrupt.html)，因此副本可能已损坏。请使用上面的命令，或先停止 Hub。
{{< /callout >}}

- **PostgreSQL 或 MySQL：**\ 使用数据库自带的工具，例如 `pg_dump` 或 `mysqldump`，并同时复制 `encryption.key`。
- **其他数据目录或 `encryption_key_path`：**\ 使用配置文件中的路径。`leapmux recover db path --config <file>` 会输出 SQLite 数据库的路径。
- **配置文件：**\ 如果有 `~/.config/leapmux/hub/hub.yaml`，也请复制它。
- **`leapmux up` 和 `dev` 模式：**\ 文件位于 `~/.local/share/leapmux/solo/hub/` 和 `~/.local/share/leapmux/dev/hub/` 中。

## 备份 Worker {#back-up-a-worker}

Hub 不保存智能体的对话。这些对话位于每个 Worker 的 `~/.local/share/leapmux/worker/` 中：

| 文件 | 没有备份时 |
| --- | --- |
| `credentials.json` | 您必须[重新注册机器](/docs/machines/outbound-worker/)，并且该机器会成为新的 Worker |
| `worker.db` | 对话、终端输出和已保存的 SSH 主机都会丢失。如果该账户没有其他机器，其工作空间标题和共享记忆也会丢失。 |

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/worker/worker.db ".backup $HOME/leapmux-backup/worker.db"
cp ~/.local/share/leapmux/worker/credentials.json ~/leapmux-backup/
```

请保护好这两个文件。持有 `credentials.json` 即可冒充此 Worker，而 `worker.db` 未加密。您的仓库和智能体的登录信息不包含在此备份中。

在 macOS 上，备份 Worker 时可以跳过 `LeapMux Computer Use.app`。Worker 启动伴随应用时会从 LeapMux Desktop 复制该应用。删除数据目录会移除这个副本，但会保留 [macOS 权限](/docs/workspace/computer-setup/#permissions-for-macos)。

某些 Worker 将这些文件保存在其他目录中：

- **`leapmux up` 和 `dev` 模式：**\ `~/.local/share/leapmux/solo/worker/` 和 `~/.local/share/leapmux/dev/worker/`
- **LeapMux 通过 SSH 连接的机器：**\ 该机器上的 `~/.local/share/leapmux/ssh-worker/hubs/<id>/`

## 还原 Hub {#restore-a-hub}

可以在同一台服务器上还原，也可以在新服务器上还原。在新服务器上，请先[安装 LeapMux 并编写配置文件](/docs/guides/host-a-hub/)。不要创建管理员，也不要启动 Hub。

1. 如果在同一台服务器上还原，先停止 Hub，并移走旧文件。此操作还会移走属于旧数据库的 `hub.db-wal` 和 `hub.db-shm`：

   ```bash
   leapmux daemon hub stop
   mkdir -p ~/hub-before-restore
   mv ~/.local/share/leapmux/hub/hub.db* ~/.local/share/leapmux/hub/encryption.key ~/hub-before-restore/
   ```

2. 将同一份备份中的两个文件复制到数据目录：

   ```bash
   install -d -m 0700 ~/.local/share/leapmux/hub
   install -m 0600 ~/leapmux-backup/hub.db ~/leapmux-backup/encryption.key \
     ~/.local/share/leapmux/hub/
   ```

3. 启动 Hub：

   ```bash
   leapmux daemon hub start --startup=boot
   ```

4. 登录。如果 Hub 的地址与之前相同，其 Worker 会在几分钟内自行重新连接。

Hub 的备份不包含工作空间标题和[共享记忆](/docs/workspace/shared-memory/)。它们保存在 Worker 上。还原后，各个 Worker 会通过 Hub 相互同步到最新状态，无需您执行任何操作。如果在同步之前有两台机器更改了同一个条目，则以较晚的更改为准。在备份之后创建的工作空间会丢失，但其条目仍保留在共享记忆中，您可以在其中移动或删除这些条目。

只复制这些文件，不要复制另一个账户的整个数据目录。`lifecycle/` 目录属于创建它的账户，其他账户无法使用。

- **PostgreSQL 或 MySQL：**\ 使用数据库自带的工具加载转储文件，并还原 `encryption.key`。
- **在备份之后注册的 Worker：**\ 还原后的 Hub 不识别该 Worker，并以 `HTTP 401` 拒绝它。请[移除其旧注册信息，然后重新注册](/docs/troubleshooting/workers-and-network/#http-401-or-http-403)。
- **`another Hub is already running`：**\ 备份创建后还不到 30 秒。请等待，然后重新启动 Hub。

如需还原 Worker，请停止它，移走旧的 `worker.db*` 文件，将 `credentials.json` 和 `worker.db` 复制到其数据目录中，然后启动它。切勿在两台机器上使用同一个 `credentials.json` 运行 Worker。同一账户的另一台机器会将标题和共享记忆更新到最新状态，因此请至少让一台这样的机器保持在线。如果没有其他机器，则以备份中的状态为准。

## 升级 {#upgrade}

{{< callout type="warning" >}}
请先备份 Hub 和 Worker，并保留旧程序。在 LeapMux 处于预发布阶段时，新版本可能会更改数据库的结构，而不对原有数据进行转换。此时，只有依靠旧程序和备份才能退回旧版本。
{{< /callout >}}

LeapMux 不保证不同版本能够协同工作。请先升级 Hub，然后尽快升级其所有 Worker，中间不要长时间停顿。重启 Hub 不会停止您的智能体。重启 Worker 会停止该机器上的智能体和 shell。之后，智能体会重新启动，但因重启而中断的轮次不会继续。

请先在 Hub 所在的服务器上执行以下步骤，然后在每个 Worker 上执行，并将 `hub` 替换为 `worker`：

1. 按照上文的说明进行备份。
2. 保留旧程序的副本：

   ```bash
   cp "$(command -v leapmux)" ~/leapmux-old
   ```

3. 使用与之前相同的方式安装新版本。如果使用安装脚本和目录 `/usr/local/bin`：

   ```bash
   curl -fsSL https://leapmux.dev/install.sh \
     | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
   ```

4. 重启服务。LeapMux 会在启动期间更新其数据库：

   ```bash
   leapmux daemon hub restart
   ```

   如果该账户无法使用 `sudo`，请改为使用另一个账户运行 `sudo reboot`。

5. 对于 Hub，请检查版本。`cli` 是这台机器上的程序，`hub` 是运行中的 Hub：

   ```bash
   leapmux version --hub https://hub.example.com
   ```

然后重新加载已打开的浏览器窗口。在 **Workers** 分区中，版本与 Hub 不同的每台机器都带有标记。

### 程序路径发生更改时 {#when-the-program-has-a-new-path}

服务会记住程序的完整路径。使用安装脚本或 Homebrew 时，该路径保持不变，只需重启即可。如果将新版本解压到另一个目录，路径就会改变。

`start`、`restart` 和 `leapmux up` 会比较已保存的程序与您运行的程序：

- **已保存的程序不再存在：**\ LeapMux 会说明这一情况，显示更改后的服务，并向您确认。输入 `y`。此后，服务会运行您执行此命令时使用的程序。登录时或开机时的启动无法完成此更改，因此请在升级后立即运行 `restart`。
- **已保存的程序仍然存在：**\ 服务会继续使用该程序，因此测试版本绝不会接管您的服务。LeapMux 会输出两个路径，以及用于切换的命令。

如需切换，请停止服务，然后使用新程序运行 `enable` 和 `start`。例如，新版本位于 `/opt/leapmux-new` 时：

```bash
leapmux daemon hub stop
/opt/leapmux-new/leapmux daemon hub enable
/opt/leapmux-new/leapmux daemon hub start
```

### 其他机器 {#other-machines}

- **通过 SSH 连接的机器：**\ 在 **Workers** 分区中打开该机器的菜单。请参阅[您的机器（Worker）](/docs/machines/workers/)。
- **LeapMux Desktop：**\ 安装新版本的应用。请参阅[安装 LeapMux](/docs/getting-started/installation/)。

## 退回旧版本 {#go-back-to-the-old-version}

如果新版本无法正常工作，请换回旧程序并还原备份：

1. 使用 `leapmux daemon hub stop` 停止服务。
2. 恢复旧程序：

   ```bash
   sudo install -m 0755 ~/leapmux-old /usr/local/bin/leapmux
   ```

   如果使用的不是 Hub 的账户，请使用副本的完整路径，例如 `/home/leapmux/leapmux-old`。

3. [还原备份](#restore-a-hub)，因为旧程序在使用已由较新版本更改的数据库时可能会失败。您会丢失备份之后的所有更改。

不要指望能够重新下载旧版本：只有最新的三个预发布版可供下载。

## 容器 {#containers}

使用新版本需要新的容器。重启（包括从应用中重启）会继续使用旧镜像。以下名称与[在容器中运行](/docs/self-hosting/containers/)中的名称相同。

备份 Hub。Docker 可以从已停止的容器中复制文件。对于 Worker，请将路径和名称中的 `hub` 替换为 `worker`：

```bash
docker stop leapmux-hub
docker cp leapmux-hub:/home/leapmux/.local/share/leapmux/hub ./hub-backup
docker start leapmux-hub
```

使用同一个数据卷进行升级：

```bash
docker tag {{< container-image >}} leapmux-old
docker pull {{< container-image >}}
docker stop leapmux-hub
docker rm leapmux-hub
```

第一条命令以 `leapmux-old` 为名保留旧镜像，以便您退回到该镜像。

然后使用相同的选项再次运行 Hub 的 `docker run` 命令。使用 Compose 时，请改为运行 `docker compose pull` 和 `docker compose up -d`。对于[自定义镜像](/docs/self-hosting/containers/#add-a-coding-agent)，请运行 `docker build --pull -t my-leapmux .`，以代替 `docker pull`。

如需还原，请将两个文件复制到新的数据卷中，此处为 `leapmux-restored`。然后使用此数据卷启动 Hub：

```bash
docker run --rm --user root \
  -v leapmux-restored:/home/leapmux -v "$PWD/hub-backup:/backup:ro" \
  {{< container-image >}} sh -c '
    install -d -o 1000 -g 1000 -m 0700 /home/leapmux/.local/share/leapmux/hub
    install -o 1000 -g 1000 -m 0600 /backup/hub.db /backup/encryption.key \
      /home/leapmux/.local/share/leapmux/hub/'
```

## 从服务器卸载 LeapMux {#remove-leapmux-from-a-server}

{{< callout type="warning" >}}
步骤 4 会删除此实例的账户、工作空间、密钥和对话。如果没有备份，此操作无法撤销。
{{< /callout >}}

1. 记下 `Full log:` 之后的路径。步骤 4 需要使用该路径：

   ```bash
   leapmux daemon hub status
   ```

2. 停止 LeapMux：

   ```bash
   leapmux daemon hub stop
   ```

   对于 Worker，请将每个命令中的 `hub` 替换为 `worker`。停止后，还要使用 `leapmux daemon worker deregister` 将其从 Hub 中移除。

3. 移除服务：

   ```bash
   leapmux daemon hub disable
   ```

   对于开机时启动的服务，此步骤需要 `sudo`。如果该账户没有此权限，请先使用另一个账户运行 `sudo usermod -aG sudo leapmux`。然后以 Hub 的账户重新登录操作系统，因为已有的登录会保留其旧权限。

4. 删除数据目录和状态目录。默认情况下，它们是 `~/.local/share/leapmux/<mode>` 和 `~/.local/state/leapmux/<mode>`。如果您选择了其他数据目录，状态目录则是步骤 1 所得路径中 `logs/` 的上一级目录。
5. 如果没有其他实例使用以下内容，请删除 `~/.config/leapmux` 中的配置文件、`~/.cache/leapmux` 中的下载内容，以及程序：`sudo rm -f /usr/local/bin/leapmux /usr/local/bin/lmx /usr/local/bin/leapmux-computer-use`。

对于容器，请运行 `docker rm -f leapmux-hub`，然后运行 `docker volume rm leapmux-hub` 以删除数据。

## 相关页面 {#related}

- [加密与数据](/docs/security/encryption-and-data/)：每个文件的内容，以及如何更改密钥。
- [解决服务与容器问题](/docs/troubleshooting/services-and-containers/)：升级后 LeapMux 无法启动。
- [恢复访问权限](/docs/self-hosting/recover/)：无人能够登录。
