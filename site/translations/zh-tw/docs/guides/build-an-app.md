---
title: "以 LeapMux 為基礎開發應用程式"
description: "註冊應用程式、在使用者同意後取得權杖，並使用 curl 對 LeapMux Hub 發出第一個呼叫。接著了解哪些功能可以透過 HTTPS 使用，哪些不行。"
type: docs
weight: 8
source_blob: a616653965c2113bfdae0564d8ca0728180a3639
---

本指南會帶您從零開始，做出一個能成功發出呼叫的應用程式：列出使用者的工作空間。過程只使用 `curl` 與 `openssl`，因此您可以看到每個請求。

如果只是您自己使用的指令碼，則不需要應用程式。請在指令碼中使用 [`leapmux` 命令](/docs/cli/cli-guide/)。只有當其他人要允許您的程式使用其 LeapMux 帳號時，才需要應用程式。

LeapMux 尚未推出穩定版。新版本可能會變更本頁的呼叫方式。

## 開始之前 {#before-you-start}

- 可以在瀏覽器中開啟的 Hub。您也可以使用自己的電腦：執行 `leapmux up`，並以 `http://localhost:4327` 作為位址。Solo 模式的 LeapMux Desktop 預設沒有這類位址。
- 該 Hub 上的帳號。
- 可以使用 `curl` 與 `openssl` 的 shell。

## 1. 註冊應用程式 {#1-register-the-app}

1. 在 LeapMux 中開啟 **Preferences → Apps**，然後按一下 **Register an App**。
2. 輸入名稱，例如 `My first app`。
3. 在重新導向位址的欄位中，輸入 `http://127.0.0.1/callback`。請省略連接埠：對於 `127.0.0.1` 與 `localhost`，LeapMux 接受任何連接埠，因此您的應用程式每次啟動時都可以使用未占用的連接埠。對於其他所有主機，位址必須完全相符，包括連接埠。
4. 將類型保持為 **Public**，然後選取 `workspace:read` 與 `worker:read` 權限。
5. 按一下 **Register**，並在 LeapMux 要求時確認您的身分。

應用程式會出現在清單中。名稱下方會顯示用戶端 ID，也就是一長串英文字母與數字。請複製該 ID。

## 2. 要求權限 {#2-ask-for-permission}

替換前兩個值，然後在 shell 中執行下列內容：

```bash
HUB=https://hub.example.com
CLIENT_ID=<your-client-id>

REDIRECT=http://127.0.0.1:8976/callback
VERIFIER=$(openssl rand -hex 32)
CHALLENGE=$(printf '%s' "$VERIFIER" | openssl dgst -sha256 -binary | openssl base64 -A | tr '+/' '-_' | tr -d '=')
STATE=$(openssl rand -hex 16)

echo "$HUB/oauth/authorize?response_type=code&client_id=$CLIENT_ID&redirect_uri=$REDIRECT&state=$STATE&code_challenge=$CHALLENGE&code_challenge_method=S256"
```

1. 在瀏覽器中開啟所顯示的位址。LeapMux 可能會先要求您登入或確認身分，接著顯示應用程式的名稱，並標示這兩項權限。
2. 按一下 **Allow**。
3. 瀏覽器現在會顯示錯誤，因為沒有程式接聽連接埠 8976。這是正常的結果。實際的應用程式會接聽該連接埠。請查看網址列：

   ```text
   http://127.0.0.1:8976/callback?code=2gNL67mf...&state=9f1c...
   ```

4. 複製 `code=` 與 `&state` 之間的文字。您必須在 {{< duration authorization-code-ttl >}}內完成下一個步驟。

實際的應用程式還會檢查 `state` 是否與先前傳送的值相同。

## 3. 取得權杖 {#3-get-a-token}

```bash
CODE=<the-code-that-you-copied>

curl -sS "$HUB/oauth/token" \
  -d grant_type=authorization_code \
  -d client_id="$CLIENT_ID" \
  -d code="$CODE" \
  -d code_verifier="$VERIFIER" \
  -d redirect_uri="$REDIRECT"
```

