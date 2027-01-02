---
title: "電腦分頁"
description: "在代理程式旁即時顯示 Worker 機器的桌面、與代理程式共用控制權、私密地輸入機密資訊，並點選畫面元素。"
type: docs
weight: 11
source_blob: e96e55118366ea459656a880a4afc002bd928a69
---

電腦分頁（**Computer tab**）會在代理程式旁顯示 Worker 機器的桌面。您與代理程式共用該桌面：一方控制桌面，另一方觀看。

{{< screenshot src="computer-agent-control" alt="顯示桌面的電腦分頁，桌面上的應用程式列出了發票。桌面上方的列說明哪個代理程式正在控制這台電腦，旁邊是 Take Control 按鈕。代理程式的游標位於應用程式的 Export CSV 按鈕上。" caption="代理程式正在桌面上工作。在您取得控制權之前，您只能觀看。" >}}

每個 Worker 預設都停用 Computer Use。若要啟用，請先[設定 Worker 的機器](/docs/workspace/computer-setup/)。

## 開啟電腦分頁 {#open-a-computer-tab}

1. 按一下[分頁列](/docs/workspace/open-a-tab/)中的 **New Computer**，或按 `⇧⌘U` / `Ctrl+Shift+U`。
2. 選擇 Worker（**Host Worker**）與工作階段模式（**Session mode**），然後按一下 **Open Computer**。

| 工作階段模式 | 顯示內容 | 適用環境 |
| --- | --- | --- |
| **Physical** | 已登入使用者的桌面。一個 Worker 同一時間只能有一個這種分頁。 | macOS、Windows，以及使用 X11 的 Linux，不支援 Wayland |
| **Virtual** | 沒有螢幕的隔離桌面 | 僅限 Linux，也是 Linux 上的預設模式 |

