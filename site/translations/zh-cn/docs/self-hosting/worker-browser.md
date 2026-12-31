---
title: "Worker 上的浏览器支持"
description: "为使用浏览器标签页准备机器：Worker 运行哪个浏览器、各平台和容器需要什么、页面可以访问什么，以及可以设置的限制。"
type: docs
weight: 8
source_blob: ecab471f82766016e467c9932828294907c8de81
---

[浏览器标签页](/docs/workspace/browser/)需要其 Worker 上有浏览器。当有人打开第一个浏览器标签页时，Worker 会下载浏览器，因此在 macOS 和 Windows（x64）上无需执行任何操作。在 Linux 上，浏览器还需要系统库，而容器需要包含浏览器的镜像。本页介绍如何准备这样的机器、页面可以访问什么，以及如何设置限制。

## 运行哪个浏览器 {#which-browser-runs}

Worker 运行以下浏览器之一：

1. 您通过 `--browser-executable <path>` 设置的浏览器。
2. 如果未设置，则运行一个固定版本的 Chrome for Testing。Worker 会下载它（约 200 MB），根据已知的 SHA-256 校验和进行检查，并将其保存在 `~/.cache/leapmux/browser/chrome/` 中。在 Windows 上，该目录为 `%LOCALAPPDATA%\leapmux\cache\browser\chrome`。

Worker 绝不会运行它在机器上找到的 Chrome、Chromium 或 Edge。Chrome for Testing 是一个独立的应用程序，您的组织为 Chrome 设置的策略对它不适用。

## 准备机器 {#prepare-the-machine}

| 平台 | 准备工作 |
| --- | --- |
| macOS，以及 x64 架构的 Windows | 无 |
| Debian 和 Ubuntu（x64 或 arm64） | 按照下面的步骤操作 |
| 其他使用 glibc 的 Linux，例如 Fedora | 安装该发行版中 Chromium 软件包的依赖项 |
| Alpine Linux | 运行 `apk add chromium`，然后设置 `--browser-executable /usr/bin/chromium` |
| 容器 | 使用 `-browser` 镜像，请参阅[容器](#containers) |
| 任何其他平台 | 安装 Chromium 或 Chrome，然后设置 `--browser-executable <path>` |

在 Debian 和 Ubuntu 上，请在 Worker 所在的机器上，以运行 Worker 的用户身份运行以下命令：

1. 先下载浏览器，因为下一步需要读取其库列表。

   ```sh
   leapmux daemon worker browser install
   ```

2. 安装浏览器所需的库。此命令需要 `sudo`。

   ```sh
   sudo apt-get install --no-install-recommends $(leapmux daemon worker browser deps)
   ```

3. 按照 Worker 的方式启动一次浏览器。该命令会输出浏览器的版本，或浏览器无法启动的原因。

   ```sh
   leapmux daemon worker browser check
   ```

4. 如果检查结果显示沙盒存在问题，请继续阅读下一节。

如果使用 `install --dir <path>` 将浏览器安装到其他目录，还要将该命令输出的路径提供给 `--browser-executable`。Worker 不会自行在该目录中找到浏览器。

### Ubuntu 23.10 及更高版本上的沙盒 {#the-sandbox-on-ubuntu-2310-and-later}

浏览器在沙盒中运行每个页面，使有害页面无法访问机器的其余部分。对于并非来自软件包的浏览器，Ubuntu 23.10 及更高版本会阻止此沙盒（`kernel.apparmor_restrict_unprivileged_userns=1`）。此时，浏览器无法启动。

请为该浏览器添加 AppArmor 配置文件，以允许其使用沙盒。该配置文件的说明，请参阅 Chromium 的指南 [AppArmor User Namespace Restrictions](https://chromium.googlesource.com/chromium/src/+/main/docs/security/apparmor-userns-restrictions.md)。浏览器的路径包含其版本，因此请编写适用于 `~/.cache/leapmux/browser/chrome/` 下所有版本的配置文件。

{{< callout type="warning" >}}
**不要为了省事而关闭沙盒。**\ 没有沙盒时，有害页面可以利用浏览器的漏洞，以 Worker 用户的身份运行命令。随后，它可以读取该用户的代码和凭据。请仅在容器中或沙盒无法运行的环境中使用 `--browser-no-sandbox`。
{{< /callout >}}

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

- **“Chrome for Testing needs libraries that this system lacks”：**\ 运行标签页中显示的命令，或执行[准备机器](#prepare-the-machine)中的步骤 2。
- **有关 AppArmor 和 `kernel.apparmor_restrict_unprivileged_userns=1` 的文字：**\ 请参阅 [Ubuntu 23.10 及更高版本上的沙盒](#the-sandbox-on-ubuntu-2310-and-later)。
- **“The browser refuses to run as root with its sandbox”：**\ 以 `root` 以外的用户身份运行 Worker。
- **“No browser is installed, and --browser-download=false forbids the download”：**\ 运行 `leapmux daemon worker browser install`，或设置 `--browser-executable`。
- **New Browser 按钮处于禁用状态：**\ 将鼠标指针移到该按钮上即可查看原因。只有当没有任何在线的 Worker 能够运行浏览器时，LeapMux 才会禁用该按钮。

解决问题后，在标签页中点击 **Check Again**。

## 相关页面 {#related}

- [浏览器标签页](/docs/workspace/browser/)：用户如何使用浏览器标签页。
- [让智能体使用浏览器](/docs/cli/agent-browser/)：智能体可以读取什么和执行什么。
- [信任模型](/docs/security/trust-model/)：机器上的智能体可以访问什么。
