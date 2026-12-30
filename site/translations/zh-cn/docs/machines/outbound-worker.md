---
title: "添加无法通过 SSH 访问的机器"
description: "在防火墙后面的机器、Windows 机器或始终开机的服务器上运行智能体：在您的 Hub 中注册该机器，并在该机器上启动 LeapMux。"
type: docs
weight: 5
source_blob: 33109230b5b24f4e5ce2c64132cc4b5665a398ac
---

本页介绍如何添加无法通过 `ssh` 访问的机器，例如办公室的工作站或 Windows 电脑。您需要在该机器上安装 LeapMux，随后该机器会主动连接到您的 Hub。该机器上无需开放任何端口。

如果服务器必须在您自己的电脑关闭后仍可访问，也请使用这种方法。如果可以通过 `ssh` 访问该机器，[通过 SSH 添加](/docs/machines/ssh-hosts/)更为简便。

```mermaid
flowchart LR
  You["您的电脑或手机"]
  Hub["您的 Hub"]
  Machine["新机器"]

  You -->|"HTTPS"| Hub
  Machine -->|"HTTPS"| Hub
```

双方都连接到 Hub，由 Hub 在两者之间传递加密流量。机器属于添加它的 LeapMux 账户。其他用户都无法使用它，管理员也不例外，因此每个人都需要添加自己的机器。

## 开始之前 {#before-you-start}

- **新机器可以访问的 Hub。**\ 以下两种情况之一：
  - **位于服务器上的 Hub，**\ 并且您在其中拥有账户。即使您自己的电脑已关闭，也可以使用新机器。设置方法请参阅[托管 Hub](/docs/guides/host-a-hub/)。
  - **您自己电脑上的 LeapMux，**\ 以 Solo 模式运行。首先[添加一个网络地址](/docs/machines/phone-and-other-devices/)，供新机器访问。只有 LeapMux 在您的电脑上运行时，才能使用新机器。
