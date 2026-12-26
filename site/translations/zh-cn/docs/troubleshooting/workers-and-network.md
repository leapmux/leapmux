---
title: "解决机器与网络问题"
description: "解决机器显示为离线、Worker 无法注册、SSH 连接失败，以及 Hub 在反向代理后面无法正常工作等问题。"
type: docs
weight: 3
source_blob: 1d51752091f28ba7c8454146abee1de3d23904e3
---

如果 LeapMux 无法访问您的某台机器，或者 Hub 在反向代理后面无法正常工作，请参阅本页。每一节都从您看到的现象开始。

许多检查只在某一台电脑上有效，因此每项检查都会说明在哪里执行。Worker 是运行智能体的机器上的 LeapMux 程序。Hub 是连接您与 Worker 的服务器。

## 机器显示为离线 {#a-machine-shows-offline}

该机器在 **Workers** 分区中显示红点，或者启动器中无法选择该机器。这说明它的 Worker 没有连接到 Hub。

Worker 会自动重试，间隔最长为 4 分钟。请勿立即重启 Worker，因为它的智能体可能仍在工作，而重启会结束它们。请按顺序执行以下检查：

1. **在您的电脑上：**\ 点击机器名称下方的 **Refresh Status**。如果可以使用命令行，请运行 `leapmux worker list`。如果圆点变为绿色，或者 `ONLINE` 列显示 `true`，则说明该机器正常。
2. **在该机器旁：**\ 确认它已开机、未处于睡眠状态，并已连接到网络。
3. **在该机器上：**\ 运行 `leapmux daemon worker status`，并查看以下各行：
   - `Registration: Unregistered`：请参阅 [Worker 未注册](#the-worker-is-unregistered)。
   - `Worker: Stopped` 或 `Worker: Failed`：运行 `leapmux daemon worker start`。
   - `Hub:` 显示错误的地址：使用正确的地址[重新注册该 Worker](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub)。
   - `Connection: Disconnected`：查看 `Last error`，然后继续执行下一项检查。
4. **在该机器上：**\ 访问 Hub 的地址，例如使用 `curl -sI https://hub.example.com/`。如果没有响应，则说明防火墙、代理或该机器的 DNS 阻断了连接，或者 Hub 没有运行。该机器需要能够向 Hub 的端口发起出站连接，但不需要入站连接。
5. **在该机器上：**\ 运行 `leapmux daemon worker logs -n 100`，并在下表中查找最后一条消息。

| 日志内容 | 原因 | 处理方法 |
| --- | --- | --- |
| `connection refused`、`no such host` 或超时 | 该机器无法访问 Hub。 | 执行第 4 项检查。如果 Hub 只监听 `127.0.0.1`，则其他机器需要使用它的[代理地址](/docs/self-hosting/reverse-proxy/)。 |
| `no such host` 或超时（在 Linux 上，且 Hub 的地址以 `.local` 结尾） | 在 Linux 上，`leapmux` 命令只通过 `/etc/hosts` 和 DNS 查找名称。`.local` 名称通常由本地网络的名称解析协议 mDNS 提供，而该命令不使用 mDNS。 | 在该机器的 `/etc/hosts` 中添加 Hub 的 IP 地址和名称，例如 `192.168.1.20 nas.local`。 |
| `x509: certificate …` | 该机器不信任 Hub 的证书。 | 使用公共 CA 签发的证书，或将您自己的证书颁发机构添加到该机器的系统中。 |
| `HTTP 401` 或 `HTTP 403` | Hub 无法识别该 Worker，或者代理拒绝了它。 | 请参阅 [HTTP 401 或 HTTP 403](#http-401-or-http-403)。 |
| `HTTP 426 Upgrade Required` | 代理没有转发 WebSocket 连接。 | 转发 `/ws/` 下的 WebSocket 连接。请参阅[反向代理](/docs/self-hosting/reverse-proxy/#what-the-proxy-must-do)。 |
| `disconnected from hub, reconnecting...` 每隔相同的时间反复出现 | 代理过早关闭了没有数据传输的连接。 | 将代理的超时时间设置为 1 分钟或更长。 |
| `the hub refused this worker's public keys` | Hub 保存的该 Worker 的密钥与实际不同。 | 请参阅 [Hub 拒绝了 Worker 的密钥](#the-hub-refused-the-keys-of-a-worker)。 |
| `the hub reports that this worker was deleted` | 有人移除了该 Worker。 | [重新注册该 Worker](/docs/machines/outbound-worker/)。 |

如果日志在超过 4 分钟的时间内没有显示新的连接尝试，请使用 `leapmux daemon worker restart` 重启 Worker。此操作会停止它的智能体和 shell，之后这些智能体会自动重新启动。

对于以下两类机器，在机器上执行的检查有所不同：

- **LeapMux 通过 SSH 连接的机器：**\ 请转到[机器无法通过 SSH 连接](#a-machine-does-not-connect-over-ssh)。
- **容器中的 Worker：**\ 请运行 `docker logs <container>`，以代替 `leapmux daemon worker logs`。

### HTTP 401 或 HTTP 403 {#http-401-or-http-403}

Worker 会保留其注册信息并重试。首先确定是谁拒绝了它。

- **代理拒绝了它：**\ 这是出现 403 的常见原因。代理要求在访问 `/ws/worker` 时登录。请针对 `/ws/` 关闭此要求，因为 Worker 会向 Hub 发送自己的令牌。
- **Hub 无法识别该令牌：**\ 收到 5 次 401 拒绝后，日志会说明这一点。原因是以下情况之一：
  - 该 Worker 属于另一个 Hub。
  - 有人移除了该 Worker，并且移除后已超过 7 天。
  - Hub 的数据库是从较旧的备份还原的。
  - 管理员更改了令牌的 pepper 值，或替换了 `encryption.key`。这会影响该 Hub 的所有 Worker。

如果 Hub 已无法识别该令牌，请重新注册该 Worker：

1. **在应用中：**\ 如果 **Workers** 列表中仍显示该机器，请在其菜单中选择 **Deregister…**。
2. **在该机器上：**\ 运行 `leapmux daemon worker stop`。
3. **在该机器上：**\ 删除数据目录中的 `credentials.json`。数据目录默认为 `~/.local/share/leapmux/worker`。
4. 重新[注册该机器](/docs/machines/outbound-worker/)。

请勿删除 `worker.db`。该文件包含您的工作空间标题和共享记忆。如果 LeapMux 在第 1 步中询问您是否接受移除唯一的副本，请接受：重新注册该机器后，它会带回自己的副本。

### Worker 未注册 {#the-worker-is-unregistered}

`start` 或 `run` 提示“the Worker is unregistered”。这说明在该命令使用的数据目录中，没有这台机器的注册信息。

- 如果您从未注册该机器，请[注册该机器](/docs/machines/outbound-worker/)。
- 如果您在使用 `register` 时指定了 `--data-dir` 或 `--config`，现在也请传入相同的标志。
- 如果您以其他账户运行了 `register`，例如使用了 `sudo`，请使用该账户，或者以正确的账户重新注册。

### Hub 拒绝了 Worker 的密钥 {#the-hub-refused-the-keys-of-a-worker}

Hub 会在注册时保存 Worker 的密钥。如果 Worker 的 `credentials.json` 文件中的密钥后来发生变化，Hub 会拒绝该 Worker，该 Worker 随即停止。

- **您自己注册的 Worker：**\ 向同一个 Hub [重新注册该 Worker](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub)。
- **LeapMux Desktop、`solo` 或 `dev` 的 Worker：**\ 重启 LeapMux。它会自动注册新的 Worker。

## 机器在线，但显示“Connection interrupted” {#a-machine-is-online-but-says-connection-interrupted}

Hub 能看到该机器，但您的窗口与该机器之间的连接已断开。电脑从睡眠状态恢复或更换网络后，会出现这种情况。点击机器名称下方的 **Retry Connection**。如果没有作用，请重新加载页面。在此期间，智能体会继续工作。

## LeapMux 提示“Worker public key changed” {#leapmux-says-worker-public-key-changed}

该机器提供的密钥与以前不同。在您做出决定之前，LeapMux 不会向它发送任何内容。请先选择 **Reject**。然后在该机器上运行 `leapmux daemon worker status`，并[比较密钥](/docs/machines/workers/#when-the-key-of-a-machine-changed)。

## 我无法注册 Worker {#i-cannot-register-a-worker}

请查看 `leapmux daemon worker register` 输出的消息。这些消息的含义请参阅[注册失败时](/docs/machines/outbound-worker/#when-registration-fails)。

## 机器无法通过 SSH 连接 {#a-machine-does-not-connect-over-ssh}

LeapMux 会在您的某台电脑上运行 `ssh` 命令。这台电脑可能是您自己的电脑，也可能是列表中 `via` 后面显示的 Worker。请在这台电脑上执行以下检查：

```bash
ssh -o BatchMode=yes <machine> true
```

如果该命令输出错误，则问题出在您的 SSH 配置中，而不在 LeapMux 中。LeapMux Desktop 可以询问密码，因此在使用 LeapMux Desktop 时，可以忽略与密码有关的错误。如果该命令没有任何输出，请查找 LeapMux 在机器名称下方显示的文本：

- **“Sign-in required”：**\ LeapMux 需要您的密码或密码短语，但它在自动尝试连接时从不询问。请点击 **Sign In**。
- **“Permission denied”：**\ 该机器拒绝了您的密钥，或者 LeapMux 无法询问密码。只有 LeapMux Desktop 会询问密码。如果使用 `leapmux up` 或其他 Worker，请使用没有密码短语的密钥，或者将密钥加载到 `ssh-agent` 中。
- **“SSH host key changed”：**\ 请参阅 [SSH host key changed（SSH 主机密钥已更改）](/docs/machines/ssh-hosts/#ssh-host-key-changed)。
- **“OpenSSH client ('ssh') was not found on PATH”：**\ 在运行 `ssh` 的电脑上安装 OpenSSH，并在该电脑上重启 LeapMux。
- **“unsupported remote platform”或“unsupported remote OS”：**\ 通过 SSH 连接时，LeapMux 支持 Linux（`amd64`、`arm64`）和 Apple 芯片上的 macOS。对于 Windows，请[在该机器上安装 LeapMux](/docs/machines/outbound-worker/)。
- **“is mounted noexec”或“is not writable”：**\ 在[高级选项](/docs/machines/ssh-options/#advanced-options)的 **Remote dir** 中选择其他文件夹。
- **“direct transport mode requires a valid http(s) Hub URL”：**\ LeapMux 没有该机器可以访问的地址。请将 **Transport** 设置为 **Auto**，或者[添加地址](/docs/machines/ssh-options/#direct-in-solo-mode)。
- **“identity_file … must reside inside …”：**\ 将私钥移到 `~/.ssh` 中，或者在 SSH 配置中设置 `IdentityFile`。

### LeapMux Desktop 不询问密码 {#leapmux-desktop-does-not-ask-for-a-password}

打开 **Preferences → Desktop → Interactive SSH authentication**。其中的 **Diagnostics** 部分显示 LeapMux 检测到的内容。

- **交互式询问已关闭：**\ 开启 **Enable interactive SSH prompts**。同时确认该机器的选项中 **Require non-interactive SSH only** 已关闭。
- **OpenSSH 版本低于 8.5：**\ 更新 OpenSSH，然后点击 **Refresh**。
- **“SSH agent: Not detected”：**\ 从桌面启动的应用不一定能获得 `SSH_AUTH_SOCK`。请在 `~/.ssh/config` 中设置 `IdentityAgent`，或者在登录 shell 的配置文件中导出 `SSH_AUTH_SOCK`。然后点击 **Refresh**。这同样适用于 1Password、Secretive 和 Bitwarden 的 SSH agent。
- **Linux 上没有用于保存密码的选项：**\ LeapMux 需要 `secret-tool` 程序和正在运行的密码存储区服务，例如 GNOME Keyring。

### LeapMux 再次要求输入已保存的密码 {#leapmux-asks-again-for-a-saved-password}

只有当服务器密钥和询问内容都相同时，LeapMux 才会使用已保存的密码。服务器拒绝该密码一次后，LeapMux 就不会再次发送该密码。请点击 **Sign In**，然后再次输入密码。如需删除旧密码，请在该机器的菜单中选择 **Forget Saved Password**。

### Web 应用提示无法运行 SSH {#the-web-app-says-that-it-cannot-run-ssh}

浏览器无法运行 `ssh`。[选择运行 ssh 的机器](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)介绍了添加此类机器的三种方法。

### 移除机器后，我的远程智能体停止运行 {#my-remote-agents-stopped-after-i-removed-a-machine}

**Remove SSH Host…**\ 还会结束智能体，除非您取消勾选 **Deregister linked LeapMux Worker**。如果只想关闭连接，请选择 **Disconnect SSH**。

## 页面可以加载，但终端无法连接 {#the-page-loads-but-terminals-do-not-connect}

应用可以在代理的地址上打开，但终端始终为空，其他窗口中的更改也不会显示。这说明代理没有正确转发 WebSocket 连接。

在服务器上，使用 `leapmux daemon hub logs` 查看 Hub 的日志：

- **`websocket upgrade failed` 与 `is not authorized for Host`：**\ 代理更改了 `Host` 标头，或移除了其中的端口。请原样传递该标头。如果 nginx 使用 443 以外的端口，请使用 `$http_host` 代替 `$host`。
- **没有任何消息：**\ 代理没有转发该连接。请比较您的文件与[经过测试的文件](/docs/self-hosting/reverse-proxy/)。

## Hub 在代理后面时，我需要反复登录 {#i-must-sign-in-again-and-again-behind-a-proxy}

1. 查看浏览器中的地址。如果 **Secure cookies** 已开启，或者 **Public base URL** 是同一主机的 `https://` 地址，则只能在以 `https://` 开头的地址上登录。在 `http://` 地址上，浏览器会拒绝 cookie。
2. 执行[配置三项 Hub 设置的步骤](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies)。请遵循该步骤中的顺序。完成后，所有人都必须重新登录一次。
3. 如果登录状态只在几天未使用后才失效，请延长[会话时长](/docs/self-hosting/configuration-reference/#hub-settings)。

## 所有会话都显示代理的地址 {#all-sessions-show-the-address-of-the-proxy}

会话列表中所有人显示的都是同一个地址，或者某个用户输入错误密码后，其他用户也被阻止登录。这说明 Hub 尚未信任您的代理。

1. 在 **Preferences → Administration → Network Access → Trusted reverse proxies** 中添加代理的地址。对于容器中的 Hub，该地址是 [Docker 网络的网关](/docs/self-hosting/reverse-proxy/#other-setups)。如果 **Secure cookies** 已关闭，且 **Public base URL** 不使用 `https://`，则在此更改之后，所有通过该代理使用 LeapMux 的人都必须重新登录。
2. 如果没有任何变化，请检查代理写入的是哪种标头。Hub 会读取 `X-Forwarded-For`，除非您在同一页面的 **Header of the trusted proxies** 中选择了 `Forwarded`。如果代理只写入另一种标头，Hub 就无法得知任何用户的地址。

## 相关页面 {#related}

- [您的机器（Worker）](/docs/machines/workers/)：每种状态和每个按钮的含义。
- [解决服务与容器问题](/docs/troubleshooting/services-and-containers/)：Hub 或 Worker 无法启动。
- [解决登录与数据问题](/docs/troubleshooting/auth-and-data/)：账户、通行密钥和数据库。
