---
title: "登入與權限提升"
description: "誰可以登入 LeapMux Hub、Hub 為何會再次要求輸入密碼、哪些認證資訊能以您的身分執行操作，以及每一種的有效期間。"
type: docs
weight: 2
source_blob: 15b66a04c1edbcd1b31623d9c00368a50625f69c
---

本頁回答 3 個問題：誰可以登入、LeapMux 為何有時會再次要求輸入密碼，以及哪些認證資訊能以您的身分執行操作、有效期間多長。

裝置遭竊了嗎？請前往[終止存取權](/docs/security/end-access/)。

## 誰可以登入 {#who-can-sign-in}

| LeapMux 的執行方式 | 誰擁有存取權 |
| --- | --- |
| Solo 模式 | 名稱為 `solo` 的單一帳號。以您的作業系統帳號執行的程式不需要登入。網頁瀏覽器則需要密碼。請參閱 [Solo 模式](/docs/security/trust-model/#solo-mode)。 |
| 供多人使用的 Hub | 所有擁有帳號的人。 |

在新的 Hub 上，第一位訪客會建立第一個帳號，而此帳號就是管理員。因此，請在其他人能夠連線至 Hub 之前，先[建立管理員](/docs/self-hosting/recover/#create-the-first-administrator)。之後，註冊帳號的功能就會關閉。管理員可以[逐一建立帳號](/docs/self-hosting/admin-cli/#create-an-account)，或開放所有人註冊帳號。

登入時可以使用下列任一種方式：

- **密碼：**\ 8 到 128 個可列印的 ASCII 字元。
- **密碼金鑰：**\ 可在網頁瀏覽器中使用，且必須透過 `public_url` 中的位址存取。該位址需要網域名稱與 HTTPS。未設定 `public_url` 的 Hub 只接受在 `http://localhost` 使用密碼金鑰。密碼金鑰無法在 LeapMux Desktop 或 Solo 模式中使用。
- **登入提供者：**\ 例如 GitHub 或您的公司帳號。由管理員[新增提供者](/docs/self-hosting/sign-in-providers/)。

如果 Hub 能夠傳送電子郵件，新使用者必須先確認電子郵件地址，帳號才能使用。管理員不受此限制。

登入狀態若連續 7 天未使用，就會失效。您可以透過 `session_duration_seconds` 設定變更這段時間。

## LeapMux 為何會再次要求輸入密碼 {#why-leapmux-asks-for-your-password-again}

即使您已經登入，LeapMux 仍會在敏感操作之前要求您再次證明身分。這就是**權限提升**。如果有人使用您未關閉的瀏覽器，或取得您工作階段 cookie 的副本，權限提升會限制對方能執行的操作。在未證明身分的情況下，對方無法變更您的密碼，也無法管理 Hub，但仍然可以使用您的代理程式、終端機與檔案。

每次證明身分的有效期間為 **{{< duration elevation-window >}}**。每次執行敏感操作都會延長有效期間，但絕不會超過證明身分後的 {{< duration elevation-cap >}}。使用密碼或密碼金鑰登入也算是證明身分，有效期間為 {{< duration fresh-authentication-window >}}。

{{< screenshot src="preferences-admin" alt="Preferences 中 Administration 下的 Network Access 頁面。頂端的通知說明工作階段在指定時間之前處於已驗證狀態，並提供 End Now 按鈕。" caption="離開共用電腦時，請按一下 End Now。" >}}

### 需要權限提升的操作 {#what-needs-elevation}

- 變更或設定密碼、變更電子郵件地址，以及解除登入提供者的連結
- 新增、重新命名與移除密碼金鑰
- 允許應用程式使用您的帳號
- 註冊 Worker：核准其代碼、建立註冊金鑰、第一次連線至 SSH 機器，或啟用 **Run local Worker on this device**
- 註冊應用程式、編輯應用程式、為應用程式擔保，以及變更應用程式是否可以要求權限提升
- 管理 Hub，包括僅檢視管理資訊

有些操作只會移除存取權。這些操作不需要權限提升，因為您必須能夠迅速執行：對應用程式執行 **Revoke**、**Disconnect** 與 **Retire**，對工作階段執行 **Sign Out**，對新 Worker 的代碼執行 **Deny**，以及對 Worker 執行 **Deregister…**。

### 證明身分的方式 {#how-you-prove-your-identity}

| 您的帳號擁有 | 證明身分的方式 |
| --- | --- |
| 密碼 | 輸入密碼 |
| 密碼金鑰 | 使用密碼金鑰 |
| 只有已連結的登入提供者 | 在該提供者重新登入 |
| 以上皆無 | 無法證明身分。如果您的電子郵件地址已通過驗證，在登入後的 {{< duration fresh-authentication-window >}}內，可以新增第一個密碼或密碼金鑰。 |

在 Distributed 模式中，LeapMux Desktop 會開啟您的網頁瀏覽器來進行此操作。

以登入提供者證明身分的強度較弱，只能表示您的瀏覽器在該提供者仍處於登入狀態。例如，無法要求 GitHub 再次詢問密碼。若要有真正的第二道檢查，請新增密碼或密碼金鑰。

### 命令列中的權限提升 {#elevation-on-the-command-line}

命令絕不會在終端機中要求輸入您的密碼。需要權限提升時，命令會開啟您的瀏覽器，或顯示一個位址與一組簡短代碼，供您在任何瀏覽器中輸入。在瀏覽器中確認後，命令就會繼續執行。

- **認證資訊無法自行確認。**\ 只有已登入的瀏覽器才能確認。因此，竊取認證資訊檔案的人無法啟動新的權限提升，但可以使用仍然有效的權限提升。
- **指令碼執行時沒有人可以確認。**\ 需要權限提升的命令若在沒有終端機的情況下執行，會立即失敗。設計自動化工作時，請避免使用需要權限提升的命令。
- **LeapMux 中的分頁絕不會取得權限提升。**\ 代理程式或終端機的認證資訊無法提升權限。

有 6 個管理員命令只接受瀏覽器工作階段，或透過 `leapmux auth login` 進行的登入，因為這些命令會建立或接管帳號：

- `admin user create`、`reset-password`、`grant-admin` 與 `revoke-admin`
- 搭配 `--email` 或 `--email-verified` 的 `admin user update`
- `admin api-token issue`，因為帳號的權杖（token）能以帳號擁有者的身分執行操作

對於這些命令，Hub 會拒絕服務權杖與其他應用程式，即使已取得權限提升也一樣。

## 哪些認證資訊能以您的身分執行操作，以及有效期間 {#what-can-act-as-you-and-for-how-long}

| 認證資訊 | 持有者 | 可存取的範圍 | 有效期間 |
| --- | --- | --- | --- |
| 工作階段 | 您的瀏覽器或 LeapMux Desktop。[**Sessions**](/docs/preferences/account/#sign-out-another-device) 會顯示每一個工作階段。 | 您帳號中的所有內容 | 連續 7 天未使用即失效 |
| 應用程式認證資訊 | 登入後的 `leapmux` 命令，或[已連結的應用程式](/docs/preferences/account/#connected-apps) | 您允許的[權限](/docs/self-hosting/app-authorization/) | 連續 {{< duration refresh-token digits >}}未使用即失效，且最長為 {{< duration absolute-cap digits >}} |
| 服務權杖 | 指令碼。由管理員[核發](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script) | 管理員選擇的權限 | `--ttl` 指定的時間，最多 {{< duration absolute-cap digits >}}。帳號設定新密碼時會提前失效。 |
| 委派權杖 | Worker，供其代理程式與終端機分頁中的 `leapmux` 命令使用 | [擁有者的所有 Worker 與工作空間](/docs/security/trust-model/#what-an-agent-can-reach)，不含管理權限 | {{< duration access-token digits >}}。只要其中任一分頁仍開啟，Worker 就會為此權杖續期。 |
| Worker 認證資訊 | Worker，存放於 `credentials.json` | 該 Worker 的連線，以及為其擁有者取得新的委派權杖 | 直到您取消註冊該 Worker 為止 |

應用程式認證資訊包含兩項機密資訊。存取權杖（access token）的有效期間為 {{< duration access-token >}}。重新整理權杖（refresh token）則用來取得新的存取權杖。如果有人在重新整理權杖被取代超過 60 秒後，仍使用舊的重新整理權杖，Hub 會視為遭竊，並讓該認證資訊失效。

部分機密資訊只在短時間內有效：

- **應用程式的授權碼**有效期間為 {{< duration authorization-code-ttl >}}。
- **裝置代碼**的有效期間為 {{< duration device-code-ttl >}}。
- **新 Worker 的代碼**有效期間為 {{< duration registration-code-ttl >}}。在您核准之前，此代碼不會提供任何存取權。
- **Worker 的註冊金鑰**有效期間為 {{< duration registration-key-ttl >}}。

### 應用程式絕對無法執行的操作 {#what-an-app-can-never-do}

應用程式只會取得您自身權限的一部分，絕不會取得您沒有的權限。任何針對您帳號的權限，都無法讓應用程式執行下列操作：

- 新增或移除密碼金鑰
- 變更您的電子郵件地址
- 解除登入提供者的連結
- 終止其他應用程式的存取權
- 查看或結束您的工作階段。`leapmux` 命令是例外：執行 `leapmux auth login` 之後，這兩項操作都可以執行。

具備 `admin:` 權限的應用程式會代表管理員執行操作，因此能在 Hub 上執行更多操作。例如，可以淘汰其他應用程式、刪除帳號，或移除登入提供者。

您的密碼不在此清單中。具備 `account:write` 權限的應用程式，如果其註冊設定允許權限提升，而且您在瀏覽器中確認，就可以變更密碼。即使您之後終止該應用程式的存取權，新密碼仍會保留。請只對您願意託付整個帳號的應用程式，同時授予 `account:write` 與權限提升。

授予 `memory:write` 與 `automation:write` 權限時，也需要同樣謹慎。具備 `memory:write` 的應用程式可以撰寫[指示](/docs/workspace/shared-memory/)，而您每台機器上的代理程式都會遵循這些指示；具備 `automation:write` 的應用程式可以排程[自動化](/docs/automations/)，即使在應用程式中斷連線後仍會執行命令並啟動代理程式。

自動化的 webhook 接收端點只接受具備 `automation:fire`（用於 Doorbell 端點）或 `automation:deposit`（用於 Sealed Mailbox 端點）權限的 OAuth Bearer 權杖，且一律拒絕瀏覽器工作階段 cookie。在 Worker 上管理 Web Push 訂閱與 Messaging channels，需要擁有者具備 `worker:admin` 權限的直接工作階段；分頁中的代理程式無法建立、修改或刪除通知頻道。

如果 Hub 能夠傳送電子郵件，且您的地址已通過驗證，每當有應用程式取得您帳號的認證資訊，或有 Worker 註冊時，Hub 都會寄信通知您。變更密碼後，Worker 仍會保有存取權，因此請[取消註冊](/docs/machines/workers/#remove-a-machine)您不認得的 Worker。

## 防範猜測攻擊 {#protection-against-guessing}

- **速率限制：**\ Hub 會限制密碼錯誤、reCAPTCHA v3 或 Turnstile 拒絕人機驗證、證明身分失敗、變更電子郵件地址、新 Worker 的代碼錯誤，以及未登入請求的次數。部分限制依 IP 位址計算。對於 IPv6，限制會將每個 /64 網路計為一個位址。如果使用反向代理，請設定 `trusted_proxy_ranges`。否則，Hub 看到的所有使用者都來自同一個位址，一個人輸入錯誤的密碼就可能導致所有人無法登入。
- **使用者名稱與電子郵件地址：**\ 登入遭拒時，無論使用者名稱是否存在，所需的時間都相同。如果 Hub 能夠傳送電子郵件，使用已有帳號的地址註冊帳號時，收到的回應會與使用新地址時相同，而且 Hub 會寄信通知該地址的擁有者。不過，註冊帳號時，如果使用者名稱已有人使用，Hub 仍會告知。
- **密碼金鑰：**\ 使用密碼金鑰登入時，不會要求輸入使用者名稱，因此陌生人無法藉此得知哪些帳號擁有密碼金鑰。對於未知的密碼金鑰、已移除的密碼金鑰，以及已刪除帳號的密碼金鑰，Hub 都會以相同的訊息拒絕。Hub 的記錄檔會記載原因。
- **人機驗證：**\ 登入、註冊帳號與帳號復原都受到人機驗證保護。內建的人機驗證需要 HTTPS，因此請將 `public_url` 設定為 HTTPS 位址。如果沒有設定，Hub 會接受未經人機驗證的登入，並在記錄檔中寫入警告。

如需具體數值與確切規則，請參閱[設定選項參考資料](/docs/self-hosting/configuration-reference/#rate-limits)。

## 管理員檢查清單 {#checklist-for-administrators}

1. 讓 Hub 透過 HTTPS 提供服務，並設定 `public_url`、`secure_cookies` 與 `trusted_proxy_ranges`。請參閱[反向代理](/docs/self-hosting/reverse-proxy/)。
2. 在其他人能夠連線至 Hub 之前，先建立管理員。
3. 將資料庫與 `encryption.key` 一起備份，並以加密方式儲存副本。請參閱[升級、備份與移除](/docs/self-hosting/upgrade-backup-remove/)。
4. 如果某個作業系統帳號也會執行代理程式，請勿在該帳號下儲存具備 `admin:` 權限的登入資訊。
5. 將註冊金鑰與 Worker 的 `credentials.json` 檔案視同密碼保管。
6. 使用非 `root` 且不能免密碼使用 `sudo` 的帳號執行每個 Worker。請參閱[代理程式可存取的範圍](/docs/security/trust-model/#what-an-agent-can-reach)。
7. 向使用者說明如何[檢查已變更的 Worker 金鑰](/docs/machines/workers/)。
8. 有成員離開團隊時，執行 `leapmux admin user delete <user>`。此命令會讓該使用者的所有認證資訊失效、取消註冊所有 Worker，並刪除其工作空間。

## 相關頁面 {#related}

- [終止存取權](/docs/security/end-access/)：說明如何終止各種存取權，以及裝置遭竊後的處理方式。
- [帳號與已連結的應用程式](/docs/preferences/account/)：說明應用程式中的各個步驟，包括密碼金鑰、復原與應用程式權限。
- [信任模型](/docs/security/trust-model/)：說明 Hub 看得到哪些資料，以及加密無法保護哪些部分。
- [管理執行中的 Hub](/docs/self-hosting/admin-cli/)：提供管理帳號與權杖的命令。
