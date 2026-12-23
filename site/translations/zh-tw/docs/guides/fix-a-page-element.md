---
title: "點選頁面元素並修正"
description: "在代理程式旁開啟您的開發伺服器，按一下有問題的按鈕或文字，並連同備註、原始碼位置與圖片傳送給代理程式。"
type: docs
weight: 3
source_blob: 223f1f250e527916a09b8860d0e471bd6730ff15
---

您在頁面上看到一個無法運作的按鈕，卻不知道是哪個檔案產生的。本指南說明如何按一下該按鈕，並將其傳送給代理程式。代理程式會收到該元素與元素的圖片，在大多數情況下還會收到原始檔與行號。

## 開始之前 {#before-you-begin}

- 可以啟動開發伺服器的網頁專案，例如使用 `npm run dev`。
- 位於該專案資料夾中的代理程式。請參閱[啟動代理程式](/docs/agents/start-an-agent/)。

## 將元素傳送給代理程式 {#send-the-element-to-the-agent}

1. 按一下分頁列上的 **New Terminal**，在專案的資料夾中開啟終端機，然後啟動開發伺服器。記下伺服器的連接埠，例如 `5173`。
2. 按一下分頁列上的 **New Browser**，或按 `⇧⌘B` / `Ctrl+Shift+B`。在 **URL** 中輸入連接埠，然後按一下 **Open**。您的頁面隨即顯示。瀏覽器在代理程式所在的機器上執行，因此也適用於遠端機器。
3. 按一下工具列中的 **Select Element** 圖示，或按 `⇧⌘E` / `Ctrl+Shift+E`。
4. 按一下有問題的元素。**Element** 方塊會開啟，並顯示元素的名稱、原始碼位置與圖片。
5. 寫下問題所在，例如：

   ```text
   Save does nothing after I change the billing email. Find the reason and correct it.
   ```

6. 在 **To:** 選單中選取您的代理程式，然後按一下 **Send**。該代理程式的分頁會開啟，代理程式隨即開始工作。如果代理程式已在工作，選擇 **Queue** 會在該回合結束後傳送元素，選擇 **Steer** 則會將元素加入執行中的回合。

{{< screenshot src="browser-pick-popover" alt="Save 按鈕上方的 Element 方塊，顯示按鈕名稱、原始碼位置 src/SaveBar.tsx:8、按鈕的圖片、備註、To 選單與 Send 按鈕。" caption="代理程式會收到元素、原始碼位置、圖片與您的備註。" >}}

## 檢查修正結果 {#check-the-correction}

1. 回到瀏覽器分頁。大多數開發伺服器會在檔案變更後重新載入頁面。如果您的開發伺服器不會，請按一下 **Reload**。
2. 再次操作該元素。如果仍有問題，請再次選取該元素，並告訴代理程式您現在看到的情況。
3. 若要讓代理程式自行測試頁面，請按一下 **Hand Back**。頁面上方的列接著會顯示 **Agents control this browser**（代理程式正在控制此瀏覽器）。請要求代理程式按一下該元素並回報結果。

## 讓代理程式完成所有工作 {#let-the-agent-do-all-of-it}

具備 [Agent Skills](/docs/cli/agent-skills/) 的代理程式可以開啟頁面、找出問題，並檢查自己的修正結果。請傳送下列訊息給代理程式：

```text
/leapmux Start the dev server, and open it in a browser tab of LeapMux. Change the billing email and click Save. Find out why nothing happens, correct it, and check the page again.
```

## 從命令列操作 {#from-the-command-line}

請在 LeapMux 的終端機分頁中執行下列命令，並將 `5173` 替換為您的連接埠。第一個命令會在新的瀏覽器分頁中開啟頁面：

```sh
leapmux browser open http://localhost:5173 --focus
```

依照上述步驟 3 與步驟 4，在此分頁中選取元素。如果頁面上方的列顯示代理程式正在控制頁面，LeapMux 會為了這次選取而取得控制權。然後回到終端機分頁。下列命令會顯示您選取的元素，並將圖片儲存為檔案：

```sh
leapmux browser picks --all --save-crops
```

如需在頁面上點擊、輸入文字與檢查頁面的命令清單，請參閱[讓代理程式使用瀏覽器](/docs/cli/agent-browser/)。

## 何時會顯示原始碼位置 {#when-the-source-line-appears}

LeapMux 會從頁面的開發組建讀取原始檔與行號：

- **React 與 Svelte：**\ 不需要任何設定。
- **Vue：**\ LeapMux 會顯示檔案。若要同時取得行號，請加入 `vite-plugin-vue-inspector`。
- **Solid：**\ 請加入 `solid-devtools`。
- **其他任何頁面：**\ 在該元素或其外層元素上加入 `data-source-loc="src/SaveBar.tsx:8"` 之類的屬性。

檔案必須位於瀏覽器分頁的資料夾中，且不得位於 `node_modules` 中。檔案前方的 `≈` 符號表示行號可能已過時。

## 如果發生問題 {#if-something-goes-wrong}

- **方塊中沒有顯示原始碼位置：**\ 頁面不是開發組建，或其框架[需要外掛程式](#when-the-source-line-appears)。代理程式仍可以依據元素的名稱與 HTML 找到元素。
- **頁面無法開啟：**\ 確認開發伺服器與瀏覽器在同一台機器上執行。將 **URL** 留白，然後按一下 **Open**，即可查看該機器上的伺服器。
- **頁面沒有回應您的點擊：**\ 代理程式正在控制頁面。請按一下 **Take Control**。

## 後續步驟 {#next-steps}

- [審查變更並傳送評論](/docs/guides/review-a-change/)：在提交之前查看修正內容。
- [瀏覽器分頁](/docs/workspace/browser/)：登入、測試手機版面，以及錄製分頁。
