---
title: "权限与审批"
description: "了解新的智能体无需询问即可执行哪些操作、如何提高或降低它的询问频率，以及如何回应它的审批请求、问题和计划。"
type: docs
weight: 5
source_blob: 46a7b8cda294288a9148436b1d2af629da1eec94
---

智能体在执行其权限模式不允许的操作之前，会先询问您。本页说明新的智能体无需询问即可执行哪些操作、如何更改这一行为，以及如何回应智能体。

{{< callout type="warning" >}}
worktree 只隔离文件，并不是沙盒。智能体以您的操作系统账户运行。如果智能体不询问，且自身没有沙盒，它就可以读取、更改和发送您有权访问的所有内容。
{{< /callout >}}

## 启动默认值 {#launch-defaults}

打开 **Preferences → Agents**，在 **Launch defaults** 下为所有机器上的新智能体选择默认智能体、模型、推理强度和权限：

| 行 | 默认值 | 适用对象 |
| --- | --- | --- |
| **New agent tabs** | **Smart** 权限 | 您在启动器中或使用 `leapmux agent open` 打开的智能体 |
| **Agents that an agent opens** | **Smart** 权限 | 由其他智能体打开的子标签页中的智能体和审查智能体 |
| **New automations** | **Smart** 权限 | **New Automation** 表单中的初始选项。现有自动化会保留各自的设置。 |

当两个或更多 Worker 在线时，通过 **Models from** 可以在不离开 Preferences 的情况下查看其他 Worker 已安装的智能体和模型。每一行都支持指定可选的智能体和模型（保持 **Not set** 则沿用最近使用的智能体）、在选定智能体后指定可选的推理强度，以及选择权限（**Agent’s Default**、**Smart** 或 **Bypass**）。

LeapMux 打开新智能体时，按以下顺序确定每项设置：

