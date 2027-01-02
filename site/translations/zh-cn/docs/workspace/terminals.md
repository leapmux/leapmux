---
title: "终端"
description: "在标签页中打开 shell，一键在标签页上方显示 Quake 终端，重新启动已结束的 shell，并选择 LeapMux 提供的 shell。"
type: docs
weight: 9
source_blob: 0cfa45752272b95fe2f2c92b44c3fc95f853e81e
---

终端标签页在智能体所在的机器上运行 shell。本页介绍如何打开终端、如何一键在标签页上方显示 shell，以及 shell 结束时会发生什么。

shell 会读取您的 shell 配置文件，因此具有您熟悉的提示符、别名和 `PATH`。使用全屏界面的程序也可以正常运行，例如 `vim`、`htop` 和 `tmux`。

## 打开终端 {#open-a-terminal}

1. 点击[标签栏](/docs/workspace/open-a-tab/)中的 **New Terminal**，或按 `⌘T` / `Ctrl+T`。启动器随即打开。
2. 检查文件夹，并在必要时更改。启动器最初显示[当前标签页的文件夹](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)。
3. 输入第一条命令，或将输入框留空。
4. 按 `Enter`，或点击 **Open Terminal** 或 **Run in Terminal**。

终端会在启动器的位置打开。如果您输入了命令，shell 会在读取 shell 配置文件后运行该命令。命令结束后，shell 仍保持打开。

{{< screenshot src="new-terminal-dialog" alt="用于终端的启动器，其中有 Worker、shell、文件夹、Scratch、Git 模式和 Options 按钮、命令 git status -sb、Keep Draft 复选框，以及 Run in Terminal 按钮" caption="在第一条命令的输入框上方检查 shell 和文件夹。" >}}

输入框上方的按钮有以下用途：