開啟實體桌面之前，請關閉所有不得讓代理程式或該分頁的其他觀看者看到的內容。若要了解代理程式與觀看者看得到哪些內容，請參閱[保護機密資訊](#protect-your-secrets)。

虛擬桌面啟動時是空的。其中的應用程式使用各自獨立的設定，不含您的登入資訊。這些程式由代理程式啟動。

## 共用控制權與交還控制權 {#share-control-and-hand-it-back}

桌面上方的列會顯示誰擁有控制權。

| 列中顯示的文字 | 您可以執行的操作 |
| --- | --- |
| **An agent controls this computer.** | 觀看 |
| **You control this computer. Agents wait.** | 使用桌面。代理程式無法執行操作，但仍可以讀取螢幕。 |
| **Local user controls this computer. Remote actions are paused.** | 觀看、取得控制權，或將控制權交給代理程式。 |
| **Nobody controls this virtual desktop. The agent can start at any time.** | 觀看，或取得控制權。 |

在新分頁中，實體桌面的控制權屬於本機使用者，也就是在 Worker 機器前的人。虛擬桌面前沒有人，因此代理程式不需要您按一下按鈕，就可以在虛擬桌面上工作。

- **Take Control** 會立即生效，即使代理程式正在執行操作也一樣。
- **Resume Agent** 會將控制權交給 **To:** 中的代理程式。在虛擬桌面上，只有在代理程式請您協助之後，才需要按一下此按鈕。
- **Hand Back** 會將控制權交給 **To:** 中的代理程式。如果您沒有選擇代理程式，實體桌面的控制權會屬於本機使用者，虛擬桌面則沒有任何一方擁有控制權。

{{< screenshot src="computer-user-control" alt="桌面上方的列顯示「You control this computer. Agents wait.」，旁邊是 Private Entry 與 Hand Back 按鈕。" caption="取得控制權後，此列會顯示 Private Entry 與 Hand Back。" >}}

代理程式若在 5 分鐘內沒有傳送任何要求，就會失去控制權。在實體桌面上，若要將控制權再次交給該代理程式，請按一下 **Resume Agent**。在虛擬桌面上，代理程式會在執行下一個動作時重新取得控制權。如果您在擁有控制權時關閉檢視，您會在 5 分鐘後失去控制權。在虛擬桌面上，代理程式隨後就可以再次執行操作。

當您在 **To:** 中選擇另一個代理程式時，原本的代理程式會立即失去控制權，畫面則會繼續顯示。在實體桌面上，按一下 **Resume Agent** 即可讓新的代理程式開始操作。在虛擬桌面上，新的代理程式不需要您按一下按鈕，就可以開始操作。

在您擁有控制權、處於 Private Entry 或正在錄製期間，任何代理程式都無法關閉該分頁，也無法為該分頁選擇另一個代理程式。在 LeapMux 終端機分頁中執行的 `leapmux` 命令同樣無法執行這些操作。

同一個分頁的所有檢視都顯示同一部顯示器。在您擁有控制權期間，只有您取得控制權時所用的檢視可以選取顯示器。

### 使用桌面 {#use-the-desktop}

先按一下 **Take Control**。

- **觸控螢幕：**\ 點按相當於按一下滑鼠，滑動則會捲動。當 **1:1** 按鈕以實際大小顯示桌面時，以兩根手指移動畫面。無法用手指執行拖曳或按右鍵的操作。
- **LeapMux 的快速鍵：**\ 這些快速鍵只在 LeapMux 中生效。若要將其傳送到桌面，請在 **More Computer Options** 選單中選擇 **Send LeapMux Shortcuts to Desktop**。您的系統與網頁瀏覽器的快速鍵（例如 `Ctrl+W`）一律只在您自己的機器上生效。
- **Mac 的 Option 鍵：**\ `⌥` 與字母鍵一起按下時，會輸入您鍵盤上的對應字元，例如 `€`。因此，從 Mac 無法傳送僅由 `Alt` 與一個字母組成的快速鍵。
- **Windows 上具有系統管理員權限的程式：**\ Windows 會拒絕 LeapMux 在這類程式中的輸入。本機使用者必須在該機器上使用這類程式。

## 在機器上停止控制 {#stop-control-at-the-machine}

在 Worker 機器前的人可以使用停止快速鍵，結束對實體桌面的控制：在 macOS 上是 `⌃⌥Esc`，在 Windows 與 Linux 上是 `Ctrl+Alt+Esc`。代理程式或觀看者無法從遠端按下此快速鍵。使用這台機器的滑鼠或按其他按鍵，都不會停止控制。

您或代理程式正在控制的顯示器會出現藍綠色外框。頂端的標籤會顯示誰在控制，以及可以用哪個快速鍵停止控制。使用 Private Entry 時，外框與圓點會變成琥珀色。

在 Linux 上，實體桌面的螢幕截圖與錄影都會顯示控制指示器。按一下指示器時，下方的應用程式會收到這次點擊。

{{< callout type="warning" >}}
**停止快速鍵並非在所有情況下都有效。** 在 macOS 上，當密碼欄位取得焦點時，此快速鍵沒有作用。請先按一下該欄位以外的位置。在 Windows 上，當具有系統管理員權限的程式取得焦點時，此快速鍵可能沒有作用。若要在任何情況下都能停止控制，請在這台機器上執行 `leapmux daemon worker computer disable`。
{{< /callout >}}

## LeapMux 何時暫停工作階段 {#when-leapmux-pauses-the-session}

在下列情況中，LeapMux 會暫停工作階段：

- 本機使用者按下停止快速鍵。
- 已登入的使用者登出，或機器切換到其他使用者的工作階段。
- 分頁所顯示的顯示器中斷連接，或者其大小或位置改變。在 Windows 與 Linux 上，任何顯示器有所變更都會暫停工作階段。
- 在 Mac 上，有人在選單列中停止螢幕擷取。
- 在 Linux 上，LeapMux 無法再讀取任何鍵盤，因此無法辨識停止快速鍵。
- LeapMux Computer Use 停止執行，或失去與 Worker 的連線。

暫停時，LeapMux 會收回您或代理程式的控制權，並釋放所有按住的鍵盤按鍵與滑鼠按鍵。LeapMux 也會停止聲音與錄製，所有檢視也都不再顯示桌面。

分頁會顯示原因。暫停後，LeapMux 絕不會自動繼續：

1. 在機器上完成所需的步驟，例如重新登入。
2. 按一下 **Hand Back / Resume**。暫停後，虛擬桌面也需要按一下此按鈕。之後控制權的歸屬，與按一下 **Hand Back** 之後相同。在 `observe` 模式中，此按鈕為 **Resume Viewing**。

### 系統暫時不提供畫面時 {#when-the-system-gives-no-picture-for-a-time}

鎖定畫面與系統提示不會暫停工作階段。擁有控制權的一方可以像使用其他任何視窗一樣使用這些畫面。不過，系統本身可能會停止提供畫面，或拒絕輸入：

- **Windows：**\ Windows 顯示其用於權限確認或鎖定的獨立畫面。
- **macOS：**\ 顯示器進入睡眠、macOS 不提供其鎖定畫面的影像，或 LeapMux Computer Use 失去控制所有應用程式的權限。
- **Linux：**\ 機器的鎖定畫面在另一個主控台上執行。

此時，分頁會在最後的畫面上顯示原因。系統允許後，工作階段會自動繼續。控制權仍屬於原來的一方。在工作階段繼續之前，錄影會顯示最後的畫面。

當有人從遠端觀看或錄製您的實體桌面時，您的顯示器會保持開啟，電腦也不會自動鎖定。這適用於 macOS、GNOME 與 KDE。離開電腦時，請自行鎖定電腦，或關閉該檢視。

## 保護機密資訊 {#protect-your-secrets}

**LeapMux 不會隱藏任何應用程式。** 代理程式、觀看者與錄影都看得到桌面上的一切，包括已開啟的密碼管理員。擁有控制權的代理程式還可以在密碼管理員中點擊與輸入文字。

- **共用桌面之前，請關閉或鎖定密碼管理員。**
- **代理程式無法讀取密碼欄位的值。** 如果應用程式在螢幕上顯示密碼，代理程式就看得到該密碼。
- **LeapMux 不會讀取已複製的密碼**，前提是應用程式已在剪貼簿中將其標示為私密。若沒有此標示，代理程式可以讀取該密碼。

### Private Entry {#private-entry}

使用 Private Entry 可以自行輸入機密資訊。在這段期間，只有您的檢視會顯示桌面，任何代理程式都無法讀取螢幕或執行操作。

{{< callout type="warning" >}}
**Private Entry 不會遮住 Worker 機器的螢幕。** 在螢幕前的人仍然看得到桌面。結束 Private Entry 後，其他觀看者與代理程式也會再次看到桌面。結束之前，請關閉所有不得讓觀看者與代理程式看到的內容。
{{< /callout >}}

1. 按一下 **Take Control**，然後按一下 **Private Entry**。聲音與錄製會停止。
2. 輸入機密資訊。
3. 按一下 **Exit Private Entry**。在您按一下 **Hand Back** 之前，控制權仍屬於您。若要再次錄製，請開始新的錄製。

如果您的檢視失去連線，Private Entry 也會結束。此時您會失去控制權。

## 針對元素提問 {#ask-about-an-element}

1. 按一下工具列中的 **Point & Ask**（十字準線圖示），或按 `⇧⌘E` / `Ctrl+Shift+E`。
2. 按一下元素，或拖曳選取區域。按 `Esc` 即可取消。
3. 撰寫備註。若要將選取的內容傳送給代理程式，請在 **To:** 中選擇代理程式，然後按一下 **Send**。若要在選取的內容旁私下提問，請按一下 **Ask in Side Chat…**。

[側邊聊天](/docs/agents/side-chats/)會收到您的備註與所選內容的文字，不會收到圖片。側邊聊天無法控制桌面、擷取螢幕畫面或錄製桌面。當您拖曳選取區域時，LeapMux Computer Use 會在 Worker 的機器上辨識所選圖片中的文字，不會為側邊聊天儲存圖片。如果找不到文字或無法讀取圖片，請選取其他區域。

{{< screenshot src="computer-pick-popover" alt="已選取的 Export CSV 按鈕下方的方塊，顯示按鈕的角色與名稱、所屬應用程式、按鈕的圖片、備註、To 選單與 Send 按鈕。" caption="方塊會顯示元素與其圖片。代理程式會收到這些內容與您的備註。" >}}

若要將元素的圖片保留為 [artifact](/docs/workspace/artifacts/)，請按一下 **Save Crop as Artifact**。

## 錄製與檢視 {#record-and-review}

- **Save Screenshot as Artifact** 會儲存一張桌面圖片。
- **Start Recording** 會錄製桌面，但不錄製聲音，直到您按一下 **Stop Recording**、工作階段暫停，或 Private Entry 開始為止。如果您選取另一部顯示器，錄影會維持第一個畫面的大小，並顯示黑邊。
- **Activity & Recordings** 可以播放錄影，並將圖片或片段儲存為 artifact。播放時，圓環會標示代理程式的每次點擊，方框會標示有變化的區域。

{{< screenshot src="computer-recording-player" alt="顯示錄影的播放器。圓環標示對 Export CSV 按鈕的點擊，方框標示有變化的區域。畫面旁的 Action timeline 清單顯示點擊的時間。" caption="按一下清單中的動作，即可跳到該動作的時間。" >}}

**Activity & Recordings** 也會列出誰擁有過控制權、代理程式的每個動作、每次暫停與原則的每次變更，這些記錄會保留 90 天。此清單絕不包含任何人輸入的文字。

在每台機器上，電腦分頁與瀏覽器分頁的錄影共用 500 MB 的空間。空間用盡時，LeapMux 會刪除舊的錄影，並從代理程式的錄影開始刪除。當您關閉電腦分頁時，LeapMux 會刪除該分頁的錄影。artifact 會保留。

## 讓代理程式使用桌面 {#let-an-agent-use-the-desktop}

1. 要求代理程式開啟電腦分頁，或在您開啟的分頁的 **To:** 中選擇代理程式。
2. 在實體桌面上，按一下 **Resume Agent**。
3. 代理程式可以請您協助，例如完成登入。此時分頁會顯示代理程式的要求，您也會在 LeapMux 與已連結的訊息頻道中收到通知。按一下 **Take Control**，執行該步驟，然後按一下 **Hand Back**。

{{< callout type="warning" >}}
**在您擁有控制權期間，代理程式仍看得到螢幕。** 代理程式看得到您的使用者名稱、一次性代碼與登入後的頁面，但看不到密碼欄位的值。執行這類步驟之前，請先啟動 [Private Entry](#private-entry)。
{{< /callout >}}

代理程式使用 [`leapmux computer`](/docs/reference/commands/computer/) 的命令。在 Linux 桌面上，代理程式可以使用您的權限啟動 Worker 機器上的任何程式，而 `computer:write` 權限允許這項操作。

代理程式會讀取按鈕與欄位的名稱，這比辨識圖片更快、更準確。在 Linux 上，某些應用程式（例如 Firefox）只有在代理程式以 `leapmux computer app open` 啟動時，才會提供這些名稱。若要查看應用程式清單，請執行 `leapmux guide computer`。

如果已經知道接下來的步驟，請批次執行命令。例如，假設表單中有一個標籤為 Parcel 的欄位與一個 Submit 按鈕，請在 Unix shell 中執行下列命令。

```sh
printf '%s\n' 'fill --name Parcel "Blue crate"' 'click --name Submit --role button --diff' | leapmux computer run
```

每行命令都會各自尋找指定的標籤。完全相符的標籤優先於部分相符的標籤。如果有多個控制項符合條件，批次執行就會停止，並列出各個控制項的 ref。請使用 ref 指定其中一個控制項。差異清單會列出新出現、消失或有變更的控制項。

- 使用 `leapmux computer wait --app "System Settings" --focused` 確認鍵入的文字會送到「系統設定」（System Settings）。如果省略 `--focused`，畫面上看得到的背景視窗也符合等待條件。
- 使用 `leapmux computer find Parcel --wait 5s --context` 尋找標籤或值，並查看對應控制項的父元素與位置。若要讀取該控制項的值，請使用 `leapmux computer read e5 --value`。將 `e5` 換成傳回的 ref。
- 使用 `leapmux computer snapshot -i` 列出常見的互動式控制項。加上 `--within e5` 即可只查看其中一個分支。若要查看自訂控制項，請使用完整快照。
- 在 `find` 命令中加上 `--offscreen`，即可將可見區域以外的控制項納入搜尋結果。對標示為 `offscreen` 的 ref 執行操作時，LeapMux 會要求應用程式捲動到該控制項。有些應用程式只有在控制項進入可見區域時才會建立該控制項。
- 使用 ref 或位置指定拖曳的起點與終點，也可以分別指定起點與終點的標籤，例如 `leapmux computer drag --from-name Amber --to-name Sent`。
- 使用 `leapmux computer ocr --region 100,150,720,400 --plain` 讀取矩形區域中的文字。這些數字依序代表矩形在桌面座標系統中的左邊界、上邊界、寬度與高度。省略 `--plain` 即可保留 ref 與桌面座標。

只有在 LeapMux 從目標欄位讀到指定的文字時，`fill` 才會傳回 `confirmed`。單憑畫面變化無法確認輸入結果。LeapMux 絕不會讀取密碼欄位的內容。

輸入 `2027-01-15`、`2027-01`、`14:30` 或 `2027-01-15T14:30` 等 ISO 格式的值時，`fill` 會先對照下表，檢查使用的瀏覽器與輔助使用介面列出欄位各部分的順序，再輸入指定的值並讀取完整結果。表中的 Y 代表年、M 代表月、D 代表日、h 代表小時、m 代表分鐘，P 代表上午或下午。

| 系統與瀏覽器 | 日期 | 月份 | 時間 | 當地日期與時間 | 文字欄位格式 |
|---|---|---|---|---|---|
| macOS Safari | MDY、DMY、YMD | — | hmP、hm、Phm | MDYhmP、DMYhm、YMDPhm、YMDhm | DD.MM.YYYY |
| macOS Chrome | MDY、DMY、YMD | MY、YM | hmP、hm、Phm | MDYhmP、DMYhm、YMDPhm、YMDhm | DD.MM.YYYY |
| Windows Edge | MDY、DMY、YMD | MY、YM | hmP、hm、Phm | MDYhmP、DMYhm、YMDPhm、YMDhm | DD.MM.YYYY |
| Linux Chrome | MDY、DMY、YMD | MY、YM | hmP、hm、Phm | MDYhmP、DMYhm、YMDPhm、YMDhm | DD.MM.YYYY |
| Linux Firefox（snap） | MDY、DMY、YMD | YYYY-MM | hmP、hm、Phm | MDYhmP、DMYhm、YMDPhm、YMDhm | DD.MM.YYYY |

如果應用程式沒有提供這些名稱，代理程式可以辨識圖片中的文字。這項辨識由 LeapMux Computer Use 在 Worker 的機器上完成，因此圖片絕不會為此離開該機器。

## 相關頁面 {#related}

- [設定 Computer Use](/docs/workspace/computer-setup/)：準備機器，並啟用或停用 Computer Use。
- [瀏覽器分頁](/docs/workspace/browser/)：共用一個網頁，而不是桌面。
