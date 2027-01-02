---
title: "檔案與差異"
description: "查看代理程式變更的內容、比較檔案的各個版本、將特定行連同評論傳回給代理程式，以及預覽 Markdown、圖片與 HTML。"
type: docs
weight: 8
source_blob: f13d0de58103e759800523c9cee9936c7da5a5c7
---

右側邊欄的 **Files** 區段會顯示目前分頁的資料夾，該資料夾位於執行該分頁的機器上。您可以在此區段查看代理程式變更的內容、閱讀檔案，並將特定行連同評論傳回給代理程式。

您無法在此編輯檔案。請要求代理程式編輯，或在[終端機分頁](/docs/workspace/terminals/)中使用編輯器。

## 查看代理程式變更的內容 {#see-what-an-agent-changed}

1. 選取代理程式的分頁。**Files** 隨即顯示該代理程式的資料夾。
2. 在區段頂端選擇 **Changes**。清單會顯示與最後一個提交不同的每個檔案，以及每個新檔案。
3. 按一下檔案。檔案會在分頁中開啟，顯示最後一個提交（`HEAD`）與磁碟上檔案之間的差異。
4. 按一下 **Split** 可並排查看兩個版本，按一下 **Unified** 則可在單一欄中查看。**Preferences → Appearance → Diff view** 可設定之後開啟的差異所使用的版面配置。

{{< screenshot src="file-browser-diff" alt="套用 Changes 篩選條件的 Files 區段，列出 3 個已變更的檔案，以及新增與刪除的行數。旁邊開啟了 backoff.go 的差異。" caption="Changes 篩選條件會列出與最後一個提交不同的檔案。按一下檔案即可開啟差異。" >}}

差異會隨著檔案更新：當代理程式再次變更檔案時，已開啟的分頁會顯示新版本。

若要從頭到尾審查變更，包括提交在內，請參閱[審查變更並傳送評論](/docs/guides/review-a-change/)。

### 已暫存與未暫存的變更 {#staged-and-unstaged-changes}

您在區段頂端選擇的篩選條件，會決定按一下檔案後開啟的內容。**Branch** 與 **Changes** 會即時顯示檔案數量：

| 篩選條件 | 清單中的檔案 | 按一下後開啟的內容 |
| --- | --- | --- |
| **All** | 所有檔案 | 磁碟上目前的檔案 |
| **Branch** | 與基礎分支不同的檔案，包括提交、未提交的變更與新檔案 | 分支起始時的版本與磁碟上檔案的比較 |
| **Changes** | 有未提交變更的檔案，以及新檔案 | `HEAD` 與磁碟上檔案的比較 |

當儲存庫有已暫存的變更時，**Changes** 會在篩選列下方顯示 **All**、**Staged** 與 **Unstaged** 按鈕。選擇 **Staged** 只會顯示已暫存的檔案，並開啟 `HEAD` 與已暫存副本的比較；選擇 **Unstaged** 只會顯示未暫存的檔案，並開啟 `HEAD` 與磁碟上檔案的比較。

在分頁中，**Base** 會顯示分支起始時的版本，**HEAD** 會顯示最後提交的版本，**Working** 則會顯示磁碟上的檔案。

當檔案同時有已暫存與未暫存的變更時，會多出兩個按鈕。**vs Working** 會比較 `HEAD` 與磁碟上的檔案。**vs Staged** 會比較 `HEAD` 與已暫存的副本，也就是下一個提交會包含的內容。

{{< screenshot src="file-browser-split-diff" alt="Split 檢視中的差異。上方的工具列顯示 Base、HEAD、Working、Unified、Split、vs Working、vs Staged 與 Mark Viewed。" caption="檔案上方的按鈕可選擇版本、版面配置與比較對象。" >}}

### 分支的所有變更 {#everything-that-a-branch-changes}

