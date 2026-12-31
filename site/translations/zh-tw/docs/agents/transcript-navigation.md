---
title: "在較長的聊天中尋找特定位置"
description: "使用標題列、大綱、捲動軌道與鍵盤快速鍵，在較長的代理程式聊天中尋找您的提示詞、錯誤與第一則新訊息。"
type: docs
weight: 6
source_blob: 67830f5eed1132d9766cb66a1cff778487a7629e
---

本頁說明如何在較長的聊天中尋找特定位置：您的某則提示詞、某個錯誤，或您尚未看過的第一則訊息。這些功能都適用於整個聊天，包括瀏覽器尚未載入的舊訊息。

LeapMux 會標示聊天中的重要位置。標示的位置稱為「標記點」，包括您的提示詞與回答、每個回合的結束、錯誤、子代理程式的報告，以及脈絡壓縮。

{{< video-clip src="transcript-navigation" alt="指標移到捲動軌道上並開啟附近位置的清單，按一下其中一項跳到該處，使用標題列的箭頭按鈕在提示詞之間移動，開啟大綱，以 Needs you 篩選，然後使用返回按鈕回到原處" caption="使用捲動軌道跳到指定位置、使用標題列在提示詞之間移動、篩選大綱，以及返回。" >}}

## 在您的提示詞之間移動 {#move-between-your-prompts}

聊天上方的標題列會顯示畫面上的訊息所屬的提示詞。如果一則提示詞之後有多個回合，標題列也會顯示是第幾個回合，例如 `turn 2 of 3`。標題列的右端有 3 個按鈕：

- **Previous Prompt**（向上箭頭）與 **Next Prompt**（向下箭頭）會分別移到上一則與下一則提示詞。按鍵為 `⌥⌘↑` / `Ctrl+Alt+↑` 與 `⌥⌘↓` / `Ctrl+Alt+↓`。到達最後一則提示詞後，向下箭頭會移到聊天的末端。
- **Go Back in Chat**（彎曲箭頭，`⌥⌘B` / `Ctrl+Alt+B`）會回到開始在聊天中跳移之前的位置，而全域 **Go Back**（`⌘[` / `Alt+←`）則會一次退回一個跳移位置。有可返回的位置時，**Go Back in Chat** 會顯示為藍綠色。

使用 `⌥⌘E` / `Ctrl+Alt+E` 可跳到下一個錯誤。如需聊天的所有按鍵與變更方式的說明，請參閱[鍵盤快速鍵](/docs/preferences/keyboard-shortcuts/)。

## 使用大綱搜尋與篩選 {#search-and-filter-with-the-outline}

按一下標題列，或按 `⌥⌘O` / `Ctrl+Alt+O`，即可開啟 **Outline**。大綱會列出您的提示詞，最新的在最前面。按一下其中一列即可跳到該處。

{{< screenshot src="transcript-outline-panel" alt="覆蓋聊天右側部分的大綱，其中有 21 則提示詞，All、Needs you、Errors 與 Reports 篩選條件，Filter prompts 欄位，以及附有時間、持續時間與回合數的提示詞清單" caption="大綱會列出每則提示詞，以及其時間、持續時間與回合。" >}}

- 若要依文字尋找提示詞，請在 **Filter prompts** 中輸入文字。
- 若要查看某則提示詞之後發生的事，請按一下旁邊的箭頭。
- 若只要查看部分標記點，請選擇篩選條件：
  - **Needs you** 會顯示已完成、已中斷與失敗的回合，以及代理程式的錯誤。
  - **Errors** 會顯示失敗的項目：回合、個別步驟，以及代理程式的錯誤。
  - **Reports** 會顯示子代理程式的報告。

脈絡壓縮會顯示在 **All** 之下，位於其前一則提示詞的下方。

在手機與較窄的 tile 中，大綱會以聊天的完整寬度開啟。點按大綱以外的區域即可關閉。

## 跳至訊息中的標題 {#jump-between-headings-in-a-message}

