---
title: "使用手机或其他电脑"
description: "通过家庭网络或私有 VPN，从手机、平板电脑或另一台电脑打开在您的电脑上运行的 LeapMux。"
type: docs
weight: 6
source_blob: 9352ad9186fb7ea578a2d6d05a33d5ada2138726
---

从手机、平板电脑或另一台电脑打开在您的电脑上运行的 LeapMux。您会看到相同的工作空间，也可以从那里回答智能体。

以下步骤适用于您自己电脑上的 LeapMux，即 Solo 模式下的 LeapMux Desktop 或 `leapmux up`。如果您已经在使用服务器上的 Hub，请在另一台设备的浏览器中打开该 Hub 的地址并登录。

如果 `leapmux up` 在服务器上运行，则无需添加地址，即可从您自己的电脑打开它。在您自己的电脑上运行 `ssh -L 4327:127.0.0.1:4327 <user>@<server>`，然后在这台电脑上打开 `http://127.0.0.1:4327`。

{{< video-clip src="phone-agent" alt="手机浏览器中的 LeapMux 动画演示：智能体询问应使用哪种抖动策略，用户点按两次作出回答，随后智能体编辑代码、构建模块，并在回答结尾附上退避过程的示意图" caption="在手机上回答智能体的问题，并跟踪其工作进展。" >}}

## 开始之前 {#before-you-start}

- LeapMux 在您的电脑上持续运行，并且电脑处于唤醒状态。请参阅[哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)。
- 两台设备位于同一网络中。可以是您的家庭网络，也可以是 Tailscale 或 WireGuard 等私有 VPN。使用 VPN 时，另一台设备可以位于任何地方。

{{< callout type="warning" >}}
通过该地址登录的任何人都可以在您的电脑上运行命令。该地址使用明文 HTTP，登录时不会加密您的密码。请仅在您信任的网络中这样做。在其他任何网络中，请使用私有 VPN 或 [HTTPS](#use-https)。
{{< /callout >}}

## 让其他设备可以访问 LeapMux {#make-leapmux-reachable}

在运行 LeapMux 的电脑上执行以下步骤。

1. 打开 **Preferences → Administration → Network Access**。在网页浏览器中，如果看到 **Unlock Administration…**，请先点击它，然后输入您的密码。
2. 在 **Additional addresses** 下，点击 **+ Add Address**。
3. 在新的一行中，打开 **All interfaces** 菜单，然后选择您电脑的一个地址：
   - 对于家庭网络，选择 Wi-Fi 或以太网的地址，例如 `192.168.1.20`。
   - 对于 VPN，选择 VPN 的地址，例如 Tailscale 的 `100.101.102.103`。此时，只有 VPN 中的设备才能访问 LeapMux。
4. 保留端口 `4327`。
5. 如果面板显示 **Sign-in password for the “solo” account**，请输入两次新密码。
6. 点击 **Apply**。该地址随后会出现在 **TCP listeners** 下。

选择 **All interfaces** 后，电脑加入的每个网络都可以访问 LeapMux。在您会携带到其他地方的笔记本电脑上，请勿选择该项。

所有网页浏览器都会要求输入该密码，包括这台电脑上的浏览器。只有 LeapMux Desktop 的窗口不会要求输入。

## 在另一台设备上打开 LeapMux {#open-leapmux-on-the-other-device}

1. 打开手机上的浏览器，然后输入完整地址，例如 `http://192.168.1.20:4327`。`http://` 也要一并输入，因为许多浏览器会先尝试 HTTPS。
2. 使用用户名 `solo` 和您的密码登录。

您会看到自己的工作空间。新的标签页、消息或布局更改会立即出现在两台设备上。

在另一台电脑上，可以在网页浏览器中使用相同的地址。也可以使用 LeapMux Desktop：在启动界面上，选择 **Distributed**，在 **Hub URL** 中输入地址，然后点击 **Connect**。接着在浏览器中登录。

## 手机上的不同之处 {#what-is-different-on-a-phone}

当窗口宽度小于 768 像素时，LeapMux 使用手机布局。大多数平板电脑会显示常规布局。

- **一次显示一个 tile：**\ 拆分、网格和浮动窗口会保留在电脑上。点按顶部当前标签页的名称，可以选择同一 tile 中的另一个标签页。
- **侧边栏：**\ 向右滑动可以打开工作空间列表，其他 tile 的标签页也在其中。向左滑动可以打开文件列表。顶部的按钮作用相同。
- **菜单：**\ 长按标签页或行，可以打开其菜单。
- **终端按键：**\ 屏幕键盘在终端中处于打开状态时，键盘上方的按键栏会提供 `Esc`、`Tab`、`^C`、仅对下一个按键生效的 `Ctrl` 和 `Alt`、方向键，以及常用的 shell 符号（`|`、`/`、`-`、`~`）。点按终端时，键盘会保持打开。如需关闭键盘，请点按位于按键栏右端的 **Hide Keyboard**。
- **通知：**\ LeapMux 不发送推送通知。请打开页面，查看哪些智能体正在等待您。

## 使用 HTTPS {#use-https}

私有 VPN 已经加密了连接，因此在其中无需使用 HTTPS。

如需使用 HTTPS 地址，请在 LeapMux 前面部署 Web 服务器。请参阅[反向代理](/docs/self-hosting/reverse-proxy/)。如果希望从任何地方访问 LeapMux，或与其他人共用，请在服务器上[托管 Hub](/docs/guides/host-a-hub/)。

## 关闭网络访问 {#stop-the-access}

再次打开 **Preferences → Administration → Network Access**。点击地址旁边的 **×**，然后点击 **Apply**。

## 如果出现问题 {#if-something-goes-wrong}

- **手机无法打开页面：**\ 请确认电脑处于唤醒状态、两台设备位于同一网络中，并且地址以 `http://` 开头。电脑上的防火墙必须允许到端口 `4327` 的传入连接。
- **地址显示“bind failed”：**\ 电脑不再使用该地址。路由器可能随时为电脑分配新地址。请移除该行，然后添加当前地址。在路由器设置中指定固定地址，可以避免这一问题。
- **页面显示“Set a Password to Continue”：**\ `solo` 账户尚未设置密码。请立即设置，因为第一个打开该页面的人就可以设置密码。
- **无法复制：**\ 在不使用 HTTPS 的页面上，某些浏览器不允许访问剪贴板。

## 相关页面 {#related}

- [哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)：在您离开期间让智能体继续运行。
- [权限与审批](/docs/agents/permissions/)：回答智能体的问题。
- [信任模型](/docs/security/trust-model/)：谁无需输入密码即可控制 LeapMux。
