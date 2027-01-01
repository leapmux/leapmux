---
title: "用量与限额"
description: "在一个视图中查看您所有机器上的用量：智能体订阅还剩多少限额、智能体使用了多少 token，以及按 API 价格计算的费用。"
type: docs
weight: 8
source_blob: 0ebd1f9eaff96a76db5cebee570707664badf3ce
---

**Usage** 视图回答两个问题：您的订阅限额还剩多少，以及您的智能体使用了多少 token。它涵盖连接到 LeapMux 的每台机器上的每个智能体。

按 `⌘U` / `Ctrl+U` 可将其作为标签页打开。该标签页有三种模式：**Overview**、**Limits** 和 **Sessions**。

{{< video-clip src="usage-dashboard" alt="Usage 标签页：用户在每日图表中隐藏 Cache read，切换到 Limits 查看配额窗口和点数余额，在 Sessions 中展开一个会话以查看其轮次，并从侧边栏打开 Usage Limits 摘要" caption="Overview 显示已用量，Limits 显示剩余限额，Sessions 显示每段对话。" >}}

## 查看剩余限额 {#see-how-much-is-left}

左侧边栏的 **Usage** 分区始终显示您将最先达到的限额。点击该分区可打开 **Usage Limits** 摘要。点击分区标题旁的 **Refresh Limits**，无需打开摘要即可更新限额。侧边栏折叠时，带有图表图标的按钮显示最高的百分比。

{{< screenshot src="usage-quick-popover" alt="侧边栏 Usage 分区上方的 Usage Limits 摘要：三个账户及其百分比和重置时间、一项点数余额，以及三个正在使用 token 的智能体" caption="摘要列出每个账户、其重置时间，以及正在使用 token 的智能体。" >}}

如需了解更多详情，请点击 **Open Usage Tab**，或在标签页中选择 **Limits**。其中显示以下部分：

- **Rolling quota windows（滚动配额窗口）：**\ 每个账户一张卡片，显示套餐的每项限额，例如 5 小时窗口和 7 天窗口。即使多台机器使用同一账户，LeapMux 也只计算该账户一次。如果您在同一种智能体中使用两个或更多账户，会多出一张卡片，显示这些账户的合计用量。**Overage** 标记表示您的用量超出了套餐包含的额度，这可能会产生额外费用。
- **Credit, budget & prepaid balances（点数、预算与预付余额）：**\ 点数和预付金额，以提供方使用的单位显示。
- **Pay-as-you-go agents（按量付费的智能体）：**\ 您在没有套餐限额的智能体上花费的金额。
- **Burning now & waiting for reset（正在消耗与等待重置）：**\ 正在使用 token 的智能体，以及等待限额重置的智能体。**Focus Tab** 打开标签页，**Interrupt** 停止轮次，**Cancel Retry** 移除已计划的重试。

{{< screenshot src="usage-limits" alt="Limits 模式下的 Usage 标签页：Claude Code、Codex 和 OpenCode 账户的卡片及其 5 小时和 7 天窗口，以及一项 Codex 点数余额" caption="每个进度条上的细标记表示匀速使用时的用量。进度条超过该标记，说明限额消耗得过快。" >}}

使用智能体和 Worker 筛选器选择要显示的限额。每个菜单都可以选择多项。例如，先选择 Claude Code 和 Codex，再选择三个 Worker，即可查看这两种智能体在对应机器上的限额。选择菜单中的第一项即可清除对应的筛选条件。

点击标签页标题旁的 **Refresh Usage**，即可更新所选智能体和 Worker 的数据。

进度条上的细标记表示，如果匀速使用，到目前为止应有的用量。进度条下方的一行显示结果：**Lasts to reset**（足以用到重置），或距离达到限额的剩余时间。**Pace** 按钮用于设置 LeapMux 按一周中的 5 个工作日计算，还是按全部 7 天计算。

只有当智能体或其提供方报告限额时，LeapMux 才会显示该限额。使用 API 密钥的智能体没有套餐限额。

启动器的智能体列表中也会显示该百分比，因此您可以在达到限额之前选择其他智能体。如果选中的智能体接近限额，或将在重置之前达到限额，启动器还会在消息输入框上方显示该限额。例如，`Claude Code 74% 5h · ~1h 9m` 表示 5 小时窗口已使用 74%，按当前速度，您将在大约 1 小时 9 分钟后达到限额。

## 查看已用量 {#see-what-you-used}

选择 **Overview**。默认显示最近 30 天的用量。使用 **Today**、**7d**、**30d** 或 **Custom…** 更改时间段，并在 **Tokens** 和 **Est. cost** 之间切换。

{{< screenshot src="usage-overview" alt="Overview 模式下的 Usage 标签页：最接近上限的限额、token 总量和智能体列表，以及每天一根堆叠柱形的图表" caption="点击某个智能体，即可只显示该智能体。再次点击同一个智能体，即可显示所有智能体。" >}}

在 **Overview** 和 **Sessions** 中，还可以选择多个账户、模型或项目文件夹。点击 **Refresh Usage** 后，筛选条件保持不变。如果包含 LeapMux 之外的活动，所选的 Worker 会先读取您允许访问的本地历史记录，再更新总计。

