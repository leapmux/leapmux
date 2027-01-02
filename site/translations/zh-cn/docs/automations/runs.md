---
title: "运行、清理与智能体的更改"
description: "了解自动化运行的工作方式：时间限制、通知、worktree 与分支清理、文件夹信任，以及如何还原智能体对自动化所做的更改。"
type: docs
weight: 3
source_blob: 7208e256ec9093f13baa726f22a679fe36409935
---

每次自动化启动时，LeapMux 都会在该自动化的工作空间中打开一次运行。本页说明一次运行包含哪些内容、清理如何处理其文件和分支、通知如何工作，以及如何审查或撤销智能体对自动化所做的更改。

## 查看运行 {#inspect-runs}

在左侧边栏中，每个自动化都有自己的工作空间行。打开该工作空间的 **`⋯`** 菜单并选择 **Show Runs…**（或在[需要您处理的标签页](/docs/workspace/attention/)中的自动化卡片上点击 **Show Runs**），即可打开运行对话框。

{{< screenshot src="automations-in-the-sidebar" alt="左侧边栏中显示一个自动化工作空间行、其运行标签页，以及 Workspaces 下方的自动化提醒卡片" caption="每个自动化在侧边栏中都有自己的工作空间，并在 Workspaces 下方显示提醒。" >}}

如果工作空间没有标签页，请点击工作空间的名称，查看计划和下次运行或检查的时间。点击 **Run Now** 可立即运行，点击 **Show Runs…** 可打开运行历史记录，点击 **Edit…** 可修改自动化。

{{< screenshot src="automation-workspace" alt="Run Now、Show Runs… 和 Edit… 按钮上方显示的 Review Dependabot PRs 的计划和下次运行时间" caption="选择工作空间不会触发运行。" >}}

{{< screenshot src="automation-runs" alt="Automation Runs 对话框，列出最近的运行及其状态、已运行时间，以及打开、停止、暂停或立即运行的按钮" caption="查看最近的运行、暂停或恢复自动化，或者立即启动一次运行。" >}}

侧边栏中的主标签页和 **Show Runs…** 对话框里都有时钟徽标，显示从本次运行开始到现在过了多久。将鼠标指针悬停在徽标上，即可查看确切的开始时间。

每一行显示运行的状态、触发原因（定时计划、检查、webhook 事件或手动启动）、运行耗时，以及清理时保留的任何文件夹或分支。也可以使用 `leapmux automation runs <automation>` 列出和查看运行，并使用 `leapmux automation webhook deliveries <automation>` 查看已接受、已拒绝、已去重或受速率限制的 webhook 事件。

## 运行包含哪些内容以及何时结束 {#what-belongs-to-a-run-and-when-it-ends}

每次运行终端命令时，自动化都会打开一个终端标签页。退出码为 0 表示成功，其他退出码都表示失败。点击 **Open** 可查看终端输出，不会再次执行命令。如需再次执行命令，请选择 **Run Now**。

一次智能体运行包括主智能体标签页，以及它在同一 Worker 上直接打开或通过其他子标签页打开的所有智能体标签页和终端标签页。在另一台机器上打开的智能体独立运行，不属于本次运行。

