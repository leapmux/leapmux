---
title: "以服務方式執行"
description: "在 macOS、Linux 或 Windows 上於背景執行 LeapMux：設定登入時或開機時啟動、查看狀態與記錄檔、變更設定，以及移動資料。"
type: docs
weight: 3
source_blob: 2b4cc366d328ac6bdc740b5f65fffc40d9007e1c
---

`leapmux daemon <mode> start` 會將 LeapMux 安裝為作業系統的背景服務，並啟動該服務。之後您可以關閉終端機，LeapMux 會繼續執行。本頁說明如何啟動、檢查、變更與移動這種服務。

`solo`、`hub`、`worker` 與 `dev` 這 4 種[模式](/docs/self-hosting/run-modes/)的命令都相同。範例使用 `hub`。對於 `solo`，`leapmux up` 與 `leapmux down` 是 `start` 與 `stop` 的簡寫。請勿在容器中使用這些命令。請參閱[在容器中執行](/docs/self-hosting/containers/)。

## 啟動 LeapMux {#start-leapmux}

{{< callout type="warning" >}}
請勿在 `leapmux` 前面加上 `sudo`，也請勿以 `root` 進行操作。服務會以啟動該服務的帳號執行。如果以 `root` 執行，每個代理程式與每個終端機都會擁有機器上的所有權限。LeapMux 會在需要的步驟中自行呼叫 `sudo`。
{{< /callout >}}

{{< callout type="warning" >}}
您核准「開機時啟動」後，Windows 會授予所選帳號「以服務方式登入」（**Log on as a service**）的權限。即使您移除服務，該帳號仍會保有此權限。

如果您為他人核准「開機時啟動」，Windows 在設定期間會以完整的系統管理員權限執行對方的 LeapMux 副本。只有在您信任對方及其 LeapMux 副本時，才能核准該要求。
{{< /callout >}}

1. 以擁有程式碼或 Hub 的帳號登入。
2. 如果是 Worker，請先[註冊](/docs/machines/outbound-worker/)。
3. 啟動該模式：

   ```bash
   leapmux daemon hub start
   ```

4. 選擇 LeapMux 的啟動時機。下一個區段會比較這兩種選擇。按 `Enter` 選擇第一種，或輸入 `2`：

   ```text
   When should LeapMux start automatically?

     1. When you log in
        Runs as your account.
        Stops after your last applicable login session ends.

     2. When the computer starts
        Runs as your account even while you are logged out.

   Choose [1]:
   ```

   在沒有桌面環境的 Linux 伺服器上，`Enter` 會選擇 `2`，因為第一種選擇在這類伺服器上無法運作。

5. LeapMux 會顯示即將安裝的服務，包括帳號、程式、設定檔與資料目錄。輸入 `y` 即可安裝。只按 `Enter` 不會變更任何項目。

此命令會等待 LeapMux 就緒，然後顯示 `Hub started.`、要開啟的位址，以及用於此執行個體的命令。

Worker 在連線到 Hub 之前就已就緒。`leapmux daemon worker status` 會以單獨一行顯示連線狀態。

## 選擇登入時或開機時啟動 {#choose-login-or-boot-startup}

| | 登入時啟動 | 開機時啟動 |
| --- | --- | --- |
| 適用對象 | 您自己的電腦 | 伺服器，或在沒有人登入時仍要運作的電腦 |
| 啟動時機 | 您登入時 | 電腦啟動時 |
| 停止時機 | 您的最後一個登入工作階段結束時 | 電腦關機時 |
| 在 macOS 與 Linux 上使用 `sudo` | 一律不需要 | `start`、`restart`、`enable` 與 `disable` 需要 |
| 在 Linux 上 | 需要圖形桌面環境。透過 SSH 登入不算在內。 | 適用於所有使用 systemd 的機器 |

若要略過此問題，請在命令中直接提供答案：

```bash
leapmux daemon hub start --startup=boot
```

採用「登入時啟動」時，即使您鎖定螢幕或中斷遠端桌面連線，LeapMux 仍會繼續執行。

