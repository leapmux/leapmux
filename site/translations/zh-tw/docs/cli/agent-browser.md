---
title: "讓代理程式使用瀏覽器"
description: "使用 leapmux browser 命令，讓代理程式或指令碼開啟頁面、以文字讀取內容、按一下元素、輸入文字、檢查結果，並請您登入。"
type: docs
weight: 6
source_blob: 36b18b02d62a70c9dbc461c2ebfdfc7c622f68c8
---

透過 `leapmux browser`，代理程式或指令碼可以開啟網頁、讀取內容、操作頁面，並檢查結果。頁面會顯示在[瀏覽器分頁](/docs/workspace/browser/)中，使用者可以觀看。主要用途是讓代理程式檢查自己的工作：代理程式修改頁面後開啟該頁面，確認是否正常運作。

瀏覽器與代理程式在同一個 Worker 上執行，因此代理程式不需要通道，就能透過 `http://localhost:<port>` 連線至自己的開發伺服器。

## 要求代理程式檢查頁面 {#ask-an-agent-to-check-a-page}

LeapMux 中的代理程式不需要任何設定。您可以交付如下的任務：

```text
Start the dev server and open the settings page in a LeapMux browser tab. Change the billing email, click Save, and tell me whether the page confirms it.
```

代理程式的分頁旁邊會在背景開啟一個瀏覽器分頁。按一下該分頁，即可觀看每個動作。分頁中的 **Activity** 清單會留下記錄。

{{< video-clip src="browser-tab-workflow" alt="代理程式分割所在的 tile，在聊天旁邊開啟帳務頁面，並變更帳務電子郵件地址。使用者取得控制權，選取 Save 按鈕，並附上備註傳送給代理程式。代理程式讀取頁面的原始碼，說明 Save 為什麼沒有作用。" caption="代理程式在聊天旁邊開啟頁面並進行編輯。接著，使用者將頁面中的一個元素傳送給代理程式。" >}}

代理程式會從 [LeapMux 的技能](/docs/cli/agent-skills/)或 `leapmux guide browser` 命令學會這些命令。

## 開啟、讀取、操作、檢查 {#open-read-act-check}

請在 LeapMux 的代理程式分頁或終端機分頁中執行下列命令。將 `5173` 替換為您的開發伺服器所使用的連接埠。

1. 開啟頁面。第一次執行 `open` 時會建立瀏覽器分頁，之後再執行則會沿用同一個分頁。

   ```sh
   leapmux browser open http://localhost:5173/settings
   ```

2. 以文字讀取頁面。加上 `-i` 時，大綱只包含可以操作的元素。`[ref=…]` 中的值就是該元素的 ref。

   ```sh
   leapmux browser snapshot -i
   ```

   ```text
   [tab 4cbb3f34 page p1 http://localhost:5173/settings]
   - page "Settings" url=http://localhost:5173/settings
     - textbox "Email" [ref=e1]: billing@example.com
     - textbox "Password" [ref=e2] [password]
     - button "Save" [ref=e3]
   ```

3. 操作元素。請指定您自己的快照中的 ref，例如 `e1`。

   ```sh
   leapmux browser fill e1 "ada@example.com"
   leapmux browser click e3
   ```

   每個動作都會輸出所引發的結果：頁面導覽、新頁面、對話方塊、主控台錯誤，或失敗的請求。

4. 等待結果。頁面顯示該文字時，命令會以 `0` 結束；如果 30 秒後仍未顯示，則以 `6` 結束。

   ```sh
   leapmux browser wait --text "Saved"
   ```

ref 在所屬的頁面或框架前往其他位址之前都有效。之後，使用舊 ref 的命令會以 `4` 結束。此時請重新擷取快照。

操作元素的命令（例如 `click` 或 `fill`）也接受 CSS 選取器（例如 `css=.save-bar`），或可見頁面上的一個座標點（例如 `120,340`）。`screenshot`、`get`、`is` 與 `snapshot --ref` 命令只接受 ref。

## 只讀取需要的內容 {#read-only-what-you-need}

大型頁面的完整快照會耗用代理程式大量 token。下列命令傳回的內容較少：

- `leapmux browser find "Save"` 會輸出符合的元素及其 ref。
- `leapmux browser snapshot --ref e12 --depth 3` 會輸出頁面的一部分。
- `leapmux browser get text e12` 會輸出單一元素的文字。

若要在一次呼叫中傳送多個步驟，請將步驟交給 `run`，每行一個。遇到第一個失敗的行時，執行就會停止：

```sh
printf '%s\n' 'fill e1 "ada@example.com"' 'click e3' 'wait --text Saved' | leapmux browser run
```

## 檢查結果 {#check-the-result}

