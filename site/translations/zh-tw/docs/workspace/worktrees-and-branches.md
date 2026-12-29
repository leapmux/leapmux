---
title: "Worktree 與分支"
description: "為每個代理程式提供專屬的 Git worktree、讓 worktree 準備就緒、切換或建立分支，以及提交並推送工作成果。"
type: docs
weight: 6
source_blob: f5c95fe26b11ecc63e531e559457159f073246e5
---

在同一個資料夾中工作的兩個代理程式，會覆寫彼此的檔案。本頁說明如何為每個代理程式提供專屬的 Git worktree、如何變更分支，以及如何推送工作成果。工作完成後，請參閱[關閉與刪除 worktree](/docs/workspace/close-and-delete-worktrees/)。

**worktree** 是第二個資料夾，有自己的一份儲存庫檔案副本，並使用自己的分支。儲存庫的所有 worktree 共用同一份歷程記錄，因此您可以照常合併分支。您以 clone 建立的資料夾則是**主要 checkout**。

## 為代理程式提供專屬的 worktree {#give-an-agent-its-own-worktree}

您需要至少有一個提交的 Git 儲存庫。

1. 按一下[分頁列](/docs/workspace/open-a-tab/)中的 **New Agent**。這會開啟啟動器，也就是新分頁的表單。
2. 選擇儲存庫的最上層資料夾。啟動器一開始會使用[目前分頁的資料夾](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)。若為子資料夾，則不會顯示 Git 按鈕。
3. 按一下顯示分支與 **Use Current State** 的按鈕，然後選擇 **Create New Worktree**。
4. 保留建議的 **Branch name**，或輸入自己的名稱。新分支會從 **Base branch** 的最後一個提交開始。
5. 輸入訊息，然後啟動代理程式。

左側邊欄會顯示新項目，其中包含儲存庫與新分支。代理程式的分頁位於該項目之下。

{{< screenshot src="launcher-git-options" alt="代理程式的啟動器，其 Git 按鈕顯示 main 與 Use Current State，已開啟的選單列出 5 種 Git 模式" caption="啟動器的 Git 按鈕會顯示分支與 Git 模式。" >}}

{{< callout type="warning" >}}
啟動器一開始會使用 **Use Current State**，此模式不會建立 worktree。如果您以此方式在同一個資料夾中啟動兩個代理程式，這些代理程式會共用檔案、分支與已暫存的變更。從 worktree 中代理程式的分頁啟動第二個代理程式時，也是如此。
{{< /callout >}}

LeapMux 會將 worktree 放在儲存庫旁邊、名稱結尾為 `-worktrees` 的資料夾中：

```text
~/code/shop/                      the main checkout
~/code/shop-worktrees/fix-login/  the worktree of the branch fix-login
```

worktree 會將檔案分開，但不會限制代理程式可以在機器上執行的操作。若要限制這些操作，請參閱[權限](/docs/agents/permissions/)。

## 準備新的 worktree {#prepare-a-new-worktree}

新的 worktree 只包含基礎分支最後一個提交中的檔案。您未提交的變更不在其中，Git 忽略的檔案也不在其中，例如 `.env`、`node_modules` 與建置輸出。

LeapMux 不會複製這些檔案，也不會執行任何設定命令。在執行專案之前，請在終端機中複製這些檔案並安裝相依套件，或先將下列訊息傳送給代理程式：

{{< copy-prompt label="傳送給新 worktree 中代理程式的第一則訊息" >}}
這個資料夾是新的 Git worktree。請從主要 checkout 複製 .env 檔案，主要 checkout 的位置可以使用「git worktree list」找到。然後安裝專案的相依套件。
{{< /copy-prompt >}}

## 5 種 Git 模式 {#the-five-git-modes}

代理程式的啟動器與終端機的啟動器具有相同的 Git 模式：

| 模式 | 分頁的開啟位置 | 未提交的變更會如何處理 |
| --- | --- | --- |
| **Use Current State** | 在該資料夾中，使用其目前的分支 | 新分頁會看到這些變更。 |
| **Switch to Branch** | 在該資料夾中，使用其他分支 | Git 會保留這些變更，或拒絕切換。 |
| **Create New Branch** | 在該資料夾中，使用新分支 | 這些變更會移至新分支。 |
| **Create New Worktree** | 在新資料夾中，使用新分支 | 這些變更會留在原本的資料夾中。 |
| **Use Existing Worktree** | 在您已有的 worktree 中 | 這些變更會留在原本的資料夾中。新分頁會看到該 worktree 的變更。 |

