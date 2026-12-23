---
title: "管理 workspace"
description: "建立 workspace、找到需要您處理的分頁、釘選儲存庫、封存或刪除舊的工作，並在多部裝置上使用同一個 workspace。"
type: docs
weight: 1
source_blob: 8d789a90ea428a14855089d5b122dea2c3912cd6
---

**workspace** 包含一項工作的所有分頁，例如一項功能或一項錯誤修正。本頁說明如何建立 workspace、如何在其中尋找分頁，以及如何整理舊的工作。

您一次只能查看一個 workspace。其他 workspace 的代理程式與終端機會繼續執行。workspace 屬於您的帳號，無法與他人共用。

## 建立 workspace {#create-a-workspace}

1. 開啟左側邊欄中 **Workspaces** 旁的 **`⋯`** 選單。
2. 選擇 **New Workspace…**，或按 `⌥⌘N` / `Ctrl+Alt+N`。
3. 保留建議的標題，或輸入自己的標題。[Hub](/docs/getting-started/how-it-works/) 可以讀取標題，因此請勿在標題中輸入機密資訊或私人路徑。
4. 按一下 **Create**。

新的 workspace 會開啟並顯示 launcher。您可以在此表單中[開啟第一個分頁](/docs/workspace/open-a-tab/)。

{{< screenshot src="workspace-section-menu" alt="Workspaces 區段的選單，包含 New Workspace、New Workspace In 下的 4 個儲存庫、Filter Workspaces、Sort By、Collapse All、Expand All 與 Locate Active Tab" caption="Workspaces 旁的選單" >}}

另外還有兩種更快的方式：

