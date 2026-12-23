---
title: "解决服务与容器问题"
description: "解决 LeapMux 服务或容器无法启动、电脑重启后没有恢复运行，或无法访问的问题。找到对应的消息，然后按照步骤操作。"
type: docs
weight: 5
source_blob: bcd27c3ccf72c29341fe37c16e760c29428b1f55
---

如果 LeapMux 作为后台服务或在容器中运行，并且无法启动、无法停止或无法访问，请参阅本页。对于电脑上的应用，请参阅[解决 LeapMux Desktop 问题](/docs/troubleshooting/desktop-app/)。

## 首先查看原因 {#read-the-reason-first}

请在运行该服务的机器上，以运行 LeapMux 的账户执行以下命令。对于其他[模式](/docs/self-hosting/run-modes/)，请将 `hub` 替换为 `solo`、`worker` 或 `dev`：

```bash
leapmux daemon hub status
```

发生故障后，第一行为 `Hub: Failed`，`Reason:` 会显示消息。请在下文中查找该消息。如果您启动 LeapMux 时使用了 `--config` 或 `--data-dir`，请在此处添加相同的选项。否则，该命令查看的是另一个实例。

对于容器，请查看其日志：

```bash
docker logs <container>
```

## 服务无法启动 {#a-service-does-not-start}

### “Startup wait expired” {#startup-wait-expired}

LeapMux 未能在 1 分钟内就绪。它可能仍在继续启动，例如正在更新大型数据库。

1. 重复运行 `leapmux daemon hub status`，直到它显示 `ready` 或失败信息。
2. 如果该机器一直这么慢，下次请等待更长时间：`leapmux daemon hub start --timeout 5m`。

### “login startup requires an active desktop session”或“Failed to connect to bus” {#login-startup-requires-an-active-desktop-session-or-failed-to-connect-to-bus}

您在 Linux 机器上选择了登录时启动，但您的账户在该机器上没有图形桌面会话。通过 SSH 登录不算桌面会话。请使用开机时启动，这样即使没有人登录，LeapMux 也会运行：

```bash
leapmux daemon hub start --startup=boot
```

如果该账户有桌面会话，则在通过 `sudo` 或 `su` 进入的 shell 中会看到“Failed to connect to bus”。请直接登录该账户，例如使用 `ssh`，然后再次运行该命令。

### “noninteractive setup requires”或“interactive prompts are disabled” {#noninteractive-setup-requires-or-interactive-prompts-are-disabled}

首次启动时会提出两个问题。脚本、CI 任务或编程智能体无法回答这些问题。请在命令中直接给出答案：

```bash
leapmux daemon worker start --startup=boot --yes
```

在 macOS 和 Linux 上，开机时启动还需要 `sudo`。只有当 `sudo` 不要求输入密码时，脚本才能使用它。请勿允许 Worker 的账户免密码使用 `sudo`，因为这样一来，每个智能体都能成为 `root`。请使用 `ssh -t` 运行该命令，并输入密码。

### “address already in use” {#address-already-in-use}

另一个程序正在使用端口 4327。这通常是已在运行的 LeapMux。

1. 查找该程序：
   - macOS 和 Linux：`sudo lsof -nP -iTCP:4327 -sTCP:LISTEN`
   - Windows：`netstat -ano | findstr 4327`
2. 如果是以其他模式运行的 LeapMux，请停止您不需要的那一个，例如使用 `leapmux down`。其服务会在下次登录电脑或开机时再次启动。如需避免这种情况，还需运行 `leapmux daemon solo disable`。
3. 如果两个程序都需要，请在[配置文件](/docs/self-hosting/configuration/)中为 LeapMux 指定另一个端口。请保留端口前面的地址。如果没有该地址，LeapMux 会在所有网络上监听：

   ```yaml
   listen:
     - "127.0.0.1:4400"
   ```

4. 重新启动 LeapMux。如果有反向代理指向该 Hub，请同时更改反向代理中的端口。

在 Docker 中，只需更改主机的端口：`-p 127.0.0.1:4400:4327`。

### “another Hub is already running” {#another-hub-is-already-running}

该数据库同一时间只允许一个 Hub 使用。崩溃或断电后，数据库仍会认为旧的 Hub 正在运行，最长持续 30 秒。

1. 等待 30 秒，然后重新启动 Hub。
2. 如果再次出现该消息，则说明有另一个 Hub 正在使用同一数据库。请找到该 Hub 并将其停止。

### “the data directory is in use by another instance” {#the-data-directory-is-in-use-by-another-instance}

LeapMux 已在运行，并且正在使用这些文件。在您自己的电脑上，Solo 模式下的 LeapMux Desktop 与 `leapmux up` 使用相同的文件。运行 `leapmux up` 之前，请先退出该应用。相反的情况请参阅[解决 LeapMux Desktop 问题](/docs/troubleshooting/desktop-app/)。

