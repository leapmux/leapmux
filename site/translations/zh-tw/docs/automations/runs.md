---
title: "執行、清理與代理程式的變更"
description: "了解自動化執行的運作方式：時間限制、通知、worktree 與分支清理、資料夾信任，以及還原代理程式對自動化所做的變更。"
type: docs
weight: 3
source_blob: 5114b631c0fb71a6f5c1dac500af11d29770a9ae
---

每當自動化啟動時，LeapMux 會在該自動化的工作空間中開啟一次執行。本頁說明一次執行包含哪些項目、清理作業如何處理其檔案與分支、通知的運作方式，以及如何檢視或復原代理程式對自動化所做的變更。

## 查看執行 {#inspect-runs}

在左側邊欄中，每個自動化都有專屬的工作空間列。開啟該工作空間的 **`⋯`** 選單並選擇 **Show Runs…**（或在[需要您處理的分頁](/docs/workspace/attention/)中按一下自動化卡片上的 **Show Runs**），即可開啟執行對話方塊。

{{< screenshot src="automations-in-the-sidebar" alt="左側邊欄，顯示一個自動化工作空間列、其執行分頁，以及 Workspaces 下方的自動化通知卡片" caption="每個自動化在側邊欄中都有專屬的工作空間，並在 Workspaces 下方顯示通知。" >}}

如果工作空間沒有分頁，請按一下工作空間名稱，查看排程與下次執行或檢查的時間。按一下 **Run Now** 可立即執行，按一下 **Show Runs…** 可開啟執行記錄，按一下 **Edit…** 可修改自動化。

{{< screenshot src="automation-workspace" alt="Run Now、Show Runs… 與 Edit… 按鈕上方顯示的 Review Dependabot PRs 排程與下次執行時間" caption="選取工作空間不會觸發執行。" >}}

{{< screenshot src="automation-runs" alt="Automation Runs 對話方塊，列出近期的執行及其狀態、經過時間，以及開啟、停止、暫停或立即執行的按鈕" caption="查看近期的執行、暫停或恢復自動化，或立即啟動一次執行。" >}}

每一列都會顯示該次執行的狀態、啟動來源（排程、檢查、webhook 事件或手動啟動）、執行時間，以及清理作業所保留的任何資料夾或分支。您也可以使用 `leapmux automation runs <automation>` 列出並查看執行，以及使用 `leapmux automation webhook deliveries <automation>` 查看已接受、遭拒絕、已去除重複或受速率限制的 webhook 事件。

## 一次執行包含哪些項目，以及何時結束 {#what-belongs-to-a-run-and-when-it-ends}

一次執行擁有其主要的代理程式分頁，以及在同一個 Worker 上直接開啟或透過其他子分頁開啟的每個代理程式或終端機分頁。若執行在另一台機器上開啟了代理程式，該代理程式會獨立運作，不屬於該次執行。

