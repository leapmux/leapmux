---
title: "升級、備份與移除"
description: "備份與還原 LeapMux Hub 及其 Worker、依正確順序安裝新版本、回到舊版本，以及完全移除執行個體。"
type: docs
weight: 12
source_blob: 26b3275ae658f611a57df798ec4ff713f0c7e036
---

本頁說明如何備份 Hub 的資料、如何安裝新版本，以及如何從伺服器移除 LeapMux。若是在您自己的電腦上使用 LeapMux，請參閱安裝頁面中的[更新](/docs/getting-started/installation/#update)與[移除](/docs/getting-started/installation/#remove)。

範例中的 Hub 以[服務](/docs/self-hosting/services/)方式執行，並使用預設目錄與 SQLite。請以執行 Hub 的帳號登入，而不要使用 `root`。若使用 Docker，請參閱[容器區段](#containers)。

如果此帳號無法使用 `sudo`（例如依照[在自己的伺服器上架設 Hub](/docs/guides/host-a-hub/) 完成部署之後），請使用其他帳號執行本頁的每個 `sudo` 命令。需要執行 `leapmux daemon hub start` 或 `leapmux daemon hub restart` 時，也請改用該帳號執行 `sudo reboot`。之後，Hub 會[隨伺服器啟動](/docs/self-hosting/services/#everyday-commands)。

## 備份 Hub {#back-up-a-hub}

Hub 的備份包含兩個部分，缺少其中一個，另一個就沒有用處：

- **資料庫**存放帳號、工作空間與設定。
- **`encryption.key`** 是解密資料庫的金鑰。沒有此檔案，Hub 就無法啟動。

您可以在 Hub 執行期間建立備份。SQLite 的命令列程式可以為使用中的資料庫建立完整的副本。請先安裝該程式，例如使用 `sudo apt install sqlite3`。

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/hub/hub.db ".backup $HOME/leapmux-backup/hub.db"
cp ~/.local/share/leapmux/hub/encryption.key ~/leapmux-backup/
```

請將該目錄加密，並存放在其他機器上。任何同時擁有這兩個檔案的人，都可以讀取 Hub 加密的所有內容。

{{< callout type="warning" >}}
請勿在 Hub 執行期間使用 `cp` 複製 `hub.db`。[SQLite 可能還有變更存放在其他檔案中](https://www.sqlite.org/howtocorrupt.html)，因此副本可能會損毀。請使用上述命令，或先停止 Hub。
{{< /callout >}}

- **PostgreSQL 或 MySQL：**\ 使用資料庫的工具，例如 `pg_dump` 或 `mysqldump`，並同時複製 `encryption.key`。
- **其他資料目錄或 `encryption_key_path`：**\ 使用設定檔中的路徑。`leapmux recover db path --config <file>` 會顯示 SQLite 資料庫的路徑。
- **設定檔：**\ 如果有 `~/.config/leapmux/hub/hub.yaml`，也請一併複製。
- **`leapmux up` 與 `dev` 模式：**\ 檔案位於 `~/.local/share/leapmux/solo/hub/` 與 `~/.local/share/leapmux/dev/hub/`。

## 備份 Worker {#back-up-a-worker}

Hub 沒有您與代理程式的對話。這些對話位於每個 Worker 的 `~/.local/share/leapmux/worker/` 中：

| 檔案 | 沒有備份時 |
| --- | --- |
| `credentials.json` | 您必須[重新註冊機器](/docs/machines/outbound-worker/)，該機器會成為新的 Worker |
| `worker.db` | 對話、終端機輸出與已儲存的 SSH 主機都會遺失。如果帳號沒有其他機器，其工作空間標題與共享記憶也會遺失。 |

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/worker/worker.db ".backup $HOME/leapmux-backup/worker.db"
cp ~/.local/share/leapmux/worker/credentials.json ~/leapmux-backup/
```

請保護這兩個檔案。持有 `credentials.json` 的人可以冒用此 Worker 的身分，而 `worker.db` 並未加密。您的儲存庫與代理程式的登入資訊不在此備份中。

在 macOS 上，備份 Worker 時可以略過 `LeapMux Computer Use.app`。Worker 啟動附屬應用程式時會從 LeapMux Desktop 複製該應用程式。刪除資料目錄會移除這份副本，但會保留 [macOS 權限](/docs/workspace/computer-setup/#permissions-for-macos)。

有些 Worker 會將這些檔案存放在其他目錄：

- **`leapmux up` 與 `dev` 模式：**\ `~/.local/share/leapmux/solo/worker/` 與 `~/.local/share/leapmux/dev/worker/`
- **LeapMux 透過 SSH 連線的機器：**\ 該機器上的 `~/.local/share/leapmux/ssh-worker/hubs/<id>/`

## 還原 Hub {#restore-a-hub}

您可以在同一台伺服器或新的伺服器上還原。在新的伺服器上，請先[安裝 LeapMux 並撰寫設定檔](/docs/guides/host-a-hub/)。請勿建立管理員，也請勿啟動 Hub。

1. 在同一台伺服器上，停止 Hub，並將舊檔案移走。這也會移走屬於舊資料庫的 `hub.db-wal` 與 `hub.db-shm`：

   ```bash
   leapmux daemon hub stop
   mkdir -p ~/hub-before-restore
   mv ~/.local/share/leapmux/hub/hub.db* ~/.local/share/leapmux/hub/encryption.key ~/hub-before-restore/
   ```

2. 將同一份備份的兩個檔案複製到資料目錄：

   ```bash
   install -d -m 0700 ~/.local/share/leapmux/hub
   install -m 0600 ~/leapmux-backup/hub.db ~/leapmux-backup/encryption.key \
     ~/.local/share/leapmux/hub/
   ```

3. 啟動 Hub：

   ```bash
   leapmux daemon hub start --startup=boot
   ```

4. 登入。如果 Hub 的位址與先前相同，其 Worker 會在幾分鐘內自動重新連線。

Hub 的備份不包含工作空間標題與[共享記憶](/docs/workspace/shared-memory/)。這些內容由 Worker 保存。還原之後，各個 Worker 會透過 Hub 將彼此更新至最新狀態，您不需要執行任何操作。如果在此之前有兩台機器變更了同一個條目，則以較晚的變更為準。在備份之後建立的工作空間會消失，但其條目仍會留在共享記憶中，您可以在其中移動或刪除這些條目。

請只複製這些檔案，不要複製其他帳號的整個資料目錄。目錄 `lifecycle/` 屬於建立該目錄的帳號，其他帳號無法使用。

- **PostgreSQL 或 MySQL：**\ 使用資料庫的工具載入傾印檔，並還原 `encryption.key`。
- **在備份之後註冊的 Worker：**\ 還原後的 Hub 不認得該 Worker，並會以 `HTTP 401` 拒絕。請[移除其舊的註冊資料，然後重新註冊](/docs/troubleshooting/workers-and-network/#http-401-or-http-403)。
- **`another Hub is already running`：**\ 備份建立至今不到 30 秒。請稍候，然後重新啟動 Hub。

若要還原 Worker，請停止該 Worker，將舊的 `worker.db*` 檔案移走，將 `credentials.json` 與 `worker.db` 複製到其資料目錄，然後啟動 Worker。絕不可在兩台機器上使用相同的 `credentials.json`。同一個帳號的另一台機器會將標題與共享記憶更新至最新狀態，因此請讓至少一台其他機器保持在線上。如果沒有其他機器，則以備份的狀態為準。

## 升級 {#upgrade}

{{< callout type="warning" >}}
請先備份 Hub 與 Worker，並保留舊的程式。在 LeapMux 正式發行之前，新版本可能會變更資料庫的結構，且不會轉換現有的資料。此時，舊的程式與備份是回到舊版本的唯一方法。
{{< /callout >}}

LeapMux 不保證不同版本可以搭配運作。請先升級 Hub，再接著升級其所有 Worker，中間不要間隔太久。重新啟動 Hub 不會停止代理程式。重新啟動 Worker 則會停止該機器上的代理程式與 shell。代理程式之後會重新啟動，但因重新啟動而中斷的回合不會繼續。

請在 Hub 的伺服器上執行下列步驟，然後在每個 Worker 上執行，並以 `worker` 取代 `hub`：

1. 依照上述方式建立備份。
2. 保留舊程式的副本：

   ```bash
   cp "$(command -v leapmux)" ~/leapmux-old
   ```

3. 以與先前相同的方式安裝新版本。使用安裝指令碼與目錄 `/usr/local/bin` 時：

   ```bash
   curl -fsSL https://leapmux.dev/install.sh \
     | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
   ```

4. 重新啟動服務。LeapMux 會在啟動過程中更新其資料庫：

   ```bash
   leapmux daemon hub restart
   ```

   如果該帳號無法使用 `sudo`，請改用其他帳號執行 `sudo reboot`。

5. 對於 Hub，請檢查版本。`cli` 是這台機器上的程式，`hub` 是執行中的 Hub：

   ```bash
   leapmux version --hub https://hub.example.com
   ```

接著重新載入已開啟的瀏覽器視窗。在 **Workers** 區段中，版本與 Hub 不同的每台機器都會顯示標記。

### 程式的路徑變更時 {#when-the-program-has-a-new-path}

服務會記住程式的完整路徑。使用安裝指令碼或 Homebrew 時，此路徑維持不變，只需要重新啟動即可。如果將新版本解壓縮至其他目錄，路徑就會變更。

`start`、`restart` 與 `leapmux up` 會將已儲存的程式與您執行的程式進行比較：

- **已儲存的程式已不存在：**\ LeapMux 會告知此情況，顯示變更後的服務，並詢問您是否套用。輸入 `y`。之後，服務會執行您用於此命令的程式。登入時或開機時的啟動無法進行此變更，因此請在升級後立即執行 `restart`。
- **已儲存的程式仍然存在：**\ 服務會繼續使用該程式，因此測試版本絕不會接管您的服務。LeapMux 會顯示兩個路徑，以及用來切換的命令。

若要切換，請停止服務，並使用新的程式執行 `enable` 與 `start`。例如，新版本位於 `/opt/leapmux-new` 時：

```bash
leapmux daemon hub stop
/opt/leapmux-new/leapmux daemon hub enable
/opt/leapmux-new/leapmux daemon hub start
```

### 其他機器 {#other-machines}

- **透過 SSH 連線的機器：**\ 在 **Workers** 區段中開啟機器的選單。請參閱[您的機器（Worker）](/docs/machines/workers/)。
- **LeapMux Desktop：**\ 安裝應用程式的新版本。請參閱[安裝 LeapMux](/docs/getting-started/installation/)。

## 回到舊版本 {#go-back-to-the-old-version}

如果新版本無法運作，請還原舊的程式與備份：

1. 使用 `leapmux daemon hub stop` 停止服務。
2. 還原舊的程式：

   ```bash
   sudo install -m 0755 ~/leapmux-old /usr/local/bin/leapmux
   ```

   如果使用的帳號不是 Hub 的帳號，請指定副本的完整路徑，例如 `/home/leapmux/leapmux-old`。

3. [還原備份](#restore-a-hub)，因為資料庫經較新版本變更後，舊的程式可能無法正常使用該資料庫。您會失去備份之後的所有變更。

舊版本之後不一定能再次下載，因為只有最新的 3 個預先發行版會繼續提供下載。

## 容器 {#containers}

新版本需要新的容器。重新啟動（包括從應用程式重新啟動）仍會使用舊的映像檔。此處使用的名稱與[在容器中執行](/docs/self-hosting/containers/)中的名稱相同。

備份 Hub。Docker 可以從已停止的容器中複製檔案。如果是 Worker，請在路徑與名稱中以 `worker` 取代 `hub`：

```bash
docker stop leapmux-hub
docker cp leapmux-hub:/home/leapmux/.local/share/leapmux/hub ./hub-backup
docker start leapmux-hub
```

使用相同的磁碟區升級：

```bash
docker tag {{< container-image >}} leapmux-old
docker pull {{< container-image >}}
docker stop leapmux-hub
docker rm leapmux-hub
```

第一個命令會以 `leapmux-old` 的名稱保留舊的映像檔，讓您日後可以改回使用該映像檔。

接著使用相同的選項，再次執行 Hub 的 `docker run` 命令。使用 Compose 時，請改為執行 `docker compose pull` 與 `docker compose up -d`。對於[您自己的映像檔](/docs/self-hosting/containers/#add-a-coding-agent)，請改為執行 `docker build --pull -t my-leapmux .`，而不是 `docker pull`。

若要還原，請將兩個檔案複製到新的磁碟區，此處為 `leapmux-restored`。然後使用此磁碟區啟動 Hub：

```bash
docker run --rm --user root \
  -v leapmux-restored:/home/leapmux -v "$PWD/hub-backup:/backup:ro" \
  {{< container-image >}} sh -c '
    install -d -o 1000 -g 1000 -m 0700 /home/leapmux/.local/share/leapmux/hub
    install -o 1000 -g 1000 -m 0600 /backup/hub.db /backup/encryption.key \
      /home/leapmux/.local/share/leapmux/hub/'
```

## 從伺服器移除 LeapMux {#remove-leapmux-from-a-server}

{{< callout type="warning" >}}
步驟 4 會刪除此執行個體的帳號、工作空間、金鑰與對話。如果沒有備份，就無法復原。
{{< /callout >}}

1. 記下 `Full log:` 後面的路徑。您在步驟 4 中會用到：

   ```bash
   leapmux daemon hub status
   ```

2. 停止 LeapMux：

   ```bash
   leapmux daemon hub stop
   ```

   如果是 Worker，請在每個命令中以 `worker` 取代 `hub`。停止後，還要使用 `leapmux daemon worker deregister` 從其 Hub 移除該 Worker。

3. 移除服務：

   ```bash
   leapmux daemon hub disable
   ```

   隨電腦啟動的服務在此步驟需要 `sudo`。如果該帳號沒有此權限，請先使用其他帳號執行 `sudo usermod -aG sudo leapmux`。然後以 Hub 的帳號重新登入，因為既有的登入工作階段會維持原本的權限。

4. 刪除資料目錄與狀態目錄。預設為 `~/.local/share/leapmux/<mode>` 與 `~/.local/state/leapmux/<mode>`。如果您選擇了其他資料目錄，狀態目錄則是步驟 1 的路徑中 `logs/` 的上層目錄。
5. 如果沒有其他執行個體使用下列項目，請刪除 `~/.config/leapmux` 中的設定檔、`~/.cache/leapmux` 中的下載檔案，以及程式：`sudo rm -f /usr/local/bin/leapmux /usr/local/bin/lmx /usr/local/bin/leapmux-computer-use`。

對於容器，請執行 `docker rm -f leapmux-hub`，然後執行 `docker volume rm leapmux-hub` 以刪除資料。

## 相關頁面 {#related}

- [加密與資料](/docs/security/encryption-and-data/)：每個檔案包含的內容，以及如何變更金鑰。
- [解決服務與容器問題](/docs/troubleshooting/services-and-containers/)：LeapMux 在升級後無法啟動。
- [復原存取權](/docs/self-hosting/recover/)：沒有人能登入。
