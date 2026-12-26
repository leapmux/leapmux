---
title: "共享记忆与角色"
description: "让所有厂商的智能体共用一套记忆：保存事实，决定智能体可以添加哪些内容，为智能体分配角色，并导入您已有的笔记。"
type: docs
weight: 5
source_blob: df5b25b065d402a5876950c7833114af622b6652
---

共享记忆保存事实和指令，供 LeapMux 中的所有智能体读取，无论智能体来自哪个厂商。本页介绍如何开启共享记忆、如何管理其中的条目，以及 LeapMux 将它们存储在哪里。

一个**条目**记录一个事实，例如“测试数据库需要使用端口 5433”。大多数条目由智能体保存，您也可以自行添加条目。**指令**是仅由您编写的规则，例如“切勿推送到 main 分支”。

## 开启共享记忆 {#turn-the-shared-memory-on}

新账户的共享记忆默认关闭。

1. 打开 **Preferences → Memory**。
2. 开启 **Shared memory**。

该开关旁的说明列出了开启后的变化：

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, GitHub Copilot, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start.（由 LeapMux 启动的智能体共用一套记忆。开启后，Claude Code、Codex、GitHub Copilot 和 Muse Code 在 LeapMux 中启动时不使用自己的记忆。在 LeapMux 之外，一切不变。对于已经在运行的智能体，它自己的记忆会在下次启动时发生变化。）

其他智能体都会保留各自的设置。例如，如果您开启了 Grok Build 或 Oh My Pi 自己的记忆，它在 LeapMux 中也会保持开启。

如果以后关闭共享记忆，LeapMux 会保留其中的条目。

{{< screenshot src="memory-preferences" alt="Memory 类别，其中有 Shared memory 开关、Smart 与 Bypass 两个选项、导入功能，以及保存记忆的机器列表" caption="Preferences → Memory" >}}

## 查看和更改条目 {#read-and-change-the-entries}

打开 **Workspaces** 旁的 **`⋯`** 菜单，然后选择 **Memory…**。也可以在[命令面板](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)中选择 **Open Memory**。

{{< screenshot src="memory" alt="左侧是记忆的各个层级，右侧是一个仓库的指令和条目" caption="一个仓库的条目" >}}

左侧的列表显示各个层级。**层级**决定哪些智能体会收到条目：

