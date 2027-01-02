---
title: "Worker 上的浏览器支持"
description: "为使用浏览器标签页准备机器：Worker 运行哪个浏览器、各平台和容器需要什么、页面可以访问什么，以及可以设置的限制。"
type: docs
weight: 8
source_blob: 360ed08422231d592e1cd8270ea38cab47bfef9c
---

[浏览器标签页](/docs/workspace/browser/)需要其 Worker 上有浏览器。当有人打开第一个浏览器标签页时，Worker 会下载浏览器，因此在 macOS 和 Windows（x64）上无需执行任何操作。在 Linux 上，浏览器还需要系统库，而容器需要包含浏览器的镜像。本页介绍如何准备这样的机器、页面可以访问什么，以及如何设置限制。

## 运行哪个浏览器 {#which-browser-runs}

Worker 运行以下浏览器之一：

1. 您通过 `--browser-executable <path>` 设置的浏览器。
2. 如果未设置，则运行一个固定版本的 Chrome for Testing。Worker 会下载它（约 200 MB），根据已知的 SHA-256 校验和进行检查，并将其保存在 `~/.cache/leapmux/browser/chrome/` 中。在 Windows 上，该目录为 `%LOCALAPPDATA%\leapmux\cache\browser\chrome`。

Worker 绝不会自动选择机器上已安装的 Chrome、Chromium 或 Edge。Chrome for Testing 是一个独立的应用程序，您的组织为 Chrome 设置的策略对它不适用。

## 准备机器 {#prepare-the-machine}

