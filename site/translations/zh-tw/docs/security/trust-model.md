---
title: "信任模型"
description: "LeapMux Hub 看得到與看不到哪些資料、Hub 遭入侵時加密為何無法保護您，以及代理程式、分頁與 SSH 機器可存取的範圍。"
type: docs
weight: 1
source_blob: e296ddcfcc2ba4b60bb1c0dfb629d849deed47c9
---

本頁說明 Hub 看得到哪些資料、加密無法防範哪些風險，以及代理程式可存取的範圍。Hub 是位於應用程式與您的機器之間的伺服器。LeapMux 首頁將其稱為中繼伺服器。

重點如下：

- **只負責傳遞訊息的 Hub 無法讀取您的工作內容。**\ 應用程式與 Worker（執行代理程式的程式）會對聊天、終端機與檔案進行端對端加密。
- **Hub 遭入侵時，加密無法保護您。**\ 您的身分由 Hub 判定。由攻擊者控制的 Hub 能以您的身分在您的機器上執行操作。
- **凡是 Worker 的帳號能執行的操作，代理程式都能執行。**\ worktree 只會分隔檔案，並不是沙盒。

因此，請使用您自己執行的 Hub，或由您願意託付機器的人所營運的 Hub。

```mermaid
flowchart LR
    Frontend["Frontend（瀏覽器或 LeapMux Desktop）"]
    Hub["Hub（帳號、版面配置、中繼）"]
    Worker["Worker（代理程式、終端機、檔案）"]

    Frontend <-->|"HTTPS"| Hub
    Hub <-->|"HTTPS 與 WebSocket"| Worker
    Frontend -.->|"端對端加密連線，由 Hub 轉送"| Worker
```

虛線代表加密連線。加密連線會經過 Hub，但 Hub 無法讀取其內容。實線上的其餘流量則可由 Hub 讀取，例如您的登入資訊與工作空間的版面配置。

## Hub 看得到與看不到的資料 {#what-the-hub-can-and-cannot-see}

在下表中，「Hub」指的是所有能讀取其記憶體、記錄檔，或同時讀取其資料庫與金鑰檔案的人。

| Hub **看得到**的資料 | Hub **看不到**的資料 |
| --- | --- |
| 您的使用者名稱、顯示名稱與電子郵件地址，以及密碼的雜湊值 | 您與代理程式的聊天：提示詞、回覆、工具呼叫及其結果 |
| 您的登入記錄：時間、IP 位址，以及使用的瀏覽器或應用程式 | 您在終端機中輸入的內容及其輸出 |
| 您的密碼金鑰（公開部分）、已連結的登入提供者、已連結的應用程式及其權限 | 檔案與差異的內容 |
| 工作空間標題或共享記憶的每項變更：ID、版本號碼、時間、大小級距，以及進行變更的機器 | 工作空間與分頁的標題，以及儲存庫的名稱、路徑與分支 |
| 這類變更屬於標題還是共享記憶 | [共享記憶](/docs/workspace/shared-memory/)的條目、指示與角色 |
| 您的版面配置：每個分頁的類型、位置與所屬 Worker，以及 tile 與視窗的大小 | 瀏覽器分頁中的頁面 |
| 檔案分頁或 artifact 分頁使用的檢視方式，例如差異 | 您的 artifact 及其標題 |
| 您的 Worker：ID、公開金鑰、IP 位址、連線狀態與上次連線時間 | Worker 的名稱、主機名稱與作業系統 |
| 各位置的順序、該順序的變更，以及每個位置的 Worker 與 ID | 該 ID 對應的 checkout 或資料夾。針對每個工作空間，Worker 會透過加密連線，向應用程式提供獨立的位置 ID。 |
| 某個工作空間有釘選的資料夾，以及該資料夾位於哪個 Worker 上 | 該資料夾的路徑 |
| 您的帳號偏好設定，以及目前使用中的用戶端 | 您的 token 用量與費用 |
| 用戶端何時要求 Hub 隱藏您其他裝置上的設定提醒 | Worker 上有哪些檔案需要修復 |
| Webhook 接收中繼資料（目標 Worker、事件 ID、時間戳記與密文大小），以及由哪個 Worker 持有訊息接聽器租約 | Sealed Mailbox webhook 酬載、Web Push 通知文字，以及 Messaging channel 的權杖（token）、目標與允許清單 |
| 每則加密訊息的時間與大小 | 任何加密訊息的內容 |
| 完全看不到您的搜尋查詢或本機索引檔案 | 您的搜尋查詢、搜尋結果，以及 Worker 上的本機搜尋索引 |

