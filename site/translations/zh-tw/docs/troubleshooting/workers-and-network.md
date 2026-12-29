---
title: "解決機器與網路問題"
description: "解決機器顯示離線、Worker 無法註冊、SSH 連線失敗，以及 Hub 在反向代理後方無法運作的問題。"
type: docs
weight: 3
source_blob: 1d51752091f28ba7c8454146abee1de3d23904e3
---

如果 LeapMux 無法連線至您的某台機器，或 Hub 在反向代理後方無法運作，請參閱本頁。每個區段都從您看到的情況開始說明。

許多檢查只能在特定的一台電腦上進行，因此每項檢查都會說明應在哪裡進行。Worker 是在執行代理程式的機器上運作的 LeapMux 程式。Hub 是將您與您的 Worker 連接起來的伺服器。

## 機器顯示離線 {#a-machine-shows-offline}

機器在 **Workers** 區段中顯示紅點，或啟動器未列出該機器。這表示該機器的 Worker 沒有連線至 Hub。

Worker 會自行重試，至少每 4 分鐘一次。Worker 的代理程式可能仍在工作，而重新啟動會結束這些代理程式，因此現在請勿重新啟動 Worker。請依序進行下列檢查：

1. **在您的電腦上：**\ 按一下機器名稱下方的 **Refresh Status**。如果您有命令列工具，請執行 `leapmux worker list`。如果圓點變為綠色，或 `ONLINE` 欄顯示 `true`，表示機器正常。
2. **在機器旁：**\ 確認機器已開機、未進入睡眠狀態，並已連線至網路。
3. **在機器上：**\ 執行 `leapmux daemon worker status`，並查看下列各行：
   - `Registration: Unregistered`：請參閱 [Worker 未註冊](#the-worker-is-unregistered)。
   - `Worker: Stopped` 或 `Worker: Failed`：執行 `leapmux daemon worker start`。
   - `Hub:` 顯示錯誤的位址：以正確的位址[重新註冊 Worker](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub)。
   - `Connection: Disconnected`：查看 `Last error`，然後繼續進行下一項檢查。
4. **在機器上：**\ 連線至 Hub 的位址，例如使用 `curl -sI https://hub.example.com/`。如果沒有得到回應，表示防火牆、代理伺服器或該機器的 DNS 阻擋了連線，或 Hub 未執行。機器需要能夠對外連線至 Hub 的連接埠，但不需要任何傳入連線。
5. **在機器上：**\ 執行 `leapmux daemon worker logs -n 100`，並在下表中尋找記錄檔的最後一則訊息。

| 記錄檔中的訊息 | 原因 | 處理方式 |
| --- | --- | --- |
| `connection refused`、`no such host` 或逾時 | 機器無法連線至 Hub。 | 進行第 4 項檢查。如果 Hub 只在 `127.0.0.1` 上接聽，其他機器需要使用 Hub 的[代理伺服器位址](/docs/self-hosting/reverse-proxy/)。 |
| `no such host` 或逾時（在 Linux 上，且 Hub 的位址以 `.local` 結尾） | 在 Linux 上，`leapmux` 命令只會透過 `/etc/hosts` 與 DNS 查詢名稱。`.local` 名稱通常由區域網路的名稱解析協定 mDNS 提供，而此命令不使用 mDNS。 | 在該機器的 `/etc/hosts` 中加入 Hub 的 IP 位址與名稱，例如 `192.168.1.20 nas.local`。 |
| `x509: certificate …` | 機器不信任 Hub 的憑證。 | 使用由公開憑證授權單位簽發的憑證，或將您自己的憑證授權單位加入該機器的系統。 |
| `HTTP 401` 或 `HTTP 403` | Hub 不認得該 Worker，或代理伺服器拒絕該 Worker。 | 請參閱 [HTTP 401 或 HTTP 403](#http-401-or-http-403)。 |
| `HTTP 426 Upgrade Required` | 代理伺服器沒有轉送 WebSocket 連線。 | 轉送 `/ws/` 下的 WebSocket 連線。請參閱[反向代理](/docs/self-hosting/reverse-proxy/#what-the-proxy-must-do)。 |
| 每隔相同的時間就反覆出現 `disconnected from hub, reconnecting...` | 代理伺服器過早關閉沒有流量的連線。 | 將代理伺服器的逾時設為 1 分鐘以上。 |
| `the hub refused this worker's public keys` | Hub 為此 Worker 保存的是其他金鑰。 | 請參閱 [Hub 拒絕金鑰](#the-hub-refused-the-keys-of-a-worker)。 |
| `the hub reports that this worker was deleted` | 有人移除了該 Worker。 | [重新註冊該 Worker](/docs/machines/outbound-worker/)。 |

如果記錄檔超過 4 分鐘都沒有出現新的連線嘗試，請使用 `leapmux daemon worker restart` 重新啟動 Worker。這會停止其代理程式與 shell。代理程式之後會自動再次啟動。

對於下列兩種機器，在機器上進行的檢查有所不同：

- **LeapMux 透過 SSH 連線的機器：**\ 前往[機器無法透過 SSH 連線](#a-machine-does-not-connect-over-ssh)。
- **容器中的 Worker：**\ 執行 `docker logs <container>`，而不是 `leapmux daemon worker logs`。

### HTTP 401 或 HTTP 403 {#http-401-or-http-403}

Worker 會保留其註冊資料，並再次嘗試。請先找出拒絕 Worker 的是哪一方。

- **由代理伺服器拒絕：**\ 403 通常是由此造成的。代理伺服器在 `/ws/worker` 要求登入。請針對 `/ws/` 停用此登入要求，因為 Worker 會將自己的權杖（token）傳送給 Hub。
- **Hub 不認得權杖：**\ 因 401 遭拒絕 5 次後，記錄檔會指出這一點。原因是下列其中之一：
  - 該 Worker 屬於另一個 Hub。
  - 有人移除了該 Worker，且至今已超過 7 天。
  - Hub 的資料庫是從較舊的備份還原的。
  - 管理員變更了權杖的 pepper，或更換了 `encryption.key`。這會影響該 Hub 的所有 Worker。

如果 Hub 不再認得權杖，請重新註冊 Worker：

1. **在應用程式中：**\ 如果 **Workers** 清單仍顯示該機器，請在該機器的選單中選擇 **Deregister…**。
2. **在機器上：**\ 執行 `leapmux daemon worker stop`。
3. **在機器上：**\ 刪除資料目錄中的 `credentials.json`。資料目錄預設為 `~/.local/share/leapmux/worker`。
4. 重新[註冊機器](/docs/machines/outbound-worker/)。

請勿刪除 `worker.db`。此檔案包含您的工作空間標題與共享記憶。如果 LeapMux 在步驟 1 中要求您確認移除唯一的副本，請接受：您重新註冊該機器之後，該機器就會帶回其副本。

### Worker 未註冊 {#the-worker-is-unregistered}

`start` 或 `run` 顯示「the Worker is unregistered」。在該命令使用的資料目錄中，沒有這台機器的註冊資料。

- 如果您從未註冊該機器，請[註冊機器](/docs/machines/outbound-worker/)。
- 如果您在執行 `register` 時使用了 `--data-dir` 或 `--config`，現在也請傳入相同的旗標。
- 如果您以其他帳號執行了 `register`，例如使用 `sudo`，請使用該帳號，或以正確的帳號重新註冊。

### Hub 拒絕 Worker 的金鑰 {#the-hub-refused-the-keys-of-a-worker}

Hub 會在註冊時儲存 Worker 的金鑰。如果 Worker 的 `credentials.json` 檔案中的金鑰之後有所變更，Hub 會拒絕該 Worker，且該 Worker 會停止。

- **您註冊的 Worker：**\ 在相同的 Hub 上[重新註冊](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub)。
- **LeapMux Desktop、`solo` 或 `dev` 的 Worker：**\ 重新啟動 LeapMux。LeapMux 會自行註冊新的 Worker。

## 機器在線上，但顯示「Connection interrupted」 {#a-machine-is-online-but-says-connection-interrupted}

Hub 看得到該機器，但您的視窗失去了與該機器的連線。這種情況會在電腦睡眠或網路變更之後發生。請按一下機器名稱下方的 **Retry Connection**。如果仍無法連線，請重新載入頁面。在這段時間內，代理程式會繼續工作。

## LeapMux 顯示「Worker public key changed」 {#leapmux-says-worker-public-key-changed}

機器顯示的金鑰與先前不同。在您決定之前，LeapMux 不會向該機器傳送任何內容。請先選擇 **Reject**。接著在該機器上執行 `leapmux daemon worker status`，並[比較金鑰](/docs/machines/workers/#when-the-key-of-a-machine-changed)。

## 無法註冊 Worker {#i-cannot-register-a-worker}

請查看 `leapmux daemon worker register` 的訊息。如需這些訊息的說明，請參閱[註冊失敗時](/docs/machines/outbound-worker/#when-registration-fails)。

## 機器無法透過 SSH 連線 {#a-machine-does-not-connect-over-ssh}

LeapMux 會在您的其中一台電腦上執行 `ssh` 命令。這台電腦是您自己的電腦，或是清單中 `via` 後面顯示的 Worker。請在這台電腦上進行下列檢查：

```bash
ssh -o BatchMode=yes <machine> true
```

如果命令輸出錯誤，表示問題出在您的 SSH 設定，而不是 LeapMux。LeapMux Desktop 可以詢問密碼，因此使用 LeapMux Desktop 時，可以忽略與密碼有關的錯誤。如果命令沒有輸出任何內容，請在下列項目中尋找 LeapMux 在機器名稱下方顯示的文字：

- **「Sign-in required」：**\ LeapMux 需要您的密碼或密碼片語（passphrase），且在自動嘗試連線時絕不會詢問。請按一下 **Sign In**。
- **「Permission denied」：**\ 機器拒絕了您的金鑰，或 LeapMux 無法詢問密碼。只有 LeapMux Desktop 會詢問密碼。如果使用 `leapmux up` 或其他 Worker，請使用沒有密碼片語的金鑰，或將金鑰載入 `ssh-agent`。
- **「SSH host key changed」：**\ 請參閱 [SSH host key changed](/docs/machines/ssh-hosts/#ssh-host-key-changed)。
- **「OpenSSH client ('ssh') was not found on PATH」：**\ 在執行 `ssh` 的電腦上安裝 OpenSSH，並重新啟動該電腦上的 LeapMux。
- **「unsupported remote platform」或「unsupported remote OS」：**\ 透過 SSH 時，LeapMux 支援 Linux（`amd64`、`arm64`）與 Apple 晶片上的 macOS。如果是 Windows，請[在該機器上安裝 LeapMux](/docs/machines/outbound-worker/)。
- **「is mounted noexec」或「is not writable」：**\ 在[進階選項](/docs/machines/ssh-options/#advanced-options)的 **Remote dir** 中選擇其他資料夾。
- **「direct transport mode requires a valid http(s) Hub URL」：**\ LeapMux 沒有該機器可以連線的位址。請將 **Transport** 設為 **Auto**，或[新增位址](/docs/machines/ssh-options/#direct-in-solo-mode)。
- **「identity_file … must reside inside …」：**\ 將私密金鑰移至 `~/.ssh`，或在您的 SSH 設定檔中設定 `IdentityFile`。

### LeapMux Desktop 沒有詢問密碼 {#leapmux-desktop-does-not-ask-for-a-password}

請開啟 **Preferences → Desktop → Interactive SSH authentication**。其中的 **Diagnostics** 會顯示 LeapMux 偵測到的內容。

- **詢問功能已停用：**\ 啟用 **Enable interactive SSH prompts**。也請確認機器的選項中沒有啟用 **Require non-interactive SSH only**。
- **OpenSSH 的版本低於 8.5：**\ 更新 OpenSSH，然後按一下 **Refresh**。
- **「SSH agent: Not detected」：**\ 從桌面啟動的應用程式不一定看得到 `SSH_AUTH_SOCK`。請在 `~/.ssh/config` 中設定 `IdentityAgent`，或在登入 shell 的設定檔中匯出 `SSH_AUTH_SOCK`。接著按一下 **Refresh**。這也適用於 1Password、Secretive 與 Bitwarden 的 SSH agent。
- **Linux 上沒有儲存密碼的選項：**\ LeapMux 需要 `secret-tool` 程式，以及執行中的密碼儲存區，例如 GNOME Keyring。

### LeapMux 再次詢問已儲存的密碼 {#leapmux-asks-again-for-a-saved-password}

只有在伺服器金鑰與詢問內容都相同時，LeapMux 才會使用已儲存的密碼。伺服器拒絕該密碼一次後，LeapMux 就不會再次傳送。請按一下 **Sign In**，然後再次輸入密碼。若要刪除舊的密碼，請在機器的選單中選擇 **Forget Saved Password**。

### 網頁應用程式顯示無法執行 SSH {#the-web-app-says-that-it-cannot-run-ssh}

瀏覽器無法執行 `ssh`。有 3 種方式可以新增能夠執行該命令的機器，請參閱[選擇執行 ssh 的機器](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)。

### 移除機器後，遠端代理程式停止執行 {#my-remote-agents-stopped-after-i-removed-a-machine}

**Remove SSH Host…** 也會結束代理程式，除非您取消選取 **Deregister linked LeapMux Worker**。若只要關閉連線，請選擇 **Disconnect SSH**。

## 頁面可以載入，但終端機無法連線 {#the-page-loads-but-terminals-do-not-connect}

應用程式可以在代理伺服器的位址開啟，但終端機一直空白，且其他視窗的變更不會出現。這表示代理伺服器沒有正確傳遞 WebSocket 連線。

請在伺服器上使用 `leapmux daemon hub logs` 查看 Hub 的記錄檔：

- **`websocket upgrade failed` 與 `is not authorized for Host`：**\ 代理伺服器變更了 `Host` 標頭，或移除了連接埠。請原封不動地傳遞該標頭。如果 nginx 使用 443 以外的連接埠，請使用 `$http_host`，而不是 `$host`。
- **沒有訊息：**\ 代理伺服器沒有轉送連線。請將您的檔案與[經過測試的檔案](/docs/self-hosting/reverse-proxy/)比較。

## 在代理伺服器後方必須反覆登入 {#i-must-sign-in-again-and-again-behind-a-proxy}

1. 查看瀏覽器中的位址。如果 **Secure cookies** 已啟用，或 **Public base URL** 是相同主機的 `https://` 位址，則只能在以 `https://` 開頭的位址登入。在以 `http://` 開頭的位址，瀏覽器會拒絕 cookie。
2. 完成 [3 項 Hub 設定的步驟](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies)。請依照該步驟的順序進行。之後所有人都必須再登入一次。
3. 如果登入狀態是在數天未使用後才失效，請延長[工作階段持續時間](/docs/self-hosting/configuration-reference/#hub-settings)。

## 所有工作階段都顯示代理伺服器的位址 {#all-sessions-show-the-address-of-the-proxy}

工作階段清單中，每個人的位址都相同，或某位使用者輸入錯誤的密碼會導致其他人遭到封鎖。這表示 Hub 尚未信任您的代理伺服器。

1. 在 **Preferences → Administration → Network Access → Trusted reverse proxies** 中新增代理伺服器的位址。如果 Hub 在容器中執行，此位址是 [Docker 網路的閘道](/docs/self-hosting/reverse-proxy/#other-setups)。如果 **Secure cookies** 已停用，且 **Public base URL** 不含 `https://`，透過此代理伺服器使用 LeapMux 的所有人在此變更後都必須重新登入。
2. 如果沒有任何改變，請檢查代理伺服器寫入的是哪一種標頭。除非您在同一頁面的 **Header of the trusted proxies** 中選取 `Forwarded`，否則 Hub 會讀取 `X-Forwarded-For`。如果代理伺服器只寫入另一種標頭，Hub 就無法得知任何使用者的位址。

## 相關頁面 {#related}

- [您的機器（Worker）](/docs/machines/workers/)：每種狀態與每個按鈕的含義。
- [解決服務與容器問題](/docs/troubleshooting/services-and-containers/)：Hub 或 Worker 無法啟動。
- [解決登入與資料問題](/docs/troubleshooting/auth-and-data/)：帳號、密碼金鑰與資料庫。
