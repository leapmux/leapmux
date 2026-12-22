---
title: "SSH 选项与主机密钥"
description: "在 LeapMux 中设置 SSH 机器的用户、端口、密钥、文件夹、传输方式和程序来源，并了解 LeapMux 接受哪些 SSH 主机密钥。"
type: docs
weight: 4
source_blob: 85f4100e75dce53a9e6543657f7b7f45bc963970
---

本页说明 LeapMux [通过 SSH 连接](/docs/machines/ssh-hosts/)的机器有哪些选项，以及处理其主机密钥的规则。大多数机器不需要设置任何选项，因为 LeapMux 会读取您的 `~/.ssh/config`。

有一个 Worker 为您运行 `ssh`。本页将其称为网关。在 Solo 模式下，网关就是您自己的电脑。对于其他部署方式，请参阅[选择运行 ssh 的机器](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)。

## 高级选项 {#advanced-options}

在 **Connect SSH Host** 表单中，点击 **Advanced Options**。如需打开已保存机器的表单，请在 **Workers** 分区中，从该机器的菜单中选择 **Edit SSH Host…**。留空的字段使用 `~/.ssh/config` 中的值。

| 选项 | 作用 | 默认值 |
| --- | --- | --- |
| **User**、**Port**、**ProxyJump** | 取代 SSH 配置中的值 | |
| **Identity file** | 要使用的私钥。它必须位于 `~/.ssh` 中。 | |
| **Remote dir** | LeapMux 在该机器上存放其程序和数据的位置 | `~/.local/share/leapmux/ssh-worker` |
| **Binary source** | [LeapMux 将其程序传到机器的方式](#binary-source) | **Auto** |
| **Transport** | [机器访问 Hub 的方式](#transport) | **Auto** |
| **Auto-connect when LeapMux starts** | 每次启动 LeapMux 后连接该机器 | 关闭 |
| **Forward local SSH agent** | 允许该机器上的程序使用您的 SSH 密钥。请仅对您信任的机器使用。 | 关闭 |
| **Require non-interactive SSH only** | 从不询问密码或密码短语 | 关闭 |

## 传输方式 {#transport}

传输方式是指机器与 Hub 之间的通信路径，Hub 是 LeapMux 中负责传递消息的部分。**Auto** 始终使用 **SSH bridge**。

| | **SSH bridge** | **Direct** |
| --- | --- | --- |
| 流量的路径 | 通过 SSH 连接 | 从机器到 Hub |
| 机器必须能够访问的内容 | 无 | Hub 的 HTTP 或 HTTPS 地址 |
| 网关关闭时 | 无法访问该机器 | 仍然可以访问该机器 |
| 选择 **Disconnect SSH** 后 | 机器处于离线状态 | 机器保持在线 |

如果您使用服务器上的 Hub，该机器可以打开该 Hub 的地址，并且您希望在网关关闭时仍能访问该机器，请选择 **Direct**。

### 在 Solo 模式下使用 Direct {#direct-in-solo-mode}

在 Solo 模式下，请保留 **Auto**。此时，Hub 在您自己的电脑上运行，因此这台电脑关闭时无法访问该机器。**Direct** 无法改变这一点。

如果仍要使用 **Direct**，请先为您的电脑设置一个该机器可以打开的地址：

1. [添加一个网络地址](/docs/machines/phone-and-other-devices/)，供该机器访问。选择一个地址，而不是 **All interfaces**。
2. 如果您使用 `leapmux up`，或添加了多个地址，请打开 **Preferences → Administration → General**。将 **Public base URL** 设置为供该机器使用的地址，例如 `http://192.168.1.20:4327`。

如果不执行这些步骤，该机器将收不到地址，或收到包含 `127.0.0.1` 或 `localhost` 的地址。这样的地址只在您自己的电脑上有效，因此该机器永远不会上线。

## 二进制文件来源 {#binary-source}

LeapMux 需要在该机器上使用自己的程序。**Auto** 使用以下来源中第一个可用的来源：

1. LeapMux 之前放在该机器上的相同版本的副本
2. 该机器上已安装的相同版本的 `leapmux` 命令
3. 网关的程序（如果两台机器的系统相同）
4. 由该机器自身或网关下载的发布版本

其他选项会限制程序的来源：

| 选项 | LeapMux 使用的内容 |
| --- | --- |
| **Upload** | 之前的副本。如果没有副本，则由网关发送程序，因此该机器无需访问互联网。 |
| **Download** | 之前的副本。如果没有副本，则由该机器自行下载发布版本。 |
| **Existing** | 仅使用该机器上已安装的 `leapmux` 命令。其版本必须与网关上的 LeapMux 相同。 |

[更新](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine)后，即使您更改 **Binary source**，LeapMux 也会为该机器保留更新后的程序。如需替换它，请在 LeapMux 之外的终端中运行 `leapmux ssh update <host>`。

## 主机密钥 {#host-keys}

主机密钥用于证明服务器就是您预期的机器。网关的 SSH 配置中的 `StrictHostKeyChecking` 设置决定 LeapMux 如何处理新密钥和已更改的密钥：

| 设置 | 新密钥 | 已更改的密钥 |
| --- | --- | --- |
| `ask` 或 `yes`，以及未设置任何值时 | LeapMux 向您询问 | 拒绝 |
| `accept-new` | 接受 | 拒绝 |
| `no` 或 `off` | 接受 | 接受，但 SSH 随后会拒绝使用密码和 SSH agent 转发 |

当 LeapMux 就新密钥向您询问时，请先[比较指纹](/docs/machines/ssh-hosts/#check-the-key-of-the-machine)，然后再接受密钥。当 LeapMux 拒绝已更改的密钥时，请按照 [SSH host key changed](/docs/machines/ssh-hosts/#ssh-host-key-changed) 中的步骤操作。

## 相关页面 {#related}

- [通过 SSH 添加机器](/docs/machines/ssh-hosts/)：连接、断开连接和更新机器。
- [解决机器与网络问题](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh)：SSH 连接的错误消息。
- [信任模型](/docs/security/trust-model/#machines-over-ssh)：遭到入侵的 Hub 可以通过网关执行哪些操作。
- [SSH 命令](/docs/reference/commands/workers-and-events/#leapmux-ssh)：与这些选项对应的标志。