| 平台 | 准备工作 |
| --- | --- |
| macOS，以及 x64 架构的 Windows | 无 |
| Debian 和 Ubuntu（x64 或 arm64） | 按照下面的步骤操作 |
| 其他使用 glibc 的 Linux，例如 Fedora | 安装该发行版中 Chromium 软件包的依赖项 |
| Alpine Linux | 运行 `apk add chromium`，然后设置 `--browser-executable /usr/bin/chromium` |
| 容器 | 使用 `-browser` 镜像，请参阅[容器](#containers) |
| 任何其他平台 | 安装 Chromium 或 Chrome，然后设置 `--browser-executable <path>` |

在 Debian 和 Ubuntu 上，使用运行 Worker 的账户在 Worker 所在的机器上打开终端。运行以下命令，下载 Chrome for Testing、安装缺少的库、设置沙盒并检查浏览器能否启动。

```sh
leapmux daemon worker browser setup
```

浏览器标签页显示设置命令时，点击 **Run in Terminal** 即可在该 Worker 上运行命令，也可以点击 **Copy** 复制命令后自行运行。终端会在标签页旁的浮动窗口中打开，命令完成后，标签页会自动重新检查。在手机上，终端会在同一 tile 中打开，返回该标签页时会重新检查。

回答 **Yes** 前，先查看命令将对系统做哪些更改。如果拒绝更改，或运行时没有终端，设置程序会输出需要您自行运行的命令。重新运行设置命令，检查结果。检查成功时，命令会输出浏览器版本。

如果使用了 `browser install --dir <path>`，请向 `browser setup --dir` 传入同一目录。将设置命令输出的可执行文件路径传给 `--browser-executable`。如果没有指定 `--dir`，设置程序会检查您明确指定的浏览器，不会替换它。

### Ubuntu 23.10 及更高版本上的沙盒 {#the-sandbox-on-ubuntu-2310-and-later}

Ubuntu 可以限制 Chrome 沙盒所需的用户命名空间。在有此限制的系统上，LeapMux Desktop 的 `.deb` 包会安装默认的 AppArmor 配置文件。如果通过其他方式安装或使用自定义缓存目录，请在 Worker 所在的机器上运行 `leapmux daemon worker browser setup`。

该配置文件允许 Chrome for Testing 以及 LeapMux 浏览器目录下路径匹配的任何其他程序创建用户命名空间。有关移除配置文件的命令和卸载 `.deb` 包的影响，请参阅 [Ubuntu 上的浏览器标签页](/docs/getting-started/operating-system-permissions/#browser-tabs-on-ubuntu)。

### 运行浏览器的其他方式 {#other-ways-to-run-the-browser}

**优先使用已安装的 Google Chrome 或 Chromium。** 这样可以保持沙盒开启。LeapMux 测试的是特定版本的 Chrome for Testing。您安装的版本可能不同。LeapMux 需要 Chrome 或 Chromium，因此无法使用 Firefox。我们尚未测试 snap 版 Chromium。

1. 在 Worker 所在的机器上找到可执行文件。在 Ubuntu 24.04 和 26.04 上，建议使用 Google Chrome 软件包安装 Chrome。它的沙盒无需 LeapMux 的 AppArmor 配置文件即可运行。
2. 在下表列出的相应配置文件中添加该路径。例如，使用 `browser_executable: /opt/google/chrome/chrome`。
3. 按照表中的说明重启，然后重新打开浏览器标签页。

**关闭沙盒**

{{< callout type="warning" >}}
没有沙盒时，有害页面可以利用浏览器漏洞，以运行 Worker 的账户执行命令，进而读取该账户的代码和凭据。请仅在容器中或沙盒无法运行的环境中关闭沙盒。
{{< /callout >}}

将 `browser_no_sandbox: true` 添加到与您的部署方式对应的配置文件中。如果使用容器，请改用环境变量。

| 部署方式 | 配置文件或环境变量 | 重启方法 |
| --- | --- | --- |
| Worker 服务 | `~/.config/leapmux/worker/worker.yaml` | 运行 `leapmux daemon worker restart`。 |
| 通过 `leapmux up` 启动的 Solo 服务 | `~/.config/leapmux/solo/solo.yaml` | 运行 `leapmux daemon solo restart`。 |
| Solo 模式下的 LeapMux Desktop | `~/.config/leapmux/solo/solo.yaml` | 从托盘图标或菜单栏图标的菜单中选择 **Quit LeapMux**，然后重新打开 LeapMux Desktop。如果只关闭窗口，Worker 可能会继续运行。 |
| 容器 | Worker 使用 `LEAPMUX_WORKER_BROWSER_NO_SANDBOX=true`，Solo 模式使用 `LEAPMUX_HUB_BROWSER_NO_SANDBOX=true` | 使用新的环境变量重新创建容器。 |

在 Windows 上，将 `~/.config` 替换为 `%APPDATA%`。自定义路径请参阅[配置](/docs/self-hosting/configuration/)。

如果使用服务，可以不修改配置文件，直接运行 `leapmux daemon worker restart --browser-no-sandbox` 或 `leapmux daemon solo restart --browser-no-sandbox`。服务会保存此标志，其优先级高于配置文件中的设置。如需重新开启沙盒，请在重启时加上 `--browser-no-sandbox=false`。

在 Distributed 模式下，LeapMux Desktop 的本地 Worker 没有这两项设置。在 Ubuntu 上，请在这台机器上运行 `leapmux daemon worker browser setup`，然后返回浏览器标签页。

### 容器 {#containers}

请使用标签以 `-browser` 结尾的 LeapMux 镜像。它包含浏览器、浏览器所需的库，以及中文、日文、韩文和 emoji 字体。使用默认设置的容器无法运行浏览器的沙盒，因此该镜像关闭了沙盒。这样，有害页面可以访问容器中的所有内容。请参阅[在容器中运行](/docs/self-hosting/containers/)。

在您的自定义镜像中，请安装浏览器，并使用 `--browser-no-sandbox` 运行 Worker。

## 设置选项 {#set-an-option}

每个选项都可以通过 `leapmux daemon worker start` 的标志、配置文件中的键或环境变量进行设置。设置后，请重启 Worker。Solo 模式内置的 Worker 从 `solo.yaml` 读取相同的键。[配置参考](/docs/self-hosting/configuration-reference/)列出了所有形式和默认值。

| 目的 | 选项 |
| --- | --- |
| 在此 Worker 上关闭浏览器标签页功能 | `--browser-enabled=false` |
| 禁止下载浏览器 | `--browser-download=false` |
| 运行其他浏览器 | `--browser-executable <path>` |
| 让未使用的浏览器继续运行超过 15 分钟 | `--browser-idle-timeout 4h` |
| 允许多于或少于 16 个浏览器标签页 | `--browser-max-sessions 32` |
| 在这台 Mac 上从不提供浏览器窗口 | `--browser-window off` |

在 Distributed 模式下，LeapMux Desktop 在您的电脑上运行的 Worker 使用默认值。它没有任何浏览器选项。

## 页面可以访问什么 {#what-a-page-can-reach}

Worker 能够访问的内容，页面都能访问，因为每个连接都从 Worker 发起：

- **允许：**\ Worker 的 `localhost`、Worker 的专用网络和互联网。
- **拒绝：**\ 链路本地地址（包括云提供商的元数据地址 `169.254.169.254`）、这些元数据服务的名称，以及多播地址。

因此，页面可以打开无需登录的内部服务。请确保在 Worker 所在的网络中，智能体及其页面能够访问的所有内容，都是允许它们使用的。

另有三条规则适用于每个浏览器标签页：

- **主机名的地址类型保持不变。**\ 如果某个公网主机名后来指向 `localhost` 或专用网络，Worker 会拒绝连接。这可以阻止一种称为 DNS 重绑定（DNS rebinding）的攻击。
- **不使用 UDP：**\ 浏览器既不使用 QUIC，也不为 WebRTC 使用 UDP 连接。
- **不自行产生流量：**\ Worker 会禁止 Chrome for Testing 自行向 Google 发送请求。

### 使用 HTTP 代理时 {#behind-an-http-proxy}

浏览器使用 Worker 的 `HTTPS_PROXY` 或 `HTTP_PROXY` 变量中的代理。除 `localhost` 和 Worker 自身的地址外，浏览器对所有主机都使用该代理。如需直接访问专用网络中的主机，请将其列在 `NO_PROXY` 中。

负责解析每个主机名的是代理，而不是 Worker。Worker 无法检查这些地址，因此请将代理配置为拒绝页面不得访问的主机。

### 另一个 Worker 的网络 {#the-network-of-another-worker}

用户可以在一个 Worker 上运行浏览器，并从该用户的另一个 Worker 发起浏览器的连接。此时，由另一个 Worker 应用本节中的规则。它不需要浏览器，并且在其上设置 `--browser-enabled=false` 不会阻止这种用法。如需阻止，请在该 Worker 上[关闭您的其他 Worker 的访问权限](/docs/self-hosting/managing-workers/#refuse-your-other-workers)。

## 浏览器占用的资源 {#what-a-browser-uses}

一个共享浏览器为一个 Worker 的所有临时浏览器标签页提供服务。每个处于活动状态的持久化 profile 都会运行独立隔离的 Chromium 进程，并在 Worker 的数据目录下使用专用的 `--user-data-dir`。浏览器进程会在有人打开标签页时启动，并在连续 15 分钟没有标签页处于使用状态后停止。粗略估计，16 个标签页约占用 1.3 GB 内存。

- **标签页数量：**\ Worker 允许 16 个浏览器标签页。从 Worker 启动后首次使用某个标签页起，直到该标签页关闭，Worker 都会将其计算在内，即使其浏览器已停止。
- **持久化 profile：**\ profile 目录位于 Worker 的数据目录下，在浏览器因空闲而停止、崩溃或 Worker 重启后仍会保留。只有在您删除 profile 时，LeapMux 才会删除其 profile 目录。使用持久化 profile 的标签页保留与临时标签页完全相同的网络、上传、导航和控制权交接保护。
- **录制内容：**\ 一个 Worker 的所有录制内容最多占用 500 MB。此限制无法更改。
- **标签页的文件：**\ 标签页的下载内容和录制内容会保留在 Worker 的数据目录中，直到标签页关闭，重启后也不例外。

浏览器崩溃后，只有当有人使用标签页时才会重新启动。

## Mac 上的浏览器窗口 {#the-browser-window-on-a-mac}

在 macOS 上，用户可以在机器显示屏上的窗口中显示页面。`--browser-window` 设置有三个值：

- `auto` 是默认值，为 LeapMux Desktop 以及 Solo 模式和 dev 模式提供窗口，但不为独立 Worker 提供。
- `on` 为每个 Worker 提供窗口。
- `off` 从不提供窗口。

在 Linux 和 Windows 上，无论使用哪个值，浏览器都没有窗口。如果 Mac 没有已登录的显示会话，例如只能通过 SSH 访问的 Mac，浏览器会以无窗口方式运行。

## 如果出现问题 {#if-something-goes-wrong}

浏览器标签页会显示 **This Worker cannot run a browser** 及其原因。最常见的原因如下：

- **“Chrome for Testing needs libraries that this system lacks”：**\ 运行标签页中显示的命令，或按照[准备机器](#prepare-the-machine)中的步骤操作。
- **有关 AppArmor 和 `kernel.apparmor_restrict_unprivileged_userns=1` 的文字：**\ 请参阅 [Ubuntu 23.10 及更高版本上的沙盒](#the-sandbox-on-ubuntu-2310-and-later)。
- **“The browser refuses to run as root with its sandbox”：**\ 以 `root` 以外的用户身份运行 Worker。
- **“No browser is installed”：**\ 运行 `leapmux daemon worker browser install`，或设置 `--browser-executable`。
- **New Browser 按钮处于禁用状态：**\ 将鼠标指针移到该按钮上即可查看原因。只有当没有任何在线的 Worker 能够运行浏览器时，LeapMux 才会禁用该按钮。

返回浏览器标签页时，LeapMux 会自动重新检查。如果一直开着该标签页，请点击 **Check Again**。

## 相关页面 {#related}

- [浏览器标签页](/docs/workspace/browser/)：用户如何使用浏览器标签页。
- [让智能体使用浏览器](/docs/cli/agent-browser/)：智能体可以读取什么和执行什么。
- [信任模型](/docs/security/trust-model/)：机器上的智能体可以访问什么。
