---
title: "快速入門"
description: "安裝 LeapMux，約 5 分鐘即可讓兩個程式開發代理程式在各自的 git worktree 中並排執行，再審查變更並完成工作。"
type: docs
weight: 2
source_blob: ee060b110235651559c14daf158847e0725ef13b
---

約 5 分鐘即可安裝 LeapMux，並在同一個儲存庫中並排執行兩個程式開發代理程式。接著審查變更並完成工作。每個代理程式都在自己的資料夾與分支中工作，因此不會覆寫彼此的檔案。

## 開始之前 {#before-you-begin}

您需要：

- **支援的電腦：**\ 搭載 Apple 晶片的 Mac、Windows PC（x64），或 Linux 電腦（x64 或 ARM64）。
- **可以在終端機中使用的程式開發代理程式：**\ 開啟新的終端機視窗，然後執行代理程式的命令，例如 `claude --version` 或 `codex --version`。請在該處登入代理程式，因為 LeapMux 會使用該登入資訊與您的訂閱。在 Windows 上，請使用 PowerShell 進行此項檢查。LeapMux 找不到僅安裝在 WSL 中的代理程式。請參閱[支援的代理程式](/agents/)。
- **Git 儲存庫：**\ 位於這台電腦上，且至少有一個提交。

## 執行 2 個代理程式 {#run-two-agents}

{{% steps %}}

### 安裝並開啟 LeapMux {#install-and-open-leapmux}

請依照您作業系統的分頁操作。若要改用網頁瀏覽器而不使用桌面應用程式，請依照最後一個分頁操作。

LeapMux Desktop 開啟時會顯示啟動畫面。請在該畫面上保持選取 **Solo**。Solo 會在這台電腦上執行所有元件，而且不需要帳號。

