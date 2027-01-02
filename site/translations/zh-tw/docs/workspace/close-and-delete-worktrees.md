---
title: "關閉與刪除 worktree"
description: "決定關閉 Git worktree 的最後一個分頁時如何處理工作成果、在不遺失提交的情況下刪除 worktree，以及清理舊的 worktree。"
type: docs
weight: 7
source_blob: 81431f5cca5adf4ce63f7e7f82e0adbf4ec0aa90
---

本頁說明關閉或刪除 [worktree](/docs/workspace/worktrees-and-branches/) 時可能遺失的內容，以及如何尋找並刪除不再需要的 worktree。

## 關閉 checkout 的最後一個分頁 {#close-the-last-tab-of-a-checkout}

關閉 worktree 的最後一個分頁時，LeapMux 會詢問如何處理工作成果，並開啟 **Close Last Tab** 對話方塊。

{{< screenshot src="close-last-tab-dialog" alt="含有未提交變更的 worktree 的 Close Last Tab 對話方塊，包含強制刪除的核取方塊、Pin checkout in this workspace 核取方塊，以及 Cancel、Commit and Push、Force Delete Worktree 與 Close Anyway 按鈕" caption="在您關閉分頁之前，對話方塊會顯示可能遺失的內容。" >}}

若為主要 checkout，只有在關閉分支的最後一個分頁，且符合下列其中一項條件時，此對話方塊才會開啟：

- checkout 有未提交的變更。
- 分支有尚未推送的提交。
- 上游分支已不存在。
- LeapMux 無法檢查所有檔案，例如在 sparse checkout 中。

