---
title: "審查變更並傳送評論"
description: "查看代理程式在分支上的變更、對個別程式碼行加上評論、以一則訊息傳送所有評論，然後提交、推送並建立 pull request。"
type: docs
weight: 2
source_blob: 9512c5809034fe05c888f48aa9e6c1bc73f7eee9
---

本指南說明如何像審查同事的工作一樣審查代理程式的工作：查看差異、對程式碼行加上評論、檢查修正內容，並推送結果。

{{< video-clip src="review-and-fix" alt="變更的差異顯示在聊天旁。審查者在 3 行的行號上向下拖曳，將這些程式碼行連同備註引用到代理程式的 composer 中，代理程式隨後修正比較邏輯，差異也隨著檔案更新。" caption="只有一則評論時的簡便方式：將程式碼行引用到訊息中，即可看到差異隨著修正同步更新。" >}}

## 開始之前 {#before-you-begin}

- 代理程式已變更 Git 儲存庫某個分支上的檔案，並完成其回合。無論代理程式是否已提交變更，都可以進行審查。

## 在應用程式中審查變更 {#review-the-change-in-the-app}

1. 選取代理程式的分頁。右側的 **Files** 區段會顯示該代理程式的資料夾。如果右側邊欄已隱藏，請按 `⌥⌘]` / `Ctrl+Alt+]`。
2. 選擇 **Branch**。清單會顯示與基礎分支（例如 `main`）不同的每個檔案，包括該分支的提交、未提交的變更與新檔案。
3. 按一下檔案。其差異會在分頁中開啟。若要同時查看聊天，請按一下分頁列上的 **Split Vertically**。在檔案分頁上按一下滑鼠右鍵，選擇 **Move to Tile**，然後選取空白的 tile。
4. 在要討論的程式碼行的行號上向下拖曳（可同時選取刪除的行與新增的行），然後按一下小型工具列中的 **Comment**。在行內卡片中以 Markdown 撰寫評論，需要時按一下 **Attach File** 附加檔案，再按一下 **Add Comment**。例如：

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

   此評論是草稿，代理程式還不會收到。您也可以在轉譯後的 Markdown、HTML 預覽、artifact、聊天訊息或終端機中選取文字，在該處新增評論草稿。

   如果不了解這些行的內容，請按一下 **Ask in Side Chat…**，而不是 **Comment**。回答下方的 **Add as Comment** 會建立一則評論，並填入回答的文字。請參閱[在側邊聊天中提問](/docs/agents/chat/#ask-in-a-side-chat)。
5. 讀完整個檔案之後，啟用差異上方的 **Mark Viewed**。清單隨即會顯示您已檢視的檔案數量。
6. 對其他檔案重複步驟 3 到步驟 5。
7. 在標題列或檔案下方開啟 **Drafts**，即可從任何分頁檢視、編輯或跳至草稿；在 **Target Agent** 選單中選擇接收者，再按一下傳送按鈕（例如 **Send 3 Comments**）。代理程式會收到一則包含所有評論的訊息，每則評論都附有位置、引用片段與附件。較大的批次會自動依序拆分為多個部分傳送。
8. 查看差異。差異會隨檔案更新，因此代理程式一儲存修正內容，您就會看到。
9. 如果檔案在您標記之後又有變更，清單中該檔案的 **Viewed** 徽章就會消失。再次開啟該檔案，然後按一下檔案下方的 **Since Last Review**。差異隨即只會顯示您標記之後的變更。
10. 按一下 **New Terminal**，在同一個資料夾中開啟終端機，然後執行專案的檢查，例如 `npm test`。

重複上述步驟，直到您認可變更為止。若要改為自行撰寫一則訊息並附上程式碼行，請按一下 **Quote**，而不是 **Comment**。如需相關說明，請參閱[檔案與差異](/docs/workspace/files-and-diffs/#send-lines-to-an-agent)。

當有 3 個或更多工作空間等待您審查時，左側邊欄會顯示一則通知，例如 **127 unreviewed lines in 4 workspaces**。按一下該通知可查看每個工作空間中尚未審查的行數，選擇一個工作空間即可在 **Branch** 中開啟其已變更檔案的清單。請參閱[查看尚未審查的變更](/docs/workspace/attention/#see-what-you-did-not-review)。

## 選擇基礎分支 {#choose-the-base-branch}

LeapMux 比較分支時，會以該分支從基礎分支分出時的提交作為基準。因此，其他人之後在 `main` 上所做的變更不會顯示。

基礎分支是 `origin` 的預設分支。如果沒有遠端儲存庫，則是 `main` 或 `master`。若要選擇其他分支，請按一下清單上方的文字（例如 **4 changed since main**），然後選取分支。LeapMux 會在此裝置上為此 checkout 保留您的選擇。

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

## 從命令列操作 {#from-the-command-line}

在代理程式的資料夾中開啟 LeapMux 的終端機分頁。列出分支的檔案，並查看差異。`--base` 用來選取基礎分支：

```sh
leapmux git review status --base main
leapmux git diff --base main
```

對檔案的第 12 至 14 行撰寫評論，並將另一個檔案標記為已檢視。應用程式與命令列使用相同的評論與標記：

```sh
leapmux git review comment create src/login.js:12-14 "Use a comparison in constant time, and add a test."
leapmux git review mark src/session.js
```

傳送所有評論。請將 `rate-limit` 替換為您代理程式的標題：

```sh
leapmux git review send title:rate-limit
```

如果檔案在您標記之後又有變更，此命令只會顯示之後的變更：

```sh
leapmux git review diff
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
- [Git 命令](/docs/reference/commands/git-and-files/#leapmux-git-review)：`leapmux git review` 的所有選項。
- [合併前驗證平行工作](/docs/guides/verify-parallel-work/)：一併檢查多個代理程式的變更。
