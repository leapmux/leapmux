---
title: "启动智能体"
description: "在 LeapMux 中启动编程智能体：选择文件夹、Git worktree、模型和权限，然后发送第一条消息。也可以一次启动多个智能体。"
type: docs
weight: 1
source_blob: 4900dfb9417f3dabd0bda37dcb403cc3a4c7aba6
---

在您选择的文件夹中启动编程智能体，可以附带第一条消息，也可以不附带。

## 开始之前 {#before-you-begin}

您需要：

- 智能体的命令行程序，安装在运行该智能体的机器上。先在终端中启动一次该程序并登录。LeapMux 会使用该登录信息。[智能体页面](/agents/)介绍了每个智能体的设置方法。
- 供智能体使用的文件夹，例如 Git 仓库。如果任务不属于任何项目，请使用 [Scratch 文件夹](#work-without-a-project)。

## 启动一个智能体 {#start-one-agent}

{{< screenshot src="new-agent-dialog" alt="启动器，其中有 Agent、Terminal 和 Browser 模式，一排用于选择机器、文件夹、Git 模式和选项的按钮，一个包含第一项任务的消息输入框，以及显示智能体、推理强度、权限模式、Keep Draft 和 Send 的底栏" caption="启动器：消息输入框上方的控件决定智能体在哪里运行，下方的控件决定智能体如何运行。" >}}

1. 点击标签栏中的 **New Agent**。在较窄的 tile 和手机上，则显示一个 **+** 按钮。在 LeapMux Desktop 中，也可以按 `⌘N` / `Ctrl+N`。启动器随即打开。获得焦点的空 tile 中已经显示了启动器。
2. 查看消息输入框上方的一排按钮。第一个按钮显示运行智能体的机器名称。对于您自己的电脑，该名称是其主机名。点击该按钮可选择其他机器。
3. 第二个按钮显示[当前标签页的文件夹](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)。如需更改，请点击该按钮，然后选择文件夹。点击 **Pinned** 或 **Recent** 下的文件夹，或者在目录树中找到文件夹并点击 **Use Folder**。
4. 对于 Git 仓库，下一个按钮显示分支和 Git 模式，例如 `main · Use Current State`。点击它，然后选择智能体的工作位置：
   - **Use Current State** 让智能体在您选择的文件夹中工作。
   - **Create New Worktree** 在新分支上创建仓库的单独副本。当两个智能体在同一个仓库中工作时，请使用此选项。[Worktree 与分支](/docs/workspace/worktrees-and-branches/)介绍了所有 Git 模式。
5. 在消息输入框下方，点击显示智能体和模型的控件，例如 `Claude Code · Sonnet`。选择智能体及其模型。
6. 输入任务，然后点击 **Send**。如需添加文件，请点击回形针按钮，或将文件粘贴到输入框中。如需启动智能体而不附带任务，请将输入框留空，然后点击 **Open Without Sending**。

启动器会变为聊天。您可以看到自己的消息，智能体随即开始工作。

如果第 5 步的列表中没有您的智能体，请在该机器上安装其程序，然后点击列表搜索框旁边的刷新按钮。[解决智能体与终端问题](/docs/troubleshooting/agents-and-terminals/)说明了智能体不显示的其他原因。

{{< screenshot src="launcher-model-picker" alt="启动器的消息输入框下方打开的列表。其中有 Search agent or model 字段，旁边是刷新按钮，每个智能体占一行。Claude Code 行已展开并显示五个模型，对勾表示已选中 Sonnet。" caption="搜索框旁边的按钮会重新查找机器上的智能体，并向每个智能体查询当前可用的模型。" >}}

在第 3 步中，目录树上方的眼睛图标显示隐藏文件，房屋图标打开您的主目录。在 Windows 上，路径旁边的菜单用于选择驱动器。

如需使用默认设置立即启动智能体，请打开 **New Agent** 旁边的箭头菜单（**More Options**），然后点击该智能体的图标。它同样会在当前标签页的文件夹中启动。

## 选择模型、推理强度和权限 {#choose-the-model-the-effort-and-the-permissions}

消息输入框下方的控件决定智能体的运行方式。这些控件因智能体和模型而异：

- **智能体和模型：**\ 在列表中搜索，或在列表顶部选择最近使用的模型。如果您在[启动默认值](/docs/agents/permissions/#launch-defaults)中设置了默认智能体和模型，只要目标 Worker 上已安装它们，新打开的启动器就会自动选中它们。
- **推理强度：**\ 模型在回答之前的思考深度。如果已设置启动默认值的推理强度，新的智能体会使用该设置，否则使用自身配置中的推理强度。请参阅[推理强度](/docs/agents/chat/#effort)。
- **模式：**\ 智能体的工作方式，例如 Plan 模式。对于大多数智能体，模式还决定智能体无需询问即可执行哪些操作。新的智能体会使用您在[启动默认值](/docs/agents/permissions/#launch-defaults)中设置的权限启动。
- **More Agent Options**（**…** 按钮）：**Smart permissions**、**Bypass permissions** 以及智能体的其他设置。在较窄的 tile 中，以及对于某些智能体，模式也位于此处。

消息输入框上方的 **No Role** 按钮用于为智能体分配来自您账户或仓库中 `.leapmux/conf/roles.yaml` 的[角色](/docs/workspace/shared-memory/#give-an-agent-a-role)，例如“Reviewer”（审查者）。只要至少有一个角色，或者共享记忆已开启，就会显示该按钮。角色包含给智能体的指令，并会选择列表中第一个在该机器上可用的智能体；在角色菜单中点击 **Agents of** `<role>` 下的某一项，即可选择该角色的其他智能体。

以上所有设置都可以稍后更改，但智能体本身除外。角色在标签页的菜单中更改，其他设置在聊天中更改。

## 从一份草稿启动多个智能体 {#start-several-agents-from-one-draft}

**Keep Draft** 需要有工作空间。用于创建工作空间的启动器（标题为 **Start Working**）不显示该选项。[分叉](/docs/agents/restart-and-fork/#fork-a-conversation)的启动器也不显示该选项。

1. 在发送之前选中 **Keep Draft**。
2. 输入第一项任务，然后点击 **Send**。智能体会在后台的标签页中启动。启动器保持打开，消息输入框会清空，但文件夹、智能体和设置会保留。
3. 输入下一项任务并发送。

使用 **Create New Worktree** 时，启动器会为每个智能体建议新的分支名称，因此每个智能体都有自己的 worktree。如果只想在某一次启动时保留草稿，请按 `⌥⌘Enter` / `Ctrl+Alt+Enter`。

## 为智能体添加更多文件夹 {#give-the-agent-more-folders}

智能体可以在多个文件夹中工作，例如同时在 API 及其客户端中工作。

1. 点击文件夹旁边的 **+**（**Add Folder**），选择第二个文件夹，然后点击 **Use Folder**。
2. 在新的一行中检查完整路径。**Remove** 会移除该文件夹。

{{< screenshot src="agent-directories" alt="启动器，其中有文件夹 payments-api，下方一行是第二个文件夹 telemetry-store，并带有 Make Primary 和 Remove 按钮" caption="第一行的文件夹是主文件夹。下面各行显示其他文件夹。" >}}

第一行的文件夹是主文件夹。智能体在该文件夹中启动，Git 模式也应用于该文件夹。**Make Primary** 会互换这两个文件夹。最多可以添加 32 个文件夹。

智能体的权限仍然适用，因此它在读取或更改所添加文件夹中的文件之前可能会询问您。

Hermes、Pi 和 Grok Build 只能在一个文件夹中工作。如果在添加文件夹之后选择了 Hermes 或 Pi，请点击 **Use Primary Only**。如果有多个文件夹，Grok Build 将无法启动。

## 没有项目时如何工作 {#work-without-a-project}

Scratch 文件夹是 LeapMux 为一个智能体或一个终端新建的文件夹。点击启动器中文件夹旁边的 **Scratch**。这会取消选择您之前选中的文件夹。如果您添加过文件夹或更改过 Git 模式，会出现一条提供 **Undo** 的消息。如需重新使用自己的文件夹，请再次点击 **Scratch**。

关闭标签页后，文件仍会保留在该机器上。如需再次找到这些文件，请在关闭标签页时出现的消息中点击 **View Folders**，或在文件夹列表中选择 **Previous Scratch Folders**。该列表会显示每个文件夹是多久以前创建的。

对于您自己打开的标签页，只有在您要求时，LeapMux 才会删除 Scratch 文件夹。在 **Previous Scratch Folders** 中点击文件夹旁边的 **Delete**，或在[删除工作空间](/docs/workspace/archive-and-delete/#decide-what-a-deletion-takes-with-it)时选中相应的复选框。这两种方式都会删除该文件夹中的所有文件，且无法撤销。对于[自动化运行](/docs/automations/runs/#cleanup-of-old-runs)创建的 Scratch 文件夹，自动清理会随运行一起删除该文件夹，除非您接管或固定了该标签页。

新文件夹中有一个名为 `.leapmux` 的子文件夹。下次打开时，LeapMux 会通过这个子文件夹识别原来的 Scratch 文件夹。如果某个工具需要空文件夹，就为该工具新建一个子文件夹。

**如果还想重新打开 Scratch 文件夹，请保留 `.leapmux`。**\ 删除该子文件夹也会删除保存在其中的计划和上传的文件。清理临时文件时，只删除 `.leapmux/tmp`。

Scratch 文件夹没有 Git 模式，也无法将对话恢复或分叉到其中。

## 设置标题，或在另一个标签页下打开智能体 {#set-the-title-or-open-the-agent-under-another-tab}

大多数启动都不需要以下设置。如需使用，请点击消息输入框上方一排按钮中的 **Options**：

- **Placement：**\ 选择 **Top-level**，或选择 **Child tab** 以在另一个标签页下打开智能体。
- **Title：**\ 标签页的名称。LeapMux 会建议一个名称。
- **Resume an existing session：**\ 继续之前的对话。请参阅[恢复旧会话](/docs/agents/restart-and-fork/#resume-an-old-session)。
- **Start without the memory of the workspace：**\ 智能体不会收到该工作空间的指令和条目。如果需要独立的意见，请使用此选项。智能体仍会收到仓库、自身角色和 **You** 层级的指令和条目，并且可以通过命令读取其他指令和条目。该复选框仅在[共享记忆](/docs/workspace/shared-memory/)开启时显示，但不会出现在新工作空间的启动器中。

Muse Code 还会在此处添加 **Folder trust**，它决定是否加载项目的配置。

## 从命令行启动智能体 {#start-an-agent-from-the-command-line}

如需查看某台机器提供哪些智能体，以及它们的模型、厂商和选项默认值，请运行：

```sh
leapmux agent providers --options
```

传入提供方名称（例如 `leapmux agent providers claude --options`）可查看单个智能体，或添加 `--refresh` 实时探测智能体。

以下命令为仓库 `~/src/shop` 的分支 `fix-login` 创建一个 worktree，在其中启动 Claude Code，并发送第一条消息：

```sh
leapmux agent open --provider claude --dir ~/src/shop --worktree fix-login --message "Fix the failing login test"
```

添加 `--role <role>` 可以为智能体分配角色，添加 `--role-agent <number>` 可以从角色的列表中选择特定智能体。`leapmux agent open --role <role>` 会在标准错误中输出一条说明，列出实际启动的程序、模型、推理强度、权限、选项和机器。结果会显示智能体的 ID。其他命令（例如 `leapmux agent send`）会使用该 ID。所有标志请参阅 [`leapmux agent open`](/docs/reference/commands/agents/#leapmux-agent-open)。

## 相关页面 {#related}

- [与智能体聊天](/docs/agents/chat/)：智能体运行时可以执行的操作。
- [权限与审批](/docs/agents/permissions/)：智能体无需询问即可执行的操作。
- [并行运行智能体](/docs/guides/parallel-agents/)：将一项任务拆分给多个智能体。
- [打开标签页](/docs/workspace/open-a-tab/)：草稿、子标签页，以及未完成的启动。
