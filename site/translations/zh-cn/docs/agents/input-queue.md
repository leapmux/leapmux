---
title: "消息排队、定时发送与引导智能体"
description: "在智能体工作时发送消息：将消息插入正在运行的轮次、加入队列等待下一轮次、定时发送、暂停队列，以及处理发送失败的消息。"
type: docs
weight: 4
source_blob: bed94fbad8663cf38277a3f72bdc54e476c7af6a
---

智能体工作时，也可以向它发送消息。本页说明智能体何时读取这些消息，以及如何改变读取时机。

| 希望智能体何时读取消息 | 操作 |
| --- | --- |
| 现在，即当前正在运行的轮次中 | 按 `⌘Enter` / `Ctrl+Enter`，或点击 **Send** |
| 轮次结束后 | 按 `⌥⌘Enter` / `Ctrl+Alt+Enter` |
| 在特定时间 | 点击 **Send** 旁边的日历按钮 |
| 仅在您允许之后 | 点击 **Pause Queue** |

以上是默认按键。更改 composer 设置后对应的按键，请参阅[键盘快捷键](/docs/preferences/keyboard-shortcuts/)。

## 在智能体工作时发送消息 {#send-a-message-while-the-agent-works}

{{< video-clip src="input-queue-steering" alt="智能体工作时，一条后续消息进入队列，然后上移、经过编辑，最后通过 Steer 插入正在运行的轮次" caption="将消息加入队列，将其上移并编辑，然后插入正在运行的轮次。" >}}

“引导”智能体是指将消息插入正在运行的轮次。智能体会在下一步读取该消息，并且不会丢失已有的工作。需要纠正智能体或补充细节时，可以引导智能体。

“输入队列”是等待中的消息列表。上一个轮次结束后，如果智能体没有正在运行的后台任务，第一条消息就会启动新的轮次。可以用队列安排下一项任务。

1. 在智能体工作时输入消息。
2. 如需引导智能体，请按 `⌘Enter` / `Ctrl+Enter`。消息会显示在聊天中。
3. 如果不想引导智能体，而是想将消息加入队列，请按 `⌥⌘Enter` / `Ctrl+Alt+Enter`。消息会显示在 composer 上方的列表中，并带有 **Queued** 标记。

composer 的 **+** 菜单中的 **Send and Steer** 可以互换这两组按键。关闭该选项后，`⌘Enter` / `Ctrl+Enter` 会将消息加入队列，而带有 `⌥` / `Alt` 的按键用于引导。

LeapMux 将队列保存在智能体所在的机器上。重新加载页面、在另一台设备上打开 LeapMux 或重启 LeapMux 后，消息都会保留。

在命令行中，`leapmux agent send` 会将消息插入正在运行的轮次，与应用中 `⌘Enter` / `Ctrl+Enter` 的默认行为相同。如果智能体当时无法接收消息，消息会在队列中等待。此时，输出会说明原因，以及哪个命令可以让智能体更早收到该消息。

以下选项可以更改送达方式：

- `--queue` 会将消息加入队列，智能体会在正在运行的轮次结束后读取该消息。
- `--at +10m` 会定时发送消息。
- 如果正在运行的轮次无法接收消息，`--steer` 会失败。此时，消息会在队列中等待。
- `--preempt` 会中断正在运行的轮次，并接着发送该消息。它适用于所有智能体，但该轮次尚未完成的工作会丢失。

使用 `--wait` 时，命令会等待对您的消息的回复。除非添加 `--steer` 或 `--preempt`，否则这样的消息会加入队列。

## 更改等待中的消息 {#change-the-messages-that-wait}

{{< screenshot src="input-queue" alt="composer 上方的三条排队消息。其中两条带有 Move Up、Move Down、Edit、Delete 和 Steer 按钮。第三条已设置定时，并显示日期和时间。composer 显示 Pause Queue、Interrupt、日历按钮和 Send" caption="composer 上方的输入队列。最后一条消息已设置定时。" >}}

队列中的每条消息都有以下控件：

| 控件 | 作用 |
| --- | --- |
| **Steer** | 将消息插入正在运行的轮次。 |
| **Move Up**、**Move Down** | 更改顺序。也可以拖动消息。 |
| **Edit** | 将消息放回 composer，以便更改其文本或时间。 |
| **Take Over** | 当队列中的某条消息已在某个 composer 中（例如在另一台设备上）时，取代 **Edit**。 |
| **Delete** | 移除消息。点击后，再次点击以确认。 |

