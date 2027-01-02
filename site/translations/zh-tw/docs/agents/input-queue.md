---
title: "訊息排隊、排程傳送與引導代理程式"
description: "在代理程式工作時傳送訊息：將訊息送入執行中的回合、排入佇列等待下一個回合、設定排程、暫停佇列，以及處理傳送失敗的訊息。"
type: docs
weight: 4
source_blob: bed94fbad8663cf38277a3f72bdc54e476c7af6a
---

您可以在代理程式工作時傳送訊息。本頁說明代理程式何時讀取這些訊息，以及如何變更讀取時機。

| 您希望代理程式讀取訊息的時機 | 操作 |
| --- | --- |
| 現在，在執行中的回合內 | 按 `⌘Enter` / `Ctrl+Enter`，或按一下 **Send** |
| 回合結束後 | 按 `⌥⌘Enter` / `Ctrl+Alt+Enter` |
| 特定時間 | 按一下 **Send** 旁的行事曆按鈕 |
| 您允許之後 | 按一下 **Pause Queue** |

以上是預設按鍵。若要了解變更 composer 設定後適用的按鍵，請參閱[鍵盤快速鍵](/docs/preferences/keyboard-shortcuts/)。

## 在代理程式工作時傳送訊息 {#send-a-message-while-the-agent-works}

{{< video-clip src="input-queue-steering" alt="代理程式工作時，一則後續訊息進入佇列、向上移動、經過編輯，然後透過 Steer 送入執行中的回合" caption="將訊息排入佇列、向上移動、加以編輯，然後送入執行中的回合來引導代理程式。" >}}

「在執行中引導」（steer）是指將訊息送入代理程式執行中的回合。代理程式會在下一個步驟讀取該訊息，且不會遺失已完成的工作。若要糾正代理程式或補充細節，請使用「在執行中引導」。

「輸入佇列」是等待中訊息的清單。上一個回合已經結束，且代理程式沒有執行中的背景工作時，第一則訊息就會開始新的回合。若要交代下一項工作，請使用佇列。

1. 在代理程式工作時輸入訊息。
2. 若要引導代理程式，請按 `⌘Enter` / `Ctrl+Enter`。訊息會出現在聊天中。
3. 若要改為將訊息排入佇列，請按 `⌥⌘Enter` / `Ctrl+Alt+Enter`。訊息會出現在 composer 上方的清單中，並標示 **Queued**。

composer 的 **+** 選單中的 **Send and Steer** 會對調這兩組按鍵。停用此選項時，`⌘Enter` / `Ctrl+Enter` 會將訊息排入佇列，而加上 `⌥` / `Alt` 的按鍵則會引導代理程式。

LeapMux 將佇列保存在代理程式所在的機器上。重新載入頁面、在其他裝置上開啟 LeapMux，或重新啟動 LeapMux 時，訊息都會保留。

在命令列中，`leapmux agent send` 會將訊息送入執行中的回合，與應用程式中 `⌘Enter` / `Ctrl+Enter` 的預設行為相同。如果代理程式當時無法接收訊息，訊息會在佇列中等待。此時，輸出內容會說明原因，並指出哪個命令能讓代理程式更早收到該訊息。

下列選項可以變更傳送方式：

- `--queue` 會將訊息排入佇列，代理程式會在執行中的回合結束後讀取該訊息。
- `--at +10m` 會為訊息設定排程。
- 如果執行中的回合無法接收訊息，`--steer` 會失敗。此時，訊息會在佇列中等待。
- `--preempt` 會中斷執行中的回合，並接著傳送該訊息。此選項適用於所有代理程式，但回合中尚未完成的工作會遺失。

使用 `--wait` 時，命令會等待代理程式回覆您的訊息。除非加上 `--steer` 或 `--preempt`，否則這類訊息會排入佇列。

## 變更等待中的訊息 {#change-the-messages-that-wait}

{{< screenshot src="input-queue" alt="composer 上方有 3 則佇列中的訊息。其中 2 則有 Move Up、Move Down、Edit、Delete 與 Steer 按鈕。第 3 則已設定排程，並顯示日期與時間。composer 顯示 Pause Queue、Interrupt、行事曆按鈕與 Send" caption="composer 上方的輸入佇列。最後一則訊息已設定排程。" >}}

