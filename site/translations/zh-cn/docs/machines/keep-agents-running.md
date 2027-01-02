---
title: "哪些会停止，哪些继续运行"
description: "了解关闭窗口、退出应用、电脑睡眠或注销时，智能体、终端和排队的消息会发生什么，以及让智能体持续运行的两种方法。"
type: docs
weight: 1
source_blob: 7b8598cad9b05c01810ba0322e901c4f21224ac8
---

本页说明哪些操作会使智能体和终端停止、之后会恢复哪些内容，以及如何让它们持续运行。

智能体和终端在电脑上运行，而不是在显示它们的窗口中运行。只要该电脑处于唤醒状态且 LeapMux 正在运行，它们就会继续运行。默认情况下，关闭 LeapMux Desktop 的窗口也会退出 LeapMux。可以[更改这一行为](#keep-agents-running-with-the-tray-icon)。

## 窗口、应用与电脑 {#the-window-the-app-and-the-computer}

下表针对您面前这台电脑上的智能体和终端。在关于 LeapMux Desktop 的各行中，应用以 Solo 模式运行，即其启动界面上的 **Solo**。

| 发生的情况 | 智能体和终端 | 可以采取的措施 |
| --- | --- | --- |
| 关闭显示 LeapMux 的网页浏览器 | 继续运行 | |
| 关闭 LeapMux Desktop 的窗口 | 停止 | 开启[托盘图标](#keep-agents-running-with-the-tray-icon) |
| 在托盘图标开启时关闭窗口 | 继续运行 | |
| 退出 LeapMux Desktop，或选择 **Switch Mode…** | 停止 | 使用[后台服务](#keep-agents-running-with-leapmux-up) |
| 电脑进入睡眠状态 | 暂停，直到电脑唤醒 | [让电脑保持唤醒](#when-the-computer-sleeps) |
| 电脑断开网络 | 继续运行，但智能体无法访问其模型 | 网络恢复后再次发送消息 |
| 注销电脑 | 停止 | 使用开机时启动的后台服务 |
| 重启电脑 | 停止 | 让服务或应用自动启动 |
| 更新 LeapMux | 停止，因为 LeapMux 会重启 | 在没有智能体工作时更新 |

如果有智能体正在工作、有命令正在运行，或有[侧边聊天](/docs/agents/side-chats/)仍在回答，LeapMux Desktop 会在退出前询问。对话框会列出有任务正在运行的标签页和仍在回答的侧边聊天，**Quit Anyway** 会停止这些任务和回答。

在这台电脑上退出应用、注销或重启时，[另一台机器](#agents-on-another-machine)上的智能体不会停止。

## LeapMux 中的操作 {#actions-in-leapmux}

| 操作 | 会停止的内容 | 如何继续 |
| --- | --- | --- |
| **Interrupt** | 当前轮次。智能体的队列会暂停。 | 点击 composer 上方的 **Resume** |
| **Pause Queue** | 无。新消息会等待。 | 点击 **Resume Queue** |
| 切换到另一个标签页或工作空间 | 无 | |
| 关闭智能体标签页 | 该智能体 | 在标签页的菜单中选择 **Reopen Closed Tab** |
| 关闭终端标签页 | Shell 及其命令 | 重新打开的标签页会启动新的 shell |
| 归档工作空间 | 其中的所有智能体和终端 | 取消归档后，其中的智能体会重新启动 |
| 删除工作空间 | 其中的所有智能体和终端，且无法恢复。文件仍保留在磁盘上。 | 此操作无法撤销 |
| **Restart Worker…** | 该机器上的所有内容 | 智能体会自动重新启动 |
| **Stop Worker…** | 该机器上的所有内容 | [重新启动 Worker](/docs/machines/workers/#stop-or-restart-a-machine) |

如果关闭标签页、归档或删除工作空间时机器处于离线状态，受影响的智能体和终端会在机器重新连接后停止。

关闭标签页时，LeapMux 还可能询问如何处理其 worktree。请参阅[关闭与删除 worktree](/docs/workspace/close-and-delete-worktrees/)。

## 停止后会恢复的内容 {#what-comes-back-after-a-stop}

LeapMux 重新启动后，会恢复您的工作：

- **工作空间和布局：**\ 所有工作空间、标签页和拆分都会恢复。
- **智能体：**\ 每个智能体都会重新启动，并继续同一个对话。
- **被中断的轮次：**\ LeapMux 不会重新执行它，并会暂停该智能体的队列。点击 composer 上方的 **Resume**，然后发送一条消息，例如“从中断的地方继续”。
- **排队的消息：**\ 它们会留在智能体的队列中。由您暂停的队列仍保持暂停。
- **终端：**\ 标签页会显示最后的屏幕内容。按 `Enter` 启动新的 shell。LeapMux 不会再次运行之前的命令。
- **浏览器标签页：**\ 再次使用时，标签页会重新打开最后访问的地址。它的其他页面和登录状态会丢失。如果 15 分钟内没有人使用该机器上的浏览器标签页，也会出现同样的情况。请参阅[浏览器标签页](/docs/workspace/browser/)。
- **自动化：**\ Worker 重新启动时，定时计划和检查会在该 Worker 上恢复。错过的定时计划是否启动运行，取决于自动化的 **Missed** 设置。请参阅[自动化](/docs/automations/)。
- **文件：**\ 停止不会更改任何文件。智能体的工作成果会留在其文件夹或 worktree 中。

如果某个智能体上次启动失败，LeapMux 不会启动它。该智能体的标签页会显示错误。请参阅[重启、恢复与分叉](/docs/agents/restart-and-fork/)。

## 使用托盘图标让智能体持续运行 {#keep-agents-running-with-the-tray-icon}

如果您在 LeapMux Desktop 中工作，并希望关闭其窗口，请使用这种方法。

1. 打开 **Preferences → Desktop**。
2. 在 macOS 上开启 **Menu bar icon**，或在 Windows 和 Linux 上开启 **Tray icon**。
3. 确认 **When you close the window** 已设置为 **Hide to the menu bar** 或 **Hide to the tray**。这是默认设置。
4. 关闭窗口。LeapMux 图标会留在菜单栏或托盘中，智能体会继续运行。

如需重新打开窗口，请打开该图标的菜单，然后选择 **Show LeapMux**。在 Windows 上，点击图标也会打开窗口。同一菜单中的 **Quit LeapMux** 会停止您的智能体。

如需在登录电脑时启动 LeapMux，还要开启 **Start at login**。

在 Linux 上，托盘图标需要 `libayatana-appindicator3` 库。如果没有该库，关闭窗口仍会退出 LeapMux。

## 使用 `leapmux up` 让智能体持续运行 {#keep-agents-running-with-leapmux-up}

如果智能体必须在应用未打开时运行，例如您在网页浏览器、手机或命令行中工作，请使用这种方法。`leapmux up` 将 LeapMux 作为操作系统的后台服务运行。它需要 `leapmux` 命令。请参阅[安装 LeapMux](/docs/getting-started/installation/)。

1. 退出 LeapMux Desktop。Solo 模式下的应用与该服务使用相同的数据，因此同一时间只能运行其中一个。如果应用处于打开状态，`leapmux up` 会失败，并显示“the data directory is in use by another instance”。
2. 启动服务：

   ```bash
   leapmux up
   ```

3. 选择 LeapMux 的启动时机：
   - `1` 在您登录时启动 LeapMux。注销电脑时，它会停止。
   - `2` 随电脑一起启动 LeapMux。即使没有人登录，它也会继续运行。在 macOS 和 Linux 上，LeapMux 会要求输入您的 `sudo` 密码。在没有图形桌面的 Linux 机器上，只有这个选项有效。
4. 输入 `y` 以应用配置。在 Windows 上，LeapMux 还会要求输入您的 Windows 账户的密码。
5. 在网页浏览器中打开 `http://127.0.0.1:4327`。首次访问时，为 `solo` 账户设置密码。您会看到与应用中相同的工作空间。

如需将 LeapMux Desktop 与该服务一起使用，请打开应用。应用可能会先显示错误，因为它会尝试自行启动 LeapMux。在启动界面上，选择 **Distributed**，输入 `http://127.0.0.1:4327`，然后点击 **Connect**。接着点击 **Sign In with Your Browser**，并以 `solo` 身份登录。此后可以随时退出应用，智能体会继续运行。

如需恢复为只使用应用，请运行以下命令。然后打开应用，并在启动界面上选择 **Solo**。

```bash
leapmux down
leapmux daemon solo disable
```

该服务崩溃后不会自动重新启动。[作为服务运行](/docs/self-hosting/services/)详细说明了状态、日志和启动方式。

## 电脑进入睡眠状态时 {#when-the-computer-sleeps}

电脑进入睡眠状态后，其智能体和命令会暂停。电脑唤醒后，它们会继续运行。轮次可能会以错误结束，因为与模型的连接在睡眠期间已中断。此时，请再次发送消息。

在以下情况下，LeapMux 会让电脑保持唤醒：

- **智能体正在工作：**\ 在轮次进行期间，以及智能体的子智能体或后台命令运行期间。这也适用于没有任何输出的长时间构建。
- **终端处于活动状态：**\ 其中的程序正在输出内容时，或您正在输入时。
- **有人使用电脑的桌面：**\ 该桌面正通过[电脑标签页](/docs/workspace/computer/)显示在观看者的屏幕上时、您正在录制该桌面时，或智能体正在其中执行操作时。

最后一项此类工作结束约 1 分钟后，电脑可以再次进入睡眠状态。

{{< callout type="info" >}}
LeapMux 不设时间限制。不会自行结束的后台命令（例如开发服务器）会让电脑一直保持唤醒，直到该命令停止。卡住的轮次也是如此。离开靠电池供电的笔记本电脑之前，请先停止这些命令和轮次。
{{< /callout >}}

在以下情况下，电脑仍可能进入睡眠状态：

- 您合上笔记本电脑的盖子，或手动让电脑进入睡眠状态。
- 智能体正在等待您的回答。当一个子智能体在等待时，电脑也可能在其他子智能体的消息间隔期间进入睡眠状态。
- 定时消息或自动重试正在等待预定的时间。
- 只有[侧边聊天](/docs/agents/side-chats/)在回答问题。
- 终端中的命令在 1 分钟内没有任何输出。
- 电脑运行的 Linux 没有 systemd，或使用 GNOME 桌面。GNOME 会自行决定何时睡眠。
- Windows 笔记本电脑使用电池供电。即使有智能体正在工作，许多笔记本电脑也会在达到电源设置中的时间后不久进入睡眠状态。

如果工作在这些情况下必须继续，请更改电脑的电源设置，或在保持唤醒的机器上运行智能体。

## 另一台机器上的智能体 {#agents-on-another-machine}

另一台机器上的智能体不依赖于您的电脑。

| 机器的连接方式 | 您的电脑睡眠或 LeapMux 退出时 |
| --- | --- |
| [通过 SSH](/docs/machines/ssh-hosts/) | 其智能体会继续运行。您的电脑重新连接后，即可再次访问它们。 |
| [由机器自行连接到 Hub](/docs/machines/outbound-worker/) | 其智能体会继续运行。如果 Hub 位于服务器上，您仍然可以从其他任何设备访问它们。 |

## 相关页面 {#related}

- [使用手机或其他电脑](/docs/machines/phone-and-other-devices/)：在智能体运行期间查看其情况。
- [消息排队、定时发送与引导智能体](/docs/agents/input-queue/)：处于等待状态的消息会发生什么。
- [故障排查](/docs/troubleshooting/)：智能体或标签页没有恢复时的处理方法。
