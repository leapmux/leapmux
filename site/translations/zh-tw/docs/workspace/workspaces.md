---
title: "管理工作空間"
description: "建立工作空間、從側邊欄尋找分頁、釘選工作空間與資料夾、封存或刪除舊的工作，並在多部裝置上使用同一個工作空間。"
type: docs
weight: 1
source_blob: 4a20132d64bcd1e250c2cd20ca33e906d27292d6
---

**工作空間**包含一項工作的所有分頁，例如一項功能或一項錯誤修正。其中的分頁可以使用您任何一台機器上的任何資料夾。本頁說明如何建立工作空間、如何在其中尋找分頁，以及如何整理舊的工作。

您一次只能查看一個工作空間。其他工作空間的代理程式與終端機會繼續執行。工作空間屬於您的帳號，無法與他人共用。只有您的裝置與 Worker 持有工作空間標題的金鑰。若要了解這項保護的範圍，請參閱[信任模型](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)。

## 建立工作空間 {#create-a-workspace}

工作空間從第一個分頁開始。該分頁開啟時，LeapMux 就會建立工作空間。

1. 按一下左側邊欄中 **In Progress** 旁的 **New Workspace**（**+**），或按 `⌥⌘N` / `Ctrl+Alt+N`。啟動器隨即在標題 **Start Working** 下開啟。啟動器是用來開啟分頁的表單。
2. 選擇機器與資料夾，然後[開啟第一個分頁](/docs/workspace/open-a-tab/)。

{{< screenshot src="workspace-launcher" alt="標題 Start Working 下的啟動器，包含機器、資料夾與 Scratch 的按鈕、要傳送給代理程式的訊息，以及第一個分頁會在新工作空間中開啟的說明" caption="第一個分頁會在新的工作空間中開啟。" >}}

新的工作空間隨即開啟，側邊欄會顯示其標題。LeapMux 會依下列順序，以第一個存在的項目作為標題：

1. 您傳送給代理程式的訊息開頭。
2. 終端機的第一個命令。
3. 新 worktree 的分支。
4. 資料夾的名稱。

若要變更標題，請按兩下標題。如果您在開啟分頁之前前往其他工作空間，LeapMux 不會建立工作空間，但會保留您在啟動器中輸入的文字。

**Workspaces** 旁的 **`⋯`** 選單提供更多開始方式：