- **使用 launcher：**\ 沒有開啟任何 workspace 時，LeapMux 會在標題 **Start a Workspace** 下顯示 launcher。在該處開啟分頁。LeapMux 會建立 workspace，並以 3 個隨機單字作為其標題。
- **在儲存庫中：**\ 在同一個選單的 **New Workspace In** 下選擇儲存庫，然後按一下 **Create**。launcher 隨即在該資料夾中啟動，並使用您上次在該處使用的 [Git 模式](/docs/workspace/worktrees-and-branches/#the-five-git-modes)。選單會列出已開啟的分頁所使用的儲存庫，最多 8 個。

## 使用側邊欄尋找項目 {#find-your-way-in-the-sidebar}

在每個 workspace 之下，側邊欄會依位置將分頁分組：

- **checkout** 是儲存庫的一份工作副本。該項目會顯示儲存庫與分支，例如 `payments-api · main`。
- 不使用 Git 的**資料夾**會顯示其路徑。
- **Viewers** 包含不屬於任何資料夾的分頁，例如圖片。

{{< screenshot src="sidebar-workspaces" alt="左側邊欄，包含 3 個 workspace（其中一個已展開，顯示 3 個 checkout 及其分頁）、Archived 區段、兩個 Worker 與 Usage 區段" caption="每個 workspace 都會在其分頁使用的儲存庫與分支之下，列出這些分頁。" >}}

勾號表示您正在查看的分頁。workspace 項目尾端的數字是其已開啟分頁的數量。

| 目的 | 操作 |
| --- | --- |
| 前往 workspace | 按一下其標題 |
| 前往任何 workspace 中的分頁 | 按一下該分頁 |
| 在側邊欄中顯示目前的分頁 | 按一下 **Workspaces** 旁的十字準星圖示 |
| 在側邊欄中顯示分頁列的其他分頁 | 在該分頁上按一下滑鼠右鍵，然後選擇 **Locate in Sidebar** |
| 重新命名 workspace | 按兩下其標題 |
| 開啟項目的選單 | 按一下 **`⋯`**，或在該項目上按一下滑鼠右鍵 |
| 隱藏目前不需要的 workspace | 在 **Workspaces** 的選單中選擇 **Filter Workspaces**，然後輸入標題的一部分 |
| 變更順序 | 在 **Workspaces** 的選單中選擇 **Sort By** |

若要依自己的順序排列 workspace，請保留 **Sort By → Manual**，然後拖曳項目。套用篩選條件或其他排序方式時，您無法將項目拖曳到其他位置。

## 查看哪些分頁需要您處理 {#see-which-tabs-need-you}

LeapMux 會在 **Workspaces** 標題下方顯示更新清單。該清單涵蓋您所有未封存的 workspace，並將最緊急的項目列在最前面：

1. 等待權限、回答或計畫核准的代理程式。
2. 錯誤，以及已結束的終端機。
3. 已完成的回合，以及終端機中的新活動。回合是代理程式從收到您的訊息到最後一則回覆之間的工作。

按一下項目即可前往其分頁，或按 `⇧⌘A` / `Ctrl+Shift+A` 前往下一個項目。清單會顯示兩個項目。按一下 **Show N More**，即可查看其餘項目。

要求會留在清單中，直到您回答或代理程式取消該要求為止。若要移除其他項目，請按一下 **×**。清單包含超過兩個項目時，**Clear Done** 會移除第三組的所有項目。

清單不會顯示目前螢幕上分頁的錯誤或更新，也不會顯示[子分頁](/docs/workspace/open-a-tab/#open-a-child-tab)已完成的回合。

按一下 **Workspaces** 旁的鈴鐺，即可隱藏或顯示清單。清單為空時，鈴鐺會消失。畫有斜線的鈴鐺表示回合結束音效已停用。

## 釘選儲存庫或資料夾 {#pin-a-repository-or-a-folder}

只有在分頁使用 checkout 時，側邊欄才會顯示該 checkout。釘選 checkout，即可在關閉最後一個分頁後保留該項目。

1. 開啟側邊欄中 checkout 或資料夾的 **`⋯`** 選單。
2. 選擇 **Pin Checkout** 或 **Pin Folder**。該項目會顯示圖釘。

{{< screenshot src="checkout-pins" alt="側邊欄中已釘選 checkout 的選單，包含 New Tab Here、Inspect Changes、Unpin，以及分支與 worktree 的命令" caption="已釘選 checkout 的選單" >}}

已釘選 checkout 的選單包含下列命令：

- **New Tab Here** 會開啟此位置的 launcher。每個項目都有此命令。
- **Inspect Changes** 會在 **Files** 區段中顯示該 checkout 已變更的檔案。使用此命令時，不需要有已開啟的分頁。
- **Unpin** 會取消釘選。此命令不會變更任何檔案，也不會關閉任何分頁。

切換分支時，已釘選的 checkout 仍會保持釘選。釘選不會讓代理程式獲得資料夾的存取權。

您也可以在為儲存庫建立 workspace 時釘選該儲存庫。在對話方塊中選取 **Pin this checkout**。

{{< screenshot src="new-workspace-dialog" alt="New Workspace 對話方塊，包含標題 Rate limit middleware、儲存庫的路徑，以及 Pin this checkout 核取方塊" caption="只有在您從選單中選擇儲存庫時，對話方塊才會顯示路徑與釘選選項。" >}}

## 封存或刪除 workspace {#archive-or-delete-a-workspace}

如果您想保留 workspace 的對話記錄，請封存 workspace。如果不需要這些對話記錄，請刪除 workspace。

| | **Archive** | **Delete** |
| --- | --- | --- |
| 執行中的代理程式與終端機 | 停止 | 停止 |
| 分頁、對話記錄與版面配置 | 保留（唯讀） | 刪除 |
| 檔案、分支與 worktree | 留在磁碟上 | 留在磁碟上 |
| 恢復方式 | **Unarchive** | 無 |

{{< callout type="warning" >}}
刪除 workspace 後無法復原。
{{< /callout >}}

1. 開啟 workspace 的 **`⋯`** 選單。
2. 選擇 **Archive** 或 **Delete**。
3. 在對話方塊中確認。

您也可以將 workspace 拖曳到 **Archived** 區段。相同的對話方塊隨即開啟。

如果當時有機器離線，其代理程式與終端機會在該機器再次連線時停止。

已封存的 workspace 會移至 **Archived** 區段。您可以閱讀其對話記錄，但無法傳送訊息、開啟分頁或變更分支。

若要繼續工作，請在 workspace 的選單中選擇 **Unarchive**。LeapMux 會再次啟動該 workspace 的代理程式，並繼續處理這些代理程式的輸入佇列。因封存而停止的回合不會繼續，因此請告訴代理程式繼續工作。若要在終端機中啟動新的 shell，請在該終端機中按 `Enter`。

**Archived** 旁的 **`⋯`** 選單還有兩個命令。**Unarchive All** 會恢復所有已封存的 workspace。**Empty Archive…** 會刪除所有已封存的 workspace。

刪除 workspace 後，其 worktree 會留在磁碟上。若要移除這些 worktree，請參閱[清理舊的 worktree](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees)。如需其他會停止代理程式的事件的說明，請參閱[哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)。

## 在多部裝置上使用 workspace {#use-a-workspace-on-several-devices}

在使用您的帳號登入同一個 Hub 的每個瀏覽器與每個 LeapMux Desktop 中，您都會看到相同的 workspace。在一部裝置上進行的變更，會立即顯示在其他裝置上。如果兩部裝置同時變更同一個項目，則會保留較晚的變更。

| 在所有裝置上相同 | 在每部裝置上各自獨立 |
| --- | --- |
| Workspace 及其標題、順序與釘選 | 您正在查看的 workspace、tile 與分頁 |
| 分頁及其標題 | 您已輸入但未傳送的文字 |
| Tile 及其大小，以及浮動視窗 | [草稿](/docs/workspace/open-a-tab/#drafts)，以及已關閉分頁的清單 |
| 代理程式、終端機及其輸出 | 側邊欄的排序方式、篩選條件與已收合的群組 |

若要在手機或另一台電腦上開啟您電腦上的 workspace，請參閱[使用手機或其他電腦](/docs/machines/phone-and-other-devices/)。

LeapMux 只會在您最後使用的視窗中播放回合結束音效。無論顯示哪個 workspace，每個瀏覽器分頁與每個桌面視窗都各算一個視窗。若要讓某部裝置靜音，請在該裝置上執行下列步驟：

1. 開啟 **Preferences → Notifications**。
2. 按一下 **Turn-end sound** 旁的 **Account default**，然後選擇 **Override on This Device**。如果略過此步驟，您的下一個選擇會套用至您的所有裝置。
3. 選擇 **None**。

## 如果發生問題 {#if-something-goes-wrong}

### LeapMux 未確認新的 workspace {#leapmux-did-not-confirm-the-new-workspace}

當 LeapMux 建立 workspace 時，與 Hub 的連線可能會失敗。即使對話方塊顯示錯誤，workspace 仍可能已經存在。按一下 **Retry Same Creation**。LeapMux 會再次傳送相同的請求，因此不會建立第二個 workspace。

如果 workspace 開啟時沒有版面配置，請按一下 **Retry Load**。

### 已釘選的位置顯示警告 {#a-pinned-location-shows-a-warning}

將滑鼠游標移到該項目上，即可查看已儲存的路徑與原因。然後使用該項目的選單。

| 標籤 | 說明 | 處理方式 |
| --- | --- | --- |
| **Missing** | 資料夾不在已儲存的路徑上。 | 將資料夾放回原處，然後選擇 **Retry**。 |
| **Inaccessible** | LeapMux 無法讀取該資料夾。 | 修正權限，然後選擇 **Retry**。 |
| **Replaced** | 該路徑上是其他資料夾或儲存庫。 | 在該路徑開啟分頁，釘選新項目，然後取消釘選舊項目。 |

即使該項目所屬的機器已離線，您也可以取消釘選該項目。如果 workspace 顯示 **Retry Pin Change** 按鈕，表示 Hub 未確認您上次的釘選或取消釘選操作。按一下該按鈕，即可再次傳送。

### 第二部裝置未顯示變更 {#a-second-device-does-not-show-a-change}

1. 確認兩部裝置使用相同的 Hub 與相同的帳號。
2. 確認兩部裝置顯示相同的 workspace。
3. 在顯示舊狀態的裝置上重新載入頁面，或重新啟動 LeapMux Desktop。

## 相關頁面 {#related}

- [分頁](/docs/workspace/tabs/)：關閉、重新開啟與移動 workspace 的分頁。
- [Worktree 與分支](/docs/workspace/worktrees-and-branches/)：為每個代理程式提供專屬的儲存庫副本。
- [Workspace 與分頁命令](/docs/reference/commands/workspaces-and-tabs/)：透過指令碼建立、封存與匯出 workspace。
