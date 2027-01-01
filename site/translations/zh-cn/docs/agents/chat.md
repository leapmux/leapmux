---
title: "与智能体聊天"
description: "向编程智能体发送消息和文件，停止其轮次，查看工具调用和差异，跟踪目标和子智能体，以及更改模型或推理强度。"
type: docs
weight: 2
source_blob: b84415b4f6a395ace0e5c9ecb5dcdc1573a286c0
---

本页介绍如何向智能体发送消息和文件、如何停止智能体、如何查看其工作过程，以及如何更改其设置。

{{< screenshot src="coding-agent-chat" alt="智能体标签页，其中有一个 Go 文件的差异，下方是一条测试命令，composer 上方是带有 Deny 和 Allow 按钮的审批请求，状态栏显示分支、模型、推理强度和模式" caption="智能体更改了一个文件，并在运行测试前请求批准。" >}}

## 发送消息 {#send-a-message}

composer 是聊天下方的消息输入框。输入消息，然后按 `⌘Enter` / `Ctrl+Enter` 或点击 **Send**。智能体随即开始一个轮次，即从您的消息到智能体最后一条回复之间的工作。

- composer 会在您输入时即时应用 Markdown 格式，例如 `**bold**`、列表和代码块。按 `Enter` 可换行。`cp ~/a ~/b` 或 `*.ts` 等命令和代码会保持您输入时的原样，智能体收到的字符也完全相同。
- 如果希望只按 `Enter` 就能发送，请打开 composer 的 **+** 菜单，关闭 **Send with ⌘⏎**（在 Windows 和 Linux 上为 **Send with Ctrl+⏎**）。[键盘快捷键](/docs/preferences/keyboard-shortcuts/)列出了 composer 的所有按键。
- 以 `/` 开头的消息会运行智能体的命令。有两个命令适用于所有智能体：`/clear` 在同一标签页中启动上下文为空的新会话，`/compact` 让智能体总结对话以释放上下文。聊天中仍会保留之前的消息。
- 在 composer 中输入 `/`、`$`（适用于使用该符号的智能体，例如 Codex）、`@`、`:` 或 `&`，可以打开自动补全，用于查找技能、工作空间中的实体和文件、表情符号短代码以及 Unicode 字符。也可以按 `⇧⌘P` / `Ctrl+Shift+P` 并输入 `/`，从命令面板中查找并准备或运行技能。
- `@` 按名称查找标签页、工作空间或文件。输入至少两个字符后，还会[搜索](/docs/workspace/search/)智能体所在 Worker 上的 artifact、共享记忆和自动化的内容。
- 要插入表情符号，按 `⇧⌘.` / `Ctrl+Shift+.`，或在命令面板中选择 **Insert Emoji**。要插入 Unicode 字符，按 `⌥⌘.` / `Ctrl+Alt+.`，或选择 **Insert Unicode Character**。
- 在聊天或智能体草稿中，也可以从斜杠命令的补全列表中选择 `/emoji` 或 `/unicode`。如果智能体提供了同名技能，则该技能优先。此时可使用快捷键或命令面板中的命令打开选择器。
- 在选择器中，可以在 **Emoji** 和 **Unicode** 之间切换，按类别浏览或按名称搜索。搜索 Unicode 字符时，还可以输入码点（例如 `U+2192`）或字符实体（例如 `&middot;`）。点击一项结果或按 `Enter`，即可在光标处插入该字符或替换选中的内容。选择器和表情符号短代码建议共用同一肤色设置。
- 输入完整的表情符号短代码（例如 `:laugh:`）或可见的 HTML 字符实体（例如 `&middot;`）时，会自动替换为对应字符。随后立即按一次 `Backspace`，即可恢复您输入的文本。可以在 **Preferences → Chat & Composer → Auto-replace emoji and entity shortcodes** 中关闭此功能。

智能体工作时，也可以发送消息。[消息排队、定时发送与引导智能体](/docs/agents/input-queue/)说明了智能体何时会读取这类消息。

## 在侧边聊天中提问 {#ask-in-a-side-chat}

侧边聊天可以回答问题，而不会更改对话。智能体会继续当前轮次，您的问题和回答都不会进入它的对话记录或输入队列。

1. 选中您不理解的内容：聊天中的文本、文件或差异中的行、artifact 的一部分，或终端中的输出。
2. 在出现的小工具栏中点击 **Ask in Side Chat…**。选中的文本上方会打开一张卡片；如果空间不足，则在下方打开。在文件或差异中，卡片会在所选行的下方打开。
3. 输入问题，然后点击 **Ask**。可以在回答下方继续追问。

