---
title: "账户与已连接的应用"
description: "登录 LeapMux、添加通行密钥、更改密码或电子邮件地址、恢复无法登录的账户，以及控制哪些应用可以使用您的账户。"
type: docs
weight: 3
source_blob: 168a53db1ab5161761d7547e29bb7e4a33cd7c94
---

本页介绍如何登录、如何保护和恢复您的账户，以及如何控制可以使用该账户的应用。

账户是私有的。其他任何人都无法打开您的工作空间、智能体或终端，您也无法将它们共享给其他账户。

## 您使用的是哪个账户 {#which-account-you-use}

| LeapMux 的运行方式 | 您的账户 | 登录方式 |
| --- | --- | --- |
| Solo 模式下的 LeapMux Desktop | `solo`，从一开始就存在 | 无需登录。 |
| 使用 `leapmux up` 启动，并通过浏览器访问 | `solo`，从一开始就存在 | 首次访问时设置密码。 |
| 由他人为团队运行的 Hub | 您自己的账户 | 使用密码、通行密钥或 GitHub 等登录提供方。 |

Hub 是将您的浏览器与您的机器连接起来的服务器。

在 Solo 模式下，**Preferences → Account** 只显示 **Password**、**Recovery Key** 和 **Sessions**。本页中关于电子邮件、通行密钥和恢复账户的部分适用于团队使用的 Hub。如果忘记了 `solo` 账户的密码，请参阅[恢复访问权限](/docs/self-hosting/recover/)。

## 登录 {#sign-in}

{{< screenshot src="login-page" alt="登录页面，其中有 Password 与 Passkey 选项、Username 字段、Password 字段和登录按钮" caption="Hub 的登录页面。" >}}

1. 打开您的 Hub 的地址。
2. 选择 **Password** 或 **Passkey**。如果您的 Hub 支持 GitHub 或 Google 等登录提供方，也可以改用顶部的相应按钮。
3. 使用密码时，输入用户名和密码，然后点击 **Sign In**。使用通行密钥时，点击 **Sign In with Passkey**，然后在浏览器中选择通行密钥。这种方式不需要用户名，因为每个通行密钥只属于一个账户。

在 LeapMux Desktop 中，点击 **Sign In with Your Browser**。网页浏览器会打开以供您登录，登录后您将返回应用。