- **在儲存庫中：**\ 在 **New Workspace In** 下選擇儲存庫。啟動器隨即在該資料夾中啟動，並使用您上次在該處使用的 [Git 模式](/docs/workspace/worktrees-and-branches/#the-five-git-modes)。選單會列出已開啟的分頁所使用的儲存庫，最多 8 個。
- **不使用專案：**\ 選擇 **New Scratch Agent** 或 **New Scratch Terminal**。啟動器隨即使用 [Scratch 資料夾](/docs/agents/start-an-agent/#work-without-a-project)。**In Progress** 旁的盒子圖示按鈕與 **New Scratch Agent** 的作用相同。當側邊欄較寬時（例如在手機上），此按鈕會顯示 **+ Scratch**。

{{< screenshot src="workspace-section-menu" alt="Workspaces 區段的選單，包含 New Workspace、New Scratch Agent、New Scratch Terminal、New Workspace In 下的 4 個儲存庫、Filter Workspaces、Sort By、Collapse All、Expand All 與 Locate Active Tab" caption="Workspaces 旁的選單" >}}

## 使用側邊欄尋找項目 {#find-your-way-in-the-sidebar}

側邊欄會在 **Pinned** 下顯示已釘選的工作空間，並在 **In Progress** 下顯示其他工作空間。在每個工作空間之下，側邊欄會依位置將分頁分組：

- **checkout** 是儲存庫的一份工作副本。該項目會顯示儲存庫與分支，例如 `payments-api · main`。
- 不使用 Git 的**資料夾**會顯示其路徑。
- **Scratch 資料夾**會顯示 `Scratch` 與所在機器的名稱。
- **Viewers** 包含不屬於任何資料夾的分頁，例如圖片。

許多工作空間只有一個位置。此時，工作空間的項目也會顯示該位置，例如 `Fix the login · fix-login`，分頁則直接列在下方。如果位置與標題的文字相同，則只會顯示一次。

{{< screenshot src="sidebar-workspaces" alt="左側邊欄，包含 3 個工作空間（其中一個已展開，顯示 3 個 checkout 及其分頁）、Archived 區段、兩個 Worker 與 Usage 區段" caption="每個工作空間都會在其分頁使用的儲存庫與分支之下，列出這些分頁。" >}}

勾號表示您正在查看的分頁。工作空間項目尾端的數字是其已開啟分頁的數量。

| 目的 | 操作 |
| --- | --- |
| 前往工作空間 | 按一下其標題 |
| 前往任何工作空間中的分頁 | 按一下該分頁 |
| 依名稱尋找工作空間或分頁 | 按 `⇧⌘P` / `Ctrl+Shift+P` 開啟[命令選擇區](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) |
| 在側邊欄中顯示目前的分頁 | 按一下 **Workspaces** 旁的十字準星圖示 |
| 在側邊欄中顯示分頁列的其他分頁 | 在該分頁上按一下滑鼠右鍵，然後選擇 **Locate in Sidebar** |
| 重新命名工作空間 | 按兩下其標題 |
| 將工作空間保持在最上方 | 在其選單中選擇 **Pin Workspace** |
| 開啟項目的選單 | 按一下 **`⋯`**，或在該項目上按一下滑鼠右鍵 |
| 隱藏目前不需要的工作空間 | 在 **Workspaces** 的選單中選擇 **Filter Workspaces**，然後輸入標題的一部分 |
| 變更順序 | 在 **Workspaces** 的選單中選擇 **Sort By** |

**Workspaces** 標題下方的清單會列出所有工作空間中[需要您處理的分頁](/docs/workspace/attention/)。

若要依自己的順序排列工作空間，請保留 **Sort By → Manual**，然後拖曳項目。套用篩選條件或其他排序方式時，您無法將項目拖曳到其他位置。已釘選的工作空間會保持在其他工作空間的上方。

## 釘選儲存庫或資料夾 {#pin-a-repository-or-a-folder}

只有在分頁使用 checkout 時，側邊欄才會顯示該 checkout。釘選 checkout，即可在關閉最後一個分頁後保留該項目。

1. 開啟側邊欄中 checkout 或資料夾的 **`⋯`** 選單。
2. 選擇 **Pin Checkout** 或 **Pin Folder**。該項目會顯示圖釘。

{{< screenshot src="checkout-pins" alt="側邊欄中已釘選 checkout 的選單，包含 New Tab Here、Inspect Changes、Unpin，以及分支與 worktree 的命令" caption="已釘選 checkout 的選單" >}}

已釘選 checkout 的選單包含下列命令：

- **New Tab Here** 會開啟此位置的啟動器。每個項目都有此命令。
- **Inspect Changes** 會在 **Files** 區段中顯示該 checkout 已變更的檔案。使用此命令時，不需要有已開啟的分頁。
- **Unpin** 會取消釘選。此命令不會變更任何檔案，也不會關閉任何分頁。

切換分支時，已釘選的 checkout 仍會保持釘選。釘選不會讓代理程式獲得資料夾的存取權。

## 將 checkout 移至專屬的工作空間 {#move-a-checkout-to-its-own-workspace}

如果一個工作空間包含兩項工作，可以將其中一個 checkout 移至專屬的工作空間。開啟側邊欄中該 checkout 的 **`⋯`** 選單，然後選擇下列其中一項：

- **Move Checkout to New Workspace** 會將該 checkout 的所有分頁移至新的工作空間，並開啟該工作空間。新工作空間的標題為分支名稱；如果 checkout 位於預設分支，或不在任何分支上，則為儲存庫資料夾的名稱。
- **Archive Checkout Tabs…** 也會移動這些分頁，接著封存新的工作空間。這些分頁中的代理程式與終端機會停止。

只有在工作空間還包含其他位置的分頁時，選單才會提供這些命令。如果 LeapMux 無法移動某個分頁，會出現訊息，說明有多少個分頁未移動。此時新的工作空間仍會開啟，但 LeapMux 不會將其封存。

在命令列中，`leapmux workspace move-checkout <workspace> <path>` 會移動 checkout 的分頁。若要封存新的工作空間，請加上 `--archive`。

## 封存或刪除工作空間 {#archive-or-delete-a-workspace}

如果您想保留工作空間的對話記錄，請封存工作空間。如果不需要這些對話記錄，請刪除工作空間。

| | **Archive** | **Delete** |
| --- | --- | --- |
| 執行中的代理程式與終端機 | 停止 | 停止 |
| 分頁、對話記錄與版面配置 | 保留（唯讀） | 刪除 |
| 檔案、分支與 worktree | 留在磁碟上 | 留在磁碟上，但您選擇刪除的 Scratch 資料夾除外 |
| 恢復方式 | **Unarchive** | 無 |

{{< callout type="warning" >}}
刪除工作空間後無法復原。
{{< /callout >}}

1. 開啟工作空間的 **`⋯`** 選單。
2. 選擇 **Archive** 或 **Delete**。
3. 在對話方塊中確認。

刪除使用 [Scratch 資料夾](/docs/agents/start-an-agent/#work-without-a-project)的工作空間時，對話方塊會提供一個核取方塊，用來一併刪除該資料夾。這會刪除資料夾中的所有檔案，且無法復原。機器離線時，不會顯示此核取方塊。

您也可以將工作空間拖曳到 **Archived** 區段。相同的對話方塊隨即開啟。

如果當時有機器離線，其代理程式與終端機會在該機器再次連線時停止。

已封存的工作空間會移至 **Archived** 區段。您可以閱讀其對話記錄，但無法傳送訊息、開啟分頁或變更分支。

若要繼續工作，請在工作空間的選單中選擇 **Unarchive**。LeapMux 會再次啟動該工作空間的代理程式，並繼續處理這些代理程式的輸入佇列。因封存而停止的回合不會繼續，因此請告訴代理程式繼續工作。若要在終端機中啟動新的 shell，請在該終端機中按 `Enter`。

**Archived** 旁的 **`⋯`** 選單還有兩個命令。**Unarchive All** 會恢復所有已封存的工作空間。**Empty Archive…** 會刪除所有已封存的工作空間。

刪除工作空間後，其 worktree 會留在磁碟上。若要移除這些 worktree，請參閱[清理舊的 worktree](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees)。如需其他會停止代理程式的事件的說明，請參閱[哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)。

## 在多部裝置上使用工作空間 {#use-a-workspace-on-several-devices}

在使用您的帳號登入同一個 Hub 的每個瀏覽器與每個 LeapMux Desktop 中，您都會看到相同的工作空間。在一部裝置上進行的變更，會立即顯示在其他裝置上。如果兩部裝置同時變更同一個項目，則會保留較晚的變更。

| 在所有裝置上相同 | 在每部裝置上各自獨立 |
| --- | --- |
| 工作空間及其標題、順序與釘選 | 您正在查看的工作空間、tile 與分頁 |
| 分頁及其標題 | 您已輸入但未傳送的文字 |
| Tile 及其大小，以及浮動視窗 | [草稿](/docs/workspace/open-a-tab/#drafts)，以及已關閉分頁的清單 |
| 代理程式、終端機及其輸出 | 側邊欄的排序方式、篩選條件與已收合的群組 |

若要在手機或另一台電腦上開啟您電腦上的工作空間，請參閱[使用手機或其他電腦](/docs/machines/phone-and-other-devices/)。

只有您最後使用的視窗會[播放回合結束音效](/docs/workspace/attention/#hear-when-a-turn-ends)。

## 如果發生問題 {#if-something-goes-wrong}

### LeapMux 未確認新的工作空間 {#leapmux-did-not-confirm-the-new-workspace}

當 LeapMux 建立工作空間時，與 Hub 的連線可能會失敗。此時啟動器會顯示錯誤，並保留您的文字。請再次啟動分頁。如果工作空間已經存在，LeapMux 會使用該工作空間，因此不會建立第二個。

如果工作空間開啟時沒有版面配置，請按一下 **Retry Load**。

### 項目顯示「Locked workspace」（已鎖定的工作空間） {#a-row-shows-locked-workspace}

此裝置沒有用來解密標題的金鑰。您仍然可以開啟該工作空間並使用其分頁。如需取得金鑰的方法，請參閱[裝置無法讀取標題](/docs/preferences/account/#a-device-cannot-read-the-titles)。

### 已釘選的位置顯示警告 {#a-pinned-location-shows-a-warning}

將滑鼠游標移到該項目上，即可查看已儲存的路徑與原因。然後使用該項目的選單。

| 標籤 | 說明 | 處理方式 |
| --- | --- | --- |
| **Missing** | 資料夾不在已儲存的路徑上。 | 將資料夾放回原處，然後選擇 **Retry**。 |
| **Inaccessible** | LeapMux 無法讀取該資料夾。 | 修正權限，然後選擇 **Retry**。 |
| **Replaced** | 該路徑上是其他資料夾或儲存庫。 | 在該路徑開啟分頁，釘選新項目，然後取消釘選舊項目。 |

即使該項目所屬的機器已離線，您也可以取消釘選該項目。如果工作空間顯示 **Retry Pin Change** 按鈕，表示 Hub 未確認您上次的釘選或取消釘選操作。按一下該按鈕，即可再次傳送。

### 第二部裝置未顯示變更 {#a-second-device-does-not-show-a-change}

1. 確認兩部裝置使用相同的 Hub 與相同的帳號。
2. 確認兩部裝置顯示相同的工作空間。
3. 在顯示舊狀態的裝置上重新載入頁面，或重新啟動 LeapMux Desktop。

## 相關頁面 {#related}

- [分頁](/docs/workspace/tabs/)：關閉、重新開啟與移動工作空間的分頁。
- [Worktree 與分支](/docs/workspace/worktrees-and-branches/)：為每個代理程式提供專屬的儲存庫副本。
- [工作空間與分頁命令](/docs/reference/commands/workspaces-and-tabs/)：透過指令碼建立、封存與匯出工作空間。
