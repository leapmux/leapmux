---
title: "浏览器标签页"
description: "在智能体旁边打开实时网页，自己操作或观看智能体操作，针对页面上的元素提问，并在智能体需要时登录。"
type: docs
weight: 10
source_blob: 3309393a318b16b62bbccb1747304fd614d5d952
---

**浏览器标签页**在智能体旁边显示实时网页。您和智能体共用该页面：一方控制，另一方观看。浏览器在智能体所在的机器上运行，因此 `localhost` 指的就是那台机器。即使在远程机器上，也无需隧道即可打开智能体的开发服务器。

本页供亲自在屏幕前操作的用户阅读。智能体使用的是命令，相关说明请参阅[让智能体使用浏览器](/docs/cli/agent-browser/)。如需选择或限制机器所用的浏览器，请参阅 [Worker 上的浏览器支持](/docs/self-hosting/worker-browser/)。

## 打开页面 {#open-a-page}

1. 想查看哪个智能体的页面，就选择该智能体的标签页。新的浏览器标签页会使用相同的机器和文件夹。
2. 点击[标签栏](/docs/workspace/open-a-tab/)中的 **New Browser**（地球图标），或按 `⇧⌘B` / `Ctrl+Shift+B`。
3. 在 **URL** 中输入地址，例如 `localhost:5173`。
4. 点击 **Open**。

页面会显示在标签页中。页面上方会显示一行文字：**You control this browser. Agents wait.**

一台机器上的第一个浏览器标签页需要较长时间才能打开，因为 LeapMux 会下载约 200 MB 的浏览器。它从不使用您自己的 Chrome，因此浏览器标签页中没有您的扩展程序或登录状态。

如果不知道端口，请将 **URL** 留空。空白页会列出该机器上运行的开发服务器，以及运行每个服务器的智能体或终端。点击某个服务器即可打开。

地址可以是端口、主机或完整的 URL。如果没有 `http://` 或 `https://`，对于端口、`localhost`、私有 IP 地址和不带点的名称（例如 `devbox`），LeapMux 会使用 `http://`；对于其他所有主机，则使用 `https://`。浏览器标签页只能打开 `http://` 和 `https://` 地址以及空白页 `about:blank`，因此无法通过 `file://` 打开文件。

## 使用页面 {#use-the-page}

在您控制标签页时，页面会接收您的点击和按键，复制和粘贴使用的是您自己的剪贴板。

