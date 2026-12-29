---
title: "解决智能体与终端问题"
description: "解决以下问题：智能体缺失、无法启动或没有响应，终端已结束，缺少 shell，以及标签页中出现“no Hub selected”错误。"
type: docs
weight: 2
source_blob: d4a80b4954a4f33a01d6009e3dffa59fd8a6275d
---

如果智能体或终端无法启动、没有响应，或者其行为与在您自己的 shell 中不同，请参阅本页。请在运行该智能体的机器上执行每项检查。最快的方法是使用该机器上的 LeapMux 终端标签页，但要求使用您自己的终端的步骤除外。

## 启动器中没有我的智能体 {#my-agent-does-not-appear-in-the-launcher}

智能体和模型的菜单显示 **No agents available**，或者没有列出您已安装的智能体。如果显示 **Agents unavailable**，则说明 LeapMux 无法向该机器查询：请检查该机器是否在线。

只有当机器的登录 shell 能找到某个智能体的命令时，LeapMux 才会列出该智能体。在 Windows 上，此 shell 默认为 PowerShell，因此 LeapMux 找不到仅安装在 WSL 中的智能体。请在 Windows 中也安装这类智能体。[智能体功能矩阵](/docs/reference/agent-feature-matrix/#commands-that-leapmux-looks-for)列出了每种智能体的命令。

1. 打开 **Preferences → Agents**（或在 **Workers** 中打开该机器的菜单并选择 **Check Agents…**），展开该机器，查看其登录 shell、`PATH`、找到的可执行文件和提示。在命令行中，运行 `leapmux doctor --provider <provider>`（或 `leapmux doctor --provider all`）。
2. 在启动器中，查看消息输入框上方的第一个按钮。它必须显示您安装该智能体的机器。
3. 在该机器上打开终端标签页，并运行该智能体的命令，例如 `claude --version`。
4. 如果 shell 找不到该命令，请在该机器上安装智能体。如果已经安装，请在 shell 配置文件（例如 `~/.zshrc` 或 `~/.bashrc`）中将其所在目录添加到 `PATH`。
5. 在启动器中，打开智能体和模型的菜单，然后点击 **Refresh Agents and Models**。

现在，菜单中会列出该智能体。`leapmux agent providers` 会输出相同的列表。

如果仍未列出，请检查以下原因：

- **别名或包装脚本：**\ 别名、函数或脚本可以代替该命令。它必须在前台运行智能体，传递所有参数，将标准输入和标准输出留给智能体，并返回智能体的退出状态。
- **Windows 上的命令提示符（Command Prompt）：**\ LeapMux 无法通过命令提示符启动智能体。如果您已将 `LEAPMUX_DEFAULT_SHELL` 设置为命令提示符，请针对运行 LeapMux 的进程删除该变量，或将其设置为 PowerShell。
- **不常见的 shell：**\ LeapMux 会读取以下 shell 的配置文件：Bash、Zsh、Fish、POSIX sh、Dash、BusyBox ash、posh、Ksh 93、mksh、Csh、Tcsh、Elvish、Nushell、Xonsh、Yash、Windows PowerShell 5.1 和 PowerShell 7。请使用较新版本的 Nushell。
- **不使用登录 shell：**\ 选项 `use_login_shell` 默认开启。关闭后，LeapMux 不会读取登录配置文件。该选项的说明请参阅[配置参考](/docs/self-hosting/configuration-reference/)。
- **ZCode：**\ LeapMux 还会查找 ZCode 桌面应用。[在 LeapMux 中使用 ZCode](/agents/zcode/) 说明了如何设置其他位置。

## 智能体启动失败 {#the-agent-fails-to-start}

标签页显示类似 **Claude Code failed to start** 的消息，下方附有错误信息。

1. 打开 **Preferences → Agents**（或在 **Workers** 中打开该机器的菜单并选择 **Check Agents…**），或在命令行中运行 `leapmux doctor --provider <provider>`，查看就绪状态、登录状态、错误信息和提示。
2. 阅读错误信息。在大多数情况下，错误来自智能体本身。
3. 在同一机器的同一文件夹中打开终端标签页，并在其中启动该智能体，例如运行 `claude`。
4. 解决智能体报告的问题。常见原因是登录已过期，或者文件夹已不存在。
5. 返回该智能体的标签页，在错误信息下方选择 **Restart Agent…**。

标签页会保留其聊天和设置。如果智能体无法继续对话，处理方法请参阅[重启、恢复与分叉](/docs/agents/restart-and-fork/)。

如果 Worker 报告所选的 Git worktree 已更改，先保留您的文件。检查 checkout 路径和所选的分支。Worker 会检查该 worktree 的 Git 管理目录中的 `leapmux/worktree-id` 文件。如果文件缺失或内容已更改，Worker 会拒绝重启标签页。确认 checkout 无误后，在新标签页中打开它。

如果某个 Scratch 文件夹从列表中消失，保留原文件夹。如果标记文件缺失或已更改，Worker 就无法验证该文件夹。创建一个[新的 Scratch 文件夹](/docs/agents/start-an-agent/#work-without-a-project)。将您的文件复制过去，包括需要保留的计划和上传的文件，但不要覆盖新文件夹中的 `.leapmux/scratch-token`。只清理 `.leapmux/tmp` 不会影响令牌。

如果缺少 [`scratch-base-id`](/docs/self-hosting/managing-workers/#files-of-a-worker)，已注册的 Scratch 文件夹可能不会出现在列表中。仅凭列表为空，无法判断之前是否注册过文件夹。

只有确认以下两点后，才能移走基础目录。第一，Worker 首次创建 Scratch 文件夹时，还没写入标记文件就已停止。第二，此后 Worker 从未成功创建过 Scratch 文件夹。先停止 Worker。将整个 `scratch` 目录移到其他位置，保留其中的全部内容。启动 Worker，重新创建一个 Scratch 文件夹。

### 启动时间超过 5 分钟 {#the-start-takes-longer-than-five-minutes}

如果智能体在 5 分钟后仍未就绪，LeapMux 会将其停止。对于速度较慢的机器，请设置更长的时间。新的限制在重启后生效，而**重启会结束该机器上的所有 shell 和所有智能体轮次**。

对于 LeapMux Desktop 和 `leapmux up`，请打开 **Preferences → Administration → Limits & Timeouts**，将 **Agent startup timeout** 设置为 `600` 秒，然后重启 LeapMux。

对于作为单独服务运行的 Worker，请在其所在机器上，在您自己的终端中运行以下命令：

```sh
leapmux daemon worker restart --agent-startup-timeout 10m
```

## 发送给 ZCode 的第一条消息失败 {#the-first-message-to-zcode-fails}

ZCode 报告未配置模型提供方，或者报告 LeapMux 没有凭据。这说明在这台机器上，ZCode 没有可供 LeapMux 使用的登录信息。

1. 在运行该智能体的机器上打开 ZCode 桌面应用。
2. 登录，并在其中发送一条消息。
3. 在 LeapMux 中，从标签页的菜单中选择 **Restart Agent…**。

## 命令或 API 密钥在我的终端中可用，但在智能体中不可用 {#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent}

LeapMux 通过您的登录 shell 启动每个智能体。因此，智能体会获得 shell 配置文件中的变量，但不会获得仅在某个终端窗口中设置的变量。

1. 将变量添加到 shell 配置文件中，例如在 `~/.zshrc` 中添加 `export MY_API_KEY=...`。
2. 在 LeapMux 中打开新的终端标签页，并运行 `printenv MY_API_KEY`。shell 会输出该变量的值。
3. 在该智能体的标签页菜单中选择 **Restart Agent…**。新进程会重新读取 shell 配置文件。

## 我的消息在等待，智能体没有任何动作 {#my-message-waits-and-the-agent-does-nothing}

查看 composer 上方。此处会显示以下原因之一：

- **有未处理的审批请求或问题。**\ 智能体正在等待您的回应。下一条消息会在该轮次结束后发送。
- **Queue paused because the agent was interrupted.**\ 您或另一个智能体中断了该智能体。每次中断后，LeapMux 都会暂停队列。点击 **Resume** 即可发送等待中的消息。
- **Queue paused because LeapMux restarted while the agent worked.**\ 智能体不会重复执行因重启而结束的轮次。点击 **Resume**，然后发送一条消息，例如“从中断的地方继续”。
- **Queue paused because the agent stopped.**\ 阅读聊天中的错误信息，重启该智能体，然后点击 **Resume**。
- **Queue paused because an input may not have reached the agent.**（队列已暂停，因为某条输入可能没有送达智能体。）点击 **Retry** 之前，请先阅读聊天中最后的几条消息，因为重试可能会导致消息发送两次。

[消息排队、定时发送与引导智能体](/docs/agents/input-queue/)说明了队列的每种状态。

## 更改设置后，智能体重启 {#the-agent-restarts-after-i-change-a-setting}

这属于正常情况。大多数设置会直接应用于正在运行的智能体，但每种智能体都有少数几项设置需要启动新进程才能生效。此时，LeapMux 会在同一标签页中重启该智能体，对话会继续进行。如果新进程没有启动，请参阅[智能体启动失败](#the-agent-fails-to-start)。

## 无法从聊天中复制图片 {#i-cannot-copy-an-image-from-the-chat}

通过 HTTPS 打开 LeapMux，或在本机使用 localhost 打开。允许浏览器写入剪贴板。如果浏览器无法复制图片，请点击 **Download Image**。如果下载失败，请检查浏览器是否允许下载，以及下载位置是否有足够的可用空间。

## 终端不接受输入，并显示“Press Enter to restart” {#a-terminal-takes-no-input-and-shows-press-enter-to-restart}

终端的最后一行是以下两行之一：

```text
[Terminal process exited (0) - Press Enter to restart or Ctrl+D to close]
[Worker disconnected - Press Enter to restart or Ctrl+D to close]
```

第一行表示 shell 已结束，例如在运行 `exit` 之后。第二行表示 LeapMux 在该机器上已停止或重启。原有的输出会保留在屏幕上。

按 **Enter** 键可以在同一目录中启动新的 shell。按 `Ctrl+D` 可以关闭标签页。

## 启动器中没有我的 shell {#my-shell-does-not-appear-in-the-launcher}

启动器没有列出您已安装的 shell，或者显示 **No shells available**。

LeapMux 会在 `PATH` 中查找 `sh`、`bash`、`zsh`、`fish`、`nu`、`elvish`、`pwsh` 和 `powershell`，并添加您的默认 shell。它只查找一次，并在重启之前一直保留查找结果。

- **刚刚安装的 shell：**\ 在该机器上重启 LeapMux。此操作会结束该机器上正在运行的 shell 和智能体轮次。
- **其他 shell：**\ 在运行 LeapMux 的进程的环境中，将 `LEAPMUX_DEFAULT_SHELL` 设置为该 shell 的名称或路径。
- **您自己的列表：**\ 在同一环境中设置 `LEAPMUX_SHELLS`。LeapMux 随后会提供该列表中的 shell 和您的默认 shell。各条目的分隔方式与 `PATH` 相同。

## `leapmux` 提示“no Hub selected” {#leapmux-says-no-hub-selected}

该命令输出以下错误：

```text
error: not_logged_in: no Hub selected
```

**在 LeapMux 的标签页中**，该命令通过两个变量 `LEAPMUX_CONTROL_SOCK` 和 `LEAPMUX_CONTROL_TOKEN` 获得连接。该错误表示缺少这两个变量。

1. 运行 `env | grep LEAPMUX_CONTROL`。如果变量存在，该命令会输出多行内容。
2. 如果没有任何输出，则说明某个脚本或嵌套的 shell 删除了这些变量。请打开新的终端标签页，并在其中运行该命令。
3. 如果新标签页中也没有这些变量，则说明 LeapMux 无法为其标签页创建连接。[故障排查](/docs/troubleshooting/)说明了该机器的日志位置，日志中会给出原因。在 macOS 和 Linux 上，常见原因是数据目录的权限问题，或者路径过长。

**在您自己的终端中**，只需登录一次：

```sh
leapmux auth login --hub https://hub.example.com
```

请将该地址替换为您在浏览器中打开的地址。在没有浏览器的机器上，请添加 `--device-code`。详细信息请参阅[使用命令行](/docs/cli/cli-guide/)。

## 相关页面 {#related}

- [支持的智能体](/agents/)：每种智能体的设置步骤和限制。
- [权限与审批](/docs/agents/permissions/)：智能体请求审批或不请求审批的原因。
- [哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)：电脑重启、睡眠或您注销时，哪些内容会结束。
- [故障排查](/docs/troubleshooting/)：其他现象，以及报告问题时应附上的内容。
