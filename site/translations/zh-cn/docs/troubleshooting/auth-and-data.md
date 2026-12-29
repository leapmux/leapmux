---
title: "解决登录与数据问题"
description: "解决密码被拒绝、通行密钥无法使用、通过提供方登录失败、应用失去访问权限、工作空间丢失以及 Hub 无法启动等问题。"
type: docs
weight: 4
source_blob: 5d1cef14b6621d53266047d14f934d143535ac6a
---

如果您无法登录、应用失去访问权限，或者数据缺失，请参阅本页。有些解决方法需要由 Hub 的管理员执行。管理员可以在任意电脑上运行 `leapmux admin` 命令，具体方法请参阅[管理运行中的 Hub](/docs/self-hosting/admin-cli/)。

## Hub 拒绝我的密码 {#the-hub-refuses-my-password}

显示的消息为 `invalid credentials`。Hub 不会说明是用户名错误还是密码错误。

1. 检查用户名。用户名只包含小写字母、数字和连字符。如果您一直使用通行密钥或提供方登录，则您的账户可能没有密码。请使用与以前相同的方式登录。
2. 如果页面显示 **Can't sign in?**，请点击它，通过电子邮件[恢复您的账户](/docs/preferences/account/#recover-your-account)。
3. 否则，请向管理员索取新密码。管理员需要运行 `leapmux admin user reset-password <user>`。此操作会使您在所有位置退出登录，并删除您的通行密钥。

如果消息为 `too many attempts`，请等待该消息中显示的时长，然后再试。

