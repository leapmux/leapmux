---
title: "哪些會停止，哪些會繼續執行"
description: "說明關閉視窗、結束應用程式、睡眠或登出時，代理程式、終端機與佇列中的訊息會發生什麼情況，以及讓代理程式持續執行的兩種方式。"
type: docs
weight: 1
source_blob: 7b8598cad9b05c01810ba0322e901c4f21224ac8
---

本頁說明哪些操作會停止代理程式與終端機、之後會恢復哪些內容，以及如何讓代理程式與終端機持續執行。

代理程式與終端機是在電腦上執行，而不是在顯示其內容的視窗中執行。只要該電腦上的 LeapMux 正在執行，而且電腦處於喚醒狀態，代理程式與終端機就會持續執行。根據預設，關閉 LeapMux Desktop 的視窗也會結束 LeapMux。您可以[變更此行為](#keep-agents-running-with-the-tray-icon)。

## 視窗、應用程式與電腦 {#the-window-the-app-and-the-computer}

下表說明您目前使用的電腦上的代理程式與終端機。在有關 LeapMux Desktop 的列中，應用程式是以 Solo 模式執行，也就是啟動畫面上的 **Solo**。

| 情況 | 代理程式與終端機 | 處理方式 |
| --- | --- | --- |
| 關閉顯示 LeapMux 的網頁瀏覽器 | 繼續執行 | |
| 關閉 LeapMux Desktop 的視窗 | 停止 | 啟用[系統匣圖示](#keep-agents-running-with-the-tray-icon) |
| 在系統匣圖示已啟用時關閉視窗 | 繼續執行 | |
| 結束 LeapMux Desktop，或選取 **Switch Mode…** | 停止 | 使用[背景服務](#keep-agents-running-with-leapmux-up) |
| 電腦進入睡眠 | 暫停，直到電腦喚醒 | [讓電腦保持喚醒](#when-the-computer-sleeps) |
| 電腦失去網路連線 | 繼續執行，但代理程式無法連線至其模型 | 網路恢復後，再次傳送訊息 |
| 登出電腦 | 停止 | 使用開機時啟動的背景服務 |
| 重新啟動電腦 | 停止 | 讓服務或應用程式自動啟動 |
| 更新 LeapMux | 停止，因為 LeapMux 會重新啟動 | 在沒有代理程式工作時更新 |

如果代理程式仍在工作、命令仍在執行，或[側邊聊天](/docs/agents/side-chats/)仍在回答，LeapMux Desktop 會在結束前先詢問您。對話方塊會列出仍有工作執行中的分頁與仍在回答的側邊聊天，按一下 **Quit Anyway** 則會停止這些工作與回答。

在您結束此電腦上的 LeapMux、登出或重新啟動此電腦時，[另一台機器](#agents-on-another-machine)上的代理程式不會停止。

## LeapMux 中的操作 {#actions-in-leapmux}

| 操作 | 停止的項目 | 繼續的方式 |
| --- | --- | --- |
| **Interrupt** | 目前的回合。代理程式的佇列會暫停。 | 按一下 composer 上方的 **Resume** |
| **Pause Queue** | 無。新訊息會留在佇列中等待。 | 按一下 **Resume Queue** |
| 切換至其他分頁或工作空間 | 無 | |
| 關閉代理程式分頁 | 該代理程式 | 在分頁的選單中選取 **Reopen Closed Tab** |
| 關閉終端機分頁 | Shell 及其命令 | 重新開啟的分頁會啟動新的 shell |
| 封存工作空間 | 其中所有的代理程式與終端機 | 取消封存後，其中的代理程式會重新啟動 |
| 刪除工作空間 | 其中所有的代理程式與終端機，而且無法恢復。檔案會保留在磁碟上。 | 此操作無法復原 |
| **Restart Worker…** | 該機器上的所有項目 | 代理程式會自動重新啟動 |
| **Stop Worker…** | 該機器上的所有項目 | [再次啟動 Worker](/docs/machines/workers/#stop-or-restart-a-machine) |

如果在您關閉分頁，或是封存或刪除工作空間時，機器處於離線狀態，受影響的代理程式與終端機會在機器重新連線時停止。

關閉分頁時，LeapMux 也可能會詢問您如何處理其 worktree。請參閱[關閉與刪除 worktree](/docs/workspace/close-and-delete-worktrees/)。

## 停止後會恢復的內容 {#what-comes-back-after-a-stop}

LeapMux 重新啟動時，會恢復您的工作：

- **工作空間與版面配置：**\ 所有工作空間、分頁與分割都會恢復。
- **代理程式：**\ 每個代理程式都會重新啟動，並繼續相同的對話。
- **中斷的回合：**\ LeapMux 不會重複執行該回合，而且會暫停該代理程式的佇列。按一下 composer 上方的 **Resume**，然後傳送訊息，例如「從上次停止的地方繼續」。
- **佇列中的訊息：**\ 訊息會保留在代理程式的佇列中。您先前暫停的佇列會維持暫停。
- **終端機：**\ 分頁會顯示最後的畫面。按 `Enter` 即可啟動新的 shell。LeapMux 不會再次執行先前的命令。
- **瀏覽器分頁：**\ 當您使用該分頁時，會再次開啟最後的網址。其他頁面與登入狀態都會消失。如果該機器上的瀏覽器分頁 15 分鐘都沒有人使用，也會發生相同的情況。請參閱[瀏覽器分頁](/docs/workspace/browser/)。
- **自動化：**\ Worker 再次啟動時，其排程與檢查會恢復運作。錯過的排程是否會啟動執行，取決於該自動化的 **Missed** 設定。請參閱[自動化](/docs/automations/)。
- **檔案：**\ LeapMux 停止時，不會變更任何檔案。代理程式的工作成果會保留在其資料夾或 worktree 中。

如果代理程式上一次啟動失敗，LeapMux 就不會啟動該代理程式。代理程式的分頁會顯示錯誤。請參閱[重新啟動、繼續與分叉](/docs/agents/restart-and-fork/)。

## 使用系統匣圖示讓代理程式持續執行 {#keep-agents-running-with-the-tray-icon}

如果您在 LeapMux Desktop 中工作，並想關閉其視窗，請使用此方式。

1. 開啟 **Preferences → Desktop**。
2. 在 macOS 上啟用 **Menu bar icon**，或在 Windows 與 Linux 上啟用 **Tray icon**。
3. 確認 **When you close the window** 已設定為 **Hide to the menu bar** 或 **Hide to the tray**。這是預設值。
4. 關閉視窗。LeapMux 圖示會留在選單列或系統匣中，代理程式也會繼續執行。

若要再次開啟視窗，請開啟該圖示的選單，然後選取 **Show LeapMux**。在 Windows 上，按一下圖示也會開啟視窗。同一選單中的 **Quit LeapMux** 會停止您的代理程式。

若要在您登入電腦時啟動 LeapMux，請一併啟用 **Start at login**。

在 Linux 上，系統匣圖示需要 `libayatana-appindicator3` 程式庫。如果沒有此程式庫，關閉視窗仍會結束 LeapMux。

## 使用 `leapmux up` 讓代理程式持續執行 {#keep-agents-running-with-leapmux-up}

如果代理程式必須在應用程式未開啟時執行（例如您在網頁瀏覽器、手機或命令列中工作時），請使用此方式。`leapmux up` 會將 LeapMux 作為作業系統的背景服務執行。此方式需要 `leapmux` 命令。請參閱[安裝 LeapMux](/docs/getting-started/installation/)。

1. 結束 LeapMux Desktop。Solo 模式的應用程式與服務使用相同的資料，因此同一時間只能執行其中之一。如果應用程式已開啟，`leapmux up` 會失敗，並顯示「the data directory is in use by another instance」。
2. 啟動服務：

   ```bash
   leapmux up
   ```

3. 選擇 LeapMux 的啟動時機：
   - `1` 會在您登入時啟動 LeapMux。當您登出電腦時，LeapMux 就會停止。
   - `2` 會隨電腦一起啟動 LeapMux。沒有人登入時，LeapMux 也會繼續執行。在 macOS 與 Linux 上，LeapMux 會要求輸入您的 `sudo` 密碼。在沒有圖形桌面的 Linux 機器上，只能使用此選項。
4. 輸入 `y` 以套用設定。在 Windows 上，LeapMux 還會要求輸入您的 Windows 帳號密碼。
5. 在網頁瀏覽器中開啟 `http://127.0.0.1:4327`。第一次開啟時，請為 `solo` 帳號設定密碼。您會看到與應用程式中相同的工作空間。

若要搭配此服務使用 LeapMux Desktop，請開啟應用程式。應用程式可能會先顯示錯誤，因為應用程式會嘗試自行啟動 LeapMux。在啟動畫面上選取 **Distributed**，輸入 `http://127.0.0.1:4327`，然後按一下 **Connect**。接著按一下 **Sign In with Your Browser**，並以 `solo` 登入。現在您可以隨時結束應用程式，代理程式都會繼續執行。

若要恢復為只使用應用程式，請執行下列命令。接著開啟應用程式，並在啟動畫面上選取 **Solo**。

```bash
leapmux down
leapmux daemon solo disable
```

服務在當機後不會自動重新啟動。如需狀態、記錄檔與啟動方式的詳細說明，請參閱[以服務方式執行](/docs/self-hosting/services/)。

## 電腦進入睡眠時 {#when-the-computer-sleeps}

電腦進入睡眠時，代理程式與命令會暫停，並在電腦喚醒後繼續。由於與模型的連線在睡眠期間中斷，回合可能會以錯誤結束。在此情況下，請再次傳送訊息。

在下列情況下，LeapMux 會讓電腦保持喚醒：

- **代理程式正在工作：**\ 在回合期間，以及代理程式的子代理程式或背景命令執行期間。長時間執行但沒有輸出任何內容的建置也適用。
- **終端機處於作用中狀態：**\ 終端機中的程式輸出內容時，或您輸入內容時。
- **有人使用電腦的桌面：**\ 桌面顯示在觀看者螢幕上的[電腦分頁](/docs/workspace/computer/)中時、您錄製桌面時，或代理程式在桌面上執行操作時。

上述工作的最後一項結束約 1 分鐘後，電腦就可以再次進入睡眠。

{{< callout type="info" >}}
LeapMux 不設時間限制。不會自行結束的背景命令（例如開發伺服器）會讓電腦保持喚醒，直到該命令停止為止。停滯的回合也是如此。如果筆記型電腦使用電池供電，請先停止這些命令與回合，再離開電腦。
{{< /callout >}}

在下列情況下，電腦仍可能進入睡眠：

- 您闔上筆記型電腦的螢幕，或自行讓電腦進入睡眠。
- 代理程式正在等待您的回應。當一個子代理程式等待時，電腦也可能在其他子代理程式的訊息之間進入睡眠。
- 已排程的訊息或自動重試正在等待執行時間。
- 只有[側邊聊天](/docs/agents/side-chats/)正在回答問題。
- 終端機中的命令有 1 分鐘沒有輸出任何內容。
- 電腦執行的是沒有 systemd 的 Linux，或使用 GNOME 桌面。GNOME 會自行決定是否睡眠。
- Windows 筆記型電腦使用電池供電。許多筆記型電腦會在電源設定中的時間過後不久進入睡眠，即使代理程式正在工作也一樣。

如果工作在上述情況下必須繼續，請變更電腦的電源設定，或在保持喚醒的機器上執行代理程式。

## 另一台機器上的代理程式 {#agents-on-another-machine}

另一台機器上的代理程式不依賴您的電腦。

| 機器的連線方式 | 您的電腦睡眠或 LeapMux 結束時 |
| --- | --- |
| [透過 SSH](/docs/machines/ssh-hosts/) | 其代理程式會繼續執行。您的電腦重新連線後，您就可以再次存取這些代理程式。 |
| [自行連線至 Hub](/docs/machines/outbound-worker/) | 其代理程式會繼續執行。如果 Hub 位於伺服器上，您仍可從其他任何裝置存取這些代理程式。 |

## 相關頁面 {#related}

- [使用手機或其他電腦](/docs/machines/phone-and-other-devices/)：在代理程式執行時查看其狀況。
- [訊息排隊、排程傳送與引導代理程式](/docs/agents/input-queue/)：等待中的訊息會如何處理。
- [疑難排解](/docs/troubleshooting/)：代理程式或分頁沒有恢復時的處理方式。
