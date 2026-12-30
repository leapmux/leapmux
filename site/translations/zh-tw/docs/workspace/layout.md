---
title: "Tile 與浮動視窗"
description: "並排顯示代理程式、其變更的差異與終端機：分割 tile、建立網格、讓分頁浮動在其他分頁上方，以及隱藏側邊欄。"
type: docs
weight: 5
source_blob: b3ec1d1c847e1f8af8ef275596b2049a1ac17476
---

tile 是視窗中的一個區域，有自己的分頁列，一次顯示一個分頁。本頁說明如何將視窗劃分為多個 tile，以及如何讓分頁浮動在 tile 上方，以便同時查看多個分頁。

LeapMux 會保留每個工作空間的版面配置，並在[您的所有裝置](/docs/workspace/workspaces/#use-a-workspace-on-several-devices)上顯示相同的版面配置，但手機除外：手機一次只顯示一個 tile。

{{< screenshot src="tabs-tiling-layout" alt="包含 3 個 tile 的工作空間：左側是程式開發代理程式，右上方是檔案差異，右下方是終端機" caption="分別位於 3 個 tile 中的代理程式、其變更的差異與終端機" >}}

## 並排顯示兩個分頁 {#put-two-tabs-side-by-side}

1. 按一下分頁列右端的 **Split Vertically**。右側會開啟新的 tile，並顯示文字「No tabs in this tile.」（此 tile 中沒有分頁）。
2. 在分頁上按一下滑鼠右鍵並選擇 **Move to Tile**。選取空白的 tile。若要改為在該處開啟新分頁，請按一下該 tile。該 tile 隨即顯示啟動器，也就是用來開啟分頁的表單。

分割的名稱描述的是分隔線的方向：

| 按鈕 | 結果 | 快速鍵 |
| --- | --- | --- |
| **Split Vertically** | 兩個 tile 左右並排 | `⇧⌘\` / `Ctrl+Shift+\` |
| **Split Horizontally** | 兩個 tile 上下排列 | `⌘\` / `Ctrl+\` |

原本 tile 的分頁會留在左側或上方的 tile 中。您可以再次分割 tile，最多 3 層。達到上限後，tile 就不會有分割按鈕。浮動視窗則沒有這項限制。

{{< video-clip src="tiling-floating-layout" alt="動畫示範：先將 tile 左右分割，再上下分割，對兩個檔案分頁選擇 Move to Tile，將代理程式分頁移出至浮動視窗，把該視窗移到右下方並設為半透明，使用 Move to Tile 將分頁重新放回，最後在 Quake 終端機中執行測試" caption="分割 tile，將分頁移入其中，並讓代理程式浮動在上方。" >}}

寬度小於 172 像素的 tile 只有一個 **`…`** 按鈕，取代其他按鈕。其選單可以開啟新分頁、分割或關閉 tile，並包含 **Make a 2×2 Grid**。選單中沒有將分頁移出至浮動視窗的命令。若要移出至浮動視窗，請按 `⇧⌘O` / `Ctrl+Shift+O`。

## 變更 tile 的大小 {#change-the-size-of-a-tile}

拖曳兩個 tile 之間的分隔線。每個 tile 至少會保留與相鄰 tile 共用空間的 5%。

## 建立網格 {#make-a-grid}

網格可以一次將 tile 劃分為多列與多欄。

1. 按一下分頁列右端的 **Make Grid**。
2. 按一下代表所需大小的儲存格，例如 2 × 2。若要建立更大的網格，請輸入列數與欄數（各最多 20），然後按一下 **Create**。

{{< screenshot src="tile-grid-popover" alt="6 × 9 個儲存格的網格選擇器，其中選取了 3 × 4 個儲存格，並有列數與欄數兩個輸入框，以及 Create 按鈕" caption="使用滑鼠選取大小，或輸入列數與欄數。" >}}

原本 tile 的分頁會移至左上方的儲存格。其他儲存格則是空的。

## 關閉 tile {#close-a-tile}

1. 按一下分頁列右端的 **Close Tile**。網格只有一個 **Close Grid** 按鈕，位於右上方的儲存格中。該按鈕會關閉整個網格。
2. 如果 tile 中有分頁，**Close Tabs** 對話方塊會開啟。選擇如何處理這些分頁：
   - **Move Tabs** 會保留分頁。分頁會移至旁邊的 tile，或移至取代網格的單一 tile。
   - **Close N Tabs** 會關閉分頁。這會停止其中的代理程式與 shell。

您無法關閉工作空間的最後一個 tile。

## 讓分頁浮動在 tile 上方 {#float-a-tab-above-the-tiles}

浮動視窗會在 LeapMux 的視窗內，將分頁顯示在 tile 上方。

{{< screenshot src="floating-window" alt="包含 3 個 tile 的工作空間，右下角上方有一個透明的浮動終端機視窗" caption="浮動在 tile 上方的終端機。您可以閱讀其後方的文字。" >}}

1. 選取分頁。
2. 按一下分頁列右端的 **Pop Out to Floating Window**，或按 `⇧⌘O` / `Ctrl+Shift+O`。

若要將分頁放回，請按一下 **Pop In to Main Window**，或在浮動視窗為使用中視窗時，再次按相同的按鍵。

| 目的 | 操作 |
| --- | --- |
| 移動視窗 | 拖曳其標題列。視窗會貼齊附近的邊界。 |
| 變更視窗大小 | 拖曳邊緣或角落 |
| 讓視窗變透明 | 在其標題列上轉動滑鼠滾輪，不透明度最低可調至 20% |
| 在視窗中顯示多個分頁 | 在各分頁的選單中選擇 **Move to Tile** 並選取該視窗，或分割該視窗 |
| 關閉視窗 | 按一下標題列中的 **×**。如果視窗中有分頁，您可以選擇 **Move Tabs** 或 **Close N Tabs**。 |

當您將最後一個分頁移出單一 tile 的視窗時，如果該視窗保持空白且沒有草稿，LeapMux 會關閉該視窗。如果在移動期間有另一個分頁移入，該視窗會保持開啟。

## 在小型 tile 中使用啟動器 {#use-the-launcher-in-a-small-tile}

按一下空白的 tile 時，該 tile 會顯示啟動器。小型 tile 沒有足夠的空間顯示表單，因此只會顯示 **Agent**、**Terminal** 與 **Browser** 按鈕。非常小的 tile，或您已開始填寫表單的 tile，則會顯示一個按鈕：**New Tab** 或 **Resume Draft**。按一下按鈕，LeapMux 就會在所有 tile 上方開啟表單。若要返回 tile，請按 `Esc`，或按一下 **Exit Full View**。

若要在任何 tile 中使用大型表單，請按 `⇧⌘F` / `Ctrl+Shift+F`。

## 顯示或隱藏側邊欄 {#show-or-hide-the-sidebars}

左側邊欄包含您的工作空間與 Worker。右側邊欄包含目前分頁的檔案、artifact 與背景工作。

- **隱藏或顯示：**\ 若為左側邊欄，請按 `⇧⌘[` / `Ctrl+Shift+[`；若為右側邊欄，請按 `⇧⌘]` / `Ctrl+Shift+]`。標題列中的兩個側邊欄按鈕也有相同的作用。
- **變更寬度：**\ 拖曳側邊欄的邊界。

當側邊欄需要超過視窗一半的空間時，LeapMux 也會隱藏側邊欄。視窗夠寬時，側邊欄就會恢復顯示。

## 手機上的版面配置 {#layout-on-a-phone}

寬度小於 768 像素的視窗一次只顯示一個 tile，沒有分割、網格或浮動視窗。工作空間的版面配置不會改變，因此較大的視窗仍會顯示所有 tile。

向右滑動可開啟左側邊欄，向左滑動可開啟右側邊欄。請參閱[使用手機或其他電腦](/docs/machines/phone-and-other-devices/)。

{{< video-clip src="phone-agent" alt="手機瀏覽器中的 LeapMux 動畫示範：代理程式詢問要使用哪一種 jitter 策略，使用者點按兩次回答，代理程式隨即編輯程式碼、建置模組，並在回答的最後附上 backoff 的示意圖" caption="在手機上點按兩次，即可回答代理程式。" >}}

## 相關頁面 {#related}

- [分頁](/docs/workspace/tabs/)：移動、關閉與重新開啟分頁。
- [終端機](/docs/workspace/terminals/#quake-terminal)：使用單一快速鍵，在 tile 上方顯示 shell。
- [版面配置命令](/docs/reference/commands/layout-and-windows/)：透過指令碼分割 tile 與移動視窗。
