---
title: "建立自動化"
description: "在 LeapMux 中建立自動化：設定排程或檢查、新增隨機延遲或 Only if 條件、選擇 Quiet 或 Tell Me，並從命令列執行。"
type: docs
weight: 1
source_blob: 92031f02a7168732f433a5f9cba8e5bc69edb9fb
---

自動化會依排程、在檢查命令失敗時，或由您手動啟動時，在您的其中一台機器上啟動程式開發代理程式。本頁說明如何建立自動化，以及各項選項的運作方式。

## 開始之前 {#before-you-begin}

您需要：

- 一台在線上的機器（Worker），且已安裝並登入代理程式的程式。
- 供代理程式使用的資料夾，或選取 **Scratch** 讓每次執行都使用全新的空白資料夾。

## 在應用程式中建立自動化 {#create-one-in-the-app}

1. 開啟左側邊欄 **Workspaces** 旁的 **`⋯`** 選單，然後選擇 **New Automation…**，或從[命令選擇區](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)執行 **New Automation…**。
2. 輸入自動化的 **Name**。儲存時，LeapMux 會建立同名的工作空間。
3. 在 **Starts on** 下方新增一或多個事件：
   - **Time：**\ 排程（例如 `weekdays 09:00` 或 `0 */6 * * *`）、時區、**Start** 延遲時間，以及機器關機時的處理方式（**Missed**）。
   - **Check：**\ 檢查命令與執行頻率。請參閱[檢查與條件](/docs/automations/checks/)。
4. 在 **Each run starts** 下方選擇機器、資料夾、Git 模式、角色、代理程式與權限。
   - 若使用 **Create New Worktree** 或 **Create New Branch**，請輸入 **Branch prefix**。每次執行都會建立以此分支前綴開頭的唯一分支。
   - 新的自動化會以您為新自動化設定的[啟動預設值](/docs/agents/permissions/#launch-defaults)（代理程式、模型、推理強度與權限）啟動。您可以在表單中變更這些設定。
   - 角色可來自您的帳號，或來自儲存庫中的 `.leapmux/conf/roles.yaml`。每次執行都會從該自動化的工作資料夾讀取 `.leapmux/conf/roles.yaml`，而不是從所建立的新 worktree 讀取。
5. 在指示方塊中撰寫任務內容。位於指示開頭的斜線命令不會當作命令執行。
6. 按一下 **Run Options** 旁的 **Change…**\ 來設定條件、時間限制或通知。
7. 按一下 **Create Automation**。

{{< screenshot src="automation-form" alt="自動化對話方塊，上方包含 Name 與 Starts on 事件，下方包含含有機器、資料夾、Scratch、Git 模式、Branch prefix、Base branch 與指示的 Each run starts" caption="自動化表單：上方為 Name 與 Starts on 事件，下方為 Each run starts。" >}}

若要稍後編輯自動化，請開啟側邊欄中該自動化工作空間的 **`⋯`** 選單，然後選擇 **Edit…**。若要不等待事件就立即啟動一次執行，請在同一個選單中選擇 **Run Now** 或 **Run Now with Text…**。

## 組合排程、檢查與條件 {#combine-schedules-checks-and-conditions}

一個自動化可以在 **Starts on** 下方包含多個事件，也可以在 **Run Options** 下方包含一個 **Only if** 命令。

| 需求 | 寫法 |
| --- | --- |
| 多個事件中任一事件觸發時就啟動（**OR**） | 在 **Starts on** 下方新增多個事件。每個事件都會啟動各自的執行。 |
| 只有在兩個檢查或條件同時成立時才啟動（**AND**） | 在同一個檢查命令或 **Only if** 中，使用 `&&` 結合兩者。 |

使用 **Create New Worktree** 或 **Scratch** 時，同一個自動化的不同事件可以平行執行，但單一事件絕不會與自身重疊。在共用資料夾中，同一時間只能有一次執行在運作。若要了解檢查、排程與 **Run Now** 在執行運作期間的行為，請參閱[重疊執行](/docs/automations/runs/#overlapping-runs)。

### 透過 Start（隨機延遲）分散執行時間 {#spread-runs-with-start-random-delay}

在時間事件中，**Start** 會設定排程時間之後的隨機延遲範圍，例如 **Up to 15 Minutes Later**。LeapMux 會在該範圍內為每次執行隨機挑選啟動時刻，避免排在整點的排程同時存取外部服務。

### 使用 Only if 條件控制是否啟動執行 {#control-runs-with-only-if}

**Only if** 是在每次排程執行或檢查觸發的執行之前執行的命令。結束代碼為 `0` 時會啟動執行，為 `1` 時會略過執行，為 `2` 以上則視為錯誤。

- 條件會在每次執行前執行，因此對於檢查事件，條件可能會在每個間隔執行一次。
- **Run Now** 不會檢查條件，而是直接啟動執行。
- 如需撰寫 **Only if** 命令且不隱藏錯誤的方法，請參閱[檢查與條件](/docs/automations/checks/)。

## 選擇 Quiet 或 Tell Me {#choose-quiet-or-tell-me}

在 **Run Options** 下方，**When a run ends** 控制執行順利完成時的行為：

- **Quiet**（預設）：已完成的執行不會出現在[需要您處理的分頁](/docs/workspace/attention/)中，也不會播放回合結束音效。代理程式仍可使用 `leapmux notify` 通知您。
- **Tell Me**：已完成的執行會出現在 **Tabs That Need You** 中，並播放回合結束音效。

在這兩種模式中，提問、核准要求、失敗以及達到時間限制的執行仍然會通知您。請參閱[執行、清理與代理程式的變更](/docs/automations/runs/#notifications-and-attention)。

## 從命令列建立並測試 {#create-and-test-from-the-command-line}

將自動化撰寫為 YAML 檔案，在不建立執行的情況下測試其檢查命令，然後儲存到 Worker 上：

```sh
leapmux automation test --file ci-watch.yaml
leapmux automation create ci-watch.yaml
leapmux automation run "Watch CI on main"
```

使用 `leapmux automation apply ci-watch.yaml` 可從同一個檔案更新現有的自動化，或使用 `leapmux automation export <automation>` 將現有的自動化寫入 YAML。具備 [`leapmux-automations` 技能](/docs/cli/agent-skills/)的代理程式也可以為您撰寫、測試並儲存自動化。

如需所有命令與旗標的說明，請參閱[自動化命令](/docs/reference/commands/automations/)。

## 相關頁面 {#related}

- [檢查與條件](/docs/automations/checks/)：結束代碼、shell、輸出限制與經測試的範例。
- [執行、清理與代理程式的變更](/docs/automations/runs/)：執行生命週期、worktree 清理與還原代理程式的變更。
- [共享記憶與角色](/docs/workspace/shared-memory/#tidy-up-regularly)：建立自動化以保持共享記憶整潔。