- **多个页面：**\ 一个浏览器标签页最多可以包含 16 个页面。打开新窗口的链接会添加一个页面。可以在 **Pages** 菜单中切换页面，该菜单会显示当前页面，例如 `p1`。
- **后退与前进：**\ 浏览器标签页获得焦点时，**Go Back** 和 **Go Forward** 会先在网页自身的历史记录中后退或前进，然后再继续进入 [LeapMux 导航历史记录](/docs/workspace/tabs/#navigate-back-and-forward)。
- **测试手机布局：**\ 打开 **Viewport Size**，然后选择 **390 × 844**。选择 **Fit to Pane** 后，页面会重新跟随 tile 的大小。
- **同时使用两个账户：**\ 每个临时浏览器标签页都有自己的 cookie。可以在每个标签页中使用不同的账户登录，或使用下文介绍的持久化 profile。
- **文件：**\ 当页面要求提供文件时，可以通过 **From this device** 或 **From Artifacts** 选择文件。一次最多可以提供 8 个文件，总大小不超过 15 MiB。
- **在手机上：**\ 点按文本框即可输入。如果键盘没有打开，请点按 **Show Keyboard**。页面不支持双指缩放。**Select Element**、**Activity** 和 **Record** 位于 **More**（`⋯`）菜单中。

## 取得控制权与交还控制权 {#take-control-and-hand-it-back}

页面上方的文字会说明由谁控制该标签页。

| 显示的文字 | 可以执行的操作 |
| --- | --- |
| **Agents control this browser** | 观看。页面会忽略您的点击和按键。 |
| **You control this browser. Agents wait.** | 使用页面。智能体无法点击、输入或打开地址。 |

{{< screenshot src="browser-tab-agent-control" alt="显示计费应用设置页面的浏览器标签页。工具栏处于禁用状态，页面上方的文字为“Agents control this browser”，旁边是用于取得控制权的按钮。" caption="智能体正在控制此标签页。在取得控制权之前，您只能观看。" >}}

由智能体打开的标签页最初由智能体控制。由您打开的标签页最初由您控制。

- **Take Control** 立即生效。它会取消智能体此刻正在执行的操作，智能体会收到错误。
- **Hand Back** 让智能体继续操作。
- **To:** 用于选择智能体。该智能体的命令默认使用此标签页，并且它会收到您选取的元素。

在您控制页面时，智能体仍然可以读取页面、截取屏幕截图和录制标签页。

## 针对元素提问 {#ask-about-an-element}

您可以直接点选页面上的某个部分，而无需用文字描述。[点选页面元素并修复](/docs/guides/fix-a-page-element/)提供了一个完整的示例。

1. 点击工具栏中的 **Select Element**（十字准星图标），或按 `⇧⌘E` / `Ctrl+Shift+E`。如果标签页由智能体控制，LeapMux 会为您取得控制权，并在您点击后交还。
2. 点击页面上的元素。在触摸屏上，点按该元素，然后点按 **Use This Element**。按 `Esc` 可以取消。
3. 在 **Element** 框中输入问题或要求，并在 **To:** 中选择智能体。
4. 点击 **Send**。智能体的标签页随即打开。智能体正在工作时，**Send** 会由另外两个按钮代替：**Queue** 会在当前轮次结束后发送该元素，**Steer** 会将其插入当前轮次。
5. 如果标签页由您控制，请在智能体需要使用页面时点击 **Hand Back**。

{{< screenshot src="browser-pick-popover" alt="所选取的 Save 按钮上方显示的 Element 框。其中有按钮的角色和名称、源文件和行号、按钮图片、说明、To 菜单，以及 Send 按钮。" caption="该框显示元素、其源代码行和图片。智能体会收到这些内容以及您的说明。" >}}

智能体还会收到页面地址、元素的样式和 HTML，以及最近的错误。只有在智能体支持图片时，它才会收到图片。

如果要就该元素提问，而不向智能体发送消息，请点击框顶部的 **Ask in Side Chat…**。该框会关闭，您的说明会成为问题。[侧边聊天](/docs/agents/side-chats/)不会收到图片。

只有页面的开发构建才能显示源代码行，某些框架还需要插件。请参阅[何时显示源代码行](/docs/guides/fix-a-page-element/#when-the-source-line-appears)。

## 为智能体登录 {#sign-in-for-an-agent}

智能体可以请您完成它无法完成的步骤，例如登录或人机验证。

{{< callout type="warning" >}}
**智能体可以读取您发送的密码。**\ LeapMux 只在部分位置隐藏密码，例如密码框中的文本。它不会隐藏请求所发送的数据，而您的登录请求通常包含密码。智能体可以读取这些数据，在您控制标签页时也不例外。交还标签页后，智能体会以您的身份使用该网站，并且可以读取您的会话。请仅使用您放心交给智能体的账户登录，例如测试账户。
{{< /callout >}}

1. LeapMux 会通知您，智能体请您接管一个浏览器标签页。打开该标签页。页面上方的文字会显示智能体的请求。
2. 在页面上登录。
3. 点击 **Hand Back**。

## 观看、录制与保存 {#watch-record-and-save}

- **Activity** 列出智能体在此标签页中执行的操作，但不会列出您自己的操作。
- **Record** 会录制标签页，直到您再次点击该按钮。如果您在录制期间调整页面大小，录制内容会保持第一个画面的尺寸，并显示黑边。打开 **Activity** 可以播放录制内容。同一台机器上的录制内容共用 500 MB 空间。空间用尽时，LeapMux 会删除旧的录制内容，并先删除智能体的录制内容。
- **Downloads** 在页面下载文件后出现。选择文件即可将其保存到您的设备。
- **More**（`⋯`）可以将页面保存为 [artifact](/docs/workspace/artifacts/)：屏幕截图、包含三种尺寸屏幕截图的报告，或诊断报告。诊断报告包含屏幕截图、控制台错误、请求和活动记录。

关闭浏览器标签页时，LeapMux 会删除其录制内容和下载的文件。artifact 会保留。

### 在单独的窗口中观看 {#watch-in-a-separate-window}

如果浏览器在您自己的 Mac 上运行，点击工具栏中的 **Open in Window** 即可在单独的窗口中查看页面。智能体控制标签页时，该窗口会忽略您的输入。如需隐藏该窗口，请点击 **Hide Window**。请勿直接关闭该窗口，否则页面会重新加载。Linux 和 Windows 不提供此窗口。

## 在自己的浏览器中打开页面 {#open-the-page-in-your-own-browser}

在 LeapMux Desktop 中，选择 **More**（`⋯`）→ **Open in System Browser**。Web 应用中没有此选项。

对于远程机器的 `localhost` 页面，LeapMux Desktop 会先打开一条[隧道](/docs/machines/tunnels/)。该隧道会一直保持打开，直到您将其删除。如果页面的端口在您的电脑上已被占用，隧道会使用另一个端口，LeapMux 会告知您具体的端口。此时，要求使用原端口的登录可能会失败。

## 使用另一台机器的网络 {#use-the-network-of-another-machine}

页面通常使用浏览器所在机器的网络。可以在启动器中将两者分开：

- **Run the browser on** 是运行浏览器的机器。
- **Reach the network of** 是为页面提供网络的机器。`localhost` 指的就是那台机器。

例如，可以在笔记本电脑上运行浏览器，并访问某台无法运行浏览器的构建服务器的网络。如果以后要更改网络，请打开新的标签页。

## 使用 profile 保留登录状态 {#keep-sign-ins-with-a-profile}

默认情况下，浏览器标签页以空的 profile 启动，并在浏览器停止时清除登录状态。如需在浏览器空闲停止和机器重启后保留 cookie 和本地存储，请选择**持久化 profile**：

1. 点击 **New Browser**（`⇧⌘B` / `Ctrl+Shift+B`）打开浏览器启动器。
2. 在 **Browser profile** 下选择一个现有的 profile，或点击 **Manage Profiles…** 在该 Worker 上创建、重命名或删除 profile。
3. 点击 **Open**。

{{< screenshot src="browser-profiles" alt="Manage Browser Profiles 对话框，显示持久化 profile、空闲状态以及 Rename 和 Delete 按钮" caption="在该 Worker 上创建、重命名或删除持久化浏览器 profile。" >}}

- **同一时间仅限一个标签页：**\ 每个 profile 同一时间只能供所属 Worker 上的一个浏览器标签页使用。只有在没有其他标签页使用该 profile 时才能打开它。
- **存储在 Worker 上：**\ LeapMux 将 profile 目录保留在所属的 Worker 上。停止浏览器或重启 Worker 都不会删除该 profile。
- **通过删除清除数据：**\ 在 **Manage Profiles…** 中点击 **Delete**（或运行 `leapmux browser profile delete`）即可移除该 profile 及其保存的浏览器数据。当有标签页正在使用某个 profile 时，无法将其删除。
- **浏览器工具栏：**\ 使用持久化 profile 的标签页会在浏览器工具栏的地址栏旁显示 profile 名称。

## 浏览器停止的情况 {#when-the-browser-stops}

在您使用其他标签页、其他工作空间或其他设备时，页面会继续运行。它会在以下情况下停止：

- **该机器上的所有浏览器标签页均已连续 15 分钟未使用。**\ 标签页显示在屏幕上、正在录制、其单独的窗口处于打开状态，或者智能体正在其中运行命令时，都视为正在使用。
- **您归档了该工作空间。**
- **LeapMux 在该机器上重新启动。**

再次打开标签页，或者点击其中的 **Start Again** 时，LeapMux 会加载当前页面的最后一个地址。对于临时标签页，其中的其他页面、登录状态和未保存的文本都会丢失。对于使用持久化 profile 的标签页，浏览器重新启动后，其 cookie 和本地存储会恢复。

## 如果出现问题 {#if-something-goes-wrong}

- **“This Worker cannot run a browser”（此 Worker 无法运行浏览器）：**\ 标签页会显示原因。如果一条命令即可解决问题，标签页也会显示该命令。点击 **Run in Terminal** 即可在该 Worker 上运行命令，也可以点击 **Copy** 复制命令后自行运行。终端会在标签页旁的浮动窗口中打开，命令完成后，标签页会自动重新检查。在手机上，终端会在同一 tile 中打开，返回该标签页时会重新检查。请参阅 [Worker 上的浏览器支持](/docs/self-hosting/worker-browser/)。
- **页面画面不再变化：**\ 选择 **More**（`⋯`）→ **Reload Session**，将标签页重新连接到浏览器。
- **页面崩溃：**\ LeapMux 会重新打开页面。如果页面在加载完成之前再次崩溃，请通过 **Pages** → **New Page** 打开新页面。
- **“at most 16 browser tabs run at once on this Worker”（此 Worker 最多同时运行 16 个浏览器标签页）：**\ 关闭不需要的浏览器标签页。浏览器已停止的标签页也会计入数量，直到您将其关闭。
- **地址栏和按钮处于禁用状态：**\ 标签页由智能体控制。点击 **Take Control**。如果工作空间已归档，请先取消归档该工作空间。

## 相关页面 {#related}

- [让智能体使用浏览器](/docs/cli/agent-browser/)：相关命令，以及智能体可以读取的内容。
- [点选页面元素并修复](/docs/guides/fix-a-page-element/)：一个从头到尾的示例。
- [Artifact](/docs/workspace/artifacts/)：保留、比较和引用屏幕截图。
