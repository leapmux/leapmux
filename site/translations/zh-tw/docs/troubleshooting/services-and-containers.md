---
title: "解決服務與容器問題"
description: "解決 LeapMux 服務或容器無法啟動、重新開機後沒有恢復執行，或無法連線的問題。請先找到對應的訊息，再依照步驟處理。"
type: docs
weight: 5
source_blob: bcd27c3ccf72c29341fe37c16e760c29428b1f55
---

如果 LeapMux 以背景服務或在容器中執行，且無法啟動、無法停止或無法連線，請參閱本頁。如果是您電腦上的應用程式，請參閱[解決 LeapMux Desktop 問題](/docs/troubleshooting/desktop-app/)。

## 先查看原因 {#read-the-reason-first}

請在服務所在的機器上，以執行 LeapMux 的帳號執行下列命令。如果使用其他[模式](/docs/self-hosting/run-modes/)，請將 `hub` 取代為 `solo`、`worker` 或 `dev`：

```bash
leapmux daemon hub status
```

失敗後，第一行是 `Hub: Failed`，而 `Reason:` 會顯示訊息。請在下文中尋找該訊息。如果您以 `--config` 或 `--data-dir` 啟動 LeapMux，請在此加上相同的選項。如果沒有加上，命令會查看另一個執行個體。

如果是容器，請查看其記錄檔：

```bash
docker logs <container>
```

## 服務無法啟動 {#a-service-does-not-start}

### 「Startup wait expired」 {#startup-wait-expired}

LeapMux 未在 1 分鐘內就緒。LeapMux 可能仍在繼續啟動，例如正在更新大型資料庫時。

1. 重複執行 `leapmux daemon hub status`，直到顯示 `ready` 或失敗為止。
2. 如果機器一向這麼慢，下次請等待更長的時間：`leapmux daemon hub start --timeout 5m`。

### 「login startup requires an active desktop session」或「Failed to connect to bus」 {#login-startup-requires-an-active-desktop-session-or-failed-to-connect-to-bus}

您在 Linux 機器上選擇了登入時啟動，但您的帳號在該機器上沒有圖形桌面工作階段。透過 SSH 登入不算在內。請改用開機時啟動，這樣即使沒有人登入，LeapMux 也會執行：

```bash
leapmux daemon hub start --startup=boot
```

如果該帳號有桌面工作階段，則在以 `sudo` 或 `su` 開啟的 shell 中會看到「Failed to connect to bus」。請直接登入該帳號，例如使用 `ssh`，然後再次執行命令。

### 「noninteractive setup requires」或「interactive prompts are disabled」 {#noninteractive-setup-requires-or-interactive-prompts-are-disabled}

首次啟動時會詢問兩個問題。指令碼、CI 作業或程式開發代理程式無法回答這些問題。請在命令中直接提供答案：

```bash
leapmux daemon worker start --startup=boot --yes
```

在 macOS 與 Linux 上，若採用開機時啟動，還需要 `sudo`。只有在 `sudo` 不要求密碼時，指令碼才能使用此方式。請勿允許 Worker 的帳號在不輸入密碼的情況下使用 `sudo`，否則所有代理程式都可以成為 `root`。請使用 `ssh -t` 執行命令，並輸入密碼。

### 「address already in use」 {#address-already-in-use}

另一個程式正在使用連接埠 4327。該程式通常是已在執行的 LeapMux。

1. 找出該程式：
   - macOS 與 Linux：`sudo lsof -nP -iTCP:4327 -sTCP:LISTEN`
   - Windows：`netstat -ano | findstr 4327`
2. 如果是其他模式的 LeapMux，請停止您不需要的那一個，例如使用 `leapmux down`。其服務會在下次登入或電腦開機時再次啟動。若要避免這種情況，請同時執行 `leapmux daemon solo disable`。
3. 如果兩個程式都需要，請在 LeapMux 的[設定檔](/docs/self-hosting/configuration/)中指定其他連接埠。請保留連接埠前面的位址。如果沒有該位址，LeapMux 會在所有網路上接聽：

   ```yaml
   listen:
     - "127.0.0.1:4400"
   ```

4. 再次啟動 LeapMux。如果有反向代理指向該 Hub，也請變更反向代理中的連接埠。

在 Docker 中，只需要變更主機的連接埠：`-p 127.0.0.1:4400:4327`。

### 「another Hub is already running」 {#another-hub-is-already-running}

資料庫同一時間只允許一個 Hub。當機或停電後，資料庫仍會將舊的 Hub 視為執行中，最長 30 秒。

1. 等待 30 秒，然後再次啟動 Hub。
2. 如果再次出現此訊息，表示有第二個 Hub 使用相同的資料庫。請找出該 Hub，並將其停止。

### 「the data directory is in use by another instance」 {#the-data-directory-is-in-use-by-another-instance}

