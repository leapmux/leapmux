---
title: "重启 Hermes 网关"
description: "重启在 LeapMux 中运行 Hermes 标签页的后台服务：重启会停止哪些内容、在应用中的操作步骤，以及每种结果的含义。"
type: docs
weight: 8
source_blob: 8e9442eddfccd8b07054671cafc1754e910d9081
---

本页介绍如何从 LeapMux 重启 Hermes 网关，例如在需要加载更改后的配置或新版本的 Hermes 时。LeapMux 绝不会自行重启网关。

Hermes 在一个后台服务（即 Hermes 网关）中运行其所有会话。该网关既为您的 Hermes 标签页提供服务，也为 LeapMux 之外的 Hermes 聊天、机器人和作业提供服务。因此，重启的是整个网关，而不是单个标签页。关闭某个 Hermes 标签页时，LeapMux 会停止该会话的工作，而网关会继续运行。

{{< callout type="warning" >}}
重启会影响该网关所服务的所有 Hermes profile，包括 LeapMux 之外的 profile。重启可能会停止聊天、机器人和作业，相关程序可能需要重新连接。在 Linux 上，重启还可能停止由已结束的 Hermes 网关启动、但仍在运行的命令。
{{< /callout >}}

## 开始之前 {#before-you-begin}

只有同时满足以下所有条件，LeapMux 才能重启网关：

- 您在 LeapMux 中是该机器的所有者，且该机器处于在线状态。
- 网关中没有正在运行的工作。
- 网关以您用户账户下的服务形式运行：在 Linux 上为 systemd 中的 `hermes-gateway.service`，在 macOS 上为 launchd 中的 `ai.hermes.gateway`。

LeapMux 不会在 Windows 上重启网关。

## 重启网关 {#restart-the-gateway}

1. 右键点击某个 Hermes 标签页，或在侧边栏的 **Workers** 分区中打开该机器的菜单。选择 **Restart Hermes Gateway…**。
2. 选择机器。Worker 是在机器上运行智能体的程序。默认选中的 **This Worker** 只重启这台机器上的网关。**All Workers** 还包括您的其他机器，但仅限有已连接的 Hermes 标签页的机器。
3. 查看 profile 的数量和警告。打开 **View Affected Gateways**，可以查看每个 profile，也可以排除其他机器上的网关。
4. 在 60 秒内点击 **Restart Gateway**。如果超过该时间，请先点击 **Check Again**。

**Ready** 表示新的网关正在为相同的 profile 提供服务。检查您的其他 Hermes 程序，并在需要时重新连接。LeapMux 不会更改该服务的配置。

## 如果出现问题 {#if-something-goes-wrong}

对话框可能会在重启开始之前拒绝重启：

- **“Gateway is busy.”：**\ 网关中有工作正在运行。等待工作结束，然后点击 **Check Again**。
- **“A verified Hermes user service is required.”：**\ 网关没有以您用户账户下的服务形式运行，或者 Hermes 没有使用文件夹 `~/.hermes`。请改为在终端中使用 `hermes gateway` 命令重启网关。
- **“Could not match this tab to the verified service.”：**\ 该标签页没有连接到此网关。从 **Workers** 分区中该机器的菜单重新开始。
- **“Could not verify activity.”：**\ LeapMux 没有获得关于网关的有效响应。检查机器是否在线，以及网关是否正在运行。然后点击 **Check Again**。

重启后，每个网关会显示以下结果之一：

| 结果 | 处理方法 |
| --- | --- |
| **Ready** | 重启成功。 |
| **Busy** | 检查之后，网关中有工作开始运行，因此 LeapMux 没有重启网关。请稍后重试。 |
| **Skipped** | 检查之后网关发生了变化，或者检查结果已过期。请重新执行重启。 |
| **Refused** | LeapMux 没有重启该网关。结果下方的文本说明了原因。 |
| **Unconfirmed** | 由于连接已断开，或没有新的网关及时响应，LeapMux 无法确定结果。请先检查该机器，因为网关仍可能会重启。 |
| **Not attempted** | LeapMux 在出现未确认的结果后停止了操作，或者检查结果已过期。请针对该网关重新执行重启。 |

## 相关页面 {#related}

- [在 LeapMux 中使用 Hermes](/agents/hermes/)：该智能体的设置方法、权限和限制。
- [重启、恢复与分叉](/docs/agents/restart-and-fork/)：重启拥有独立程序的智能体。
- [您的机器（Worker）](/docs/machines/workers/)：在机器上重启 LeapMux 本身。
