---
title: "安装 LeapMux"
description: "在 macOS、Windows 和 Linux 上安装 LeapMux Desktop 或 leapmux 命令。了解系统要求，以及首次打开、更新和卸载的方法。"
type: docs
weight: 3
source_blob: 9cf69debdc6eccdd683d890207253298ae5b447b
---

本页介绍在电脑上安装 LeapMux 的所有方式。如需在安装后立即启动第一批智能体，请按照[快速入门](/docs/getting-started/quick-start/)操作。

- **LeapMux Desktop：**\ 拥有独立窗口的应用。对于您平时使用的电脑，请选择此方式。
- **`leapmux` 命令：**\ LeapMux 在后台运行，您在网页浏览器中使用它。对于服务器，或者必须在没有打开应用时也能运行智能体的电脑，请选择此方式。

两者显示相同的界面。详细比较请参阅[选择部署方式](/docs/getting-started/choose-a-setup/)。

## 系统要求 {#requirements}

| 系统 | LeapMux Desktop | `leapmux` 命令 |
| --- | --- | --- |
| macOS（Apple 芯片） | 支持 | 支持 |
| macOS（Intel 芯片） | 不支持 | 仅支持[从源代码构建](#other-ways-to-install) |
| Windows（x64） | 支持 | 支持 |
| Linux（x64 或 ARM64） | 支持 | 支持 |

此外还需要：

- 至少一个[支持的编程智能体](/agents/)，并且已在运行它的电脑上安装和登录。LeapMux 不会安装任何智能体。在 Windows 上，请将智能体直接安装在 Windows 中，因为 LeapMux 找不到仅存在于 WSL 中的智能体。
- Git（如果您希望为每个智能体提供单独的 worktree）。

## 安装 LeapMux Desktop {#install-leapmux-desktop}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [下载 `.dmg` 文件](/download/#macos)并打开。
2. 将 **LeapMux Desktop** 拖到“应用程序”（Applications）文件夹。

如果使用 [Homebrew](https://brew.sh/)，请改为运行以下命令：

{{< install-command kind="homebrew-desktop" >}}
{{< /tab >}}

{{< tab name="Windows" >}}
1. [下载 `.msi` 文件](/download/#windows)。
2. 安装程序没有代码签名。如需在运行前检查该文件，请在下载文件所在的文件夹中打开 PowerShell，并计算其 SHA-256 校验和：

   ```powershell
   Get-FileHash .\LeapMuxDesktop_*_x64.msi
   ```

   `Hash` 下方的值必须与[下载页面](/download/#windows)上的校验和相同。字母大小写不影响比较。
3. 运行该文件。它会为您的账户安装 LeapMux，无需管理员权限。如果 Windows 发出未知发布者的警告，点击“更多信息”（More info），然后点击“仍要运行”（Run anyway）。

安装程序还会将 `leapmux` 命令添加到 `PATH`。
{{< /tab >}}

{{< tab name="Linux" >}}
LeapMux Desktop 需要 2.39 或更高版本的 glibc（系统的 C 库）。Ubuntu 24.04、Debian 13 及其更高版本均满足此要求。如需查看系统的 glibc 版本，请运行 `ldd --version`。在较旧的系统上，请改为[安装 `leapmux` 命令](#install-the-leapmux-command)，并在网页浏览器中使用 LeapMux。该命令不需要 glibc。

有两种安装包，[均可下载](/download/#linux)：

- **`.deb`，适用于 Debian 和 Ubuntu：**\ 此安装包还会安装 `leapmux` 命令。在下载文件所在的文件夹中运行：

  ```sh
  sudo apt install ./leapmux-desktop_*.deb
  ```

- **`.AppImage`，适用于其他发行版：**\ 一个无需安装即可运行的文件。在下载文件所在的文件夹中运行：

  ```sh
  chmod +x leapmux-desktop_*.AppImage
  ./leapmux-desktop_*.AppImage
  ```

  如果 AppImage 提示找不到 `fusermount`，请在第二条命令中添加 `--appimage-extract-and-run` 选项。

AppImage 不包含 `leapmux` 命令。您的智能体可以工作，但无法启动其他智能体或向其他智能体发送消息，[Agent Skills](/docs/cli/agent-skills/) 也无法使用。如需使用这些功能，还需要[安装 `leapmux` 命令](#install-the-leapmux-command)。
{{< /tab >}}
{{< /tabs >}}

## 首次打开 LeapMux Desktop {#open-leapmux-desktop-for-the-first-time}

{{< screenshot src="launcher-view" alt="LeapMux Desktop 的启动界面，包含 Solo 和 Distributed 卡片" caption="启动界面。Solo 会在这台电脑上运行所有组成部分。" >}}

点击 **Solo**，在这台电脑上启动 LeapMux。在 macOS 上，如果应用请求访问权限，请向 **LeapMux Desktop** [授予“完全磁盘访问权限”（Full Disk Access）](/docs/getting-started/operating-system-permissions/#full-disk-access)。还可以开启 **Computer Use**。点击 **Launch**，让应用重启一次。

如需使用团队的 Hub，请点击 **Distributed**。输入 **Hub URL**，然后点击 **Connect**。如需更改选择，请点击 **Back** 或按 `Escape`。

LeapMux 会记住您的选择。如需之后更改，请点击左上角的 **Menu** 按钮，然后选择 **Switch Mode…**。

在 macOS 上，应用不会为您自己的终端安装 `leapmux` 命令。如需添加该命令，请打开 **Preferences → Developer Tools**，然后开启 **Terminal** 开关。这些工具的说明请参阅[设置开发者工具](/docs/cli/developer-tools/)。

## 安装 `leapmux` 命令 {#install-the-leapmux-command}

在 macOS 和 Linux 上，安装脚本会下载程序、检查其 SHA-256 校验和，并将 `leapmux` 及其简称 `lmx` 安装到 `~/.local/bin`。在 macOS 上，这两个命令都指向该文件夹中 `LeapMux Service.app` 内的同一个可执行文件。更新时，原来独立的可执行文件会被替换为链接。该应用包含 LeapMux Computer Use。在 Linux 上，安装程序会将 `leapmux-computer-use` 安装到这两个命令所在的目录：

{{< install-command kind="install-script" >}}

运行脚本之前，可以先[阅读其内容](/install.sh)。以下三个变量可以改变脚本的行为。请为 `sh` 设置这些变量，例如 `curl … | LEAPMUX_CHANNEL=prerelease sh`：

- `LEAPMUX_INSTALL_DIR` 为程序指定其他文件夹。
- `LEAPMUX_CHANNEL` 选择 `stable` 或 `prerelease`。如果不设置，脚本会安装最新的稳定版；在尚未发布稳定版时，则安装最新的预发布版。
- `LEAPMUX_VERSION` 安装某个特定版本：可以是 `1.2.3` 这样的版本号，也可以是 `prerelease-20261222-083440` 这样的预发布版标签。请在[版本列表](https://github.com/leapmux/leapmux/releases)中查找。预发布版只保留最新的三个。请勿将此变量与 `LEAPMUX_CHANNEL` 同时使用。

如果使用 [Homebrew](https://brew.sh/)，请改为运行以下命令：

{{< install-command kind="homebrew-cli" >}}

在 Windows 上，或者不使用脚本时，请[使用压缩包](/download/#install-from-an-archive)。

检查安装是否成功：

```sh
leapmux --version
```

然后启动 LeapMux，并回答它的两个问题：

```sh
leapmux up
```

[快速入门](/docs/getting-started/quick-start/#install-and-open-leapmux)说明了这两个问题，以及首次在浏览器中访问的步骤。如果要设置供多人使用的服务器，请继续阅读[选择部署方式](/docs/getting-started/choose-a-setup/#a-team)。

## 更新 {#update}

LeapMux 不会自动更新。更新会停止当时正在工作的智能体。您的工作空间和对话通常会保留。

{{< callout type="warning" >}}
LeapMux 是预发布软件，新版本可能无法读取旧版本的数据库。如果需要保留对话，请在更新前退出 LeapMux 或运行 `leapmux down`，然后复制文件夹 `~/.local/share/leapmux/solo`。在 Windows 上，该文件夹是 `%LOCALAPPDATA%\leapmux\data\solo`。
{{< /callout >}}

- **LeapMux Desktop：**\ 退出应用，下载最新的安装程序，然后覆盖旧版本进行安装。如果使用 Homebrew，请运行 `brew upgrade`。
- **`leapmux` 命令：**\ 再次运行安装脚本，或者运行 `brew upgrade`。然后重新启动 LeapMux，因为旧版本仍在运行：

  ```sh
  leapmux down
  leapmux up
  ```

对于服务器，请先阅读[升级、备份与移除](/docs/self-hosting/upgrade-backup-remove/)。该页面说明了备份方法、各台机器的升级顺序，以及如何退回旧版本。

每个 Homebrew 软件包属于一个发布渠道。带有 `@prerelease` 后缀的软件包只提供预发布版。如需切换到稳定版渠道，请先卸载该软件包，再安装另一个软件包。

## 卸载 {#remove}

1. 移除 LeapMux 存储在自身文件夹之外的内容：
   - **Developer Tools：**\ 在 **Preferences → Developer Tools** 中，关闭 **Terminal** 和 **Coding agents**。
   - **Start at login：**\ 在 LeapMux Desktop 中，打开 **Preferences → Desktop**，然后关闭 **Start at login**。如果您在其他电脑上使用同一个账户，请先在该设置旁选择 **Override on This Device**。这样，其他电脑会保留该设置。
   - **已保存的 SSH 密码和密码短语：**\ 在操作系统的密码存储区中，例如 macOS 钥匙串（Keychain），删除 `LeapMux SSH Credentials` 的条目。
2. 如果使用 `leapmux up`，停止 LeapMux 并移除其后台服务：

   ```sh
   leapmux down
   leapmux daemon solo disable
   ```

3. 退出 LeapMux Desktop，然后卸载程序：
   - **macOS：**\ 将 **LeapMux Desktop** 移到“废纸篓”（Trash）。如果开启过 Computer Use，每个 Worker 的数据目录中都会保留一份 **LeapMux Computer Use** 副本。如需只删除该副本，请删除该目录中的 `LeapMux Computer Use.app`。在 Solo 模式下，Worker 的默认数据目录为 `~/.local/share/leapmux/solo/worker`。如需撤销访问权限，请在“系统设置”（System Settings）中关闭[两项权限](/docs/getting-started/operating-system-permissions/#computer-use)。
   - **Windows：**\ 在 Windows 设置中卸载 **LeapMux Desktop**。
   - **Debian 和 Ubuntu：**\ 运行 `sudo apt remove leapmux-desktop`。
   - **`.AppImage`：**\ 删除该文件。
   - **安装脚本：**\ 从 `~/.local/bin` 中删除 `leapmux` 和 `lmx`。在 macOS 上，还要删除 `LeapMux Service.app`。在 Linux 上，还要删除 `leapmux-computer-use`。
   - **Homebrew：**\ 运行 `brew uninstall`，并加上软件包的名称。在 Mac 上卸载其中一个软件包时，另一个软件包和两者共享的数据都会保留。
4. 如需同时删除工作空间、对话和日志，请删除数据文件夹。此步骤无法撤销。
   - **macOS 和 Linux：**\ `~/.config/leapmux`、`~/.local/share/leapmux`、`~/.local/state/leapmux` 和 `~/.cache/leapmux`
   - **Windows：**\ `%APPDATA%\leapmux` 和 `%LOCALAPPDATA%\leapmux`

   如果只想删除 LeapMux Desktop 的日志，请删除 `~/.local/state/leapmux` 中的 `desktop/logs` 文件夹。在 Windows 上，该文件夹位于 `%LOCALAPPDATA%\leapmux\state` 中。
5. LeapMux Desktop 的窗口会保留您查看过的消息和代码的副本。还需要删除以下文件夹：
   - **macOS：**\ `~/Library/WebKit/dev.leapmux.desktop` 和 `~/Library/Caches/dev.leapmux.desktop`
   - **Linux：**\ `~/.local/share/dev.leapmux.desktop`
   - **Windows：**\ `%LOCALAPPDATA%\dev.leapmux.desktop`

如果您在网页浏览器中使用过 LeapMux，请在该浏览器中清除 LeapMux 地址的网站数据。

LeapMux 创建的 worktree 是普通的 git worktree。它们会一直保留在磁盘上，直到您将其删除。

## 其他安装方式 {#other-ways-to-install}

- **容器：**\ [在容器中运行](/docs/self-hosting/containers/)介绍了用于服务器的镜像。镜像不包含编程智能体，因此您必须自行添加。
- **从源代码构建：**\ [CONTRIBUTING.md](https://github.com/leapmux/leapmux/blob/main/CONTRIBUTING.md) 列出了所需的工具和构建命令。

## 如果出现问题 {#if-something-goes-wrong}

- **无法在启动界面上继续操作，或者应用无法打开：**\ 请参阅[解决 LeapMux Desktop 问题](/docs/troubleshooting/desktop-app/)。
- **终端找不到 `leapmux`：**\ 打开一个新的终端窗口。如果仍然找不到，请将安装脚本输出的文件夹添加到 `PATH`。
- **`leapmux up` 无法启动：**\ 请参阅[解决服务与容器问题](/docs/troubleshooting/services-and-containers/)。
