---
title: "正式環境檢查清單"
description: "在團隊使用 LeapMux Hub 之前進行檢查：帳號、資料庫、管理員、HTTPS、登入、Worker、備份與監控。"
type: docs
weight: 1
source_blob: 012b5a3d01f5e59465236c749513cd6993371bc0
---

在其他人使用您的 Hub 之前，請逐項檢查此清單。每個項目都說明必須符合的條件，並連結至說明該條件的頁面。

如果您還沒有 Hub，請從[在自己的伺服器上架設 Hub](/docs/guides/host-a-hub/) 開始。依照該指南操作，即可完成標示為「指南已涵蓋」的項目。前 3 個區段的順序很重要，因為沒有管理員的新 Hub 屬於第一個開啟該 Hub 的人。

```mermaid
flowchart LR
    People["瀏覽器、LeapMux Desktop<br/>與 leapmux 命令"]
    Workers["Worker"]
    subgraph Server["Hub 的伺服器"]
        Proxy["反向代理<br/>連接埠 80 與 443"]
        Hub["Hub<br/>127.0.0.1:4327"]
        Data[("資料庫與<br/>encryption.key")]
        Proxy --> Hub
        Hub --> Data
    end
    People -->|"HTTPS"| Proxy
    Workers -->|"HTTPS"| Proxy
```

所有連線都會先到達代理伺服器，Worker 的連線也一樣。Worker 不需要開放連接埠，而且任何人都無法繞過代理伺服器存取 Hub。

## 準備伺服器 {#prepare-the-server}

- [ ] **帳號：**\ Hub 以專屬的帳號執行，絕不以 `root` 執行。該帳號只有在安裝、啟動或重新啟動服務時才需要 `sudo`，且您已在完成後移除此權限。（指南已涵蓋）
- [ ] **資料庫：**\ 對於單一伺服器，SQLite 就已足夠。如果您想使用代管的備份，請選擇 PostgreSQL。LeapMux 沒有提供日後將資料移轉至其他資料庫的命令。請參閱[選擇資料庫](/docs/self-hosting/configuration/#choose-a-database)。
- [ ] **位址：**\ 設定檔中的 `listen` 為 `127.0.0.1:4327`，因此只有代理伺服器可以存取 Hub。（指南已涵蓋）
- [ ] **磁碟上的機密資訊：**\ 如果設定檔包含資料庫密碼，檔案權限為 `0600`。`encryption.key` 則由 LeapMux 自行保護。

## 在 Hub 可供存取之前 {#before-the-hub-is-reachable}

- [ ] **管理員：**\ 第一位管理員已存在。請使用 [`leapmux recover create-admin`](/docs/self-hosting/recover/) 建立。如果設定檔指定了其他資料庫或資料目錄，請加入 `--config <file>`。（指南已涵蓋）
- [ ] **啟動：**\ 服務使用 `--startup=boot`。請重新啟動伺服器一次，並使用 `leapmux daemon hub status` 確認 Hub 已恢復執行。請參閱[以服務方式執行](/docs/self-hosting/services/)。（指南已涵蓋）

## HTTPS {#https}

- [ ] **代理伺服器：**\ Hub 有自己的主機名稱並使用 HTTPS，且代理伺服器會封鎖 `/metrics`。請參閱[反向代理](/docs/self-hosting/reverse-proxy/)。（指南已涵蓋）
- [ ] **Hub 的設定：**\ 您已[依照此順序](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies)設定 **Public base URL**、**Secure cookies** 與 **Trusted reverse proxies**。如果沒有最後一項設定，Hub 看到的每位使用者位址都會是代理伺服器的位址，因此一個人多次輸入錯誤的密碼，就可能導致所有人遭到鎖定。（指南已涵蓋）

## 使用者 {#people}

- [ ] **帳號：**\ 您已決定使用者取得帳號的方式。註冊帳號功能預設為停用。請[自行建立帳號](/docs/self-hosting/admin-cli/)、使用[登入提供者](/docs/self-hosting/sign-in-providers/)，或在 **Preferences → Administration → Sign-Up & Access** 中啟用 **Open sign-up**。
- [ ] **第二位管理員：**\ 使用 `leapmux admin user grant-admin <user>` 授予第二個人存取權，以備第一位管理員無法處理時使用。
- [ ] **電子郵件：**\ 若使用者必須能自行重設忘記的密碼，Hub 已設定為可以傳送電子郵件。請在 **Preferences → Administration → Email (SMTP)** 中設定 **SMTP relay**。
- [ ] **安全性：**\ 您已閱讀[管理員檢查清單](/docs/security/authentication/)與 [Hub 看得到哪些內容](/docs/security/trust-model/)。
- [ ] **Worker：**\ 每個人[各自註冊自己的 Worker](/docs/machines/outbound-worker/)，因為一個 Worker 只供一個帳號使用。在伺服器上，每個 Worker 都使用 `--startup=boot`。
- [ ] **代理程式的權限：**\ 沒有任何 Worker 以 `root` 執行。每個 Worker 的帳號都無法在不輸入密碼的情況下使用 `sudo`，否則該機器上的每個代理程式都[可以取得 `root` 權限](/docs/security/trust-model/#what-an-agent-can-reach)。（指南已涵蓋）

## 維運 {#operation}

- [ ] **備份：**\ 已有排程工作將資料庫與 `encryption.key` 一起複製，並以加密形式將副本儲存在另一台機器上。您已還原一份副本作為測試。代理程式的對話不在 Hub 上，因此也請備份 Worker。請參閱[升級、備份與移除](/docs/self-hosting/upgrade-backup-remove/)。
- [ ] **運作狀態：**\ 監控工具會向 [`https://hub.example.com/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints) 傳送請求，並在回應不是 `200` 時通知您。這項監控是必要的，因為[服務當機後，LeapMux 不會重新啟動該服務](/docs/self-hosting/services/#after-a-crash)。
- [ ] **指標：**\ Prometheus 會在伺服器上讀取 `http://127.0.0.1:4327/metrics`。請優先觀察下列指標：
  - `leapmux_active_workers`：已連線的 Worker 數量
  - `leapmux_connections_refused_total`：遭 Hub 拒絕的連線，例如因為使用者已達到上限
  - `leapmux_sendq_pool_overcommits_total`：如果持續增加，表示[慢速連線的記憶體](/docs/self-hosting/configuration-reference/#memory-for-slow-connections)過小
- [ ] **記錄檔：**\ Hub 會保留本次啟動與前 10 次啟動的記錄檔，且[每次啟動最多 12 MiB](/docs/self-hosting/services/#check-status-and-logs)。如果您需要保留更多內容，請將記錄檔收集到其他系統。

## 測試 Hub 是否正常運作 {#test-the-result}

請在您自己的電腦上執行下列命令，並填入您的 Hub 名稱：

```bash
curl -s https://hub.example.com/readyz
curl -s -o /dev/null -w '%{http_code}\n' https://hub.example.com/metrics
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:<worker>
```

第一個命令會顯示 `ok`。第二個命令會顯示 `404` 或 `403`。最後一個命令會顯示訊息往返 Worker 所需的時間。

## 相關頁面 {#related}

- [解決服務與容器問題](/docs/troubleshooting/services-and-containers/)：Hub 無法啟動或無法存取。
- [在容器中執行](/docs/self-hosting/containers/)：使用 Docker 或 Compose 執行相同的 Hub。
- [設定選項參考資料](/docs/self-hosting/configuration-reference/)：所有設定鍵、健康檢查端點與指標。