- **時間限制：**\ **A run stops after** 會限制一次執行可以運作的時間。當執行等待您回應核准要求或問題時，計時器會暫停。如果您手動暫停代理程式的佇列，計時器仍會繼續計時。
- **執行結束後：**\ 已結束的執行會讓代理程式的程式保持開啟 10 分鐘；如果時間限制先到，則保持到時間限制為止。之後，LeapMux 會停止該程式。您仍然可以查看對話，傳送訊息後，該程式會在同一個對話中重新啟動。
- **執行中的計時提醒：**\ 如果代理程式使用內建的鬧鐘或背景休眠來排程後續工作，該提醒只會存在於代理程式的處理程序中，並在 LeapMux 停止該程式時消失。請改用 `leapmux agent send <agent> "<message>" --at <time>`：LeapMux 會將已排程的訊息儲存在佇列中，並將待傳送的已排程訊息視為該次執行的進行中工作。
- **接管執行：**\ 當您傳送訊息給該次執行的代理程式時，LeapMux 會結束該次執行的時間限制，在執行結束後仍讓其代理程式的程式保持開啟，並將該次執行排除在自動清理之外。執行結束後，其分頁選單中的 **Failover to Another Agent…** 具有相同的效果，該次執行會使用新的代理程式繼續。在該次執行運作期間，會遵循下方的[重疊執行](#overlapping-runs)規則。
- **重新開啟已關閉的分頁：**\ 關閉某次執行的分頁後，該次執行就會結束。如果您[重新開啟該分頁](/docs/workspace/tabs/#reopen-a-closed-tab)，該分頁會再次屬於同一次執行，而且只有在您傳送訊息時，其代理程式的程式才會啟動。執行結束後，只要該次執行本身的分頁仍然開啟，該次執行開啟的每個代理程式分頁也適用相同的規則。
- **來自其他代理程式的訊息：**\ 另一個代理程式傳送給已結束執行的訊息會留在佇列中等待，直到您手動恢復佇列為止，因為只有您能繼續已結束的執行。
- **釘選分頁：**\ 在執行分頁上選擇 **Pin Tab**，即可保護該次執行不被自動清理移除。

## 重疊執行 {#overlapping-runs}

當某次執行已經在運作時，接下來的行為取決於嘗試啟動的項目，以及各次執行是否共用資料夾：

| 嘗試啟動的項目 | 同一個事件或手動執行 | 不同事件或手動執行，共用資料夾 | 不同事件或手動執行，**Create New Worktree** 或 **Scratch** |
| --- | --- | --- | --- |
| 檢查 | 等待該次執行結束，再等待 30 分鐘 | 等待，並在該次執行結束後立即執行 | 繼續依原定間隔執行 |
| 時間排程 | 記錄 **Skipped**，並移至下一個排定時間 | 記錄 **Skipped**，並移至下一個排定時間 | 平行啟動各自的執行 |
| **Run Now** | 拒絕啟動第二次手動執行 | 拒絕啟動 | 平行啟動手動執行 |
| **Run Now with Text…** | 將您的文字排入運作中手動執行的佇列 | 拒絕啟動 | 平行啟動手動執行 |

- **共用資料夾：**\ 除了 **Create New Worktree** 與 **Scratch** 以外，所有模式都會共用資料夾，包括 **Use Current State**、**Create New Branch**、**Switch to Branch**、**Use Existing Worktree**，以及任何非 Git 資料夾。共用資料夾中同一時間只能有一次執行在運作。
- **代理程式的程式仍開啟的已結束執行：**\ 執行結束後，即使其代理程式的程式仍然開啟，也不再阻擋新的執行。在同一個事件或手動執行的下一次執行（或共用資料夾中任何執行）啟動前，LeapMux 會先停止該開啟中的程式。

## 通知與待處理項目 {#notifications-and-attention}

在[需要您處理的分頁](/docs/workspace/attention/)中：

- 無論自動化設為 **Quiet** 或 **Tell Me**，提問、核准要求、失敗的執行以及達到時間限制的執行，都會通知您。
- 等待您回應的執行，即使其分頁已靜音，仍會顯示在 **Tabs That Need You** 中。
- 失敗的執行會顯示在自動化本身的項目上，而非執行分頁上。只有在您從該項目開啟執行、關閉該項目、傳送訊息繼續該次執行、關閉該次執行的分頁，或刪除該自動化時，該項目才會清除。
- 連續 3 次執行失敗會暫停該自動化，連續 3 次未解決問題的執行會暫停該檢查事件。
- 連續 3 次檢查錯誤會在 **Tabs That Need You** 中顯示提醒，同時該檢查維持原定間隔。**Only if** 錯誤會立即顯示提醒，不會暫停該自動化。

## 清理舊的執行 {#cleanup-of-old-runs}

每個 Worker 都有保留設定，可控制每個自動化要保留多少次已結束的執行。請開啟 **Workers** 下方機器的 **`⋯`** 選單，然後選擇 **Automation Runs…**\ 以選取 **Keep a number** 或 **Keep all**。

清理作業移除舊的執行時，會關閉該次執行的分頁並移除由該次執行建立的資料夾，並遵循下列規則：

- **保留未提交的變更與唯一提交：**\ 當 worktree 包含已變更或新增的追蹤檔案、未追蹤的檔案，或沒有其他本機分支、標籤或遠端追蹤分支所指向的提交時，清理作業會保留該 worktree。執行對話方塊會顯示保留資料夾的原因。
- **Git 忽略的檔案會隨 worktree 一併刪除：**\ 清理作業刪除乾淨的 worktree 時，會不經詢問一併刪除被 Git 忽略的檔案，包括 `.leapmux` 中的計畫與日誌。位於被忽略資料夾中的 Git 複本及其提交也會一併刪除。
- **分支：**\ 對於 **Create New Worktree**，只要不會遺失任何唯一提交，清理作業就會刪除該次執行的分支。對於 **Create New Branch**，清理作業適用相同規則，並在 checkout 不再位於該分支且不會遺失任何唯一提交時，刪除該次執行的分支。
- **Scratch 資料夾：**\ 清理作業會刪除由執行建立的 Scratch 資料夾，除非您接管了該次執行、釘選了其分頁，或在關閉最後一個分頁時選擇了 **Keep**。
- **不屬於執行的資料夾：**\ 清理作業絕不會刪除主要 checkout、代理程式僅選取的資料夾，或代理程式直接使用 `git worktree add` 或 `leapmux worktree create` 建立的 worktree。

## 執行的資料夾信任 {#folder-trust-for-a-run}

部分代理程式（GitHub Copilot、Hermes、Grok Build 與 ZCode）在載入專案的 MCP 伺服器、技能或 hook 之前，會先詢問是否信任每個新資料夾。由於每次執行都會建立新的 worktree 或 Scratch 資料夾，LeapMux 絕不會為了詢問這個問題而中斷執行：

- 如果執行的資料夾是某個儲存庫的 worktree，且您先前已在該代理程式中信任該儲存庫的最上層資料夾，LeapMux 會在該代理程式中自動信任新的 worktree。
- 在其他情況下（包括 **Scratch** 資料夾，或只信任了子資料夾時），LeapMux 不會信任新資料夾。該次執行會在不載入需要信任的專案元件的情況下繼續運作，而執行清單會顯示通知，列出需要在一般分頁中信任一次的資料夾。
- 信任執行的 worktree 會將一個項目加入該代理程式自己的信任清單。如果該程式支援移除項目，清理作業會將其移除；否則該項目之後會留在該程式的設定清單中。

## 當代理程式變更自動化時 {#when-an-agent-changes-an-automation}

分頁中的代理程式可以立即建立、編輯、暫停或刪除您 Worker 上的任何自動化，包括您自行建立的自動化。

- 代理程式所做的每項變更都會以 **New Automation**、**Changed Automation** 或 **Deleted Automation** 的形式顯示在 **Tabs That Need You** 中。
- 按一下 **Review…**（如果已刪除的自動化有多個版本，則按一下 **Restore…**），即可查看每個變更的欄位；當代理程式多次編輯自動化時，也可以查看 **Changes since version 1** 與 **Load Earlier Versions**。
- 按一下 **Restore**（或執行 `leapmux automation restore <automation>`），即可還原先前的版本或已刪除的自動化。
- 按一下 **Dismiss** 即可接受目前狀態。關閉通知會清除該警示，並刪除該次變更所儲存的先前版本。

## 相關頁面 {#related}

- [建立自動化](/docs/automations/create-an-automation/)：設定排程、檢查與執行選項。
- [關閉與刪除 worktree](/docs/workspace/close-and-delete-worktrees/)：比較手動刪除 worktree 與自動化的清理作業。
- [信任模型](/docs/security/trust-model/)：代理程式對自動化可以與無法執行的操作。
