---
title: "信任模型"
description: "LeapMux Hub 能看到和不能看到的内容，为什么加密无法在 Hub 被攻陷时保护您，以及智能体、标签页和 SSH 机器可以访问的内容。"
type: docs
weight: 1
source_blob: e296ddcfcc2ba4b60bb1c0dfb629d849deed47c9
---

本页说明 Hub 能看到哪些内容、加密无法防范哪些风险，以及智能体可以访问哪些内容。Hub 是位于应用与您的机器之间的服务器。LeapMux 主页将其称为中继服务器。

要点如下：

- **仅转发消息的 Hub 无法读取您的工作内容。**\ 应用与 Worker（即运行智能体的程序）会对聊天、终端和文件进行端到端加密。
- **如果 Hub 被攻陷，加密无法保护您。**\ 您的身份由 Hub 认定。受攻击者控制的 Hub 可以在您的机器上以您的身份执行操作。
- **智能体可以执行其 Worker 的账户能够执行的一切操作。**\ worktree 只是将文件分开，并不是沙盒。

因此，请使用自己运行的 Hub，或者运营者值得您托付机器的 Hub。

```mermaid
flowchart LR
    Frontend["Frontend（浏览器或 LeapMux Desktop）"]
    Hub["Hub（账户、布局、中继）"]
    Worker["Worker（智能体、终端、文件）"]

    Frontend <-->|"HTTPS"| Hub
    Hub <-->|"HTTPS 和 WebSocket"| Worker
    Frontend -.->|"端到端加密通道，由 Hub 中继"| Worker
```

虚线表示加密通道。该通道经过 Hub，但 Hub 无法读取其内容。Hub 可以读取实线上的其余流量，例如您的登录信息和工作空间的布局。

## Hub 能看到和不能看到的内容 {#what-the-hub-can-and-cannot-see}

在下表中，“Hub”是指能够读取其内存、日志，或者能够同时读取其数据库和密钥文件的任何人。

| Hub **能**看到的内容 | Hub **不能**看到的内容 |
| --- | --- |
| 您的用户名、显示名称和电子邮件地址，以及密码的哈希 | 您与智能体的聊天：提示词、回复、工具调用及其结果 |
| 您的登录记录：时间、IP 地址，以及浏览器或应用 | 您在终端中输入的内容，以及终端的输出 |
| 您的通行密钥（公开部分）、已关联的登录提供方、已连接的应用及其权限 | 文件和差异的内容 |
| 工作空间标题或共享记忆的每项更改的 ID、版本号、时间和大小档位，以及做出更改的机器 | 工作空间和标签页的标题，以及您的仓库的名称、路径和分支 |
| 这类更改属于标题还是共享记忆 | [共享记忆](/docs/workspace/shared-memory/)的条目、指令和角色 |
| 您的布局：每个标签页的类型、位置和 Worker，以及 tile 和窗口的大小 | 浏览器标签页中的页面 |
| 文件标签页或 artifact 标签页显示的是哪种视图，例如差异 | 您的 artifact 及其标题 |
| 您的 Worker：ID、公钥、IP 地址、在线状态和上次连接的时间 | Worker 的名称、主机名和操作系统 |
| 各个位置的顺序、对该顺序的更改，以及每个位置的 Worker 和 ID | 该 ID 对应的 checkout 或文件夹。针对每个工作空间，Worker 会通过加密通道向应用提供各自独立的位置 ID。 |
| 某个工作空间是否固定了文件夹，以及该文件夹位于哪个 Worker 上 | 该文件夹的路径 |
| 您的账户偏好设置，以及您的哪个客户端处于活动状态 | 您的 token 用量和费用 |
| 客户端何时请求 Hub 关闭您其他设备上的设置提醒 | Worker 上的哪些文件需要修复 |
| Webhook 接入元数据（目标 Worker、事件 ID、时间戳和密文大小），以及哪个 Worker 持有消息监听租约 | Sealed Mailbox webhook 载荷、Web Push 通知文本，以及消息渠道的令牌、目标和允许列表 |
| 每条加密消息的时间和大小 | 任何加密消息的内容 |
| 完全看不到您的搜索查询或本地索引文件 | 您的搜索查询、搜索结果，以及 Worker 上的本地搜索索引 |