已有執行中的 LeapMux 使用這些檔案。在您自己的電腦上，Solo 模式的 LeapMux Desktop 與 `leapmux up` 使用相同的檔案。請先結束應用程式，再執行 `leapmux up`。如需相反情況的說明，請參閱[解決 LeapMux Desktop 問題](/docs/troubleshooting/desktop-app/)。

### 「the data directory … belongs to …」 {#the-data-directory--belongs-to-}

每個資料目錄都屬於一種模式與一個作業系統帳號。此訊息的原因是下列其中之一：

- **您使用了其他帳號，**\ 例如透過 `sudo` 使用 `root`。請以建立該目錄的帳號執行命令。
- **您使用了其他模式，**\ 例如將 `solo` 的目錄用於 `hub`。請使用 `--data-dir`，為每種模式指定各自的目錄。
- **您只移動了目錄的一部分。**\ 對於 `solo` 與 `dev`，請將 `hub/` 與 `worker/` 一起保留在其上層目錄中。

您可以[將整個目錄移至其他路徑](/docs/self-hosting/services/#move-the-data-directory)。若要以其他帳號使用這些資料，請[還原備份](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub)。

### 「The program of the service … does not exist any more」或「The service runs …, not …」 {#the-program-of-the-service--does-not-exist-any-more-or-the-service-runs--not-}

服務會記住其程式的完整路徑，而您現在執行的是另一個程式，通常是在升級之後。

- **已儲存的程式不再存在：**\ 輸入 `y`。服務之後會改用您執行此命令時所用的程式。
- **已儲存的程式仍然存在：**\ 服務會繼續使用該程式。若要切換，請停止服務，執行 LeapMux 輸出的命令，然後再次啟動服務。

請參閱[程式的路徑變更時](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path)。

### 「boot startup needs sudo」或「is not in the sudoers file」 {#boot-startup-needs-sudo-or-is-not-in-the-sudoers-file}

若採用開機時啟動，安裝與啟動服務都需要 `sudo`，但您的帳號無法使用此命令。`sudo` 本身也可能會輸出「Sorry, user … may not run sudo」。

- **沒有此權限的帳號：**\ 請管理員授予此權限。在 Debian 與 Ubuntu 上，`sudo usermod -aG sudo alice` 會將此權限授予帳號 `alice`。之後請以 `alice` 重新登入。
- **執行 Hub、且已刻意移除此權限的帳號，**\ 如[在自己的伺服器上架設 Hub](/docs/guides/host-a-hub/) 所述：請勿重新授予此權限。請改用其他帳號[將電腦重新開機](/docs/self-hosting/services/#everyday-commands)。

請勿執行 `sudo leapmux`，否則服務會以 `root` 執行。

### Windows 拒絕密碼 {#windows-refuses-the-password}

Windows 會保存您提供給服務的密碼。變更帳號的密碼後，Windows 就無法再啟動 LeapMux。請提供新密碼：

```powershell
leapmux daemon worker stop
leapmux daemon worker enable
leapmux daemon worker start
```

`enable` 會要求輸入密碼。如果 Windows 詢問是否授予您的帳號登入權限（logon right），請核准。

### 「The native definition is missing」或「differs from the saved configuration」 {#the-native-definition-is-missing-or-differs-from-the-saved-configuration}

作業系統中的服務已遭其他程式或手動操作移除或修改。請使用下列命令重新安裝服務：

```bash
leapmux daemon hub stop
leapmux daemon hub enable
leapmux daemon hub start
```

## 重新開機或當機後，LeapMux 未執行 {#leapmux-does-not-run-after-a-reboot-or-a-crash}

1. 執行 `leapmux daemon hub status`，並查看下列各行：
   - `Startup: Login` 表示 LeapMux 會等到您登入後才啟動。請使用 `leapmux daemon hub restart --startup=boot` 變更此設定。
   - `Configured: false` 表示沒有安裝服務。請執行 `leapmux daemon hub start`。
   - `Hub: Failed` 表示啟動失敗，或 LeapMux 當機。原因顯示在其下方。
2. 排除造成問題的原因，然後執行 `leapmux daemon hub start`。

當機或啟動失敗後，LeapMux [不會自行重新啟動](/docs/self-hosting/services/#after-a-crash)。

## LeapMux 正在執行，因此命令遭到拒絕 {#a-command-refuses-because-leapmux-runs}

只有在 LeapMux 已停止時，`start` 才能使用。若要重新啟動執行中的執行個體，請使用 `leapmux daemon hub restart`。`disable` 與 `leapmux daemon worker deregister` 也需要執行個體處於停止狀態，因此請先執行 `stop`。

## 「Shutdown could not be confirmed.」 {#shutdown-could-not-be-confirmed}

LeapMux 未在 3 分鐘內停止。停止作業可能仍在繼續。

1. 執行 `leapmux daemon hub status`。當顯示 `Stopped` 時，再次啟動 LeapMux。
2. 如果 LeapMux 仍在執行，請使用 `leapmux daemon hub logs` 查看記錄檔的結尾，然後再執行一次 `stop`。

## 其他電腦無法開啟 LeapMux {#another-computer-cannot-open-leapmux}

其他電腦的瀏覽器顯示「connection refused」，或一直等待而沒有得到回應。

1. 確認 `leapmux daemon <mode> status` 顯示 `Running`。
2. 檢查位址。`solo`，以及每個使用 `listen: 127.0.0.1:4327` 的 Hub，都只回應來自同一台機器的連線：
   - 如果是 `solo`，請[新增網路位址](/docs/machines/phone-and-other-devices/)。
   - 如果是代理伺服器後方的 Hub，請改為開啟代理伺服器的 HTTPS 位址。
3. 確認機器的防火牆允許該連接埠。

## 容器立即停止 {#a-container-stops-immediately}

### 「LEAPMUX_MODE must be one of: hub, worker, dev, solo」 {#leapmux_mode-must-be-one-of-hub-worker-dev-solo}

容器不知道要執行什麼。請加上 `-e LEAPMUX_MODE=hub` 或其他模式。如需完整的命令，請參閱[在容器中執行](/docs/self-hosting/containers/)。

### 「The Worker is unregistered」 {#the-worker-is-unregistered}

磁碟區（volume）中沒有此 Worker 的註冊資料。可能是您尚未註冊，或容器使用了其他磁碟區。請以相同的磁碟區[註冊 Worker](/docs/self-hosting/containers/#run-a-worker)，然後再次啟動容器。

### 「UID … cannot write …」 {#uid--cannot-write-}

容器執行時使用的帳號，不是訊息中目錄的擁有者。

- **主機上的目錄：**\ 以 `--user root`、`LEAPMUX_UID` 與 `LEAPMUX_GID` 啟動容器，並提供擁有者的 ID。請參閱[選擇容器的使用者](/docs/self-hosting/containers/#choose-the-user-of-the-container)。
- **先前由其他 UID 使用過的磁碟區：**\ 再次使用該 UID，或以新的磁碟區啟動。使用 `chown` 變更擁有者沒有幫助，因為 LeapMux 會將資料與建立該資料的 UID 綁定。

如果是主機上的空目錄，還有第三種做法：`sudo chown -R 1000:1000 <directory>`。

### 「unable to setgid to root」、「Operation not permitted」或「Read-only file system」 {#unable-to-setgid-to-root-operation-not-permitted-or-read-only-file-system}

您的平台移除了容器啟動時需要的權限。如需每種情況適用的選項，請參閱[限制容器](/docs/self-hosting/containers/#restrict-the-container)。

## 容器正在執行，但無法正常運作 {#a-container-runs-but-it-does-not-work}

### 連接埠沒有回應 {#the-port-does-not-answer}

`solo` 模式只在容器內部接聽。若要在一個容器中使用 Hub 與 Worker，請使用 `LEAPMUX_MODE=dev`。如果模式是 `hub` 或 `dev`，請使用 `docker ps` 確認已發布該連接埠，例如 `127.0.0.1:4327->4327/tcp`。此範例只回應來自同一台機器的連線。

### Launcher 顯示「No agents available」 {#the-launcher-shows-no-agents-available}

官方映像檔不包含程式開發代理程式。請[建置加入代理程式的映像檔](/docs/self-hosting/containers/#add-a-coding-agent)。

### Hub 使用 SQLite，而不是您的資料庫 {#the-hub-uses-sqlite-instead-of-my-database}

`LEAPMUX_HUB_STORAGE_TYPE` 之類的變數沒有作用。請在設定檔 `/home/leapmux/.config/leapmux/hub/hub.yaml` 中設定 `storage` 的選項：

```yaml
storage:
  type: postgres
  postgres:
    dsn: "postgres://leapmux:<password>@db:5432/leapmux?sslmode=require"
```

### `docker exec` 無法連線至 LeapMux {#docker-exec-cannot-reach-leapmux}

如果容器以 `LEAPMUX_UID` 切換使用者，`docker exec` 會以 `root` 執行，並遭 LeapMux 拒絕。請指定帳號：

```bash
docker exec --user leapmux <container> leapmux daemon worker status
```

### 新容器中的帳號與 workspace 消失 {#the-accounts-and-workspaces-are-gone-in-the-new-container}

新容器使用了其他磁碟區，或沒有使用磁碟區。`docker inspect <container>` 會在 `Mounts` 下方顯示磁碟區。請將舊的磁碟區掛載於 `/home/leapmux`，然後再次啟動容器。

## 相關頁面 {#related}

- [以服務方式執行](/docs/self-hosting/services/)：啟動、設定與記錄檔。
- [解決機器與網路問題](/docs/troubleshooting/workers-and-network/)：機器離線，或代理伺服器造成問題。
- [解決登入與資料問題](/docs/troubleshooting/auth-and-data/)：還原後 Hub 無法啟動，或沒有人能夠登入。
