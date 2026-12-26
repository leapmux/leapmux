---
title: "LeapMux 的工作原理"
description: "了解 LeapMux 的三个组成部分、文档中使用的几个术语（Hub、Worker、Frontend、工作空间、tile、标签页和 checkout），以及数据的存储位置。"
type: docs
weight: 4
source_blob: b312247284aacc4755245e3857f878c6bb6e7236
---

本页介绍 LeapMux 的各个组成部分，以及文档其余部分使用的术语。您无需先了解这些内容即可开始使用：在单台电脑上，LeapMux 会自动运行所有组成部分。

## 三个组成部分 {#the-three-parts}

无论采用哪种部署方式，LeapMux 都由以下三个部分组成：

- **Frontend：**\ 您看到的应用。它可以是 LeapMux Desktop，也可以是网页浏览器中的页面。
- **Worker：**\ 运行智能体和终端的程序，在存放代码的电脑上运行。一套部署可以有多个 Worker，每台电脑一个。
- **Hub：**\ 位于两者之间的服务器，负责处理登录、保存工作空间和布局，并在 Frontend 与 Worker 之间传递消息。

```mermaid
flowchart LR
  FE["Frontend（桌面应用或浏览器）"]
  Hub["Hub（登录、布局、中继）"]
  W1["笔记本电脑上的 Worker（智能体、终端、文件）"]
  W2["服务器上的 Worker（智能体、终端、文件）"]

  FE <--> Hub
  Hub <--> W1
  Hub <--> W2
```

各个部分在哪里运行，取决于部署方式：

- **Solo 模式：**\ Hub 和一个 Worker 在同一台电脑上一起运行。在 LeapMux Desktop 中选择 **Solo** 或运行 `leapmux up` 时，采用的就是这种模式。该模式只有一个账户，供一个人使用。
- **Distributed 模式：**\ Hub 在服务器上运行，每台存放代码的电脑各自运行一个 Worker。多人可以共用一个 Hub。

Solo 模式也支持添加更多电脑。如需判断哪种方式适合您，请参阅[选择部署方式](/docs/getting-started/choose-a-setup/)。

## 窗口的组成 {#what-you-see-in-the-window}

窗口分为三栏：

- **左侧边栏：**\ 包含 **Workspaces**、**Archived**、**Workers** 和 **Usage** 分区。
- **中间：**\ 显示一个工作空间的标签页，这些标签页排列在各个 tile 中。
- **右侧边栏：**\ 包含当前标签页的 **Files**、**Artifacts**、**Goals & To-dos** 和 **Background tasks** 分区。

以下四个术语说明工作的组织方式：

| 术语 | 含义 | 何时结束 |
| --- | --- | --- |
| 工作空间（workspace） | 一项工作的容器，有自己的标签页和布局。其中的标签页可以使用任意机器上的任意文件夹。 | 归档或删除工作空间时 |
| Tile | 中间区域的一部分，有自己的标签栏。拆分 tile 后，可以同时查看多个标签页。 | 关闭 tile 时。其中的标签页可以移到另一个 tile。 |
| 标签页 | 一个智能体、终端、浏览器页面、文件、图片或 artifact。用量仪表板和 artifact 列表也是标签页。 | 关闭标签页时 |
| Checkout | 存放仓库工作副本的文件夹，可以是您自己的文件夹，也可以是 git worktree。每个智能体在一个 checkout 中工作。 | 删除文件夹时。关闭标签页后，文件夹仍会保留，除非您选择删除 worktree。 |

还有两个术语表示窗口中的特定部分。**启动器**（launcher）是用于打开标签页的表单。**composer** 是聊天下方的消息输入框。

每个智能体、终端和文件都属于一个 Worker，即您在打开标签页时选择的 Worker。只有当该 Worker 正在运行且已连接时，它们才可用。

每个工作空间都属于一个账户。同一 Hub 上的其他用户无法打开它，也没有任何设置可以将其共享。

## 数据的存储位置 {#where-your-data-lives}

- **Worker 上：**\ 仓库、与智能体的对话、终端输出和 artifact。每个 Worker 还保存您所有工作空间的标题，以及智能体的[共享记忆](/docs/workspace/shared-memory/)。
- **Hub 上：**\ 账户、布局和偏好设置
- **浏览器或桌面应用中：**\ 您查看过的消息的副本，以及工作空间最近的标题，用于加快打开速度

在单台电脑上使用 LeapMux 时，上述所有数据都保留在这台电脑上。[加密与数据](/docs/security/encryption-and-data/)列出了所有文件，以及 LeapMux 保护这些文件的方式。

## 加密保护的内容 {#what-encryption-protects}

Frontend 与 Worker 会加密相互发送的所有内容。Hub 转发的是加密后的消息，因此，如果它只是观察这些消息，就无法读取您的聊天、终端或文件，也无法读取它在各个 Worker 之间传递的工作空间标题和共享记忆。但它仍能看到名称和时间，例如您的用户名和每条消息的时间。Hub 还负责验证您的身份，因此，如果攻击者控制了 Hub，加密就无法保护您。具体限制请参阅[信任模型](/docs/security/trust-model/)。

## 重启后保留的内容 {#what-survives-a-restart}

LeapMux 重启后，工作空间、标签页和对话都会恢复，发送新消息即可继续工作。LeapMux 不会重新执行因重启而中断的轮次。终端会显示最后的屏幕内容，但其中的程序已经结束。在终端中按 Enter 键，即可启动新的 shell。其他所有情况（例如睡眠和注销），请参阅[哪些会停止，哪些继续运行](/docs/machines/keep-agents-running/)。

## 后续步骤 {#next-steps}

- [选择部署方式](/docs/getting-started/choose-a-setup/)：决定在哪里运行 Hub 和 Worker。
- [启动智能体](/docs/agents/start-an-agent/)：了解新建智能体表单中的每个选项。
- [Worktree 与分支](/docs/workspace/worktrees-and-branches/)：为每个智能体提供单独的 checkout，并推送其工作成果。
- [术语表](/docs/reference/glossary/)：查找其他术语。