{{< screenshot src="launcher-view" alt="LeapMux 的第一個畫面，包含 Solo 與 Distributed 兩張卡片，以及 Connect 按鈕。已選取 Solo。" caption="LeapMux Desktop 的啟動畫面。" >}}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [下載適用於 macOS 的 LeapMux](/download/#macos)，開啟 `.dmg` 檔案，然後將 **LeapMux Desktop** 拖曳到「應用程式」（Applications）資料夾。如果您使用 Homebrew，請改為執行下列命令：

   {{< install-command kind="homebrew-desktop" >}}

2. 開啟 **LeapMux Desktop**。第一次開啟時，啟動畫面還會顯示 **Full Disk Access required**（需要「完全取用磁碟」權限）卡片。LeapMux 需要此權限，才能讀取家目錄中的資料夾。
3. 按一下 **Open System Settings**，然後在清單中啟用 **LeapMux Desktop**。LeapMux 接著會自動重新啟動。
4. 按一下 **Connect**。
{{< /tab >}}

{{< tab name="Windows" >}}
1. [下載適用於 Windows 的 LeapMux](/download/#windows)，然後執行 `.msi` 檔案。不需要系統管理員權限。
2. 安裝程式沒有程式碼簽章。如果 Windows 警告發行者不明，您可以先[檢查檔案](/docs/getting-started/installation/#install-leapmux-desktop)。然後按一下「其他資訊」（More info），再按一下「仍要執行」（Run anyway）。
3. 從「開始」功能表（Start menu）開啟 **LeapMux Desktop**，然後按一下 **Connect**。
{{< /tab >}}

{{< tab name="Linux" >}}
1. 在 Debian 或 Ubuntu 上，[下載 `.deb` 套件](/download/#linux)。如果是其他發行版，請使用 [AppImage](/docs/getting-started/installation/#install-leapmux-desktop)。
2. 在下載資料夾中安裝套件：

   ```sh
   sudo apt install ./leapmux-desktop_*.deb
   ```

3. 從桌面環境的選單開啟 **LeapMux Desktop**，然後按一下 **Connect**。
{{< /tab >}}

{{< tab name="網頁瀏覽器" >}}
1. 在 macOS 或 Linux 上，安裝 `leapmux` 命令。如果是 Windows，請使用[壓縮檔](/download/#install-from-an-archive)。

   {{< install-command kind="install-script" >}}

2. 啟動 LeapMux：

   ```sh
   leapmux up
   ```

   如果終端機找不到 `leapmux`，請執行 `~/.local/bin/leapmux up`。

3. 命令會詢問 LeapMux 自動啟動的時機。按 Enter 鍵即可接受建議的答案：在您登入時啟動；如果是沒有桌面環境的 Linux 伺服器，則在電腦開機時啟動。
4. 出現 `Apply this configuration? [y/N]` 時，輸入 `y`。如果只按 Enter 鍵，LeapMux 不會啟動。在 Windows 上，LeapMux 還會要求輸入您 Windows 帳號的密碼。
5. 命令顯示 `Solo started.` 之後，在瀏覽器中開啟 `http://127.0.0.1:4327`。
6. 為 `solo` 帳號輸入兩次新密碼，然後按一下 **Set Password**。

在伺服器上，`sudo` 可能會在步驟 4 要求輸入您的密碼。在步驟 5 之前，請在您自己的電腦上執行 `ssh -L 4327:127.0.0.1:4327 <user>@<server>`，並保持該終端機開啟。然後在您自己的瀏覽器中開啟該位址。
{{< /tab >}}
{{< /tabs >}}

現在您會看到標題 **Start a Workspace**，下方有一個表單。文件將此表單稱為 launcher。

### 啟動第一個代理程式 {#start-the-first-agent}

在表單中，保持選取 **Agent**。訊息輸入框上方的一列指出代理程式的工作位置，下方的一列則指出您使用的代理程式。

{{< screenshot src="quick-start-launcher" alt="標題為 Start a Workspace 的表單：已選取儲存庫 payments-api，分支按鈕顯示 Create New Worktree，分支名稱為 explore，訊息輸入框中有要傳送給代理程式的訊息" caption="按一下 **Send** 之前的表單。" >}}

1. 按一下訊息輸入框上方的資料夾按鈕。按鈕上會顯示家目錄的名稱。
2. 按一下家目錄將其開啟，然後繼續前往您的儲存庫。您也可以在清單上方的輸入框中輸入路徑。然後按一下 **Use Folder**。此時會出現分支按鈕，例如 `main · Use Current State`。
3. 按一下分支按鈕，然後選取 **Create New Worktree**。
4. 在 **Branch name** 中，將建議的名稱替換為 `explore`。
5. 確認訊息輸入框下方的代理程式。若要使用其他代理程式或模型，請按一下該處顯示的名稱。
6. 輸入下列訊息，然後按一下 **Send**：

   ```text
   Read this repository, and tell me in five sentences what it does. Do not change any file.
   ```

聊天隨即開啟，代理程式會開始讀取檔案。左側邊欄會顯示新的 workspace，其中包含您的分頁。workspace 與代理程式的名稱由 LeapMux 決定，例如 `Agent Gabe`。

worktree 是同一個儲存庫的第二個資料夾，並有自己的分支。LeapMux 會在您的儲存庫旁建立 worktree，位置為 `<repository>-worktrees/explore`。

有兩種情況可能需要您回應：

- **訊息輸入框上方的核准要求：**\ 代理程式在執行命令或變更檔案之前，可能會徵求您的同意。按一下 **Allow** 或 **Deny**。請參閱[權限與核准](/docs/agents/permissions/)。
- **LeapMux Desktop 頂端的提示列：**\ 提示列提供可在 LeapMux 之外使用的工具。按一下 **Not Now**。您可以[稍後再設定](/docs/cli/developer-tools/)。

### 啟動第二個代理程式 {#start-the-second-agent}

1. 在聊天上方的分頁列上，按一下 **New Agent**（星星圖示）。表單會再次開啟，並已選取同一個儲存庫。
2. 按一下分支按鈕，然後選取 **Create New Worktree**。
3. 在 **Branch name** 中，將建議的名稱替換為 `readme-fix`。
4. 輸入下列訊息，然後按一下 **Send**：

   ```text
   Improve one unclear sentence in the README file. Do not change any other file, and do not commit.
   ```

分頁列現在有兩個分頁。兩個代理程式會同時工作。

### 並排顯示兩個代理程式 {#show-both-agents-side-by-side}

1. 在分頁列的右端，按一下 **Split Vertically**（兩欄圖示）。右側會開啟一個新的空白 tile。tile 是視窗中的一個區域，有自己的分頁列。
2. 將第二個代理程式的分頁拖曳到新 tile 的分頁列上。

{{< screenshot src="quick-start-split" alt="包含兩個 tile 的 LeapMux 視窗：左側的第一個代理程式說明儲存庫，右側的第二個代理程式顯示對 README 檔案的變更" caption="同一個儲存庫上的兩個代理程式，各有自己的 tile、資料夾與分支。" >}}

視窗底部的訊息輸入框屬於您最後點選的聊天。文件將此訊息輸入框稱為 composer。

### 審查變更 {#review-the-change}

1. 等到第二個代理程式的回答下方顯示「Turn ended」（回合結束）後，再按一下該代理程式的聊天。
2. 在右側邊欄的 **Files** 下方，選取 **Changed**。清單會顯示與此 worktree 最後一個提交不同的檔案。
3. 按一下 README 檔案。檔案會在新分頁中開啟並遮住聊天，分頁中會顯示新舊文字。

如果需要修正，請按一下該代理程式的分頁以再次顯示聊天，然後傳送訊息。您也可以[傳送差異中的程式碼行並附上備註](/docs/guides/review-a-change/)。

### 完成工作 {#finish-the-work}

1. 回到第二個代理程式的分頁，然後傳送下列訊息：

   ```text
   Commit your change with a clear message.
   ```

2. 再次顯示「Turn ended」時，關閉 README 檔案的分頁，然後關閉該代理程式的分頁。由於沒有其他分頁使用此 worktree，**Close Last Tab** 對話方塊會隨即開啟。
3. 如果對話方塊顯示 **Push**，請按一下此按鈕，將分支推送至 `origin`。對話方塊會保持開啟。
4. 按一下下列其中一個按鈕，然後再按一次以確認：
   - **Close Anyway** 會將資料夾與分支保留在磁碟上。
   - **Delete Worktree** 會刪除資料夾與分支。如果您既未推送也未合併該分支，就會失去其中的提交。
5. 關閉第一個代理程式的分頁。該代理程式沒有變更任何內容，因此請按一下 **Delete Worktree** 並確認。

LeapMux 沒有用於建立 pull request 的按鈕。請在關閉代理程式的分頁之前，要求代理程式建立 pull request。

### 讓代理程式持續執行 {#keep-the-agents-running}

只有在 LeapMux 執行中且電腦保持喚醒時，代理程式才能工作。

- **在 LeapMux Desktop 中：**\ 關閉視窗時，LeapMux 會結束，代理程式也會停止。若要讓代理程式持續執行，請按一下左上角的 **Menu** 按鈕，然後開啟 **Preferences → Desktop**。在 macOS 上啟用 **Menu bar icon**，或在 Windows 與 Linux 上啟用 **Tray icon**。
- **在網頁瀏覽器中：**\ 您可以關閉瀏覽器，代理程式會繼續執行。如果您選擇在登入時啟動 LeapMux，則 LeapMux 會在您登出電腦時停止。

再次啟動 LeapMux 時，分頁與對話都會恢復。如需所有情況的清單，請參閱[哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)。

{{% /steps %}}

## 如果發生問題 {#if-something-goes-wrong}

- **找不到您的代理程式，或顯示「No agents available」（沒有可用的代理程式）：**\ 確認代理程式的命令可以在新的終端機視窗中執行。然後開啟訊息輸入框下方的代理程式選單，並按一下清單頂端的重新整理按鈕。如需更多檢查項目，請參閱[解決代理程式與終端機問題](/docs/troubleshooting/agents-and-terminals/)。
- **沒有出現分支按鈕：**\ 您選取的資料夾不是 Git 儲存庫的最上層資料夾。請選取包含 `.git` 的資料夾。
- **在 Mac 上，Connect 按鈕無法使用：**\ LeapMux 尚未取得「完全取用磁碟」（Full Disk Access）權限。請再次執行 macOS 分頁的步驟 3。
- **代理程式無法建置或測試您的專案：**\ 新的 worktree 只包含最後一個提交中的檔案，因此沒有 `node_modules` 資料夾，也沒有 `.env` 檔案。如需請代理程式新增這些項目的訊息範例，請參閱[準備新的 worktree](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree)。

## 後續步驟 {#next-steps}

- [平行執行代理程式](/docs/guides/parallel-agents/)：將一項較大的工作分配給多個代理程式。
- [審查變更並傳送評論](/docs/guides/review-a-change/)：在傳送給代理程式的訊息中引用差異中的程式碼行，並推送結果。
- [LeapMux 的運作方式](/docs/getting-started/how-it-works/)：了解其他文件頁面使用的幾個術語。
- [選擇部署方式](/docs/getting-started/choose-a-setup/)：新增另一台機器、手機或團隊。