只要每 7 天至少使用一次 LeapMux，您就会保持登录状态。Hub 的管理员可以更改此时间。您还可以[让其他设备退出登录](#sign-out-another-device)。

如需退出登录，请点击 **Menu** 按钮（☰），然后选择 **Log Out…**。LeapMux 会询问是否同时[从此浏览器中删除您的数据](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out)，这在共用的电脑上很有用。未发送的消息只存在于此浏览器中，因此删除数据后，这些消息就会丢失。

### 创建账户 {#create-an-account}

只有在管理员允许时，登录页面才会显示 **Sign Up** 链接。否则，请向管理员申请账户。

- **Username：**\ 1 到 32 个字符。可以使用 `a` 到 `z`、`0` 到 `9`，以及它们之间的单个连字符。`solo` 和 `admin` 是保留名称。
- **Password：**\ 8 到 128 个字符。允许使用空格，因此可以使用一个句子作为密码。不允许使用 ASCII 之外的字母，例如 `é`。

如果 Hub 可以发送电子邮件，它会向您发送一个 6 个字符的验证码。输入该验证码，或点击邮件中的链接。在此之前，您无法使用 LeapMux。验证码的有效期为 30 分钟，最多允许输错 5 次。如需获取新的验证码，请在 1 分钟后点击 **Resend Code**。

## 添加通行密钥 {#add-a-passkey}

使用通行密钥，可以通过指纹、面容或安全密钥登录，而无需密码。

1. 在网页浏览器中打开 **Preferences → Account**。
2. 在 **Passkeys** 下，点击 **Add Passkey**。
3. 为通行密钥指定一个名称，例如 `Work laptop`，然后点击 **Continue**。
4. 按照浏览器的提示操作。新的通行密钥随后会显示在列表中。

登录时，浏览器会在每个通行密钥旁边显示用户名。如果浏览器没有显示您的通行密钥，请参阅[浏览器没有显示我的通行密钥](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey)。

通行密钥只能在网页浏览器中使用，并且仅当 Hub 的地址使用域名和 HTTPS 时才能使用。`https://192.168.1.20` 这样的地址无法使用通行密钥，而 `http://localhost` 可以。在 LeapMux Desktop 中，点击 **Open in Browser** 可在浏览器中继续操作。

**Disable Passkey Sign-In** 会移除您的所有通行密钥。如果要移除最后一个通行密钥，而您没有密码，LeapMux 会要求您先设置密码。

## 更改密码、电子邮件地址或名称 {#change-your-password-email-or-name}

{{< screenshot src="preferences-account" alt="Preferences 的 Account 类别。顶部的通知说明会话已通过验证，并带有 End Now 按钮。下方是 Profile 和 Email 部分。" caption="需要登录的 Hub 上的 Preferences → Account。" >}}

打开 **Preferences → Account**。

- **Profile：**\ 更改用户名或显示名称，然后点击 **Save Profile**。
- **Email：**\ 输入新地址，然后点击 **Change Email**。如果 Hub 可以发送电子邮件，在您验证新地址之前，旧地址会一直保留。管理员的地址会立即更改，因此请在更改后[验证该地址](#confirm-your-email-address)。
- **Password：**\ 输入新密码，然后点击 **Change Password**。如果您的账户还没有密码，按钮会显示为 **Set Password**。此浏览器保持登录状态。您的所有其他浏览器和桌面应用都会退出登录，每个已连接的应用都必须重新请求访问权限。
- **Linked accounts：**\ 查看您用于登录的提供方。如需移除某个提供方，请点击 **Unlink**。您无法移除唯一的登录方式，因此请先设置密码。您无法在此处添加提供方。

在进行敏感操作之前，LeapMux 会要求您验证身份。验证后，{{< duration elevation-window >}}内不会再次要求验证。如需提前结束这段时间（例如在共用的电脑上），请点击页面顶部的 **End Now**。具体规则请参阅[登录与权限提升](/docs/security/authentication/)。

### 验证电子邮件地址 {#confirm-your-email-address}

只能通过已验证的地址恢复账户。**Preferences → Account** 会在您的地址旁边显示 `verified` 或 `unverified`。如果显示 `unverified`，且 Hub 可以发送电子邮件，请验证该地址：

1. 在 LeapMux Desktop 中，点击地址下方的 **Open in Browser**。在网页浏览器中，直接从第 2 步继续。
2. 点击 **Resend Code**。Hub 会向该地址发送验证码。
3. 如果看到 **Enter the Code**，请点击它。然后输入验证码，并点击 **Verify**。

## 保存恢复密钥 {#save-your-recovery-key}

您的设备会加密工作空间的标题，Hub 只存储加密后的标题。您在新设备上登录时，该设备会从您的某个 Worker 获取标题密钥，即用于解密标题的密钥。恢复密钥是标题密钥的副本，供您在没有可用的 Worker 时使用。

1. 打开 **Preferences → Account**。
2. 在 **Recovery Key** 下，点击 **Download Recovery Key**。浏览器会保存文件 `leapmux-recovery-key.txt`。
3. 将该文件保存在安全的地方，例如密码管理器中。如果文件丢失，LeapMux 无法为您找回。

恢复密钥只能解密标题。它不是密码，因此任何人都无法使用它登录，它也不能[恢复账户](#recover-your-account)。但是，任何同时持有该文件和 Hub 数据的人都可以读取您的标题。

在您的账户拥有工作空间之前，**Download Recovery Key** 处于禁用状态。在没有当前标题密钥的设备上，该按钮也处于禁用状态。

移除 Worker 后，如果您还有其他 Worker，您的某台设备会创建[新的标题密钥](/docs/self-hosting/managing-workers/#remove-a-worker)，使被移除的 Worker 无法读取新的标题。随后，您下载恢复密钥时使用的浏览器会在这些按钮上方显示通知。请重新下载恢复密钥，并删除旧文件。

### 设备无法读取标题 {#a-device-cannot-read-the-titles}

如果设备没有标题密钥，侧边栏会以 **Locked workspace** 代替标题，并在列表上方显示通知。您仍然可以打开这些工作空间，并使用其中的标签页，但无法在此设备上创建或重命名工作空间。

- **启动您的某个 Worker。**\ 设备会从该 Worker 获取标题密钥，标题随即显示。
- **没有 Worker 可以启动：**\ 点击通知中的 **Import Recovery Key…**。将文件中的整行内容复制到输入框中，然后点击 **Import**。
- **恢复密钥也已丢失：**\ 点击 **Start Over…**。LeapMux 会创建新的标题密钥，之后您又可以创建和重命名工作空间。

{{< callout type="warning" >}}
执行 **Start Over** 后，您将无法读取现有工作空间的标题，除非仍持有旧的标题密钥的 Worker 重新连接。工作空间及其标签页都会保留，您可以重命名这些工作空间。
{{< /callout >}}

通知也可能说明您的设备使用的是旧的标题密钥。这表示另一台设备已创建新的标题密钥（例如在您移除 Worker 之后），或者您导入了旧的恢复密钥。请启动某个 Worker，或导入当前的恢复密钥。

在命令行中，`leapmux workspace recovery-key export --output <file>` 会将恢复密钥写入文件，`leapmux workspace recovery-key import <file>` 会从文件中读取恢复密钥。`leapmux workspace recovery-key start-over --yes` 的作用与 **Start Over…** 相同。

## 让其他设备退出登录 {#sign-out-another-device}

打开 **Preferences → Account**。**Sessions** 显示登录到您账户的每个浏览器和每个 LeapMux Desktop。对于每个会话，可以看到上次使用时间、登录时间、不再使用时的到期时间，以及登录来源的 IP 地址。**This session** 标记表示您当前使用的会话。

- **Sign Out** 结束一个会话。
- **Sign Out All Others** 结束除您当前会话之外的所有会话。已连接的应用会保留其访问权限。

确认后，会话会立即结束。LeapMux 不会在此处要求输入密码。其他机器上的智能体会继续运行。在命令行中，`leapmux auth sessions` 显示该列表，`leapmux auth revoke-session <session>` 结束一个会话。

如果他人知道您的密码，或能使用该设备上的通行密钥，就可以再次登录。如果设备被盗，请按照[撤销访问权限](/docs/security/end-access/)中的步骤操作。

在 Solo 模式下，该列表显示通过网络登录的浏览器和手机。同一台电脑上的 LeapMux Desktop 不在列表中，因为它无需登录。

## 恢复账户 {#recover-your-account}

如果您忘记了密码、丢失了通行密钥，或无法再使用登录提供方，仍可以恢复您的账户。Hub 必须能够发送电子邮件，并且您的账户在 **Preferences → Account** 中必须有一个带有 `verified` 标记的地址。如果标记为 `unverified`，请立即[验证该地址](#confirm-your-email-address)。

{{< callout type="warning" >}}
恢复账户会移除您的所有通行密钥，使您的所有浏览器退出登录，并终止每个已连接应用的访问权限。如果您选择设置新的通行密钥，而不是新密码，恢复操作还会移除您的旧密码。已关联的登录提供方会保留。
{{< /callout >}}

1. 在登录页面上，点击 **Can't sign in?**。
2. 输入电子邮件地址或用户名，然后点击 **Send Recovery Link**。
3. 在 1 小时内打开邮件中的链接。该链接只能使用一次。
4. 设置新密码，或添加新的通行密钥。

如果没有匹配的账户，页面也会显示相同的消息，因此如果没有收到邮件，请检查拼写。如果没有 **Can't sign in?** 链接，或者您的地址未经验证，请让管理员重置您的密码。

## 已连接的应用 {#connected-apps}

已连接的应用是指无需密码即可使用您的账户的程序，例如执行 `leapmux auth login` 之后的 `leapmux` 命令。应用只能获得您允许的权限，在 Solo 模式下也是如此。LeapMux Desktop 不是已连接的应用，因为它的登录方式与浏览器相同。

### 决定是否允许应用 {#decide-whether-to-allow-an-app}

{{< screenshot src="oauth-consent" alt="针对名为 Deploy Bot 的应用的 Authorize an unverified app? 页面。其中显示红色警告、账户、授权后跳转到的应用地址，以及带有对勾的权限列表。按钮为 Deny 和 Allow。" caption="已勾选的权限是该应用请求的权限。" >}}

当程序请求访问权限时，您的 Hub 会在浏览器中显示此页面。在点击 **Allow** 之前，请确认以下三点。如果程序提供了需要您输入的代码，页面标题则为“Authorize an app”，按钮为 **Authorize**。

1. **这是您自己发起的吗？**\ 如果不是，请点击 **Deny**。标题“Authorize an unverified app?”表示没有管理员检查过该应用。
2. **这是您的账户吗？**\ 还要确认您认识授权后跳转到的应用地址。
3. **该应用需要这些权限吗？**\ 下表中的权限会让应用控制您的机器。

| 权限 | 应用可以执行的操作 |
| --- | --- |
| `terminal:write` | 打开终端并运行任何命令。它包括 `terminal:read` 和 `worker:exec`。 |
| `worker:exec` | 无需终端即可运行任何程序。 |
| `agent:write` | 向您的智能体发送提示词，并回应其审批请求。智能体随后可以为该应用运行命令。 |
| `file:write` | 创建和替换文件。它包括 `file:read`。 |
| `browser:write` | 在您的浏览器标签页中执行操作，并接管这些标签页。 |
| `tunnel:open` | 访问您的机器所在网络中的任何服务。 |

具有 `account:write` 的应用可以更改您的个人资料和账户设置。它还可以更改您的密码，但只有在您通过浏览器确认后才能更改。请参阅[应用永远无法执行的操作](/docs/security/authentication/#what-an-app-can-never-do)。

以 `admin:` 开头的权限控制整个 Hub。只有管理员可以允许这些权限。

如果您的电子邮件地址已通过验证，每当有应用获得访问权限时，Hub 都会向您发送电子邮件。

### 撤销应用的访问权限 {#end-the-access-of-an-app}

打开 **Preferences → Apps**。**Connected apps** 显示每个应用，并在其下方显示运行该应用的机器。对于每台机器，可以看到名称、权限、上次使用时间，以及您添加该机器的日期。`leapmux` 命令以操作系统作为机器的名称，除非您在运行 `leapmux auth login` 时使用了 `--device-name`。如果两台机器的名称相同，可以根据日期加以区分。

- **Revoke** 撤销来自一台机器的访问权限。该应用在您的其他机器上仍可继续使用。
- **Disconnect** 撤销该应用来自所有机器的访问权限。

对话框会询问您是否确定，确认后访问权限会立即终止。LeapMux 不会在此处要求输入密码。`leapmux auth credentials` 在终端中显示相同的列表。

如果您丢失了设备，仅执行此操作是不够的，因为该设备上的浏览器仍会[保持登录状态](#sign-out-another-device)。[撤销访问权限](/docs/security/end-access/)列出了设备被盗时的处理步骤。

### 注册您自己的应用 {#register-your-own-app}

如果您编写的程序需要请求用户授权访问他们的 LeapMux 账户，则需要注册应用。您自己使用的脚本无需注册：请使用 `leapmux` 命令。

{{< screenshot src="preferences-apps" alt="Preferences 的 Apps 类别，其中已连接应用的列表为空，App registrations 下有三个内置应用及其权限" caption="管理员看到的 Preferences → Apps。" >}}

1. 打开 **Preferences → Apps**。
2. 在 **App registrations** 下，点击 **Register an App**。
3. 输入名称、允许在授权后跳转到的确切地址，以及允许应用请求的权限。如果一项权限包括另一项权限，表单会同时选中两者。
4. 选择应用的类型。**Public** 适用于由用户安装的程序。**Confidential** 适用于能够安全保管机密信息的服务器。
5. 点击 **Register**。对于 Confidential 应用，请立即复制客户端密钥。Hub 无法再次显示该密钥。

只有您可以看到和使用该应用。管理员可以为 Hub 上的所有人注册应用。

之后可以编辑权限。LeapMux 会立即收回被移除的权限；在授予新的权限之前，会再次询问每位用户。**Retire** 会停用该应用，并终止其拥有的所有访问权限。

[基于 LeapMux 构建应用](/docs/guides/build-an-app/)接着介绍如何首次调用 Hub。

## 相关页面 {#related}

- [使用命令行](/docs/cli/cli-guide/)介绍如何从终端登录。
- [登录与权限提升](/docs/security/authentication/)说明登录的有效时长。
- [应用授权](/docs/self-hosting/app-authorization/)向管理员说明应用的相关规则。
