---
title: "管理工作空間"
description: "建立工作空間、從側邊欄尋找分頁、依儲存庫將工作空間分組、釘選資料夾，並在多部裝置上使用同一個工作空間。"
type: docs
weight: 1
source_blob: 7eee982d8486bbd0aed7d49de821ff8d8370e968
---

**工作空間**包含一項工作的所有分頁，例如一項功能或一項錯誤修正。其中的分頁可以使用您任何一台機器上的任何資料夾。本頁說明如何建立工作空間、如何在其中尋找分頁，以及如何讓側邊欄保持整齊。

您一次只能查看一個工作空間。其他工作空間的代理程式與終端機會繼續執行。工作空間屬於您的帳號，無法與他人共用。[工作空間的標題由您的機器保存](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)，Hub 無法讀取。

## 建立工作空間 {#create-a-workspace}

工作空間從第一個分頁開始。該分頁開啟時，LeapMux 就會建立工作空間。

1. 按一下左側邊欄中 **Workspaces** 旁的 **New Workspace**（**+**），或按 `⌥⌘N` / `Ctrl+Alt+N`。啟動器隨即出現，表單上方會顯示問候語。每次建立新草稿時，LeapMux 都會隨機選擇一句問候語。
2. 選擇機器與資料夾，然後[開啟第一個分頁](/docs/workspace/open-a-tab/)。

{{< screenshot src="workspace-launcher" alt="啟動器，包含機器、資料夾與 Scratch 的按鈕、要傳送給代理程式的訊息，以及第一個分頁會在新工作空間中開啟的說明" caption="第一個分頁會在新的工作空間中開啟。" >}}

新的工作空間隨即開啟，側邊欄會顯示其標題。LeapMux 會依下列順序，以第一個存在的項目作為標題：

1. 您傳送給代理程式的訊息開頭。
2. 終端機的第一個命令。
3. 新 worktree 的分支。
4. 資料夾的名稱。

若要變更標題，請按兩下標題。此時，您必須有一台機器在線上。如果您在開啟分頁之前前往其他工作空間，LeapMux 不會建立工作空間，但會保留您在啟動器中輸入的文字。

**Workspaces** 旁的 **`⋯`** 選單提供更多開始方式：

