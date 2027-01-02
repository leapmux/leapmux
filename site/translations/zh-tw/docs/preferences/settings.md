---
title: "偏好設定"
description: "LeapMux Preferences 中的所有設定：各項設定的作用、預設值，以及設定是跟隨您的帳號，還是只保留在單一裝置上。"
type: docs
weight: 1
llms_full: false
source_blob: d190881af9ae5bc51b4157605944137067cecacd
---

**Preferences** 包含 LeapMux 的所有個人設定。本頁先說明如何變更設定，再列出每項設定及其預設值。

## 開啟 Preferences 並尋找設定 {#open-preferences-and-find-a-setting}

1. 按 `⌘,` / `Ctrl+,`。您也可以按一下左上角的 **Menu** 按鈕（☰），然後選取 **Preferences…**。
2. 在左側選擇類別。若要搜尋所有類別，請按 `/` 並輸入字詞，例如 `font`。
3. 變更設定。LeapMux 會立即套用變更。具有專屬按鈕（例如 **Save Profile**）的表單，則會等到您按一下該按鈕時才套用。

{{< screenshot src="preferences-dialog" alt="Preferences 分頁，左側有搜尋方塊與類別清單，右側則是 Appearance 設定。每項設定的名稱旁都有 Account default 選單。" caption="每項設定旁的選單會顯示該值的適用範圍。" >}}

**Preferences** 分頁屬於目前的視窗。即使所有 Worker 都離線，您仍可以使用這個分頁。按一下 **Maximize Preferences**，即可讓偏好設定填滿整個視窗。再按一下 **Show Beside Workspace**，即可並排顯示偏好設定與工作空間，查看設定的效果。在手機上，偏好設定會填滿整個螢幕。

## 在所有位置使用同一個值，或在此裝置上使用不同的值 {#use-one-value-everywhere-or-another-value-on-this-device}

LeapMux 將大多數設定儲存在下列其中一個位置。下方表格的「適用範圍」欄會顯示儲存位置。

- **帳號：**\ LeapMux 會將該值儲存到您的帳號。該值適用於您登入的每個瀏覽器與每個桌面應用程式。
- **此裝置：**\ LeapMux 會將該值儲存在此瀏覽器，或您安裝的這個 LeapMux Desktop 中。其他裝置看不到該值。

