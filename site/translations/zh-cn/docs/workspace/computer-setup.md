---
title: "设置 Computer Use"
description: "安装伴随应用、授予权限，并为 Worker 开启 Computer Use，让您和智能体可以在标签页中打开其桌面。"
type: docs
weight: 11
source_blob: 5b11e3630653a4cc753eeb38e2e6549c6ac7efce
---

本页介绍如何为[电脑标签页](/docs/workspace/computer/)准备 Worker 所在的机器。在每台运行 Worker 的机器上设置一次即可。

每个 Worker 默认关闭 Computer Use。只有在 Worker 所在的机器上运行命令，或在 LeapMux Desktop 中更改设置，才能开启 Computer Use。

## 所需条件 {#what-you-need}

Computer Use 需要在 Worker 所在的机器上安装第二个程序 **LeapMux Computer Use**。这个伴随应用负责采集屏幕并执行输入。桌面应用和命令行工具的下载包都包含该应用，容器镜像则不包含。

- **macOS：**\ 需要 macOS 14 或更高版本，并为 LeapMux Computer Use 授予[两项权限](/docs/getting-started/operating-system-permissions/#computer-use)。
- **Windows：**\ 在已登录用户的桌面会话中运行 Worker。如果在后台运行 Worker，请选择[登录时启动](/docs/getting-started/operating-system-permissions/#windows)。
- **Linux：**\ 如需使用隔离的桌面，请安装 `sway` 或 `Xvfb`。如需使用已登录用户的桌面，则需要 X11 会话，还需要 Pango 和 Cairo 来绘制控制指示器。识别[停止快捷键](/docs/getting-started/operating-system-permissions/#linux)需要读取键盘输入的权限。LeapMux Computer Use 需要 2.39 或更高版本的 glibc，例如 Ubuntu 24.04 和 Debian 13 中的版本。

LeapMux 绝不会安装具有更高权限的服务，也绝不会切换到其他用户的会话。

LeapMux 通过 SSH 启动的 Worker 只会获得 `leapmux` 程序。如需在没有 LeapMux Desktop 的 Mac 上使用 Computer Use，请安装[完整的命令行软件包](/docs/getting-started/installation/#install-the-leapmux-command)，并运行其中的 Worker。在 Linux 上，请在该机器上安装软件包并运行以下命令：

```bash
leapmux daemon worker computer install --source ~/.local/bin/leapmux-computer-use
```

### macOS 所需的权限 {#permissions-for-macos}

按照 [macOS 的操作步骤](/docs/getting-started/operating-system-permissions/#computer-use)为 **LeapMux Computer Use** 授权。然后在 Worker 运行时执行 `leapmux daemon worker computer check`。

### Linux 所需的程序 {#programs-for-linux}

以下每个程序各提供一项功能。缺少某个程序时，电脑标签页的其余功能仍可使用。

| 程序 | 桌面 | 功能 |
| --- | --- | --- |
| `wmctrl` | X11 和 `Xvfb` | 移动、调整大小、聚焦和关闭窗口 |
| `xclip` | X11 和 `Xvfb` | 使用剪贴板 |
| `parec` | X11 | 播放桌面的声音 |
| `wl-copy`、`wl-paste` | `sway` | 使用剪贴板 |
| `Xwayland` | `sway` | 运行 X11 应用程序 |
| `gtk-launch` | 所有桌面 | 打开已安装的应用程序 |
| `dbus-daemon` 和 `at-spi2-core` 软件包 | `sway` 和 `Xvfb` | 读取应用程序的按钮和输入框 |

snap 应用无法在虚拟桌面上启动。在 Ubuntu 上，Firefox 和 Chromium 都是 snap 应用，因此如需在虚拟桌面上使用浏览器，请安装其他浏览器软件包，例如 Google Chrome。

在物理桌面上，启动 Qt 应用程序时请设置环境变量 `QT_LINUX_ACCESSIBILITY_ALWAYS_ON=1`。如果没有该变量，只有在屏幕阅读器运行期间，智能体才能读取这些应用程序的按钮和输入框。

## 开启 Computer Use {#turn-computer-use-on}

Computer Use 有两种模式。在 `observe` 模式下，您和智能体可以查看桌面、截取屏幕截图并读取桌面上的文本。在 `control` 模式下，您和智能体还可以使用鼠标和键盘。

{{< callout type="warning" >}}
**`control` 模式会将桌面交给智能体使用。** 拥有控制权的智能体可以使用每个已打开的应用程序，并沿用您在其中的登录状态。它还可以回应系统的密码提示和管理员权限提示。如果智能体知道您的密码，就可以解锁屏幕。请仅在您能接受这一点的机器上启用此模式。
{{< /callout >}}

在启动器或电脑标签页中查看命令。点击 **Run in Terminal** 即可在该 Worker 上运行命令，也可以点击 **Copy** 复制命令后自行运行。终端会在页面旁的浮动窗口中打开，命令完成后，页面会自动重新检查。在手机上，终端会在同一 tile 中打开。

如需在 Worker 所在机器的 shell 中选择模式，请运行以下命令之一：

```bash
# 查看并控制桌面
leapmux daemon worker computer enable --mode control

# 或仅查看桌面、截取屏幕截图并读取其中的文本
leapmux daemon worker computer enable --mode observe
```

该命令会更改这台机器上正在运行的 Worker 的策略，并输出该 Worker 的数据目录。如果有多个 Worker 正在运行，该命令不会进行任何更改，而是列出这些 Worker。此时请加上目标 Worker 的 `--data-dir` 重新运行。

如果 Worker 已停止并使用自己的数据目录，或者 Worker 运行时使用了不同的 `XDG_STATE_HOME`，请为本页中的每个 `leapmux daemon worker computer` 命令加上 `--data-dir`。否则，命令可能会更改另一个 Worker 的设置。

检查策略、伴随应用以及缺少的内容：

```bash
leapmux daemon worker computer check
```

如果 Worker 正在运行，该命令会显示 Worker 报告的结果。否则，该命令会显示从当前 shell 启动 Worker 时会得到的结果。以其他方式启动的 Worker 可能会得到不同的结果。

在任意机器上检查您的在线 Worker 的权限和视频编码器：

```bash
leapmux doctor --computer
```

现在可以[打开电脑标签页](/docs/workspace/computer/#open-a-computer-tab)。如果仍有缺少的项目，标签页会显示出来：

{{< screenshot src="computer-setup-card" alt="电脑标签页中的 macOS Computer Use setup 卡片。LeapMux Computer Use 已安装并正在运行，且已获得录制屏幕的权限。控制所有应用程序的权限旁边有叉号，下方的文字给出了操作步骤。" caption="逐一处理带叉号的项目，然后点击 Check Again。" >}}

## 关闭 Computer Use {#turn-computer-use-off}

此命令会关闭它在这台机器上找到的每个 Worker 的 Computer Use，并立即结束会话：

```bash
leapmux daemon worker computer disable
```

加上 `--data-dir` 时，该命令只更改指定的 Worker。

在 macOS 上，关闭 Computer Use 后，Worker 的数据目录中仍会保留 LeapMux Computer Use 的副本。“系统设置”（System Settings）中的权限也会保留。如需撤销访问权限，请在那里关闭相应的开关。

如果某个 Worker 没有接受更改，或者该命令无法确定哪些 Worker 正在运行，该命令仍会更改其他 Worker。随后，该命令会显示每个问题，并以退出码 `1` 退出。在这种情况下，Computer Use 可能仍处于开启状态。请重启出现问题的 Worker。对于输出中没有显示的 Worker，请加上该 Worker 的 `--data-dir` 重新运行该命令。

## Linux Worker 上的视频 {#video-on-a-linux-worker}

LeapMux 使用机器的硬件编码器（VA-API 或 NVENC）。如果机器没有硬件编码器，Worker 会下载固定版本的 Cisco OpenH264 库。如需改为继续使用 JPEG，请禁止下载：

```bash
leapmux daemon worker computer enable --allow-openh264-download=false
```

如需重新允许下载，请使用 `--allow-openh264-download=true`。不带 `--mode` 时，该命令会保留您之前选择的模式。

## 相关页面 {#related}

- [电脑标签页](/docs/workspace/computer/)：打开桌面、共享控制权和录制。
- [您的机器（Worker）](/docs/machines/workers/)：添加另一台机器。
