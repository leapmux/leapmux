---
title: "瀏覽器分頁"
description: "在代理程式旁邊開啟實際運作的網頁，自行使用或觀看代理程式操作，針對頁面上的元素提問，並在代理程式需要時登入。"
type: docs
weight: 10
source_blob: 3309393a318b16b62bbccb1747304fd614d5d952
---

**瀏覽器分頁**會在代理程式旁邊顯示實際運作的網頁。您與代理程式共用該頁面：一方控制，另一方觀看。瀏覽器在代理程式所在的機器上執行，因此 `localhost` 就是該機器。代理程式的開發伺服器不需要通道即可開啟，在遠端機器上也一樣。

本頁適用於在螢幕前操作的使用者。代理程式則使用命令，相關說明請參閱[讓代理程式使用瀏覽器](/docs/cli/agent-browser/)。若要選擇或限制機器的瀏覽器，請參閱 [Worker 上的瀏覽器支援](/docs/self-hosting/worker-browser/)。

## 開啟頁面 {#open-a-page}

1. 找到您要查看其頁面的代理程式，並選取該代理程式的分頁。新的瀏覽器分頁會使用相同的機器與相同的資料夾。
2. 按一下[分頁列](/docs/workspace/open-a-tab/)中的 **New Browser**（地球圖示），或按 `⇧⌘B` / `Ctrl+Shift+B`。
3. 在 **URL** 中輸入位址，例如 `localhost:5173`。
4. 按一下 **Open**。

頁面會出現在分頁中。頁面上方的列會顯示 **You control this browser. Agents wait.**（您控制此瀏覽器，代理程式會等待）。

機器上的第一個瀏覽器分頁需要較長的時間，因為 LeapMux 會下載約 200 MB 的瀏覽器。LeapMux 絕不會使用您自己的 Chrome，因此瀏覽器分頁沒有您的擴充功能或登入狀態。

如果您不知道連接埠，請將 **URL** 留空。空白頁面會列出在該機器上執行的開發伺服器，以及執行各個伺服器的代理程式或終端機。按一下伺服器即可開啟。

位址可以是連接埠、主機或完整的 URL。如果沒有 `http://` 或 `https://`，LeapMux 會對連接埠、`localhost`、私人 IP 位址，以及不含點的名稱（例如 `devbox`）使用 `http://`，對其他所有主機則使用 `https://`。瀏覽器分頁只能開啟 `http://` 與 `https://` 位址，以及空白頁面 `about:blank`，因此無法使用 `file://` 開啟檔案。

## 使用頁面 {#use-the-page}

當您控制分頁時，頁面會接收您的滑鼠與鍵盤操作，複製與貼上則使用您自己的剪貼簿。

