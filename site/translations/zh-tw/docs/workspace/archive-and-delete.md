---
title: "封存或刪除工作空間"
description: "封存工作空間以保留對話記錄，或刪除工作空間。了解哪些內容會留在磁碟上、共享記憶的條目如何處理，以及如何恢復工作空間。"
type: docs
weight: 7
source_blob: 049b2ed21e8db546a38b0854c3cdff8d70a651c0
---

工作完成後，請將工作空間封存或刪除。本頁比較這兩種方式，並說明各會保留哪些內容。

## 封存或刪除 {#archive-or-delete}

如果您想保留工作空間的對話記錄，請封存工作空間。如果不需要這些對話記錄，請刪除工作空間。

| | **Archive** | **Delete** |
| --- | --- | --- |
| 執行中的代理程式與終端機 | 停止 | 停止 |
| 分頁、對話記錄與版面配置 | 保留（唯讀） | 刪除 |
| [側邊聊天](/docs/agents/side-chats/#find-a-side-chat-again) | 保留 | 在最後一次提問後保留 30 天。若要提前刪除，請在 **Side Chats** 分頁的 **All** 中刪除。 |
| [共享記憶](/docs/workspace/shared-memory/)中的條目 | 保留，但不會提供給任何代理程式 | 由您選擇 |
| 檔案、分支與 worktree | 留在磁碟上 | 留在磁碟上，但您選擇刪除的 Scratch 資料夾除外 |
| 恢復方式 | **Unarchive** | 無 |

{{< callout type="warning" >}}
刪除工作空間後無法復原。
{{< /callout >}}

1. 開啟工作空間的 **`⋯`** 選單。
2. 選擇 **Archive** 或 **Delete**。
3. 在對話方塊中確認。

您也可以將工作空間拖曳到 **Archived** 區段。相同的對話方塊隨即開啟。

如果當時有機器離線，其代理程式與終端機會在該機器再次連線時停止。

## 繼續已封存工作空間的工作 {#continue-an-archived-workspace}

已封存的工作空間會移至 **Archived** 區段。您可以閱讀其對話記錄，但無法傳送訊息、開啟分頁或變更分支。

若要繼續工作，請在工作空間的選單中選擇 **Unarchive**。LeapMux 會再次啟動該工作空間的代理程式，並繼續處理這些代理程式的輸入佇列；但已結束的[自動化執行](/docs/automations/runs/)中的代理程式除外，這些代理程式會維持停止狀態。對於自動化工作空間，取消封存只會解除因封存造成的暫停，其他任何暫停都會保留。因封存而停止的回合不會繼續，因此請告訴代理程式繼續工作。若要在終端機中啟動新的 shell，請在該終端機中按 `Enter`。

**Archived** 旁的 **`⋯`** 選單還有兩個命令。**Unarchive All** 會恢復所有已封存的工作空間。**Empty Archive…** 會刪除所有已封存的工作空間、刪除已封存工作空間所擁有的所有自動化，並將這些工作空間在共享記憶中的條目移至 **Deleted**。刪除單一自動化工作空間時，也會刪除其自動化並停止其排程與檢查。

## 決定刪除的範圍 {#decide-what-a-deletion-takes-with-it}

刪除工作空間時，如果該工作空間有下列內容，對話方塊會詢問您如何處理：

- **共享記憶中的條目：**\ 將條目移至工作空間中的某個儲存庫，或刪除條目。已刪除的條目會在共享記憶的 **Deleted** 下保留 {{< duration account-store-retention >}}。工作空間的指示則會隨著工作空間一起刪除。
- **[Scratch 資料夾](/docs/agents/start-an-agent/#work-without-a-project)：**\ 勾選核取方塊，即可一併刪除該資料夾。這會刪除資料夾中的所有檔案，且無法復原。刪除資料夾也會停止其中所有仍在回答的[側邊聊天](/docs/agents/side-chats/)。機器離線時，不會顯示此核取方塊。

刪除工作空間後，其 worktree 會留在磁碟上。若要移除這些 worktree，請參閱[清理舊的 worktree](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees)。

## 使用命令列 {#use-the-command-line}

```sh
leapmux workspace archive <workspace>
leapmux workspace unarchive <workspace>
leapmux workspace delete <workspace>
```

`leapmux workspace delete` 也會刪除該工作空間的條目。若要保留其中一部分，請先使用 `leapmux memory move <entry> --to repository` 移動這些條目。

## 相關頁面 {#related}

- [管理工作空間](/docs/workspace/workspaces/)：建立工作空間，並在側邊欄中尋找工作空間。
- [哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)：其他會停止代理程式的事件。
- [關閉與刪除 worktree](/docs/workspace/close-and-delete-worktrees/)：移除舊工作的檔案。
