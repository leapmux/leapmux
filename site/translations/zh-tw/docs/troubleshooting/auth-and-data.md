---
title: "解決登入與資料問題"
description: "解決密碼遭拒、密碼金鑰無法使用、使用提供者登入失敗、應用程式失去存取權、工作空間消失，以及 Hub 無法啟動等問題。"
type: docs
weight: 4
source_blob: 5d1cef14b6621d53266047d14f934d143535ac6a
---

如果您無法登入、應用程式失去存取權，或資料消失，請參閱本頁。部分解決方法需要由 Hub 的管理員執行。管理員可以在任何電腦上執行 `leapmux admin` 命令，操作方式請參閱[管理執行中的 Hub](/docs/self-hosting/admin-cli/)。

## Hub 拒絕密碼 {#the-hub-refuses-my-password}

顯示的訊息是 `invalid credentials`。Hub 不會指出錯誤的是使用者名稱還是密碼。

1. 檢查使用者名稱。使用者名稱只包含小寫字母、數字與連字號。如果您一直使用密碼金鑰或提供者登入，您的帳號可能沒有密碼。請以先前的方式登入。
2. 如果頁面顯示 **Can't sign in?**，請按一下該連結，透過電子郵件[復原帳號](/docs/preferences/account/#recover-your-account)。
3. 如果沒有顯示，請向管理員索取新密碼。管理員會執行 `leapmux admin user reset-password <user>`。這會將您從所有裝置登出，並刪除您的密碼金鑰。

如果訊息是 `too many attempts`，請等待訊息中顯示的時間。