如果不选中任何内容，直接就智能体的工作提问，请在该智能体的 composer 中输入 `/btw <question>` 并发送，或点击 composer 下方的 **/btw**。此时，卡片会在 composer 上方打开。消息的菜单、会话目标的菜单，以及[选取的页面元素](/docs/workspace/browser/#ask-about-an-element)的框中也有 **Ask in Side Chat…**。

{{< screenshot src="side-chat" alt="智能体正在工作，其 composer 上方有一个侧边聊天，显示问题、回答，以及用于复制回答和将回答粘贴到聊天中的按钮。" >}}

每个回答的下方都有以下按钮：

- **Copy** 将回答复制到剪贴板。
- **Paste into Chat** 将回答添加到 composer 中您的消息草稿。
- **Add as Comment** 针对您选中的文本新建一条[评论草稿](/docs/guides/review-a-change/)。保存之前可以修改评论。未选中内容的侧边聊天（例如通过 `/btw` 打开的侧边聊天）没有此按钮。

侧边聊天工作时，卡片会显示其当前操作，例如正在读取的文件。回答上方的按钮会显示步骤的数量，例如 **3 steps**。点击该按钮可以查看思考内容、说明，以及侧边聊天读取的每个文件。如果步骤非常多，Worker 将不再保存后续步骤，卡片也会说明这一点。这些步骤与回答一起保存在侧边聊天中，保存时间相同。回答下方的按钮只对回答起作用。

点击卡片外部不会关闭卡片。重新加载页面会关闭所有卡片，而新的 `/btw` 会替换 composer 上方的卡片。您可以在 **Side Chats** 标签页中再次找到这些侧边聊天。拖动浮动卡片的标题即可移动该卡片，拖动其边缘或角即可调整大小。在标题上滚动鼠标滚轮可将卡片设为透明，不透明度最低可降至 20%。关闭卡片、切换标签页或重新加载页面后，回答仍会继续生成。

### 再次查找侧边聊天 {#find-a-side-chat-again}

在标签栏中点击新建标签页按钮旁的箭头，然后选择 **Side Chats**。该标签页列出所有在线 Worker 上属于此工作空间的侧边聊天，最近提问的排在最前面。如需查看所有工作空间的侧边聊天，请选择 **All**。选择一个侧边聊天，即可阅读、追问或删除。点击 **Show in File**、**Show in Chat**、**Show Artifact** 或 **Show Terminal**，即可跳转到问题所针对的位置。

{{< screenshot src="side-chats-tab" alt="Side Chats 标签页。左侧的列表显示一个问题及其文件和行号。右侧显示对话、Show in File 按钮和用于追问的输入框。" >}}

Worker 会在最后一次提问后将侧边聊天保留 30 天，然后将其删除。文件中打开的卡片属于该文件的某一个版本。查看其他版本时，文件下方的栏会显示 **1 side chat in another version**。点击其中的 **Show** 即可返回原来的版本。

### 由谁回答 {#who-answers}

LeapMux 会为每个问题单独启动一个只读会话，您的智能体不会察觉到该会话。卡片中的 **About:** 显示问题所针对的智能体。在 composer 上方的卡片中，始终是该 composer 所属的智能体。该会话在该智能体的文件夹中工作，并会获得该智能体最近的消息。如果您选中了文本，该会话还会获得选中的文本及其前后的行。该会话使用其可用的最严格的只读设置，并且 Worker 会拒绝该会话发出的所有审批请求。

**About:** 旁边的两个菜单用于选择会话的模型和推理强度。新的侧边聊天最初采用您的智能体的设置，追问则最初采用上一个回答的设置。模型也可以来自其他编程智能体，例如用 Codex 回答关于 Claude Code 智能体的问题。此时，该问题会使用该编程智能体的套餐或点数。每个回答下方的一行会显示该回答所用的模型和推理强度。您的智能体的设置始终不变。

- 可以在 **About:** 中选择其他智能体。追问所用的智能体必须位于保存该侧边聊天的 Worker 上。
- 如果智能体与文件不在同一个 Worker 上，它会获得选中的文本，但不会获得其前后的行。
- Hermes 无法回答，因为它在共享的网关中运行，而不是在自己的会话中运行。如果问题与 Hermes 智能体有关，LeapMux 会选择同一台机器上的其他编程智能体。
- 一个侧边聊天最多可以有 50 个问题，一个 Worker 最多同时回答 4 个问题。

在命令行中，Worker 的所有者可以运行 `leapmux agent btw <agent> "<question>"`。`--provider`、`--model` 和 `--effort` 用于选择回答所用的编程智能体、模型和推理强度。

## 附加文件 {#attach-files}

使用以下任一方式：

- 打开 **+** 菜单，选择 **Attach File…**。
- 将图片或文件粘贴到 composer 中。
- 将文件拖到聊天区域。

一条消息中的文本和文件合计最多 10 MiB，文件最多 100 个。智能体自身的上限可能更低。如果智能体无法读取某种类型的文件，LeapMux 会告诉您。[功能矩阵](/docs/reference/agent-feature-matrix/)列出了哪些智能体可以读取文本文件、图片、PDF 和其他文件。

[回答问题](/docs/agents/permissions/#answer-a-question)时，或者拒绝操作或计划时，可以附加任何类型的文件。

### 智能体如何读取 PDF {#how-an-agent-reads-a-pdf}

某些智能体（例如 Codex）无法接收 PDF。对于这些智能体，LeapMux 会将 PDF 保存在智能体所在的机器上，并将路径告诉智能体。智能体随后用自己的工具打开该文件，并可能请求您的许可。

对于所有智能体，LeapMux 也会保存您在回答或拒绝时附加的每个文件，并将路径告诉智能体。

LeapMux 将文件保存在 Git worktree 根目录下的 `.leapmux/uploads/` 中。如果不在 Git 仓库中，则使用智能体的工作目录。

- 同一操作系统账户下的其他程序可以读取该文件。
- LeapMux 会尝试将该文件夹排除在 Git 之外。提交前，请检查已暂存的内容。
- 关闭标签页后，文件仍会保留。不再有会话需要该文件时，请将其删除。如果之前的消息指向已删除的文件，该消息将不再有效。

## 停止智能体 {#stop-the-agent}

点击 composer 中的 **Interrupt**。智能体会停止当前轮次，聊天和已更改的文件保持原样。智能体等待您批准时，审批请求角落的方形按钮执行相同的操作。

中断还会暂停智能体的队列，因此等待中的消息不会启动新的轮次。此时 **Send** 按钮显示为 **Queue**，新消息也会等待。点击 composer 上方的 **Resume**，即可发送等待中的消息。

如果智能体仍在继续，请再次点击 **Interrupt**。如果仍然无效，请[重启智能体](/docs/agents/restart-and-fork/)。如需比较中断与其他停止智能体的方式，请参阅[哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)。

## 查看智能体的工作过程 {#read-what-the-agent-does}

聊天会显示智能体的每条消息，以及每次工具调用及其结果：命令、更改的文件、搜索和网页。更改的文件以差异形式显示，可以在统一视图和并排视图之间切换。

将指针悬停在消息或工具调用上即可看到相应的按钮，也可以右键点击以打开菜单：

- **Expand** 显示较长输出的全部内容。这类输出最初处于折叠状态。
- **Quote** 将文本放入 composer，以便您针对它进行回复。
- **Copy Markdown** 复制消息的文本。
- **Copy Raw JSON** 复制智能体的原始数据。

提及链接（`@` 文件、标签页、分支、记忆条目、artifact 和技能）会在消息中渲染为交互式标签。将指针悬停在标签上可查看详情，点击即可打开对应的文件、标签页、记忆条目或技能详情。

如需跳转到某条提示词或某个错误，请参阅[在长聊天中定位](/docs/agents/transcript-navigation/)。

### 图片与示意图 {#images-and-diagrams}

点击聊天中的图片即可展开查看。可以使用缩放控件或双指捏合来缩放图片。拖动图片可调整其位置。按 `Esc` 返回聊天。如果图片带有链接，点击图片会打开该链接。

点击 **Copy Image** 可将图片复制为 PNG 格式。如果是动画图片，则只复制其中一帧。点击 **Download Image** 可保存图片。如果工具返回的是动画图片，下载的文件会保留所有帧。展开后的查看器顶栏、文件标签页和图片标签页中都有这两个按钮。

在展开后的查看器中点击 **Open in Tab**，即可让图片一直显示在聊天旁边。此操作适用于工具结果中的图片和智能体所在机器上的图片文件。如果工具提供了文件的完整路径，标签页会显示磁盘上的文件。

如果工具结果中的图片大于 5.25 MiB，LeapMux 会显示占位符。LeapMux 不会从网址加载图片，而是显示一个链接。

点击 Mermaid 示意图上的 **Expand Diagram**。在顶栏中，点击 **Copy Source** 可复制示意图的源文本，点击 **Download SVG** 可下载图形。**Open in Tab** 会在标签页中打开对话中的示意图。如需保存一个版本，请在聊天中点击 **Turn into Artifact**。如需管理已保存的版本，请参阅 [Artifact](/docs/workspace/artifacts/)。

## 跟踪目标、待办事项和子智能体 {#follow-goals-to-dos-and-subagents}

右侧边栏的两个分区显示当前智能体的工作。每个分区在有内容可显示时才会出现。智能体工作时，聊天末尾还会显示计数，例如 `2 background tasks`。点击某个计数即可查看相同的列表。

{{< screenshot src="agent-goals-subagents" alt="Goals & To-dos 分区，其中有 Set a Goal 按钮、一个进行中的待办事项、一个未开始的待办事项和一个已完成的待办事项" caption="Goals & To-dos 在智能体工作时显示其计划。" >}}

**Goals & To-dos** 包含两项内容：

- **待办事项列表：**\ 智能体为自己列出的步骤。
- **会话目标：**\ 智能体在每个轮次后都会检查的目标，它会持续工作直到达成该目标。点击 **Set a Goal** 即可设置。如果智能体支持，目标的菜单会提供 **Pause**、**Resume**、**Replace Goal…** 和 **Clear Goal**。并非每个智能体都有目标功能。

**Background tasks** 列出智能体的子智能体、后台命令和工作流，还会列出此标签页的子标签页中的其他智能体。点击某个子智能体，即可在单独的标签页中查看它的聊天。可以关闭该标签页，再从列表中重新打开。

某些智能体可以在子智能体的标签页中接收消息。对于其他智能体，该标签页是只读的。[功能矩阵](/docs/reference/agent-feature-matrix/)列出了哪些智能体支持此功能。

## 在会话期间更改设置 {#change-the-settings-during-a-session}

{{< screenshot src="composer-plus-menu" alt="composer 打开的加号菜单，其中有 Attach File、Model、Effort、Extended Thinking、Fast Mode、Output Style、Permission Mode、分支、Agent Info、Restart Agent、Smart permissions、Bypass permissions，以及 Send with、Send and Steer 和 Show Status Bar 开关" caption="+ 菜单包含智能体的所有设置。" >}}

composer 下方的状态栏显示智能体的分支、模型、推理强度和模式。点击其中一项即可更改。**+** 菜单包含这些设置以及所有其他设置，即使关闭了 **Show Status Bar**，该菜单也可以使用。

在聊天或智能体草稿的 composer 中，也可以用键盘更改设置：

- **直接输入值。**\ `/opus`、`/xhigh` 或 `/bypass` 会找到具有该名称的选项。按 `Enter` 即可应用。
- **先输入设置名称。**\ 输入 `/model`、`/effort` 或 `/permissions`，然后按 `Enter` 打开该设置的选项列表。继续输入即可搜索列表，例如 `/model opus`。
- **开启或关闭 Plan 模式：**\ 使用 `/plan`。

弹窗仅显示该智能体具有的设置。有些智能体还有更多设置，例如 `/mode`。LeapMux 会移除输入的命令，不会发送消息，命令后面的提示词会保留。如果智能体自身的命令与您可以更改的设置同名（例如 `/model`），LeapMux 会改为显示该设置。

在[命令面板](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)中也可以找到这些设置。

大多数更改会立即生效。对于少数设置，LeapMux 会重启智能体的程序，对话会继续。

**+** 菜单中的 **Agent Info** 显示会话信息和上下文的占用程度。对于 Claude Code，100% 表示开始压缩上下文时的大小，而不是整个上下文窗口。如果智能体报告用量限额和会话费用，**Agent Info** 也会显示它们。

[权限与审批](/docs/agents/permissions/)介绍了模式、**Smart permissions** 和 **Bypass permissions**。

### 推理强度 {#effort}

推理强度决定模型在回答之前的思考深度。新的智能体使用自身配置中的级别。此时状态栏会显示类似 **Low (configured)** 的内容；如果智能体没有报告级别，则显示 **Configured**。更改该配置后，智能体会随之使用新配置。

如果您选择了某个级别，该级别会一直保留。**Auto** 也是一个选项：它使用模型的默认推理强度，而不是您的配置中的级别。Pi 和 Oh My Pi 对 **Auto** 有各自的定义，请参阅它们的[智能体页面](/agents/)。如果更换为没有该级别的模型，则重新由智能体的配置决定。

## 使用命令行 {#use-the-command-line}

```sh
leapmux agent send <agent> "Run the tests" --wait
leapmux agent interrupt <agent>
leapmux agent set <agent> --model <model> --effort high
```

`leapmux agent list` 显示各个智能体及其 ID。请参阅 [`leapmux agent send`](/docs/reference/commands/agents/#leapmux-agent-send) 和 [`leapmux agent set`](/docs/reference/commands/agents/#leapmux-agent-set)。

## 相关页面 {#related}

- [消息排队、定时发送与引导智能体](/docs/agents/input-queue/)：在智能体工作时发送消息。
- [权限与审批](/docs/agents/permissions/)：处理智能体的审批请求。
- [审查更改并发送评论](/docs/guides/review-a-change/)：查看差异，并将说明发送给智能体。
