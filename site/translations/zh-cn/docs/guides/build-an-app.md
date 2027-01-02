---
title: "基于 LeapMux 构建应用"
description: "注册应用，在用户许可后获取令牌，并使用 curl 首次调用 LeapMux Hub。然后了解哪些操作可以通过 HTTPS 完成，哪些不可以。"
type: docs
weight: 8
source_blob: a616653965c2113bfdae0564d8ca0728180a3639
---

本指南带您从零开始完成一次成功的调用：构建一个列出用户工作空间的应用。整个过程只使用 `curl` 和 `openssl`，因此您可以看到每一个请求。

您自己的脚本不需要应用。请在脚本中使用 [`leapmux` 命令](/docs/cli/cli-guide/)。如果您的程序要在他人允许后使用他们的 LeapMux 账户，则需要应用。

LeapMux 尚未发布稳定版。新版本可能会更改本页中的调用。

## 开始之前 {#before-you-start}

- 一个可以在浏览器中打开的 Hub。它可以在您自己的电脑上：运行 `leapmux up`，并使用 `http://localhost:4327` 作为地址。以 Solo 模式运行的 LeapMux Desktop 默认没有这样的地址。
- 该 Hub 上的一个账户。
- 一个可以使用 `curl` 和 `openssl` 的 shell。

## 1. 注册应用 {#1-register-the-app}

1. 在 LeapMux 中，打开 **Preferences → Apps**，然后点击 **Register an App**。
2. 输入名称，例如 `My first app`。
3. 在重定向地址的输入框中，输入 `http://127.0.0.1/callback`。不要填写端口：对于 `127.0.0.1` 和 `localhost`，LeapMux 接受所有端口，因此您的应用每次启动时都可以使用一个空闲端口。对于其他任何主机，地址必须完全匹配，包括端口。
4. 保持类型为 **Public**，然后选择权限 `workspace:read` 和 `worker:read`。
5. 点击 **Register**，并在 LeapMux 要求时验证您的身份。

应用会显示在列表中。在应用名称下方，您会看到客户端 ID，即一个由字母和数字组成的长字符串。复制该 ID。

## 2. 请求权限 {#2-ask-for-permission}

替换前两个值，然后在 shell 中运行以下命令：

```bash
HUB=https://hub.example.com
CLIENT_ID=<your-client-id>

REDIRECT=http://127.0.0.1:8976/callback
VERIFIER=$(openssl rand -hex 32)
CHALLENGE=$(printf '%s' "$VERIFIER" | openssl dgst -sha256 -binary | openssl base64 -A | tr '+/' '-_' | tr -d '=')
STATE=$(openssl rand -hex 16)

echo "$HUB/oauth/authorize?response_type=code&client_id=$CLIENT_ID&redirect_uri=$REDIRECT&state=$STATE&code_challenge=$CHALLENGE&code_challenge_method=S256"
```

1. 在浏览器中打开输出的地址。LeapMux 可能会先要求您登录或验证身份。然后，它会显示应用的名称，并标出这两项权限。
2. 点击 **Allow**。
3. 浏览器现在会显示错误，因为没有程序监听端口 8976。这是正常现象。真正的应用会监听该端口。查看地址栏：

   ```text
   http://127.0.0.1:8976/callback?code=2gNL67mf...&state=9f1c...
   ```

4. 复制 `code=` 与 `&state` 之间的文本。您必须在 {{< duration authorization-code-ttl >}}内完成下一步。

真正的应用还会检查 `state` 是否等于它所发送的值。

## 3. 获取令牌 {#3-get-a-token}

```bash
CODE=<the-code-that-you-copied>

curl -sS "$HUB/oauth/token" \
  -d grant_type=authorization_code \
  -d client_id="$CLIENT_ID" \
  -d code="$CODE" \
  -d code_verifier="$VERIFIER" \
  -d redirect_uri="$REDIRECT"
```