1. 您在启动器、自动化表单或命令行（`--provider`、`--model`、`--effort` 或 `--permissions`）中明确指定的选择。
2. [角色](/docs/workspace/shared-memory/#give-an-agent-a-role)中所选智能体的设置（如果该智能体设置了这些项）。
3. **Launch defaults** 中对应的行。如果目标 Worker 上未安装默认智能体，LeapMux 会改用其他可用的智能体并保留该行的权限设置。如果保存的模型或推理强度在该 Worker 上不存在，LeapMux 会直接跳过。
4. 智能体自身的默认模型、推理强度和模式，包括为没有 **Smart** 模式的智能体选择了 **Smart** 的情况。

LeapMux 绝不会自行选择 **Bypass permissions**。只有在 **Launch defaults**、角色（包括 `.leapmux/conf/roles.yaml` 中的角色；请参阅[信任模型](/docs/security/trust-model/#content-that-you-did-not-write)）、启动器或命令中选择了 **Bypass** 时，LeapMux 才会以 **Bypass permissions** 启动智能体。智能体可以使用 `leapmux agent defaults` 更改 **Launch defaults**。更改会立即生效，并在[需要您处理的标签页](/docs/workspace/attention/)中显示一张 **Changed Launch Defaults** 卡片，您可以在其中查看差异、在 {{< duration account-store-retention >}}内还原任意早期版本，或关闭该卡片。如果卡片选择了 **Bypass** 或无需询问即可执行操作的智能体，侧边栏和 **Review…** 中都会显示琥珀色警告。

## 新的智能体可以做什么 {#what-a-new-agent-can-do}

选择 **Smart**（默认）时，提供 **Smart** 模式的智能体都会以该模式启动。选择 **Agent’s Default** 时，或者智能体没有 **Smart** 模式时，它会以自身的默认模式启动。但仍有两种智能体会不经询问就执行操作：Pi 始终如此；在您将 **Permissions** 设置为 **Ask Before Changes** 或编写要求询问的规则之前，OpenCode 也是如此。

{{< agent-start-modes >}}

如果您安装的 Claude Code、Antigravity CLI 或 GitHub Copilot 拒绝使用 **Smart** 模式，智能体会回退到自身的默认模式，这种模式会更频繁地询问您。[恢复的会话](/docs/agents/restart-and-fork/#resume-an-old-session)也可能以其他模式启动。

## 选择智能体询问的频率 {#choose-how-much-the-agent-asks}

每个智能体对其模式都有自己的命名。LeapMux 为具有相应模式的每个智能体添加了两个名称统一的快捷选项：**Smart permissions** 和 **Bypass permissions**。

| 选项 | 无需询问即可执行的操作 | 适用情况 |
| --- | --- | --- |
| 会询问的模式，例如 **Default** 或 **Manual** | 智能体的规则允许的操作 | 您希望查看每个有风险的操作。 |
| **Smart permissions** | 智能体的安全检查判定为安全的操作 | 您希望减少审批请求。 |
| **Bypass permissions** | 所有操作 | 智能体在容器中工作，或在即使损毁也无妨的机器上工作。 |
| Plan 模式 | 读取文件和编写计划 | 您希望在智能体更改文件之前查看计划。 |

- 并非每个智能体都有 **Smart permissions**。[功能矩阵](/docs/reference/agent-feature-matrix/#feature-smart-permissions-shortcut)列出了哪些智能体具有该选项。该检查是智能体的一部分，通常会使用模型，而模型可能出错，也可能消耗 token。
- 除 Pi 之外，每个智能体都可以使用 **Bypass permissions**。某些智能体仍会应用自己的拒绝规则。
- Muse Code 没有 Plan 模式。在 Antigravity CLI 中，Plan 模式不会阻止更改文件。

{{< callout type="warning" >}}
**Bypass permissions** 会一直保持启用，直到您退出该模式。在此期间，智能体无需询问即可删除文件和运行任何命令。
{{< /callout >}}

### 更改模式 {#change-the-mode}

- **启动之前：**\ 在启动器的消息输入框下方选择模式。如果那里没有显示模式，请打开 **More Agent Options**（**…**）。该菜单还包含 **Smart permissions** 和 **Bypass permissions**。
- **会话期间：**\ 在 composer 下方的状态栏中选择模式，或打开 **+** 菜单。
- **Plan 模式：**\ 像其他模式一样选择，或在 composer 中按 `Shift+Tab`。该按键不适用于 Qoder CLI、Hermes 和 Pi。对于 Hermes，请输入 `/plan` 和任务内容。Pi 需要安装[扩展](/agents/pi/)才能使用 `/plan` 命令。

对于某些智能体，模式只说明智能体的工作方式，何时询问则由第二项设置决定。[启动模式表](#what-a-new-agent-can-do)在模式之后列出了该设置，例如 Grok Build 的 **Approvals**。在启动器中，该设置位于 **…** 下；在会话期间，它位于 **+** 菜单中。状态栏只显示模式，因此不会告诉您这类智能体是否启用了 **Bypass permissions**。

如需退出 **Bypass permissions**，请更改决定智能体何时询问的设置。对于大多数智能体，该设置就是模式。对于有第二项设置的智能体，仅更改模式是不够的，还需要更改第二项设置。在 Codex 中，请更改 **Approval Policy**，同时更改 **Permissions**。

## 回应审批请求 {#answer-an-approval-prompt}

审批请求 **Permission required** 会显示在 composer 上方，其中包含智能体想要运行的命令或进行的更改。智能体会等待您回应。

- 如需允许该操作，请点击 **Allow**。如果审批请求提供了 **Once**、**Session** 或更长的时间，请先选择批准的有效期。对于有效期更长的批准，智能体可以将其作为规则保存在自己的配置中。
- 如需拒绝该操作，请点击 **Deny**。大多数智能体会跳过该操作，继续工作。GitHub Copilot、Grok Build 和 OpenCode 则会结束轮次。
- 如需拒绝并说明原因，请在 composer 中输入原因或附加文件，然后点击 **Send Feedback**。智能体会读取原因并继续工作。
- 如需改为停止轮次，请点击审批请求角落的方形 **Interrupt** 按钮。

[共享记忆](/docs/workspace/shared-memory/)开启时，对于智能体用来读取记忆和更改记忆条目的命令，例如 `leapmux memory create`，LeapMux 会自行允许。对于[定期整理记忆的自动化](/docs/workspace/shared-memory/#tidy-up-regularly)或您自己运行这些命令时，LeapMux 也会允许 `leapmux memory check` 和 `leapmux memory tidy-next`。只要命令是单独运行的，不含管道、变量、标志 `--file` 或第二条命令，就不会向您显示审批请求。用于更改角色、指令、记忆设置或启动默认值的命令不会自动批准，因此处于 **Smart** 模式的智能体仍会先请求 shell 权限。对于 Windows 机器上的智能体，每个审批请求仍会向您显示。

在这些按钮旁边，许多审批请求还会显示减号、**Smart** 和 **Bypass**。**Smart** 和 **Bypass** 会在您批准的同时更改会话的模式。减号（**Unchanged**）保持模式不变。

如果智能体没有提供拒绝操作的方式，LeapMux 会显示 **Cancel**。点击它会拒绝该操作并结束轮次。

LeapMux 会将拒绝或回答时附加的每个文件[保存](/docs/agents/chat/#how-an-agent-reads-a-pdf)在智能体所在的机器上，并将路径告诉智能体。

### 在侧边栏中回应 {#answer-from-the-sidebar}

[**Workspaces** 下方的列表](/docs/workspace/attention/)会显示所有智能体的审批请求，每个请求都附有相应的命令或文件。命令或文件下方还会显示该请求的其他参数，例如超时时间；如果该请求的文件夹不是智能体的文件夹，也会显示该文件夹。Hermes 会一并发送其请求的原因。如果该原因包含有关命令的说明，列表会在命令下方以句子形式显示该原因；否则，只有在 **Review…** 对话框中才会显示它。您无需打开标签页。

- **Allow** 只允许这一次操作，绝不会授予聊天中提供的任何持续有效的权限。不过，有些批准的有效期会超过请求本身。例如，智能体会记住您信任的文件夹，Codex 会将额外的权限保留到轮次结束。对于这类批准，按钮上方的文本会说明这一点，例如“Allow holds for this turn.”（此批准在当前轮次内有效）。
- 点击 **Allow** 旁的箭头可以打开菜单，其中有 **Allow and Use Smart Permissions** 和 **Allow and Use Bypass Permissions**。两者都会先允许该操作，再更改会话的模式。菜单只显示智能体支持且当前未使用的模式。
- 如果您需要先查看更多内容才能决定，**Allow** 的位置会显示 **Review…**。点击该按钮会打开一个对话框，其中显示全部内容，下方有 **Deny** 和 **Allow**。以下三种情况会显示该按钮：
  - 列表无法显示完整的文本。有了该按钮，您绝不会只看到命令的一部分就允许该命令。侧边栏越宽，能够完整显示的命令就越长。
  - 智能体要更改文件。列表只显示路径和更改的行数，对话框则显示更改的具体内容。
  - LeapMux 不知道该请求的部分参数。这时，对话框会说明这一点，点击 **Open Chat** 可以打开聊天。
- **Deny** 会拒绝该操作。如果拒绝该操作的同时也会结束轮次，该按钮会显示为 **Deny & Stop**。如果需要智能体继续工作，请点击该条目，然后在聊天中输入原因并拒绝。

列表和对话框会用符号显示每个不可见字符，例如 `\u{200b}`。在命令、路径、参数以及代码文件的文本中，对于 shell 不视为空格的空白字符也是如此，例如不间断空格（`\u{a0}`）。

对话框会原样显示智能体发送的更改。磁盘上的文件此时可能已有变化。有些工具只发送文件的路径。这时，对话框会说明 LeapMux 无法显示更改的内容。您可以在聊天中查看智能体此前所做的操作。

如果审批请求没有提供相应的回应方式，或者必须阅读完整的审批请求才能作出选择，对应的按钮会被禁用。此时，请点击该条目，然后在聊天中回应。
## 回答问题 {#answer-a-question}

{{< screenshot src="question-prompt-banner" alt="智能体提出的问题，其中有三个选项、一个显示 Type a custom answer 文本的字段，以及 Stop、Use Recommended 和 Submit 按钮" caption="选择一个选项，或输入自己的答案。" >}}

选择一个选项、在 composer 中输入答案或附加文件，然后点击 **Submit**。如果问题只能选择一个选项，您的文本或文件会取代所选选项。如果问题可以选择多个选项，智能体会同时收到您的文本、文件和所选选项。

- **Use Recommended** 会用“Go with the recommended option.”（采用推荐的选项）回答每个尚未回答的问题。如果问题不接受文本，该按钮会选择智能体标记为推荐的选项。如果智能体没有标记任何选项，该按钮会被禁用。
- **Stop** 表示拒绝回答。

某些问题不会让智能体停下来。此时 composer 上方会显示一行文字，说明智能体提出了问题。准备好后，点击 **Answer**。**Skip** 会关闭该问题而不作回答。

## 批准计划 {#approve-a-plan}

在 Plan 模式下，智能体会编写计划，并通过 **Plan ready for review** 请求您批准。

1. 在聊天中阅读计划。
2. 在按钮旁边选择权限。这些权限适用于您批准之后的工作：
   - 如果智能体提供 **Smart**，则默认已选中该选项。会话随后会使用 **Smart permissions** 继续。
   - **Bypass** 无需询问即可执行所有操作。
   - 减号（**Unchanged**）选择智能体在计划之后使用的模式：
     - Claude Code 会恢复到计划之前的模式，即使该模式是 **Bypass permissions** 也是如此。如果 Claude Code 启动时就处于 Plan 模式，则会恢复为 **Default**，该模式会询问您。
     - Codex、GitHub Copilot 和 Oh My Pi 会保留当前的权限，即使当前权限是 **Bypass permissions** 也是如此。
     - Antigravity CLI 使用 **Default**，它在更改文件和运行命令之前会询问。
     - Devin 使用 **Code**，它会更改文件夹中的文件，并在运行命令或更改文件夹之外的文件之前询问。
     - ZCode 使用 **Build**，它会更改文件和运行命令，并在执行有风险的操作之前询问。
     - Qoder CLI 使用 **Accept Edits**，它无需询问即可更改文件。
   - Grok Build、DeepSeek Harness 和 Pi 不显示此类选项。它们会使用当前的权限继续。
3. 如需以只包含计划的空上下文开始工作，请开启 **Clear Context**。旁边的数字表示上下文当前的占用程度。
4. 点击 **Approve**。如需更改计划，请在 composer 中输入需要修改的地方或附加文件，然后点击 **Send Feedback**。**Reject** 会直接拒绝计划，不说明原因。在这两种情况下，智能体都会停留在 Plan 模式。

OpenCode、Command Code 和 Hermes 会编写计划，但不请求批准。在 OpenCode 和 Command Code 中，请自行更改模式以开始工作。

## 向智能体提供密码或密钥 {#give-an-agent-a-password-or-a-key}

某些智能体可以要求提供机密信息，例如 Hermes 运行某个命令时所需的 `sudo` 密码。在您点击 **Show Value** 之前，该字段会隐藏输入的值。

- 浏览器只在您发送该值或重新加载页面之前保留它。
- LeapMux 只将该值发送给智能体一次，并且不会存储它。聊天中会显示 **Secret sent**。
- LeapMux 不控制智能体如何使用该值。

切勿将密码作为普通消息发送。聊天会保留每条消息。

## 使用命令行 {#use-the-command-line}

使用预设启动智能体，或更改正在运行的智能体的预设：

```sh
leapmux agent open --provider claude --permissions smart
leapmux agent set <agent> --permissions bypass
```

如果智能体没有该预设，`--permissions` 会失败；`--permissions default` 则使用智能体自身的默认模式。不指定 `--provider`、`--model`、`--effort` 或 `--permissions` 时，`leapmux agent open` 会使用您的启动默认值（`leapmux agent defaults`）。`leapmux agent providers` 列出每个智能体的预设。

从终端或脚本回应智能体：

```sh
leapmux agent requests
leapmux agent approve <agent>
leapmux agent deny <agent> --message "Run the unit tests only"
leapmux agent deny <agent> --message "The build fails" --attach build.log
```

`leapmux agent requests` 会完整输出每个请求，包括较长的命令和对文件的更改。

如需允许某个操作，并随后更改会话的模式，请添加预设：

```sh
leapmux agent approve <agent> --permissions smart
```

智能体不能批准自己的请求，也不能更改自己的权限。它打开的终端或智能体也不能代它执行这些操作。但是，对于其他智能体，它可以执行这两种操作，只有打开它的那个智能体除外。它还可以打开权限比自己更大的智能体，[信任模型](/docs/security/trust-model/#what-an-agent-can-reach)介绍了如何拒绝这一操作。对于问题和机密信息，请使用 [`leapmux agent answer`](/docs/reference/commands/agents/#leapmux-agent-answer)。该命令会在隐藏输入内容的提示符处要求输入机密信息，并拒绝直接写在命令中的机密信息。

## 如果出现问题 {#if-something-goes-wrong}

- **开启 Clear Context 后，LeapMux 不发送您的批准：**\ LeapMux 无法读取智能体的计划。如果以新的上下文开始工作，其中不会包含该计划。请关闭 **Clear Context**，然后重新批准计划。
- **没有 Smart permissions：**\ 您的智能体不提供该选项，或者您的账户或其管理员不允许使用。
- **智能体没有继续，也看不到审批请求：**\ 可能有另一个智能体或子智能体在等待您。侧边栏会列出需要您处理的标签页。请参阅[需要您处理的标签页](/docs/workspace/attention/)。
- **macOS 请求访问某个文件夹：**\ 该请求来自 macOS，而不是智能体。[安装 LeapMux](/docs/getting-started/installation/) 介绍了如何只授权一次。

## 相关页面 {#related}

- [与智能体聊天](/docs/agents/chat/)：停止智能体以及更改其他设置。
- [Worktree 与分支](/docs/workspace/worktrees-and-branches/)：为每个智能体提供单独的文件副本。
- [功能矩阵](/docs/reference/agent-feature-matrix/)：每个智能体的审批、问题和 Plan 模式支持情况。
