---
title: "共享记忆与角色"
description: "让所有厂商的智能体共用一套记忆：保存事实，审查智能体的更改，为智能体分配角色，并导入您已有的笔记。"
type: docs
weight: 5
source_blob: d60ee36ca81a3670d9b9310958c548f4ad37abb4
---

共享记忆保存事实和指令，供 LeapMux 中的所有智能体读取，无论智能体来自哪个厂商。本页介绍如何开启共享记忆、如何管理其中的条目，以及 LeapMux 将它们存储在哪里。

一个**条目**记录一个事实，例如“测试数据库需要使用端口 5433”。大多数条目由智能体保存，您也可以自行添加条目。**指令**是由您批准或编写的规则，例如“切勿推送到 main 分支”。

## 开启共享记忆 {#turn-the-shared-memory-on}

新账户的共享记忆默认关闭。

1. 打开 **Preferences → Memory**。
2. 开启 **Shared memory**。

该开关旁的说明列出了开启后的变化：

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start. High-impact changes by agents appear in Tabs That Need You, and every change stays recoverable for 30 days.（由 LeapMux 启动的智能体共用一套记忆。开启后，Claude Code、Codex 和 Muse Code 在 LeapMux 中启动时不使用自己的记忆。在 LeapMux 之外，一切不变。对于已经在运行的智能体，它自己的记忆会在下次启动时发生变化。智能体所做的高影响更改会显示在需要您关注的标签页中，且每项更改在 30 天内都可恢复。）

其他智能体都会保留各自的设置。例如，如果您开启了 Grok Build 或 Oh My Pi 自己的记忆，它在 LeapMux 中也会保持开启。

如果以后关闭共享记忆，LeapMux 会保留其中的条目。

{{< screenshot src="memory-preferences" alt="Memory 类别，其中有 Shared memory 开关、导入功能，以及保存记忆的机器列表" caption="Preferences → Memory" >}}

## 查看和更改条目 {#read-and-change-the-entries}

打开 **Workspaces** 旁的 **`⋯`** 菜单，然后选择 **Memory…**。也可以在[命令面板](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)中选择 **Open Memory**。

{{< screenshot src="memory" alt="左侧是记忆的各个层级，右侧是一个仓库的指令和条目" caption="一个仓库的条目" >}}

LeapMux 会在标签页中打开 **Memory**。将该标签页与聊天或文件并排显示，即可对照指令检查工作内容。可以在该标签页中查看条目的历史记录、编辑角色或审查要导入的内容。各个工作空间可以分别显示同一份共享记忆中的不同条目。如果无法打开标签页，LeapMux 会打开对话框。

左侧的列表显示各个层级。**层级**决定哪些智能体会收到条目：

