---
title: "Artifact"
description: "保留代理程式製作的計畫、示意圖、報告、表格或圖片。您可以比較各個版本、在給代理程式的訊息中引用部分內容、匯出，或發布自己的檔案。"
type: docs
weight: 11
source_blob: 97e1859a71171a0f32a0156176b223b57de36883
---

**artifact** 是您保留的成果，例如計畫、示意圖、表格、報告或螢幕擷取畫面。artifact 會在專屬的分頁中開啟，並保留每個版本。即使聊天已經很長，或磁碟上的檔案已經變更，您仍然可以再次找到 artifact。

## 從代理程式取得 artifact {#get-an-artifact-from-an-agent}

1. 要求代理程式產生您想保留的成果，例如：

   ```text
   Write a plan for the retry change and publish it as an artifact.
   ```

2. 聊天中會出現顯示標題的卡片。按一下 **Open in Tab**。若為 HTML 頁面，則按一下 **Preview**。
3. 閱讀內容，並要求代理程式進行變更。
4. 代理程式會發布新版本。分頁的標題列中會出現 **View Version 2** 之類的按鈕。按一下該按鈕，即可查看新版本。

{{< screenshot src="interactive-artifacts" alt="artifact 分頁中的 Mermaid 示意圖。標題列包含版本選單、Preview 與 Source，以及用來複製、下載與展開示意圖的按鈕。縮放控制項位於示意圖上方。" caption="artifact 分頁。標題旁的版本選單會列出每個版本。" >}}

代理程式會從 [LeapMux 的技能](/docs/cli/agent-skills/)學會如何發布。

### 保留聊天中的內容 {#keep-something-from-the-chat}

代理程式也可以直接在回覆中繪製內容。LeapMux 會顯示 Mermaid 示意圖、表格、CSV 與 TSV 資料，以及包含多張投影片的輪播。這項功能不需要任何技能。例如：

```text
Draw a Mermaid flowchart of a CI job, from the queue to the runner to its report.
```

按一下繪製內容上的 **Turn into Artifact**，即可將其保留。如果之後的回覆包含更好的版本，請按一下該版本上的 **Add as Version…**，並選擇所屬的 artifact。

### 保留檔案或網頁 {#keep-a-file-or-a-web-page}

- **檔案：**\ 從 **Files** 區段開啟檔案，然後按一下 **Save as Artifact**。選擇 **Save as New Artifact**，或選擇 **Add as Version…** 將檔案新增至現有的 artifact。如果您先前儲存過同一個檔案，選單也會直接提供下一個版本。在差異中，請先按一下 **Working** 或 **HEAD**。
- **網頁：**\ 在[瀏覽器分頁](/docs/workspace/browser/)的 **More**（`⋯`）選單中，選擇其中一項儲存動作。下載的檔案、錄影中的畫面，以及您選取的元素也都有儲存按鈕。

## 閱讀與比較 {#read-and-compare}

