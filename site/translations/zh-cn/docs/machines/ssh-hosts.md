---
title: "通过 SSH 添加机器"
description: "在可以通过 ssh 访问的 Linux 或 Mac 机器上运行智能体和终端。LeapMux 会将自身复制到该机器，因此无需事先在机器上安装任何软件。"
type: docs
weight: 3
source_blob: 6a61665159b802cc2b7229b8beb7938cf0502cb6
---

连接可以通过 `ssh` 访问的机器，并在其上运行智能体和终端。无需事先在该机器上安装 LeapMux，因为 LeapMux 会将自身复制到该机器。

LeapMux 使用您自己电脑上的 `ssh` 命令、`~/.ssh/config` 文件和 SSH 密钥。此后，智能体、终端、文件和 Git worktree 在该机器上的使用方式与在您自己的电脑上相同。您的电脑进入睡眠状态时，智能体仍会在该机器上继续运行。

{{< video-clip src="remote-workers-ssh" alt="动画演示：侧边栏中显示已有的主动向外连接的 Worker，打开 Connect SSH Host，从 SSH 配置中选择一台 Linux 机器，核对其 SHA-256 指纹，LeapMux 上传程序并在该机器上启动 Worker，然后在该机器上打开终端，运行 uname 和 git status" caption="从 SSH 配置中选择机器，检查其密钥，然后在该机器上打开终端。" >}}

## 开始之前 {#before-you-start}

