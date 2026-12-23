---
title: "访问另一台机器上的服务"
description: "使用 LeapMux Desktop 或 leapmux tunnel 命令，通过您自己电脑上的端口访问另一台机器上的数据库、开发服务器或 SSH。"
type: docs
weight: 7
source_blob: 124823e34a27269d61b9b7dddd6af498589a83ed
---

隧道使另一台机器的端口可以在您自己的电脑上使用。借助隧道，可以将数据库客户端、脚本或 `ssh` 连接到只有另一台机器才能访问的服务。流量经过端到端加密，通过 LeapMux 传输，因此无需在另一台机器上开放端口。

如需查看另一台机器上的网页，则无需隧道。在该机器上打开[浏览器标签页](/docs/workspace/browser/)，然后在地址栏中输入端口，例如 `5173`。

## 选择方法 {#choose-a-way}

| 目的 | 使用 |
| --- | --- |
| 通过点击操作，而不输入命令 | [LeapMux Desktop 中的 **Add Tunnel…**](#in-leapmux-desktop) |
| 在您的电脑上，从 shell 或脚本打开端口 | [`leapmux tunnel forward`](#from-a-shell) |
| 对防火墙后面的机器使用 `ssh` | [`leapmux tunnel connect`](#use-ssh-through-leapmux) |
| 为智能体提供另一台机器的端口 | [在标签页中使用相同的命令](#from-a-tab-in-leapmux) |

在网页浏览器中，菜单里没有 **Add Tunnel…**，因为网页无法在您的电脑上打开端口。此时请使用命令。

## 在 LeapMux Desktop 中 {#in-leapmux-desktop}

1. 在左侧边栏的 **Workers** 分区中，右键点击机器，然后选择 **Add Tunnel…**。
2. 保持选中 **Port forwarding**。
3. 在 **Target port** 中输入服务的端口，例如 `5432`。
4. 如果服务在该机器上运行，请保留 **Target address** 中的 `127.0.0.1`。如果服务位于该机器所在网络中的另一台电脑上，请输入那台电脑的地址。
5. 点击 **Create**。隧道会显示在机器下方，例如 `127.0.0.1:5432 → 127.0.0.1:5432`。
6. 将您的程序连接到您自己电脑上的 `127.0.0.1:5432`。

如果您的电脑已在使用该端口，请在 **Bind port** 中输入空闲的端口。**Bind address** 只接受您自己电脑的地址，因为隧道没有密码。如需向您的网络开放端口，请使用[命令](#from-a-shell)。

如需结束隧道，请右键点击它，然后选择 **Delete…**。机器菜单中的 **Delete All Desktop Tunnels…** 会结束所有隧道。退出登录或退出 LeapMux Desktop 时，隧道也会结束。

列表中可能会有并非由您添加的隧道。[浏览器标签页](/docs/workspace/browser/)中的 **Open in System Browser** 会添加一个隧道，用于显示另一台机器的 `localhost` 页面。在您删除它之前，该隧道会一直保留。

### 使用 SOCKS5 访问整个网络 {#reach-a-whole-network-with-socks5}

选择 **SOCKS5**，即可通过一个隧道访问该机器所在网络中的多个地址。LeapMux 会在 `127.0.0.1:1080` 上打开 SOCKS5 代理。在您的程序中设置该代理，例如：

```bash
curl --proxy socks5h://127.0.0.1:1080 http://intranet.example.com/
```

## 从 shell 操作 {#from-a-shell}

您的电脑上需要有 `leapmux` 命令，并且必须已登录。请参阅[使用命令行](/docs/cli/cli-guide/)。将 `db-box` 替换为您的机器的名称：

```bash
leapmux tunnel forward 5432:127.0.0.1:5432 --worker name:db-box
```

这三个部分依次是您电脑上的端口、该机器所连接的地址，以及该地址的端口。在您按下 `Ctrl+C` 之前，隧道会一直保持打开。如果将第一个端口设为 `0`，LeapMux 会选择一个空闲端口并将其输出。

对于 SSH 配置中的机器，请使用 `--ssh <host>` 代替 `--worker`。

该端口只对您电脑上的程序开放。如需向整个网络开放，请在前面加上地址，例如 `0.0.0.0:8080:127.0.0.1:3000`。隧道没有密码，因此网络中的任何人都可以使用该服务。

### 通过 LeapMux 使用 SSH {#use-ssh-through-leapmux}

`leapmux tunnel connect` 将程序直接连接到端口，而无需占用您电脑上的端口。即使您自己无法访问 `build-box`，以下命令也能让您登录该机器的 SSH 服务器：

```bash
ssh -o ProxyCommand="leapmux tunnel connect %h:%p --worker name:build-box" alice@127.0.0.1
```

此处的 `127.0.0.1` 是指该机器本身，因为连接由 `build-box` 发起。

## 从 LeapMux 的标签页操作 {#from-a-tab-in-leapmux}

标签页中的智能体或脚本可以运行相同的命令。此时，端口会在运行该标签页的机器上打开，而不是在您的电脑上打开。如需在您自己的电脑上打开端口，请在 LeapMux 之外的 shell 中运行命令。

- 只有该机器上的程序才能使用该端口。LeapMux 会拒绝 `0.0.0.0` 这样的地址。
- 如果未指定 `--worker`，隧道会通向该标签页所在的机器。
- 命令结束或标签页关闭时，隧道随之结束。

**Workers** 分区会在隧道所通向的机器下方显示该隧道。如需在此处结束隧道，请右键点击它，然后选择 **Stop…**。

## 如果出现问题 {#if-something-goes-wrong}

- **LeapMux 无法打开端口：**\ 您电脑上的另一个程序正在使用该端口。请选择其他 **Bind port**，或更改命令中的第一个数字。
- **隧道已打开，但程序没有收到响应：**\ 服务没有运行，或使用了其他地址。请在该机器上的终端中检查服务。
- **“Stopped. Worker key changed.”：**\ 点击 **Verify Worker Key**，并在接受密钥之前[检查该机器的密钥](/docs/machines/workers/#when-the-key-of-a-machine-changed)。

## 相关页面 {#related}

- [通过 SSH 添加机器](/docs/machines/ssh-hosts/)：先连接另一台机器。
- [隧道命令](/docs/reference/commands/workers-and-events/#leapmux-tunnel)：所有标志。
- [密码学](/docs/security/cryptography/)：隧道如何检查另一台机器的密钥。
