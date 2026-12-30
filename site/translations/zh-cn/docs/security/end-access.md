---
title: "撤销访问权限"
description: "装有 LeapMux 的设备被盗后应采取的措施，以及如何撤销应用、浏览器、Worker、用户的访问权限，或使 Hub 的所有凭据失效。"
type: docs
weight: 3
source_blob: e8f88c8fec1344b6b7e496a4ac219f2c1677a4d6
---

本页介绍设备被盗后应采取的措施，以及如何撤销对您的账户或 Hub 的其他任何访问权限。

## 设备被盗后 {#a-device-was-stolen}

请在另一台设备上按以下顺序操作。如果被盗设备仅以 Solo 模式使用 LeapMux，则其 Hub 也在该设备上，此时只有第 6 步有用。

1. **移除该设备的通行密钥。**\ 打开 **Preferences → Account**。在 **Passkeys** 下，点击该通行密钥旁边的 **Remove**。请先执行此步骤，因为更改密码后，通行密钥仍然有效。如果这是您唯一的通行密钥，且您没有密码，LeapMux 会在此处要求您设置新密码。
2. **取消注册该设备上的 Worker**（如果该设备运行了 Worker）。在侧边栏的 **Workers** 分区中，打开该机器的菜单，然后选择 **Deregister…**。如果不执行此步骤，持有该设备文件的人仍然可以获取能以您的身份执行操作的凭据。执行此步骤后，该设备不会再收到工作空间标题和[共享记忆](/docs/workspace/shared-memory/)的后续更改，但会保留已有的副本。如果它是您唯一的机器，[标题和共享记忆都会丢失](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)，因此应用会再次向您确认。
3. **更改密码。**\ 在 **Password** 下输入新密码，然后点击 **Change Password**。此操作会使所有其他会话、所有应用凭据和所有服务令牌失效，包括窃贼在此期间创建的会话、凭据和令牌。
4. **检查您的账户。**\ 确认电子邮件地址、通行密钥和已关联的账户都属于您，**Sessions** 中只显示带有 **This session** 标记的会话，并且 **Workers** 下的每台机器您都认识。
5. **检查每台 Worker 上的自动化。**\ 逐一查看每台机器上的自动化，暂停或删除所有您不认识的自动化。在您撤销应用或设备的访问权限后，自动化仍会在其 Worker 上继续运行。
6. **撤销不受 LeapMux 控制的访问权限。**\ 该设备上还保存着编程智能体的登录信息、SSH 密钥和 Git 令牌。请在相应的提供方处逐一撤销，并从您的其他机器上移除该设备的 SSH 密钥。

**如果您无法登录，**\ 或者 LeapMux 不接受您的任何身份验证方式，请使用登录页面上的 **Can't sign in?** 链接[恢复账户](/docs/preferences/account/)。只有当 Hub 能够发送电子邮件时，才会有该链接。恢复账户会同时完成第 1 步和第 3 步。恢复之后，请执行第 2 步。

**管理员**也可以为您完成第 1 步至第 3 步：

```bash
leapmux admin worker list --user alice
leapmux admin worker deregister <worker>
leapmux admin user reset-password alice
```

`reset-password` 会要求输入新密码，删除该用户的所有通行密钥，并使该用户的所有会话、应用凭据、服务令牌和委派令牌失效。如果该设备是该用户唯一的机器，请为 `admin worker deregister` 添加 `--remove-only-copy`。命令执行后，该用户在 LeapMux 中不再有工作空间标题和共享记忆。

被盗 Worker 的磁盘上保存着对话、终端输出、您所有工作空间的标题，以及共享记忆，这些内容均未加密。请在每个 Worker 上使用操作系统的磁盘加密功能。

## 撤销某一类访问权限 {#end-one-kind-of-access}

| 要撤销的访问权限 | 在应用中 | 使用命令 |
| --- | --- | --- |
| 一台电脑上的一个应用，或一个服务令牌 | **Preferences → Apps → Revoke** | 对于 `leapmux` 命令：在该电脑上运行 `leapmux auth logout` |
| 一个应用在所有机器上的访问权限 | **Preferences → Apps → Disconnect** | |
| 您的一个浏览器，或一台电脑上的 LeapMux Desktop | **Preferences → Account → Sessions → Sign Out** | `leapmux auth revoke-session <session>` |
| 您的所有其他浏览器和桌面应用 | **Preferences → Account → Sessions → Sign Out All Others** | |
| 您的所有浏览器和应用，当前使用的除外 | **Preferences → Account → Change Password** | `leapmux auth change-password` |
| 一个 Worker | 机器菜单中的 **Deregister…** | `leapmux worker deregister <worker>` |
| 其他用户的一个浏览器 | | `leapmux admin session revoke <session>` |
| 某个用户的所有浏览器和应用 | | `leapmux admin session revoke-user <user>` |
| 某个用户的所有浏览器、应用和通行密钥 | | `leapmux admin user reset-password <user>` |
| Hub 上的所有凭据 | | [轮换 pepper](/docs/security/encryption-and-data/#end-every-credential-at-once) |

撤销会立即生效。Hub 还会关闭该凭据的所有已打开的连接，因此应用无法继续通过之前打开的通道读取数据。`leapmux recover` 所做的更改会在几秒钟内对运行中的 Hub 生效。

- **设置新密码**不会移除您的通行密钥，也不会撤销 Worker 的访问权限，因为 Worker 有自己的凭据。
- **移除通行密钥**不会结束已通过该通行密钥建立的登录会话。请在 **Sessions** 下结束该会话。
- **结束会话**不会移除建立该会话时使用的密码或通行密钥。持有其中任何一项的人都可以再次登录，因此设备被盗后，仅结束会话是不够的。

## 相关页面 {#related}

- [登录与权限提升](/docs/security/authentication/)：介绍每种凭据，以及在未撤销时凭据的有效期。
- [账户与已连接的应用](/docs/preferences/account/)：介绍如何在 LeapMux 中查看和管理通行密钥、密码和应用。
- [管理运行中的 Hub](/docs/self-hosting/admin-cli/)：提供用于管理用户和令牌的命令。
