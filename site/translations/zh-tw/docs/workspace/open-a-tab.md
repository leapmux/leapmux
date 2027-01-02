---
title: "開啟分頁"
description: "在新分頁中開啟代理程式、終端機或網頁：使用啟動器、選擇資料夾、將分頁歸入其父分頁之下，以及找回草稿。"
type: docs
weight: 2
source_blob: fcc2025d52131ba8e489304317a1402f22fd2257
---

新的代理程式、終端機或網頁會在專屬的分頁中啟動。本頁說明如何開啟分頁、分頁會在哪個資料夾中啟動，以及如何將輔助分頁保留在其父分頁之下。

若要關閉、重新開啟或移動已開啟的分頁，請參閱[分頁](/docs/workspace/tabs/)。

## 使用啟動器 {#use-the-launcher}

1. 在 tile 的分頁列中，按一下 **New Agent**、**New Terminal**、**New Browser** 或 **New Computer**。**啟動器**會在該 tile 中開啟。啟動器是用來啟動分頁的表單。
2. 填寫表單。
3. 按一下表單的按鈕，例如 **Open Terminal**。新分頁會取代表單。

在手動順序中，如果您從某個分頁開啟新分頁，且兩者都未釘選並屬於同一個清單，新分頁會排在該分頁之後。否則，新分頁會排在所屬清單的最後。[自動排序](/docs/workspace/workspaces/#arrange-the-rows)可能會將新分頁排在其他位置。

較窄的 tile 與手機則以一個 **+** 按鈕取代這 4 個按鈕。按一下該按鈕，然後在啟動器中選擇 **Agent**、**Terminal**、**Browser** 或 **Computer**。

{{< screenshot src="tab-bar-more-menu" alt="較窄的 tile，有一個 + 按鈕與已開啟的選單，其中列出代理程式、3 種 shell 的終端機、Browser、Side Chats、Reopen Closed Tab，以及兩個 Advanced 選項" caption="較窄的 tile，顯示 + 按鈕與已開啟的箭頭選單" >}}

按鈕旁的箭頭會開啟選單。在選單中選擇代理程式或 shell，即可立即在目前分頁的資料夾中啟動。

代理程式的快速鍵是 `⌘N` / `Ctrl+N`，終端機的快速鍵是 `⌘T` / `Ctrl+T`。在網頁瀏覽器中請使用按鈕，因為大多數瀏覽器會[保留這些按鍵](/docs/preferences/keyboard-shortcuts/#keys-that-a-web-browser-keeps-for-itself)。

若要開啟與現有分頁設定相同的新分頁，請在該分頁上按一下滑鼠右鍵，然後選擇 **New Tab with Same Settings**：

- 若為代理程式，LeapMux 會使用相同的代理程式、資料夾、模型、推理強度與權限，開始新的對話。若要同時保留對話，請使用 [**Fork Agent…**](/docs/agents/restart-and-fork/)。
- 若為終端機，LeapMux 會在相同的資料夾中啟動相同的 shell，但不會再次執行第一個命令。

### 新分頁的資料夾 {#the-folder-of-a-new-tab}

您開啟分頁的位置，會決定分頁使用的機器與資料夾：

| 開啟分頁的位置 | 啟動位置 |
| --- | --- |
| 分頁列，或 `⌘N` / `Ctrl+N` 等快速鍵 | 該 tile 中目前分頁的資料夾 |
| 分頁的選單 | 該分頁的資料夾 |
| 左側邊欄中 checkout 的選單 | 該 checkout 的最上層資料夾 |
| 資料夾的選單 | 該資料夾 |
| 空白的 tile，或沒有資料夾的分頁，例如 **Usage** | 您上次在啟動器中為該機器選擇的資料夾 |

從資料夾選單開啟的終端機，會在該資料夾中啟動 shell，但分頁本身會沿用您開啟終端機時所在分頁的資料夾。因此，從此終端機使用 **New Agent** 時，代理程式會在分頁的資料夾中啟動，而不是在 shell 的資料夾中啟動。

啟動器會顯示資料夾，因此您可以在啟動前選擇其他資料夾。如果目前的分頁位於 worktree 中，新分頁會以 **Use Current State** 在同一個 worktree 中啟動。

如果目前分頁的資料夾已不存在，啟動器會顯示您上次在該機器上選擇的資料夾。如果機器已離線，啟動器會選取一台已連線的機器，並顯示您上次在該機器上選擇的資料夾。如果您尚未選擇過資料夾，則會顯示您的家目錄。

LeapMux 只會記住您在啟動器中選擇的資料夾。在其他分頁的資料夾中啟動的分頁，不會變更這項記錄。

## 開啟子分頁 {#open-a-child-tab}

子分頁是側邊欄顯示在父分頁之下的分頁。執行較長的工作時，您可以使用子分頁處理輔助工作，例如審查程式碼或執行測試。子分頁使用的機器、儲存庫或分支可以與其父分頁不同。

1. 在代理程式或終端機的分頁上按一下滑鼠右鍵。在觸控螢幕上，按住該分頁。
2. 選擇 **New Child Tab…**。
3. 在啟動器中，選擇 **Agent**、**Terminal** 或 **File**，然後開啟分頁。

若要變更已開啟分頁的群組，請使用同一個選單：

- **Make Child Tab…** 會將分頁放在父分頁之下。您也可以將側邊欄中該分頁的列拖曳到代理程式或終端機的中央。若要[變更順序](/docs/workspace/tabs/#move-a-tab)，請拖曳到邊緣。
- **Change Tab Parent…** 可讓您選取其他父分頁。
- **Move to Top Level** 會將分頁從其父分頁中移出。

只有代理程式或終端機可以作為父分頁。您在應用程式中開啟的子分頁會採用 **Normal** 通知模式。由代理程式或指令碼透過 `--child` 或 `--parent` 開啟的子分頁，一開始會處於 **Delegated to Parent** 模式，因此會由父分頁處理該分頁的警示，直到您接手或父分頁停止為止（請參閱[分頁](/docs/workspace/tabs/#tab-notifications)）。將子分頁移至最上層，或在未一併移動父分頁的情況下將子分頁移至其他工作空間時，若該分頁已委派，就會恢復為 **Normal**。

關閉父分頁時，LeapMux 也會關閉其所有子分頁。**Close Tabs** 對話方塊會先列出這些子分頁，以及將會停止的工作。若要讓子分頁保持開啟，請在關閉父分頁之前，先將子分頁移至最上層。

## 草稿 {#drafts}

草稿是您尚未啟動的分頁。當您在啟動器中輸入內容，然後前往其他分頁時，LeapMux 會將草稿保留在分頁列中。有變更的草稿會以圓點標示。

- 草稿會在此瀏覽器中保留最多 30 天，重新載入後也會保留。其他裝置不會顯示這些草稿。
- 附加到草稿的檔案在重新載入後不會保留。
- 如果您為代理程式輸入了內容，然後開啟終端機，LeapMux 會將未使用的文字保留為已關閉的草稿。按一下訊息中的 **Restore**，或使用 [**Reopen Closed Tab**](/docs/workspace/tabs/#reopen-a-closed-tab)。
- `Esc` 會關閉草稿。**Undo** 與 **Reopen Closed Tab** 可恢復有變更的草稿。

如果您關閉的 tile 中有您編輯過的草稿，LeapMux 會詢問如何處理。選擇 **Move Drafts to Surviving Tile** 即可保留草稿。

在 Hub 檢查版面配置變更期間，您可以繼續輸入。只有需要使用新 tile 的啟動操作會等待確認。您可以在另一個未變更的 tile 中開啟分頁。

如果 Hub 拒絕該變更，草稿會保留您的編輯內容並回到原本的 tile。如果 LeapMux 無法確認要在哪裡開啟分頁，請先檢查目前的 tile，再按一下 **Use This Tile** 並啟動分頁。

## 如果 LeapMux 未確認分頁已開啟 {#if-leapmux-did-not-confirm-that-a-tab-opened}

在開啟分頁的過程中，連線可能會失敗。此時，即使您看不到分頁，代理程式或 shell 仍可能正在執行，因此請勿再次啟動。開啟啟動器，找到 **Pending launches**，然後按一下 **Retry Same Launch**。LeapMux 會查詢第一次啟動的結果，不會再次傳送您的訊息或命令。

## 相關頁面 {#related}

- [啟動代理程式](/docs/agents/start-an-agent/)：啟動器中用於代理程式的欄位。
- [分頁](/docs/workspace/tabs/)：在分頁之間切換，以及關閉、重新開啟或移動分頁。
- [工作空間與分頁命令](/docs/reference/commands/workspaces-and-tabs/)：透過指令碼開啟分頁。
