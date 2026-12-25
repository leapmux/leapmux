---
title: "帳號與已連結的應用程式"
description: "登入 LeapMux、新增密碼金鑰、變更密碼或電子郵件地址、復原無法登入的帳號，以及控制哪些應用程式可以使用您的帳號。"
type: docs
weight: 3
source_blob: 168a53db1ab5161761d7547e29bb7e4a33cd7c94
---

本頁說明如何登入、如何保護與復原您的帳號，以及如何控制可以使用該帳號的應用程式。

帳號是私人的。其他人無法開啟您的工作空間、代理程式或終端機，您也無法與其他帳號共用這些項目。

## 您使用的帳號 {#which-account-you-use}

| LeapMux 的執行方式 | 您的帳號 | 登入方式 |
| --- | --- | --- |
| Solo 模式的 LeapMux Desktop | `solo`，從一開始就存在 | 您不需要登入。 |
| 使用 `leapmux up` 時的瀏覽器 | `solo`，從一開始就存在 | 您在第一次造訪時設定密碼。 |
| 他人為團隊執行的 Hub | 您自己的帳號 | 您使用密碼、密碼金鑰，或 GitHub 之類的登入提供者登入。 |

Hub 是連接您的瀏覽器與機器的伺服器。

在 Solo 模式中，**Preferences → Account** 只會顯示 **Password**、**Recovery Key** 與 **Sessions**。本頁中關於電子郵件、密碼金鑰與帳號復原的區段，適用於供團隊使用的 Hub。如果您忘記 `solo` 帳號的密碼，請參閱[復原存取權](/docs/self-hosting/recover/)。

## 登入 {#sign-in}

{{< screenshot src="login-page" alt="登入頁面，其中有 Password 與 Passkey 的選項、Username 欄位、Password 欄位，以及登入按鈕" caption="Hub 的登入頁面。" >}}

1. 開啟您的 Hub 位址。
2. 選擇 **Password** 或 **Passkey**。如果您的 Hub 支援 GitHub 或 Google 等登入提供者，您也可以改用頂端的對應按鈕。
3. 使用密碼時，輸入使用者名稱與密碼，然後按一下 **Sign In**。使用密碼金鑰時，按一下 **Sign In with Passkey**，然後在瀏覽器中選取密碼金鑰。此方式不需要使用者名稱，因為每個密碼金鑰只屬於一個帳號。

在 LeapMux Desktop 中，按一下 **Sign In with Your Browser**。網頁瀏覽器會開啟以供登入，完成後您會返回應用程式。

