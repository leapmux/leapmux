---
title: "與代理程式聊天"
description: "向程式開發代理程式傳送訊息與檔案、停止回合、檢視工具呼叫與差異、追蹤目標與子代理程式，以及變更模型或推理強度。"
type: docs
weight: 2
source_blob: b84415b4f6a395ace0e5c9ecb5dcdc1573a286c0
---

本頁說明如何向代理程式傳送訊息與檔案、如何停止代理程式、如何檢視其工作內容，以及如何變更其設定。

{{< screenshot src="coding-agent-chat" alt="代理程式分頁，其中有 Go 檔案的差異，下方是測試命令，composer 上方是帶有 Deny 與 Allow 按鈕的核准要求，狀態列則顯示分支、模型、推理強度與模式" caption="代理程式變更了一個檔案，並在執行測試之前詢問您。" >}}

## 傳送訊息 {#send-a-message}

composer 是聊天下方的訊息輸入框。輸入訊息，然後按 `⌘Enter` / `Ctrl+Enter`，或按一下 **Send**。代理程式隨即開始一個回合，也就是從您的訊息到代理程式最後一則回覆之間的工作。

- composer 會在您輸入時套用 Markdown 格式，例如 `**bold**`、清單與程式碼區塊。按 `Enter` 會換行。`cp ~/a ~/b` 或 `*.ts` 等命令與程式碼會維持您輸入時的原樣，代理程式收到的字元也完全相同。
- 若要只按 `Enter` 就傳送訊息，請開啟 composer 的 **+** 選單，然後停用 **Send with ⌘⏎**（在 Windows 與 Linux 上為 **Send with Ctrl+⏎**）。[鍵盤快速鍵](/docs/preferences/keyboard-shortcuts/)列出 composer 的所有按鍵。
- 以 `/` 開頭的訊息會執行代理程式的命令。有兩個命令適用於所有代理程式：`/clear` 會在同一個分頁中開始脈絡為空的新工作階段，`/compact` 則會要求代理程式摘要對話內容，以釋出脈絡空間。聊天會保留先前的訊息。
- 在 composer 中輸入 `/`、`$`（適用於使用此符號的代理程式，例如 Codex）、`@`、`:` 或 `&`，即可開啟自動完成，搜尋技能、工作空間實體與檔案、表情符號短碼與 Unicode 字元。您也可以按 `⇧⌘P` / `Ctrl+Shift+P` 並輸入 `/`，從命令選擇區中尋找並準備或執行技能。
- `@` 會依名稱尋找分頁、工作空間或檔案。輸入至少兩個字元後，也會[搜尋](/docs/workspace/search/)代理程式所在 Worker 上的 artifact、共享記憶與自動化的內容。
- 若要插入表情符號，請按 `⇧⌘.` / `Ctrl+Shift+.`，或在命令選擇區中選取 **Insert Emoji**。若要插入 Unicode 字元，請按 `⌥⌘.` / `Ctrl+Alt+.`，或選取 **Insert Unicode Character**。
- 在聊天或代理程式的啟動草稿中，也可以從斜線命令的自動完成清單中選取 `/emoji` 或 `/unicode`。如果代理程式提供同名技能，LeapMux 會優先採用該技能。此時請使用快速鍵或命令選擇區中的命令來開啟選取器。
- 在選取器中，可以在 **Emoji** 與 **Unicode** 之間切換。您可以依類別瀏覽或依名稱搜尋。搜尋 Unicode 字元時，也可以輸入碼位（例如 `U+2192`）或字元實體（例如 `&middot;`）。按一下其中一個結果或按 `Enter`，即可在游標所在位置插入字元，或以該字元取代選取的內容。選取器與表情符號短碼建議共用您的膚色設定。
- 輸入完整的表情符號短碼（例如 `:laugh:`）或可見的 HTML 字元實體（例如 `&middot;`）時，會自動替換為對應字元。緊接著按一次 `Backspace` 即可還原您輸入的文字。您可以在 **Preferences → Chat & Composer → Auto-replace emoji and entity shortcodes** 中停用此功能。

