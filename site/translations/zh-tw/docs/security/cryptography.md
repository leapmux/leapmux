---
title: "密碼學"
description: "供審查人員參考：應用程式與 Worker 之間的後量子 Noise_NK 交握及其演算法與限制，以及變更在傳輸途中的加密方式。"
type: docs
weight: 5
llms_full: false
source_blob: 6b1abdf4c0a0e7c087d3628473d34a0cde602129
---

本頁定義用戶端與 Worker 之間加密連線的規格，以及[一個 Worker 傳送給其他 Worker 的變更](#a-change-on-its-way)所使用的加密方式，供審查此通訊協定的人參考。若要了解此加密連線實際上保護哪些內容，請先閱讀[信任模型](/docs/security/trust-model/)。

用戶端可以是瀏覽器、LeapMux Desktop、`leapmux` 命令或另一個 Worker。用戶端是發起方，Worker 是回應方。

## 交握 {#the-handshake}

LeapMux 使用混合式後量子 `Noise_NK` 交握。`NK` 表示發起方是匿名的，而且發起方知道回應方的靜態金鑰。只記錄流量的人必須同時破解 P-521 與 ML-KEM-1024，才能讀取內容。

```mermaid
sequenceDiagram
    participant C as 用戶端
    participant H as Hub（中繼）
    participant W as Worker

    C->>H: 1. 要求取得 Worker 的公開金鑰與模式
    H-->>C: 金鑰（P-521、ML-KEM-1024、SLH-DSA）與模式
    Note over C: 將金鑰與已儲存的金鑰比對
    C->>H: 2. OpenChannel（模式、訊息 1）
    Note over H: 驗證呼叫者的身分
    H->>W: 呼叫者的使用者 ID、訊息 1
    W-->>H: 模式、已簽署的訊息 2
    H-->>C: 使用者 ID、訊息 2
    Note over C,W: 雙方都持有工作階段金鑰
    C->>W: 3. 透過 WebSocket 傳送加密的 Ping
    W-->>C: 加密的 Pong
    Note over C: 第一次連線時，儲存 Worker 的金鑰
```

步驟 1 與步驟 2 是透過 HTTPS 對 Hub 進行的呼叫。之後，加密連線會透過 WebSocket `/ws/channel` 進行。只有在 Ping 成功後，用戶端才會使用此加密連線。Ping 可以證明 Worker 持有相符的金鑰。

### 演算法 {#algorithms}

| 用途 | 傳統 | 後量子 |
| --- | --- | --- |
| 具備前向保密的金鑰協議 | P-521 ECDH，臨時金鑰 | ML-KEM-1024（FIPS 203），臨時金鑰 |
| Worker 的身分驗證 | 使用 Worker 靜態金鑰的 P-521 交換（`es`） | 以 Worker 的靜態 ML-KEM-1024 金鑰進行金鑰封裝，以及對交握雜湊值的 SLH-DSA-SHAKE-256f（FIPS 205）簽章 |
| 訊息加密 | ChaCha20-Poly1305 | |
| 雜湊與金鑰衍生 | BLAKE2b | |

此密碼套件的標籤為 `Noise_NKhfs+skem+sig_P521+MLKEM1024+SLHDSASHAKE256f_ChaChaPoly_BLAKE2b`。交握會將兩個 P-521 祕密值與兩個 ML-KEM 祕密值混入工作階段金鑰。來自 P-521 的輸入是原始的共用 x 座標（66 個位元組）。

### 交握記錄（transcript）涵蓋的內容 {#what-the-transcript-covers}

交握雜湊值涵蓋下列各值，因此變更其中任何一個值都會使交握失敗：

- 密碼套件的標籤
- 包含模式 ID 與確切 Worker ID 的前置資料（prologue）
- Worker 的 3 個靜態公開金鑰
- 每一則交握訊息

Worker 會使用獨立的簽章領域（signature domain）簽署此雜湊值。用戶端會先驗證簽章，再使用工作階段。之後的每個訊框都會驗證其加密連線 ID 與旗標。

### 訊框中可見的資訊 {#what-a-frame-shows}

Hub 會讀取每個訊框的兩個部分：加密連線 ID，以及用來標示分割訊息各部分的旗標。Hub 需要這兩個部分，才能轉送訊框並限制訊息的大小。

關聯 ID 用來對應請求與其回應，位於訊框的加密部分中。因此，Hub 無法得知哪個回應屬於哪個請求，但仍看得到每個訊框的大小與時間。

### 模式 {#mode}

`post-quantum` 是唯一的模式，也是預設值。用戶端會在訊息 1 的前 4 個位元組中傳送模式 ID（big-endian），而 Worker 必須傳回相同的 ID。如果 ID 缺漏、不明或不同，交握就會結束。LeapMux 不會退回較弱的模式。

對應的設定是 `encryption_mode`，在命令列中則是 `--encryption-mode`。此設定也接受 `pq` 與 `post_quantum` 這兩種寫法。使用任何其他值都會導致無法啟動。

### 呼叫者的身分 {#the-identity-of-the-caller}

交握不會驗證用戶端的身分。由 Hub 驗證呼叫者的身分，並將呼叫者的使用者 ID 與權限告知 Worker。Worker 會以此身分執行該加密連線上的每個請求。這就是 [Hub 遭入侵時加密無法保護您](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from)的原因。

## 加密連線的限制 {#limits-of-a-channel}

| 屬性 | 值 | 效果 |
| --- | --- | --- |
| 單一訊框中的訊息資料 | 65,511 個位元組 | LeapMux 會將較大的訊息分割為多個訊框。 |
| 每個金鑰的訊息數，軟性限制 | 2³¹ − 1 | 用戶端會更換金鑰。 |
| 每個金鑰的訊息數，硬性限制 | 2³² − 1 | 加密與解密會失敗。 |
| 金鑰的使用時間 | 1 小時 | 用戶端會更換金鑰。 |
| 金鑰的使用時間，硬性限制 | 70 分鐘 | 用戶端會關閉加密連線，並開始新的交握。 |
| 兩次更換金鑰之間的最短時間 | 50 分鐘 | Worker 會拒絕在此時間之前提出的更換請求，除非已達到訊息數的軟性限制。 |
| 無法解密的訊框 | | 偵測到該訊框的一方會關閉加密連線。 |
| 單一訊息 | 預設 16 MiB，最多 64 MiB（`max_message_size_bytes`），另加 64 KiB 供外層資料（envelope）使用 | Hub 不需解密即可強制執行此大小限制。 |

對於每個加密連線的每個方向，Hub 一次只允許一則分割的訊息。如果加密連線 ID 已在使用中，Worker 會在執行任何成本高昂的後量子運算之前拒絕該 ID。

## 更換使用中加密連線的金鑰 {#replacing-the-key-of-a-live-channel}

用戶端更換金鑰時不會關閉加密連線，因此聊天、終端機與通道都會繼續運作。

- 每次更換都會將 3 個新的祕密值混入目前的金鑰：兩個臨時金鑰之間的 P-521 金鑰協議、以 Worker 的靜態 ML-KEM-1024 金鑰進行的金鑰封裝，以及臨時的 ML-KEM-1024 交換。
- 每個方向都會透過兩個 HKDF 步驟衍生下一個金鑰。
- 接收方會將前一個金鑰保留 10 秒，用於仍在傳輸途中的訊框。
- 更換過程由目前的金鑰驗證。只得知目前的金鑰並進行監聽的人，無法計算出下一個金鑰。得知目前的金鑰且還能變更流量的人，則可以偽造更換過程。

用戶端會在使用期間、加密連線閒置時，以及電腦從睡眠中喚醒後，檢查金鑰的使用時間。認證資訊失效時，仍會[關閉加密連線](/docs/security/end-access/)。

## 傳輸途中的變更 {#a-change-on-its-way}

使用者的每個 Worker 都會保存工作空間的標題與[共享記憶](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)。當某個 Worker 變更其中一項內容時，會加密這項變更，再由 Hub 儲存，直到其他每個 Worker 都已讀取為止，通常最多保留 {{< duration account-store-retention >}}。這些 Worker 之間沒有加密連線，因此變更採用專屬的加密格式，並分為兩個部分：

- **`LMXC`** 包含變更，或包含完整副本的其中一頁，供等待該副本的 Worker 使用。
- **`LMXS`** 包含 `LMXC` 的金鑰，僅供一個 Worker 使用。寫入變更的 Worker 會為使用者的每個 Worker 各建立一個。

| | `LMXC` | `LMXS` |
| --- | --- | --- |
| 標頭 | `LMXC` 與版本 1 | `LMXS`、版本 1、一個臨時 P-521 金鑰，以及一個 ML-KEM-1024 密文 |
| 加密 | ChaCha20-Poly1305，使用 32 個位元組的隨機金鑰，用於加密一項變更或一份副本 | ChaCha20-Poly1305，使用 HKDF（BLAKE2b）從 P-521 祕密值與 ML-KEM 祕密值衍生的金鑰 |
| Nonce | 8 個值為零的位元組，加上頁碼。變更的頁碼為 0。 | 12 個值為零的位元組，因為每個金鑰只加密一段內容 |
| 附加驗證資料（associated data） | 標頭、使用者 ID、用途、變更或副本的 ID，以及頁碼 | 標頭、接收方公開金鑰的 SHA-256 摘要、接收方的 Worker ID、用途，以及變更或副本的 ID |
| 大小 | 在 1 KiB 至 2 MiB 之間的 2 的次方中，足以容納內容的最小值。其餘部分以零填滿。 | 一律為 1,754 個位元組 |

用途為 `account-change` 或 `account-copy`，因此副本的其中一頁絕不會被當成變更解密。Hub 只能從 `LMXC` 的大小得知內容屬於哪個大小級距。

與加密連線相比，這種加密方式在下列 3 個方面提供的保護較少：

- **初次接觸時沒有證明。**\ Worker 初次接觸另一個 Worker 時，會接受 Hub 告知的金鑰。建立加密連線的用戶端，則至少會取得金鑰擁有者的簽章，以及對其 Ping 的回應。
- **不具備前向保密。**\ 如果有人保留流量或 Hub 的備份，之後又取得某個 Worker 的 `credentials.json` 檔案，就能讀取所有為該 Worker 加密的變更與副本。
- **無法證明變更由哪個 Worker 寫入。**\ 如果有人持有某個 Worker 的 Hub 認證資訊，但沒有其私密金鑰，就可以執行下列操作：取得加密後的變更及其 ID（但無法得知變更的內容）、寫入沒有任何 Worker 能夠解密的變更、傳送沒有任何 Worker 能夠使用的副本，以及迫使所有 Worker 重新建立變更的順序。

## Worker 的金鑰 {#the-keys-of-a-worker}

`leapmux daemon worker register` 會在 Worker 機器上建立 3 組靜態金鑰對。LeapMux 不會將私密金鑰傳送至其他機器。私密金鑰以未加密的形式存放在 [`credentials.json`](/docs/security/encryption-and-data/#on-a-worker) 中。

Hub 會將公開金鑰與 Worker ID 永久繫結，並拒絕使用其他金鑰的連線。因此，Worker 無法變更其金鑰。若要使用新的金鑰，必須重新註冊，而重新註冊會建立新的 Worker ID。

如果 Worker 的 Hub 認證資訊遭竊，但私密金鑰未外洩，竊取者無法回應交握。不過，該認證資訊仍允許下列操作，因此請妥善保護該檔案：

- 取得代表 Worker 擁有者執行操作的委派權杖（token），以及讓這些權杖失效。
- 取代 Worker 使用中的連線，導致 Worker 離線。
- 取消註冊 Worker。
- 讀取 Worker 的分頁 ID，以及移除這些分頁。
- 干擾該使用者[傳輸途中的變更](#a-change-on-its-way)。

如果註冊中斷，Worker 可以在之後完成註冊。為此，Worker 必須使用私密金鑰簽署一項挑戰（challenge），然後就會取得新的 Hub 認證資訊。

### 公開金鑰的格式 {#format-of-the-public-key}

完整的公開金鑰是由下列部分依序組成的小寫十六進位文字：

| 部分 | 大小 |
| --- | --- |
| P-521 點，未壓縮（SEC 1） | 133 個位元組 |
| ML-KEM-1024 封裝金鑰 | 1,568 個位元組 |
| SLH-DSA-SHAKE-256f 公開金鑰 | 64 個位元組 |

簡短形式是這些位元組的 SHA-256 摘要，以 64 個十六進位數字表示。`leapmux daemon worker status` 會在 `Key SHA-256` 行顯示此摘要。Worker 的記錄檔會在 `worker initialized` 記錄中顯示這兩種形式，分別為 `public_key_hex` 與 `key_sha256`。

### 用戶端儲存金鑰的位置 {#where-clients-remember-the-keys}

用戶端會在第一次連線時，於簽章與 Ping 都成功後信任 Worker 的金鑰，並儲存這些金鑰。這就是首次使用時信任（trust on first use，TOFU）。此時只有 Hub 聲明這些金鑰屬於該 Worker，用戶端無法自行檢查。之後如果金鑰不同，用戶端就不會連線。

| 用戶端 | 位置 | 金鑰不同時的處理方式 |
| --- | --- | --- |
| 瀏覽器與 LeapMux Desktop | 瀏覽器資料庫 `leapmux-trust`，每個帳號各自獨立。項目若 1 年未使用，就會失效。 | 應用程式會顯示兩個金鑰並詢問您。 |
| `leapmux` 命令 | 命令狀態目錄中的 `pins.json`，每個 Hub 各一個 | 命令會停止，並顯示新的摘要。 |
| 連線至其他 Worker，或向其他 Worker 傳送變更的 Worker | Worker 狀態目錄中的 `cross-worker-pins.json` | 連線失敗，並顯示新的摘要。對方 Worker 不會取得任何變更。 |

桌面應用程式的通道會使用應用程式已儲存的金鑰。通道會一直使用啟動時的金鑰，並在 Hub 告知其他金鑰時停止。

如需比對已變更的金鑰與移除已儲存金鑰的步驟，請參閱[您的機器（Worker）](/docs/machines/workers/)。

## 一致性 {#conformance}

Go 實作（Worker 與 `leapmux` 命令）與 TypeScript 實作（瀏覽器與 LeapMux Desktop）會針對交握記錄、金鑰衍生與金鑰更換執行相同的測試向量。

## 相關頁面 {#related}

- [信任模型](/docs/security/trust-model/)：說明加密連線保護與不保護的內容。
- [加密與資料](/docs/security/encryption-and-data/)：說明 Hub 資料庫的加密方式。
