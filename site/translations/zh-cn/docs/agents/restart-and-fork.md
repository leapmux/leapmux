---
title: "重启、恢复与分叉"
description: "更新或重新登录后在原标签页中重启智能体、在新标签页中恢复旧会话、分叉对话，以及解决智能体无法启动的问题。"
type: docs
weight: 6
source_blob: 5989879c168e70379886a66919cce6e0e292e339
---

本页介绍如何加载智能体的新版本、如何继续旧的对话，以及如何从同一对话尝试另一个方向。

| 目的 | 操作 | 结果 |
| --- | --- | --- |
| 加载新版本、新的登录信息或更改后的 MCP 配置 | [重启](#restart-an-agent) | 同一标签页，同一对话 |
| 继续当前没有标签页的对话 | [恢复](#resume-an-old-session) | 包含旧对话的新标签页 |
| 尝试另一个方向，并保留原来的方向 | [分叉](#fork-a-conversation) | 包含对话副本的新标签页 |
| 放弃当前对话并重新开始 | 发送 `/clear` | 同一标签页，上下文为空 |

LeapMux 也会自动恢复智能体。LeapMux 停止后再次启动时，每个智能体标签页都会显示其聊天，智能体会在您发送下一条消息时继续对话，但已结束的[自动化运行](/docs/automations/runs/)中的智能体除外，LeapMux 不会自动恢复它。[哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)说明了哪些情况会使智能体停止。

## 重启智能体 {#restart-an-agent}

重启会结束智能体的程序，并在同一标签页中重新启动它。这会停止智能体的轮次和后台工作。标签页会保留其位置、文件夹、设置、聊天、草稿和队列。

1. 右键点击标签页，或打开 composer 的 **+** 菜单，然后选择 **Restart Agent…**。随后会打开一个对话框，其中已选中 **This tab**。
2. 点击 **Restart Tab**。如果智能体正忙，对话框会说明这一点，按钮则显示为 **Stop Work and Restart**。如需先让智能体完成工作，请点击 **Cancel**。

LeapMux 会要求智能体恢复其对话。某些智能体只有在您发送下一条消息时才会检查对话能否恢复。

Hermes 标签页改为显示 **Restart Hermes Gateway…**，因为所有 Hermes 标签页共用一个后台服务。请参阅[重启 Hermes 网关](/docs/agents/hermes-gateway/)。

请在智能体空闲时更新它，因为更新可能会替换对话正在使用的程序。某些智能体运行时，LeapMux 会关闭其自动更新，[对应智能体的页面](/agents/)会说明这一点。其他智能体可能随时自行更新。

### 重启多个智能体 {#restart-several-agents}

在对话框中，选择 **This Worker** 可重启这台机器上同一种智能体的所有标签页，选择 **All Workers** 则包括您的所有机器。Worker 是在机器上运行智能体的程序。然后执行以下步骤：

1. 打开 **View Affected Tabs**，取消选中不想重启的每个标签页的复选框。
2. 点击显示标签页数量的按钮，例如 **Restart 3 Tabs**，或点击 **Stop Work and Restart**。
3. 当消息中出现 **View Results** 时，点击它即可查看每个标签页的结果。

该对话框只列出同一种类的智能体，不包括已归档的工作空间和离线的机器，也不包括子智能体，因为子智能体在其主智能体的程序中运行。

从命令行操作时，请在命令中列出要重启的智能体：

```sh
leapmux agent restart <agent> <agent>
```

除非添加 `--allow-busy`，否则该命令会拒绝重启正忙的智能体。它会逐个重启智能体，并在第一次失败时停止。错误信息会说明哪些智能体已重启，哪些没有。

## 通过故障转移切换智能体 {#switch-agents-with-failover}

打开智能体标签页的菜单，选择 **Failover to Another Agent…**。选择接替的智能体，根据需要添加交接说明，然后点击 **Fail Over**。轮次失败时，composer 上方也会显示 **Failover…**。

LeapMux 会先启动接替的智能体，再停止前一提供方的智能体。接替的智能体会保留 tile、worktree、角色以及可迁移的排队消息。依赖前一提供方原生审批请求或提问的输入会留在上一次尝试中。LeapMux 会将这些输入报告为未送达。

打开 **Info**，点击 **Previous Attempt** 即可阅读上一次尝试的对话记录。点击 **Open in Tab**，即可将只读的对话记录与接替的智能体并排显示。关闭对话记录后，接替的智能体会继续运行。只要 LeapMux 还保留关联，使用旧智能体的 ID 查找当前标签页时，就会找到接替的智能体。分叉会创建一个单独的标签页，并为其启动独立会话。

{{< screenshot src="agent-failover" alt="Failover to Another Agent 对话框，显示当前标签页、接替选项、交接说明和 Fail Over 按钮。" >}}

若要在命令行中切换，请运行 `leapmux agent failover <agent> --provider codex`。

## 恢复旧会话 {#resume-an-old-session}

会话是保存在智能体文件中的一段对话。可以继续您在 LeapMux 中关闭的会话，也可以继续您在终端中启动的会话。

1. [打开启动器](/docs/agents/start-an-agent/)，然后选择旧会话所在的机器、文件夹和智能体。
2. 点击消息输入框上方的 **Options**。
3. 在 **Resume an existing session** 下选择会话。列表会显示此文件夹中最近会话的标题和距今时间。
4. 输入消息并点击 **Send**，或点击 **Open Without Sending**。

如果会话来自终端，请先在终端中结束该智能体，然后再恢复会话。两个程序同时使用一个会话可能会损坏该会话。新的聊天开始时可能不显示旧消息，但智能体记得这些消息。

列表最多包含 50 个最新的会话，且不包括已在打开的标签页中使用的会话。如需使用其他会话，请选择 **Enter a session ID…**。如果 LeapMux 没有找到会话，则会显示一个用于输入 ID 的字段，而不显示列表。对于将会话保存在文件中的智能体（例如 Pi），也可以输入该文件的路径。

恢复的会话不一定以新智能体的模式启动。Claude Code 会以 **Default** 启动，该模式比 **Auto Mode** 更频繁地询问您。请检查 composer 下方的模式。

## 分叉对话 {#fork-a-conversation}

分叉会打开第二个智能体，它继承同一段对话。此后，两个智能体相互独立。

1. 等待智能体完成当前轮次。
2. 右键点击其标签页，然后选择 **Fork Agent…**。启动器会以该智能体的设置打开。
3. 选择要复制的内容：
   - **Conversation history** 复制对话和设置。分叉在同一台机器上运行。
   - **Settings only** 复制智能体、模型、选项和文件夹，并开始一段空的对话。即使智能体正忙，或者要使用另一台机器，也可以选择此选项。
4. 如需为分叉提供单独的文件，请点击显示 Git 模式的按钮，然后选择 **Create New Worktree**。
5. 输入第一条消息并发送。

分叉会保留智能体的上下文和[角色](/docs/workspace/shared-memory/#give-an-agent-a-role)，并且可以使用其模型服务的提示词缓存。它不会沿用您为第一个智能体添加的文件夹。请在启动器中重新添加这些文件夹。

某些智能体只能将对话复制到同一文件夹中。当您选择其他文件夹或新的 worktree 时，启动器会说明这一点。如需在那里启动，请选择 **Settings only**。

从命令行操作：

```sh
leapmux agent fork <agent> "Try it with a queue" --worktree try-queue
leapmux agent fork <agent> --fresh --title reviewer
```

第一条命令将对话复制到新的 worktree 中。`--fresh` 只复制设置。请参阅 [`leapmux agent fork`](/docs/reference/commands/agents/#leapmux-agent-fork)。

## 如果出现问题 {#if-something-goes-wrong}

### 智能体无法启动 {#the-agent-does-not-start}

标签页会显示智能体的名称和“failed to start”，以及错误信息。

1. 查看错误信息。它通常会说明缺少该程序，或者智能体需要登录。
2. 在运行该智能体的机器上解决问题。
3. 点击错误信息下方的 **Restart Agent…**。

如果智能体无法恢复其对话，LeapMux 会保留聊天，而不会用空会话取代它。如需在同一标签页中启动新会话，请发送 `/clear`。如果找不到原因，请参阅[解决智能体与终端问题](/docs/troubleshooting/agents-and-terminals/)。

如果标签页显示 **Review Instructions**，则表示智能体需要您先回应才能启动。

### 智能体正在运行，但不读取您的消息 {#the-agent-runs-but-it-does-not-read-your-messages}

启动失败会暂停队列。检查等待中的消息，然后点击 composer 上方的 **Resume**。您自己设置的暂停在重启后也会保留。如果重启结果显示某个子智能体的输入仍处于暂停状态，请打开该子智能体的标签页，并点击其中的 **Resume**。请参阅[暂停和恢复队列](/docs/agents/input-queue/#pause-and-resume-the-queue)。

### 部分标签页没有重启 {#the-restart-did-not-reach-every-tab}

| 结果 | 处理方法 |
| --- | --- |
| **Skipped** | 检查之后标签页发生了变化。请重新执行重启。 |
| **Refused** | LeapMux 没有重启该标签页，例如因为无法连接到机器。结果下方的文本说明了原因。 |
| **Failed** | 打开该标签页，并查看错误信息。 |
| **Unconfirmed** | LeapMux 无法确定结果（例如因为连接已断开）。请先检查该标签页，因为智能体仍可能会重启。 |
| **Not attempted** | LeapMux 在出现未确认的结果后停止了操作。请针对这些标签页重新执行重启。 |

在对话框中，**Retry Checks** 会重新查找 LeapMux 无法检查的标签页。也可以不包括这些标签页，只重启其他标签页。

## 相关页面 {#related}

- [启动智能体](/docs/agents/start-an-agent/)：启动器及其选项。
- [消息排队、定时发送与引导智能体](/docs/agents/input-queue/)：等待中的消息会如何处理。
- [您的机器（Worker）](/docs/machines/workers/)：重启一台机器上的所有内容，而不只是一个智能体。
