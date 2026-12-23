---
title: "解決 LeapMux Desktop 問題"
description: "解決 LeapMux Desktop 的下列問題：Connect 一直停用、啟動畫面顯示錯誤、代理程式隨視窗關閉而停止，或缺少 leapmux 命令。"
type: docs
weight: 1
source_blob: 4e3e5fc670d8ecc6278343ab4fced998ed59a90e
---

如果 LeapMux Desktop 無法啟動、無法連線，或會停止您的代理程式，請參閱本頁。請在發生問題的電腦上進行所有檢查。

**啟動畫面**是 LeapMux Desktop 的第一個畫面，其中有 **Solo** 與 **Distributed** 卡片。

## 啟動畫面要求「完全取用磁碟」（Full Disk Access）權限（macOS） {#the-start-screen-asks-for-full-disk-access-macos}

啟動畫面顯示 **Full Disk Access required** 卡片，且無法按一下 **Connect**。

在 Solo 模式中，LeapMux Desktop 會在這台 Mac 上執行您的代理程式，並顯示您家目錄中的資料夾。在您將存取權授予 LeapMux Desktop 之前，macOS 會封鎖其中的部分資料夾。

1. 在卡片上，按一下 **Open System Settings**。「完全取用磁碟」頁面隨即開啟。
2. 在清單中啟用 **LeapMux Desktop**。
3. 返回 LeapMux Desktop。應用程式會在片刻後自動重新啟動，**Connect** 也會變為可用。

使用 **Distributed** 時不需要此權限，因為此時代理程式是在其他機器上執行。例外情況是 **Run local Worker on this device** 設定，此設定也會在這台 Mac 上執行代理程式。如果缺少此權限，**Preferences → Desktop** 會顯示警告與 **Open Settings** 按鈕。授予權限後，請結束 LeapMux Desktop，然後重新開啟。

## 啟動畫面顯示「the data directory is in use by another instance」 {#the-start-screen-says-the-data-directory-is-in-use-by-another-instance}

LeapMux 已在這台電腦上執行，通常是因為您已使用 `leapmux up` 啟動。Solo 模式的 LeapMux Desktop 與 `leapmux up` 使用相同的資料，因此兩者無法同時執行。

若要查看執行中的執行個體，請在終端機中輸入下列命令：

```sh
leapmux daemon solo status
```

接著選擇下列其中一種做法：

- **保留執行中的執行個體。**\ 在啟動畫面上選取 **Distributed**，輸入 `http://127.0.0.1:4327`，按一下 **Connect**，然後登入。您也可以在網頁瀏覽器中開啟此位址。您會看到相同的工作空間。
- **使用 LeapMux Desktop。**\ 這會停止執行中執行個體的代理程式與終端機。請執行下列兩個命令，然後再次按一下 **Connect**：

  ```sh
  leapmux down
  leapmux daemon solo disable
  ```

  第二個命令會移除背景服務。如果沒有執行此命令，服務會在您登入或電腦開機時再次啟動，您也會再次看到此錯誤。

如果 `leapmux daemon solo status` 沒有顯示執行中的執行個體，或您從未安裝 `leapmux` 命令，表示先前 LeapMux Desktop 的某個部分仍在執行。請將電腦重新開機。

## 啟動畫面顯示「cannot reach Hub」 {#the-start-screen-says-cannot-reach-hub}

在您為 **Distributed** 輸入的位址，LeapMux Desktop 找不到 Hub。

1. 在這台電腦的網頁瀏覽器中開啟相同的位址。
2. 如果瀏覽器沒有顯示 LeapMux 頁面，表示 Hub 未執行，或無法從您的網路連線至 Hub。請檢查您的 VPN，並詢問負責執行該 Hub 的人員。
3. 如果瀏覽器顯示該頁面，請比較兩個位址。如果您省略位址開頭的部分，LeapMux Desktop 會使用 `https://`。如果 Hub 沒有 HTTPS，請輸入完整的位址，例如 `http://192.168.1.20:4327`。

