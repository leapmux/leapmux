---
title: "鍵盤快速鍵"
description: "LeapMux 在 macOS、Windows 與 Linux 上的快速鍵、網頁瀏覽器保留的按鍵、傳送訊息的按鍵，以及變更快速鍵的方式。"
type: docs
weight: 2
llms_full: false
source_blob: 6af37bc80679d85141ba7e480330f8ec51f7787f
---

本頁列出 LeapMux 的鍵盤快速鍵，並說明如何變更。LeapMux 中的按鈕或選單項目也會顯示目前的快速鍵。

## 先學會這些快速鍵 {#learn-these-first}

| 動作 | macOS | Windows / Linux |
| --- | --- | --- |
| 開啟新的代理程式 | `⌘N` | `Ctrl+N` |
| 開啟新的終端機 | `⌘T` | `Ctrl+T` |
| 在任何分頁之上開啟或關閉快速 shell | ``⌃` `` | ``Ctrl+` `` |
| 跳到下一個需要您處理的分頁 | `⌘J` | `Ctrl+J` |
| 搜尋分頁、檔案與命令 | `⌘K` | `Ctrl+K` |
| 傳送訊息，在代理程式工作時也適用 | `⌘Enter` | `Ctrl+Enter` |
| 將 tile 分割為兩欄 | `⇧⌘\` | `Ctrl+Shift+\` |

在 macOS 上，`⌘` 是 Command，`⇧` 是 Shift，`⌥` 是 Option，`⌃` 是 Control。

## 網頁瀏覽器保留的按鍵 {#keys-that-a-web-browser-keeps-for-itself}

在網頁瀏覽器中使用 LeapMux 時，瀏覽器會自行處理某些按鍵，一律不會傳遞給 LeapMux。確切的按鍵取決於瀏覽器。Chrome 與 Edge 會保留下列所有按鍵：

| 按鍵 | 瀏覽器的動作 | 在 LeapMux 中的替代方式 |
| --- | --- | --- |
| `⌘N` / `Ctrl+N` | 開啟瀏覽器視窗 | 分頁列中的 **New Agent** 按鈕 |
| `⌘T` / `Ctrl+T` | 開啟瀏覽器分頁 | 分頁列中的 **New Terminal** 按鈕 |
| `⌘W` / `Ctrl+W` | 關閉顯示 LeapMux 的瀏覽器分頁 | LeapMux 分頁上的 **×** |
| `⇧⌘T` / `Ctrl+Shift+T` | 重新開啟瀏覽器分頁 | 分頁右鍵選單中的 **Reopen Closed Tab** |
| `⇧⌘N` / `Ctrl+Shift+N` | 開啟私密視窗 | 分頁右鍵選單中的 **Reopen Closed Tab** |
| `Ctrl+PageUp`、`Ctrl+PageDown`（Windows 與 Linux） | 切換瀏覽器分頁 | `Ctrl+Shift+[`、`Ctrl+Shift+]` |

若要使用所有快速鍵，請選擇下列其中一種方式：

- 使用 LeapMux Desktop。
- 在 Chrome 或 Edge 中，從瀏覽器的選單將 LeapMux 安裝為應用程式。在已安裝應用程式的視窗中，瀏覽器會將這些按鍵傳遞給 LeapMux。
- [為命令指定其他按鍵](#change-a-shortcut)。

## 使用命令選擇區尋找任何項目 {#find-anything-with-the-command-palette}

命令選擇區是一個搜尋欄位，可以找到您能開啟的所有項目。按 `⌘K` / `Ctrl+K`，或快速連按兩次 `Shift`。即使焦點在終端機或瀏覽器分頁中，開啟命令選擇區的快速鍵仍會優先生效。在終端機中也可以連按兩次 Shift 開啟命令選擇區。

輸入幾個字母，使用 `↑` 與 `↓` 選取項目，然後按 `Enter`。命令選擇區會搜尋下列內容：

- 所有工作空間中等待您回應的核准要求與提問。選取這類項目會開啟分頁並顯示該要求，但絕不會代您回應。
- 您最近的導覽歷程記錄，緊接在需要您處理的要求下方。
- 您的工作空間與已開啟的分頁，包括第 9 個之後的分頁。
- 目前分支變更的檔案。
- [共享記憶](/docs/workspace/shared-memory/)的條目。輸入至少一個字詞之後才會搜尋。
- 目標代理程式的技能與命令。
- 目標代理程式或草稿的[設定](/docs/agents/chat/#change-the-settings-during-a-session)。輸入至少一個字母之後才會搜尋。`opus` 或 `xhigh` 會直接找到選項。`model` 會找到 **Switch Model…**，選取後會開啟模型清單。按 `Esc` 可從此清單返回搜尋。
- LeapMux 的命令。項目也會顯示其命令的快速鍵。

若要縮小清單範圍，請在搜尋開頭加上前綴：

- `/` 只會搜尋目標代理程式的技能、命令與設定。按一下 **Change…** 可以選取其他目標代理程式或草稿。按 `Enter` 可在 composer 中準備技能，或按 `⌘Enter` / `Ctrl+Enter`（或按一下 **Run**）立即執行或排入佇列。當目前代理程式處於閒置狀態且其 composer 為空時，`/compact` 與 `/clear` 等內建命令在按 `Enter` 後會立即執行。
- `>` 只會搜尋 LeapMux 的命令與目標代理程式的設定。
- `@` 只會搜尋工作空間、分頁、共享記憶與分支中變更的檔案。

如果其他工具也使用連按兩次 `Shift` 的操作，請開啟 **Preferences → Keyboard Shortcuts**，然後停用 **Open the command palette with Shift Shift**。這項變更只適用於您目前使用的裝置。

## 傳送訊息 {#send-a-message}

composer 是聊天下方的訊息輸入框。在預設設定下，composer 使用下列按鍵：

| 按鍵 | 作用 |
| --- | --- |
| `⌘Enter` / `Ctrl+Enter` | 傳送訊息。代理程式工作時，訊息會送入執行中的回合。 |
| `⌥⌘Enter` / `Ctrl+Alt+Enter` | 將訊息傳送到佇列。代理程式會在執行中的回合之後讀取。 |
| `Enter` | 換行。 |

composer 的 **+** 選單中有兩個開關可以變更這些按鍵。第一個在 macOS 上為 **Send with ⌘⏎**，在 Windows 與 Linux 上為 **Send with Ctrl+⏎**。第二個是 **Send and Steer**，用來決定主要按鍵是否會將訊息送入執行中的回合。

| Send with ⌘⏎ | Send and Steer | 送入執行中的回合 | 排入佇列 | 換行 |
| --- | --- | --- | --- | --- |
| 開啟 | 開啟 | `⌘Enter` / `Ctrl+Enter` | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `Enter` |
| 開啟 | 關閉 | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `⌘Enter` / `Ctrl+Enter` | `Enter` |
| 關閉 | 開啟 | `Enter` | `⌥Enter` / `Alt+Enter` | `Shift+Enter` |
| 關閉 | 關閉 | `⌥Enter` / `Alt+Enter` | `Enter` | `Shift+Enter` |

**Send** 按鈕的作用與主要按鍵相同。

有時代理程式無法在回合中讀取訊息。如果 **Send and Steer** 已啟用，訊息會在佇列中等待。如果已停用，加上 `⌥` / `Alt` 的按鍵作用會與 [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer) 相同，代理程式接下來就會讀取該訊息。

### 立即傳送等待中的訊息 {#send-a-waiting-message-now}

當 composer 為空時，`⌘Enter` / `Ctrl+Enter` 會作用於佇列。此按鍵會恢復已暫停的佇列，也會將一則訊息送入執行中的回合，也就是代理程式目前可以接收的第一則訊息。如果該訊息顯示的是 [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer) 而不是 **Steer**，此按鍵的作用就與該按鈕相同。

當佇列正在等待您重新登入代理程式時，同一個按鍵會開啟 **Recover Login** 對話方塊，但不會在該對話方塊中確認任何動作。

## 所有預設快速鍵 {#all-default-shortcuts}

如果動作列在 **Preferences → Keyboard Shortcuts** 中，下列名稱就與該處顯示的名稱相同。「Unbound」（未指定）表示在您指定按鍵之前，該動作沒有按鍵。

{{< table-filter placeholder="依動作、按鍵或區段篩選快速鍵…" class="lm-table-filter--shortcuts" >}}

### 應用程式與工作空間 {#app-and-workspaces}

| 動作 | macOS | Windows / Linux | 備註 |
| --- | --- | --- | --- |
| Open Preferences（開啟偏好設定） | `⌘,` | `Ctrl+,` | |
| Open Usage（開啟用量） | `⌘U` | `Ctrl+U` | 在 Windows 與 Linux 上，如果終端機已取得焦點，則由終端機接收此按鍵。 |
| Command Palette（命令選擇區） | `⌘K` | `Ctrl+K` | [搜尋分頁、檔案與命令](#find-anything-with-the-command-palette)。連按兩次 `Shift` 的作用相同。 |
| Search Everywhere…（全域搜尋） | `⇧⌘F` | `Ctrl+Shift+F` | 開啟[全域搜尋](/docs/workspace/search/)。在 Windows 與 Linux 上，如果終端機已取得焦點，`Ctrl+Shift+F` 會改用於終端機內尋找。可展開的啟動器會使用此按鍵切換完整檢視。 |
| Find in Active Pane（在目前窗格中尋找） | `⌘F` | `Ctrl+F` | 在目前的聊天、檔案、artifact 或終端機中開啟 [Find 列](/docs/workspace/search/#find-inside-one-tab)。在 Windows 與 Linux 上，如果終端機已取得焦點，則由終端機接收 `Ctrl+F`。 |
| Next Search Result（下一個搜尋結果） | `F4` | `F4` | 跳到全域搜尋中的下一個結果。 |
| Previous Search Result（上一個搜尋結果） | `⇧F4` | `Shift+F4` | 跳到全域搜尋中的上一個結果。 |
| New Workspace（新增工作空間） | `⌥⌘N` | `Ctrl+Alt+N` | 開啟啟動器。開啟第一個分頁時會建立工作空間。 |
| New Scratch Agent（新增 Scratch 代理程式） | Unbound | Unbound | 開啟啟動器，並使用 [Scratch 資料夾](/docs/agents/start-an-agent/#work-without-a-project)。 |
| New Scratch Terminal（新增 Scratch 終端機） | Unbound | Unbound | 作用相同，但用於終端機。 |
| New Automation…（新增自動化） | Unbound | Unbound | 開啟用來建立新[自動化](/docs/automations/)的表單。 |
| Open Side Chats（開啟側邊聊天） | Unbound | Unbound | 開啟您的[側邊聊天](/docs/agents/side-chats/#find-a-side-chat-again)清單。 |
| Open Memory（開啟共享記憶） | Unbound | Unbound | 開啟[共享記憶](/docs/workspace/shared-memory/)。 |
| 關閉選單、搜尋或對話方塊 | `Esc` | `Esc` | 一次關閉其中一個。您無法變更此按鍵。 |

### 分頁 {#tabs}

| 動作 | macOS | Windows / Linux | 備註 |
| --- | --- | --- | --- |
| New Agent（新增代理程式） | `⌘N` | `Ctrl+N` | 開啟啟動器，並帶入[目前分頁的資料夾](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)。 |
| New Terminal（新增終端機） | `⌘T` | `Ctrl+T` | 作用相同，但用於終端機。 |
| Configure Browser Tab（設定瀏覽器分頁） | `⇧⌘B` | `Ctrl+Shift+B` | 開啟新瀏覽器分頁的表單。 |
| Configure Computer Tab（設定電腦分頁） | `⇧⌘U` | `Ctrl+Shift+U` | 開啟新[電腦分頁](/docs/workspace/computer/)的表單。 |
| Close Active Tab（關閉目前分頁） | `⌘W` | `Ctrl+W` | |
| Reopen Closed Tab（重新開啟已關閉的分頁） | `⇧⌘T` 或 `⇧⌘N` | `Ctrl+Shift+T` 或 `Ctrl+Shift+N` | |
| Switch to Tab 1 至 9（切換到第 1 至 9 個分頁） | `⌘1` 至 `⌘9` | `Ctrl+1` 至 `Ctrl+9`，或 `Alt+1` 至 `Alt+9` | 依取得焦點的 tile 中顯示的分頁順序計算，包含草稿。數字鍵台的數字鍵在此處無效。 |
| Previous Tab（上一個分頁） | `⇧⌘[` 或 `⌘PageUp` | `Ctrl+Shift+[` 或 `Ctrl+PageUp` | 在 LeapMux Desktop 中，`Ctrl+Shift+Tab` 也可以切換至上一個分頁。 |
| Next Tab（下一個分頁） | `⇧⌘]` 或 `⌘PageDown` | `Ctrl+Shift+]` 或 `Ctrl+PageDown` | 在 LeapMux Desktop 中，`Ctrl+Tab` 也可以切換至下一個分頁。 |
| Jump to Next Tab Needing Attention（跳到下一個需要處理的分頁） | `⌘J` | `Ctrl+J` | 搜尋所有工作空間。提問與核准要求優先。在 Windows 或 Linux 上，如果焦點在終端機中，請按 `Ctrl+Shift+J`。 |
| Toggle Floating Tab（切換浮動分頁） | Unbound | Unbound | 將分頁移到浮動視窗，或移回主視窗。 |
| Locate Active Tab（尋找目前分頁的位置） | Unbound | Unbound | 在側邊欄中顯示目前的分頁。 |
| Toggle Pin Tab（切換釘選分頁） | Unbound | Unbound | 釘選或取消釘選目前的分頁。 |

### 導覽 {#navigation}

| 動作 | macOS | Windows / Linux | 備註 |
| --- | --- | --- | --- |
| Go Back（返回） | `⌘[`、`⌘←`、`⌃-` 或 `BrowserBack` | `Alt+←` 或 `BrowserBack` | 逐步返回曾造訪的分頁、工作空間與分頁內的位置。在 macOS 上，`⌘←` 適用於文字欄位、編輯器與終端機以外的區域。 |
| Go Forward（前進） | `⌘]`、`⌘→`、`⌃⇧-` 或 `BrowserForward` | `Alt+→` 或 `BrowserForward` | 在導覽歷程記錄中逐步前進。在 macOS 上，`⌘→` 適用於文字欄位、編輯器與終端機以外的區域。 |
| Show Navigation History…（顯示導覽歷程記錄） | Unbound | Unbound | 開啟導覽歷程記錄清單。若要使用滑鼠開啟，請在標題列中的 **Go Back** 或 **Go Forward** 上按一下滑鼠右鍵，或按住不放。 |

`BrowserBack` 與 `BrowserForward` 適用於所有環境，但在 Firefox 中執行 LeapMux 時除外。滑鼠的返回與前進按鍵適用於所有平台。在 Windows 與 Linux 上，當終端機取得焦點時，`Ctrl+[` 與 `Ctrl+]` 會直接傳遞給終端機。若要了解導覽歷程記錄會還原哪些內容，請參閱[返回與前進](/docs/workspace/tabs/#navigate-back-and-forward)。

### 啟動器 {#launcher}

下列按鍵適用於啟動器，也就是用來開啟代理程式、終端機、瀏覽器分頁或電腦分頁的表單。

| 動作 | macOS | Windows / Linux | 備註 |
| --- | --- | --- | --- |
| 開啟分頁 | `⌘Enter` | `Ctrl+Enter` | |
| 開啟分頁，並讓啟動器保持開啟 | `⌥⌘Enter` | `Ctrl+Alt+Enter` | 適用於代理程式與終端機。分頁會在背景開啟。 |
| 在終端機的第一個命令中換行 | `⇧Enter` | `Shift+Enter` | |
| Refresh New Tab（重新整理新分頁） | `⌘R` 或 `F5` | `Ctrl+R` 或 `F5` | 更新機器、代理程式、模型、分支與檔案。 |
| Toggle Launcher Full View（切換啟動器完整檢視） | `⇧⌘F` | `Ctrl+Shift+F` | 將小型 tile 中的啟動器放大。 |
| 關閉啟動器 | `Esc` | `Esc` | 如果您已輸入內容，LeapMux 會顯示 **Undo** 幾秒鐘。 |

### 版面配置與檢視 {#layout-and-view}

| 動作 | macOS | Windows / Linux | 備註 |
| --- | --- | --- | --- |
| Split Tile Horizontally（水平分割 tile） | `⌘\` | `Ctrl+\` | 分割為上下兩列。 |
| Split Tile Vertically（垂直分割 tile） | `⇧⌘\` | `Ctrl+Shift+\` | 分割為左右兩欄。 |
| Toggle Left Sidebar（切換左側邊欄） | `⌥⌘[` | `Ctrl+Alt+[` | |
| Toggle Right Sidebar（切換右側邊欄） | `⌥⌘]` | `Ctrl+Alt+]` | |
| Toggle Overview（切換總覽） | `⇧⌘O` | `Ctrl+Shift+O` | 顯示正在工作的代理程式、需要處理的項目與活動摘要。 |
| Scroll Active Tab Up One Page（將目前分頁向上捲動一頁） | `⌥PageUp` | `Alt+PageUp` | 適用於代理程式與終端機分頁。 |
| Scroll Active Tab Down One Page（將目前分頁向下捲動一頁） | `⌥PageDown` | `Alt+PageDown` | 適用於代理程式與終端機分頁。 |

### 分頁列與工作空間清單 {#tab-bar-and-workspace-list}

當分頁列或左側邊欄中的任一列取得焦點時，可以使用下列按鍵。您無法變更這些按鍵。

| 焦點所在位置 | 按鍵 | 作用 |
| --- | --- | --- |
| 分頁 | `←`、`→`、`Home`、`End` | 將焦點移到其他分頁。`Enter` 會開啟該分頁。 |
| 分頁 | `Delete` | 關閉分頁。 |
| 工作空間 | `Space`、`→`、`←` | 展開或收合其分頁清單。 |
| 側邊欄中的工作空間、checkout、資料夾或分頁 | `⌥↑` / `Alt+↑`、`⌥↓` / `Alt+↓` | 在[手動順序](/docs/workspace/workspaces/#arrange-the-rows)中將該列向上或向下移動一個位置。 |
| 工作空間 | `F2` | 重新命名工作空間。 |
| 工作空間 | `Shift+F10` | 開啟工作空間的選單。 |

### 檔案 {#files}

| 動作 | macOS | Windows / Linux | 備註 |
| --- | --- | --- | --- |
| Refresh Directory Tree（重新整理樹狀目錄） | `⌘R` 或 `F5` | `Ctrl+R` 或 `F5` | 如果瀏覽器分頁已取得焦點，則由該分頁接收這些按鍵。如果終端機已取得焦點，則由終端機接收 `F5`，在 Windows 與 Linux 上也會接收 `Ctrl+R`。 |
| Toggle Hidden Files（切換隱藏檔案） | `⇧⌘H` | `Ctrl+Shift+H` | 顯示或隱藏以點開頭的檔案。 |

### 聊天 {#chat}

| 動作 | macOS | Windows / Linux | 備註 |
| --- | --- | --- | --- |
| Insert Emoji（插入表情符號） | `⇧⌘.` | `Ctrl+Shift+.` | 在聊天或代理程式的啟動草稿中開啟[選取器](/docs/agents/chat/#send-a-message)。也可以在命令選擇區中選取 **Insert Emoji**，或從斜線命令的自動完成清單中選取 `/emoji`。 |
| Insert Unicode Character（插入 Unicode 字元） | `⌥⌘.` | `Ctrl+Alt+.` | 開啟同一個選取器，直接顯示 **Unicode**。也可以在命令選擇區中選取 **Insert Unicode Character**，或從斜線命令的自動完成清單中選取 `/unicode`。 |
| Resume Queue and Steer or Preempt（恢復佇列，並引導或搶先傳送） | `⌘Enter` | `Ctrl+Enter` | 只有在 composer 為空時才適用。 |
| Go to Previous Prompt（前往上一則提示詞） | `⌥⌘↑` | `Ctrl+Alt+↑` | |
| Go to Next Prompt（前往下一則提示詞） | `⌥⌘↓` | `Ctrl+Alt+↓` | |
| Go to Previous Landmark That Needs You（前往上一個需要您處理的標記點） | `⌥⇧⌘↑` | `Ctrl+Alt+Shift+↑` | 等待您處理、已停止或失敗的回合。 |
| Go to Next Landmark That Needs You（前往下一個需要您處理的標記點） | `⌥⇧⌘↓` | `Ctrl+Alt+Shift+↓` | |
| Go to Next Error（前往下一個錯誤） | `⌥⌘E` | `Ctrl+Alt+E` | |
| Toggle Chat Outline（切換聊天大綱） | `⌘O` | `Ctrl+O` | |
| Go Back in Chat（在聊天中返回） | `⌥⌘B` | `Ctrl+Alt+B` | 回到開始在聊天中跳移之前的位置。 |
| Send Message（傳送訊息） | Unbound | Unbound | 額外增加一個傳送訊息的按鍵。 |

### 終端機 {#terminal}

| 動作 | macOS | Windows / Linux | 備註 |
| --- | --- | --- | --- |
| Toggle Quake Terminal（切換 Quake 終端機） | ``⌃` `` | ``Ctrl+` `` | 在 macOS 上也使用 Control，因為 macOS 使用 ``⌘` `` 來切換視窗。 |
| Find in Terminal（在終端機中尋找） | `⌘F` | `Ctrl+Shift+F` | 開啟終端機的 Find 列。在 Windows 與 Linux 上，`Ctrl+F` 會留給 shell 使用。 |
| Open Quake Terminal（開啟 Quake 終端機） | Unbound | Unbound | |
| Close Quake Terminal（關閉 Quake 終端機） | Unbound | Unbound | |
| Send Ctrl+K to Terminal（將 Ctrl+K 傳送至終端機） | | `Ctrl+Shift+K` | 將 `Ctrl+K` 傳送給終端機中執行的程式。在 macOS 上，直接按 `Ctrl+K`。 |
| Go to Line Start（前往行首） | `⌘←` | | |
| Go to Line End（前往行尾） | `⌘→` | | |
| Go to Previous Word（前往上一個字詞） | `⌥←` | | |
| Go to Next Word（前往下一個字詞） | `⌥→` | | |

