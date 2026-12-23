---
title: "管理 Worker"
description: "透過指令碼註冊 LeapMux Worker、保護其檔案、移動或移除 Worker、控制 SSH 連線，並以管理員身分列出所有 Worker。"
type: docs
weight: 7
source_blob: d915bd6f8b8164799f2dfeac1ed02ece6df54384
---

本頁適用於執行 Hub 的人，或透過指令碼準備機器的人。內容說明如何透過指令碼註冊機器、Worker 會保存哪些檔案、如何移動或移除 Worker，以及管理員看得到哪些內容。

Worker 是機器上的 LeapMux 程式，負責在該機器上執行代理程式與終端機。另外兩頁適用於機器的使用者：如需在應用程式中註冊機器的說明，請參閱[新增無法透過 SSH 存取的機器](/docs/machines/outbound-worker/)；如需 **Workers** 清單的說明，請參閱[您的機器（Worker）](/docs/machines/workers/)。

規劃時，請先了解下列三點：

- **Worker 會主動連線至 Hub。**\ 不會有任何連線連入 Worker，因此機器不需要開放連接埠。Worker 可以在防火牆後方與私人網路中運作。
- **一個 Worker 只屬於一個帳號，**\ 也就是建立其註冊金鑰的帳號。其他使用者都無法使用該 Worker，即使是管理員也一樣。在團隊中，每個人各自註冊自己的 Worker。
- **代理程式以 Worker 的作業系統帳號執行。**\ 代理程式可以讀取並變更此帳號能存取的所有內容。請使用獨立的帳號，該帳號不得為 `root`，且無法在不輸入密碼的情況下使用 `sudo`。如需檢查方式的說明，請參閱[信任模型](/docs/security/trust-model/#what-an-agent-can-reach)。

LeapMux Desktop 與 `leapmux up` 都內建 Worker，該 Worker 不需要註冊。

## 透過指令碼註冊 {#register-from-a-script}

機器（此處為 `build-box`）上必須已[安裝](/docs/getting-started/installation/) `leapmux` 命令。請在您自己的電腦上執行下列命令。執行之前，請先在該電腦上登入將會使用此 Worker 的帳號：

```bash
leapmux worker key create --json | jq -r .data.key \
  | ssh build-box leapmux daemon worker register --hub https://hub.example.com \
      --name build-box --registration-key-stdin
ssh -t build-box leapmux daemon worker start --startup=boot --yes
```

- **金鑰**只能使用一次，有效期間為 5 分鐘。`--registration-key-stdin` 會從標準輸入讀取金鑰，因此金鑰不會出現在處理程序清單中，也不會出現在 shell 的歷程記錄中。
- **第二個命令**會安裝並啟動服務。`--yes` 表示同意安裝服務。在 macOS 與 Linux 上，`sudo` 仍可能要求輸入密碼，而 `ssh -t` 可讓您輸入密碼。
- **如果 `ssh` 找不到**機器上的 `leapmux`，請指定程式的完整路徑。

接著使用 `leapmux worker ping name:build-box` 檢查連線。如果第一個命令顯示錯誤，請參閱[註冊失敗時](/docs/machines/outbound-worker/#when-registration-fails)。

## `--hub` 的位址 {#addresses-for---hub}

| 形式 | 範例 | 用途 |
| --- | --- | --- |
| `https://` 或 `http://` | `https://hub.example.com` | 其他機器上的 Hub |
| `unix:<path>` | `unix:/run/leapmux/hub.sock` | 同一台 Mac 或 Linux 機器上的 Hub |
| `npipe:<name>` | `npipe:leapmux-hub` | 同一台 Windows 機器上的 Hub |

只有 `register` 接受此旗標。若之後要使用其他位址，請[重新註冊 Worker](#move-a-worker-to-another-hub)。

## Worker 的檔案 {#files-of-a-worker}

Worker 會將下列檔案存放在資料目錄中，預設為 `~/.local/share/leapmux/worker`：

| 檔案 | 內容 | 是否需要保護 | 是否需要備份 |
| --- | --- | --- | --- |
| `credentials.json` | Hub 的位址、Worker 的權杖（token），以及 Worker 的私密金鑰 | 是。持有副本的人可以冒用此 Worker 的身分。 | 是 |
| `worker.db` | 對話與終端機輸出，未加密 | 是。其中可能包含原始碼與密碼。 | 若要保留歷程記錄，則需要 |
| `lifecycle/` | 鎖定檔 | 請勿變更 | 否 |

狀態目錄預設為 `~/.local/state/leapmux/worker`，其中存放記錄檔、已儲存的服務旗標，以及此 Worker 所信任的其他 Worker 的金鑰。在註冊尚未完成時，其中還會有 `pending-registration.json`，該檔案包含私密金鑰。

如果您使用其他資料目錄，狀態目錄則為 `~/.local/state/leapmux/instances/<hash>`。`leapmux daemon worker status` 會顯示記錄檔的路徑，您可以藉此找到該目錄。

如需建立備份的說明，請參閱[升級、備份與移除](/docs/self-hosting/upgrade-backup-remove/)。

## 將 Worker 移至其他 Hub {#move-a-worker-to-another-hub}

變更 Hub 的位址，或為 Worker 更換新的金鑰時，也採用相同的步驟。此 Worker 之後會被視為全新的 Worker，舊的分頁不會移轉過去。Worker 上的代理程式與 shell 都會結束。

請先在新的 Hub 上[建立註冊金鑰](/docs/machines/outbound-worker/#get-the-commands)，然後在機器上執行下列命令：

```bash
leapmux daemon worker stop
leapmux daemon worker deregister
leapmux daemon worker register --hub https://new-hub.example.com --registration-key <key>
leapmux daemon worker start
```

`deregister` 必須能夠連線至舊的 Hub。如果舊的 Hub 已不存在，或該 Hub 不認得此 Worker，請不要執行第二個命令，改為刪除資料目錄中的 `credentials.json`。如果舊的 Hub 仍顯示此 Worker，也請在該 Hub 上移除。

## 移除 Worker {#remove-a-worker}

當您取消註冊 Worker 時，Hub 會結束在該 Worker 上執行的所有項目，並立即終止該 Worker 的存取權。此操作無法復原。檔案 `worker.db` 會保留在機器上。

- **在應用程式中：**\ 在 **Workers** 區段中開啟 Worker 的選單，然後選取 **Deregister…**。
- **在機器上：**\ 執行 `leapmux daemon worker stop`，然後執行 `leapmux daemon worker deregister`。
- **以管理員身分**移除任何使用者的 Worker：執行 `leapmux admin worker deregister <worker>`。

線上的 Worker 會刪除其註冊資料並結束。離線的 Worker 如果在 7 天內連線，會在下次連線時執行相同的動作。超過 7 天後，Hub 就不再認得該 Worker，而 Worker 會[持續嘗試連線](/docs/troubleshooting/workers-and-network/#http-401-or-http-403)，直到您將其停止為止。

若要一併移除背景服務，請在機器上執行 `leapmux daemon worker disable`。

有兩種 Worker 的情況不同：

- **LeapMux 透過 SSH 連線的機器**提供 [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove)，而不是 **Deregister…**。
- **LeapMux Desktop 或 `leapmux up` 的 Worker** 在線上時沒有 **Deregister…**。LeapMux 會自行註冊該 Worker。

## 控制 SSH 連線 {#control-ssh-connections}

Worker 可以[透過 SSH](/docs/machines/ssh-hosts/) 連線至其他機器。此時，Worker 會使用自己的作業系統帳號的 SSH 金鑰與 SSH 設定。Hub 絕不會執行 `ssh`，也不會儲存 SSH 金鑰或這些機器的清單。

若要在 Worker 上停用此功能，請以 `--ssh-enabled=false` 啟動 Worker，或在其設定檔中加入 `ssh_enabled: false`。

| Worker | 是否可連線至其他機器 | 是否可以變更 |
| --- | --- | --- |
| 您註冊的 Worker | 是 | 是，使用 `ssh_enabled` |
| `solo` 或 `dev` 的 Worker，以及 LeapMux Desktop 的 Worker | 是 | 否 |
| LeapMux 透過 SSH 啟動的 Worker | 否 | 否 |

若要使用其他 SSH 檔案，請設定變數 `LEAPMUX_SSH_CONFIG` 與 `LEAPMUX_SSH_KNOWN_HOSTS`。在無法存取網際網路的環境中，`LEAPMUX_SSH_WORKER_BINARY` 用來指定 LeapMux 要複製到其他機器的程式。如需這些變數的清單，請參閱 [CLI 參考資料](/docs/reference/cli-reference/)。對於背景服務，請將這些變數寫入服務的[環境檔案](/docs/self-hosting/services/)。

## Worker 如何維持連線 {#how-a-worker-keeps-its-connection}

Hub 每 10 秒會向每個 Worker 傳送一次 ping。如果連續兩次 ping 都沒有收到回應，Hub 就會關閉連線。如果 30 秒內沒有收到 ping，Worker 會關閉連線。

之後，只要 Worker 仍在執行，就會自動重新連線。Worker 會在第一次嘗試前等待 1 秒，之後每次失敗都會將等待時間加倍，最多 3 分鐘。每次的等待時間最多可能縮短或延長 20%，以避免許多 Worker 同時連線。在此期間，Worker 的代理程式會繼續工作。

## 查看所有使用者的 Worker {#see-the-workers-of-all-users}

管理員可以查看並移除所有 Worker。請先[以管理員權限登入](/docs/self-hosting/admin-cli/)，再於 LeapMux 以外的 shell 中執行下列命令：

| 命令 | 作用 |
| --- | --- |
| `leapmux admin worker list` | 列出 Worker。加入 `--user alice` 可只列出單一使用者的 Worker，加入 `--status all` 則會包含已移除的 Worker。 |
| `leapmux admin worker get <worker>` | 顯示單一 Worker，包括已移除的 Worker。 |
| `leapmux admin worker deregister <worker>` | 移除 Worker。 |
| `leapmux admin worker reg-key list` | 列出有效的註冊金鑰。加入 `--include-expired` 可包含其他金鑰。 |
| `leapmux admin worker reg-key revoke <reg-key>` | 使金鑰失效。 |
| `leapmux admin worker reg-key purge-expired` | 刪除已過期與已撤銷的金鑰。 |

在清單中，狀態 `active` 表示 Worker 已註冊。`ONLINE` 欄會顯示 Worker 目前是否已連線，`LAST SEEN` 則會顯示上次連線的時間。

管理員無法為其他使用者建立金鑰。每位使用者各自建立自己的金鑰。

## 相關頁面 {#related}

- [您的機器（Worker）](/docs/machines/workers/)：機器的狀態、停止與重新啟動，以及已變更的金鑰。
- [解決機器與網路問題](/docs/troubleshooting/workers-and-network/)：機器離線的原因。
- [Worker 上的瀏覽器支援](/docs/self-hosting/worker-browser/)：為瀏覽器分頁準備機器。
- [升級、備份與移除](/docs/self-hosting/upgrade-backup-remove/)：備份 Worker 的檔案，以及安裝新版本。
