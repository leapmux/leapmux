---
title: "运行模式"
description: "比较 leapmux 命令的四种模式 hub、worker、solo 和 dev：每种模式运行哪些部分、谁必须登录，以及具有哪些功能。"
type: docs
weight: 2
source_blob: 39f1809fd9f09db756f4a5e34b53972d253604bf
---

`leapmux` 命令有四种模式。模式决定 LeapMux 的哪些部分在机器上运行，以及谁必须登录。本页面向负责运行服务器的人员，对这些模式进行比较。

如果您只想了解如何供自己使用 LeapMux，请改为阅读[选择部署方式](/docs/getting-started/choose-a-setup/)。

## 四种模式 {#the-four-modes}

| 模式 | 运行的内容 | 用途 |
| --- | --- | --- |
| `hub` | 供用户登录的服务器，不含智能体 | 团队，或位于防火墙后的您自己的多台机器 |
| `worker` | 运行智能体和终端并连接到 Hub 的程序 | 每台存放代码的机器 |
| `solo` | 在一个程序中运行的 Hub 和 Worker，供一个人使用 | 您自己的电脑 |
| `dev` | 在一个程序中运行的 Hub 和 Worker，支持账户 | 测试，或用一个容器运行所有部分 |

使用 `leapmux daemon <mode> start` 启动某种模式，例如：

```bash
leapmux daemon hub start
```

`leapmux up` 和 `leapmux down` 是 `leapmux daemon solo start` 和 `leapmux daemon solo stop` 的简写形式。启动后，LeapMux 作为[后台服务](/docs/self-hosting/services/)运行。[在容器中](/docs/self-hosting/containers/)，变量 `LEAPMUX_MODE` 用于选择模式。

{{< callout type="warning" >}}
`hub` 或 `dev` 模式下的新 Hub 归第一个打开它的人所有。默认情况下，这两种模式还会监听机器的所有网络。请在启动 Hub 之前[创建管理员](/docs/self-hosting/recover/#create-the-first-administrator)。
{{< /callout >}}

## 网络与登录 {#network-and-sign-in}

| | `hub` | `worker` | `solo` | `dev` |
| --- | --- | --- | --- | --- |
| 监听 | `:4327`，所有网络 | 不监听 | `127.0.0.1:4327`，仅限这台电脑 | `:4327`，所有网络 |
| 在网页浏览器中登录 | 使用账户 | | 使用账户 `solo` 的密码，该密码在首次访问时设置 | 使用账户 |
| 在同一台电脑上通过本地套接字登录 | 使用账户 | | 无需登录 | 使用账户 |
| 无需重启即可添加地址 | 不支持 | | 支持，在 **Network Access** 中 | 不支持 |

只有运行 LeapMux 的操作系统账户可以使用 `solo` 的本地套接字。Solo 模式下的 LeapMux Desktop 使用此套接字，并且默认不开放任何网络端口。如需从其他设备访问 `solo` 实例，请参阅[使用手机或其他电脑](/docs/machines/phone-and-other-devices/)。

## 每种模式的功能 {#features-of-each-mode}

| | `hub` | `solo` | `dev` |
| --- | --- | --- | --- |
| 自带 Worker，无需注册 | 不支持 | 支持 | 支持 |
| 可以连接[更多 Worker](/docs/machines/outbound-worker/) | 支持 | 支持 | 支持 |
| 多个账户 | 支持 | 不支持 | 支持 |
| 新用户可以自行注册账户 | 默认关闭 | 不支持 | 默认开启 |
| [通行密钥](/docs/security/authentication/)和[登录提供方](/docs/self-hosting/sign-in-providers/) | 支持 | 不支持 | 支持 |
| 电子邮件、账户恢复和机器人防护 | 支持 | 不支持 | 支持 |
| [应用的访问权限](/docs/self-hosting/app-authorization/) | 支持 | 支持 | 支持 |
| [PostgreSQL、MySQL 和其他数据库](/docs/self-hosting/configuration/) | 支持 | 支持 | 支持 |

如果供多人使用，请使用 `hub`，并在其他机器上运行 Worker。在 `dev` 模式下，智能体与 Hub 以同一个操作系统账户运行，因此智能体可以读取 Hub 的数据库和密钥。

## 每种模式的文件 {#files-of-each-mode}

每种模式都有自己的配置文件和数据目录：

```text
~/.config/leapmux/<mode>/<mode>.yaml
~/.local/share/leapmux/<mode>/
```

- 配置文件是可选的。详情请参阅[配置](/docs/self-hosting/configuration/)。
- 在 `solo` 和 `dev` 中，数据目录包含 `hub/` 和 `worker/` 两个目录。复制或移动数据时，请将它们放在一起。
- 一个数据目录属于一种模式。无法使用 `solo` 的数据启动 `hub`，也没有任何命令可以转换这些数据。

[CLI 参考](/docs/reference/cli-reference/)列出了所有路径，包括 Windows 上的路径。

## 相关页面 {#related}

- [在自己的服务器上托管 Hub](/docs/guides/host-a-hub/)：从头到尾部署 `hub` 和两个 Worker。
- [作为服务运行](/docs/self-hosting/services/)：某种模式的启动方式、状态、日志和设置。
- [配置参考](/docs/self-hosting/configuration-reference/)：每种模式的所有选项。
- [`leapmux daemon`](/docs/reference/commands/daemon/)：每种模式的所有命令和标志。