如果没有任何管理员能够登录，请在 Hub 所在的主机上使用 [`leapmux recover reset-password`](/docs/self-hosting/recover/#reset-a-password)。无需停止 Hub。

## 登录后再次出现登录页面 {#after-i-sign-in-the-sign-in-page-appears-again}

`secure_cookies` 设置已开启，但您使用 `http://` 打开了 Hub，因此浏览器拒绝了 cookie。请使用 `https://` 打开 Hub。如果 Hub 没有 HTTPS，请设置[反向代理](/docs/self-hosting/reverse-proxy/)。

## LeapMux 要求我创建首个管理员 {#leapmux-asks-me-to-create-the-first-administrator}

出现“Welcome to LeapMux”页面，表示该 Hub 没有任何账户。

- **该 Hub 是新的：**\ 填写表单。此账户就是管理员，因此请在其他人能够访问该 Hub 之前完成此操作。
- **该 Hub 以前有账户：**\ 它启动时使用了空的数据目录。请勿创建账户。请参阅[重启后，我的工作空间和账户消失](#my-workspaces-and-accounts-are-gone-after-a-restart)。

## 我无法创建账户 {#i-cannot-create-an-account}

登录页面没有 **Sign Up** 链接，或者页面显示“Sign-up disabled”。账户注册默认关闭。管理员可以执行以下操作之一：

- 为您创建账户：`leapmux admin user create <username>`。
- 向所有人开放账户注册：`leapmux admin settings set signup_enabled true`。

## LeapMux 只显示“Verify Your Email” {#leapmux-shows-only-verify-your-email}

该 Hub 会发送电子邮件，因此您必须先确认自己的电子邮件地址，才能使用 LeapMux。

1. 查找该邮件，同时检查垃圾邮件文件夹。验证码在 30 分钟内有效，最多可以尝试 5 次。
2. 输入验证码，或者点击邮件中的链接。
3. 如果没有收到邮件，请在 1 分钟后点击 **Resend Code**。如果仍未收到，请告知管理员。Hub 的电子邮件设置可能有误。

管理员也可以确认该地址：`leapmux admin user update <user> --email-verified true`。

## 通行密钥选项缺失或被禁用 {#the-passkey-option-is-missing-or-disabled}

| 现象 | 原因 | 解决方法 |
| --- | --- | --- |
| **Passkey** 被禁用，并提到安全页面 | 地址以 `http://` 开头。 | 使用 `https://` 打开 Hub，或者通过 `http://localhost` 打开。 |
| 缺少 **Passkey**，或者消息为 `origin is not allowed for passkey ceremonies` | 您打开 Hub 时使用的地址与 `public_url` 中的地址不同。 | 使用该设置中的地址打开 Hub。如果该设置有误，请由管理员更正：`leapmux admin settings set public_url https://hub.example.com`。 |
| 缺少 **Passkey**，并且地址是 IP 地址 | 通行密钥要求地址使用主机名，因此 IP 地址（包括 `127.0.0.1`）不符合要求。 | 为 Hub 设置主机名。在您自己的电脑上，请使用 `http://localhost:<port>`。 |
| LeapMux Desktop 中缺少 **Passkey** | 桌面应用无法使用通行密钥。 | 点击 **Sign In with Your Browser**。 |
| Solo 模式中缺少 **Passkey** | Solo 模式只有密码。 | 使用密码。 |

## 浏览器没有显示我的通行密钥 {#my-browser-does-not-offer-my-passkey}

点击 **Sign In with Passkey** 后，浏览器没有显示该 Hub 的任何通行密钥，或者没有显示您账户的通行密钥。

- **通行密钥在另一台设备上。**\ 在浏览器的窗口中，选择另一台设备，例如手机或安全密钥。
- **通行密钥是在这台设备或这个安全密钥上创建的。**\ 有些通行密钥只有在您输入用户名之后，浏览器才能找到，而 LeapMux 不会要求输入用户名。您的通行密钥可能就属于这一类。请[重新创建通行密钥](#create-a-passkey-again)。

如果没有其他登录方式，请使用登录页面上的 **Can't sign in?**，或者请管理员重置您的密码。这两种方法都会删除您的所有通行密钥。

### 重新创建通行密钥 {#create-a-passkey-again}

1. 使用其他方式登录，例如使用密码。
2. 打开 **Preferences → Account**。在 **Passkeys** 下，点击旧通行密钥旁边的 **Remove**。如果这是您唯一的通行密钥，并且您没有密码，LeapMux 会在此处要求您设置新密码。
3. 点击 **Add Passkey**，然后按照浏览器的提示操作。

如果跳过第 2 步，LeapMux 会显示“This device or security key already has a passkey for your account”（这台设备或安全密钥已有您账户的通行密钥）。

如果 LeapMux 显示“This device or security key cannot create the passkey”（这台设备或安全密钥无法创建该通行密钥），则说明该设备无法存储通行密钥，或者不会要求提供 PIN、指纹或面容。请为安全密钥设置 PIN，或使用其他设备。

## 我的通行密钥无法再使用 {#my-passkey-does-not-work-any-more}

如果消息为 `the Hub did not accept this passkey`，请先重试一次。选择通行密钥的时限为 5 分钟。如果该消息再次出现，则说明您的账户中已经没有该通行密钥。请在浏览器或设备的通行密钥管理器中将其删除，以免浏览器再次显示它。

恢复账户以及由管理员重置密码，都会删除所有通行密钥。请使用新密码登录，并[重新添加通行密钥](/docs/preferences/account/#add-a-passkey)。

如果您丢失了保存唯一通行密钥的设备，请使用登录页面上的 **Can't sign in?**，或者请管理员重置您的密码。

## 通过 GitHub、Google 或其他提供方登录失败 {#a-sign-in-with-github-google-or-another-provider-fails}

| 现象 | 解决方法 |
| --- | --- |
| 缺少该提供方的按钮 | 请管理员检查 `leapmux admin idp list`。该提供方可能已被禁用，或者没有人添加过它。 |
| `sign-up is disabled; no existing account linked to this identity` | 您没有与此身份对应的账户。请管理员[创建或关联一个账户](/docs/self-hosting/sign-in-providers/#if-something-goes-wrong)。 |
| **Complete Sign Up** 上显示 `invalid or expired signup token` | 选择用户名的时限为 5 分钟。请从登录页面重新开始。 |
| `a different browser started this sign-in` | 请在开始登录的浏览器中完成登录。 |
| 提供方显示有关重定向地址的错误页面 | 请管理员更正[回调地址](/docs/self-hosting/sign-in-providers/#the-provider-shows-an-error-about-the-redirect-address)。 |

重启 Hub 会结束所有尚未完成的登录。请从登录页面重新开始。

## LeapMux 反复要求我验证身份 {#leapmux-asks-again-and-again-to-verify-my-identity}

LeapMux 会在执行敏感操作之前要求验证，每次验证的有效期为 {{< duration elevation-window >}}。如果它不接受任何验证，则说明您的账户没有可用于验证的方式。

- **“This account has nothing to verify with yet”（此账户还没有可用于验证的方式）：**\ 退出登录，然后重新登录。在 {{< duration fresh-authentication-window >}}内打开 **Preferences → Account**，并设置密码。您的电子邮件地址必须已验证，或者您的账户必须有已关联的提供方。
- **“Your passkey is the only thing this account can verify with”（此账户只能使用您的通行密钥进行验证）：**\ 您打开的页面无法使用通行密钥。请按照[通行密钥选项缺失或被禁用](#the-passkey-option-is-missing-or-disabled)中的表格操作。只要您有通行密钥，已关联的提供方就不起作用。

## `leapmux auth login` 打开的页面无法加载 {#leapmux-auth-login-opens-a-page-that-does-not-load}

这台电脑上的浏览器必须能够访问您通过 `--hub` 指定的地址。请在浏览器中打开该地址。如果同样无法加载，请检查该地址和您的 VPN。

如果这台电脑没有浏览器，请使用设备代码登录。您需要在另一台设备的浏览器中输入该代码：

```bash
leapmux auth login --hub https://hub.example.com --device-code
```

如果输出的设备代码页面地址有误，例如 `http://localhost:4327/oauth/device`，则说明 Hub 不知道自己的公开地址。请由管理员更正，这对其他找不到该 Hub 的应用也有帮助：

```bash
leapmux admin settings set public_url https://hub.example.com
```

## 应用或命令没有权限 {#an-app-or-a-command-has-no-permission}

显示的消息为 `this app was not granted the ... permission` 或 `permission_denied`。

**对于 `leapmux` 命令，**\ 请重新登录，并列出您需要的每一项权限。新的登录会替换旧的登录，因此还要列出您原有的权限。`leapmux auth status` 会显示这些权限。

```bash
leapmux auth login --hub <url> --scope "<permissions>"
```

**对于其他应用，**\ 请在 **Preferences → Apps → Connected apps** 中查看其权限。然后重新开始该应用的登录，并允许缺少的权限。

- 对于非管理员账户，以 `admin:` 开头的权限不起任何作用。
- `the application owner disabled identity verification for this credential` 表示该应用无权执行敏感操作。应用的所有者可以[允许此类操作](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation)。对于面向整个 Hub 的应用，所有者是管理员。
- `this credential cannot verify your identity` 表示应用、脚本使用的令牌或标签页无权执行此操作。请在浏览器中执行，或者在运行 `leapmux auth login` 之后，在 LeapMux 之外的终端中执行。
- 与您自己的终端中的同一命令相比，LeapMux 标签页中的命令[拥有的权限更少](/docs/cli/inside-a-tab/)。

## 应用失去了访问权限（`invalid_grant`） {#an-app-lost-its-access-invalid_grant}

请重新允许该应用。`invalid_grant` 后面的文本说明了原因：

| 文本 | 原因 |
| --- | --- |
| `token revoked` | 有人断开了该应用的连接，管理员停用了该应用，账户的密码已更改，或者该应用在 {{< duration refresh-token >}}内没有为其访问权限续期。 |
| `refresh reuse detected; token revoked` | 两个程序使用了同一凭据，例如复制的凭据文件。如果不是您复制的，则是其他人复制的。请让每台电脑分别登录。 |
| `this credential reached its maximum lifetime` | 该访问权限自授予起已满 {{< duration absolute-cap >}}。 |
| `code expired or already consumed` | 登录所用的时间超过 {{< duration authorization-code-ttl >}}，或者某个程序将授权码使用了两次。 |

## 应用无法自行注册（`403`） {#an-app-cannot-register-itself-403}

`/oauth/register` 返回 `403`，因为该 Hub 不允许程序自行注册。请[手动注册该应用](/docs/preferences/account/#register-your-own-app)，或者请管理员[允许应用自行注册](/docs/self-hosting/app-authorization/#let-apps-register-themselves)。

## 重启后，我的工作空间和账户消失 {#my-workspaces-and-accounts-are-gone-after-a-restart}

Hub 启动时使用了另一个数据目录，或者容器丢失了其数据。旧数据往往仍然存在。

1. 停止 Hub，并且不要在空的 Hub 中创建账户。
2. 找到 Hub 当前使用的数据目录。`leapmux daemon hub status` 会输出一些命令，其中 `--data-dir` 后面就是该目录。对于容器，`docker inspect <container>` 会显示卷。
3. 使用旧目录重新启动 Hub：使用原来的 `--data-dir`、原来的配置文件或原来的卷。

容器只会将数据保留在卷中。[在容器中运行](/docs/self-hosting/containers/)说明了哪些路径需要卷。对话和终端位于 Worker 上，因此容器中的 Worker 也需要卷。

## 还原备份后，Hub 无法启动 {#the-hub-does-not-start-after-a-restore}

Hub 的日志会显示原因：

- `encryption key file ... is missing, but the database already contains encrypted data`：文件 `encryption.key` 不在应有的位置。
- `verify keyring: ...`：文件 `encryption.key` 与该数据库不对应。
- `another Hub is already running`：该备份创建后还不到 30 秒。请等待片刻，然后重新启动 Hub。

如果是前两条消息，请还原正确的密钥文件。Hub 没有更改已加密的数据。

1. 从与数据库相同的备份中取出 `encryption.key`。
2. 将其放入 Hub 的数据目录，或放到 `encryption_key_path` 指定的路径。在 Solo 模式下，该目录是数据目录中的 `hub/`。
3. 启动 Hub。

**如果该密钥没有任何副本，**\ 则任何人都无法读取该数据库中的加密数据，Hub 也无法使用该数据库启动。请将旧数据库移到其他位置，然后使用空数据库启动 Hub，并重新创建账户。对于每个 Worker，请先将其停止，删除其数据目录中的 `credentials.json`，然后[重新注册](/docs/machines/outbound-worker/)。旧的工作空间和标签页不会恢复，旧账户的共享记忆也不会恢复。如果用户有[记忆的导出文件](/docs/workspace/shared-memory/#keep-a-backup)，则可以将其导入。

## 浏览器或应用的本地存储已损坏 {#local-browser-or-app-storage-is-corrupted}

当本地 IndexedDB 存储损坏时，此设备上的偏好设置、草稿或缓存内容可能无法加载。Hub 上的工作空间、正在运行的智能体和终端不会受到影响。

此操作会删除此浏览器或 LeapMux Desktop 中所有账户的仅限本地数据，包括未发送的消息草稿、草稿标签页、已关闭标签页历史记录、此设备的偏好设置覆盖项、侧边栏布局以及跨 Worker 的用量关联。如果还没有 Worker 保存新工作空间的标题，该标题也会丢失。其他标题由 LeapMux 从您的 Worker 重新读取。

1. 点击 **Menu** 按钮（☰）并选择 **Troubleshooting…**（在 macOS 上的 LeapMux Desktop 中，也可以打开 **LeapMux Desktop → Troubleshooting…**）。
2. 除非受信任的 Worker 密钥存储本身已损坏，否则不要勾选 **Also delete trusted Worker keys**。勾选后会清除受信任的 Worker 密钥，LeapMux 会在首次连接时重新信任每个 Worker。
3. 点击 **Reset Local Storage**，然后再次点击以确认。

LeapMux 会删除其本地 IndexedDB 数据库并重新加载窗口。如果其他标签页或窗口阻止了删除操作，请关闭其他 LeapMux 标签页后重试。

## 相关页面 {#related}

- [账户与已连接的应用](/docs/preferences/account/)介绍了执行上述各项任务的常规方法。
- [恢复访问权限](/docs/self-hosting/recover/)中的方法无需登录即可使用。
- [加密与数据](/docs/security/encryption-and-data/)说明了 `encryption.key`。
- [故障排查](/docs/troubleshooting/)列出了其他现象，并说明如何报告问题。
