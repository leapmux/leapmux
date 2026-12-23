---
title: "管理執行中的 Hub"
description: "LeapMux Hub 的管理員使用 leapmux admin 執行的工作：變更設定、建立帳號、重設密碼、終止存取權，以及為指令碼核發權杖。"
type: docs
weight: 11
source_blob: 3ed0e788b9a1e3a7cdcc1988ed019591c998b275
---

本頁說明管理員的常見工作。所有工作都使用 `leapmux admin`，此命令可以從任何電腦操作執行中的 Hub。

應用程式提供其中一部分功能：**Preferences → Administration** 可以變更 Hub 的設定，以及[適用於整個 Hub 的應用程式](/docs/self-hosting/app-authorization/)。若要管理帳號、工作階段、其他人的 Worker、權杖（token）與登入提供者，則需要使用本頁的命令。

如果 Hub 無法啟動，或沒有任何管理員能登入，請改為參閱[復原存取權](/docs/self-hosting/recover/)。若要在新的 Hub 上建立第一位管理員，請參閱[建立第一位管理員](/docs/self-hosting/recover/#create-the-first-administrator)。

## 登入 {#sign-in}

在以 Solo 模式執行 LeapMux 的電腦上，請略過本區段。在該電腦上執行這些命令不需要登入。

{{< callout type="warning" >}}
新的登入會取代先前為同一個 Hub 儲存的登入資訊及其權限。如果您登入時只使用 `admin:` 權限，其他 `leapmux` 命令就會無法運作。因此，請如下所示，將管理員的登入資訊存放在專用的資料夾中。
{{< /callout >}}

1. 在 LeapMux 以外的 shell 中，建立第二個命令，讓該命令有自己的設定與登入資訊。若要保留此命令，請將這一行加入 shell 設定檔：

   ```bash
   alias leapmux-admin='LEAPMUX_CONTROL_CONFIG_DIR=~/.leapmux-admin leapmux'
   ```

2. 使用您需要的權限登入。網頁瀏覽器會開啟，請在瀏覽器中確認：

   ```bash
   leapmux-admin auth login --hub https://hub.example.com \
     --scope "admin:read admin:settings admin:users admin:workers admin:apps"
   ```

3. 檢查結果：

   ```bash
   leapmux-admin admin user list
   ```

   第一個管理命令會再次開啟瀏覽器，因為管理工作需要[權限提升](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)。在瀏覽器中按一下 **Verify**。接著，此命令會顯示帳號清單。

在沒有網頁瀏覽器的電腦上，請在步驟 2 中加入 `--device-code`。命令會顯示位址與代碼，供您在其他裝置的瀏覽器中使用。

本頁其餘部分的命令都寫成 `leapmux admin`。如果您建立了第二個命令，請使用 `leapmux-admin admin`。

`leapmux admin` 會拒絕在 LeapMux 的分頁中執行，以避免代理程式意外管理 Hub。請勿將管理員的登入資訊儲存在執行代理程式的帳號下，因為代理程式可以讀取該帳號的檔案。

## 變更設定 {#change-a-setting}

```bash
leapmux admin settings list
leapmux admin settings get smtp
leapmux admin settings set signup_enabled true
```

包含多個欄位的設定使用 JSON。`set` 只會變更您指定的欄位：

```bash
leapmux admin settings set smtp '{"host": "smtp.example.com", "from_address": "leapmux@example.com"}'
```

機密資訊請使用 `set-secret` 提供。Hub 會將其加密，之後任何命令都不會再次顯示：

```bash
leapmux admin settings set-secret smtp '{"password": "<password>"}'
```

`leapmux admin settings reset <key>` 會還原預設值。每個命令的回應會顯示變更是立即生效（`hot`），還是在重新啟動後生效（`restart`）。如需所有設定鍵的清單，請參閱[設定選項參考資料](/docs/self-hosting/configuration-reference/)。

## 建立帳號 {#create-an-account}

```bash
leapmux admin user create alice --email alice@example.com
```

此命令會要求輸入密碼。請將此密碼告知對方，並請對方在 **Preferences → Account** 中變更密碼。

- 如果 Hub 會傳送電子郵件，且您確定電子郵件地址正確，請加入 `--email-verified`。否則，對方必須在第一次登入時確認電子郵件地址。
- 若要建立另一位管理員，請加入 `--admin`。

使用者也可以使用 GitHub 等[提供者](/docs/self-hosting/sign-in-providers/)登入，而不使用此密碼。

## 變更帳號 {#change-an-account}

```bash
leapmux admin user get alice
leapmux admin user update alice --display-name "Alice Kim"
leapmux admin user grant-admin alice
leapmux admin user revoke-admin alice
```

Hub 一定會保留至少一位管理員，並會拒絕移除最後一位管理員。若要移除您自己的管理員權限，請加入 `--force`。

## 重設密碼 {#reset-a-password}

{{< callout type="warning" >}}
這項操作會結束該使用者的所有工作階段、使所有應用程式認證資訊失效，並刪除所有密碼金鑰。如果您重設自己的密碼，您自己也會被登出。
{{< /callout >}}

```bash
leapmux admin user reset-password alice
```

此命令會要求輸入新密碼。該使用者的 Worker 會保持連線，因為 Worker 有自己的認證資訊。

## 終止存取權 {#end-access}

| 工作 | 命令 |
| --- | --- |
| 結束單一工作階段 | `leapmux admin session revoke <session>` |
| 結束某位使用者的所有工作階段，並使其所有應用程式認證資訊失效 | `leapmux admin session revoke-user alice` |
| 使單一應用程式認證資訊或服務權杖失效 | `leapmux admin api-token revoke <token>` |
| 使委派權杖（單一 Worker 上各分頁的認證資訊）失效 | `leapmux admin delegation-token revoke <token>` |
| 移除 Worker | `leapmux admin worker deregister <worker>` |
| 取消未使用的註冊金鑰 | `leapmux admin worker reg-key revoke <key>` |
| 刪除帳號 | `leapmux admin user delete alice` |

您可以使用同一組的 `list` 命令查詢 ID，例如 `leapmux admin session list --user alice`。

`user delete` 也會刪除該使用者的 workspace，並從 Hub 移除該使用者的所有 Worker。這些機器上的檔案會保留。若要刪除管理員，請加入 `--force`。

如果裝置遭竊，請依照[裝置遭竊](/docs/security/end-access/#a-device-was-stolen)的步驟處理。

## 為指令碼核發權杖 {#issue-a-token-for-a-script}

CI 工作等指令碼無法透過瀏覽器登入。管理員可以使用 `leapmux admin api-token issue` 為指令碼核發權杖。

如需這些命令，請參閱「從 CI 執行代理程式」中的[建立權杖](/docs/guides/run-in-ci/#1-create-a-token)。變更帳號、名稱與權限後，這些命令適用於所有指令碼。這些命令使用自己的登入資訊，因為 `leapmux-admin` 只有 `admin:` 權限，而登入資訊無法核發權限範圍超過自身的權杖。

請注意下列規則：

- **帳號：**\ 權杖只能存取自身帳號的 Worker 與 workspace。`ci-bot` 等新帳號沒有 Worker，因此其權杖無法存取任何項目。請先以該帳號註冊 Worker。
- **有效期間：**\ 請一律設定 `--ttl`，也就是以秒為單位的有效期間。權杖不會自動續期。帳號設定新密碼時，權杖就會失效。如果沒有 `--ttl`，權杖的有效期間等於您自己的登入資訊剩餘的最長有效期間，最多 {{< duration absolute-cap >}}。只有在 Solo 模式下，沒有 `--ttl` 的權杖有效期間才是 {{< duration access-token >}}，並附有供 [OAuth API](/docs/reference/oauth-api/#refresh-a-token) 使用的重新整理權杖（refresh token）。
- **權限：**\ 請只允許指令碼需要的權限。如需各項權限的說明，請參閱[應用程式授權](/docs/self-hosting/app-authorization/)。如果沒有 `--scope`，權杖會取得除了 `admin:` 權限與 `worker:setup` 以外的所有權限。
- **使用：**\ 指令碼使用 `leapmux auth login --hub <url> --with-token` 登入。此命令會從標準輸入讀取權杖。
- **結束：**\ 指令碼不得執行 `leapmux auth logout`，因為這會使 Hub 上的權杖失效。
- **管理工作：**\ 請勿在指令碼中使用 `leapmux admin` 命令。這些命令需要權限提升，而且必須有人在瀏覽器中確認。對於所有服務權杖，Hub 都會拒絕[其中 6 個命令](/docs/security/authentication/#elevation-on-the-command-line)。

如果 Hub 可以傳送電子郵件，帳號的擁有者會在每次核發新權杖時收到通知。

## 查看 Worker 與網路 {#look-at-workers-and-the-network}

```bash
leapmux admin worker list
leapmux admin network status
```

- `worker list` 會顯示所有人的 Worker。狀態 `active` 表示 Worker 已註冊。`ONLINE` 欄會顯示 Worker 目前是否已連線，`LAST SEEN` 則會顯示上次連線的時間。
- `network status` 會顯示 Hub 接聽的每個位址與該位址的來源。如果 Hub 無法接聽該位址，也會顯示錯誤。

## 變更人機驗證與速率限制 {#change-the-captcha-and-the-rate-limits}

```bash
leapmux admin captcha get
leapmux admin captcha set --provider turnstile --site-key <site-key> --secret <secret>
leapmux admin captcha disable
```

`--provider` 接受 `altcha`（預設）、`recaptcha_v3` 與 `turnstile`。變更提供者時，也會啟用人機驗證。如果省略 `--provider`，`set` 會變更目前提供者的值，但不會啟用人機驗證。

```bash
leapmux admin rate-limit list
leapmux admin rate-limit set login_anonymous --max-attempts 5 --window 900
```

`set` 不會啟用您已停用的限制。若要啟用，請使用 `leapmux admin rate-limit enable <operation>`。若要了解每項限制計算哪些項目，請參閱[設定選項參考資料](/docs/self-hosting/configuration-reference/)。

## ID 的寫法 {#how-to-write-an-id}

- **使用者：**\ 使用者名稱、ID，或 ID 開頭的 4 個以上字元。`username:<name>` 只接受使用者名稱，`id:<id>` 則只接受 ID。
- **應用程式、登入提供者或 API 權杖：**\ ID、ID 開頭的 4 個以上字元，或名稱。
- **Worker、工作階段、註冊金鑰或委派權杖：**\ ID，或 ID 開頭的 4 個以上字元。此處無法使用名稱。

## 相關頁面 {#related}

- [`leapmux admin`](/docs/reference/commands/admin/)：所有命令與旗標的清單。
- [復原存取權](/docs/self-hosting/recover/)：Hub 未執行時也能使用。
- [登入與權限提升](/docs/security/authentication/)：說明命令為什麼會開啟瀏覽器。
- [管理 Worker](/docs/self-hosting/managing-workers/)：說明如何透過指令碼註冊 Worker，以及如何移除 Worker。