### 瀏覽器分頁 {#browser-tabs}

| 動作 | macOS | Windows / Linux | 備註 |
| --- | --- | --- | --- |
| Select Element（選取元素） | `⇧⌘E` | `Ctrl+Shift+E` | 在已取得焦點的瀏覽器分頁中，啟動或停止元素選取器。 |

### 電腦分頁 {#computer-tabs}

| 動作 | macOS | Windows / Linux | 備註 |
| --- | --- | --- | --- |
| Point & Ask | `⇧⌘E` | `Ctrl+Shift+E` | 在已取得焦點的[電腦分頁](/docs/workspace/computer/)中，啟動或停止 Point & Ask。 |

### LeapMux Desktop {#leapmux-desktop}

| 動作 | macOS | Windows / Linux | 備註 |
| --- | --- | --- | --- |
| Open in External App（在外部應用程式中開啟） | `⇧⌘E` | `Ctrl+Shift+E` | [在編輯器中開啟分頁的資料夾](/docs/preferences/settings/#open-a-folder-in-your-editor)。 |
| Zoom In（放大） | `⌘=` 或 `⌘Num+` | `Ctrl+=` 或 `Ctrl+Num+` | |
| Zoom Out（縮小） | `⌘-` 或 `⌘Num-` | `Ctrl+-` 或 `Ctrl+Num-` | |
| Actual Size（實際大小） | `⌘0` 或 `⌘Num0` | `Ctrl+0` 或 `Ctrl+Num0` | |
| Open Web Inspector（開啟網頁檢查器） | `⌥⌘I` 或 `F12` | `Ctrl+Alt+I` 或 `F12` | |
| Quit Application（結束應用程式） | `⌘Q` | `Ctrl+Q` | |

### 在 composer 中編輯文字 {#text-editing-in-the-composer}

您無法變更這些按鍵。

| 游標所在位置 | 按鍵 | 作用 |
| --- | --- | --- |
| 任何文字 | `⌘E` / `Ctrl+E` | 啟用或停用行內程式碼格式。 |
| 已選取文字，或游標位於連結內 | `⇧⌘K` / `Ctrl+Shift+K` | 為選取的文字加上連結，或編輯目前的連結。 |
| 行內程式碼的邊緣 | `←`、`→` | 將游標移入或移出程式碼。游標的位置會顯示輸入的內容是在程式碼內還是程式碼外。 |
| 任何文字 | `Shift+Tab` | 在代理程式支援時，啟用或停用 Plan 模式。 |
| 剛輸入的格式（例如粗體文字或連結）的結尾 | `Backspace`，或 `⌘Z` / `Ctrl+Z` | 取消格式，並還原您輸入的字元。 |
| 開啟中的自動完成彈出式選單（`/`、`$`、`@`、`:`、`&`） | `↑`、`↓`、`Tab`、`Enter`、`Esc` | 在符合項目之間移動、接受醒目提示的項目，或關閉彈出式選單。接受代理程式的設定（例如 `/model opus`）後，該設定會立即套用。 |
| 設有類別分頁的提及彈出式選單，或表情符號彈出式選單 | `⌥←`、`⌥→` / `Alt+←`、`Alt+→` | 切換提及類別或表情符號的膚色。 |
| 在 composer 中選取的提及項目 | `Shift+F10` | 顯示該提及項目可用的操作。 |
| 緊接在自動替換的表情符號（`:laugh:`）或 HTML 實體（`&middot;`）之後 | `Backspace` | 一步還原原本的短碼或實體文字。 |
| 清單項目、引用或程式碼區塊 | `Tab` | 增加一層縮排。 |
| 清單項目或引用的開頭 | `Backspace` | 減少一層縮排。 |
| 標題 | `Tab` | 將標題降低一個層級。 |
| 標題的開頭 | `Backspace` | 將標題提高一個層級。層級 1 的標題會變成一般段落。 |
| 表格 | `Tab` | 移至下一個儲存格。在最後一個儲存格中，會新增一列。 |
| 空的清單項目 | `Enter` | 將項目向清單外移出一層。如果項目位於清單中間，清單會分成兩個。 |
| 程式碼區塊的第一行或最後一行，或表格的第一列或最後一列 | `↑`、`↓` | 將游標移至上方或下方的文字。如果該處沒有可輸入文字的行，會新增一行；如果游標離開時這一行仍是空白，這一行就會消失。 |
| 空的程式碼區塊 | `Backspace` | 將區塊轉換為一般段落。 |

若要接受表情符號或字元的自動完成建議（`:` 與 `&`），請先按 `↑` 或 `↓`，再按 `Enter`。否則，`Enter` 會保留原有的功能。

## 變更快速鍵 {#change-a-shortcut}

1. 開啟 **Preferences → Keyboard Shortcuts**。
2. 找到命令所在的列，然後按一下 **Binding** 欄中的按鍵。按鈕會顯示 **Press Keys…**。
3. 按下新的按鍵組合。若要取消，請按 `Esc`。

LeapMux 會立即儲存新的快速鍵，並套用到您帳號的所有裝置。**Source** 欄會從「Default」變為「Custom」。

{{< screenshot src="preferences-keyboard-shortcuts" alt="Preferences 的 Keyboard Shortcuts 類別：包含 Command、Binding 與 Source 欄的表格" caption="按一下 Binding 欄中的按鍵可加以變更，按一下旁邊的 × 可移除按鍵，按一下 + 則可新增其他按鍵。" >}}

- **若要新增第二個按鍵：**\ 按一下最後一個按鍵後方的 **+**，然後按下新的組合。命令會保留其他按鍵。
- **當命令有兩個按鍵時：**\ 每個按鍵都有自己的按鈕。新的按鍵只會取代您點選的那個按鍵。
- **若要移除按鍵：**\ 按一下按鍵旁的 **×**。命令的其他按鍵會保留。沒有按鍵的命令會顯示「Unbound」。按一下該按鈕，即可重新為命令指定按鍵。
- **若要恢復預設值：**\ 按一下該列中的 **Reset**。命令會恢復所有預設按鍵。
- **當其他命令已使用該組合時：**\ LeapMux 會拒絕該組合，並顯示已使用該組合的命令，但只有在兩個命令具有相同的[條件](#limit-a-shortcut-to-one-situation)時才會如此。如果條件不同，LeapMux 會接受該組合，而該按鍵仍可能執行另一個命令。在這種情況下，請選擇其他組合。
- **當組合中沒有 `⌘`、`Ctrl`、`⌥` / `Alt` 或 `⇧` 時：**\ 游標位於文字欄位中時，該組合無效。`F1` 至 `F12` 鍵在文字欄位中一律有效。

## 使用兩段連續按鍵，或設定條件 {#use-two-keys-in-sequence-or-set-a-condition}

Preferences 中的表格會為每個按鍵記錄一個組合。若要為命令指定兩段連續按鍵，或[將快速鍵限制在特定情況](#limit-a-shortcut-to-one-situation)，請使用 [`leapmux` 命令](/docs/cli/cli-guide/)寫入 `keybindings` 設定。

{{< callout type="warning" >}}
`settings set` 會取代您自訂快速鍵的完整清單。請先執行 `leapmux settings get keybindings --json`，並複製您要保留的每個項目。
{{< /callout >}}

下列範例會為一個命令指定連續按鍵、為另一個命令新增第二個按鍵，並移除第三個命令的按鍵：

```bash
leapmux settings set keybindings '[
  { "command": "app.toggleHiddenFiles", "key": "F8 $mod+h" },
  { "command": "app.openPreferences", "key": "$mod+Comma" },
  { "command": "app.openPreferences", "key": "F9" },
  { "command": "app.closeActiveTab", "key": "" }
]'
```

- `command` 是[下方表格](#command-ids)中的 ID。
- `key` 包含按鍵組合。`$mod` 在 macOS 上是 Command，在 Windows 與 Linux 上是 Ctrl。連續按鍵的兩個步驟以空格分隔。請在 1 秒內按下第二個步驟的按鍵。
- 一個命令的項目會取代其所有預設按鍵。請為該命令必須具有的每個按鍵撰寫一個項目，包括您要保留的預設按鍵。如果寫入一個 `key` 為空的項目，該命令就沒有按鍵。

字母請以小寫撰寫，下列按鍵則以名稱撰寫：`Comma`、`Backslash`、`BracketLeft`、`BracketRight`、`ArrowUp`、`PageUp`、代表數字鍵台數字的 `Numpad0`，以及代表 `Esc` 下方按鍵的 `grave`。清單最多可包含 200 個項目。LeapMux 會忽略 `Escape` 的項目。

### 將快速鍵限制在特定情況 {#limit-a-shortcut-to-one-situation}

項目可以在 `when` 中包含條件，例如 `"when": "activeTabType == \"terminal\" && !dialogOpen"`。如果沒有 `when`，項目會使用該命令的預設條件。您可以使用 `&&`、`||`、`!`、`==`、`!=` 與括號。

| 名稱 | 值 |
| --- | --- |
| `activeTabType` | `"agent"`、`"terminal"`、`"browser"`、`"computer"`、`"file"`、`"image"`、`"artifact"`、`"artifact-group"`、`"artifacts"` 或 `"usage"` |
| `platform` | `"mac"`、`"windows"` 或 `"linux"` |
| `isDesktop` | 在 LeapMux Desktop 中為 true |
| `dialogOpen` | 對話方塊開啟時為 true |
| `sidebarVisible` | 左側邊欄開啟時為 true |
| `draftTabActive` | 目前分頁是啟動器時為 true |
| `launcherExpandable` | 啟動器可以開啟較大的檢視時為 true |
| `inputFocused` | 游標位於任何文字欄位時為 true |
| `editorFocused` | 游標位於 Markdown 編輯器時為 true |
| `chatInputFocused` | 游標位於 composer 時為 true |
| `chatInputEmpty` | composer 為空時為 true |
| `terminalFocused` | 終端機取得焦點時為 true |
| `browserFocused` | 瀏覽器分頁的頁面取得焦點時為 true |
| `browserPaneFocused` | 瀏覽器分頁的任何部分（例如工具列）取得焦點時為 true |
| `computerPaneFocused` | 電腦分頁的任何部分（例如工具列）取得焦點時為 true |

### 命令 ID {#command-ids}

| 群組 | ID |
| --- | --- |
| 應用程式與工作空間 | `app.openPreferences`、`app.openUsage`、`app.commandPalette`、`app.openGlobalSearch`、`app.findInPane`、`app.searchNextResult`、`app.searchPreviousResult`、`app.newWorkspace`、`app.newScratchAgent`、`app.newScratchTerminal`、`app.newAutomation` |
| 分頁 | `app.newAgent`、`app.newTerminal`、`app.configureBrowserTab`、`app.configureComputerTab`、`app.closeActiveTab`、`app.reopenClosedTab`、`app.switchToTab1` 至 `app.switchToTab9`、`app.previousTab`、`app.nextTab`、`app.nextAttentionTab`、`app.toggleFloatingTab`、`app.locateActiveTab`、`app.togglePinTab` |
| 導覽 | `app.goBack`、`app.goForward`、`app.showNavigationHistory` |
| 啟動器 | `app.refreshNewTab`、`app.toggleLauncherFullView` |
| 版面配置與檢視 | `app.splitTileHorizontal`、`app.splitTileVertical`、`app.toggleLeftSidebar`、`app.toggleRightSidebar`、`app.scrollActiveTabPageUp`、`app.scrollActiveTabPageDown` |
| 檔案 | `app.refreshDirectoryTree`、`app.toggleHiddenFiles` |
| 聊天 | `chat.insertEmoji`、`chat.insertUnicode`、`chat.sendMessage`、`chat.advanceInputQueue`、`chat.previousPrompt`、`chat.nextPrompt`、`chat.previousAttention`、`chat.nextAttention`、`chat.nextError`、`chat.toggleOutline`、`chat.navigateBack` |
| 終端機 | `terminal.toggleQuake`、`terminal.openQuake`、`terminal.closeQuake`、`terminal.find`、`terminal.sendCtrlK`、`terminal.lineStart`、`terminal.lineEnd`、`terminal.wordLeft`、`terminal.wordRight` |
| 瀏覽器分頁 | `browser.selectElement` |
| 電腦分頁 | `computer.selectElement` |
| LeapMux Desktop | `app.openInExternalApp`、`app.zoomInWebview`、`app.zoomOutWebview`、`app.resetWebviewZoom`、`app.openWebInspector`、`app.quit` |

## 如果快速鍵沒有作用，或意外執行 {#if-a-shortcut-does-nothing-or-runs-by-accident}

- **網頁瀏覽器攔截了按鍵。**\ 請參閱[網頁瀏覽器保留的按鍵](#keys-that-a-web-browser-keeps-for-itself)。
- **您按下了 `AltGr`。**\ `AltGr` 用來輸入字元（例如 `€`），因此 LeapMux 不會以此按鍵執行任何快速鍵。若要使用包含 `Ctrl+Alt` 的快速鍵，請按 `Ctrl` 與左側的 `Alt` 鍵。
- **輸入法正在使用中。**\ 在您以輸入法組字（中文、日文、韓文或其他文字）時，LeapMux 不會執行任何快速鍵。用來確認文字的 `Enter` 不會傳送訊息。

包含字母或數字的快速鍵依按鍵的位置而定，因此在每種鍵盤配置上都位於相同的位置。LeapMux 會顯示美式鍵盤在該位置上的字母。例如，在法文鍵盤上，`A` 鍵會顯示為 `Q`。

## 相關頁面 {#related}

- 如需其他所有設定的清單，請參閱[偏好設定](/docs/preferences/settings/)。
- 若要了解代理程式工作時訊息會如何處理，請參閱[訊息排隊、排程傳送與引導代理程式](/docs/agents/input-queue/)。
- 如需 Quake 終端機的說明，請參閱[終端機](/docs/workspace/terminals/)。