如果沒有任何管理員可以登入，請在 Hub 主機上使用 [`leapmux recover reset-password`](/docs/self-hosting/recover/#reset-a-password)。您不需要停止 Hub。

## 登入後再次出現登入頁面 {#after-i-sign-in-the-sign-in-page-appears-again}

`secure_cookies` 設定已啟用，但您以 `http://` 開啟了 Hub，因此瀏覽器拒絕 cookie。請以 `https://` 開啟 Hub。如果 Hub 沒有 HTTPS，請設定[反向代理](/docs/self-hosting/reverse-proxy/)。

## LeapMux 要求建立第一位管理員 {#leapmux-asks-me-to-create-the-first-administrator}

「Welcome to LeapMux」頁面表示 Hub 沒有任何帳號。

- **Hub 是新的：**\ 填寫表單。此帳號就是管理員，因此請在其他人能夠連線至 Hub 之前完成。
- **Hub 先前已有帳號：**\ Hub 是以空的資料目錄啟動的。請勿建立帳號。請參閱[重新啟動後，工作空間與帳號消失](#my-workspaces-and-accounts-are-gone-after-a-restart)。

## 無法建立帳號 {#i-cannot-create-an-account}

登入頁面沒有 **Sign Up** 連結，或頁面顯示「Sign-up disabled」。註冊帳號的功能預設為停用。管理員可以採取下列其中一種做法：

- 為您建立帳號：`leapmux admin user create <username>`。
- 開放所有人註冊帳號：`leapmux admin settings set signup_enabled true`。

## LeapMux 只顯示「Verify Your Email」 {#leapmux-shows-only-verify-your-email}

此 Hub 會傳送電子郵件，因此您必須先驗證電子郵件地址，才能使用 LeapMux。

1. 尋找該電子郵件，也請查看垃圾郵件資料夾。驗證碼的有效期間為 30 分鐘，最多可以嘗試 5 次。
2. 輸入驗證碼，或按一下電子郵件中的連結。
3. 如果沒有收到電子郵件，請在 1 分鐘後按一下 **Resend Code**。如果仍然沒有收到，請通知管理員。Hub 的電子郵件設定可能有誤。

管理員也可以將該地址標示為已驗證：`leapmux admin user update <user> --email-verified true`。

## 沒有密碼金鑰選項，或該選項已停用 {#the-passkey-option-is-missing-or-disabled}

| 看到的情況 | 原因 | 解決方法 |
| --- | --- | --- |
| **Passkey** 已停用，並提及安全頁面 | 位址以 `http://` 開頭。 | 以 `https://` 或 `http://localhost` 開啟 Hub。 |
| 沒有 **Passkey**，或訊息為 `origin is not allowed for passkey ceremonies` | 您開啟 Hub 時使用的位址，與 `public_url` 中的位址不同。 | 以該設定中的位址開啟 Hub。如果設定有誤，由管理員修正：`leapmux admin settings set public_url https://hub.example.com`。 |
| 沒有 **Passkey**，且位址是 IP 位址 | 密碼金鑰需要主機名稱，因此無法用於 IP 位址，包括 `127.0.0.1`。 | 為 Hub 設定主機名稱。在您自己的電腦上，請使用 `http://localhost:<port>`。 |
| LeapMux Desktop 中沒有 **Passkey** | 桌面應用程式無法使用密碼金鑰。 | 按一下 **Sign In with Your Browser**。 |
| Solo 模式中沒有 **Passkey** | Solo 模式只有密碼。 | 使用密碼。 |

## 瀏覽器沒有顯示密碼金鑰 {#my-browser-does-not-offer-my-passkey}

您按一下 **Sign In with Passkey** 後，瀏覽器沒有顯示此 Hub 的任何密碼金鑰，或沒有顯示您帳號的密碼金鑰。

- **密碼金鑰在其他裝置上。**\ 在瀏覽器的視窗中選取其他裝置，例如您的手機或安全金鑰。
- **密碼金鑰是在這部裝置或這個安全金鑰上建立的。**\ 可能需要先輸入使用者名稱，瀏覽器才能找到該密碼金鑰，但 LeapMux 不會要求輸入使用者名稱。請[重新建立密碼金鑰](#create-a-passkey-again)。

如果您沒有其他登入方式，請使用登入頁面上的 **Can't sign in?**，或請管理員重設您的密碼。這兩種做法都會刪除您的密碼金鑰。

### 重新建立密碼金鑰 {#create-a-passkey-again}

1. 以其他方式登入，例如使用密碼。
2. 開啟 **Preferences → Account**。在 **Passkeys** 下方，按一下舊密碼金鑰旁的 **Remove**。如果這是您唯一的密碼金鑰，而且您沒有密碼，LeapMux 會在此時要求您設定新密碼。
3. 按一下 **Add Passkey**，並依照瀏覽器的步驟操作。

如果略過步驟 2，LeapMux 會顯示「This device or security key already has a passkey for your account」（此裝置或安全金鑰已有您帳號的密碼金鑰）。

如果 LeapMux 顯示「This device or security key cannot create the passkey」（此裝置或安全金鑰無法建立密碼金鑰），表示該裝置無法儲存密碼金鑰，或不會要求輸入 PIN，也不會要求驗證指紋或臉部。請為安全金鑰設定 PIN，或使用其他裝置。

## 密碼金鑰不再有效 {#my-passkey-does-not-work-any-more}

如果訊息是 `the Hub did not accept this passkey`，請先再試一次。您有 5 分鐘可以選取密碼金鑰。如果再次出現此訊息，表示您的帳號已經沒有這個密碼金鑰。請在瀏覽器或裝置的密碼金鑰管理工具中刪除該密碼金鑰，瀏覽器就不會再顯示。

復原帳號，以及由管理員重設密碼，都會刪除所有密碼金鑰。請以新密碼登入，然後[重新新增密碼金鑰](/docs/preferences/account/#add-a-passkey)。

如果您遺失了存放唯一密碼金鑰的裝置，請使用登入頁面上的 **Can't sign in?**，或請管理員重設您的密碼。

## 使用 GitHub、Google 或其他提供者登入失敗 {#a-sign-in-with-github-google-or-another-provider-fails}

| 看到的情況 | 解決方法 |
| --- | --- |
| 缺少提供者的按鈕 | 由管理員檢查 `leapmux admin idp list`。該提供者可能已停用，或沒有人新增過該提供者。 |
| `sign-up is disabled; no existing account linked to this identity` | 您沒有屬於此身分的帳號。由管理員[建立或連結帳號](/docs/self-hosting/sign-in-providers/#if-something-goes-wrong)。 |
| **Complete Sign Up** 頁面上的 `invalid or expired signup token` | 您有 5 分鐘可以選擇使用者名稱。請從登入頁面重新開始。 |
| `a different browser started this sign-in` | 請在您開始登入的瀏覽器中完成登入。 |
| 提供者顯示與重新導向位址有關的錯誤頁面 | 由管理員修正[回呼位址](/docs/self-hosting/sign-in-providers/#the-provider-shows-an-error-about-the-redirect-address)。 |

重新啟動 Hub 會終止所有尚未完成的登入。請從登入頁面重新開始。

## LeapMux 反覆要求驗證身分 {#leapmux-asks-again-and-again-to-verify-my-identity}

LeapMux 會在敏感操作之前要求驗證身分，一次驗證的有效期間為 {{< duration elevation-window >}}。如果 LeapMux 不接受任何驗證，表示您的帳號沒有可用於驗證的方式。

- **「This account has nothing to verify with yet」（此帳號尚無可用的驗證方式）：**\ 登出，然後重新登入。請在 {{< duration fresh-authentication-window >}}內開啟 **Preferences → Account**，並設定密碼。您的電子郵件地址必須已經過驗證，或您的帳號必須有已連結的提供者。
- **「Your passkey is the only thing this account can verify with」（此帳號只能以密碼金鑰驗證）：**\ 您開啟的頁面無法使用密碼金鑰。請依照[沒有密碼金鑰選項，或該選項已停用](#the-passkey-option-is-missing-or-disabled)中的表格處理。只要您有密碼金鑰，已連結的提供者就沒有幫助。

## `leapmux auth login` 開啟的頁面無法載入 {#leapmux-auth-login-opens-a-page-that-does-not-load}

這台電腦上的瀏覽器必須能夠連線至您以 `--hub` 指定的位址。請在瀏覽器中開啟該位址。如果在瀏覽器中也無法載入，請檢查位址與您的 VPN。

如果電腦沒有瀏覽器，請使用代碼登入。您可以在其他裝置的瀏覽器中輸入該代碼：

```bash
leapmux auth login --hub https://hub.example.com --device-code
```

如果輸出的代碼頁面位址有誤，例如 `http://localhost:4327/oauth/device`，表示 Hub 不知道自己的公開位址。由管理員修正該位址，這也能解決其他應用程式找不到 Hub 的問題：

```bash
leapmux admin settings set public_url https://hub.example.com
```

## 應用程式或命令沒有權限 {#an-app-or-a-command-has-no-permission}

顯示的訊息是 `this app was not granted the ... permission`，或 `permission_denied`。

**如果是 `leapmux` 命令，**\ 請重新登入，並列出您需要的所有權限。新的登入資訊會取代舊的登入資訊，因此也請列出您原有的權限。`leapmux auth status` 會顯示原有的權限。

```bash
leapmux auth login --hub <url> --scope "<permissions>"
```

**如果是其他應用程式，**\ 請在 **Preferences → Apps → Connected apps** 中查看其權限。接著重新開始該應用程式的登入，並允許缺少的權限。

- 對於不是管理員的帳號，以 `admin:` 開頭的權限沒有任何作用。
- `the application owner disabled identity verification for this credential` 表示此應用程式不得執行敏感操作。應用程式的擁有者可以[允許這類操作](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation)。如果是適用於整個 Hub 的應用程式，則由管理員允許。
- `this credential cannot verify your identity` 表示應用程式、指令碼的權杖（token）或分頁不得執行此操作。請在您的瀏覽器中執行此操作，或在 LeapMux 以外的終端機中，先執行 `leapmux auth login`，再執行此操作。
- 與您自己終端機中的相同命令相比，LeapMux 分頁中的命令[權限較少](/docs/cli/inside-a-tab/)。

## 應用程式失去存取權（`invalid_grant`） {#an-app-lost-its-access-invalid_grant}

請再次允許該應用程式。`invalid_grant` 後面的文字會說明原因：

| 文字 | 原因 |
| --- | --- |
| `token revoked` | 有人中斷了應用程式的連結、管理員淘汰了應用程式、帳號的密碼已變更，或應用程式在 {{< duration refresh-token >}}內沒有為其存取權續期。 |
| `refresh reuse detected; token revoked` | 有兩個程式使用了相同的認證資訊，例如複製的認證資訊檔案。如果不是您複製的，就是其他人複製的。請讓每台電腦各自登入。 |
| `this credential reached its maximum lifetime` | 存取權自授權起已滿 {{< duration absolute-cap >}}。 |
| `code expired or already consumed` | 登入所用的時間超過 {{< duration authorization-code-ttl >}}，或某個程式使用了兩次授權碼。 |

## 應用程式無法自行註冊（`403`） {#an-app-cannot-register-itself-403}

`/oauth/register` 會回應 `403`，因為 Hub 不允許程式自行註冊。請[自己註冊該應用程式](/docs/preferences/account/#register-your-own-app)，或請管理員[允許程式自行註冊](/docs/self-hosting/app-authorization/#let-apps-register-themselves)。

## 重新啟動後，工作空間與帳號消失 {#my-workspaces-and-accounts-are-gone-after-a-restart}

Hub 以其他資料目錄啟動，或容器遺失了資料。舊的資料往往仍然存在。

1. 停止 Hub。請勿在空的 Hub 中建立帳號。
2. 找出 Hub 目前使用的資料目錄。`leapmux daemon hub status` 會輸出命令，資料目錄就在命令的 `--data-dir` 後面。如果是容器，`docker inspect <container>` 會顯示磁碟區（volume）。
3. 再次以舊的目錄啟動 Hub：使用相同的 `--data-dir`、相同的設定檔，或相同的磁碟區。

容器只會保留磁碟區中的資料。若要了解哪些路徑需要磁碟區，請參閱[在容器中執行](/docs/self-hosting/containers/)。對話與終端機位於 Worker 上，因此在容器中執行的 Worker 也需要磁碟區。

## 還原後 Hub 無法啟動 {#the-hub-does-not-start-after-a-restore}

Hub 的記錄檔會顯示原因：

- `encryption key file ... is missing, but the database already contains encrypted data`：檔案 `encryption.key` 不在應有的位置。
- `verify keyring: ...`：檔案 `encryption.key` 不屬於此資料庫。
- `another Hub is already running`：備份建立至今不到 30 秒。請稍候，然後再次啟動 Hub。

如果是前兩則訊息，請還原正確的金鑰檔案。Hub 沒有變更已加密的資料。

1. 從資料庫所在的同一份備份中取得 `encryption.key`。
2. 將檔案放入 Hub 的資料目錄，或放在 `encryption_key_path` 中的路徑。在 Solo 模式中，此目錄是資料目錄內的 `hub/` 目錄。
3. 啟動 Hub。

**如果金鑰沒有任何副本，**\ 任何人都無法讀取此資料庫中的加密資料，而且 Hub 無法以此資料庫啟動。請將舊的資料庫移至其他位置，並以空的資料庫啟動 Hub。接著重新建立帳號。對於每個 Worker，請停止該 Worker、刪除其資料目錄中的 `credentials.json`，然後[重新註冊](/docs/machines/outbound-worker/)。舊的工作空間與分頁不會恢復，舊帳號的共享記憶也不會恢復。如果使用者有[共享記憶的匯出檔案](/docs/workspace/shared-memory/#keep-a-backup)，則可以匯入該檔案。

## 瀏覽器或應用程式的本機儲存空間已損毀 {#local-browser-or-app-storage-is-corrupted}

當本機 IndexedDB 儲存空間損毀時，這部裝置上的偏好設定、草稿或快取內容可能無法載入。Hub 上的工作空間、執行中的代理程式與終端機不受影響。

此操作會刪除這個瀏覽器或 LeapMux Desktop 中所有帳號的僅限本機資料，包括尚未傳送的訊息草稿、草稿分頁、已關閉分頁記錄、這部裝置的偏好設定覆寫項目、側邊欄版面配置，以及跨 Worker 的用量連結。如果還沒有 Worker 儲存新工作空間的標題，該標題也會遺失。其他標題由 LeapMux 從您的 Worker 重新讀取。

1. 按一下 **Menu** 按鈕（☰）並選取 **Troubleshooting…**（在 macOS 上的 LeapMux Desktop 中，也可以開啟 **LeapMux Desktop → Troubleshooting…**）。
2. 除非受信任的 Worker 金鑰儲存空間本身已損毀，否則請保持 **Also delete trusted Worker keys** 為未勾選狀態。勾選後會清除受信任的 Worker 金鑰，LeapMux 會在首次連線時重新信任每個 Worker。
3. 按一下 **Reset Local Storage**，然後再按一下以確認。

LeapMux 會刪除本機 IndexedDB 資料庫並重新載入視窗。如果其他分頁或視窗阻擋刪除作業，請關閉其他 LeapMux 分頁後再試一次。

## 相關頁面 {#related}

- [帳號與已連結的應用程式](/docs/preferences/account/)：上述各項工作的一般操作方式。
- [復原存取權](/docs/self-hosting/recover/)：不需要登入即可使用的方法。
- [加密與資料](/docs/security/encryption-and-data/)：`encryption.key` 的說明。
- [疑難排解](/docs/troubleshooting/)：其他情況，以及回報問題的方式。
