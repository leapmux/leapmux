---
title: "加密與資料"
description: "LeapMux 在 Hub、Worker 與瀏覽器中儲存哪些資料、加密哪些資料、如何保護金鑰檔案，以及如何輪替金鑰。"
type: docs
weight: 4
source_blob: 7fc4881b03a9e63333c25204230eb345c296287b
---

本頁列出 LeapMux 儲存在磁碟上的資料、說明各部分的保護方式，並介紹如何變更 Hub 的金鑰。如需資料經過 Hub 傳輸時的說明，請參閱[信任模型](/docs/security/trust-model/)。

## 資料的儲存位置 {#where-data-is-stored}

### 在 Hub 上 {#on-the-hub}

Hub 將資料儲存在一個資料庫中。預設情況下，這是資料目錄中的 `hub.db` 檔案。Hub 會加密其中一部分資料。金鑰存放在另一個檔案 `encryption.key` 中。因此，如果有人只複製資料庫，加密就能發揮作用。如果有人複製整個資料目錄，加密則沒有幫助。

**下列資料使用 `encryption.key` 加密：**

- 密碼雜湊值、密碼金鑰的公開金鑰，以及帳號偏好設定
- 每個工作階段的 IP 位址與瀏覽器
- 版面配置的變更歷程
- 登入提供者及其用戶端密鑰，以及已註冊的應用程式
- 應用程式認證資訊的名稱與權限
- Hub 的所有設定

Hub 會先使用 Argon2id 對密碼進行雜湊處理，再加密該雜湊值。

**下列資料由您的機器加密，**\ 因此即使使用 `encryption.key`，Hub 也無法解密。Hub 會在 {{< duration account-store-retention >}}後刪除這些資料，但[有一種例外情況](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)：

- 工作空間標題或[共享記憶](/docs/workspace/shared-memory/)的每項變更，保留到您的每台機器都取得該變更為止
- 供等待中的機器使用的完整副本，包含所有標題、所有條目，以及先前的版本

若要了解這項加密的限制，請參閱 [LeapMux 如何保護工作空間標題](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)。

**下列資料僅以摘要形式儲存，**\ 因此沒有人能讀回原本的機密資訊。摘要是使用 `encryption.key` 中的 pepper 計算的 HMAC-SHA256：

- 工作階段的機密資訊、應用程式認證資訊、委派權杖（token）與授權碼
- Worker 認證資訊與註冊金鑰
- Confidential 應用程式的密鑰

**下列資料未加密，**\ 因為 Hub 需要搜尋、排序或檢查這些值：

- 使用者名稱、顯示名稱、電子郵件地址，以及在已連結登入提供者的身分
- ID、時間、計數器，以及 Worker 的公開金鑰
- 目前的版面配置：每個分頁的類型、所屬 Worker 與位置、檔案分頁與 artifact 分頁的檢視方式，以及 tile 與視窗的大小
- 每個標題與共享記憶中每個物件的 ID 與版本號碼。這些資料沒有保留期限，即使刪除之後也會保留。

裝置代碼、新 Worker 的代碼與未完成的登入只存在於記憶體中，Hub 重新啟動後就會失效。

有兩種只能使用一次的機密資訊，其摘要不使用 pepper（SHA-256）：帳號復原連結，以及 Worker 已使用過的註冊金鑰。兩者都是很長的隨機值。

### 在 Worker 上 {#on-a-worker}

| 資料 | 檔案 | 保護方式 |
| --- | --- | --- |
| 對話、側邊聊天（包括您選取的文字與每個回答背後的步驟）、終端機輸出、artifact、worktree 記錄、用量、SSH 機器清單、您**所有**工作空間的標題，以及完整的共享記憶 | 資料目錄中的 `worker.db` | 未加密。只有 Worker 的帳號可以讀取該檔案（檔案權限為 `0600`）。 |
| Worker 的金鑰及其 Hub 認證資訊 | 資料目錄中的 `credentials.json` | 未加密，檔案權限為 `0600`。請將其視同密碼保管。 |
| 註冊尚未完成時的相同機密資訊 | 狀態目錄中的 `pending-registration.json` | 未加密，檔案權限為 `0600`。註冊完成時，或 Hub 拒絕註冊時，LeapMux 會刪除該檔案。 |