| 层级 | 收到条目的智能体 |
| --- | --- |
| **You** | 所有机器上的所有智能体 |
| 仓库 | 您每台机器上在该仓库中工作的所有智能体 |
| 工作空间 | 该工作空间中的所有智能体 |
| 角色 | 具有该[角色](#give-an-agent-a-role)的所有智能体 |

如果两个条目相互矛盾，LeapMux 会要求智能体遵循更具体的条目，优先顺序依次为工作空间、角色、仓库和 **You**。`AGENTS.md` 优先于没有 **Confirmed** 标记的条目。

- **Add Entry** 会将条目添加到您正在查看的层级。
- **Edit** 用于更改条目。更改后，**Confirmed** 标记表示您已认可该条目的文本。文本框的用法与聊天的 composer 相同，但在这里，`Enter` 始终用于换行。按 `⌘Enter` / `Ctrl+Enter` 可以保存。
- **Move to** 会将条目移到另一个层级。选中多个条目，可以将它们一起移动。
- **Undo** 会撤销带有 **New** 标记的条目的最近一次更改。这项更改是智能体在您上次查看记忆之后做出的。
- **History…** 会显示以前的版本，以及每个版本的编写者。
- 列表末尾的 **Deleted** 包含可以恢复的条目。

LeapMux 会将已删除的条目和以前的版本保留 {{< duration account-store-retention >}}。每个层级最多包含 500 个条目，每个条目的文本最多为 4,096 字节。

正在运行的智能体会随下一次输入收到更改。其 [**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session) 中的 **Memory** 行显示智能体目前已收到的内容。

## 决定智能体可以更改的内容 {#decide-what-agents-may-change}

**Preferences → Memory → When an agent changes the memory** 有两种模式：

- **Smart** 是默认模式。智能体保存有关仓库或工作空间的事实时，不会询问您。如果条目将提供给所有智能体或某个角色，或者智能体要更改已确认的条目，它会先询问您。
- **Bypass** 允许智能体保存、更改和删除条目，而无需询问您。

该模式不影响智能体可以运行的内容。如需控制这方面的权限，请参阅[权限与审批](/docs/agents/permissions/)。无论使用哪种模式，只要 LeapMux 识别出文本中包含密码、令牌或密钥，就会拒绝该文本。智能体永远无法更改指令、角色或这些设置。

{{< screenshot src="memory-question" alt="想要添加条目的智能体提出的问题，其中有 Deny 和 Allow 按钮，以及 Allow 旁边的菜单" caption="在添加面向所有智能体的条目之前，智能体会先询问您。" >}}

问题会显示在[需要您处理的标签页列表](/docs/workspace/attention/)中。智能体不会等待您回答，而是继续工作，并随下一次输入收到您的回答。

- **Allow** 会保存条目，并将其标记为已确认。
- **Allow for This Workspace Only** 位于 **Allow** 旁边的菜单中，会将文本保存为该工作空间的条目。如果智能体想要更改某个条目，则对于该工作空间之外的所有智能体，原条目保持不变。此时会出现一条消息，说明原条目仍然保留，点击其中的 **Undo** 按钮可以删除新条目。
- **Edit Before Allowing…** 位于同一个菜单中，可以让您先更改文本，再允许。如需将条目保存到其他层级，请改用命令 `leapmux memory approve <change> --level <level>` 回答。命令 `leapmux memory requests` 会列出等待您决定的更改。
- **Deny** 不会保存任何内容。如需告诉智能体拒绝的原因，请点击问题本身，然后在对话框中写明原因。

## 为智能体分配角色 {#give-an-agent-a-role}

角色是一种只需定义一次的职责，例如“Reviewer”（审查者）。它可以为新的智能体选定程序、模型、推理强度和权限。具有该角色的所有智能体都会收到它的指令和条目。

1. 打开共享记忆，然后在左侧的列表中选择 **New Role…**。
2. 输入名称和指令。**Starts with** 下的每个选项都可以保留为 **Not set**。此时，启动器会沿用它上次的选择。
3. 在启动器中，点击消息输入框上方的 **No Role**，然后选择角色。

启动器会填入该角色的选项。如需为正在运行的智能体更换角色，请右键点击其标签页，然后选择 **Role**。智能体会随下一次输入收到新的指令，但其程序和模型保持不变。

即使共享记忆已关闭，角色仍然有效。此时，具有该角色的智能体会收到指令，但不会收到条目。所有智能体仍可通过命令读取全部角色及其指令，但无法读取共享记忆中的其他内容。

如果需要独立的意见，还可以[让新的智能体在启动时不使用工作空间的记忆](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab)。

## 导入已有的笔记 {#import-the-notes-that-you-have}

许多智能体程序会保存自己的笔记。只有在您导入这些笔记之后，其他智能体才能看到它们。

1. 打开 **Preferences → Memory**，然后点击 **Import Their Memories…**。
2. 选择机器和程序。
3. 选中笔记，为每条笔记选择层级，然后点击 **Import**。

LeapMux 绝不会更改或删除这些程序的文件。再次导入时，LeapMux 会识别出您以前导入过的笔记。

| 程序 | 笔记的存储位置 |
| --- | --- |
| Claude Code | `~/.claude/projects/<project>/memory/` |
| Codex | `~/.codex/memories/MEMORY.md` |
| ZCode | `~/.zcode/cli/memories/projects/<project>/memory/` |
| Qoder CLI | `~/.qoder/memory/` 和 `~/.qoder/projects/<project>/memory/` |
| Muse Code | `~/.local/share/muse/memory/`，以及仓库中的 `.agents/memory/` |
| Grok Build | `~/.grok/memory-v2/` |
| Oh My Pi | 其文件夹 `memories` 中的 `learned.md` |
| Command Code | `~/.commandcode/taste/`，以及仓库中的 `.commandcode/taste/` |
| Hermes | `~/.hermes/memories/` |
| Antigravity CLI | `~/.gemini/antigravity/memory/` |

LeapMux 无法导入 GitHub Copilot 的笔记，因为该程序将笔记保存在 GitHub 上。

## 将条目写入 AGENTS.md {#write-entries-into-agentsmd}

如果您的团队和 LeapMux 之外的智能体也需要某个事实，请将其移到 `AGENTS.md` 中。

1. 在共享记忆中打开该仓库，然后点击 **Incorporate into AGENTS.md…**。启动器会打开，其中已填好这项任务，并选定新的 worktree。
2. 选择智能体，然后点击 **Send**。智能体会在单独的分支上，将仍然属实的条目写入该文件。
3. 审查该分支，然后将其合并。

默认分支包含某个条目的文本后，LeapMux 会删除该条目。如果启动这项任务的是智能体而不是您，则在删除每个带有 **Confirmed** 标记的条目之前，LeapMux 都会先询问您，**Bypass** 模式除外。条目删除后的 {{< duration account-store-retention >}}内，仍然可以在 **Deleted** 下找到它。

## 记忆与标题的存储位置 {#where-leapmux-keeps-the-memory-and-the-titles}

您的每台机器都保存完整的共享记忆和所有工作空间的标题，并以明文形式存储在该机器 Worker 的 `worker.db` 文件中。Hub 只负责将一台机器上的更改传递给其他机器，而且无法读取这些更改。这能提供哪些保护，请参阅[信任模型](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)。

- **必须至少有一台机器在线。**\ 否则，应用会显示它最后获取的标题和条目，而您无法更改它们。
- **新机器**会从另一台在线的机器获取副本。在此之前，它只能保存新条目和新工作空间的标题。如果您的其他机器已经不存在，请在 LeapMux 中[移除这些机器](/docs/machines/workers/#remove-a-machine)。之后，新机器会以已有的内容继续工作。
- **曾经离线的机器**会在恢复连接后收到更改。如果离线时间超过 {{< duration account-store-retention >}}，它会收到完整的副本。
- **您移除的机器**会在磁盘上保留其副本，但不会再收到更改。如果它是您唯一的机器，您会失去共享记忆和标题，除非[重新注册同一台机器](/docs/self-hosting/managing-workers/#remove-a-worker)。

**Preferences → Memory → Where LeapMux keeps it** 会列出这些机器，并显示哪些机器已是最新状态。

### 保留备份 {#keep-a-backup}

第二台机器就是所有内容的备份。如果您只有一台机器，请不时执行以下任一操作：

- **将记忆保存到文件。**\ 在任意层级的 **`⋯`** 菜单中选择 **Export All…**。该文件包含条目、指令、角色和已关联的仓库，但不包含以前的版本、已删除的条目和标题。如需重新导入，请点击 **Import Their Memories…**，然后在程序列表中选择 **Exported File…**。
- **[备份 Worker](/docs/self-hosting/upgrade-backup-remove/)。**\ 只有 `worker.db` 的副本才会同时包含工作空间的标题。

## 个别智能体的限制 {#limits-of-single-agents}

- **Command Code** 会收到记忆，但只有在使用 **Bypass permissions** 时才能保存条目。在另一种模式下，它会拒绝所有需要权限的命令。
- **Codex 和 Muse Code** 的沙盒禁用网络时，它们必须在沙盒之外运行 `leapmux`，因此会请求许可。除 Windows 机器外，LeapMux 会自行[允许简单的 `leapmux memory` 命令](/docs/agents/permissions/#answer-an-approval-prompt)。其他审批请求都会向您显示。
- **程序的子智能体**不会自动收到记忆，Codex、Antigravity CLI 和 DeepSeek Harness 的子智能体除外。子智能体可以使用 `leapmux memory list` 读取记忆。

## 使用命令行 {#use-the-command-line}

```sh
leapmux memory list --search "test database"
leapmux memory create "The test database needs port 5433." --title "Port of the test database"
leapmux memory export --output memory.md
leapmux agent open --role Reviewer
```

所有命令请参阅[记忆与角色命令](/docs/reference/commands/memory/)。

## 如果出现问题 {#if-something-goes-wrong}

### 两个仓库需要共享条目 {#two-repositories-should-share-their-entries}

LeapMux 根据远程仓库来识别仓库。更改 checkout 的远程仓库后，LeapMux 会询问您是否保留条目。对于 fork 仓库或镜像仓库，请在该仓库的 **`⋯`** 菜单中选择 **Same Repository As…**。此后，两个仓库的智能体都会读取两个仓库的条目。

### 条目显示“Not sent yet”（尚未发送） {#an-entry-shows-not-sent-yet}

此机器无法连接到 Hub，或者仍在等待另一台机器提供共享记忆的副本，因此其他机器和任何智能体都还没有收到该条目。恢复连接或收到副本后，LeapMux 会发送该条目。

## 相关页面 {#related}

- [需要您处理的标签页](/docs/workspace/attention/)：回答智能体的问题。
- [启动智能体](/docs/agents/start-an-agent/)：选择程序、模型和角色。
- [归档或删除工作空间](/docs/workspace/archive-and-delete/)：决定如何处理工作空间的条目。