## 應用程式以錯誤的模式開啟，或連線至錯誤的 Hub {#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub}

LeapMux Desktop 啟動時，會使用您上次的選擇進行連線。若要重新選擇，請按一下 **Menu** 按鈕（☰），然後按一下 **Switch Mode…**。如果您看到 Hub 的登入頁面，請按一下該頁面底部的 **Switch Mode…**。啟動畫面隨即出現。

切換模式會停止 LeapMux Desktop 在這台電腦上執行的代理程式與終端機。如果其中有任何一個仍在工作，LeapMux 會先詢問您。

## 關閉視窗後，代理程式停止執行 {#my-agents-stopped-when-i-closed-the-window}

關閉視窗會結束 LeapMux Desktop，由其執行的代理程式也會隨之停止。若要避免這種情況：

1. 開啟 **Preferences → Desktop**。
2. 在 macOS 上啟用 **Menu bar icon**，或在 Windows 與 Linux 上啟用 **Tray icon**。

從現在起，關閉視窗只會將視窗隱藏。若要再次顯示視窗，請在圖示的選單中選擇 **Show LeapMux**。

您的對話沒有遺失。請開啟 LeapMux Desktop，並選取代理程式的分頁。對於已中斷的回合，LeapMux 不會再次執行。如果您在 composer（聊天的訊息輸入框）上方看到 **Resume**，請按一下該按鈕。接著傳送訊息，例如「Continue where you stopped」（從停止的地方繼續）。如需其他所有情況（例如睡眠與登出）的說明，請參閱[哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)。

## Linux 上沒有出現系統匣圖示 {#the-tray-icon-does-not-appear-on-linux}

**Preferences → Desktop** 的 **Tray icon** 下方顯示「LeapMux could not create a tray icon on this desktop」（LeapMux 無法在此桌面環境中建立系統匣圖示）。這表示您的系統沒有支援這類圖示的程式庫。

1. 安裝程式庫。在 Debian 與 Ubuntu 上，執行 `sudo apt install libayatana-appindicator3-1`。
2. 在 **Preferences → Desktop** 中，停用 **Tray icon**，然後重新啟用。

在圖示出現之前，關閉視窗會結束 LeapMux Desktop。

## 啟動器顯示「No agents available」 {#the-launcher-shows-no-agents-available}

啟動器是用來開啟分頁的表單。LeapMux Desktop 不會安裝代理程式，而是尋找能在您這台電腦的 shell 中運作的代理程式。在 Windows 上，此 shell 是 PowerShell，因此 LeapMux 找不到只安裝在 WSL 中的代理程式。

請在 LeapMux 中開啟終端機分頁，並在其中啟動您的代理程式，例如執行 `claude`。如果可以啟動，請在啟動器的代理程式選單中按一下 **Refresh Agents and Models**。如果 shell 找不到該命令，請參閱[解決代理程式與終端機問題](/docs/troubleshooting/agents-and-terminals/)。

## 終端機顯示找不到 `leapmux` {#a-terminal-says-that-leapmux-is-not-found}

本區段說明的是您自己的終端機，也就是 LeapMux 以外的終端機。處理方式取決於您安裝 LeapMux Desktop 的方式：