Worker 會在最後一次提問的 30 天後刪除[側邊聊天](/docs/agents/side-chats/#find-a-side-chat-again)。

對話、側邊聊天與終端機輸出可能包含原始碼與密碼。請在每個 Worker 上啟用作業系統的磁碟加密功能。每個 Worker 也會保存您整個帳號的工作空間標題與共享記憶。如需相關說明，請參閱[共享記憶與標題的儲存位置](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)。

如果 LeapMux 透過 SSH 在某台機器上啟動了 Worker，該機器會將相同的檔案儲存在 `~/.local/share/leapmux/ssh-worker/` 下。SSH 機器清單包含位址、選項與金鑰檔案的路徑，絕不包含私密金鑰、密碼片語（passphrase）或密碼。

### 在您的電腦上 {#on-your-computer}

| 資料 | 位置 | 保護方式 |
| --- | --- | --- |
| `leapmux` 命令的登入資訊 | [命令的狀態目錄](/docs/reference/cli-reference/)中，每個 Hub 各一個檔案 | 未加密，檔案權限為 `0600`。請將其視同密碼保管。 |
| 您選擇儲存在 LeapMux Desktop 中的 SSH 密碼與密碼片語 | 作業系統的密碼儲存區：macOS 鑰匙圈（Keychain）、Windows 認證管理員（Credential Manager），或 Linux 上的 Secret Service | 由作業系統保護。如果沒有這類儲存區，LeapMux 不會儲存任何內容。 |
| `leapmux` 命令在沒有 Hub 的情況下使用的 SSH 機器 | [命令的設定目錄](/docs/reference/cli-reference/)中的 `ssh-hosts.json` | 未加密，檔案權限為 `0600`。不包含金鑰，也不包含密碼。 |
| LeapMux Desktop 的設定，以及已儲存 SSH 密碼的索引 | 兩個 JSON 檔案，檔案權限為 `0600` | 未加密。不包含密碼，也不包含 SSH 提示訊息的文字。 |
| [LeapMux Desktop 的記錄檔](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is) | [狀態資料夾](/docs/reference/cli-reference/#files-and-directories)中的 `desktop/logs` 資料夾 | 未加密，檔案權限為 `0600`。LeapMux 不會在其中寫入密碼、權杖或聊天的文字。 |

### 在瀏覽器中 {#in-the-browser}

網頁瀏覽器與 LeapMux Desktop 會保留資料，讓應用程式能快速開啟。這些資料未加密。每個帳號都有各自的資料。

| 資料 | 未使用時的保留時間 |
| --- | --- |
| 您檢視過的訊息與程式碼 | 7 天，或直到您的工作階段結束或其他帳號登入為止 |
| 您已撰寫但尚未傳送的訊息 | 7 天 |
| 分頁與工作空間的標題、工作空間的儲存庫、已關閉的分頁、新分頁的草稿、Worker 的名稱、您開啟過的資料夾，以及用量數字 | 30 天 |
| 您的 Worker 的金鑰，以及此瀏覽器的設定 | 1 年 |

當您的工作階段結束或其他帳號登入時，LeapMux 會刪除您檢視過的訊息與程式碼。其他項目會保留到各自的保留時間過後。只有在 LeapMux 開啟時，LeapMux 才能刪除資料。因此，如果您不再使用某個瀏覽器開啟 LeapMux，其中的所有資料都會保留更久。

### 登出時刪除資料 {#delete-the-data-when-you-log-out}

當您選擇 **Log Out…** 時，LeapMux 會詢問如何處理仍然保留的資料。離開共用電腦之前，請勾選 **Also delete this data from this browser**。在 LeapMux Desktop 中，此核取方塊為 **Also delete this data from this app**。

- **LeapMux 會刪除的資料：**\ 上表中您帳號的所有項目，但最後一列除外。刪除後，您無法找回未傳送的訊息。
- **會保留的資料：**\ 您的 Worker 的金鑰（因為這些金鑰會保護您的下一次連線），以及此瀏覽器的設定。如果您釘選或取消釘選了 checkout，而 Hub 尚未確認，這項變更也會保留。其他帳號與其他 Hub 的資料不會改變。
- **您瀏覽器的其他分頁：**\ 此瀏覽器中使用相同帳號的其他所有分頁也都會登出，並刪除各自的資料。
- **如果刪除失敗：**\ LeapMux 仍會將您登出，並顯示訊息，說明資料仍然存在。

如果勾選 **Don't ask again**，LeapMux 會將您的選擇套用至此裝置上之後的每次登出。若要變更，請開啟 **Preferences → Advanced → When you log out**。

只有在您選擇登出時，LeapMux 才會詢問。如果工作階段過期，或您從其他裝置結束工作階段，LeapMux 只會刪除您檢視過的訊息與程式碼。

若也要刪除您的 Worker 的金鑰，以及此瀏覽器的設定，請在瀏覽器中清除 Hub 的網站資料。若為 LeapMux Desktop，請刪除其視窗的資料夾，[移除](/docs/getting-started/installation/#remove)區段列出了這些資料夾。

## Hub 的金鑰檔案 {#the-key-file-of-the-hub}

`encryption.key` 是一個文字檔，包含兩種機密資訊：

- **加密金鑰：**\ 每個金鑰都有版本號碼。Hub 使用最高的版本加密新資料，並保留舊版本以讀取較舊的資料。
- **pepper：**\ 所有認證資訊摘要共用的一項機密資訊。

```text
1:<key 1, in Base64>
2:<key 2, in Base64>
# HMAC pepper for Hub credential digests (regenerate via: leapmux recover encryption-key rotate-pepper)
pepper:<pepper, in Base64>
```

Hub 會在第一次啟動時，於其資料目錄中以 `0600` 的檔案權限建立該檔案。在 Solo 與 dev 模式中，這是資料目錄內的 `hub/` 目錄。若要將檔案儲存在其他位置，請在設定檔中設定 `encryption_key_path`。環境變數 `LEAPMUX_HUB_ENCRYPTION_KEY_PATH`，以及 `leapmux daemon hub` 的旗標 `--encryption-key-path` 也有相同作用。建議優先使用設定檔：[復原命令](/docs/self-hosting/recover/)會讀取設定檔，但沒有這個旗標。

{{< callout type="warning" >}}
任何同時擁有 `encryption.key` 與資料庫的人，都可以讀取 Hub 加密的所有內容。如果遺失 `encryption.key`，就會永久失去這些資料。請將兩者的副本一起存放在安全的地方。如需相關命令，請參閱[升級、備份與移除](/docs/self-hosting/upgrade-backup-remove/)。
{{< /callout >}}

LeapMux 使用 XChaCha20-Poly1305 進行加密。每個加密值都與其資料表、欄與列繫結，因此沒有人能在不被偵測到的情況下，將加密值移至資料庫中的其他位置。

## 輪替加密金鑰 {#rotate-the-encryption-key}

當您的安全規則要求輪替，或能夠讀取該檔案的成員離開團隊時，請輪替金鑰。使用者只會察覺到兩次短暫的重新啟動：工作階段、Worker 與認證資訊都會繼續運作。舊金鑰仍然可以讀取輪替之前的所有資料庫副本。

請在 Hub 主機上，以執行 Hub 的帳號執行這些命令。若要了解是否必須在每個 `leapmux recover` 命令中加上 `--config` 或 `--data-dir`，請參閱[選擇 Hub](/docs/self-hosting/recover/#select-the-hub)。在 Solo 模式中，一律要加上 `--data-dir`，並使用 `leapmux daemon solo restart` 重新啟動，或結束 LeapMux Desktop 後再次開啟。

{{% steps %}}

### 產生新的使用中金鑰版本 {#generate-a-new-active-key-version}

```bash
leapmux recover encryption-key rotate
```

此命令會顯示新的版本號碼，例如 `Added encryption key version 2.`

### 重新啟動 Hub {#restart-the-hub}

```bash
leapmux daemon hub restart
```

Hub 只會在啟動時讀取金鑰檔案。請勿略過此步驟。如果先執行下一個步驟，執行中的 Hub 會無法讀取該步驟寫入的資料，請求也會持續失敗，直到您重新啟動 Hub 為止。

### 重新加密現有的持久性資料列 {#re-encrypt-existing-persistent-rows}

```bash
leapmux recover encryption-key reencrypt
```

此命令會將所有資料從舊版本移至新版本。如果中途停止，請再次執行。此命令會繼續處理其餘資料。

### 移除已淘汰的金鑰版本（選用） {#remove-the-retired-key-version-optional}

```bash
leapmux recover encryption-key remove 1
leapmux daemon hub restart
```

如果某個版本仍在保護資料，此命令會拒絕移除該版本。較舊的備份仍需要舊金鑰，因此請將該備份的 `encryption.key` 與其資料庫存放在一起。

{{% /steps %}}

## 一次讓所有認證資訊失效 {#end-every-credential-at-once}

如果 `encryption.key` 或資料庫可能已遭人複製，請輪替 pepper。所有摘要都會變為無效，因此所有認證資訊都會失效。

{{< callout type="warning" >}}
此操作無法復原。重新啟動後，所有瀏覽器都會登出，所有 Worker 都會遭到拒絕，而且所有應用程式認證資訊、委派權杖、應用程式密鑰與註冊金鑰都會失效。
{{< /callout >}}

```bash
leapmux recover encryption-key rotate-pepper --yes
leapmux daemon hub restart
```

接著，請讓所有項目恢復運作：

1. 在瀏覽器中以及透過 `leapmux auth login` 重新登入，並通知使用者執行相同操作。密碼與密碼金鑰仍然有效。
2. 重新註冊每個 Worker。使用 `leapmux admin worker deregister <worker>` 移除舊項目，然後停止該 Worker。如果某個帳號只有這台機器，請加上 `--remove-only-copy`。該帳號的工作空間標題與共享記憶會隨著這台機器恢復，因此請保留其 `worker.db`。刪除其機器上的 `credentials.json`，再[重新註冊](/docs/machines/outbound-worker/)。該 Worker 會取得新的 ID。Solo 模式與 LeapMux Desktop 的 Worker 會自行完成這些步驟。
3. 使用 [`leapmux admin api-token issue`](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script) 為您的指令碼核發新的權杖。
4. 重新註冊每個 Confidential 應用程式，因為其密鑰已失效。

如果金鑰檔案可能已遭人複製，請一併[輪替加密金鑰](#rotate-the-encryption-key)。新的 pepper 不會改變舊加密金鑰能夠讀取的內容。

## 如果遺失金鑰檔案 {#if-you-lost-the-key-file}

如果資料庫中已有加密資料，Hub 絕不會在金鑰遺失或錯誤的情況下啟動，也絕不會為這類資料庫建立新的金鑰檔案。如需相關訊息與處理方式，請參閱[解決登入與資料問題](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore)。

- **您有備份：**\ 從同一份備份還原 `encryption.key` 與資料庫。
- **您沒有金鑰的副本：**\ 加密的資料已經遺失。請將舊資料庫移至其他位置，以空的資料庫啟動 Hub，重新建立帳號，並重新註冊每個 Worker。

## 相關頁面 {#related}

- [升級、備份與移除](/docs/self-hosting/upgrade-backup-remove/)：提供備份與還原的命令。
- [復原存取權](/docs/self-hosting/recover/)：列出所有離線命令，以及各命令尋找 Hub 的方式。
- [終止存取權](/docs/security/end-access/)：說明如何只讓單一認證資訊失效，而不是全部失效。
