---
title: "審查變更並傳送評論"
description: "檢視代理程式所做變更的差異，將個別程式碼行連同評論傳回，查看代理程式的修正結果，然後提交、推送並建立 pull request。"
type: docs
weight: 2
source_blob: 497e5cbb1a2b6c5c911d25ef0b6b19363ae03e10
---

本指南說明如何像審查同事的工作一樣審查代理程式的工作：查看差異、對程式碼行加上評論、檢查修正內容，並推送結果。

{{< video-clip src="review-and-fix" alt="變更的差異顯示在聊天旁。審查者在 3 行的行號上向下拖曳，將這些程式碼行連同備註引用到代理程式的 composer 中，代理程式隨後修正比較邏輯，差異也隨著檔案更新。" caption="在行號上向下拖曳，將選取的程式碼行連同備註一起引用，即可看到差異隨著修正同步更新。" >}}

## 開始之前 {#before-you-begin}

- 代理程式已變更 Git 儲存庫中的檔案，並完成其回合。
- 變更尚未提交。LeapMux 會將檔案與最後一個提交比較，因此已提交的變更不會顯示差異。如果遇到這種情況，請參閱[代理程式已經提交](#the-agent-already-committed)。

## 在應用程式中審查變更 {#review-the-change-in-the-app}

1. 選取代理程式的分頁。右側的 **Files** 區段會顯示該代理程式的資料夾。如果右側邊欄已隱藏，請按 `⇧⌘]` / `Ctrl+Shift+]`。
2. 選擇 **Changed**。清單會顯示每個已變更的檔案與每個新檔案。
3. 按一下檔案。其差異會在分頁中開啟。若要同時查看聊天，請按一下分頁列上的 **Split Vertically**，然後將檔案的分頁拖曳到新 tile 的分頁列上。
4. 在要討論的程式碼行的行號上向下拖曳，然後按一下 **Quote**。路徑、行號與程式碼會加入 composer，也就是代理程式的訊息輸入框。
5. 在引用的程式碼行下方撰寫評論，例如：

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

6. 對其他程式碼行重複步驟 3 到步驟 5。然後按一下 **Send**。
7. 查看差異。差異會隨檔案更新，因此代理程式一儲存修正內容，您就會看到。
8. 按一下 **New Terminal**，在同一個資料夾中開啟終端機，然後執行專案的檢查，例如 `npm test`。

重複上述步驟，直到您認可變更為止。

## 提交、推送並建立 pull request {#commit-push-and-open-a-pull-request}

您可以要求代理程式執行。代理程式了解變更內容，因此可以撰寫提交訊息：

```text
Commit this change with a short message that says why. Then push the branch.
```

LeapMux 沒有用於 pull request 的命令。請要求代理程式建立 pull request，或在終端機分頁中執行 Git 代管服務的工具。以 GitHub CLI 為例：

```sh
gh pr create --fill
```

關閉 worktree 的最後一個分頁時，LeapMux 會詢問如何處理資料夾與分支。如需每個選項的說明，請參閱[關閉與刪除 worktree](/docs/workspace/close-and-delete-worktrees/)。

## 代理程式已經提交 {#the-agent-already-committed}

此時 **Changed** 清單沒有任何項目。請在代理程式的資料夾中開啟終端機分頁，並將分支與 `main` 比較：

```sh
leapmux git diff --base main
```

輸出也包含尚未提交的變更。傳送評論時，請附上路徑與行號。若要讓下一次變更顯示在 **Changed** 清單中，請告訴代理程式在您審查之前不要提交。

## 從命令列操作 {#from-the-command-line}

在代理程式的資料夾中開啟 LeapMux 的終端機分頁。查看差異，並列出您的代理程式：

```sh
leapmux git diff --base main
leapmux agent list
```

傳送評論。請將 `rate-limit` 替換為您代理程式的標題。使用 `--wait` 時，命令會在代理程式完成後顯示回答：

```sh
leapmux agent send title:rate-limit "In src/login.js, use a comparison in constant time, and add a test." --wait
```

檢查結果、提交變更，然後推送分支：

```sh
npm test
leapmux git commit --all --message "Compare the token in constant time"
leapmux git push
```

## 後續步驟 {#next-steps}

- [取得第二意見](/docs/guides/second-opinion-review/)：在您審查之前，先讓另一個代理程式審查變更。
- [檔案與差異](/docs/workspace/files-and-diffs/)：已暫存的變更、並排檢視，以及其他檔案類型。
- [合併前驗證平行工作](/docs/guides/verify-parallel-work/)：一併檢查多個代理程式的變更。