| 按钮 | 用途 |
| --- | --- |
| Worker | 运行 shell 的机器 |
| Shell | 其他 shell，例如 `bash` |
| 文件夹 | shell 启动时所在的文件夹 |
| **Scratch** | 供 shell 使用的[全新空文件夹](/docs/agents/start-an-agent/#work-without-a-project) |
| Git 模式 | 其他分支或 [worktree](/docs/workspace/worktrees-and-branches/) |
| **Options** | 标题，或[子标签页](/docs/workspace/open-a-tab/#open-a-child-tab)的父标签页 |

按 `Shift+Enter` 可以编写多行命令。选择 **Keep Draft** 后，终端会在后台打开，表单则保持打开，供下一个终端使用。

如需跳过表单直接打开 shell，请打开标签栏的箭头菜单，然后在 **Terminals** 下选择一个 shell。该 shell 同样会在当前标签页的文件夹中启动。

## Quake 终端 {#quake-terminal}

Quake 终端是位于面板中的 shell，该面板会滑出并覆盖在标签页上方。可以用它运行 `git status` 等简短的命令，而无需新建标签页。该名称源自游戏 Quake 的控制台。

1. 选择标签页。shell 会在此标签页的文件夹中启动。
2. 按 ``⌃` `` / ``Ctrl+` ``。请使用 `Esc` 下方的按键；在 Mac 上，请使用 Control 键，而不是 Command 键。面板随即打开。
3. 再次按相同的按键可以隐藏面板。

{{< screenshot src="quake-terminal" alt="透明的终端面板，覆盖三个 tile 的上半部分，并显示 git diff --stat 的输出" caption="使用 Quake 终端时，它会覆盖 tile 的一部分。" >}}

每个文件夹都有自己的 Quake 终端。在同一个文件夹中工作的所有标签页，在您的所有设备上都显示同一个 shell。该快捷键只会在您正在使用的设备上显示或隐藏面板。命令 `leapmux terminal quake open`、`close` 和 `toggle` 则对每个已打开且包含该文件夹中标签页的 LeapMux 窗口生效。

面板隐藏时，shell 会继续运行。当您输入 `exit`，或者关闭或归档使用该文件夹的最后一个标签页时，shell 会结束。下次按该快捷键时会启动新的 shell。

可以在 **Preferences → Terminal** 中设置面板的位置、大小和速度。

## 复制、粘贴与滚动 {#copy-paste-and-scroll}

- **复制：**\ 选择文本。LeapMux 会立即复制。
- **粘贴：**\ 按 `⌘V` / `Ctrl+Shift+V`。
- **滚动：**\ 使用鼠标滚轮，或按 `⌥PageUp` 和 `⌥PageDown` / `Alt+PageUp` 和 `Alt+PageDown`。终端保留最近的 1,000 行。
- **重命名标签页：**\ 双击其名称。当程序设置窗口标题时，只有标签页的工具提示会显示该标题。
- **字体和颜色：**\ 在 **Preferences → Terminal** 中设置文本大小和背景，在 **Preferences → Appearance** 中设置颜色主题。

用鼠标选中文本时，选中内容旁边会打开一个小工具栏：

- **Quote** 和 **Paste into Chat** 将文本以代码块的形式添加到您要发给智能体的消息草稿中。
- **Comment** 针对该文本编写[评论草稿](/docs/guides/review-a-change/)。可以将它与其他评论一起发送。
- **Ask in Side Chat…** 在[侧边聊天](/docs/agents/side-chats/)中就该文本提问。

{{< screenshot src="terminal-selection" alt="终端标签页，显示一个失败测试的输出。其中一行已选中，旁边的小工具栏有五个按钮，最后一个是 Ask in Side Chat。" >}}

该工具栏需要使用鼠标，因为终端不支持用手指选择文本。某些程序（例如 `vim`）可以自行读取鼠标操作。在 Windows 和 Linux 上，按住 `Shift` 即可在此类程序中选择文本。在 macOS 上，程序读取鼠标操作时无法选择文本。

{{< screenshot src="terminal-pane" alt="终端标签页，以彩色显示 git status 和 go test 的输出" caption="文件差异旁边的终端标签页。" >}}

终端标签页上的圆点表示，在您查看其他标签页时发生了以下情况之一：

- 某个程序响铃或发送了通知。
- shell 已结束。
- shell 未能启动。

## shell 结束时 {#when-the-shell-ends}

关闭浏览器、切换到其他工作空间或断开连接时，shell 会继续运行。您返回后，LeapMux 会显示当前的屏幕内容。如需了解哪些事件会结束 shell（例如重启 Worker），请参阅[哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)。

shell 结束后，标签页会保持打开，并显示最后的输出和退出码。标签页的名称会带有删除线。

- 按 `Enter` 可以在相同的文件夹中启动新的 shell。LeapMux 会在其上方保留旧输出，并且不会再次运行第一条命令。
- 按 `Ctrl+D` 可以关闭标签页。

关闭终端标签页时，LeapMux 会停止 shell 及其启动的所有程序。如果仍有程序在运行，LeapMux 会[先询问您](/docs/workspace/tabs/#close-a-tab)。

## 在终端中使用 leapmux 命令 {#use-the-leapmux-command-in-a-terminal}

使用 `leapmux` 命令，可以通过 shell 控制您的工作空间。每个终端都提供该命令，并带有自己的登录身份，但 `.AppImage` 版本的 LeapMux Desktop 除外。在该版本中，请先[安装该命令](/docs/getting-started/installation/#install-the-leapmux-command)。例如，以下命令会显示标签页的状态：

```sh
leapmux tab get
```

Quake 终端属于文件夹，而不属于标签页。因此，在其中运行 `leapmux tab get` 等命令时需要指定目标。请参阅[标签页内的命令](/docs/cli/inside-a-tab/)。

如需通过脚本打开终端、在其中运行命令并读取输出，请参阅[等待智能体、终端和事件](/docs/cli/waits-and-events/)以及[终端命令](/docs/reference/commands/terminals/)。

## 选择 LeapMux 提供的 shell {#choose-the-shells-that-leapmux-offers}

[Worker](/docs/machines/workers/) 是运行终端的程序，它会在启动时查找 shell。它首先提供您的默认 shell，然后提供在其 `PATH` 中找到的以下各个 shell：`sh`、`bash`、`zsh`、`fish`、`nu`、`elvish`、`pwsh` 和 `powershell`。

默认 shell 是以下各项中第一个存在的 shell：

1. `LEAPMUX_DEFAULT_SHELL` 的值
2. `SHELL` 的值
3. 您的账户的登录 shell；在 Windows 上则为 PowerShell

如需提供其他列表，请在 Worker 的环境中设置 `LEAPMUX_SHELLS`。使用 `:` 分隔各个 shell，在 Windows 上则使用 `;`。每一项可以是名称或完整路径。例如，设置 `LEAPMUX_SHELLS=/bin/bash:fish` 后，Worker 会提供默认 shell、`/bin/bash` 和 `fish`。

Worker 只在启动时读取这些变量。作为服务运行的 Worker 看不到您 shell 中的变量。[作为服务运行](/docs/self-hosting/services/)介绍了如何为其提供变量。

## 如果出现问题 {#if-something-goes-wrong}

### 列表中缺少某个 shell {#a-shell-is-missing-from-the-list}

Worker 只在启动时查找 shell，并且只在自己的 `PATH` 中查找。在它下次启动之前，可以打开终端并输入新 shell 的名称。如需让 Worker 立即重新查找，请[重启 Worker](/docs/machines/workers/)。重启会结束该机器上的所有 shell 和所有正在运行的轮次，因此请等待它们的工作完成后再重启。

### 按下 Quake 终端的快捷键没有反应 {#the-key-for-the-quake-terminal-does-nothing}

在日文键盘上，此按键可能会切换输入法。请在 **Preferences → Keyboard Shortcuts** 中为 **Toggle Quake Terminal** 选择其他按键。

### 标签页的名称变淡 {#the-name-of-the-tab-is-faded}

机器处于离线状态，或者您的设备断开了连接。shell 可能仍在运行。连接恢复后，LeapMux 会再次显示其输出。

## 相关页面 {#related}

- [启动智能体](/docs/agents/start-an-agent/)：如何选择文件夹，以及启动器的其他字段。
- [键盘快捷键](/docs/preferences/keyboard-shortcuts/)：在终端中可用的所有按键。
- [偏好设置](/docs/preferences/settings/)：字体、颜色和 Quake 终端。