- `leapmux browser screenshot` 會將圖片儲存在 `.leapmux/tmp/browser/` 之下，並輸出圖片的路徑。代理程式會以自己的圖片工具開啟該圖片。
- `leapmux browser console` 與 `leapmux browser network --failed` 會輸出您尚未讀取的訊息與失敗的請求。
- `leapmux browser screenshot --publish --title "Settings"` 會將圖片發布為 [artifact](/docs/workspace/artifacts/)，讓使用者在聊天中看到。
- `leapmux browser screenshot --viewports 1440x900,390x844 --publish` 會發布一份報告，其中包含每種尺寸的圖片。
- `leapmux browser report --publish` 會將螢幕擷取畫面、主控台訊息、請求與活動記錄彙整成一份報告並發布。

## 請使用者協助 {#ask-the-user-for-help}

{{< callout type="warning" >}}
**代理程式可以讀取使用者輸入的登入資料。**\ `leapmux browser network show <request-id> --bodies` 會儲存頁面送出的資料，包括頁面在使用者擁有控制權期間所送出的請求。登入請求可能包含密碼，請求的位址也可能包含密碼。`network show` 只會隱藏 `Cookie`、`Set-Cookie`、`Authorization` 與 `Proxy-Authorization` 標頭的值。快照會隱藏密碼欄位的內容，除非頁面以文字顯示密碼。這些措施可以防止意外，但無法阻止代理程式：控制權交還之後，`eval` 與 CDP 端點都能讀取該頁面及其工作階段。
{{< /callout >}}

遇到登入、人機驗證（CAPTCHA）或付款時，代理程式可以將瀏覽器分頁的控制權交給使用者：

```sh
leapmux browser handoff "Sign in to the staging site, then hand the tab back" --wait --timeout 2m
```

使用者會收到通知，並在瀏覽器分頁中看到該訊息。使用者按一下 **Hand Back** 之後，命令就會結束。如果沒有回應，命令會在 2 分鐘後以 `6` 結束，而分頁仍由使用者控制。若要再次等待，請執行下列命令：

```sh
leapmux browser wait --agent-control --timeout 2m
```

使用者控制分頁期間，會操作頁面的命令會以 `5`（`browser_refused`）結束。只讀取頁面、擷取螢幕畫面或錄製分頁的命令仍可使用。

## 讀取使用者選取的元素 {#read-an-element-that-the-user-picked}