[用量（Usage）](#usage)下方的最後兩項設定則不同。雖然 Preferences 會在這兩項設定旁顯示 **This device**，但 LeapMux 會將其儲存在您的機器上。

您也可以在某一部裝置上，讓某項帳號設定使用不同的值：

1. 按一下設定旁的 **Account default**。
2. 選取 **Override on This Device**。
3. 變更該值。

該設定隨即會顯示 **Overridden on this device**。若要再次使用帳號的值，請按一下設定下方的 **Reset**。

**Account**、**Apps**、**Agents**、**Memory** 與 **Keyboard Shortcuts** 類別一律適用於整個帳號。您無法在單一裝置上覆寫這些類別。

刪除瀏覽器的網站資料時，也會刪除該裝置的值。帳號的值則會保留。

## 帳號與應用程式（Account、Apps） {#account-and-apps}

**Account** 包含您的個人資料、電子郵件地址、密碼與密碼金鑰。**Apps** 會列出可以使用您帳號的程式。如需兩者的說明，請參閱[帳號與已連結的應用程式](/docs/preferences/account/)。

## 外觀（Appearance） {#appearance}

| 設定 | 適用範圍 | 預設值 | 作用 |
| --- | --- | --- | --- |
| **Theme** | 帳號 | **Default**、**System** | 設定應用程式的色彩，以及要使用淺色、深色，或跟隨您的系統。 |
| **Terminal theme** | 帳號 | **Default (Dimidium)**、**Dark** | 設定終端機的色彩。**Match UI** 會跟隨應用程式的佈景主題。 |
| **Syntax theme** | 帳號 | **Match UI** | 設定聊天、差異與檔案中程式碼的色彩。 |
| **Diff view** | 帳號 | **Unified** | 在聊天與您開啟的檔案分頁中，以單欄（**Unified**）或兩欄（**Side by side**）顯示差異。已開啟的檔案分頁會保留其版面配置。 |
| **Compact indentation** | 帳號 | 關閉 | 將側邊欄樹狀清單每一層的縮排從 16 像素減為 8 像素，讓較長的標題有更多顯示空間。 |
| **Custom UI fonts** | 帳號 | 關閉 | 在應用程式中使用您自己的字型。 |
| **UI font stack** | 帳號 | 空白 | 列出這些字型。**Custom UI fonts** 啟用時才會顯示。 |
| **Custom monospace fonts** | 帳號 | 關閉 | 在終端機與程式碼中使用您自己的字型。 |
| **Monospace font stack** | 帳號 | 空白 | 列出這些字型。**Custom monospace fonts** 啟用時才會顯示。 |

LeapMux 會使用清單中第一個已安裝在您裝置上的字型。拖曳字型可變更其在清單中的位置，按兩下字型則可編輯其名稱。一份清單最多可包含 32 個字型。

在您的等寬字型之後，LeapMux 會嘗試使用隨附的 **Hack NF** 字型。因此，不需任何設定，Nerd Font 的圖示就能正確顯示。

## 通知（Notifications） {#notifications}

| 設定 | 適用範圍 | 預設值 | 作用 |
| --- | --- | --- | --- |
| **Turn-end sound** | 帳號 | **Ding dong** | 當代理程式完成回合、等待您的回應或結束時，播放音效。 |
| **Turn-end volume** | 帳號 | 100% | 設定該音效的音量。 |
| **Desktop notifications** | 此裝置 | 關閉 | 顯示作業系統的通知。啟用此設定時，LeapMux 會要求授予權限。 |
| **Web Push** | 此裝置（依 Worker） | 關閉 | 當 LeapMux 關閉時，由每個已訂閱的 Worker 直接傳送加密的瀏覽器推播通知。 |
| **Messaging channels** | 帳號 | 無 | 連接 Slack、Discord 或 Telegram 機器人，以接收警示並從遠端回應不涉及機密資訊的核准要求與問題。 |

LeapMux 並非每次都會播放音效：

- 只有您最後使用的視窗會播放音效。您的其他裝置會保持安靜。
- LeapMux 每分鐘最多播放 1 次音效。
- 如果代理程式在回合中沒有使用任何工具，則不會播放音效。子代理程式與已靜音的分頁不會播放音效。已委派的分頁在回合結束時不會播放音效，只有在父分頁停止或持續閒置，導致待處理的問題或核准要求轉交給您時，才會播放音效（請參閱[分頁通知](/docs/workspace/tabs/#tab-notifications)）。

啟用 **Desktop notifications** 時，下列兩種情況會顯示通知：

- 終端機警示（OSC 9、777 或 99）會在該終端機沒有顯示於畫面上，且通知模式為 **Normal** 時顯示通知。終端機響鈴則不會。
- `leapmux notify` 命令會在 LeapMux 視窗隱藏時顯示通知，除非傳送通知的分頁設為 **Muted**。

停用 **Desktop notifications** 時，LeapMux 會在自己的視窗中顯示這些訊息。

為某個 Worker 啟用 **Web Push** 後，每當出現核准要求、問題、自動化失敗、回合錯誤或 `leapmux notify` 時，該 Worker 會直接將經 RFC 8291 加密的推播通知傳送至您瀏覽器的推播服務，即使該裝置上的 LeapMux 已關閉也一樣。按一下推播通知會切換至或開啟對應的 LeapMux 分頁。您可以在 **Preferences → Notifications** 中依 Worker 訂閱或取消訂閱，或使用 `leapmux notification push list`、`test` 與 `remove` 管理訂閱。

使用 **Messaging channels** 時，您的各個 Worker 會在整個帳號中共用密封的頻道設定。按一下 **Add Channel…**\ 即可連接 Slack（使用 `xoxb-` 與 `xapp-` 權杖（token）的 Socket Mode）、Discord（Gateway 機器人權杖）或 Telegram（長輪詢機器人權杖與聊天 ID），選擇要傳送至該頻道的事件，並列出有權核准或拒絕核准要求的平台使用者 ID。每個頻道在同一時間由一個在線上的 Worker 持有 Hub 上作用中的接聽器租約；當您選用的 **Preferred listener Worker** 在線上時會優先使用該 Worker，斷線時則會自動容錯移轉。若代理程式要求提供機密資訊，通知只會傳送連結，不會附帶核准或拒絕按鈕。您可以在應用程式中管理頻道，或使用 `leapmux notification channel list`、`create`、`update`、`test` 與 `delete`。

{{< screenshot src="preferences-notifications" alt="Preferences 中的 Notifications 面板，顯示 Turn-end sound、Desktop notifications、各 Worker 的 Web Push 訂閱，以及適用於整個帳號的 Messaging channels" caption="設定各 Worker 的 Web Push 訂閱，以及適用於整個帳號的 Slack、Discord 或 Telegram 訊息頻道。" >}}

## 聊天與 composer（Chat & Composer） {#chat--composer}

composer 是聊天下方的訊息輸入框。

| 設定 | 適用範圍 | 預設值 | 作用 |
| --- | --- | --- | --- |
| **Expand agent thoughts** | 帳號 | 開啟 | 展開而非摺疊代理程式的思考內容。 |
| **Show hidden messages** | 帳號 | 關閉 | 顯示 LeapMux 通常會隱藏的內部訊息。 |
| **Enter key behavior** | 此裝置 | 以 `⌘Enter` / `Ctrl+Enter` 傳送 | 選擇傳送訊息的按鍵。 |
| **Send and steer** | 帳號 | 開啟 | 將訊息送入執行中的回合，而不是排入佇列。 |
| **Composer status bar** | 帳號 | 開啟 | 在 composer 下方顯示分支、模型、推理強度與模式。 |

如需每種選擇下各個按鍵的作用，請參閱[鍵盤快速鍵](/docs/preferences/keyboard-shortcuts/#send-a-message)。

您也可以在使用這些設定的位置直接變更：

- **Expand Agent Thoughts** 與 **Show Hidden Messages** 位於分頁列中。按一下新增分頁按鈕旁的箭頭（**More Options**），然後在 **Advanced** 下方尋找。
- 其他 3 項位於 composer 的 **+** 選單中。在該處，**Enter key behavior** 在 macOS 上顯示為 **Send with ⌘⏎**，在 Windows 與 Linux 上顯示為 **Send with Ctrl+⏎**，而 **Composer status bar** 則顯示為 **Show Status Bar**。

## 代理程式（Agents） {#agents}

此類別會設定新代理程式的預設代理程式、模型、推理強度與權限，並檢查每個程式開發代理程式是否能在您的機器上啟動。

{{< screenshot src="preferences-agents" alt="Preferences 中的 Agents 面板，上方顯示 Launch defaults（包含 New agent tabs、Agents that an agent opens 與 New automations 列），下方則是 Agents on your Workers，其中顯示一台在線上的機器與一台離線的機器" caption="在上方設定啟動預設值，並在下方展開在線上的機器以檢查其已安裝的代理程式。" >}}

### 啟動預設值 {#launch-defaults}

**Launch defaults** 會設定新代理程式在您所有機器上的初始代理程式、模型、推理強度與權限。您的機器會將這些值儲存在共用帳號儲存空間中，因此必須有一台機器在線上，您才能變更這些值。請參閱[啟動預設值](/docs/agents/permissions/#launch-defaults)。

| 設定 | 預設值 | 作用 |
| --- | --- | --- |
| **New agent tabs** | **Smart** 權限 | 設定您從啟動器或使用 `leapmux agent open` 開啟的代理程式的預設代理程式、模型、推理強度與權限。 |
| **Agents that an agent opens** | **Smart** 權限 | 設定由其他代理程式開啟的子分頁中的代理程式與審查代理程式的預設值。 |
| **New automations** | **Smart** 權限 | 在 **New Automation** 表單中預先填入代理程式、模型、推理強度與權限。現有的自動化不會變更。 |

每一列都提供選用的代理程式與模型選取器、選用的推理強度選項（選取代理程式後即可使用），以及 **Agent’s Default**、**Smart** 或 **Bypass** 權限。當有兩台以上的機器在線上時，透過 **Models from** 可以查看其他機器上的模型。選取 **Smart** 時，沒有 **Smart** 模式的程式會以本身的預設模式啟動。

### Worker 上的代理程式（Agents on your Workers） {#agents-on-your-workers}

- 展開在線上的機器即可檢查其已安裝的代理程式，或按一下 **Check All** 檢查每台在線上的機器。
- 每個代理程式的列都會顯示就緒狀態、版本、shell 別名或執行檔路徑、登入狀態、相關環境變數、可用模型，以及受阻時的提示。
- 如果代理程式需要您登入，請按一下命令旁的 **Run in Terminal**，即可在該 Worker 上開啟代理程式。終端機會在偏好設定旁的浮動視窗中開啟，命令完成後，狀態會自動重新檢查。
- 在機器或單一代理程式上按一下 **Check Again** 即可重新執行檢查，或按一下 **Copy Report** 複製已隱藏敏感資訊且不含機器名稱的報告。

檢查會啟動每個代理程式的處理程序，隨後再將其停止，不會向模型傳送訊息。檢查 Hermes 時可能會啟動其閘道，且該閘道之後會繼續執行。

## 共享記憶（Memory） {#memory}

這些設定控制代理程式的[共享記憶](/docs/workspace/shared-memory/)。設定保存在您的機器上，因此必須有一台機器在線上，您才能變更設定。這些設定適用於整個帳號。

| 設定 | 預設值 | 作用 |
| --- | --- | --- |
| **Shared memory** | 關閉 | 讓 LeapMux 中的代理程式使用同一份記憶。啟用後，在 LeapMux 中啟動的 Claude Code、Codex 與 Muse Code 不會使用自身的記憶功能。 |
| **Agent memories** | | 匯入代理程式在您的機器上保存的筆記，或匯入先前匯出的檔案。 |
| **Where LeapMux keeps it** | | 顯示每台機器，以及其副本是否為最新狀態。 |
| **Entries** | | 開啟共享記憶。 |

## 搜尋（Search） {#search}

這些控制項用來管理您每個 Worker 上的本機[搜尋索引](/docs/workspace/search/)。每個 Worker 都會儲存各自可隨時捨棄的索引檔案，並各自執行其配額。

| 控制項 | 預設值 | 作用 |
| --- | --- | --- |
| **Docs (MiB)** | 512 MiB | 設定該 Worker 上已建立索引的聊天與 artifact 的磁碟空間上限。 |
| **Code (MiB)** | 1024 MiB | 設定該 Worker 上已建立索引的工作空間程式碼根目錄的磁碟空間上限。 |
| **Save Quotas** | | 在該 Worker 上套用更新後的磁碟空間上限。 |
| **Pause Indexing** / **Resume Indexing** | 執行中 | 暫停或繼續該 Worker 上的背景索引作業。暫停期間，刪除操作仍會繼續清除已刪資料。 |
| **Rebuild Index** | | 從來源資料重建該 Worker 的文件與程式碼索引。 |
| **Forget** | | 移除一個已建立索引的程式碼根目錄，並刪除該 Worker 上快取的程式碼項目。 |
| **Clear Search Data…** | | 詢問確認後，刪除該 Worker 上所有已建立索引的搜尋資料。 |

## 開發者工具（Developer Tools） {#developer-tools}

此類別會在您的每台機器上安裝兩個項目：

- **Terminal：**\ `leapmux` 命令與 shell 自動完成，供您自己的終端機使用。LeapMux 中的終端機不需要此開關就能使用該命令。
- **Coding agents：**\ [Agent Skills](/docs/cli/agent-skills/)，用來教導您的代理程式使用 LeapMux。這些技能在 LeapMux 分頁與您自己的終端機中都能使用。

您的帳號預設會啟用 **Show setup reminders**。當已連線的機器需要設定或修復開發者工具時，LeapMux 會顯示橫幅。按一下橫幅上的 ×，即可暫停或停用提醒。

當您選取 **Review…** 或確認隱藏橫幅時，其他以同一個帳號連線的瀏覽器與桌面應用程式也會隱藏目前的橫幅。這不會變更其他裝置的設定。新的工作階段開始時，LeapMux 會再次檢查是否需要顯示提醒。

- 選取 **Remind Me Later** 後，這部裝置上的橫幅會隱藏 24 小時。重新載入頁面或重新啟動應用程式都不會改變這段時間。開關狀態不會改變。
- 選取 **Turn Off on This Device** 只會停用這部裝置上的提醒。
- 選取 **Turn Off for Account** 會變更帳號預設值，並清除這部裝置的個別設定。其他裝置的個別提醒設定會保留。

若已停用提醒，請重新啟用 **Show setup reminders** 以恢復提醒。

展開已連線的 Worker，然後按一下 `leapmux setup` 旁的 **Run in Terminal**，即可檢閱該機器上的變更。終端機會在偏好設定旁的浮動視窗中開啟，命令完成後，狀態會自動重新檢查。

**Developer Tools** 旁的圓點表示某台機器上有項目需要修復。開啟此類別即可查看。如需安裝與修復的說明，請參閱[設定開發者工具](/docs/cli/developer-tools/)。

## 終端機（Terminal） {#terminal}

| 設定 | 適用範圍 | 預設值 | 作用 |
| --- | --- | --- | --- |
| **Terminal font size** | 帳號 | 14 px | 設定所有終端機的文字大小，範圍為 6 至 100 px。 |
| **Terminal background opacity** | 帳號 | 0.9 | 設定背景的不透明程度，範圍為 0.05 至 1。文字會保持不透明。 |
| **See-through terminals** | 帳號 | 開啟 | 可透過終端機分頁看見 LeapMux 後方的視窗與桌布。僅限 LeapMux Desktop。 |
| **Quake terminal position** | 帳號 | **Top** | 設定 Quake 終端機從哪個邊緣開啟。 |
| **Quake terminal size** | 帳號 | 65% | 設定 Quake 終端機涵蓋中央區域的比例，範圍為 20% 至 100%。 |
| **Quake terminal animation** | 帳號 | 200 ms | 設定開啟或關閉所需的時間，範圍為 0 至 2000 ms。 |
| **Terminal renderer** | 此裝置 | **Auto** | 選擇應用程式繪製終端機文字的方式：使用圖形處理器（**WebGL**），或以頁面文字的形式繪製（**DOM**）。 |

啟用 **See-through terminals** 後，**Terminal background opacity** 會決定終端機分頁的透明程度。調低此值可以看到更多後方的內容，設為 1 則背景完全不透明。程式為文字設定的背景色會保持不透明，例如狀態列或差異中的背景色。網頁瀏覽器無法顯示其視窗後方的內容，因此這項設定只會在 LeapMux Desktop 中顯示。在 Linux 上，使用 Wayland 時會顯示此設定；使用 X11 時，只有合成器在 LeapMux Desktop 啟動時已在執行，才會顯示。合成器是將各個視窗合成為一個畫面的程式。

[Quake 終端機](/docs/workspace/terminals/)是您可以使用 ``⌃` `` / ``Ctrl+` `` 在任何分頁之上開啟與關閉的 shell。當您的系統要求減少動態效果時，開啟時不會顯示動畫。

**Auto** 會使用 WebGL，但在 Linux 上的 LeapMux Desktop 中則使用 DOM。變更會在終端機開啟時套用，因此若要變更已開啟的終端機，請重新載入頁面。

## 桌面（Desktop） {#desktop}

此類別只會在 LeapMux Desktop 中顯示。

| 設定 | 適用範圍 | 預設值 | 作用 |
| --- | --- | --- | --- |
| **Menu bar icon**（macOS）、**Tray icon**（Windows 與 Linux） | 帳號 | 關閉 | 顯示圖示，並在沒有開啟任何視窗時讓 LeapMux 保持可用。 |
| **When you close the window** | 帳號 | **Hide to the menu bar** 或 **Hide to the tray** | 隱藏視窗，或結束 LeapMux。圖示啟用時才會顯示。 |
| **When you minimize the window** | 帳號 | **Keep in the Dock** 或 **Keep in the taskbar** | 選擇視窗最小化後的位置。圖示啟用時才會顯示。 |
| **Start at login** | 帳號 | 關閉 | 在您登入電腦時啟動 LeapMux。 |
| **Window at login** | 帳號 | **Show the window** | 在上述啟動時顯示或隱藏視窗。如果沒有圖示，隱藏的視窗會以最小化狀態啟動。**Start at login** 啟用時才會顯示。 |
| **Run local Worker on this device** | 此裝置 | 關閉 | 在您使用遠端 Hub 時，於這台電腦上執行代理程式與終端機。只會在 Distributed 模式中顯示。 |
| **Let agents on your other machines use this computer** | 此裝置 | 開啟 | 允許您其他機器上的代理程式與終端機使用這台電腦的本機 Worker。只會在 Distributed 模式中顯示。 |
| **Interactive SSH authentication** | 此裝置 | 開啟 | 允許 LeapMux 要求輸入密碼片語（passphrase）與密碼，以及使用安全金鑰。 |

{{< callout type="warning" >}}
圖示停用時，關閉視窗就會結束 LeapMux。LeapMux Desktop 在這台電腦上執行的代理程式與終端機也會隨之停止。請參閱[哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)。
{{< /callout >}}

### 在使用遠端 Hub 時，於這台電腦上執行代理程式 {#run-agents-on-this-computer-while-you-use-a-remote-hub}

Worker 是在機器上執行代理程式與終端機的程式。在 Distributed 模式中，LeapMux Desktop 會連線到另一台機器上的 Hub，本身不會執行任何代理程式。若也要使用這台電腦：

1. 開啟 **Preferences → Desktop**。
2. 啟用 **Run local Worker on this device**。LeapMux 可能會先要求您[證明身分](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)。
3. 在 macOS 上，如果本機 Worker 需要存取受保護的資料夾，請按一下 **Open Settings**，並為 **LeapMux Desktop** [授予「完全取用磁碟」（Full Disk Access）權限](/docs/getting-started/operating-system-permissions/#full-disk-access)。然後結束 LeapMux Desktop，再重新開啟。

開關旁的狀態會顯示 Worker 是否已連線。這台電腦隨後會出現在側邊欄的 **Workers** 區段中。

當您停用此開關、登出 LeapMux、切換模式或結束 LeapMux Desktop 時，本機 Worker 就會停止。如果代理程式或終端機仍在工作，或[側邊聊天](/docs/agents/side-chats/)仍在回答，LeapMux 會先詢問您。Worker 選單中的 **Stop Worker…** 也會停用此開關。

本機 Worker 執行期間，您其他機器上的代理程式與終端機也可以使用這台電腦，並在這台電腦上讀取您的檔案、開啟終端機與啟動代理程式。若要拒絕，請停用 **Let agents on your other machines use this computer**。變更會立即生效，而這台電腦上的代理程式會繼續執行。您也可以在啟用本機 Worker 之前變更此設定。若要了解此設定不會阻止哪些情況，請參閱[拒絕來自您其他 Worker 的存取](/docs/self-hosting/managing-workers/#refuse-your-other-workers)。

### 選擇 LeapMux 讓 SSH 金鑰保持解鎖的時間 {#choose-how-long-leapmux-keeps-an-ssh-key-unlocked}

這些設定屬於 **Interactive SSH authentication**，適用於您從這台電腦[透過 SSH 新增機器](/docs/machines/ssh-hosts/)時。

| 設定 | 適用範圍 | 預設值 | 作用 |
| --- | --- | --- | --- |
| **Idle timeout** | 此裝置 | 4 小時 | 如果在這段時間內沒有任何已連線的機器使用某個金鑰，就會鎖定該金鑰。您可以選擇 15 分鐘、1 小時、4 小時，或直到您結束 LeapMux 為止。 |
| **Maximum key lifetime** | 此裝置 | 12 小時 | 在這段時間後鎖定金鑰，即使仍有機器正在使用也一樣。您可以選擇 4、8 或 12 小時，或直到您結束 LeapMux 為止。 |
| **Lock on sleep or screen lock** | 此裝置 | 關閉 | 在電腦睡眠或螢幕鎖定時鎖定所有金鑰。 |

相同的規則也適用於您輸入的密碼。金鑰鎖定時，已連線的機器會保持連線，LeapMux 則會在下次連線時再次詢問。

**Lock Now** 會立即鎖定所有金鑰，但不會刪除您儲存在作業系統密碼儲存區中的密碼。

LeapMux 要求輸入密碼片語或密碼的對話方塊需要 OpenSSH 8.5 或更新版本。**Diagnostics** 會顯示 LeapMux 找到的版本。

## 檔案與應用程式（Files & Applications） {#files--applications}

| 設定 | 適用範圍 | 預設值 | 作用 |
| --- | --- | --- | --- |
| **Preferred application** | 此裝置 | 空白 | 設定用來開啟資料夾的編輯器或檔案管理程式。僅限 LeapMux Desktop。 |
| **Reveal after download** | 此裝置 | 開啟 | 在檔案管理程式中顯示已下載的檔案。僅限 LeapMux Desktop。 |
| **Hidden files in directory picker** | 帳號 | 開啟 | 在您選擇資料夾時，顯示以點開頭的檔案。 |
| **Confirm before opening untrusted links** | 帳號 | 開啟 | 開啟文字與位址不符或使用未加密 `http` 的連結前先詢問確認。非 `http(s)` 配置會維持封鎖。 |
| **Trusted link domains** | 帳號 | 常見開發者網域 | 不詢問確認，直接開啟指向清單中網域的 `https` 連結。萬用字元（`*.example.com`）僅符合子網域。使用 **Reset to Defaults** 還原初始清單，或使用 **Clear List** 在開啟每個不受信任的連結時都詢問確認。 |

### 在編輯器中開啟資料夾 {#open-a-folder-in-your-editor}

1. 按一下標題列中的 **Open In…**。
2. 選擇應用程式。LeapMux 會在該應用程式中開啟目前分頁的資料夾，並將您的選擇記為 **Preferred application**。

此後，按鈕會顯示該應用程式的名稱。按一下該按鈕，或按 `⇧⌘E` / `Ctrl+Shift+E`，即可開啟目前分頁的資料夾。

- 若要使用其他應用程式，請按一下按鈕旁的箭頭並選擇應用程式。
- 安裝應用程式後，請在同一個選單中按一下 **Refresh App List**。
- 如果您在選擇應用程式之前就按下快速鍵，LeapMux 會使用找到的第一個編輯器。
- **Preferred application** 欄位接受 ID，例如 `vscode`。

分頁必須在這台電腦上執行。LeapMux Desktop 無法開啟其他機器的資料夾。

## 用量（Usage） {#usage}

這些設定控制側邊欄的 **Usage** 區段與 Usage 分頁。如需各項數字的說明，請參閱[用量與限額](/docs/agents/usage/)。

| 設定 | 適用範圍 | 預設值 | 作用 |
| --- | --- | --- | --- |
| **Usage section in the sidebar** | 此裝置 | 開啟 | 在側邊欄中顯示 **Usage** 區段。 |
| **Quota pace mode** | 此裝置 | **Workday (Mon–Fri)** | 將您的限額用量與均勻的消耗步調比較，可依工作日或全部天數計算。 |
| **Redact account identifiers** | 此裝置 | 關閉 | 在 Usage 檢視與匯出內容中隱藏電子郵件地址、組織與資料夾名稱。 |
| **Worker history retention & local CLI scanning** | 單一機器 | 92 天，不掃描 | 設定機器保留用量歷史記錄的時間，以及要讀取哪些代理程式的歷史記錄。 |
| **Model pricing overrides** | 您處於線上狀態的機器 | 無 | 為模型設定自訂價格（單位為每百萬個 token 的美元金額），或使用其他模型的價格。 |

若要變更某台機器的歷史記錄設定：

1. 選擇機器。
2. 輸入天數。`0` 會無限期保留歷史記錄。
3. 選取代理程式，允許 LeapMux 讀取這些代理程式自己的歷史記錄。LeapMux 隨後也會計算您在 LeapMux 之外完成的工作。
4. 按一下 **Save Worker**。若要在所有位置使用相同的值，請改為按一下 **Apply to All Online Workers**。

離線的機器不會收到變更。LeapMux 會告知您略過了哪些機器。

## 鍵盤快速鍵（Keyboard Shortcuts） {#keyboard-shortcuts}

此類別用來變更 LeapMux 中命令的按鍵。如需預設值與操作步驟，請參閱[鍵盤快速鍵](/docs/preferences/keyboard-shortcuts/)。

## 進階（Advanced） {#advanced}

| 設定 | 適用範圍 | 預設值 | 作用 |
| --- | --- | --- | --- |
| **Debug logging** | 帳號 | 關閉 | 將詳細訊息寫入瀏覽器或 LeapMux Desktop 的主控台。 |
| **When you log out** | 此裝置 | **Ask** | 在您登出時，保留或刪除您的帳號在此裝置上的資料，例如未傳送的訊息與已關閉的分頁，或每次都詢問您。 |
| **Trusted Worker keys** | 此裝置 | 空白 | 列出金鑰受此裝置信任的機器，以及每個金鑰的 SHA-256 值。 |
| **Reset all browser overrides** | 此裝置 | 無 | 移除您在此裝置上的覆寫，並將此瀏覽器或應用程式的設定恢復為預設值。 |

**When you log out** 只會在您需要登入的環境中顯示，因此不會在 Solo 模式的 LeapMux Desktop 中顯示。**Log Out** 對話方塊中的核取方塊 **Don't ask again** 也會變更此設定。若要了解 LeapMux 會刪除與保留哪些資料，請參閱[加密與資料](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out)。

只有在您知道金鑰變更的原因時，才可以從 **Trusted Worker keys** 移除金鑰。請參閱[您的機器（Worker）](/docs/machines/workers/)。

**Reset Overrides** 不會變更下列值：

- 您帳號的值
- 您信任的金鑰
- LeapMux Desktop 中的 **Run local Worker on this device**、**Let agents on your other machines use this computer** 與 **Interactive SSH authentication**
- LeapMux 儲存在您機器上的值

## 管理（Administration） {#administration}

**Administration** 類別用來變更 Hub（LeapMux 的伺服器部分）的設定，變更會影響所有使用該 Hub 的人。只有管理員看得到這些類別。

- **Solo 模式的 LeapMux Desktop：**\ 您就是管理員，這些類別一律處於解鎖狀態。
- **網頁瀏覽器，或另一台機器上的 Hub：**\ 按一下 **Unlock Administration…** 並確認您的身分。該次確認的有效期間結束後，這些類別會再次鎖定。使用 `leapmux up` 時，您就是管理員。

您需要哪個類別，取決於您要執行的工作：

- 若要在手機上開啟 LeapMux，您只需要 **Network Access**。請參閱[使用手機或其他電腦](/docs/machines/phone-and-other-devices/)。
- 如需其他所有類別的說明，請參閱[設定](/docs/self-hosting/configuration/)。

## 透過指令碼變更設定 {#change-a-setting-from-a-script}

`leapmux settings list` 會輸出您的帳號設定。`leapmux settings set <key> <value>` 會變更其中一項設定。如需這些命令的清單，請參閱[命令參考資料](/docs/reference/commands/auth-and-session/)。適用於此裝置的設定沒有對應的命令。
