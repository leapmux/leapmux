---
title: "解決 artifact 問題"
description: "說明代理程式無法發布 artifact、表格顯示錯誤、版本連結無法開啟，或 HTML 預覽無法執行時的處理方式。"
type: docs
weight: 6
source_blob: ac2ed5cde7f874aa7de5f2f989941f2779d950a5
---

每個標題都是您可能看到的一種問題。如需一般用法的說明，請參閱 [Artifact](/docs/workspace/artifacts/) 與 [Artifact 群組](/docs/workspace/artifact-groups/)。

## 代理程式或終端機無法發布 artifact {#an-agent-or-a-terminal-cannot-publish-an-artifact}

`leapmux artifact publish` 或 `leapmux artifact revise` 失敗。

**原因：**\ 符合下列其中一種情況：

- 命令在 LeapMux 分頁以外的地方執行，或在 Quake 終端機中執行。
- 代理程式在回合結束後才執行命令。
- 代理程式的沙盒不允許命令連線至 LeapMux。
- 檔案是空的，或大於 10 MiB。
- LeapMux 無法從檔案名稱判斷類型。

**解決方法：**

1. 在命令失敗的分頁中，輸出用來將命令連接至 LeapMux 的變數：

   ```sh
   echo "$LEAPMUX_CONTROL_SOCK"
   ```

   如果輸出空白行，表示命令不是在 LeapMux 分頁中執行。請從代理程式分頁或終端機分頁執行命令。

2. 如果代理程式的回合已結束，請傳送訊息，要求代理程式發布該檔案。
3. 如果代理程式沒有使用該 socket 的權限，請在其核准要求中允許該命令。您也可以變更代理程式的沙盒設定。
4. 如果訊息要求提供 `--kind`，請加上類型，例如 `--kind markdown`。`leapmux artifact publish --help` 會列出所有類型。

## Artifact 群組過大而無法發布 {#an-artifact-group-is-too-large-to-publish}

`leapmux artifact group publish` 或 `leapmux artifact group revise` 失敗，且訊息顯示某項限制。

**原因：**\ 符合下列其中一種情況：

- 群組包含超過 200 個 artifact、超過 64 個子群組，或超過 8 層資料夾。
- 單一命令發布超過 50 MiB，或整個群組的總容量超過 100 MiB。
- 其中一個檔案是空的，或大於 10 MiB。

**解決方法：**

1. 排除不需要的檔案，例如使用 `--exclude "*.log"`。
2. 若是遇到單一命令的限制，請先發布一部分檔案。接著使用 `leapmux artifact group revise <group> <folder>` 新增其餘檔案。
3. 如果群組仍然過大，請分為多個群組發布。

## 因無法取得來源而拒絕新版本 {#a-new-version-is-refused-because-the-source-is-unavailable}

`leapmux artifact revise` 失敗，並顯示 **artifact source or revision is unavailable**（無法取得 artifact 的來源或版本）。

**原因：**\ 發布此版本的分頁位於已封存的工作空間中。其他分頁中的命令無論是否傳入 `--fork`，都無法使用該版本。LeapMux 也可能已刪除該 artifact。

**解決方法：**\ 取消封存該工作空間，然後再次執行命令。或者使用 `leapmux artifact publish`，將檔案發布為新的 artifact。

## 表格顯示錯誤，而非資料列 {#a-table-shows-an-error-instead-of-rows}

CSV 或 TSV artifact 顯示錯誤，其中包含記錄編號與欄位編號。

**原因：**\ 表格違反下列其中一項規則：

- 第一行是標題列。
- 每一列的欄位數都與標題列相同。
- 包含分隔符號、引號或換行的欄位以引號括住。
- 表格最多有 2,000 列、128 欄與 20,000 個儲存格。

**解決方法：**\ 修正訊息指出的列，然後再次發布檔案。若要查看原始檔案的確切內容，請按一下 **Download Original**。

## 版本連結無法開啟 {#a-revision-link-does-not-open}

LeapMux 顯示 **Cannot open the artifact link**。

**原因：**\ 符合下列其中一種情況：

- 您未登入建立該連結的帳號。
- 存放該 artifact 的機器已離線。
- LeapMux 已刪除該 artifact。

**解決方法：**

1. 以建立該連結的帳號登入。連結無法用於其他帳號。
2. 查看左側邊欄的 **Workers** 區段，其中會列出您的機器。如果機器已離線，請在該機器上啟動 LeapMux。
3. 按一下 **Retry**。

如果連結仍然無法開啟，請在 **Artifacts** 區段中搜尋標題。LeapMux 可能會刪除沒有任何項目使用的 artifact，請參閱[隱藏與刪除](/docs/workspace/artifacts/#hide-and-delete)。

## Message 按鈕找不到訊息 {#the-message-button-does-not-find-the-message}

您在 artifact 分頁中按一下 **Message**，分頁卻顯示 **The source message is unavailable. The saved version is still here.**（無法取得來源訊息，但已儲存的版本仍在此處）。也可能找不到該按鈕。

**原因：**\ 發布該 artifact 的訊息已不存在。從檔案儲存的 artifact，或由終端機發布的 artifact，則從來沒有對應的訊息。

**解決方法：**\ 沒有遺失任何內容。您可以閱讀、引用與下載該 artifact。

## HTML 預覽維持靜態或無法執行 {#an-html-preview-stays-static-or-does-not-run}

沒有 **Run Preview** 按鈕，或預覽停止並顯示訊息。

**原因：**\ 頁面沒有指令碼，或使用了隔離的預覽所不支援的內容，例如 canvas、外部檔案，或非常龐大的文件。

**解決方法：**\ 查看預覽上方的訊息。接著按一下 **Open in Offline Browser Tab**，即可在真正的瀏覽器中查看頁面，但沒有網路連線。若要修正頁面，請開啟其 **Source**。

## PDF 無法顯示 {#a-pdf-does-not-show}

**原因：**\ PDF 設有密碼。LeapMux 無法顯示這類檔案。

**解決方法：**\ 按一下 **Download Original**，然後在您的裝置上開啟檔案。

## 下載時顯示 Git 檔案已變更 {#a-download-says-that-the-git-file-changed}

您下載 HTML 檔案的 **HEAD** 版本或已暫存的副本時，LeapMux 顯示 **The selected Git file changed. Refresh it and try again.**（選取的 Git 檔案已變更，請重新整理後再試一次）。

**原因：**\ 在檔案開啟期間，有人提交或暫存了新的版本。

**解決方法：**\ 按一下 **Working**，再次按一下 **HEAD**，然後開始下載。如果是已暫存的副本，請再次執行 `leapmux file open <path> --view-mode staged`。
