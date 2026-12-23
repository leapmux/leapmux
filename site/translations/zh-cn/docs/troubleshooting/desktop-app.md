---
title: "解决 LeapMux Desktop 问题"
description: "解决 LeapMux Desktop 中 Connect 始终不可点击、启动界面显示错误、智能体随窗口一起停止，或缺少 leapmux 命令等问题。"
type: docs
weight: 1
source_blob: 4e3e5fc670d8ecc6278343ab4fced998ed59a90e
---

如果 LeapMux Desktop 无法启动、无法连接，或者使您的智能体停止运行，请参阅本页。所有检查都要在出现问题的电脑上执行。

**启动界面**是 LeapMux Desktop 的第一个界面，其中包含 **Solo** 和 **Distributed** 两张卡片。

## 启动界面要求授予“完全磁盘访问权限”（macOS） {#the-start-screen-asks-for-full-disk-access-macos}

启动界面显示 **Full Disk Access required** 卡片，并且您无法点击 **Connect**。

在 Solo 模式下，LeapMux Desktop 在这台 Mac 上运行您的智能体，并显示主目录中的文件夹。在您向 LeapMux Desktop 授予访问权限之前，macOS 会阻止访问其中的部分文件夹。

1. 在卡片上点击 **Open System Settings**。系统会打开“完全磁盘访问权限”（Full Disk Access）页面。
2. 在列表中开启 **LeapMux Desktop**。
3. 返回 LeapMux Desktop。片刻之后，它会自动重启，**Connect** 随即可用。

使用 **Distributed** 时不需要此访问权限，因为此时您的智能体在其他机器上运行。例外情况是开启了 **Run local Worker on this device** 设置，此时也会在这台 Mac 上运行智能体。如果缺少此访问权限，**Preferences → Desktop** 会显示一条警告和 **Open Settings** 按钮。授予访问权限后，请退出 LeapMux Desktop，然后重新打开。

## 启动界面提示“the data directory is in use by another instance” {#the-start-screen-says-the-data-directory-is-in-use-by-another-instance}

LeapMux 已在这台电脑上运行，通常是因为您使用 `leapmux up` 启动了它。Solo 模式下的 LeapMux Desktop 与 `leapmux up` 使用相同的数据，因此同一时间只能运行其中一个。

如需查看正在运行的实例，请在终端中输入以下命令：

```sh
leapmux daemon solo status
```

然后选择以下方式之一：

- **保留正在运行的实例。**\ 在启动界面上选择 **Distributed**，输入 `http://127.0.0.1:4327`，点击 **Connect**，然后登录。也可以在网页浏览器中打开此地址。您会看到相同的工作空间。
- **使用 LeapMux Desktop。**\ 此操作会停止正在运行的实例中的智能体和终端。运行以下两条命令，然后再次点击 **Connect**：

  ```sh
  leapmux down
  leapmux daemon solo disable
  ```

  第二条命令会移除后台服务。如果不运行该命令，该服务会在您登录电脑时或电脑启动时再次启动，您会再次看到此错误。

如果 `leapmux daemon solo status` 显示没有正在运行的实例，或者您从未安装 `leapmux` 命令，则说明先前运行的 LeapMux Desktop 仍有一部分在运行。请重启电脑。

## 启动界面提示“cannot reach Hub” {#the-start-screen-says-cannot-reach-hub}

LeapMux Desktop 在您为 **Distributed** 输入的地址上没有找到 Hub。

1. 在这台电脑的网页浏览器中打开同一地址。
2. 如果浏览器没有显示 LeapMux 页面，则说明 Hub 没有运行，或者您的网络无法访问它。请检查您的 VPN，并咨询负责运行该 Hub 的人员。
3. 如果浏览器显示了该页面，请比较这两个地址。如果省略地址的开头部分，LeapMux Desktop 会使用 `https://`。对于没有 HTTPS 的 Hub，请输入完整地址，例如 `http://192.168.1.20:4327`。

## 应用以错误的模式打开，或者连接了错误的 Hub {#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub}

LeapMux Desktop 启动时，会按照您上次的选择进行连接。如需重新选择，请点击 **Menu** 按钮（☰），然后点击 **Switch Mode…**。如果您看到的是 Hub 的登录页面，请点击页面底部的 **Switch Mode…**。随后会显示启动界面。

切换模式会停止 LeapMux Desktop 在这台电脑上运行的智能体和终端。如果其中任何一个仍在工作，LeapMux 会先询问您。

## 关闭窗口后，我的智能体停止运行 {#my-agents-stopped-when-i-closed-the-window}

关闭窗口会退出 LeapMux Desktop，它所运行的智能体也会随之停止。如需避免这种情况，请执行以下操作：

1. 打开 **Preferences → Desktop**。
2. 在 macOS 上开启 **Menu bar icon**，或在 Windows 和 Linux 上开启 **Tray icon**。

此后，关闭窗口只会隐藏窗口。如需再次显示窗口，请在该图标的菜单中选择 **Show LeapMux**。

您的对话不会丢失。打开 LeapMux Desktop，然后选择该智能体的标签页。LeapMux 不会重复执行被中断的轮次。如果您在 composer（聊天的消息输入框）上方看到 **Resume**，请点击它。然后发送一条消息，例如“从中断的地方继续”。其他所有情况（例如睡眠和注销），请参阅[哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)。

## Linux 上没有显示托盘图标 {#the-tray-icon-does-not-appear-on-linux}