### LeapMux 如何保护工作空间标题 {#how-leapmux-protects-workspace-titles}

您的每台机器都保存所有工作空间的标题和完整的[共享记忆](/docs/workspace/shared-memory/)。Hub 不保存这两者，只负责传递更改：做出更改的机器会为您的其他机器加密该更改，只有这些机器可以解密。每台机器都收到更改后，或者在 {{< duration account-store-retention >}}后，Hub 会删除加密后的更改。如果目前已注册的机器都没有某项更改，Hub 会将其保留更长时间，因为恢复连接的机器可能仍然需要它。

如果 Hub 只是读取自己的内存、数据库和流量，这种加密就能保护标题和共享记忆。它有以下限制：

- **恶意的 Hub 可以冒用您的身份执行操作，**\ 因此可以读取、更改和删除所有这些内容。某些手段不会留下痕迹：伪造时间、伪造已删除工作空间的列表、让旧文本重新出现，以及提供不完整的副本。
- **它可以向您的机器提供伪造的密钥，**\ 并声称该密钥属于一台它们从未见过的机器，然后读取它们发送给那台机器的内容。它还能以您的名义注册自己的机器，这台机器随后会收到所有内容。应用无法提示您某个密钥是伪造的。如需检查新机器，请将该机器上 `leapmux daemon worker status` 输出的 `Key SHA-256` 行，与另一台机器上 `leapmux daemon worker cross-worker-pins list` 的输出进行比较。
- **您移除的机器**会保留已有的副本，但不会再收到后续更改。
- **每台机器都保存所有内容。**\ LeapMux 只将聊天存储在其智能体所在的机器上，只将[侧边聊天](/docs/agents/side-chats/#find-a-side-chat-again)及您选中的文本存储在回答其第一个问题的智能体所在的机器上。但是，它会将标题和共享记忆存储在您的所有机器上。即使某台机器[拒绝您的其他 Worker 发来的命令](/docs/self-hosting/managing-workers/#refuse-your-other-workers)，这一点也不会改变。

### Worker 上的本地搜索索引 {#local-search-indexes-on-a-worker}

每个 Worker 都会在自己的数据目录中维护两个本地、可随时丢弃的 SQLite 索引文件，文件权限为 `0600`：`search.db`（聊天和 artifact）和 `search-code.db`（工作空间代码）。共享记忆、审查评论草稿和自动化直接在各个 Worker 上搜索，不会将其内容写入 `search.db`。Hub 绝不会收到明文搜索查询、搜索结果或索引内容；每次搜索 RPC 都通过应用或 CLI 与各个 Worker 之间的端到端加密通道传输。

- **物理擦除：**\ 当您删除或彻底清除聊天或 artifact，或者运行 **Clear Search Data…** 时，Worker 会删除对应的索引行、清空词表、优化 FTS5 索引，并对 WAL 执行检查点操作，从而避免已删除的字节残留在 `search.db` 或 `search.db-wal` 中。
- **所有者重置：**\ 如果某个 Worker 被重新注册到另一个账户，Worker 会检测到所有者变更，删除这两个本地索引文件，并为新的所有者重新构建索引。

## 加密无法防范的风险 {#what-the-encryption-does-not-protect-you-from}

Worker 无法核实是谁打开了通道。Hub 负责处理您的登录，并将您的身份告知 Worker。因此，加密无法防范以下风险：

- **被攻陷或恶意的 Hub：**\ 它可以冒用您的名义，自行打开通往您的 Worker 的通道，然后读取文件并运行命令。它还可以向您的网页浏览器发送被篡改的代码。
- **Hub 的管理员：**\ 管理员可以重置您的密码并以您的身份登录，也可以为您的账户颁发令牌。
- **您的登录提供方：**\ 只要有人控制了您在 GitHub、Google 或其他已关联提供方的账户，就能以您的身份登录。
- **被盗的会话或凭据：**\ 任何复制了您浏览器的会话 cookie 或 `leapmux` 命令的凭据文件的人，都能以您的身份执行操作，直到您[撤销该访问权限](/docs/security/end-access/)。
- **能够访问 Worker 所在机器的人：**\ Worker 将您的对话和终端输出保存在[未加密的文件](/docs/security/encryption-and-data/#on-a-worker)中。该文件还包含您所有工作空间的标题和共享记忆。

LeapMux Desktop 和 `leapmux` 命令可以消除其中一项风险。它们运行的是您安装的代码，因此 Hub 无法向它们发送被篡改的代码。其他风险依然存在。

### Worker 的密钥能证明什么 {#what-the-key-of-a-worker-proves}

每个 Worker 都有自己的密钥。应用会在首次连接时记住该密钥。如果之后密钥不一致，LeapMux 不会连接，并会要求您检查该密钥。具体步骤请参阅[您的机器（Worker）](/docs/machines/workers/)。

该密钥的作用有限：

- **首次连接时，**\ LeapMux 没有更早的密钥可供比较。它会接受 Hub 公布的密钥，因此被攻陷的 Hub 可以向其提供错误的密钥。如需核实，请将 **Preferences → Advanced → Trusted Worker keys** 下的 SHA-256 值，与该机器上 `leapmux daemon worker status` 输出的 `Key SHA-256` 行进行比较。适用于每类机器的命令，请参阅[您的机器（Worker）](/docs/machines/workers/#when-the-key-of-a-machine-changed)。
- **在网页浏览器中，**\ 用于比较密钥的代码来自 Hub。
- **被攻陷的 Hub** 仍然可以在真正的 Worker 上以您的身份执行操作，而无需使用其他密钥。

## 智能体可以访问的内容 {#what-an-agent-can-reach}

[操作系统权限](/docs/getting-started/operating-system-permissions/)适用于运行智能体的程序。在 macOS 上，shell 或智能体可以从启动它的程序继承“完全磁盘访问权限”（Full Disk Access）。

智能体是 Worker 所在机器上的程序，以 Worker 的操作系统账户运行：

- 它可以读取和更改该账户的所有文件，包括您所选文件夹之外的文件。它何时需要先询问您，由[权限](/docs/agents/permissions/)控制。
- 它可以读取该账户的凭据：SSH 密钥、Git 令牌、Worker 的密钥文件，以及 `leapmux` 命令保存的登录信息。
- 它可以读取 Worker 的数据库。该数据库还包含您所有工作空间的标题和完整的共享记忆，其中也有您其他机器上的智能体保存的条目。
- 如果该账户可以免密码使用 `sudo`，或者属于 `docker` 组，它就可以成为 `root`。
- 在 [Solo 模式](#solo-mode)下，它还可以不登录就连接到 LeapMux 的本地套接字，从而成为管理员。

只有操作系统能够阻止这些行为。请使用单独的账户运行 Worker，或者在容器或虚拟机中运行 Worker。

云服务器的首个账户通常可以免密码使用 `sudo`。如需检查某个账户，请在该账户的 shell 中运行以下命令：

```bash
sudo -k
sudo -n true
```

第一条命令会让 `sudo` 忘记您之前输入的密码。如果第二条命令报错，则该账户不能免密码使用 `sudo`。如果第二条命令没有任何输出，则说明该账户可以免密码使用。在这种情况下，请让 Worker 使用其他账户。

在智能体标签页或终端标签页中，`leapmux` 命令无需登录。Worker 为其所有标签页持有一个凭据，即委派令牌，并将其用于这些命令。该令牌代表 Worker 的所有者执行操作：

- **可以访问：**\ 所有者的所有工作空间，以及所有者的**每一个** Worker 上的智能体、终端、文件和浏览器标签页。标签页还可以[读取另一个 Worker 上的 artifact](/docs/workspace/artifacts/#read-from-another-worker)，隐藏或恢复这些 artifact，以及更改分组的标题或摘要。
- **不能执行：**\ 管理 Hub，更改账户的密码或个人资料，注册或取消注册 Worker，设置开发者工具，以及创建、重命名、归档或删除您的普通工作空间。通过 Worker，智能体**可以**创建、重命名和删除[自动化](/docs/automations/)的工作空间。
- **不能让智能体决定自己的权限：**\ 智能体无法回应自己发出的请求，无法更改自己的权限，也无法向自己发送由其提供方执行的斜杠命令。它打开的终端或智能体，以及它创建或更改的自动化，无论位于哪个 Worker 上，也都无法代它执行这些操作。但是，智能体可以替其他所有智能体做决定，只有直接打开它或通过其他智能体间接打开它的智能体除外：对于由它打开的智能体，以及由您自己打开的智能体，它都可以回应其发出的请求，并更改其权限。
- **允许智能体立即更改角色、指令、记忆设置和启动默认值，并提供更改后审查与还原功能：**\ LeapMux 不会自动批准这些命令，因此处于 **Smart** 模式的智能体仍会先请求 shell 权限；具有 **Bypass permissions** 的智能体会立即应用更改。每项更改都会在[需要您处理的标签页](/docs/workspace/attention/)中显示审查卡片（即使在共享记忆已关闭时也是如此），其中包含累计差异、在 {{< duration account-store-retention >}}内可恢复的早期版本，以及一键 **Restore**（包括还原随角色一并删除的条目）。智能体无法关闭或延后审查卡片。
- **允许智能体立即创建或更改自动化：**\ 智能体可以创建、编辑、暂停或删除您 Worker 上的任何自动化（包括您自己创建的自动化），也可以为自动化设置检查命令或 **Bypass permissions**。检查命令会使用您的操作系统账户运行且不显示审批请求，即使是由智能体创建的也是如此；调用 `gh` 的检查会使用该机器上您常规的 `gh` 登录状态。此类更改在您审查之前即会生效。[需要您处理的标签页](/docs/workspace/attention/)会显示每个 **New Automation**、**Changed Automation** 和 **Deleted Automation** 及其早期版本，方便您查看智能体做了什么，并还原早期版本。
- **定期整理记忆的自动化**有权运行 `leapmux memory check` 和 `leapmux memory tidy-next`，并可查看该 Worker 上所有仓库的条目。智能体也可以创建此类自动化。来自其他智能体的消息可以送达正在工作的整理运行，而该运行拥有这些权限。
- **允许智能体打开权限比自己更大的其他智能体，**\ 例如使用 **Bypass permissions** 的智能体。`leapmux` 命令的审批请求是您拒绝此操作的唯一机会，因此，不要选择会让所有 `leapmux` 命令都无需审批即可运行的权限。使用共享记忆时不需要这样的权限：共享记忆开启时，LeapMux 会自行允许简单的 `leapmux memory` 命令，例如 `leapmux memory list`。如果命令包含管道、变量、标志 `--file` 或第二条命令，仍会向您显示审批请求。对于 Windows 机器上的智能体，则会向您显示每个审批请求。
- **失效时间：**\ Worker 上的最后一个智能体或终端关闭时，或者距 Worker 上次为其续期满 {{< duration access-token >}}时。取消注册该 Worker 后，该令牌无法访问任何其他 Worker，也没有人能够为其续期。

这些限制可以防止意外操作，但无法阻止恶意程序，因为恶意程序可以使用您保存在该机器上的登录信息，也可以在您打开的终端中输入内容。因此，不要在同时用于运行智能体的操作系统账户下，使用 `admin:` 权限运行 `leapmux auth login`。

如果不希望您的其他 Worker 上的智能体访问某台机器，请在该机器上[关闭它们的访问权限](/docs/self-hosting/managing-workers/#refuse-your-other-workers)。

如果两个项目必须相互隔离，请为每个项目分配单独的 LeapMux 账户，并在单独的操作系统账户下运行单独的 Worker。仅使用同一账户的两个 Worker 是不够的，因为每个 Worker 都保存两个项目的标题和共享记忆。

## Solo 模式 {#solo-mode}

在 Solo 模式下，Hub 和一个 Worker 在您的电脑上运行，所有内容都归名为 `solo` 的账户所有。

- **由您的操作系统账户运行的程序无需登录。**\ 这些程序通过本地套接字连接，LeapMux 会检查对方是否以同一账户运行。其中每个程序都拥有 LeapMux 的全部管理员权限。
- **任何人都无法通过网络访问 LeapMux Desktop，**\ 除非您在 **Preferences → Administration → Network Access** 下添加了地址。`leapmux up` 监听 `127.0.0.1:4327`，只有同一台电脑上的程序才能访问该地址。
- **网页浏览器始终需要密码。**\ 在同一台电脑上也是如此。

{{< callout type="warning" >}}
在为 `solo` 账户设置密码之前，任何能够访问该端口的人都可以设定密码，从而完全控制您的 LeapMux。请先设置密码，再添加其他电脑可以访问的地址。

您打开的网页无法利用这一点：在为该账户设置密码之前，LeapMux 只响应发往 `localhost`、IP 地址以及您所配置地址的请求。
{{< /callout >}}

如果他人抢先设置了密码，请在运行 LeapMux 的电脑上更换密码。此操作会使所有浏览器退出登录。在 LeapMux Desktop 中，打开 **Preferences → Account**，然后点击 **Change Password**。如果使用 `leapmux up`，请运行 [`leapmux recover reset-password solo`](/docs/self-hosting/recover/#reset-a-password)。

在 `hub` 和 `dev` 模式下，本地套接字不提供此类访问权限，所有人都需要登录。

## 通过 SSH 连接的机器 {#machines-over-ssh}

当您[通过 SSH 添加机器](/docs/machines/ssh-hosts/)时，您自己的一个 Worker 会运行 `ssh` 程序，并在另一台机器上启动 LeapMux。该 Worker 就是网关。Hub 从不运行 `ssh`，也从不接收您的 SSH 机器列表、密钥或 SSH 配置。

LeapMux 会检查两种身份，两者不能相互替代：

- **SSH 主机密钥**证明网关连接的是正确的机器。OpenSSH 会根据 `known_hosts` 检查该密钥。LeapMux 会先向您显示新密钥，并拒绝已更改的密钥。网关账户的 SSH 配置可以关闭这项检查。请参阅[主机密钥](/docs/machines/ssh-options/#host-keys)。
- **Worker 的密钥**证明您的应用通过 Hub 连接的是正确的 Worker。

网关会增加一项风险。被攻陷的 Hub 能以您的身份执行操作，因此也可以要求您的网关使用网关账户的 SSH 密钥连接其他机器。LeapMux 本身不接受任何会运行命令的 SSH 选项，并且除非您启用转发，否则不会转发您的 SSH agent。但是，OpenSSH 仍然会读取该账户的 `~/.ssh/config`，而该文件可以运行命令，例如通过 `ProxyCommand`。

如果某个 Worker 不连接任何其他机器，请使用 `--ssh-enabled=false` 关闭其网关功能。请参阅[控制 SSH 连接](/docs/self-hosting/managing-workers/#control-ssh-connections)。

## 并非由您编写的内容 {#content-that-you-did-not-write}

- **Git 仓库：**\ Git 可以运行仓库的 `.git/config` 文件所指定的程序。LeapMux 在读取仓库时，会关闭文件系统监视器和外部差异程序，但不会关闭过滤器。此外，智能体和终端运行 Git 时没有这种保护。因此，如果仓库文件夹是您不信任的人以压缩包形式发给您的，请不要打开它。普通的 `git clone` 不会复制该文件。
- **HTML artifact：**\ LeapMux 显示 HTML artifact 时不会运行其中的脚本。点击 **Run Preview** 后，脚本会在隔离环境中运行，无法访问网络、您的文件或 LeapMux。有关预览的说明，请参阅 [Artifact](/docs/workspace/artifacts/)。
- **共享记忆：**\ 如果智能体听从了陌生人编写的文本（例如 issue 或网页中的文本），它就可以将该文本保存为条目，其他智能体随后会读取该条目。高影响更改（例如 **You**、**Role** 和 **Confirmed** 条目）会在[需要您处理的标签页](/docs/workspace/attention/)中显示审查卡片。记忆的层级不会隔离您的智能体：能够运行命令的智能体也可以读取和更改其他仓库的条目。每个条目都会显示由哪个智能体编写，每项更改在 {{< duration account-store-retention >}}内都可以撤销或还原。请参阅[审查智能体的更改](/docs/workspace/shared-memory/#review-what-agents-change)。
- **仓库角色（`.leapmux/conf/roles.yaml`）：**
  - `.leapmux/conf/roles.yaml` 中的角色可以使用 **Bypass permissions** 启动智能体，即使该文件是他人编写的也是如此。LeapMux 不会要求额外确认。
  - 启动器会在您启动前显示权限，`leapmux role get` 也会输出权限。`leapmux agent open --role <role>` 只有在智能体启动后才会输出说明；通过 `leapmux workspace apply`、分叉或自动化启动时，不会输出任何说明。
  - 智能体可以写入 `.leapmux/conf/roles.yaml`，然后使用其中的角色启动另一个智能体。该命令的审批请求只会显示角色的名称，而不会显示其权限。
- **自动化：**\ 检查命令的输出和 **Run Now with Text…** 的文本在传给智能体时会标记为数据。该标记不能保护智能体免受植入不受信任文本中的指令影响，因此检查命令切勿输出陌生人的文本。请参阅[检查与条件](/docs/automations/checks/)。
- **网页与持久化 profile：**\ 浏览器标签页在 Worker 所在的机器上运行，可以访问该机器的网络。当您在其中登录时，智能体可以读取您发送的内容，包括[密码](/docs/workspace/browser/#sign-in-for-an-agent)。在您将控制权交给智能体之前，智能体无法查看或控制使用持久化 profile 的浏览器标签页；在您将标签页交还后，智能体可以访问该 profile 的页面和 cookie，直到您收回控制权或关闭该标签页。
- **外部通知集成：**\ 为设备订阅 **Web Push** 后，每个已订阅的 Worker 会直接向您浏览器厂商的推送端点发送采用 RFC 8291 加密的推送载荷，Hub 无法看到通知文本。为 Slack、Discord 或 Telegram 启用 **Messaging channel** 后，每个在线的 Worker 会通过 HTTPS REST 将其自身配置的提醒标题、摘要，以及不涉及机密信息的审批请求和问题直接发送到该外部平台，同时由单个处于活动状态的监听 Worker 接收该平台上允许列表中的用户 ID 发来的回复，并将其路由到拥有该请求的 Worker。要求提供机密信息的请求绝不包含审批按钮，只会发送链接。

## 相关页面 {#related}

- [登录与权限提升](/docs/security/authentication/)：提供每种凭据的有效期和管理员检查清单。
- [加密与数据](/docs/security/encryption-and-data/)：列出每项机密信息的存储位置。
- [密码学](/docs/security/cryptography/)：定义握手过程及其限制。