- LeapMux 在您的电脑上运行，即 Solo 模式下的 LeapMux Desktop，或 `leapmux up`。对于其他部署方式，请参阅[选择运行 ssh 的机器](#choose-the-machine-that-runs-ssh)。
- `ssh <machine>` 可以在您电脑的终端中正常使用。也支持 `~/.ssh/config` 中的跳板机。
- 该机器运行 Linux（`amd64` 或 `arm64`），或 Apple 芯片上的 macOS。对于 Windows 或无法通过 `ssh` 访问的机器，请参阅[添加无法通过 SSH 访问的机器](/docs/machines/outbound-worker/)。
- 您的编程智能体（例如 `claude` 或 `codex`）已安装在该机器上，并且您已在该机器上登录该智能体。

## 连接机器 {#connect-the-machine}

{{% steps %}}

### 打开表单 {#open-the-form}

在左侧边栏的 **Workers** 分区中，点击 `>_`（**Connect SSH Host**）。

### 选择机器 {#choose-the-machine}

点击 **From ~/.ssh/config** 下的名称。如果列表中没有该机器，请在 **SSH host** 中输入，例如 `gpu-box`、`alice@10.0.0.42` 或 `alice@10.0.0.42:2222`。

### 测试连接 {#test-the-connection}

点击 **Test Connection**。LeapMux 会显示该机器的操作系统，以及它找到的编程智能体。

{{< screenshot src="ssh-host-dialog" alt="Connect SSH Host 对话框，其中有来自 SSH 配置的两台机器，已选中机器 ml-train，绿色的测试结果显示 linux amd64 以及检测到的智能体 agy、claude 和 codex" caption="测试会显示操作系统，以及 LeapMux 找到的智能体。" >}}

### 检查机器的密钥 {#check-the-key-of-the-machine}

如果您的电脑从未连接过该机器，**Verify SSH Host Key** 会打开。将指纹与服务器管理员提供的或云控制台中显示的指纹进行比较。如果两者一致，点击 **Trust & Test**。如果两者不同，点击 **Cancel**，因为可能有另一台服务器代替您的服务器作出响应。LeapMux 会将受信任的密钥添加到您电脑的 `known_hosts` 文件中。

### 连接 {#connect}

点击 **Save & Connect**。LeapMux 可能会先要求您[验证身份](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)。然后，LeapMux 会将其程序复制到该机器并启动。该机器随后会出现在 **Workers** 中，并带有绿点和 **SSH** 徽标。

### 在该机器上打开智能体 {#open-an-agent-there}

启动一个新的智能体或终端。在启动器中，点击显示机器名称的按钮，然后在 **Worker** 菜单中选择新机器。接着选择该机器上的文件夹。

{{% /steps %}}

**Save** 只保存机器，而不连接。该机器随后会出现在 **Workers** 中，点击即可连接。

## 密码、密码短语和安全密钥 {#passwords-passphrases-and-security-keys}

当 SSH 需要密码、密码短语、一次性验证码或触摸安全密钥时，LeapMux Desktop 会向您询问。这需要您的电脑上安装 OpenSSH 8.5 或更高版本。可以选择 LeapMux 将密码或密码短语保留多长时间：

- **Use once：**\ LeapMux 会立即忘记它。
- **Until LeapMux quits**（用于密码短语）或 **This session**（用于密码）：LeapMux 将其保留在内存中。默认情况下，LeapMux 会在 12 小时后，或连续 4 小时未使用后忘记它。
- **操作系统的密码存储区**，例如 macOS 钥匙串（Keychain）：LeapMux 会一直保留它，直到您将其删除。如需删除密码，请在机器的菜单中选择 **Forget Saved Password**。此操作不会删除已保存的密码短语。如需删除密码短语，请打开密码存储区，然后移除 `LeapMux SSH Credentials` 中账户以 `key-v1` 开头的条目。

LeapMux 从不提供保存一次性验证码或 PIN 的选项。如需更改上述两个时间，或关闭询问，请打开 [**Preferences → Desktop → Interactive SSH authentication**](/docs/preferences/settings/#choose-how-long-leapmux-keeps-an-ssh-key-unlocked)。

使用 `leapmux up` 和 `leapmux` 命令时，LeapMux 从不询问。因此，您需要一个无需询问即可使用的密钥，例如通过 `ssh-agent` 提供的密钥。以下命令必须能在运行 `ssh` 的电脑上成功执行：

```bash
ssh -o BatchMode=yes <machine> true
```

LeapMux 还会使用系统或密码管理器的 SSH agent。[信任模型](/docs/security/trust-model/)说明了 LeapMux 如何保护这些机密信息。

## 重新连接 {#reconnect}

睡眠或网络故障后，LeapMux 会自动重新连接。每次失败后，等待时间都会延长，但绝不会比 1 分钟长太多。如需立即尝试，请点击机器名称下方的 **Retry Now** 或 **Reconnect**。

- **Sign-in required：**\ 自动尝试连接时，LeapMux 从不询问密码。请点击 **Sign In**。
- **机器已重启：**\ LeapMux 会重新连接，并在该机器上启动其程序。智能体会重新启动并保留对话，但[因重启而中断的轮次不会继续](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop)。如果机器仍显示绿点但没有响应，请在其菜单中选择 **Reconnect SSH**。
- **您电脑上的 LeapMux 已重启：**\ 点击 **Reconnect**。如需在每次启动 LeapMux 后自动连接该机器，请在其[高级选项](/docs/machines/ssh-options/#advanced-options)中开启 **Auto-connect when LeapMux starts**。

## 断开连接、停止或移除 {#disconnect-stop-or-remove}

在机器的菜单中选择操作：

| 操作 | 该机器上的智能体和终端 | LeapMux 中的机器 |
| --- | --- | --- |
| **Disconnect SSH** | 继续运行 | 保留，但处于离线状态。使用 [**Direct** 传输方式](/docs/machines/ssh-options/#transport)时，仍保持在线。 |
| **Restart Worker…** | 停止，随后智能体会重新启动 | 保留 |
| **Stop Worker…** | 停止 | 保留。只有在您选择连接时，LeapMux 才会重新连接。 |
| **Remove SSH Host…** | 停止 | 移除 |

{{< callout type="warning" >}}
**Remove SSH Host…** 会终止已连接机器上的智能体和终端。如需保留它们，请在对话框中取消选中 **Deregister linked LeapMux Worker**。如果机器未连接，其智能体会继续在您看不到的地方运行。请选中 **Stop remote Worker daemon** 以终止它们。

如果这是您唯一的机器，移除它还会导致[工作空间标题和共享记忆](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)丢失。
{{< /callout >}}

## 更新机器上的 LeapMux {#update-leapmux-on-the-machine}

当 LeapMux 可以在机器上安装更新的版本时，会显示 **Update available**。更新会终止该机器上的智能体和 shell，智能体随后会重新启动。

1. 点击机器名称下方的 **Update**。
2. 保持 **Refresh remote LeapMux binary before restarting** 处于选中状态。
3. 比较版本，然后点击 **Update & Restart**。如果有任务正在运行，按钮会显示为 **Stop Work, Update and Restart**。

如果按钮显示为 **Downgrade & Restart**，表示将要安装的版本比机器上当前的版本更旧。对于某些开发版本，LeapMux 无法判断哪个版本更旧。此时，对话框会向您发出警告。

## 选择运行 `ssh` 的机器 {#choose-the-machine-that-runs-ssh}

网页浏览器无法运行 `ssh`，Hub 也从不运行它。因此由 Worker 代您运行。LeapMux 将这个 Worker 称为 SSH 网关。网关需要拥有 SSH 密钥，并且在您使用远程机器期间必须在线。

| LeapMux 的使用方式 | 运行 `ssh` 的位置 |
| --- | --- |
| Solo 模式下的 LeapMux Desktop，或 `leapmux up` | 您的电脑。无需任何操作。 |
| LeapMux Desktop，连接到另一台机器上的 Hub | 您的电脑，但需要先在 **Connect SSH Host** 中点击 **Run Local Worker on This Device** |
| 网页浏览器，连接到另一台机器上的 Hub | 拥有您的 SSH 密钥的[另一个 Worker](/docs/machines/outbound-worker/) |

如果多个 Worker 都可以运行 `ssh`，请在 **Connect via Worker** 中选择一个。**Workers** 列表随后会在每台 SSH 机器下方显示 `via <gateway>`。

如果没有其他 Worker，请在您的电脑上使用 `leapmux` 命令。在您按下 `Ctrl+C` 之前，机器会一直保持连接：

```bash
leapmux auth login --hub https://hub.example.com
leapmux ssh bridge <host>
```

## 从命令行操作 {#from-the-command-line}

以下命令可以完成相同的操作。请在 LeapMux 之外的终端中运行它们。在 LeapMux 的标签页中，只能使用 `leapmux ssh list` 和 `leapmux ssh get`。

```bash
leapmux ssh config list
leapmux ssh test gpu-box
leapmux ssh connect gpu-box --auto-connect
leapmux ssh list
leapmux ssh disconnect gpu-box
```

如需在该机器上运行一条命令，请为命令添加 `--ssh <host>`。请参阅[在另一台机器上运行命令](/docs/cli/remote-commands/)。

## 如果出现问题 {#if-something-goes-wrong}

### SSH host key changed（SSH 主机密钥已更改） {#ssh-host-key-changed}

机器提供的密钥与之前不同。可能是有人重建了服务器，也可能是另一台服务器代替它作出响应。LeapMux 会拒绝连接，并且没有任何按钮可以跳过这项检查。

1. 将 **Presented** 下的指纹与服务器管理员提供的或云控制台中显示的指纹进行比较。
2. 如果两者一致，请在运行 `ssh` 的电脑上，运行对话框中的 `ssh-keygen -R` 命令。
3. 重新连接，然后检查新密钥。

### 信任密钥的按钮处于禁用状态 {#the-button-to-trust-the-key-is-disabled}

该按钮显示为 **Trust & Test** 或 **Trust & Connect**。如果跳板机的密钥未知，该按钮会被禁用，因为 LeapMux 只能添加最后一台机器的密钥。请在运行 `ssh` 的电脑的终端中运行一次 `ssh <jump-host>`，并在其中接受密钥。

### 机器无法运行程序 {#the-machine-cannot-run-the-program}

某些机器使用挂载选项 `noexec` 禁止运行主目录中的程序。请在[高级选项](/docs/machines/ssh-options/#advanced-options)的 **Remote dir** 中选择其他文件夹。也可以自行在该机器上安装 `leapmux`，并在首次连接之前将[二进制文件来源](/docs/machines/ssh-options/#binary-source)设为 **Existing**。

### Reset SSH Worker registration?（重置 SSH Worker 的注册？） {#reset-ssh-worker-registration}

LeapMux 已连接到该机器，但 Hub 中不再有它的记录。例如，从旧备份还原 Hub 后会出现这种情况。

重置会终止该机器上的智能体和 shell，删除其旧的注册信息，并重新注册。请先确认对话框中显示的机器正确，并且您使用的 Hub 也正确。然后点击 **Reset Registration** 并确认。如果不确定，请点击 **Cancel**。

如需了解更多错误，请参阅[解决机器与网络问题](/docs/troubleshooting/workers-and-network/)。

## 相关页面 {#related}

- [SSH 选项与主机密钥](/docs/machines/ssh-options/)：其他端口、密钥或文件夹，以及机器连接到 LeapMux 的方式。
- [您的机器（Worker）](/docs/machines/workers/)：机器的圆点和菜单的含义。
- [访问另一台机器上的服务](/docs/machines/tunnels/)：打开该机器上的数据库或开发服务器。
- [SSH 命令](/docs/reference/commands/workers-and-events/#leapmux-ssh)：`leapmux ssh` 的所有标志。
