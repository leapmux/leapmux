---
title: "作为服务运行"
description: "在 macOS、Linux 或 Windows 的后台运行 LeapMux：设置登录时或开机时启动，查看状态和日志，更改设置，以及移动数据。"
type: docs
weight: 3
source_blob: 2b4cc366d328ac6bdc740b5f65fffc40d9007e1c
---

`leapmux daemon <mode> start` 会将 LeapMux 安装为操作系统的后台服务并启动它。之后可以关闭终端，LeapMux 会继续运行。本页介绍如何启动、检查、更改和移动这样的服务。

这些命令适用于所有[模式](/docs/self-hosting/run-modes/)：`solo`、`hub`、`worker` 和 `dev`。示例使用 `hub`。对于 `solo`，`leapmux up` 和 `leapmux down` 是 `start` 和 `stop` 的简写形式。在容器中，不要使用这些命令。请参阅[在容器中运行](/docs/self-hosting/containers/)。

## 启动 LeapMux {#start-leapmux}

{{< callout type="warning" >}}
不要在 `leapmux` 前面添加 `sudo`，也不要以 `root` 身份操作。服务以启动它的账户运行。如果以 `root` 身份运行，所有智能体和所有终端都将拥有该机器的全部权限。LeapMux 会在需要的步骤中自行调用 `sudo`。
{{< /callout >}}

{{< callout type="warning" >}}
批准开机时启动后，Windows 会向所选账户授予“作为服务登录”（**Log on as a service**）的权限。移除服务后，该账户仍保留此权限。

如果您为他人批准开机时启动，Windows 会在设置期间以完整的管理员权限运行对方的 LeapMux 副本。只有在您信任对方及其 LeapMux 副本时，才可批准此请求。
{{< /callout >}}

1. 使用拥有代码或 Hub 的账户登录操作系统。
2. 对于 Worker，请先[注册](/docs/machines/outbound-worker/)。
3. 启动相应的模式：

   ```bash
   leapmux daemon hub start
   ```

4. 选择 LeapMux 的启动时机。下一节比较了这两个选项。按 `Enter` 选择第一项，或输入 `2`：

   ```text
   When should LeapMux start automatically?

     1. When you log in
        Runs as your account.
        Stops after your last applicable login session ends.

     2. When the computer starts
        Runs as your account even while you are logged out.

   Choose [1]:
   ```

   在没有桌面环境的 Linux 服务器上，按 `Enter` 会选择 `2`，因为第一项在这类服务器上不起作用。

5. LeapMux 会显示将要安装的服务，包括账户、程序、配置文件和数据目录。输入 `y` 进行安装。只按 `Enter` 不会更改任何内容。

该命令会等待 LeapMux 准备就绪。随后，它会输出 `Hub started.`、要打开的地址，以及用于此实例的命令。

Worker 在连接到其 Hub 之前就已准备就绪。`leapmux daemon worker status` 会在单独一行中显示连接状态。

## 选择登录时启动或开机时启动 {#choose-login-or-boot-startup}

| | 登录时启动 | 开机时启动 |
| --- | --- | --- |
| 适用于 | 您自己的电脑 | 服务器，或在无人登录时仍需工作的电脑 |
| 启动时机 | 您登录时 | 电脑启动时 |
| 停止时机 | 您的最后一个登录会话结束时 | 电脑关闭时 |
| macOS 和 Linux 上的 `sudo` | 从不需要 | `start`、`restart`、`enable` 和 `disable` 需要 |
| 在 Linux 上 | 需要图形桌面。通过 SSH 登录不算在内。 | 适用于所有使用 systemd 的机器 |

如需跳过该问题，请在命令中给出答案：

```bash
leapmux daemon hub start --startup=boot
```

选择“登录时启动”时，即使锁定屏幕或断开远程桌面连接，LeapMux 也会继续运行。

在 Windows 上，选择登录时启动后，LeapMux 会在您已登录的会话中运行，并在您注销该会话时停止。登录时启动无需密码，也无需管理员批准。开机时启动需要您的 Windows 账户密码和管理员批准。LeapMux 会将密码交给 Windows，不会保存密码。