### LeapMux 如何保護工作空間標題 {#how-leapmux-protects-workspace-titles}

您的每台機器都會保存您所有工作空間的標題，以及完整的[共享記憶](/docs/workspace/shared-memory/)。Hub 兩者都不會保存，只負責傳遞變更：進行變更的機器會為您的其他機器加密該變更，只有這些機器能夠解密。當每台機器都取得加密後的變更時，或在 {{< duration account-store-retention >}}後，Hub 就會刪除該變更。如果目前已註冊的機器全都沒有某項變更，Hub 會將該變更保留更久，因為重新連線的機器可能仍需要該變更。

如果 Hub 只是讀取自己的記憶體、資料庫與流量，這種加密能夠保護標題與共享記憶。不過，這項保護有下列限制：

- **蓄意攻擊您的 Hub 能以您的身分執行操作，**\ 因此可以讀取、變更與刪除所有標題與共享記憶。有些手法不會留下任何痕跡：偽造時間、偽造已刪除工作空間的清單、讓舊的文字重新出現，以及提供不完整的副本。
- **這類 Hub 也可以向您的機器提供假的金鑰，**\ 冒充這些機器從未見過的機器，進而讀取傳送給該機器的內容。這類 Hub 還可以用您的名義註冊自己的機器，該機器隨即會取得所有內容。應用程式無法告訴您某個金鑰是假的。若要檢查新的機器，請將該機器上 `leapmux daemon worker status` 的 `Key SHA-256` 行，與另一台機器上 `leapmux daemon worker cross-worker-pins list` 的輸出進行比對。
- **您移除的機器**會保留已有的副本，但不會取得之後的變更。
- **每台機器都會保存所有內容。**\ 聊天只存放在其代理程式所在的機器上，[側邊聊天](/docs/agents/side-chats/#find-a-side-chat-again)與您選取的文字則只存放在回答其第一個問題的代理程式所在的機器上。不過，標題與共享記憶會存放在您的所有機器上。[拒絕來自您其他 Worker 的存取](/docs/self-hosting/managing-workers/#refuse-your-other-workers)的選項不會改變這一點。

### Worker 上的本機搜尋索引 {#local-search-indexes-on-a-worker}

每個 Worker 都會在自己的資料目錄中維護兩個本機、可隨時捨棄的 SQLite 索引檔案，檔案權限為 `0600`：`search.db`（聊天與 artifact）與 `search-code.db`（工作空間程式碼）。共享記憶、審查評論草稿與自動化會直接在各個 Worker 上搜尋，不會將其內容寫入 `search.db`。Hub 絕不會收到明文搜尋查詢、搜尋結果或索引內容；每次搜尋 RPC 都會透過應用程式或 CLI 與各個 Worker 之間的端對端加密連線傳輸。

- **實體清除：**\ 當您刪除或徹底清除聊天或 artifact，或執行 **Clear Search Data…** 時，Worker 會刪除對應的索引列、清空詞彙表、最佳化 FTS5 索引，並對 WAL 執行檢查點作業，避免已刪除的位元組殘留在 `search.db` 或 `search.db-wal` 中。
- **擁有者重設：**\ 如果某個 Worker 重新註冊至不同的帳號，Worker 會偵測到擁有者變更、移除這兩個本機索引檔案，並為新的擁有者重新建立索引。

## 加密無法防範的風險 {#what-the-encryption-does-not-protect-you-from}

Worker 無法檢查是誰建立加密連線。您的登入由 Hub 處理，您的身分也由 Hub 告知 Worker。因此，加密無法防範下列風險：

- **遭入侵或惡意的 Hub：**\ Hub 可以用您的名義與您的 Worker 建立自己的加密連線，進而讀取檔案與執行命令，也可以將遭竄改的程式碼傳送至您的網頁瀏覽器。
- **Hub 的管理員：**\ 管理員可以重設您的密碼並以您的身分登入，或為您的帳號核發權杖（token）。
- **您的登入提供者：**\ 只要有人控制您在 GitHub、Google 或其他已連結提供者的帳號，就能以您的身分登入。
- **遭竊的工作階段或認證資訊：**\ 只要有人複製您瀏覽器的工作階段 cookie，或 `leapmux` 命令的認證資訊檔案，就能以您的身分執行操作，直到您[終止該存取權](/docs/security/end-access/)為止。
- **能夠存取 Worker 機器的人：**\ Worker 會將您的對話與終端機輸出保存在[未加密的檔案](/docs/security/encryption-and-data/#on-a-worker)中。該檔案也包含您所有工作空間的標題與共享記憶。

LeapMux Desktop 與 `leapmux` 命令可消除其中一項風險。兩者執行的都是您安裝的程式碼，因此 Hub 無法對其傳送遭竄改的程式碼。其他風險仍然存在。

### Worker 的金鑰能證明什麼 {#what-the-key-of-a-worker-proves}

每個 Worker 都有自己的金鑰。應用程式會在第一次連線時記住該金鑰。如果之後金鑰不同，LeapMux 不會連線，並會要求您檢查金鑰。如需操作步驟，請參閱[您的機器（Worker）](/docs/machines/workers/)。

此金鑰有下列限制：

- **第一次連線時：**\ LeapMux 沒有先前的金鑰可供比對，因此會接受 Hub 告知的金鑰，遭入侵的 Hub 也就可能提供錯誤的金鑰。若要檢查，請將 **Preferences → Advanced → Trusted Worker keys** 下的 SHA-256 值，與在該機器上執行 `leapmux daemon worker status` 所顯示的 `Key SHA-256` 行進行比對。如需各類機器適用的命令，請參閱[您的機器（Worker）](/docs/machines/workers/#when-the-key-of-a-machine-changed)。
- **在網頁瀏覽器中：**\ 比對金鑰的程式碼來自 Hub。
- **遭入侵的 Hub：**\ 不需要其他金鑰，仍然能以您的身分在真正的 Worker 上執行操作。

## 代理程式可存取的範圍 {#what-an-agent-can-reach}

[作業系統權限](/docs/getting-started/operating-system-permissions/)適用於執行代理程式的程式。在 macOS 上，如果某個程式有「完全取用磁碟」（Full Disk Access）權限，該程式啟動的 shell 或代理程式就可以繼承此權限。

代理程式是 Worker 機器上的程式，以 Worker 的作業系統帳號執行：

- 可以讀取與變更該帳號的所有檔案，包括您所選資料夾以外的檔案。[權限](/docs/agents/permissions/)會控制代理程式何時先詢問您。
- 可以讀取該帳號的認證資訊：SSH 金鑰、Git 權杖、Worker 的金鑰檔案，以及 `leapmux` 命令已儲存的登入資訊。
- 可以讀取 Worker 的資料庫。此資料庫也包含您所有工作空間的標題，以及完整的共享記憶，包括您其他機器上的代理程式所儲存的條目。
- 如果該帳號不需要密碼就能使用 `sudo`，或屬於 `docker` 群組，代理程式就可以取得 `root` 權限。
- 在 [Solo 模式](#solo-mode)中，代理程式還可以不經登入就連線至 LeapMux 的本機 socket，並因此成為管理員。

只有作業系統能夠防止這些情況。請使用專屬帳號執行 Worker，或在容器或虛擬機器中執行。

雲端伺服器的第一個帳號通常不需要密碼就能使用 `sudo`。若要檢查某個帳號，請在該帳號的 shell 中執行下列命令：

```bash
sudo -k
sudo -n true
```

第一個命令會讓 `sudo` 忘記您先前輸入的密碼。如果第二個命令顯示錯誤，表示此帳號無法在不輸入密碼的情況下使用 `sudo`。如果沒有顯示任何內容，則表示可以。這時，請使用其他帳號執行 Worker。

在代理程式或終端機分頁中，`leapmux` 命令不需要登入。Worker 的所有分頁共用一份認證資訊，也就是委派權杖，並以此執行這些命令。此權杖代表 Worker 的擁有者執行操作：

- **可存取的範圍：**\ 擁有者的所有工作空間，以及擁有者**每個** Worker 上的代理程式、終端機、檔案與瀏覽器分頁。分頁還可以[讀取其他 Worker 上的 artifact](/docs/workspace/artifacts/#read-from-another-worker)、隱藏或恢復這些 artifact，以及變更群組的標題或摘要。
- **無法執行的操作：**\ 管理 Hub、變更帳號的密碼或個人資料、註冊或取消註冊 Worker、設定開發者工具，以及建立、重新命名、封存或刪除您的一般工作空間。透過 Worker，代理程式**可以**建立、重新命名與刪除[自動化](/docs/automations/)的工作空間。
- **代理程式無法決定自己的權限：**\ 代理程式無法回應自己提出的要求、變更自己的權限，也無法傳送由其提供者執行的斜線命令給自己。不論在哪個 Worker 上，由該代理程式開啟或變更的終端機、代理程式或自動化也無法代為執行這些操作。不過，除了直接或間接（透過其他代理程式）開啟自己的那些代理程式以外，代理程式可以決定其他所有代理程式的權限：不論對方是由該代理程式開啟，還是由您親自開啟，該代理程式都可以回應對方提出的要求，也可以變更對方的權限。
- **代理程式可以立即變更角色、指示、共享記憶設定與啟動預設值，並提供變更後審查與還原功能：**\ LeapMux 不會自動核准這些命令，因此在 **Smart** 模式中的代理程式仍會先詢問 shell 權限；使用 **Bypass permissions** 的代理程式則會立即套用。每項變更都會在[需要您處理的分頁](/docs/workspace/attention/)中顯示審查卡片（即使共享記憶已停用也一樣），其中包含累計差異、在 {{< duration account-store-retention >}}內可還原的較早版本，以及一鍵 **Restore**（包括還原隨角色一併刪除的條目）。代理程式無法清除或延後審查卡片。
- **代理程式可以立即建立或變更自動化：**\ 代理程式可以建立、編輯、暫停或刪除您 Worker 上的任何自動化（包括您自行建立的自動化），也可以為自動化設定檢查命令或 **Bypass permissions**。檢查命令會以您的作業系統帳號執行且不顯示核准要求，即使由代理程式建立也是如此；呼叫 `gh` 的檢查會使用您在該機器上一般的 `gh` 登入資訊。這類變更在您檢視之前就會生效。[需要您處理的分頁](/docs/workspace/attention/)會顯示每項 **New Automation**、**Changed Automation** 與 **Deleted Automation** 及其先前版本，方便您查看代理程式做了什麼，並還原先前的版本。
- **整理共享記憶的自動化**有權執行 `leapmux memory check` 與 `leapmux memory tidy-next`，並查看該 Worker 上所有儲存庫的條目。代理程式也可以建立這類自動化。來自其他代理程式的訊息可以送達正在執行的整理作業，而該次執行持有這些權限。
- **代理程式可以開啟權限比自己更寬鬆的代理程式，**\ 例如使用 **Bypass permissions** 的代理程式。執行 `leapmux` 命令時的核准要求，是您拒絕這項操作的唯一機會，因此請勿選擇會讓所有 `leapmux` 命令都不經詢問就執行的權限。使用共享記憶時不需要這類權限：啟用共享記憶時，LeapMux 本身會允許單純的 `leapmux memory` 命令，例如 `leapmux memory list`。如果命令含有管線、變數、`--file` 旗標或第二個命令，您仍會看到核准要求。如果代理程式在 Windows 機器上執行，您會看到每一個核准要求。
- **失效時機：**\ 關閉 Worker 上最後一個代理程式或終端機時，或是 Worker 上次為此權杖續期 {{< duration access-token >}}後。在您取消註冊此 Worker 之後，此權杖無法存取任何其他 Worker，也沒有人能為其續期。

這些限制可以避免意外，但無法阻止惡意程式，因為惡意程式可以使用您儲存在該機器上的登入資訊，或在您開啟的終端機中輸入內容。因此，如果某個作業系統帳號也會執行代理程式，請勿在該帳號下以 `admin:` 權限執行 `leapmux auth login`。

若要防止您其他 Worker 上的代理程式存取某台機器，請在該機器上[停用這些代理程式的存取權](/docs/self-hosting/managing-workers/#refuse-your-other-workers)。

如果兩個專案不得互相存取，請為每個專案準備專屬的 LeapMux 帳號，以及使用專屬作業系統帳號執行的 Worker。只在同一個帳號下使用兩個 Worker 並不足夠，因為每個 Worker 都會保存兩個專案的標題與共享記憶。

## Solo 模式 {#solo-mode}

在 Solo 模式中，Hub 與一個 Worker 會在您的電腦上執行，並由名稱為 `solo` 的單一帳號擁有所有內容。

- **以您的作業系統帳號執行的程式不需要登入。**\ 這些程式會透過本機 socket 連線，而 LeapMux 會檢查另一端是否以相同的帳號執行。其中每個程式都擁有 LeapMux 的完整管理員權限。
- **沒有人能透過網路連線至 LeapMux Desktop**，除非您先在 **Preferences → Administration → Network Access** 下新增位址。`leapmux up` 會在 `127.0.0.1:4327` 上接聽，只有同一台電腦上的程式才能連線至此位址。
- **網頁瀏覽器一律需要密碼。**\ 在同一台電腦上也是如此。

{{< callout type="warning" >}}
在 `solo` 帳號設定密碼之前，任何能連線至該連接埠的人都可以自行設定密碼，並取得 LeapMux 的控制權。請先設定密碼，再新增其他電腦能夠連線的位址。

您開啟的網頁無法利用這一點：在帳號設定密碼之前，LeapMux 只會在 `localhost`、IP 位址，以及您設定的位址上回應。
{{< /callout >}}

如果其他人搶先設定了密碼，請在執行 LeapMux 的電腦上更換密碼。更換後，所有瀏覽器都會登出。在 LeapMux Desktop 中，請開啟 **Preferences → Account**，然後按一下 **Change Password**。如果使用 `leapmux up`，請執行 [`leapmux recover reset-password solo`](/docs/self-hosting/recover/#reset-a-password)。

在 `hub` 與 `dev` 模式中，本機 socket 不會提供這類存取權。在這些模式中，所有人都必須登入。

## 透過 SSH 連線的機器 {#machines-over-ssh}

當您[透過 SSH 新增機器](/docs/machines/ssh-hosts/)時，您擁有的一個 Worker 會執行 `ssh` 程式，並在另一台機器上啟動 LeapMux。該 Worker 就是閘道。Hub 絕不會執行 `ssh`，也絕不會收到您的 SSH 機器清單、金鑰或 SSH 設定。

LeapMux 會檢查兩種身分，兩者無法互相取代：

- **SSH 主機金鑰**證明閘道連線的是正確的機器。OpenSSH 會對照 `known_hosts` 檢查此金鑰。LeapMux 會先向您顯示新的金鑰，並拒絕已變更的金鑰。閘道帳號的 SSH 設定可以停用此檢查。請參閱[主機金鑰](/docs/machines/ssh-options/#host-keys)。
- **Worker 的金鑰**證明應用程式透過 Hub 連線的是正確的 Worker。

閘道會增加一項風險。遭入侵的 Hub 能以您的身分執行操作，因此也可以要求您的閘道使用其帳號的 SSH 金鑰連線至其他機器。LeapMux 本身不接受任何會執行命令的 SSH 選項，而且除非您啟用轉送功能，否則不會轉送您的 SSH agent。但 OpenSSH 仍會讀取該帳號的 `~/.ssh/config`，而該檔案可以執行命令，例如透過 `ProxyCommand`。

在不會連線至其他機器的 Worker 上，請使用 `--ssh-enabled=false` 停用閘道功能。請參閱[控制 SSH 連線](/docs/self-hosting/managing-workers/#control-ssh-connections)。

## 並非由您撰寫的內容 {#content-that-you-did-not-write}

- **Git 儲存庫：**\ Git 可以執行儲存庫的 `.git/config` 檔案所指定的程式。LeapMux 讀取儲存庫時，會停用檔案系統監視器與外部差異比對程式，但不會停用 filter。此外，代理程式與終端機執行 Git 時沒有這層保護。因此，如果儲存庫資料夾是由您不信任的人以壓縮檔形式提供，請勿開啟該資料夾。一般的 `git clone` 不會複製此檔案。
- **HTML artifact：**\ LeapMux 顯示 HTML artifact 時不會執行其指令碼。當您按一下 **Run Preview** 時，指令碼會在隔離環境中執行，無法存取網路、您的檔案或 LeapMux。如需預覽功能的說明，請參閱 [Artifact](/docs/workspace/artifacts/)。
- **共享記憶：**\ 如果代理程式遵循陌生人撰寫的文字（例如 issue 或網頁），就可能將該文字儲存為條目，其他代理程式之後也會讀取。高影響變更（例如 **You**、**Role** 與 **Confirmed** 條目）會在[需要您處理的分頁](/docs/workspace/attention/)中顯示審查卡片。記憶的層級不會隔離您的代理程式：可以執行命令的代理程式，也能讀取與變更其他儲存庫的條目。每個條目都會顯示由哪個代理程式撰寫，每項變更在 {{< duration account-store-retention >}}內都可以復原或還原。請參閱[審查代理程式的變更](/docs/workspace/shared-memory/#review-what-agents-change)。
- **儲存庫角色（`.leapmux/conf/roles.yaml`）：**
  - `.leapmux/conf/roles.yaml` 中的角色能以 **Bypass permissions** 啟動代理程式，即使該檔案是由他人撰寫也一樣。LeapMux 不會要求額外確認。
  - 啟動器會在您啟動之前顯示權限，`leapmux role get` 也會輸出這些權限。`leapmux agent open --role <role>` 只有在代理程式啟動之後才會輸出說明；透過 `leapmux workspace apply`、分叉或自動化啟動時，則不會輸出任何說明。
  - 代理程式可以寫入 `.leapmux/conf/roles.yaml`，然後使用其中的角色啟動另一個代理程式。該命令的核准要求會顯示角色名稱，但不會顯示該角色的權限。
- **自動化：**\ 檢查命令的輸出與 **Run Now with Text…** 的文字會標記為資料再送達代理程式。該標記無法保護代理程式不受植入在不受信任文字中的指示影響，因此檢查不得輸出陌生人撰寫的文字。請參閱[檢查與條件](/docs/automations/checks/)。
- **網頁與持久性 profile：**\ 瀏覽器分頁在 Worker 機器上執行，可存取該機器的網路。當您在瀏覽器分頁中登入時，代理程式可以讀取您傳送的內容，包括[密碼](/docs/workspace/browser/#sign-in-for-an-agent)。在您交出控制權之前，代理程式無法觀察或控制使用持久性 profile 的瀏覽器分頁；在您交還分頁之後，代理程式就可以存取該 profile 的頁面與 cookie，直到您重新取得控制權或關閉分頁為止。
- **外部通知整合：**\ 當您為裝置訂閱 **Web Push** 時，每個已訂閱的 Worker 會將經 RFC 8291 加密的推播酬載直接傳送至您瀏覽器廠商的推播端點；Hub 看不到通知文字。當您為 Slack、Discord 或 Telegram 啟用 **Messaging channel** 時，每個在線上的 Worker 會透過 HTTPS REST 將其自身設定的警示標題、摘要，以及不涉及機密資訊的核准要求與問題直接傳送至該外部平台，同時由單一作用中的接聽器 Worker 接收該平台上位於允許清單中的使用者 ID 傳來的回覆，並將其路由至擁有該要求的 Worker。若代理程式要求提供機密資訊，通知絕不會包含核准按鈕，且只會傳送連結。

## 相關頁面 {#related}

- [登入與權限提升](/docs/security/authentication/)：提供每種認證資訊的有效期間，以及管理員檢查清單。
- [加密與資料](/docs/security/encryption-and-data/)：列出各項機密資訊的儲存位置。
- [密碼學](/docs/security/cryptography/)：說明交握的規格及其限制。
