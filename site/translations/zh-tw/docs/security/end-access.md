---
title: "終止存取權"
description: "裝有 LeapMux 的裝置遭竊時的處理方式，以及如何終止應用程式、瀏覽器、Worker、使用者或 Hub 上所有認證資訊的存取權。"
type: docs
weight: 3
source_blob: e8f88c8fec1344b6b7e496a4ac219f2c1677a4d6
---

本頁說明裝置遭竊時的處理方式，以及如何終止對您的帳號或 Hub 的任何其他存取權。

## 裝置遭竊 {#a-device-was-stolen}

請在另一部裝置上依序執行下列步驟。如果該裝置只在 Solo 模式中使用 LeapMux，其 Hub 也在該裝置上，因此只有步驟 6 有幫助。

1. **移除該裝置的密碼金鑰。**\ 開啟 **Preferences → Account**。在 **Passkeys** 下，按一下該密碼金鑰旁的 **Remove**。請先執行此步驟，因為變更密碼後，密碼金鑰仍然有效。如果這是您唯一的密碼金鑰，而且您沒有密碼，LeapMux 會在此要求您設定新密碼。
2. **取消註冊該裝置的 Worker**（如果該裝置執行過 Worker）。在側邊欄的 **Workers** 區段中，開啟該機器的選單，然後選擇 **Deregister…**。如果略過此步驟，持有該裝置檔案的人仍然可以取得能以您的身分執行操作的認證資訊。執行此步驟後，該裝置不會再取得工作空間標題與[共享記憶](/docs/workspace/shared-memory/)之後的變更，但會保留已有的副本。如果這是您唯一的機器，[您會同時失去這兩者](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)，因此應用程式會再次詢問您。
3. **變更您的密碼。**\ 在 **Password** 下輸入新密碼，然後按一下 **Change Password**。此操作會讓所有其他工作階段、所有應用程式認證資訊與所有服務權杖（token）失效，包括竊賊在此期間建立的項目。
4. **檢查您的帳號。**\ 確認電子郵件地址、密碼金鑰與已連結的帳號都屬於您，**Sessions** 只顯示標有 **This session** 的工作階段，而且您認得 **Workers** 下的每一台機器。
5. **檢查每個 Worker 上的自動化。**\ 檢視每台機器上的自動化，並暫停或刪除您不認識的項目。在您終止應用程式或裝置的存取權之後，自動化仍會在其 Worker 上繼續執行。
6. **終止 LeapMux 無法控制的存取權。**\ 該裝置還存有您的程式開發代理程式的登入資訊、SSH 金鑰與 Git 權杖。請透過各自的提供者逐一撤銷這些認證資訊，並從其他機器移除該裝置的 SSH 金鑰。

**如果您無法登入**，或無法以 LeapMux 接受的任何方式證明身分，請使用登入頁面上的 **Can't sign in?** 連結[復原帳號](/docs/preferences/account/)。只有在 Hub 能夠傳送電子郵件時，才會顯示此連結。復原帳號會同時完成步驟 1 與步驟 3。請在復原後執行步驟 2。

**管理員**也可以代您執行步驟 1 到 3：

```bash
leapmux admin worker list --user alice
leapmux admin worker deregister <worker>
leapmux admin user reset-password alice
```

`reset-password` 會要求輸入新密碼、刪除所有密碼金鑰，並讓該使用者的所有工作階段、應用程式認證資訊、服務權杖與委派權杖失效。如果該裝置是使用者唯一的機器，請在 `admin worker deregister` 加上 `--remove-only-copy`。之後，該使用者在 LeapMux 中就不再有工作空間標題與共享記憶。

遭竊 Worker 的磁碟上存有對話、終端機輸出、您所有工作空間的標題，以及共享記憶，且全都未加密。請在每個 Worker 上使用作業系統的磁碟加密功能。

## 終止某一種存取權 {#end-one-kind-of-access}

| 要終止的項目 | 在應用程式中 | 使用命令 |
| --- | --- | --- |
| 一台電腦上的一個應用程式，或一個服務權杖 | **Preferences → Apps → Revoke** | 若為 `leapmux` 命令：在該電腦上執行 `leapmux auth logout` |
| 某個應用程式（在所有裝置上） | **Preferences → Apps → Disconnect** | |
| 您的其中一個瀏覽器，或一台電腦上的 LeapMux Desktop | **Preferences → Account → Sessions → Sign Out** | `leapmux auth revoke-session <session>` |
| 您的所有其他瀏覽器與桌面應用程式 | **Preferences → Account → Sessions → Sign Out All Others** | |
| 您的所有瀏覽器與應用程式，目前使用中的除外 | **Preferences → Account → Change Password** | `leapmux auth change-password` |
| 一個 Worker | 該機器選單中的 **Deregister…** | `leapmux worker deregister <worker>` |
| 其他使用者的一個瀏覽器 | | `leapmux admin session revoke <session>` |
| 某位使用者的所有瀏覽器與應用程式 | | `leapmux admin session revoke-user <user>` |
| 某位使用者的所有瀏覽器、應用程式與密碼金鑰 | | `leapmux admin user reset-password <user>` |
| Hub 上的所有認證資訊 | | [輪替 pepper](/docs/security/encryption-and-data/#end-every-credential-at-once) |

存取權會立即終止。Hub 也會中斷使用該認證資訊的所有現有連線，因此應用程式無法繼續透過先前建立的加密連線讀取資料。使用 `leapmux recover` 進行的變更，會在幾秒內套用至執行中的 Hub。

- **設定新密碼**不會移除您的密碼金鑰，也不會終止 Worker 的存取權，因為 Worker 有自己的認證資訊。
- **移除密碼金鑰**不會結束先前以該密碼金鑰登入的工作階段。請在 **Sessions** 下結束該工作階段。
- **結束工作階段**不會移除建立該工作階段所用的密碼或密碼金鑰。持有其中任何一項的人都可以再次登入，因此在裝置遭竊後，只結束工作階段並不足夠。

## 相關頁面 {#related}

- [登入與權限提升](/docs/security/authentication/)：說明每種認證資訊，以及在未主動終止時的有效期間。
- [帳號與已連結的應用程式](/docs/preferences/account/)：說明應用程式中的密碼金鑰、密碼與已連結的應用程式。
- [管理執行中的 Hub](/docs/self-hosting/admin-cli/)：提供管理使用者與權杖的命令。
