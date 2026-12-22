---
title: "选择部署方式"
description: "确定如何运行 LeapMux：在一台电脑上使用桌面应用或 leapmux up，通过 SSH 添加更多机器，为防火墙后的机器设置 Hub，或为团队设置 Hub。"
type: docs
weight: 5
source_blob: 8de471dc3effadef51c87d437353706c2540bfec
---

本页帮助您确定如何运行 LeapMux。如果不确定，请先在一台电脑上使用 LeapMux Desktop。之后可以再添加更多机器。

| 您的情况 | 部署方式 | 需要安装的内容 | 登录 |
| --- | --- | --- | --- |
| 在一台电脑上工作 | [LeapMux Desktop](#one-computer)，选择 **Solo** | 桌面应用 | 不需要 |
| 智能体必须在没有打开应用时也能运行，或者您更喜欢使用网页浏览器 | [`leapmux up`](#one-computer) | `leapmux` 命令 | 一个密码 |
| 代码位于可以通过 SSH 访问的机器上 | 以上两种方式之一，再加上 [SSH](#more-machines) | 其他机器上只需安装编程智能体 | 不需要，或一个密码 |
| 代码位于另一台机器上，该机器没有开放的 SSH 端口，或者运行 Windows | [一个 Hub，每台机器上各一个 Worker](#more-machines) | 服务器和每台机器上的 `leapmux` 命令 | 一个账户 |
| 多人使用 LeapMux | [供团队使用的 Hub](#a-team) | 服务器和每台机器上的 `leapmux` 命令 | 每人一个账户 |

Hub 是负责处理登录和转发消息的服务器。Worker 是在一台机器上运行智能体的程序。两者的说明请参阅 [LeapMux 的工作原理](/docs/getting-started/how-it-works/)。Solo 模式会同时运行 Hub 和 Worker，因此您无需自行设置。

## 一台电脑 {#one-computer}

LeapMux Desktop 和 `leapmux up` 都使用 Solo 模式。两者显示相同的界面，区别在于运行方式：

| | LeapMux Desktop | `leapmux up` |
| --- | --- | --- |
| 显示位置 | 独立的窗口中 | 网页浏览器中 |
| 关闭窗口时 | LeapMux 退出，除非您开启了托盘图标（在 macOS 上为菜单栏图标） | LeapMux 继续运行 |
| 注销电脑时 | LeapMux 停止 | LeapMux 停止；如果使用了 `--startup=boot`，则继续运行 |
| 网络 | 不开放任何网络端口 | 监听 `127.0.0.1:4327`，仅供这台电脑访问 |
| 密码 | 无 | 首次访问时设置 |

对于您平时使用的电脑，请选择 LeapMux Desktop。对于必须在无人登录时也能运行智能体的电脑（例如家用服务器），请选择 `leapmux up`。两者的详细比较请参阅[哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)。

两者将数据保存在同一个文件夹中，因此包含相同的 workspace，并且同一时间只能运行其中一个。运行 `leapmux up` 之前，请先退出 LeapMux Desktop。如需通过桌面窗口使用 `leapmux up`，请在启动界面选择 **Distributed**，然后输入 `http://127.0.0.1:4327`。

`leapmux up` 会安装一个服务，该服务在您每次登录电脑时或在电脑启动时重新启动。如果之后只想使用 LeapMux Desktop，请先[移除此服务](/docs/machines/keep-agents-running/#keep-agents-running-with-leapmux-up)。

有关两者的安装方法，请参阅[安装 LeapMux](/docs/getting-started/installation/)。

## 多台机器 {#more-machines}

智能体在存放其代码的机器上运行。请在该机器上安装编程智能体，并在那里登录这些智能体。LeapMux 不会从您的电脑复制它们。

添加机器有两种方式：

| | [通过 SSH](/docs/machines/ssh-hosts/) | [通过出站连接](/docs/machines/outbound-worker/) |
| --- | --- | --- |
| 前提条件 | 您的电脑可以通过 SSH 访问该机器 | 该机器可以访问您的 Hub。Solo 部署也可以使用此方式，但需要先[添加网络地址](/docs/machines/phone-and-other-devices/)。 |
| LeapMux 的安装方式 | LeapMux 自动安装 | 您自行安装 `leapmux` 命令 |
| 是否需要在服务器上运行 Hub | 否 | 仅当您要在自己的电脑关闭期间使用该机器时才需要 |
| 系统 | Linux（x64、ARM64）、macOS（Apple 芯片） | Linux、macOS（Apple 芯片）、Windows |
| 该机器上开放的端口 | SSH | 无 |
| 您的电脑睡眠时 | 智能体继续运行，电脑唤醒后可以重新访问它们 | 智能体继续运行。如果 Hub 在服务器上，您可以从任何其他设备访问它们。 |

如果您已经使用 `ssh` 连接该机器，请选择 SSH。这种方式适用于 LeapMux Desktop 和 `leapmux up`。

如果该机器位于防火墙或家用路由器之后、运行 Windows，或者必须在您自己的电脑关闭期间也能访问，请选择出站连接。该机器会连接到以下 Hub 之一：

- **服务器上的 Hub：**\ 您可以随时从任何设备使用该机器。[在自己的服务器上托管 Hub](/docs/guides/host-a-hub/)介绍了完整的设置过程。
- **您自己电脑上以 Solo 模式运行的 LeapMux：**\ 该机器必须能够访问您电脑的某个网络地址，例如两者位于同一家庭网络或 VPN 中。请先[添加该地址](/docs/machines/phone-and-other-devices/)。只有当 LeapMux 在您的电脑上运行时，才能使用该机器。

LeapMux Desktop 连接到 Hub 时，还可以在您自己的电脑上运行智能体。请在 **Preferences → Desktop** 中开启 **Run local Worker on this device**。

## 手机或第二台电脑 {#a-phone-or-a-second-computer}

打开同一个 Hub 的所有设备都会显示相同的 workspace。

- **使用 Solo 部署时：**\ 设置密码，并让 LeapMux 监听一个网络地址。具体步骤和安全规则，请参阅[使用手机或其他电脑](/docs/machines/phone-and-other-devices/)。
- **使用服务器上的 Hub 时：**\ 在该设备的浏览器中打开 Hub 的地址，然后登录。

## 团队 {#a-team}

在服务器上运行一个 Hub。每个人都有一个账户，并添加自己使用的机器。LeapMux 将各个账户相互隔离：任何人都看不到他人的 workspace、智能体或终端，也没有任何方式可以共享它们。

1. 首先按照[在自己的服务器上托管 Hub](/docs/guides/host-a-hub/)操作。
2. 在其他人开始使用之前，逐项完成[生产环境检查清单](/docs/self-hosting/production-checklist/)。

新的 Hub 是空的。Solo 部署中的 workspace 不会转移到该 Hub。

如果用于测试，或者需要一个包含所有组成部分的容器，可以使用 `dev` 模式。该模式会同时运行 Hub 和 Worker，并提供账户和登录功能。请参阅[运行模式](/docs/self-hosting/run-modes/)。

## 后续步骤 {#next-steps}

- [安装 LeapMux](/docs/getting-started/installation/)：获取桌面应用或 `leapmux` 命令。
- [通过 SSH 添加机器](/docs/machines/ssh-hosts/)：在可以使用 `ssh` 访问的机器上运行智能体。
- [在自己的服务器上托管 Hub](/docs/guides/host-a-hub/)：为自己或团队运行 Hub。
