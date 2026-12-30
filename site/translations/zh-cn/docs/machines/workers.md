---
title: "您的机器（Worker）"
description: "读懂 Workers 列表：查看哪些机器在线，重新连接、停止、重启或更新机器，以及检查密钥已更改的机器。"
type: docs
weight: 2
source_blob: 9c41bac13184e5849a3b9d7adb97f0f737246c50
---

本页介绍左侧边栏的 **Workers** 分区。该分区显示运行智能体的机器，您也可以在其中控制每台机器。

Worker 是 LeapMux 在机器上运行的部分，负责启动该机器上的智能体、终端和浏览器标签页。在 Solo 模式下，LeapMux 会在您自己的电脑上自动启动一个 Worker。您添加的每台机器各占一行。

## 读懂列表 {#read-the-list}

{{< screenshot src="workers-sidebar-ssh" alt="包含四台机器的 Workers 分区：ml-train（带有蓝色 CPU 图标和 SSH 徽标）、gpu-devbox（带有橙色 Linux 图标）和 Local（带有青色 macOS 图标）显示绿点，staging-box 显示琥珀色点、文本 Unknown host key 和 Verify Key 按钮" caption="每行代表一台机器。其彩色图标用于在应用中各处识别该机器，圆点显示其状态。" >}}

- **绿点：**\ 机器在线。
- **红点：**\ 机器离线。其标签页显示最后的内容，但无法使用。
- **琥珀色点：**\ 机器需要您处理。名称下方的一行会说明原因。
- **SSH 徽标：**\ LeapMux [通过 SSH](/docs/machines/ssh-hosts/) 连接到该机器。

每台机器在首次注册或启动时，都会获得对应操作系统（Linux、macOS 或 Windows）的图标以及当前主题调色板中的一种颜色。当您有两台及以上机器时，LeapMux 会在 checkout、文件夹和标签页上显示对应机器的彩色图标，便于区分每项内容属于哪台机器。如果工作空间只有一个位置，其所在行会在标题前显示该图标。checkout 或文件夹内的标签页不会重复显示机器图标，但运行在另一台机器上的子标签页除外。

