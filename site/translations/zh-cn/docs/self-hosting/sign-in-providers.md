---
title: "登录提供方"
description: "让用户使用 GitHub、Google、Apple 或公司账户（OpenID Connect）登录您的 LeapMux Hub，并及时更新客户端密钥。"
type: docs
weight: 9
source_blob: cb67998902dc594c17e8db3ac290a8987c4c4df2
---

本页介绍如何添加 GitHub 或公司账户等提供方，使用户无需 LeapMux 密码即可登录您的 Hub。Solo 模式只有一个账户，不支持提供方。

## 开始之前 {#before-you-start}

- Hub 具有使用 HTTPS 的地址，并且 `public_url` 设置的值就是该地址。提供方会将用户重定向回该地址。请参阅[反向代理](/docs/self-hosting/reverse-proxy/)。
- 您是管理员，并且您的 `leapmux` 命令已[以管理员权限登录](/docs/self-hosting/admin-cli/#sign-in)。您需要 `admin:settings` 权限。偏好设置中没有用于管理提供方的页面。
- 您能够在提供方处注册应用程序。

**决定谁可以创建账户。**\ 默认情况下，用户需要一个已存在的账户。如果允许提供方的每个用户创建新账户，请开放账户注册：

```bash
leapmux admin settings set signup_enabled true
```

账户注册关闭时，只有已有账户，且账户的已验证电子邮件地址与提供方处的地址相同的用户，才能通过提供方登录。请参阅[账户与电子邮件地址](#accounts-and-email-addresses)。

## 添加提供方 {#add-a-provider}

提供方需要 LeapMux 的回调地址，而该地址包含由 LeapMux 创建的 ID。因此，请先使用临时回调地址创建应用程序，最后再更正该地址。

1. 在提供方处注册应用程序。选择 Web 应用程序。如果表单要求填写回调地址，请暂时输入 `https://hub.example.com/`。
2. 从提供方处复制客户端 ID 和客户端密钥。
3. 使用与提供方类型对应的命令，将提供方添加到您的 Hub。替换其中的值。

{{< tabs >}}
{{< tab name="GitHub" >}}
```bash
leapmux admin idp add --type github \
  --client-id <client-id> --client-secret <client-secret>
```
{{< /tab >}}
{{< tab name="Google" >}}
```bash
leapmux admin idp add --type google \
  --client-id <client-id> --client-secret <client-secret>
```
{{< /tab >}}
{{< tab name="Apple" >}}
```bash
leapmux admin idp add --type apple \
  --client-id <services-id> --client-secret <signed-jwt>
```
{{< /tab >}}
{{< tab name="公司账户（OIDC）" >}}
```bash
leapmux admin idp add --type oidc --name "Example SSO" \
  --issuer-url https://login.example.com \
  --client-id <client-id> --client-secret <client-secret> \
  --trust-email=true
```
{{< /tab >}}
{{< /tabs >}}

4. 复制该命令输出的 ID。
5. 在提供方处，将回调地址设置为以下值，并使用您的主机名和该 ID：

   ```text
   https://hub.example.com/auth/idp/<provider-id>/callback
   ```

6. 在浏览器的隐私窗口中打开您的 Hub 的登录页面。页面会显示该提供方的按钮。点击该按钮，并以在 Hub 上拥有账户的用户身份登录。如果账户注册已开放，也可以作为新用户登录。

提供方会立即生效，无需重启 Hub。

对于 Google、Apple 和 OIDC，Hub 会先读取 `<issuer-url>/.well-known/openid-configuration`。因此，Hub 必须能够访问该地址，以后也是如此。

### 四种类型 {#the-four-types}

| `--type` | 适用于 | 默认名称 | 默认作用域 | 是否信任电子邮件地址 |
| --- | --- | --- | --- | --- |
| `github` | GitHub | `GitHub` | `read:user user:email` | 是 |
| `google` | Google | `Google` | `openid profile email` | 是 |
| `apple` | 通过 Apple 登录 | `Apple` | `openid name email` | 是 |
| `oidc` | 所有其他 OpenID Connect 提供方，例如 Okta、Keycloak 或 Auth0 | 必须设置 `--name` | `openid profile email` | 必须设置 `--trust-email` |

可以添加同一类型的多个提供方。每个提供方都有自己的 ID、按钮和回调地址。如果设置 `--scopes`，请保留用于电子邮件地址的作用域。

如果没有已验证的电子邮件地址，Hub 会拒绝登录。因此，OpenID Connect 提供方必须发送值为 `true` 的声明 `email_verified`，即使使用 `--trust-email=false` 也是如此。并非所有公司提供方都会发送此声明，因此请先确认这一点。

[`leapmux admin idp add`](/docs/reference/commands/admin/#leapmux-admin-idp-add) 列出了所有标志。

### 通过 Apple 登录 {#sign-in-with-apple}

- **请使用 `--type apple`，而不是 `oidc`。**\ Apple 以表单形式发送其响应（`response_mode=form_post`），只有此类型默认请求这种形式。对于其他需要表单的提供方，请添加 `--response-mode form_post`。
- **必须使用 HTTPS。**\ 对于这种响应，浏览器仅通过 HTTPS 发送 Cookie。
- **客户端密钥会过期。**\ Apple 使用由您自行以 ES256 签名的令牌（JWT），其有效期最长为 6 个月。请在其过期之前[更换密钥](#replace-a-client-secret)。

## 账户与电子邮件地址 {#accounts-and-email-addresses}

`--trust-email` 决定 LeapMux 是否信任来自提供方的电子邮件地址：

| | `--trust-email=true` | `--trust-email=false` |
| --- | --- | --- |
| 用户已有账户，且具有相同的已验证地址 | Hub 将提供方与该账户关联，并让用户登录。 | Hub 不关联该账户。 |
| 新用户，且账户注册已开放 | 用户选择用户名。新账户的地址视为已验证。 | 用户选择用户名。如果 Hub 可以发送电子邮件，用户必须确认地址。 |
| 新用户，且账户注册已关闭 | Hub 拒绝登录。 | Hub 拒绝登录。 |

{{< callout type="warning" >}}
仅对确实会验证电子邮件地址的提供方使用 `--trust-email=true`，例如您自己公司的提供方。如果提供方不进行验证，或者任何人都可以在其中创建组织，陌生人就可以填写他人的地址并进入此人的账户。
{{< /callout >}}

已登录的用户无法在偏好设置中添加提供方。**Preferences → Account → Linked accounts** 会显示各项关联，并且只能移除它们。

## 管理提供方 {#manage-providers}

```bash
leapmux admin idp list
leapmux admin idp disable <provider-id>
leapmux admin idp enable <provider-id>
```

已禁用的提供方没有按钮，任何人都无法使用它登录。关联会保留，因此 `enable` 可以恢复一切。

### 更换客户端密钥 {#replace-a-client-secret}

```bash
leapmux admin idp rotate-secret <provider-id> --client-secret <new-secret>
```

新密钥会立即生效。ID、回调地址和所有关联都会保留。

### 更改其他值 {#change-another-value}

对于现有的提供方，只能更改密钥，以及启用或禁用该提供方。如需更改其他值，例如名称、作用域或 `--trust-email`，请移除该提供方，然后重新添加。重新添加的提供方会获得新的 ID，因此还要在提供方处更改回调地址。

### 移除提供方 {#remove-a-provider}

{{< callout type="warning" >}}
此操作会删除账户与该提供方之间的所有关联。使用相同设置的新提供方不会恢复这些关联。
{{< /callout >}}

```bash
leapmux admin idp remove <provider-id>
```

如果有用户没有其他登录方式，Hub 会拒绝此操作。请先使用 [`leapmux admin user reset-password`](/docs/self-hosting/admin-cli/#reset-a-password) 为这些用户逐一设置密码。使用 `--force` 时，该命令仍会移除提供方，这些用户将无法登录，直到他们恢复自己的账户或您重置其密码。

## 如果出现问题 {#if-something-goes-wrong}

### 提供方显示有关重定向地址的错误 {#the-provider-shows-an-error-about-the-redirect-address}

提供方处的回调地址与 Hub 发送的地址不同。请比较协议、主机、端口和 ID。`leapmux admin idp list` 会输出 ID。

如果地址以 `http://localhost` 开头，说明 Hub 不知道自己的公开地址。请设置 `public_url`，然后重试：

```bash
leapmux admin settings set public_url https://hub.example.com
```

### `add` 显示“issuer validation failed” {#add-says-issuer-validation-failed}

Hub 无法读取提供方的配置。请检查 `--issuer-url`，并确认 Hub 能够访问以下地址：

```bash
curl https://login.example.com/.well-known/openid-configuration
```

对于 Google 和 Apple，请省略 `--issuer-url`。

### 页面显示“sign-up is disabled; no existing account linked to this identity” {#the-page-says-sign-up-is-disabled-no-existing-account-linked-to-this-identity}

没有任何账户具有该用户的已验证电子邮件地址，并且账户注册已关闭。请执行以下操作之一。对于后两项操作，提供方需要使用 `--trust-email=true`，随后 Hub 会在用户下次登录时关联账户。

- **面向所有新用户：**\ 使用 `leapmux admin settings set signup_enabled true` 开放账户注册。
- **面向一个新用户：**\ 使用 `leapmux admin user create <username> --email <address> --email-verified` 创建账户。
- **对于没有电子邮件地址的账户，**\ 例如通过 `leapmux recover create-admin` 创建的首个管理员：使用 `leapmux admin user update <user> --email <address> --email-verified true` 添加地址。

### 页面显示提供方未返回电子邮件地址 {#the-page-says-that-the-provider-did-not-return-an-email-address}

缺少用于电子邮件地址的作用域，或者提供方未报告该用户的已验证地址。对于 GitHub，请保留 `user:email`；对于其他类型，请保留 `openid email`。OpenID Connect 提供方还必须发送值为 `true` 的声明 `email_verified`。

### “通过 Apple 登录”在几个月后失效 {#sign-in-with-apple-stopped-after-some-months}

客户端密钥已过期。请签发新的令牌，然后[更换密钥](#replace-a-client-secret)。

### 更改加密密钥后，所有通过提供方进行的登录都失败 {#every-sign-in-with-a-provider-fails-after-a-change-of-the-encryption-key}

运行中的 Hub 不知道新密钥。请重启 Hub。[轮换加密密钥](/docs/security/encryption-and-data/#rotate-the-encryption-key)给出了正确的顺序。

## 相关页面 {#related}

- [账户与已连接的应用](/docs/preferences/account/)从用户的角度介绍登录。
- [管理运行中的 Hub](/docs/self-hosting/admin-cli/) 提供用于管理账户和设置的命令。
- [应用授权](/docs/self-hosting/app-authorization/)介绍相反的方向，即由程序使用您的 Hub 上的账户。