| 類型 | 可以在分頁中執行的操作 |
| --- | --- |
| Markdown、表格、輪播與圖表 | 閱讀內容，或查看其 **Source** |
| Mermaid 示意圖 | 縮放、移動與展開示意圖，或查看其 **Source** |
| CSV 與 TSV | 以表格形式閱讀。`0042` 之類的值會保留開頭的零。 |
| 圖片與 SVG | 縮放、移動，以及使用 **Compare** 比較兩個版本 |
| PDF | 翻頁與縮放 |
| HTML | 查看頁面，並執行其指令碼。請參閱 [HTML artifact](#html-artifacts)。 |
| 其他任何檔案 | 查看名稱與大小，並下載檔案 |

- **變更版本：**\ 開啟標題旁的選單，例如 **Version 1**。分頁會停留在該版本，直到您選擇其他版本為止。
- **比較兩張圖片：**\ 按一下 **Compare**，選擇另一個版本，然後選擇 **Swipe**、**Overlay** 或 **Split**。圖片或 SVG 有兩個版本時，此按鈕就會出現。
- **切換投影片：**\ 在輪播分頁或展開的檢視器中，按 `[` 可切換至上一張投影片，按 `]` 則可切換至下一張。
- **縮放圖片或示意圖：**\ 按住 `⌘` 或 `Ctrl` 並轉動滑鼠滾輪，或以兩指縮放。拖曳即可移動圖片或示意圖。
- **返回聊天：**\ 按一下 **Message**，即可查看發布該 artifact 的訊息。
- **跳至 Markdown 標題：**\ 在 **Preview** 中，包含兩個以上標題的長篇 Markdown artifact 會在右上方顯示一個浮動的 **Contents** 面板。按一下標題即可跳至該處，或使用 **Minimize Table of Contents** 與 **Show Table of Contents** 收合或展開面板。

動畫圖片一開始會顯示為靜態圖片。按一下 **Play** 即可播放。當您的系統要求減少動態效果時，此按鈕會停用。

## 針對部分內容提問 {#ask-about-a-part-of-it}

1. 選取部分文字。
2. 按一下小型工具列中的 **Quote**。
3. composer（聊天下方的訊息輸入框）現在會包含引用內容。在引用內容下方輸入問題，然後傳送訊息。

引用內容會註明文字的來源：

```markdown
At CI queue v2, row 12:

> A free runner claims the queued job.
```

來自網頁的引用內容也會告訴代理程式，這段文字是頁面中的資料，而不是您的指示。

若要提出不會進入代理程式聊天的問題，請在同一個工具列中按一下 **Ask in Side Chat…**。如需相關說明，請參閱[在側邊聊天中提問](/docs/agents/chat/#ask-in-a-side-chat)。

## 匯出與連結 {#export-and-link}

- **傳送給他人：**\ 按一下 **Export as HTML**。您會得到一個檔案，不需要網路連線，即可在任何網頁瀏覽器中開啟。PDF 檔案、HTML 檔案與其他檔案只有下載按鈕。
- **複製圖片：**\ 按一下標題列中的 **Copy Image**，就會以 PNG 格式複製圖片。若為動畫圖片，PNG 檔案只會包含一個影格。
- **取得 Mermaid 示意圖：**\ 在 **Preview** 中，按一下標題列中的 **Copy Source** 即可複製示意圖的原始碼，按一下 **Download SVG** 即可下載圖檔。若要儲存原始檔案，請展開 **More Artifact Actions**（`⋯`）選單，然後按一下 **Download Original**。
- **取得原始檔案：**\ 按一下 **Download Original**。若為 HTML 頁面，則按一下 **Download HTML Source**。
- **取得可放入文件的表格：**\ 在 CSV 或 TSV 表格上，按一下 **Copy as Markdown**。
- **連結至單一版本：**\ 按一下 **Copy Version Link**。該連結只有您自己的帳號才能開啟，因此無法用來分享。在 Solo 模式的 LeapMux Desktop 中，只有在 **Preferences → Administration → Network Access** 中新增位址後，此按鈕才會出現。

分頁較窄時，部分動作會移至 **More Artifact Actions**（`⋯`）選單中。

## 再次找到 artifact {#find-an-artifact-again}

右側邊欄的 **Artifacts** 區段會列出您在此工作空間中保留的內容。選擇 **All**，即可查看所有工作空間的 artifact。您可以搜尋，也可以依類型與機器篩選。

如果工作空間使用多個 [Worker](/docs/machines/workers/)，每個 artifact 標題前的圖示會標示存放該 artifact 的 Worker。將滑鼠指標移至圖示上，即可查看 Worker 的名稱。

按一下 **Expand to Tab**，即可開啟 **Artifacts Library**，其中的表格可以排序。在表格中選取多列，即可一次隱藏多個 artifact。

### 隱藏與刪除 {#hide-and-delete}

關閉 artifact 的分頁後，該 artifact 仍會留在清單中。**Hide** 會將其從清單中移除，訊息中的 **Undo** 則會將其恢復。若要在之後恢復，請在 Artifacts Library 中啟用 **Show hidden**，然後按一下 **Restore**。聊天中的連結仍然有效。

LeapMux 會刪除舊的 artifact 以釋放空間。LeapMux 絕不會刪除訊息或已開啟的分頁仍在使用的 artifact，因此只要訊息仍在，聊天中的 artifact 就會保留。其他 artifact 適用下列兩項規則：

- **由代理程式發布的 artifact：**\ 最後一個版本發布滿 7 天後，LeapMux 就可能會刪除該 artifact。
- **由您儲存或由終端機發布的 artifact：**\ 會一直保留，直到您將其隱藏為止。隱藏滿 7 天後，LeapMux 就可能會刪除該 artifact。

## Artifact 群組 {#artifact-groups}

**artifact 群組**用來存放相關的 artifact，例如一次測試執行的螢幕擷取畫面與報告。artifact 群組在聊天中會顯示為一張卡片，在 **Artifacts Library** 中顯示為單一列，開啟時則顯示為圖庫。其中的每個 artifact 都會保留各自的版本。請參閱 [Artifact 群組](/docs/workspace/artifact-groups/)。

## HTML artifact {#html-artifacts}

HTML artifact 開啟時，頁面不會執行指令碼。按一下 **Run Preview** 可執行其指令碼，按一下 **Stop Preview** 則可停止。指令碼會在隔離的環境中執行，無法存取網路、您的檔案或 LeapMux。

預覽支援部分 HTML、CSS 與 JavaScript。如果頁面需要更多功能，例如 canvas、WebGL 或外部檔案，則會顯示訊息，說明預覽的外觀為何不同，或為何無法執行指令碼。

在這兩種情況下，請按一下訊息中的 **Open in Offline Browser Tab**。頁面隨後會在真正的瀏覽器中執行，並以 **Offline preview** 徽章表示該分頁沒有網路連線。您也可以在該處[點選元素](/docs/workspace/browser/#ask-about-an-element)，並將其傳送給代理程式。

如需所有支援的 HTML、CSS 與指令碼函式的清單，請參閱技能參考資料[發布 artifact](/skills/leapmux-artifacts/references/artifact-authoring.md)。

## 使用命令發布 {#publish-from-a-command}

代理程式會在回合中使用這些命令，您也可以在終端機分頁中使用。這些命令無法在 Quake 終端機中使用。

1. 發布檔案。LeapMux 會根據檔案名稱判斷類型。若 Markdown 檔案以 `# ` 標題（heading）開頭，則以該標題作為 artifact 的標題。

   ```sh
   leapmux artifact publish plan.md --json
   ```

   命令的回應會包含 `artifactId`。代理程式的 artifact 會在聊天中顯示為卡片。來自終端機的 artifact 則會出現在 **Artifacts** 區段中。

2. 變更檔案後，新增一個版本。將 `<artifact>` 替換為 `artifactId`。

   ```sh
   leapmux artifact revise <artifact> plan.md --json
   ```

3. 檢查結果。清單會顯示每個 artifact 的最新版本。

   ```sh
   leapmux artifact list --json
   ```

下列 3 項規則在指令碼中很有用：

- **標題：**\ HTML 頁面、圖片或二進位檔案不提供標題。請使用 `--title` 指定標題，每個新版本也都要指定。若未指定，則以檔案名稱作為標題。
- **其他寫入者：**\ 在存放 artifact 的 Worker 上，任何代理程式或終端機分頁都可以為該 artifact 新增版本，即使原本是由其他分頁發布的也一樣。傳入 `--fork` 即可保持原 artifact 不變，此時命令會建立新的 artifact，並從版本 1 開始。
- **兩個寫入者：**\ 傳入 `--base-revision`，並指定上一次回應中的 `revisionId`。如果有其他寫入者在您之後發布了版本，該命令就會失敗。

若要一次發布整個資料夾，請參閱[使用命令發布資料夾](/docs/workspace/artifact-groups/#publish-a-folder-from-a-command)。

若要從標準輸入讀取，請使用 `--input -`，並以 `--kind` 指定類型。若要取得 artifact 的位元組內容，請執行 `leapmux artifact get <artifact> --output <file>`。如需所有旗標的清單，請參閱 [artifact 命令參考資料](/docs/reference/commands/artifacts/)。

### 從其他 Worker 讀取 {#read-from-another-worker}

`list`、`get` 與 `hide` 命令預設會在所有在線上的 Worker 中搜尋 artifact 與群組，即使從代理程式或終端機分頁執行也一樣。清單會將最近變更的項目排在最前面，每列都會顯示 Worker ID。將 `<artifact>` 替換為清單中的一個 artifact ID。

```sh
leapmux artifact list --json
leapmux artifact get <artifact> --output plan.md
```

第 2 個命令會在執行該命令的機器上寫入 `plan.md`。分頁無法讀取已封存工作空間中的版本。Worker 可以[拒絕來自其他機器的呼叫](/docs/self-hosting/managing-workers/#refuse-your-other-workers)。

若要只搜尋一個 Worker，請使用 `--worker <worker>` 或 `--ssh <host>`。如果多個 Worker 上的 artifact 或群組有相同的 ID，請選取其中一個 Worker。若有 Worker 未回應，讀取命令仍可能傳回結果並顯示警告。遇到這種情況時，若要隱藏或恢復某個 artifact 或群組，或變更群組的標題或摘要，請先選取存放該項目的 Worker。

## 限制 {#limits}

| 項目 | 限制 |
| --- | --- |
| 單一 artifact 的大小 | 10 MiB |
| CSV 或 TSV 表格 | 2,000 列、128 欄與 20,000 個儲存格 |
| PNG、JPEG、GIF 或 WebP 圖片 | 每邊 8,192 像素，總計 16,777,216 像素 |
| Artifact 群組 | 200 個 artifact 與 100 MiB，最多 64 個子群組與 8 層 |
| 發布群組的單一命令 | 50 MiB |
| 卡片或圖庫中的圖片 | 長邊 480 像素。超過 512 KiB 的 SVG 會顯示圖示。 |

## 相關頁面 {#related}

- [Artifact 群組](/docs/workspace/artifact-groups/)：由相關 artifact 組成的圖庫。
- [解決 artifact 問題](/docs/troubleshooting/artifacts/)：發布失敗，或表格、連結或 HTML 預覽無法正常運作。
- [檔案與差異](/docs/workspace/files-and-diffs/)：開啟並儲存檔案。
- [信任模型](/docs/security/trust-model/)：內容的所在位置，以及誰可以讀取。
