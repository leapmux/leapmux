---
title: "設定選項參考資料"
description: "LeapMux Hub 與 Worker 的所有設定鍵、旗標與環境變數、每項 Hub 設定及其限制、健康檢查端點，以及全部指標。"
type: docs
weight: 14
llms_full: false
source_blob: 4e336c32b5f5b659c239b4d653d3dfdcd0e3b7eb
---

本頁列出 LeapMux Hub 與 Worker 的所有選項，以及各選項的預設值與限制。若要了解在何處設定選項以及哪個值優先，請參閱[設定](/docs/self-hosting/configuration/)。

指令碼可以從 [`/config-reference.json`](/config-reference.json) 讀取 JSON 格式的相同表格。

{{< table-filter placeholder="依設定鍵、旗標或指標篩選…" >}}

## 如何閱讀表格 {#how-to-read-the-tables}

- **設定鍵：**\ YAML 設定檔中的鍵。含有句點的鍵為巢狀結構，因此 `storage.type` 是 `storage` 底下的 `type`。
- **CLI 旗標：**\ [`leapmux daemon <mode> start`](/docs/reference/commands/daemon/) 的旗標。
- **環境變數：**\ 將設定鍵改為大寫字母，並加上前置詞。`hub`、`solo` 與 `dev` 的前置詞是 `LEAPMUX_HUB_`，因此 `log_level` 對應 `LEAPMUX_HUB_LOG_LEVEL`。Worker 的前置詞是 `LEAPMUX_WORKER_`。含有句點的鍵沒有對應的環境變數。`LEAPMUX_HUB_LISTEN` 可以包含多個位址，位址之間以逗號分隔。

### 時間長度 {#durations}

`agent_startup_timeout` 這類鍵的值是帶有單位的數字，例如 `30s`、`1h30m` 或 `2d12h`。可用的單位為 `ns`、`us`、`ms`、`s`、`m`、`h`、`d` 與 `w`。沒有單位的數字表示秒數。

Hub 資料庫中的設定（例如 `timeouts`）則直接使用秒數，不加單位。

## Hub 設定選項 {#hub-configuration}

`hub`、`solo` 與 `dev` 模式會讀取這些選項。

### 伺服器選項 {#server-options}