- **时间限制：**\ **A run stops after** 限制一次运行的工作时长。运行等待您回应审批请求或回答问题时，计时器会暂停。如果您手动暂停了智能体的队列，计时器会继续计时。
- **运行完成后：**\ 智能体完成任务后，LeapMux 会让智能体程序再运行 10 分钟，然后将其停止。如果先达到时间限制，LeapMux 会提前停止该程序。您仍然可以查看对话，发送消息后，该程序会在同一对话中重新启动。
- **运行内的定时提醒：**\ 如果智能体使用自身的内置闹钟或后台休眠来安排后续操作，该提醒在智能体进程内运行，当 LeapMux 停止该程序时会消失。请改用 `leapmux agent send <agent> "<message>" --at <time>`：LeapMux 会将定时消息保存在队列中，并将等待发送的定时消息计为该运行的活动工作。
- **接管运行：**\ 向某次运行的智能体发送消息后，LeapMux 会结束该运行的时间限制，在运行完成后仍保持其智能体程序打开，并将该运行排除在自动清理之外。运行结束后，其标签页菜单中的 **Failover to Another Agent…** 具有相同的效果，该运行会使用新的智能体继续。在该运行工作期间，它会遵循下文的[重叠运行](#overlapping-runs)规则。
- **重新打开已关闭的标签页：**\ 关闭智能体运行的主标签页后，该运行会结束。如果您[重新打开该标签页](/docs/workspace/tabs/#reopen-a-closed-tab)，它会再次属于同一次运行，并且只有在您发送消息时，其智能体程序才会启动。运行结束后，只要该运行自身的标签页仍打开，该运行打开的每个智能体标签页也遵循同样的规则。
- **来自其他智能体的消息：**\ 其他智能体向已结束的运行发送的消息会在队列中等待，直到您自行恢复该运行，因为只有您能继续已结束的运行。
- **固定标签页：**\ 对运行标签页选择 **Pin Tab** 可防止该运行被自动清理。

## 重叠运行 {#overlapping-runs}

当一次运行已经在工作时，接下来会发生什么取决于尝试启动的内容以及各次运行是否共享文件夹：

| 尝试启动的内容 | 同一事件或手动运行 | 其他事件或手动运行，共享文件夹 | 其他事件或手动运行，**Create New Worktree** 或 **Scratch** |
| --- | --- | --- | --- |
| 检查 | 等待运行结束，然后再等待 30 分钟 | 等待，并在运行结束后立即执行 | 继续按自身间隔执行 |
| 定时计划 | 记录 **Skipped** 并推进到下一个计划时间 | 记录 **Skipped** 并推进到下一个计划时间 | 并行启动自身的运行 |
| **Run Now** | 拒绝启动第二次手动运行 | 拒绝启动 | 并行启动一次手动运行 |
| **Run Now with Text…**（仅限智能体） | 将您的文本加入正在工作的手动运行的队列 | 拒绝启动 | 并行启动一次手动运行 |

- **共享文件夹：**\ 除 **Create New Worktree** 和 **Scratch** 外，所有模式下的运行都会共享同一个文件夹，包括 **Use Current State**、**Create New Branch**、**Switch to Branch**、**Use Existing Worktree** 以及任何非 Git 文件夹。同一时间只能有一次运行在共享文件夹中工作。
- **智能体程序仍打开的已结束运行：**\ 运行结束后，即使其智能体程序仍然打开，也不会再阻塞新的运行。在同一事件或手动运行的下一次运行（或共享文件夹中任意运行）启动前，LeapMux 会先停止该打开的程序。

## 通知与需要处理的事项 {#notifications-and-attention}

在[需要您处理的标签页](/docs/workspace/attention/)中：

- 无论自动化设置为 **Quiet** 还是 **Tell Me**，提问、审批请求、失败的运行以及达到时间限制的运行都会通知您。
- 即使运行标签页已静音，等待您回答的运行仍会显示在 **Tabs That Need You** 中。
- 失败的运行会显示在自动化本身的条目上，而不是运行的标签页上。仅当您从该条目打开运行、关闭该条目、发送消息继续该运行、关闭该运行的标签页或删除该自动化时，该条目才会清除。
- 连续三次运行失败会暂停该自动化，连续三次未能解决问题的运行会暂停该检查事件。
- 连续三次检查出错会在 **Tabs That Need You** 中显示提醒，同时该检查保持原定间隔。**Only if** 出错会立即显示提醒，但不暂停该自动化。

## 清理旧的运行 {#cleanup-of-old-runs}

每个 Worker 都有一项保留设置，用于控制每个自动化保留多少次已完成的运行。打开 **Workers** 下某台机器的 **`⋯`** 菜单并选择 **Automation Runs…**，即可选择 **Keep a number** 或 **Keep all**。

清理移除旧的运行时，会关闭该运行的标签页并删除该运行创建的文件夹，遵循以下规则：

- **保留未提交的更改和独有提交：**\ 当 worktree 中包含已修改或新增的已跟踪文件、未跟踪文件，或者没有任何其他本地分支、标签或远程跟踪分支包含的提交时，清理会保留该 worktree。运行对话框会显示保留该文件夹的原因。
- **Git 忽略的文件会随 worktree 一起删除：**\ 清理会在不询问的情况下，将 Git 忽略的文件连同干净的 worktree 一起删除，包括 `.leapmux` 中的计划和账本。位于被忽略文件夹内的 Git 克隆及其提交也会一并删除。
- **分支：**\ 对于 **Create New Worktree**，只要不会丢失独有提交，清理就会删除该运行的分支。对于 **Create New Branch**，清理遵循相同规则：当 checkout 不再位于该分支上且不会丢失独有提交时，删除该运行的分支。
- **Scratch 文件夹：**\ 清理会删除该运行创建的 Scratch 文件夹，除非您接管了该运行、固定了其标签页，或在关闭最后一个标签页时选择了 **Keep**。
- **不属于该运行的文件夹：**\ 清理绝不会删除主 checkout、智能体只是选中的文件夹，或智能体直接使用 `git worktree add` 或 `leapmux worktree create` 创建的 worktree。

## 运行的文件夹信任 {#folder-trust-for-a-run}

部分智能体（GitHub Copilot、Hermes、Grok Build 和 ZCode）在加载项目的 MCP 服务器、技能或钩子之前，会询问是否信任每个新文件夹。由于每次运行都会创建新的 worktree 或 Scratch 文件夹，LeapMux 绝不会为了询问这个问题而中断运行：

- 如果运行的文件夹是某个仓库的 worktree，且您已在该智能体程序中信任了该仓库的顶层文件夹，LeapMux 会自动在该程序中信任新的 worktree。
- 否则（包括 **Scratch** 文件夹，或仅信任了子文件夹的情况），LeapMux 不会信任新文件夹。运行会在不加载需要信任的项目部分的情况下继续，并且运行列表会显示一条提示，告知您需要在普通标签页中信任一次的文件夹。
- 信任运行的 worktree 会在该智能体程序自己的信任列表中添加一条记录。如果该程序支持移除记录，清理时会移除该记录；否则该记录之后会保留在该程序的配置列表中。

## 智能体更改自动化时 {#when-an-agent-changes-an-automation}

标签页中的智能体可以立即创建、编辑、暂停或删除您 Worker 上的任何自动化，包括您自己创建的自动化。

- 智能体所做的每项更改都会在 **Tabs That Need You** 中显示为 **New Automation**、**Changed Automation** 或 **Deleted Automation**。
- 点击 **Review…**（当已删除的自动化有多个版本时，点击 **Restore…**）可查看每个发生更改的字段；当智能体多次编辑同一个自动化时，还会显示 **Changes since version 1** 和 **Load Earlier Versions**。
- 点击 **Restore**（或运行 `leapmux automation restore <automation>`）可还原早期版本或已删除的自动化。
- 点击 **Show Source** 可查看指令的 Markdown 源码。
- **Acknowledge** 会清除提醒并删除此次更改的早期版本。点击此按钮可保留当前状态。

## 相关页面 {#related}

- [创建自动化](/docs/automations/create-an-automation/)：配置定时计划、检查和运行选项。
- [关闭与删除 worktree](/docs/workspace/close-and-delete-worktrees/)：手动删除 worktree 与自动化清理的对比。
- [信任模型](/docs/security/trust-model/)：智能体对自动化可以执行和不能执行的操作。
