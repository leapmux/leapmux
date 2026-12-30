---
title: "用量與限額"
description: "在單一檢視中查看所有機器的用量：代理程式訂閱的剩餘額度、代理程式使用的 token 數量，以及依 API 價格計算的費用。"
type: docs
weight: 7
source_blob: 6575dc92f3fd604f66ed8dc3b2ea122a49005fbc
---

**Usage** 檢視回答兩個問題：您的訂閱限額還剩多少，以及您的代理程式使用了多少 token。此檢視涵蓋與 LeapMux 連線的每台機器上的每個代理程式。

按 `⌘U` / `Ctrl+U` 即可在分頁中開啟此檢視。此分頁有 3 種模式：**Overview**、**Limits** 與 **Sessions**。

{{< video-clip src="usage-dashboard" alt="Usage 分頁：使用者在每日圖表中隱藏 Cache read，切換到 Limits 查看配額週期與點數餘額，在 Sessions 中展開一個工作階段查看其回合，並從側邊欄開啟 Usage Limits 摘要" caption="Overview 顯示您的用量，Limits 顯示剩餘額度，Sessions 則顯示每個對話。" >}}

## 查看剩餘額度 {#see-how-much-is-left}

左側邊欄的 **Usage** 區段一律會顯示您最快會達到的限額。按一下此區段，即可開啟 **Usage Limits** 摘要。按一下區段標題旁的 **Refresh Limits**，不必開啟摘要就能更新限額。當側邊欄收合時，帶有圖表圖示的按鈕會顯示最高的百分比。

{{< screenshot src="usage-quick-popover" alt="側邊欄 Usage 區段上方的 Usage Limits 摘要：3 個帳號及其百分比與重設時間、1 項點數餘額，以及 3 個目前正在使用 token 的代理程式" caption="摘要會列出每個帳號、其重設時間，以及目前正在使用 token 的代理程式。" >}}

若要查看更多詳細資料，請按一下 **Open Usage Tab**，或在分頁中選擇 **Limits**。其中會顯示下列部分：

- **Rolling quota windows（滾動式配額週期）：**\ 每個帳號一張卡片，顯示方案的每項限額，例如 5 小時週期與 7 天週期。即使有多台機器使用同一個帳號，LeapMux 也只會計算該帳號一次。當您在同一種代理程式中使用兩個以上的帳號時，會多出一張卡片顯示這些帳號的合計用量。**Overage** 標記表示您的用量超出方案所包含的額度，可能會產生額外費用。
- **Credit, budget & prepaid balances（點數、預算與預付餘額）：**\ 點數與預付金額，以提供者的單位顯示。
- **Pay-as-you-go agents（依用量計費的代理程式）：**\ 您在沒有方案限額的代理程式上花費的金額。
- **Burning now & waiting for reset（正在消耗與等待重設）：**\ 目前正在使用 token 的代理程式，以及等待限額重設的代理程式。**Focus Tab** 會開啟分頁，**Interrupt** 會停止回合，**Cancel Retry** 則會移除已排定的重試。

{{< screenshot src="usage-limits" alt="Limits 模式的 Usage 分頁：Claude Code、Codex 與 OpenCode 帳號的卡片及其 5 小時與 7 天週期，以及 Codex 點數餘額" caption="每個長條上的細標記顯示平均速度。長條超過標記時，表示限額消耗得太快。" >}}

使用代理程式與 Worker 的篩選條件，選取要顯示的限額。每個選單都可以選取多個選項。例如，先選取 Claude Code 與 Codex，再選取 3 個 Worker，即可查看這兩種代理程式在對應機器上的限額。選取選單中的第一個選項即可清除對應的篩選條件。

按一下分頁標題旁的 **Refresh Usage**，即可更新所選代理程式與 Worker 的資料。

長條上的細標記表示以平均速度使用時，到目前為止應有的用量。長條下方的一行文字會說明結果：**Lasts to reset**（足以用到重設），或距離達到限額的時間。**Pace** 按鈕可以設定 LeapMux 要以一週的 5 個工作日還是全部 7 天來計算。

只有在代理程式或其提供者回報限額時，LeapMux 才會顯示限額。以 API 金鑰使用的代理程式沒有方案限額。

啟動器的代理程式清單中也會顯示百分比，因此您可以在達到限額之前選擇其他代理程式。當所選的代理程式接近限額，或將在重設之前達到限額時，啟動器也會在訊息輸入框上方顯示該限額。例如，`Claude Code 74% 5h · ~1h 9m` 表示 5 小時週期的配額已使用 74%，且依照目前的速度，您將在大約 1 小時 9 分鐘後達到限額。

## 查看您的用量 {#see-what-you-used}

選擇 **Overview**。一開始會顯示過去 30 天。您可以使用 **Today**、**7d**、**30d** 或 **Custom…** 變更期間，並在 **Tokens** 與 **Est. cost** 之間切換。

{{< screenshot src="usage-overview" alt="Overview 模式的 Usage 分頁：最接近的限額、token 總數與代理程式清單，以及每天一個堆疊長條的圖表" caption="按一下某個代理程式，即可只顯示該代理程式。再按一下同一個代理程式，即可顯示所有代理程式。" >}}

在 **Overview** 與 **Sessions** 中，也可以選取多個帳號、模型或專案資料夾。按一下 **Refresh Usage** 後，篩選條件維持不變。如果包含 LeapMux 以外的活動，所選的 Worker 會先讀取您允許存取的本機歷史記錄，再更新總計。

圖表將 token 分為 5 個部分：

