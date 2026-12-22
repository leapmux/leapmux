---
title: "合併前驗證平行工作"
description: "在臨時副本中測試多個分支合併後的變更，可以在這台機器或另一台機器上進行。您的分支與 worktree 會維持原狀。"
type: docs
weight: 5
source_blob: b58a69184afe2197801383e747b6496c17a9bf29
---

兩個分支可能各自通過測試，合併後卻失敗。例如，一個代理程式重新命名某個函式，另一個代理程式則新增了對舊名稱的呼叫。Git 會合併兩項變更而不發生衝突，但 `main` 上的測試會失敗。

本指南說明如何先測試合併後的結果。LeapMux 會在獨立的副本中合併分支，並在該處執行測試，不會變更您的分支、worktree 或 `main`。

範例使用[平行執行代理程式](/docs/guides/parallel-agents/)中的 `rate-limit` 與 `rate-limit-docs` 分支。

## 開始之前 {#before-you-begin}

- 同一個儲存庫的兩個或更多 worktree。每個分支的工作成果都必須已提交。
- 可以從全新副本測試專案的命令。範例使用 `npm ci && npm test`。
- 不含子模組（submodule）的儲存庫。此項檢查不支援子模組。

## 要求代理程式檢查 {#ask-an-agent}

應用程式沒有用於此項檢查的按鈕。最快的方式是要求在該儲存庫中工作的代理程式執行。請變更名稱與命令：

```text
Check whether the branches rate-limit and rate-limit-docs work together on top of main. Use leapmux worktree overlap, preview, and verify, and run "npm ci && npm test" on the combined result. Do not merge anything. Tell me what fails and which branch causes it.
```

如果您使用 [`/leapmux-delegate`](/docs/cli/agent-skills/)，您的代理程式會在您合併之前自動執行此項檢查。

## 自行檢查 {#check-it-yourself}

在主要 checkout 中開啟 LeapMux 的終端機分頁。這樣命令就會使用這台機器與這個儲存庫。

1. 尋找兩個分支都變更過的檔案，以及合併衝突：

   ```sh
   leapmux worktree overlap --base main --check-merge branch:rate-limit branch:rate-limit-docs
   ```

   命令會列出兩個分支都變更過的檔案。同時列出兩個 worktree 的那一行會以 `clean` 或 `conflict` 開頭。如果發生衝突，請要求其中一個代理程式將另一個分支合併到自己的分支，然後重新開始。

2. 合併各分支，並將結果儲存為快照。快照包含合併後的檔案，但不包含分支與歷史記錄。分支的順序就是合併的順序：

   ```sh
   SNAP=$(leapmux worktree preview --base main branch:rate-limit branch:rate-limit-docs -q)
   ```

   如果某個 worktree 有未提交的變更，命令會停止。請要求代理程式提交這些變更。您也可以加上 `--committed` 以排除這些變更，或加上 `--working` 以納入這些變更。只有在加上 `--include-untracked <path>` 時，`--working` 才會納入新檔案。

3. 對快照執行測試：

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --require-current -- sh -c 'npm ci && npm test'
   ```

   LeapMux 會將檔案寫入臨時資料夾，在該處執行命令，然後刪除該資料夾。測試通過時，命令會顯示 `passed`，結束代碼為 0；否則會顯示 `failed` 與測試輸出的結尾部分，結束代碼為 1。使用 `--require-current` 時，如果某個分支在步驟 2 之後有所變更，結束代碼為 5。

臨時資料夾只包含 Git 追蹤的檔案，沒有 `node_modules`，也沒有 `.env`，因此您的命令必須建立所需的項目。臨時資料夾不是沙盒：命令會以您的權限執行。

測試通過後，請照常合併分支，並在 `main` 上再次執行測試。如果 `main` 在此期間有新的提交，或測試會讀取 Git 歷史記錄，這一點就很重要。

## 在另一台機器上檢查 {#check-it-on-another-machine}

如果您使用 Mac 工作但要在 Linux 上測試，或您的電腦速度太慢，請使用此方式。另一台機器必須是您的其中一個 [Worker](/docs/machines/workers/)，但不需要有儲存庫的副本。

1. 查看 LeapMux 將傳送的內容，並確認該機器已準備就緒。此步驟尚不會傳送任何內容：

   ```sh
   leapmux worktree status "$SNAP" --files
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --dry-run -- sh -c 'npm ci && npm test'
   ```

   第一個命令會列出每個檔案。請檢查其中是否有誤提交的機密資訊。

2. 傳送快照，並在該機器上執行測試：

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --allow-transfer -- sh -c 'npm ci && npm test'
   ```

重複使用 `--on`，即可同時使用多台機器。所有機器都準備就緒後，測試才會開始。

`Ctrl+C` 只會結束輸出，測試仍會繼續執行。命令會在開始時顯示此次執行的 ID。您可以使用該 ID 稍後查看結果，或停止測試：

```sh
leapmux worktree status <run> --follow
leapmux worktree cancel <run>
```

## 如果發生問題 {#if-something-goes-wrong}

- **結果中出現 `cleanup unconfirmed`：**\ LeapMux 無法確認程式是否已結束，以及臨時資料夾是否已刪除。再次執行命令之前，請先檢查該機器。
- **啟動測試執行時連線中斷：**\ 使用 `leapmux worktree status <run>`。如果顯示 `unknown`，表示 LeapMux 無法判斷測試是否已開始。請取消該次執行，然後啟動新的執行。
- **啟動時間過長：**\ 每台機器都必須在 15 分鐘內準備就緒，包括傳輸時間。透過延遲為 30 毫秒的連線傳輸 1 GiB，所需時間就已超過此限制。大小上限為 2 GiB。
- **快照已不存在：**\ LeapMux 會在 24 小時後刪除快照。請建立新的快照。
- **缺少 Git LFS 的檔案：**\ 臨時資料夾只包含小型的指標檔案。

## 後續步驟 {#next-steps}

- [審查變更並傳送評論](/docs/guides/review-a-change/)：在合併之前閱讀每個代理程式的變更。
- [從 CI 執行代理程式](/docs/guides/run-in-ci/)：不需要輸入命令即可測試每次推送。
- [`leapmux worktree verify`](/docs/reference/commands/git-and-files/#leapmux-worktree-verify)：所有旗標，以及供指令碼使用的輸出。