图表将 token 分为五个部分：

| 部分 | 统计内容 |
| --- | --- |
| **Uncached input** | 模型首次读取的输入 |
| **Cache read** | 提供方在之前的请求中已存储的输入，价格更低 |
| **Cache write** | 提供方为之后的请求存储的输入 |
| **Output** | 回答的文本 |
| **Reasoning** | 模型的思考过程 |

**Cache read** 通常是最大的部分。点击图表下方的该名称可将其隐藏，以便更清楚地查看其他部分。

图表下方还有 **Cache hit rate** 和另外四项总计。**Breakdown** 表按模型、机器或工作文件夹细分上述 token，日历则显示最近 8 周。

## 查看单段对话 {#look-into-one-conversation}

选择 **Sessions**，然后点击某个会话以查看其轮次。每个轮次都会列出模型、token 和费用。子智能体在启动它的轮次下方有单独的行，LeapMux 不会重复计算其 token。

对于 Antigravity CLI，**Breakdown** 和模型筛选器会将同一模型的所有推理强度归为一组。例如，`gemini-4-neon-high` 和 `gemini-4-neon-low` 的用量都计入 `gemini-4-neon` 的总量。如果智能体提供推理强度，**Sessions** 会单独显示该信息。

Hermes 只保存会话中每个模型的总量。因此，Hermes 会话显示的是这些总量而不是轮次，LeapMux 会将其计入第一次请求的当天。

点击 **Jump** 可前往聊天中的某个轮次，点击 **Open Child** 可打开子智能体的标签页。

{{< screenshot src="usage-sessions" alt="Sessions 模式下的 Usage 标签页，其中一个已展开的会话列出了四个轮次及其模型、token、费用和 Jump 按钮" caption="Live tab 表示会话有打开的标签页。External 表示会话来自 LeapMux 之外，或来自已关闭的标签页。" >}}

## 包括 LeapMux 之外的会话 {#include-sessions-from-outside-leapmux}

LeapMux 会统计在 LeapMux 中运行的智能体。它也可以读取相同智能体在您自己的终端中产生的会话文件，但仅在您允许时才会读取。

首次打开该标签页时，它会询问 **Include local CLI history?**（是否包括本地 CLI 历史记录）。请选择一个答案：

- **Enable All：**\ 读取 LeapMux 找到的每个智能体的文件。
- **Choose Agents…：**\ 选择智能体。
- **LeapMux Only：**\ 不读取任何文件。

LeapMux 对这些文件只读取，不更改。如需更改您的答案，请打开 **Preferences → Usage**。如需暂时隐藏外部会话，请点击 **Scope: All Activity**。

## 了解费用 {#understand-the-cost}

费用是按 API 价格得出的估算值。**它不是您的订阅账单。**\ 对于每个轮次，LeapMux 使用以下价格中第一个可用的价格：

1. 智能体报告的费用
2. 您为该模型设置的价格
3. LeapMux 的价格表。它给出该轮次当天有效的价格。

没有价格的模型会显示 **Plan quota**。如需添加价格，请在 **Breakdown** 表中点击该模型旁边的 **Set Price**。

对于 Antigravity CLI，您为 `gemini-4-neon` 设置的价格适用于该模型的所有推理强度。如果您为 `gemini-4-neon-high` 单独设置了价格，该变体会优先使用这个价格。

每台机器每天从 leapmux.dev 下载一次最新的价格表。如需立即下载，请点击 **Set Price**，然后点击 **Check for New Prices**。您可以[关闭此下载功能](/docs/self-hosting/configuration-reference/#model-catalog-options)。关闭后，机器会使用其 LeapMux 版本自带的价格。

## 隐藏名称和导出数据 {#hide-names-and-export-the-data}

- **Redact PII** 隐藏账户的电子邮件地址、组织名称和文件夹名称。请在共享屏幕之前将其开启。
- **Export** 将视图保存为 CSV 或 JSON。文件会遵循筛选器和 **Redact PII** 的设置。

每台机器将自己的用量历史记录保留 92 天，Hub 不会获得这些记录。可以在 **Preferences → Usage** 下为每台机器更改天数。[偏好设置](/docs/preferences/settings/)列出了其他选项。

## 使用命令行 {#use-the-command-line}

[`leapmux usage`](/docs/reference/commands/usage/) 输出相同的数字。默认时间段为最近 7 天。

```sh
leapmux usage                     # totals, cache hit rate, and estimated cost
leapmux usage limits              # quota windows, balances, and active agents
leapmux usage prices opus         # the price and the context window of one model
leapmux usage sessions --json     # one entry for each session
```

## 如果出现问题 {#if-something-goes-wrong}

- **卡片显示“Stale”：**\ 该数字已超过 15 分钟未更新。点击 **Refresh Usage**。每个 Worker 向同一提供方发送的两次手动请求之间至少间隔 1 分钟。提供方可能要求等待更长时间。
- **机器处于离线状态：**\ 在 Worker 筛选器中查看连接状态。只有在时间段和筛选条件都匹配时，**Overview** 才会计入已保存的总计。只选择在线的 Worker 即可排除已保存的总计。
- **标签页无法打开：**\ 至少有一台机器在线，才能打开新的 **Usage** 标签页。