**Switch to Branch** 與 **Create New Branch** 會變更該資料夾中每個分頁的分支。在該處工作的代理程式，會使用新分支的檔案繼續工作。

如果您為代理程式指定多個資料夾，模式只會套用至第一個資料夾。

## 變更 checkout 的分支 {#change-the-branch-of-a-checkout}

您可以在資料夾的分頁保持開啟時，變更該資料夾的分支。

1. 開啟左側邊欄中 checkout 的 **`⋯`** 選單。按一下代理程式訊息輸入框下方的分支名稱，也會開啟相同的選單。
2. 選擇 **Switch to Branch…**、**Create New Branch…** 或 **Create New Worktree…**。
3. 選擇分支，然後按一下 **Apply**。

{{< screenshot src="branch-context-menu" alt="側邊欄中 checkout 的選單，包含 New Tab Here、Pin Checkout、Switch to Branch、Create New Branch、Create New Worktree、Mention in Chat、Move Checkout to New Workspace、Archive Checkout Tabs、Delete Worktree，以及代理程式與 shell 的清單" caption="左側邊欄中 checkout 的選單" >}}

切換到其他分支之前，請先提交變更。否則，Git 會拒絕切換，或將變更移至另一個分支。

**Create New Worktree…** 不會變更已開啟的分頁，而是在 worktree 中開啟新的代理程式或新的終端機。請在 **Open as** 下選擇要開啟哪一種。

## 提交並推送工作成果 {#commit-and-push-the-work}

請要求代理程式提交，或在終端機分頁中執行 `git`。LeapMux 沒有用於 pull request 的命令。請要求代理程式建立 pull request，或在終端機分頁中執行 `gh` 等工具。

用來關閉最後一個分頁或刪除 worktree 的對話方塊，提供可先儲存工作成果的按鈕：

- **Commit and Push** 會將所有變更加入暫存區，以訊息 `WIP` 提交這些變更，並將分支推送到 `origin`。
- **Push** 會在沒有內容可提交時顯示。此按鈕會將分支推送到 `origin`。

在下列情況下，對話方塊不會顯示這些按鈕：

- 沒有內容可提交，且 `origin` 已有該分支的所有提交。
- 儲存庫沒有名稱為 `origin` 的遠端儲存庫。
- checkout 中沒有已開啟的分頁。

Git 在 checkout 所在的機器上執行，無法向您要求密碼。若為私人的遠端儲存庫，請在該機器上設定 SSH agent 或 Git credential helper。LeapMux 會停止耗時超過 60 秒的推送。如果推送的內容較大或遠端儲存庫較慢，請在終端機分頁中執行 `git push`。

## 刪除主要 checkout 的分支 {#delete-a-branch-of-the-main-checkout}

刪除主要 checkout 的分支時，資料夾會保留，並切換到其他分支。您的分頁會保持開啟，並在該分支上繼續。

1. 開啟左側邊欄中主要 checkout 的 **`⋯`** 選單，然後選擇 **Delete Branch…**。
2. 在 **Switch this working directory to:** 下，選擇該資料夾接下來使用的分支。
3. 按一下 **Delete Branch**，然後再按一下以確認。

刪除作業可能會遺失未包含在其他任何本機分支、標籤或遠端追蹤分支中的提交。此時，對話方塊會顯示這類提交的數量，按鈕則會顯示 **Force Delete Branch**。請先推送分支，或選取核取方塊以刪除這些提交。若要在之後還原分支，請參閱[取回已刪除的分支](/docs/workspace/close-and-delete-worktrees/#get-a-deleted-branch-back)。

## 如果 LeapMux 無法建立 worktree {#if-leapmux-cannot-create-the-worktree}

- **路徑已存在：**\ 該處已有同名的資料夾。選擇其他分支名稱，或選擇 **Use Existing Worktree**。
- **分支已存在：**\ 選擇其他名稱。若要使用已有 worktree 的分支，請選擇 **Use Existing Worktree**。

## 相關頁面 {#related}

- [關閉與刪除 worktree](/docs/workspace/close-and-delete-worktrees/)：關閉最後一個分頁、刪除 worktree，以及尋找舊的 worktree。
- [檔案與差異](/docs/workspace/files-and-diffs/)：在提交之前，檢視 checkout 的變更。
- [平行執行代理程式](/docs/guides/parallel-agents/)：每個代理程式各使用一個 worktree 的完整範例。
- [Git 與檔案命令](/docs/reference/commands/git-and-files/)：透過指令碼建立與檢查 worktree。