| 部分 | 計算內容 |
| --- | --- |
| **Uncached input** | 模型第一次讀取的輸入 |
| **Cache read** | 提供者在先前的請求中已儲存的輸入，價格較低 |
| **Cache write** | 提供者為之後的請求儲存的輸入 |
| **Output** | 回答的文字 |
| **Reasoning** | 模型的思考過程 |

**Cache read** 通常是最大的部分。按一下圖表下方的此名稱，即可將其隱藏，以便更清楚地查看其他部分。

圖表下方接著顯示 **Cache hit rate** 與另外 4 項總計。**Breakdown** 表格會將這些 token 依模型、機器或工作資料夾分別列出，日曆則會顯示過去 8 週。

## 查看單一對話 {#look-into-one-conversation}

選擇 **Sessions**，然後按一下工作階段以查看其回合。每個回合都會列出模型、token 與費用。在啟動子代理程式的回合下方，該子代理程式有自己的列。LeapMux 不會重複計算其 token。

對於 Antigravity CLI，**Breakdown** 與模型篩選選單會將同一模型的所有推理強度歸為一組。例如，`gemini-4-neon-high` 與 `gemini-4-neon-low` 的用量都會計入 `gemini-4-neon` 的總用量。若代理程式提供推理強度，**Sessions** 會另外顯示這項資訊。

Hermes 只儲存工作階段中每個模型的總量。因此，Hermes 工作階段顯示的是這些總量，而不是回合，LeapMux 會將其計入第一次請求的當天。

按一下 **Jump** 可前往聊天中的某個回合，按一下 **Open Child** 則可開啟子代理程式的分頁。

{{< screenshot src="usage-sessions" alt="Sessions 模式的 Usage 分頁，其中一個展開的工作階段列出 4 個回合及其模型、token、費用與 Jump 按鈕" caption="Live tab 表示該工作階段有已開啟的分頁。External 表示該工作階段來自 LeapMux 之外，或來自您已關閉的分頁。" >}}

## 納入 LeapMux 之外的工作階段 {#include-sessions-from-outside-leapmux}

LeapMux 會統計在 LeapMux 中執行的代理程式用量。LeapMux 也可以讀取相同代理程式在您自己的終端機中產生的工作階段檔案，但只有在您允許時才會讀取。

第一次開啟此分頁時，會詢問 **Include local CLI history?**（是否納入本機 CLI 歷史記錄）。選擇其中一個答案：

- **Enable All：**\ 讀取 LeapMux 找到的每個代理程式的檔案。
- **Choose Agents…：**\ 選取代理程式。
- **LeapMux Only：**\ 不讀取任何檔案。

LeapMux 只會讀取這些檔案，不會變更。若要變更您的答案，請開啟 **Preferences → Usage**。若要暫時隱藏外部的工作階段，請按一下 **Scope: All Activity**。

## 了解費用 {#understand-the-cost}

此費用是依 API 價格計算的估計值。**這不是您的訂閱帳單。**\ 對於每個回合，LeapMux 會依下列順序尋找價格，並採用最先找到的一項：

1. 代理程式回報的費用。
2. 您為該模型自訂的價格。
3. LeapMux 的價格表。此表提供該回合當天有效的價格。

沒有價格的模型會顯示 **Plan quota**。若要新增價格，請在 **Breakdown** 表格中按一下該模型旁的 **Set Price**。

對於 Antigravity CLI，您為 `gemini-4-neon` 設定的價格適用於該模型的所有推理強度。若您另外為 `gemini-4-neon-high` 設定價格，這個變體會優先套用個別設定的價格。

每台機器每天會從 leapmux.dev 下載一次最新的價格表。若要立即下載，請按一下 **Set Price**，再按一下 **Check for New Prices**。您可以[停用此下載功能](/docs/self-hosting/configuration-reference/#model-catalog-options)。停用後，機器會使用其 LeapMux 版本內附的價格。

## 隱藏名稱與匯出資料 {#hide-names-and-export-the-data}

- **Redact PII** 會隱藏帳號的電子郵件地址、組織名稱與資料夾名稱。請在分享螢幕之前啟用此選項。
- **Export** 會將檢視儲存為 CSV 或 JSON。檔案內容會套用篩選條件與 **Redact PII** 的設定。

每台機器會將自己的用量歷史記錄保留 92 天，Hub 不會取得這些記錄。您可以在 **Preferences → Usage** 中變更每台機器的保留天數。[偏好設定](/docs/preferences/settings/)列出其他選項。

## 使用命令列 {#use-the-command-line}

[`leapmux usage`](/docs/reference/commands/usage/) 會輸出相同的數字。預設期間為過去 7 天。

```sh
leapmux usage                     # totals, cache hit rate, and estimated cost
leapmux usage limits              # quota windows, balances, and active agents
leapmux usage prices opus         # the price and the context window of one model
leapmux usage sessions --json     # one entry for each session
```

## 如果發生問題 {#if-something-goes-wrong}

- **卡片顯示「Stale」（過時）：**\ 該數字已超過 15 分鐘未更新。按一下 **Refresh Usage**。每個 Worker 向同一提供者傳送的兩次手動請求至少須間隔 1 分鐘。提供者可能要求更長的等候時間。
- **機器離線：**\ 在 Worker 的篩選選單中查看連線狀態。只有在期間與篩選條件都相符時，**Overview** 才會計入已儲存的總計。若要排除已儲存的總計，請只選取在線上的 Worker。
- **分頁無法開啟：**\ 至少必須有一台機器處於線上狀態，才能開啟新的 **Usage** 分頁。
