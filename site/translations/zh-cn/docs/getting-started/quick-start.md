---
title: "快速入门"
description: "大约 5 分钟即可安装好 LeapMux，并让两个编程智能体在各自的 git worktree 中并排运行。然后审查更改并完成工作。"
type: docs
weight: 2
source_blob: ee060b110235651559c14daf158847e0725ef13b
---

大约 5 分钟，您就可以安装好 LeapMux，并在同一个仓库中并排运行两个编程智能体。随后，您可以审查一项更改并完成工作。每个智能体都在自己的文件夹和分支中工作，因此两个智能体不会覆盖彼此的文件。

## 开始之前 {#before-you-begin}

您需要：

- **支持的电脑：**\ 搭载 Apple 芯片的 Mac、Windows PC（x64）或 Linux 电脑（x64 或 ARM64）
- **能在终端中正常使用的编程智能体：**\ 打开一个新的终端窗口，运行智能体的命令，例如 `claude --version` 或 `codex --version`。请在那里登录智能体，因为 LeapMux 会使用该登录信息和您的订阅。在 Windows 上，请使用 PowerShell 进行此项检查。LeapMux 找不到仅安装在 WSL 中的智能体。请参阅[支持的智能体](/agents/)。
- **Git 仓库：**\ 仓库位于这台电脑上，并且至少有一个提交。

## 运行两个智能体 {#run-two-agents}

{{% steps %}}

### 安装并打开 LeapMux {#install-and-open-leapmux}

按照与您的操作系统对应的标签页操作。如需使用网页浏览器代替桌面应用，请按照最后一个标签页操作。

LeapMux Desktop 打开时会显示启动界面。在启动界面上，保持选中 **Solo**。Solo 会在这台电脑上运行所有组成部分，并且不需要账户。

