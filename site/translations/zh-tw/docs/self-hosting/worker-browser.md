---
title: "Worker 上的瀏覽器支援"
description: "為瀏覽器分頁準備機器：Worker 執行哪個瀏覽器、各平台與容器需要什麼、頁面可以存取哪些項目，以及您可以設定的限制。"
type: docs
weight: 8
source_blob: 360ed08422231d592e1cd8270ea38cab47bfef9c
---

[瀏覽器分頁](/docs/workspace/browser/)需要 Worker 上有瀏覽器。當有人開啟第一個瀏覽器分頁時，Worker 會下載瀏覽器，因此在 macOS 與 Windows（x64）上，您不需要進行任何準備。在 Linux 上，瀏覽器還需要系統程式庫，而容器則需要含有瀏覽器的映像檔。本頁說明如何準備這類機器、頁面可以存取哪些項目，以及如何設定限制。

## 執行哪個瀏覽器 {#which-browser-runs}

Worker 會執行下列其中一個瀏覽器：

1. 您使用 `--browser-executable <path>` 設定的瀏覽器。
2. 若未設定，則為某個固定版本的 Chrome for Testing。Worker 會下載該瀏覽器（約 200 MB），以已知的 SHA-256 檢查碼進行驗證，並存放在 `~/.cache/leapmux/browser/chrome/`。在 Windows 上，目錄為 `%LOCALAPPDATA%\leapmux\cache\browser\chrome`。

Worker 絕不會自動選用機器上已安裝的 Chrome、Chromium 或 Edge。Chrome for Testing 是獨立的應用程式，您的組織為 Chrome 設定的原則不適用於 Chrome for Testing。

## 準備機器 {#prepare-the-machine}