| 按鈕 | 作用 |
| --- | --- |
| **Cancel** | 讓分頁保持開啟。 |
| **Commit and Push** 或 **Push** | 將工作成果儲存到 `origin`。對話方塊會保持開啟。 |
| **Close Anyway** | 關閉分頁。檔案與分支會留在磁碟上。 |
| **Delete Worktree** 或 **Force Delete Worktree** | 關閉分頁，並刪除資料夾及其分支。若要了解會遺失哪些內容，請參閱[刪除 worktree](#delete-a-worktree)。 |

**Close Anyway** 與刪除按鈕都需要再按一下才會執行。選取 **Pin checkout in this workspace**，即可在分頁關閉後，將該列保留在側邊欄中。

關閉含有子分頁的分頁時，**Close Tabs** 對話方塊會列出每個將失去最後一個分頁的 worktree。對話方塊會保留每個 worktree，除非您為其選擇 **Delete Worktree** 或 **Force Delete**。

在下列情況下，分頁會直接關閉，而不會顯示 **Close Last Tab** 對話方塊。檔案與分支會留在磁碟上：

- 機器已離線。
- 分頁是在 checkout 的子資料夾中啟動，而不是在最上層資料夾中啟動。
- 主要 checkout 沒有未提交的變更，且 LeapMux 無法計算未推送的提交數量，因為儲存庫沒有已擷取的 `origin` 分支。

## 刪除 worktree {#delete-a-worktree}

{{< callout type="warning" >}}
刪除作業也會移除 Git 忽略的檔案，例如 `.env`，且 LeapMux 不會就這些檔案發出警告。
{{< /callout >}}

1. 開啟左側邊欄中 worktree 的 **`⋯`** 選單，然後選擇 **Delete Worktree…**。
2. 閱讀對話方塊顯示的內容：未提交的變更、可能遺失的提交，以及將會關閉的分頁。
3. 按一下 **Delete Worktree**，然後再按一下以確認。

LeapMux 會先關閉 worktree 的分頁，並停止其中所有仍在回答的[側邊聊天](/docs/agents/side-chats/)，再刪除資料夾及其分支。

### 可能遺失工作成果的情況 {#when-you-can-lose-work}

如果刪除作業可能導致工作成果遺失，對話方塊會列出原因，且您必須先選取核取方塊，才能刪除 worktree。在下列情況中會需要這項確認：

- worktree 有未提交的變更。
- 分支中有未包含在其他任何本機分支、標籤或遠端追蹤分支中的提交。squash merge 會建立新的提交，因此不會保存該分支的提交。
- worktree 包含子模組（submodule）或其他 Git 儲存庫。
- LeapMux 無法檢查所有檔案，或無法檢查提交。

{{< screenshot src="delete-branch-dialog" alt="Delete Worktree 對話方塊，顯示未提交的變更、需要強制刪除的警告、用來確認的核取方塊，以及 Cancel、「Commit and Push」、「Close Tabs, Keep Worktree」與「Force Delete Worktree」按鈕" caption="只有在您選取核取方塊後，LeapMux 才會刪除工作成果。" >}}

選擇下列其中一項：

- **Commit and Push** 或 **Push** 會將工作成果儲存到 `origin`。之後，您不需要強制刪除，即可刪除 worktree。
- **Close Tabs, Keep Worktree** 會關閉分頁並保留資料夾。
- **Force Delete Worktree** 會刪除資料夾及其中的所有內容，並刪除分支。按一下此按鈕之前，請先選取說明會遺失哪些內容的核取方塊。未提交的變更無法復原。

### 取回已刪除的分支 {#get-a-deleted-branch-back}

刪除後，會有訊息顯示該分支最後一個提交的 ID。您可以使用該 ID 還原分支及其提交：

1. 在訊息關閉之前，按一下其中的 **Copy Commit ID**。
2. 在儲存庫中執行 `git branch <branch> <commit-id>`。

此方法在 Git 移除這些提交之前都有效。Git 會在刪除後過一段時間移除提交。

## 清理舊的 worktree {#clean-up-old-worktrees}

對於您自己開啟的分頁，LeapMux 不會自行刪除舊的 worktree。使用 **Close Anyway** 關閉分頁後，或刪除工作空間後，worktree 都會留在磁碟上。側邊欄只會顯示含有分頁或已釘選的 worktree。對於[自動化執行](/docs/automations/runs/#cleanup-of-old-runs)，自動清理會保留含有已變更檔案、新增檔案或唯一提交的 worktree，並將乾淨的 worktree 連同被 Git 忽略的檔案（包括 `.leapmux` 中的計畫與日誌）一併刪除。

若要在應用程式中刪除一個舊的 worktree：

1. 按一下 **New Terminal**，然後選擇儲存庫的資料夾。
2. 按一下顯示分支與 Git 模式的按鈕，然後選擇 **Use Existing Worktree**。
3. 在清單中選擇 worktree，然後按一下 **Open Terminal**。
4. 關閉分頁，然後在對話方塊中按一下 **Delete Worktree**，再按一下以確認。如果按鈕顯示 **Force Delete Worktree**，則[可能會遺失工作成果](#when-you-can-lose-work)。

若要檢查並刪除多個 worktree，請使用命令。在儲存庫中開啟終端機分頁，然後列出其 worktree：

```sh
leapmux worktree list
```

接著檢查 worktree，並將其移除。將範例路徑替換為清單中的路徑：

```sh
leapmux worktree inspect ~/code/shop-worktrees/fix-login
leapmux worktree remove ~/code/shop-worktrees/fix-login
```

`inspect` 會顯示未提交的變更、尚未推送的提交，以及刪除後會遺失的提交。`remove` 會刪除資料夾及其分支。在下列情況下，該命令會拒絕執行，且不會變更任何內容：

- 有分頁使用該 worktree。已封存工作空間的分頁也計算在內。
- worktree 有未提交的變更。
- 分支中有未包含在其他任何本機分支、標籤或遠端追蹤分支中的提交。squash merge 會建立新的提交，因此不會保存該分支的提交。

加上 `--keep-branch`，即可只刪除資料夾。加上 `--force`，則會刪除 worktree 及其分支，以及兩者包含的所有工作成果。`remove` 會輸出該分支原本的提交 ID，以及還原該分支的命令。此方法在 Git 移除這些提交之前都有效。Git 會在刪除後過一段時間移除提交。請參閱 [`leapmux worktree remove`](/docs/reference/commands/git-and-files/#leapmux-worktree-remove)。

## 如果發生問題 {#if-something-goes-wrong}

### LeapMux 無法刪除 worktree {#leapmux-cannot-delete-the-worktree}

對話方塊會顯示原因。在下列情況下，強制刪除也沒有幫助：

| 原因 | 處理方式 |
| --- | --- |
| 刪除時會關閉的某個分頁已釘選。 | 先[取消釘選該分頁](/docs/workspace/tabs/#pin-a-tab)。 |
| Worktree 已鎖定。 | 執行 `git worktree unlock <path>`。 |
| 其中包含另一個 worktree。 | 先刪除內層的 worktree。 |
| 有代理程式將其作為額外的資料夾使用。 | 關閉該代理程式。 |
| 沒有分支（detached HEAD）。 | 先選擇 **Switch to Branch…**。 |
| LeapMux 未追蹤該 worktree。 | 在其最上層資料夾中開啟終端機，然後再試一次。 |

### 刪除後 worktree 仍然存在 {#the-worktree-is-still-there-after-the-deletion}

分頁關閉後，LeapMux 會再次檢查 worktree。如果代理程式在此期間建立了提交或變更了檔案，LeapMux 會保留該 worktree 並顯示原因。如果資料夾中的側邊聊天未在 10 秒內停止，LeapMux 也會保留該 worktree。請依照[清理舊的 worktree](#clean-up-old-worktrees) 中的步驟操作。

如果待核准的要求過多，Worker 可能會拒絕新的審查要求。完成進行中的審查或等候審查逾期，再重新要求審查。

對於已連結的 worktree，請勿變動其 Git 管理目錄中的檔案。Worker 會透過 `leapmux/worktree-id` 識別您選取的 worktree。每個 `leapmux/removal-<digest>-<suffix>` 檔案都用來識別一次移除作業。Worker 不必先為分頁註冊 worktree，就能準備移除該 worktree。

如果 Worker 繼續執行先前中斷的取消作業時，worktree 已不存在，Worker 就會保留仍存在的分支。先檢查分支，再決定是否刪除。

### 推送或刪除期間連線失敗 {#the-connection-failed-during-a-push-or-a-deletion}

LeapMux 無法得知 Git 是否已完成工作。再試一次之前，請先查看遠端分支或資料夾。

## 相關頁面 {#related}

- [Worktree 與分支](/docs/workspace/worktrees-and-branches/)：建立 worktree，並提交與推送工作成果。
- [封存或刪除工作空間](/docs/workspace/archive-and-delete/)：工作空間會在磁碟上保留哪些內容。
- [Git 與檔案命令](/docs/reference/commands/git-and-files/)：透過指令碼檢查並移除 worktree。
