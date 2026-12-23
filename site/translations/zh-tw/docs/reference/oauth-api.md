---
title: "OAuth API"
description: "LeapMux Hub 接受的所有 OAuth 2.1 請求：使用 PKCE 的授權碼、裝置授權、重新整理、撤銷、step-up（額外身分驗證），以及所有錯誤代碼。"
type: docs
weight: 4
llms_full: false
source_blob: 1d660e99497ecfb46e9727913a21f2fab4630803
---

本頁規範程式如何取得、更新與終止對 LeapMux Hub 帳號的存取權。若要撰寫您的第一個應用程式，請從[以 LeapMux 為基礎開發應用程式](/docs/guides/build-an-app/)開始。管理員如需應用程式的相關規則，請參閱[應用程式授權](/docs/self-hosting/app-authorization/)。

Hub 是 OAuth 2.1 授權伺服器，實作了 PKCE（RFC 7636）、原生應用程式（RFC 8252）、裝置授權（RFC 8628）、撤銷（RFC 7009）、動態註冊（RFC 7591），以及 RFC 8414 與 RFC 9728 的中繼資料文件。

範例中使用的 Hub 為 `https://hub.example.com`。

## 選擇流程 {#choose-a-flow}

| 目的 | 流程 |
| --- | --- |
| 為可以在同一台電腦上開啟瀏覽器，或在網頁伺服器上執行的程式取得存取權 | [使用 PKCE 的授權碼](#authorization-code-with-pkce) |
| 在沒有瀏覽器的電腦（例如伺服器或容器）上取得存取權 | [裝置授權](#device-authorization) |
| 使用您已有的認證資訊執行敏感操作 | [Step-up（額外身分驗證）](#step-up) |

```mermaid
sequenceDiagram
  autonumber
  participant App as 您的應用程式
  participant Browser as 使用者的瀏覽器
  participant Hub as LeapMux Hub

  rect rgba(59, 130, 246, 0.08)
    note over App,Hub: 使用 PKCE 的授權碼
    App->>Browser: 開啟 /oauth/authorize 並附上 code challenge
    Browser->>Hub: 使用者登入並允許應用程式
    Hub-->>Browser: 附上授權碼並重新導向至應用程式
    Browser-->>App: code、state
    App->>Hub: POST /oauth/token 並附上授權碼與 verifier
    Hub-->>App: access_token、refresh_token
  end

  rect rgba(16, 185, 129, 0.08)
    note over App,Hub: 裝置授權
    App->>Hub: POST /oauth/device-authorization
    Hub-->>App: device_code、user_code、verification_uri
    Browser->>Hub: 使用者輸入代碼並允許應用程式
    loop 每 5 秒
      App->>Hub: POST /oauth/token 並附上裝置代碼
      Hub-->>App: authorization_pending，之後為權杖
    end
  end
```

## 端點 {#endpoints}

| 端點 | 主體 | 呼叫者 |
| --- | --- | --- |
| `GET /.well-known/oauth-authorization-server` | | 所有人 |
| `GET /.well-known/oauth-protected-resource` | | 所有人 |
| `POST /oauth/register` | JSON，最多 16 KiB | 所有人（如果 Hub 允許） |
| `GET /oauth/authorize` | | 使用者的瀏覽器 |
| `POST /oauth/consent` | 表單 | Hub 的同意頁面 |
| `POST /oauth/device-authorization` | 表單 | 應用程式 |
| `GET` 與 `POST /oauth/device` | 表單 | 使用者的瀏覽器 |
| `POST /oauth/token` | 表單 | 應用程式 |
| `POST /oauth/step-up` | 表單（選用） | 應用程式，使用其存取權杖（access token） |
| `GET /oauth/credential` | | 應用程式，使用其存取權杖 |
| `POST /oauth/revoke` | 表單 | 應用程式 |
| `GET /oauth/apps/<client-id>/icon` | | 同意頁面，適用於已驗證的應用程式 |

「表單」是指 `application/x-www-form-urlencoded`。

**Hub 不會傳送 CORS 標頭。**\ 其他來源（origin）的頁面上的 JavaScript 無法呼叫這些端點或 API。對於網頁應用程式，請使用 Confidential 應用程式，從您自己的伺服器呼叫 Hub。

Hub 前方的代理伺服器必須允許 `/oauth/` 與 `/.well-known/` 通過。

## 端點探索 {#discovery}

請先讀取 `/.well-known/oauth-authorization-server`，並從中取得每個端點的位址。

- `code_challenge_methods_supported` 一律為 `["S256"]`。
- `response_types_supported` 一律為 `["code"]`。
- `authorization_response_iss_parameter_supported` 為 `false`。重新導向中的回應沒有 `iss` 參數（RFC 9207）。
- 只有在 Hub 允許[動態註冊](#dynamic-registration)時，`registration_endpoint` 才會存在。

如果 Hub 不知道自己的位址，就會回應 `503`。此時，管理員必須設定 `public_url`。

## 應用程式註冊 {#app-registration}

每個請求都需要 `client_id`。您可以在[註冊應用程式](/docs/preferences/account/#register-your-own-app)時取得。

| 類型 | 密鑰 | 用途 |
| --- | --- | --- |
| Public（`none`） | 無。應用程式由 PKCE 保護。 | 供使用者安裝的程式，例如命令或桌面應用程式 |
| Confidential（`client_secret_basic` 或 `client_secret_post`） | Hub 只會在註冊時顯示一次。 | 由您執行的伺服器 |

Confidential 應用程式每次呼叫 `/oauth/token`、`/oauth/device-authorization` 與 `/oauth/revoke` 時，都會進行驗證。應用程式會使用 HTTP Basic 傳送密鑰，或在表單中以 `client_secret` 傳送。Public 應用程式不得傳送密鑰，否則 Hub 會拒絕。

### 重新導向位址 {#redirect-addresses}

Hub 會在註冊時檢查下列規則：

- 最多 16 個位址，不得重複。
- 每個位址都必須是絕對位址，不得包含 `#`、`*` 或換行字元。
- 所有主機都必須使用 `https://`，但使用者的電腦除外。在使用者的電腦上，也可以使用 `http://127.0.0.1` 與 `http://localhost`。無法使用 IPv6 位址，例如 `http://[::1]`。
- 應用程式也可以使用自己的 URI 配置（scheme），例如 `com.example.app:/callback`。該 scheme 必須包含句點，且位址中不含主機。

授權時，位址必須與已註冊的位址完全相同。只有一個例外（RFC 8252）：對於 `127.0.0.1` 與 `localhost`，任何連接埠都視為相符。因此，請註冊 `http://127.0.0.1/callback`，並使用未占用的連接埠。

### 動態註冊 {#dynamic-registration}

`POST /oauth/register` 不需要管理員即可建立應用程式。此功能預設為停用，此時 Hub 會回應 `403` `access_denied`。透過此端點建立的應用程式對所有人都可見，且處於未驗證狀態。這類應用程式無法要求 `admin:` 權限，而且在管理員允許之前，也無法使用 step-up。

| 請求的欄位 | 必要 | 值 |
| --- | --- | --- |
| `client_name` | 是 | 同意頁面上的名稱，最多 128 個位元組。 |
| `scope` | 是 | 應用程式可以要求的權限，以空格分隔。 |
| `redirect_uris` | 使用 `authorization_code` 時 | 請參閱[重新導向位址](#redirect-addresses)。 |
| `grant_types` | 否 | 預設值：`["authorization_code", "refresh_token"]`。第三個值為 `urn:ietf:params:oauth:grant-type:device_code`。 |
| `token_endpoint_auth_method` | 否 | `none`（預設）、`client_secret_basic` 或 `client_secret_post`。 |
| `client_uri` | 否 | 應用程式的首頁，最多 512 個位元組。 |

回應為 `201`。回應會原樣傳回已接受的值，並加入 `client_id`、`client_id_issued_at`（以秒為單位的 Unix 時間），如果是 Confidential 應用程式，還會加入 `client_secret`。回應中的 `scope` 也會列出由其他權限所包含的權限。

## 使用 PKCE 的授權碼 {#authorization-code-with-pkce}

1. 建立隨機的 `code_verifier`，長度為 43 至 128 個字元，字元取自 `A-Z a-z 0-9 - . _ ~`，並建立隨機的 `state`。
2. 在使用者的瀏覽器中開啟下列位址：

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

3. 使用者登入、在 Hub 要求時證明身分，並允許或拒絕應用程式。接著，瀏覽器會開啟您的重新導向位址：

   ```text
   <redirect_uri>?code=<code>&state=<state>
   <redirect_uri>?error=access_denied&error_description=...&state=<state>
   ```

4. 檢查 `state` 是否與您的值相同。
5. 在 {{< duration authorization-code-ttl >}}內以授權碼交換權杖：

   ```text
   POST /oauth/token

   grant_type=authorization_code
   client_id=<client-id>
   code=<code>
   code_verifier=<code_verifier>
   redirect_uri=<the same address as in step 2>
   ```

   回應為[權杖回應](#the-token-response)。

參數的規則：

- `state`、`code_challenge` 與 `code_challenge_method=S256` 為必要參數。
- `scope` 為選用參數。如果省略，應用程式會要求其註冊中的所有權限，但 `admin:` 權限與 `worker:setup` 除外。如需這些權限，必須明確指定其名稱。
- `installation_name` 為選用參數，最多 128 個位元組。使用者會在 **Preferences → Apps** 中看到此名稱。

如果 `client_id` 或 `redirect_uri` 無效，Hub 會顯示錯誤頁面，且不會重新導向。

**授權碼只能使用一次。**\ 如果有人使用正確的 verifier 再次傳送已使用過的授權碼，Hub 會回應 `invalid_grant`，並同時使第一次交換所取得的認證資訊失效。因此，請勿重複傳送此請求。如果遺失回應，請從步驟 1 重新開始。

## 裝置授權 {#device-authorization}

只有適用於整個 Hub 的應用程式才能使用此流程。對於私人應用程式，Hub 會回應 `400` `invalid_client`。應用程式必須具有授權類型（grant type）`urn:ietf:params:oauth:grant-type:device_code`。

1. 啟動流程：

   ```text
   POST /oauth/device-authorization

   client_id=<client-id>
   scope=<permissions, optional>
   installation_name=<name of this computer, optional>
   ```

   | 回應的欄位 | 值 |
   | --- | --- |
   | `device_code` | 用於後續請求的機密資訊。請勿顯示。 |
   | `user_code` | 供使用者輸入的代碼，例如 `ABC-DEF`。 |
   | `verification_uri` | 使用者輸入代碼的頁面。 |
   | `verification_uri_complete` | 相同的頁面，但已填入代碼。 |
   | `expires_in` | `600` 秒。 |
   | `interval` | `5` 秒。 |

2. 向使用者顯示 `verification_uri` 與 `user_code`。
3. 每隔 `interval` 秒要求一次權杖：

   ```text
   POST /oauth/token

   grant_type=urn:ietf:params:oauth:grant-type:device_code
   client_id=<client-id>
   device_code=<device_code>
   ```

在應用程式取得權杖之前，Hub 會回應 `400` 與下列其中一個代碼：

| `error` | 處理方式 |
| --- | --- |
| `authorization_pending` | 繼續。 |
| `slow_down` | 將兩次請求之間的等待時間延長 5 秒，然後繼續。 |
| `access_denied` | 停止。使用者已拒絕。 |
| `expired_token` | 停止。在 {{< duration device-code-ttl >}}內沒有人回應。 |
| `invalid_grant` | 停止，並重新開始。該代碼已使用過，或 Hub 不認得該代碼。Hub 重新啟動時，也會終止所有尚未完成的請求。 |

## 權杖回應 {#the-token-response}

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

- `expires_in` 與 `refresh_expires_in` 以秒為單位。
- `scope` 列出認證資訊目前可以執行的操作，也就是使用者允許的權限，並以應用程式的註冊為限。管理員可以隨時縮減註冊中的權限。

請在標頭 `Authorization: Bearer <access_token>` 中傳送存取權杖。Hub 不接受在位址或表單中傳送的存取權杖。

## 重新整理權杖 {#refresh-a-token}

```text
POST /oauth/token

grant_type=refresh_token
client_id=<client-id>
refresh_token=<refresh_token>
scope=<optional, to give up permissions>
```

回應的欄位與權杖回應相同，但沒有 `user_id` 與 `username`。請保留第一次回應中的這兩個值。

- **每次重新整理都會提供新的重新整理權杖（refresh token）。**\ 使用新的存取權杖之前，請先儲存新的重新整理權杖。舊的重新整理權杖已失效。
- **如果遺失回應，可以重複傳送請求。**\ 在 60 秒內，使用同一個舊的重新整理權杖會再次取得相同的新權杖。
- **超過 60 秒後，使用舊的重新整理權杖會被視為權杖遭竊。**\ 此時，Hub 會使該認證資訊失效。因此，絕不可在兩台電腦上使用同一個重新整理權杖。
- **`scope` 只能移除權限。**\ 若要取得更多權限，請發起新的授權流程。
- **認證資訊有期限。**\ 如果 {{< duration refresh-token >}}內未重新整理，認證資訊就會失效；最遲則會在使用者允許 {{< duration absolute-cap >}}後失效。之後，Hub 會回應 `invalid_grant`。

## 查詢認證資訊 {#describe-a-credential}

應用程式可以使用存取權杖呼叫 `GET /oauth/credential`，以取得其認證資訊的內容。此操作不需要任何權限。

| 欄位 | 值 |
| --- | --- |
| `token_id`、`client_id` | 認證資訊，以及持有該認證資訊的應用程式。 |
| `user_id` | 帳號。 |
| `username` | 僅在具有 `account:read` 權限時提供。 |
| `scope` | 權限。 |
| `expires_in` | 存取權杖失效前的秒數。 |

## 撤銷認證資訊 {#revoke-a-credential}

```text
POST /oauth/revoke

token=<access or refresh token>
client_id=<client-id>
```

Hub 會使該認證資訊失效，因此存取權杖與重新整理權杖都無法再使用。Hub 會回應 `200` 與空白的主體。對於不認得的權杖，Hub 也會回應 `200`，因此沒有人可以藉此測試權杖。

在下列情況下，Hub 會拒絕請求：

- `400` `invalid_request`：缺少 `token`，或 Public 應用程式缺少 `client_id`。
- `400` `invalid_grant`：權杖屬於另一個 Public 應用程式。
- `401` `invalid_client`：密鑰錯誤或缺少密鑰，或權杖屬於另一個 Confidential 應用程式。

## Step-up（額外身分驗證） {#step-up}

敏感操作需要[權限提升](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)，也就是使用者必須在瀏覽器中再次證明身分。如果沒有權限提升，API 會回應 `400`，並附上代碼 `failed_precondition` 與標頭 `Leapmux-Elevation-Required: 1`。如果[註冊允許 step-up](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation)，應用程式就可以要求權限提升。應用程式不會取得新的權杖，而是由現有的認證資訊取得權限提升，為期 {{< duration elevation-window >}}。每次執行敏感操作都會延長這段時間，總計最多 {{< duration elevation-cap >}}。

即使使用 step-up，應用程式也無法執行 [6 項管理員操作](/docs/security/authentication/#elevation-on-the-command-line)，例如建立帳號。此時，回應中不會有這個標頭。

執行方式取決於應用程式取得認證資訊的方式。

**使用裝置代碼取得，或由管理員提供：**

1. 傳送 `POST /oauth/step-up`，並在 `Authorization` 標頭中附上存取權杖。回應的欄位與[裝置授權](#device-authorization)相同。
2. 向使用者顯示頁面與代碼。
3. 使用裝置代碼向 `/oauth/token` 發出請求，直到回應為 `{"elevated": true}`。
4. 再次執行該操作。

**使用授權碼取得：**

1. 依照[使用 PKCE 的授權碼](#authorization-code-with-pkce)中的方式開啟 `/oauth/authorize`，但不使用 `scope`，並加上 `step_up=token:<token_id>`。
2. 在 `/oauth/token` 交換授權碼，並在 `Authorization` 標頭中一併傳送該認證資訊的存取權杖。在此步驟中，Confidential 應用程式會在表單中傳送其密鑰。
3. 回應為 `{"elevated": true}`。再次執行該操作。

在 `/oauth/token` 使用 step-up 代碼時的回應：

| 回應 | 說明 |
| --- | --- |
| `401` `invalid_token` | 缺少存取權杖，或存取權杖無效。代碼仍然有效，因此您可以再試一次。 |
| `400` `invalid_grant` | 存取權杖屬於另一份認證資訊，或認證資訊已失效。 |

`/oauth/step-up` 的回應：

| 回應 | 說明 |
| --- | --- |
| `401` `invalid_token` | 缺少存取權杖，或存取權杖錯誤或已失效。 |
| `403` `unauthorized_client` | 應用程式不得使用 step-up。 |
| `400` `browser_step_up_required` | 認證資訊是使用授權碼取得的。請使用第二種方式。 |
| `400` `unsupported_credential` | Worker 為其分頁保存的認證資訊無法取得權限提升。 |

LeapMux Desktop 對其工作階段使用相同的方式，並使用 `step_up=session:<session_id>`。使用其登入代碼時，會取得工作階段 cookie 與 `{"signed_in": true}`，而不是權杖。

## 錯誤 {#errors}

大多數錯誤採用 JSON 格式，如 RFC 6749 所定義：

```json
{ "error": "invalid_grant", "error_description": "code expired or already consumed" }
```

| 狀態 | 主體 | 發生時機 |
| --- | --- | --- |
| `400` | JSON，包含 `invalid_request`、`invalid_grant`、`invalid_scope`、`unauthorized_client`、`unsupported_grant_type`，或上方表格中的代碼 | 無法以目前的形式處理請求。 |
| `400` | JSON，包含 `invalid_client_metadata` 或 `invalid_redirect_uri` | `/oauth/register` 拒絕某個欄位。 |
| `400` | 文字 | 表單已損毀，或 Hub 不認得 `/oauth/device` 上的代碼。 |
| `401` | JSON，包含 `invalid_client` 或 `invalid_token`，以及標頭 `WWW-Authenticate` | Hub 不接受該應用程式或存取權杖。 |
| `401` | 文字，`not authenticated` | 在未登入的情況下對 `/oauth/consent` 或 `/oauth/device` 發出 `POST`。 |
| `403` | JSON，包含 `access_denied` 或 `unauthorized_client` | 註冊功能已停用，或應用程式不得使用 step-up。 |
| `403` | 頁面或文字 | 使用者必須先確認身分，或使用者無權授予 `admin:` 權限。 |
| `405` | 文字，`method not allowed` | HTTP 方法錯誤。 |
| `413` | JSON，包含 `invalid_client_metadata` | 註冊內容大於 16 KiB。 |
| `429` | JSON，包含 `slow_down` | 來自同一個 IP 位址的請求過多。對於所有不需要在瀏覽器中登入的 `/oauth/` 端點，Hub 在 10 分鐘內總共允許 600 次請求。 |
| `500` | 文字，`internal server error` | Hub 內部發生錯誤。請再試一次。 |
| `503` | JSON，包含 `server_error` | Hub 不知道自己的位址。 |

`/oauth/authorize` 的錯誤會以 `error` 與 `error_description` 傳送至您的重新導向位址，但 `client_id` 或 `redirect_uri` 錯誤時除外。除了上述代碼之外，`error` 也可能是 `access_denied` 或 `unsupported_response_type`。

## 相關頁面 {#related}

- [以 LeapMux 為基礎開發應用程式](/docs/guides/build-an-app/)示範使用這些請求的完整流程。
- [應用程式授權](/docs/self-hosting/app-authorization/)列出所有權限。
- [終止存取權](/docs/security/end-access/)說明使用者如何終止您應用程式的存取權。
