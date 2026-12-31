---
title: "登录与权限提升"
description: "谁可以登录 LeapMux Hub、Hub 为什么会再次要求输入密码、哪些凭据能以您的身份执行操作，以及每种凭据的有效期。"
type: docs
weight: 2
source_blob: 15b66a04c1edbcd1b31623d9c00368a50625f69c
---

本页回答三个问题：谁可以登录，LeapMux 为什么有时会再次要求输入密码，以及哪些凭据能以您的身份执行操作、有效期多长。

设备被盗了？请参阅[撤销访问权限](/docs/security/end-access/)。

## 谁可以登录 {#who-can-sign-in}

| LeapMux 的运行方式 | 谁有访问权限 |
| --- | --- |
| Solo 模式 | 只有一个名为 `solo` 的账户。由您的操作系统账户运行的程序无需登录。网页浏览器需要密码。请参阅 [Solo 模式](/docs/security/trust-model/#solo-mode)。 |
| 供多人使用的 Hub | 所有拥有账户的人。 |

在新的 Hub 上，第一位访问者会创建第一个账户，该账户就是管理员。因此，请在其他人能够访问 Hub 之前[创建管理员](/docs/self-hosting/recover/#create-the-first-administrator)。此后，账户注册会关闭。管理员可以[逐个创建账户](/docs/self-hosting/admin-cli/#create-an-account)，也可以向所有人开放账户注册。

可以使用以下任意一种方式登录：

- **密码：**\ 8 到 128 个可打印的 ASCII 字符。
- **通行密钥：**\ 可在网页浏览器中使用，且必须通过 `public_url` 中的地址访问。该地址需要域名和 HTTPS。未设置 `public_url` 的 Hub 只在 `http://localhost` 上接受通行密钥。通行密钥在 LeapMux Desktop 和 Solo 模式中不可用。
- **登录提供方：**\ 例如 GitHub 或您的公司账户。由管理员[添加登录提供方](/docs/self-hosting/sign-in-providers/)。

如果 Hub 能够发送电子邮件，新用户必须先验证电子邮件地址，账户才能使用。管理员不受此限制。

登录状态连续 7 天未使用就会失效。可以通过 `session_duration_seconds` 设置更改这一时长。

## LeapMux 为什么会再次要求输入密码 {#why-leapmux-asks-for-your-password-again}

即使您已经登录，LeapMux 也会在执行敏感操作之前要求您再次验证身份。这就是**权限提升**。它限制了他人利用您打开的浏览器或会话 cookie 的副本所能执行的操作。如果未通过验证，对方无法更改您的密码，也无法管理 Hub，但仍然可以使用您的智能体、终端和文件。

一次身份验证的有效期为 **{{< duration elevation-window >}}**。每次敏感操作都会延长有效期，但最长不会超过验证后的 {{< duration elevation-cap >}}。使用密码或通行密钥登录也算作一次身份验证，有效期为 {{< duration fresh-authentication-window >}}。

{{< screenshot src="preferences-admin" alt="Preferences 中 Administration 下的 Network Access 页面。顶部的通知说明会话在指定时间之前处于已验证状态，并带有 End Now 按钮。" caption="离开共用的电脑时，请点击 End Now。" >}}

### 需要权限提升的操作 {#what-needs-elevation}

- 更改或设置密码、更改电子邮件地址，以及取消关联登录提供方
- 添加、重命名和移除通行密钥
- 允许应用使用您的账户
- 注册 Worker：使用验证码批准注册、创建注册密钥、首次连接 SSH 机器，或开启 **Run local Worker on this device**
- 注册应用、编辑应用、为应用担保，以及更改应用能否请求权限提升
- 管理 Hub，包括仅查看管理信息

有些操作只会撤销访问权限。这些操作无需权限提升，因为您必须能够迅速执行它们：针对应用的 **Revoke**、**Disconnect** 和 **Retire**，针对会话的 **Sign Out**，针对新 Worker 注册请求的 **Deny**，以及针对 Worker 的 **Deregister…**。

### 验证身份的方式 {#how-you-prove-your-identity}

| 您的账户拥有 | 验证身份的方式 |
| --- | --- |
| 密码 | 输入密码 |
| 通行密钥 | 使用通行密钥 |
| 仅有已关联的登录提供方 | 在该提供方处重新登录 |
| 以上都没有 | 无法验证身份。登录后的 {{< duration fresh-authentication-window >}}内，如果您的电子邮件地址已通过验证，可以添加第一个密码或通行密钥。 |

在 Distributed 模式下，LeapMux Desktop 会打开您的网页浏览器来完成验证。

登录提供方的验证强度较弱。它只能表明您的浏览器在该提供方处仍处于登录状态。例如，无法让 GitHub 再次要求输入密码。如需真正的二次验证，请添加密码或通行密钥。

### 命令行中的权限提升 {#elevation-on-the-command-line}

命令绝不会在终端中要求输入您的密码。需要权限提升时，命令会打开您的浏览器，或者输出一个地址和一个简短的代码，供您在任意浏览器中输入。在浏览器中确认后，命令会继续执行。

- **凭据不能自行确认。**\ 只有已登录的浏览器才能确认。因此，窃取凭据文件的人无法发起新的权限提升，但可以利用仍在有效期内的权限提升。
- **脚本运行时无人确认。**\ 需要权限提升的命令在没有终端的环境中运行时，会立即失败。请将作业设计为无需权限提升。
- **LeapMux 中的标签页永远不会获得权限提升。**\ 智能体或终端的凭据无法提升权限。

有六个管理员命令只接受浏览器会话或通过 `leapmux auth login` 进行的登录，因为这些命令会创建或接管账户：

- `admin user create`、`reset-password`、`grant-admin` 和 `revoke-admin`
- 带有 `--email` 或 `--email-verified` 的 `admin user update`
- `admin api-token issue`，因为账户的令牌能以账户所有者的身份执行操作

对于这些命令，Hub 会拒绝服务令牌和其他应用，即使已获得权限提升也是如此。

## 哪些凭据能以您的身份执行操作，以及有效期多长 {#what-can-act-as-you-and-for-how-long}

| 凭据 | 持有者 | 可访问的范围 | 有效期 |
| --- | --- | --- | --- |
| 会话 | 您的浏览器，或 LeapMux Desktop。[**Sessions**](/docs/preferences/account/#sign-out-another-device) 会列出每个会话。 | 您账户中的所有内容 | 连续 7 天未使用即失效 |
| 应用凭据 | 登录后的 `leapmux` 命令，或[已连接的应用](/docs/preferences/account/#connected-apps) | 您允许的[权限](/docs/self-hosting/app-authorization/) | 连续 {{< duration refresh-token digits >}}未使用即失效，且最长为 {{< duration absolute-cap digits >}} |
| 服务令牌 | 脚本。由管理员[颁发](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script) | 管理员选择的权限 | `--ttl` 中指定的时间，最长为 {{< duration absolute-cap digits >}}。为该账户设置新密码会使其提前失效。 |
| 委派令牌 | Worker，供其智能体标签页和终端标签页中的 `leapmux` 命令使用 | [所有者的所有 Worker 和工作空间](/docs/security/trust-model/#what-an-agent-can-reach)，但不包括管理功能 | {{< duration access-token digits >}}。只要这些标签页中有一个处于打开状态，Worker 就会为令牌续期。 |
| Worker 凭据 | Worker，保存在 `credentials.json` 中 | 该 Worker 的连接，以及为其所有者获取新的委派令牌 | 直到您取消注册该 Worker |

应用凭据包含两项机密信息。访问令牌的有效期为 {{< duration access-token >}}。刷新令牌用于获取新的访问令牌。如果有人在刷新令牌被替换超过 60 秒后仍使用旧的刷新令牌，Hub 会将其视为盗用，并使该凭据失效。

有些机密信息的有效期很短：

- **应用的授权码**有效期为 {{< duration authorization-code-ttl >}}。
- **设备代码**有效期为 {{< duration device-code-ttl >}}。
- **新 Worker 的验证码**有效期为 {{< duration registration-code-ttl >}}。在您批准之前，它不授予任何访问权限。
- **Worker 的注册密钥**有效期为 {{< duration registration-key-ttl >}}。

### 应用永远无法执行的操作 {#what-an-app-can-never-do}

应用获得的是您自身权限的一部分，绝不会获得您没有的权限。无论您为应用授予哪种账户权限，它都无法执行以下操作：

- 添加或移除通行密钥
- 更改您的电子邮件地址
- 取消关联登录提供方
- 撤销其他应用的访问权限
- 查看您的会话，或结束某个会话。`leapmux` 命令是例外：运行 `leapmux auth login` 后，它可以执行这两种操作。

具有 `admin:` 权限的应用代表管理员执行操作，因此可以在 Hub 上执行更多操作。例如，它可以停用其他应用、删除账户或移除登录提供方。

密码不在上述列表中。如果应用具有 `account:write` 权限，其注册信息允许权限提升，并且您在浏览器中进行了确认，该应用就可以更改您的密码。撤销该应用的访问权限后，新密码仍然有效。只有当您愿意将整个账户托付给某个应用时，才应同时授予该应用 `account:write` 和权限提升。

对于 `memory:write` 和 `automation:write` 权限，也需要同样谨慎。拥有 `memory:write` 权限的应用可以编写[指令](/docs/workspace/shared-memory/)，而您每台机器上的智能体都会遵循这些指令；拥有 `automation:write` 权限的应用可以安排[自动化](/docs/automations/)，即使在该应用断开连接后仍会运行命令和启动智能体。

自动化 webhook 接入端点只接受具有 `automation:fire`（用于 Doorbell 端点）或 `automation:deposit`（用于 Sealed Mailbox 端点）权限的 OAuth Bearer 令牌，并且始终拒绝浏览器会话 cookie。管理 Worker 上的 Web Push 订阅和消息渠道，需要具有 `worker:admin` 权限的所有者直接会话；标签页中的智能体无法创建、修改或删除通知渠道。

如果 Hub 能够发送电子邮件，且您的地址已通过验证，则每当有应用获得您账户的凭据，或有 Worker 注册时，Hub 都会向您发送邮件。更改密码后，Worker 仍会保留其访问权限，因此请[取消注册](/docs/machines/workers/#remove-a-machine)您不认识的 Worker。

## 防范猜测攻击 {#protection-against-guessing}

- **速率限制：**\ Hub 会限制密码错误、人机验证被 reCAPTCHA v3 或 Turnstile 拒绝、身份验证失败、更改电子邮件地址、新 Worker 的验证码输入错误以及未登录请求的次数。部分限制按 IP 地址计数。对于 IPv6，每个 /64 网络计为一个地址。如果 Hub 位于反向代理之后，请设置 `trusted_proxy_ranges`。否则，在 Hub 看来所有用户都使用同一个地址，一个人多次输错密码就可能导致所有人都无法登录。
- **用户名和电子邮件地址：**\ 登录被拒绝时，无论用户名是否存在，所需的时间都相同。如果 Hub 能够发送电子邮件，则注册账户时，无论所用的地址是否已有账户，得到的响应都相同。如果该地址已有账户，Hub 会向该地址的所有者发送邮件。但如果用户名已被占用，注册账户时仍会提示。
- **通行密钥：**\ 使用通行密钥登录时不需要输入用户名，因此陌生人无法借此查明哪些账户有通行密钥。对于未知的通行密钥、已移除的通行密钥和已删除账户的通行密钥，Hub 都会以相同的消息拒绝。具体原因记录在 Hub 的日志中。
- **人机验证（captcha）：**\ 登录、账户注册和账户恢复都受人机验证保护。内置的人机验证需要 HTTPS，因此请将 `public_url` 设置为 HTTPS 地址。如果未设置，Hub 会接受未经人机验证的登录，并在日志中写入警告。

具体数值和确切规则，请参阅[配置参考](/docs/self-hosting/configuration-reference/#rate-limits)。

## 管理员检查清单 {#checklist-for-administrators}

1. 通过 HTTPS 提供 Hub 服务，并设置 `public_url`、`secure_cookies` 和 `trusted_proxy_ranges`。请参阅[反向代理](/docs/self-hosting/reverse-proxy/)。
2. 在其他人能够访问 Hub 之前创建管理员。
3. 将数据库和 `encryption.key` 一起备份，并以加密形式存储备份。请参阅[升级、备份与移除](/docs/self-hosting/upgrade-backup-remove/)。
4. 不要在同时用于运行智能体的操作系统账户下，保存具有 `admin:` 权限的登录信息。
5. 将注册密钥和 Worker 的 `credentials.json` 文件视同密码。
6. 使用非 `root` 且不能免密码使用 `sudo` 的账户运行每个 Worker。请参阅[智能体可以访问的内容](/docs/security/trust-model/#what-an-agent-can-reach)。
7. 向用户说明如何[检查发生更改的 Worker 密钥](/docs/machines/workers/)。
8. 人员离开时，运行 `leapmux admin user delete <user>`。该命令会使该用户的所有凭据失效，取消注册其所有 Worker，并删除其工作空间。

## 相关页面 {#related}

- [撤销访问权限](/docs/security/end-access/)：介绍如何撤销每一类访问权限，以及设备被盗后应采取的措施。
- [账户与已连接的应用](/docs/preferences/account/)：介绍在应用中的各个操作步骤，包括通行密钥、账户恢复和应用权限。
- [信任模型](/docs/security/trust-model/)：说明 Hub 能看到哪些内容，以及加密无法保护哪些内容。
- [管理运行中的 Hub](/docs/self-hosting/admin-cli/)：提供用于管理账户和令牌的命令。