{{< screenshot src="launcher-view" alt="LeapMux 的第一个界面，包含 Solo 和 Distributed 卡片以及 Connect 按钮。Solo 处于选中状态。" caption="LeapMux Desktop 的启动界面" >}}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [下载适用于 macOS 的 LeapMux](/download/#macos)，打开 `.dmg` 文件，然后将 **LeapMux Desktop** 拖到“应用程序”（Applications）文件夹。如果使用 Homebrew，请改为运行以下命令：

   {{< install-command kind="homebrew-desktop" >}}

2. 打开 **LeapMux Desktop**。首次打开时，启动界面还会显示 **Full Disk Access required** 卡片。LeapMux 需要此权限才能读取主目录中的文件夹。
3. 点击 **Open System Settings**，然后在列表中开启 **LeapMux Desktop**。LeapMux 随后会自动重新启动。
4. 点击 **Connect**。
{{< /tab >}}

{{< tab name="Windows" >}}
1. [下载适用于 Windows 的 LeapMux](/download/#windows)，然后运行 `.msi` 文件。它不需要管理员权限。
2. 安装程序没有代码签名。如果 Windows 发出未知发布者的警告，可以先[检查该文件](/docs/getting-started/installation/#install-leapmux-desktop)。然后点击“更多信息”（More info）和“仍要运行”（Run anyway）。
3. 从“开始”菜单（Start menu）打开 **LeapMux Desktop**，然后点击 **Connect**。
{{< /tab >}}

{{< tab name="Linux" >}}
1. 在 Debian 或 Ubuntu 上，[下载 `.deb` 安装包](/download/#linux)。在其他发行版上，使用 [AppImage](/docs/getting-started/installation/#install-leapmux-desktop)。
2. 在下载文件所在的文件夹中，运行以下命令进行安装：

   ```sh
   sudo apt install ./leapmux-desktop_*.deb
   ```

3. 从桌面环境的菜单中打开 **LeapMux Desktop**，然后点击 **Connect**。
{{< /tab >}}

{{< tab name="网页浏览器" >}}
1. 在 macOS 或 Linux 上，安装 `leapmux` 命令。在 Windows 上，使用[压缩包](/download/#install-from-an-archive)。

   {{< install-command kind="install-script" >}}

2. 启动 LeapMux：

   ```sh
   leapmux up
   ```

   如果终端找不到 `leapmux`，请运行 `~/.local/bin/leapmux up`。

3. 该命令会询问 LeapMux 何时自动启动。按 Enter 键接受建议的答案：登录电脑时；在没有桌面环境的 Linux 服务器上，则是电脑启动时。
4. 看到 `Apply this configuration? [y/N]` 时，输入 `y`。如果只按 Enter 键，LeapMux 不会启动。在 Windows 上，LeapMux 还会要求输入 Windows 账户的密码。
5. 当命令输出 `Solo started.` 时，在浏览器中打开 `http://127.0.0.1:4327`。
6. 为账户 `solo` 输入两次新密码，然后点击 **Set Password**。

在服务器上，`sudo` 可能会在第 4 步中要求输入密码。在第 5 步之前，请在您自己的电脑上运行 `ssh -L 4327:127.0.0.1:4327 <user>@<server>`，并让该终端保持打开。然后在您自己的浏览器中打开该地址。
{{< /tab >}}
{{< /tabs >}}

现在您会看到标题 **Start a Workspace**，标题下方有一个表单。文档将此表单称为 launcher。

### 启动第一个智能体 {#start-the-first-agent}

在表单中，保持选中 **Agent**。消息输入框上方的一行显示智能体的工作位置。下方的一行显示您使用哪个智能体。

{{< screenshot src="quick-start-launcher" alt="标题为 Start a Workspace 的表单：已选择仓库 payments-api，分支按钮显示 Create New Worktree，分支名称为 explore，消息输入框中是发给智能体的消息" caption="点击 **Send** 之前的表单" >}}

1. 点击消息输入框上方的文件夹按钮。该按钮显示您的主目录的名称。
2. 点击主目录将其打开，然后继续进入您的仓库。也可以在列表上方的输入框中输入路径。然后点击 **Use Folder**。此时会出现一个分支按钮，例如 `main · Use Current State`。
3. 点击分支按钮，然后选择 **Create New Worktree**。
4. 在 **Branch name** 中，将建议的名称替换为 `explore`。
5. 检查消息输入框下方的智能体。如需使用其他智能体或模型，点击其名称。
6. 输入以下消息，然后点击 **Send**：

   ```text
   Read this repository, and tell me in five sentences what it does. Do not change any file.
   ```

聊天随即打开，智能体开始读取文件。左侧边栏显示一个新的 workspace，其中包含您的标签页。LeapMux 会为 workspace 和智能体选择名称，例如 `Agent Gabe`。

worktree 是同一仓库的另一个文件夹，使用自己的分支。LeapMux 会在仓库旁边的 `<repository>-worktrees/explore` 中创建它。

有两处可能需要您作出回应：

- **消息输入框上方的审批请求：**\ 智能体在运行命令或更改文件之前可能会询问您。点击 **Allow** 或 **Deny**。请参阅[权限与审批](/docs/agents/permissions/)。
- **LeapMux Desktop 顶部的提示栏：**\ 它提供可在 LeapMux 之外使用的工具。点击 **Not Now**。您可以[稍后再设置这些工具](/docs/cli/developer-tools/)。

### 启动第二个智能体 {#start-the-second-agent}

1. 在聊天上方的标签栏中，点击 **New Agent**（带有星形的图标）。表单会再次打开，并选中同一个仓库。
2. 点击分支按钮，然后选择 **Create New Worktree**。
3. 在 **Branch name** 中，将建议的名称替换为 `readme-fix`。
4. 输入以下消息，然后点击 **Send**：

   ```text
   Improve one unclear sentence in the README file. Do not change any other file, and do not commit.
   ```

现在标签栏中有两个标签页。两个智能体同时工作。

### 并排显示两个智能体 {#show-both-agents-side-by-side}

1. 在标签栏的右端，点击 **Split Vertically**（带有两栏图案的图标）。右侧会打开一个新的空 tile。tile 是窗口中的一个区域，有自己的标签栏。
2. 将第二个智能体的标签页拖到新 tile 的标签栏上。

{{< screenshot src="quick-start-split" alt="包含两个 tile 的 LeapMux 窗口：左侧是描述仓库的第一个智能体，右侧是显示其 README 文件更改的第二个智能体" caption="同一个仓库中的两个智能体，各自拥有单独的 tile、文件夹和分支" >}}

窗口底部的消息输入框属于您最后点击的聊天。文档将此消息输入框称为 composer。

### 审查更改 {#review-the-change}

1. 等待第二个智能体的回答下方显示“Turn ended”（轮次已结束），然后点击它的聊天。
2. 在右侧边栏的 **Files** 下，选择 **Changed**。列表会显示与此 worktree 的最后一个提交不同的文件。
3. 点击 README 文件。它会在一个新标签页中打开并遮住聊天，该标签页显示旧文本和新文本。

如需更正，点击智能体的标签页以重新显示聊天，然后发送消息。也可以[将差异中的几行连同说明一起发送](/docs/guides/review-a-change/)。

### 完成工作 {#finish-the-work}

1. 返回第二个智能体的标签页，然后发送以下消息：

   ```text
   Commit your change with a clear message.
   ```

2. 再次显示“Turn ended”后，关闭 README 文件的标签页，然后关闭智能体的标签页。由于没有其他标签页使用此 worktree，**Close Last Tab** 对话框会打开。
3. 如果对话框显示 **Push**，点击它即可将分支推送到 `origin`。对话框会保持打开。
4. 点击以下按钮之一，然后再次点击以确认：
   - **Close Anyway** 会在磁盘上保留文件夹和分支。
   - **Delete Worktree** 会删除文件夹和分支。如果您没有推送或合并该分支，就会丢失其中的提交。
5. 关闭第一个智能体的标签页。该智能体没有更改任何内容，因此点击 **Delete Worktree** 并确认。

LeapMux 没有用于拉取请求的按钮。请先让智能体创建拉取请求，再关闭它的标签页。

### 让智能体保持运行 {#keep-the-agents-running}

只有当 LeapMux 正在运行且电脑处于唤醒状态时，智能体才能工作。

- **在 LeapMux Desktop 中：**\ 关闭窗口时，LeapMux 会退出，智能体也会停止。如需让它们继续运行，点击左上角的 **Menu** 按钮，然后打开 **Preferences → Desktop**。在 macOS 上开启 **Menu bar icon**，在 Windows 和 Linux 上开启 **Tray icon**。
- **在网页浏览器中：**\ 您可以关闭浏览器，智能体会继续运行。如果您选择在登录电脑时启动 LeapMux，那么从电脑注销时，LeapMux 会停止。

再次启动 LeapMux 后，标签页和对话都会恢复。[哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)列出了所有情况。

{{% /steps %}}

## 如果出现问题 {#if-something-goes-wrong}

- **找不到您的智能体，或者显示“No agents available”（没有可用的智能体）：**\ 检查该智能体的命令能否在新的终端窗口中运行。然后打开消息输入框下方的智能体菜单，点击列表顶部的刷新按钮。更多检查方法，请参阅[解决智能体与终端问题](/docs/troubleshooting/agents-and-terminals/)。
- **没有出现分支按钮：**\ 您选择的文件夹不是 Git 仓库的顶层文件夹。选择包含 `.git` 的文件夹。
- **在 Mac 上无法点击 Connect：**\ LeapMux 尚未获得“完全磁盘访问权限”（Full Disk Access）。重新执行 macOS 标签页的第 3 步。
- **智能体无法构建或测试您的项目：**\ 新的 worktree 只包含最后一个提交中的文件，因此没有 `node_modules` 文件夹，也没有 `.env` 文件。[准备新的 worktree](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree) 提供了一条消息，用于让智能体添加这些内容。

## 后续步骤 {#next-steps}

- [并行运行智能体](/docs/guides/parallel-agents/)：将一项较大的任务交给多个智能体。
- [审查更改并发送评论](/docs/guides/review-a-change/)：引用差异中的行并发送给智能体，然后推送结果。
- [LeapMux 的工作原理](/docs/getting-started/how-it-works/)：了解文档其余部分使用的几个术语。
- [选择部署方式](/docs/getting-started/choose-a-setup/)：添加另一台机器、手机或团队。