佇列中的每則訊息都有下列控制項：

| 控制項 | 作用 |
| --- | --- |
| **Steer** | 將訊息送入執行中的回合。 |
| **Move Up**、**Move Down** | 變更順序。您也可以拖曳訊息。 |
| **Edit** | 將訊息放回 composer，讓您變更文字或時間。 |
| **Take Over** | 當佇列中的某則訊息已在某個 composer 中（例如在其他裝置上）時，會取代 **Edit**。 |
| **Delete** | 移除訊息。按一下，然後再按一下以確認。 |

當 composer 為空時，`⌘Enter` / `Ctrl+Enter` 會將代理程式可以接收的第一則訊息送入執行中的回合。如果佇列已暫停，此按鍵會先恢復佇列。如果該訊息顯示的是 **Preempt** 而不是 **Steer**，此按鍵的作用就與 **Preempt** 相同。請參閱[訊息顯示 Preempt 而不是 Steer](#the-message-shows-preempt-and-not-steer)。

如果代理程式在讀取引導訊息之前就將其捨棄（例如在中斷之後），LeapMux 會將該訊息放回佇列，並在聊天中說明。

## 設定訊息的排程 {#schedule-a-message}

1. 輸入訊息，然後按一下 **Send** 旁的行事曆按鈕（**Schedule Send**）。
2. 選擇日期與時間，然後按一下 **Schedule**。
3. 按一下 **Send**。

{{< screenshot src="schedule-send-popover" alt="彈出式視窗，其中有 Send not earlier than 欄位、日期與時間，以及 Clear Schedule、Cancel 與 Schedule 按鈕" caption="時間採用瀏覽器的時區。" >}}

訊息會在佇列中等待，直到該時間為止。之後會與其他等待中的訊息一起排隊，因此仍在執行的回合會先結束。代理程式所在的機器必須處於開機狀態。如果機器當時已關機，訊息會等到 LeapMux 再次於該機器上執行時才送出。

## 暫停與恢復佇列 {#pause-and-resume-the-queue}

若要先準備訊息而不立即傳送，請按一下 **Pause Queue**。執行中的回合會繼續，**Send** 按鈕會顯示為 **Queue**，所有新訊息都會等待。**Resume Queue** 會讓佇列再次開始運作。

在下列情況中，LeapMux 會自行暫停佇列，並在 composer 上方的通知中說明原因：

- 您或其他代理程式中斷了該代理程式。
- 代理程式已停止。
- LeapMux 在代理程式工作時重新啟動，例如為了更新。
- 訊息沒有送達代理程式，或可能沒有送達。
- 代理程式需要重新登入。請參閱[復原登入狀態](#recover-a-login)。
- [自動化執行](/docs/automations/runs/)已結束。來自其他代理程式的訊息會在此等待，直到您手動恢復佇列為止。

查看原因、檢查等待中的訊息，然後按一下通知中的 **Resume**。

## 自動重試 {#automatic-retries}

發生錯誤後，LeapMux 可以要求代理程式繼續工作。您會在佇列中看到一則已排程的訊息：

- **Auto-retry (usage limit)（自動重試：用量限額）：**\ 代理程式已達到方案的限額，並回報了限額重設的時間。訊息會在該時間後不久送出。
- **Auto-retry (server error)（自動重試：伺服器錯誤）：**\ 模型服務發生暫時性錯誤，導致回合結束。訊息會在大約 10 秒後送出。如果繼續發生錯誤，LeapMux 等待的時間會逐漸加長，最長約 3 分鐘。

您可以像處理自己的訊息一樣，編輯或刪除這類訊息。只要有一個回合成功，LeapMux 就會移除這類訊息。LeapMux 不限制重試次數。如果您不希望代理程式繼續工作，請刪除該訊息。

## 來自其他代理程式的訊息 {#messages-from-other-agents}

其他代理程式可以使用 `leapmux agent send` 傳送訊息。聊天與佇列會顯示傳送該訊息的分頁圖示與標題。您可以移動、刪除這類訊息，或將其送入執行中的回合，但無法編輯。以 `/` 開頭的訊息會當作命令執行，與您自己的訊息相同。

## 如果發生問題 {#if-something-goes-wrong}

### 訊息沒有送達代理程式 {#a-message-did-not-reach-the-agent}

訊息顯示 **Failed** 或 **Delivery uncertain**，其後的訊息則會等待。查看訊息中的錯誤，然後按一下 **Retry**（圓形箭頭），或刪除該訊息。

**Delivery uncertain** 表示代理程式可能已收到該訊息。請先查看聊天內容，因為重試可能會將訊息傳送第二次。LeapMux 會要求您確認這類重試。

### 即使在執行中引導，附有檔案的訊息仍在等待 {#a-message-with-a-file-waits-although-you-steered-it}

下列代理程式在回合中只接受部分類型的檔案。附有其他類型檔案的訊息會等到下一個回合。

- Claude Code、Grok Build、ZCode 與 Hermes 接受文字檔與圖片。
- Command Code 只接受文字檔。

對於 ZCode 與 Hermes，LeapMux 會將引導訊息中的圖片儲存在 `.leapmux/uploads/`。此資料夾位於 Git worktree 的根目錄下；若不在 Git 儲存庫中，則位於工作目錄下。代理程式接著會讀取該檔案。

### 訊息顯示 Preempt 而不是 Steer {#the-message-shows-preempt-and-not-steer}

代理程式此刻無法在回合中接收訊息，例如 GitHub Copilot 正在壓縮脈絡時。您的訊息會在佇列中等待。**Preempt** 會讓該訊息成為代理程式接下來讀取的訊息：

- **在回合中：**\ LeapMux 會中斷該回合。回合中尚未完成的工作會遺失。
- **代理程式正在壓縮脈絡時：**\ LeapMux 不會中斷脈絡壓縮。訊息會顯示 **Next, waiting for the compaction to end**（下一則，等待脈絡壓縮結束）。當脈絡壓縮結束且回合繼續時，LeapMux 會中斷該回合。

若要取消等待中的搶先傳送（Preempt），請編輯或刪除該訊息，或暫停佇列。如果您對另一則訊息使用搶先傳送，該訊息會取代前一則搶先傳送的訊息。如果代理程式尚未讀取某則引導訊息，則可能會先讀取該引導訊息。

有兩組按鍵的作用與 **Preempt** 相同：

- **composer 為空時：**\ `⌘Enter` / `Ctrl+Enter`。作用於第一則顯示 **Preempt** 的訊息。
- **composer 中有文字時：**\ `⌥⌘Enter` / `Ctrl+Alt+Enter`，但只有在 **Send and Steer** 停用時才適用。此按鍵會以搶先傳送的方式送出您的文字。

### 復原登入狀態 {#recover-a-login}

當 Codex 需要重新登入時，其佇列會停止，composer 上方的通知會提供 **Recover Login**。

1. 在執行代理程式的機器上重新登入 Codex。
2. 按一下通知中的 **Recover Login**。隨即開啟對話方塊，其中已選取 **This tab**。若要包含此機器上所有需要重新登入的 Codex 分頁，請選取 **This Worker**。若要包含您的所有機器，請選取 **All Workers**。
3. 按一下對話方塊中的 **Recover Login**。這會停止這些分頁中仍在執行的工作，並以新的登入資訊重新啟動代理程式。

佇列隨後會繼續運作，除非是您自己暫停的。先前傳送失敗的訊息會等待，直到您按一下 **Retry**。

### 佇列不再接受訊息 {#the-queue-takes-no-more-messages}

一個佇列最多可容納 100 則訊息與 100 MiB 的檔案。請刪除一則訊息，或等待代理程式讀取其中一則。

## 相關頁面 {#related}

- [與代理程式聊天](/docs/agents/chat/)：附加檔案與停止回合。
- [重新啟動、繼續與分叉](/docs/agents/restart-and-fork/)：重新啟動對佇列的影響。
- [在指令碼中等待代理程式](/docs/cli/waits-and-events/)：從命令列傳送訊息並讀取回覆。
- [`leapmux agent queue`](/docs/reference/commands/agents/#leapmux-agent-queue)：從命令列讀取與變更佇列。