您也可以在代理程式工作時傳送訊息。如需代理程式何時讀取該訊息的說明，請參閱[訊息排隊、排程傳送與引導代理程式](/docs/agents/input-queue/)。

## 在側邊聊天中提問 {#ask-in-a-side-chat}

側邊聊天可以回答問題，而不會變更對話。代理程式會繼續目前的回合，您的問題與回答都不會進入代理程式的對話記錄或輸入佇列。

1. 選取您不了解的內容：聊天中的文字、檔案或差異中的行、artifact 的一部分，或終端機中的輸出。
2. 在隨即出現的小型工具列中，按一下 **Ask in Side Chat…**。選取的文字上方會開啟一張卡片；如果空間不足，則會在下方開啟。在檔案或差異中，卡片會在選取的行下方開啟。
3. 輸入問題，然後按一下 **Ask**。您可以在回答下方繼續追問。

若要不選取任何內容，直接針對代理程式的工作提問，請在該代理程式的 composer 中輸入 `/btw <question>` 並傳送，或按一下 composer 下方的 **/btw**。此時，卡片會在 composer 上方開啟。訊息的選單、工作階段目標的選單，以及[所選頁面元素](/docs/workspace/browser/#ask-about-an-element)的方塊也提供 **Ask in Side Chat…**。

{{< screenshot src="side-chat" alt="代理程式正在工作，其 composer 上方有一個側邊聊天，顯示問題、回答，以及用來複製回答與將回答貼到聊天中的按鈕。" >}}

每個回答下方都有下列按鈕：

- **Copy** 會將回答複製到剪貼簿。
- **Paste into Chat** 會將回答加入 composer 中您的訊息草稿。
- **Add as Comment** 會針對您選取的文字建立[評論草稿](/docs/guides/review-a-change/)。您可以在儲存前修改評論。未選取內容的側邊聊天（例如透過 `/btw` 開啟的側邊聊天）沒有此按鈕。

側邊聊天工作時，卡片會顯示其目前的動作，例如正在讀取的檔案。回答上方的按鈕會顯示步驟的數量，例如 **3 steps**。按一下該按鈕，即可查看思考內容、說明，以及側邊聊天讀取的每個檔案。如果步驟非常多，Worker 將不再儲存後續步驟，卡片也會說明這一點。這些步驟會與回答一起保存在側邊聊天中，保存時間相同。回答下方的按鈕只對回答起作用。

按一下卡片外部不會關閉卡片。重新載入頁面會關閉所有卡片，而新的 `/btw` 會取代 composer 上方的卡片。您可以在 **Side Chats** 分頁中再次找到這些側邊聊天。若要移動浮動的卡片，請拖曳卡片的標題；若要調整大小，請拖曳卡片的邊緣或角落。在標題上轉動滑鼠滾輪可讓卡片變透明，不透明度最低可調至 20%。關閉卡片、切換分頁或重新載入頁面後，回答仍會繼續產生。

### 再次找到側邊聊天 {#find-a-side-chat-again}

在分頁列中按一下新增分頁按鈕旁的箭頭，然後選取 **Side Chats**。此分頁會列出所有線上 Worker 中屬於此工作空間的側邊聊天，最近提問的排在最前面。若要查看所有工作空間的側邊聊天，請選取 **All**。選取其中一個側邊聊天，即可閱讀、追問或刪除。按一下 **Show in File**、**Show in Chat**、**Show Artifact** 或 **Show Terminal**，即可前往問題所針對的位置。

{{< screenshot src="side-chats-tab" alt="Side Chats 分頁。左側的清單顯示一個問題及其檔案與行號。右側顯示對話、Show in File 按鈕，以及用來追問的輸入欄位。" >}}

Worker 會在最後一次提問後將側邊聊天保留 30 天，然後刪除。檔案中開啟的卡片屬於該檔案的其中一個版本。當您查看其他版本時，檔案下方的列會顯示 **1 side chat in another version**。按一下該處的 **Show**，即可返回原本的版本。

### 由誰回答 {#who-answers}

LeapMux 會為每個問題另外啟動唯讀工作階段，您的代理程式不會察覺該工作階段。卡片中的 **About:** 會顯示問題所針對的代理程式。在 composer 上方的卡片中，一律是該 composer 所屬的代理程式。該工作階段在該代理程式的資料夾中執行，並會取得該代理程式最近的訊息。如果您選取了文字，該工作階段也會取得選取的文字及其前後的行。該工作階段會使用其可用的最嚴格唯讀設定，且 Worker 會拒絕該工作階段發出的所有核准要求。

**About:** 旁邊的兩個選單用於選取工作階段的模型與推理強度。新的側邊聊天最初會採用您的代理程式的設定，追問則最初會採用上一個回答的設定。模型也可以來自其他程式開發代理程式，例如由 Codex 回答關於 Claude Code 代理程式的問題。此時，該問題會使用該程式開發代理程式的方案或點數。每個回答下方的一行會顯示該回答所用的模型與推理強度。您的代理程式的設定絕不會變更。

- 您可以在 **About:** 中選取其他代理程式。追問所用的代理程式必須位於保存該側邊聊天的 Worker 上。
- 如果代理程式與檔案位於不同的 Worker 上，代理程式會取得選取的文字，但不會取得其前後的行。
- Hermes 無法回答，因為 Hermes 在共用的閘道中執行，而不是在自己的工作階段中執行。如果問題與 Hermes 代理程式有關，LeapMux 會選擇同一台機器上的其他程式開發代理程式。
- 一個側邊聊天最多可以有 50 個問題，一個 Worker 最多同時回答 4 個問題。

在命令列中，Worker 的擁有者可以執行 `leapmux agent btw <agent> "<question>"`。`--provider`、`--model` 與 `--effort` 用於選擇回答所用的程式開發代理程式、模型與推理強度。

## 附加檔案 {#attach-files}

使用下列其中一種方式：

- 開啟 **+** 選單，然後選取 **Attach File…**。
- 將圖片或檔案貼到 composer。
- 將檔案拖曳到聊天上。

一則訊息的文字與檔案合計最多 10 MiB，檔案最多 100 個。個別代理程式的上限可能更低。如果代理程式無法讀取某種類型的檔案，LeapMux 會告知您。[功能矩陣](/docs/reference/agent-feature-matrix/)列出哪些代理程式可以讀取文字檔、圖片、PDF 與其他檔案。

[回答問題](/docs/agents/permissions/#answer-a-question)時，或是拒絕動作或計畫時，可以附加任何類型的檔案。

### 代理程式如何讀取 PDF {#how-an-agent-reads-a-pdf}

部分代理程式（例如 Codex）無法接收 PDF。對於這些代理程式，LeapMux 會將 PDF 儲存在代理程式所在的機器上，並將路徑提供給代理程式。代理程式接著會以自己的工具開啟檔案，並可能要求您授予權限。

對於所有代理程式，LeapMux 也會儲存您在回答或拒絕時附加的每個檔案，並將路徑提供給代理程式。

LeapMux 會將檔案儲存在 Git worktree 根目錄下的 `.leapmux/uploads/`。若不在 Git 儲存庫中，則使用代理程式的工作目錄。

- 同一個作業系統帳號的其他程式可以讀取該檔案。
- LeapMux 會嘗試將該資料夾排除在 Git 之外。提交之前，請檢查已暫存的內容。
- 關閉分頁後，檔案仍會保留。當沒有任何工作階段需要該檔案時，請將其刪除。如果先前的訊息指向已刪除的檔案，該訊息就會失效。

## 停止代理程式 {#stop-the-agent}

按一下 composer 中的 **Interrupt**。代理程式會停止目前的回合，聊天與已變更的檔案則維持原狀。當代理程式等待您核准時，同一個動作會以方形按鈕顯示在核准要求的角落。

中斷也會暫停代理程式的佇列，讓等待中的訊息不會開始新的回合。此時 **Send** 按鈕會顯示為 **Queue**，新訊息也會等待。按一下 composer 上方的 **Resume**，即可傳送等待中的訊息。

如果代理程式仍繼續工作，請再次按一下 **Interrupt**。如果仍然無效，請[重新啟動代理程式](/docs/agents/restart-and-fork/)。若要比較中斷與停止代理程式的其他方式，請參閱[哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)。

## 檢視代理程式的工作內容 {#read-what-the-agent-does}

聊天會顯示代理程式的每則訊息，以及每個工具呼叫與其結果：命令、變更的檔案、搜尋與網頁。變更的檔案會以差異的形式顯示，您可以在統一檢視與並排檢視之間切換。

將指標移到訊息或工具呼叫上，即可看到其按鈕；您也可以在上面按一下滑鼠右鍵來開啟選單：

- **Expand** 會顯示過長輸出的完整內容。這類輸出一開始是摺疊的。
- **Quote** 會將文字放入 composer，方便您針對該內容回覆。
- **Copy Markdown** 會複製訊息的文字。
- **Copy Raw JSON** 會複製代理程式的原始資料。

提及連結（`@` 檔案、分頁、分支、記憶條目、artifact 與技能）會在訊息中顯示為互動式標籤。將指標移到標籤上即可查看詳細資料，按一下則會開啟該檔案、分頁、記憶條目或技能詳細資料。

若要跳到某則提示詞或某個錯誤，請參閱[在較長的聊天中尋找特定位置](/docs/agents/transcript-navigation/)。

### 圖片與示意圖 {#images-and-diagrams}

按一下聊天中的圖片即可展開。使用縮放控制項或以兩指縮放。拖曳即可移動圖片。按 `Esc` 即可返回聊天。如果圖片本身是連結，按一下圖片就會前往連結指向的位置。

**Copy Image** 會以 PNG 格式複製圖片。若為動畫圖片，只會複製一個影格。**Download Image** 會儲存圖片。若工具傳回動畫圖片，下載的檔案會保留所有影格。展開檢視器後，標題列會顯示這兩個按鈕。檔案分頁與圖片分頁中也有這兩個按鈕。

若要在聊天旁持續顯示圖片，請在展開的檢視器中按一下 **Open in Tab**。工具結果中的圖片與代理程式所在機器上的圖片檔都適用。如果工具提供檔案的完整路徑，分頁就會顯示磁碟上的檔案。

如果工具結果中的圖片大於 5.25 MiB，LeapMux 會顯示預留位置。LeapMux 不會載入網址所指向的圖片，而是顯示連結。

在 Mermaid 示意圖上按一下 **Expand Diagram**。按一下標題列中的 **Copy Source** 即可複製示意圖的原始碼，按一下 **Download SVG** 即可下載圖檔。**Open in Tab** 會在分頁中顯示對話中的示意圖。若要儲存一個版本，請在聊天中按一下 **Turn into Artifact**。如需管理已儲存版本的說明，請參閱 [Artifact](/docs/workspace/artifacts/)。

## 追蹤目標、待辦事項與子代理程式 {#follow-goals-to-dos-and-subagents}

右側邊欄有兩個區段會顯示目前代理程式的工作。每個區段在有內容可顯示時才會出現。代理程式工作時，聊天最下方也會顯示計數，例如 `2 background tasks`。按一下其中一個計數，即可看到相同的清單。

{{< screenshot src="agent-goals-subagents" alt="Goals & To-dos 區段，其中有 Set a Goal 按鈕、一個進行中的待辦事項、一個尚未開始的待辦事項，以及一個已完成的待辦事項" caption="Goals & To-dos 會在代理程式工作時顯示其計畫。" >}}

**Goals & To-dos** 包含兩個項目：

- **待辦事項清單：**\ 代理程式為自己寫下的步驟。
- **工作階段目標：**\ 代理程式會在每個回合後檢查此目標，並持續工作，直到達成為止。按一下 **Set a Goal** 即可設定。目標的選單提供 **Pause**、**Resume**、**Replace Goal…** 與 **Clear Goal**，前提是代理程式支援這些動作。並非每個代理程式都有目標功能。

**Background tasks** 列出代理程式的子代理程式、背景命令與工作流程，也會列出在此分頁的子分頁中執行的其他代理程式。按一下子代理程式，即可在專屬的分頁中查看其聊天內容。您可以關閉該分頁，再從清單中重新開啟。

部分代理程式的子代理程式分頁可以接收訊息。其他代理程式的這類分頁則為唯讀。若要了解哪些代理程式支援此功能，請參閱[功能矩陣](/docs/reference/agent-feature-matrix/)。

## 在工作階段中變更設定 {#change-the-settings-during-a-session}

{{< screenshot src="composer-plus-menu" alt="composer 已開啟的加號選單，其中有 Attach File、Model、Effort、Extended Thinking、Fast Mode、Output Style、Permission Mode、分支、Agent Info、Restart Agent、Smart permissions、Bypass permissions，以及 Send with、Send and Steer 與 Show Status Bar 開關" caption="+ 選單包含代理程式的所有設定。" >}}

composer 下方的狀態列會顯示代理程式的分支、模型、推理強度與模式。按一下其中一項即可變更。**+** 選單包含相同的設定與其他所有設定，在 **Show Status Bar** 停用時也能使用。

在聊天或代理程式草稿的 composer 中，也可以使用鍵盤變更設定：

- **直接輸入值。**\ `/opus`、`/xhigh` 或 `/bypass` 會找到具有該名稱的選項。按 `Enter` 即可套用。
- **先輸入設定名稱。**\ 輸入 `/model`、`/effort` 或 `/permissions`，然後按 `Enter` 開啟該設定的選項清單。繼續輸入即可搜尋清單，例如 `/model opus`。
- **啟用或停用 Plan 模式：**\ 使用 `/plan`。

彈出式選單只會顯示該代理程式具有的設定。有些代理程式還有更多設定，例如 `/mode`。LeapMux 會移除輸入的命令，不會傳送訊息，命令後面的提示詞會保留。如果代理程式本身的命令與您可以變更的設定同名（例如 `/model`），LeapMux 會改為顯示該設定。

在[命令選擇區](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)中也可以找到相同的設定。

大多數變更會立即生效。對於少數設定，LeapMux 會重新啟動代理程式的處理程序，對話則會繼續。

**+** 選單中的 **Agent Info** 會顯示工作階段資訊，以及脈絡的使用比例。對於 Claude Code，100% 代表開始壓縮脈絡時的大小，而不是整個脈絡視窗。如果代理程式回報用量限額與工作階段的費用，**Agent Info** 也會顯示。

如需模式、**Smart permissions** 與 **Bypass permissions** 的說明，請參閱[權限與核准](/docs/agents/permissions/)。

### 推理強度 {#effort}

推理強度決定模型在回答之前思考多少。新的代理程式會使用其自身設定中的等級。此時狀態列會顯示 **Low (configured)** 之類的內容；如果代理程式沒有回報等級，則會顯示 **Configured**。當您變更該設定時，代理程式會隨之調整。

當您選擇某個等級後，該等級就會固定下來。**Auto** 也是一種選擇：使用的是模型的預設推理強度，而不是您的設定所指定的等級。Pi 與 Oh My Pi 的 **Auto** 有各自的意義，其[代理程式頁面](/agents/)有相關說明。如果您換用的模型沒有您選擇的等級，則會再次由代理程式的設定決定。

## 使用命令列 {#use-the-command-line}

```sh
leapmux agent send <agent> "Run the tests" --wait
leapmux agent interrupt <agent>
leapmux agent set <agent> --model <model> --effort high
```

`leapmux agent list` 會顯示代理程式及其 ID。請參閱 [`leapmux agent send`](/docs/reference/commands/agents/#leapmux-agent-send) 與 [`leapmux agent set`](/docs/reference/commands/agents/#leapmux-agent-set)。

## 相關頁面 {#related}

- [訊息排隊、排程傳送與引導代理程式](/docs/agents/input-queue/)：在代理程式工作時傳送訊息。
- [權限與核准](/docs/agents/permissions/)：回應代理程式的核准要求。
- [審查變更並傳送評論](/docs/guides/review-a-change/)：查看差異，並將您的備註傳送給代理程式。
