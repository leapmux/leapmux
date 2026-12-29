---
title: "平行執行代理程式"
description: "將一項工作分配給兩個代理程式，為每個代理程式提供專屬的 Git worktree，回答其問題、審查兩份結果、進行合併，最後完成清理。"
type: docs
weight: 1
source_blob: 8ba5ffbf09d83589914692b9dff54338cafb7c75
---

本指南將一項工作分配給兩個同時工作的代理程式。每個代理程式都有專屬的 Git worktree，也就是有自己分支的獨立資料夾，因此代理程式不會覆寫彼此的檔案。

範例會為網頁服務的登入功能加入速率限制。Claude Code 負責撰寫程式碼，Codex 負責撰寫文件。

## 開始之前 {#before-you-begin}

- 至少有一個提交的 Git 儲存庫，位於執行代理程式的機器上。
- 兩個可以在 LeapMux 中使用的代理程式。您也可以啟動同一種代理程式兩次。
- 兩項工作，且分別變更不同的檔案。如果代理程式變更相同的程式碼行，合併時就會發生衝突。

## 在應用程式中 {#in-the-app}

1. 按一下分頁列上的 **New Agent**，或按 `⌘N` / `Ctrl+N`，然後選擇儲存庫的資料夾。
2. 按一下顯示分支的按鈕，例如 `main · Use Current State`，然後選擇 **Create New Worktree**。
3. 在 **Branch name** 中輸入 `rate-limit`，並確認 **Base branch** 為 `main`。
4. 在訊息輸入框下方選取 Claude Code，然後選取 **Keep Draft**。
5. 輸入第一項工作，然後按一下 **Send**：

   ```text
   Add a rate limit to the login endpoint. Change only src/ and test/. Install the dependencies first. Run npm test, and do not commit.
   ```

   代理程式會在背景啟動，啟動器則保持開啟。
6. 在 **Branch name** 中輸入 `rate-limit-docs`，選取 Codex，輸入第二項工作，然後按一下 **Send**：

   ```text
   Describe the rate limit of the login endpoint in docs/login.md: at most 10 attempts in 5 minutes. Change only docs/, and do not commit.
   ```

左側邊欄現在會為每個分支顯示一列，其中包含該分支代理程式的分頁。您可以先處理其他工作。按 `⇧⌘A` / `Ctrl+Shift+A` 可以前往下一個需要您處理的分頁，然後回答問題或回應核准要求。

兩個代理程式都完成後，請執行下列步驟以結束工作：

1. 審查每個分支。如需審查步驟，請參閱[審查變更並傳送評論](/docs/guides/review-a-change/)。
2. 要求每個代理程式提交其工作成果。
3. 在主要 checkout 中開啟終端機分頁，然後合併分支。請將 `npm test` 替換為您專案的檢查命令：

   ```sh
   git switch main
   git merge rate-limit
   git merge rate-limit-docs
   npm test
   ```

4. 關閉每個代理程式的分頁，並在對話方塊中選擇 **Delete Worktree**。這也會刪除分支；合併之後，您不再需要該分支。

## 使用一個協調代理程式 {#with-one-coordinator}

您可以讓一個代理程式代為執行這些步驟。[安裝 Agent Skills](/docs/cli/agent-skills/)，在儲存庫中啟動一個代理程式，然後傳送下列訊息：

```text
/leapmux-delegate Split this work over two agents, each in its own worktree from main:
1. Add a rate limit to the login endpoint in src/, with tests.
2. Describe the rate limit in docs/login.md.
Check that npm test passes on the combined result. Tell me what is ready to merge.
```

新的代理程式會以子分頁的形式，在協調代理程式下方開啟。協調代理程式會回答這些代理程式的一般問題、審查其變更，並在執行有風險的操作之前徵求您的同意。如果您定義了包含多個代理程式的[角色](/docs/workspace/shared-memory/#give-an-agent-a-role)，也可以使用該角色進行多方討論，比較不同方案：

```text
/leapmux-council --role Architect Compare Redis and in-memory storage for the login rate limit.
```

{{< video-clip src="agent-team" alt="一個代理程式將自己的 tile 分割為網格，並以子分頁啟動 3 個代理程式，各自使用專屬的 Git worktree。子分頁在側邊欄中顯示於該代理程式下方。每個子分頁中的代理程式都編輯一個檔案，第一個代理程式再回報其結果。" caption="一個代理程式啟動另外 3 個代理程式，等待其完成，並回報結果。" >}}

## 從命令列操作 {#from-the-command-line}

在主要 checkout 的 `main` 分支上，開啟 LeapMux 的終端機分頁。這樣命令就會使用這台機器與這個儲存庫。

啟動兩個代理程式，並儲存其 ID：

```sh
A=$(leapmux agent open --provider claude --worktree rate-limit --base main -q \
  --message "Add a rate limit to the login endpoint in src/, with tests. Install the dependencies first, run npm test, and commit.")
B=$(leapmux agent open --provider codex --worktree rate-limit-docs --base main -q \
  --message "Describe the rate limit of the login endpoint in docs/login.md, and commit.")
```

每個代理程式都會以您的[啟動預設值](/docs/agents/permissions/#launch-defaults)（預設為 **Smart** 權限）啟動，這會減少代理程式提問的次數。如需說明，請參閱[權限與核准](/docs/agents/permissions/)。

等到每個代理程式完成工作，或需要您回應為止：

```sh
leapmux agent wait "$A" "$B" --timeout 30m
leapmux agent requests "$A" "$B"
```

如果第二個命令顯示要求，請在該代理程式的分頁中回應，或使用 `leapmux agent approve "$A"`。然後再次執行這兩個命令。

查看兩項變更、進行合併，並執行檢查：

```sh
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit -q)"
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit-docs -q)"
git merge rate-limit
git merge rate-limit-docs
npm test
```

關閉分頁，並移除 worktree 及其分支。`worktree remove` 會拒絕刪除沒有其他副本的提交，例如您既未合併也未推送的分支上的提交：

```sh
leapmux agent close "$A" "$B" --worktree keep
leapmux worktree remove branch:rate-limit
leapmux worktree remove branch:rate-limit-docs
```

## 後續步驟 {#next-steps}

- [合併前驗證平行工作](/docs/guides/verify-parallel-work/)：在變更 `main` 之前，測試合併後的結果。
- [取得第二意見](/docs/guides/second-opinion-review/)：讓另一個代理程式審查結果。
- [關閉與刪除 worktree](/docs/workspace/close-and-delete-worktrees/)：保留或刪除工作成果，並找出舊的 worktree。