**Preferences → Desktop** 在 **Tray icon** 下方显示“LeapMux could not create a tray icon on this desktop”。这说明您的系统缺少用于此类图标的库。

1. 安装该库。在 Debian 和 Ubuntu 上，运行 `sudo apt install libayatana-appindicator3-1`。
2. 在 **Preferences → Desktop** 中，关闭 **Tray icon**，然后重新开启。

在图标出现之前，关闭窗口会退出 LeapMux Desktop。

## 启动器显示“No agents available” {#the-launcher-shows-no-agents-available}

启动器是用于打开标签页的表单。LeapMux Desktop 不会安装智能体，而是查找在这台电脑上您自己的 shell 中可用的智能体。在 Windows 上，此 shell 是 PowerShell，因此 LeapMux 找不到仅安装在 WSL 中的智能体。

在 LeapMux 中打开终端标签页，并在其中启动您的智能体，例如运行 `claude`。如果可以启动，请在启动器的智能体菜单中点击 **Refresh Agents and Models**。如果 shell 找不到该命令，请参阅[解决智能体与终端问题](/docs/troubleshooting/agents-and-terminals/)。

## 终端提示找不到 `leapmux` {#a-terminal-says-that-leapmux-is-not-found}

本节介绍的是您自己的终端，即 LeapMux 之外的终端。具体操作取决于您安装 LeapMux Desktop 的方式：

- **macOS：**\ 打开 **Preferences → Developer Tools**。在这台电脑所在的行中，开启 **Terminal** 列中的开关。然后打开新的终端窗口。
- **Windows，以及 Linux 上的 `.deb` 软件包：**\ 安装程序会添加该命令。请打开新的终端窗口。
- **Linux 上的 `.AppImage` 文件：**\ 该文件不包含此命令，因此 LeapMux 的终端标签页中也没有此命令。请另外[安装 `leapmux` 命令](/docs/getting-started/installation/#install-the-leapmux-command)。

## LeapMux Desktop 无法打开 {#leapmux-desktop-does-not-open}

从终端启动该应用。在 macOS 和 Linux 上，它会在终端中输出错误信息。

{{< tabs >}}
{{< tab name="macOS" >}}
```sh
"/Applications/LeapMux Desktop.app/Contents/MacOS/LeapMux Desktop"
```
{{< /tab >}}
{{< tab name="Linux" >}}
```sh
leapmux-desktop
```

对于 `.AppImage` 文件，请直接运行该文件。如果输出提示找不到 `fusermount`，请添加选项 `--appimage-extract-and-run`。

如果输出包含 ``version `GLIBC_2.39' not found``，则说明您的系统版本过旧，无法运行 LeapMux Desktop。如需了解支持哪些系统，以及在较旧的系统上可以使用什么，请参阅[安装 LeapMux](/docs/getting-started/installation/#install-leapmux-desktop)。
{{< /tab >}}
{{< tab name="Windows" >}}
在 Windows 上，该应用不会在终端中输出任何内容。请改为阅读其[日志文件](#where-the-log-of-leapmux-desktop-is)。然后重新运行[安装程序](/download/#windows)。该应用需要 Microsoft Edge WebView2，如果缺少该组件，安装程序会添加它。
{{< /tab >}}
{{< /tabs >}}

请将输出内容和[日志文件](#where-the-log-of-leapmux-desktop-is)附加到您的[报告](/docs/troubleshooting/#report-a-problem)中。

## LeapMux Desktop 日志的位置 {#where-the-log-of-leapmux-desktop-is}

LeapMux Desktop 每次启动都会写入一个日志文件。在 Solo 模式下，该文件还包含在应用内运行的 Hub 和 Worker 的消息。

如需打开该文件夹，请点击 **Menu** 按钮（☰），选择 **About LeapMux Desktop…**，然后点击 **Open Log Folder**。该对话框还会显示当前文件的路径。启动界面会在错误信息下方显示相同的路径和按钮。

如果应用无法打开，请自行打开该文件夹：

| 系统 | 文件夹 |
| --- | --- |
| macOS 和 Linux | `~/.local/state/leapmux/desktop/logs` |
| Windows | `%LOCALAPPDATA%\leapmux\state\desktop\logs` |

按名称对文件排序时，最新的文件排在最后。LeapMux Desktop 会保留本次启动以及之前 10 次启动的文件。对于每次启动，它会保留约 12 MiB 的日志，存放在以 `.log`、`.log.1` 和 `.log.2` 结尾的文件中。其中，`.log` 文件是三个文件中最新的。

LeapMux 不会将任何密码、令牌或聊天文本写入该文件。但该文件包含文件夹和分支的名称，以及您的 Hub 和隧道的地址。它还包含来自智能体和 Git 的错误消息，而 LeapMux 无法检查其他程序写入的内容。在将该文件发送给他人之前，请先阅读其内容。

### 窗口的消息 {#messages-of-the-window}

日志文件不包含窗口本身的消息，例如渲染聊天界面时发生的错误。这些消息显示在 Web Inspector 中，并且仅在应用运行期间显示。

1. 点击 **Menu** 按钮（☰），然后选择 **Open Web Inspector**。也可以按 `⌥⌘I` / `Ctrl+Alt+I`。
2. 选择检查器的 **Console** 标签页。
3. 如需更详细的信息，请在 **Preferences → Advanced** 中开启 **Debug logging**。
4. 重复导致问题的步骤，然后复制这些消息。

如果您改用 `leapmux up` 运行 LeapMux，则 `leapmux daemon solo logs` 会输出日志。
