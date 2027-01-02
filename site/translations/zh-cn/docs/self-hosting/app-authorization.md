---
title: "应用授权"
description: "注册向用户请求 LeapMux Hub 访问权限的程序，选择它可以请求的权限，为其担保，并在不再信任它时将其停用。"
type: docs
weight: 10
source_blob: d44b1225168391e90b76bedfef26a345caee0c56
---

本页向管理员介绍如何为 Hub 上的所有用户注册应用、限制其权限以及终止其访问。应用是指在用户允许后使用该用户账户的程序。`leapmux` 命令和 LeapMux Desktop 也采用这种方式。

- 如需为您自己的账户允许应用或断开其连接，请参阅[账户与已连接的应用](/docs/preferences/account/#connected-apps)。
- 如需编写应用，请参阅[基于 LeapMux 构建应用](/docs/guides/build-an-app/)。
- 如需让用户使用 GitHub 或公司账户登录，请参阅[登录提供方](/docs/self-hosting/sign-in-providers/)。

## 谁可以注册应用 {#who-can-register-an-app}

| 注册类型 | 谁可以创建 | 谁可以看到并允许该应用 |
| --- | --- | --- |
| 私有 | 所有用户，在 **Preferences → Apps** 中 | 仅限注册该应用的用户 |
| 面向整个 Hub | 管理员，在 **Preferences → Administration → Hub-Wide Apps** 中 | Hub 上的所有用户 |

对其他用户而言，私有应用并不存在。Hub 不会列出该应用，指向该应用的链接所显示的消息也与未知应用相同。

## 为所有用户注册应用 {#register-an-app-for-everybody}

1. 打开 **Preferences → Administration → Hub-Wide Apps**，然后点击 **Register a Hub-Wide App**。
2. 输入应用请求访问权限时向用户显示的名称。
3. 输入重定向地址，每行一个。Hub 只会将用户重定向到这些地址。具体规则请参阅 [OAuth API](/docs/reference/oauth-api/#redirect-addresses)。
4. 选择类型。**Public** 适用于由用户安装的程序。**Confidential** 适用于能够安全保管机密信息的服务器。
5. 选择应用可以请求的权限。如果一项权限包含另一项权限，表单会同时选中并锁定被包含的权限。如需移除被包含的权限，请先取消选择包含它的权限。
6. 点击 **Register**。对于 Confidential 应用，请立即复制客户端密钥，然后点击 **Done**。Hub 无法再次显示该密钥。

该应用会连同其客户端 ID 一起显示在列表中。将此 ID 提供给开发者。如需日后更改该应用，请点击其旁边的 **Edit**。

使用命令也可以完成相同的操作：

```bash
leapmux admin app register "Release board" \
  --redirect-uri https://board.example.com/callback \
  --scope "workspace:read worker:read" \
  --type confidential
```

{{< screenshot src="preferences-apps" alt="Preferences 的 Apps 类别：已连接应用的列表为空，App registrations 下有三个内置应用。每个应用都显示其徽标、客户端 ID、权限和按钮。" caption="每项注册都会显示其权限，以及是否有管理员为其担保。" >}}

## 权限 {#permissions}

权限既记录在应用注册中，也记录在每个用户的授权同意中。应用注册决定权限的上限。用户会看到应用请求的权限，并且只能全部允许或全部拒绝。

- **应用的权限绝不会超出用户本身的权限。**\ 应用只能执行允许它的用户本身能够执行的操作。
- **收紧上限会立即生效。**\ 从应用注册中移除某项权限后，所有现有凭据从下一个请求起都会失去该权限。重新添加该权限后，原先拥有它的凭据会重新获得该权限。
- **以 `admin:` 开头的权限要求双方都是管理员：**\ 注册应用的人和允许应用的人都必须是管理员。
- **有些操作，应用无论拥有什么权限都无法执行。**\ [应用永远无法执行的操作](/docs/security/authentication/#what-an-app-can-never-do)列出了这些操作。

下表列出应用请求访问权限时用户看到的说明文字，括号中为中文译文。这些权限大多通过加密通道作用于 Worker。[基于 LeapMux 构建应用](/docs/guides/build-an-app/#what-works-over-https)说明了应用可以通过普通 HTTPS 请求使用哪些权限。

| 权限 | 授权同意页面上的说明 | 包含的权限 |
| --- | --- | --- |
| `account:read` | Read your profile: your username, your email address and whether you are an administrator.（读取您的个人资料：用户名、电子邮件地址，以及您是否为管理员。） | |
| `account:write` | Change your profile and your account settings, including your password.（更改您的个人资料和账户设置，包括密码。） | `account:read` |
| `workspace:read` | Read your workspaces, your tabs and your layout.（读取您的工作空间、标签页和布局。） | `worker:read` |
| `workspace:write` | Create, rename, move and close your workspaces and tabs. Closing a tab stops its agent or terminal.（创建、重命名、移动和关闭您的工作空间和标签页。关闭标签页会停止其中的智能体或终端。） | `workspace:read` |
| `worker:read` | List your workers with their system information and their SSH machines, and connect to one.（列出您的 Worker 及其系统信息和 SSH 机器，并连接到其中一个。） | |
| `worker:admin` | Rename and deregister your workers, and manage the keys that let a machine join.（重命名和取消注册您的 Worker，并管理允许机器加入的密钥。） | `worker:read` |
| `worker:setup` | Inspect and update command-line tools, shell startup files and agent skills on your workers.（检查和更新您的 Worker 上的命令行工具、shell 启动文件和智能体技能。） | `worker:read` |
| `worker:exec` | Run arbitrary commands on your machines without opening a terminal.（无需打开终端即可在您的机器上运行任意命令。） | `worker:read` |
| `agent:read` | Read your coding-agent sessions, including every message in them.（读取您的编程智能体会话，包括其中的每条消息。） | `worker:read` |
| `agent:write` | Send prompts to your coding agents and answer their permission requests.（向您的编程智能体发送提示词，并回应其权限请求。） | `agent:read` |
| `memory:read` | Read the shared memory of your agents, including its instructions and roles.（读取您的智能体的共享记忆，包括其中的指令和角色。） | `worker:read` |
| `memory:write` | Change the shared memory of your agents, including the instructions that every agent follows on all your machines.（更改您的智能体的共享记忆，包括您所有机器上的每个智能体都会遵循的指令。） | `memory:read` |
| `automation:read` | Read your Automations, their events and their runs.（读取您的自动化、其事件及其运行。） | `worker:read` |
| `automation:write` | Create and change Automations. They start agents and run commands on your machines later, also when this app is not connected.（创建和更改自动化。它们稍后会在您的机器上启动智能体和运行命令，即使此应用未连接时也是如此。） | `automation:read`、`worker:exec` |
| `automation:fire` | Start your automations through their Doorbell endpoints.（通过 Doorbell 端点启动您的自动化。） | |
| `automation:deposit` | Send sealed events to your automations.（向您的自动化发送加密封装的事件。） | |
| `artifact:read` | Read your saved artifacts and their revision history.（读取您保存的 artifact 及其修订历史。） | `worker:read` |
| `artifact:write` | Publish, revise, link, hide, or restore your saved artifacts, and open or close artifact viewer tabs.（发布、修订、链接、隐藏或恢复您保存的 artifact，以及打开或关闭 artifact 查看器标签页。） | `artifact:read` |
| `terminal:read` | Read the output of your terminal sessions.（读取您的终端会话的输出。） | `worker:read` |
| `terminal:write` | Open and control your terminal sessions, including running arbitrary commands.（打开和控制您的终端会话，包括运行任意命令。） | `terminal:read`、`worker:exec` |
| `file:read` | Browse and read files on your machines.（浏览和读取您的机器上的文件。） | `worker:read` |
| `file:write` | Create and replace files on your machines.（在您的机器上创建和替换文件。） | `file:read` |
| `git:read` | Read the git state of your repositories: status, branches, diffs and history.（读取您的仓库的 Git 信息：状态、分支、差异和历史记录。） | `worker:read` |
| `git:write` | Commit, push, and create or delete branches in your repositories.（在您的仓库中提交、推送，以及创建或删除分支。） | `git:read` |
| `tunnel:open` | Open network connections from inside your private network to any address it can reach.（从您的专用网络内部，向该网络可以访问的任何地址建立网络连接。） | `worker:read` |
| `browser:read` | See the pages in your browser tabs, including their text, screenshots, console messages and network requests.（查看您的浏览器标签页中的页面，包括其文本、屏幕截图、控制台消息和网络请求。） | `worker:read` |
| `browser:write` | Take control of your browser tabs, open pages, click, type, upload files and run scripts in them.（控制您的浏览器标签页，在其中打开页面、点击、输入、上传文件和运行脚本。） | `browser:read` |
| `computer:read` | See your desktop screens, window and accessibility metadata, recordings, and Computer Use audit logs on opted-in Workers.（查看已启用 Computer Use 的 Worker 上的桌面画面、窗口和辅助功能元数据、录制内容以及 Computer Use 审计日志。） | `worker:read` |
| `computer:write` | Click and type, start programs, and control applications on opted-in Workers.（在已启用 Computer Use 的 Worker 上点击、输入、启动程序并控制应用程序。） | `computer:read` |
| `computer:admin` | Change Computer Use policy settings, such as mode restrictions and the stop shortcut, within your local opt-in limit.（在您的本地启用限制范围内更改 Computer Use 策略设置，例如模式限制和停止快捷键。） | `computer:write` |
| `admin:read` | Read this hub's administration: every account, setting, worker and credential.（读取此 Hub 的管理信息：所有账户、设置、Worker 和凭据。） | |
| `admin:users` | Administer every account on this hub, including resetting passwords.（管理此 Hub 上的所有账户，包括重置密码。） | `admin:read` |
| `admin:settings` | Change this hub's settings, including its security policy and its sign-in providers.（更改此 Hub 的设置，包括其安全策略和登录提供方。） | `admin:read` |
| `admin:workers` | Administer every worker on this hub.（管理此 Hub 上的所有 Worker。） | `admin:read` |
| `admin:apps` | Register, edit, vouch, retire and delete the hub's app registrations.（注册、编辑、担保、停用和删除此 Hub 的应用注册。） | `admin:read` |

`worker:exec`、`terminal:write`、`agent:write`、`automation:write`、`file:write`、`browser:write`、`computer:write`、`computer:admin` 和 `worker:setup` 允许应用以 Worker 账户的权限在机器上执行操作。`file:write` 也在其中，因为应用可以写入由您的 shell 运行的文件。`automation:write` 还可以在应用断开连接后启动智能体和运行命令。`computer:read`、`computer:write` 和 `computer:admin` 绝不会包含在默认权限集中，且必须在 Worker 机器本地显式启用。对于只运行命令的应用，请选择 `worker:exec`，因为它不提供对终端的访问权限。`memory:write` 本身不会运行任何内容，但您的智能体会遵循这类应用编写的指令。

[浏览器标签页](/docs/cli/agent-browser/)中的两项操作还需要另一项权限：上传 Worker 上的文件需要 `file:read`，使用另一个 Worker 的网络需要 `tunnel:open`。

## 为应用担保 {#vouch-for-an-app}

{{< screenshot src="oauth-consent" alt="名为 Deploy Bot 的应用的 Authorize an unverified app? 页面。页面显示红色警告、账户、应用要返回的目标地址，以及带有对勾的权限列表。按钮为 Deny 和 Allow。" caption="无人为应用担保时用户看到的页面。" >}}

每项新注册都处于未验证状态。此时，授权同意页面会显示警告，并且不显示应用的图标。如果您了解该应用由谁运营以及它的用途，请点击其旁边的 **Vouch**，或运行：

```bash
leapmux admin app verify <client-id>
```

警告会消失，应用列表会显示担保人。如需撤回担保，请点击 **Withdraw Vouch**，或运行 `leapmux admin app unverify <client-id>`。

## 允许应用请求权限提升 {#let-an-app-ask-for-elevation}

敏感操作需要[权限提升](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)，即用户在浏览器中再次验证自己的身份。默认情况下，新应用不能请求权限提升。如果受信任的应用需要此功能，请点击 **Allow Step-Up**，或运行：

```bash
leapmux admin app allow-elevation <client-id>
```

{{< callout type="warning" >}}
用户确认后，该应用可以在 {{< duration elevation-window >}}内使用其所有权限执行敏感操作。每次使用都会延长该时间，总计最长 {{< duration elevation-cap >}}。如果同时拥有 `account:write`，还可以更改密码。
{{< /callout >}}

**Refuse Step-Up** 或 `leapmux admin app deny-elevation <client-id>` 可以撤回此许可。正在生效的权限提升也会在该应用的下一个请求时终止。

## 终止应用的访问 {#end-an-app}

- **Retire** 会使该注册及其拥有的所有凭据对 Hub 上的所有用户失效。当您不再信任某个应用时，请使用此操作。它不需要权限提升，因此可以立即执行。

  ```bash
  leapmux admin app revoke <client-id>
  ```

- **Delete** 会彻底移除一项注册。此操作只能通过命令执行，并且仅适用于从未获得凭据的应用：

  ```bash
  leapmux admin app delete <client-id>
  ```

三个内置应用无法停用、删除或编辑：`leapmux` 命令、LeapMux Desktop，以及持有 `leapmux admin api-token issue` 所颁发令牌的应用。您只能更改是否允许它们请求权限提升。

## 允许应用自行注册 {#let-apps-register-themselves}

有些程序会自行向 Hub 注册（RFC 7591）。此功能处于关闭状态，因为一旦开启，任何能够访问 Hub 的人都可以创建名称看似可信的应用。如果需要此功能，请将其开启：

```bash
leapmux admin settings set open_app_registration true
```

自行注册的应用对所有用户可见。它最初处于未验证状态，不能请求 `admin:` 权限，并且在管理员允许之前不能请求权限提升。

## Solo 模式 {#solo-mode}

在 Solo 模式下，应用同样只能获得您允许的权限。但是，在同一台电脑上以您的操作系统账户运行的程序不需要任何权限。它拥有[完全访问权限](/docs/security/trust-model/#solo-mode)。

## 相关页面 {#related}

- [OAuth API](/docs/reference/oauth-api/) 规定了请求和响应的格式。
- [登录与权限提升](/docs/security/authentication/)说明了有效期，[撤销访问权限](/docs/security/end-access/)介绍如何终止访问。
- [`leapmux admin app`](/docs/reference/commands/admin/#leapmux-admin-app-register) 列出了所有标志。