### 服务所需的权限 {#permissions-for-a-service}

在 Mac 上，只选择一个程序在登录时启动 Solo 模式。如果 macOS 重新打开 LeapMux Desktop 并同时启动服务，两者无法同时使用同一个数据目录。

在 macOS 上，对 `worker`、`solo` 和 `dev` 执行 `enable` 或 `start` 时，可以[授予“完全磁盘访问权限”（Full Disk Access）并选择是否开启 Computer Use](/docs/getting-started/operating-system-permissions/#macos)。登录前，macOS 无法显示权限请求。如果智能体需要访问受保护的文件，请在使用“开机时启动”之前向 **LeapMux Service** 授予“完全磁盘访问权限”（Full Disk Access）。如果更新改变了独立可执行文件的路径，该程序可能会失去访问权限。LeapMux 通过 SSH 复制的 Worker 就是这类程序。

在命令等待时按 `Enter` 可跳过一项权限。服务仍会使用已有的权限运行。如果使用 `--yes`、通过 SSH 操作或没有终端，LeapMux 不会打开权限设置窗口。运行 `leapmux daemon worker status` 查看缺少的权限。将 `worker` 替换为您使用的模式。

如果拒绝开启 Computer Use，LeapMux 不会再次询问。如需开启，请[使用本地命令](/docs/workspace/computer-setup/#turn-computer-use-on)。在 Windows 上，如需使用 Computer Use，请选择登录时启动。开机时启动的服务无法控制您的桌面。请参阅 [Windows 权限](/docs/getting-started/operating-system-permissions/#windows)。

## 日常命令 {#everyday-commands}

| 命令 | 作用 |
| --- | --- |
| `leapmux daemon hub status` | 显示 LeapMux 是否正在运行、地址以及上次失败的原因 |
| `leapmux daemon hub logs -f` | 显示日志，并持续跟踪 |
| `leapmux daemon hub restart` | 停止 LeapMux，然后重新启动 |
| `leapmux daemon hub stop` | 停止 LeapMux，直到下次登录或开机 |
| `leapmux daemon hub start` | 立即使用相同的设置重新启动 |
| `leapmux daemon hub enable` | 安装或修复服务，但不启动它 |
| `leapmux daemon hub disable` | 移除服务，并清除其已保存的标志。请先停止 LeapMux。 |

对于 `solo`、`worker` 和 `dev`，停止或重启会终止该机器上的所有智能体、shell 和命令。智能体会在 LeapMux 下次启动时重新启动，但中断的轮次不会继续。停止 `hub` 不会终止任何智能体，因为智能体在 Worker 上运行。详情请参阅[哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)。

请使用这些命令，而不是 `systemctl`、`launchctl` 或 Windows 服务工具。这些命令会等待 LeapMux 准备就绪或保存完数据。[`leapmux daemon` 参考](/docs/reference/commands/daemon/)列出了所有标志。

如果服务采用“开机时启动”，无法使用 `sudo` 的账户仍可以运行 `status`、`logs` 和 `stop`。如需达到与 `start` 和 `restart` 相同的效果，请使用另一个账户重启电脑，例如使用 `sudo reboot`。

## 检查状态和日志 {#check-status-and-logs}

```bash
leapmux daemon hub status
```

第一行显示状态，例如 `Hub: Running` 或 `Hub: Failed`。`Full log:` 显示本次启动的日志文件。脚本可以使用 `status --json` 和[退出码](/docs/reference/cli-reference/)：LeapMux 正在运行时为 `0`，已停止时为 `8`，失败时为 `1`。

```bash
leapmux daemon hub logs -n 200
```

`logs` 输出本次启动的最后若干行日志，默认为 100 行。如果 LeapMux 没有运行，则输出上次启动的日志。较早的日志位于 `~/.local/state/leapmux/<mode>/logs/`，每次启动对应一个文件。LeapMux 保留本次启动以及之前 10 次启动的日志。每次启动最多保留 12 MiB，因此连续运行数月的 Hub 会丢失最早的日志行。

## 崩溃之后 {#after-a-crash}

当服务崩溃或启动失败时，LeapMux 不会重新启动它。服务会保持停止状态，直到下次登录或开机，或直到您将其启动。例如，如果机器开机时 PostgreSQL 服务器尚未准备就绪，Hub 就会一直处于停止状态。

- 对于供其他人使用的 Hub，请让监控程序检查 [`/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints)，并在检查失败时由您自行启动 Hub。
- 断电或崩溃后，数据库可能会在最长 30 秒内仍将旧的 Hub 视为正在运行。在此期间启动会失败，并显示 `another Hub is already running`。如果机器在 30 秒内重新开机，也会出现这种情况。请等待，然后运行 `leapmux daemon hub start`。

如果需要自动重启，请使用带有重启策略的[容器](/docs/self-hosting/containers/)，或使用您自己的进程管理程序。为此，`leapmux daemon hub run` 可以在前台运行 LeapMux，而不使用服务。

## 更改服务的设置 {#change-the-settings-of-a-service}

将选项写入[配置文件](/docs/self-hosting/configuration/)，然后重启：

```bash
leapmux daemon hub restart
```

服务也有自己的设置。LeapMux 会在首次启动时保存这些设置：

| 已保存的设置 | 更改方式 |
| --- | --- |
| 传给 `start` 或 `restart` 的标志，例如 `--listen` | 再次传入该标志：`leapmux daemon hub restart --listen 127.0.0.1:4400`。其他标志会保留。 |
| 登录时启动或开机时启动 | `leapmux daemon hub restart --startup=boot` |
| `leapmux` 程序的路径 | 使用另一个 LeapMux 程序运行 `stop`、`enable` 和 `start`。升级之后，[通常只需重启](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path)。 |
| 您的 shell 的 `PATH` | 运行 `stop`、`disable` 和 `start`。此操作也会清除标志。 |

- 已保存的标志优先于配置文件，下次开机时也是如此。请优先使用配置文件，以便在一处找到所有选项。
- `--listen` 的每个新值都会替换已保存的整个列表。
- LeapMux 会显示对服务的每项更改，并在应用前向您确认。

## 为服务提供环境变量 {#give-the-service-environment-variables}

除 `PATH` 以及您已设置的 `XDG_STATE_HOME` 和 `XDG_DATA_HOME` 外，服务看不到您的 shell 中的任何变量。在以下两种情况下，不需要其他变量：

- **智能体的 API 密钥：**\ Worker 通过您的登录 shell 启动智能体。因此，智能体能够看到 shell 配置文件（例如 `~/.zshrc` 或 `~/.bashrc`）中的变量。
- **LeapMux 的选项：**\ 请使用配置文件，而不是 `LEAPMUX_` 变量。

对于其他变量（例如网络代理），请编写一个 YAML 文件，每个名称对应一个字符串：

```yaml
# /home/alice/.config/leapmux/worker/environment.yaml
HTTPS_PROXY: "http://proxy.example.com:3128"
```

只需指定一次该文件的绝对路径。LeapMux 会保存该路径：

```bash
leapmux daemon worker restart --environment-file /home/alice/.config/leapmux/worker/environment.yaml
```

LeapMux 每次启动时都会读取该文件，因此以后更改时只需重启。如果文件包含机密信息，请只允许您的账户读取它。

- 不带路径的 `--environment-file=` 会从服务中移除该文件。
- 如果以后将 `PATH` 添加到该文件中，请再次传入该标志。否则，已保存的 `PATH` 仍然有效。
- 该文件不能更改账户。它不得包含 `HOME`、`USER`、`LOGNAME`、`UID`、`EUID` 或 `SUDO_USER`，也不得包含它们在 Windows 上的对应形式 `USERNAME`、`USERPROFILE`、`HOMEDRIVE` 和 `HOMEPATH`。

## 在脚本中使用这些命令 {#use-the-commands-in-a-script}

脚本无法回答 `start` 提出的问题，因此请通过标志给出答案：

```bash
leapmux daemon worker start --startup=boot --yes
```

- `--yes` 用于确认安装服务。它无法提供 `sudo` 或 Windows 开机时启动所需的密码。密码必须手动输入，例如通过 `ssh -t`。
- `--timeout` 更改命令的等待时间。默认情况下，`start` 为 1 分钟，`stop` 为 3 分钟，`restart` 为 4 分钟，`status` 为 3 秒。超过该时间后，LeapMux 仍可能继续启动或停止。请先运行 `status`，然后再重试。
- 如果关闭过程超过 3 分钟，操作系统会强制终止 LeapMux。

## 移动数据目录 {#move-the-data-directory}

可以将实例移动到同一台机器上的其他路径，例如移动到更大的磁盘。如需移动到另一台机器，请改为[还原备份](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub)。

1. 停止并移除服务：

   ```bash
   leapmux daemon hub stop
   leapmux daemon hub disable
   ```

2. 移动目录。新的父目录必须归您的账户所有。不要复制数据：否则，一个 Worker 的两份副本会使用相同的身份。对于 `solo` 和 `dev`，请移动包含 `hub/` 和 `worker/` 的整个目录。

   ```bash
   sudo install -d -m 0700 -o "$USER" /srv/leapmux
   mv ~/.local/share/leapmux/hub /srv/leapmux/hub
   ```

3. 将新路径写入配置文件，此处为 `~/.config/leapmux/hub/hub.yaml`：

   ```yaml
   data_dir: /srv/leapmux/hub
   ```

4. 启动服务。该命令会再次提出问题，因为已保存的设置属于旧路径：

   ```bash
   leapmux daemon hub start
   ```

日志不会随之移动。对于 Worker，已保存的其他 Worker 的密钥也不会移动，因此它会信任每个 Worker 下一次出示的密钥。如需保留旧密钥，请在移动前后分别记下 `Full log:` 一行中 `logs/` 的上一级目录。停止 Worker，将文件 `cross-worker-pins.json` 从旧目录复制到新目录，然后重新启动 Worker。

## 运行多个实例 {#run-several-instances}

数据目录用于标识实例。如需在一台机器上运行两个 Hub，请为每个 Hub 提供单独的配置文件，并分别设置 `data_dir` 和 `listen`。然后，为每个命令传入相同的 `--config`：

```bash
leapmux daemon hub start --config ~/.config/leapmux/hub/test.yaml
leapmux daemon hub status --config ~/.config/leapmux/hub/test.yaml
```

## 服务的名称 {#names-of-the-services}

只有在操作系统的工具中查找服务时，才需要这些名称。`<id>` 包含 16 个字符，`start` 会在 `Definition:` 之后输出完整名称。

| 系统 | 登录时启动 | 开机时启动 |
| --- | --- | --- |
| macOS（launchd） | `~/Library/LaunchAgents/` 中的 `com.leapmux.<mode>.<id>` | `/Library/LaunchDaemons/` 中的相同名称 |
| Linux（systemd） | `~/.config/systemd/user/` 中的 `leapmux-<mode>-<id>.service` | `/etc/systemd/system/` 中的相同名称 |
| Windows | 计划任务 `leapmux-<mode>-<id>` | Windows 服务 `leapmux-<mode>-<id>` |

## 如果出现问题 {#if-something-goes-wrong}

请先运行 `leapmux daemon <mode> status`。它会显示上次失败的原因。各种消息的说明，请参阅[解决服务与容器问题](/docs/troubleshooting/services-and-containers/)。

## 相关页面 {#related}

- [升级、备份与移除](/docs/self-hosting/upgrade-backup-remove/)：安装新版本、保存数据或卸载 LeapMux。
- [您的机器（Worker）](/docs/machines/workers/)：在应用中停止或重启 Worker。