响应为 JSON 格式。复制 `access_token` 的值。该值以 `lmx_a` 开头，有效期为 {{< duration access-token >}}。`refresh_token` 用于获取新的访问令牌，具体方法请参阅[刷新访问令牌](/docs/reference/oauth-api/#refresh-a-token)。

## 4. 发起调用 {#4-make-a-call}

```bash
TOKEN=<your-access-token>

curl -sS "$HUB/leapmux.v1.WorkspaceService/ListWorkspaces" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{}'
```

您会看到自己未归档的工作空间：

```json
{"workspaces":[{"id":"6Je27Zdn...","createdBy":"UB6oYRKf...","archiveState":"WORKSPACE_ARCHIVE_STATE_ACTIVE","createdAt":"2026-12-22T09:03:14.744Z"}]}
```

响应中没有标题，因为[只有 Worker 保存标题](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)。Worker 通过加密通道返回标题，对应的方法是 `ListWorkspaceInfo`。只要您有一个 Worker 在线，`leapmux workspace list` 命令就会为您完成此操作。

每个调用都采用以下形式（[Connect 协议](https://connectrpc.com/docs/protocol/)）：

- **方法：**\ 始终为 `POST`。
- **路径：**\ `/leapmux.v1.<Service>/<Method>`。[`proto/leapmux/v1`](https://github.com/leapmux/leapmux/tree/main/proto/leapmux/v1) 中的文件列出了所有服务、方法和字段。
- **正文：**\ 包含请求字段的 JSON 对象。不需要任何字段时，发送 `{}`。正文为空会导致错误。
- **响应：**\ JSON 对象，字段名采用 `createdAt` 这样的形式。空字段会被省略，因此没有工作空间的账户返回 `{}`。64 位数字以字符串形式表示。

您还可以使用适用于您的编程语言的 Connect 库，根据这些文件生成带类型的客户端。

## 可以通过 HTTPS 完成的操作 {#what-works-over-https}

Hub 只响应它自己能够处理的调用。智能体、终端和文件都在 Worker 上，程序只能通过端到端加密通道访问它们。

| 权限 | 通过 HTTPS | 通过加密通道 |
| --- | --- | --- |
| `account:read`、`account:write` | 账户的个人资料和偏好设置 | 无 |
| `workspace:read`、`workspace:write` | 工作空间、布局，以及存在哪些标签页 | 工作空间的标题、通知，以及标签页的状态文本 |
| `worker:read` | Worker 列表，以及哪些 Worker 在线 | Worker 的名称和系统，以及通道本身 |
| `worker:admin` | 注册密钥，以及移除 Worker | 重命名、重启，以及通过 SSH 连接的机器 |
| `memory:read`、`memory:write` | 无 | [共享记忆](/docs/workspace/shared-memory/)和角色 |
| `automation:read`、`automation:write` | 无 | [自动化](/docs/automations/)、其事件及其运行 |
| `agent:*`、`artifact:*`、`browser:*`、`file:*`、`terminal:*` | 关闭此类型的标签页，同时需要 `workspace:write` 和 `worker:read` | 其他所有操作 |
| `computer:*` | 无 | 所有操作 |
| `git:*`、`tunnel:open`、`worker:exec`、`worker:setup` | 无 | 所有操作 |
| `admin:*` | 所有操作，但创建账户等[六项操作](/docs/security/authentication/#elevation-on-the-command-line)除外。用户必须是管理员，并且大多数调用需要 [step-up](/docs/reference/oauth-api/#step-up)（额外身份验证）。 | |

LeapMux 没有用于加密通道的客户端库。对于这些调用，请让您的应用使用该用户的令牌启动 [`leapmux` 命令](/docs/cli/cli-guide/)。请在 LeapMux 之外的 shell 中运行以下示例。第一行为应用指定一个文件夹，用于存放应用自己的设置和登录信息：

```bash
export LEAPMUX_CONTROL_CONFIG_DIR="$PWD/leapmux-app"
printf '%s' "$TOKEN" | leapmux auth login --hub "$HUB" --with-token
leapmux worker list
```

您会看到该用户的 Worker。Worker 的名称通过加密通道传输，`worker:read` 允许此操作。`leapmux agent list` 等命令还需要 `agent:read`。登录状态会随访问令牌一起失效，因此每次刷新令牌后都要重新登录。

[`leapmux rpc`](/docs/reference/commands/auth-and-session/) 可以直接调用 Worker 的某个方法。

## 如果出现问题 {#if-something-goes-wrong}

| 响应 | 原因 |
| --- | --- |
| `401`，其中包含 `unauthenticated` | 令牌错误或已失效。请刷新令牌。 |
| `403`，其中包含 `this app was not granted the ... permission` | 用户没有允许此权限，或者应用的注册信息中没有此权限。请使用正确的权限从第 2 步重新开始。 |
| `403`，其中包含 `this app's authorization does not cover ...` | [任何应用都无法执行此操作。](/docs/security/authentication/#what-an-app-can-never-do) |
| `200`，内容为 HTML 页面 | Hub 没有此方法。请检查拼写。对于 Worker 的方法，请使用加密通道。 |
| 第 3 步中出现 `invalid_grant` | 授权码的生成时间已超过 {{< duration authorization-code-ttl >}}，或者授权码已被使用，或属于另一个 `VERIFIER`。请从第 2 步重新开始。 |

## 后续步骤 {#next-steps}

- [OAuth API](/docs/reference/oauth-api/) 列出了所有请求，以及适用于没有浏览器的电脑的流程。
- [应用授权](/docs/self-hosting/app-authorization/)说明了每项权限，以及管理员如何将您的应用提供给所有人使用。
- [等待智能体、终端和事件](/docs/cli/waits-and-events/)介绍了如何使用 `leapmux` 命令等待智能体。