- **在儲存庫中：**\ 在 **New Workspace In** 下選擇儲存庫。啟動器隨即在該資料夾中啟動，並使用您上次在該處使用的 [Git 模式](/docs/workspace/worktrees-and-branches/#the-five-git-modes)。選單會列出已開啟的分頁所使用的儲存庫，最多 8 個。
- **不使用專案：**\ 選擇 **New Scratch Agent** 或 **New Scratch Terminal**。啟動器隨即使用 [Scratch 資料夾](/docs/agents/start-an-agent/#work-without-a-project)。**Workspaces** 旁的盒子圖示按鈕與 **New Scratch Agent** 的作用相同。側邊欄較寬時，此按鈕會顯示 **Scratch**。
- **依排程或檢查執行：**\ 選擇 **New Automation…**\ 以建立擁有專屬工作空間的[自動化](/docs/automations/)。

{{< screenshot src="workspace-section-menu" alt="Workspaces 區段的選單，包含 New Workspace、New Scratch Agent、New Scratch Terminal、New Automation…、New Workspace In 下的儲存庫、Filter Workspaces、Compact Indentation、排序選項（工作空間、checkout 與資料夾，以及分頁）、Collapse All、Expand All、Locate Active Tab 與 Memory…" caption="Workspaces 旁的選單" >}}

## 使用側邊欄尋找項目 {#find-your-way-in-the-sidebar}

側邊欄會先在 **Pinned** 下列出已釘選的工作空間。其他工作空間則列在分隔線下方。在每個工作空間之下，側邊欄會依位置將分頁分組：

- **checkout** 是儲存庫的一份工作副本。該項目會顯示儲存庫與分支，例如 `payments-api · main`。
- 不使用 Git 的**資料夾**會顯示其路徑。
- **Scratch 資料夾**會顯示 `Scratch` 與所在機器的名稱。
- **Viewers** 包含不屬於任何資料夾的分頁，例如圖片。

許多工作空間只有一個位置。此時，工作空間的項目也會顯示該位置，例如 `Fix the login · fix-login`，分頁則直接列在下方。如果位置與標題的文字相同，則只會顯示一次。

{{< screenshot src="sidebar-workspaces" alt="左側邊欄，包含 3 個工作空間（其中一個已展開，顯示 3 個 checkout 及其分頁）、Archived 區段、兩個 Worker 與 Usage 區段" caption="每個工作空間都會在其分頁使用的儲存庫與分支之下，列出這些分頁。" >}}

勾號表示您正在查看的分頁。工作空間右側的徽章顯示該工作空間中已開啟的分頁數。**No tabs** 表示工作空間中仍有已釘選的 checkout 或資料夾。**Empty** 表示沒有開啟的分頁，也沒有釘選任何項目。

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
| 隱藏目前不需要的工作空間 | 在 **Workspaces** 的選單中選擇 **Filter Workspaces**，然後輸入標題的一部分（開啟 **Group by Repository** 時，也可輸入儲存庫名稱的一部分） |
| 變更順序 | 開啟 **Workspaces** 旁的選單，然後在 **Sort By** 下選擇一個層級 |
| 讓標題有更多顯示空間 | 在 **Workspaces** 的選單中選擇 **Compact Indentation**。此選項也會套用至 **Files**。 |
| 整理已完成的工作空間 | [封存或刪除該工作空間](/docs/workspace/archive-and-delete/) |

**Workspaces** 標題下方的清單會列出所有工作空間中[需要您處理的分頁](/docs/workspace/attention/)。

### 排列各列 {#arrange-the-rows}

開啟 **Workspaces** 或 **Archived** 旁的 **`⋯`** 選單。在 **Sort By** 下選擇一個層級。每個層級一開始都設為 **Manual**。

| 層級 | 可排列的項目 | 其他選項 |
| --- | --- | --- |
| **Workspaces** | 同一區段與群組中的工作空間，已釘選的工作空間排在最前面 | **Name**、**Recently active**、**Created** |
| **Checkouts and Folders** | 同一工作空間中的位置，包含空白的已釘選位置 | **Checkouts first**、**Name**、**Worker** |
| **Tabs** | 同一位置或同一父分頁下的分頁，已釘選的分頁排在最前面 | **Title**、**Type**、**Created** |

例如，為 **Tabs** 選擇 **Title**，並讓 **Checkouts and Folders** 保持為 **Manual**。將資料夾拖曳到 checkout 上方。該資料夾的分頁會跟著移動，並維持依字母順序排列。這些分頁仍保留原本的 tile 與資料夾。

在觸控螢幕上，拖曳每列右側的拖曳控點。滑動列的標籤即可捲動。使用鍵盤時，將焦點移至一列，然後按 `⌥↑` 或 `⌥↓` / `Alt+↑` 或 `Alt+↓`。若要移動工作空間，請先清除篩選條件。篩選條件不會妨礙您在顯示的工作空間中[排列分頁](/docs/workspace/tabs/#move-a-tab)。

在您排列位置之前，LeapMux 會將 checkout 列在資料夾之前。排列之後，新的位置會排在最後。切換分支時，checkout 會留在原位。當未釘選位置的最後一個最上層分頁離開時，該位置就會消失。

在已開啟的封存工作空間中，您可以變更位置與分頁的順序，但無法變更分頁的父分頁、釘選狀態、tile 或所屬工作空間。排列各列時，代理程式、終端機與自動化會維持停止狀態。

## 依儲存庫將工作空間分組 {#group-the-workspaces-by-repository}

若要將同一個儲存庫的工作空間顯示在一起，請開啟 **Workspaces** 旁的 **`⋯`** 選單，然後在 **Sort By** 下選擇 **Workspaces → Group by Repository**。

{{< screenshot src="workspaces-by-repository" alt="側邊欄，每個儲存庫各有一個群組，下方是 Several repositories 與 No repository 群組" caption="每個工作空間都位於其儲存庫的群組中。" >}}

工作空間所屬的群組取決於其分頁的資料夾與[已釘選的資料夾](#pin-a-repository-or-a-folder)，因此您無法將工作空間拖曳到其他群組。儲存庫的群組之後還有 3 個群組：

- **Several repositories** 包含分頁或已釘選的資料夾位於多個儲存庫的工作空間。
- **No repository** 包含資料夾不在 Git 中的工作空間。
- **Repository not known** 只有在某台機器離線，且此瀏覽器從未見過該機器上的資料夾時，才會出現。

按一下群組的標題，即可收合群組。已釘選的工作空間會保留在 **Pinned** 下，已封存的工作空間則不會分組。`leapmux workspace list --by-repository` 會輸出相同的群組。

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

## 在多部裝置上使用工作空間 {#use-a-workspace-on-several-devices}

在使用您的帳號登入同一個 Hub 的每個瀏覽器與每個 LeapMux Desktop 中，您都會看到相同的工作空間。Hub 會在各裝置間共用手動順序。在每部裝置上，**Workspaces** 與 **Archived** 共用該裝置的 3 個排序選項。若要查看其他裝置對順序所做的變更，請再次選擇 **Manual**。

| 在所有裝置上相同 | 在每部裝置上各自獨立 |
| --- | --- |
| 工作空間及其標題與釘選 | 您正在查看的工作空間、tile 與分頁 |
| 分頁、其標題，以及全部 3 個層級的手動順序 | 您已輸入但未傳送的文字 |
| Tile 及其大小，以及浮動視窗 | [草稿](/docs/workspace/open-a-tab/#drafts) |
| 代理程式、終端機及其輸出 | 側邊欄的 3 個排序選項、篩選條件與群組 |
| [共享記憶](/docs/workspace/shared-memory/) | 已關閉分頁的清單 |

若要在手機或另一台電腦上開啟您電腦上的工作空間，請參閱[使用手機或其他電腦](/docs/machines/phone-and-other-devices/)。

只有您最後使用的視窗會[播放回合結束音效](/docs/workspace/attention/#hear-when-a-turn-ends)。

## 如果發生問題 {#if-something-goes-wrong}

### LeapMux 未確認新的工作空間 {#leapmux-did-not-confirm-the-new-workspace}

當 LeapMux 建立工作空間時，與 Hub 的連線可能會失敗。此時啟動器會顯示錯誤，並保留您的文字。請再次啟動分頁。如果工作空間已經存在，LeapMux 會使用該工作空間，因此不會建立第二個。

如果工作空間開啟時沒有版面配置，請按一下 **Retry Load**。

### 工作空間沒有標題 {#a-workspace-has-no-title}

標題由您的機器保存。已經載入過標題的瀏覽器在離線時仍會繼續顯示該標題；否則，當沒有任何機器在線上時，該項目會顯示分頁的類型與數量，例如「2 agents, 1 terminal」。您仍然可以開啟該工作空間。若要再次看到標題，請啟動您的其中一台機器。

### 已釘選的位置顯示警告 {#a-pinned-location-shows-a-warning}

將滑鼠游標移到該項目上，即可查看已儲存的路徑與原因。然後使用該項目的選單。

| 標籤 | 說明 | 處理方式 |
| --- | --- | --- |
| **Missing** | 資料夾不在已儲存的路徑上。 | 將資料夾放回原處，然後選擇 **Retry**。 |
| **Inaccessible** | LeapMux 無法讀取該資料夾。 | 修正權限，然後選擇 **Retry**。 |
| **Replaced** | 該路徑上是其他資料夾或儲存庫。 | 在該路徑開啟分頁，釘選新項目，然後取消釘選舊項目。 |

Worker 離線時，已釘選的資料夾或 checkout 所在列的右側會顯示 **Offline**。此時仍可取消釘選。如果這部裝置已經識別該位置，您可以將該位置移動到其他已知位置之間。只顯示 **Pinned location** 的釘選項目沒有拖曳控點。請啟動 Worker 以識別該位置，或在該位置開啟分頁。

如果工作空間顯示 **Retry Pin Change** 按鈕，表示 Hub 未確認您上次的釘選或取消釘選操作。按一下該按鈕，即可再次傳送。

### 第二部裝置未顯示變更 {#a-second-device-does-not-show-a-change}

1. 確認兩部裝置使用相同的 Hub 與相同的帳號。
2. 確認兩部裝置顯示相同的工作空間。
3. 在顯示舊狀態的裝置上重新載入頁面，或重新啟動 LeapMux Desktop。

## 相關頁面 {#related}

- [分頁](/docs/workspace/tabs/)：關閉、重新開啟與移動分頁，或將 checkout 移至專屬的工作空間。
- [封存或刪除工作空間](/docs/workspace/archive-and-delete/)：整理舊的工作。
- [Worktree 與分支](/docs/workspace/worktrees-and-branches/)：為每個代理程式提供專屬的儲存庫副本。
- [工作空間與分頁命令](/docs/reference/commands/workspaces-and-tabs/)：透過指令碼建立、列出與封存工作空間。
