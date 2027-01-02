---
title: "操作系统权限"
description: "了解在 macOS、Linux 或 Windows 上应向哪个程序授予文件和桌面访问权限，以及使用后台服务时如何设置这些权限。"
type: docs
weight: 7
source_blob: 9372b9ec0a3d03199c70912e892db6daf4577845
---

在运行智能体的电脑上授予权限。如果一台电脑只用于显示远程工作空间，就无需授予以下任何权限。

| 系统 | 文件 | Computer Use（如果开启） | 后台服务 |
| --- | --- | --- | --- |
| [macOS](#macos) | 运行 Worker 的程序需要“完全磁盘访问权限”（Full Disk Access）。 | LeapMux Computer Use 需要录制屏幕和控制所有应用程序的权限。 | 如需让服务在开机时启动，请先向 LeapMux Service 授予文件访问权限。 |
| [Linux](#linux) | 运行 Worker 的账户需要文件访问权限。 | 只有使用 X11 物理桌面时才需要访问键盘。 | 登录时启动的服务使用您的账户。如果选择开机时启动，安装服务时需要 `sudo`。 |
| [Windows](#windows) | 通常无需额外权限 | 使用已登录用户的桌面。通常无需额外权限。 | 登录时启动可使用您的桌面。开机时启动需要密码，且无法使用桌面。 |

Hub 本身不运行智能体，无需访问智能体使用的文件或屏幕。

## macOS {#macos}

只向确实需要相应权限的程序授权。获得“完全磁盘访问权限”（Full Disk Access）后，该程序及其启动的智能体和 shell 都能读取和更改 Mac 上各处受保护的文件。

- 如果使用 **Solo** 或在 Distributed 模式下运行本地 Worker，请选择 **LeapMux Desktop**。
- 如果使用 `leapmux` 命令将 Worker 作为服务运行，请选择 **LeapMux Service**。如果两个程序都用来运行智能体，就需要分别授权。
- 两项可选的桌面权限只授予 **LeapMux Computer Use**。拥有控制权的智能体可以回应系统提示和密码提示。

### 两个相似的对话框 {#two-similar-dialogs}

“完全磁盘访问权限”（Full Disk Access）的名称不变。在 macOS 27.3 或更高版本中，LeapMux Computer Use 的“无障碍”（Accessibility）权限显示为“系统与App保护覆盖”（System & App Protection Override）。这两项权限互不包含。

| 权限 | 程序 | 先选择 | 最后点击 |
| --- | --- | --- | --- |
| 完全磁盘访问权限（Full Disk Access） | LeapMux Desktop 或 LeapMux Service | “绕过系统保护”（**Bypass System Protections**） | “打开完全磁盘访问权限”（**Turn On Full Disk Access**） |
| 系统与App保护覆盖（System & App Protection Override） | LeapMux Computer Use | “覆盖系统保护”（**Override System Protections**） | “允许系统与 App 保护覆盖”（**Allow System & App Protection Override**） |

[Apple 对这些警告有详细说明](https://support.apple.com/en-us/149699)。在 macOS 27.0 至 27.2 中，控制权限称为“设备控制和数据访问”（Device Control and Data Access）。在更早的版本中，打开“无障碍”（Accessibility）。如果 Mac 由组织管理，管理员可以控制这些设置。

### 完全磁盘访问权限（Full Disk Access） {#full-disk-access}

在 LeapMux Desktop 中点击 **Solo**。如果启动界面请求权限，请点击 **Open System Settings**。如果运行的是服务，请使用命令输出的路径。两种方式都会打开“隐私与安全”（Privacy & Security）。

1. 打开“完全磁盘访问权限”（**Full Disk Access**），点击 **+**。
2. 在“应用程序”（Applications）文件夹中选择 **LeapMux Desktop**。如果使用服务，请改为按 `⇧⌘G`，输入命令输出的路径，再按 `Return`。点击“添加”（**Add**）。
3. 点击“绕过系统保护”（**Bypass System Protections**），不要点击“选取文件夹”（**Choose Folders**）。

{{< screenshot src="settings-fda-choice" alt="文件访问对话框中有 Bypass System Protections 和 Choose Folders 两个选项。" >}}

4. 向下滚动，读完这三条警告。点击每条警告旁的 **OK**，然后点击“打开完全磁盘访问权限”（**Turn On Full Disk Access**）。

{{< screenshot src="settings-fda-warnings" alt="开启完全磁盘访问权限前显示的三条警告" >}}

输入 Mac 密码并按 `Return`。如果 macOS 询问何时退出，请点击 **Quit Later**。确认开关已打开。

{{< screenshot src="settings-fda-granted" alt="已为 LeapMux Desktop 开启完全磁盘访问权限。" >}}

如果点击了“选取文件夹”（**Choose Folders**），请在“文件和文件夹”（Files & Folders）中点击“完成”（**Done**）。点击一次 **Back**，返回“完全磁盘访问权限”（Full Disk Access）。点击 **+**，重新添加该程序。

在启动界面上，还可以先开启 **Computer Use**，再点击 **Launch**。LeapMux Desktop 会在启动时重启一次。如果点击了 **Quit Now**，请重新打开 LeapMux Desktop。获得“完全磁盘访问权限”（Full Disk Access）后，**Solo** 会直接启动。

如果在 Distributed 模式下使用本地 Worker，请在授予文件访问权限后退出 LeapMux Desktop，然后重新打开。

### Computer Use {#computer-use}

两个 macOS 下载包都包含 LeapMux Computer Use。如果只使用命令行，请在设置服务时按提示同意开启 Computer Use，或在本地终端中[开启 Computer Use](/docs/workspace/computer-setup/#turn-computer-use-on)。

每个 Worker 都运行其安装包自带的伴随应用。Worker 会将该应用复制到自己的数据目录。如果 LeapMux Desktop 和服务使用同一个数据目录，在两者之间切换后，下一个启动的 Worker 会将该副本更新为自己安装包中的版本。两个副本共用“系统设置”（System Settings）中的条目。

#### 录制屏幕 {#record-the-screen}

1. 在 macOS 对话框中点击“打开系统设置”（**Open System Settings**）。如果没有出现对话框，请打开“隐私与安全 → 录屏与系统录音”（**Privacy & Security → Screen & System Audio Recording**）。较早版本称此权限为“录屏”（Screen Recording）。

{{< screenshot src="settings-dialog" alt="LeapMux Computer Use 发出的录屏权限请求" >}}

2. 打开 **LeapMux Computer Use** 的开关。如果 macOS 提示输入密码，请输入 Mac 密码并按 `Return`。

3. 如果 macOS 询问是否退出并重新打开，请选择 **Quit & Reopen**。

macOS 询问是否允许直接访问屏幕时，点击 **Allow**。为检查此权限，LeapMux Computer Use 会截屏一次，并立即丢弃截图。macOS 可能会针对每个 Worker 各询问一次，并在约一个月后再次询问。点击 **Allow**，也可以让拥有控制权的智能体代为点击。

#### 控制所有应用程序 {#control-all-apps}

1. 在“隐私与安全”（Privacy & Security）中打开“系统与App保护覆盖”（**System & App Protection Override**）。

2. 点击 **+**。在 **Recently Requested** 下选择 **LeapMux Computer Use**。它的图标上有屏幕和星芒。LeapMux Desktop 也可能出现在这里。

{{< screenshot src="settings-recent" alt="Recently Requested 下的 LeapMux Computer Use" >}}

3. 点击“覆盖系统保护”（**Override System Protections**），不要点击“选取App”（**Choose Apps**）。如果已经选择了个别应用程序，请选中 LeapMux Computer Use 并点击 **−**。从第 2 步重新开始。

{{< screenshot src="settings-choice" alt="选择 Override System Protections 即可控制所有应用程序。" >}}

4. 读完这五条警告。向下滚动，点击每条警告旁的 **OK**。
5. 点击“允许系统与 App 保护覆盖”（**Allow System & App Protection Override**）。输入 Mac 密码并按 `Return`。

确认该条目显示 **Control your entire Mac and all apps**。在 Worker 运行时执行 `leapmux daemon worker computer check`。查看输出中是否有 `Physical mode: available`。

如果任一列表中没有 LeapMux Computer Use，请运行 `leapmux daemon worker computer check`。在命令输出的 Worker 数据目录路径末尾加上 `/LeapMux Computer Use.app`。点击 **+**。如果出现菜单，请选择 **Choose App…**。按 `⇧⌘G`，输入路径并按 `Return`。点击“添加”（**Add**）。在 Solo 模式下，默认路径为 `~/.local/share/leapmux/solo/worker/LeapMux Computer Use.app`。

## Linux {#linux}

如果 Worker 需要使用桌面、密钥环或音频，请选择登录时启动。在 Fedora 上，无论是登录时启动还是开机时启动，Worker 都无需额外权限即可访问主目录中的文件。开机时启动的 Worker 没有桌面会话，也无法使用用户总线。登录时连接到密钥环并不会解锁密钥环。

虚拟桌面使用 Sway 或 Xvfb，无需访问物理键盘。如需使用物理桌面，请在已登录用户的 X11 会话中运行 Worker。安装 Pango 和 Cairo，以显示控制指示器。LeapMux 无法控制 Wayland 物理桌面。

LeapMux Computer Use 需要读取键盘输入才能识别[停止快捷键](/docs/workspace/computer/#stop-control-at-the-machine)。账户加入 `input` 组后，以该账户运行的程序就能读取其他应用程序中的键盘输入。只有在 Worker 无法读取键盘输入时，才需要请管理员将运行 Worker 的账户加入该组。

在本机运行 `leapmux daemon worker computer check`，查看您的账户应使用的命令。注销所有会话，然后重新登录。如果选择了开机时启动，请重启电脑。再次运行检查，查看输出中是否有 `Physical mode: available`。即使正在运行的 Worker 可以访问显示器，SSH shell 也可能无法访问。请以正在运行的 Worker 报告的结果为准。

### Ubuntu 上的浏览器标签页 {#browser-tabs-on-ubuntu}

Chrome for Testing 的沙盒使用 AppArmor 配置文件。该配置文件也允许 LeapMux 浏览器目录下路径匹配的任何其他程序创建用户命名空间。请限制对该目录的写入权限。

LeapMux Desktop 的 `.deb` 包会安装默认配置文件。如果通过其他方式安装，请使用运行 Worker 的账户执行 `leapmux daemon worker browser setup`。如果使用了 `browser install --dir`，请向 `browser setup --dir` 传入同一目录。批准前先查看命令。如果拒绝批准，或运行时没有终端，设置程序会输出这些命令。

卸载 `.deb` 包也会移除共享的默认配置文件，即使最初是通过命令安装的。如果其余 Worker 仍需要该配置文件，请重新运行设置命令。

移除配置文件可能导致浏览器无法启动。如需移除这条例外规则，请依次运行以下命令。如果使用自定义目录，请将两条命令中的路径都替换为设置命令输出的路径。

```sh
sudo apparmor_parser -R /etc/apparmor.d/leapmux-browser
sudo rm /etc/apparmor.d/leapmux-browser
```

其他要求请参阅 [Worker 上的浏览器支持](/docs/self-hosting/worker-browser/)。

### 开机时启动与 SELinux {#selinux-at-boot}

在 Fedora 上，如果有图形会话，登录时启动的服务可以从主目录启动。如果需要开机时启动，但服务启动失败并报告 `203/EXEC`，请检查 SELinux 审计日志。如果 SELinux 阻止从主目录执行程序，请在主目录之外安装一份可信的程序副本。

以下两种方法都会替换 `/usr/local/bin/leapmux`。运行命令前先检查源路径和目标路径。

如果使用安装脚本，安装和更新时都运行以下命令。

```sh
curl -fsSL https://leapmux.dev/install.sh -o install.sh
sudo env LEAPMUX_INSTALL_DIR=/usr/local/bin sh install.sh
```

如果使用 Homebrew，请在每次升级后重新复制程序。

```sh
sudo install -o root -g root -m 0755 "$(brew --prefix)/bin/leapmux" /usr/local/bin/leapmux
```

使用 `/usr/local/bin/leapmux` 执行 `enable`、`start` 和 `restart`，选项保持不变。

## Windows {#windows}

如需使用 Computer Use，请选择登录时启动，让 Worker 在您已登录的桌面会话中运行。在 Solo 模式下，运行 `leapmux up --startup=login`。如果 Worker 已注册，运行 `leapmux daemon worker start --startup=login`。登录时启动无需账户密码，也无需管理员批准。

也可以在已登录的会话中打开 LeapMux Desktop，或在前台运行 Worker。在前台运行时，请保持终端打开。

- 在 Solo 模式下，运行 `leapmux daemon solo run`。
- 如果 Worker 已注册，运行 `leapmux daemon worker run`。

{{< callout type="warning" >}}
批准开机时启动后，Windows 会向所选账户授予“作为服务登录”（**Log on as a service**）的权限。移除服务后，该账户仍保留此权限。

如果您为他人批准开机时启动，Windows 会在设置期间以完整的管理员权限运行对方的 LeapMux 副本。只有在您信任对方及其 LeapMux 副本时，才可批准此请求。
{{< /callout >}}

如需无人值守运行，请选择开机时启动。这需要您的账户密码和管理员批准。Windows 服务在会话 0 中运行。该会话没有交互式桌面，更改权限也无法为其提供交互式桌面。

如果 Windows 安全中心（Windows Security）阻止了写入，请按 **Protection history → Protected folder access blocked** 打开“保护历史记录”中相应的拦截记录。查看 **App or process blocked**。只允许您信任的程序。选择“操作 → 在设备上允许”（**Actions → Allow on device**）并确认。允许 LeapMux 并不会同时允许智能体运行的其他程序。

如果 Hub 监听来自其他电脑的连接，Windows 安全中心（Windows Security）可能会请求网络访问权限。如果只在本机使用，请点击 **Cancel**。如果需要远程使用，请检查“Show more”下的程序和网络。只允许访问所需的网络。