在 Windows 上，選擇登入時啟動後，LeapMux 會在您登入的工作階段中執行，並在您登出該工作階段時停止。登入時啟動不需要密碼，也不需要系統管理員核准。開機時啟動需要您的 Windows 帳號密碼與系統管理員核准。LeapMux 會將密碼交給 Windows，不會自行儲存。

### 服務所需的權限 {#permissions-for-a-service}

在 Mac 上，請只選擇 1 個程式在登入時啟動 Solo 模式。如果 macOS 在重新開啟 LeapMux Desktop 的同時也啟動服務，兩者中只有一個能使用同一個資料目錄。

在 macOS 上，對 `worker`、`solo` 與 `dev` 執行 `enable` 或 `start` 時，您可以[授予「完全取用磁碟」（Full Disk Access）權限，並選擇是否啟用 Computer Use](/docs/getting-started/operating-system-permissions/#macos)。在您登入前，macOS 無法顯示提示。如果代理程式需要存取受保護的檔案，請先授予 **LeapMux Service**「完全取用磁碟」權限，再選擇「開機時啟動」。獨立執行檔（例如 LeapMux 透過 SSH 複製的 Worker）在更新後若路徑改變，可能會失去存取權限。

若要略過某項權限，請在命令等待您回應時按 `Enter`。服務仍會以現有的權限運作。使用 `--yes`、透過 SSH 執行或沒有終端機時，設定權限的過程不會開啟視窗。執行 `leapmux daemon worker status` 即可查看缺少的權限。請將 `worker` 換成您使用的模式。

如果您拒絕啟用 Computer Use，LeapMux 就不會再次詢問。若要啟用，請[在本機執行命令](/docs/workspace/computer-setup/#turn-computer-use-on)。在 Windows 上，若要使用 Computer Use，請選擇登入時啟動。在開機時啟動的服務無法控制您的桌面。請參閱 [Windows 權限](/docs/getting-started/operating-system-permissions/#windows)。

## 常用命令 {#everyday-commands}

| 命令 | 作用 |
| --- | --- |
| `leapmux daemon hub status` | 顯示 LeapMux 是否正在執行、位址，以及上次失敗的原因 |
| `leapmux daemon hub logs -f` | 顯示記錄檔，並持續顯示新內容 |
| `leapmux daemon hub restart` | 停止 LeapMux，然後重新啟動 |
| `leapmux daemon hub stop` | 停止 LeapMux，直到下次登入或開機 |
| `leapmux daemon hub start` | 立即再次啟動 LeapMux，並使用相同的設定 |
| `leapmux daemon hub enable` | 安裝或修復服務，但不啟動 |
| `leapmux daemon hub disable` | 移除服務，並清除已儲存的旗標。請先停止 LeapMux。 |

對於 `solo`、`worker` 與 `dev`，停止或重新啟動會結束該機器上的所有代理程式、shell 與命令。LeapMux 下次啟動時，代理程式會重新啟動，但中斷的回合不會繼續。停止 `hub` 不會結束任何代理程式，因為代理程式在 Worker 上執行。如需詳細資訊，請參閱[哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)。

請使用這些命令，而不要使用 `systemctl`、`launchctl` 或 Windows 的服務工具。這些命令會等到 LeapMux 就緒或資料儲存完成後才結束。如需所有旗標的清單，請參閱 [`leapmux daemon` 的參考資料](/docs/reference/commands/daemon/)。

如果採用開機時啟動，無法使用 `sudo` 的帳號仍可以執行 `status`、`logs` 與 `stop`。若要執行相當於 `start` 與 `restart` 的操作，請以其他帳號重新啟動電腦，例如使用 `sudo reboot`。

## 查看狀態與記錄檔 {#check-status-and-logs}

```bash
leapmux daemon hub status
```

第一行會顯示狀態，例如 `Hub: Running` 或 `Hub: Failed`。`Full log:` 會顯示本次啟動的記錄檔。指令碼可以使用 `status --json` 與[結束代碼](/docs/reference/cli-reference/)：LeapMux 執行中時為 `0`，已停止時為 `8`，失敗時為 `1`。

```bash
leapmux daemon hub logs -n 200
```

`logs` 會顯示本次啟動的最後幾行，預設為 100 行。LeapMux 未執行時，則會顯示上次啟動的最後幾行。較舊的記錄檔位於 `~/.local/state/leapmux/<mode>/logs/`，每次啟動各有一個。LeapMux 會保留本次啟動與前 10 次啟動的記錄檔。每次啟動最多保留 12 MiB，因此連續執行數個月的 Hub 會失去最舊的內容。

## 當機之後 {#after-a-crash}

當服務當機或啟動失敗時，LeapMux 不會重新啟動該服務。服務會保持停止狀態，直到下次登入或開機，或由您啟動為止。例如，如果機器開機時 PostgreSQL 伺服器尚未就緒，Hub 就會保持停止狀態。

- 對於供其他人使用的 Hub，請使用監控工具檢查 [`/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints)，並在檢查失敗時手動啟動 Hub。
- 停電或當機後，資料庫仍可能將舊的 Hub 視為執行中，最長 30 秒。在這段時間內啟動會失敗，並顯示 `another Hub is already running`。機器在 30 秒內重新開機時，也會發生這種情況。請稍候，然後執行 `leapmux daemon hub start`。

如果您需要自動重新啟動，請使用具有重新啟動原則的[容器](/docs/self-hosting/containers/)，或您自己的監督程式（supervisor）。`leapmux daemon hub run` 可用於此目的，會在前景執行 LeapMux，而不使用服務。

## 變更服務的設定 {#change-the-settings-of-a-service}

將選項寫入[設定檔](/docs/self-hosting/configuration/)，然後重新啟動：

```bash
leapmux daemon hub restart
```

服務也有自己的設定。LeapMux 會在第一次啟動時儲存這些設定：

| 已儲存的設定 | 變更方式 |
| --- | --- |
| 您傳給 `start` 或 `restart` 的旗標，例如 `--listen` | 再次傳入該旗標：`leapmux daemon hub restart --listen 127.0.0.1:4400`。其他旗標會保留。 |
| 登入時或開機時啟動 | `leapmux daemon hub restart --startup=boot` |
| `leapmux` 程式的路徑 | 使用位於另一個路徑的程式執行 `stop`、`enable` 與 `start`。升級後，[通常只需要重新啟動](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path)。 |
| 您 shell 的 `PATH` | 執行 `stop`、`disable` 與 `start`。這也會清除旗標。 |

- 已儲存的旗標優先於設定檔，下次開機時也一樣。建議使用設定檔，這樣所有選項都集中在同一處。
- `--listen` 的每個新值都會取代整份已儲存的清單。
- LeapMux 會顯示服務的每項變更，並在套用前詢問您。

## 為服務提供環境變數 {#give-the-service-environment-variables}

除了 `PATH` 以及您已設定的 `XDG_STATE_HOME` 與 `XDG_DATA_HOME` 以外，服務看不到您 shell 中的任何變數。在下列兩種情況下，您不需要其他變數：

- **代理程式的 API 金鑰：**\ Worker 會透過您的登入 shell 啟動代理程式。因此，代理程式看得到 shell 設定檔（例如 `~/.zshrc` 或 `~/.bashrc`）中的變數。
- **LeapMux 的選項：**\ 請使用設定檔，而不要使用 `LEAPMUX_` 變數。

對於其他變數，例如網路代理伺服器，請建立 YAML 檔案，其中每個變數名稱各對應一個字串值：

```yaml
# /home/alice/.config/leapmux/worker/environment.yaml
HTTPS_PROXY: "http://proxy.example.com:3128"
```

您只需要指定一次檔案的絕對路徑，LeapMux 會儲存該路徑：

```bash
leapmux daemon worker restart --environment-file /home/alice/.config/leapmux/worker/environment.yaml
```

LeapMux 會在每次啟動時讀取此檔案，因此之後變更檔案時只需要重新啟動。如果檔案包含機密資訊，請只允許您的帳號讀取。

- 不含路徑的 `--environment-file=` 會從服務中移除該檔案。
- 如果您之後在檔案中加入 `PATH`，請再次傳入該旗標。否則仍會使用已儲存的 `PATH`。
- 此檔案無法變更帳號。檔案中不得包含 `HOME`、`USER`、`LOGNAME`、`UID`、`EUID` 或 `SUDO_USER`，也不得包含對應的 Windows 變數 `USERNAME`、`USERPROFILE`、`HOMEDRIVE` 與 `HOMEPATH`。

## 在指令碼中使用這些命令 {#use-the-commands-in-a-script}

指令碼無法回答 `start` 的問題，因此請以旗標提供答案：

```bash
leapmux daemon worker start --startup=boot --yes
```

- `--yes` 表示同意安裝服務，但無法提供 `sudo` 或 Windows 開機時啟動所需的密碼。密碼必須手動輸入，例如透過 `ssh -t`。
- `--timeout` 會變更命令的等待時間，預設值為：`start` 1 分鐘、`stop` 3 分鐘、`restart` 4 分鐘，以及 `status` 3 秒。超過此時間後，LeapMux 仍可能繼續啟動或停止。再次嘗試之前，請先執行 `status`。
- 如果 LeapMux 的停止過程超過 3 分鐘，作業系統會強制結束 LeapMux。

## 移動資料目錄 {#move-the-data-directory}

您可以將執行個體移至同一台機器上的其他路徑，例如更大的磁碟。若要移至其他機器，請改為[還原備份](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub)。

1. 停止並移除服務：

   ```bash
   leapmux daemon hub stop
   leapmux daemon hub disable
   ```

2. 移動目錄。新的上層目錄必須由您的帳號擁有。請勿複製資料，因為 Worker 的兩份副本會使用相同的身分。對於 `solo` 與 `dev`，請移動包含 `hub/` 與 `worker/` 的整個目錄。

   ```bash
   sudo install -d -m 0700 -o "$USER" /srv/leapmux
   mv ~/.local/share/leapmux/hub /srv/leapmux/hub
   ```

3. 將新路徑寫入設定檔，此處為 `~/.config/leapmux/hub/hub.yaml`：

   ```yaml
   data_dir: /srv/leapmux/hub
   ```

4. 啟動服務。命令會再次詢問相同的問題，因為已儲存的設定屬於舊路徑：

   ```bash
   leapmux daemon hub start
   ```

記錄檔不會移動。對於 Worker，已儲存的其他 Worker 的金鑰也不會移動，因此該 Worker 會信任其他每個 Worker 下次出示的金鑰。若要保留舊的金鑰，請在移動前後，分別記下 `Full log:` 一行中 `logs/` 的上層目錄。停止 Worker，將檔案 `cross-worker-pins.json` 從舊目錄複製到新目錄，然後重新啟動 Worker。

## 執行多個執行個體 {#run-several-instances}

資料目錄用來識別執行個體。若要在一台機器上執行兩個 Hub，請為每個 Hub 提供各自的設定檔，並設定各自的 `data_dir` 與 `listen`。然後在每個命令中傳入相同的 `--config`：

```bash
leapmux daemon hub start --config ~/.config/leapmux/hub/test.yaml
leapmux daemon hub status --config ~/.config/leapmux/hub/test.yaml
```

## 服務的名稱 {#names-of-the-services}

只有在作業系統的工具中尋找服務時，才需要這些名稱。`<id>` 有 16 個字元，`start` 會在 `Definition:` 後面顯示完整名稱。

| 系統 | 登入時啟動 | 開機時啟動 |
| --- | --- | --- |
| macOS（launchd） | `~/Library/LaunchAgents/` 中的 `com.leapmux.<mode>.<id>` | `/Library/LaunchDaemons/` 中的相同名稱 |
| Linux（systemd） | `~/.config/systemd/user/` 中的 `leapmux-<mode>-<id>.service` | `/etc/systemd/system/` 中的相同名稱 |
| Windows | 排定的工作 `leapmux-<mode>-<id>` | Windows 服務 `leapmux-<mode>-<id>` |

## 如果發生問題 {#if-something-goes-wrong}

請先執行 `leapmux daemon <mode> status`，此命令會顯示上次失敗的原因。如需訊息的說明，請參閱[解決服務與容器問題](/docs/troubleshooting/services-and-containers/)。

## 相關頁面 {#related}

- [升級、備份與移除](/docs/self-hosting/upgrade-backup-remove/)：安裝新版本、備份資料，或移除 LeapMux。
- [您的機器（Worker）](/docs/machines/workers/)：從應用程式停止或重新啟動 Worker。