包含兩個以上標題的長篇 Markdown 訊息、計畫、報告或內嵌 Markdown artifact 會在右上方顯示一個浮動的 **Show Table of Contents** 按鈕。按一下該按鈕即可開啟 **Contents** 面板，捲動該訊息時會追蹤目前的標題，並可直接跳至任意區段。按一下 **Minimize Table of Contents** 或按 `Escape` 即可再次收合面板。

## 使用捲動軌道跳到指定位置 {#jump-with-the-scroll-rail}

當聊天比 tile 長時，聊天的右側邊緣就是捲動軌道。未捲動聊天時，LeapMux 會隱藏捲動軌道。當您捲動聊天，或將指標移到右側邊緣時，捲動軌道就會出現。捲動軌道以小型標記顯示整個聊天：

| 標記 | 顯示內容 |
| --- | --- |
| 右側的方塊（藍綠色） | 您的提示詞與您的回答。 |
| 左側的方塊 | 已完成（綠色）、已中斷（琥珀色）或失敗（紅色）的回合，以及代理程式的錯誤（紅色）。 |
| 中間的陰影 | 其他事件，例如子代理程式的報告與失敗的步驟。 |
| 短線 | 新的一天從此處開始。 |
| 帶有圓點的藍綠色線 | 您上次停止閱讀的位置。 |
| 灰色區塊 | 目前顯示在畫面上的聊天部分。 |

{{< screenshot src="transcript-scroll-rail-lens" alt="右側邊緣帶有標記的較長的聊天，指標旁的清單顯示 2 則提示詞與 2 個已完成的回合及其時間" caption="指標附近的標記點清單會在捲動軌道旁開啟。" >}}

使用滑鼠時：

1. 將指標移到聊天的右側邊緣。捲動軌道隨即出現，並以清單顯示指標附近的標記點。
2. 按一下清單中的一列，即可跳到該處。當指標位於清單上時，滑鼠滾輪會在清單中一次移動一列。

在觸控螢幕上，或按住滑鼠按鈕時：

1. 在觸控螢幕上，稍微捲動聊天。捲動軌道隨即出現約 1 秒。
2. 按住捲動軌道，然後上下移動。此時聊天還不會移動。
3. 如果許多標記點彼此靠近，請橫向移動，離開捲動軌道。清單隨即顯示 **Fine steps**，每次移動的距離也會縮短。
4. 放開即可跳到選取的列。若要停留在原處，請在 **Stay here** 上放開。

拖曳灰色區塊即可捲動，與一般捲軸相同。

## 從上次停止閱讀的位置繼續 {#continue-where-you-stopped-reading}

LeapMux 會記住您在每個代理程式分頁中讀到的位置。如果您在 10 分鐘或更長時間後返回，且有新訊息，標題列會顯示 **New since** 與時間。按一下即可跳到第一則新訊息。旁邊的 **×** 會移除此標記。

{{< screenshot src="transcript-read-position" alt="聊天的標題列中有一個顯示 New since 與時間的按鈕，捲動軌道上有藍綠色線，第一則新提示詞上方有一條帶有相同文字的分隔線" caption="標題列、聊天與捲動軌道上都有相同的標記。" >}}

在聊天與大綱中，帶有相同文字的線會將舊訊息與新訊息分開。已封存的工作空間不會顯示這些標記。

## 使用命令列 {#use-the-command-line}

[`leapmux agent landmarks`](/docs/reference/commands/agents/#leapmux-agent-landmarks) 會列出相同的標記點，供指令碼使用。[`leapmux agent search`](/docs/reference/commands/agents/#leapmux-agent-search) 會搜尋聊天的文字。

## 相關頁面 {#related}

- [與代理程式聊天](/docs/agents/chat/)：聊天中的工具呼叫、圖片與子代理程式。
- [Artifact](/docs/workspace/artifacts/)：從已儲存的 artifact 回到其訊息。
- [需要您處理的分頁](/docs/workspace/attention/)：在任何工作空間中找到等待您的代理程式。
