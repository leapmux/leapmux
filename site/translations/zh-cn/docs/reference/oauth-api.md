---
title: "OAuth API"
description: "LeapMux Hub 接受的所有 OAuth 2.1 请求：使用 PKCE 的授权码、设备授权、刷新、撤销、step-up，以及所有错误代码。"
type: docs
weight: 4
llms_full: false
source_blob: 1d660e99497ecfb46e9727913a21f2fab4630803
---

本页说明程序如何获取、续期和终止对 LeapMux Hub 账户的访问权限。如需编写您的第一个应用，请从[基于 LeapMux 构建应用](/docs/guides/build-an-app/)开始。管理员可以在[应用授权](/docs/self-hosting/app-authorization/)中找到有关应用的规则。

Hub 是一个 OAuth 2.1 授权服务器。它实现了 PKCE（RFC 7636）、原生应用（RFC 8252）、设备授权（RFC 8628）、撤销（RFC 7009）、动态注册（RFC 7591），以及 RFC 8414 和 RFC 9728 的元数据文档。

示例中使用的 Hub 是 `https://hub.example.com`。

## 选择流程 {#choose-a-flow}

| 目的 | 流程 |
| --- | --- |
| 程序可以在同一台电脑上打开浏览器，或者在 Web 服务器上运行时，获取访问权限 | [使用 PKCE 的授权码](#authorization-code-with-pkce) |
| 在没有浏览器的电脑上（例如服务器或容器）获取访问权限 | [设备授权](#device-authorization) |
| 使用已有的凭据执行敏感操作 | [Step-up](#step-up)（额外身份验证） |

```mermaid
sequenceDiagram
  autonumber
  participant App as 您的应用
  participant Browser as 用户的浏览器
  participant Hub as LeapMux Hub

  rect rgba(59, 130, 246, 0.08)
    note over App,Hub: 使用 PKCE 的授权码
    App->>Browser: 打开带有 code challenge 的 /oauth/authorize
    Browser->>Hub: 用户登录并允许应用
    Hub-->>Browser: 携带授权码重定向到应用
    Browser-->>App: code, state
    App->>Hub: POST /oauth/token（附授权码和 verifier）
    Hub-->>App: access_token, refresh_token
  end

  rect rgba(16, 185, 129, 0.08)
    note over App,Hub: 设备授权
    App->>Hub: POST /oauth/device-authorization
    Hub-->>App: device_code, user_code, verification_uri
    Browser->>Hub: 用户输入代码并允许应用
    loop 每 5 秒
      App->>Hub: POST /oauth/token（附设备代码）
      Hub-->>App: 先返回 authorization_pending，然后返回令牌
    end
  end
```

## 端点 {#endpoints}

| 端点 | 请求正文 | 调用方 |
| --- | --- | --- |
| `GET /.well-known/oauth-authorization-server` | | 任何人 |
| `GET /.well-known/oauth-protected-resource` | | 任何人 |
| `POST /oauth/register` | JSON，最大 16 KiB | 任何人，前提是 Hub 允许 |
| `GET /oauth/authorize` | | 用户的浏览器 |
| `POST /oauth/consent` | 表单 | Hub 的授权同意页面 |
| `POST /oauth/device-authorization` | 表单 | 应用 |
| `GET` 和 `POST /oauth/device` | 表单 | 用户的浏览器 |
| `POST /oauth/token` | 表单 | 应用 |
| `POST /oauth/step-up` | 表单（可选） | 应用，使用其访问令牌 |
| `GET /oauth/credential` | | 应用，使用其访问令牌 |
| `POST /oauth/revoke` | 表单 | 应用 |
| `GET /oauth/apps/<client-id>/icon` | | 授权同意页面，针对已验证的应用 |

“表单”是指 `application/x-www-form-urlencoded`。

**Hub 不发送 CORS 标头。**\ 跨源页面上的 JavaScript 无法调用这些端点或 API。对于 Web 应用，请使用 Confidential 应用，从您自己的服务器调用 Hub。

Hub 前面的代理必须放行 `/oauth/` 和 `/.well-known/`。

## 端点发现 {#discovery}

首先读取 `/.well-known/oauth-authorization-server`，并从中获取每个端点的地址。

- `code_challenge_methods_supported` 始终为 `["S256"]`。
- `response_types_supported` 始终为 `["code"]`。
- `authorization_response_iss_parameter_supported` 为 `false`。重定向中的响应不包含 `iss` 参数（RFC 9207）。
- 只有当 Hub 允许[动态注册](#dynamic-registration)时，`registration_endpoint` 才存在。

如果 Hub 不知道自己的地址，则返回 `503`。此时，管理员必须设置 `public_url`。

## 应用注册 {#app-registration}

每个请求都需要 `client_id`。[注册应用](/docs/preferences/account/#register-your-own-app)时即可获得它。

| 类型 | 客户端密钥（secret） | 用途 |
| --- | --- | --- |
| Public（`none`） | 无。由 PKCE 保护应用。 | 由用户安装的程序，例如命令或桌面应用 |
| Confidential（`client_secret_basic` 或 `client_secret_post`） | Hub 仅在注册时显示一次。 | 由您运行的服务器 |

Confidential 应用在每次调用 `/oauth/token`、`/oauth/device-authorization` 和 `/oauth/revoke` 时都要进行身份验证。它通过 HTTP Basic 发送客户端密钥，或者在表单中以 `client_secret` 发送。Public 应用不得发送客户端密钥，否则 Hub 会拒绝。

### 重定向地址 {#redirect-addresses}

Hub 在注册时检查以下规则：

- 最多 16 个地址，且不能重复。
- 每个地址都是绝对地址，不含 `#`、`*` 或换行符。
- 所有主机都使用 `https://`，但用户的电脑除外。在用户的电脑上，也可以使用 `http://127.0.0.1` 和 `http://localhost`。不能使用 IPv6 地址，例如 `http://[::1]`。
- 应用也可以使用自己的 URI 方案（scheme），例如 `com.example.app:/callback`。方案名称必须包含一个点，且地址不含主机。

授权时，地址必须与已注册的某个地址完全相同。但有一个例外（RFC 8252）：对于 `127.0.0.1` 和 `localhost`，任何端口都匹配。因此，请注册 `http://127.0.0.1/callback`，并使用一个空闲端口。

### 动态注册 {#dynamic-registration}

`POST /oauth/register` 无需管理员即可创建应用。它默认处于关闭状态，此时 Hub 返回 `403` `access_denied`。通过此端点创建的应用对所有人可见，并且处于未验证状态。它不能请求 `admin:` 权限，并且在管理员允许之前不能使用 step-up。

| 请求字段 | 必填 | 值 |
| --- | --- | --- |
| `client_name` | 是 | 授权同意页面上显示的名称，最多 128 字节 |
| `scope` | 是 | 应用可以请求的权限，以空格分隔 |
| `redirect_uris` | 使用 `authorization_code` 时 | 请参阅[重定向地址](#redirect-addresses)。 |
| `grant_types` | 否 | 默认值：`["authorization_code", "refresh_token"]`。第三个可用值为 `urn:ietf:params:oauth:grant-type:device_code`。 |
| `token_endpoint_auth_method` | 否 | `none`（默认值）、`client_secret_basic` 或 `client_secret_post` |
| `client_uri` | 否 | 应用的主页，最多 512 字节 |

响应为 `201`。其中会原样返回已接受的值，并附上 `client_id` 和 `client_id_issued_at`（Unix 时间，以秒为单位）；对于 Confidential 应用，还会附上 `client_secret`。响应中的 `scope` 还会列出所请求权限包含的其他权限。

## 使用 PKCE 的授权码 {#authorization-code-with-pkce}

1. 创建一个随机的 `code_verifier`，由 `A-Z a-z 0-9 - . _ ~` 中的 43 到 128 个字符组成，再创建一个随机的 `state`。
2. 在用户的浏览器中打开以下地址：

   ```text
   https://hub.example.com/oauth/authorize
     ?client_id=<client-id>
     &response_type=code
     &redirect_uri=<registered address>
     &state=<state>
     &code_challenge=<BASE64URL(SHA256(code_verifier))>
     &code_challenge_method=S256
     &scope=<permissions, separated by spaces>
     &installation_name=<name of this computer>
   ```

3. 用户登录，在 Hub 要求时验证身份，然后允许或拒绝该应用。随后，浏览器会打开您的重定向地址：

   ```text
   <redirect_uri>?code=<code>&state=<state>
   <redirect_uri>?error=access_denied&error_description=...&state=<state>
   ```

4. 检查 `state` 是否与您的值相同。
5. 在 {{< duration authorization-code-ttl >}}内用授权码换取令牌：

   ```text
   POST /oauth/token

   grant_type=authorization_code
   client_id=<client-id>
   code=<code>
   code_verifier=<code_verifier>
   redirect_uri=<the same address as in step 2>
   ```

   响应即为[令牌响应](#the-token-response)。

参数规则：

- `state`、`code_challenge` 和 `code_challenge_method=S256` 是必需的。
- `scope` 是可选的。如果省略，应用会请求其注册中的所有权限，但 `admin:` 权限和 `worker:setup` 除外。如需这些权限，请明确写出其名称。
- `installation_name` 是可选的，最多 128 字节。用户可以在 **Preferences → Apps** 中看到它。

如果 `client_id` 或 `redirect_uri` 无效，Hub 会显示错误页面，而不会重定向。

**授权码只能使用一次。**\ 如果有人使用正确的 verifier 再次发送已使用过的授权码，Hub 会返回 `invalid_grant`，并且还会终止首次兑换所得的凭据。因此，请勿重复此请求。如果未收到其响应，请从第 1 步重新开始。

## 设备授权 {#device-authorization}

此流程仅适用于面向整个 Hub 的应用。对于私有应用，Hub 返回 `400` `invalid_client`。应用必须具有授权类型 `urn:ietf:params:oauth:grant-type:device_code`。

1. 启动流程：

   ```text
   POST /oauth/device-authorization

   client_id=<client-id>
   scope=<permissions, optional>
   installation_name=<name of this computer, optional>
   ```

   | 响应字段 | 值 |
   | --- | --- |
   | `device_code` | 后续请求所用的机密信息。请勿显示。 |
   | `user_code` | 供用户输入的代码，例如 `ABC-DEF` |
   | `verification_uri` | 用户输入代码的页面 |
   | `verification_uri_complete` | 同一页面，但已填入代码 |
   | `expires_in` | `600` 秒 |
   | `interval` | `5` 秒 |

2. 向用户显示 `verification_uri` 和 `user_code`。
3. 每隔 `interval` 秒请求一次令牌：

   ```text
   POST /oauth/token

   grant_type=urn:ietf:params:oauth:grant-type:device_code
   client_id=<client-id>
   device_code=<device_code>
   ```

在应用收到令牌之前，Hub 返回 `400` 和以下代码之一：

| `error` | 处理方法 |
| --- | --- |
| `authorization_pending` | 继续。 |
| `slow_down` | 将两次请求之间的间隔延长 5 秒，然后继续。 |
| `access_denied` | 停止。用户已拒绝。 |
| `expired_token` | 停止。在 {{< duration device-code-ttl >}}内无人答复。 |
| `invalid_grant` | 停止，然后重新开始。该代码已被使用，或者 Hub 无法识别它。Hub 重启也会终止所有未完成的请求。 |

## 令牌响应 {#the-token-response}

```json
{
  "access_token": "lmx_a...",
  "token_type": "Bearer",
  "refresh_token": "lmx_a...",
  "expires_in": 3600,
  "refresh_expires_in": 7776000,
  "scope": "workspace:read worker:read",
  "token_id": "...",
  "user_id": "...",
  "username": "alice"
}
```

- `expires_in` 和 `refresh_expires_in` 以秒为单位。
- `scope` 列出该凭据当前可以执行的操作，即用户允许的权限，并受应用注册的限制。管理员可以随时缩小应用注册的权限范围。

在标头 `Authorization: Bearer <access_token>` 中发送访问令牌。Hub 不接受放在地址或表单中的访问令牌。

## 刷新访问令牌 {#refresh-a-token}

```text
POST /oauth/token

grant_type=refresh_token
client_id=<client-id>
refresh_token=<refresh_token>
scope=<optional, to give up permissions>
```

响应的字段与令牌响应相同，但不包含 `user_id` 和 `username`。请保留首次响应中的这两个值。

- **每次刷新都会获得一个新的刷新令牌。**\ 请先保存新的刷新令牌，再使用新的访问令牌。旧的刷新令牌随即失效。
- **如果请求的响应丢失，可以重复该请求。**\ 在 60 秒内，使用同一个旧的刷新令牌会再次获得相同的新令牌。
- **60 秒后，使用旧的刷新令牌会被视为盗用。**\ 此时 Hub 会终止该凭据。因此，切勿在两台电脑上使用同一个刷新令牌。
- **`scope` 只能移除权限。**\ 如需更多权限，请发起新的授权。
- **凭据有使用期限。**\ 如果 {{< duration refresh-token >}}内未刷新，凭据就会失效；无论是否刷新，凭据最迟都会在用户允许后 {{< duration absolute-cap >}}失效。此后，Hub 返回 `invalid_grant`。

## 查看凭据信息 {#describe-a-credential}

应用使用访问令牌调用 `GET /oauth/credential`，即可了解其凭据的信息。此操作不需要任何权限。

| 字段 | 值 |
| --- | --- |
| `token_id`、`client_id` | 该凭据，以及持有它的应用 |
| `user_id` | 账户 |
| `username` | 仅在具有 `account:read` 权限时提供。 |
| `scope` | 权限 |
| `expires_in` | 距离访问令牌失效的秒数 |

## 撤销凭据 {#revoke-a-credential}

```text
POST /oauth/revoke

token=<access or refresh token>
client_id=<client-id>
```

Hub 会终止该凭据，因此访问令牌和刷新令牌都会失效。它返回 `200` 和空的响应正文。对于无法识别的令牌，它同样返回 `200`，使任何人都无法借此试探令牌。

在以下情况下，Hub 会拒绝请求：

- `400` `invalid_request`：缺少 `token`，或者 Public 应用缺少 `client_id`。
- `400` `invalid_grant`：该令牌属于另一个 Public 应用。
- `401` `invalid_client`：客户端密钥错误或缺失，或者该令牌属于另一个 Confidential 应用。

## Step-up {#step-up}

敏感操作需要[权限提升](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)：用户必须在浏览器中再次证明自己的身份。如果没有权限提升，API 会返回 `400`、代码 `failed_precondition` 和标头 `Leapmux-Elevation-Required: 1`。如果[应用注册允许 step-up](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation)，应用就可以请求权限提升。应用不会获得新令牌，而是由其现有凭据获得权限提升，有效期为 {{< duration elevation-window >}}。每次敏感操作都会延长这一时间，总计最长 {{< duration elevation-cap >}}。

应用无法借助 step-up 执行[六项管理员操作](/docs/security/authentication/#elevation-on-the-command-line)，例如创建账户。对于这些操作，响应中没有上述标头。

具体方式取决于应用获得凭据的途径。

**凭据通过设备代码获得，或由管理员签发时：**

1. 在 `Authorization` 标头中附上访问令牌，发送 `POST /oauth/step-up`。响应的字段与[设备授权](#device-authorization)相同。
2. 向用户显示页面和代码。
3. 使用设备代码向 `/oauth/token` 发送请求，直到响应为 `{"elevated": true}`。
4. 重复之前的操作。

**凭据通过授权码获得时：**

1. 按照[使用 PKCE 的授权码](#authorization-code-with-pkce)中的方式打开 `/oauth/authorize`，但不带 `scope`，并加上 `step_up=token:<token_id>`。
2. 在 `/oauth/token` 兑换授权码。同时在 `Authorization` 标头中发送该凭据的访问令牌。在这里，Confidential 应用通过表单发送其客户端密钥。
3. 响应为 `{"elevated": true}`。重复之前的操作。

`/oauth/token` 对 step-up 代码的响应：

| 响应 | 含义 |
| --- | --- |
| `401` `invalid_token` | 访问令牌缺失或无效。代码仍然有效，因此可以重试。 |
| `400` `invalid_grant` | 访问令牌属于另一个凭据，或者该凭据已失效。 |

`/oauth/step-up` 的响应：

| 响应 | 含义 |
| --- | --- |
| `401` `invalid_token` | 访问令牌缺失、错误或已失效。 |
| `403` `unauthorized_client` | 该应用无权使用 step-up。 |
| `400` `browser_step_up_required` | 该凭据来自授权码。请使用第二种方式。 |
| `400` `unsupported_credential` | Worker 为其标签页保存的凭据无法获得权限提升。 |

LeapMux Desktop 以相同的方式为其会话请求权限提升，使用的参数为 `step_up=session:<session_id>`。它的登录码会换得会话 Cookie 和 `{"signed_in": true}`，而不是令牌。

## 错误 {#errors}

大多数错误采用 JSON 格式，与 RFC 6749 一致：

```json
{ "error": "invalid_grant", "error_description": "code expired or already consumed" }
```

| 状态码 | 响应正文 | 出现条件 |
| --- | --- | --- |
| `400` | JSON，包含 `invalid_request`、`invalid_grant`、`invalid_scope`、`unauthorized_client`、`unsupported_grant_type`，或上述表格中的某个代码 | 请求无法按原样处理。 |
| `400` | JSON，包含 `invalid_client_metadata` 或 `invalid_redirect_uri` | `/oauth/register` 拒绝某个字段。 |
| `400` | 文本 | 表单格式错误，或者 `/oauth/device` 上的代码无法识别。 |
| `401` | JSON，包含 `invalid_client` 或 `invalid_token`，以及标头 `WWW-Authenticate` | 应用或访问令牌未被接受。 |
| `401` | 文本，`not authenticated` | 在未登录的情况下，向 `/oauth/consent` 或 `/oauth/device` 发送 `POST`。 |
| `403` | JSON，包含 `access_denied` 或 `unauthorized_client` | 注册已关闭，或者应用无权使用 step-up。 |
| `403` | 页面或文本 | 用户必须先验证身份，或者无权授予 `admin:` 权限。 |
| `405` | 文本，`method not allowed` | HTTP 方法错误。 |
| `413` | JSON，包含 `invalid_client_metadata` | 注册请求大于 16 KiB。 |
| `429` | JSON，包含 `slow_down` | 来自同一 IP 地址的请求过多。对于所有不需要在浏览器中登录的 `/oauth/` 端点，Hub 在 10 分钟内总共允许 600 次请求。 |
| `500` | 文本，`internal server error` | Hub 内部发生故障。请重试。 |
| `503` | JSON，包含 `server_error` | Hub 不知道自己的地址。 |

`/oauth/authorize` 的错误会以 `error` 和 `error_description` 的形式发送到您的重定向地址，但 `client_id` 或 `redirect_uri` 错误时除外。除上述代码外，`error` 还可能是 `access_denied` 或 `unsupported_response_type`。

## 相关页面 {#related}

- [基于 LeapMux 构建应用](/docs/guides/build-an-app/)：完整演示这些请求的使用过程。
- [应用授权](/docs/self-hosting/app-authorization/)：列出所有权限。
- [撤销访问权限](/docs/security/end-access/)：说明用户如何终止您的应用的访问权限。