| 設定鍵 | CLI 旗標 | 預設值 | 說明 |
| --- | --- | --- | --- |
| `listen` | `--listen`（可重複指定） | `:4327`，在 `solo` 中則為 `127.0.0.1:4327` | Hub 接聽的位址。請參閱[接聽位址](/docs/self-hosting/configuration/#listen-addresses)。 |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/<mode>` | 存放資料庫、金鑰與鎖定檔案的目錄。 |
| `encryption_key_path` | `--encryption-key-path`（僅限 `hub`） | `{data_dir}/encryption.key` | 包含加密金鑰，以及權杖（token）所用 pepper 的檔案。請使用絕對路徑。 |
| `log_level` | `--log-level` | `info` | `debug`、`info`、`warn` 或 `error`。 |
| `dev_frontend` | `--dev-frontend` | *（空白）* | Frontend 開發伺服器的 URL。僅用於 LeapMux 本身的開發。 |

- **相對路徑：**\ 相對路徑的 `data_dir` 以設定檔所在的目錄為起點。LeapMux 會完全依照您寫入的內容使用 `encryption_key_path` 與 `storage.sqlite.path`，不會替換其中的 `~`，因此請一律寫入絕對路徑。
- **`solo` 與 `dev`：**\ Hub 使用 `<data_dir>/hub/`，其 Worker 使用 `<data_dir>/worker/`。因此，資料庫是 `<data_dir>/hub/hub.db`，金鑰檔案是 `<data_dir>/hub/encryption.key`。
- **`solo` 與 `dev` 中的 `encryption_key_path`：**\ 請在設定檔中設定，或使用 `LEAPMUX_HUB_ENCRYPTION_KEY_PATH` 設定。

### `solo` 與 `dev` 的 Worker {#the-worker-of-solo-and-dev}

在 `solo` 與 `dev` 中，Hub 會在同一個處理程序中執行一個 Worker。這個 Worker 沒有自己的設定檔。其選項可以寫在 `solo.yaml` 或 `dev.yaml` 中、以 `leapmux daemon solo start` 的旗標指定，或使用前置詞為 `LEAPMUX_HUB_` 的環境變數。

[Worker 表格](#worker-configuration)的「在 solo 與 dev 中」欄顯示這個 Worker 接受哪些選項。`hub` 模式不執行 Worker，因此會拒絕這些旗標，並忽略 `hub.yaml` 中的這些鍵。

### Hub 設定 {#hub-settings}

這些設定儲存在 Hub 的資料庫中。若要變更，請使用 **Preferences → Administration** 或 [`leapmux admin settings`](/docs/self-hosting/admin-cli/)：

```bash
leapmux admin settings set session_duration_seconds 86400
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

含有欄位的設定採用 JSON 格式的值。您省略的欄位會保留原有的值。

除了 `max_message_size_bytes` 與 `queue_budget` 的變更之外，所有變更都會立即生效。這兩項設定的變更會在 Hub 重新啟動後生效。`leapmux` 命令將這兩類設定分別稱為 `hot` 與 `restart`。

| 設定鍵 | 值 | 預設值 | 規則 |
| --- | --- | --- | --- |
| `public_url` | 字串 | *（空白）* | 使用者開啟的位址，例如 `https://hub.example.com`。只能包含通訊協定（scheme）、主機與連接埠，不得包含路徑，結尾也不得有斜線。 |
| `secure_cookies` | 布林值 | `false` | 使用 `__Host-` cookie。瀏覽器只有在透過 HTTPS 連線時，才會接受這類 cookie。 |
| `trusted_proxy_ranges` | 字串清單 | `[]` | 最多 32 個項目。請參閱[受信任的代理伺服器](/docs/self-hosting/configuration/#trusted-reverse-proxies)。 |
| `extra_listen_addresses` | `{"addresses": [...]}` | *（空白）* | 僅限 `solo`。最多 8 個包含連接埠的位址，例如 `192.168.1.20:4327`，或以 `*:4327` 表示所有網路介面。不得使用主機名稱。 |
| `signup_enabled` | 布林值 | `false`，但在 `dev` 中為 `true` | 允許所有能連線至 Hub 的人建立帳號。 |
| `session_duration_seconds` | 整數 | `604800`（7 天） | 登入後，如果超過這段時間未使用，工作階段就會失效。範圍為 `300` 至 `315360000`（10 年）。 |
| `open_app_registration` | 布林值 | `false` | 允許任何呼叫端註冊 OAuth 應用程式。請參閱[應用程式授權](/docs/self-hosting/app-authorization/)。 |

- **啟用 `secure_cookies` 時：**\ 先前已登入的所有人都必須重新登入，但如果使用者所經由的受信任代理伺服器先前已回報 `https`，則不受影響。停用此設定時，所有人都會保持登入。
- **在 `trusted_proxy_ranges` 中新增項目時：**\ 在 `secure_cookies` 為 `false` 的情況下，如果該代理伺服器回報 `https`，所有透過該代理伺服器使用 LeapMux 的人都必須重新登入。移除項目時，所有人都會保持登入。
- **未設定 `public_url` 時：**\ Hub 會使用 `listen` 中的第一個 TCP 位址建立連結。對於 `:4327`、`0.0.0.0:4327` 與 `[::]:4327`，主機為 `localhost`。如果 `secure_cookies` 為 `true`，或受信任的代理伺服器回報該請求使用 `https`，通訊協定即為 `https`。
- **在 `solo` 中：**\ `signup_enabled`、`smtp`、`mail_limits`、`captcha.*`、`rate_limit.elevation` 與 `rate_limit.email_change` 這些設定並不存在，因為只有一個帳號，也沒有電子郵件。

### 電子郵件設定 {#email-settings}

| 設定鍵 | 欄位 | 預設值 | 規則 |
| --- | --- | --- | --- |
| `smtp` | `host` | *（空白）* | 郵件伺服器的名稱。 |
| `smtp` | `port` | `587` | 範圍為 `1` 至 `65535`。 |
| `smtp` | `from_address` | *（空白）* | 所有電子郵件的寄件者。 |
| `smtp` | `username` | *（空白）* | |
| `smtp` | `password` | *（空白）* | 機密資訊。 |
| `smtp` | `tls_mode` | `starttls` | `starttls`、`implicit`（連接埠 465）或 `none`。 |
| `mail_limits` | `failure_cooldown_seconds` | `10` | 範圍為 `0` 至 `60`。電子郵件傳送失敗後，該帳號必須等待這段時間才能傳送下一封。 |
| `mail_limits` | `recipient_max` | `10` | 範圍為 `0` 至 `1000`。每個時間週期內寄送至同一個地址的電子郵件數量上限。`0` 表示沒有限制。 |
| `mail_limits` | `recipient_window_seconds` | `3600` | 範圍為 `60` 至 `86400`。 |

- **當 `host` 與 `from_address` 都有值時，電子郵件功能就會啟用。**\ 此後，每位非管理員的使用者都必須驗證電子郵件地址，包括先前已註冊帳號的使用者。
- **使用 `set-secret` 設定密碼：**\ `leapmux admin settings set-secret smtp '{"password": "<password>"}'`。Hub 會加密機密資訊，之後沒有任何命令會再次顯示其內容。
- **`tls_mode: none` 搭配使用者名稱**只適用於 `localhost` 上的郵件伺服器。對於其他所有伺服器，Hub 都會拒絕這種組合，因為密碼會在未加密的情況下經由網路傳送。
- **`recipient_max`** 會將 `alice+a@example.com` 與 `alice+b@example.com` 計為同一個地址。

### 限制與逾時 {#limits-and-timeouts}

| 設定鍵 | 欄位 | 預設值 | 規則 |
| --- | --- | --- | --- |
| `timeouts` | `api_seconds` | `10` | 範圍為 `1` 至 `86400`。單一 API 請求的最長時間。 |
| `timeouts` | `agent_startup_seconds` | `300` | 範圍為 `1` 至 `86400`。代理程式啟動的最長時間。 |
| `limits` | `max_connections_per_user` | `32` | `0` 表示沒有限制，否則至少為 `4`。 |
| `limits` | `max_workers_per_user` | `64` | `0` 表示沒有限制。 |
| `max_message_size_bytes` | | `16777216`（16 MiB） | 範圍為 `65519` 至 `67108864`（64 MiB）。重新啟動後生效。 |
| `queue_budget` | `relay_bytes` | `0` | `0` 表示自動決定，或設為 4 MiB 至 8 GiB。重新啟動後生效。 |
| `queue_budget` | `worker_bytes` | `0` | `0` 表示自動決定，或設為 4 MiB 至 8 GiB。重新啟動後生效。 |
| `queue_budget` | `userevents_bytes` | `0` | `0` 表示自動決定，或設為約 32 MiB 至 8 GiB。重新啟動後生效。 |

`agent_startup_seconds` 只適用於 `solo` 與 `dev` 的 Worker，並從該 Worker 下次啟動時開始生效。獨立 Worker 使用自己的選項 `agent_startup_timeout`。

如需連線定義的說明，請參閱[每位使用者的限制](/docs/self-hosting/configuration/#limits-for-each-user)。

### 慢速連線的記憶體 {#memory-for-slow-connections}

用戶端讀取資料的速度較慢時，Hub 會將資料保留在記憶體中。`queue_budget` 設定會為每一種連線分配各自的記憶體額度，避免某一種連線阻礙另一種連線。值為 `0` 時，額度是 Hub 可用記憶體的一定比例：

| 欄位 | 連線 | 值為 `0` 時的比例 | 記憶體已滿時 |
| --- | --- | --- | --- |
| `relay_bytes` | 網頁應用程式與桌面應用程式 | 12.5% | Hub 會關閉待傳送資料最多的加密連線。用戶端會重新建立該加密連線。 |
| `worker_bytes` | Worker | 6.25% | Hub 會關閉待傳送資料最多的加密連線。用戶端會重新建立該加密連線。 |
| `userevents_bytes` | Workspace 與分頁的即時更新 | 6.25% | Hub 會關閉無法接收更新的連線。用戶端會重新連線，並取得完整狀態。 |

每個比例對應的額度最多為 8 GiB。計算可用記憶體時，Hub 會優先採用變數 `GOMEMLIMIT`，其次是所在容器的限制，最後才是機器的記憶體。每次啟動時，Hub 都會將這些額度寫入記錄檔。

只有在[指標](#outbound-queue-pool-metrics)顯示有必要時，才變更這些值：

- **`leapmux_sendq_pool_overcommits_total` 持續增加：**\ 以現有的記憶體而言，連線數過多。請提高該集區的值。
- **`leapmux_sendq_lane_sheds_total` 持續增加：**\ 程式產生輸出的速度超過用戶端能夠讀取的速度，例如終端機輸出大型檔案時。增加記憶體只能暫時改善。

```bash
leapmux admin settings set queue_budget '{"relay_bytes": 1073741824}'
leapmux daemon hub restart
```

如果帳號的 workspace 與分頁數量非常多，其狀態可能過大而無法傳送。上限為 16 MiB，沒有任何設定可以變更。超過上限時，Hub 會拒絕連線。請關閉該帳號的分頁，並刪除其 workspace。

### 速率限制 {#rate-limits}

若要變更速率限制，請使用 `leapmux admin rate-limit set <operation>`，例如 `leapmux admin rate-limit set elevation --max-attempts 5 --window 900`。

| 設定鍵 | 計算的項目 | 計算單位 | 預設值 |
| --- | --- | --- | --- |
| `rate_limit.login_anonymous` | 以錯誤密碼嘗試登入的次數 | 用戶端位址 | 15 分鐘內 10 次 |
| `rate_limit.elevation` | 在敏感變更前證明身分失敗的次數 | 使用者 | 15 分鐘內 5 次 |
| `rate_limit.email_change` | 會傳送電子郵件至新地址的請求 | 使用者 | 15 分鐘內 6 次 |
| `rate_limit.oauth_anonymous` | 未登入時對 OAuth 端點的請求 | 用戶端位址 | 10 分鐘內 600 次 |
| `rate_limit.solo_password_setup` | 嘗試設定第一組密碼的次數（僅限 `solo`） | 用戶端位址 | 15 分鐘內 10 次 |

這些設定都有 `enabled`（`true` 或 `false`）、`max_attempts`（`1` 至 `1000`）與 `window_seconds`（`60` 至 `86400`）欄位。輸入正確的密碼會將 `rate_limit.login_anonymous` 的計數歸零。

如果 Hub 位於代理伺服器後方，在您設定 `trusted_proxy_ranges` 之前，所有使用者的位址都是該代理伺服器的位址，因此會共用同一個限制。

### 人機驗證設定 {#captcha-settings}

人機驗證可以保護登入、註冊帳號與帳號復原，防止指令碼濫用。若要變更，請使用 [`leapmux admin captcha`](/docs/self-hosting/admin-cli/) 或 **Preferences → Administration**。

| 設定鍵 | 欄位 | 預設值 | 規則 |
| --- | --- | --- | --- |
| `captcha.enabled` | | `true` | |
| `captcha.selected` | | `altcha` | `altcha`、`recaptcha_v3` 或 `turnstile`。 |
| `captcha.altcha` | `algorithm` | `PBKDF2/SHA-256` | `PBKDF2/SHA-256`、`PBKDF2/SHA-384`、`PBKDF2/SHA-512`、`SHA-256`、`SHA-384`、`SHA-512`、`SCRYPT` 或 `ARGON2ID`。 |
| `captcha.altcha` | `cost` | `10000` | 最多 `1000000`。限制因演算法而異。 |
| `captcha.altcha` | `memory_cost` | `0` | 僅適用於 `SCRYPT` 與 `ARGON2ID`。 |
| `captcha.altcha` | `parallelism` | `0` | 最多 `8`。僅適用於 `SCRYPT` 與 `ARGON2ID`。 |
| `captcha.altcha` | `challenge_expiry_seconds` | `1200` | 範圍為 `60` 至 `86400`。 |
| `captcha.altcha` | `hmac_key` | *（空白）* | 機密資訊。Hub 會自行建立這個金鑰，並用來簽署每次人機驗證，因此請勿設定。 |
| `captcha.recaptcha_v3` | `site_key` | *（空白）* | |
| `captcha.recaptcha_v3` | `secret_key` | *（空白）* | 機密資訊。 |
| `captcha.recaptcha_v3` | `min_score` | `0.5` | 大於 `0`，最多 `1`。 |
| `captcha.turnstile` | `site_key` | *（空白）* | |
| `captcha.turnstile` | `secret_key` | *（空白）* | 機密資訊。 |

- **ALTCHA** 是 LeapMux 的一部分，不會連線至任何其他伺服器，但需要使用 HTTPS 的頁面。因此，只有在 `public_url` 是其他機器可以連線的 HTTPS 位址，或 `public_url` 為空白且 `secure_cookies` 為 `true` 時，Hub 才會使用 ALTCHA。在其他所有情況下，Hub 會接受沒有人機驗證的登入，並在記錄檔中寫入警告。
- **reCAPTCHA v3 與 Turnstile** 需要先設定網站金鑰（site key）與密鑰（secret key），才能選取。Hub 會先向 Google 或 Cloudflare 驗證每次嘗試，然後才套用速率限制。因此，大量嘗試的指令碼可能會用盡您在這些服務的配額。

## Worker 設定選項 {#worker-configuration}

前 3 欄適用於獨立 Worker（`leapmux daemon worker`）。「在 solo 與 dev 中」欄說明 [`solo` 與 `dev` 的 Worker](#the-worker-of-solo-and-dev) 是否接受相同的選項，或應改用什麼。

Hub 的位址不是選項，而是由 `leapmux daemon worker register` 儲存。請參閱 [`--hub` 的位址](/docs/self-hosting/managing-workers/#addresses-for---hub)。

### Worker 選項 {#worker-options}

| 設定鍵 | CLI 旗標 | 預設值 | 在 solo 與 dev 中 | 說明 |
| --- | --- | --- | --- | --- |
| `name` | `--name` | 主機名稱 | 不可用 | 在 Worker 有已儲存的名稱之前，於 **Workers** 清單中顯示的名稱。 |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/worker` | 伺服器選項 | 存放認證資訊、資料庫與鎖定檔案的目錄。 |
| `log_level` | `--log-level` | `info` | 伺服器選項 | `debug`、`info`、`warn` 或 `error`。 |
| `use_login_shell` | `--use-login-shell` | `true` | 可用 | 在您的登入 shell（login shell）中啟動每個代理程式，讓代理程式取得該 shell 的環境。 |
| `ssh_enabled` | `--ssh-enabled` | `true` | 一律啟用 | 允許使用者[透過這個 Worker 以 SSH](/docs/self-hosting/managing-workers/#control-ssh-connections) 連線至其他機器。 |
| `encryption_mode` | `--encryption-mode` | `post-quantum` | 可用 | [端對端加密](/docs/security/cryptography/)的模式。只有一種模式。 |

`register --name` 與在應用程式中重新命名都會儲存名稱。之後，Worker 會忽略 `name`、`--name` 與 `LEAPMUX_WORKER_NAME`。

### 瀏覽器選項 {#browser-options}

這些選項控制瀏覽器分頁所使用的瀏覽器。如需詳細說明，請參閱 [Worker 上的瀏覽器支援](/docs/self-hosting/worker-browser/)。

| 設定鍵 | CLI 旗標 | 預設值 | 在 solo 與 dev 中 | 說明 |
| --- | --- | --- | --- | --- |
| `browser_enabled` | `--browser-enabled` | `true` | 可用 | 允許在這個 Worker 上使用瀏覽器分頁。 |
| `browser_executable` | `--browser-executable` | *（空白）* | 可用 | 要執行的瀏覽器。未設定值時，Worker 會執行自己的 Chrome for Testing 副本。 |
| `browser_download` | `--browser-download` | `true` | 可用 | 在 Worker 尚無 Chrome for Testing 副本時下載。 |
| `browser_idle_timeout` | `--browser-idle-timeout` | `15m` | 可用，但不得為 `0` | 這段時間內沒有人使用瀏覽器分頁時，停止瀏覽器。`0` 表示預設值。 |
| `browser_max_sessions` | `--browser-max-sessions` | `16` | 可用 | 瀏覽器分頁的數量上限。從 Worker 啟動後第一次使用分頁開始，到分頁關閉為止，該分頁都會計入，即使其瀏覽器已停止也一樣。`0` 表示 16。 |
| `browser_no_sandbox` | `--browser-no-sandbox` | `false` | 可用 | 在沒有沙盒的情況下執行瀏覽器。有害的頁面因此可以用 Worker 的帳號執行命令。 |
| `browser_window` | `--browser-window` | `auto` | 可用 | 在 Mac 的螢幕上為每個頁面提供視窗：`auto`、`on` 或 `off`。`auto` 在 `solo` 與 `dev` 中表示 `on`，對獨立 Worker 則表示 `off`。 |

### 逾時與限制選項 {#timeout-and-limit-options}

| 設定鍵 | CLI 旗標 | 預設值 | 在 solo 與 dev 中 | 說明 |
| --- | --- | --- | --- | --- |
| `agent_startup_timeout` | `--agent-startup-timeout` | `5m` | Hub 設定 `timeouts` | 代理程式啟動的最長時間。`0` 表示預設值。 |
| `api_timeout` | `--api-timeout` | `10s` | Hub 設定 `timeouts` | 等待代理程式回應單一請求的最長時間。`0` 表示預設值。 |
| `agent_startup_concurrency` | `--agent-startup-concurrency` | `0` | 可用 | Worker 重新啟動後，同時啟動的代理程式數量。`0` 表示 4；如果 CPU 數量少於 4，則為 CPU 數量。 |
| `max_message_size` | `--max-message-size` | `0` | Hub 設定 `max_message_size_bytes` | 訊息的大小上限，以位元組為單位，範圍為 `65519` 至 `67108864`。`0` 表示 16 MiB。以 Hub 與 Worker 兩者中較低的值為準。 |
| `max_incomplete_chunked` | `--max-incomplete-chunked` | `0` | 可用 | 單一加密連線可以同時分段接收的大型訊息數量。`0` 表示 4。Hub 一次只會傳送一則，因此您不需要變更此值。 |

### Worker 的 SQLite 選項 {#worker-sqlite-options}

Worker 將對話與終端機輸出儲存在 `<data_dir>/worker.db` 中。在 `solo` 與 `dev` 中，Hub 及其 Worker 都使用 `storage.sqlite.*` 選項。

| 設定鍵 | CLI 旗標 | 預設值 | 在 solo 與 dev 中 | 說明 |
| --- | --- | --- | --- | --- |
| `db_max_conns` | `--db-max-conns` | `4` | `storage.sqlite.max_conns` | 開啟的資料庫連線數上限。 |
| `db_cache_size` | `--db-cache-size` | `0` | `storage.sqlite.cache_size` | SQLite 的頁面快取。正值表示頁數。負值以 KiB 為單位，因此 `-65536` 表示 64 MiB。`0` 表示 SQLite 的預設值。 |
| `db_mmap_size` | `--db-mmap-size` | `0` | `storage.sqlite.mmap_size` | SQLite 的記憶體對應 I/O 大小，以位元組為單位。`0` 表示停用。 |

## 儲存後端 {#storage-backends}

這些選項用來選取與調校 Hub 的資料庫。如需各種後端的比較，請參閱[選擇資料庫](/docs/self-hosting/configuration/#choose-a-database)。

- **在 `hub` 中：**\ 每個設定鍵都有對應的旗標。請將每個句點與底線替換為連字號：`storage.postgres.max_conns` 對應 `--storage-postgres-max-conns`。
- **在 `solo` 與 `dev` 中：**\ 只有 `--storage-sqlite-max-conns`、`--storage-sqlite-cache-size` 與 `--storage-sqlite-mmap-size` 這 3 個旗標。其他所有設定鍵都必須在設定檔中設定。
- **環境變數：**\ 無。LeapMux 會忽略 `LEAPMUX_HUB_STORAGE_TYPE` 這類變數。

### 後端 {#backend}

| 設定鍵 | CLI 旗標 | 預設值 | 說明 |
| --- | --- | --- | --- |
| `storage.type` | `--storage-type` | `sqlite` | `sqlite`、`postgres`、`mysql`、`cockroachdb`、`yugabytedb` 或 `tidb`。 |

### SQLite（預設） {#sqlite-default}

| 設定鍵 | CLI 旗標 | 預設值 | 說明 |
| --- | --- | --- | --- |
| `storage.sqlite.path` | `--storage-sqlite-path` | `{data_dir}/hub.db` | 資料庫檔案。請使用絕對路徑。 |
| `storage.sqlite.max_conns` | `--storage-sqlite-max-conns` | `4` | 開啟的連線數上限。 |
| `storage.sqlite.cache_size` | `--storage-sqlite-cache-size` | `0` | 頁面快取。正值表示頁數，負值以 KiB 為單位。`0` 表示 SQLite 的預設值，約為 2 MiB。 |
| `storage.sqlite.mmap_size` | `--storage-sqlite-mmap-size` | `0` | 記憶體對應 I/O 的大小，以位元組為單位。`0` 表示停用。 |

Hub 執行期間，資料庫旁的 `hub.db-wal` 與 `hub.db-shm` 檔案也是資料庫的一部分。複製資料庫之前，請參閱[升級、備份與移除](/docs/self-hosting/upgrade-backup-remove/)。

### PostgreSQL、CockroachDB 與 YugabyteDB {#postgresql-cockroachdb-and-yugabytedb}

在設定鍵與旗標中，`<name>` 為 `postgres`、`cockroachdb` 或 `yugabytedb`。

| 設定鍵（`storage.<name>.*`） | 預設值 | 說明 |
| --- | --- | --- |
| `dsn` | *（必填）* | 資料庫的位址，例如 `postgres://user:pass@host:5432/db?sslmode=require`。 |
| `max_conns` | `25` | 開啟的連線數上限。 |
| `min_conns` | `5` | 未使用時仍保持開啟的連線數。 |
| `conn_max_lifetime` | `1h` | 連線的最長存留時間。 |
| `max_conn_idle_time` | `5m` | 連線在未使用時保持開啟的最長時間。 |
| `health_check_period` | `30s` | 兩次連線檢查之間的時間。 |

對於這 3 個時間長度，`0` 表示資料庫驅動程式的預設值。

### MySQL 與 TiDB {#mysql-and-tidb}

在設定鍵與旗標中，`<name>` 為 `mysql` 或 `tidb`。

| 設定鍵（`storage.<name>.*`） | 預設值 | 說明 |
| --- | --- | --- |
| `dsn` | *（必填）* | 資料庫的位址，例如 `leapmux:secret@tcp(db.internal:3306)/leapmux?tls=true`。 |
| `max_conns` | `25` | 開啟的連線數上限。 |
| `max_idle_conns` | `5` | 未使用時仍保持開啟的連線數上限。 |
| `conn_max_lifetime` | `1h` | 連線的最長存留時間。 |
| `conn_max_idle_time` | `5m` | 連線在未使用時保持開啟的最長時間。 |

對於這兩個時間長度，`0` 表示資料庫驅動程式的預設值。LeapMux 會自行設定 `parseTime` 與 UTC 時區，因此請勿在位址中加入這兩項。

**TiDB** 會忽略 `CHECK` 條件約束與外部索引鍵，直到全域變數 `tidb_enable_check_constraint` 與 `tidb_enable_foreign_key` 設為 `ON` 為止。Hub 在連線時會啟用這兩個變數，這需要 `SYSTEM_VARIABLES_ADMIN` 權限。如果沒有這項權限，Hub 仍會啟動，但會將錯誤 `TiDB does not enforce part of the schema` 寫入記錄檔。在這種情況下，請自行在伺服器上設定這兩個變數。

## 健康檢查端點 {#health-endpoints}

對下列路徑的 `GET` 與 `HEAD` 請求不需要登入，Hub 就會回應。

| 路徑 | 回應 | 用途 |
| --- | --- | --- |
| `/livez` | 處理程序執行期間為 `200`，啟動與關閉過程中也是如此。 | 存活探測（liveness probe） |
| `/readyz` | Hub 可以為使用者提供服務時為 `200`。啟動過程中、關閉過程中，以及資料庫未在 2 秒內回應時為 `503`。 | 就緒探測（readiness probe）、負載平衡器或可用性檢查 |
| `/version` | Hub 的版本與組建資訊，採用 JSON 格式。 | 升級後的檢查 |

[代理伺服器範例](/docs/self-hosting/reverse-proxy/)也會將這些路徑公開至網際網路。這些路徑只會顯示 Hub 的狀態與版本。

## Prometheus 指標 {#prometheus-metrics}

Hub 在 `/metrics` 提供指標。此路徑不需要登入，也無法停用。請在執行 Hub 的機器上從 `http://127.0.0.1:4327/metrics` 讀取，並在[反向代理](/docs/self-hosting/reverse-proxy/)中封鎖此路徑。獨立 Worker 不提供指標。

### HTTP 與 RPC 指標 {#http-and-rpc-metrics}

| 指標 | 類型 | 標籤 | 說明 |
| --- | --- | --- | --- |
| `leapmux_http_requests_total` | Counter | `method`、`path`、`status` | 已處理的 HTTP 請求總數。 |
| `leapmux_http_request_duration_seconds` | Histogram | `method`、`path` | HTTP 請求的處理時間。 |
| `leapmux_rpc_requests_total` | Counter | `service`、`method`、`code` | 已處理的 API 呼叫總數。 |
| `leapmux_rpc_request_duration_seconds` | Histogram | `service`、`method` | API 呼叫的處理時間。 |

只有對於 API 呼叫（`/leapmux.v1.…`）、`/metrics`、`/livez` 與 `/readyz`，標籤 `path` 才會包含實際路徑。對於其他所有路徑（例如 `/ws/channel` 或網頁應用程式的檔案），其值為 `/static`。

### 執行狀態與 WebSocket 活動指標 {#runtime-and-websocket-activity-metrics}

| 指標 | 類型 | 標籤 | 說明 |
| --- | --- | --- | --- |
| `leapmux_active_workers` | Gauge | — | 目前已連線的 Worker 數量。 |
| `leapmux_captcha_verifications_total` | Counter | `provider`、`result` | 已檢查的人機驗證次數。Hub 無法讀取設定時，`provider` 為 `unknown`。 |
| `leapmux_active_agents` | Gauge | — | 在此版本中一律為 0。 |
| `leapmux_active_terminals` | Gauge | — | 在此版本中一律為 0。 |
| `leapmux_ws_connections_active` | Gauge | — | 在此版本中一律為 0。請使用 `leapmux_sendq_pool_members`。 |
| `leapmux_ws_messages_total` | Counter | — | 在此版本中一律為 0。 |

### 使用者事件同步指標 {#user-event-sync-metrics}

網頁應用程式每個開啟中的視窗，都有一個用於使用者事件的連線。Hub 會先透過該連線傳送帳號的快照，之後再傳送每一項變更。

| 指標 | 類型 | 標籤 | 說明 |
| --- | --- | --- | --- |
| `leapmux_userevents_subscribe_total` | Counter | `mode`、`reason` | 嘗試建立這類連線的次數。 |
| `leapmux_userevents_subscribe_duration_seconds` | Histogram | `mode` | 建立快照所需的時間。 |
| `leapmux_userevents_frames_dropped_total` | Counter | `phase`、`bound` | 連線無法接收的訊息數量。Hub 會關閉該連線，而用戶端會重新連線。 |

這些標籤的值如下：

- **`mode` 與 `reason`：**
  - `initial` 與 `ok`：Hub 已傳送快照。
  - `initial` 與 `error`：快照失敗。
  - `lightweight` 與 `no_state`：用戶端未要求快照。
  - `invalid` 與 `invalid`：Hub 在建立快照之前就拒絕了該次嘗試。
- **`phase`：**\ `bootstrap` 表示快照，`live` 表示之後的變更。
- **`bound`：**\ 阻止訊息傳送的限制：
  - `frames`：用戶端速度過慢。
  - `bytes`：當時共用的記憶體已滿。
  - `capacity`：訊息大於整個集區的記憶體。只要 `userevents_bytes` 的值有效，就不會發生此情況。

### 傳出佇列集區指標 {#outbound-queue-pool-metrics}

Hub 將慢速連線的資料保留在 3 個集區中。標籤 `pool` 的值為 `relay`、`worker` 或 `userevents`。請參閱[慢速連線的記憶體](#memory-for-slow-connections)。

| 指標 | 類型 | 標籤 | 說明 |
| --- | --- | --- | --- |
| `leapmux_sendq_pool_capacity_bytes` | Gauge | `pool` | 集區的大小。 |
| `leapmux_sendq_pool_used_bytes` | Gauge | `pool` | 使用中的記憶體。 |
| `leapmux_sendq_pool_members` | Gauge | `pool` | 使用該集區的連線數。 |
| `leapmux_sendq_pool_evictions_total` | Counter | `pool` | Hub 為釋放記憶體而關閉的連線數。 |
| `leapmux_sendq_pool_overcommits_total` | Counter | `pool` | 集區已滿時，連線仍取得最低額度的次數。持續增加表示集區太小。 |
| `leapmux_sendq_lane_sheds_total` | Counter | `pool` | Hub 為釋放記憶體而關閉的加密連線數，其所屬的連線仍保持開啟。用戶端會重新建立該加密連線。 |
| `leapmux_sendq_giveups_total` | Counter | `pool`、`reason` | 因佇列失敗而由 Hub 關閉的連線數。 |

`leapmux_sendq_giveups_total` 另外還有兩種標籤值：

- **`reason`：**\ `stall`、`write_timeout` 或 `write_error` 表示連線過慢或中斷，`over_budget` 表示連線待傳送的資料過多，`pool_pressure` 表示集區已滿。
- **`pool="worker_client"`：**\ `solo` 與 `dev` 中 Worker 的佇列，該 Worker 在 Hub 的處理程序中執行。

### 連線與 Worker 遭拒指標 {#connection-and-admission-refusal-metrics}

| 指標 | 類型 | 標籤 | 說明 |
| --- | --- | --- | --- |
| `leapmux_connections_refused_total` | Counter | `reason` | 遭拒絕的連線數：`too_many_connections` 表示達到使用者的上限，`credential` 表示登入資訊已過期或已撤銷。 |
| `leapmux_worker_admissions_refused_total` | Counter | `stage` | 超過 `max_workers_per_user` 的 Worker 數量：`register` 表示在註冊時，`connect` 表示在連線時。 |

## 相關頁面 {#related}

- [設定](/docs/self-hosting/configuration/)：哪個值優先，以及如何選擇位址、資料庫與限制。
- [管理執行中的 Hub](/docs/self-hosting/admin-cli/)：變更 Hub 設定的命令。
- [CLI 參考資料](/docs/reference/cli-reference/)：`leapmux` 命令的變數，以及所有檔案的位置。
