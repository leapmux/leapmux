---
title: "从 tmux 或其他工具迁移"
description: "分六步将智能体、shell 和脚本从 tmux 迁移到 LeapMux，查询日常 tmux 任务的对应操作，并继续使用 Orca、Herdr 或 Paseo 的 worktree。"
type: docs
weight: 6
source_blob: 1f21ec0f932f782387b50eb82197ef4a33590000
---

本页介绍如何将您在 `tmux` 中的工作迁移到 LeapMux，每次迁移一个会话。迁移期间，您可以让 `tmux` 保持打开。如果您使用 Orca、Herdr、cmux、T3 Code 或 Paseo，请前往[从其他工具迁移](#move-from-another-tool)。

## 开始之前 {#before-you-start}

- 安装并打开 LeapMux。[快速入门](/docs/getting-started/quick-start/)介绍了具体方法，并说明了窗口的各个部分。
- 了解您有哪些 `tmux` 会话。`tmux ls` 会输出这些会话。

以下术语有所不同：

| tmux | LeapMux |
| --- | --- |
| 会话（session） | Workspace |
| 窗口（window） | 标签页 |
| 窗格（pane） | Tile，包含一个或多个标签页 |
| 服务器（server） | LeapMux 应用或服务，让智能体和 shell 持续运行 |

变化最大的是查看智能体的方式。在 `tmux` 中，您看到的是智能体的终端。在 LeapMux 中，您看到的是聊天，其中包含每次编辑的差异。LeapMux 为 {{< agent-provider-count >}} 种[支持的智能体](/agents/)提供这种聊天界面，其他任何智能体仍像以前一样在终端标签页中运行。

## 迁移您的工作 {#move-your-work}

{{% steps %}}

### 创建 workspace {#create-a-workspace}

按 `⌥⌘N` / `Ctrl+Alt+N`，或者打开左侧边栏中 **Workspaces** 旁边的 **`⋯`** 菜单，然后选择 **New Workspace…**。输入 `tmux` 会话的名称，然后点击 **Create**。新的 workspace 随即打开，其中有一个空的 tile。该 tile 显示 launcher，即用于打开标签页的表单。

### 在 tmux 中结束智能体 {#end-the-agent-in-tmux}

等待智能体完成当前轮次，然后在 `tmux` 中退出该智能体。智能体会将对话保留在磁盘上。请勿同时在两个程序中运行同一个对话，因为这可能会损坏该对话。

### 在 LeapMux 中继续对话 {#continue-the-conversation-in-leapmux}

1. 在 launcher 中，保持选中 **Agent**。在消息输入框下方，选择您在 `tmux` 中使用的智能体。
2. 点击消息输入框上方的文件夹按钮，选择之前运行该智能体的文件夹，然后点击 **Use Folder**。
3. 点击 **Options**。
4. 在 **Resume an existing session** 下，选择您的对话。
5. 输入一条消息，例如 `What did we do last?`，然后点击 **Send**。

智能体会根据之前的对话进行回答。聊天开始时可能不显示旧消息，但智能体仍然记得这些消息。

### 打开 shell {#open-your-shells}

在标签栏上，点击 **New Terminal**，选择一个文件夹，然后点击 **Open Terminal**。shell 会在新标签页中打开。在其中启动您的服务器或日志查看器。

### 排列 tile {#arrange-the-tiles}

在标签栏右侧，点击 **Split Vertically** 可以得到左右并排的两个 tile，点击 **Split Horizontally** 可以得到上下排列的两个 tile。新的 tile 是空的。将标签页拖到它的标签栏上，或者点击该 tile，然后在其中打开新标签页。

### 关闭旧会话 {#close-the-old-session}

当所有内容都在 LeapMux 中运行后，关闭 `tmux` 会话。以下命令会停止仍在该会话中运行的所有程序：

```bash
tmux kill-session -t <session>
```

{{% /steps %}}

分离（detach）之后，`tmux` 服务器会让您的程序继续运行。如需在 LeapMux 中获得相同的效果，请在首次关闭窗口之前阅读[哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)。

## 日常 tmux 任务 {#your-daily-tmux-tasks}

`prefix` 是 `tmux` 的前缀键，默认为 `Ctrl+B`。每个快捷键先列出 macOS 的按键，再列出 Windows 和 Linux 的按键。表中的命令在 LeapMux 的终端标签页中运行，`leapmux tree` 会输出每个 workspace、tile 和标签页的 ID。有一个命令用于 LeapMux 之外您自己的终端程序：`leapmux terminal attach` 会在该程序中显示 LeapMux 的终端。

| 任务 | tmux | LeapMux 应用 | 命令 |
| --- | --- | --- | --- |
| 启动会话 | `tmux new -s api` | `⌥⌘N` / `Ctrl+Alt+N` | `leapmux workspace create api` |
| 列出正在运行的内容 | `tmux ls` | 左侧边栏 | `leapmux tree` |
| 离开并让其继续运行 | `prefix d` | 先了解[哪些内容会继续运行](/docs/machines/keep-agents-running/)，再关闭窗口 | `Ctrl+]` 可以退出 `leapmux terminal attach` |
| 返回 | `tmux attach -t api` | 打开 LeapMux，然后点击 workspace | `leapmux terminal attach <terminal>` |
| 打开一个带有 shell 的窗口 | `prefix c` | `⌘T` / `Ctrl+T` | `leapmux terminal open` |
| 转到下一个窗口 | `prefix n` | `⌘]` / `Ctrl+]` | `leapmux tab reveal <tab>` |
| 左右拆分 | `prefix %` | `⇧⌘\` / `Ctrl+Shift+\` | `leapmux tile split <tile>` |
| 上下拆分 | `prefix "` | `⌘\` / `Ctrl+\` | `leapmux tile split <tile> --direction horizontal` |
| 重命名窗口 | `prefix ,` | 双击标签页 | `leapmux tab rename <tab> <title>` |
| 向上滚动 | `prefix [` | 滚动，或按 `⌥PageUp` / `Alt+PageUp` | `leapmux terminal read <terminal> --scrollback` |
| 关闭窗格 | `prefix x` | `⌘W` / `Ctrl+W` | `leapmux tab close <tab>` |
| 临时打开 shell | `tmux display-popup` | ``⌃` `` / ``Ctrl+` `` | `leapmux terminal quake open` |
| 查找需要您处理的窗格 | 窗口上的响铃标记 | `⇧⌘A` / `Ctrl+Shift+A` | `leapmux tree --attention` |

网页浏览器会将其中一些快捷键留作自用，例如打开新标签页的快捷键。[键盘快捷键](/docs/preferences/keyboard-shortcuts/)列出了所有快捷键，并介绍了如何更改快捷键。

在 Windows 和 Linux 上的终端标签页中，`Ctrl+]` 会转到下一个标签页，因此不会退出 `leapmux terminal attach`。如果在终端标签页中运行该命令，请添加 `--detach ctrl-b`。这样就可以按 `Ctrl+B` 退出。

`tmux` 的以下功能在 LeapMux 中没有对应功能：

- LeapMux 没有前缀键，也不会读取 `.tmux.conf`。
- tile 没有缩放（zoom）功能。按 `⇧⌘O` / `Ctrl+Shift+O`，可以在 tile 上方的浮动窗口中显示标签页。
- 无法同时在多个终端中输入。

## 替换您的脚本 {#replace-your-scripts}

用于 `tmux` 的脚本会在窗格中输入内容，等待一段时间，然后读取屏幕。`leapmux` 命令会自行等待结果。请在 LeapMux 的终端标签页中运行以下示例，在那里可以直接使用该命令。[使用命令行](/docs/cli/cli-guide/)介绍了如何在其他终端中获取该命令。适用于 Linux 的 `.AppImage` 安装包不包含 `leapmux` 命令，因此还需要[安装该命令](/docs/getting-started/installation/#install-the-leapmux-command)。

以下 `tmux` 脚本在窗格中运行测试，并且始终等待 60 秒：

```bash
tmux send-keys -t api 'make test; echo DONE' Enter
sleep 60
tmux capture-pane -p -t api
```

以下命令在 LeapMux 中完成相同的工作。第二条命令在终端显示 `DONE` 时返回；如果 10 分钟后仍未显示，则命令失败：

```bash
T=$(leapmux terminal open -q)
leapmux terminal run "$T" 'make test; echo DONE' --wait --regex '^DONE$' --timeout 10m
leapmux terminal read "$T" --scrollback
```

智能体不需要终端。将 `<agent>` 替换为其标签页的标题或 ID。智能体完成后，该命令会输出回复：

```bash
leapmux agent send <agent> 'Run the tests and fix the first failure' --wait
```

## 从其他工具迁移 {#move-from-another-tool}

Orca、Herdr、cmux、T3 Code 和 Paseo 的 worktree 都是普通的 Git worktree。LeapMux 可以直接在原位置打开它们。

{{< callout type="warning" >}}
如果在旧工具中删除或归档任务，Orca 和 Paseo 会删除其 worktree，Orca 还会删除分支。在完成迁移之前，请勿执行此操作。
{{< /callout >}}

1. 在仓库中运行 `git worktree list`。它会输出每个 worktree 的文件夹。
2. 在旧工具中结束智能体。
3. 在 LeapMux 中，点击标签栏中的 **New Agent**，然后选择该 worktree 的文件夹。
4. 点击 **Options**，然后在 **Resume an existing session** 下查找对话。如果智能体将对话保存在其通常的位置，对话就会显示在这里。否则，开始新的对话。

各个工具的差异如下：

- **Orca：**\ 在 Orca 中，一个 workspace 就是一个 worktree。在 LeapMux 中，一个 workspace 可以包含来自多个 worktree 和仓库的标签页。LeapMux 不会运行 `orca.yaml` 中的设置脚本，因此请让智能体安装依赖项。
- **Herdr：**\ 其 space 或 workspace 对应 LeapMux 的 workspace，窗格对应 tile，智能体对应聊天。如需保留智能体的终端界面，请在终端标签页中启动它。
- **cmux：**\ 先在 cmux 的设置中关闭“Clean Up Agent Worktrees”。该设置会移除已完成工作的智能体的 worktree，并且默认开启。在脚本中，用 `leapmux agent send --wait` 替换 `cmux chat send`。
- **T3 Code：**\ 一个 thread 对应一个智能体标签页。LeapMux 不会运行 `t3.json` 中的设置脚本。
- **Paseo：**\ 一个 session 对应一个智能体标签页。LeapMux 不会运行 `paseo.json` 中的设置钩子，也不会复制 `.worktreeinclude` 中列出的文件。

[对比](/compare/)页面详细介绍了每个工具，并说明了在什么情况下更适合选择该工具。

## 让智能体完成迁移 {#let-your-agent-do-it}

将以下提示词粘贴到您目前使用的编程智能体中：

{{< copy-prompt label="让编程智能体规划迁移" >}}
阅读 https://leapmux.dev/agent-guide.md 。然后查看我的 Git 仓库、已安装的编程智能体 CLI，以及我的 tmux 或 worktree 脚本。推荐一种 LeapMux 部署方式，帮助我安装 LeapMux，并说明我的每个脚本改用 leapmux 命令后是什么样子。在我同意之前，不要更改任何内容。
{{< /copy-prompt >}}

## 后续步骤 {#next-steps}

- [并行运行智能体](/docs/guides/parallel-agents/)：将一项任务拆分到多个智能体和 worktree 中。
- [通过 SSH 添加机器](/docs/machines/ssh-hosts/)：替代 `ssh` 和远程 `tmux` 会话。
- [键盘快捷键](/docs/preferences/keyboard-shortcuts/)：先学习最常用的快捷键，再更改其余快捷键。