| 平台 | 準備工作 |
| --- | --- |
| macOS，以及 x64 上的 Windows | 無須處理 |
| Debian 與 Ubuntu（x64 或 arm64） | 依照下列步驟進行 |
| 其他使用 glibc 的 Linux，例如 Fedora | 安裝該發行版 Chromium 套件的相依套件 |
| Alpine Linux | 執行 `apk add chromium`，然後設定 `--browser-executable /usr/bin/chromium` |
| 容器 | 使用 `-browser` 映像檔，請參閱[容器](#containers) |
| 其他任何平台 | 安裝 Chromium 或 Chrome，然後設定 `--browser-executable <path>` |

在 Debian 與 Ubuntu 上，請以執行 Worker 的帳號在 Worker 的機器上開啟終端機。執行下列命令，下載 Chrome for Testing、安裝缺少的程式庫、設定沙盒，並檢查瀏覽器能否啟動。

```sh
leapmux daemon worker browser setup
```

當瀏覽器分頁顯示設定命令時，按一下 **Run in Terminal** 即可在該 Worker 上執行該命令，或按一下 **Copy** 後自行執行。終端機會在分頁旁的浮動視窗中開啟，命令完成後，分頁會自動重新檢查。在手機上，終端機則會在同一個 tile 中開啟，並於您返回分頁時重新檢查。

回答 **Yes** 之前，請先檢閱對系統的變更。如果您拒絕核准，或未在終端機中執行，設定程式會輸出命令，供您自行執行。再次執行設定命令即可檢查結果。檢查成功時會顯示瀏覽器版本。

如果您使用了 `browser install --dir <path>`，請將同一個目錄傳給 `browser setup --dir`。將設定程式輸出的執行檔路徑傳給 `--browser-executable`。如果未加上 `--dir`，設定程式會檢查您明確指定的瀏覽器，不會取代該瀏覽器。

### Ubuntu 23.10 與更新版本上的沙盒 {#the-sandbox-on-ubuntu-2310-and-later}

Ubuntu 可能會限制 Chrome 沙盒所需的使用者命名空間。在有此限制的系統上，LeapMux Desktop 的 `.deb` 套件會安裝預設的 AppArmor profile。如果採用其他安裝方式或使用自訂快取目錄，請在 Worker 的機器上執行 `leapmux daemon worker browser setup`。

此 profile 允許 Chrome for Testing 建立使用者命名空間。LeapMux 瀏覽器目錄中，路徑符合該 profile 規則的其他程式也都有此權限。若要查看移除命令，並了解移除 `.deb` 套件的影響，請參閱 [Ubuntu 上的瀏覽器分頁](/docs/getting-started/operating-system-permissions/#browser-tabs-on-ubuntu)。

### 執行瀏覽器的其他方式 {#other-ways-to-run-the-browser}

**請優先使用已安裝的 Google Chrome 或 Chromium。**\ 這樣就能保持沙盒啟用。LeapMux 使用特定版本的 Chrome for Testing 進行測試，您安裝的版本可能不同。LeapMux 需要 Chrome 或 Chromium，因此無法使用 Firefox。我們尚未測試 Chromium 的 snap 套件。

1. 在 Worker 的機器上找到執行檔。在 Ubuntu 24.04 與 26.04 上，建議使用 Google Chrome 套件安裝的瀏覽器。Google Chrome 的沙盒不需要 LeapMux 的 AppArmor profile 就能運作。
2. 將執行檔路徑加入下表中對應的設定檔，例如 `browser_executable: /opt/google/chrome/chrome`。
3. 依照下表的說明重新啟動，再重新開啟瀏覽器分頁。

**不使用沙盒**

{{< callout type="warning" >}}
沒有沙盒時，有害的頁面可以利用瀏覽器的漏洞，以 Worker 的帳號執行命令，進而讀取該帳號的程式碼與認證資訊。只有在容器中或沙盒無法執行的環境中，才可停用沙盒。
{{< /callout >}}

將 `browser_no_sandbox: true` 加入您所用部署方式對應的設定檔。如果使用容器，請改用環境變數。

| 部署方式 | 設定檔或環境變數 | 重新啟動方式 |
| --- | --- | --- |
| Worker 服務 | `~/.config/leapmux/worker/worker.yaml` | 執行 `leapmux daemon worker restart`。 |
| 使用 `leapmux up` 啟動的 Solo 服務 | `~/.config/leapmux/solo/solo.yaml` | 執行 `leapmux daemon solo restart`。 |
| 以 Solo 模式執行的 LeapMux Desktop | `~/.config/leapmux/solo/solo.yaml` | 從系統匣或選單列圖示的選單中選擇 **Quit LeapMux**，再重新開啟 LeapMux Desktop。如果只關閉視窗，Worker 可能會繼續執行。 |
| 容器 | Worker 使用 `LEAPMUX_WORKER_BROWSER_NO_SANDBOX=true`，Solo 模式使用 `LEAPMUX_HUB_BROWSER_NO_SANDBOX=true` | 使用新的環境變數重新建立容器。 |

在 Windows 上，請將 `~/.config` 換成 `%APPDATA%`。如需自訂路徑的說明，請參閱[設定](/docs/self-hosting/configuration/)。

如果使用服務，您可以直接執行 `leapmux daemon worker restart --browser-no-sandbox` 或 `leapmux daemon solo restart --browser-no-sandbox`，不必修改設定檔。服務會儲存此旗標，且旗標的優先順序高於設定檔。若要重新啟用沙盒，請在重新啟動時加上 `--browser-no-sandbox=false`。

在 Distributed 模式下，LeapMux Desktop 的本機 Worker 不提供這 2 項設定。在 Ubuntu 上，請在這台機器上執行 `leapmux daemon worker browser setup`，再返回瀏覽器分頁。

### 容器 {#containers}

請使用標籤以 `-browser` 結尾的 LeapMux 映像檔。該映像檔包含瀏覽器、所需的程式庫，以及中文、日文、韓文與表情符號的字型。預設的容器無法執行瀏覽器的沙盒，因此該映像檔會停用沙盒。有害的頁面因此可以存取容器中的所有內容。請參閱[在容器中執行](/docs/self-hosting/containers/)。

在您自己的映像檔中，請安裝瀏覽器，並使用 `--browser-no-sandbox` 執行 Worker。

## 設定選項 {#set-an-option}

請將每個選項設定為 `leapmux daemon worker start` 的旗標、設定檔中的設定鍵，或環境變數。然後重新啟動 Worker。Solo 模式內建的 Worker 會從 `solo.yaml` 讀取相同的設定鍵。如需所有形式與預設值的清單，請參閱[設定選項參考資料](/docs/self-hosting/configuration-reference/)。

| 目的 | 選項 |
| --- | --- |
| 在此 Worker 上停用瀏覽器分頁功能 | `--browser-enabled=false` |
| 禁止下載瀏覽器 | `--browser-download=false` |
| 執行其他瀏覽器 | `--browser-executable <path>` |
| 讓未使用的瀏覽器繼續執行超過 15 分鐘 | `--browser-idle-timeout 4h` |
| 允許多於或少於 16 個瀏覽器分頁 | `--browser-max-sessions 32` |
| 在這台 Mac 上一律不提供瀏覽器視窗 | `--browser-window off` |

在 Distributed 模式下，LeapMux Desktop 在您電腦上執行的 Worker 使用預設值，且沒有瀏覽器的選項。

## 頁面可以存取的項目 {#what-a-page-can-reach}

頁面可以存取其 Worker 所能存取的項目，因為每個連線都從 Worker 發起：

- **允許：**\ Worker 的 `localhost`、Worker 的私人網路，以及網際網路。
- **拒絕：**\ 連結本機（link-local）位址（包括雲端提供者的中繼資料位址 `169.254.169.254`）、這些中繼資料服務的名稱，以及多點傳送位址。

因此，頁面可以開啟不需要登入的內部服務。選擇 Worker 所在的網路時，請確定您允許代理程式及其頁面使用在該網路中可存取的所有項目。

每個瀏覽器分頁還適用另外 3 項規則：

- **名稱所對應的位址類型不得改變。**\ 如果公開名稱後來改為指向 `localhost` 或私人網路，Worker 會拒絕連線。這可以阻止稱為 DNS rebinding 的攻擊。
- **不使用 UDP：**\ 瀏覽器不會使用 QUIC，也不會使用 WebRTC 的 UDP 連線。
- **不會自行產生流量：**\ Worker 會停用 Chrome for Testing 自行向 Google 傳送的請求。

### 在 HTTP 代理伺服器後方 {#behind-an-http-proxy}

瀏覽器會使用 Worker 的 `HTTPS_PROXY` 或 `HTTP_PROXY` 變數中的代理伺服器。除了 `localhost` 與 Worker 自身的位址以外，瀏覽器對所有主機都會使用該代理伺服器。若要直接存取私人網路中的主機，請將這些主機列在 `NO_PROXY` 中。

負責查詢各名稱位址的是代理伺服器，而不是 Worker。Worker 無法檢查這些位址，因此請設定代理伺服器，拒絕頁面不得存取的主機。

### 其他 Worker 的網路 {#the-network-of-another-worker}

使用者可以在一個 Worker 上執行瀏覽器，並讓瀏覽器的連線經由同一位使用者的另一個 Worker 送出。此時，由另一個 Worker 套用本區段的規則。另一個 Worker 不需要瀏覽器，而在該 Worker 上設定 `--browser-enabled=false` 也不會阻止這種用法。若要阻止，請在該 Worker 上[停用來自您其他 Worker 的存取](/docs/self-hosting/managing-workers/#refuse-your-other-workers)。

## 瀏覽器使用的資源 {#what-a-browser-uses}

一個 Worker 的所有臨時瀏覽器分頁共用一個瀏覽器。每個使用中的持久性 profile 都會執行各自隔離的 Chromium 處理程序，並在 Worker 的資料目錄下使用專屬的 `--user-data-dir`。瀏覽器處理程序會在有人開啟分頁時啟動，並在連續 15 分鐘沒有使用中的分頁後停止。概略而言，16 個分頁大約使用 1.3 GB 的記憶體。

- **分頁數量：**\ Worker 允許 16 個瀏覽器分頁。Worker 啟動後，分頁從第一次使用時開始計入，直到分頁關閉為止，即使其瀏覽器已停止也一樣。
- **持久性 profile：**\ profile 目錄位於 Worker 的資料目錄下，在瀏覽器因閒置而停止、當機或 Worker 重新啟動後仍會保留。只有在您刪除 profile 時，LeapMux 才會刪除該 profile 目錄。使用持久性 profile 的分頁會保留與臨時分頁完全相同的網路、上傳、導覽與輪流控制保護機制。
- **錄影：**\ 一個 Worker 的所有錄影最多使用 500 MB。您無法變更此限制。
- **分頁的檔案：**\ 分頁的下載檔案與錄影會保留在 Worker 的資料目錄中，直到分頁關閉為止，重新啟動後也一樣。

當機之後，只有在有人使用分頁時，瀏覽器才會重新啟動。

## Mac 上的瀏覽器視窗 {#the-browser-window-on-a-mac}

在 macOS 上，使用者可以在機器螢幕上的視窗中顯示頁面。`--browser-window` 設定有 3 個值：

- `auto` 是預設值，會為 LeapMux Desktop 以及 Solo 與 dev 模式提供視窗，但不會為獨立 Worker 提供。
- `on` 會為每個 Worker 提供視窗。
- `off` 一律不提供視窗。

在 Linux 與 Windows 上，無論使用哪個值，瀏覽器都沒有視窗。在沒有使用者登入桌面的 Mac 上（例如您只能透過 SSH 存取的 Mac），瀏覽器會在沒有視窗的情況下執行。

## 如果發生問題 {#if-something-goes-wrong}

瀏覽器分頁會顯示 **This Worker cannot run a browser** 以及原因。最常見的原因如下：

- **「Chrome for Testing needs libraries that this system lacks」：**\ 執行分頁中的命令，或依照[準備機器](#prepare-the-machine)中的步驟操作。
- **提及 AppArmor 與 `kernel.apparmor_restrict_unprivileged_userns=1` 的文字：**\ 請參閱 [Ubuntu 23.10 與更新版本上的沙盒](#the-sandbox-on-ubuntu-2310-and-later)。
- **「The browser refuses to run as root with its sandbox」：**\ 以 `root` 以外的使用者執行 Worker。
- **「No browser is installed」：**\ 執行 `leapmux daemon worker browser install`，或設定 `--browser-executable`。
- **New Browser 按鈕已停用：**\ 將滑鼠指標移至該按鈕上，即可查看原因。只有在沒有任何線上的 Worker 可以執行瀏覽器時，LeapMux 才會停用該按鈕。

您返回瀏覽器分頁時，LeapMux 會自動重新檢查。如果您一直停留在該分頁，請按一下 **Check Again**。

## 相關頁面 {#related}

- [瀏覽器分頁](/docs/workspace/browser/)：使用者如何使用瀏覽器分頁。
- [讓代理程式使用瀏覽器](/docs/cli/agent-browser/)：代理程式可以讀取哪些內容，以及執行哪些操作。
- [信任模型](/docs/security/trust-model/)：機器上的代理程式可以存取哪些項目。