- 新机器上的 **`leapmux` 命令**。请参阅[安装 LeapMux](/docs/getting-started/installation/)。安装脚本会提示您运行 `leapmux up`。请勿在新机器上运行它，因为它会启动另一个 LeapMux。
- 新机器上的**编程智能体**，例如 `claude` 或 `codex`。您已在该机器上登录该智能体。
- **非 `root` 的操作系统账户，**\ 并且该账户不能免密码使用 `sudo`。智能体可以执行该账户能够执行的所有操作。检查该账户的方法，请参阅[智能体可以访问的内容](/docs/security/trust-model/#what-an-agent-can-reach)。

在新机器上检查 Hub 是否有响应。请填写您自己的 Hub 的地址。在 Windows 上，将 `curl` 写成 `curl.exe`：

```bash
curl -sI https://hub.example.com/
```

## 添加机器 {#add-the-machine}

{{% steps %}}

### 获取命令 {#get-the-commands}

在 LeapMux 中，点击左侧边栏 **Workers** 分区中的 **+**。**Register Worker** 随即打开。在 **Worker name** 中输入名称，例如 `gpu-box`。对于 Windows，选择 **PowerShell**。

{{< screenshot src="register-worker-dialog" alt="Register Worker 对话框，其中有 Worker 名称字段、POSIX 与 PowerShell 选项、一条注册机器的命令、一个用于输入该命令所输出验证码的字段，以及一条启动 Worker 的命令" caption="对话框显示添加新机器的三个步骤。" >}}

第一条命令不包含任何机密信息，因此可以通过任意方式将其发送到该机器。

### 在机器上运行命令 {#run-the-command-on-the-machine}

复制第一条命令，并在新机器上运行。PowerShell 的命令更长。对于其他 shell，命令如下所示：

```bash
leapmux daemon worker register --hub 'https://hub.example.com' --name 'gpu-box'
```

在 Solo 模式下，请检查 `--hub` 后面的地址。如果其中包含 `127.0.0.1` 或 `localhost`，请将其替换为您电脑的网络地址，例如 `http://192.168.1.20:4327`。

该命令会输出一个地址和一个 6 个字符的验证码，然后等待批准。如果无法访问 Hub，命令会持续重试，最长 5 分钟。

### 使用验证码批准注册 {#approve-the-code}

在对话框中输入验证码，或者在已登录的浏览器中打开该地址。LeapMux 会显示该机器的 IP 地址和请求时间。核对这些信息是否与您的机器相符，然后点击 **Approve**。LeapMux 可能会先要求您[验证身份](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)。

{{< callout type="warning" >}}
批准后，该机器会成为您的 Worker，并且可以访问您的工作空间和您的其他机器。只有当命令由您本人运行时，才能批准注册。切勿使用他人发给您的验证码进行批准。
{{< /callout >}}

命令随后会输出 `Approved by` 和您的用户名，以及 `Worker registered.`。如果显示的是其他用户名，则该 Worker 现在归对方所有。请在该机器上运行 `leapmux daemon worker deregister`，并且不要启动该 Worker。

验证码的有效期为 {{< duration registration-code-ttl >}}。如果 Hub 能够发送电子邮件，且您的地址已通过验证，每当有新的 Worker 注册时，它还会向您发送邮件。

### 在机器上启动 LeapMux {#start-leapmux-on-the-machine}

在该机器上运行第二条命令：

```bash
leapmux daemon worker start
```

该命令会提出两个问题：

1. **LeapMux 何时启动：**\ 按 `Enter` 接受建议的答案。在个人电脑上，LeapMux 随后会在您登录时启动。在没有桌面的 Linux 服务器上，它会随机器一起启动，即使没有人登录也会运行。如需在其他机器上也采用这种方式，请输入 `2`。
2. **是否安装服务：**\ 输入 `y`。只按 `Enter` 不会进行任何更改。

在 Windows 上，该命令随后会要求输入您账户的密码。在 macOS 和 Linux 上，如果 LeapMux 将随机器一起启动，`sudo` 可能会要求输入您的密码。

{{< callout type="warning" >}}
请勿在该命令前面加上 `sudo`。否则，LeapMux 及其所有智能体都会以 `root` 身份运行。
{{< /callout >}}

### 确认机器已在线 {#check-that-it-is-online}

LeapMux 中的对话框现在会显示“gpu-box is online”。点击 **Close**。该机器在 **Workers** 中带有绿点。

### 在该机器上打开智能体 {#open-an-agent-there}

启动一个新的智能体。在启动器中，点击显示机器名称的按钮，然后在 **Worker** 菜单中选择新机器。接着选择该机器上的文件夹，输入消息，然后点击 **Send**。

{{% /steps %}}

网络故障或重启后，该机器会自动重新连接。

新机器会从您的另一台机器获取[工作空间标题和共享记忆](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)。在 **Preferences → Memory** 将新机器显示为 **Up to date**（已是最新）之前，请至少让一台原有的机器保持在线。

## 从命令行操作 {#from-the-command-line}

也可以不使用对话框。在新机器上运行上述步骤中的两条命令，并打开第一条命令输出的地址。

然后在您自己的电脑上检查连接，并启动一个智能体。将文件夹替换为新机器上的仓库。如果有多个工作空间，请添加 `--workspace <title>`。在 Solo 模式下，省略第一条命令：

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:gpu-box
leapmux agent open --worker name:gpu-box --provider claude --dir /home/dev/my-project \
  --worktree fix-login --message "Find out why the login test fails, and fix it."
```

准备多台机器时，如果不想逐台批准，请参阅[通过脚本注册](/docs/self-hosting/managing-workers/#register-from-a-script)。

## 如果出现问题 {#if-something-goes-wrong}

### 注册失败时 {#when-registration-fails}

如果第一条命令在输出结果之前就已停止，例如按下 `Ctrl+C` 后或发生网络故障后，请再次运行它。如果 Hub 已经注册了该机器，LeapMux 会完成该次注册。否则，它会显示新的验证码。

| 消息内容 | 原因 | 处理方法 |
| --- | --- | --- |
| “no machine waits with this code”（在对话框中） | 验证码输入有误，或已过期。 | 检查验证码，或再次运行命令。 |
| “A machine at an unknown address asked”（在对话框中） | Hub 位于反向代理之后，无法读取该机器的地址。 | 确认请求时间与您运行命令的时间一致。只有当命令由您本人运行时，才能批准注册。管理员可以修正[代理的标头](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers)。 |
| “This LeapMux Hub has no owner yet” | Hub 还没有管理员，或者在 Solo 模式下还没有设置密码。在创建管理员或设置密码之前，Hub 只在消息中列出的地址上作出响应。 | 执行消息中列出的任意一项操作，然后再次运行命令。 |
| “nobody approved the registration before its code expired” | 验证码的有效期为 {{< duration registration-code-ttl >}}。 | 再次运行命令，并使用新的验证码批准注册。 |
| “registration key invalid or already consumed” | 注册密钥仅供脚本使用，只能使用一次，有效期为 {{< duration registration-key-ttl >}}。 | 创建新的注册密钥，并使用该密钥运行命令。 |
| “a pending registration for Hub … exists” | 之前向另一个 Hub 注册的尝试没有完成。 | 如需放弃该次注册，请删除消息中显示的文件，然后再次运行命令。如需完成该次注册，请使用另一个 Hub 的地址运行命令。 |
| “this worker is already registered” | 该机器已有注册信息。 | 在该机器上启动 LeapMux，或[重新注册](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub)。 |
| “this account already has … workers registered” | 您已达到 Hub 允许的 Worker 数量上限。 | [移除旧机器](/docs/machines/workers/#remove-a-machine)，或请管理员提高[该限制](/docs/self-hosting/configuration/#limits-for-each-user)。 |

### 机器无法启动或一直离线时 {#when-the-machine-does-not-start-or-stays-offline}

- **在 Linux 上，启动命令拒绝使用“登录时启动”：**\ “登录时启动”需要处于活动状态的桌面会话。再次运行命令，然后选择 `2`。
- **启动命令显示“the Worker is unregistered”：**\ 您使用其他账户或通过 `sudo` 注册了该机器。请参阅 [Worker 未注册](/docs/troubleshooting/workers-and-network/#the-worker-is-unregistered)。
- **机器一直离线：**\ 在该机器上运行 `leapmux daemon worker status`，然后按照[离线机器的检查步骤](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline)操作。

## 相关页面 {#related}

- [您的机器（Worker）](/docs/machines/workers/)：每台机器的状态，以及如何停止、重启或移除机器。
- [管理 Worker](/docs/self-hosting/managing-workers/)：机器上的文件，以及如何将机器移到另一个 Hub。
- [作为服务运行](/docs/self-hosting/services/)：机器上的启动方式、状态和日志。
- [访问另一台机器上的服务](/docs/machines/tunnels/)：打开该机器上的数据库或开发服务器。