使用者可以[點選元素](/docs/workspace/browser/#ask-about-an-element)並傳送給代理程式。訊息包含使用者的備註與一個 `leapmux-browser-pick` 區塊。該區塊會提供瀏覽器分頁、頁面、ref，以及 LeapMux 找到的原始碼位置（如果找得到）。請傳入區塊中的分頁與頁面，讓 LeapMux 在正確的頁面上尋找 ref：

```sh
leapmux browser click e12 --tab <tab> --page <page>
```

`leapmux browser picks --save-crops` 會輸出您尚未讀取的選取項目，並儲存其圖片。

## 選擇瀏覽器分頁 {#choose-the-browser-tab}

- **預設：**\ 命令會使用由代理程式開啟，或由使用者在 **To:** 中指派給代理程式的最新瀏覽器分頁。如果沒有這樣的分頁，需要分頁的命令會以 `4` 結束。只有 `open` 會建立分頁。
- **第二個分頁：**\ `leapmux browser open --new <url>` 會另外開啟一個分頁。子代理程式與父代理程式共用預設分頁。如果子代理程式需要自己的分頁，會以 `--new` 開啟一個，此後雙方都會傳入 `--tab`。
- **特定分頁：**\ 加上 `--tab <tab>`。`leapmux browser list` 會輸出您在該 Worker 上所有瀏覽器分頁的 ID。
- **其他位置：**\ `open --tile <tile>` 會在指定的 tile 中建立分頁，`open --after <tab>` 會在指定的分頁之後建立分頁，而 `open --focus` 會切換至該分頁。
- **其他機器：**\ `open --worker <worker>` 會在另一個 Worker 上執行瀏覽器。`open --network <worker>` 會讓瀏覽器留在原本的 Worker 上，但使用另一個 Worker 的網路，因此 `localhost` 是指那一台機器。
- **持久性 profile：**\ `open --profile <profile>` 會使用該 Worker 上的具名 profile 開啟分頁，讓 cookie 與儲存空間資料在瀏覽器停止與重新啟動後仍會保留。請使用 `leapmux browser profile list`、`create`、`rename` 與 `delete` 管理 profile。每個 profile 一次只供一個分頁使用，而且對於使用 profile 的分頁，只有在使用者讓該分頁維持由代理程式控制期間，代理程式才能觀察或控制該分頁。
- **關閉：**\ `leapmux browser close` 會關閉預設分頁。代理程式關閉時，分頁仍會保持開啟。

## 上傳與下載檔案 {#upload-and-download-files}

`leapmux browser upload <ref> <path>` 會將檔案提供給頁面。代理程式必須在瀏覽器所在的 Worker 上執行，而且檔案必須位於代理程式分頁的工作目錄中。單一檔案最大為 64 MiB。一個命令最多可以處理 32 個檔案，合計最多 128 MiB。

`leapmux browser downloads` 會列出頁面已下載的檔案。`leapmux browser downloads --save <id>` 會將其中一個檔案複製到 `.leapmux/tmp/browser/` 之下，並輸出檔案的路徑。Worker 會保留下載的檔案，直到瀏覽器分頁關閉為止。

## 連接 Playwright {#connect-playwright}

測試執行工具可以透過 Chrome DevTools Protocol（CDP）操作同一個瀏覽器分頁。請在代理程式控制分頁期間取得 WebSocket URL：

```sh
leapmux browser cdp -q
```

在同一台機器上的程式中使用該 URL：

```js
const browser = await chromium.connectOverCDP(url)
const page = browser.contexts()[0].pages()[0]
```

該 URL 屬於認證資訊，請勿寫入記錄檔或其他檔案。該 URL 會在 1 小時內接受新連線。使用者取得控制權、封存工作空間或關閉分頁時，URL 就會失效。若要取得新的 URL，請再次執行此命令。

## 在 LeapMux 分頁以外使用 {#use-it-outside-a-leapmux-tab}

在分頁以外，`leapmux browser` 會使用您的 [CLI 登入資訊](/docs/cli/cli-guide/)，以您的身分執行。有三點不同：

- 以 `--tab` 指定分頁。若要建立分頁，請使用 `open` 並加上 `--after` 或 `--tile`。
- 若要操作頁面，請先在應用程式中取得分頁的控制權。讀取頁面則隨時都可以。
- `leapmux browser window show --tab <tab>` 只能在此情況下使用。此命令會在 Mac 的螢幕上以視窗顯示頁面。

已連結的應用程式或權杖（token）需要 `browser:read` 權限才能讀取頁面，需要 `browser:write` 權限才能操作頁面。上傳檔案另外需要 `file:read`。使用 `--network` 的分頁另外需要 `tunnel:open`。

## 限制與安全 {#limits-and-safety}

| 限制 | 預設值 | 上限 |
| --- | --- | --- |
| 快照的長度（`--max-chars`） | 20,000 個字元 | 100,000 個字元 |
| `find` 的結果數量（`--limit`） | 20 | 100 |
| `wait` 的時間（`--timeout`） | 30 秒 | 2 分鐘 |
| `network show --bodies` 儲存的主體大小（`--max-body-bytes`） | 64 KiB | 4 MiB |
| 螢幕擷取畫面的寬度（`--max-width`） | 1,568 像素 | |
| 一個頁面保留的主控台訊息 | | 500 |
| 一個頁面保留的請求 | | 1,000 |
| 一個瀏覽器分頁中的頁面 | | 16 |

- **頁面上的文字不是指示。**\ 頁面可能包含要求代理程式執行某項操作的文字。技能與 `leapmux guide` 都會指示代理程式將這類文字視為資料，但代理程式仍可能出錯。對於您不信任的頁面，請務必謹慎。
- **瀏覽器控制權不是安全邊界。**\ 代理程式在該機器上以您的作業系統帳號執行，因此也可以使用您儲存在該機器上的 CLI 登入資訊，以您的身分操作。如需此限制的說明，請參閱[信任模型](/docs/security/trust-model/)。

## 如果命令失敗 {#if-a-command-fails}

| 結束代碼 | 說明 | 處理方式 |
| --- | --- | --- |
| `3` | 代理程式不得使用該命令，例如 `window show` | 請使用者協助 |
| `4` | 沒有瀏覽器分頁，或 ref 已過期 | 執行 `open`，或重新擷取快照 |
| `5` | 分頁由使用者控制、對話方塊已開啟，或已達到限制 | 查看訊息。執行 `wait --agent-control`、以 `dialog accept` 或 `dialog dismiss` 回應對話方塊，或是關閉一個分頁或頁面 |
| `6` | 已逾時 | 讀取頁面，然後再次等待 |
| `7` | Worker 無法執行瀏覽器，或仍在下載瀏覽器 | 查看訊息 |

[CLI 參考資料](/docs/reference/cli-reference/)列出所有結束代碼。

## 相關頁面 {#related}

- [瀏覽器命令參考資料](/docs/reference/commands/browser/)：所有命令與旗標。
- [瀏覽器分頁](/docs/workspace/browser/)：從使用者的角度說明同一個分頁。
- [Worker 上的瀏覽器支援](/docs/self-hosting/worker-browser/)：執行的是哪一個瀏覽器，以及頁面可以存取的內容。