composer 为空时，按 `⌘Enter` / `Ctrl+Enter` 会将智能体可以接收的第一条消息插入正在运行的轮次。如果队列已暂停，该按键会先恢复队列。如果该消息显示 **Preempt** 而不是 **Steer**，该按键的作用与 **Preempt** 相同。请参阅[消息显示 Preempt 而不是 Steer](#the-message-shows-preempt-and-not-steer)。

如果智能体在读取插入的消息之前将其丢弃（例如在中断之后），LeapMux 会将该消息放回队列，并在聊天中说明这一情况。

## 定时发送消息 {#schedule-a-message}

1. 输入消息，然后点击 **Send** 旁边的日历按钮（**Schedule Send**）。
2. 选择日期和时间，然后点击 **Schedule**。
3. 点击 **Send**。

{{< screenshot src="schedule-send-popover" alt="弹出窗口，其中有 Send not earlier than 字段、日期和时间，以及 Clear Schedule、Cancel 和 Schedule 按钮" caption="时间采用浏览器的时区。" >}}

消息会在队列中等待到指定时间。随后，它会与其他等待中的消息一起排队，因此会先等仍在运行的轮次结束。智能体所在的机器必须处于开机状态。如果届时机器已关闭，消息会在 LeapMux 重新在该机器上运行时发出。

## 暂停和恢复队列 {#pause-and-resume-the-queue}

如果想准备消息但暂不发送，请点击 **Pause Queue**。正在运行的轮次会继续，**Send** 按钮显示为 **Queue**，所有新消息都会等待。点击 **Resume Queue** 可恢复队列。

在以下情况下，LeapMux 会自动暂停队列，composer 上方的提示会说明原因：

- 您或另一个智能体中断了该智能体。
- 智能体已停止。
- LeapMux 在智能体工作时重启，例如因为更新。
- 某条消息没有送达智能体，或者可能没有送达。
- 智能体需要重新登录。请参阅[恢复登录](#recover-a-login)。
- [自动化运行](/docs/automations/runs/)已结束。来自其他智能体的消息会在那里等待，直到您自行恢复队列。

查看原因，检查等待中的消息，然后点击提示中的 **Resume**。

## 自动重试 {#automatic-retries}

LeapMux 可以在出错后让智能体继续工作。这类请求会以定时消息的形式显示在队列中：

- **Auto-retry (usage limit)：**\ 智能体已达到您的套餐限额，并报告了限额的重置时间。消息会在该时间之后不久发出。
- **Auto-retry (server error)：**\ 模型服务的临时错误导致轮次结束。消息会在大约 10 秒后发出。如果继续出错，LeapMux 会延长等待时间，最长约 3 分钟。

可以像处理自己的消息一样编辑或删除这类消息。轮次成功后，该消息会被移除。LeapMux 不限制重试次数。如果不希望智能体继续，请删除该消息。

## 来自其他智能体的消息 {#messages-from-other-agents}

其他智能体可以使用 `leapmux agent send` 发送消息。聊天和队列会显示发送方标签页的图标和标题。可以移动和删除这类消息，也可以将其插入正在运行的轮次，但不能编辑。与您自己的消息一样，以 `/` 开头的消息会作为命令运行。

## 如果出现问题 {#if-something-goes-wrong}

### 消息没有送达智能体 {#a-message-did-not-reach-the-agent}

该消息显示 **Failed** 或 **Delivery uncertain**，其后的消息会等待。查看消息中的错误信息，然后点击 **Retry**（圆形箭头）或删除该消息。

**Delivery uncertain** 表示智能体可能已收到该消息。请先查看聊天，因为重试可能会再次发送该消息。LeapMux 会要求您确认这类重试。

### 用带文件的消息引导智能体，但消息仍在等待 {#a-message-with-a-file-waits-although-you-steered-it}

以下智能体在轮次中只接受某些类型的文件。带有其他类型文件的消息会等到下一个轮次。

- Claude Code、Grok Build、ZCode 和 Hermes 接受文本文件和图片。
- Command Code 只接受文本文件。

对于 ZCode 和 Hermes，LeapMux 会将引导时发送的图片保存在 Git worktree 根目录下的 `.leapmux/uploads/` 中；如果不在 Git 仓库中，则保存在工作目录下的同一路径中。智能体随后读取该文件。

### 消息显示 Preempt 而不是 Steer {#the-message-shows-preempt-and-not-steer}

智能体此时无法在轮次中接收消息，例如 GitHub Copilot 正在压缩上下文时。您的消息会在队列中等待。**Preempt**（抢占）使该消息成为智能体接下来读取的消息：

- **在轮次运行期间：**\ LeapMux 会中断该轮次。该轮次尚未完成的工作会丢失。
- **在智能体压缩上下文期间：**\ LeapMux 不会中断压缩。消息会显示 **Next, waiting for the compaction to end**。压缩结束且轮次继续后，LeapMux 会中断该轮次。

如需取消等待中的抢占，请编辑或删除该消息，或者暂停队列。如果用另一条消息进行抢占，后一条消息会取代前一条。如果智能体尚未读取之前插入轮次的消息，它可能会先读取那条消息。

以下两组按键与 **Preempt** 的作用相同：

- **composer 为空时：**\ `⌘Enter` / `Ctrl+Enter`。它作用于第一条显示 **Preempt** 的消息。
- **composer 中有文本时：**\ `⌥⌘Enter` / `Ctrl+Alt+Enter`，但仅在 **Send and Steer** 关闭时有效。它会发送您的文本，并用该文本进行抢占。

### 恢复登录 {#recover-a-login}

当 Codex 需要重新登录时，它的队列会停止，composer 上方的提示会提供 **Recover Login**。

1. 在运行该智能体的机器上重新登录 Codex。
2. 点击提示中的 **Recover Login**。随后会打开一个对话框，其中已选中 **This tab**。如需包括这台机器上所有需要重新登录的 Codex 标签页，请选择 **This Worker**。如需包括您的所有机器，请选择 **All Workers**。
3. 点击对话框中的 **Recover Login**。此操作会停止这些标签页中仍在运行的工作，并使用新的登录信息重启智能体。

随后队列会继续，除非是您自己暂停了队列。之前发送失败的消息会一直等待，直到您点击 **Retry**。

### 队列不再接收消息 {#the-queue-takes-no-more-messages}

一个队列最多可容纳 100 条消息和 100 MiB 的文件。请删除一条消息，或等待智能体读取一条消息。

## 相关页面 {#related}

- [与智能体聊天](/docs/agents/chat/)：附加文件和停止轮次。
- [重启、恢复与分叉](/docs/agents/restart-and-fork/)：重启对队列的影响。
- [在脚本中等待智能体](/docs/cli/waits-and-events/)：从命令行发送消息并读取回复。
- [`leapmux agent queue`](/docs/reference/commands/agents/#leapmux-agent-queue)：从命令行读取和更改队列。
