---
title: "重新啟動、繼續與分叉"
description: "在更新或重新登入後於分頁中重新啟動代理程式、在新分頁中繼續先前的工作階段、分叉對話，以及處理無法啟動的代理程式。"
type: docs
weight: 6
source_blob: 5989879c168e70379886a66919cce6e0e292e339
---

本頁說明如何載入新版的代理程式、如何繼續先前的對話，以及如何從同一個對話嘗試第二個方向。

| 目的 | 操作 | 結果 |
| --- | --- | --- |
| 載入新版本、新的登入資訊，或變更後的 MCP 設定 | [重新啟動](#restart-an-agent) | 同一個分頁與同一個對話 |
| 繼續目前沒有分頁的對話 | [繼續](#resume-an-old-session) | 含有先前對話的新分頁 |
| 嘗試另一個方向，並保留原本的方向 | [分叉](#fork-a-conversation) | 含有對話副本的新分頁 |
| 讓代理程式忘記對話並重新開始 | 傳送 `/clear` | 同一個分頁，脈絡為空 |

LeapMux 也會自行繼續代理程式的工作階段。LeapMux 在停止後再次啟動時，每個代理程式分頁都會顯示其聊天內容，代理程式則會在您傳送下一則訊息時繼續對話；但已結束的[自動化執行](/docs/automations/runs/)中的代理程式除外，LeapMux 不會自動繼續其工作階段。若要了解哪些情況會使代理程式停止，請參閱[哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)。

## 重新啟動代理程式 {#restart-an-agent}

重新啟動會結束代理程式的處理程序，並在同一個分頁中再次啟動。這會停止代理程式的回合與背景工作。分頁會保留其位置、資料夾、設定、聊天、草稿與佇列。

1. 在分頁上按一下滑鼠右鍵，或開啟 composer 的 **+** 選單，然後選取 **Restart Agent…**。隨即開啟對話方塊，其中已選取 **This tab**。
2. 按一下 **Restart Tab**。如果代理程式正在忙碌，對話方塊會加以說明，按鈕則會變成 **Stop Work and Restart**。若要讓代理程式先完成工作，請按一下 **Cancel**。

LeapMux 會要求代理程式繼續其對話。部分代理程式要到您傳送下一則訊息時才會檢查能否繼續。

Hermes 分頁顯示的則是 **Restart Hermes Gateway…**，因為所有 Hermes 分頁共用一個背景服務。請參閱[重新啟動 Hermes 閘道](/docs/agents/hermes-gateway/)。

請在代理程式閒置時進行更新，因為更新可能會取代對話正在使用的程式。LeapMux 會在部分代理程式執行期間停用其自動更新，[該代理程式的頁面](/agents/)會註明這一點。其他代理程式則可能隨時自行更新。

### 重新啟動多個代理程式 {#restart-several-agents}

在對話方塊中，選擇 **This Worker** 會包含此機器上同一種代理程式的所有分頁，選擇 **All Workers** 則會包含您的所有機器。Worker 是在機器上執行代理程式的程式。接著：

1. 開啟 **View Affected Tabs**，取消勾選每個您不想變動的分頁。
2. 按一下顯示分頁數量的按鈕（例如 **Restart 3 Tabs**），或按一下 **Stop Work and Restart**。
3. 當訊息提供 **View Results** 時，按一下即可查看每個分頁的結果。

對話方塊只會列出同一種代理程式，不包含已封存的工作空間與離線的機器。對話方塊也不包含子代理程式，因為子代理程式在其主要代理程式的處理程序中執行。

在命令列中，請列出您要重新啟動的代理程式：

```sh
leapmux agent restart <agent> <agent>
```

除非您加上 `--allow-busy`，否則此命令會拒絕重新啟動忙碌中的代理程式。此命令會逐一重新啟動代理程式，並在第一次失敗時停止。錯誤訊息會說明哪些代理程式已重新啟動，哪些沒有。

## 透過容錯移轉切換代理程式 {#switch-agents-with-failover}

開啟代理程式分頁的選單，選取 **Failover to Another Agent…**。選取接手的代理程式，視需要加入交接備註，再按一下 **Fail Over**。回合失敗時，composer 上方也會顯示 **Failover…**。

LeapMux 會先啟動接手的代理程式，再停止上一個提供者的代理程式。接手的代理程式會保留原本的 tile、worktree、角色與可移轉的佇列訊息。依賴上一個提供者原生核准要求或提問的輸入會留在先前的嘗試中。LeapMux 會將這些輸入回報為未送達。

開啟 **Info** 並按一下 **Previous Attempt**，即可閱讀先前的對話記錄。按一下 **Open in Tab**，即可在接手的代理程式旁顯示這份唯讀對話記錄。關閉對話記錄後，接手的代理程式仍會繼續執行。只要 LeapMux 仍保留關聯，使用先前代理程式的 ID 查詢目前的分頁時，就會找到接手的代理程式。分叉會建立一個有獨立工作階段的分頁。

{{< screenshot src="agent-failover" alt="Failover to Another Agent 對話方塊，顯示目前分頁、接手選項、交接備註與 Fail Over 按鈕。" >}}

若要使用命令列切換，請執行 `leapmux agent failover <agent> --provider codex`。

## 繼續先前的工作階段 {#resume-an-old-session}

一個工作階段就是代理程式檔案中的一個對話。您在 LeapMux 中關閉的工作階段可以繼續使用，您在終端機中開始的工作階段也可以。

1. [開啟啟動器](/docs/agents/start-an-agent/)，然後選擇先前工作階段的機器、資料夾與代理程式。
2. 按一下訊息輸入框上方的 **Options**。
3. 在 **Resume an existing session** 下方，選取工作階段。清單會顯示此資料夾中最近幾個工作階段的標題，以及距今多久。
4. 輸入訊息並按一下 **Send**，或按一下 **Open Without Sending**。

如果工作階段來自終端機，請先在終端機中結束代理程式，再繼續該工作階段。兩個程式同時使用同一個工作階段，可能會損壞該工作階段。新的聊天開始時可能不會顯示先前的訊息，但代理程式仍記得這些訊息。

清單最多包含 50 個最新的工作階段，且不包含已開啟分頁正在使用的工作階段。若要使用其他工作階段，請選取 **Enter a session ID…**。如果 LeapMux 找不到任何工作階段，則會顯示用來輸入 ID 的欄位，而不顯示清單。對於將工作階段保存在檔案中的代理程式（例如 Pi），您也可以輸入該檔案的路徑。

繼續先前的工作階段時，不一定會以新代理程式的模式啟動。Claude Code 會以 **Default** 啟動，此模式比 **Auto Mode** 更常詢問您。請檢查 composer 下方的模式。

## 分叉對話 {#fork-a-conversation}

分叉會開啟第二個代理程式，該代理程式知道同一個對話的內容。此後，兩個代理程式各自獨立。

1. 等待代理程式完成其回合。
2. 在其分頁上按一下滑鼠右鍵，然後選取 **Fork Agent…**。啟動器隨即開啟，並帶入該代理程式的設定。
3. 選擇要複製的內容：
   - **Conversation history** 會複製對話與設定。分叉會在同一台機器上執行。
   - **Settings only** 會複製代理程式、模型、選項與資料夾，並開始空白的對話。即使代理程式正在忙碌，或要使用另一台機器，也可以選擇此項。
4. 若要讓分叉使用自己的檔案，請按一下顯示 Git 模式的按鈕，然後選取 **Create New Worktree**。
5. 輸入第一則訊息並傳送。

分叉會保留代理程式的脈絡與[角色](/docs/workspace/shared-memory/#give-an-agent-a-role)，並可使用其模型服務的提示詞快取。您新增到第一個代理程式的資料夾不會帶入分叉。請在啟動器中再次新增這些資料夾。

部分代理程式只能將對話複製到同一個資料夾。當您選擇其他資料夾或新的 worktree 時，啟動器會說明這一點。若要在該處啟動，請選擇 **Settings only**。

從命令列操作：

```sh
leapmux agent fork <agent> "Try it with a queue" --worktree try-queue
leapmux agent fork <agent> --fresh --title reviewer
```

第一個命令會將對話複製到新的 worktree。`--fresh` 則只會複製設定。請參閱 [`leapmux agent fork`](/docs/reference/commands/agents/#leapmux-agent-fork)。

## 如果發生問題 {#if-something-goes-wrong}

### 代理程式沒有啟動 {#the-agent-does-not-start}

分頁會顯示代理程式的名稱與「failed to start」（啟動失敗），並附上錯誤訊息。

1. 查看錯誤訊息。錯誤訊息通常會說明缺少程式，或代理程式需要登入。
2. 在執行代理程式的機器上修正問題。
3. 按一下錯誤下方的 **Restart Agent…**。

如果代理程式無法繼續其對話，LeapMux 會保留聊天內容，不會以空白的工作階段取代。若要在同一個分頁中開始新的工作階段，請傳送 `/clear`。如果找不到原因，請參閱[解決代理程式與終端機問題](/docs/troubleshooting/agents-and-terminals/)。

如果分頁顯示 **Review Instructions**，表示代理程式在啟動之前需要您回應。

### 代理程式正在執行，但沒有讀取您的訊息 {#the-agent-runs-but-it-does-not-read-your-messages}

啟動失敗會暫停佇列。檢查等待中的訊息，然後按一下 composer 上方的 **Resume**。您自己設定的暫停在重新啟動後也會保留。如果重新啟動的結果說明某個子代理程式的輸入仍處於暫停狀態，請開啟該分頁，並在其中按一下 **Resume**。請參閱[暫停與恢復佇列](/docs/agents/input-queue/#pause-and-resume-the-queue)。

### 重新啟動沒有套用到每個分頁 {#the-restart-did-not-reach-every-tab}

| 結果 | 處理方式 |
| --- | --- |
| **Skipped** | 檢查之後，分頁有所變更。請再執行一次重新啟動。 |
| **Refused** | LeapMux 沒有重新啟動此分頁，例如因為無法連線到該機器。結果下方的文字會說明原因。 |
| **Failed** | 開啟該分頁並查看錯誤訊息。 |
| **Unconfirmed** | LeapMux 無法得知結果，例如因為連線中斷。請先檢查該分頁，因為代理程式之後仍可能重新啟動。 |
| **Not attempted** | LeapMux 在出現無法確認的結果後停止。請針對這些分頁再執行一次重新啟動。 |

在對話方塊中，**Retry Checks** 會重新尋找 LeapMux 無法檢查的分頁。您也可以略過這些分頁，只重新啟動其他分頁。

## 相關頁面 {#related}

- [啟動代理程式](/docs/agents/start-an-agent/)：啟動器及其選項。
- [訊息排隊、排程傳送與引導代理程式](/docs/agents/input-queue/)：等待中的訊息會如何處理。
- [您的機器（Worker）](/docs/machines/workers/)：重新啟動機器上的所有項目，而不只是一個代理程式。