回應為 JSON 格式。請複製 `access_token` 的值，也就是存取權杖（token）。該值以 `lmx_a` 開頭，有效期間為 {{< duration access-token >}}。`refresh_token` 可以用來取得新的權杖，做法請參閱[重新整理權杖](/docs/reference/oauth-api/#refresh-a-token)。

## 4. 發出呼叫 {#4-make-a-call}

```bash
TOKEN=<your-access-token>

curl -sS "$HUB/leapmux.v1.WorkspaceService/ListWorkspaces" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{}'
```

您會看到自己未封存的工作空間：

```json
{"workspaces":[{"id":"6Je27Zdn...","createdBy":"UB6oYRKf...","archiveState":"WORKSPACE_ARCHIVE_STATE_ACTIVE","createdAt":"2026-12-22T09:03:14.744Z"}]}
```

回應中沒有標題，因為[只有 Worker 會保存標題](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)。Worker 會透過加密連線，以 `ListWorkspaceInfo` 方法傳回標題。只要您有一個 Worker 在線上，`leapmux workspace list` 命令就會為您完成這項操作。

每個呼叫都採用下列形式（[Connect 通訊協定](https://connectrpc.com/docs/protocol/)）：

- **方法：**\ 一律為 `POST`。
- **路徑：**\ `/leapmux.v1.<Service>/<Method>`。[`proto/leapmux/v1`](https://github.com/leapmux/leapmux/tree/main/proto/leapmux/v1) 中的檔案列出所有服務、方法與欄位。
- **主體：**\ 包含請求欄位的 JSON 物件。不需要任何欄位時，請傳送 `{}`。空白的主體會造成錯誤。
- **回應：**\ 使用 `createdAt` 這類名稱的 JSON 物件。空的欄位不會出現，因此沒有工作空間的帳號會傳回 `{}`。64 位元的數字以字串表示。

您也可以使用適合您程式語言的 Connect 程式庫，從這些檔案產生具型別的用戶端。

## 可以透過 HTTPS 使用的功能 {#what-works-over-https}

Hub 只會回應可以自行處理的呼叫。代理程式、終端機與檔案位於 Worker 上，程式只能透過端對端加密連線存取這些項目。

| 權限 | 透過 HTTPS | 透過加密連線 |
| --- | --- | --- |
| `account:read`、`account:write` | 帳號的個人資料與偏好設定 | 無 |
| `workspace:read`、`workspace:write` | 工作空間、版面配置，以及現有的分頁 | 工作空間的標題、通知，以及分頁的狀態文字 |
| `worker:read` | Worker 清單，以及哪些 Worker 在線上 | Worker 的名稱與系統，以及加密連線本身 |
| `worker:admin` | 註冊金鑰，以及移除 Worker | 重新命名、重新啟動，以及透過 SSH 連線的機器 |
| `memory:read`、`memory:write` | 無 | [共享記憶](/docs/workspace/shared-memory/)與角色 |
| `automation:read`、`automation:write` | 無 | [自動化](/docs/automations/)、其事件與其執行 |
| `agent:*`、`artifact:*`、`browser:*`、`file:*`、`terminal:*` | 關閉該類型的分頁，須同時具備 `workspace:write` 與 `worker:read` | 其他所有功能 |
| `computer:*` | 無 | 所有功能 |
| `git:*`、`tunnel:open`、`worker:exec`、`worker:setup` | 無 | 所有功能 |
| `admin:*` | 所有功能，但不包括建立帳號等 [6 項操作](/docs/security/authentication/#elevation-on-the-command-line)。使用者必須是管理員，且大多數呼叫需要 [step-up（額外身分驗證）](/docs/reference/oauth-api/#step-up)。 | |

LeapMux 沒有提供適用於加密連線的用戶端程式庫。若要發出這些呼叫，請讓您的應用程式使用該使用者的權杖啟動 [`leapmux` 命令](/docs/cli/cli-guide/)。請在 LeapMux 之外的 shell 中執行下列範例。第一行會為應用程式指定一個資料夾，用來存放應用程式自己的設定與登入資訊：

```bash
export LEAPMUX_CONTROL_CONFIG_DIR="$PWD/leapmux-app"
printf '%s' "$TOKEN" | leapmux auth login --hub "$HUB" --with-token
leapmux worker list
```

您會看到該使用者的 Worker。Worker 的名稱透過加密連線傳送，而 `worker:read` 允許此操作。`leapmux agent list` 之類的命令還需要 `agent:read`。登入狀態會在存取權杖到期時結束，因此每次重新整理存取權杖後都要重新登入。

[`leapmux rpc`](/docs/reference/commands/auth-and-session/) 可以直接呼叫 Worker 的單一方法。

## 如果發生問題 {#if-something-goes-wrong}

| 回應 | 原因 |
| --- | --- |
| `401` 與 `unauthenticated` | 權杖錯誤或已失效。請重新整理存取權杖。 |
| `403` 與 `this app was not granted the ... permission` | 使用者未允許此權限，或註冊資料中沒有此權限。請使用正確的權限，從步驟 2 重新開始。 |
| `403` 與 `this app's authorization does not cover ...` | [任何應用程式都無法執行此操作。](/docs/security/authentication/#what-an-app-can-never-do) |
| `200` 與 HTML 頁面 | Hub 沒有此方法。請檢查拼字。如果是 Worker 的方法，請使用加密連線。 |
| 步驟 3 出現 `invalid_grant` | 授權碼產生後已超過 {{< duration authorization-code-ttl >}}、已使用過，或屬於另一個 `VERIFIER`。請從步驟 2 重新開始。 |

## 後續步驟 {#next-steps}

- 若要查看所有請求，以及適用於無瀏覽器電腦的流程，請參閱 [OAuth API](/docs/reference/oauth-api/)。
- 若要了解各項權限，以及管理員如何讓所有人使用您的應用程式，請參閱[應用程式授權](/docs/self-hosting/app-authorization/)。
- 如需使用 `leapmux` 命令等待代理程式的方法，請參閱[等待代理程式、終端機與事件](/docs/cli/waits-and-events/)。