如果代理程式會提交其工作成果，請選擇 **Branch**。清單上方的文字會顯示檔案數量與基礎分支，例如 **4 changed since main**。按一下該文字，即可[選擇其他基礎分支](/docs/guides/review-a-change/#choose-the-base-branch)。

- 差異上方的 **Mark Viewed** 可用來標記您已讀過的檔案。此標記只對檔案目前的內容有效。檔案再次變更後，其分頁會顯示 **Changed since last review**，而 **Since Last Review** 只會顯示這項變更。
- **Branch** 與 **Changes** 預設都會以 **Tree View** 開啟，並共用 **Tree View** / **Flat List** 切換狀態。在 **Branch** 中，**Sort By → Review Risk** 會依適合審查的順序排列檔案：先是資料庫 schema 與 API 定義，接著是建置檔案與套件鎖定檔，然後是原始碼、測試與文件。
- 選取內容後，工具列中的 **Comment** 可撰寫含 Markdown 與選用附件的評論草稿，適用於差異（可同時選取刪除的行與新增的行）、原始碼檔案、轉譯後的 Markdown、HTML 預覽、artifact、聊天訊息或終端機輸出。程式碼與差異的評論會行內顯示在受評論的行下方；轉譯後文字、artifact 與聊天訊息的評論則會以醒目提示與圖釘顯示。針對終端機輸出的評論只會顯示在 **Drafts** 中。在標題列或檔案下方開啟 **Drafts**，即可篩選草稿、跳至對應位置、編輯內容，或將草稿傳送給所選的代理程式。針對程式碼行的評論會顯示在包含這些行所屬版本的每個檢視中。例如，在與磁碟上的檔案比較的差異中，針對新增行的評論也會顯示在 **Working** 中。未儲存評論的編輯器遵循相同的規則，並會保留其中的文字。如果評論對應的行不再包含您所評論的文字（例如代理程式編輯檔案之後），評論會留在原本的行，並顯示 **Anchor moved** 和您所評論的文字。檔案開啟期間，**Drafts** 也會顯示相同的徽章。當檢視無法顯示某則評論時，檔案下方的列會說明原因：**1 comment in another version**、**1 comment on a line not shown here** 或 **1 comment past the shown part**。未儲存的評論在該處顯示為 **1 unsaved comment**。按一下該處的 **Show**，即可前往該評論。

您的已檢視標記屬於分支，而評論草稿則跨工作空間的每個分頁保留，包括 Git 以外的資料夾與處於 detached HEAD 狀態的 checkout。您可以在每部裝置上看到這些標記與草稿，`leapmux git review` 使用的也是相同的分支評論與標記。在其他裝置上或命令列中所做的變更會立即顯示。將檔案標記為已檢視仍需要已簽出的分支，因此處於 detached HEAD 狀態時會停用 **Mark Viewed**。

{{< screenshot src="branch-review-comments" alt="套用 Branch 篩選條件的 Files 區段，顯示 3 changed since main 與 1 of 3 viewed；旁邊開啟了 backoff.go 的差異，其中包含 Mark Viewed、第 18-19 行的審查評論草稿，以及 Send 2 Comments 按鈕。" caption="Branch 會列出分支上變更的每個檔案、追蹤 Viewed 標記，並暫存審查評論草稿以便一併傳送。" >}}

## 將特定行傳送給代理程式 {#send-lines-to-an-agent}

1. 在檔案或差異的行號上向下拖曳，即可選取整行。您也可以選取部分文字。
2. 按一下隨即出現的小型工具列中的 **Quote**。若要查看哪個代理程式會收到這些行，請先將滑鼠游標移到該按鈕上。
3. composer（聊天下方的訊息輸入框）現在會包含路徑、行號與這些行。在下方輸入評論，然後傳送訊息。

LeapMux 會選擇顯示在螢幕上，並在相同 checkout（也就是儲存庫的同一份副本）中工作的代理程式。如果沒有這樣的代理程式，則會選擇您最後使用的代理程式。

同一個工具列中的 **Paste into Chat** 會插入相同的文字，但不加上引用標記。**Copy** 會將文字複製到剪貼簿。

若要詢問這些行的相關問題，而不傳送訊息給代理程式，請按一下 **Ask in Side Chat…**。[側邊聊天](/docs/agents/side-chats/)會在這些行下方開啟。

{{< screenshot src="side-chat-inline" alt="Go 檔案的差異，兩個新增的行下方有一個側邊聊天，顯示兩個問題及其回答，以及用來追問的輸入欄位。" >}}

若要提及整個檔案，請開啟其 **`⋯`** 選單，然後選擇 **Mention in Chat**。這會將路徑加入您的訊息，例如 `@src/app.ts`。

## 尋找檔案 {#find-a-file}

在檔案清單上方的搜尋方塊中輸入文字，即可在 **All**、**Branch** 或 **Changes** 中依檔案名稱或路徑篩選。在 **All** 中搜尋時，也會找到未展開資料夾中相符的檔案；按 `Escape` 可清除篩選條件。

每當代理程式完成一個回合，LeapMux 都會重新讀取資料夾。若要在其他時間讀取，請按一下 **Refresh**（`⌘R` / `Ctrl+R`）。

區段標題列中的圖示提供其他功能：

- **Locate Active File** 會在樹狀結構中顯示目前分頁的檔案。
- **Collapse All** 會收合所有資料夾。
- **Hide Hidden Files** 與 **Show Hidden Files**（`⇧⌘H` / `Ctrl+Shift+H`）會隱藏與顯示 `.env` 等檔案。LeapMux 預設會顯示這些檔案。
- **Sort By** 會依名稱、變更日期、大小、類型或（在 **Branch** 中）**Review Risk** 排序檔案。
- **Tree View** 與 **Flat List** 會切換 **Branch** 與 **Changes** 的版面配置，並在兩個分頁之間記住您的選擇。

代理程式可以有[多個資料夾](/docs/agents/start-an-agent/)。此時，您可以使用樹狀結構上方的選單，選擇 **Files** 要顯示的資料夾。

圖示的顏色表示檔案的狀態。綠色是新檔案或已暫存的檔案，琥珀色是已變更的檔案，紅色則是合併衝突。名稱旁的數字是變更的數量：`+16 -9 *1` 表示新增 16 行、刪除 9 行，以及 1 個新檔案。

如果資料夾包含超過 256 個項目，則只會顯示依名稱排序的前 256 個。

### 檔案或資料夾的動作 {#actions-on-a-file-or-a-folder}

每一列的 **`⋯`** 選單提供下列動作：

- **Mention in Chat** 會將路徑加入您傳送給代理程式的訊息。
- **Open as Child Tab…** 會在側邊欄中，將檔案開啟在另一個分頁之下。
- **Open a Terminal Tab Here** 會在該資料夾中啟動 shell。
- **Copy Path** 與 **Copy Relative Path** 會複製路徑。
- **Download** 會將檔案儲存到您的裝置。LeapMux Desktop 則改為提供 **Save As…** 與 **Save to Downloads**。

{{< screenshot src="file-context-menu" alt="Files 區段中檔案的選單，顯示檔案大小與變更日期、Mention in Chat、Open as Child Tab、Copy Path、Copy Relative Path 與 Download。" caption="檔案的選單也會顯示檔案大小與最後變更的時間。" >}}

## 閱讀檔案 {#read-a-file}

| 類型 | 顯示內容 | 限制 |
| --- | --- | --- |
| 文字與程式碼 | 帶有行號與色彩的文字 | 前 1 MiB，且最多 16,384 行 |
| Markdown | **Rendered View**、**Side-by-Side View** 或 **Source View** | 前 1 MiB |
| 圖片 | 可以縮放與移動的圖片 | 5.25 MiB |
| SVG | 圖片、原始碼，或兩者 | 5.25 MiB |
| HTML | **Preview** 或 **Source** | 預覽為 10 MiB |
| 其他任何檔案 | 下載按鈕，以及用來顯示位元組內容的 **Show Anyway** | |

如果一行超過 1,000 個字元，LeapMux 會截斷其後的內容。按一下截斷處的按鈕，即可顯示該行的其餘內容。

{{< screenshot src="file-viewer-markdown" alt="並排檢視中的 README 檔案，左側是轉譯後的文字，右側是 Markdown 原始碼。右上方的 3 個圖示可切換檢視。" caption="使用 3 個圖示，可以將 Markdown 或 SVG 檔案切換為轉譯檢視、並排檢視或原始碼檢視。" >}}

在 **Rendered View** 與 **Side-by-Side View** 中，包含兩個以上標題的長篇 Markdown 檔案會在右上方顯示一個浮動的 **Contents** 面板。捲動時面板會醒目顯示目前的區段，按一下即可直接跳至該標題。在較寬的窗格中，面板開啟時預設為展開狀態，按一下 **Minimize Table of Contents** 會將面板收合為 **Show Table of Contents** 圖示按鈕，並為其他檔案記住您的選擇。在較窄的窗格中，面板預設為收合狀態。

若要縮放圖片，請按住 `⌘` 或 `Ctrl` 並轉動滑鼠滾輪，或以兩指縮放。拖曳即可移動圖片。

### HTML 檔案 {#html-files}

HTML 檔案開啟時，頁面不會執行指令碼。按一下 **Run Preview**，即可在隔離的預覽中執行簡單的指令碼。檔案變更時，LeapMux 會停止指令碼並顯示新版本。

預覽只支援部分 HTML 與 CSS。若要查看完整的頁面，請按一下地球圖示 **Open in Offline Browser Tab**。頁面隨後會在真正的瀏覽器中執行，但沒有網路連線。該頁面是當時的副本，不會反映之後的變更。若為需要伺服器的頁面，請在[瀏覽器分頁](/docs/workspace/browser/)中開啟您的開發伺服器。

## 保留檔案的版本 {#keep-a-version-of-a-file}

檔案頂端的 **Save as Artifact** 會將內容儲存為 [artifact](/docs/workspace/artifacts/)。artifact 會保留您儲存的每個版本，在檔案變更或消失後也一樣。在差異中，請先按一下 **Working** 或 **HEAD**，因為 LeapMux 會儲存檔案的單一版本，而不是差異。

## 如果發生問題 {#if-something-goes-wrong}

- **沒有篩選條件：**\ 資料夾不在 Git 儲存庫中。如果您在啟動器中選擇了資料夾，但尚未開啟分頁，請先按一下 **Refresh**。
- **看不到最近的變更：**\ 按一下 **Refresh**。
- **想將已暫存的副本當作檔案閱讀：**\ 沒有按鈕可以顯示該副本。在終端機分頁中執行 `leapmux file open <path> --view-mode staged`。
- **檔案在其分頁開啟時消失：**\ 讓分頁保持開啟。檔案恢復後，分頁會再次顯示該檔案。
- **需要取得已關閉代理程式的 Scratch 資料夾中的檔案：**\ 按一下 **New Agent**，開啟資料夾選單，然後選擇 **Previous Scratch Folders**。選擇該資料夾並開啟代理程式。**Files** 隨即顯示該資料夾。

## 相關頁面 {#related}

- [審查變更並傳送評論](/docs/guides/review-a-change/)：從差異到提交的過程。
- [Worktree 與分支](/docs/workspace/worktrees-and-branches/)：每個代理程式的變更所在位置，以及如何推送這些變更。
- [Artifact](/docs/workspace/artifacts/)：儲存、比較與引用成果。