点击一行，可以查看通向该机器的[隧道](/docs/machines/tunnels/)。打开其 `⋯` 菜单或右键点击该行，可以查看其版本、操作系统和所有操作，其中包括 **Check Agents…**（打开 **Preferences → Agents** 并展开该机器）和 **Automation Runs…**（设置该机器上保留多少次已完成的[自动化运行](/docs/automations/runs/#cleanup-of-old-runs)）。双击名称可以更改名称。

### 更改机器的图标和颜色 {#change-a-machines-icon-and-color}

{{< screenshot src="worker-appearance-dialog" alt="gpu-devbox 的 Customize Worker 对话框，显示包含示例 checkout 行的实时预览、十三个主题色块（已选中橙色）、Random 按钮、图标分类标签、搜索框和图标网格" caption="为机器选择主题颜色和图标。" >}}

1. 点击 **Workers** 中的机器图标，或打开其 `⋯` 菜单并选择 **Change Icon & Color…**。
2. 从主题调色板中选择颜色，或点击 **Random** 切换另一种颜色。
3. 选择图标，然后点击 **Save**。**OS & Devices** 中有 Ubuntu、Debian 和 Fedora 等 Linux 发行版的图标。**Server & Cloud** 中有 Docker 和 Kubernetes 等平台的图标。在搜索框中可以搜索所有类别的图标，包括完整的 Lucide 图标库。

所选设置保存在该机器上，并在您切换主题时自动适配。您也可以在运行 `leapmux daemon worker register` 时传入 `--icon` 和 `--icon-color`。例如，可以使用 `--icon os:ubuntu`、`--icon platform:docker` 或 `--icon lucide:rocket`。

启动智能体、终端或浏览器标签页时，在启动器的 **Worker** 菜单中选择机器。

## 添加机器 {#add-a-machine}

| 您的情况 | 处理方法 |
| --- | --- |
| 可以通过 `ssh` 访问该机器 | 点击分区标题中的 `>_`。请参阅[通过 SSH 添加机器](/docs/machines/ssh-hosts/)。 |
| 无法通过 `ssh` 访问该机器、该机器运行 Windows，或者需要在您的电脑关机后仍能访问该机器 | 点击分区标题中的 **+**。请参阅[添加无法通过 SSH 访问的机器](/docs/machines/outbound-worker/)。 |
| 该机器就是这台电脑，并且 LeapMux Desktop 已连接到另一台机器上的 Hub | 开启 **Preferences → Desktop → Run local Worker on this device** |

最后一行中的本地 Worker 在 LeapMux Desktop 处于打开状态且您已登录时运行。当您退出登录、选择 **Switch Mode…** 或退出应用时，其智能体会停止。

## 机器离线时 {#when-a-machine-is-offline}

Worker 会自动重新连接。每次失败后，等待时间都会延长，但最长约为 4 分钟。请勿为了加快连接而重启 Worker，因为重启会终止其智能体和 shell。

名称下方的一行会说明出现了什么问题：

| 文本 | 含义 | 按钮 |
| --- | --- | --- |
| **Worker offline** | 机器没有连接到 Hub | **Refresh Status** 重新读取状态 |
| **Connection interrupted** | 机器在线，但此窗口与它的连接已断开 | **Retry Connection** 立即连接 |
| **Reconnecting…** | 这台电脑的本地 Worker 正在等待下一次尝试 | **Reconnect** 立即连接 |
| **Local Worker failed** | 这台电脑的本地 Worker 未能启动 | **Retry Local Worker** 重新启动它 |
| **SSH disconnected** 或 **Sign-in required** | LeapMux 的 SSH 连接已断开 | 请参阅[重新连接](/docs/machines/ssh-hosts/#reconnect) |
| **Unknown host key** | 运行 `ssh` 的电脑没有这台 SSH 机器的密钥记录 | **Verify Key** 显示密钥，以便您[进行比较](/docs/machines/ssh-hosts/#check-the-key-of-the-machine) |
| **Host key changed** | SSH 机器提供的密钥与之前不同 | **Verify Key** 显示新密钥和[处理步骤](/docs/machines/ssh-hosts/#ssh-host-key-changed) |

如果该行显示网关处于离线状态，请启动该行中指出的机器。那台机器负责建立到这台机器的 [SSH 连接](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)。

如果机器一直离线，请确认它已开机、处于唤醒状态并已连接到网络。然后在该机器上运行 `leapmux daemon worker status`。如需了解更多原因，请参阅[解决机器与网络问题](/docs/troubleshooting/workers-and-network/)。

## 停止或重启机器 {#stop-or-restart-a-machine}

停止和重启都会终止该机器在所有工作空间中的全部智能体、shell、浏览器标签页和隧道。机器仍保持注册状态，LeapMux 会保留对话和每个终端的最后一屏内容。如果该机器通过 SSH 连接其他机器，这些连接也会结束，但那些机器上的智能体会继续运行。

1. 打开机器的菜单，然后选择 **Restart Worker…** 或 **Stop Worker…**。
2. 打开 **View Affected Tabs**，并确认没有重要的工作正在运行。
3. 点击 **Restart Worker** 或 **Stop Worker**。如果有工作正在运行，重启按钮会显示为 **Stop Work and Restart**。如果等待超过 60 秒，请先点击 **Check Again**，因为列表可能已过时。

重启后，智能体会自动重新启动并保留对话。因重启而中断的轮次不会继续。请参阅[停止后会恢复的内容](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop)。

停止后，重新启动的方法取决于 Worker 的运行方式：

| Worker 的运行方式 | 重新启动的方法 |
| --- | --- |
| 后台服务 | 在该机器上运行 `leapmux daemon worker start`。下次登录或开机时，它也会启动。 |
| 通过 SSH | 在机器的菜单中选择 **Connect SSH** 或 **Reconnect SSH** |
| LeapMux Desktop 的本地 Worker | 重新开启 **Run local Worker on this device** |
| 在终端中通过 `leapmux daemon worker run` 运行 | 再次运行该命令 |

LeapMux 会禁用不适用于某台机器的操作：

- **Solo 模式下您自己的电脑：**\ Worker 是 LeapMux 本身的一部分。请退出并重新打开 LeapMux Desktop，或运行 `leapmux daemon solo restart`。
- **LeapMux Desktop 的本地 Worker：**\ 只能在那台电脑上停止它。如需重启它，请重启应用。
- **容器：**\ 可以重启 Worker，但只有您的容器工具才能停止它。
- **处于离线状态的机器，或以管理员权限运行的 Worker：**\ 请在该机器上运行命令。

如果对话框显示 **Restart unconfirmed** 或 **Stop unconfirmed**，表示 LeapMux 在看到结果之前就已失去连接。再次尝试之前，请先检查该机器。

同一菜单中的 **Restart Hermes Gateway…** 控制的是另一项服务。请参阅[重启 Hermes 网关](/docs/agents/hermes-gateway/)。

## 机器的版本不同时 {#when-a-machine-has-another-version}

机器应运行与 Hub 相同版本的 LeapMux。如果版本不同，某些标签页将无法重新打开。名称下方的一行会显示以下文本之一：

- **Update available：**\ LeapMux 可以为您更新这台 SSH 机器。点击 **Update**。请参阅[更新机器上的 LeapMux](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine)。
- **Newer than Hub** 或 **Build mismatch：**\ 点击 **Details**，比较版本并复制命令。

对于后台服务，请在该机器上安装与 Hub 相同的版本并重启 Worker。此操作会终止其智能体和 shell。具体步骤（包括容器的步骤）请参阅[升级、备份与移除](/docs/self-hosting/upgrade-backup-remove/)。

## 机器的密钥更改时 {#when-the-key-of-a-machine-changed}

每个 Worker 都有一个证明其身份的密钥。LeapMux 会在首次连接时记住该密钥。如果以后密钥不同，LeapMux 不会向该机器发送任何内容，并会打开 **Worker public key changed**。

这种情况很少见。Worker 会一直使用自己的密钥；重新注册的机器会被视为新机器，不会出现此警告。密钥不同可能意味着有另一个程序在冒充您的机器。接受密钥之前，请先检查。

{{< screenshot src="worker-key-mismatch" alt="Worker public key changed 对话框，其中有预期的和对方提供的 SHA-256 值及完整公钥，以及 Reject 和 Accept 按钮" caption="将 Announced 值与该机器自身的值进行比较。" >}}

1. 复制 **Announced** 下的 **SHA-256** 值，然后点击 **Reject**。
2. 绕过 LeapMux，用 `ssh` 等方式直接在该机器上打开 shell。
3. 查看 Worker 的状态：

   ```bash
   leapmux daemon worker status
   ```

4. 将 `Key SHA-256` 一行与您复制的值进行比较。
5. 如果两个值一致，请在 **Workers** 中打开该机器的菜单，然后选择 **Verify Worker Key…**。在对话框中点击 **Accept**，然后再次点击以确认。
6. 如果两个值不同，请勿接受该密钥。请告知运行 Hub 的人员。

对于以下机器，第 3 步中的命令有所不同：

- **使用 Solo 模式的 LeapMux Desktop 或 `leapmux up` 的电脑：**\ `leapmux daemon solo status`
- **容器中的 Worker：**\ `docker exec <container> leapmux daemon worker status`
- **LeapMux 通过 SSH 连接的机器：**\ 该值是以下命令输出的最后一行中的 `key_sha256`：

  ```bash
  grep 'worker initialized' ~/.local/state/leapmux/ssh-worker/hubs/*/worker.log
  ```

### 命令拒绝密钥时 {#when-a-command-refuses-the-key}

`leapmux` 命令与应用分开保存密钥。当它拒绝密钥时，会在 `presented` 之后输出新的值。请用同样的方法比较该值。如果该值正确，请在命令失败的电脑上移除旧密钥：

```bash
leapmux worker pins list
leapmux worker pins remove <worker>
```

如果该命令使用了 `--hub`，请在此处传入相同的 `--hub`。下次连接时会保存新密钥。

Worker 也会记住您的其他 Worker 的密钥。发送工作空间标题和共享记忆的更改时，以及从标签页中启动隧道时，它都需要这些密钥。如果某台机器的密钥与已保存的密钥不一致，该机器就不会收到任何更改，**Preferences → Memory** 会显示这一情况。检查新密钥之后，请在拒绝该密钥的机器上移除已保存的密钥：

```bash
leapmux daemon worker cross-worker-pins list
leapmux daemon worker cross-worker-pins remove <worker-id>
```

如需查看此应用或浏览器信任的每个密钥的 SHA-256 值，请打开 **Preferences → Advanced → Trusted Worker keys**。

## 移除机器 {#remove-a-machine}

菜单中的 **Deregister…** 会终止该机器上正在运行的一切，并将该机器从 LeapMux 中移除。对于 SSH 机器，菜单中对应的是 [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove)。如需再次使用该机器，请重新添加。[管理 Worker](/docs/self-hosting/managing-workers/#remove-a-worker) 说明了哪些内容会保留在其磁盘上。

如果这是您唯一的机器，您还会失去[工作空间标题和共享记忆](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)。此时，对话框会要求您接受这一后果。

## 相关页面 {#related}

- [哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)：每项操作对智能体的影响。
- [访问另一台机器上的服务](/docs/machines/tunnels/)：该列表中的隧道。
- [信任模型](/docs/security/trust-model/)：LeapMux 为什么记住密钥，以及 Hub 可以看到哪些内容。
