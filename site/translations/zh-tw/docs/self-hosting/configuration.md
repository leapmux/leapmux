---
title: "設定"
description: "設定 LeapMux Hub 或 Worker 的選項，了解哪個值優先，並選擇接聽位址、受信任的代理伺服器、資料庫與各項限制。"
type: docs
weight: 5
source_blob: 8ca55e31618f440387447d85ec989b11df88478f
---

本指南說明在哪裡設定 Hub 或 Worker 的選項，以及重複設定同一個選項時哪個值優先。接著協助您選擇 Hub 的位址、資料庫與各項限制。如需所有選項的清單，請參閱[設定選項參考資料](/docs/self-hosting/configuration-reference/)。

如果您只在單一電腦上使用 LeapMux，則不需要任何設定。

## 設定選項的兩個位置 {#two-places-for-options}

| | 啟動選項 | Hub 設定 |
| --- | --- | --- |
| 範例 | 接聽位址、資料目錄、資料庫，以及 Worker 的所有選項 | 公開位址、註冊帳號、電子郵件、受信任的代理伺服器與各項限制 |
| 儲存位置 | 設定檔、環境變數與旗標 | Hub 的資料庫 |
| 變更方式 | 編輯設定檔，然後重新啟動 | **Preferences → Administration**，或 `leapmux admin settings` |
| 變更的生效時機 | 重新啟動後 | 立即生效，但有[兩項例外](/docs/self-hosting/configuration-reference/#hub-settings) |

## 設定啟動選項 {#set-a-startup-option}

1. 建立或開啟該模式的設定檔。模式為 `hub`、`worker`、`solo` 或 `dev`：

   ```text
   ~/.config/leapmux/<mode>/<mode>.yaml
   ```

2. 加入選項，例如在 `~/.config/leapmux/hub/hub.yaml` 中：

   ```yaml
   log_level: debug
   ```

3. 重新啟動 LeapMux。對於 `worker`、`solo` 與 `dev`，重新啟動會結束執行中的代理程式與 shell，因此請先確認沒有重要的工作正在執行。

   ```bash
   leapmux daemon hub restart
   ```

4. 檢查結果。`Readiness` 一行應顯示 `ready`。

   ```bash
   leapmux daemon hub status
   ```

LeapMux 遇到無法辨識的設定鍵時，不會顯示任何訊息。如果某個選項沒有作用，請先檢查拼字。

在 Windows 上，此檔案為 `%APPDATA%\leapmux\<mode>\<mode>.yaml`。如需每個檔案的位置，請參閱 [CLI 參考資料](/docs/reference/cli-reference/)。

### 使用其他檔案或其他資料目錄 {#use-another-file-or-another-data-directory}

若要使用位於其他位置的設定檔，請傳入 `--config <path>`。資料目錄不會隨著設定檔移動，請在檔案中以 `data_dir` 設定，或使用 `--data-dir`。

資料目錄用來識別執行個體。後續的每個命令，例如 `status`、`logs` 與 `restart`，都必須傳入相同的 `--config` 或 `--data-dir`，也必須以相同的作業系統帳號執行。使用 `sudo` 時，預設目錄會是 `root` 的目錄，因此命令會找到另一個執行個體，或找不到任何執行個體。

`leapmux recover` 只有在您以 `--config` 指定設定檔時才會使用設定檔。如果您的檔案變更了資料目錄、資料庫或金鑰檔案的位置，請傳入 `--config`，即使是預設的設定檔也一樣。如需原因的說明，請參閱[選擇 Hub](/docs/self-hosting/recover/#select-the-hub)。

## 哪個值優先 {#which-value-wins}

如果您在多個位置設定同一個選項，LeapMux 會使用下列順序中的第一個值：

1. 旗標，例如 `--log-level debug`
2. 環境變數，例如 `LEAPMUX_HUB_LOG_LEVEL=debug`
3. 設定檔
4. 預設值

有兩項規則常出乎管理員的意料：

- **背景服務會記住旗標。**\ 當您將旗標傳給 `leapmux daemon hub start` 或 `restart` 時，LeapMux 會儲存該旗標。之後每次啟動時，該旗標都會優先於設定檔。對於服務，建議使用設定檔。如需變更已儲存旗標的方式，請參閱[以服務方式執行](/docs/self-hosting/services/)。
- **背景服務看不到您 shell 中的變數。**\ 請使用 `--environment-file` 為服務指定環境變數檔案。請參閱[以服務方式執行](/docs/self-hosting/services/)。

## 範例：使用 PostgreSQL 的 Hub {#example-a-hub-with-postgresql}

此 Hub 只接受來自本身所在機器的連線，因為前方有一個提供 HTTPS 的[反向代理](/docs/self-hosting/reverse-proxy/)。請以執行 Hub 的帳號執行下列命令。

1. 建立設定檔，並只允許此帳號讀取，因為檔案中會包含密碼：

   ```bash
   mkdir -p ~/.config/leapmux/hub
   touch ~/.config/leapmux/hub/hub.yaml
   chmod 600 ~/.config/leapmux/hub/hub.yaml
   ```

2. 在編輯器中開啟檔案，並加入下列內容。替換資料庫的密碼與主機。如果密碼含有特殊字元，請依照 URL 的寫法輸入，例如以 `%40` 表示 `@`。

   ```yaml
   listen:
     - "127.0.0.1:4327"
   storage:
     type: postgres
     postgres:
       dsn: "postgres://leapmux:<password>@db.internal:5432/leapmux?sslmode=require"
   ```

3. 建立管理員。如果沒有 `--config`，此命令會在新的 SQLite 資料庫中建立帳號，而不是在 PostgreSQL 中：

   ```bash
   leapmux recover create-admin alice --config ~/.config/leapmux/hub/hub.yaml
   ```

4. 啟動 Hub。Hub 不需要旗標就會讀取預設的設定檔：

   ```bash
   leapmux daemon hub start --startup=boot
   ```

Hub 的金鑰檔案 `encryption.key` 仍然存放在這台機器的資料目錄中。請將此檔案與資料庫一起[備份](/docs/self-hosting/upgrade-backup-remove/)。

如需為團隊部署時的其他步驟，請參閱[正式環境檢查清單](/docs/self-hosting/production-checklist/)。若使用 Docker，請參閱[在容器中執行](/docs/self-hosting/containers/)。

## 範例：小型機器上的 Worker {#example-a-worker-on-a-small-machine}

```yaml
# ~/.config/leapmux/worker/worker.yaml
agent_startup_concurrency: 1
browser_enabled: false
```

重新啟動後，此 Worker 會逐一啟動代理程式，避免多個代理程式同時占滿記憶體。此 Worker 不會開啟任何瀏覽器分頁。Hub 的位址不在此檔案中，因為[註冊程序](/docs/machines/outbound-worker/)已儲存該位址。

## 接聽位址 {#listen-addresses}

`listen` 是 Hub 接聽位址的清單。每個項目可以是 TCP 位址，或供同一台機器上的程式使用的本機 socket。

```yaml
listen:
  - "127.0.0.1:4327"
  - "unix:/home/leapmux/hub.sock"
```

| 模式 | 預設位址 | 誰必須登入 |
| --- | --- | --- |
| `hub`、`dev` | `:4327`，也就是機器的所有網路 | 所有人 |
| `solo` | `127.0.0.1:4327`，也就是僅限這台電腦 | 在您設定密碼後，所有使用網頁瀏覽器的人 |

- **您的清單會取代預設值。**\ 使用 `listen: ["127.0.0.1:8080"]` 時，Hub 不會在連接埠 4327 上接聽。
- **Hub 一定會有本機 socket。**\ 如果您的清單中沒有 socket，LeapMux 會加入預設的 socket。只包含 socket 的清單會停用 TCP。
- **`solo` 的本機 socket 不需要登入，**\ 但只有執行 LeapMux 的作業系統帳號可以使用。在 `hub` 與 `dev` 模式下，程式透過該 socket 連線時也必須登入。
- **如果您選擇其他 socket，**\ `leapmux` 命令不會自動找到該 socket。請傳入 `--hub unix:/home/leapmux/hub.sock`。socket 所在的目錄必須已經存在。在 Windows 上，socket 是具名管道：`npipe:<name>`。
- **如果 LeapMux 顯示「the default local socket of the Hub … is … bytes」，**\ 表示 socket 的路徑超過系統允許的長度。請將變數 `LEAPMUX_RUNTIME_DIR` 設為路徑較短的目錄。

若要查看使用中的位址，請執行 `leapmux admin network status`。

在 `solo` 模式下，您可以在應用程式中新增位址，無須重新啟動。請參閱[使用手機或其他電腦](/docs/machines/phone-and-other-devices/)。

## 受信任的代理伺服器 {#trusted-reverse-proxies}

當 Hub 位於反向代理後方時，每個連線都來自該代理伺服器。代理伺服器會透過標頭告知 Hub 使用者的真實位址。任何用戶端都可以傳送這種標頭，因此在您指定要信任哪些代理伺服器之前，Hub 會忽略該標頭。

如果您的代理伺服器寫入的標頭是 `Forwarded`，而不是 `X-Forwarded-For`，請先[選取該標頭](#how-the-hub-reads-the-headers)，再新增該代理伺服器。否則，Hub 會讀取由用戶端寫入的 `X-Forwarded-For`，用戶端就可以自行指定自己的位址。

在 **Preferences → Administration → Network Access → Trusted reverse proxies** 中新增代理伺服器的位址，或使用命令：

```bash
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

之後，Hub 會在速率限制與工作階段清單中使用真實位址。Hub 也會知道使用者是透過 HTTPS 連線，並設定安全 cookie。此時，登入狀態尚未使用安全 cookie 的所有人都必須重新登入。所以請依照[反向代理頁面中的順序](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies)，先設定公開位址。

項目可以採用下列形式：

| 形式 | 範例 |
| --- | --- |
| 單一位址 | `192.0.2.10`、`2001:db8::10` |
| 網路 | `192.168.0.0/24`、`2001:db8::/64` |
| 範圍 | `192.168.0.1-192.168.0.100`，或較短的 `192.168.0.1-100` |
| 提供者 | `cloudflare`、`cloudfront` |

清單最多可以有 32 個項目，且任兩個項目不得重疊。

{{< callout type="warning" >}}
`cloudflare` 與 `cloudfront` 會信任該提供者的所有客戶，而不只是您的帳號。請只允許來自您自己的 distribution 的連線存取您的伺服器，或在提供者端啟用經過驗證的來源請求（authenticated origin requests）。
{{< /callout >}}

這兩個提供者的位址範圍內建於 LeapMux 中。LeapMux 不會下載新的範圍，因此如果缺少某個位址，請自行新增。

### Hub 如何讀取標頭 {#how-the-hub-reads-the-headers}

- Hub 只會讀取 `trusted_proxy_header` 所選取的標頭。預設為 `X-Forwarded-For` 搭配 `X-Forwarded-Proto`，大多數代理伺服器都會寫入這兩個標頭。
- 如果您的代理伺服器寫入的是 `Forwarded`，請在 **Preferences → Administration → Network Access → Header of the trusted proxies** 中選取該標頭，或使用 `leapmux admin settings set trusted_proxy_header forwarded`。請在新增代理伺服器的位址之前完成這項設定。您的代理伺服器必須取代用戶端傳送的這個標頭。否則，用戶端可以自行指定自己的位址。
- Hub 會由右至左讀取位址清單，並採用第一個您未信任的位址。
- 如果標頭格式錯誤，或您信任其中的所有位址，Hub 就無法得知使用者的位址，也絕不會改用另一種標頭。

## 選擇資料庫 {#choose-a-database}

`storage.type` 用來選取 Hub 的資料庫。LeapMux 會在 Hub 啟動時建立並更新資料表。沒有任何命令可以將資料從一種資料庫移至另一種，因此請在邀請其他人之前做出選擇。

| `storage.type` | 適合選擇的情況 |
| --- | --- |
| `sqlite`（預設） | 您在一台伺服器上執行 Hub。不需要其他程式。 |
| `postgres` | 您需要外部資料庫，例如想使用代管的備份。這是最適合團隊的選擇。 |
| `mysql` | 您的團隊已經在使用 MySQL。 |
| `cockroachdb`、`yugabytedb`、`tidb` | 您的團隊已經在使用該資料庫。TiDB 還需要[額外的準備工作](/docs/self-hosting/configuration-reference/#mysql-and-tidb)。 |

如需各種資料庫位址的格式，請參閱[設定選項參考資料](/docs/self-hosting/configuration-reference/#storage-backends)。

{{< callout type="warning" >}}
**每個資料庫只能執行一個 Hub。**\ 第二個 Hub 會拒絕啟動，使用 PostgreSQL 時也一樣。外部資料庫可以提供更完善的備份，但無法讓您增加第二個 Hub 來分擔負載。
{{< /callout >}}

[當機之後](/docs/self-hosting/services/#after-a-crash)，請等待 30 秒，再重新啟動 Hub。`solo` 與 `dev` 模式會自動等待。

## 每位使用者的限制 {#limits-for-each-user}

`limits` 設定可以保護 Hub，避免單一使用者建立過多連線或註冊過多 Worker。大多數團隊永遠不會達到預設的上限。

- **`max_connections_per_user`** 為 `32`。網頁應用程式每個開啟中的視窗會使用兩個連線，與 Worker 的數量無關，因此預設值足以供 16 個視窗使用。執行中的 `leapmux` 命令與通道也會計入。顯示瀏覽器分頁或電腦分頁的視窗，會為視訊再開啟一個連線。Hub 會分開計算這類連線，上限相同。當使用者達到其中一個上限時，Hub 會拒絕該類的下一個連線，並保留現有的連線。
- **`max_workers_per_user`** 為 `64`。LeapMux 透過 SSH 連線的機器也會計入。達到上限的使用者無法再新增機器。

下列命令允許 64 個連線。設為 `0` 會停用該項限制。

```bash
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

Hub 也會限制慢速連線可以使用的記憶體，並自行決定額度。若要了解何時該變更此限制，請參閱[慢速連線的記憶體](/docs/self-hosting/configuration-reference/#memory-for-slow-connections)。

## 相關頁面 {#related}

- [設定選項參考資料](/docs/self-hosting/configuration-reference/)：所有設定鍵、旗標與設定。
- [反向代理](/docs/self-hosting/reverse-proxy/)：在 Hub 前方提供 HTTPS，並附上經過測試的設定檔。
- [以服務方式執行](/docs/self-hosting/services/)：啟動、停止與變更背景服務。
- [信任模型](/docs/security/trust-model/)：Hub 看得到哪些內容。