| 层级 | 收到条目的智能体 |
| --- | --- |
| **You** | 所有机器上的所有智能体 |
| 仓库 | 您每台机器上在该仓库中工作的所有智能体 |
| 工作空间 | 该工作空间中的所有智能体 |
| 角色 | 具有该[角色](#give-an-agent-a-role)的所有智能体 |

如果两个条目相互矛盾，LeapMux 会要求智能体遵循更具体的条目，优先顺序依次为工作空间、角色、仓库和 **You**。`AGENTS.md` 优先于没有 **Confirmed** 标记的条目。

层级只用于整理记忆，不会隔离您的智能体：能够运行命令的智能体也可以读取和更改其他仓库的条目。每项更改在 {{< duration account-store-retention >}}内都可以撤销。

- **Add Entry** 会将条目添加到您正在查看的层级。
- **Edit** 用于更改条目。更改后，**Confirmed** 标记表示您已认可该条目的文本。文本框的用法与聊天的 composer 相同，但在这里，`Enter` 始终用于换行。按 `⌘Enter` / `Ctrl+Enter` 可以保存。
- **Move To** 会将条目移到另一个层级。选中多个条目，可以将它们一起移动。
- **Undo** 会撤销带有 **New** 标记的条目的最近一次更改。这项更改是智能体在您上次查看记忆之后做出的。
- **History…** 会显示以前的版本，以及每个版本的编写者。
- 列表末尾的 **Deleted** 包含可以恢复的条目。

LeapMux 会将已删除的条目和以前的版本保留 {{< duration account-store-retention >}}。每个层级最多包含 500 个条目，每个条目的文本最多为 4,096 字节。

如果条目较长，其他智能体通常只会看到标题和第一句话，因此请在这两处都写明关键事实。它们还会看到条目最近一次编写或确认的日期。如果条目是智能体在某个分支上编写的，在该分支合并之前，它们还会看到该分支的名称。导入的笔记会保留其在原程序中的编写日期。

正在运行的智能体会随下一次输入收到更改。其 [**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session) 中的 **Memory** 行显示智能体目前已收到的内容。

## 审查智能体的更改 {#review-what-agents-change}

智能体对共享记忆、角色、指令、记忆设置和启动默认值所做的更改会立即生效，早期版本在 {{< duration account-store-retention >}}内均可恢复。只要 LeapMux 识别出文本中包含密码、令牌或密钥，就始终会拒绝该文本，并移除不可见字符，因此您和智能体读到的文本相同。

**Repository** 或 **Workspace** 层级的常规未确认条目会在 **Memory…** 中显示 **New** 标记和一键 **Undo** 按钮。高影响更改会在[需要您处理的标签页](/docs/workspace/attention/)中显示审查卡片：

- **角色、指令、记忆设置和启动默认值：**\ 智能体的每次创建、编辑或删除操作都会显示一张卡片，即使在共享记忆已关闭时也是如此。
- **高影响条目：**\ 智能体对 **You** 条目、**Role** 条目或 **Confirmed** 条目所做的每项更改，将条目移入 **You** 或 **Role**，因已删除分支而进行的整理删除或移动，以及对已有活动卡片的条目进行的任何后续更改。

{{< screenshot src="memory-question" alt="Tabs That Need You 中的 New Entry: Token rotation 审查卡片，带有 Review…、Snooze、Dismiss 和 Delete 按钮" caption="智能体的高影响更改会在 Tabs That Need You 中显示审查卡片。" >}}

借助[需要您处理的标签页](/docs/workspace/attention/)中的每张卡片，您都可以在不中断智能体的情况下处理更改：

- **Review…** 会打开一个对话框，显示当前状态、自第 1 版以来的累计更改，以及每个早期版本及其各自的 **Restore** 按钮。点击 **Show Source** 可查看指令的 Markdown 源码。点击 **Acknowledge** 可保留当前状态并清除卡片。
- **Restore**（存在多个早期版本时显示为 **Restore…**）会将目标还原到早期版本。还原 **Deleted Role** 会同时恢复该角色以及随它一并删除的所有条目（跳过您已还原或移至他处的条目）。
- **Delete** 会删除新创建的条目或角色。如果新角色已有条目或后续编辑，**Delete** 会先打开审查对话框，避免静默丢失任何内容。
- **Snooze** 可将卡片隐藏 30 分钟、2 小时或直到明天 9:00，**×**（Dismiss）则会清除卡片并保留当前状态。只有您才能关闭或延后卡片、关联仓库或导入笔记。

{{< screenshot src="role-approval-dialog" alt="已更改的 Reviewer 角色的审查对话框，显示 Bypass 警告、当前角色字段、Changes since version 1、带各版本 Restore 按钮的 Earlier versions，以及 Acknowledge 按钮" caption="Review… 中已更改的角色会显示 Bypass 警告、累计差异和各版本的 Restore。" >}}

在命令行中，运行 `leapmux memory notices` 可列出活动中的审查卡片，运行 `leapmux memory notices <notice>` 可查看差异和早期版本，运行 `leapmux memory revert <notice>` 或 `leapmux role restore <role>` 可还原早期版本，运行 `leapmux role list --deleted` 可查看可恢复的已删除角色，运行 `leapmux memory dismiss <notice>` 或 `leapmux memory snooze <notice>` 可关闭或延后卡片。

## 为智能体分配角色 {#give-an-agent-a-role}

角色是一种只需定义一次的职责，例如“Reviewer”（审查者）。它包含指令、可选的 **When to use it** 说明，以及 **Starts with** 下按顺序排列的智能体列表。具有该角色的所有智能体都会收到它的指令和条目。

1. 打开共享记忆，然后在左侧的列表中选择 **New Role…**。
2. 输入 **Name**、可选的 **When to use it** 说明和 **Instructions**。
3. 在 **Starts with** 下选择程序、模型、推理强度和权限，或将某个选项保留为 **Not set**，让启动器使用您的[启动默认值](/docs/agents/permissions/#launch-defaults)或启动器上次的选择。
4. 在启动器中，点击消息输入框上方的 **No Role**，然后选择角色。

{{< screenshot src="role-dialog" alt="Edit Role 表单，其中包含 Name、When to use it、Instructions 以及 Starts with 下的智能体" caption="Edit Role：名称、何时使用、指令，以及 Starts with 下按顺序排列的智能体列表" >}}

启动器会填入该角色的选项。如需为正在运行的智能体更换角色，请右键点击其标签页，然后选择 **Role**。智能体会随下一次输入收到新的指令，但其程序和模型保持不变。

即使共享记忆已关闭，角色仍然有效。此时，具有该角色的智能体会收到指令，但不会收到条目。所有智能体仍可通过命令读取全部角色及其指令，并更改角色、指令、记忆设置或启动默认值；每项更改都会在[需要您处理的标签页](/docs/workspace/attention/)中显示审查卡片。

如果需要独立的意见，还可以[让新的智能体在启动时不使用工作空间的记忆](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab)。

### 为角色配置多个智能体 {#give-a-role-several-agents}

一个角色在 **Starts with** 下最多可以按优先级顺序列出 10 个智能体。

- 点击 **Add Agent** 可添加新行，通过拖动手柄或 **`⋯`** 菜单中的 **Move Up** 和 **Move Down** 可调整行的顺序。
- 打开某一行上的 **`⋯`** 菜单，可设置 **More Agent Options**、限制可以运行它的 **Machines**（确切名称，或含 `*` 和 `?` 的模式），或将 **Systems** 限制为 macOS、Linux 或 Windows。
- 使用该角色打开单个智能体时，LeapMux 会选择列表中第一个已安装且允许在该机器上运行的智能体。在启动器中，打开角色菜单并选择 **Agents of** `<role>` 下的某一项，可以选择该角色的其他智能体。
- 对于账户角色，如果角色中的每个智能体都只允许同一台确切的机器，启动器会自动选择该机器。仓库角色不会更改所选机器。
- [`/leapmux-review` 和 `/leapmux-council`](/docs/cli/agent-skills/) 等 Agent Skill 会读取 **When to use it**，并可按顺序从同一个角色中打开多个已就绪的智能体。

### 在仓库中共享角色 {#share-roles-in-a-repository}

将 `.leapmux/conf/roles.yaml` 放在 Git checkout 的顶层目录中，即可与团队共享角色：

```yaml
roles:
  - name: Reviewer
    when: A second opinion on a plan or a large diff.
    instructions: |
      Report only defects that you can prove in the code.
    agents:                         # The preferred one first.
      - provider: codex
        model: gpt-6.2
        effort: xhigh
        permissions: smart          # Or permission_mode.
        options:
          service_tier: fast
        workers: ["gpu-*"]          # Without it: each machine.
        systems: [linux]            # macos, linux, or windows. Without it: each system.
      - provider: claude
        model: opus
        effort: high
```

- **以哪个文件夹为准：**\ LeapMux 会在创建新的 worktree 或分支之前，从智能体的工作文件夹读取 `.leapmux/conf/roles.yaml`。Git 之外的文件夹和 Scratch 文件夹没有仓库角色。
- **两处出现同名角色：**\ 如果您的账户中也有同名角色（不区分大小写），按名称引用该角色时会优先使用您的账户角色。列表中会同时显示这两个角色，使用完整 ID `id:repository:<name>` 可选择仓库角色。
- **没有自己的记忆：**\ 仓库角色没有角色层级的共享记忆。请改用 `--level repository` 保存项目的事实。
- **更改适用于新的智能体：**\ 正在运行的智能体会保留启动时收到的指令。编辑 `.leapmux/conf/roles.yaml` 会对新的智能体以及重新分配该角色的智能体生效。
- **文件限制与错误：**\ 该文件必须是常规文件，大小不超过 256 KB。发生语法或 schema 错误时会显示出错行号，而不会隐藏您的账户角色。

仓库角色无需额外确认即可设置 **Bypass permissions**。在使用来自不受信任仓库的角色之前，请参阅[并非由您编写的内容](/docs/security/trust-model/#content-that-you-did-not-write)。

## 导入已有的笔记 {#import-the-notes-that-you-have}

许多智能体程序会保存自己的笔记。只有在您导入这些笔记之后，其他智能体才能看到它们。

1. 在 **Memory** 或 **Preferences → Memory** 中点击 **Import Memories…**。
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

## 定期整理 {#tidy-up-regularly}

随着共享记忆不断增长，可以设置一个自动化来审查条目、合并重复项、对照您的仓库检查过时的事实，并标记过时的条目。

1. 打开共享记忆（点击 **Workspaces** 旁的 **`⋯`** → **Memory…**）。
2. 在 **Memory** 的侧边栏中点击 **Tidy Up Regularly…**。随后会打开 **New Automation** 表单，并预先填入整理计划、指令和权限。
3. 选择机器、智能体和计划，然后点击 **Create Automation**。

如需从命令行创建该自动化，请运行 `leapmux memory tidy`（加 `--dry-run` 可预览）。

定期整理记忆的自动化的工作方式如下：

- **仅在变化足够多时运行：**\ 每次按计划运行之前，LeapMux 会检查自上次整理以来是否至少有 10 个条目发生了变化。如果发生变化的条目少于 10 个，则不会启动运行。
- **会显示审查卡片的更改：**\ 整理智能体会直接编辑或删除未确认的条目，而对已确认条目、用户层级条目、角色层级条目或已删除分支条目的更改会立即生效，并在[需要您处理的标签页](/docs/workspace/attention/)中显示审查卡片，供您在 {{< duration account-store-retention >}}内审查或还原。
- **费用：**\ 每次运行都会使用您的订阅或 API 密钥启动一次编程智能体会话，并跨仓库读取内容以核实事实。
- **跨仓库可见性：**\ 一个整理智能体可以看到该机器上您所有仓库的记忆，因此它可以将事实从一个仓库移到另一个仓库。
- **暂停或按需运行：**\ 打开侧边栏中该自动化工作空间的 **`⋯`** 菜单选择 **Pause** 或 **Run Now**，或在命令行中运行 `leapmux automation pause <automation>` 或 `leapmux automation run <automation>`。

## 将条目写入 AGENTS.md {#write-entries-into-agentsmd}

如果您的团队和 LeapMux 之外的智能体也需要某个事实，请将其移到 `AGENTS.md` 中。

1. 在共享记忆中打开该仓库，然后点击 **Incorporate into AGENTS.md…**。启动器会打开，其中已填好这项任务，并选定新的 worktree。
2. 选择智能体，然后点击 **Send**。智能体会在单独的分支上，将仍然属实的条目写入该文件。
3. 审查该分支，然后将其合并。

默认分支包含某个条目的文本后，LeapMux 会删除该条目。如果启动这项任务的是智能体而不是您，则在删除每个带有 **Confirmed** 标记的条目之前，LeapMux 都会先询问您。条目删除后的 {{< duration account-store-retention >}}内，仍然可以在 **Deleted** 下找到它。

## 记忆与标题的存储位置 {#where-leapmux-keeps-the-memory-and-the-titles}

您的每台机器都保存完整的共享记忆和所有工作空间的标题，并以明文形式存储在该机器 Worker 的 `worker.db` 文件中。Hub 只负责将一台机器上的更改传递给其他机器，而且无法读取这些更改。这能提供哪些保护，请参阅[信任模型](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)。

- **必须至少有一台机器在线。**\ 否则，应用会显示它最后获取的标题和条目，而您无法更改它们。
- **新机器**会从另一台在线的机器获取副本。在此之前，它只能保存新条目和新工作空间的标题。如果您的其他机器已经不存在，请在 LeapMux 中[移除这些机器](/docs/machines/workers/#remove-a-machine)。之后，新机器会以已有的内容继续工作。
- **曾经离线的机器**会在恢复连接后收到更改。如果离线时间超过 {{< duration account-store-retention >}}，它会收到完整的副本。
- **您移除的机器**会在磁盘上保留其副本，但不会再收到更改。如果它是您唯一的机器，您会失去共享记忆和标题，除非[重新注册同一台机器](/docs/self-hosting/managing-workers/#remove-a-worker)。

**Preferences → Memory → Where LeapMux keeps it** 会列出这些机器，并显示哪些机器已是最新状态。

### 保留备份 {#keep-a-backup}

第二台机器就是所有内容的备份。如果您只有一台机器，请不时执行以下任一操作：

- **将记忆保存到文件。**\ 在任意层级的 **`⋯`** 菜单中选择 **Export All…**。该文件包含条目、指令、角色和已关联的仓库，但不包含以前的版本、已删除的条目和标题。如需重新导入，请点击 **Import Memories…**，然后在程序列表中选择 **Exported File…**。
- **[备份 Worker](/docs/self-hosting/upgrade-backup-remove/)。**\ 只有 `worker.db` 的副本才会同时包含工作空间的标题。

## 个别智能体的限制 {#limits-of-single-agents}

- **Command Code** 会收到记忆，但只有在使用 **Bypass permissions** 时才能保存条目。在另一种模式下，它会拒绝所有需要权限的命令。
- **Codex 和 Muse Code** 的沙盒禁用网络时，它们必须在沙盒之外运行 `leapmux`，因此会请求许可。除 Windows 机器外，LeapMux 会自行[允许简单的 `leapmux memory` 命令](/docs/agents/permissions/#answer-an-approval-prompt)。其他审批请求都会向您显示。
- **程序的子智能体**不会自动收到记忆，Codex、Antigravity CLI 和 DeepSeek Harness 的子智能体除外。子智能体可以使用 `leapmux memory list` 读取记忆。

## 使用命令行 {#use-the-command-line}

```sh
leapmux memory list --search "test database"
leapmux memory create "Port 5432 belongs to the main database." --title "The test database needs port 5433" --level repository
leapmux memory tidy --dry-run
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

- [需要您处理的标签页](/docs/workspace/attention/)：审查智能体所做的更改并回答它们的问题。
- [启动智能体](/docs/agents/start-an-agent/)：选择程序、模型和角色。
- [归档或删除工作空间](/docs/workspace/archive-and-delete/)：决定如何处理工作空间的条目。
