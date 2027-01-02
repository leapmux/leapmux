---
title: "搜尋"
description: "在所有機器上搜尋聊天、程式碼、artifact、共享記憶、審查評論草稿與自動化，或在任何已開啟的分頁中尋找文字。"
type: docs
weight: 15
source_blob: 8c4f9f535b000a303dcc45ad2cd082d78f7925ce
---

LeapMux 會在每個 Worker 上為您的聊天、artifact 與工作空間程式碼建立索引，並在每個 Worker 上直接搜尋共享記憶、審查評論草稿與自動化。本頁說明如何開啟全域搜尋、將搜尋面板停靠在 tile 旁、在單一分頁中尋找文字、撰寫查詢篩選條件，以及管理本機索引。

## 開啟全域搜尋 {#open-global-search}

在 macOS 上按 `⇧⌘F`，或在 Windows 與 Linux 上按 `Ctrl+Shift+F`，即可開啟 **Global Search**。在 Windows 與 Linux 上，如果終端機已取得焦點，`Ctrl+Shift+F` 會改用於終端機內尋找。

您也可以透過另外兩種方式開啟 **Global Search**：

- 開啟[命令選擇區](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)（`⇧⌘P` / `Ctrl+Shift+P`），輸入任何文字，然後選取 **Search Everything for “…”**。
- 在手機或較窄的螢幕上，點按頂端列中的 **Search** 按鈕。

**Global Search** 預設的搜尋範圍為 **This workspace**。將範圍切換器改為 **Everywhere**，即可跨所有工作空間與在線上的 Worker 進行搜尋。

- 使用分類分頁（**All**、**Chats**、**Files**、**Artifacts**、**Memory**、**Reviews**、**Automations**），只顯示單一類型的結果。**Chats** 包含已開啟分頁先前容錯移轉的嘗試記錄（標示為 **Earlier attempt**），**Reviews** 則會比對檔案、差異、引用內容、artifact、聊天、終端機與附件檔案名稱中的評論草稿。
- 透過範圍切換器旁的選單，依 Worker 篩選結果，或在 **Best match** 與 **Newest** 排序之間切換。
- 使用 `↑` 與 `↓` 在結果之間移動，並在預覽窗格中查看內容。
- 按 `Enter` 開啟選取的結果。按 `⌘Enter` / `Ctrl+Enter`，或按一下 **Dock Search**，即可將結果移至 tile 旁的停靠面板中。

### 比較多次搜尋的結果 {#compare-searches}

在全域搜尋或停靠面板中按一下 **Open in Tab**，即可將查詢及其篩選條件複製到搜尋分頁。使用另一個查詢重複此操作，再將這些分頁放在不同的 tile 中。每個分頁都會保留各自的搜尋結果與選取項目。重新載入視窗會清除查詢與搜尋結果。

### 將搜尋面板停靠在 tile 旁 {#dock-search-beside-your-tiles}

停靠的 **Search** 面板只保留在目前視窗中，不會變更其他裝置上的版面配置。

- 拖曳停靠面板旁的分隔線，即可調整其大小。
- 按一下 **Previous** 與 **Next**（或按 `Shift+F4` 與 `F4`），即可依序瀏覽結果，同時在清單旁保持目前的檔案、聊天或 artifact 開啟。
- 按一下 **Close**，即可隱藏停靠面板。

## 在單一分頁中尋找 {#find-inside-one-tab}

在 macOS 上按 `⌘F`，或在 Windows 與 Linux 上按 `Ctrl+F`，即可在目前分頁中開啟窗格內 **Find** 列。在 Windows 與 Linux 上，如果終端機已取得焦點，`Ctrl+F` 會直接送往終端機；此時請按 `Ctrl+Shift+F`，在該終端機中開啟 **Find** 列。

每種分頁類型都會保留各自的 Find 列與比對切換選項（**Case**、**Whole Word** 與 **Regex**）：

- **聊天：**\ 在 Worker 上搜尋完整的對話記錄，包括尚未載入捲動檢視的訊息與已摺疊的工具輸出。捲動軌道上會顯示符合位置的刻度標記；按一下 **Search Everywhere**，即可將目前的查詢轉交給 **Global Search**。
- **檔案：**\ 在 Worker 上搜尋整個檔案，並醒目提示可見的符合項目。對於超過 1 MiB 的檔案，跳轉至較遠的符合項目時，只會載入該項目周圍附有行號的片段，無須下載整個檔案。
- **Artifact：**\ 搜尋轉譯後的預覽，以及文字或程式碼原始碼檢視，包括儲存在二進位 artifact 中的有效 UTF-8 文字。從 **Global Search** 開啟歷史版本時，會保持釘選在該確切版本，不會跳轉至最新版本。
- **終端機：**\ 搜尋目前終端機的回捲緩衝區與可見內容，且不會讓 Find 輸入框失去焦點。

## 查詢語法 {#query-syntax}

一般字詞會跨所有已建立索引的類別進行比對。加上運算子即可縮小查詢範圍：

| 運算子 | 範例 | 比對對象 |
| --- | --- | --- |
| `"..."` | `"connection refused"` | 完全相符的片語 |
| `-term` | `oauth -mock` | 排除包含 `term` 的項目 |
| `type:` | `type:chat`、`type:code`、`type:artifact` | 單一類別（`chat`、`code`、`artifact`、`memory`、`review`、`automation`） |
| `in:` / `part:` | `in:tool_output`、`part:prompt` | 聊天對話記錄中的特定部分（`prompt`、`reply`、`thinking`、`plan`、`tool_call`、`tool_output`、`error`、`notification`） |
| `is:closed` | `retryDelay is:closed` | 包含在 7 天保留期間內仍留存的已關閉代理程式對話記錄 |
| `is:archived` | `migration is:archived` | 包含已封存的工作空間與分頁 |
| `versions:all` | `design versions:all` | 搜尋 artifact 的所有歷史版本，而非僅限最新版本 |
| `path:` | `path:backend/internal/` | 符合該路徑或 glob 模式的檔案 |
| `lang:` | `lang:go` | 以該程式語言撰寫的檔案 |

若要將結果限定在單一 Worker，請使用範圍切換器旁的 **All Workers** 選單。含有一般冒號的字詞（例如 `http://localhost:4327` 或 `std::vector`）會維持為字面搜尋詞。

### 多語言與程式碼搜尋 {#multilingual-and-code-search}

LeapMux 會對 9 種語言進行斷詞與詞幹還原：英文、德文、西班牙文、法文、葡萄牙文、韓文、日文、簡體中文與繁體中文。LeapMux 也會拆分 camelCase 與 snake_case 識別字，因此搜尋 `retry` 可同時比對 `retryDelay` 與 `retry_delay`，像 `연결 retryDelay` 這類混合查詢也無須額外語法即可使用。

## 管理索引與隱私權 {#manage-indexes-and-privacy}

每個 Worker 都會在自己的資料目錄中建立並儲存本機搜尋索引（`search.db` 與 `search-code.db`）。Hub 絕不會看到您的搜尋查詢、結果或索引內容。如需儲存與清除保障的說明，請參閱[信任模型](/docs/security/trust-model/)。

開啟 **Preferences → Search** 即可查看索引狀態、調整個別 Worker 的磁碟配額、暫停或繼續背景索引、遺忘已建立索引的資料夾、重建索引，或清除某個 Worker 上的所有本機搜尋資料。

您也可以在命令列使用 `leapmux search` 執行相同的搜尋與索引控制作業。請參閱[搜尋命令](/docs/reference/commands/search/)。
