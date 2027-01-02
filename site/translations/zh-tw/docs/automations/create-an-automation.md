---
title: "建立自動化"
description: "在 LeapMux 中建立自動化：設定排程或檢查、新增隨機延遲或 Only if 條件、選擇 Quiet 或 Tell Me，並從命令列執行。"
type: docs
weight: 1
source_blob: 16afe5adc70b241e1e25b7e69a05563f6314f48d
---

建立自動化後，可以依排程、在檢查後或透過 webhook 啟動代理程式或執行終端機命令。您也可以手動啟動一次執行。

## 開始之前 {#before-you-begin}

您需要：

- 一台在線上的機器（Worker）。若要執行代理程式，請先安裝代理程式並登入。
- 一個工作資料夾。也可以選取 **Scratch**，讓每次執行都使用全新的空白資料夾。

## 在應用程式中建立自動化 {#create-one-in-the-app}

1. 開啟左側邊欄 **Workspaces** 旁的 **`⋯`** 選單，然後選擇 **New Automation…**，或從[命令選擇區](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)執行 **New Automation…**。
2. 輸入自動化的 **Name**。儲存時，LeapMux 會建立同名的工作空間。
3. 在 **Starts on** 下方新增一或多個事件：
   - **Time：**\ 排程（例如 `weekdays 09:00` 或 `0 */6 * * *`）、時區、**Start** 延遲時間，以及機器關機時的處理方式（**Missed**）。
   - **Check：**\ 檢查命令與執行頻率。請參閱[檢查與條件](/docs/automations/checks/)。
   - **Webhook：**\ 一個 HTTPS 端點，會在外部系統通知 LeapMux 時啟動執行。請參閱[透過 webhook 啟動](#start-from-a-webhook)。
4. 在 **Each run starts** 下方選取 **Agent** 或 **Terminal**。選取機器、資料夾與 Git 模式。
   - 若使用 **Create New Worktree** 或 **Create New Branch**，請輸入 **Branch prefix**。每次執行都會建立以此分支前綴開頭的唯一分支。
   - 執行代理程式時，會套用您為新自動化設定的[啟動預設值](/docs/agents/permissions/#launch-defaults)（代理程式、模型、推理強度與權限）。您可以在表單中變更這些設定。
   - 角色可來自您的帳號，或來自儲存庫中的 `.leapmux/conf/roles.yaml`。每次執行都會從該自動化的工作資料夾讀取 `.leapmux/conf/roles.yaml`，而不是從所建立的新 worktree 讀取。
5. 指定工作內容。
   - 若選取 **Agent**，請選取角色、代理程式與權限。使用 Markdown 撰寫指示。指示開頭的斜線命令不會當作命令執行。
   - 若選取 **Terminal**，請選取 shell 並輸入命令。Worker 會使用您的作業系統帳號直接執行該命令。shell 收到的是已儲存的命令，不含檢查的輸出或 webhook 的文字。
6. 按一下 **Run Options** 旁的 **Change…**\ 來設定條件、時間限制或通知。
7. 按一下 **Create Automation**。

{{< screenshot src="automation-form" alt="自動化表單，上方為 Name 與 Starts on 事件，下方的 Each run starts 包含機器、資料夾、Scratch、Git 模式、Branch prefix、Base branch 與指示" caption="自動化表單：上方為 Name 與 Starts on 事件，下方為 Each run starts。" >}}

若要稍後編輯自動化，請開啟側邊欄中該自動化工作空間的 **`⋯`** 選單，然後選擇 **Edit…**。LeapMux 會在自動化分頁中開啟 **Configuration**。若要立即執行而不等待事件，請在同一個選單中選取 **Run Now**。執行代理程式時，可以選取 **Run Now with Text…**\ 加入一則訊息。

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

## 透過 webhook 啟動 {#start-from-a-webhook}

當外部指令碼、CI 工作或服務向 Hub 傳送 HTTPS 請求時，webhook 事件就會啟動自動化。請從下列兩種模式中擇一：

| 模式 | 所需權限 | 主體 | 離線的 Worker |
| --- | --- | --- | --- |
| **Doorbell** | `automation:fire` | 僅限空白 | 傳回 `503` |
| **Sealed Mailbox** | `automation:deposit` | 端對端加密的酬載 | 在 Hub 上排入佇列，最多保留 24 小時 |

{{< screenshot src="automation-webhook" alt="自動化表單，顯示包含 Doorbell 與 Sealed Mailbox 模式、端點 URL、簽章機密資訊控制項與速率限制的 Webhook 事件" caption="在 Starts on 中設定 Doorbell 或 Sealed Mailbox webhook 事件。" >}}

- **Doorbell：**\ 傳送空白通知以喚醒在線上的 Worker。當自動化會自行讀取最新狀態（例如執行 `gh` 或 `git fetch`）時，請使用此模式。
- **Sealed Mailbox：**\ 在將請求主體與標頭傳送至 Hub 之前，先以 Worker 的公開金鑰加密，因此 Hub 只會儲存密文，並在 Worker 離線時將事件排入佇列。每個 Worker 的信箱最多可保存 256 個待處理事件或 16 MiB。
- **簽章機密資訊：**\ 每個 **Sealed Mailbox** webhook 事件都可以在 Worker 上驗證 HMAC-SHA256 簽章（Doorbell 事件僅傳送空主體，不使用簽章機密資訊）。Worker 會將該機密資訊儲存在自動化 YAML 檔案之外。您可以在表單中管理，或使用 `leapmux automation webhook secret set`、`rotate` 與 `clear` 命令管理。
- **速率限制與去除重複：**\ 在事件上設定 **Max runs per hour**，並附上來源端提供的傳送 ID 標頭，以防止重試時重複啟動執行。若要查看近期的傳送記錄，請執行 `leapmux automation webhook deliveries <automation>`。
- **使用指令碼或中繼程式觸發：**\ 執行 `leapmux automation fire` 可觸發 Doorbell，執行 `leapmux automation fire --seal` 可加密並投遞酬載，或在外部 webhook 來源旁執行 `leapmux automation relay`，使用該 Worker 釘選的公開金鑰密封原始主體與簽章標頭，並轉送至 Hub 信箱供 Worker 端驗證。當 Worker 在線上時，先連線至該 Worker 一次，讓 CLI 釘選其公開金鑰；之後即使該 Worker 離線，也可以密封事件。

## 選擇 Quiet 或 Tell Me {#choose-quiet-or-tell-me}

在 **Run Options** 下方，**When a run ends** 控制執行順利完成時的行為：

- **Quiet**（預設）：已完成的執行不會出現在[需要您處理的分頁](/docs/workspace/attention/)中，也不會播放回合結束音效。代理程式仍可使用 `leapmux notify` 通知您。
- **Tell Me**：已完成的執行會出現在 **Tabs That Need You** 中，並播放回合結束音效。

在這兩種模式中，提問、核准要求、失敗以及達到時間限制的執行仍然會通知您。請參閱[執行、清理與代理程式的變更](/docs/automations/runs/#notifications-and-attention)。

## 從命令列建立並測試 {#create-and-test-from-the-command-line}

若要在終端機中執行命令，請用 `terminal` 區段取代 `agent` 與 `instruction`。以下範例會在每週一到週五執行 `git status`。將 `/src/api` 換成您的儲存庫資料夾。

```yaml
name: Repository status
events:
  - time: weekdays 09:00
terminal:
  working_dir: /src/api
  command: |
    git status --short
```

將範例儲存為 `ci-watch.yaml`。建立自動化並啟動一次執行。

```sh
leapmux automation create ci-watch.yaml
leapmux automation run "Repository status"
```

如果檔案中有檢查或 **Only if** 條件，可以使用 `leapmux automation test --file ci-watch.yaml` 測試這些檢查或條件，無須啟動執行。

使用 `leapmux automation apply ci-watch.yaml` 可從同一個檔案更新現有的自動化，或使用 `leapmux automation export <automation>` 將現有的自動化寫入 YAML。具備 [`leapmux-automations` 技能](/docs/cli/agent-skills/)的代理程式也可以為您撰寫、測試並儲存自動化。

如需所有命令與旗標的說明，請參閱[自動化命令](/docs/reference/commands/automations/)。

## 相關頁面 {#related}

- [檢查與條件](/docs/automations/checks/)：結束代碼、shell、輸出限制與經測試的範例。
- [執行、清理與代理程式的變更](/docs/automations/runs/)：執行生命週期、worktree 清理與還原代理程式的變更。
- [共享記憶與角色](/docs/workspace/shared-memory/#tidy-up-regularly)：建立自動化以保持共享記憶整潔。
