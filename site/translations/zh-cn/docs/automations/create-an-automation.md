---
title: "创建自动化"
description: "在 LeapMux 中创建自动化：设置计划或检查、添加随机延迟或 Only if 条件、选择 Quiet 或 Tell Me，以及从命令行运行自动化。"
type: docs
weight: 1
source_blob: 16afe5adc70b241e1e25b7e69a05563f6314f48d
---

创建自动化后，可以按计划、在检查后或通过 webhook 启动智能体或执行终端命令。您也可以手动启动一次运行。

## 开始之前 {#before-you-begin}

您需要：

- 一台在线的机器（Worker）。如果要运行智能体，请先安装智能体程序并登录。
- 一个工作文件夹。也可以选择 **Scratch**，让每次运行都使用新的空文件夹。

## 在应用中创建 {#create-one-in-the-app}

1. 打开左侧边栏中 **Workspaces** 旁的 **`⋯`** 菜单并选择 **New Automation…**，或从[命令面板](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)运行 **New Automation…**。
2. 为自动化输入 **Name**。保存时，LeapMux 会使用该名称创建一个工作空间。
3. 在 **Starts on** 下方添加一个或多个事件：
   - **Time：**\ 定时计划（例如 `weekdays 09:00` 或 `0 */6 * * *`）、时区、**Start** 延迟，以及机器关机时的处理方式（**Missed**）。
   - **Check：**\ 检查命令及其运行频率。请参阅[检查与条件](/docs/automations/checks/)。
   - **Webhook：**\ 一个 HTTPS 端点，在外部系统通知 LeapMux 时启动一次运行。请参阅[通过 webhook 启动](#start-from-a-webhook)。
4. 在 **Each run starts** 下方选择 **Agent** 或 **Terminal**。选择机器、文件夹和 Git 模式。
   - 对于 **Create New Worktree** 和 **Create New Branch**，请输入一个 **Branch prefix**。每次运行都会创建一个以此分支前缀开头的唯一分支。
   - 智能体运行时会使用您为新自动化设置的[启动默认值](/docs/agents/permissions/#launch-defaults)（智能体、模型、推理强度和权限）。您可以在表单中更改这些设置。
   - 角色可以来自您的账户，也可以来自仓库中的 `.leapmux/conf/roles.yaml`。每次运行都会从自动化的工作文件夹读取 `.leapmux/conf/roles.yaml`，而不是从它新建的 worktree 中读取。
5. 指定任务。
   - 如果选择 **Agent**，请选择角色、智能体和权限。用 Markdown 编写指令。指令开头的斜杠命令不会作为命令执行。
   - 如果选择了 **Terminal**，请选择 shell 并输入命令。Worker 会使用您的操作系统账户直接执行该命令。shell 收到的是已保存的命令，不包含检查输出或 webhook 文本。
6. 点击 **Run Options** 旁的 **Change…**，以设置条件、时间限制或通知。
7. 点击 **Create Automation**。

{{< screenshot src="automation-form" alt="自动化表单，上方是 Name 和 Starts on 事件，下方的 Each run starts 包含机器、文件夹、Scratch、Git 模式、Branch prefix、Base branch 和指令" caption="自动化表单：上方为 Name 和 Starts on 事件，下方为 Each run starts。" >}}

如需稍后编辑自动化，请打开侧边栏中该自动化工作空间的 **`⋯`** 菜单，并选择 **Edit…**。LeapMux 会在自动化标签页中打开 **Configuration**。在同一菜单中选择 **Run Now**，就能立即启动一次运行，无需等待事件触发。对于智能体运行，选择 **Run Now with Text…** 还可以添加一条消息。

## 组合定时计划、检查和条件 {#combine-schedules-checks-and-conditions}

一个自动化可以在 **Starts on** 下方设置多个事件，也可以在 **Run Options** 下方设置一个 **Only if** 命令。

| 需求 | 写法 |
| --- | --- |
| 多个事件中任意一个触发时即启动（**OR**） | 在 **Starts on** 下方添加多个事件。每个事件都会启动各自的运行。 |
| 仅当两个检查或条件同时成立时才启动（**AND**） | 在一条检查命令或 **Only if** 中使用 `&&` 组合它们。 |

使用 **Create New Worktree** 或 **Scratch** 时，同一自动化的不同事件可以并行运行，而单个事件绝不会与自身重叠。在共享文件夹中，同一时间只能有一次运行在工作。请参阅[重叠运行](/docs/automations/runs/#overlapping-runs)，了解检查、计划和 **Run Now** 在运行工作期间的行为方式。

### 使用 Start（随机延迟）错开运行 {#spread-runs-with-start-random-delay}

在时间事件中，**Start** 用于设置计划时间之后的随机延迟窗口，例如 **Up to 15 Minutes Later**。LeapMux 会为每次运行在该窗口内随机选取一个启动时刻，避免整点计划同时访问同一个外部服务。

### 使用 Only if 控制运行 {#control-runs-with-only-if}

**Only if** 是一条在每次按计划或由检查触发的运行之前执行的命令。退出码 `0` 允许启动运行，`1` 跳过本次运行，`2` 或更高则视为错误。

- 条件在每次运行前执行，因此对于检查事件，它可能在每个检查间隔都执行。
- **Run Now** 不会检查条件，而是直接启动运行。
- [检查与条件](/docs/automations/checks/)说明了如何编写不会掩盖错误的 **Only if** 命令。

## 通过 webhook 启动 {#start-from-a-webhook}

当外部脚本、CI 作业或服务向 Hub 发送 HTTPS 请求时，webhook 事件会启动自动化。选择以下两种模式之一：

| 模式 | 所需权限 | 请求正文 | Worker 离线时 |
| --- | --- | --- | --- |
| **Doorbell** | `automation:fire` | 仅限空正文 | 返回 `503` |
| **Sealed Mailbox** | `automation:deposit` | 端到端加密的载荷 | 在 Hub 上排队，最多保留 24 小时 |

{{< screenshot src="automation-webhook" alt="自动化表单，显示一个 Webhook 事件，包含 Doorbell 和 Sealed Mailbox 模式、端点 URL、签名密钥控件以及速率限制" caption="在 Starts on 中配置 Doorbell 或 Sealed Mailbox 类型的 webhook 事件。" >}}

- **Doorbell：**\ 发送一条空通知以唤醒在线的 Worker。适用于由自动化自行读取最新状态的情况（例如运行 `gh` 或 `git fetch`）。
- **Sealed Mailbox：**\ 发送到 Hub 之前，使用 Worker 的公钥加密请求正文和标头，因此 Hub 只存储密文，并在 Worker 离线时将事件排队暂存。每个 Worker 的邮箱最多可存放 256 个待处理事件或 16 MiB 数据。
- **签名密钥：**\ 每个 **Sealed Mailbox** webhook 事件都可以在 Worker 上验证 HMAC-SHA256 签名（Doorbell 事件仅发送空正文，不使用签名密钥）。Worker 将该密钥存储在自动化 YAML 文件之外。可以在表单中管理该密钥，或使用 `leapmux automation webhook secret set`、`rotate` 和 `clear` 命令。
- **速率限制与去重：**\ 在事件上设置 **Max runs per hour**，并发送由发送方提供的投递 ID 标头，以防止重试时重复触发运行。使用 `leapmux automation webhook deliveries <automation>` 可查看最近的投递记录。
- **通过脚本或转发程序触发：**\ 运行 `leapmux automation fire` 触发 Doorbell，运行 `leapmux automation fire --seal` 加密并投递载荷，或在外部 webhook 发送方旁运行 `leapmux automation relay`，使用该 Worker 固定的公钥加密封装原始正文和签名标头，并转发至 Hub 邮箱以便在 Worker 端验证。在 Worker 在线时先连接一次，以便 CLI 固定该 Worker 的公钥；此后即使该 Worker 离线，也可以加密封装事件。

## 选择 Quiet 或 Tell Me {#choose-quiet-or-tell-me}

在 **Run Options** 下方，**When a run ends** 控制运行顺利完成后的行为：

- **Quiet**（默认）：已完成的运行不会出现在[需要您处理的标签页](/docs/workspace/attention/)中，也不会播放轮次结束提示音。智能体仍可使用 `leapmux notify` 通知您。
- **Tell Me**：已完成的运行会出现在 **Tabs That Need You** 中，并播放轮次结束提示音。

在两种模式下，提问、审批请求、失败以及达到时间限制的运行仍然会通知您。请参阅[运行、清理与智能体的更改](/docs/automations/runs/#notifications-and-attention)。

## 从命令行创建与测试 {#create-and-test-from-the-command-line}

要在终端中运行命令，请用 `terminal` 部分替代 `agent` 和 `instruction`。以下示例会在每周一至周五执行 `git status`。将 `/src/api` 替换为您的仓库文件夹。

```yaml
name: Repository status
events:
  - time: weekdays 09:00
terminal:
  working_dir: /src/api
  command: |
    git status --short
```

将示例保存为 `ci-watch.yaml`。创建自动化并启动一次运行。

```sh
leapmux automation create ci-watch.yaml
leapmux automation run "Repository status"
```

如果文件中有检查或 **Only if** 条件，可以用 `leapmux automation test --file ci-watch.yaml` 进行测试，无需启动运行。

使用 `leapmux automation apply ci-watch.yaml` 可从同一文件更新现有自动化，或使用 `leapmux automation export <automation>` 将现有自动化导出为 YAML。配备 [`leapmux-automations` 技能](/docs/cli/agent-skills/)的智能体也可以为您编写、测试和保存自动化。

请参阅[自动化命令](/docs/reference/commands/automations/)以查看所有命令和标志。

## 相关页面 {#related}

- [检查与条件](/docs/automations/checks/)：退出码、shell、输出限制以及经过测试的示例。
- [运行、清理与智能体的更改](/docs/automations/runs/)：运行生命周期、worktree 清理以及还原智能体的编辑。
- [共享记忆与角色](/docs/workspace/shared-memory/#tidy-up-regularly)：创建用于定期整理共享记忆的自动化。