- **多個頁面：**\ 一個瀏覽器分頁最多可以包含 16 個頁面。開啟新視窗的連結會新增一個頁面。您可以在 **Pages** 選單中切換頁面，該選單會顯示目前的頁面，例如 `p1`。
- **返回與前進：**\ 當瀏覽器分頁取得焦點時，**Go Back** 與 **Go Forward** 會先在該網頁自身的歷程記錄中移動，接著再繼續進入您的 [LeapMux 導覽歷程記錄](/docs/workspace/tabs/#navigate-back-and-forward)。
- **測試手機版面配置：**\ 開啟 **Viewport Size**，然後選擇 **390 × 844**。選擇 **Fit to Pane**，頁面就會重新隨 tile 的大小調整。
- **同時使用兩個帳號：**\ 每個臨時瀏覽器分頁都有自己的 Cookie。請在每個分頁中以不同的帳號登入，或使用下方說明的持久性 profile。
- **檔案：**\ 當頁面要求檔案時，選擇 **From this device** 或 **From Artifacts** 中的檔案。一次最多可以提供 8 個檔案，合計最多 15 MiB。
- **在手機上：**\ 點按文字欄位即可輸入。如果鍵盤沒有開啟，請點按 **Show Keyboard**。頁面不支援兩指縮放。**Select Element**、**Activity** 與 **Record** 位於 **More**（`⋯`）選單中。

## 取得與交還控制權 {#take-control-and-hand-it-back}

頁面上方的列會顯示由誰控制分頁。

| 列中顯示的文字 | 您可以執行的操作 |
| --- | --- |
| **Agents control this browser** | 觀看。頁面會忽略您的滑鼠與鍵盤操作。 |
| **You control this browser. Agents wait.** | 使用頁面。代理程式無法點擊、輸入文字或開啟位址。 |

{{< screenshot src="browser-tab-agent-control" alt="顯示帳務應用程式設定頁面的瀏覽器分頁。工具列已停用，頁面上方的列顯示「Agents control this browser」，旁邊是用來取得控制權的按鈕。" caption="代理程式控制此分頁。在您取得控制權之前，您只能觀看。" >}}

代理程式開啟的分頁，一開始由代理程式控制。您開啟的分頁，一開始由您控制。

- **Take Control** 會立即生效。代理程式當時執行的動作會遭到取消，且代理程式會收到錯誤。
- **Hand Back** 可讓代理程式繼續。
- **To:** 用來選取代理程式。所選代理程式的命令預設會使用此分頁，該代理程式也會收到您選取的元素。

當您控制頁面時，代理程式仍然可以讀取頁面、擷取螢幕畫面，以及錄製分頁。

## 針對元素提問 {#ask-about-an-element}

您可以直接點選頁面的某個部分，而不必用文字描述。如需完整的範例，請參閱[點選頁面元素並修正](/docs/guides/fix-a-page-element/)。

1. 按一下工具列中的 **Select Element**（十字準星圖示），或按 `⇧⌘E` / `Ctrl+Shift+E`。如果分頁由代理程式控制，LeapMux 會為您取得控制權，並在您選取元素後交還。
2. 按一下頁面上的元素。在觸控螢幕上，先點按元素，再點按 **Use This Element**。按 `Esc` 即可取消。
3. 在 **Element** 方塊中輸入問題或要求，並在 **To:** 中選擇代理程式。
4. 按一下 **Send**。代理程式的分頁會開啟。當代理程式正在工作時，**Send** 會由另外兩個按鈕取代：**Queue** 會在目前的回合結束後傳送元素，**Steer** 則會將元素加入目前的回合。
5. 如果分頁由您控制，請在代理程式需要頁面時按一下 **Hand Back**。

{{< screenshot src="browser-pick-popover" alt="已選取的 Save 按鈕上方的 Element 方塊，顯示按鈕的角色與名稱、原始檔與行號、按鈕的圖片、備註、To 選單與 Send 按鈕。" caption="方塊會顯示元素、原始碼位置與圖片。代理程式會收到這些內容與您的備註。" >}}

代理程式也會收到頁面的位址、元素的樣式與 HTML，以及最近的錯誤。只有在代理程式接受圖片時，才會收到圖片。

若要詢問該元素的相關問題，而不傳送訊息給代理程式，請按一下方塊頂端的 **Ask in Side Chat…**。方塊會關閉，您的備註則會成為問題。[側邊聊天](/docs/agents/side-chats/)不會收到圖片。

若要顯示原始碼位置，頁面必須是開發組建，且部分框架需要外掛程式。請參閱[何時會顯示原始碼位置](/docs/guides/fix-a-page-element/#when-the-source-line-appears)。

## 為代理程式登入 {#sign-in-for-an-agent}

代理程式可以要求您執行其無法完成的步驟，例如登入或人機驗證（CAPTCHA）。

{{< callout type="warning" >}}
**代理程式可以讀取您送出的密碼。**\ LeapMux 只會在部分位置隱藏密碼，例如密碼欄位中的文字。LeapMux 不會隱藏請求送出的資料，而您的登入請求通常包含密碼。代理程式可以讀取該密碼，在您控制分頁時也一樣。您交還分頁後，代理程式會以您的身分使用網站，並可以讀取您在該網站的登入工作階段（session）。請只使用您放心交給該代理程式使用的帳號登入，例如測試帳號。
{{< /callout >}}

1. LeapMux 會通知您，代理程式要求您接手瀏覽器分頁。開啟該分頁。頁面上方的列會顯示代理程式的要求。
2. 在頁面上登入。
3. 按一下 **Hand Back**。

## 觀看、錄製與儲存 {#watch-record-and-save}

- **Activity** 會列出代理程式在此分頁中執行的操作，但不會列出您自己的操作。
- **Record** 會錄製分頁，直到您再次按一下為止。如果您在錄製期間調整頁面大小，錄影會維持第一個畫面的大小，並顯示黑邊。開啟 **Activity** 即可播放錄影。同一台機器的錄影共用 500 MB 的空間。空間用盡時，LeapMux 會刪除舊的錄影，並從代理程式的錄影開始刪除。
- **Downloads** 會在頁面下載檔案後出現。選擇檔案，即可將其儲存到您的裝置。
- **More**（`⋯`）可將頁面儲存為 [artifact](/docs/workspace/artifacts/)：螢幕擷取畫面、包含 3 種尺寸螢幕擷取畫面的報告，或診斷報告。診斷報告包含螢幕擷取畫面、主控台錯誤、請求與活動記錄。

關閉瀏覽器分頁時，LeapMux 會刪除該分頁的錄影與下載的檔案。artifact 則會保留。

### 在獨立視窗中觀看 {#watch-in-a-separate-window}

如果瀏覽器在您自己的 Mac 上執行，按一下工具列中的 **Open in Window**，即可在獨立的視窗中查看頁面。當代理程式控制分頁時，該視窗會忽略您的輸入。若要隱藏視窗，請按一下 **Hide Window**。請勿關閉視窗本身，否則頁面會重新載入。Linux 與 Windows 沒有此視窗。

## 在您自己的瀏覽器中開啟頁面 {#open-the-page-in-your-own-browser}

在 LeapMux Desktop 中，選擇 **More**（`⋯`）→ **Open in System Browser**。網頁應用程式沒有此項目。

若為遠端機器的 `localhost` 頁面，LeapMux Desktop 會先開啟[通道](/docs/machines/tunnels/)。通道會保持開啟，直到您將其刪除為止。如果頁面的連接埠在您的電腦上已被使用，通道會使用其他連接埠，LeapMux 也會告訴您是哪一個連接埠。此時，只接受原本連接埠的登入可能會失敗。

## 使用另一台機器的網路 {#use-the-network-of-another-machine}

頁面通常會使用瀏覽器所在機器的網路。您可以在啟動器中分別指定這兩者：

- **Run the browser on** 是執行瀏覽器的機器。
- **Reach the network of** 是提供網路給頁面使用的機器。`localhost` 就是該機器。

例如，如果建置伺服器無法執行瀏覽器，您可以在筆記型電腦上執行瀏覽器，並使用該建置伺服器的網路。若要在之後變更網路，請開啟新的分頁。

## 使用 profile 保留登入狀態 {#keep-sign-ins-with-a-profile}

瀏覽器分頁預設會以空白的 profile 啟動，並在瀏覽器停止時清除登入狀態。若要在閒置停止與機器重新啟動後保留 Cookie 與本機儲存空間，請選擇**持久性 profile**：

1. 按一下 **New Browser**（`⇧⌘B` / `Ctrl+Shift+B`）開啟瀏覽器啟動器。
2. 在 **Browser profile** 下方選擇現有的 profile，或按一下 **Manage Profiles…**\ 在該 Worker 上建立、重新命名或刪除 profile。
3. 按一下 **Open**。

{{< screenshot src="browser-profiles" alt="Manage Browser Profiles 對話方塊，顯示持久性 profile、閒置狀態以及 Rename 與 Delete 按鈕" caption="在該 Worker 上建立、重新命名或刪除持久性瀏覽器 profile。" >}}

- **一次僅供一個分頁使用：**\ 每個 profile 在所屬的 Worker 上，同一時間只能屬於一個瀏覽器分頁。只有在沒有其他分頁使用該 profile 時，才可開啟。
- **儲存在 Worker 上：**\ LeapMux 會將 profile 目錄保留在擁有該 profile 的 Worker 上。停止瀏覽器或重新啟動 Worker 都不會移除該 profile。
- **刪除即可清除：**\ 在 **Manage Profiles…**\ 中按一下 **Delete**（或執行 `leapmux browser profile delete`），即可移除該 profile 及其已儲存的瀏覽器資料。當有分頁正在使用某個 profile 時，無法刪除該 profile。
- **瀏覽器工具列：**\ 使用持久性 profile 的分頁會在瀏覽器工具列的網址列旁顯示 profile 名稱。

## 瀏覽器停止的時機 {#when-the-browser-stops}

當您使用其他分頁、其他工作空間或其他裝置時，頁面會繼續執行。在下列情況下，頁面會停止：

- **該機器上連續 15 分鐘沒有任何使用中的瀏覽器分頁。**\ 分頁在下列期間視為使用中：顯示在螢幕上、正在錄製、其獨立視窗開啟，以及代理程式在其中執行命令。
- **您封存了工作空間。**
- **該機器上的 LeapMux 重新啟動。**

當您再次開啟分頁，或按一下分頁中的 **Start Again** 時，LeapMux 會載入目前頁面的最後一個位址。若是臨時分頁，其他頁面、登入狀態與未儲存的文字都會遺失。若是使用持久性 profile 的分頁，瀏覽器重新啟動時會恢復該分頁的 Cookie 與本機儲存空間。

## 如果發生問題 {#if-something-goes-wrong}

- **「This Worker cannot run a browser」（此 Worker 無法執行瀏覽器）：**\ 分頁會顯示原因。如果一個命令就能解決問題，分頁也會顯示該命令。按一下 **Run in Terminal** 即可在該 Worker 上執行命令，或按一下 **Copy** 後自行執行。終端機會在分頁旁的浮動視窗中開啟，命令完成後，分頁會自動重新檢查。在手機上，終端機則會在同一個 tile 中開啟，並於您返回分頁時重新檢查。請參閱 [Worker 上的瀏覽器支援](/docs/self-hosting/worker-browser/)。
- **頁面的畫面不再更新：**\ 選擇 **More**（`⋯`）→ **Reload Session**，將分頁重新連線至瀏覽器。
- **頁面當機：**\ LeapMux 會再次開啟頁面。如果頁面在載入前再次當機，請使用 **Pages** → **New Page** 開啟新頁面。
- **「at most 16 browser tabs run at once on this Worker」（此 Worker 最多同時執行 16 個瀏覽器分頁）：**\ 關閉不需要的瀏覽器分頁。瀏覽器已停止的分頁也會計算在內，直到您將其關閉為止。
- **位址欄位與按鈕已停用：**\ 分頁由代理程式控制。按一下 **Take Control**。如果工作空間已封存，請先取消封存該工作空間。

## 相關頁面 {#related}

- [讓代理程式使用瀏覽器](/docs/cli/agent-browser/)：相關命令，以及代理程式可以讀取的內容。
- [點選頁面元素並修正](/docs/guides/fix-a-page-element/)：一個從頭到尾的範例。
- [Artifact](/docs/workspace/artifacts/)：保留、比較與引用螢幕擷取畫面。