### “the data directory … belongs to …” {#the-data-directory--belongs-to-}

每个数据目录都属于一种模式和一个操作系统账户。出现该消息的原因是以下情况之一：

- **您使用了其他账户，**\ 例如通过 `sudo` 使用了 `root`。请以创建该目录的账户运行命令。
- **您使用了其他模式，**\ 例如将 `solo` 的目录用于 `hub`。请使用 `--data-dir` 为每种模式指定单独的目录。
- **您只移动了目录的一部分。**\ 对于 `solo` 和 `dev`，请将 `hub/` 和 `worker/` 一起保留在它们的父目录中。

您可以[将完整的目录移动](/docs/self-hosting/services/#move-the-data-directory)到其他路径。如需以其他账户使用这些数据，请[还原备份](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub)。

### “The program of the service … does not exist any more”或“The service runs …, not …” {#the-program-of-the-service--does-not-exist-any-more-or-the-service-runs--not-}

服务会记住其程序的完整路径，而您现在运行的是另一个程序，这通常发生在升级之后。

- **已保存的程序不再存在：**\ 输入 `y`。此后，服务会运行您执行此命令时所用的程序。
- **已保存的程序仍然存在：**\ 服务会继续使用该程序。如需切换，请停止服务，运行 LeapMux 输出的命令，然后重新启动服务。

请参阅[程序路径发生更改时](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path)。

### “boot startup needs sudo”或“is not in the sudoers file” {#boot-startup-needs-sudo-or-is-not-in-the-sudoers-file}

开机时启动需要使用 `sudo` 来安装和启动服务，但您的账户无法使用它。`sudo` 自身也可能输出“Sorry, user … may not run sudo”。

- **没有该权限的账户：**\ 请由管理员添加该权限。在 Debian 和 Ubuntu 上，`sudo usermod -aG sudo alice` 会为账户 `alice` 添加该权限。之后请以 `alice` 重新登录。
- **用于运行 Hub 且有意移除了该权限的账户，**\ 如[在自己的服务器上托管 Hub](/docs/guides/host-a-hub/) 中所述：请勿恢复该权限。请改用另一个账户[重启电脑](/docs/self-hosting/services/#everyday-commands)。

请勿运行 `sudo leapmux`，因为这样服务会以 `root` 身份运行。

### Windows 拒绝密码 {#windows-refuses-the-password}

Windows 会保存您为服务提供的密码。更改账户密码后，Windows 将无法再启动 LeapMux。请提供新密码：

```powershell
leapmux daemon worker stop
leapmux daemon worker enable
leapmux daemon worker start
```

`enable` 会要求输入密码。如果 Windows 询问是否为您的账户授予登录权限，请予以批准。

### “The native definition is missing”或“differs from the saved configuration” {#the-native-definition-is-missing-or-differs-from-the-saved-configuration}

其他程序移除或更改了操作系统中的服务，或者有人手动执行了此操作。请使用以下命令重新安装该服务：

```bash
leapmux daemon hub stop
leapmux daemon hub enable
leapmux daemon hub start
```

## 电脑重启或 LeapMux 崩溃后，LeapMux 没有运行 {#leapmux-does-not-run-after-a-reboot-or-a-crash}

1. 运行 `leapmux daemon hub status`，并查看以下各行：
   - `Startup: Login` 表示 LeapMux 会等到您登录时才启动。请使用 `leapmux daemon hub restart --startup=boot` 更改此行为。
   - `Configured: false` 表示没有安装服务。请运行 `leapmux daemon hub start`。
   - `Hub: Failed` 表示启动失败，或者 LeapMux 已崩溃。原因显示在下方。
2. 解决相应的问题，然后运行 `leapmux daemon hub start`。

崩溃或启动失败后，LeapMux [不会自动重新启动](/docs/self-hosting/services/#after-a-crash)。

## 由于 LeapMux 正在运行，命令拒绝执行 {#a-command-refuses-because-leapmux-runs}

只有当 LeapMux 已停止时，`start` 才能使用。如需重启正在运行的实例，请使用 `leapmux daemon hub restart`。`disable` 和 `leapmux daemon worker deregister` 也要求实例已停止，因此请先运行 `stop`。

## “Shutdown could not be confirmed.” {#shutdown-could-not-be-confirmed}

LeapMux 未能在 3 分钟内停止。关闭过程可能仍在继续。

1. 运行 `leapmux daemon hub status`。当它显示 `Stopped` 时，重新启动 LeapMux。
2. 如果 LeapMux 仍在运行，请使用 `leapmux daemon hub logs` 查看日志的末尾，然后再运行一次 `stop`。

## 另一台电脑无法打开 LeapMux {#another-computer-cannot-open-leapmux}

另一台电脑的浏览器显示“connection refused”，或者一直等待而没有响应。

1. 确认 `leapmux daemon <mode> status` 显示 `Running`。
2. 检查地址。`solo` 以及所有设置了 `listen: 127.0.0.1:4327` 的 Hub，都只响应来自同一机器的请求：
   - 对于 `solo`，请[添加网络地址](/docs/machines/phone-and-other-devices/)。
   - 对于代理后面的 Hub，请改为打开代理的 HTTPS 地址。
3. 确认该机器的防火墙放行该端口。

## 容器启动后立即停止 {#a-container-stops-immediately}

### “LEAPMUX_MODE must be one of: hub, worker, dev, solo” {#leapmux_mode-must-be-one-of-hub-worker-dev-solo}

容器不知道要运行什么。请添加 `-e LEAPMUX_MODE=hub` 或其他模式。完整的命令请参阅[在容器中运行](/docs/self-hosting/containers/)。

### “The Worker is unregistered” {#the-worker-is-unregistered}

卷中没有该 Worker 的注册信息。原因可能是您没有注册该 Worker，或者容器使用了另一个卷。请使用同一个卷[注册该 Worker](/docs/self-hosting/containers/#run-a-worker)，然后重新启动容器。

### “UID … cannot write …” {#uid--cannot-write-}

容器内使用的账户不是消息中所示目录的所有者。

- **主机上的目录：**\ 使用 `--user root`、`LEAPMUX_UID` 和 `LEAPMUX_GID` 启动容器，并指定所有者的 ID。请参阅[选择容器的用户](/docs/self-hosting/containers/#choose-the-user-of-the-container)。
- **以前由其他 UID 使用过的卷：**\ 重新使用该 UID，或者使用新的卷启动。使用 `chown` 更改所有者没有作用，因为 LeapMux 会将其数据与创建数据的 UID 绑定。

对于主机上的空目录，还有第三种方法：`sudo chown -R 1000:1000 <directory>`。

### “unable to setgid to root”、“Operation not permitted”或“Read-only file system” {#unable-to-setgid-to-root-operation-not-permitted-or-read-only-file-system}

您的平台移除了容器启动所需的权限。各种情况对应的选项请参阅[限制容器](/docs/self-hosting/containers/#restrict-the-container)。

## 容器正在运行，但无法正常工作 {#a-container-runs-but-it-does-not-work}

### 端口没有响应 {#the-port-does-not-answer}

`solo` 模式仅在容器内部监听。如需在一个容器中运行 Hub 和 Worker，请使用 `LEAPMUX_MODE=dev`。如果模式为 `hub` 或 `dev`，请使用 `docker ps` 确认该端口已发布，例如 `127.0.0.1:4327->4327/tcp`。此示例中的端口只响应来自同一机器的请求。

### Launcher 显示“No agents available” {#the-launcher-shows-no-agents-available}

官方镜像不包含任何编程智能体。请[构建添加了编程智能体的镜像](/docs/self-hosting/containers/#add-a-coding-agent)。

### Hub 使用 SQLite，而不是我的数据库 {#the-hub-uses-sqlite-instead-of-my-database}

`LEAPMUX_HUB_STORAGE_TYPE` 之类的变量不起作用。请在配置文件 `/home/leapmux/.config/leapmux/hub/hub.yaml` 中设置 `storage` 的选项：

```yaml
storage:
  type: postgres
  postgres:
    dsn: "postgres://leapmux:<password>@db:5432/leapmux?sslmode=require"
```

### `docker exec` 无法访问 LeapMux {#docker-exec-cannot-reach-leapmux}

如果容器使用 `LEAPMUX_UID` 切换用户，`docker exec` 会以 `root` 身份运行，而 LeapMux 会拒绝该用户。请在命令中指定账户：

```bash
docker exec --user leapmux <container> leapmux daemon worker status
```

### 新容器中没有原来的账户和 workspace {#the-accounts-and-workspaces-are-gone-in-the-new-container}

新容器使用了另一个卷，或者没有使用卷。`docker inspect <container>` 会在 `Mounts` 下方显示卷。请将旧卷挂载到 `/home/leapmux`，然后重新启动容器。

## 相关页面 {#related}

- [作为服务运行](/docs/self-hosting/services/)：启动方式、设置和日志。
- [解决机器与网络问题](/docs/troubleshooting/workers-and-network/)：机器离线，或者代理引起问题。
- [解决登录与数据问题](/docs/troubleshooting/auth-and-data/)：还原备份后 Hub 无法启动，或者没有人能够登录。