- **macOS：**\ 開啟 **Preferences → Developer Tools**。在這台電腦所在的列中，啟用 **Terminal** 欄的開關。接著開啟新的終端機視窗。
- **Windows，以及 Linux 上的 `.deb` 套件：**\ 安裝程式會加入此命令。請開啟新的終端機視窗。
- **Linux 上的 `.AppImage` 檔案：**\ 該檔案不包含此命令，因此 LeapMux 中的終端機分頁也沒有此命令。請另外[安裝 `leapmux` 命令](/docs/getting-started/installation/#install-the-leapmux-command)。

## LeapMux Desktop 無法開啟 {#leapmux-desktop-does-not-open}

請從終端機啟動應用程式。在 macOS 與 Linux 上，應用程式會在終端機中輸出錯誤。

{{< tabs >}}
{{< tab name="macOS" >}}
```sh
"/Applications/LeapMux Desktop.app/Contents/MacOS/LeapMux Desktop"
```
{{< /tab >}}
{{< tab name="Linux" >}}
```sh
leapmux-desktop
```

如果使用 `.AppImage` 檔案，請直接執行該檔案。如果輸出內容指出找不到 `fusermount`，請加上 `--appimage-extract-and-run` 選項。

如果輸出內容包含 ``version `GLIBC_2.39' not found``，表示您的系統版本過舊，無法執行 LeapMux Desktop。若要了解支援哪些系統，以及在較舊的系統上可以使用什麼，請參閱[安裝 LeapMux](/docs/getting-started/installation/#install-leapmux-desktop)。
{{< /tab >}}
{{< tab name="Windows" >}}
在 Windows 上，應用程式不會在終端機中輸出任何內容。請改為查看應用程式的[記錄檔](#where-the-log-of-leapmux-desktop-is)。接著再次執行[安裝程式](/download/#windows)。應用程式需要 Microsoft Edge WebView2，如果缺少該元件，安裝程式會加以安裝。
{{< /tab >}}
{{< /tabs >}}

請將輸出內容與[記錄檔](#where-the-log-of-leapmux-desktop-is)附加至您的[問題回報](/docs/troubleshooting/#report-a-problem)。

## LeapMux Desktop 記錄檔的位置 {#where-the-log-of-leapmux-desktop-is}

LeapMux Desktop 每次啟動時都會寫入一個記錄檔。在 Solo 模式中，該檔案也包含在應用程式內執行的 Hub 與 Worker 的訊息。

若要開啟資料夾，請按一下 **Menu** 按鈕（☰），選擇 **About LeapMux Desktop…**，然後按一下 **Open Log Folder**。該對話方塊也會顯示目前檔案的路徑。啟動畫面會在錯誤下方顯示相同的路徑與按鈕。

如果應用程式無法開啟，請自行開啟該資料夾：

| 系統 | 資料夾 |
| --- | --- |
| macOS 與 Linux | `~/.local/state/leapmux/desktop/logs` |
| Windows | `%LOCALAPPDATA%\leapmux\state\desktop\logs` |

依名稱排序檔案時，最後一個檔案就是最新的檔案。LeapMux Desktop 會保留本次啟動與前 10 次啟動的檔案。每次啟動會保留大約 12 MiB，存放在以 `.log`、`.log.1` 與 `.log.2` 結尾的檔案中。`.log` 檔案是這 3 個檔案中最新的。

LeapMux 不會將密碼、權杖（token）或您的聊天文字寫入此檔案。但該檔案包含資料夾與分支的名稱，以及您的 Hub 與通道的位址。該檔案也包含代理程式與 Git 的錯誤訊息，而 LeapMux 無法檢查其他程式寫入的內容。將檔案傳送給他人之前，請先查看檔案內容。

### 視窗的訊息 {#messages-of-the-window}

記錄檔不包含視窗本身的訊息，例如繪製聊天畫面時發生的錯誤。這些訊息會顯示在 Web Inspector 中，且只有在應用程式執行時才會顯示。

1. 按一下 **Menu** 按鈕（☰），然後選擇 **Open Web Inspector**。您也可以按 `⌥⌘I` / `Ctrl+Alt+I`。
2. 選取 Web Inspector 的 **Console**（主控台）分頁。
3. 若要取得更多詳細資料，請在 **Preferences → Advanced** 中啟用 **Debug logging**。
4. 重複導致問題的步驟，然後複製訊息。

如果您改用 `leapmux up` 執行 LeapMux，`leapmux daemon solo logs` 會輸出記錄檔的內容。
