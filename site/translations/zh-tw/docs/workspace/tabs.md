---
title: "分頁"
description: "切換、重新命名、關閉、重新開啟與移動工作空間的分頁，以及找回消失的分頁。"
type: docs
weight: 3
source_blob: 6e6fa239f3be1ef846ae0225719944796c15dd61
---

每個分頁顯示一個項目，例如與代理程式的對話或一個檔案。本頁說明如何在工作空間的分頁之間切換，以及如何關閉、重新開啟與移動分頁。若要啟動新的分頁，請參閱[開啟分頁](/docs/workspace/open-a-tab/)。

分頁位於 tile 中。tile 是視窗中的矩形區域，有自己的分頁列，一次顯示一個分頁。若要同時查看多個分頁，請[分割 tile](/docs/workspace/layout/)。

## 分頁的類型 {#types-of-tabs}

| 類型 | 顯示內容 |
| --- | --- |
| 代理程式 | [與程式開發代理程式的對話](/docs/agents/chat/) |
| 終端機 | [Shell](/docs/workspace/terminals/) |
| 瀏覽器 | [您與代理程式使用的即時網頁](/docs/workspace/browser/) |
| 電腦 | [您與代理程式使用的桌面](/docs/workspace/computer/) |
| 檔案 | [檔案或其 Git 差異（唯讀）](/docs/workspace/files-and-diffs/) |
| 圖片 | 代理程式回答中的圖片 |
| Artifact | [報告、示意圖或檔案的單一版本](/docs/workspace/artifacts/) |
| Artifact Group（artifact 群組） | [存放相關 artifact 的資料夾](/docs/workspace/artifact-groups/) |
| Artifacts Library | [您的所有 artifact](/docs/workspace/artifacts/) |
| 用量 | [Token、費用與限額](/docs/agents/usage/)。一個工作空間最多有一個此類型的分頁。 |
| Side Chats（側邊聊天） | [您在代理程式對話之外提出的問題](/docs/agents/side-chats/#find-a-side-chat-again)。一個工作空間最多有一個此類型的分頁。 |
| 共享記憶 | [共用的條目、指示與角色](/docs/workspace/shared-memory/)。一個工作空間最多有一個此類型的分頁。 |
| 自動化 | [已儲存自動化的執行記錄、設定與版本](/docs/automations/runs/) |
| Previous Attempt（先前的嘗試） | [切換代理程式前的對話（唯讀）](/docs/agents/restart-and-fork/#switch-agents-with-failover) |
| 總覽 | [進行中的工作與近期活動](/docs/workspace/attention/#open-overview)。一個工作空間最多有一個此類型的分頁。 |
| 搜尋 | [一次搜尋及其結果](/docs/workspace/search/#compare-searches)。您可以在不同的 tile 中比較多次搜尋的結果。 |

[偏好設定](/docs/preferences/settings/)會在目前視窗的分頁中開啟。在寬螢幕上切換工作空間時，偏好設定仍會顯示在工作空間旁。

## 在分頁之間切換 {#switch-between-tabs}

- **在同一個 tile 中：**\ 按一下分頁。使用 `⇧⌘[` 與 `⇧⌘]` / `Ctrl+Shift+[` 與 `Ctrl+Shift+]`，可前往上一個與下一個分頁。在 LeapMux Desktop 中，`Ctrl+Shift+Tab` 與 `Ctrl+Tab` 也有相同的作用。
- **在歷程記錄中返回與前進：**\ 在 macOS 上按 `⌘[` 與 `⌘]`，在 Windows 與 Linux 上按 `Alt+←` 與 `Alt+→`，或使用標題列中的 **Go Back** 與 **Go Forward**。請參閱[返回與前進](#navigate-back-and-forward)。
- **在其他 tile 或工作空間中：**\ 按一下左側邊欄中的分頁。
- **在手機上：**\ 點按頂端目前分頁的名稱，即可查看此 tile 的分頁。若為其他 tile 的分頁，請開啟左側邊欄。

如果分頁列無法容納所有分頁，請使用滑鼠滾輪捲動分頁列。

在分頁列中，選取的分頁下方會出現一條底線。在側邊欄與手機上的分頁清單中，目前的分頁旁會顯示勾號。

分頁上的圓點表示有您尚未看到的內容。開啟該分頁後，圓點就會消失。

指令碼或代理程式可以[在自己的分頁上顯示狀態](/docs/cli/inside-a-tab/)。如果指令碼或代理程式回報百分比，徽章就會隨著工作進度逐漸填滿。在手機上，點按分頁名稱即可查看圓環所代表的百分比。

將滑鼠指標移至分頁標題或狀態徽章上，即可查看完整標題、狀態與進度。您也可以查看分頁是否已釘選，以及直屬於該分頁的子分頁數量。

在分頁列、分頁清單或側邊欄中，將滑鼠指標移至代理程式分頁的圖示、標題或狀態徽章上。您可以在 **Agent Info** 中查看工作階段的詳細資料，無須切換分頁。若有狀態徽章，卡片也會一併顯示。若要複製某個值，請將滑鼠指標移入卡片，再按一下該值旁的複製按鈕。

如果[子分頁](/docs/workspace/open-a-tab/#open-a-child-tab)與父分頁使用不同的 checkout 或資料夾，側邊欄會在子分頁標題前顯示分支或資料夾圖示。將滑鼠指標移至圖示上，即可查看位置。在未封存的工作空間中，按一下圖示即可開啟該位置的選單。

## 返回與前進 {#navigate-back-and-forward}

LeapMux 會記錄您在各工作空間、分頁與分頁內檢視中造訪過的位置，讓您能依序返回與前進。

### 逐步返回與前進 {#step-back-and-forward}

- **鍵盤：**\ 在 macOS 上按 `⌘[` 與 `⌘]`，或在 Windows 與 Linux 上按 `Alt+←` 與 `Alt+→`。在 macOS 上，位於文字欄位、編輯器與終端機以外的區域時，`⌘←` 與 `⌘→` 也可以返回與前進；`⌃-` 與 `⌃⇧-` 則在任何位置皆可使用。硬體的 `BrowserBack` 與 `BrowserForward` 鍵適用於所有環境，但在 Firefox 中執行 LeapMux 時除外。
- **滑鼠：**\ 按一下滑鼠側邊的返回與前進按鍵。
- **標題列與選單：**\ 按一下標題列中的 **Go Back** 與 **Go Forward**。在 macOS 的 LeapMux Desktop 中，選單列的 **Go** 選單也提供相同的命令。
- **在手機上：**\ 開啟左上角選單以使用 **Go Back**、**Go Forward** 與 **Navigation History…**，或使用分頁清單頂端的 **Go Back** 與 **Go Forward** 箭頭。

### 跳至先前的位置 {#jump-to-an-earlier-place}

在標題列中的 **Go Back** 或 **Go Forward** 上按一下滑鼠右鍵，或按住不放，即可開啟 **Navigation History**，接著按一下任一造訪記錄即可直接跳至該位置。可前進的記錄會顯示在分隔線上方，目前位置旁有勾號，較早的記錄則顯示在下方。當清單超過 8 筆記錄時，頂端會出現篩選欄位。

{{< screenshot src="navigation-history-popover" alt="標題列上的 Go Back 與 Go Forward 箭頭旁開啟了 Navigation History 清單：分隔線上方顯示 Test shell，目前位置勾選了 backoff.go 的 L12-L16 行，下方則顯示 Check retries 與 Telemetry。" caption="在標題列中的 Go Back 或 Go Forward 上按一下滑鼠右鍵，或按住不放，即可跳至最近造訪過的任一位置。" >}}

您也可以開啟[命令選擇區](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)（`⌘K` / `Ctrl+K` 或連按兩次 `Shift`），並從 **Navigation History** 下方選取項目；該區段緊接在需要您處理的項目下方。若要使用鍵盤開啟 **Navigation History** 清單，請在 **Preferences → Keyboard Shortcuts** 中為 **Show Navigation History…**\ 指定按鍵。

{{< screenshot src="command-palette-navigation-history" alt="Command Palette 頂端顯示 Navigation History 區段，其中反白選取了位於 Payments #L12-L16 的 backoff.go，後面接著 Check retries 與 Telemetry，下方則是 Workspaces and tabs 與 Commands。" caption="最近造訪過的位置會顯示在命令選擇區頂端，並附上所屬的工作空間與分頁內位置。" >}}

### 歷程記錄會還原的內容 {#what-history-restores}

- **工作空間、分頁與草稿：**\ 返回或前進時，LeapMux 會切換工作空間、開啟草稿，並將焦點移至您曾造訪的分頁。如果目標分頁已經顯示在另一個分割的 tile 中，LeapMux 會將焦點移至該 tile，並在其周圍短暫顯示醒目外框。
- **分頁內的位置：**\ 歷程記錄會還原您在分頁內的位置，包括聊天的捲動位置與跳移位置、檔案位置（路徑、選取的行、差異與捲動位置）、artifact 群組中的檔案、用量檢視，以及選取的側邊聊天。若只想回到目前聊天中開始跳移之前的位置，請使用 **Go Back in Chat**（`⌥⌘B` / `Ctrl+Alt+B`）。
- **瀏覽器分頁：**\ 當[瀏覽器分頁](/docs/workspace/browser/)取得焦點時，返回或前進會先在該網頁自身的歷程記錄中移動。當網頁到達歷程記錄的起點或終點時，下一步就會繼續沿著 LeapMux 的歷程記錄移動。

### 僅保留於各視窗本機 {#local-to-each-window}

導覽歷程記錄僅保留在各個視窗與網頁瀏覽器 profile 的本機中，不會跨裝置同步。LeapMux 最多會在記憶體中保留 100 筆造訪記錄，並在該視窗重新載入頁面時保留最近 50 筆記錄。

## 分頁通知 {#tab-notifications}

在代理程式或終端機分頁上按一下滑鼠右鍵，然後開啟 **Notifications**，即可選擇 LeapMux 針對該分頁提醒您的方式：

- **Normal：**\ 顯示未讀圓點、將項目加入[更新清單](/docs/workspace/attention/)、播放回合結束音效，以及顯示終端機的桌面警示。您在應用程式中開啟的分頁，包含子分頁在內，一開始都會採用此模式。
- **Delegated to Parent：**\ 適用於[子分頁](/docs/workspace/open-a-tab/#open-a-child-tab)。在父分頁運作期間，不會顯示未讀圓點、更新清單項目與終端機的桌面警示，也不會播放回合結束音效。如果子分頁正在等待核准要求或問題的回覆，而父分頁停止或持續閒置，LeapMux 就會向您顯示該要求或問題。在該分頁中傳送訊息或輸入文字，會將該分頁切換回 **Normal**。將分頁移至最上層，或在未一併移動父分頁的情況下將分頁移至其他工作空間，也會將該分頁切換為 **Normal**。
- **Muted：**\ 不發出該分頁的任何通知，包含核准要求與該分頁透過 `leapmux notify` 傳送的訊息，直到您再次變更模式為止。[關於共享記憶、角色或啟動預設值的審查卡片或提問](/docs/workspace/attention/#review-changes-to-memory-roles-and-launch-defaults)以及等待回應的[自動化執行](/docs/automations/runs/#notifications-and-attention)仍會顯示在清單中，因為只有您能審查或回應這些項目。

在側邊欄與分頁列中，已靜音的分頁會在標題旁顯示畫有斜線的鈴鐺。已委派的分頁則會在標題旁顯示返回箭頭。

## 重新命名分頁 {#rename-a-tab}

按兩下代理程式或終端機分頁，輸入名稱，然後按 `Enter`。其他分頁的名稱取自其顯示的內容，因此無法重新命名。

新的代理程式分頁會使用自動產生的名稱，例如 `Agent Gabe`。代理程式儲存計畫時，分頁會改用該計畫的標題。LeapMux 絕不會變更您輸入的名稱。

## 釘選分頁 {#pin-a-tab}

釘選分頁可將分頁保留在清單最前面，並防止分頁被關閉。在分頁列或左側邊欄中的分頁上按一下滑鼠右鍵，然後選取 **Pin Tab**。您也可以在 **Preferences → Keyboard Shortcuts** 中為 **Toggle Pin Tab** 指定按鍵。

- **排序：**\ 在手動順序中，釘選分頁會將該分頁放到同一層級已釘選分頁的最後。自動排序仍會套用於每組分頁內。
- **較窄的 tile：**\ 一般寬度的 tile 會在釘選圖示旁顯示完整的分頁標題。僅顯示圖示的較窄 tile 會同時顯示分頁圖示與釘選圖示。
- **關閉保護：**\ 釘選的分頁會隱藏 **×**，忽略滑鼠中鍵與 `Delete`，並停用分頁選單中的 **Close**。只要其中仍有釘選的分頁，LeapMux 也會拒絕關閉父分頁、tile、浮動視窗或 worktree，而且自動化的[自動清理](/docs/automations/runs/#cleanup-of-old-runs)會保留分頁已釘選的執行。**Close All Viewers** 會略過已釘選的檢視器分頁。刪除工作空間時，其中釘選的分頁也會關閉。
- **移動分頁：**\ 使用 **Move to Tile**、將側邊欄中該分頁的列拖曳到另一個工作空間，或在關閉 tile 時選取 **Move Tabs**。該分頁在新的 tile 中仍會保持釘選狀態。

若要取消釘選分頁，請在分頁上按一下滑鼠右鍵並選取 **Unpin Tab**，或按您為 **Toggle Pin Tab** 指定的按鍵。您即可再次關閉該分頁。在手動順序中，該分頁會移至未釘選分頁的最前面。

您無法釘選或取消釘選已封存工作空間的分頁。請先取消封存該工作空間。

## 關閉分頁 {#close-a-tab}

按一下分頁上的 **×**，或在分頁上按一下滑鼠中鍵。您也可以按 `⌘W` / `Ctrl+W`，但網頁瀏覽器可能會使用此按鍵關閉自己的頁面。

分頁關閉時，其代理程式或 shell 會停止。您的檔案會留在磁碟上。電腦分頁的虛擬桌面會隨分頁一起結束。其中的應用程式也會結束，您會失去應用程式中未儲存的工作。

在下列情況下，LeapMux 會先詢問您：

| 對話方塊 | 開啟時機 |
| --- | --- |
| **Close Tab** | 代理程式仍在工作，或終端機仍在執行程式。或者，電腦分頁有虛擬桌面或錄影。 |
| **Close Last Tab** | 該分頁是 worktree 的最後一個分頁，或是分支的最後一個分頁，且該分支含有可能會遺失的工作成果。請參閱[關閉 checkout 的最後一個分頁](/docs/workspace/close-and-delete-worktrees/#close-the-last-tab-of-a-checkout)。 |
| **Close Tabs** | 該分頁有[子分頁](/docs/workspace/open-a-tab/#open-a-child-tab)，或您要關閉的 tile 中有分頁。 |

{{< screenshot src="busy-tab-close-dialog" alt="Close Tab 對話方塊，顯示文字「This agent is still working. Closing the tab stops it.」，以及 Cancel 與 Close Anyway 按鈕" caption="在停止正在工作的代理程式之前，LeapMux 會先詢問您。" >}}

在前兩個對話方塊中，**Close Anyway** 需要再按一下才會執行，以免您意外關閉分頁。

您無法關閉已封存工作空間的分頁。請先取消封存該工作空間。

## 重新開啟已關閉的分頁 {#reopen-a-closed-tab}

若要重新開啟您最後關閉的分頁，請使用下列其中一種方式：

- 開啟分頁列的箭頭選單，然後選擇 **Reopen Closed Tab**。
- 在分頁上按一下滑鼠右鍵，然後選擇 **Reopen Closed Tab**。
- 按 `⇧⌘T` / `Ctrl+Shift+T`。網頁瀏覽器會保留此按鍵，因此在瀏覽器中請使用選單。
- 按一下訊息中的 **Undo**。該訊息會在您關閉分頁後顯示 5 秒。只有在 LeapMux 未顯示對話方塊就關閉分頁時，才會顯示此訊息。

重複此操作，即可重新開啟在此之前關閉的分頁。每個瀏覽器都有自己的清單：每個工作空間最後關閉的 20 個分頁，最多保留 30 天。

| 已關閉的分頁 | 恢復的內容 |
| --- | --- |
| 代理程式 | 原本的對話，並使用相同的資料夾 |
| 已結束的[自動化執行](/docs/automations/runs/#what-belongs-to-a-run-and-when-it-ends)的代理程式 | 對話。您傳送訊息後，代理程式的程式才會啟動。 |
| 沒有對話的代理程式 | 具有相同設定的草稿 |
| 終端機 | 相同資料夾中的新 shell，不包含先前的輸出 |
| 瀏覽器 | 相同的網址 |
| 檔案、圖片或 artifact | 相同的檢視 |
| Artifact 群組 | 該群組的圖庫 |
| 共享記憶或總覽 | 原本的檢視與最初選取的項目 |
| 自動化 | 已儲存自動化的執行記錄 |
| Previous Attempt（先前的嘗試） | 原本的對話（如果仍可存取） |
| 搜尋 | 新的搜尋，查詢欄位為空白 |
| 父分頁及其子分頁 | 全部分頁，並維持原本的群組 |

當分頁的機器離線時，LeapMux 無法重新開啟該分頁。如果您在關閉分頁時一併刪除了其 worktree，清單就不會包含該分頁。

## 移動分頁 {#move-a-tab}

分頁順序由側邊欄決定，由上往下排列，包含已收合群組中的子分頁。每個 tile 都會依此順序顯示自己的分頁，且所有已釘選的分頁一律排在最前面。因此，在分頁列中，已釘選的子分頁可能會出現在其父分頁之前。手機上的分頁清單也採用相同的順序。

草稿會留在您開啟草稿的分頁旁，在側邊欄中沒有對應的列。從草稿開啟分頁後，新的分頁會在側邊欄中取得自己的列。

| 目的 | 操作 |
| --- | --- |
| 變更順序 | [為 Tabs 選擇 Manual](/docs/workspace/workspaces/#arrange-the-rows)。將側邊欄中的列拖曳到同一個父分頁下或同一個位置中另一列的上緣或下緣。已釘選與未釘選的分頁須保持分開。 |
| 在清單中移動父分頁及其子分頁 | 拖曳父分頁。另一個父分頁之後的放置線會顯示在該父分頁所有子分頁的下方。 |
| 將分頁設為子分頁 | 將分頁拖曳到代理程式或終端機的中央，出現 **Make Child of** 與標題時再放開。 |
| 移至不同的 tile 或浮動視窗 | 在分頁上按一下滑鼠右鍵，選擇 **Move to Tile**，然後依位置與目前的分頁選取目標。若要新增目標，請先[分割 tile](/docs/workspace/layout/)。側邊欄的順序不會改變。 |
| 移至其他工作空間 | 將側邊欄中該分頁的列拖曳到目標工作空間上。移動後請檢查父子分頁關聯。 |

在手機上，點按頂端目前的分頁，然後選擇 **Arrange in Sidebar**。拖曳右側的拖曳控點即可調整順序。按住分頁即可開啟其選單。使用鍵盤時，將焦點移至側邊欄中的一列，然後按 `⌥↑` 或 `⌥↓` / `Alt+↑` 或 `Alt+↓`。按 `Esc` 可取消拖曳。

### 將 checkout 移至專屬的工作空間 {#move-a-checkout-to-its-own-workspace}

如果一個工作空間包含兩項工作，可以將其中一個 checkout 移至專屬的工作空間。開啟側邊欄中該 checkout 的 **`⋯`** 選單，然後選擇下列其中一項：

- **Move Checkout to New Workspace** 會將該 checkout 的所有分頁移至新的工作空間，並開啟該工作空間。新工作空間的標題為分支名稱；如果 checkout 位於預設分支，或不在任何分支上，則為儲存庫資料夾的名稱。
- **Archive Checkout Tabs…** 也會移動這些分頁，接著封存新的工作空間。這些分頁中的代理程式與終端機會停止。

只有在工作空間還包含其他位置的分頁時，選單才會提供這些命令。如果 LeapMux 無法移動某個分頁，會出現訊息，說明有多少個分頁未移動。此時新的工作空間仍會開啟，但 LeapMux 不會將其封存。

在命令列中，`leapmux workspace move-checkout <workspace> <path>` 會移動 checkout 的分頁。若要封存新的工作空間，請加上 `--archive`。

## 如果發生問題 {#if-something-goes-wrong}

### 順序已變更 {#the-order-changed}

LeapMux 會在 Hub 確認之前先顯示移動結果。如果 Hub 拒絕某次移動，LeapMux 會還原原本的順序，並保留之後仍可套用的移動。如果畫面上顯示「The order changed」（順序已變更），請檢查各列並再次移動分頁。

如果 Hub 未確認某次移動，請先檢查目前的順序再重試。如果是移動 checkout，請檢查兩個工作空間以及父子分頁關聯。當 LeapMux 無法確認每一項變更時，會讓新的工作空間保持開啟。

在 LeapMux 檢查草稿所屬的 tile 期間，您可以繼續編輯草稿（請參閱[草稿](/docs/workspace/open-a-tab/#drafts)）。

### 位置沒有拖曳控點 {#a-location-has-no-grip}

您的裝置會透過加密連線向 Worker 查詢，以識別每個 checkout 或資料夾。Hub 依 ID 儲存順序，不需要知道路徑。如果 Worker 離線，您只能移動這部裝置已知的位置。請啟動 Worker 以識別其他位置。如果已釘選的位置仍顯示警告，請參閱[已釘選的位置顯示警告](/docs/workspace/workspaces/#a-pinned-location-shows-a-warning)。

### 分頁消失 {#a-tab-is-gone}

請依照下列順序檢查可能的原因：

1. **分頁位於其他工作空間中。**\ 在左側邊欄中，查看其他工作空間之下是否有該分頁。
2. **分頁位於其他 tile 或浮動視窗中。**\ 按一下側邊欄中該分頁的項目，即可前往該分頁。
3. **您關閉了分頁。**\ 在您關閉分頁的裝置上，選擇 **Reopen Closed Tab**。如果是代理程式或指令碼關閉了分頁，該分頁就不在清單中。在相同的資料夾中啟動新的代理程式，並[繼續原本分頁的工作階段](/docs/agents/restart-and-fork/)。
4. **工作空間已封存。**\ 在 **Archived** 區段中尋找該工作空間，並取消封存。

### 分頁的機器已離線 {#the-machine-of-a-tab-is-offline}

您可以關閉分頁。此時 LeapMux 不會詢問任何問題，因為 LeapMux 無法檢查代理程式或檔案。機器再次連線時，代理程式或 shell 就會停止。

## 相關頁面 {#related}

- [Tile 與浮動視窗](/docs/workspace/layout/)：同時查看多個分頁。
- [開啟分頁](/docs/workspace/open-a-tab/)：啟動器、新分頁的資料夾、子分頁與草稿。
- [工作空間與分頁命令](/docs/reference/commands/workspaces-and-tabs/)：透過指令碼移動與關閉分頁。