只要您每 7 天至少使用 LeapMux 一次，就會保持登入狀態。Hub 的管理員可以變更這段時間。您也可以[登出其他裝置](#sign-out-another-device)。

若要登出，請按一下 **Menu** 按鈕（☰），然後選取 **Log Out…**。LeapMux 會詢問是否也要[從此瀏覽器刪除您的資料](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out)，這在使用共用電腦時很實用。未傳送的訊息只存在於此瀏覽器中，因此刪除資料時會一併遺失。

### 建立帳號 {#create-an-account}

只有在管理員允許時，登入頁面上才會顯示 **Sign Up** 連結。否則，請向管理員申請帳號。

- **使用者名稱：**\ 1 至 32 個字元。可以使用 `a` 至 `z` 與 `0` 至 `9`，字元之間也可以使用單一連字號。`solo` 與 `admin` 為保留名稱。
- **密碼：**\ 8 至 128 個字元。可以使用空格，因此很適合使用一個句子作為密碼。不得使用 ASCII 以外的字母，例如 `é`。

如果 Hub 可以傳送電子郵件，就會傳送一組 6 個字元的驗證碼給您。輸入驗證碼，或按一下電子郵件中的連結。在此之前，您無法使用 LeapMux。驗證碼的有效期間為 30 分鐘，最多可輸入錯誤 5 次。若要取得新的驗證碼，請在 1 分鐘後按一下 **Resend Code**。

## 新增密碼金鑰 {#add-a-passkey}

密碼金鑰可讓您使用指紋、臉部或安全金鑰登入，而不需使用密碼。

1. 在網頁瀏覽器中開啟 **Preferences → Account**。
2. 在 **Passkeys** 下方，按一下 **Add Passkey**。
3. 為密碼金鑰命名，例如 `Work laptop`，然後按一下 **Continue**。
4. 依照瀏覽器的步驟操作。新的密碼金鑰隨後會出現在清單中。

登入時，瀏覽器會在每個密碼金鑰旁顯示使用者名稱。如果沒有顯示您的密碼金鑰，請參閱[瀏覽器沒有顯示密碼金鑰](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey)。

密碼金鑰只能在網頁瀏覽器中使用，而且只有在 Hub 的位址使用主機名稱與 HTTPS 時才能使用。`https://192.168.1.20` 之類的位址無法使用密碼金鑰，`http://localhost` 則可以。在 LeapMux Desktop 中，按一下 **Open in Browser**，即可在瀏覽器中繼續操作。

**Disable Passkey Sign-In** 會移除您的所有密碼金鑰。當您要移除最後一個密碼金鑰，而且沒有設定密碼時，LeapMux 會要求您先設定密碼。

## 變更密碼、電子郵件地址或名稱 {#change-your-password-email-or-name}

{{< screenshot src="preferences-account" alt="Preferences 的 Account 類別。頂端的通知說明工作階段已通過驗證，並有 End Now 按鈕。下方是 Profile 與 Email 區段。" caption="在需要登入的 Hub 上，Preferences → Account 的畫面。" >}}

開啟 **Preferences → Account**。

- **Profile：**\ 變更您的使用者名稱或顯示名稱，然後按一下 **Save Profile**。
- **Email：**\ 輸入新的地址，然後按一下 **Change Email**。如果 Hub 可以傳送電子郵件，在您確認新地址之前，會保留舊地址。管理員的地址會立即變更，因此請在變更後[確認該地址](#confirm-your-email-address)。
- **Password：**\ 輸入新的密碼，然後按一下 **Change Password**。如果您的帳號還沒有密碼，按鈕則為 **Set Password**。此瀏覽器會保持登入狀態。您的所有其他瀏覽器與桌面應用程式都會登出，且每個已連結的應用程式都必須重新要求存取權。
- **Linked accounts：**\ 查看您用來登入的提供者，並按一下 **Unlink** 以移除其中一個。您無法移除唯一的登入方式，因此請先設定密碼。您無法在此處新增登入提供者。

在進行敏感變更之前，LeapMux 會要求您確認身分。確認後的 {{< duration elevation-window >}}內，不會再次要求。若要提早結束這段時間（例如在共用電腦上），請按一下頁面頂端的 **End Now**。如需確切的規則，請參閱[登入與權限提升](/docs/security/authentication/)。

### 確認您的電子郵件地址 {#confirm-your-email-address}

您只能透過已確認的地址復原帳號。**Preferences → Account** 會在您的地址旁顯示 `verified` 或 `unverified`。如果顯示 `unverified`，且 Hub 可以傳送電子郵件，請確認該地址：

1. 在 LeapMux Desktop 中，按一下地址下方的 **Open in Browser**。在網頁瀏覽器中，請從步驟 2 繼續。
2. 按一下 **Resend Code**。Hub 會將驗證碼傳送到該地址。
3. 如果您看到 **Enter the Code**，請按一下該按鈕。然後輸入驗證碼，並按一下 **Verify**。

## 儲存復原金鑰 {#save-your-recovery-key}

您的裝置會加密工作空間的標題，Hub 只會儲存加密後的標題。當您在新裝置上登入時，該裝置會從您的其中一個 Worker 取得標題金鑰，也就是用來解密標題的金鑰。復原金鑰（Recovery Key）是標題金鑰的副本，以備沒有任何 Worker 可用時使用。

1. 開啟 **Preferences → Account**。
2. 在 **Recovery Key** 下方，按一下 **Download Recovery Key**。瀏覽器會儲存檔案 `leapmux-recovery-key.txt`。
3. 將檔案存放在安全的地方，例如密碼管理工具。LeapMux 無法還原此檔案。

復原金鑰只能用來解密標題。復原金鑰並不是密碼，因此任何人都無法用來登入，也無法用來[復原您的帳號](#recover-your-account)。但是，任何同時擁有此檔案與 Hub 資料的人，都可以讀取您的標題。

如果您的帳號還沒有工作空間，**Download Recovery Key** 會停用。如果裝置沒有目前使用中的標題金鑰，此按鈕也會停用。

移除 Worker 後，如果您還有其他 Worker，您的其中一部裝置會建立[新的標題金鑰](/docs/self-hosting/managing-workers/#remove-a-worker)，讓已移除的 Worker 無法讀取新的標題。您先前用來下載復原金鑰的瀏覽器隨後會在按鈕上方顯示通知。請重新下載復原金鑰，並刪除舊檔案。

### 裝置無法讀取標題 {#a-device-cannot-read-the-titles}

當裝置沒有標題金鑰時，側邊欄會以 **Locked workspace** 取代標題，並在清單上方顯示通知。您仍然可以開啟這些工作空間並使用其分頁，但無法在此裝置上建立或重新命名工作空間。

- **啟動您的其中一個 Worker。**\ 裝置會從該 Worker 取得標題金鑰，標題隨即顯示。
- **沒有任何 Worker 能啟動：**\ 在通知中按一下 **Import Recovery Key…**。將檔案中的整行文字複製到輸入框，然後按一下 **Import**。
- **復原金鑰也遺失了：**\ 按一下 **Start Over…**。LeapMux 會建立新的標題金鑰，您就能再次建立與重新命名工作空間。

{{< callout type="warning" >}}
執行 **Start Over** 之後，您將無法讀取現有工作空間的標題，除非仍保有舊標題金鑰的 Worker 再次連線。工作空間及其分頁都會保留，您也可以重新命名這些工作空間。
{{< /callout >}}

通知也可能指出您的裝置使用較舊的標題金鑰。這表示其他裝置已建立新的標題金鑰（例如在您移除 Worker 之後），或您匯入了舊的復原金鑰。請啟動 Worker，或匯入您目前的復原金鑰。

在命令列中，`leapmux workspace recovery-key export --output <file>` 會將復原金鑰寫入檔案，`leapmux workspace recovery-key import <file>` 則會讀取該檔案。`leapmux workspace recovery-key start-over --yes` 的作用與 **Start Over…** 相同。

## 登出其他裝置 {#sign-out-another-device}

開啟 **Preferences → Account**。**Sessions** 會顯示已登入您帳號的每個瀏覽器與每個 LeapMux Desktop。您可以看到每個項目的上次使用時間、登入時間、不再使用時會自動結束的時間，以及登入時的來源位址。標記 **This session** 表示您目前使用的工作階段。

- **Sign Out** 會結束一個工作階段。
- **Sign Out All Others** 會結束您目前的工作階段以外的所有工作階段。已連結的應用程式會保留存取權。

確認之後，工作階段會立即結束。LeapMux 在此處不會要求您輸入密碼。您其他機器上的代理程式會繼續執行。在命令列中，`leapmux auth sessions` 會顯示此清單，`leapmux auth revoke-session <session>` 則會結束一個工作階段。

如果有人知道您的密碼，或持有該裝置上的密碼金鑰，就可以再次登入。如果裝置遭竊，請依照[終止存取權](/docs/security/end-access/)中的步驟操作。

在 Solo 模式中，此清單會顯示透過網路登入的瀏覽器與手機。同一台電腦上的 LeapMux Desktop 不在清單中，因為不需要登入。

## 復原您的帳號 {#recover-your-account}

如果您忘記密碼、遺失密碼金鑰，或無法再使用登入提供者，可以復原帳號。Hub 必須能夠傳送電子郵件，而且您的帳號必須有一個在 **Preferences → Account** 中標記為 `verified` 的地址。如果標記為 `unverified`，請立即[確認該地址](#confirm-your-email-address)。

{{< callout type="warning" >}}
復原會移除您的所有密碼金鑰、登出您的所有瀏覽器，並終止每個已連結應用程式的存取權。如果您選擇新的密碼金鑰而不是新的密碼，則也會移除您的舊密碼。已連結的登入提供者會保留。
{{< /callout >}}

1. 在登入頁面上，按一下 **Can't sign in?**。
2. 輸入您的電子郵件地址或使用者名稱，然後按一下 **Send Recovery Link**。
3. 在 1 小時內開啟電子郵件中的連結。此連結只能使用一次。
4. 設定新的密碼，或新增新的密碼金鑰。

即使沒有符合的帳號，頁面也會顯示相同的訊息，因此如果沒有收到電子郵件，請檢查拼字。如果沒有 **Can't sign in?** 連結，或您的地址尚未確認，請聯絡管理員重設您的密碼。

## 已連結的應用程式 {#connected-apps}

已連結的應用程式是不需要您的密碼就能使用您帳號的程式，例如執行 `leapmux auth login` 之後的 `leapmux` 命令。應用程式只會取得您允許的權限，在 Solo 模式中也是如此。LeapMux Desktop 不是已連結的應用程式，因為其登入方式與瀏覽器相同。

### 決定是否允許應用程式 {#decide-whether-to-allow-an-app}

{{< screenshot src="oauth-consent" alt="名為 Deploy Bot 的應用程式的 Authorize an unverified app? 頁面。其中顯示紅色警告、帳號、應用程式的重新導向位址，以及帶有勾號的權限清單。按鈕為 Deny 與 Allow。" caption="已勾選的權限是應用程式要求的權限。" >}}

當程式要求存取權時，您的 Hub 會在瀏覽器中顯示此頁面。按一下 **Allow** 之前，請檢查 3 件事。如果程式提供一組代碼供您輸入，則頁面的標題為「Authorize an app」（授權應用程式），按鈕則為 **Authorize**。

1. **這是您自己啟動的嗎？**\ 如果不是，請按一下 **Deny**。標題「Authorize an unverified app?」（要授權未經驗證的應用程式嗎？）表示沒有管理員檢查過該應用程式。
2. **這是您的帳號嗎？**\ 也請確認您認得應用程式的重新導向位址。
3. **應用程式需要這些權限嗎？**\ 下表中的權限會讓應用程式控制您的機器。

| 權限 | 應用程式可以執行的動作 |
| --- | --- |
| `terminal:write` | 開啟終端機並執行任何命令。包含 `terminal:read` 與 `worker:exec`。 |
| `worker:exec` | 不需終端機即可執行任何程式。 |
| `agent:write` | 將提示詞傳送給您的代理程式，並回應其核准要求。代理程式接著就能代替應用程式執行命令。 |
| `file:write` | 建立與取代檔案。包含 `file:read`。 |
| `browser:write` | 在您的瀏覽器分頁中執行動作，並取得其控制權。 |
| `tunnel:open` | 存取您機器所在網路中的任何服務。 |

具有 `account:write` 的應用程式可以變更您的個人資料與帳號設定。這類應用程式也可以變更您的密碼，但只有在您於瀏覽器中確認時才可以。請參閱[應用程式絕對無法執行的操作](/docs/security/authentication/#what-an-app-can-never-do)。

以 `admin:` 開頭的權限可以控制整個 Hub。只有管理員才能允許這些權限。

如果您的電子郵件地址已經確認，每當有應用程式取得存取權時，Hub 都會傳送電子郵件給您。

### 終止應用程式的存取權 {#end-the-access-of-an-app}

開啟 **Preferences → Apps**。**Connected apps** 會顯示每個應用程式，並在其下方顯示執行該應用程式的機器。您可以看到每台機器的名稱、權限、上次使用時間，以及您新增該機器的日期。除非您執行 `leapmux auth login` 時使用了 `--device-name`，否則 `leapmux` 命令會以作業系統作為名稱。如果兩台機器的名稱相同，您可以依日期區分。

- **Revoke** 會終止該應用程式在一台機器上的存取權。該應用程式在您的其他機器上會繼續運作。
- **Disconnect** 會終止該應用程式在所有機器上的存取權。

對話方塊會詢問您是否確定，確認後存取權會立即終止。LeapMux 在此處不會要求您輸入密碼。`leapmux auth credentials` 會在終端機中顯示相同的清單。

如果您遺失了裝置，只執行此操作並不足夠，因為該裝置的瀏覽器會[保持登入狀態](#sign-out-another-device)。如需裝置遭竊時的處理步驟，請參閱[終止存取權](/docs/security/end-access/)。

### 註冊您自己的應用程式 {#register-your-own-app}

當您撰寫的程式會要求他人授予 LeapMux 帳號的存取權時，就需要註冊應用程式。您自己使用的指令碼不需要註冊，請使用 `leapmux` 命令。

{{< screenshot src="preferences-apps" alt="Preferences 的 Apps 類別，其中已連結應用程式的清單為空，App registrations 下方則有 3 個內建應用程式及其權限" caption="管理員看到的 Preferences → Apps。" >}}

1. 開啟 **Preferences → Apps**。
2. 在 **App registrations** 下方，按一下 **Register an App**。
3. 輸入名稱、應用程式可以使用的確切重新導向位址，以及應用程式可以要求的權限。當某項權限包含另一項權限時，表單會同時選取兩者。
4. 選擇應用程式的類型。**Public** 適用於供他人安裝的程式。**Confidential** 適用於能夠保管機密資訊的伺服器。
5. 按一下 **Register**。如果是 Confidential 應用程式，請立即複製密鑰。Hub 無法再次顯示該密鑰。

只有您可以看到並使用該應用程式。管理員可以為 Hub 上的所有人註冊應用程式。

您之後可以編輯權限。LeapMux 會立即收回已移除的權限；授予新的權限之前，則會再次詢問每位使用者。**Retire** 會淘汰該應用程式，並終止其所有存取權。

接下來，如需第一次呼叫 Hub 的說明，請參閱[以 LeapMux 為基礎開發應用程式](/docs/guides/build-an-app/)。

## 相關頁面 {#related}

- 如需從終端機登入的說明，請參閱[使用命令列](/docs/cli/cli-guide/)。
- 如需登入有效期間的說明，請參閱[登入與權限提升](/docs/security/authentication/)。
- 管理員若要了解應用程式的相關規則，請參閱[應用程式授權](/docs/self-hosting/app-authorization/)。
